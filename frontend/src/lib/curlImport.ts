// Turns a pasted curl command into the fields of an HTTP agent.
// Parsing is purely local: the command usually holds credentials, so neither it
// nor any value from it is logged, sent anywhere, or repeated in an error.

export const PROMPT_PLACEHOLDER = '{{prompt}}';

export type CurlImportErrorCode =
  | 'notCurl'
  | 'unterminatedQuote'
  | 'missingValue'
  | 'missingUrl'
  | 'multipleUrls'
  | 'invalidUrl'
  | 'unsupportedMethod'
  | 'unsupportedOption'
  | 'fileInput';

export type CurlImportWarningCode =
  | 'ignoredOption'
  | 'droppedHeader'
  | 'shellVariable'
  | 'trailingInput';

export class CurlImportError extends Error {
  constructor(readonly code: CurlImportErrorCode, readonly detail = '') {
    super(code);
  }
}

export interface CurlImportWarning {
  code: CurlImportWarningCode;
  detail: string;
}

// A value of the request that could carry the prompt. start/end locate its raw
// text, so replacing it leaves the rest of the request byte for byte the same.
export interface PromptCandidate {
  id: string;
  target: 'url' | 'body';
  label: string;
  value: string;
  start: number;
  end: number;
}

export interface CurlImportResult {
  url: string;
  method: string;
  headers: Record<string, string>;
  body: string;
  timeoutMs?: number;
  hasPrompt: boolean;
  candidates: PromptCandidate[];
  suggestedId?: string;
  warnings: CurlImportWarning[];
}

export interface HttpAgentFields {
  url: string;
  method: string;
  headers: string;
  body: string;
  timeout_ms?: number;
}

const SUPPORTED_METHODS = ['POST', 'GET', 'PUT', 'PATCH', 'DELETE'];
// Bounds of the timeout_ms field in provider_config_*.json.
const MIN_TIMEOUT_MS = 1000;
const MAX_TIMEOUT_MS = 300000;

const FORM_TYPE = 'application/x-www-form-urlencoded';
const PROMPT_PATTERN = /\{\{prompt\}\}|\{\{ prompt \}\}/;

const SHORT_OPTIONS: Record<string, string> = {
  X: 'request', H: 'header', d: 'data', u: 'user', b: 'cookie', A: 'user-agent', e: 'referer',
  m: 'max-time', G: 'get', I: 'head', F: 'form', T: 'upload-file', K: 'config',
  k: 'insecure', L: 'location', x: 'proxy', E: 'cert', o: 'output', w: 'write-out',
  D: 'dump-header', c: 'cookie-jar', r: 'range', U: 'proxy-user', y: 'speed-time',
  Y: 'speed-limit', z: 'time-cond', C: 'continue-at', P: 'ftp-port', Q: 'quote', t: 'telnet-option',
  s: 'silent', S: 'show-error', v: 'verbose', i: 'include', f: 'fail', g: 'globoff',
  N: 'no-buffer', O: 'remote-name', J: 'remote-header-name', '#': 'progress-bar',
  '0': 'http1.0', '4': 'ipv4', '6': 'ipv6', j: 'junk-session-cookies', n: 'netrc',
  q: 'disable', a: 'append', l: 'list-only', p: 'proxytunnel', R: 'remote-time',
  Z: 'parallel', B: 'use-ascii', M: 'manual', V: 'version', h: 'help',
};

