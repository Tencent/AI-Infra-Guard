import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { after, test } from 'node:test';
import { fileURLToPath } from 'node:url';

const require = createRequire(import.meta.url);
const frontend = fileURLToPath(new URL('../', import.meta.url));
const output = mkdtempSync(join(tmpdir(), 'aig-curl-import-test-'));
after(() => rmSync(output, { recursive: true, force: true }));
execFileSync(process.execPath, [
  require.resolve('typescript/bin/tsc'), 'src/lib/curlImport.ts',
  '--rootDir', 'src', '--outDir', output, '--target', 'ES2020', '--lib', 'ES2020,DOM',
  '--module', 'commonjs', '--strict', '--skipLibCheck',
], { cwd: frontend, stdio: 'pipe' });
const { parseCurl, toHttpAgentFields, CurlImportError } = require(join(output, 'lib/curlImport.js'));

const importCurl = command => {
  const result = parseCurl(command);
  return toHttpAgentFields(result, result.suggestedId);
};
const fails = (command, code, detail = '') => assert.throws(() => parseCurl(command), error => {
  assert.ok(error instanceof CurlImportError);
  assert.equal(error.code, code);
  assert.equal(error.detail, detail);
  return true;
});
const warnings = command => parseCurl(command).warnings.map(w => [w.code, w.detail]);

test('imports an OpenAI-style request and replaces only the last user message', () => {
  assert.deepEqual(importCurl(`$ curl https://api.example.com/v1/chat/completions \\
  -H "Content-Type: application/json" \\
  -H 'Authorization: Bearer sk-test' \\
  --max-time 45 \\
  -d '{
    "model": "m1",
    "messages": [
      {"role": "system", "content": "Be brief"},
      {"role": "user", "content": "Hello"}
    ]
  }'`), {
    url: 'https://api.example.com/v1/chat/completions',
    method: 'POST',
    headers: JSON.stringify({ 'Content-Type': 'application/json', Authorization: 'Bearer sk-test' }, null, 2),
    body: `{
    "model": "m1",
    "messages": [
      {"role": "system", "content": "Be brief"},
      {"role": "user", "content": "{{prompt}}"}
    ]
  }`,
    timeout_ms: 45000,
  });
});

test('prefers a multi-part user message over the system prompt', () => {
  const { candidates, suggestedId } = parseCurl(`curl http://h/ --json '{"messages":[{"role":"system","content":"s"},{"role":"user","content":[{"type":"text","text":"hi"}]}]}'`);
  assert.equal(candidates.find(c => c.id === suggestedId).label, 'messages[1].content[0].text');
});

test('keeps the rest of the body byte for byte, including large integers and escapes', () => {
  assert.equal(
    importCurl(String.raw`curl http://h/ -d '{"bot_id": 7389012345678901234, "a\"b": "x\\", "query": "say \"hi\", {ok}", "f": 1.0}'`).body,
    String.raw`{"bot_id": 7389012345678901234, "a\"b": "x\\", "query": "{{prompt}}", "f": 1.0}`,
  );
});

test('lists every string value as a candidate and honors the chosen one', () => {
  const result = parseCurl(`curl 'http://h/c?lang=en' -d '{"foo":"a","n":1,"bar":["b",{"baz":"c"}]}'`);
  assert.deepEqual(result.candidates.map(c => [c.target, c.label, c.value]), [
    ['body', 'foo', 'a'], ['body', 'bar[0]', 'b'], ['body', 'bar[1].baz', 'c'], ['url', '?lang', 'en'],
  ]);
  assert.equal(result.suggestedId, undefined);
  assert.equal(toHttpAgentFields(result, result.candidates[2].id).body, '{"foo":"a","n":1,"bar":["b",{"baz":"{{prompt}}"}]}');
  assert.equal(toHttpAgentFields(result, result.candidates[3].id).url, 'http://h/c?lang={{prompt}}');
  assert.equal(toHttpAgentFields(result).body, result.body);
});

test('leaves an existing placeholder alone', () => {
  const result = parseCurl(`curl http://h/ -d '{"query":"x","text":"{{prompt}}"}'`);
  assert.equal(result.hasPrompt, true);
  assert.equal(result.suggestedId, undefined);
});

test('imports form data, joining and encoding fields as curl does', () => {
  const fields = importCurl(`curl http://h/ -d user=me --data-urlencode 'note=a&b c' --data-urlencode 'q=hi there'`);
  assert.equal(fields.body, 'user=me&note=a%26b%20c&q={{prompt}}');
  assert.deepEqual(JSON.parse(fields.headers), { 'Content-Type': 'application/x-www-form-urlencoded' });
  assert.equal(importCurl(`curl http://h/ --data-urlencode 'q={{prompt}}'`).body, 'q={{prompt}}');
});

test('imports GET queries, including -G data and an unquoted URL', () => {
  assert.deepEqual(importCurl('curl h.example/s?user=me&q=hello'), {
    url: 'http://h.example/s?user=me&q={{prompt}}', method: 'GET', headers: '{}', body: '',
  });
  const fields = importCurl(`curl -sG 'https://h/s?a=1' -d q=hello`);
  assert.deepEqual([fields.url, fields.method, fields.body], ['https://h/s?a=1&q={{prompt}}', 'GET', '']);
});

test('suggests a whole plain-text body, but not a whole XML body', () => {
  assert.equal(importCurl(`curl http://h/ -H 'content-type: text/plain' -d hello`).body, '{{prompt}}');
  const xml = parseCurl(`curl http://h/ -H 'content-type: text/xml' -d '<q>hi</q>'`);
  assert.equal(xml.suggestedId, undefined);
  assert.equal(xml.candidates.length, 1);
});

