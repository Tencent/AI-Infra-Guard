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

// Package httpx provides HTTP client functionality
package httpx

import (
	"crypto/tls"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/projectdiscovery/rawhttp"
	retryablehttp "github.com/projectdiscovery/retryablehttp-go"
	"golang.org/x/net/http2"
)

// gbkContentTypeRe matches a Content-Type that declares a GB2312 or GBK body.
// Charset names are case-insensitive (RFC 9110 §8.3.2), and servers commonly
// send "charset=gbk" or "charset=gb2312" in lower case.
var gbkContentTypeRe = regexp.MustCompile(`(?i)charset\s*=\s*["']?(gb2312|gbk)\b`)

// HTTPX represent an instance of the library client
type HTTPX struct {
	client        *retryablehttp.Client
	client2       *http.Client
	CustomHeaders map[string]string
	Options       *HTTPOptions
}

// NewHttpx instance
func NewHttpx(options *HTTPOptions) (*HTTPX, error) {
	httpx := &HTTPX{}
	httpx.Options = options

	var retryablehttpOptions = retryablehttp.DefaultOptionsSpraying
	retryablehttpOptions.Timeout = httpx.Options.Timeout
	retryablehttpOptions.RetryMax = httpx.Options.RetryMax

	var redirectFunc = func(req *http.Request, _ []*http.Request) error {

		return http.ErrUseLastResponse // Tell the http client to not follow redirect
	}

	if httpx.Options.FollowRedirects {
		// Follow redirects
		redirectFunc = nil
	}

	transport := &http.Transport{
		MaxIdleConnsPerHost: -1,
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true, // #nosec G402 -- scanner intentionally probes targets with self-signed certs
		},
		DisableKeepAlives: true,
	}
	if httpx.Options.Dialer != nil {
		transport.DialContext = httpx.Options.Dialer.Dial
	}

	if httpx.Options.HTTPProxy != "" {
		proxyURL, parseErr := url.Parse(httpx.Options.HTTPProxy)
		if parseErr != nil {
			return nil, parseErr
		}
		transport.Proxy = http.ProxyURL(proxyURL)
	}

	httpx.client = retryablehttp.NewWithHTTPClient(&http.Client{
		Transport:     transport,
		Timeout:       httpx.Options.Timeout,
		CheckRedirect: redirectFunc,
	}, retryablehttpOptions)

	httpx.client2 = &http.Client{
		Transport: &http2.Transport{
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true, // #nosec G402 -- scanner intentionally probes targets with self-signed certs
			},
			AllowHTTP: true,
		},
		Timeout: httpx.Options.Timeout,
	}

	httpx.CustomHeaders = make(map[string]string)
	for _, item := range options.CustomHeaders {
		splits := strings.SplitN(item, ":", 2)
		if splits != nil && len(splits) == 2 {
			httpx.CustomHeaders[splits[0]] = splits[1]
		}
	}
	return httpx, nil
}

// readAndCloseBody reads the whole body and always closes it, including when
// the read fails. The previous code returned on a read error without calling
// Close, so a target that resets the connection mid-body leaked one
// connection/file descriptor per attempt.
func readAndCloseBody(body io.ReadCloser) ([]byte, error) {
	data, readErr := io.ReadAll(body)
	closeErr := body.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return data, nil
}

// Do http request
func (h *HTTPX) do(req *retryablehttp.Request) (*Response, error) {
	httpresp, err := h.getResponse(req)
	if err != nil {
		return nil, err
	}

	var resp Response
	resp.Response = httpresp
	resp.Headers = httpresp.Header.Clone()

	var respbody []byte
	// websockets don't have a readable body
	if httpresp.StatusCode != http.StatusSwitchingProtocols {
		var err error
		respbody, err = readAndCloseBody(httpresp.Body)
		if err != nil {
			return nil, err
		}
	} else if err := httpresp.Body.Close(); err != nil {
		return nil, err
	}

	respbodystr := string(respbody)
	// Non UTF-8
	if contentTypes, ok := resp.Headers["Content-Type"]; ok {
		contentType := strings.Join(contentTypes, ";")

		// special cases
		if gbkContentTypeRe.MatchString(contentType) {
			bodyUtf8, err := Decodegbk([]byte(respbodystr))
			if err == nil {
				respbodystr = string(bodyUtf8)
				goto EndCoding
			}
		}

		regx := regexp.MustCompile("(?i)<meta.*charset=['\"]?(gb2312|gbk)")
		if regx.MatchString(respbodystr) {
			titleUtf8, err := Decodegbk([]byte(respbodystr))
			if err == nil {
				respbodystr = string(titleUtf8)
				goto EndCoding
			}
		}
	}
EndCoding:
	resp.DataStr = respbodystr
	resp.Title = ExtractTitle(respbodystr)
	resp.ContentLength = utf8.RuneCountInString(respbodystr)
	resp.Data = respbody
	// fill metrics
	resp.StatusCode = httpresp.StatusCode
	return &resp, nil
}

// getResponse returns response from safe / unsafe request
func (h *HTTPX) getResponse(req *retryablehttp.Request) (*http.Response, error) {
	if h.Options.Unsafe {
		return h.doUnsafe(req)
	}

	return h.client.Do(req)
}

// doUnsafe does an unsafe http request
func (h *HTTPX) doUnsafe(req *retryablehttp.Request) (*http.Response, error) {
	method := req.Method
	headers := req.Header
	targetURL := req.URL.String()
	body := req.Body
	return rawhttp.DoRaw(method, targetURL, "", headers, body)
}

// NewRequest from url
func (h *HTTPX) newRequest(method, targetURL string, body interface{}) (req *retryablehttp.Request, err error) {
	req, err = retryablehttp.NewRequest(method, targetURL, body)
	if err != nil {
		return
	}

	// Skip if unsafe is used
	if !h.Options.Unsafe {
		// set default user agent
		req.Header.Set("User-Agent", h.Options.DefaultUserAgent)
		// set default encoding to accept utf8
		req.Header.Add("Accept-Charset", "utf-8")
		h.setCustomHeaders(req, h.CustomHeaders)
	}
	return
}

// SetCustomHeaders on the provided request
func (h *HTTPX) setCustomHeaders(r *retryablehttp.Request, headers map[string]string) {
	for name, value := range headers {
		r.Header.Set(name, value)
		// host header is particular
		if strings.EqualFold(name, "host") {
			r.Host = strings.TrimSpace(value)
		}
	}
}

// Get on get request
func (h *HTTPX) Get(targetUrl string, headers map[string]string) (*Response, error) {
	req, err := h.newRequest("GET", targetUrl, nil)
	if err != nil {
		return nil, err
	}
	if headers != nil {
		h.setCustomHeaders(req, headers)
	}
	return h.do(req)
}

// POST on post request
func (h *HTTPX) POST(targetUrl string, data interface{}, headers map[string]string) (*Response, error) {
	req, err := h.newRequest("POST", targetUrl, data)
	if headers != nil {
		h.setCustomHeaders(req, headers)
	}
	if err != nil {
		return nil, err
	}
	return h.do(req)
}
