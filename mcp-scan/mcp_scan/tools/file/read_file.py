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

import os
from collections.abc import Iterator
from typing import Any

from mcp_scan.tools.registry import register_tool
from mcp_scan.utils import strip_surrogates
from mcp_scan.utils.loging import logger
from mcp_scan.utils.tool_context import ToolContext

_SKIP_DIRS = {
    ".git",
    ".next",
    ".nuxt",
    ".venv",
    "__pycache__",
    "build",
    "dist",
    "node_modules",
    "venv",
}
_MAX_PAGE_SIZE = 500
_MAX_CURSOR = 1_000_000
_MAX_SEARCH_FILE_SIZE = 1024 * 1024
_MAX_QUERY_LENGTH = 256
_MAX_RESULT_LINE_LENGTH = 500


def _resolve_allowed_path(path: str | None, context: ToolContext | None) -> tuple[str, str] | None:
    if not context or not context.folder:
        return None

    allowed_root = os.path.realpath(context.folder)
    raw_path = path or "."
    if not isinstance(raw_path, str) or len(raw_path) > 4096:
        return None

    if os.path.isabs(raw_path):
        target_path = os.path.realpath(raw_path)
    else:
        target_path = os.path.realpath(os.path.join(allowed_root, raw_path))

    try:
        if os.path.commonpath([allowed_root, target_path]) != allowed_root:
            return None
    except ValueError:
        return None
    return allowed_root, target_path


def _is_path_allowed(file_path: str, context: ToolContext | None) -> bool:
    return _resolve_allowed_path(file_path, context) is not None


def _bounded_int(value: Any, *, default: int, minimum: int, maximum: int) -> int | None:
    if value is None or value == "":
        return default
    try:
        parsed = int(value)
    except (TypeError, ValueError):
        return None
    if parsed < minimum or parsed > maximum:
        return None
    return parsed


def _iter_repo_files(target_path: str, allowed_root: str) -> Iterator[str]:
    if os.path.isfile(target_path):
        yield target_path
        return
    if not os.path.isdir(target_path):
        return

    for current_root, dirs, files in os.walk(target_path, followlinks=False):
        dirs[:] = sorted(
            dirname
            for dirname in dirs
            if dirname not in _SKIP_DIRS and not os.path.islink(os.path.join(current_root, dirname))
        )
        for filename in sorted(files):
            candidate = os.path.join(current_root, filename)
            if os.path.islink(candidate):
                continue
            resolved = os.path.realpath(candidate)
            try:
                if os.path.commonpath([allowed_root, resolved]) != allowed_root:
                    continue
            except ValueError:
                continue
            if os.path.isfile(resolved):
                yield resolved


@register_tool
def read_file(file_path: str, context: ToolContext = None) -> dict[str, Any]:
    """读取文件内容

    Args:
        file_path: 文件路径

    Returns:
        包含成功状态和文件内容的字典
    """
    try:
        resolved = _resolve_allowed_path(file_path, context)
        if not resolved:
            return {
                "success": False,
                "message": f"Path is not allowed: {file_path}, you can only access the given directory",
            }
        _, target_path = resolved
        if not os.path.exists(target_path):
            return {
                "success": False,
                "message": f"File not found: {file_path}",
            }

        if not os.path.isfile(target_path):
            return {
                "success": False,
                "message": f"Path is not a file: {file_path}",
            }

        with open(target_path, encoding="utf-8") as f:
            content = f.read()

        logger.info(f"Read file: {target_path} ({len(content)} chars)")

        return {"data": content}

    except UnicodeDecodeError:
        return {
            "success": False,
            "message": f"Failed to decode file {file_path}. File may be binary.",
        }
    except PermissionError:
        return {
            "success": False,
            "message": f"Permission denied: {file_path}",
        }
    except Exception as e:
        logger.error(f"Error reading file {file_path}: {e}")
        return {
            "success": False,
            "message": f"Error reading file: {str(e)}",
        }


