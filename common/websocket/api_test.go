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

package websocket

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Tencent/AI-Infra-Guard/pkg/database"
	"github.com/gin-gonic/gin"
	gorillaws "github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

func init() {
	gin.SetMode(gin.TestMode)
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// newTestTaskManager builds a minimal TaskManager backed by an in-memory DB.
func newTestTaskManager(t *testing.T) (*TaskManager, func()) {
	t.Helper()

	f, err := os.CreateTemp("", "ws-testdb-*.db")
	require.NoError(t, err)
	dbPath := f.Name()
	f.Close()

	cfg := database.NewConfig(dbPath)
	db, err := database.InitDB(cfg)
	require.NoError(t, err)

	ts := database.NewTaskStore(db)
	require.NoError(t, ts.Init())

	ms := database.NewModelStore(db)
	require.NoError(t, ms.Init())

	am := NewAgentManager()
	sseM := NewSSEManager()
	tm := NewTaskManager(am, ts, ms, nil, sseM)

	cleanup := func() {
		sqlDB, _ := db.DB()
		if sqlDB != nil {
			sqlDB.Close()
		}
		os.Remove(dbPath)
	}
	return tm, cleanup
}

// newRouter wires the three task-API handlers onto a minimal gin engine.
func newRouter(tm *TaskManager) *gin.Engine {
	r := gin.New()
	r.POST("/api/v1/app/taskapi/tasks", func(c *gin.Context) {
		SubmitTask(c, tm)
	})
	r.GET("/api/v1/app/taskapi/status/:id", func(c *gin.Context) {
		GetTaskStatus(c, tm)
	})
	r.GET("/api/v1/app/taskapi/result/:id", func(c *gin.Context) {
		GetTaskResult(c, tm)
	})
	return r
}

// postJSON sends a JSON POST and returns the recorder.
func postJSON(t *testing.T, r *gin.Engine, path string, body interface{}) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// decodeAPIResponse decodes the response body into an APIResponse-like map.
func decodeAPIResponse(t *testing.T, w *httptest.ResponseRecorder) map[string]interface{} {
	t.Helper()
	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	return resp
}

// ---------------------------------------------------------------------------
// isValidSessionID (internal helper, white-box test)
// ---------------------------------------------------------------------------

func TestIsValidSessionID(t *testing.T) {
	cases := []struct {
		id    string
		valid bool
	}{
		{"abc123", true},
		{"abc-123_XYZ", true},
		{"a", true},
		// Exactly 50 chars – valid
		{"12345678901234567890123456789012345678901234567890", true},
		// 51 chars – invalid
		{"123456789012345678901234567890123456789012345678901", false},
		{"", false},
		{"has space", false},
		{"has/slash", false},
		{"has.dot", false},
		{"has@at", false},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			assert.Equal(t, tc.valid, isValidSessionID(tc.id))
		})
	}
}

// ---------------------------------------------------------------------------
// SubmitTask – invalid / missing body
// ---------------------------------------------------------------------------

