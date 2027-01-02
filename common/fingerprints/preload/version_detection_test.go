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

package preload

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/Tencent/AI-Infra-Guard/common/fingerprints/parser"
	"github.com/Tencent/AI-Infra-Guard/pkg/httpx"
	"github.com/stretchr/testify/assert"
)

func newHTTPXForTest(t *testing.T) *httpx.HTTPX {
	t.Helper()
	httpOptions := &httpx.HTTPOptions{
		Timeout:          5 * time.Second,
		RetryMax:         1,
		FollowRedirects:  false,
		HTTPProxy:        "",
		Unsafe:           false,
		DefaultUserAgent: httpx.GetRandomUserAgent(),
		Dialer:           nil,
	}
	hp, err := httpx.NewHttpx(httpOptions)
	assert.NoError(t, err)
	return hp
}

func TestEvalFpVersionExact(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/exact" {
			w.Header().Set("X-Version", "1.2.3")
			_, _ = w.Write([]byte("ok"))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	data := `info:
  name: test
  author: test
  severity: info
  metadata:
    product: test
    vendor: test
version:
  - method: GET
    path: '/exact'
    extractor:
      part: header
      group: '1'
      regex: 'X-Version:\s*([0-9.]+)'
`
	fp, err := parser.InitFingerPrintFromData([]byte(data))
	assert.NoError(t, err)

	hp := newHTTPXForTest(t)
	version, err := EvalFpVersion(server.URL, hp, *fp)
	assert.NoError(t, err)
	assert.Equal(t, "1.2.3", version)
}

func TestEvalFpVersionFuzzyIntersection(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fuzzy1":
			_, _ = w.Write([]byte("range-one"))
		case "/fuzzy2":
			_, _ = w.Write([]byte("range-two"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	data := `info:
  name: test
  author: test
  severity: info
  metadata:
    product: test
    vendor: test
version:
  - method: GET
    path: '/fuzzy1'
    matchers:
      - body="range-one"
    versionrange: '>=1.0.0,<2.0.0'
  - method: GET
    path: '/fuzzy2'
    matchers:
      - body="range-two"
    versionrange: '>=1.5.0,<3.0.0'
`
	fp, err := parser.InitFingerPrintFromData([]byte(data))
	assert.NoError(t, err)

	hp := newHTTPXForTest(t)
	version, err := EvalFpVersion(server.URL, hp, *fp)
	assert.NoError(t, err)
	assert.Equal(t, ">=1.5.0,<2.0.0", version)
}

func TestEvalFpVersionFuzzyHashIntersection(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fuzzy1":
			_, _ = w.Write([]byte("range-one"))
		case "/fuzzy2":
			_, _ = w.Write([]byte("range-two"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	data := `info:
  name: test
  author: test
  severity: info
  metadata:
    product: test
    vendor: test
version:
  - method: GET
    path: '/fuzzy1'
    matchers:
      - hash=="012c14d354f49d6e682efaa1e8d3f1433ff7da7093b2b5964aac1302303f52b4"
    versionrange: '>=1.0.0,<2.0.0'
  - method: GET
    path: '/fuzzy2'
    matchers:
      - hash=="1773f6ec9285e9d638a94a19375353fa9c8c891c732d80a996724ed8017fe196"
    versionrange: '>=1.5.0,<3.0.0'
`
	fp, err := parser.InitFingerPrintFromData([]byte(data))
	assert.NoError(t, err)

	hp := newHTTPXForTest(t)
	version, err := EvalFpVersion(server.URL, hp, *fp)
	assert.NoError(t, err)
	assert.Equal(t, ">=1.5.0,<2.0.0", version)
}

func TestEvalFpVersionFuzzyNoMatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("no-match"))
	}))
	defer server.Close()

	data := `info:
  name: test
  author: test
  severity: info
  metadata:
    product: test
    vendor: test
version:
  - method: GET
    path: '/fuzzy'
    matchers:
      - body="another"
    versionrange: '>=1.0.0,<2.0.0'
`
	fp, err := parser.InitFingerPrintFromData([]byte(data))
	assert.NoError(t, err)

	hp := newHTTPXForTest(t)
	version, err := EvalFpVersion(server.URL, hp, *fp)
	assert.NoError(t, err)
	assert.Equal(t, "", version)
}

// TestEvalFpVersionBundledDynamo runs the shipped Dynamo fingerprint against an
// /openapi.json shaped like the one the Dynamo frontend serves (utoipa puts the
// crate version in info.version). Without a version every Dynamo CVE rule
// matches, whatever release is deployed.
func TestEvalFpVersionBundledDynamo(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/openapi.json" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"openapi":"3.2.0","info":{"title":"NVIDIA Dynamo OpenAI Frontend",` +
				`"description":"OpenAI-compatible HTTP API for NVIDIA Dynamo.","license":{"name":"Apache-2.0"},` +
				`"version":"1.2.0"},"paths":{}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	data, err := os.ReadFile("../../../data/fingerprints/dynamo.yaml")
	assert.NoError(t, err)
	fp, err := parser.InitFingerPrintFromData(data)
	assert.NoError(t, err)

	hp := newHTTPXForTest(t)
	version, err := EvalFpVersion(server.URL, hp, *fp)
	assert.NoError(t, err)
	assert.Equal(t, "1.2.0", version)
}

func TestBundledMindsDBZenMLPhoenixFingerprints(t *testing.T) {
	cases := []struct {
		file, name, path, body, wantVersion string
	}{
		{
			file:        "../../../data/fingerprints/mindsdb.yaml",
			name:        "mindsdb",
			path:        "/api/status",
			body:        `{"mindsdb_version":"25.9.1.1","environment":"local","auth":{"confirmed":false,"http_auth_enabled":true,"provider":"local"}}`,
			wantVersion: "25.9.1.1",
		},
		{
			file:        "../../../data/fingerprints/zenml.yaml",
			name:        "zenml",
			path:        "/api/v1/info",
			body:        `{"id":"f0989d58-4a1d-4d8e-9b67-111111111111","version":"0.94.6","deployment_type":"docker","database_type":"sqlite","auth_scheme":"OAUTH2_PASSWORD_BEARER"}`,
			wantVersion: "0.94.6",
		},
		{
			file:        "../../../data/fingerprints/arize-phoenix.yaml",
			name:        "arize-phoenix",
			path:        "/arize-phoenix-version",
			body:        "v15.6.0\n",
			wantVersion: "15.6.0",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.name == "arize-phoenix" && r.URL.Path == "/" {
					_, _ = w.Write([]byte(`<!DOCTYPE html><html><head><title>Phoenix</title><meta name="title" content="Arize Phoenix" /><meta name="description" content="AI Observability & Evaluation" /></head></html>`))
					return
				}
				if r.URL.Path == tc.path {
					_, _ = w.Write([]byte(tc.body))
					return
				}
				http.NotFound(w, r)
			}))
			defer server.Close()

			data, err := os.ReadFile(tc.file)
			assert.NoError(t, err)
			fp, err := parser.InitFingerPrintFromData(data)
			assert.NoError(t, err)

			runner := New(newHTTPXForTest(t), parser.FingerPrints{*fp})
			results := runner.RunFpReqs(server.URL, 1, 0)
			if assert.Len(t, results, 1) {
				assert.Equal(t, tc.name, results[0].Name)
				assert.Equal(t, tc.wantVersion, results[0].Version)
			}
		})
	}
}
