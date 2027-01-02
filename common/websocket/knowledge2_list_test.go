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

package websocket

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runHandleList(t *testing.T, root string, loadFile func(string) (interface{}, error)) (int, map[string]interface{}) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/list", HandleList(root, loadFile))

	req := httptest.NewRequest(http.MethodGet, "/list", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	var body map[string]interface{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	return rec.Code, body
}

func TestHandleListSkipsNilItemsFromMcpLoadFile(t *testing.T) {
	dir := t.TempDir()

	validYAML := `info:
  id: demo-plugin
  name: Demo Plugin
  description: demo
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "demo.yaml"), []byte(validYAML), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("ignore me"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".DS_Store"), []byte("junk"), 0o644))

	code, body := runHandleList(t, dir, McpLoadFile)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, float64(0), body["status"])

	data, ok := body["data"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, float64(1), data["total"])

	items, ok := data["items"].([]interface{})
	require.True(t, ok)
	require.Len(t, items, 1)
	assert.NotNil(t, items[0])
}

func TestHandleListSkipsNilItemsFromPromptCollectionLoadFile(t *testing.T) {
	dir := t.TempDir()

	validJSON := `{"product":"demo","prompt":"hello"}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sample.json"), []byte(validJSON), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("ignore me"), 0o644))

	code, body := runHandleList(t, dir, promptCollectionLoadFile)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, float64(0), body["status"])

	data, ok := body["data"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, float64(1), data["total"])

	items, ok := data["items"].([]interface{})
	require.True(t, ok)
	require.Len(t, items, 1)
	item, ok := items[0].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "sample", item["id"])
}

func TestHandleListReturnsEmptyArrayWhenAllFilesSkipped(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".gitkeep"), []byte(""), 0o644))

	code, body := runHandleList(t, dir, McpLoadFile)
	require.Equal(t, http.StatusOK, code)

	data, ok := body["data"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, float64(0), data["total"])

	items, ok := data["items"].([]interface{})
	require.True(t, ok, "expected JSON empty array [] rather than null")
	assert.Empty(t, items)
}
