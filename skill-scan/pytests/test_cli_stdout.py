"""Regression tests for where the standalone CLI sends its report.

USAGE.md promises that a normal run without ``-o`` prints the SARIF report
to stdout, so ``aig-skill-scan --repo X > result.sarif`` works. ``--aig-mode``
must not add a SARIF document to stdout, because the Go backend parses that
stream line by line.
"""

import json
import sys
from unittest.mock import AsyncMock, Mock

from skill_scan import main
from skill_scan.utils.extract_vuln import VulnerabilityExtractor

SCAN_RESULT = {
    "results": [
        {
            "title": "Token sent over plain HTTP",
            "description": "令牌通过明文 HTTP 发送",
            "risk_type": "T09: Insecure Skill Coding Practices",
            "level": "High",
            "suggestion": "Require HTTPS.",
        }
    ]
}


def _run_cli(monkeypatch, tmp_path, *extra_args):
    monkeypatch.chdir(tmp_path)
    agent = Mock(scan=AsyncMock(return_value=SCAN_RESULT))
    agent.dispatcher.close = AsyncMock()
    monkeypatch.setattr(main, "Agent", Mock(return_value=agent))
    monkeypatch.setattr(main, "LLM", Mock())
    monkeypatch.setattr(main, "mcpLogger", Mock())
    monkeypatch.setenv("LLM_API_KEY", "test-key")
    monkeypatch.setattr(sys, "argv", ["aig-skill-scan", "--repo", str(tmp_path), *extra_args])
    main.cli()


def test_without_output_prints_sarif_to_stdout(monkeypatch, tmp_path, capsys):
    _run_cli(monkeypatch, tmp_path)

    report = json.loads(capsys.readouterr().out)
    assert report["version"] == "2.1.0"
    assert len(report["runs"][0]["results"]) == 1


def test_with_output_writes_file_only(monkeypatch, tmp_path, capsys):
    output = tmp_path / "result.sarif"

    _run_cli(monkeypatch, tmp_path, "-o", str(output))

    assert capsys.readouterr().out == ""
    report = json.loads(output.read_text(encoding="utf-8"))
    assert report["version"] == "2.1.0"


def test_aig_mode_does_not_print_sarif(monkeypatch, tmp_path, capsys):
    _run_cli(monkeypatch, tmp_path, "--aig-mode")

    assert capsys.readouterr().out == ""


def test_malformed_vuln_block_keeps_stdout_clean(capsys):
    text = "<vuln><title>Missing desc and risk type</title></vuln>"

    assert VulnerabilityExtractor().extract_vulnerabilities(text) == []

    captured = capsys.readouterr()
    assert captured.out == ""
    assert "missing required fields" in captured.err
