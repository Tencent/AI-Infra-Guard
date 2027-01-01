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
	"strconv"
	"testing"
)

func TestCanonicalSemverAdvisoryNotices(t *testing.T) {
	for _, tc := range []struct {
		name, rule, version string
		want                int
	}{
		{"dotted_prerelease_notice", `version >= "1.0.0"`, "2.0.0-rc.1", 1},
		{"build_metadata_notice", `version >= "1.0.0"`, "2.0.0+build.7", 1},
		{"no_false_notice_for_older_bound", `version < "1.0.0"`, "2.0.0-rc.1", 0},
		{"build_release_equality_notice", `version == "2.0.0"`, "2.0.0+build.7", 1},
		{"dotted_prerelease_rule_notice", `version < "2.0.0-rc.2"`, "2.0.0-rc.1", 1},
		{"build_metadata_rule_notice", `version == "2.0.0+build.99"`, "2.0.0+build.7", 1},
		{"dotted_alpha_before_beta_notice", `version < "2.0.0-beta.1"`, "2.0.0-alpha.1", 1},
		{"no_false_dotted_alpha_at_beta_notice", `version >= "2.0.0-beta.1"`, "2.0.0-alpha.1", 0},
		{"ordinary_older_version_control", `version >= "1.0.0"`, "0.9.0", 0},
		{"legacy_pep440_notice_control", `version < "3.11.0"`, "3.11.0rc2", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Inline synthetic metadata exercises the real reader and notice engine;
			// the shipped rule library and scan targets are not needed here.
			body := []byte("info:\n  name: canonical-semver-test\n  cve: TEST-SEMVER-NOTICE\n" +
				"  summary: Synthetic parser regression\nrule: " + strconv.Quote(tc.rule) + "\nreferences: []\n")
			advisory, err := ReadVersionVul(body)
			if err != nil {
				t.Fatalf("valid SemVer advisory rule %q did not load: %v", tc.rule, err)
			}
			engine := NewAdvisoryEngine()
			engine.ads = []VersionVul{*advisory}
			notices, err := engine.GetAdvisories("canonical-semver-test", tc.version, false)
			if err != nil {
				t.Fatal(err)
			}
			if len(notices) != tc.want {
				t.Fatalf("rule %q with version %q: got %d notices, want %d", tc.rule, tc.version, len(notices), tc.want)
			}
			if len(notices) == 1 && notices[0].Info.CVEName != "TEST-SEMVER-NOTICE" {
				t.Fatalf("unexpected notice: %+v", notices[0].Info)
			}
		})
	}
}