func TestSubmitTask_InvalidJSON(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	r := newRouter(tm)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/app/taskapi/tasks",
		bytes.NewBufferString("not-json"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	resp := decodeAPIResponse(t, w)
	assert.Equal(t, float64(1), resp["status"])
}

func TestSubmitTask_InvalidTaskType(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	r := newRouter(tm)

	body := map[string]interface{}{
		"type":    "unknown_type",
		"content": map[string]interface{}{},
	}
	w := postJSON(t, r, "/api/v1/app/taskapi/tasks", body)
	assert.Equal(t, http.StatusOK, w.Code)
	resp := decodeAPIResponse(t, w)
	assert.Equal(t, float64(1), resp["status"])
	assert.Contains(t, resp["message"], "unsupported task type")
}

func TestSubmitTask_MCPScan_MissingModelFields(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	r := newRouter(tm)

	// model.model and model.token are required for mcp_scan
	body := map[string]interface{}{
		"type": "mcp_scan",
		"content": map[string]interface{}{
			"prompt": "scan this",
			"model":  map[string]interface{}{}, // empty – missing required fields
		},
	}
	w := postJSON(t, r, "/api/v1/app/taskapi/tasks", body)
	assert.Equal(t, http.StatusOK, w.Code)
	resp := decodeAPIResponse(t, w)
	assert.Equal(t, float64(1), resp["status"])
	assert.Contains(t, resp["message"], "model.token")
}

func TestSubmitTask_MCPScan_MissingToken(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	r := newRouter(tm)

	body := map[string]interface{}{
		"type": "mcp_scan",
		"content": map[string]interface{}{
			"prompt": "scan this",
			"model": map[string]interface{}{
				"model": "gpt-4",
				// token intentionally omitted
			},
		},
	}
	w := postJSON(t, r, "/api/v1/app/taskapi/tasks", body)
	resp := decodeAPIResponse(t, w)
	assert.Equal(t, float64(1), resp["status"])
}

func TestSubmitTask_AIInfraScan_NoAgents(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	r := newRouter(tm)

	// ai_infra_scan is valid but no agents are registered → should fail at dispatch
	body := map[string]interface{}{
		"type": "ai_infra_scan",
		"content": map[string]interface{}{
			"target":  []string{"http://127.0.0.1:9999"},
			"timeout": 5,
		},
	}
	w := postJSON(t, r, "/api/v1/app/taskapi/tasks", body)
	assert.Equal(t, http.StatusOK, w.Code)
	resp := decodeAPIResponse(t, w)
	// No agents available → status=1, message contains "Agent"
	assert.Equal(t, float64(1), resp["status"])
}

func TestSubmitTask_ModelRedteam_NoAgents(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	r := newRouter(tm)

	body := map[string]interface{}{
		"type": "model_redteam_report",
		"content": map[string]interface{}{
			"model": []map[string]interface{}{
				{"model": "gpt-4", "token": "sk-x", "base_url": "https://api.openai.com/v1"},
			},
			"eval_model": map[string]interface{}{
				"model": "gpt-4", "token": "sk-x",
			},
			"dataset": map[string]interface{}{
				"dataFile": []string{"JailBench-Tiny"}, "numPrompts": 10, "randomSeed": 42,
			},
		},
	}
	w := postJSON(t, r, "/api/v1/app/taskapi/tasks", body)
	assert.Equal(t, http.StatusOK, w.Code)
	resp := decodeAPIResponse(t, w)
	// No agents → fail
	assert.Equal(t, float64(1), resp["status"])
}

func TestSubmitTask_AgentScan_EmptyAgentID(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	r := newRouter(tm)

	body := map[string]interface{}{
		"type": "agent_scan",
		"content": map[string]interface{}{
			"agent_id": "",
		},
	}
	w := postJSON(t, r, "/api/v1/app/taskapi/tasks", body)
	resp := decodeAPIResponse(t, w)
	assert.Equal(t, float64(1), resp["status"])
	assert.Contains(t, resp["message"], "agent_id")
}

func TestSubmitTask_AgentScan_UnknownSkill(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	content := map[string]interface{}{"agent_config": "provider: dify", "skills": []string{"no-such-skill"}}
	resp := decodeAPIResponse(t, postJSON(t, newRouter(tm), "/api/v1/app/taskapi/tasks", map[string]interface{}{"type": "agent_scan", "content": content}))
	assert.Equal(t, float64(1), resp["status"])
	assert.Contains(t, resp["message"], "unknown skill: no-such-skill")
}

// ---------------------------------------------------------------------------
// GetTaskStatus
// ---------------------------------------------------------------------------

func TestGetTaskStatus_EmptyID(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	r := newRouter(tm)

	// Gin will not match the route with empty param; test with placeholder
	req := httptest.NewRequest(http.MethodGet, "/api/v1/app/taskapi/status/", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	// No route match → 404
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestGetTaskStatus_InvalidIDFormat(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	r := newRouter(tm)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/app/taskapi/status/invalid@id!", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	resp := decodeAPIResponse(t, w)
	assert.Equal(t, float64(1), resp["status"])
	assert.Contains(t, resp["message"], "invalid session ID format")
}

func TestGetTaskStatus_NotFound(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	r := newRouter(tm)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/app/taskapi/status/no-such-id", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	resp := decodeAPIResponse(t, w)
	assert.Equal(t, float64(1), resp["status"])
	assert.Contains(t, resp["message"], "task not found")
}

func TestGetTaskStatus_ExistingSession(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	r := newRouter(tm)

	// Seed DB directly
	require.NoError(t, tm.taskStore.CreateUser(&database.User{
		UserID: "api-u1", Username: "apiuser", Email: "api@t.com",
	}))
	require.NoError(t, tm.taskStore.CreateSession(&database.Session{
		ID:       "valid-session-id",
		Username: "apiuser",
		Title:    "Test API Task",
		TaskType: "ai_infra_scan",
		Content:  "http://127.0.0.1",
		Status:   "todo",
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/app/taskapi/status/valid-session-id", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	resp := decodeAPIResponse(t, w)
	assert.Equal(t, float64(0), resp["status"])
	data, ok := resp["data"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "valid-session-id", data["session_id"])
	assert.Equal(t, "todo", data["status"])
}

// ---------------------------------------------------------------------------
// GetTaskResult
// ---------------------------------------------------------------------------

func TestGetTaskResult_InvalidIDFormat(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	r := newRouter(tm)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/app/taskapi/result/bad-id-here!", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	resp := decodeAPIResponse(t, w)
	assert.Equal(t, float64(1), resp["status"])
	assert.Contains(t, resp["message"], "invalid session ID format")
}

func TestGetTaskResult_NoResults(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	r := newRouter(tm)

	// Session exists but no resultUpdate events
	require.NoError(t, tm.taskStore.CreateUser(&database.User{
		UserID: "api-u2", Username: "apiuser2", Email: "api2@t.com",
	}))
	require.NoError(t, tm.taskStore.CreateSession(&database.Session{
		ID:       "session-no-result",
		Username: "apiuser2",
		Title:    "Task without result",
		TaskType: "mcp_scan",
		Content:  "test",
		Status:   "doing",
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/app/taskapi/result/session-no-result", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	resp := decodeAPIResponse(t, w)
	assert.Equal(t, float64(1), resp["status"])
}

func TestGetTaskResult_WithResult(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	r := newRouter(tm)

	require.NoError(t, tm.taskStore.CreateUser(&database.User{
		UserID: "api-u3", Username: "apiuser3", Email: "api3@t.com",
	}))
	require.NoError(t, tm.taskStore.CreateSession(&database.Session{
		ID:       "session-with-result",
		Username: "apiuser3",
		Title:    "Done Task",
		TaskType: "ai_infra_scan",
		Content:  "test",
		Status:   "done",
	}))

	// Store a resultUpdate event
	resultPayload := map[string]interface{}{
		"findings": []string{"vuln-A", "vuln-B"},
		"score":    99,
	}
	eventJSON, err := json.Marshal(resultPayload)
	require.NoError(t, err)

	require.NoError(t, tm.taskStore.CreateTaskMessage(&database.TaskMessage{
		ID:        "result-ev-1",
		SessionID: "session-with-result",
		Type:      "resultUpdate",
		EventData: datatypes.JSON(eventJSON),
		Timestamp: 1000,
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/app/taskapi/result/session-with-result", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	resp := decodeAPIResponse(t, w)
	assert.Equal(t, float64(0), resp["status"])
	data, ok := resp["data"].(map[string]interface{})
	require.True(t, ok)
	findings, ok := data["findings"].([]interface{})
	require.True(t, ok)
	assert.Len(t, findings, 2)
	assert.Equal(t, float64(99), data["score"])
}

// ---------------------------------------------------------------------------
// resolveTaskAPIUsername
// ---------------------------------------------------------------------------

func TestResolveTaskAPIUsername_Default(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	assert.Equal(t, "api_user", resolveTaskAPIUsername(c))
}

func TestResolveTaskAPIUsername_FromHeader(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("username", "header-user")
	c.Request = req
	assert.Equal(t, "header-user", resolveTaskAPIUsername(c))
}

func TestResolveTaskAPIUsername_FromContext(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	c.Set("api_user", "ctx-user")
	assert.Equal(t, "ctx-user", resolveTaskAPIUsername(c))
}

// ---------------------------------------------------------------------------
// Task API model extras & mcp_scan language forwarding
// ---------------------------------------------------------------------------

func attachMockAgent(t *testing.T, tm *TaskManager) (<-chan WSMessage, func()) {
	t.Helper()

	received := make(chan WSMessage, 4)
	upgrader := gorillaws.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			var msg WSMessage
			if err := conn.ReadJSON(&msg); err != nil {
				return
			}
			received <- msg
		}
	}))

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	clientConn, _, err := gorillaws.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)

	agentConn := &AgentConnection{
		conn:     clientConn,
		agentID:  "test-agent-1",
		isActive: true,
	}
	tm.agentManager.mu.Lock()
	tm.agentManager.connections["test-agent-1"] = agentConn
	tm.agentManager.mu.Unlock()

	cleanup := func() {
		clientConn.Close()
		srv.Close()
	}
	return received, cleanup
}

func seedDefaultModelWithExtras(t *testing.T, tm *TaskManager, username string) {
	t.Helper()
	require.NoError(t, tm.taskStore.CreateUser(&database.User{
		UserID:   "uid-" + username,
		Username: username,
		Email:    username + "@example.test",
	}))
	require.NoError(t, tm.modelStore.CreateModel(&database.Model{
		ModelID:      "default-model-" + username,
		Username:     username,
		ModelName:    "openrouter/claude",
		Token:        "default-token",
		BaseURL:      "https://openrouter.ai/api/v1",
		Limit:        500,
		ExtraHeaders: map[string]string{"X-Title": "AI-Infra-Guard"},
		ExtraBody:    map[string]any{"provider.order": []any{"anthropic"}},
	}))
}

func readAssignedTask(t *testing.T, ch <-chan WSMessage) TaskContent {
	t.Helper()
	select {
	case msg := <-ch:
		require.Equal(t, WSMsgTypeTaskAssign, msg.Type)
		raw, err := json.Marshal(msg.Content)
		require.NoError(t, err)
		var content TaskContent
		require.NoError(t, json.Unmarshal(raw, &content))
		return content
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for task_assign message")
		return TaskContent{}
	}
}

func TestResolveDefaultTaskAPIModel_PreservesExtras(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	seedDefaultModelWithExtras(t, tm, "api_user")

	got, err := resolveDefaultTaskAPIModel(tm, "api_user")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "openrouter/claude", got.Model)
	assert.Equal(t, map[string]string{"X-Title": "AI-Infra-Guard"}, got.ExtraHeaders)
	assert.Equal(t, map[string]any{"provider.order": []any{"anthropic"}}, got.ExtraBody)
}

func TestSubmitTask_MCPScan_ForwardsLanguageAndDefaultModelExtras(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	received, closeAgent := attachMockAgent(t, tm)
	defer closeAgent()
	seedDefaultModelWithExtras(t, tm, "api_user")

	body := map[string]interface{}{
		"type": "mcp_scan",
		"content": map[string]interface{}{
			"prompt":   "https://mcp.example.test/sse",
			"language": "en",
		},
	}
	w := postJSON(t, newRouter(tm), "/api/v1/app/taskapi/tasks", body)
	resp := decodeAPIResponse(t, w)
	require.Equal(t, float64(0), resp["status"], "unexpected error: %v", resp["message"])

	assigned := readAssignedTask(t, received)
	assert.Equal(t, "en", assigned.CountryIsoCode)

	modelMap, ok := assigned.Params["model"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, map[string]interface{}{"X-Title": "AI-Infra-Guard"}, modelMap["extra_headers"])
	assert.Equal(t, map[string]interface{}{"provider.order": []interface{}{"anthropic"}}, modelMap["extra_body"])

	dataMap := resp["data"].(map[string]interface{})
	session, err := tm.taskStore.GetSession(dataMap["session_id"].(string))
	require.NoError(t, err)
	assert.Equal(t, "en", session.CountryIsoCode)
}

func TestSubmitTask_ExplicitAndDefaultModelExtrasAcrossTaskTypes(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()
	received, closeAgent := attachMockAgent(t, tm)
	defer closeAgent()
	seedDefaultModelWithExtras(t, tm, "api_user")
	r := newRouter(tm)

	t.Run("ai_infra_scan explicit model extras", func(t *testing.T) {
		body := map[string]interface{}{
			"type": "ai_infra_scan",
			"content": map[string]interface{}{
				"target":  []string{"http://127.0.0.1:8080"},
				"timeout": 10,
				"model": map[string]interface{}{
					"model":         "custom-model",
					"token":         "custom-token",
					"base_url":      "https://api.example.test/v1",
					"extra_headers": map[string]string{"X-Env": "prod"},
					"extra_body":    map[string]any{"reasoning.effort": "low"},
				},
			},
		}
		resp := decodeAPIResponse(t, postJSON(t, r, "/api/v1/app/taskapi/tasks", body))
		require.Equal(t, float64(0), resp["status"], "unexpected error: %v", resp["message"])

		assigned := readAssignedTask(t, received)
		modelMap, ok := assigned.Params["model"].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, map[string]interface{}{"X-Env": "prod"}, modelMap["extra_headers"])
		assert.Equal(t, map[string]interface{}{"reasoning.effort": "low"}, modelMap["extra_body"])
	})

	t.Run("ai_infra_scan default model fallback preserves extras", func(t *testing.T) {
		body := map[string]interface{}{
			"type": "ai_infra_scan",
			"content": map[string]interface{}{
				"target":  []string{"http://127.0.0.1:8080"},
				"timeout": 10,
			},
		}
		resp := decodeAPIResponse(t, postJSON(t, r, "/api/v1/app/taskapi/tasks", body))
		require.Equal(t, float64(0), resp["status"], "unexpected error: %v", resp["message"])

		assigned := readAssignedTask(t, received)
		modelMap, ok := assigned.Params["model"].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, map[string]interface{}{"X-Title": "AI-Infra-Guard"}, modelMap["extra_headers"])
		assert.Equal(t, map[string]interface{}{"provider.order": []interface{}{"anthropic"}}, modelMap["extra_body"])
	})

	t.Run("agent_scan explicit and fallback eval_model extras", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			evalModel   map[string]interface{}
			wantHeaders map[string]interface{}
			wantBody    map[string]interface{}
		}{
			{
				name: "explicit",
				evalModel: map[string]interface{}{
					"model":         "gpt-4o",
					"token":         "tok",
					"base_url":      "https://api.example.test/v1",
					"extra_headers": map[string]string{"X-Agent": "scan"},
					"extra_body":    map[string]any{"temperature": 0.2},
				},
				wantHeaders: map[string]interface{}{"X-Agent": "scan"},
				wantBody:    map[string]interface{}{"temperature": 0.2},
			},
			{
				name:        "default fallback",
				evalModel:   map[string]interface{}{},
				wantHeaders: map[string]interface{}{"X-Title": "AI-Infra-Guard"},
				wantBody:    map[string]interface{}{"provider.order": []interface{}{"anthropic"}},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				body := map[string]interface{}{
					"type": "agent_scan",
					"content": map[string]interface{}{
						"agent_config": "provider: dify\nbase_url: http://127.0.0.1:9999",
						"eval_model":   tc.evalModel,
						"language":     "en",
					},
				}
				resp := decodeAPIResponse(t, postJSON(t, r, "/api/v1/app/taskapi/tasks", body))
				require.Equal(t, float64(0), resp["status"], "unexpected error: %v", resp["message"])

				assigned := readAssignedTask(t, received)
				evalMap, ok := assigned.Params["eval_model"].(map[string]interface{})
				require.True(t, ok)
				assert.Equal(t, tc.wantHeaders, evalMap["extra_headers"])
				assert.Equal(t, tc.wantBody, evalMap["extra_body"])
			})
		}
	})

	t.Run("skill_scan explicit and fallback model extras", func(t *testing.T) {
		body := map[string]interface{}{
			"type": "skill_scan",
			"content": map[string]interface{}{
				"prompt":   "https://github.com/example/skill",
				"language": "en",
				"model": map[string]interface{}{
					"model":         "skill-model",
					"token":         "skill-token",
					"base_url":      "https://api.example.test/v1",
					"extra_headers": map[string]string{"X-Skill": "yes"},
					"extra_body":    map[string]any{"top_p": 0.9},
				},
			},
		}
		resp := decodeAPIResponse(t, postJSON(t, r, "/api/v1/app/taskapi/tasks", body))
		require.Equal(t, float64(0), resp["status"], "unexpected error: %v", resp["message"])

		assigned := readAssignedTask(t, received)
		modelMap, ok := assigned.Params["model"].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, map[string]interface{}{"X-Skill": "yes"}, modelMap["extra_headers"])
		assert.Equal(t, map[string]interface{}{"top_p": 0.9}, modelMap["extra_body"])

		fallbackBody := map[string]interface{}{
			"type": "skill_scan",
			"content": map[string]interface{}{
				"prompt":   "https://github.com/example/skill",
				"language": "en",
			},
		}
		resp = decodeAPIResponse(t, postJSON(t, r, "/api/v1/app/taskapi/tasks", fallbackBody))
		require.Equal(t, float64(0), resp["status"], "unexpected error: %v", resp["message"])

		assigned = readAssignedTask(t, received)
		modelMap, ok = assigned.Params["model"].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, map[string]interface{}{"X-Title": "AI-Infra-Guard"}, modelMap["extra_headers"])
		assert.Equal(t, map[string]interface{}{"provider.order": []interface{}{"anthropic"}}, modelMap["extra_body"])
	})

	t.Run("mcp_scan explicit model extras", func(t *testing.T) {
		body := map[string]interface{}{
			"type": "mcp_scan",
			"content": map[string]interface{}{
				"prompt":   "https://mcp.example.test/sse",
				"language": "en",
				"model": map[string]interface{}{
					"model":         "mcp-model",
					"token":         "mcp-token",
					"base_url":      "https://api.example.test/v1",
					"extra_headers": map[string]string{"X-MCP": "1"},
					"extra_body":    map[string]any{"max_tokens": 256},
				},
			},
		}
		resp := decodeAPIResponse(t, postJSON(t, r, "/api/v1/app/taskapi/tasks", body))
		require.Equal(t, float64(0), resp["status"], "unexpected error: %v", resp["message"])

		assigned := readAssignedTask(t, received)
		assert.Equal(t, "en", assigned.CountryIsoCode)
		modelMap, ok := assigned.Params["model"].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, map[string]interface{}{"X-MCP": "1"}, modelMap["extra_headers"])
		assert.Equal(t, map[string]interface{}{"max_tokens": float64(256)}, modelMap["extra_body"])
	})

	t.Run("explicit empty extras and foreign base_url credential safety", func(t *testing.T) {
		explicitEmpty := map[string]interface{}{
			"type": "ai_infra_scan",
			"content": map[string]interface{}{
				"target":  []string{"http://127.0.0.1:8080"},
				"timeout": 10,
				"model": map[string]interface{}{
					"extra_headers": map[string]string{},
					"extra_body":    map[string]any{},
				},
			},
		}
		resp := decodeAPIResponse(t, postJSON(t, r, "/api/v1/app/taskapi/tasks", explicitEmpty))
		require.Equal(t, float64(0), resp["status"], "unexpected error: %v", resp["message"])

		assigned := readAssignedTask(t, received)
		modelMap, ok := assigned.Params["model"].(map[string]interface{})
		require.True(t, ok)
		assert.NotContains(t, modelMap, "extra_headers")
		assert.NotContains(t, modelMap, "extra_body")

		// Foreign base_url without token must NOT receive the stored default token.
		foreignNoToken := map[string]interface{}{
			"type": "mcp_scan",
			"content": map[string]interface{}{
				"prompt": "https://mcp.example.test/sse",
				"model": map[string]interface{}{
					"model":    "other-model",
					"base_url": "https://other-provider.example.test/v1",
				},
			},
		}
		resp = decodeAPIResponse(t, postJSON(t, r, "/api/v1/app/taskapi/tasks", foreignNoToken))
		assert.Equal(t, float64(1), resp["status"])
		assert.Contains(t, resp["message"], "model.token is required when overriding model.base_url")

		// Foreign base_url with explicit token and omitted model does not inherit default extras.
		foreignWithToken := map[string]interface{}{
			"type": "mcp_scan",
			"content": map[string]interface{}{
				"prompt": "https://mcp.example.test/sse",
				"model": map[string]interface{}{
					"token":    "foreign-token",
					"base_url": "https://other-provider.example.test/v1",
				},
			},
		}
		resp = decodeAPIResponse(t, postJSON(t, r, "/api/v1/app/taskapi/tasks", foreignWithToken))
		require.Equal(t, float64(0), resp["status"], "unexpected error: %v", resp["message"])

		assigned = readAssignedTask(t, received)
		modelMap, ok = assigned.Params["model"].(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, "foreign-token", modelMap["token"])
		assert.NotContains(t, modelMap, "extra_headers")
		assert.NotContains(t, modelMap, "extra_body")

		// agent_scan rejects foreign eval_model.base_url with missing credentials.
		foreignAgent := map[string]interface{}{
			"type": "agent_scan",
			"content": map[string]interface{}{
				"agent_config": "provider: dify\nbase_url: http://127.0.0.1:9999",
				"eval_model": map[string]interface{}{
					"base_url":      "https://other-provider.example.test/v1",
					"extra_headers": map[string]string{"X-Leak": "no"},
				},
			},
		}
		resp = decodeAPIResponse(t, postJSON(t, r, "/api/v1/app/taskapi/tasks", foreignAgent))
		assert.Equal(t, float64(1), resp["status"])
		assert.Contains(t, resp["message"], "overriding eval_model.base_url")
	})
}
