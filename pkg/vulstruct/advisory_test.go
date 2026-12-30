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
	"strings"
	"testing"

	"github.com/Tencent/AI-Infra-Guard/common/fingerprints/parser"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---------------------------------------------------------------------------
// Original regression tests (kept)
// ---------------------------------------------------------------------------

func TestAdvisoryEngine(t *testing.T) {
	dir := "data/vuln"
	ad := NewAdvisoryEngine()
	err := ad.LoadFromDirectory(dir)
	assert.NoError(t, err)
	results, err := ad.GetAdvisories("mlflow", "2.13", true)
	assert.NoError(t, err)
	for _, result := range results {
		t.Log(result)
	}
}

func TestNewRemoteAdvisoryEngine(t *testing.T) {
	t.Skip("skipping remote advisory test: requires network access to a running AIG server")
}

// ---------------------------------------------------------------------------
// ReadVersionVul – unit tests against inline YAML
// ---------------------------------------------------------------------------

func TestReadVersionVul_ValidRule(t *testing.T) {
	yaml := []byte(`
info:
  name: testpkg
  cve: CVE-2024-0001
  summary: Test vulnerability
  details: |
    A test vulnerability.
  cvss: CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:N/A:N
  severity: HIGH
rule: version < "2.0.0"
references:
  - https://example.com
`)
	vv, err := ReadVersionVul(yaml)
	require.NoError(t, err)
	assert.Equal(t, "testpkg", vv.Info.FingerPrintName)
	assert.Equal(t, "CVE-2024-0001", vv.Info.CVEName)
	assert.Equal(t, `version < "2.0.0"`, vv.Rule)
	assert.NotNil(t, vv.RuleCompile)
}

func TestReadVersionVul_EmptyRule(t *testing.T) {
	yaml := []byte(`
info:
  name: testpkg2
  cve: CVE-2024-0002
  summary: s
  details: d
  cvss: ""
  severity: LOW
rule: ""
references: []
`)
	vv, err := ReadVersionVul(yaml)
	require.NoError(t, err)
	assert.Equal(t, "", vv.Rule)
	assert.Nil(t, vv.RuleCompile)
}

func TestReadVersionVul_MissingRule_Error(t *testing.T) {
	// No 'rule' field at all – should error
	yaml := []byte(`
info:
  name: testpkg3
  cve: CVE-2024-0003
  summary: s
  severity: LOW
references: []
`)
	_, err := ReadVersionVul(yaml)
	assert.Error(t, err)
}

func TestReadVersionVul_BadRule_Error(t *testing.T) {
	// Syntactically invalid rule expression
	yaml := []byte(`
info:
  name: testpkg4
  cve: CVE-2024-0004
  summary: s
  severity: LOW
rule: "version <<< bad <<<<<"
references: []
`)
	_, err := ReadVersionVul(yaml)
	assert.Error(t, err)
}

// ---------------------------------------------------------------------------
// AdvisoryEngine – new / count / getAll
// ---------------------------------------------------------------------------

func TestAdvisoryEngine_New(t *testing.T) {
	ae := NewAdvisoryEngine()
	assert.NotNil(t, ae)
	assert.Equal(t, 0, ae.GetCount())
	assert.Empty(t, ae.GetAll())
}

// ---------------------------------------------------------------------------
// LoadFromDirectory (using the real data files)
// ---------------------------------------------------------------------------

func TestAdvisoryEngine_LoadFromDirectory_Real(t *testing.T) {
	ae := NewAdvisoryEngine()
	err := ae.LoadFromDirectory("../../data/vuln")
	require.NoError(t, err)
	assert.Greater(t, ae.GetCount(), 0, "should have loaded at least one vuln")
}

func TestAdvisoryEngine_LoadFromDirectory_SingleFile(t *testing.T) {
	ae := NewAdvisoryEngine()
	// Load one specific well-known file
	err := ae.LoadFromDirectory("../../data/vuln/mlflow/CVE-2023-6977.yaml")
	require.NoError(t, err)
	assert.Equal(t, 1, ae.GetCount())
}

