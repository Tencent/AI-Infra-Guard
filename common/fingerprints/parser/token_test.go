// Copyright (c) 2024-2026 Tencent Zhuque Lab. All rights reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// Requirement: Any integration or derivative work must explicitly attribute
// Tencent Zhuque Lab (https://github.com/Tencent/AI-Infra-Guard) in its
// documentation or user interface, as detailed in the NOTICE file.

package parser

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseTokens(t *testing.T) {
	for _, s := range []string{
		`body="href=\"http://www.thinkphp.cn\">thinkphp</a>" || body="thinkphp_show_page_trace" || icon="f49c4a4bde1eec6c0b80c2277c76e3dbs"`,
		"body~=\"(<center><strong>EZCMS ([\\d\\.]+) )\"",
	} {
		tokens, err := ParseTokens(s)
		if err != nil {
			t.Fatal(err)
		}
		t.Log(tokens)
	}
}

func TestParseTokensInvalidOperator(t *testing.T) {
	for _, s := range []string{
		`body~~"test operator"`,
		`body~!"test operator"`,
	} {
		tokens, err := ParseTokens(s)
		if err == nil {
			t.Log(tokens)
			t.Fatal("expect error, but got nil")
		} else {
			t.Logf("parse token `%s` error: %s", s, err)
		}
	}
}

func TestParseStrangeTokens(t *testing.T) {
	for _, s := range []string{
		`"\`,
		`"abc\`,
		`"abc\"`,
		`"abc\""`,
	} {
		tokens, err := ParseTokens(s)
		if err == nil {
			t.Log(tokens)
		} else {
			t.Logf("parse token `%s` error: %v", s, err)
		}
	}
}

func TestParseAdvisorTokens2(t *testing.T) {
	s := "version >= \"1.0.0\" || version < \"2.0.0\" || version == \"3.0.0\""
	tokens, err := ParseAdvisorTokens(s)
	if err != nil {
		t.Fatal(err)
	}
	t.Log(tokens)
}

