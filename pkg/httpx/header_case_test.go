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

package httpx

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// HTTP header names are case-insensitive. GetHeader used a plain map lookup, so
// a caller asking for "location" missed the canonical "Location" key stored from
// the response and treated a redirect as having no target.
func TestGetHeaderIsCaseInsensitive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://example.test/next")
		w.Header().Set("X-Custom-Header", "customval")
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()

	opts := defaultOpts()
	opts.FollowRedirects = false
	h, err := NewHttpx(opts)
	require.NoError(t, err)

	resp, err := h.Get(srv.URL, nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusFound, resp.StatusCode)

	assert.Equal(t, "https://example.test/next", resp.GetHeader("Location"))
	assert.Equal(t, "https://example.test/next", resp.GetHeader("location"))
	assert.Equal(t, "https://example.test/next", resp.GetHeader("LOCATION"))
	assert.Equal(t, "customval", resp.GetHeader("x-custom-header"))
	assert.Equal(t, "", resp.GetHeader("X-Missing"))
}

func TestGetHeaderPartIsCaseInsensitive(t *testing.T) {
	resp := &Response{
		Headers: map[string][]string{
			"Content-Type": {"text/html; charset=utf-8"},
		},
	}

	assert.Equal(t, "text/html", resp.GetHeaderPart("Content-Type", ";"))
	assert.Equal(t, "text/html", resp.GetHeaderPart("content-type", ";"))
	assert.Equal(t, "", resp.GetHeaderPart("X-Missing", ";"))
}
