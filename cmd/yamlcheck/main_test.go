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

package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Tencent/AI-Infra-Guard/common/fingerprints/parser"
)

func TestFindCaseInsensitivePathCollisions(t *testing.T) {
	tests := []struct {
		name  string
		paths []string
		want  [][]string
	}{
		{
			name: "detects directory case difference",
			paths: []string{
				filepath.Join("data", "vuln", "dify", "CVE-2026-41947.yaml"),
				filepath.Join("data", "vuln", "Dify", "CVE-2026-41947.yaml"),
			},
			want: [][]string{{
				"data/vuln/Dify/CVE-2026-41947.yaml",
				"data/vuln/dify/CVE-2026-41947.yaml",
			}},
		},
		{
			name: "sorts groups and variants deterministically",
			paths: []string{
				filepath.Join("data", "vuln", "Zeta", "rule.yaml"),
				filepath.Join("data", "vuln", "LITELLM", "rule.yaml"),
				filepath.Join("data", "vuln", "zeta", "rule.yaml"),
				filepath.Join("data", "vuln", "litellm", "rule.yaml"),
				filepath.Join("data", "vuln", "LiteLLM", "rule.yaml"),
			},
			want: [][]string{
				{
					"data/vuln/LITELLM/rule.yaml",
					"data/vuln/LiteLLM/rule.yaml",
					"data/vuln/litellm/rule.yaml",
				},
				{
					"data/vuln/Zeta/rule.yaml",
					"data/vuln/zeta/rule.yaml",
				},
			},
		},
		{
			name: "ignores duplicate occurrences of an exact path",
			paths: []string{
				filepath.Join("data", "vuln", "dify", "rule.yaml"),
				filepath.Join("data", "vuln", "dify", "rule.yaml"),
			},
		},
		{
			name: "does not combine distinct roots",
			paths: []string{
				filepath.Join("data", "vuln", "dify", "rule.yaml"),
				filepath.Join("data", "vuln_en", "dify", "rule.yaml"),
			},
		},
		{
			name: "does not combine different filenames",
			paths: []string{
				filepath.Join("data", "vuln", "dify", "CVE-2026-41947.yaml"),
				filepath.Join("data", "vuln", "Dify", "CVE-2026-41949.yaml"),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := findCaseInsensitivePathCollisions(tt.paths)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("findCaseInsensitivePathCollisions() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestCategorizeFile(t *testing.T) {
	tests := []struct {
		name string
		path string
		want string
	}{
		{"mcp rule", filepath.Join("data", "mcp", "mcp_insecure_tls.yaml"), "mcp"},
		{"mcp rule relative root", "data/mcp/mcp_oauth_token_handling.yaml", "mcp"},
		{"fingerprint", filepath.Join("data", "fingerprints", "anythingllm.yaml"), "fingerprint"},
		{"vuln", filepath.Join("data", "vuln", "dify", "CVE-2026-41947.yaml"), "vuln"},
		{"unrelated", filepath.Join("docs", "design.yaml"), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := categorizeFile(tt.path); got != tt.want {
				t.Fatalf("categorizeFile(%q) = %q, want %q", tt.path, got, tt.want)
			}
		})
	}
}

func TestIsValidSeverity(t *testing.T) {
	tests := []struct {
		name     string
		severity string
		want     bool
	}{
		{"english low", "low", true},
		{"english medium", "MEDIUM", true},
		{"english high", "High", true},
		{"english critical", "critical", true},
		{"english info", "info", true},
		{"chinese 低", "低", true},
		{"chinese 中", "中", true},
		{"chinese 中等", "中等", true},
		{"chinese 高", "高", true},
		{"chinese 中危", "中危", true},
		{"chinese 高危", "高危", true},
		{"chinese 严重", "严重", true},
		{"chinese 危急", "危急", true},
		{"unknown", "UNKNOWN", true},
		{"empty", "", true},
		{"invalid value", "bogus", false},
		{"invalid chinese", "非常高", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isValidSeverity(tt.severity); got != tt.want {
				t.Errorf("isValidSeverity(%q) = %v, want %v", tt.severity, got, tt.want)
			}
		})
	}
}

func TestValidateVersionExtractors(t *testing.T) {
	const header = `info:
  name: test
  author: test
  severity: info
http:
  - method: GET
    path: /
    matchers:
      - body="test"
version:
`
	tests := []struct {
		name    string
		version string
		wantErr string
	}{
		{
			name: "valid body extractor",
			version: `  - method: GET
    path: /version
    extractor:
      part: body
      group: 1
      regex: '"version":"([0-9.]+)"'
`,
		},
		{
			name: "valid header extractor",
			version: `  - method: GET
    path: /
    extractor:
      part: header
      group: 1
      regex: 'X-Version:\s*([0-9.]+)'
`,
		},
		{
			name: "versionrange without extractor",
			version: `  - method: GET
    path: /v2
    matchers:
      - body="v2"
    versionrange: '>=2.0.0,<3.0.0'
`,
		},
		{
			name: "misspelt regex key is ignored by the decoder",
			version: `  - method: GET
    path: /openapi.json
    extractor:
      body_regex: '"version"\s*:\s*"([0-9]+\.[0-9]+\.[0-9]+)"'
`,
			wantErr: "no 'regex'",
		},
		{
			name: "regex that does not compile",
			version: `  - method: GET
    path: /version
    extractor:
      part: body
      group: 1
      regex: '"version":"([0-9.]+"'
`,
			wantErr: "invalid extractor regex",
		},
		{
			name: "missing group",
			version: `  - method: GET
    path: /version
    extractor:
      part: body
      regex: '"version":"([0-9.]+)"'
`,
			wantErr: "'group' must be an integer",
		},
		{
			name: "unknown part",
			version: `  - method: GET
    path: /version
    extractor:
      part: headers
      group: 1
      regex: 'X-Version:\s*([0-9.]+)'
`,
			wantErr: "'part' must be",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fp, err := parser.InitFingerPrintFromData([]byte(header + tt.version))
			if err != nil {
				t.Fatalf("InitFingerPrintFromData() error = %v", err)
			}
			err = validateVersionExtractors(fp)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("validateVersionExtractors() error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("validateVersionExtractors() error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

// TestBundledFingerprintVersionExtractors keeps the shipped fingerprints in line
// with what preload.EvalFpVersion can run.
func TestBundledFingerprintVersionExtractors(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "data", "fingerprints", "*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no bundled fingerprints found")
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		fp, err := parser.InitFingerPrintFromData(data)
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if err := validateVersionExtractors(fp); err != nil {
			t.Errorf("%s: %v", file, err)
		}
	}
}
