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

package utils

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestLoadRemoteFingerPrintsAllUnparseableReturnsError: when every item fails,
// return a clear error instead of an empty set that upstream would report as
// the misleading "没有指定指纹模板".
func TestLoadRemoteFingerPrintsAllUnparseableReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// 123 cannot unmarshal into a FingerPrint, so InitFingerPrintFromData errors.
		_, _ = w.Write([]byte(`{"data":{"items":[123],"total":1},"message":"ok"}`))
	}))
	defer srv.Close()

	fps, err := LoadRemoteFingerPrints(strings.TrimPrefix(srv.URL, "http://"))
	if err == nil {
		t.Fatal("expected an explicit error when every remote fingerprint fails")
	}
	if !strings.Contains(err.Error(), "全部解析失败") {
		t.Fatalf("unexpected error: %v", err)
	}
	if fps != nil {
		t.Fatalf("no fingerprints should be returned, got %d", len(fps))
	}
}

// TestLoadRemoteFingerPrintsKeepsValidItems: a malformed item and an item with
// a valid-looking info block but a broken matcher must both be skipped, while
// the good item alongside them survives.
func TestLoadRemoteFingerPrintsKeepsValidItems(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"items":[
			123,
			{"info":{"name":"broken","severity":"info","metadata":{}},"http":[{"method":"GET","path":"/","matchers":["body=("]}]},
			{"info":{"name":"demo","severity":"info","metadata":{}},"http":[{"method":"GET","path":"/","matchers":["body=\"x\""]}]}
		],"total":3},"message":"ok"}`))
	}))
	defer srv.Close()

	fps, err := LoadRemoteFingerPrints(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(fps) != 1 {
		t.Fatalf("expected the valid fingerprint to survive, got %d", len(fps))
	}
	if fps[0].Info.Name != "demo" {
		t.Fatalf("unexpected fingerprint: %q", fps[0].Info.Name)
	}
}

// TestTruncateForLog: long malformed payloads must not flood the log.
func TestTruncateForLog(t *testing.T) {
	if got := truncateForLog("short", 10); got != "short" {
		t.Fatalf("short input must be preserved, got %q", got)
	}
	if got := truncateForLog("0123456789", 10); got != "0123456789" {
		t.Fatalf("input exactly at the limit must be preserved, got %q", got)
	}
	if got := truncateForLog("0123456789abc", 10); got != "0123456789..." {
		t.Fatalf("unexpected truncation: %q", got)
	}
}
