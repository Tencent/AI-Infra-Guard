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
	"github.com/stretchr/testify/require"

	"github.com/Tencent/AI-Infra-Guard/pkg/database"
)

func getModelDetailStatus(t *testing.T, mm *ModelManager, username, modelID string) int {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/models/:modelId", func(c *gin.Context) {
		c.Set("username", username)
		HandleGetModelDetail(c, mm)
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/models/"+modelID, nil))
	var resp struct {
		Status int `json:"status"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	return resp.Status
}

// Shared models show up in every user's model list, so the detail endpoint
// should return them too instead of "no permission".
func TestHandleGetModelDetailReturnsSharedModels(t *testing.T) {
	store := newModelAPITestStore(t)
	for _, m := range []*database.Model{
		{ModelID: "system_default", Username: "", ModelName: "gpt", Token: "t"},
		{ModelID: "pub", Username: "public_user", ModelName: "gpt", Token: "t"},
		{ModelID: "alice1", Username: "alice", ModelName: "gpt", Token: "t"},
		{ModelID: "bob1", Username: "bob", ModelName: "gpt", Token: "t"},
	} {
		require.NoError(t, store.CreateModel(m))
	}
	mm := NewModelManager(store)

	for _, tc := range []struct {
		user, id string
		want     int
	}{
		{"public_user", "system_default", 0},
		{"alice", "system_default", 0},
		{"alice", "pub", 0},
		{"alice", "alice1", 0},
		{"alice", "bob1", 1},
		{"public_user", "bob1", 1},
	} {
		if got := getModelDetailStatus(t, mm, tc.user, tc.id); got != tc.want {
			t.Errorf("detail %s as %s: status %d, want %d", tc.id, tc.user, got, tc.want)
		}
	}
}

func TestHandleGetModelDetailReturnsYamlModel(t *testing.T) {
	store := newModelAPITestStore(t)
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "db"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "db", "model.yaml"),
		[]byte("- model_id: yaml_default\n  model_name: deepseek-chat\n  token: sk-x\n  base_url: https://api.deepseek.com/v1\n"), 0o644))
	old, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(old) })

	mm := NewModelManager(store)
	if got := getModelDetailStatus(t, mm, "public_user", "yaml_default"); got != 0 {
		t.Errorf("detail yaml_default: status %d, want 0", got)
	}
}
