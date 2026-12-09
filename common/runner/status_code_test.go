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

package runner

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestColorStatusCodeKeepsEveryCode(t *testing.T) {
	for _, code := range []int{100, 101, 200, 204, 301, 304, 404, 499, 500, 502, 503, 599} {
		assert.Contains(t, colorStatusCode(code), strconv.Itoa(code), "status %d must appear in the result line", code)
	}
}

// The per-target result line must show the status code of a target that
// answers 500 Internal Server Error, like it does for every other status.
func TestExtractContentShowsInternalServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("<html><head><title>Oops</title></head></html>"))
	}))
	defer srv.Close()

	r, err := New(baseOptions([]string{srv.URL}))
	require.NoError(t, err)
	defer r.Close()

	resp, err := r.hp.Get(srv.URL, nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusInternalServerError, resp.StatusCode)

	go r.extractContent(srv.URL, resp, "1ms")
	result := <-r.result

	line := strings.TrimPrefix(result.s, srv.URL)
	assert.Contains(t, line, "500", "result line: %q", result.s)
}
