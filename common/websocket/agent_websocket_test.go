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
	"strings"
	"testing"

	"github.com/Tencent/AI-Infra-Guard/common/utils"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

type agentTemplateField struct {
	Field    string `json:"field"`
	Required bool   `json:"required"`
}

type agentTemplate struct {
	Name   string               `json:"name"`
	Fields []agentTemplateField `json:"fields"`
}

func fetchAgentTemplates(t *testing.T, language string) map[string]agentTemplate {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/agent/template", HandleAgentTemplate)

	request := httptest.NewRequest(http.MethodGet, "/agent/template?language="+language, nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code)

	var templates map[string]agentTemplate
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &templates), "template JSON for %q must parse", language)
	return templates
}

func templateFields(tpl agentTemplate) map[string]agentTemplateField {
	fields := make(map[string]agentTemplateField, len(tpl.Fields))
	for _, f := range tpl.Fields {
		fields[f.Field] = f
	}
	return fields
}

// The agent form is built from these templates. The WebSocket template reuses
// the HTTP endpoint fields that the agent-scan WebSocket client reads, without
// the HTTP method.
func TestHandleAgentTemplateServesWebSocketTemplate(t *testing.T) {
	// HandleAgentTemplate reads the template files relative to the repository root.
	wd, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir("../.."))
	defer os.Chdir(wd)

	for _, language := range []string{"en", "zh"} {
		t.Run(language, func(t *testing.T) {
			templates := fetchAgentTemplates(t, language)
			require.Contains(t, templates, "websocket")
			require.Contains(t, templates, "http")

			wsFields := templateFields(templates["websocket"])
			httpFields := templateFields(templates["http"])

			require.True(t, wsFields["label"].Required)
			require.True(t, wsFields["url"].Required)
			for _, shared := range []string{"label", "url", "headers", "body", "transform_response", "timeout_ms"} {
				require.Contains(t, httpFields, shared)
				require.Contains(t, wsFields, shared)
			}
			require.Contains(t, wsFields, "extra.max_messages")
			require.NotContains(t, wsFields, "method")
		})
	}
}

// TestAgentConnectivityWebSocketEndpoint runs the real connectivity check
// (uv + agent-scan/test_client_connect.py) against a local WebSocket agent,
// with the YAML the agent form produces for the WebSocket template.
// It needs a synced agent-scan directory, so it only runs when
// AIG_AGENT_SCAN_DIR points at one.
func TestAgentConnectivityWebSocketEndpoint(t *testing.T) {
	if strings.TrimSpace(os.Getenv(utils.AgentScanDirEnv)) == "" {
		t.Skipf("set %s to an agent-scan directory to run the WebSocket connectivity check", utils.AgentScanDirEnv)
	}
	if _, err := utils.ResolveUvBin(); err != nil {
		t.Skipf("uv not available: %v", err)
	}

	received := make(chan string, 4)
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var msg struct {
			Message string `json:"message"`
		}
		if err := conn.ReadJSON(&msg); err != nil {
			return
		}
		received <- msg.Message
		_ = conn.WriteJSON(map[string]string{"type": "done", "answer": "echo: " + msg.Message})
	}))
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")

	configFor := func(token string) string {
		return `targets:
  - id: websocket
    config:
      label: wsagent
      url: ` + wsURL + `/chat
      headers:
        Authorization: Bearer ` + token + `
      body: "{\n  \"message\": \"{{prompt}}\"\n}"
      transform_response: answer
      extra:
        max_messages: 20
      timeout_ms: 30000
      delay: 0
`
	}

	success, message, err := testAgentConnectivity(configFor("test-token"))
	require.NoError(t, err)
	require.True(t, success, message)
	require.Equal(t, "Only return 1", <-received)

	success, message, err = testAgentConnectivity(configFor("wrong-token"))
	require.NoError(t, err)
	require.False(t, success)
	require.Contains(t, message, "401")
}
