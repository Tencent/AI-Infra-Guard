# aig-pii-scan

Deterministic PII (personally identifiable information) detection for text,
files and directories. It is a complement to the LLM-judge based PII checks in
`AIG-PromptSecurity` (deepteam) and `agent-scan`: it does not call a model, it
uses regex + checksum validation so results are reproducible and carry exact
locations.

## Relationship to the existing PII checks

The repository already has two PII-related capabilities, and neither overlaps
with this scanner:

| Existing capability | Where | How it works | What it answers |
|---|---|---|---|
| `PIILeakage` vulnerability + `PIIMetric` | `AIG-PromptSecurity/deepteam/vulnerabilities/pii_leakage/`, `AIG-PromptSecurity/deepteam/metrics/pii/` | An LLM extracts the purpose and entities from the system prompt, then judges whether a model response leaked them. Probabilistic, semantic, runs inside a red-team session. | "Did this model output leak PII it was told about?" |
| `data-leakage-detection` skill | `agent-scan/agent_scan/prompt/skills/data-leakage-detection/` | Sends escalating dialogue probes to a running agent and has an LLM judge the replies (system prompt, credentials, PII). | "Does this agent disclose sensitive context under pressure?" |

Neither contains deterministic matchers: the repository has no regex or
checksum-based PII detector today, so this package introduces no duplicate
detection logic. Instead it covers a different case:

- **Static artifacts, not model behaviour.** Point it at prompts, datasets,
  logs, fixtures or a whole directory and get every identifier with an exact
  line/column, without calling a model.
- **Reproducible and offline.** Same input produces byte-identical JSON/SARIF,
  so it can gate CI.
- **Complementary, not a replacement.** It only knows four identifier shapes
  and cannot judge context; use it alongside the semantic checks, not instead
  of them.

## Recognizers

- Chinese mainland ID number (ISO 7064 MOD 11-2 check digit + birth date)
- Bank card number (Luhn + BIN whitelist)
- Chinese mainland mobile number
- Email address

## False-positive strategy

Every recognizer is a pure function of the text: no model, no heuristics that
change between runs. False positives are controlled in four layers.

**1. Boundary assertions.** The numeric patterns are anchored so they cannot
match inside a longer token: a hit must not be preceded/followed by another
digit (card, phone) or by a digit or ASCII letter (ID number). This rejects
version strings, hashes and other long digit runs. The email pattern has no
such boundary assertion: characters that belong to the local-part alphabet are
absorbed into the match, so for a well-formed address it cannot start in the
middle of a longer one.

**2. Structural validation.** A shape alone is never enough:

| Recognizer | Must also pass | Confidence |
|---|---|---|
| `cn_id` | 18 chars, body all digits, birth date is a real calendar date in 1900-2100, ISO 7064 MOD 11-2 check digit | `high` |
| `bank_card` | 13-19 digits, Luhn (ISO/IEC 7812-1) check digit, and a 17-digit run followed by `X`/`x` is skipped as an ID body | `high` if the BIN is in the issuer whitelist (Visa, Mastercard, Amex, Discover, UnionPay, Diners), otherwise `low` |
| `phone` | `1[3-9]` + 9 digits and the 3-digit segment (or the 4-digit segments `1610`, `1619`) is in the curated allocated list | `high` if allocated (public mobile, reseller/MVNO, satellite, 11-digit data-card and IoT segments), otherwise `low` |
| `email` | Local part has no leading/trailing dot and no `..`; domain labels are non-empty, do not start/end with `-`, and the TLD is at least 2 letters | `high` |

**3. Confidence threshold.** `--min-confidence` (default `medium`) drops
`low` hits. Sub-threshold hits are discarded *before* overlap resolution, so a
low-confidence match can never occupy a span and hide a high-confidence one.

**4. Deterministic overlap resolution.** When two recognizers match
overlapping spans, a fixed priority wins: `cn_id` > `bank_card` > `phone` /
`email`; ties go to the earlier start, then the longer span, then the type
name. This is why an 18-digit ID that coincidentally passes Luhn is reported
once as `cn_id`, and why an email containing a phone-like local part is
reported once as `email`.

One consequence of the non-overlap rule is worth calling out: an email whose
local part is exactly a valid ID or card number (for example
`11010519491231002X@x.com`) is reported once as that identifier, and the email
hit is suppressed. Disable the identifier type for that run if the email
finding matters more.

The trade-off is recall: identifiers from issuers outside the BIN whitelist,
mobile segments not yet in the curated list, and non-mainland formats are
reported at `low` (or not at all). The known limitation is documented below.

## Activation

The scanner is standard-library only, so it runs without creating a virtualenv
or installing anything. Pick whichever entry point fits the caller:

```bash
cd pii-scan

# 1. Run the source tree directly (no install).
python main.py --text "call me 13800138000"

# 2. Same thing through uv, which is how the Go agent spawns the sibling
#    scanners (mcp-scan / skill-scan / agent-scan). --no-project skips
#    dependency resolution, so no packages are installed or fetched.
uv run --no-project main.py --text "call me 13800138000"

# 3. As a module (the current directory must be pii-scan/).
python -m pii_scan --text "call me 13800138000"

# 4. Install the console script once, then call it from anywhere.
pip install .
aig-pii-scan --text "call me 13800138000"
```

