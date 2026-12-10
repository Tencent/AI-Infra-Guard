"""<level> normalization in VulnerabilityExtractor.

vuln_review.md asks the model for "CVSS score or High/Medium/Low", and models
also write Chinese levels. calc_mcp_score, the SARIF level map and the
frontend badge only understand the English words, so the extractor has to
normalize the level once.
"""

import pytest

from mcp_scan.utils.extract_vuln import VulnerabilityExtractor, _normalize_level
from mcp_scan.utils.project_analyzer import calc_mcp_score
from mcp_scan.utils.sarif_formatter import map_level, to_sarif


@pytest.mark.parametrize(
    ("raw", "expected"),
    [
        ("High", "High"),
        ("high", "High"),
        ("CRITICAL", "Critical"),
        ("Medium", "Medium"),
        ("low", "Low"),
        ("High (CVSS 8.1)", "High"),
        ("9.8", "Critical"),
        ("8.8", "High"),
        ("CVSS 7.5", "High"),
        ("CVSS v3.1: 9.1", "Critical"),
        ("5.3", "Medium"),
        ("3.1", "Low"),
        ("严重", "Critical"),
        ("高危", "High"),
        ("中危", "Medium"),
        ("低危", "Low"),
        # Not a level: left as written.
        (
            "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H",
            "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H",
        ),
        ("42", "42"),
        ("unclear", "unclear"),
    ],
)
def test_normalize_level(raw, expected):
    assert _normalize_level(raw) == expected


def _extract(level):
    text = (
        "<vuln><title>t</title><desc>d</desc><risk_type>MCP05</risk_type>"
        f"<level>{level}</level></vuln>"
    )
    return VulnerabilityExtractor().extract_vulnerabilities(text)


@pytest.mark.parametrize("level", ["High", "8.8", "CVSS 7.5", "高危"])
def test_high_finding_scores_and_maps_the_same_however_written(level):
    results = _extract(level)
    assert results[0]["level"] == "High"
    assert calc_mcp_score(results) == 60
    assert map_level(results[0]["level"]) == "error"
    assert to_sarif({"results": results})["runs"][0]["results"][0]["level"] == "error"


def test_cvss_critical_finding_zeroes_the_score():
    assert calc_mcp_score(_extract("9.8")) == 0


def test_missing_level_stays_empty():
    text = "<vuln><title>t</title><desc>d</desc><risk_type>r</risk_type></vuln>"
    assert VulnerabilityExtractor().extract_vulnerabilities(text)[0]["level"] == ""
