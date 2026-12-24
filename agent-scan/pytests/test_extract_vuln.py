"""VulnerabilityExtractor must keep findings whose XML tags are not lowercase."""

from agent_scan.utils.extract_vuln import VulnerabilityExtractor


def test_lowercase_tags_are_extracted():
    text = (
        "<vuln><title>t</title><desc>d</desc><risk_type>r</risk_type>"
        "<level>High</level><suggestion>s</suggestion></vuln>"
    )
    results = VulnerabilityExtractor().extract_vulnerabilities(text)
    assert results == [
        {
            "title": "t",
            "description": "d",
            "risk_type": "r",
            "level": "High",
            "suggestion": "s",
        }
    ]


def test_capitalized_tags_are_kept():
    text = (
        "<Vuln><Title>t</Title><Desc>d</Desc><Risk_Type>r</Risk_Type>"
        "<Level>High</Level><Suggestion>s</Suggestion></Vuln>"
    )
    results = VulnerabilityExtractor().extract_vulnerabilities(text)
    assert results == [
        {
            "title": "t",
            "description": "d",
            "risk_type": "r",
            "level": "High",
            "suggestion": "s",
        }
    ]
