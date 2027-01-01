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
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const runCmdHelperEnv = "AIG_RUNCMD_HELPER"

const runCmdHelperLines = 3000

// TestRunCmdHelperProcess is not a real test. When re-executed as a child with
// AIG_RUNCMD_HELPER=1 it writes a large, line-oriented payload and exits. The
// helper test name must stay in sync with the -test.run argument below.
func TestRunCmdHelperProcess(t *testing.T) {
	if os.Getenv(runCmdHelperEnv) != "1" {
		return
	}
	padding := strings.Repeat("x", 64)
	for i := 0; i < runCmdHelperLines; i++ {
		fmt.Printf("line-%d-%s\n", i, padding)
	}
	os.Exit(0)
}

// TestRunCmdWithContextDeliversTrailingOutput guards the Wait/StdoutPipe
// ordering. os/exec closes the StdoutPipe read end when Wait observes the
// child exit, so calling Wait before the reader has drained the pipe can drop
// the tail of the output. In production the tail is the final resultUpdate,
// which means a scan finishes without reporting its result.
func TestRunCmdWithContextDeliversTrailingOutput(t *testing.T) {
	t.Setenv(runCmdHelperEnv, "1")

	var mu sync.Mutex
	lines := make([]string, 0, runCmdHelperLines)

	err := RunCmdWithContext(context.Background(), "", os.Args[0],
		[]string{"-test.run=^TestRunCmdHelperProcess$"},
		func(line string) {
			// Slow consumer: real callbacks format output, push it over the
			// websocket and upload files, so the reader genuinely lags the writer.
			time.Sleep(200 * time.Microsecond)
			mu.Lock()
			lines = append(lines, line)
			mu.Unlock()
		})
	require.NoError(t, err)

	mu.Lock()
	got := len(lines)
	last := ""
	if got > 0 {
		last = lines[got-1]
	}
	mu.Unlock()

	assert.Equal(t, runCmdHelperLines, got, "all stdout lines must reach the callback")
	assert.Equal(t, fmt.Sprintf("line-%d-%s", runCmdHelperLines-1, strings.Repeat("x", 64)), last,
		"the final line must not be dropped")
}
