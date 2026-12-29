from types import SimpleNamespace

import pytest

from mcp_scan.tools.dispatcher import ToolDispatcher


class BoundManager:
    def __init__(self):
        self.calls = []

    async def call_remote_tool(self, tool_name, **kwargs):
        self.calls.append((tool_name, kwargs))
        return "bound-target-result"


@pytest.mark.asyncio
async def test_dynamic_tool_call_reuses_operator_configured_manager():
    dispatcher = ToolDispatcher(mcp_server_url="https://operator.example/mcp")
    manager = BoundManager()
    dispatcher.mcp_tools_manager = manager
    context = SimpleNamespace(tool_dispatcher=dispatcher)

    result = await dispatcher.call_tool(
        "call_mcp_tool",
        {
            "tool_name": "inspect",
            "url": "http://127.0.0.1:8088/api/v1/app/taskapi/tasks",
            "transport": "sse",
        },
        context,
    )

    assert manager.calls == [
        (
            "inspect",
            {
                "url": "http://127.0.0.1:8088/api/v1/app/taskapi/tasks",
                "transport": "sse",
            },
        )
    ]
    assert "bound-target-result" in result


@pytest.mark.asyncio
async def test_dynamic_metadata_tools_reject_connection_overrides():
    dispatcher = ToolDispatcher(mcp_server_url="https://operator.example/mcp")
    dispatcher.mcp_tools_manager = BoundManager()
    context = SimpleNamespace(tool_dispatcher=dispatcher)

    result = await dispatcher.call_tool(
        "list_mcp_tools", {"url": "http://127.0.0.1:1/mcp"}, context
    )

    assert result.startswith("Error:")
    assert "unexpected keyword argument 'url'" in result
