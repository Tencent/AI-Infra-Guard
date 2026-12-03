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

package mcp

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"text/template"

	"github.com/stretchr/testify/require"
)

const mcpPluginDataDir = "../../data/mcp"

func loadMCPPlugin(t *testing.T, id string) *PluginConfig {
	t.Helper()
	entries, err := os.ReadDir(mcpPluginDataDir)
	require.NoError(t, err)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		plugin, err := NewYAMLPlugin(filepath.Join(mcpPluginDataDir, entry.Name()))
		require.NoError(t, err, entry.Name())
		if plugin.Info.ID == id {
			return plugin
		}
	}
	t.Fatalf("plugin %q not found in %s", id, mcpPluginDataDir)
	return nil
}

// TestMCPPluginDataLoads validates every data/mcp rule more strictly than the
// scanner does (the scanner logs and skips an unparseable file): YAML schema,
// required metadata, unique ids, and a prompt template that parses and
// executes. This is the deterministic stand-in for the "Validate YAML files"
// CI job, which covers fingerprints and vulnerability rules but not data/mcp.
func TestMCPPluginDataLoads(t *testing.T) {
	entries, err := os.ReadDir(mcpPluginDataDir)
	require.NoError(t, err)

	seen := make(map[string]string)
	checked := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		path := filepath.Join(mcpPluginDataDir, entry.Name())
		plugin, err := NewYAMLPlugin(path)
		require.NoError(t, err, path)
		checked++

		require.NotEmpty(t, plugin.Info.ID, path)
		require.NotEmpty(t, plugin.Info.Name, path)
		require.NotEmpty(t, plugin.Info.Description, path)
		require.NotEmpty(t, plugin.Info.Category, path)
		require.NotEmpty(t, plugin.PromptTemplate, path)

		if prev, dup := seen[plugin.Info.ID]; dup {
			t.Fatalf("duplicate plugin id %q in %s and %s", plugin.Info.ID, prev, path)
		}
		seen[plugin.Info.ID] = path

		tpl, err := template.New(entry.Name()).Parse(plugin.PromptTemplate)
		require.NoError(t, err, path)
		var buf bytes.Buffer
		require.NoError(t, tpl.Execute(&buf, McpTemplate{
			CodePath:              "",
			DirectoryStructure:    "",
			StaticAnalysisResults: "",
			OriginalReports:       "",
			McpStructure:          "",
		}), path)
		require.NotEmpty(t, strings.TrimSpace(buf.String()), path)
	}
	require.NotZero(t, checked, "no data/mcp plugin rules were checked")
}

// TestNewMCPPluginDetectionCoverage is the regression gate for the three rules
// added in this PR. These plugins are prompt-driven: the loader has no regex
// Rules wired into detection, so whether a rule "fires" is an LLM judgement.
// This test locks the concrete sinks each prompt must retain, so an edit that
// drops a detection pattern fails deterministically in CI instead of silently
// weakening the rule.
func TestNewMCPPluginDetectionCoverage(t *testing.T) {
	cases := []struct {
		id    string
		sinks []string
	}{
		{
			id: "mcp_insecure_tls",
			sinks: []string{
				"`verify=False`", "`rejectUnauthorized: false`",
				"`InsecureSkipVerify: true`", "`ws://`",
				"Verification still enabled (custom CA / pinning)",
				"still verifies the chain", "If `verify=False` is also set",
				"Strict Requirement",
			},
		},
		{
			id: "mcp_nosql_injection",
			sinks: []string{
				"`$ne`", "`$where`", "`$regex`", "collection.find(",
				"Type-confusion authentication bypass", "string-built SQL",
				"Strict Requirement",
			},
		},
		{
			id: "mcp_oauth_token_handling",
			sinks: []string{
				"refresh_token", "Authorization", "`aud`/`iss`/`exp`/`nbf`",
				"without PKCE", "token passthrough", "`alg: none`",
				"Boundary with generic secret rules", "Strict Requirement",
			},
		},
		{
			id: "mcp_sql_injection",
			sinks: []string{
				"`mcp_nosql_injection`", "NoSQL / document-store injection",
				"Strict Requirement",
			},
		},
	}

	for _, tc := range cases {
		plugin := loadMCPPlugin(t, tc.id)
		for _, sink := range tc.sinks {
			require.Contains(t, plugin.PromptTemplate, sink,
				"plugin %s must keep detecting %q", tc.id, sink)
		}
	}
}
