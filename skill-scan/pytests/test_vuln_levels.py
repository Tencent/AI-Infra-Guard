"""The finding level must score and map the same however the model writes it.

The ``<vuln>`` schema only says ``<level>Level</level>`` and the Chinese
prompt asks for a Chinese reply, so models write "高", "中", "8.8",
"CVSS 7.5" or "High (CVSS 8.1)". calc_skill_score and the SARIF level map
only matched a few exact spellings, so such findings were scored and
reported like Low ones.
"""

import json

import pytest

from skill_scan.utils.extract_vuln import VulnerabilityExtractor
from skill_scan.utils.project_analyzer import calc_skill_score
from skill_scan.utils.sarif_formatter import map_level, to_sarif


def _xml(level: str) -> str:
    return (
        "<vuln><title>t</title><desc>d</desc><risk_type>T01</risk_type>"
        f"<level>{level}</level></vuln>"
    )


def _json(level: str) -> str:
    return json.dumps(
        {"findings": [{"title": "t", "description": "d", "risk_type": "T01", "level": level}]}
    )


@pytest.mark.parametrize("render", [_xml, _json])
@pytest.mark.parametrize(
    "level", ["High", "high", "高危", "高", "8.8", "CVSS 7.5", "CVSS v3.1: 8.1", "High (CVSS 8.1)"]
)
def test_high_finding_scores_and_maps_the_same_however_written(render, level):
    results = VulnerabilityExtractor().extract_vulnerabilities(render(level))

    assert results[0]["level"] == "High"
    assert calc_skill_score(results) == 60
    assert map_level(results[0]["level"]) == "error"
    sarif = to_sarif({"results": results})
    assert sarif["runs"][0]["results"][0]["level"] == "error"


@pytest.mark.parametrize(
    "level, canonical, score",
    [
        ("严重", "Critical", 0),
        ("9.8", "Critical", 0),
        ("中", "Medium", 75),
        ("中危", "Medium", 75),
        ("5.3", "Medium", 75),
        ("低危", "Low", 90),
        ("3.1", "Low", 90),
    ],
)
def test_other_levels_are_normalized(level, canonical, score):
    results = VulnerabilityExtractor().extract_vulnerabilities(_xml(level))

    assert results[0]["level"] == canonical
    assert calc_skill_score(results) == score


@pytest.mark.parametrize("level", ["", "Info", "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:N/A:N"])
def test_unrecognized_level_is_kept(level):
    results = VulnerabilityExtractor().extract_vulnerabilities(_xml(level))

    assert results[0]["level"] == level
