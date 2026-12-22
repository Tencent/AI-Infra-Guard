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

package vulstruct

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// is_internal 的规则不依赖版本号，version 为空时也必须照常求值：
// 否则本机（loopback）扫描也会命中只带 is_internal=="true" 的部署安全提示。
//
// 参考 data/fingerprints/clawdbot.yaml 与 mcp.yaml：这两个指纹没有 version 提取器，
// 每次扫描 version 都是 ""。

var clawdbotInternalOnlyYAML = []byte(`
info:
  name: clawdbot
  cve: CLAWDBOT-2026-0001
  summary: Clawdbot Gateway exposed on internal network
  severity: HIGH
rule: is_internal=="true"
references: []
`)

var clawdbotInternalFalseYAML = []byte(`
info:
  name: clawdbot
  cve: CLAWDBOT-2026-0002
  summary: Clawdbot Gateway reachable from outside
  severity: MEDIUM
rule: is_internal=="false"
references: []
`)

var clawdbotVersionOnlyYAML = []byte(`
info:
  name: clawdbot
  cve: CLAWDBOT-2026-0003
  summary: Clawdbot version range vulnerability
  severity: HIGH
rule: version < "2.0.0"
references: []
`)

var clawdbotInternalAndVersionYAML = []byte(`
info:
  name: clawdbot
  cve: CLAWDBOT-2026-0004
  summary: Clawdbot internal-only version range vulnerability
  severity: HIGH
rule: is_internal=="true" && version < "2.0.0"
references: []
`)

func TestGetAdvisories_EmptyVersion_StillEvaluatesIsInternal(t *testing.T) {
	ae := newEngineFromYAMLs(t, clawdbotInternalOnlyYAML)

	// Loopback scan: version is empty and the target is not internal.
	results, err := ae.GetAdvisories("clawdbot", "", false)
	require.NoError(t, err)
	assert.Empty(t, results, "is_internal==\"true\" must not fire on a loopback scan with an empty version")

	results, err = ae.GetAdvisories("clawdbot", "", true)
	require.NoError(t, err)
	assert.Len(t, results, 1, "is_internal==\"true\" must still fire on an internal target")
}

func TestGetAdvisories_EmptyVersion_EvaluatesIsInternalFalse(t *testing.T) {
	ae := newEngineFromYAMLs(t, clawdbotInternalFalseYAML)

	results, err := ae.GetAdvisories("clawdbot", "", false)
	require.NoError(t, err)
	assert.Len(t, results, 1)

	results, err = ae.GetAdvisories("clawdbot", "", true)
	require.NoError(t, err)
	assert.Empty(t, results)
}

func TestGetAdvisories_EmptyVersion_VersionOnlyRuleStillReturns(t *testing.T) {
	ae := newEngineFromYAMLs(t, clawdbotVersionOnlyYAML)

	// 版本未知时版本条件无从判断，保持原有的保守行为：返回该提示。
	results, err := ae.GetAdvisories("clawdbot", "", false)
	require.NoError(t, err)
	assert.Len(t, results, 1)
}

func TestGetAdvisories_EmptyVersion_IsInternalAndVersion(t *testing.T) {
	ae := newEngineFromYAMLs(t, clawdbotInternalAndVersionYAML)

	// 版本未知按保守命中处理，但 is_internal 仍然能排除：
	// false && true => false
	results, err := ae.GetAdvisories("clawdbot", "", false)
	require.NoError(t, err)
	assert.Empty(t, results)

	results, err = ae.GetAdvisories("clawdbot", "", true)
	require.NoError(t, err)
	assert.Len(t, results, 1)
}

func TestGetAdvisories_EmptyVersion_NoRuleStillReturns(t *testing.T) {
	ae := newEngineFromYAMLs(t, mlflowVulnYAML, mlflowVuln2YAML)

	results, err := ae.GetAdvisories("mlflow", "", true)
	require.NoError(t, err)
	assert.Len(t, results, 2)
}
