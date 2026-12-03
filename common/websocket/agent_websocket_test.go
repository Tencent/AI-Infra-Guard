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
	"testing"

	"github.com/gin-gonic/gin"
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