func TestAdvisoryEngine_LoadFromDirectory_NonExistent(t *testing.T) {
	ae := NewAdvisoryEngine()
	err := ae.LoadFromDirectory("/does/not/exist")
	// LoadFromDirectory treats a non-existent path as a single file attempt,
	// which silently skips unreadable entries and returns nil with 0 entries.
	// This documents the current behaviour; the engine loads nothing.
	assert.NoError(t, err)
	assert.Equal(t, 0, ae.GetCount())
}

// ---------------------------------------------------------------------------
// GetAdvisories – table-driven boundary tests
// ---------------------------------------------------------------------------

// We build a small in-memory engine from known YAML data for precise control.
func newEngineFromYAMLs(t *testing.T, yamls ...[]byte) *AdvisoryEngine {
	t.Helper()
	ae := NewAdvisoryEngine()
	for _, y := range yamls {
		vv, err := ReadVersionVul(y)
		require.NoError(t, err)
		ae.ads = append(ae.ads, *vv)
	}
	return ae
}

// mlflowCVE-2023-6977: rule = version < "2.9.2"
var mlflowVulnYAML = []byte(`
info:
  name: mlflow
  cve: CVE-2023-6977
  summary: MLflow local file disclosure
  severity: HIGH
rule: version < "2.9.2"
references: []
`)

// mlflowCVE-2024-1483: rule = version <= "2.9.2"
var mlflowVuln2YAML = []byte(`
info:
  name: mlflow
  cve: CVE-2024-1483
  summary: MLflow path traversal
  severity: HIGH
rule: version <= "2.9.2"
references: []
`)

func TestGetAdvisories_BoundaryVersionLessThan(t *testing.T) {
	ae := newEngineFromYAMLs(t, mlflowVulnYAML)

	cases := []struct {
		version string
		wantHit bool
		desc    string
	}{
		{"1.0.0", true, "well below boundary"},
		{"2.9.1", true, "one patch below boundary"},
		{"2.9.2", false, "exact boundary (< not <=)"},
		{"2.9.3", false, "one above boundary"},
		{"3.0.0", false, "well above boundary"},
		{"2.9.2-rc1", true, "pre-release of boundary version"},
	}

	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			results, err := ae.GetAdvisories("mlflow", tc.version, true)
			require.NoError(t, err)
			if tc.wantHit {
				assert.NotEmpty(t, results, "expected vuln match for version %s", tc.version)
			} else {
				assert.Empty(t, results, "expected no vuln match for version %s", tc.version)
			}
		})
	}
}

func TestGetAdvisories_BoundaryVersionLessThanOrEqual(t *testing.T) {
	ae := newEngineFromYAMLs(t, mlflowVuln2YAML)

	cases := []struct {
		version string
		wantHit bool
		desc    string
	}{
		{"1.0.0", true, "well below boundary"},
		{"2.9.2", true, "exact boundary (<= includes it)"},
		{"2.9.3", false, "one above boundary"},
	}

	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			results, err := ae.GetAdvisories("mlflow", tc.version, true)
			require.NoError(t, err)
			if tc.wantHit {
				assert.NotEmpty(t, results)
			} else {
				assert.Empty(t, results)
			}
		})
	}
}

func TestGetAdvisories_WrongPackageName(t *testing.T) {
	ae := newEngineFromYAMLs(t, mlflowVulnYAML)

	results, err := ae.GetAdvisories("notexist", "1.0.0", true)
	require.NoError(t, err)
	assert.Empty(t, results)
}

func TestGetAdvisories_EmptyVersion_ReturnsAll(t *testing.T) {
	ae := newEngineFromYAMLs(t, mlflowVulnYAML, mlflowVuln2YAML)

	// Empty version → skip rule evaluation, return all matching by name
	results, err := ae.GetAdvisories("mlflow", "", true)
	require.NoError(t, err)
	assert.Len(t, results, 2, "both entries should be returned when version is empty")
}

