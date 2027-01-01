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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const runCmdEnvHelper = "AIG_RUNCMD_ENV_HELPER"

// TestRunCmdEnvHelperProcess is not a real test; it is re-executed as a child.
func TestRunCmdEnvHelperProcess(t *testing.T) {
	if os.Getenv(runCmdEnvHelper) != "1" {
		return
	}
	fmt.Printf("ARGV=%s\n", strings.Join(os.Args, " "))
	fmt.Printf("SECRET=%s\n", os.Getenv("AIG_TEST_SECRET"))
	os.Exit(0)
}

// TestRunCmdWithContextPassesEnvWithoutArgv locks in the contract used by the
// scanner tasks: credentials ride in extraEnv, never in argv.
func TestRunCmdWithContextPassesEnvWithoutArgv(t *testing.T) {
	t.Setenv(runCmdEnvHelper, "1")

	lines := make([]string, 0, 2)
	err := RunCmdWithContext(context.Background(), "", os.Args[0],
		[]string{"-test.run=^TestRunCmdEnvHelperProcess$"},
		func(line string) { lines = append(lines, line) },
		"AIG_TEST_SECRET=sk-live-SECRET-ENV")
	require.NoError(t, err)

	var argvLine, envLine string
	for _, line := range lines {
		if strings.HasPrefix(line, "ARGV=") {
			argvLine = line
		}
		if strings.HasPrefix(line, "SECRET=") {
			envLine = line
		}
	}
	require.NotEmpty(t, argvLine)
	require.NotEmpty(t, envLine)
	assert.Equal(t, "SECRET=sk-live-SECRET-ENV", envLine, "child must receive the env value")
	assert.NotContains(t, argvLine, "sk-live-SECRET-ENV", "secret must not be on the command line")
}
