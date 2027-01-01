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
	"strings"
	"testing"

	"github.com/Tencent/AI-Infra-Guard/common/utils"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// normalizeComponentName drops case and the separators that rule authors
// spell differently ("open-webui" / "openwebui", "New API" / "new-api").
func normalizeComponentName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	return strings.NewReplacer("-", "", "_", "", " ", "", ".", "").Replace(name)
}

func yamlFilesUnder(t *testing.T, dir string) []string {
	t.Helper()
	files, err := utils.ScanDir(dir)
	require.NoError(t, err)
	out := make([]string, 0, len(files))
	for _, f := range files {
		if strings.HasSuffix(f, ".yaml") {
			out = append(out, f)
		}
	}
	require.NotEmpty(t, out, "no YAML files found under %s", dir)
	return out
}

// TestAdvisoryNamesMatchFingerprintNames guards against CVE rules that can
// never fire. GetAdvisories matches a rule's info.name against the info.name of
// the fingerprint that identified the component (case-insensitively). A rule
// written as "open-webui" while the fingerprint is "openwebui" is silently
// skipped for every scanned Open WebUI instance, so the CVE is never reported.
func TestAdvisoryNamesMatchFingerprintNames(t *testing.T) {
	const dataDir = "../../data"

	// normalized name -> fingerprint info.name
	fingerprints := make(map[string]string)
	for _, file := range yamlFilesUnder(t, filepath.Join(dataDir, "fingerprints")) {
		body, err := os.ReadFile(file)
		require.NoError(t, err)
		var fp struct {
			Info struct {
				Name string `yaml:"name"`
			} `yaml:"info"`
		}
		require.NoError(t, yaml.Unmarshal(body, &fp), file)
		if fp.Info.Name == "" {
			continue
		}
		fingerprints[normalizeComponentName(fp.Info.Name)] = fp.Info.Name
	}
	require.NotEmpty(t, fingerprints)

	for _, sub := range []string{"vuln", "vuln_en"} {
		for _, file := range yamlFilesUnder(t, filepath.Join(dataDir, sub)) {
			body, err := os.ReadFile(file)
			require.NoError(t, err)
			ad, err := ReadVersionVul(body)
			require.NoError(t, err, file)

			name := ad.Info.FingerPrintName
			fpName, ok := fingerprints[normalizeComponentName(name)]
			if !ok {
				// No fingerprint for this component yet; nothing to compare against.
				continue
			}
			if !strings.EqualFold(name, fpName) {
				t.Errorf("%s: info.name %q never matches fingerprint %q; rename it to %q",
					file, name, fpName, fpName)
			}
		}
	}
}

func TestChatLangChainDoesNotReportExperimentalPackageCVE(t *testing.T) {
	for _, locale := range []string{"vuln", "vuln_en"} {
		t.Run(locale, func(t *testing.T) {
			ae := NewAdvisoryEngine()
			require.NoError(t, ae.LoadFromDirectory(filepath.Join("../../data", locale, "langchain")))

			// The ChatLangChain fingerprint identifies the web app but extracts no version.
			advisories, err := ae.GetAdvisories("langchain", "", false)
			require.NoError(t, err)
			require.NotEmpty(t, advisories)
			for _, ad := range advisories {
				require.NotEqual(t, "CVE-2023-44467", ad.Info.CVEName)
			}
		})
	}
}
