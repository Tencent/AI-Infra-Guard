"""CLI report-writing regression tests."""

import sys
from unittest.mock import AsyncMock, Mock

import pytest

from skill_scan import main


def test_cli_fails_when_report_cannot_be_written(monkeypatch, tmp_path):
    output = tmp_path / "missing" / "report.sarif"
    agent = Mock(scan=AsyncMock(return_value={"results": []}))
    agent.dispatcher.close = AsyncMock()
    monkeypatch.setattr(main, "Agent", Mock(return_value=agent))
    monkeypatch.setattr(main, "LLM", Mock())
    monkeypatch.setenv("LLM_API_KEY", "test-key")
    monkeypatch.setattr(sys, "argv", ["aig-skill-scan", "--repo", str(tmp_path), "-o", str(output)])

    with pytest.raises(SystemExit) as exc:
        main.cli()

    assert exc.value.code == 1
    assert not output.exists()
    agent.dispatcher.close.assert_awaited_once()
