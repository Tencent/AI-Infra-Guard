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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRedactCommandForLogSpaceForm(t *testing.T) {
	got := redactCommandForLog("uv", []string{
		"run", "cli_run.py",
		"--model", "gpt-4o",
		"--api_key", "sk-live-SECRET-A",
		"--eval_api_key", "sk-live-SECRET-B",
	})
	assert.NotContains(t, got, "sk-live-SECRET-A")
	assert.NotContains(t, got, "sk-live-SECRET-B")
	assert.Contains(t, got, "--api_key "+maskedSecret)
	assert.Contains(t, got, "--eval_api_key "+maskedSecret)
	// Non-secret arguments are preserved.
	assert.Contains(t, got, "--model gpt-4o")
	assert.True(t, strings.HasPrefix(got, "uv run cli_run.py"))
}

func TestRedactCommandForLogEqualsForm(t *testing.T) {
	got := redactCommandForLog("tool", []string{
		"--api_key=sk-live-SECRET-C",
		"--token=abc-SECRET-D",
		"--name=keep-me",
	})
	assert.NotContains(t, got, "sk-live-SECRET-C")
	assert.NotContains(t, got, "abc-SECRET-D")
	assert.Contains(t, got, "--api_key="+maskedSecret)
	assert.Contains(t, got, "--token="+maskedSecret)
	assert.Contains(t, got, "--name=keep-me")
}

func TestRedactCommandForLogCaseInsensitive(t *testing.T) {
	got := redactCommandForLog("tool", []string{"--API_KEY", "sk-live-SECRET-E"})
	assert.NotContains(t, got, "sk-live-SECRET-E")
	assert.Contains(t, got, maskedSecret)
}

func TestRedactCommandForLogOtherSecretFlags(t *testing.T) {
	got := redactCommandForLog("tool", []string{
		"--password", "p-SECRET-1",
		"--secret", "s-SECRET-2",
		"--access_key", "a-SECRET-3",
		"--authorization", "Bearer z-SECRET-4",
	})
	assert.NotContains(t, got, "p-SECRET-1")
	assert.NotContains(t, got, "s-SECRET-2")
	assert.NotContains(t, got, "a-SECRET-3")
	assert.NotContains(t, got, "z-SECRET-4")
}

func TestRedactCommandForLogHeaderValue(t *testing.T) {
	got := redactCommandForLog("tool", []string{"--header", "Authorization: Bearer SECRET-HEADER"})
	assert.NotContains(t, got, "SECRET-HEADER")
	assert.Contains(t, got, "--header "+maskedSecret)
}

func TestRedactCommandForLogTrailingFlagWithoutValue(t *testing.T) {
	// A secret flag at the end with no value must not panic or invent a value.
	got := redactCommandForLog("tool", []string{"--api_key"})
	assert.Equal(t, "tool --api_key", got)
}

func TestRedactCommandForLogNoArgs(t *testing.T) {
	assert.Equal(t, "uv", redactCommandForLog("uv", nil))
	assert.Equal(t, "uv", redactCommandForLog("uv", []string{}))
}

func TestRedactCommandForLogDoesNotTouchLookalikeFlags(t *testing.T) {
	// Only exact flag names are redacted; a prefix match must not swallow the
	// next argument.
	got := redactCommandForLog("tool", []string{"--api_keyring", "not-a-secret"})
	assert.Contains(t, got, "not-a-secret")
}