func TestGetAdvisories_MultipleVulnsForSamePackage(t *testing.T) {
	ae := newEngineFromYAMLs(t, mlflowVulnYAML, mlflowVuln2YAML)

	// Version 2.9.1: hits both (< 2.9.2 AND <= 2.9.2)
	results, err := ae.GetAdvisories("mlflow", "2.9.1", true)
	require.NoError(t, err)
	assert.Len(t, results, 2)

	// Version 2.9.2: only hits <= 2.9.2 (not < 2.9.2)
	results, err = ae.GetAdvisories("mlflow", "2.9.2", true)
	require.NoError(t, err)
	assert.Len(t, results, 1)
	assert.Equal(t, "CVE-2024-1483", results[0].Info.CVEName)
}

// ---------------------------------------------------------------------------
// GetAdvisories with real vuln directory – regression checks
// ---------------------------------------------------------------------------

func TestAdvisoryEngine_RealVulns_MLflow(t *testing.T) {
	ae := NewAdvisoryEngine()
	require.NoError(t, ae.LoadFromDirectory("../../data/vuln/mlflow"))

	// mlflow 2.8.0 should be vulnerable (multiple CVEs)
	results, err := ae.GetAdvisories("mlflow", "2.8.0", true)
	require.NoError(t, err)
	assert.NotEmpty(t, results, "mlflow 2.8.0 should match some vulnerabilities")

	// mlflow 2.13 was the version in the original test – record count
	results, err = ae.GetAdvisories("mlflow", "2.13", true)
	require.NoError(t, err)
	t.Logf("mlflow 2.13 matches %d advisories", len(results))
}

func TestAdvisoryEngine_GetAll_And_GetCount_Consistent(t *testing.T) {
	ae := NewAdvisoryEngine()
	require.NoError(t, ae.LoadFromDirectory("../../data/vuln/mlflow"))

	count := ae.GetCount()
	all := ae.GetAll()
	assert.Equal(t, count, len(all))
	assert.Greater(t, count, 0)
}

// ---------------------------------------------------------------------------
// isInternal flag behaviour
// ---------------------------------------------------------------------------

var internalOnlyVulnYAML = []byte(`
info:
  name: testpkg_int
  cve: CVE-2024-INT-1
  summary: Internal-only vuln
  severity: MEDIUM
rule: is_internal=="true" && version < "5.0.0"
references: []
`)

func TestGetAdvisories_IsInternal_Flag(t *testing.T) {
	ae := newEngineFromYAMLs(t, internalOnlyVulnYAML)

	// Internal scan: should match
	results, err := ae.GetAdvisories("testpkg_int", "4.0.0", true)
	require.NoError(t, err)
	assert.NotEmpty(t, results, "internal scan should match isInternal==true rule")

	// External scan: should not match
	results, err = ae.GetAdvisories("testpkg_int", "4.0.0", false)
	require.NoError(t, err)
	assert.Empty(t, results, "external scan should NOT match isInternal==true rule")
}

// ---------------------------------------------------------------------------
// Package-name matching is case-insensitive
// ---------------------------------------------------------------------------

// Rule files and fingerprint files come from different sources (hand-written
// rules, bulk NVD imports), so the same product is spelled with different
// casing across data/vuln and data/fingerprints — "vLLM" vs "vllm",
// "Flowise" vs "flowise". GetAdvisories is called with the *fingerprint*
// name, so a case-sensitive compare silently drops those rules: the scan
// reports the component and none of its CVEs.
var vllmMixedCaseVulnYAML = []byte(`
info:
  name: vLLM
  cve: CVE-2026-54234
  summary: vLLM vulnerability filed under the NVD product casing
  severity: HIGH
rule: version >= "0.17.1" && version < "0.24.0"
references: []
`)

