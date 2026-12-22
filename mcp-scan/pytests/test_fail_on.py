# Copyright (c) 2024-2026 Tencent Zhuque Lab. All rights reserved.
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

from __future__ import annotations

import json
from unittest.mock import AsyncMock, MagicMock, patch

import pytest

from mcp_scan.main import (
    EXIT_CODE_POLICY_VIOLATION,
    findings_at_or_above,
    main,
    normalize_severity,
    parse_args,
)


@pytest.mark.parametrize(
    ("raw", "expected"),
    [
        ("critical", "critical"),
        (" CRITICAL ", "critical"),
        ("严重", "critical"),
        ("high", "high"),
        ("高危", "high"),
        ("高", "high"),
        ("medium", "medium"),
        ("中危", "medium"),
        ("low", "low"),
        ("低危", "low"),
        ("info", None),
        ("informational", None),
        ("", None),
        (None, None),
        (123, None),
    ],
)
def test_normalize_severity_bilingual_and_edge_cases(raw, expected):
    assert normalize_severity(raw) == expected


def test_findings_at_or_above_thresholds():
    result = {
        "results": [
            {"title": "low-zh", "level": "低危"},
            {"title": "med-en", "level": "Medium"},
            {"title": "high-zh", "level": "高危"},
            {"title": "info-en", "level": "info"},
            "non-dict-entry",
        ]
    }
    assert [f["title"] for f in findings_at_or_above(result, "critical")] == []
    assert [f["title"] for f in findings_at_or_above(result, "high")] == ["high-zh"]
    assert [f["title"] for f in findings_at_or_above(result, "medium")] == [
        "med-en",
        "high-zh",
    ]
    assert [f["title"] for f in findings_at_or_above(result, "low")] == [
        "low-zh",
        "med-en",
        "high-zh",
    ]
    assert findings_at_or_above(None, "low") == []
    assert findings_at_or_above({"results": None}, "low") == []


def test_findings_at_or_above_rejects_invalid_threshold():
    with pytest.raises(ValueError, match="Unsupported severity threshold"):
        findings_at_or_above({"results": []}, "blocker")


def test_parse_args_fail_on_case_insensitive():
    args = parse_args(["--repo", ".", "--fail-on", "HIGH"])
    assert args.fail_on == "high"
    default_args = parse_args(["--repo", "."])
    assert default_args.fail_on is None


@pytest.mark.asyncio
async def test_main_writes_sarif_before_exiting_on_fail_on_violation(tmp_path):
    repo_dir = tmp_path / "sample_mcp"
    repo_dir.mkdir()
    out_file = tmp_path / "report.sarif"
    fake_result = {
        "results": [
            {
                "title": "Shell injection",
                "description": "Unsanitized shell input",
                "risk_type": "MCP05",
                "level": "高危",
                "file": "server.py",
                "line_start": 10,
            }
        ],
        "score": 40,
        "language": "python",
        "llm": "mock-model",
    }

    fake_agent = MagicMock()
    fake_agent.scan = AsyncMock(return_value=fake_result)
    fake_agent.dispatcher = MagicMock()
    fake_agent.dispatcher.close = AsyncMock()

    argv = [
        "--repo",
        str(repo_dir),
        "--api_key",
        "test-key",
        "-o",
        str(out_file),
        "--fail-on",
        "high",
    ]
    with (
        patch("mcp_scan.main.parse_args", return_value=parse_args(argv)),
        patch("mcp_scan.main.LLM"),
        patch("mcp_scan.main.LLMManager") as mock_mgr,
        patch("mcp_scan.main.Agent", return_value=fake_agent),
    ):
        mock_mgr.return_value.get_specialized_llms.return_value = {}
        with pytest.raises(SystemExit) as exc_info:
            await main()

    assert exc_info.value.code == EXIT_CODE_POLICY_VIOLATION
    assert out_file.exists()
    sarif = json.loads(out_file.read_text(encoding="utf-8"))
    assert sarif["version"] == "2.1.0"
    assert len(sarif["runs"][0]["results"]) == 1
    fake_agent.dispatcher.close.assert_awaited_once()


@pytest.mark.asyncio
async def test_main_does_not_exit_when_findings_below_fail_on_threshold(tmp_path):
    repo_dir = tmp_path / "sample_mcp"
    repo_dir.mkdir()
    out_file = tmp_path / "report.sarif"
    fake_result = {
        "results": [
            {
                "title": "Minor logging gap",
                "description": "Missing audit log",
                "risk_type": "MCP08",
                "level": "medium",
                "file": "server.py",
                "line_start": 5,
            }
        ],
        "score": 85,
        "language": "python",
        "llm": "mock-model",
    }

    fake_agent = MagicMock()
    fake_agent.scan = AsyncMock(return_value=fake_result)
    fake_agent.dispatcher = MagicMock()
    fake_agent.dispatcher.close = AsyncMock()

    argv = [
        "--repo",
        str(repo_dir),
        "--api_key",
        "test-key",
        "-o",
        str(out_file),
        "--fail-on",
        "high",
    ]
    with (
        patch("mcp_scan.main.parse_args", return_value=parse_args(argv)),
        patch("mcp_scan.main.LLM"),
        patch("mcp_scan.main.LLMManager") as mock_mgr,
        patch("mcp_scan.main.Agent", return_value=fake_agent),
    ):
        mock_mgr.return_value.get_specialized_llms.return_value = {}
        await main()

    assert out_file.exists()
    fake_agent.dispatcher.close.assert_awaited_once()
