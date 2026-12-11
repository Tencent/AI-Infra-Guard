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
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// These data/vuln_en rules had been replaced by placeholder text: a made-up
// summary, a different severity and `version < "1.2.3"` with a "replace with
// actual version" comment. The English scan must report what the Chinese
// rule reports.
var placeholderTranslatedRules = []string{
	"open-webui/CVE-2024-30256.yaml",
	"ComfyUI-Custom-Scripts/ComfyUI-Custom-Scripts 本地文件读取漏洞.yaml",
	"ComfyUI-Prompt-Preview/ComfyUI-Prompt-Preview 本地文件读取漏洞.yaml",
}

func readRuleFile(t *testing.T, path string) *VersionVul {
	t.Helper()
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	vul, err := ReadVersionVul(body)
	require.NoError(t, err, path)
	return vul
}

func TestTranslatedRulesKeepTheOriginalRule(t *testing.T) {
	for _, rel := range placeholderTranslatedRules {
		t.Run(rel, func(t *testing.T) {
			zh := readRuleFile(t, filepath.Join("../../data/vuln", rel))
			en := readRuleFile(t, filepath.Join("../../data/vuln_en", rel))
			require.Equal(t, zh.Info.FingerPrintName, en.Info.FingerPrintName, "info.name")
			require.Equal(t, zh.Rule, en.Rule, "rule")
			require.Equal(t, zh.Info.Severity, en.Info.Severity, "severity")
			require.Equal(t, zh.Info.CVSS, en.Info.CVSS, "cvss")
		})
	}
}

// CVE-2024-30256 is an authenticated blind SSRF fixed in Open WebUI 0.1.117.
// The placeholder English rule reported it as CRITICAL on every release below
// 1.2.3, which is every Open WebUI release.
func TestOpenWebUICVE202430256FixedIn0_1_117(t *testing.T) {
	for _, dir := range []string{"../../data/vuln/open-webui", "../../data/vuln_en/open-webui"} {
		ae := NewAdvisoryEngine()
		require.NoError(t, ae.LoadFromDirectory(dir))
		for version, want := range map[string]bool{
			"0.1.116": true,
			"0.1.117": false,
			"0.6.5":   false,
			"0.14.0":  false,
		} {
			advisories, err := ae.GetAdvisories("openwebui", version, false)
			require.NoError(t, err)
			got := false
			for _, ad := range advisories {
				if ad.Info.CVEName == "CVE-2024-30256" {
					got = true
				}
			}
			require.Equal(t, want, got, "%s: CVE-2024-30256 on Open WebUI %s", dir, version)
		}
	}
}

func TestLobeHubCVE202639411MatchesFingerprintInBothLanguages(t *testing.T) {
	for _, locale := range []string{"vuln", "vuln_en"} {
		t.Run(locale, func(t *testing.T) {
			ae := NewAdvisoryEngine()
			path := filepath.Join("../../data", locale, "lobehub", "CVE-2026-39411.yaml")
			require.NoError(t, ae.LoadFromDirectory(path))

			for _, version := range []string{"", "2.1.47"} {
				advisories, err := ae.GetAdvisories("LobeChat", version, false)
				require.NoError(t, err)
				require.Len(t, advisories, 1, "version %q", version)
				require.Equal(t, "CVE-2026-39411", advisories[0].Info.CVEName)
			}

			advisories, err := ae.GetAdvisories("LobeChat", "2.1.48", false)
			require.NoError(t, err)
			require.Empty(t, advisories)
		})
	}
}
