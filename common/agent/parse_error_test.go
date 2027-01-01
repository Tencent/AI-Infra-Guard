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
	"testing"

	"github.com/stretchr/testify/require"
)

func parseErrorMessage(t *testing.T, line string) string {
	t.Helper()
	var got string
	ParseStdoutLine("", "", nil, line, TaskCallbacks{
		ErrorCallback: func(msg string) { got = msg },
	}, &CmdConfig{}, false)
	return got
}

// MCP, skill, and agent scanners emit error content as {"msg":"...","timestamp":"..."}.
// The UI shows event.message, so the callback should get the msg text, not the JSON object.
func TestParseStdoutLineErrorUsesScannerMsg(t *testing.T) {
	line := `{"type":"error","content":{"msg":"Execution failed: boom","timestamp":"1"}}`
	got := parseErrorMessage(t, line)
	require.Equal(t, "Execution failed: boom", got)
}

// PromptSecurity emits error content as a JSON string. The callback should get
// the text itself, without the surrounding quotes from the raw JSON.
func TestParseStdoutLineErrorUsesPromptSecurityString(t *testing.T) {
	line := `{"type":"error","content":"Something went wrong. Please try again in a few moments."}`
	got := parseErrorMessage(t, line)
	require.Equal(t, "Something went wrong. Please try again in a few moments.", got)
}