func TestParseQuotedTextEscapes(t *testing.T) {
	tests := []struct {
		name string
		rule string
		want string
	}{
		{
			name: "escaped double quotes",
			rule: `body="\"mcpServers\""`,
			want: `"mcpServers"`,
		},
		{
			name: "escaped backslash inside literal",
			rule: `body="a\\b"`,
			want: `a\b`,
		},
		{
			name: "escaped trailing backslash before closing quote",
			rule: `body="abc\\"`,
			want: `abc\`,
		},
		{
			name: "non-regex operator keeps legacy unescape behavior",
			rule: `body="sample\/text"`,
			want: `sample/text`,
		},
		{
			name: "non-regex not-equal operator keeps legacy unescape behavior",
			rule: `body!="sample\/text"`,
			want: `sample/text`,
		},
		{
			name: "single-escaped regex with spaces around operator",
			rule: `body ~= "^\s*\{"`,
			want: `^\s*\{`,
		},
		{
			name: "single-escaped regex whitespace and brace",
			rule: `body~="^\s*\{"`,
			want: `^\s*\{`,
		},
		{
			name: "single-escaped regex character class and dot",
			rule: `body~="(<center><strong>EZCMS ([\d\.]+) )"`,
			want: `(<center><strong>EZCMS ([\d\.]+) )`,
		},
		{
			name: "single-escaped env key regex",
			rule: `body~="(OPENAI_API_KEY|GEMINI_API_KEY)\s*=\s*[A-Za-z0-9_\-]{16,}"`,
			want: `(OPENAI_API_KEY|GEMINI_API_KEY)\s*=\s*[A-Za-z0-9_\-]{16,}`,
		},
		{
			name: "double-escaped regex remains compatible",
			rule: `body~="^\\s*\\{"`,
			want: `^\s*\{`,
		},
		{
			name: "mixed escaped quotes and regex escapes",
			rule: `body~="\"key\"\s*:\s*\"[a-z]+\""`,
			want: `"key"\s*:\s*"[a-z]+"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tokens, err := ParseTokens(tc.rule)
			if err != nil {
				t.Fatalf("ParseTokens(%s) unexpected error: %v", tc.rule, err)
			}
			if len(tokens) != 3 {
				t.Fatalf("ParseTokens(%s) got %d tokens (%v), want 3", tc.rule, len(tokens), tokens)
			}
			if tokens[2].name != tokenText || tokens[2].content != tc.want {
				t.Fatalf("ParseTokens(%s) text token = (%q, %q), want (%q, %q)",
					tc.rule, tokens[2].name, tokens[2].content, tokenText, tc.want)
			}
		})
	}

	for _, invalid := range []string{`body="abc\`, `body="abc\"`, `body~="abc\`, `body~="abc\"`} {
		if _, err := ParseTokens(invalid); err == nil {
			t.Fatalf("ParseTokens(%s) expected error, got nil", invalid)
		}
	}
}

func TestShippedAIAgentConfigRegexMatchers(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "data", "fingerprints", "ai-agent-config.yaml"))
	if err != nil {
		t.Fatalf("read ai-agent-config.yaml: %v", err)
	}
	fp, err := InitFingerPrintFromData(data)
	if err != nil {
		t.Fatalf("InitFingerPrintFromData(ai-agent-config.yaml): %v", err)
	}

	ruleByPath := make(map[string][]*Rule, len(fp.Http))
	for _, h := range fp.Http {
		ruleByPath[h.Path] = append(ruleByPath[h.Path], h.GetDsl()...)
	}

	evalPath := func(t *testing.T, path, body string) bool {
		t.Helper()
		dsls, ok := ruleByPath[path]
		if !ok || len(dsls) == 0 {
			t.Fatalf("missing compiled matcher for path %q", path)
		}
		cfg := &Config{Body: body}
		for _, dsl := range dsls {
			if dsl.Eval(cfg) {
				return true
			}
		}
		return false
	}

	cases := []struct {
		name string
		path string
		body string
		want bool
	}{
		{
			name: "claude config with leading whitespace and newline",
			path: "/claude_desktop_config.json",
			body: "\n  {\n  \"mcpServers\": {}\n}\n",
			want: true,
		},
		{
			name: "claude config without leading whitespace",
			path: "/claude_desktop_config.json",
			body: `{"mcpServers": {}}`,
			want: true,
		},
		{
			name: "claude config rejects leading literal s before brace",
			path: "/claude_desktop_config.json",
			body: `sss{"mcpServers": {}}`,
			want: false,
		},
		{
			name: "env file with spaces around equals",
			path: "/.env",
			body: "OPENAI_API_KEY = dummy_key_0123456789abcdef\n",
			want: true,
		},
		{
			name: "env file without spaces around equals",
			path: "/.env",
			body: "GEMINI_API_KEY=dummy_key_0123456789abcdef\n",
			want: true,
		},
		{
			name: "env file rejects literal s around equals",
			path: "/.env",
			body: "OPENAI_API_KEYs=s1234567890abcdef\n",
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := evalPath(t, tc.path, tc.body); got != tc.want {
				t.Fatalf("%s (%s): got %v, want %v", tc.name, tc.path, got, tc.want)
			}
		})
	}
}

func TestNonRegexEscapesBackwardCompatibility(t *testing.T) {
	cases := []struct {
		name string
		rule string
		body string
		want bool
	}{
		{
			name: "contains unescapes slash in custom rule",
			rule: `body="sample\/text"`,
			body: "prefix sample/text suffix",
			want: true,
		},
		{
			name: "full equal unescapes slash in custom rule",
			rule: `body=="sample\/text"`,
			body: "sample/text",
			want: true,
		},
		{
			name: "not equal unescapes slash in custom rule",
			rule: `body!="sample\/text"`,
			body: "sample/text",
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dsl, err := transfromRule(tc.rule)
			if err != nil {
				t.Fatalf("transfromRule(%s): %v", tc.rule, err)
			}
			if got := dsl.Eval(&Config{Body: tc.body}); got != tc.want {
				t.Fatalf("rule %s against %q: got %v, want %v", tc.rule, tc.body, got, tc.want)
			}
		})
	}
}
