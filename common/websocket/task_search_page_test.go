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
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tencent/AI-Infra-Guard/pkg/database"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// The task list asks search for up to 999 matches, but SearchUserTasksSimple
// used to clamp the page size to 100. A search with more than 100 hits then
// dropped the rest, while the unfiltered list still returned every task.
func TestTaskSearchReturnsMoreThanOneHundredMatches(t *testing.T) {
	tm, cleanup := newTestTaskManager(t)
	defer cleanup()

	if _, err := tm.taskStore.GetUser("public_user"); err != nil {
		require.NoError(t, tm.taskStore.CreateUser(&database.User{
			UserID:   "public-user",
			Username: "public_user",
			Email:    "public@example.com",
		}))
	}

	const matches = 101
	for i := 0; i < matches; i++ {
		require.NoError(t, tm.taskStore.CreateSession(&database.Session{
			ID:       fmt.Sprintf("search-%03d", i),
			Username: "public_user",
			Title:    fmt.Sprintf("needle task %03d", i),
			TaskType: "mcp_scan",
			Content:  "search fixture",
			Status:   "done",
		}))
	}

	router := gin.New()
	router.Use(setupIdentityMiddleware())
	router.GET("/api/v1/app/tasks", func(c *gin.Context) {
		HandleGetTaskList(c, tm)
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/app/tasks?q=needle", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var body struct {
		Status int `json:"status"`
		Data   struct {
			Tasks []map[string]interface{} `json:"tasks"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, 0, body.Status)
	require.Equal(t, matches, len(body.Data.Tasks))
}