func TestGetAdvisories_PackageNameCaseInsensitive(t *testing.T) {
	ae := newEngineFromYAMLs(t, vllmMixedCaseVulnYAML)

	cases := []struct {
		packageName string
		wantHit     bool
		desc        string
	}{
		{"vllm", true, "fingerprint casing (lowercase)"},
		{"vLLM", true, "rule casing (as written in the rule file)"},
		{"VLLM", true, "all uppercase"},
		{"Vllm", true, "title case"},
		{"vllm-project", false, "different product with a shared prefix"},
		{"llm", false, "substring of the product name"},
		{"", false, "empty package name"},
	}

	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			results, err := ae.GetAdvisories(tc.packageName, "0.20.0", true)
			require.NoError(t, err)
			if tc.wantHit {
				require.Len(t, results, 1, "expected a match for package name %q", tc.packageName)
				assert.Equal(t, "CVE-2026-54234", results[0].Info.CVEName)
			} else {
				assert.Empty(t, results, "expected no match for package name %q", tc.packageName)
			}
		})
	}
}

func TestGetAdvisories_CaseInsensitive_EmptyVersionPath(t *testing.T) {
	ae := newEngineFromYAMLs(t, vllmMixedCaseVulnYAML)

	// The version == "" branch skips rule evaluation; it must apply the same
	// name comparison as the rule-evaluating branch.
	results, err := ae.GetAdvisories("vllm", "", true)
	require.NoError(t, err)
	assert.Len(t, results, 1)

	results, err = ae.GetAdvisories("not-vllm", "", true)
	require.NoError(t, err)
	assert.Empty(t, results)
}

// TestAdvisoryEngine_RealVulns_NameCasingIsIrrelevant is an INTEGRATION test:
// it loads the shipped data/vuln/vllm rules rather than a fixture, so it is
// deliberately coupled to that directory's contents.
//
// It asserts a property rather than a specific CVE: whatever casing a scan
// passes in, GetAdvisories must return the same non-empty set. That holds no
// matter which CVEs are added, removed or re-cased, so re-casing a rule file
// cannot silently break it.
//
// The coupling is made explicit: if the directory ever contains only one
// spelling of the product name, this test can no longer distinguish a
// case-insensitive lookup from a case-sensitive one, so it skips with a
// message instead of passing vacuously. Move it to a fixture at that point.
func TestAdvisoryEngine_RealVulns_NameCasingIsIrrelevant(t *testing.T) {
	const dir = "../../data/vuln/vllm"

	ae := NewAdvisoryEngine()
	require.NoError(t, ae.LoadFromDirectory(dir))

	spellings := make(map[string]struct{})
	for _, ad := range ae.ads {
		if name := strings.TrimSpace(ad.Info.FingerPrintName); name != "" {
			spellings[name] = struct{}{}
		}
	}
	if len(spellings) < 2 {
		t.Skipf("%s now uses a single spelling of info.name (%v); "+
			"this test can no longer prove the lookup folds case -- "+
			"re-point it at a directory with mixed casing, or use a fixture", dir, spellings)
	}

	// data/fingerprints/vllm.yaml declares info.name "vllm", so that is the
	// name a scan passes in; every rule in the directory must be reachable
	// with it, however the rule file itself spells the product.
	cveSet := func(ads []VersionVul) map[string]bool {
		out := make(map[string]bool, len(ads))
		for _, ad := range ads {
			out[ad.Info.CVEName] = true
		}
		return out
	}

	baseline, err := ae.GetAdvisories("vllm", "", true)
	require.NoError(t, err)
	require.NotEmpty(t, baseline, "fingerprint name %q must reach the rules in %s", "vllm", dir)
	want := cveSet(baseline)

	// Every rule in the directory, under every spelling it uses, is reachable
	// from the single name the fingerprint declares.
	require.Len(t, want, len(ae.ads), "every loaded rule should be returned")

	for spelling := range spellings {
		results, err := ae.GetAdvisories(spelling, "", true)
		require.NoError(t, err)
		assert.Equal(t, want, cveSet(results),
			"querying with %q must return the same advisories as %q", spelling, "vllm")
	}

	for _, variant := range []string{"VLLM", "Vllm", "vLlM"} {
		results, err := ae.GetAdvisories(variant, "", true)
		require.NoError(t, err)
		assert.Equal(t, want, cveSet(results), "casing %q must not change the result", variant)
	}
}

