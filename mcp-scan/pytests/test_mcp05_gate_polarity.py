"""Regression tests for the MCP05 gate-polarity rule (Tencent/AI-Infra-Guard#933).

``aig-mcp-scan`` reported a host-exec branch guarded by
``if not os.environ.get("ALLOW_HOST_POC"): raise`` as MCP05 command execution,
although that branch is unreachable with the variable unset. The audit prompt
has to decide such guards by whether the dangerous branch is reachable in the
switch's default state -- not by whether the condition is spelled with ``not``,
which says nothing on its own -- and has to ask for the default branch as
evidence whenever a switch is in the path. Standalone mode runs code_audit as
its only stage, so the rule has to live in that prompt.
"""

from mcp_scan.utils.prompt_manager import prompt_manager


def _subsection(heading: str, subheading: str) -> str:
    """Return the text of a ``### subheading`` inside a ``## heading`` section."""
    template = prompt_manager.load_template("agents/code_audit")
    assert heading in template
    section = template.split(heading, 1)[1].split("\n## ", 1)[0]
    assert subheading in section, f"{subheading} missing from {heading}"
    return section.split(subheading, 1)[1].split("\n### ", 1)[0]


def test_gate_direction_is_decided_by_default_reachability():
    method = _subsection("## 命令注入检测模式", "### 检测方法")

    assert "可达" in method
    assert "默认" in method
    # The two shapes the report asked to be told apart are the same condition;
    # the prompt must say so rather than key off the negation.
    assert 'if os.environ.get("ALLOW_X")' in method
    assert 'if not os.environ.get("ALLOW_X")' in method
    assert "同一个条件" in method


def test_fail_closed_exclusion_is_limited_to_the_granted_capability():
    exclusions = _subsection("## 命令注入检测模式", "### 排除条件")

    assert "fail-closed" in exclusions
    assert "能力" in exclusions
    # An injection sink behind an opt-in flag stays reportable.
    assert "仍需报告" in exclusions


def test_report_requires_the_reaching_branch_and_the_switch_default():
    requirements = _subsection("## 命令注入检测模式", "### 报告要求")

    assert "分支" in requirements
    assert "默认" in requirements
    assert "误报" in requirements
    # Only switch-guarded code owes this evidence; plain command injection
    # must not be pushed toward "treat as a false positive".
    assert "不位于任何开关之后" in requirements
