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

package runner

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRunEnumerationHostnameStartingWithHTTP scans hosts whose name starts with
// "http". They carry no scheme, so like any other host they are tried over HTTP
// first. The proxy answers plain HTTP for every host and refuses CONNECT, so it
// stands in for services without TLS and no DNS lookup is involved.
func TestRunEnumerationHostnameStartingWithHTTP(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			_, _ = w.Write([]byte("Ollama is running"))
			return
		}
		http.NotFound(w, r)
	}))
	defer proxy.Close()

	cases := []struct {
		target  string
		wantURL string
	}{
		{"gateway.example:8080", "http://gateway.example:8080"},
		{"httpbin.example", "http://httpbin.example"},
		{"http-gateway.example:8080", "http://http-gateway.example:8080"},
		{"https-proxy.example:8080", "http://https-proxy.example:8080"},
		{"http://gateway.example:8080", "http://gateway.example:8080"},
	}
	for _, tc := range cases {
		t.Run(tc.target, func(t *testing.T) {
			opts := baseOptions([]string{tc.target})
			opts.ProxyURL = proxy.URL
			opts.FPTemplates = "../../data/fingerprints/ollama.yaml"

			results := make(chan CallbackScanResult, 1)
			errs := make(chan error, 1)
			opts.SetCallback(func(v interface{}) {
				switch info := v.(type) {
				case CallbackScanResult:
					results <- info
				case CallbackErrorInfo:
					errs <- info.Error
				}
			})

			r, err := New(opts)
			require.NoError(t, err)
			defer r.Close()
			r.RunEnumeration()

			select {
			case err := <-errs:
				t.Fatalf("scan of %s failed: %v", tc.target, err)
			default:
			}
			require.Len(t, results, 1)
			got := <-results
			assert.Equal(t, tc.wantURL, got.TargetURL)
			assert.Equal(t, http.StatusOK, got.StatusCode)
			assert.Equal(t, "ollama", got.Fingerprint)
		})
	}
}
