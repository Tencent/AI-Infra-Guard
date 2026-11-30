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

from __future__ import annotations

import inspect
from typing import TYPE_CHECKING, Any

from skill_scan.tools.call_compat import prepare_tool_call
from skill_scan.tools.registry import (
    get_tool_by_name,
    get_tool_names,
    get_tools_prompt,
    needs_context,
)
from skill_scan.utils.loging import logger
from skill_scan.utils.systemone_triage import is_systemone_enabled

if TYPE_CHECKING:
    from skill_scan.utils.tool_context import ToolContext

# Tool set dedicated to aig-skill-scan
_SKILL_TOOLS = [
    "finish",
    "think",
    "read_file",
    "ls",
    "grep",
    "dir_tree",
    "base64_decode",
]
_SYSTEMONE_TOOL = "semantic_slice_triage"


class ToolDispatcher:
    """Tool dispatcher for aig-skill-scan.

    aig-skill-scan only uses local tools and optional System One semantic triage.
    """

    def __init__(self, enable_systemone_triage: bool | None = None):
        self.enable_systemone_triage = (
            is_systemone_enabled()
            if enable_systemone_triage is None
            else bool(enable_systemone_triage)
        )
        self.last_triage_result: Any = None
        self.triage_history: list[Any] = []

    def _active_tools(self) -> list[str]:
        if getattr(self, "enable_systemone_triage", False):
            return [*_SKILL_TOOLS, _SYSTEMONE_TOOL]
        return list(_SKILL_TOOLS)

    async def get_all_tools_prompt(self) -> str:
        """Get the description prompt for all available tools."""
        return get_tools_prompt(self._active_tools())

    async def call_tool(
        self, tool_name: str, args: dict[str, Any], context: ToolContext | None = None
    ) -> str:
        """Unified call entry point.

        Missing/legacy arguments are normalized first so a bad LLM tool call
        returns a retryable error (or a recovered listing) instead of a raw
        TypeError that aborts project discovery (issue #629).
        Async execution errors use the same handling; cancellation propagates.
        """
        active_tools = self._active_tools()
        canonical, prepared, error = prepare_tool_call(
            tool_name,
            args,
            context,
            get_tool=get_tool_by_name,
            known_names=[n for n in get_tool_names() if n in active_tools or n != _SYSTEMONE_TOOL],
            available_prompt_tools=active_tools,
        )
        if canonical == _SYSTEMONE_TOOL and _SYSTEMONE_TOOL not in active_tools:
            return (
                f"Error: Tool '{tool_name}' is not enabled (SYSTEMONE_BASE_URL is unset). "
                f"Available tools: {', '.join(active_tools)}."
            )
        if error:
            logger.warning(f"Tool call rejected/recovered: {tool_name} -> {error.splitlines()[0]}")
            return error

        tool_func = get_tool_by_name(canonical)
        if not tool_func:
            return f"Error: Tool '{tool_name}' not found"

        if needs_context(canonical) and context:
            prepared["context"] = context
        try:
            result = tool_func(**prepared)
            if inspect.isawaitable(result):
                result = await result
        except TypeError as e:
            # Last-resort guard: never leak a raw missing-argument TypeError
            # back as an unexplained failure.
            return (
                f"Error: Tool '{canonical}' could not be executed because of "
                f"invalid arguments: {e}. Retry with the documented parameter tags."
            )
        except Exception as e:
            return f"Error: {e}"
        formatted = self._format_result(result)
        if tool_name != canonical:
            formatted = (
                f"<recovered>Mapped '{tool_name}' to '{canonical}' so discovery "
                f"can continue. Prefer {canonical} on the next call.</recovered>\n"
                f"{formatted}"
            )
        return formatted

    def _format_result(self, result: Any) -> str:
        if isinstance(result, dict):
            ret = ""
            for k, v in result.items():
                if isinstance(v, list):
                    items = "\n".join(str(i) for i in v)
                    ret += f"<{k}>\n{items}\n</{k}>\n"
                else:
                    ret += f"<{k}>{v}</{k}>\n"
            return self._strip_surrogates(ret)
        return self._strip_surrogates(str(result))

    @staticmethod
    def _strip_surrogates(s: str) -> str:
        """Remove lone surrogate characters that arise from non-UTF-8 filenames.

        Python's os.walk()/os.listdir() decodes filenames using 'surrogateescape'
        error handler, producing lone surrogates (\\udc00-\\udfff) for bytes that
        are not valid UTF-8. These would crash JSON serialization downstream and
        pollute the LLM context, so we replace them with '?' here.
        """
        try:
            return s.encode('utf-8', 'replace').decode('utf-8')
        except (UnicodeDecodeError, UnicodeEncodeError):
            return s.encode('utf-8', 'ignore').decode('utf-8')

    async def close(self):
        pass
