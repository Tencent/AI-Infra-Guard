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

// TestHTTPX_Get_DecodesGBKFromContentType: a page whose only charset hint is the
// Content-Type header must be decoded whatever case or label (GB2312/GBK) the
// server uses. Otherwise the title and body reach the fingerprint matchers as
// mojibake and Chinese-language rules never match.
func TestHTTPX_Get_DecodesGBKFromContentType(t *testing.T) {
	const page = "<html><head><title>智能体管理平台</title></head><body>欢迎使用</body></html>"
	gbkPage, err := encodeToGBK(page)
	require.NoError(t, err)

	contentTypes := []string{
		"text/html; charset=GB2312",
		"text/html; charset=gb2312",
		"text/html; charset=GBK",
		"text/html; charset=gbk",
		"text/html;charset=\"gbk\"",
	}
	for _, contentType := range contentTypes {
		t.Run(contentType, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", contentType)
				_, _ = w.Write(gbkPage)
			}))
			defer srv.Close()

			h, err := NewHttpx(defaultOpts())
			require.NoError(t, err)
			resp, err := h.Get(srv.URL, nil)
			require.NoError(t, err)

			assert.Equal(t, page, resp.DataStr)
			assert.Equal(t, "智能体管理平台", resp.Title)
		})
	}
}

// TestHTTPX_Get_LeavesUTF8ContentTypeAlone guards against the charset match
// being too loose.
func TestHTTPX_Get_LeavesUTF8ContentTypeAlone(t *testing.T) {
	const page = "<html><head><title>智能体管理平台</title></head></html>"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()

	h, err := NewHttpx(defaultOpts())
	require.NoError(t, err)
	resp, err := h.Get(srv.URL, nil)
	require.NoError(t, err)
	assert.Equal(t, page, resp.DataStr)
}