// Options that take a value but do not change the request the target receives.
const IGNORED_WITH_VALUE = new Set([
  'output', 'write-out', 'dump-header', 'cookie-jar', 'connect-timeout', 'retry', 'retry-delay',
  'retry-max-time', 'speed-time', 'speed-limit', 'limit-rate', 'max-redirs', 'stderr', 'trace',
  'trace-ascii', 'keepalive-time', 'output-dir', 'max-filesize', 'expect100-timeout',
]);
// Options that change how the target is reached and that the scanner cannot reproduce.
const REPORTED_WITH_VALUE = new Set([
  'proxy', 'proxy-user', 'proxy-header', 'noproxy', 'preproxy', 'socks4', 'socks4a', 'socks5',
  'socks5-hostname', 'resolve', 'connect-to', 'interface', 'cacert', 'capath', 'cert', 'cert-type',
  'key', 'key-type', 'pass', 'ciphers', 'tls13-ciphers', 'tls-max', 'pinnedpubkey', 'unix-socket',
  'abstract-unix-socket', 'dns-servers', 'doh-url', 'range', 'time-cond', 'continue-at',
  'local-port', 'request-target', 'aws-sigv4', 'netrc-file', 'proto', 'proto-default', 'proto-redir',
]);
const REPORTED_FLAGS = new Set([
  'insecure', 'location', 'location-trusted', 'digest', 'ntlm', 'negotiate', 'anyauth', 'netrc',
  'netrc-optional', 'proxy-insecure', 'proxytunnel',
]);
const UNSUPPORTED = new Set([
  'form', 'form-string', 'upload-file', 'config', 'next', 'quote', 'telnet-option', 'ftp-port', 'variable',
]);
const VALUE_OPTIONS = new Set([
  'request', 'header', 'data', 'data-raw', 'data-ascii', 'data-binary', 'data-urlencode', 'json',
  'url', 'url-query', 'user', 'cookie', 'user-agent', 'referer', 'max-time', 'oauth2-bearer',
  ...IGNORED_WITH_VALUE, ...REPORTED_WITH_VALUE,
]);

// The scanner's HTTP client sets these itself. A copied Content-Length no longer
// matches once the prompt changes, and Accept-Encoding can ask for encodings
// (br, zstd) that the client cannot decode.
const CLIENT_MANAGED_HEADERS = new Set([
  'content-length', 'transfer-encoding', 'accept-encoding', 'connection', 'keep-alive',
]);

// Key names that usually hold the user's message, most telling group first.
const PROMPT_KEYS = [['prompt'], ['query', 'question', 'q'], ['message', 'msg', 'input'], ['content', 'text']];

/** Undo cmd.exe caret escaping, as produced by "Copy as cURL (cmd)". */
function unescapeCmd(command: string): string {
  return command.replace(/\^(?:\r?\n)?([\s\S]?)/g, '$1');
}

const ANSI_C_ESCAPES: Record<string, string> = {
  n: '\n', t: '\t', r: '\r', a: '\x07', b: '\b', e: '\x1b', E: '\x1b', f: '\f', v: '\v',
};

interface SplitCommand {
  args: string[];
  variables: string[];
  trailing: boolean;
}

