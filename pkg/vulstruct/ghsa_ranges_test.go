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
	"os"
	"testing"

	"github.com/Tencent/AI-Infra-Guard/common/fingerprints/parser"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRulesCoverGHSAAffectedReleases is an INTEGRATION test against the
// shipped data/vuln and data/vuln_en rules. Each of these rules matched
// fewer releases than GitHub's reviewed advisory lists as affected, so the
// scanner stayed silent on vulnerable deployments whose version it had
// detected. Each case pins a release the advisory lists as affected but the
// old rule missed, and the first fixed release where the advisory has one.
func TestRulesCoverGHSAAffectedReleases(t *testing.T) {
	cases := []struct {
		rule, affected, fixed string
	}{
		{"mlflow/CVE-2024-37059", "3.4.0", ""},        // GHSA-wf7f-8fxf-xfxc
		{"mlflow/CVE-2024-8859", "2.16.2", "2.17.0"},  // GHSA-4rqf-8pfm-p36r
		{"mlflow/CVE-2025-0453", "2.17.1", ""},        // GHSA-49m6-vrr9-2cqm
		{"mlflow/CVE-2025-1473", "2.20.2", "2.20.3"},  // GHSA-969w-gqqr-g6j3
		{"mlflow/CVE-2025-1474", "2.17.2", "2.19.0"},  // GHSA-4rj2-9gcx-5qhx
		{"mlflow/CVE-2025-15036", "3.8.1", "3.9.0"},   // GHSA-vhcx-3pq2-4fvc
		{"mlflow/CVE-2025-15379", "3.7.0", "3.8.2"},   // GHSA-r23q-823p-vmf7
		{"mlflow/CVE-2026-2652", "3.10.1", "3.11.0"},  // GHSA-75cm-x2w3-8mgf
		{"mlflow/CVE-2026-3198", "3.10.1", "3.11.0"},  // GHSA-r5m9-wm49-959f
		{"mlflow/CVE-2026-53995", "3.17.2", "3.18.0"}, // GHSA-wqmh-qccw-pqwf
		{"mlflow/CVE-2026-71211", "3.15.2", ""},       // GHSA-h7x2-h6g9-p789
		{"gradio/CVE-2025-23042", "5.10.0", "5.11.0"}, // GHSA-j2jg-fq62-7c3h
		{"vllm/CVE-2025-30165", "0.9.2", "0.10.0"},    // GHSA-9pcc-gvx5-r5wm
		{"vllm/CVE-2026-94624", "0.31.0", "0.32.0"},   // GHSA-frvg-qw88-hww9
		{"vllm/CVE-2026-9540", "0.18.1", ""},          // GHSA-98f3-hwg4-4rf7
		{"ollama/CVE-2024-8063", "0.3.2", ""},         // GHSA-2xf2-gjm6-g2c6
		{"sglang/CVE-2026-15977", "0.5.23", "1.0.0"},  // GHSA-r8xv-p3w3-58q4
		{"sglang/CVE-2026-105245", "0.5.23", "1.0.0"}, // GHSA-r8xv-p3w3-58q4
	}
	for _, dir := range []string{"../../data/vuln", "../../data/vuln_en"} {
		for _, c := range cases {
			path := dir + "/" + c.rule + ".yaml"
			body, err := os.ReadFile(path)
			require.NoError(t, err)
			ad, err := ReadVersionVul(body)
			require.NoError(t, err)
			require.NotNil(t, ad.RuleCompile, "%s has no version rule", path)
			assert.True(t, ad.RuleCompile.AdvisoryEval(&parser.AdvisoryConfig{Version: c.affected}),
				"%s: %s is affected (rule %q)", path, c.affected, ad.Rule)
			if c.fixed != "" {
				assert.False(t, ad.RuleCompile.AdvisoryEval(&parser.AdvisoryConfig{Version: c.fixed}),
					"%s: %s is fixed (rule %q)", path, c.fixed, ad.Rule)
			}
		}
	}
}