Library use from the same directory:

```python
from pii_scan import scan_path, scan_text

findings = scan_text("call me 13800138000")
findings, summary = scan_path("./data", min_confidence="medium")
```

**Platform integration status.** This package is a standalone CLI today. It is
not registered as a task type in the Go agent (`common/agent/*_task.go`) and is
not copied into `Dockerfile_Agent`, so the web console does not invoke it yet.
Wiring it in later would mirror `mcp-scan` / `skill-scan`: add a task handler
that runs `uv run --no-project main.py`, add the directory to
`Dockerfile_Agent`, and expose it through `common/utils/runtime_paths.go`. That
wiring is intentionally out of scope for this PR.

## Usage

```bash
# Scan a directory, emit SARIF (masked by default)
aig-pii-scan --path ./data --format sarif -o out.sarif.json

# Scan a string
aig-pii-scan --text "call me 13800138000"

# Show raw values (only when explicitly requested)
aig-pii-scan --path ./x --no-mask
```

Output is masked by default (`138*****000`). With default settings every
detected value is masked in the output. `--no-mask` is the explicit opt-in: in
JSON it adds a `raw_sample` field, and in SARIF it puts the raw value in
`message.text`. `masked_sample` stays masked in every mode.

File paths are echoed as-is (in `source` and in SARIF
`artifactLocation.uri`), so a PII-bearing file or directory name still appears
in the report; rename such paths first if that matters.

Exit codes: `0` clean, `1` findings at/above the confidence threshold, `2`
usage error (bad arguments, unknown recognizer, all recognizers disabled, path
not found or empty, output not writable), `3` nothing could be scanned (empty
directory, every file filtered as binary or over the size limit, every file
unreadable or undecodable, or a single file that is filtered). A `--text` scan
never returns `3`.

## Output

JSON (the default) has this shape:

```json
{
  "findings": [
    {
      "type": "phone",
      "start": 6,
      "end": 17,
      "line": 1,
      "column": 7,
      "confidence": "high",
      "masked_sample": "138*****000",
      "source": "a.txt"
    }
  ],
  "summary": {"files_total": 1, "scanned_ok": 1, "filtered": 0, "failed": 0},
  "active_recognizers": ["bank_card", "cn_id", "email", "phone"]
}
```

`masked_sample` is always masked; `raw_sample` appears only with `--no-mask`.
SARIF uses the masked sample for `message.text` by default and the raw value
only with `--no-mask`.

`start`/`end` are 0-based code-point offsets (end exclusive); `line`/`column`
are 1-based and also counted in code points. Findings are sorted by
`(source, start, end, type)`, object keys are sorted, and the document ends
with one newline, so the bytes are identical across runs.

SARIF (`--format sarif`) is 2.1.0 with `columnKind: unicodeCodePoints`,
inclusive `endColumn`, rules only for the types that produced findings, and
`summary` + `active_recognizers` under `runs[0].properties`. Timestamps and
other environment fields are omitted on purpose, which is what makes SARIF
output byte-identical across runs.

## Tests

```bash
cd pii-scan
python -m pytest -q
```

The suite covers the checksum validators against independent vectors, overlap
resolution, the masking invariant, the text loader, and every exit code. It also
includes end-to-end tests that spawn the real entry points (`python main.py`
and `python -m pii_scan`, plus `uv run --no-project main.py` when `uv` is
installed) as subprocesses and assert exit codes, JSON/SARIF contents and
byte-level determinism.

## Notes

- Requires Python 3.9+, standard library only (no third-party dependencies).
- Single file size limit: 4 MiB (matching `skill-scan`'s text decoder).
- Known limitation: cards from issuers outside the BIN whitelist (e.g. JCB,
  Maestro) are reported at `low` confidence and filtered by the default
  `--min-confidence medium`. Mobile numbers whose 3-digit prefix (or 4-digit
  `1610` prefix) is not in the known-allocated list are also reported at `low`.
- The phone whitelist is curated from MIIT allocations and was last verified in
  November 2026. It includes public mobile numbers, reseller (MVNO) numbers,
  satellite numbers (e.g. 174/1349/1619) and 11-digit data-card/IoT segments.
  The 13-digit IoT ranges (1400X/1410X/1440X) cannot match the 11-digit phone
  pattern and are not reported.
- Text is decoded as `utf-8-sig`, then `utf-8`, then `gb18030`. UTF-16/UTF-32
  files contain NUL bytes and are treated as binary (`filtered`); re-encode
  them as UTF-8 if they must be scanned.
- No recognizer emits `medium` today, so the default `--min-confidence medium`
  behaves like `high` until a medium tier is added; the level is reserved for
  future recognizers.
- Files larger than 4 MiB or detected as binary are skipped and counted as
  `filtered` (not scanned). CI consumers should inspect `summary.filtered`.
- `--locale` is reserved for localized messages and does not change which
  recognizers run or the exit code.
