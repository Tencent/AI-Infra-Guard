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
#
# Requirement: Any integration or derivative work must explicitly attribute
# Tencent Zhuque Lab (https://github.com/Tencent/AI-Infra-Guard) in its
# documentation or user interface, as detailed in the NOTICE file.

import inspect
from typing import TYPE_CHECKING, Any, Optional

from mcp_scan.tools.registry import get_tool_by_name, get_tools_prompt, needs_context
from mcp_scan.utils import strip_surrogates
from mcp_scan.utils.loging import logger
from mcp_scan.utils.mcp_tools import MCPTools
from mcp_scan.utils.prompt_manager import prompt_manager

if TYPE_CHECKING:  # pragma: no cover
    from mcp_scan.utils.tool_context import ToolContext

# 工具提示和真实执行必须共用同一份白名单。扫描目标和 LLM 输出均不可信，
# 因此新注册的工具不会自动获得执行权限。
_STATIC_SAFE_TOOLS = frozenset(
    {
        "finish",
        "think",
        "read_file",
        "list_files",
        "search_text",
    }
)

# 动态扫描只允许 MCP 交互包装工具，不允许本地文件或进程操作。
_DYNAMIC_SAFE_TOOLS = frozenset(
    {
        "finish",
        "think",
        "call_mcp_tool",
        "list_mcp_tools",
        "list_mcp_prompts",
        "list_mcp_resources",
    }
)


class ToolDispatcher:
    def __init__(
        self, mcp_server_url: str | None = None, mcp_headers: dict[str, str] | None = None
    ):
        """
        NOTE: __init__ must be synchronous. We do lazy MCP connection on first remote usage.
        """
        self.mcp_server_url = mcp_server_url
        self.mcp_tools_manager: MCPTools | None = None
        self.mcp_transport = None
        self.mcp_headers = mcp_headers
        self.last_connect_error: Exception | None = None

    @property
    def allowed_tools(self) -> frozenset[str]:
        """返回当前扫描模式允许的工具集合。"""
        return _DYNAMIC_SAFE_TOOLS if self.mcp_server_url else _STATIC_SAFE_TOOLS

    @property
    def scan_mode(self) -> str:
        return "dynamic" if self.mcp_server_url else "static"

    async def _ensure_mcp_manager(self) -> MCPTools | None:
        if not self.mcp_server_url:
            return None
        if self.mcp_tools_manager:
            return self.mcp_tools_manager

        self.last_connect_error = None
        transports = [self.mcp_transport] if self.mcp_transport else ["streamable-http", "sse"]
        for transport in transports:
            if not transport:
                continue
            try:
                manager = MCPTools(self.mcp_server_url, transport, headers=self.mcp_headers)  # type: ignore[arg-type]
                # verify connectivity
                await manager.describe_mcp_tools()
                self.mcp_tools_manager = manager
                logger.info(
                    f"ToolDispatcher: MCP tools manager initialized with transport: {transport}"
                )
                # 记录实际协商的协议版本和握手类型
                if manager.negotiated_protocol_version:
                    logger.info(
                        f"ToolDispatcher: MCP protocol version: {manager.negotiated_protocol_version} "
                        f"(type: {manager.negotiation_type}, transport: {transport})"
                    )
                return self.mcp_tools_manager
            except Exception as e:
                self.last_connect_error = e
                logger.warning(
                    f"ToolDispatcher: transport '{transport}' failed for {self.mcp_server_url}: {type(e).__name__}: {e}"
                )
                continue

        logger.error(
            f"ToolDispatcher: Failed to connect to MCP server: {self.mcp_server_url} "
            f"(tried transports: {transports}); last error: {self.last_connect_error}"
        )
        return None

    async def get_all_tools_prompt(self) -> str:
        """获取所有可用工具的描述 Prompt

        只暴露当前扫描模式明确授权的工具。这是提示层防护；
        call_tool 会在执行层再使用同一份白名单进行强制校验。
        """
        prompt = get_tools_prompt(sorted(self.allowed_tools))
        if self.mcp_server_url:
            manager = await self._ensure_mcp_manager()
            if not manager:
                detail = f": {self.last_connect_error}" if self.last_connect_error else ""
                raise RuntimeError(f"Failed to connect to MCP server{detail}")
            try:
                mcp_prompt = await manager.describe_mcp_tools()
                mcp_remote_prompt = prompt_manager.format_prompt(
                    "dynamic/system_prompt", mcp_tools=mcp_prompt
                )
                prompt += f"\n\n{mcp_remote_prompt}"
            except Exception as e:
                logger.error(f"Failed to fetch MCP tools description: {e}")
                return prompt
        return prompt

    async def call_tool(
        self, tool_name: str, args: dict[str, Any], context: Optional["ToolContext"] = None
    ) -> str:
        """自动识别本地或远程工具；本地异步错误返回 Error，取消信号继续传播。"""
        normalized_name = tool_name.strip().casefold()
        if normalized_name not in self.allowed_tools:
            logger.warning(
                f"Blocked tool '{tool_name}' in {self.scan_mode} scan mode — not in safe whitelist"
            )
            return f"Error: Tool '{tool_name}' is blocked by the {self.scan_mode} scan policy."

        # 1. 尝试作为本地工具调用
        tool_func = get_tool_by_name(normalized_name)
        if tool_func:
            if needs_context(normalized_name) and context:
                args["context"] = context

            try:
                result = tool_func(**args)
                if inspect.isawaitable(result):
                    result = await result
            except Exception as e:
                return f"Error: {e}"
            return self._format_result(result)
        return f"Error: Tool '{tool_name}' not found locally or MCP server is unavailable"

    def _format_result(self, result: Any) -> str:
        if isinstance(result, dict):
            ret = ""
            for k, v in result.items():
                ret += f"<{k}>{v}</{k}>\n"
            return strip_surrogates(ret)
        return strip_surrogates(str(result))

    async def close(self):
        if self.mcp_tools_manager:
            await self.mcp_tools_manager.close()
            logger.info("ToolDispatcher: MCP tools manager closed")
