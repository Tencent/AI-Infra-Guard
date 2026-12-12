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
	"os"
	"testing"
	"time"

	"github.com/Tencent/AI-Infra-Guard/pkg/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

func TestRedactTaskParams(t *testing.T) {
	params := map[string]interface{}{
		"agent_id":   "demo-agent",
		"agent_data": "provider: dify\napi_key: SECRET-AGENT\n",
		"eval_model": map[string]interface{}{
			"model":    "gpt-4o",
			"token":    "SECRET-EVAL",
			"base_url": "https://eval",
		},
		"model": []interface{}{
			map[string]interface{}{"model": "m1", "api_key": "SECRET-MODEL-1"},
			map[string]interface{}{"model": "m2", "API_KEY": "SECRET-MODEL-2"},
		},
		"skills": []interface{}{"code-audit"},
		"prompt": "plain prompt without secrets",
	}

	redacted := redactTaskParams(params)
	encoded, err := json.Marshal(redacted)
	require.NoError(t, err)

	assert.NotContains(t, string(encoded), "SECRET")
	assert.Equal(t, maskedParamValue, redacted["agent_data"])
	assert.Equal(t, "demo-agent", redacted["agent_id"])
	assert.Equal(t, "gpt-4o", redacted["eval_model"].(map[string]interface{})["model"])
	assert.Equal(t, maskedParamValue, redacted["eval_model"].(map[string]interface{})["token"])
	assert.Equal(t, "m1", redacted["model"].([]interface{})[0].(map[string]interface{})["model"])
	assert.Equal(t, maskedParamValue, redacted["model"].([]interface{})[1].(map[string]interface{})["API_KEY"])
	assert.Equal(t, "plain prompt without secrets", redacted["prompt"])
}

func TestRedactTaskParamsDoesNotMutateInput(t *testing.T) {
	// Dispatch still needs the real credentials, so redaction must copy.
	params := map[string]interface{}{
		"agent_data": "api_key: SECRET-KEEP\n",
		"eval_model": map[string]interface{}{"token": "SECRET-EVAL"},
	}

	_ = redactTaskParams(params)

	assert.Equal(t, "api_key: SECRET-KEEP\n", params["agent_data"])
	assert.Equal(t, "SECRET-EVAL", params["eval_model"].(map[string]interface{})["token"])
}

func TestGetTaskDetailRedactsLegacyParams(t *testing.T) {
	f, err := os.CreateTemp("", "detail-redact-*.db")
	require.NoError(t, err)
	dbPath := f.Name()
	f.Close()
	defer os.Remove(dbPath)

	db, err := database.InitDB(database.NewConfig(dbPath))
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()

	ts := database.NewTaskStore(db)
	require.NoError(t, ts.Init())

	// Row written before the storage change still holds the raw credentials.
	raw := map[string]interface{}{
		"agent_id":   "demo-agent",
		"agent_data": "provider: dify\napi_key: SECRET-LEGACY\n",
		"eval_model": map[string]interface{}{"model": "e", "token": "SECRET-EVAL"},
	}
	rawJSON, err := json.Marshal(raw)
	require.NoError(t, err)
	now := time.Now().UnixMilli()
	require.NoError(t, ts.CreateSession(&database.Session{
		ID:        "sess-legacy",
		Username:  "u1",
		Title:     "t",
		TaskType:  "Agent-Scan",
		Content:   "c",
		Params:    datatypes.JSON(rawJSON),
		Status:    "done",
		CreatedAt: now,
		UpdatedAt: now,
	}))

	tm := &TaskManager{taskStore: ts}
	detail, err := tm.GetTaskDetail("sess-legacy", "u1", "trace")
	require.NoError(t, err)

	params, ok := detail["params"].(map[string]interface{})
	require.True(t, ok)
	encoded, err := json.Marshal(params)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "SECRET")
	assert.Equal(t, maskedParamValue, params["agent_data"])
	assert.Equal(t, maskedParamValue, params["eval_model"].(map[string]interface{})["token"])
	assert.Equal(t, "demo-agent", params["agent_id"])
}