/** Split one POSIX shell command into arguments, without expanding anything. */
function splitCommand(command: string): SplitCommand {
  const args: string[] = [];
  const variables: string[] = [];
  let current: string | null = null;
  let i = 0;

  const add = (text: string) => { current = (current ?? '') + text; };
  const finish = () => {
    if (current !== null) args.push(current);
    current = null;
  };
  const noteVariable = () => {
    const match = /^\$(?:\{[^}]*\}|\([^)]*\)|[A-Za-z_]\w*)/.exec(command.slice(i));
    // Only names are reported; $(...) may contain anything.
    if (match) variables.push(match[0].startsWith('$(') ? '$(…)' : match[0]);
  };

  while (i < command.length) {
    const char = command[i];
    if (char === "'") {
      const end = command.indexOf("'", i + 1);
      if (end < 0) throw new CurlImportError('unterminatedQuote');
      add(command.slice(i + 1, end));
      i = end + 1;
    } else if (char === '$' && command[i + 1] === "'") {
      i += 2;
      add('');
      while (command[i] !== "'") {
        if (i >= command.length) throw new CurlImportError('unterminatedQuote');
        if (command[i] !== '\\') {
          add(command[i++]);
          continue;
        }
        const code = /^\\(?:x([0-9a-fA-F]{1,2})|u([0-9a-fA-F]{1,4})|U([0-9a-fA-F]{1,8})|([0-7]{1,3}))/
          .exec(command.slice(i, i + 10));
        if (code) {
          const hex = code[1] ?? code[2] ?? code[3];
          const point = hex !== undefined ? parseInt(hex, 16) : parseInt(code[4], 8);
          // Not fromCodePoint for \u: "\ud83d\ude00" is one emoji in two halves.
          add(point > 0xffff ? String.fromCodePoint(Math.min(point, 0x10ffff)) : String.fromCharCode(point));
          i += code[0].length;
        } else {
          const next = command[i + 1] ?? '';
          add(ANSI_C_ESCAPES[next] ?? (/['"\\?]/.test(next) ? next : '\\' + next));
          i += 2;
        }
      }
      i++;
    } else if (char === '"') {
      i++;
      add('');
      while (command[i] !== '"') {
        if (i >= command.length) throw new CurlImportError('unterminatedQuote');
        if (command[i] === '\\' && /["\\$`\n]/.test(command[i + 1] ?? '')) {
          add(command[i + 1] === '\n' ? '' : command[i + 1]);
          i += 2;
        } else {
          if (command[i] === '$') noteVariable();
          add(command[i++]);
        }
      }
      i++;
    } else if (char === '\\') {
      if (command[i + 1] === '\n') {
        i += 2;
      } else {
        add(command[i + 1] ?? '');
        i += 2;
      }
    } else if (char === '\n' || char === '|' || char === ';' || char === '<' || char === '>'
      || (char === '&' && (current === null || /^&?(?:\s|&|$)/.test(command.slice(i + 1))))) {
      // End of this command. A lone "&" inside a word is kept: it is an unquoted
      // URL such as http://host/?a=1&b=2, where cutting it is never intended.
      if ((char === '<' || char === '>') && current !== null && /^\d$/.test(current)) current = null;
      finish();
      return { args, variables, trailing: command.slice(i).trim() !== '' };
    } else if (/\s/.test(char)) {
      finish();
      i++;
    } else {
      if (char === '$') noteVariable();
      add(char);
      i++;
    }
  }
  finish();
  return { args, variables, trailing: false };
}

interface ParsedOption {
  name: string;
  label: string;
  value: string;
}

function parseOptions(args: string[]): { options: ParsedOption[]; urls: string[] } {
  const options: ParsedOption[] = [];
  const urls: string[] = [];
  let onlyUrls = false;

  for (let i = 0; i < args.length; i++) {
    const arg = args[i];
    const takeNext = (label: string) => {
      if (i + 1 >= args.length) throw new CurlImportError('missingValue', label);
      return args[++i];
    };

    if (onlyUrls || !arg.startsWith('-') || arg === '-') {
      urls.push(arg);
    } else if (arg === '--') {
      onlyUrls = true;
    } else if (arg.startsWith('--')) {
      const name = arg.slice(2);
      // curl has no --name=value syntax; dropping it silently would change the request.
      if (name.includes('=')) throw new CurlImportError('unsupportedOption', arg.split('=', 1)[0]);
      if (UNSUPPORTED.has(name)) throw new CurlImportError('unsupportedOption', arg);
      options.push({ name, label: arg, value: VALUE_OPTIONS.has(name) ? takeNext(arg) : '' });
    } else {
      // Short options can be bundled, and a value can follow directly: -sXPOST
      for (let j = 1; j < arg.length; j++) {
        const label = '-' + arg[j];
        const name = SHORT_OPTIONS[arg[j]];
        if (!name || UNSUPPORTED.has(name)) throw new CurlImportError('unsupportedOption', label);
        if (VALUE_OPTIONS.has(name)) {
          options.push({ name, label, value: arg.slice(j + 1) || takeNext(label) });
          break;
        }
        options.push({ name, label, value: '' });
      }
    }
  }
  return { options, urls };
}

function base64(text: string): string {
  let binary = '';
  new TextEncoder().encode(text).forEach(byte => { binary += String.fromCharCode(byte); });
  return btoa(binary);
}

// Like curl, but the placeholder stays readable for the scanner to replace.
function encodeFormValue(text: string): string {
  return text.split(PROMPT_PATTERN).map(encodeURIComponent).join(PROMPT_PLACEHOLDER);
}

/** curl's --data-urlencode forms: "content", "=content" and "name=content". */
function urlencodeData(value: string, label: string): string {
  const separator = value.search(/[=@]/);
  if (separator < 0) return encodeFormValue(value);
  if (value[separator] === '@') throw new CurlImportError('fileInput', label);
  const name = value.slice(0, separator);
  return (name && name + '=') + encodeFormValue(value.slice(separator + 1));
}

function appendQuery(url: string, query: string): string {
  if (!query) return url;
  const [base] = url.split('#', 1);
  if (!base.includes('?')) return base + '?' + query;
  return base + (/[?&]$/.test(base) ? '' : '&') + query;
}

function parseJson(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return undefined;
  }
}

function isJsonContainer(text: string): boolean {
  const parsed = parseJson(text);
  return typeof parsed === 'object' && parsed !== null;
}

/** Locate every string value in a valid JSON text, with its path. */
function jsonStringCandidates(text: string): (PromptCandidate & { key: string })[] {
  const found: (PromptCandidate & { key: string })[] = [];
  const stack: { array: boolean; index: number; key: string; path: string }[] = [];
  const tokens = /"(?:[^"\\]|\\.)*"|[{}[\],:]/g;
  let match: RegExpExecArray | null;
  let expectKey = false;

  while ((match = tokens.exec(text))) {
    const token = match[0];
    const top = stack[stack.length - 1];
    const path = !top ? '' : top.array ? `${top.path}[${top.index}]` : top.path + (top.path && '.') + top.key;
    // Items of an array are named after the array: {"input": ["hi"]}
    const key = top?.key ?? '';

    if (token === '{' || token === '[') {
      stack.push({ array: token === '[', index: 0, key, path });
      expectKey = token === '{';
    } else if (token === '}' || token === ']') {
      stack.pop();
      expectKey = false;
    } else if (token === ',') {
      if (top.array) top.index++;
      expectKey = !top.array;
    } else if (token === ':') {
      expectKey = false;
    } else if (expectKey) {
      top.key = JSON.parse(token);
    } else {
      found.push({
        id: `body:${match.index}`, target: 'body', label: path, key, value: JSON.parse(token),
        start: match.index + 1, end: match.index + token.length - 1,
      });
    }
  }
  return found;
}

