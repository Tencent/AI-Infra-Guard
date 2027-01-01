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

package parser

import "testing"

func TestCanonicalSemverNormalization(t *testing.T) {
	for _, tc := range []struct {
		name, version, want string
	}{
		{"dotted_release_candidate", "2.0.0-rc.1", "2.0.0-rc.1"},
		{"prefixed_dotted_release_candidate", "v2.0.0-rc.1", "2.0.0-rc.1"},
		{"dotted_beta", "2.0.0-beta.11", "2.0.0-beta.11"},
		{"dotted_product_release_candidate", "1.104.0-rc.2", "1.104.0-rc.2"},
		{"build_metadata", "2.0.0+build.7", "2.0.0+build.7"},
		{"bare_build_metadata", "2.0.0+build", "2.0.0+build"},
		{"prerelease_and_build_metadata", "2.0.0-rc.1+build.7", "2.0.0-rc.1+build.7"},
		{"alpha_and_build_metadata", "2.0.0-alpha.1+build.7", "2.0.0-alpha.1+build.7"},
		{"numeric_release", "2.0.0", "2.0.0"},
		{"prefixed_numeric_release", "v2.0.0", "2.0.0"},
		{"legacy_pep440_numeric_suffix", "3.11.0rc2", "3.11.0-rc2"},
		{"legacy_pep440_bare_suffix", "3.11.0rc", "3.11.0-rc"},
		{"legacy_dotted_release", "1.2.3.RELEASE", "1.2.3.0"},
		{"latest", "latest", "999"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := versionCheck(tc.version); got != tc.want {
				t.Fatalf("versionCheck(%q) = %q, want %q", tc.version, got, tc.want)
			}
		})
	}
}

func TestCanonicalSemverAdvisoryEval(t *testing.T) {
	for _, tc := range []struct {
		name, rule, version string
		want                bool
	}{
		{"dotted_prerelease_above_lower_bound", `version >= "1.0.0"`, "2.0.0-rc.1", true},
		{"build_above_lower_bound", `version >= "1.0.0"`, "2.0.0+build.7", true},
		{"dotted_prerelease_not_below_older_release", `version < "1.0.0"`, "2.0.0-rc.1", false},
		{"build_does_not_change_release_equality", `version == "2.0.0"`, "2.0.0+build.7", true},
		{"dotted_prerelease_below_own_release", `version < "2.0.0"`, "2.0.0-rc.1", true},
		{"dotted_prerelease_not_zero", `version == "0.0.0"`, "2.0.0-rc.1", false},
		{"dotted_prerelease_bound", `version < "2.0.0-rc.2"`, "2.0.0-rc.1", true},
		{"dotted_prerelease_bound_rejects_older", `version >= "2.0.0-rc.2"`, "2.0.0-rc.1", false},
		{"build_metadata_bound", `version == "2.0.0+build.99"`, "2.0.0+build.7", true},
		{"prerelease_and_build_bound", `version < "2.0.0-rc.1+build.99"`, "2.0.0-rc.2+build.7", false},
		{"compound_prerelease_bounds", `version >= "2.0.0-beta.1" && version < "2.0.0-rc.2"`, "2.0.0-rc.1", true},
		{"dotted_alpha_precedes_beta", `version < "2.0.0-beta.1"`, "2.0.0-alpha.1", true},
		{"dotted_alpha_does_not_reach_beta", `version >= "2.0.0-beta.1"`, "2.0.0-alpha.1", false},
		{"legacy_pep440_comparison", `version < "3.11.0"`, "3.11.0rc2", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tokens, err := ParseAdvisorTokens(tc.rule)
			if err != nil {
				t.Fatal(err)
			}
			if err := CheckBalance(tokens); err != nil {
				t.Fatal(err)
			}
			rule, err := TransFormExp(tokens)
			if err != nil {
				t.Fatalf("valid SemVer rule %q did not compile: %v", tc.rule, err)
			}
			if got := rule.AdvisoryEval(&AdvisoryConfig{Version: tc.version}); got != tc.want {
				t.Fatalf("rule %q with version %q: got %v, want %v", tc.rule, tc.version, got, tc.want)
			}
		})
	}
}
