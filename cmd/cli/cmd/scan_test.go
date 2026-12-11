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

package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestScanJSONStdout(t *testing.T) {
	if target := os.Getenv("AIG_TEST_SCAN_TARGET"); target != "" {
		rootCmd.SetArgs([]string{"scan", "--json", "--target", target,
			"--fps", "../../../data/fingerprints", "--vul", "../../../data/vuln"})
		Execute()
		os.Exit(0)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	command := exec.Command(os.Args[0], "-test.run=^TestScanJSONStdout$")
	command.Env = append(os.Environ(), "AIG_TEST_SCAN_TARGET="+server.URL)
	output, err := command.Output()
	require.NoError(t, err)

	var results []struct {
		URL string `json:"url"`
	}
	require.NoError(t, json.Unmarshal(output, &results), "stdout: %s", output)
	require.Len(t, results, 1)
	require.Equal(t, server.URL, results[0].URL)
}
