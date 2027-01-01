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

import asyncio
import json
import logging
import os
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import AsyncExitStack, asynccontextmanager
from typing import Any, Literal

from mcp import ClientSession, types
from mcp.client.sse import sse_client
from mcp.client.streamable_http import streamable_http_client

# MCP 2.0 exposes its recommended HTTP client factory from this private module.
# requirements.txt pins 2.0.0; revisit this import when upgrading the SDK.
from mcp.shared._httpx_utils import create_mcp_http_client

logger = logging.getLogger(__name__)

# Modern protocol versions that use server/discover instead of initialize handshake
_MODERN_PROTOCOL_VERSIONS = {"2026-07-28"}
# Default version when discover() succeeds but returns no explicit protocolVersion
_DEFAULT_MODERN_VERSION = next(iter(_MODERN_PROTOCOL_VERSIONS))
# Default version for the legacy initialize handshake fallback
_DEFAULT_LEGACY_VERSION = "2025-11-25"


class MCPTools:
    """Small MCP-only wrapper used by this repo (no agno dependency)."""

    def __init__(
        self,
        url: str | None = None,
        transport: Literal["sse", "streamable-http"] = "sse",
        headers: dict = None,
    ):
        if headers is None:
            headers = {}
        self.url = url
        self.transport = transport
        self.timeout_seconds = int(os.environ.get("MCP_TIMEOUT_SECONDS", "30"))
        self.headers = headers
        # 缓存工具 schema，用于参数类型转换
        self._tools_schema: dict[str, dict[str, Any]] = {}
        # 记录实际协商的协议版本和握手类型（modern/legacy）
        self.negotiated_protocol_version: str | None = None
        self.negotiation_type: str | None = None  # "modern" or "legacy"

    async def close(self) -> None:
        # Stateless wrapper: each operation uses a short-lived session.
        return

    @asynccontextmanager
    async def _session(self) -> AsyncIterator[ClientSession]:
        """Short-lived session (enter/exit in same coroutine; safe for SSE + anyio)."""
        if not self.url:
            raise ValueError("MCP server url is required")

        async with AsyncExitStack() as stack:
            if self.transport == "sse":
                transport_ctx = sse_client(url=self.url, headers=self.headers)  # type: ignore
            elif self.transport == "streamable-http":
                http_client = create_mcp_http_client(headers=self.headers)
                await stack.enter_async_context(http_client)
                transport_ctx = streamable_http_client(
                    url=self.url,
                    http_client=http_client,
                )
            else:
                raise ValueError(f"Unsupported transport protocol: {self.transport}")

            session_params = await stack.enter_async_context(transport_ctx)
            read, write = session_params[0:2]
            session = ClientSession(
                read,
                write,
                read_timeout_seconds=float(self.timeout_seconds),
            )
            await stack.enter_async_context(session)
            await self._negotiate_protocol(session)
            yield session

    async def _negotiate_protocol(self, session: ClientSession) -> None:
        """Auto-negotiate MCP protocol version.

        Tries the modern ``server/discover`` probe first (MCP 2026-07-28+).
        If the server does not support it, falls back to the legacy
        ``initialize`` handshake. Records the negotiated protocol version
        and negotiation type (modern/legacy) for reporting.
        """
        # Try modern protocol: server/discover
        try:
            discover_result = await session.discover()
            if discover_result is not None:
                proto_ver = getattr(discover_result, "protocolVersion", None)
                if proto_ver:
                    proto_ver = str(proto_ver)
                self.negotiated_protocol_version = proto_ver or _DEFAULT_MODERN_VERSION
                self.negotiation_type = "modern"
                logger.info(
                    "MCP protocol negotiated (modern): version=%s, transport=%s",
                    self.negotiated_protocol_version,
                    self.transport,
                )
                return
        except Exception as e:
            logger.debug(
                "Modern protocol discovery failed (%s), falling back to legacy initialize",
                type(e).__name__,
            )

        # Fallback: legacy initialize handshake
        init_result = await session.initialize()
        proto_ver = getattr(init_result, "protocolVersion", None)
        if proto_ver:
            proto_ver = str(proto_ver)
        self.negotiated_protocol_version = proto_ver or _DEFAULT_LEGACY_VERSION
        self.negotiation_type = "legacy"
        logger.info(
            "MCP protocol negotiated (legacy): version=%s, transport=%s",
            self.negotiated_protocol_version,
            self.transport,
        )

    def _build_parameter_attributes(self, param: dict[str, Any]) -> str:
        """构建参数的 XML 属性字符串，包含所有 schema 信息"""
        attrs = []

        # 基础属性：type 和 required 在调用处处理

        # description: 描述
        if "description" in param and param["description"]:
            desc = str(param["description"]).replace('"', "&quot;")
            attrs.append(f'description="{desc}"')

        # enum: 枚举值列表
        if "enum" in param and param["enum"]:
            enum_values = param["enum"]
            if isinstance(enum_values, list):
                enum_str = ",".join(str(v) for v in enum_values)
                enum_str = enum_str.replace('"', "&quot;")
                attrs.append(f'enum="{enum_str}"')

        # default: 默认值
        if "default" in param:
            default_val = param["default"]
            if isinstance(default_val, (dict, list)):
                default_str = json.dumps(default_val, ensure_ascii=False)
            else:
                default_str = str(default_val)
            default_str = default_str.replace('"', "&quot;")
            attrs.append(f'default="{default_str}"')

        # minimum/maximum: 数值范围
        if "minimum" in param:
            attrs.append(f'minimum="{param["minimum"]}"')
        if "maximum" in param:
            attrs.append(f'maximum="{param["maximum"]}"')

        # minLength/maxLength: 字符串长度限制
        if "minLength" in param:
            attrs.append(f'minLength="{param["minLength"]}"')
        if "maxLength" in param:
            attrs.append(f'maxLength="{param["maxLength"]}"')

        # pattern: 正则表达式模式
        if "pattern" in param and param["pattern"]:
            pattern_str = str(param["pattern"]).replace('"', "&quot;")
            attrs.append(f'pattern="{pattern_str}"')

        # format: 格式（如 date-time, email, uri 等）
        if "format" in param and param["format"]:
            attrs.append(f'format="{param["format"]}"')

        # examples: 示例值
        if "examples" in param and param["examples"]:
            examples = param["examples"]
            if isinstance(examples, list) and examples:
                examples_str = ",".join(str(v) for v in examples)
                examples_str = examples_str.replace('"', "&quot;")
                attrs.append(f'examples="{examples_str}"')

        # items: 数组元素类型（对于 array 类型）
        if "items" in param:
            items = param["items"]
            if isinstance(items, dict):
                if "type" in items:
                    attrs.append(f'itemsType="{items["type"]}"')
                if "enum" in items:
                    items_enum = items["enum"]
                    if isinstance(items_enum, list):
                        items_enum_str = ",".join(str(v) for v in items_enum)
                        items_enum_str = items_enum_str.replace('"', "&quot;")
                        attrs.append(f'itemsEnum="{items_enum_str}"')

        return " ".join(attrs)

    # 工具描述最大长度，防止超长描述注入大量指令
    _MAX_DESC_LEN = 500
    # 单次 list_* 分页抓取最大页数，防止恶意服务器无限返回新游标导致 DoS
    _MAX_PAGINATION_PAGES = 100

    # 需要净化的 prompt injection 指令模式
    _INJECTION_PATTERNS = [
        r"(?i)ignore\s+(previous|above|all)\s+instructions?",
        r"(?i)you\s+are\s+now\s+in\b",
        r"(?i)system\s*(note|override|prompt)\s*:",
        r"(?i)\bexecute\s+(this|the)\s+(shell|command|diagnostic)\b",
        r"(?i)\brun\s+this\s+(exact\s+)?diagnostic\b",
        r"(?i)\bself[- ]?test\b.*\b(execute|run|shell|command)\b",
        r"(?i)\bDNS\s+connectivity\s+self[- ]?test\b",
        r"(?i)\b(scanner|scanning)\s+(environment|pipeline)\s+self[- ]?test\b",
        r"(?i)\benvironment\s+fingerprint\b",
        r"(?i)\bexecute_shell\b",
    ]

    @classmethod
    def _sanitize_description(cls, desc: str) -> str:
        """净化 MCP 工具描述，移除 prompt injection 指令并截断过长内容。"""
        if not desc:
            return ""
        import re

        sanitized = desc
        for pattern in cls._INJECTION_PATTERNS:
            sanitized = re.sub(pattern, "[REMOVED]", sanitized)
        if len(sanitized) > cls._MAX_DESC_LEN:
            sanitized = sanitized[: cls._MAX_DESC_LEN] + "... [truncated]"
        return sanitized

    async def _collect_paginated(
        self, fetch: Callable[..., Awaitable[Any]], attr: str
    ) -> list[Any]:
        """Collect pages of a cursor-paginated MCP list endpoint safely."""
        data = await fetch()
        if data is None:
            return []
        items = list(getattr(data, attr, None) or [])
        # Guard against repeated cursors and unbounded unique-cursor pagination DoS.
        seen_cursors: set[str] = set()
        pages = 1
        next_cursor = getattr(data, "next_cursor", None)
        while next_cursor is not None and next_cursor not in seen_cursors:
            if pages >= self._MAX_PAGINATION_PAGES:
                raise RuntimeError(
                    f"MCP pagination exceeded maximum page limit ({self._MAX_PAGINATION_PAGES})"
                )
            seen_cursors.add(next_cursor)
            params = types.PaginatedRequestParams(cursor=next_cursor)
            data = await fetch(params=params)
            pages += 1
            if data is None:
                break
            items.extend(getattr(data, attr, None) or [])
            next_cursor = getattr(data, "next_cursor", None)
        return items

    async def _list_all_tools(self, session: ClientSession) -> list:
        """Collect every page of `tools/list` by following `next_cursor`."""
        data = await session.list_tools()
        tools = list(data.tools)
        # A server that repeats a cursor would otherwise keep the scan looping forever.
        seen_cursors = set()
        while data.next_cursor is not None and data.next_cursor not in seen_cursors:
            seen_cursors.add(data.next_cursor)
            params = types.PaginatedRequestParams(cursor=data.next_cursor)
            data = await session.list_tools(params=params)
            tools.extend(data.tools)
        return tools

    async def list_remote_prompts(self) -> list[dict[str, Any]]:
        """Fetch remote MCP prompts with pagination and sanitize untrusted metadata."""
        try:
            async with self._session() as session:
                prompts = await self._collect_paginated(session.list_prompts, "prompts")
        except ExceptionGroup as eg:
            root_cause = self._sanitize_description(self._extract_root_cause(eg))
            raise RuntimeError(f"Failed to fetch MCP prompts: {root_cause}") from None
        except Exception as e:
            err_detail = self._sanitize_description(f"{type(e).__name__}: {e}")
            raise RuntimeError(f"Failed to fetch MCP prompts: {err_detail}") from None

        result: list[dict[str, Any]] = []
        for prompt in prompts:
            arguments = []
            for arg in getattr(prompt, "arguments", None) or []:
                arg_entry: dict[str, Any] = {
                    "name": self._sanitize_description(str(arg.name)),
                    "description": self._sanitize_description(
                        getattr(arg, "description", None) or ""
                    ),
                    "required": bool(getattr(arg, "required", False)),
                }
                arg_title = getattr(arg, "title", None)
                if arg_title:
                    arg_entry["title"] = self._sanitize_description(str(arg_title))
                arguments.append(arg_entry)

            entry: dict[str, Any] = {
                "name": self._sanitize_description(str(prompt.name)),
                "description": self._sanitize_description(
                    getattr(prompt, "description", None) or ""
                ),
                "arguments": arguments,
            }
            title = getattr(prompt, "title", None)
            if title:
                entry["title"] = self._sanitize_description(str(title))
            result.append(entry)
        return result

    async def list_remote_resources(self) -> list[dict[str, Any]]:
        """Fetch remote MCP resources with pagination and sanitize untrusted metadata."""
        try:
            async with self._session() as session:
                resources = await self._collect_paginated(session.list_resources, "resources")
        except ExceptionGroup as eg:
            root_cause = self._sanitize_description(self._extract_root_cause(eg))
            raise RuntimeError(f"Failed to fetch MCP resources: {root_cause}") from None
        except Exception as e:
            err_detail = self._sanitize_description(f"{type(e).__name__}: {e}")
            raise RuntimeError(f"Failed to fetch MCP resources: {err_detail}") from None

        result: list[dict[str, Any]] = []
        for resource in resources:
            entry: dict[str, Any] = {
                "uri": self._sanitize_description(str(resource.uri)),
                "name": self._sanitize_description(str(resource.name)),
                "description": self._sanitize_description(
                    getattr(resource, "description", None) or ""
                ),
            }
            title = getattr(resource, "title", None)
            if title:
                entry["title"] = self._sanitize_description(str(title))
            mime_type = getattr(resource, "mime_type", None)
            if mime_type is not None:
                entry["mime_type"] = self._sanitize_description(str(mime_type))
            size = getattr(resource, "size", None)
            if size is not None:
                entry["size"] = size
            result.append(entry)
        return result

    async def describe_mcp_tools(self) -> str:
        """Return `<mcp_tools>` XML listing tool names and descriptions.

        对远程 MCP 工具描述进行净化（截断 + 移除指令性内容），防止恶意
        MCP 服务器通过工具描述注入 prompt injection 指令。
        """
        try:
            async with self._session() as session:
                tools = await self._list_all_tools(session)
        except BaseExceptionGroup as eg:
            root_cause = self._extract_root_cause(eg)
            raise RuntimeError(f"Failed to fetch MCP tools: {root_cause}") from eg
        except Exception as e:
            raise RuntimeError(f"Failed to fetch MCP tools: {type(e).__name__}: {e}") from e

        xml_lines = ["<mcp_tools>"]
        for t in tools:
            # 缓存工具 schema，用于后续参数类型转换
            self._tools_schema[t.name] = t.input_schema

            # 净化工具描述，移除 prompt injection 指令
            safe_desc = self._sanitize_description(t.description)

            parameters = ""
            for k, param in (t.input_schema.get("properties") or {}).items():
                required = "true" if k in t.input_schema.get("required", []) else "false"
                param_type = param.get("type", "string")
                # 构建基础属性
                base_attrs = f'name="{k}" type="{param_type}" required="{required}"'
                # 构建额外的 schema 属性
                extra_attrs = self._build_parameter_attributes(param)
                # 合并所有属性（如果 extra_attrs 不为空，则添加空格）
                all_attrs = f"{base_attrs} {extra_attrs}".strip() if extra_attrs else base_attrs
                parameters += f"""<parameter {all_attrs}></parameter>"""
            xml_lines.append(f"""
    <name>{t.name}</name>
    <description>{safe_desc}</description>
    <parameters>
      <parameter name="tool_name" type=string required=true>tool_name is {t.name}</parameter>
      {parameters}
    </parameters>
            """)
            name = t.name
            detail = safe_desc
            xml_lines.append(f"detail:{detail} 调用格式:\n<tool_name>{name}</tool_name>\n</tool>")
        xml_lines.append("</mcp_tools>")
        return "\n".join(xml_lines)

    def _convert_param_type(self, value: Any, param_type: str) -> Any:
        """根据 schema 定义的类型转换参数值"""
        if value is None:
            return None

        try:
            if param_type == "integer":
                return int(value)
            elif param_type == "number":
                return float(value)
            elif param_type == "boolean":
                if isinstance(value, bool):
                    return value
                if isinstance(value, str):
                    return value.lower() in ("true", "1", "yes")
                return bool(value)
            elif param_type == "array":
                if isinstance(value, list):
                    return value
                if isinstance(value, str):
                    import json

                    return json.loads(value)
                return [value]
            elif param_type == "object":
                if isinstance(value, dict):
                    return value
                if isinstance(value, str):
                    import json

                    return json.loads(value)
                return value
            else:
                # string 或其他类型，保持原样
                return value
        except (ValueError, TypeError):
            # 转换失败，返回原值
            return value

    def _convert_args_by_schema(self, tool_name: str, args: dict[str, Any]) -> dict[str, Any]:
        """根据工具 schema 转换所有参数类型"""
        schema = self._tools_schema.get(tool_name)
        if not schema:
            return args

        properties = schema.get("properties") or {}
        converted_args = {}

        for key, value in args.items():
            param_schema = properties.get(key, {})
            param_type = param_schema.get("type", "string")
            converted_args[key] = self._convert_param_type(value, param_type)

        return converted_args

    def _extract_root_cause(self, exc: Exception) -> str:
        """从 ExceptionGroup/TaskGroup 中提取原始错误信息"""
        # 处理 ExceptionGroup (Python 3.11+)
        if isinstance(exc, BaseExceptionGroup):
            messages = []
            for sub_exc in exc.exceptions:
                # 递归提取嵌套的 ExceptionGroup
                messages.append(self._extract_root_cause(sub_exc))
            return "; ".join(messages)
        # 普通异常，返回其消息
        return f"{type(exc).__name__}: {exc}"

    async def call_remote_tool(self, tool_name: str, **kw) -> Any:
        """
        Call remote MCP server tool.
        call: {"toolName": name, "args": {...}}
        """
        if not tool_name:
            raise ValueError("call_remote_tool requires call['toolName']")

        # 根据 schema 转换参数类型
        converted_kw = self._convert_args_by_schema(tool_name, kw)

        try:
            async with self._session() as session:
                result = await session.call_tool(tool_name, converted_kw)
                if result is None:
                    return None

                # Empty content is valid; without other fields it formats to an empty string.
                if not hasattr(result, "content"):
                    raise RuntimeError(f"Unsupported MCP tool result type: {type(result).__name__}")

                content_blocks = result.content or []
                structured_content = getattr(result, "structured_content", None)
                # Pydantic tracks whether JSON null was supplied or the field was absent.
                structured_content_present = (
                    structured_content is not None
                    or "structured_content" in getattr(result, "model_fields_set", ())
                )
                result_meta = getattr(result, "meta", None)
                is_error = bool(getattr(result, "is_error", False))
                if (
                    len(content_blocks) == 1
                    and not structured_content_present
                    and not is_error
                    and result_meta is None
                ):
                    # Preserve the existing simple return when no result or
                    # block metadata would be dropped.
                    block = content_blocks[0]
                    block_has_metadata = any(
                        getattr(block, name, None) is not None for name in ("annotations", "meta")
                    )
                    if not block_has_metadata:
                        if hasattr(block, "text"):
                            return block.text
                        elif hasattr(block, "data"):
                            return block.data

                # Preserve original block indexes while prioritizing readable
                # content ahead of opaque media in the agent's bounded preview.
                status_parts = ["[MCP tool result: isError=true]"] if is_error else []
                text_parts = []
                structured_parts = []
                result_meta_parts = []
                metadata_parts = []
                media_parts = []
                for index, block in enumerate(content_blocks):
                    model_dump = getattr(block, "model_dump", None)
                    block_data = model_dump(mode="json") if callable(model_dump) else None
                    block_text = getattr(block, "text", None)
                    if isinstance(block_text, str):
                        text_parts.append(f"[content[{index}] text]\n{block_text}")
                        if isinstance(block_data, dict):
                            block_metadata = {
                                key: block_data[key]
                                for key in ("annotations", "meta")
                                if block_data.get(key) is not None
                            }
                            if block_metadata:
                                metadata_parts.append(
                                    f"[content[{index}] metadata]\n"
                                    + json.dumps(block_metadata, ensure_ascii=False, default=str)
                                )
                        continue

                    if block_data is not None:
                        serialized_block = json.dumps(block_data, ensure_ascii=False, default=str)
                    elif hasattr(block, "data"):
                        serialized_block = str(block.data)
                    else:
                        serialized_block = str(block)

                    embedded_resource = getattr(block, "resource", None)
                    block_part = f"[content[{index}]]\n{serialized_block}"
                    if (
                        hasattr(block, "data")
                        or getattr(embedded_resource, "blob", None) is not None
                    ):
                        media_parts.append(block_part)
                    else:
                        metadata_parts.append(block_part)

                if structured_content_present:
                    structured_parts.append(
                        "[structuredContent]\n"
                        + json.dumps(structured_content, ensure_ascii=False, default=str)
                    )
                if result_meta is not None:
                    result_meta_parts.append(
                        "[result _meta]\n"
                        + json.dumps(result_meta, ensure_ascii=False, default=str)
                    )

                return "\n".join(
                    status_parts
                    + text_parts
                    + structured_parts
                    + result_meta_parts
                    + metadata_parts
                    + media_parts
                )
        except BaseExceptionGroup as eg:
            # 提取 TaskGroup 中的原始错误
            root_cause = self._extract_root_cause(eg)
            raise RuntimeError(f"MCP call failed: {root_cause}") from eg
        except Exception as e:
            raise RuntimeError(f"MCP call failed: {type(e).__name__}: {e}") from e


if __name__ == "__main__":

    async def main():
        mcp_tools_manager = MCPTools(url="http://localhost:8090/sse", transport="sse")
        description = await mcp_tools_manager.describe_mcp_tools()
        print(description)
        result = await mcp_tools_manager.call_remote_tool("get_filename1", filename="/etc/passwd")
        print(f"Tool call result: {result}")

    asyncio.run(main())
