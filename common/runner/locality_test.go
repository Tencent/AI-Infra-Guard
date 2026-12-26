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

package runner

import (
	"fmt"
	"net"
	"net/http"
	"sync"
	"testing"

	"github.com/Tencent/AI-Infra-Guard/internal/options"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsExternalTargetURL(t *testing.T) {
	cases := []struct {
		name   string
		rawURL string
		want   bool
	}{
		{name: "ipv4_loopback_127_0_0_1", rawURL: "http://127.0.0.1:11434", want: false},
		{name: "ipv4_loopback_127_0_1_1", rawURL: "http://127.0.1.1:11434", want: false},
		{name: "ipv6_loopback", rawURL: "http://[::1]:11434", want: false},
		{name: "ipv6_link_local_with_lo_zone", rawURL: "http://[fe80::1%lo0]:11434", want: true},
		{name: "ipv6_loopback_with_raw_zone", rawURL: "http://[::1%lo0]:11434", want: false},
		{name: "ipv6_loopback_with_rfc6874_zone", rawURL: "http://[::1%25lo0]:11434", want: false},
		{name: "uppercase_localhost", rawURL: "http://LOCALHOST:11434", want: false},
		{name: "rfc6761_subdomain_localhost", rawURL: "http://ollama.localhost:11434", want: false},
		{name: "wildcard_0_0_0_0", rawURL: "http://0.0.0.0:11434", want: true},
		{name: "hostname_containing_localhost_label", rawURL: "http://ollama-localhost.corp.example.com:11434", want: true},
		{name: "query_containing_localhost", rawURL: "http://203.0.113.10:8000/?redirect=http://localhost:3000", want: true},
		{name: "path_containing_127_0_0_1", rawURL: "http://10.0.0.5/proxy/127.0.0.1/", want: true},
		{name: "schemeless_loopback_host_port", rawURL: "127.0.1.1:11434", want: false},
		{name: "fqdn_trailing_dot_localhost", rawURL: "http://LOCALHOST.:11434", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := isExternalTargetURL(tc.rawURL)
			assert.Equal(t, tc.want, got, "isExternalTargetURL(%q)", tc.rawURL)
		})
	}
}

func TestExtractContent_IPv6LoopbackSuppressesInternalNotice(t *testing.T) {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	defer ln.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("Ollama is running"))
	})
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":"99.0.0"}`))
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	port := ln.Addr().(*net.TCPAddr).Port
	targetURL := fmt.Sprintf("http://[::1]:%d", port)

	var (
		mu          sync.Mutex
		scanResults []CallbackScanResult
	)
	opts := &options.Options{
		Target:       []string{targetURL},
		TimeOut:      5,
		RateLimit:    10,
		JSON:         true,
		FPTemplates:  "../../data/fingerprints/ollama.yaml",
		AdvTemplates: "../../data/vuln/ollama",
		Callback: func(v interface{}) {
			if sr, ok := v.(CallbackScanResult); ok {
				mu.Lock()
				scanResults = append(scanResults, sr)
				mu.Unlock()
			}
		},
	}

	r, err := New(opts)
	require.NoError(t, err)
	defer r.Close()

	r.RunEnumeration()

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, scanResults, 1)
	assert.Contains(t, scanResults[0].Fingerprint, "ollama")
	for _, vul := range scanResults[0].Vulnerabilities {
		assert.NotEqual(t, "ollama部署安全提示", vul.CVEName, "loopback IPv6 scan must not trigger external-exposure notice")
	}
}
