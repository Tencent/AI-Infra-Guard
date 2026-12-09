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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// prepareTargets splits the task text and each uploaded target file on "\n".
// A target file saved with CRLF line endings, or with blank lines, must still
// produce targets the runner can request.
func TestScanPortsAndPrepareTargetsCleansTargetLines(t *testing.T) {
	lines := strings.Split("http://a.example:8080\r\n\r\n  b.example:11434  \r\n10.0.0.0/30\r\n", "\n")

	got, err := (&AIInfraScanAgent{}).scanPortsAndPrepareTargets(lines, "step", scanTexts{}, TaskCallbacks{})
	require.NoError(t, err)
	// "http://a.example:8080\r" is not a valid URL ("invalid control character in
	// URL"), and "10.0.0.0/30\r" is not a CIDR the runner would expand.
	require.Equal(t, []string{"http://a.example:8080", "b.example:11434", "10.0.0.0/30"}, got)
}

// A task whose targets are all blank (e.g. an API request with "target": [])
// must fail the task: runner.RunEnumeration calls gologger.Fatalf, which exits
// the agent process, when it is given no targets.
func TestScanPortsAndPrepareTargetsRejectsBlankTargets(t *testing.T) {
	got, err := (&AIInfraScanAgent{}).scanPortsAndPrepareTargets([]string{"", " \r", "\r"}, "step", scanTexts{}, TaskCallbacks{})
	require.Error(t, err)
	require.Nil(t, got)
}
