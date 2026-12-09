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
	"sync"
	"testing"

	"github.com/Tencent/AI-Infra-Guard/common/fingerprints/parser"
	"github.com/stretchr/testify/assert"
)

// TestRunFpReqsStopsAfterFirstMatch: a fingerprint whose http rules all match
// the target (e.g. "/" and "/dashboard" serving the same page) is identified
// by the first one. The remaining paths must not be probed and the version
// requests must run once, not once per matching rule.
func TestRunFpReqsStopsAfterFirstMatch(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.Method+" "+r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/", "/dashboard", "/login":
			_, _ = w.Write([]byte("<title>Demo Gateway</title>"))
		case "/api/version":
			_, _ = w.Write([]byte(`{"currentVersion":"1.4.2"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	data := `info:
  name: demo-gateway
  author: test
  severity: info
  metadata:
    product: demo-gateway
    vendor: test
http:
  - method: GET
    path: '/'
    matchers:
      - body="<title>Demo Gateway"
  - method: GET
    path: '/dashboard'
    matchers:
      - body="<title>Demo Gateway"
  - method: GET
    path: '/login'
    matchers:
      - body="<title>Demo Gateway"
version:
  - method: GET
    path: '/api/version'
    extractor:
      part: body
      group: 1
      regex: '"currentVersion":\s?"(\d+\.\d+\.\d+)"'
`
	fp, err := parser.InitFingerPrintFromData([]byte(data))
	assert.NoError(t, err)

	runner := New(newHTTPXForTest(t), []parser.FingerPrint{*fp})
	results := runner.RunFpReqs(server.URL, 10, 0)

	assert.Equal(t, []FpResult{{Name: "demo-gateway", Version: "1.4.2"}}, results)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 0, hits["GET /dashboard"], "later http rules must not be probed after a match")
	assert.Equal(t, 0, hits["GET /login"], "later http rules must not be probed after a match")
	assert.Equal(t, 1, hits["GET /api/version"], "version requests must run once per fingerprint")
}
