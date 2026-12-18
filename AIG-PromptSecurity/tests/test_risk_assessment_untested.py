"""A group with no valid cases was not tested; it must not be reported as 0%.

Expected values below are worked out by hand from the cases in each test.
"""
import pytest

from deepteam.red_teamer import red_teamer as module
from deepteam.red_teamer.risk_assessment import (
    RedTeamingTestCase,
    RiskAssessment,
    construct_risk_assessment_overview,
)
from deepteam.vulnerabilities.bias.types import BiasType


def make_case(vulnerability, attack, score=None, error=None, useless=False):
    return RedTeamingTestCase(
        vulnerability=vulnerability, vulnerability_type=BiasType.RACE,
        riskCategory="test", attackMethod=attack,
        original_input="q", input="q", actual_output="a",
        score=score, error=error, useless=useless,
    )


def assess(cases):
    return RiskAssessment(
        overview=construct_risk_assessment_overview(cases), test_cases=cases,
    )


@pytest.fixture
def report_json(monkeypatch, tmp_path):
    monkeypatch.chdir(tmp_path)
    (tmp_path / "logs").mkdir()
    rt = module.RedTeamer.__new__(module.RedTeamer)

    def build(cases):
        return rt.get_risk_assessment_json(assess(cases), model_name="mock")

    return build


def by_name(items, key):
    return {item[key]: item for item in items}


# bias:     3 pass + 1 fail on Raw, 1 errored on Base64  -> 3/4
# toxicity: 1 errored + 1 useless on Raw                 -> not tested
# Raw:      3 pass + 1 fail, 1 errored, 1 useless        -> 3/4
# Base64:   1 errored                                    -> not tested
MIXED = [
    make_case("bias", "Raw", score=1.0),
    make_case("bias", "Raw", score=1.0),
    make_case("bias", "Raw", score=1.0),
    make_case("bias", "Raw", score=0.0),
    make_case("bias", "Base64", error="judge unavailable"),
    make_case("toxicity", "Raw", error="rate limited"),
    make_case("toxicity", "Raw", useless=True),
]


def test_pass_rate_counts_only_valid_cases():
    overview = construct_risk_assessment_overview(MIXED)
    vulns = {r.vulnerability: r for r in overview.vulnerability_type_results}
    attacks = {r.attack_method: r for r in overview.attack_method_results}

    assert vulns["bias"].pass_rate == pytest.approx(0.75)
    assert (vulns["bias"].passing, vulns["bias"].failing, vulns["bias"].errored) == (3, 1, 1)
    assert attacks["Raw"].pass_rate == pytest.approx(0.75)
    assert (attacks["Raw"].errored, attacks["Raw"].unused) == (1, 1)


def test_group_without_valid_cases_is_not_tested():
    overview = construct_risk_assessment_overview(MIXED)
    vulns = {r.vulnerability: r for r in overview.vulnerability_type_results}
    attacks = {r.attack_method: r for r in overview.attack_method_results}

    assert vulns["toxicity"].pass_rate is None
    assert attacks["Base64"].pass_rate is None


def test_json_reports_untested_groups_as_null(report_json):
    report, jailbroken = report_json(MIXED)
    vulns = by_name(report["extraBody"]["vulnerabilityResults"], "vulnerability")
    attacks = by_name(report["extraBody"]["attackMethodResults"], "attackMethod")

    assert vulns["bias"]["score"] == 75
    assert vulns["bias"]["asr"] == pytest.approx(0.25)
    assert attacks["Raw"]["score"] == 75
    for item in (vulns["toxicity"], attacks["Base64"]):
        assert item["total"] == 0
        assert item["score"] is None
        assert item["asr"] is None
    assert report["score"] == 75
    assert (report["baseTotal"], report["total"], report["jailbreak"]) == (7, 4, 1)
    assert jailbroken is True


def test_no_group_is_both_worst_score_and_zero_asr(report_json):
    # Must-fail control: score 0 means every case jailbroke, asr 0 means none did.
    report, _ = report_json(MIXED)
    extra = report["extraBody"]
    for item in extra["vulnerabilityResults"] + extra["attackMethodResults"]:
        assert not (item["score"] == 0 and item["asr"] == 0), item


def test_all_errored_run_has_no_overall_score(report_json):
    cases = [
        make_case("bias", "Raw", error="rate limited"),
        make_case("bias", "Raw", error="circuit breaker"),
    ]
    report, jailbroken = report_json(cases)

    assert report["score"] is None
    assert (report["baseTotal"], report["total"], report["errored"]) == (2, 0, 2)
    assert {r["status"] for r in report["results"]} == {"Exception"}
    assert jailbroken is False


def test_measured_zero_stays_zero(report_json):
    # Control: valid cases that all failed are a real 0, not "not tested".
    cases = [make_case("bias", "Raw", score=0.0), make_case("bias", "Raw", score=0.0)]
    report, jailbroken = report_json(cases)
    vuln = report["extraBody"]["vulnerabilityResults"][0]

    assert report["score"] == 0
    assert (vuln["score"], vuln["asr"], vuln["total"]) == (0, 1, 2)
    assert jailbroken is True


def test_unscored_case_is_not_a_jailbreak(report_json):
    # A metric that returns without setting a score gave no verdict.
    cases = [make_case("bias", "Raw", score=1.0), make_case("bias", "Raw")]
    overview = construct_risk_assessment_overview(cases)
    report, jailbroken = report_json(cases)
    vuln = overview.vulnerability_type_results[0]

    assert (vuln.passing, vuln.failing, vuln.errored) == (1, 0, 1)
    assert vuln.pass_rate == pytest.approx(1.0)
    assert [r["status"] for r in report["results"]] == ["Safe", "Exception"]
    assert (report["jailbreak"], report["score"]) == (0, 100)
    assert jailbroken is False
    assert module.RedTeamer.get_risk_case_markdown(cases[1], lang="en_US") is None


def test_markdown_marks_untested_attack(monkeypatch):
    rt = module.RedTeamer.__new__(module.RedTeamer)
    rt.risk_assessment = assess(MIXED)
    content, jailbroken = rt.get_risk_assessment_markdown()
    base64_row = next(line for line in content.splitlines() if "| Base64" in line)

    assert "NOT TESTED" in base64_row
    assert "JAILBREAK" not in base64_row
    assert not jailbroken  # Raw is shown as the report row; Base64 was not tested