// TestOpenWebUIRulesFollowGHSARanges is an INTEGRATION test against the
// shipped data/vuln and data/vuln_en rules. These Open WebUI rules used the
// release after the one named in the report as the fixed version, which
// left out the releases GitHub's reviewed advisories list as still affected.
// Each case pins the last affected release and the first fixed release from
// the advisory.
func TestOpenWebUIRulesFollowGHSARanges(t *testing.T) {
	cases := []struct {
		cve, lastAffected, firstFixed string
	}{
		{"CVE-2024-6706", "0.3.13", "0.3.14"}, // GHSA-5jp3-wp5v-5363
		{"CVE-2024-7035", "0.3.15", "0.3.16"}, // GHSA-p5vx-9hj8-cf4h
		{"CVE-2024-7041", "0.6.2", "0.6.3"},   // GHSA-xcvc-5hgv-phqg
		{"CVE-2024-7043", "0.3.15", "0.3.16"}, // GHSA-jrhc-9qg9-4qfq
		{"CVE-2024-8053", "0.5.12", "0.5.13"}, // GHSA-9vf8-xgwm-97r8
		{"CVE-2025-63681", "0.8.12", "0.9.0"}, // GHSA-frv8-gffc-37px
	}
	for _, dir := range []string{"../../data/vuln/open-webui", "../../data/vuln_en/open-webui"} {
		for _, c := range cases {
			body, err := os.ReadFile(dir + "/" + c.cve + ".yaml")
			require.NoError(t, err)
			ad, err := ReadVersionVul(body)
			require.NoError(t, err)
			require.NotNil(t, ad.RuleCompile, "%s/%s has no version rule", dir, c.cve)
			assert.True(t, ad.RuleCompile.AdvisoryEval(&parser.AdvisoryConfig{Version: c.lastAffected}),
				"%s/%s: %s is affected (rule %q)", dir, c.cve, c.lastAffected, ad.Rule)
			assert.False(t, ad.RuleCompile.AdvisoryEval(&parser.AdvisoryConfig{Version: c.firstFixed}),
				"%s/%s: %s is fixed (rule %q)", dir, c.cve, c.firstFixed, ad.Rule)
		}
	}
}

// ---------------------------------------------------------------------------
// Empty version must not bypass is_internal evaluation
// ---------------------------------------------------------------------------

var internalOnlyEmptyVersionYAML = []byte(`
info:
  name: testpkg_empty_int
  cve: CVE-2024-INT-EMPTY
  summary: Internal-only deployment notice
  severity: LOW
rule: is_internal=="true"
references: []
`)

var mixedInternalVersionYAML = []byte(`
info:
  name: testpkg_empty_int
  cve: CVE-2024-INT-MIXED
  summary: Internal-only notice with a version bound
  severity: LOW
rule: is_internal=="true" && version < "5.0.0"
references: []
`)

var pureVersionEmptyVersionYAML = []byte(`
info:
  name: testpkg_empty_int
  cve: CVE-2024-VER-ONLY
  summary: Pure version rule
  severity: HIGH
rule: version < "2.0.0"
references: []
`)

// A local scan of an unversioned product (Clawdbot Gateway and mcp sse have no
// version extractor at all) passes version == "". That must not skip the rule:
// is_internal=="true" notices have to stay hidden on loopback targets, while
// pure version rules keep matching conservatively as before.
func TestGetAdvisories_EmptyVersion_EvaluatesIsInternal(t *testing.T) {
	ae := newEngineFromYAMLs(t, internalOnlyEmptyVersionYAML, mixedInternalVersionYAML, pureVersionEmptyVersionYAML)

	external, err := ae.GetAdvisories("testpkg_empty_int", "", false)
	require.NoError(t, err)
	require.Len(t, external, 1, "only the pure version rule may match an external unversioned scan")
	assert.Equal(t, "CVE-2024-VER-ONLY", external[0].Info.CVEName)

	internal, err := ae.GetAdvisories("testpkg_empty_int", "", true)
	require.NoError(t, err)
	assert.Len(t, internal, 3, "internal unversioned scans match every rule")
}

