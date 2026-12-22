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

package preload

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tencent/AI-Infra-Guard/common/fingerprints/parser"
	"github.com/stretchr/testify/assert"
)

// TestRunFpReqsIgnoresTargetQueryAndFragment: users paste the URL shown by the
// browser, which for a single-page app ends in "#/login" or "?tab=x". Rule
// paths must still be requested below the page path, not inside that suffix.
func TestRunFpReqsIgnoresTargetQueryAndFragment(t *testing.T) {
	data := `info:
  name: demo-app
  author: test
  severity: info
  metadata:
    product: demo-app
    vendor: test
http:
  - method: GET
    path: '/api/health'
    matchers:
      - body="demo-app healthy"
version:
  - method: GET
    path: '/api/version'
    extractor:
      part: body
      group: 1
      regex: '"version":"(\d+\.\d+\.\d+)"'
`
	fp, err := parser.InitFingerPrintFromData([]byte(data))
	assert.NoError(t, err)

	cases := []struct {
		name   string
		prefix string // where the app is mounted
		target string // what the user passes, relative to the server
	}{
		{"root", "", ""},
		{"trailing slash", "", "/"},
		{"fragment", "", "/#/login"},
		{"fragment without slash", "", "#/login"},
		{"query", "", "/?__theme=dark"},
		{"query and fragment", "", "/?tab=models#/login"},
		{"slashes in the query", "", "/?next=/home/"},
		{"sub path", "/app", "/app/"},
		{"sub path with fragment", "/app", "/app/#/login"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case tc.prefix + "/":
					_, _ = w.Write([]byte(`<div id="app"></div>`))
				case tc.prefix + "/api/health":
					_, _ = w.Write([]byte("demo-app healthy"))
				case tc.prefix + "/api/version":
					_, _ = w.Write([]byte(`{"version":"1.4.2"}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			runner := New(newHTTPXForTest(t), []parser.FingerPrint{*fp})
			results := runner.RunFpReqs(server.URL+tc.target, 10, 0)

			assert.Equal(t, []FpResult{{Name: "demo-app", Version: "1.4.2"}}, results)
		})
	}
}