/** Locate the values of "a=1&b=2" text that starts at the given offset. */
function pairCandidates(text: string, offset: number, target: 'url' | 'body') {
  const found: (PromptCandidate & { key: string })[] = [];
  const decode = (raw: string) => {
    try {
      return decodeURIComponent(raw.replace(/\+/g, ' '));
    } catch {
      return raw;
    }
  };
  let start = offset;
  for (const pair of text.slice(offset).split('&')) {
    const equals = pair.indexOf('=');
    if (equals > 0) {
      const key = decode(pair.slice(0, equals));
      found.push({
        id: `${target}:${start}`, target, label: target === 'url' ? `?${key}` : key, key,
        value: decode(pair.slice(equals + 1)), start: start + equals + 1, end: start + pair.length,
      });
    }
    start += pair.length + 1;
  }
  return found;
}

function findCandidates(url: string, body: string, contentType: string) {
  const query = url.indexOf('?');
  const inUrl = query < 0 ? [] : pairCandidates(url, query + 1, 'url');
  if (!body) return inUrl;
  if (isJsonContainer(body)) return [...jsonStringCandidates(body), ...inUrl];
  if (contentType.includes(FORM_TYPE)) return [...pairCandidates(body, 0, 'body'), ...inUrl];
  // Only plain text is likely to be the message itself; XML and the like are not.
  const key = contentType.includes('text/plain') ? 'prompt' : '';
  return [
    { id: 'body:0', target: 'body' as const, label: '', key, value: body, start: 0, end: body.length },
    ...inUrl,
  ];
}