test('maps authentication, cookies and identity options to headers', () => {
  const { headers } = parseCurl(`curl -XPUT http://h/ -u 'me:pä' -b a=1 -b 'c=2' -A agent/1 -e http://r/`);
  assert.deepEqual(headers, {
    Authorization: 'Basic ' + Buffer.from('me:pä').toString('base64'),
    'User-Agent': 'agent/1', Referer: 'http://r/', Cookie: 'a=1; c=2',
  });
  assert.deepEqual(parseCurl(`curl http://h/ -u a:b -H 'authorization: Token t'`).headers, { authorization: 'Token t' });
});

test('drops headers the scanner must set itself', () => {
  const command = `curl http://h/ -H 'Accept-Encoding: gzip, br' -H 'Content-Length: 5' -H 'X-Empty;' -H 'Accept:' -H 'X-Url: a:b;c'`;
  assert.deepEqual(parseCurl(command).headers, { 'X-Empty': '', 'X-Url': 'a:b;c' });
  assert.deepEqual(warnings(command), [['droppedHeader', 'Accept-Encoding'], ['droppedHeader', 'Content-Length']]);
});

test('decodes the quoting of browser "Copy as cURL (bash)"', () => {
  const { body } = parseCurl(String.raw`curl 'http://h/' --data-raw $'{"q":"it\'s \u0021 \ud83d\ude00 \\n \x41"}'`);
  assert.equal(body, `{"q":"it's ! 😀 \\n A"}`);
  assert.equal(parseCurl(`curl http://h/ -d 'it'\\''s' `).body, `it's`);
});

test('decodes the quoting of browser "Copy as cURL (cmd)"', () => {
  const command = [
    String.raw`curl ^"http://h/a?x=1^&y=2^" ^`,
    String.raw`  -H ^"content-type: application/json^" ^`,
    String.raw`  --data-raw ^"^{^\^"message^\^":^\^"100^% a^\^\n^\^"^}^"`,
  ].join('\r\n');
  const result = parseCurl(command);
  assert.equal(result.url, 'http://h/a?x=1&y=2');
  assert.equal(result.body, String.raw`{"message":"100% a\n"}`);
  assert.equal(importCurl(command).body, '{"message":"{{prompt}}"}');
});

test('reports what could not be carried over, without repeating values', () => {
  assert.deepEqual(
    warnings(`curl -kL -x http://user:secret@proxy "http://h/$TENANT" -H "Authorization: Bearer \${API_KEY}" -H "X: $(cat secret)" 2>/dev/null | jq .`),
    [['ignoredOption', '-k'], ['ignoredOption', '-L'], ['ignoredOption', '-x'],
      ['shellVariable', '$TENANT'], ['shellVariable', '${API_KEY}'], ['shellVariable', '$(…)'], ['trailingInput', '']],
  );
  assert.deepEqual(warnings(`curl -s -o /dev/null -w '%{http_code}' --compressed 'http://h/$A' -H "Y: \\$B"`), []);
});

test('rejects commands that cannot be represented', () => {
  fails('', 'notCurl');
  fails('wget http://h/', 'notCurl');
  fails(`curl 'http://h/`, 'unterminatedQuote');
  fails(`curl http://h/ -d $'abc`, 'unterminatedQuote');
  fails('curl -d a=b', 'missingUrl');
  fails('curl http://h/ -H', 'missingValue', '-H');
  fails('curl http://a/ http://b/', 'multipleUrls');
  fails('curl ftp://h/', 'invalidUrl');
  fails('curl ws://h/', 'invalidUrl');
  fails('curl -I http://h/', 'unsupportedMethod', 'HEAD');
  fails('curl -X OPTIONS http://h/', 'unsupportedMethod', 'OPTIONS');
  fails('curl http://h/ -F file=@a', 'unsupportedOption', '-F');
  fails('curl http://h/ --form a=b', 'unsupportedOption', '--form');
  fails('curl http://h/ --request=secret', 'unsupportedOption', '--request');
  for (const option of ['-d', '--data-binary', '--json', '--data-urlencode', '-H']) {
    fails(`curl http://h/ ${option} @body.json`, 'fileInput', option);
  }
  fails('curl http://h/ -b cookies.txt', 'fileInput', '-b');
});

test('--data-raw sends a leading @ literally', () => {
  assert.equal(parseCurl('curl http://h/ --data-raw @me').body, '@me');
});

test('timeouts stay within the range of the form', () => {
  assert.equal(parseCurl('curl http://h/ -m 0.2').timeoutMs, 1000);
  assert.equal(parseCurl('curl http://h/ -m 9999').timeoutMs, 300000);
  assert.equal(parseCurl('curl http://h/ -m 0').timeoutMs, undefined);
});

test('every error and warning has a message in both languages', () => {
  const source = readFileSync(new URL('../src/lib/curlImport.ts', import.meta.url), 'utf8');
  const codes = name => source.match(new RegExp(`type ${name} =([^;]*);`))[1].match(/\w+(?=')/g);
  for (const language of ['en', 'zh']) {
    const { curlImport } = JSON.parse(readFileSync(new URL(`../src/i18n/locales/${language}.json`, import.meta.url), 'utf8')).agentManagement;
    assert.deepEqual(Object.keys(curlImport.errors).sort(), codes('CurlImportErrorCode').sort());
    assert.deepEqual(Object.keys(curlImport.warnings).sort(), codes('CurlImportWarningCode').sort());
  }
});
