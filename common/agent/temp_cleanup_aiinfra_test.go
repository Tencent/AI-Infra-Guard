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

package agent

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestPrepareTargetsCleansTempFiles: AI-Infra-Scan downloads each attachment
// into temp_uploads/ and, unlike the other task types, never removed it. This
// drives the download through the real HTTP path and asserts the copy is gone
// when prepareTargets returns.
func TestPrepareTargetsCleansTempFiles(t *testing.T) {
	// Run in a temp working dir so temp_uploads/ is created there. Use
	// os.Chdir + t.Cleanup instead of t.Chdir, which needs Go 1.24+ and is
	// not available on the CI toolchain.
	oldwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldwd) })

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("10.0.0.1\n10.0.0.2\n"))
	}))
	defer ts.Close()

	scanAgent := &AIInfraScanAgent{Server: strings.TrimPrefix(ts.URL, "http://")}
	request := TaskRequest{SessionId: "sess-1", Content: "example.com", Attachments: []string{"targets.txt"}}

	targets, err := scanAgent.prepareTargets(request, ScanRequest{}, scanTexts{})
	if err != nil {
		t.Fatalf("prepareTargets: %v", err)
	}
	want := []string{"example.com", "10.0.0.1", "10.0.0.2", ""}
	if len(targets) != len(want) {
		t.Fatalf("unexpected targets read from the download: %#v", targets)
	}
	for i := range want {
		if targets[i] != want[i] {
			t.Fatalf("target[%d] = %q, want %q (all: %#v)", i, targets[i], want[i], targets)
		}
	}

	entries, err := os.ReadDir("temp_uploads")
	if err != nil {
		t.Fatalf("read temp_uploads: %v", err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("downloaded attachment was not cleaned up: %v", names)
	}
}

// TestPrepareTargetsConcurrentCleanup: two scans sharing temp_uploads must not
// collide on temp file names or delete each other's in-flight downloads.
func TestPrepareTargetsConcurrentCleanup(t *testing.T) {
	oldwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldwd) })

	// Each session gets a distinguishable body, so a worker that accidentally
	// reads another scan's file is caught instead of silently succeeding. The
	// short handler delay widens the download -> read window.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(r.URL.Path, "/")
		id := parts[len(parts)-2] // /api/v1/app/tasks/<sessionId>/downloadFile
		time.Sleep(5 * time.Millisecond)
		_, _ = w.Write([]byte("10.0.0." + strings.TrimPrefix(id, "sess-") + "\n"))
	}))
	defer ts.Close()

	scanAgent := &AIInfraScanAgent{Server: strings.TrimPrefix(ts.URL, "http://")}

	type result struct {
		worker  int
		targets []string
		err     error
	}

	const workers = 16
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan result, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			request := TaskRequest{
				SessionId:   fmt.Sprintf("sess-%d", i),
				Content:     "example.com",
				Attachments: []string{"targets.txt"},
			}
			targets, err := scanAgent.prepareTargets(request, ScanRequest{}, scanTexts{})
			results <- result{worker: i, targets: targets, err: err}
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)

	for res := range results {
		if res.err != nil {
			t.Fatalf("worker %d: concurrent prepareTargets failed: %v", res.worker, res.err)
		}
		want := fmt.Sprintf("10.0.0.%d", res.worker)
		if len(res.targets) != 3 || res.targets[0] != "example.com" || res.targets[1] != want {
			t.Fatalf("worker %d read another scan's file: got %#v, want %q", res.worker, res.targets, want)
		}
	}

	entries, err := os.ReadDir("temp_uploads")
	if err != nil {
		t.Fatalf("read temp_uploads: %v", err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("concurrent scans left temp files behind: %v", names)
	}
}