function suggest(candidates: (PromptCandidate & { key: string })[]): string | undefined {
  let best: { id: string; rank: number } | undefined;
  for (const { id, key, target } of candidates) {
    const keyRank = PROMPT_KEYS.findIndex(group => group.includes(key.toLowerCase()));
    if (keyRank < 0) continue;
    const rank = keyRank + (target === 'url' ? PROMPT_KEYS.length : 0);
    // On a tie the later one wins: in a chat history that is the user's last message.
    if (!best || rank <= best.rank) best = { id, rank };
  }
  return best?.id;
}

export function parseCurl(input: string): CurlImportResult {
  let command = input.replace(/\r\n/g, '\n').trim().replace(/^[$>]\s+/, '');
  // cmd.exe quotes as ^" and continues lines with ^; neither occurs in bash output.
  if (/^curl(?:\.exe)?\s/i.test(command) && /\s\^["\n]/.test(command)) command = unescapeCmd(command);

  const { args, variables, trailing } = splitCommand(command);
  if (!/^(?:.*[\\/])?curl(?:\.exe)?$/i.test(args[0] ?? '')) throw new CurlImportError('notCurl');

  const { options, urls } = parseOptions(args.slice(1));
  const warnings: CurlImportWarning[] = [];
  const warn = (code: CurlImportWarningCode, detail = '') => {
    if (!warnings.some(w => w.code === code && w.detail === detail)) warnings.push({ code, detail });
  };

  const headers = new Map<string, [string, string]>();
  const removedHeaders = new Set<string>();
  const data: string[] = [];
  const queries: string[] = [];
  const cookies: string[] = [];
  let method = '';
  let useGet = false;
  let isJson = false;
  let timeoutMs: number | undefined;

  const setDefaultHeader = (name: string, value: string) => {
    const key = name.toLowerCase();
    if (!headers.has(key) && !removedHeaders.has(key)) headers.set(key, [name, value]);
  };
  const defaults: [string, string][] = [];

  for (const { name, label, value } of options) {
    switch (name) {
      case 'request':
        method = value.toUpperCase();
        break;
      case 'get':
        useGet = true;
        break;
      case 'head':
        throw new CurlImportError('unsupportedMethod', 'HEAD');
      case 'url':
        urls.push(value);
        break;
      case 'url-query':
        queries.push(value.startsWith('+') ? value.slice(1) : urlencodeData(value, label));
        break;
      case 'header': {
        if (value.startsWith('@')) throw new CurlImportError('fileInput', label);
        // "Name;" sends an empty header, "Name:" removes one curl would add.
        const [, rawName, separator, rawValue] = /^(:?[^:;]*)([:;]?)([\s\S]*)$/.exec(value)!;
        const headerName = rawName.trim();
        const key = headerName.toLowerCase();
        const headerValue = rawValue.trim();
        if (!headerName || !separator) break;
        if (headerName.startsWith(':') || CLIENT_MANAGED_HEADERS.has(key)) {
          warn('droppedHeader', headerName);
        } else if (separator === ':' && !headerValue) {
          removedHeaders.add(key);
        } else {
          // The scanner only recognizes this name in its usual spellings.
          headers.set(key, [key === 'content-type' ? 'Content-Type' : headerName, headerValue]);
        }
        break;
      }
      case 'json':
        isJson = true;
      // falls through
      case 'data':
      case 'data-ascii':
      case 'data-binary':
        if (value.startsWith('@')) throw new CurlImportError('fileInput', label);
        data.push(value);
        break;
      case 'data-raw':
        data.push(value);
        break;
      case 'data-urlencode':
        data.push(urlencodeData(value, label));
        break;
      case 'user':
        defaults.push(['Authorization', 'Basic ' + base64(value)]);
        break;
      case 'oauth2-bearer':
        defaults.push(['Authorization', 'Bearer ' + value]);
        break;
      case 'cookie':
        // Without "=" curl reads the value as the name of a cookie file.
        if (!value.includes('=')) throw new CurlImportError('fileInput', label);
        cookies.push(value);
        break;
      case 'user-agent':
        defaults.push(['User-Agent', value]);
        break;
      case 'referer':
        defaults.push(['Referer', value]);
        break;
      case 'max-time': {
        const seconds = Number(value);
        if (seconds > 0) {
          timeoutMs = Math.min(Math.max(Math.round(seconds * 1000), MIN_TIMEOUT_MS), MAX_TIMEOUT_MS);
        }
        break;
      }
      default:
        if (REPORTED_FLAGS.has(name) || REPORTED_WITH_VALUE.has(name)) warn('ignoredOption', label);
    }
  }

  if (urls.length === 0) throw new CurlImportError('missingUrl');
  if (urls.length > 1) throw new CurlImportError('multipleUrls');

  let body = data.join(isJson ? '' : '&');
  let url = urls[0].trim();
  if (!/^[a-z][a-z\d+.-]*:\/\//i.test(url)) url = 'http://' + url;
  for (const query of queries) url = appendQuery(url, query);
  if (useGet) {
    url = appendQuery(url, body);
    body = '';
  }
  if (!/^https?:\/\//i.test(url) || !isValidUrl(url)) throw new CurlImportError('invalidUrl');

  method = method || (data.length > 0 && !useGet ? 'POST' : 'GET');
  if (!SUPPORTED_METHODS.includes(method)) throw new CurlImportError('unsupportedMethod', method);

  if (cookies.length) defaults.push(['Cookie', cookies.join('; ')]);
  if (body) {
    // curl labels -d data as a form even when it is JSON, which API servers
    // tolerate; state the real type so the scanner encodes the prompt correctly.
    setDefaultHeader('Content-Type', isJson || isJsonContainer(body) ? 'application/json' : FORM_TYPE);
    if (isJson) setDefaultHeader('Accept', 'application/json');
  }
  defaults.forEach(([name, value]) => setDefaultHeader(name, value));

  [...new Set(variables)].forEach(name => warn('shellVariable', name));
  if (trailing) warn('trailingInput');

  const contentType = (headers.get('content-type')?.[1] ?? '').toLowerCase();
  const candidates = findCandidates(url, body, contentType);
  const hasPrompt = PROMPT_PATTERN.test(url) || PROMPT_PATTERN.test(body);
  return {
    url, method, body, timeoutMs, hasPrompt, warnings,
    headers: Object.fromEntries(headers.values()),
    candidates: candidates.map(({ id, target, label, value, start, end }) => ({ id, target, label, value, start, end })),
    suggestedId: hasPrompt ? undefined : suggest(candidates),
  };
}

function isValidUrl(url: string): boolean {
  try {
    return Boolean(new URL(url).hostname);
  } catch {
    return false;
  }
}

/** Convert a parsed command into form values, with the prompt in the chosen place. */
export function toHttpAgentFields(result: CurlImportResult, candidateId?: string): HttpAgentFields {
  const candidate = result.candidates.find(c => c.id === candidateId);
  const place = (target: 'url' | 'body') => {
    const text = result[target];
    return candidate?.target === target
      ? text.slice(0, candidate.start) + PROMPT_PLACEHOLDER + text.slice(candidate.end)
      : text;
  };
  return {
    url: place('url'),
    method: result.method,
    headers: JSON.stringify(result.headers, null, 2),
    body: place('body'),
    ...(result.timeoutMs === undefined ? {} : { timeout_ms: result.timeoutMs }),
  };
}