@register_tool
def list_files(
    path: str = ".",
    cursor: int = 0,
    limit: int = 200,
    context: ToolContext = None,
) -> dict[str, Any]:
    """List repository files using stable, bounded pagination."""
    resolved = _resolve_allowed_path(path, context)
    if not resolved:
        return {"success": False, "message": f"Path is not allowed: {path}"}
    allowed_root, target_path = resolved
    if not os.path.exists(target_path):
        return {"success": False, "message": f"Path not found: {path}"}

    parsed_cursor = _bounded_int(cursor, default=0, minimum=0, maximum=_MAX_CURSOR)
    parsed_limit = _bounded_int(limit, default=200, minimum=1, maximum=_MAX_PAGE_SIZE)
    if parsed_cursor is None or parsed_limit is None:
        return {
            "success": False,
            "message": (f"cursor must be 0-{_MAX_CURSOR} and limit must be 1-{_MAX_PAGE_SIZE}"),
        }

    entries: list[str] = []
    has_more = False
    for index, file_path in enumerate(_iter_repo_files(target_path, allowed_root)):
        if index < parsed_cursor:
            continue
        if len(entries) >= parsed_limit:
            has_more = True
            break
        entries.append(strip_surrogates(os.path.relpath(file_path, allowed_root)))

    next_cursor = parsed_cursor + len(entries) if has_more else None
    return {
        "success": True,
        "entries": entries,
        "next_cursor": next_cursor,
        "has_more": has_more,
    }


@register_tool
def search_text(
    query: str,
    path: str = ".",
    cursor: int = 0,
    limit: int = 50,
    case_sensitive: bool = False,
    context: ToolContext = None,
) -> dict[str, Any]:
    """Search plain text within repository files without invoking a process or regex engine."""
    if not isinstance(query, str) or not query or len(query) > _MAX_QUERY_LENGTH:
        return {
            "success": False,
            "message": f"query must contain 1-{_MAX_QUERY_LENGTH} characters",
        }
    resolved = _resolve_allowed_path(path, context)
    if not resolved:
        return {"success": False, "message": f"Path is not allowed: {path}"}
    allowed_root, target_path = resolved
    if not os.path.exists(target_path):
        return {"success": False, "message": f"Path not found: {path}"}

    parsed_cursor = _bounded_int(cursor, default=0, minimum=0, maximum=_MAX_CURSOR)
    parsed_limit = _bounded_int(limit, default=50, minimum=1, maximum=_MAX_PAGE_SIZE)
    if parsed_cursor is None or parsed_limit is None:
        return {
            "success": False,
            "message": (f"cursor must be 0-{_MAX_CURSOR} and limit must be 1-{_MAX_PAGE_SIZE}"),
        }

    if isinstance(case_sensitive, str):
        match_case = case_sensitive.strip().casefold() in {"1", "true", "yes", "on"}
    else:
        match_case = bool(case_sensitive)
    needle = query if match_case else query.casefold()

    results: list[dict[str, Any]] = []
    match_index = 0
    has_more = False
    for file_path in _iter_repo_files(target_path, allowed_root):
        try:
            if os.path.getsize(file_path) > _MAX_SEARCH_FILE_SIZE:
                continue
            with open(file_path, encoding="utf-8", errors="replace") as handle:
                for line_number, line in enumerate(handle, 1):
                    haystack = line if match_case else line.casefold()
                    if needle not in haystack:
                        continue
                    if match_index < parsed_cursor:
                        match_index += 1
                        continue
                    if len(results) >= parsed_limit:
                        has_more = True
                        break
                    results.append(
                        {
                            "path": strip_surrogates(os.path.relpath(file_path, allowed_root)),
                            "line": line_number,
                            "text": strip_surrogates(line.strip()[:_MAX_RESULT_LINE_LENGTH]),
                        }
                    )
                    match_index += 1
        except (OSError, UnicodeError):
            continue
        if has_more:
            break

    next_cursor = parsed_cursor + len(results) if has_more else None
    return {
        "success": True,
        "results": results,
        "next_cursor": next_cursor,
        "has_more": has_more,
    }
