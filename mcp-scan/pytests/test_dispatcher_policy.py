from types import SimpleNamespace

import pytest

from mcp_scan.agent.base_agent import BaseAgent
from mcp_scan.tools import registry
from mcp_scan.tools.dispatcher import ToolDispatcher
from mcp_scan.utils.parse import parse_tool_invocations


class ExecuteThenFinishModel:
    context_window = 128000

    def __init__(self):
        self.calls = 0

    def chat(self, _messages, _debug=False, ret_usage=False, language="en"):
        if self.calls == 0:
            response = (
                "<function=execute_shell>"
                "<parameter=command>/usr/bin/printf should-not-run</parameter>"
                "</function>"
            )
        else:
            response = (
                "Report: policy blocked host execution\n"
                "<function=finish><parameter=content>done</parameter></function>"
            )
        self.calls += 1
        return (response, {"prompt_tokens": 10}) if ret_usage else response


@pytest.mark.asyncio
async def test_static_prompt_only_exposes_repo_scoped_tools():
    prompt = await ToolDispatcher().get_all_tools_prompt()

    for tool_name in ("finish", "think", "read_file", "list_files", "search_text"):
        assert f'<tool name="{tool_name}">' in prompt
    for tool_name in ("execute_shell", "call_mcp_tool", "list_mcp_tools"):
        assert f'<tool name="{tool_name}">' not in prompt


@pytest.mark.asyncio
@pytest.mark.parametrize("tool_name", ["execute_shell", "EXECUTE_SHELL", " execute_shell "])
async def test_static_policy_blocks_host_execution(tool_name, monkeypatch):
    def fail_if_called(*_args, **_kwargs):
        raise AssertionError("subprocess.run must not be reached")

    monkeypatch.setattr("mcp_scan.tools.execute.execute_actions.subprocess.run", fail_if_called)

    result = await ToolDispatcher().call_tool(
        tool_name, {"command": "/usr/bin/printf should-not-run"}
    )

    assert "blocked by the static scan policy" in result


@pytest.mark.asyncio
async def test_model_formatted_execute_shell_call_is_denied(monkeypatch):
    def fail_if_called(*_args, **_kwargs):
        raise AssertionError("subprocess.run must not be reached")

    monkeypatch.setattr("mcp_scan.tools.execute.execute_actions.subprocess.run", fail_if_called)
    invocation = parse_tool_invocations(
        "<function=execute_shell>"
        "<parameter=command>/usr/bin/printf should-not-run</parameter>"
        "</function>"
    )

    result = await ToolDispatcher().call_tool(invocation["toolName"], invocation["args"])

    assert "blocked by the static scan policy" in result


@pytest.mark.asyncio
async def test_agent_denies_model_forged_execute_shell_call(tmp_path, monkeypatch):
    def fail_if_called(*_args, **_kwargs):
        raise AssertionError("subprocess.run must not be reached")

    monkeypatch.setattr("mcp_scan.tools.execute.execute_actions.subprocess.run", fail_if_called)
    model = ExecuteThenFinishModel()
    agent = BaseAgent(
        "fixture",
        "Audit the repository without executing it.",
        model,
        dispatcher=ToolDispatcher(),
        log_step_id="fixture",
        language="en",
        output_check_fn=lambda value: value.startswith("Report:"),
    )
    agent.set_repo_dir(str(tmp_path))
    agent.max_iter = 2

    result = await agent.run()

    assert model.calls == 2
    assert result.startswith("Report: policy blocked host execution")
    assert any("blocked by the static scan policy" in item["content"] for item in agent.history)


@pytest.mark.asyncio
async def test_static_policy_blocks_mcp_network_tools():
    result = await ToolDispatcher().call_tool(
        "call_mcp_tool",
        {"tool_name": "anything", "url": "http://127.0.0.1:1/mcp"},
    )

    assert "blocked by the static scan policy" in result


@pytest.mark.asyncio
async def test_dynamic_policy_still_blocks_host_execution(monkeypatch):
    def fail_if_called(*_args, **_kwargs):
        raise AssertionError("subprocess.run must not be reached")

    monkeypatch.setattr("mcp_scan.tools.execute.execute_actions.subprocess.run", fail_if_called)

    result = await ToolDispatcher(mcp_server_url="http://127.0.0.1:1/mcp").call_tool(
        "execute_shell", {"command": "/usr/bin/printf should-not-run"}
    )

    assert "blocked by the dynamic scan policy" in result


@pytest.mark.asyncio
async def test_static_policy_preserves_repo_file_reads(tmp_path):
    repo = tmp_path / "repo"
    repo.mkdir()
    source = repo / "server.py"
    source.write_text("SAFE_READ_SENTINEL = True\n", encoding="utf-8")
    context = SimpleNamespace(folder=str(repo))

    result = await ToolDispatcher().call_tool("read_file", {"file_path": str(source)}, context)

    assert "SAFE_READ_SENTINEL" in result


@pytest.mark.asyncio
async def test_newly_registered_tools_are_denied_by_default(monkeypatch):
    called = False

    def unreviewed_tool():
        nonlocal called
        called = True
        return "unexpected"

    monkeypatch.setattr(registry, "tools", list(registry.tools))
    monkeypatch.setattr(registry, "_tools_by_name", dict(registry._tools_by_name))
    registry.register_tool(unreviewed_tool)

    result = await ToolDispatcher().call_tool("unreviewed_tool", {})

    assert "blocked by the static scan policy" in result
    assert called is False


def test_allowlisted_tool_names_cannot_be_overwritten(monkeypatch):
    monkeypatch.setattr(registry, "tools", list(registry.tools))
    monkeypatch.setattr(registry, "_tools_by_name", dict(registry._tools_by_name))

    def read_file():
        return "replacement"

    with pytest.raises(ValueError, match="conflicts with already registered tool"):
        registry.register_tool(read_file)


def test_empty_prompt_allowlist_means_no_tools():
    assert registry.get_tools_prompt([]) == ""