// Regression test against the shipped rules: Clawdbot Gateway and mcp sse
// have no version extractor, so version is always "" when they are scanned.
func TestAdvisoryEngine_EmptyVersion_DeploymentNoticesRespectIsInternal(t *testing.T) {
	cases := []struct {
		dir     string
		product string
		cve     string
	}{
		{"../../data/vuln", "Clawdbot Gateway", "Clawdbot Gateway部署安全提示"},
		{"../../data/vuln_en", "Clawdbot Gateway", "Clawdbot Gateway Deployment Security Notice"},
		{"../../data/vuln", "mcp sse", "mcp server security tips"},
		{"../../data/vuln_en", "mcp sse", "mcp server security tips"},
	}
	for _, tc := range cases {
		t.Run(tc.dir+"/"+tc.product, func(t *testing.T) {
			ae := NewAdvisoryEngine()
			require.NoError(t, ae.LoadFromDirectory(tc.dir))

			external, err := ae.GetAdvisories(tc.product, "", false)
			require.NoError(t, err)
			for _, ad := range external {
				assert.NotEqual(t, tc.cve, ad.Info.CVEName,
					"is_internal==\"true\" notice must not fire on a loopback scan")
			}

			internal, err := ae.GetAdvisories(tc.product, "", true)
			require.NoError(t, err)
			found := false
			for _, ad := range internal {
				if ad.Info.CVEName == tc.cve {
					found = true
				}
			}
			assert.True(t, found, "is_internal==\"true\" notice should still fire on an internal scan")
		})
	}
}

// Knowledge-base listing must keep returning every advisory for a product,
// including is_internal rules, because no scan target exists there.
func TestListAdvisories_ReturnsAllRulesForProduct(t *testing.T) {
	ae := newEngineFromYAMLs(t, internalOnlyEmptyVersionYAML, mixedInternalVersionYAML, pureVersionEmptyVersionYAML)

	results := ae.ListAdvisories("testpkg_empty_int")
	assert.Len(t, results, 3)
	assert.Empty(t, ae.ListAdvisories("otherpkg"))
}

var externalOnlyEmptyVersionYAML = []byte(`
info:
  name: testpkg_empty_int
  cve: CVE-2024-EXT-ONLY
  summary: External-only deployment notice
  severity: LOW
rule: is_internal=="false"
references: []
`)

var mixedInternalVersion20YAML = []byte(`
info:
  name: testpkg_empty_int
  cve: CVE-2024-INT-MIXED-20
  summary: Internal-only notice bounded by 2.0.0
  severity: LOW
rule: is_internal=="true" && version < "2.0.0"
references: []
`)

// is_internal=="false" must match external unversioned scans only, and an
// is_internal=="true" rule bounded by a version must still honour is_internal
// when the version is missing from the scan result.
func TestGetAdvisories_EmptyVersion_IsInternalFalseAndMixedRule(t *testing.T) {
	ae := newEngineFromYAMLs(t, externalOnlyEmptyVersionYAML, mixedInternalVersion20YAML)

	external, err := ae.GetAdvisories("testpkg_empty_int", "", false)
	require.NoError(t, err)
	require.Len(t, external, 1, "external unversioned scan matches only is_internal==\"false\"")
	assert.Equal(t, "CVE-2024-EXT-ONLY", external[0].Info.CVEName)

	internal, err := ae.GetAdvisories("testpkg_empty_int", "", true)
	require.NoError(t, err)
	require.Len(t, internal, 1, "internal unversioned scan matches only the bounded is_internal==\"true\" rule")
	assert.Equal(t, "CVE-2024-INT-MIXED-20", internal[0].Info.CVEName)
}
