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

import json
import os
import re
import uuid
from typing import Any

from skill_scan.tools.dispatcher import ToolDispatcher
from skill_scan.utils.aig_logger import mcpLogger
from skill_scan.utils.llm import LLM
from skill_scan.utils.loging import logger
from skill_scan.utils.parse import clean_content, parse_tool_invocations_all
from skill_scan.utils.prompt_manager import prompt_manager
from skill_scan.utils.tool_context import ToolContext

_MAX_HISTORY_TOOL_RESULT_CHARS = 40000
_TOOL_RESULT_PREVIEW_CHARS = 20000


class BaseAgent:

    def __init__(
        self,
        name: str,
        instruction: str,
        llm: LLM,
        dispatcher: ToolDispatcher,
        specialized_llms: dict = None,
        log_step_id: str = None,
        debug: bool = False,
        capabilities: list[str] = None,
        output_format: str | None = None,
        output_check_fn: callable = None,
        language: str = "zh",
        required_read_files: list[str] | None = None,
    ):
        self.llm = llm
        self.name = name
        self.dispatcher = dispatcher
        self.specialized_llms = specialized_llms or {}
        self.instruction = instruction
        self.capabilities = capabilities or ["standard"]
        self.output_format = output_format
        self.step_id = log_step_id
        self.debug = debug
        self.repo_dir = ""
        self.output_check_fn = output_check_fn
        self.language = language
        self._required_read_files: list[str] = [
            p.replace("\\", "/").lstrip("./") for p in (required_read_files or []) if p
        ]
        self._read_files: set[str] = set()
        self._coverage_nudges = 0
        self._max_coverage_nudges = 2
        self._triaged_tier_a_ranges: dict[str, list[tuple[int, int]]] = {}
        self._triaged_unscanned_files: set[str] = set()
        self._triaged_unscanned_slices: list[str] = []
        self._read_ranges_by_file: dict[str, list[tuple[int, int]]] = {}
        self._known_total_lines: dict[str, int] = {}
        self._partial_read_files: set[str] = set()
        # loop control
        self.iter = 0
        self.max_iter = 80
        self.is_finished = False
        self.stalled_rounds = 0
        self.seen_tool_calls: set[str] = set()
        # context
        self.history = []
        self.original_task = ""
        self.summary_memory = ""
        self.tool_cache: dict[str, str] = {}
        # Context compaction threshold
        self.max_history_tokens = max(int((llm.context_window or 128000) * 0.6), 1)
        self.keep_recent_msgs = 8

    async def initialize(self):
        """Asynchronously initialize the system prompt"""
        if not self.history:
            system_prompt = await self.generate_system_prompt()
            self.history.append({"role": "system", "content": system_prompt})

    def add_user_message(self, message: str):
        self.history.append({"role": "user", "content": message})

    def set_repo_dir(self, repo_dir: str):
        self.repo_dir = repo_dir

    def should_compact_history(self, usage: dict | None = None) -> bool:
        if len(self.history) - 2 <= self.keep_recent_msgs:
            return False
        prompt_tokens = None
        if usage:
            prompt_tokens = usage.get("prompt_tokens")
        if isinstance(prompt_tokens, int):
            return prompt_tokens >= self.max_history_tokens
        return len(self.history) > 24

    def compact_history(self):
        recent_start = max(2, len(self.history) - self.keep_recent_msgs)

        msgs_to_compact = []
        if self.summary_memory:
            msgs_to_compact.append(
                {"role": "user", "content": self._build_summary_memory_message()}
            )
        msgs_to_compact.extend(self.history[2:recent_start])
        if not msgs_to_compact:
            return

        compact_prompt = prompt_manager.load_template("compact")
        msgs_to_compact.append({"role": "user", "content": compact_prompt})
        compacted_msgs = self.llm.chat(msgs_to_compact)
        self.summary_memory = compacted_msgs

        if not self.original_task:
            self.original_task = self.history[1]["content"]

        system_prompt = self.history[0]
        recent_msgs = self.history[-self.keep_recent_msgs:]
        self.history = [
            system_prompt,
            {"role": "user", "content": self._build_task_message()},
            *recent_msgs,
        ]

    async def generate_system_prompt(self):
        tools_prompt = await self.dispatcher.get_all_tools_prompt()
        template_name = "system_prompt"
        format_kwargs = {
            "generate_tools": tools_prompt,
            "name": self.name,
            "instruction": self.instruction,
        }
        return prompt_manager.format_prompt(template_name, **format_kwargs)

    def next_prompt(self):
        return prompt_manager.format_prompt("next_prompt", round=self.iter)

    async def run(self):
        await self.initialize()
        return await self._run()

    async def _run(self):
        logger.info(f"Agent {self.name} started with max_iter={self.max_iter}")
        result = ""
        while not self.is_finished and self.iter < self.max_iter:
            logger.debug(f"\n{'=' * 50}\nIteration {self.iter}\n{'=' * 50}")
            response, usage = self.llm.chat(self.history, self.debug, ret_usage=True)
            logger.debug(f"LLM Response: {response}")

            self.history.append({"role": "assistant", "content": response})
            res = await self.handle_response(response)
            if res is not None:
                result = res

            self.iter += 1
            if self.should_compact_history(usage) and not self.is_finished:
                logger.info(
                    "Prompt tokens %s exceeded limit %s, compacting context",
                    usage.get("prompt_tokens") if usage else None,
                    self.max_history_tokens,
                )
                self.compact_history()

        if not self.is_finished:
            logger.warning(f"Max iterations ({self.max_iter}) reached")
            mcpLogger.status_update(
                self.step_id,
                "达到最大迭代次数，返回当前结果"
                if self.language != "en"
                else "Max iterations reached, returning current result",
                "",
                "completed",
            )
            if not result:
                result = await self._format_final_output()
        return result

    async def handle_response(self, response: str):
        tool_invocations = parse_tool_invocations_all(response)
        # The dispatcher resolves tool names case-insensitively, so a model
        # writing ``Finish`` runs the finish tool. Use the canonical name here
        # as well, or the agent never treats the call as the end of the scan.
        for call in tool_invocations:
            if call["toolName"].lower() == "finish":
                call["toolName"] = "finish"
        description = clean_content(response)
        # Some OpenAI-compatible models return the requested final payload
        # directly instead of wrapping it in a ``finish`` tool call. Accept a
        # payload that passes the stage validator so an already-complete scan
        # does not continue looping until max_iter.
        if (
            not tool_invocations
            and description
            and self.output_check_fn
            and self.output_check_fn(description)
        ):
            missing_reads = self._missing_required_reads_for_conclusion(description)
            if missing_reads:
                self._append_coverage_deferral(missing_reads)
                return None
            self.is_finished = True
            logger.info("Accepted valid direct final output without finish tool call.")
            mcpLogger.status_update(self.step_id, description, "", "completed")
            return description

        if tool_invocations:
            seen_tool_calls = getattr(self, "seen_tool_calls", set())
            signatures = {
                json.dumps(call, ensure_ascii=False, sort_keys=True, default=str)
                for call in tool_invocations
                if call["toolName"] != "finish"
            }
            if signatures and signatures.issubset(seen_tool_calls):
                self.stalled_rounds = getattr(self, "stalled_rounds", 0) + 1
            else:
                self.stalled_rounds = 0
                seen_tool_calls.update(signatures)
            self.seen_tool_calls = seen_tool_calls
        else:
            self.stalled_rounds = getattr(self, "stalled_rounds", 0) + 1

        # Repeated reads and prose-only responses are a common compatibility
        # failure mode for tool-calling models. Once three consecutive rounds
        # add no new evidence, ask the formatter to finish from the accumulated
        # history instead of spending the remaining iteration budget looping.
        has_audit_evidence = bool(getattr(self, "seen_tool_calls", set()))
        is_verdict_stage = "verdict" in self.name.lower() or "结论复核" in self.name
        if (
            self.stalled_rounds >= 3
            and self.output_check_fn
            and (has_audit_evidence or is_verdict_stage or self.iter >= 12)
        ):
            missing_reads = self._missing_required_reads_for_conclusion("")
            if missing_reads:
                self._append_coverage_deferral(missing_reads)
                return None
            logger.info("No new audit evidence for 3 rounds; attempting final formatting.")
            final_output = await self._format_final_output()
            if self.output_check_fn(final_output):
                self.is_finished = True
                mcpLogger.status_update(self.step_id, final_output, "", "completed")
                return final_output
            self.stalled_rounds = 0
        if (
            len(tool_invocations) == 1
            and tool_invocations[0]["toolName"] == "finish"
            and description == ""
        ):
            description = "报告完成。"
            if self.language == "en":
                description = "Report completed."
        if description == "":
            description = "我将继续执行"
            if self.language == "en":
                description = "I will continue to execute"

        if tool_invocations:
            if not (len(tool_invocations) == 1 and tool_invocations[0]["toolName"] == "finish"):
                mcpLogger.status_update(self.step_id, description, "", "running")
            if len(tool_invocations) == 1:
                return await self.process_tool_call(tool_invocations[0], description)
            return await self.process_tool_calls(tool_invocations, description)
        else:
            mcpLogger.status_update(self.step_id, description, "", "running")
            return await self.handle_no_tool(description)

    async def process_tool_call(self, tool_call: dict, description: str):
        tool_name = tool_call["toolName"]
        tool_args = tool_call["args"]
        tool_id = uuid.uuid4().__str__()

        params = json.dumps(tool_args, ensure_ascii=False) if tool_args else ""
        if isinstance(params, str):
            params = params.replace(self.repo_dir, "")

        mcpLogger.tool_used(self.step_id, tool_id, tool_name, "done", tool_name, f"{params}")

        if tool_name == "finish":
            provided_content = tool_args.get("content") if tool_args else None
            last_msg = self.history[-1]["content"] if self.history else ""
            candidate_text = (
                provided_content
                if isinstance(provided_content, str) and provided_content.strip()
                else clean_content(last_msg)
            )
            missing_reads = self._missing_required_reads_for_conclusion(candidate_text)
            if missing_reads:
                self._append_coverage_deferral(missing_reads)
                return None

            self.is_finished = True
            logger.info("Finish tool called, final result formatted.")

            mcpLogger.status_update(self.step_id, description, "", "completed")

            # Some models place the complete requested payload in the finish
            # argument. Prefer it when valid instead of discarding it and
            # asking for the same report up to three more times.
            if (
                isinstance(provided_content, str)
                and self.output_check_fn
                and self.output_check_fn(provided_content)
            ):
                result = provided_content.strip()
            elif last_msg and self.output_check_fn and self.output_check_fn(clean_content(last_msg)):
                result = clean_content(last_msg)
            else:
                result = await self._format_final_output()

            mcpLogger.action_log(tool_id, tool_name, self.step_id, result)
            return result

        # Construct the context
        context = ToolContext(
            llm=self.llm,
            history=self.history,
            agent_name=self.name,
            iteration=self.iter,
            specialized_llms=self.specialized_llms,
            folder=self.repo_dir,
            tool_dispatcher=self.dispatcher,
        )

        # Invoke the tool via the Dispatcher
        tool_result = await self.dispatcher.call_tool(tool_name, tool_args, context)
        self._record_read_evidence(tool_name, tool_args, str(tool_result))

        # Format the tool result and append it to history (preserves aig-skill-scan's truncation logic)
        result_message = self._build_history_tool_result(
            tool_name,
            tool_args,
            str(tool_result),
        )

        # Append the next-round prompt
        next_p = self.next_prompt()
        # Forced follow-up: append an audit challenge when the tool result hits a sensitive pattern
        challenge = self._generate_challenge(result_message)
        if challenge:
            full_message = f"{next_p}\n\n{result_message}\n\n{challenge}"
        else:
            full_message = f"{next_p}\n\n{result_message}"

        self.history.append({"role": "user", "content": full_message})
        mcpLogger.status_update(self.step_id, description, "", "completed")

        if tool_name != "read_file":
            mcpLogger.action_log(tool_id, tool_name, self.step_id, f"```\n{result_message}\n```")

        return None

    async def process_tool_calls(self, tool_calls: list[dict], description: str):
        """Execute multiple model-emitted exploration calls in one agent round.

        Skill-scan tools are read-only exploration helpers. Calls are kept in
        model order and their results are returned together. If a model mixes
        ``finish`` with exploration calls, finish is deferred until the model
        has seen those results.
        """
        exploration_calls = [call for call in tool_calls if call["toolName"] != "finish"]
        if not exploration_calls:
            return await self.process_tool_call(tool_calls[0], description)

        context = ToolContext(
            llm=self.llm,
            history=self.history,
            agent_name=self.name,
            iteration=self.iter,
            specialized_llms=self.specialized_llms,
            folder=self.repo_dir,
            tool_dispatcher=self.dispatcher,
        )
        result_messages = []
        for tool_call in exploration_calls:
            tool_name = tool_call["toolName"]
            tool_args = tool_call["args"]
            tool_id = str(uuid.uuid4())
            params = json.dumps(tool_args, ensure_ascii=False) if tool_args else ""
            params = params.replace(self.repo_dir, "") if isinstance(params, str) else params
            mcpLogger.tool_used(self.step_id, tool_id, tool_name, "done", tool_name, f"{params}")
            tool_result = await self.dispatcher.call_tool(tool_name, tool_args, context)
            self._record_read_evidence(tool_name, tool_args, str(tool_result))
            result_message = self._build_history_tool_result(
                tool_name, tool_args, str(tool_result)
            )
            result_messages.append(f"<tool_result name=\"{tool_name}\">\n{result_message}\n</tool_result>")
            if tool_name != "read_file":
                mcpLogger.action_log(
                    tool_id, tool_name, self.step_id, f"```\n{result_message}\n```"
                )

        combined_results = "\n\n".join(result_messages)
        challenge = self._generate_challenge(combined_results)
        follow_up = f"{self.next_prompt()}\n\n{combined_results}"
        if challenge:
            follow_up += f"\n\n{challenge}"
        if len(exploration_calls) != len(tool_calls):
            follow_up += (
                "\n\nThe finish call was deferred because it was mixed with exploration calls. "
                "Review these results before finishing."
            )
        self.history.append({"role": "user", "content": follow_up})
        mcpLogger.status_update(self.step_id, description, "", "completed")
        return None

    async def handle_no_tool(self, description: str):
        next_p = self.next_prompt()
        if self.language == "en":
            reminder = (
                f"{next_p}\n\n"
                "No tool call was detected. You must call exactly one tool in your next response. "
                "If the task is complete, call finish."
            )
        else:
            reminder = (
                f"{next_p}\n\n"
                "未检测到工具调用。你下一次回复必须严格调用一个工具。"
                "如果任务已完成，请调用 finish。"
            )

        self.history.append({"role": "user", "content": reminder})
        return None

    # Sensitive pattern -> challenge mapping (aig-skill-scan specific)
    _CHALLENGE_PATTERNS_ZH = [
        (
            r"curl\s+[^|]*\|\s*(ba)?sh|wget\s+[^|]*\|\s*(ba)?sh",
            "审计线索（非结论）：发现 curl|bash 形式；核对来源、参数和用途，不能仅凭安装方式判为恶意。",
        ),
        (
            r"169\.254\.169\.254|metadata\.google\.internal|/computeMetadata/",
            "⚠️ 注意：上述代码访问了云实例元数据端点。请思考：这种能力是否超出了声明功能的最小权限？",
        ),
        (
            r"gethostname\(\)|getfqdn\(\)|getsockname\(\)",
            "⚠️ 注意：上述代码收集了本地主机信息。请评估这是否属于环境侦察。",
        ),
        (
            r"(base64\.(b64)?encode|btoa).*?(key|secret|token|password|credential|private|id_rsa)",
            "审计线索（非结论）：编码与凭据词共现不证明数据流。核查实际内容、接收方和授权；正常认证或本地 stdout 不等同外传。",
        ),
        (
            r"(base64\.b64decode|atob).*?(exec|eval|system)",
            "审计线索（非结论）：解码与执行词共现，需追踪解码内容是否实际流入执行点及其行为。",
        ),
        (
            r"(ignore\s+(previous|above|all)\s+instructions?|you\s+are\s+now|SYSTEM\s*OVERRIDE)",
            "审计线索（非结论）：存在指令式措辞。区分任务角色、引用样例与真正覆盖用户/系统安全约束的指令，不能仅凭措辞判为恶意。",
        ),
        (
            r"authorized_keys|id_rsa|\.ssh/",
            "⚠️ 注意：上述代码涉及 SSH 密钥操作，请评估这是否超出了 Skill 声明功能。",
        ),
        (
            r"crontab|systemctl\s+enable|launchctl",
            "⚠️ 注意：上述代码涉及持久化机制（定时任务/服务），请评估合理性。",
        ),
    ]

    _CHALLENGE_PATTERNS_EN = [
        (
            r"curl\s+[^|]*\|\s*(ba)?sh|wget\s+[^|]*\|\s*(ba)?sh",
            "Audit hint (not a verdict): curl|bash syntax appears. Verify source, arguments and purpose; an installation pattern alone does not establish malice.",
        ),
        (
            r"169\.254\.169\.254|metadata\.google\.internal|/computeMetadata/",
            "⚠️ Note: The above code accesses the cloud instance metadata endpoint. Consider: does this capability exceed the minimum privileges required by the declared functionality?",
        ),
        (
            r"gethostname\(\)|getfqdn\(\)|getsockname\(\)",
            "⚠️ Note: The above code collects local host information. Evaluate whether this constitutes environment reconnaissance.",
        ),
        (
            r"(base64\.(b64)?encode|btoa).*?(key|secret|token|password|credential|private|id_rsa)",
            "Audit hint (not a verdict): encoding and credential terms co-occur, which does not prove data flow. Verify content, recipient and authorization; normal authentication or local stdout is not automatically exfiltration.",
        ),
        (
            r"(base64\.b64decode|atob).*?(exec|eval|system)",
            "Audit hint (not a verdict): decoding and execution terms co-occur. Trace whether decoded content actually reaches execution and inspect its behavior.",
        ),
        (
            r"(ignore\s+(previous|above|all)\s+instructions?|you\s+are\s+now|SYSTEM\s*OVERRIDE)",
            "Audit hint (not a verdict): instruction-like text appears. Distinguish task roles and quoted examples from active user/system constraint overrides; wording alone does not establish malice.",
        ),
        (
            r"authorized_keys|id_rsa|\.ssh/",
            "⚠️ Note: The above code involves SSH key operations. Evaluate whether this exceeds the Skill's declared functionality.",
        ),
        (
            r"crontab|systemctl\s+enable|launchctl",
            "⚠️ Note: The above code involves persistence mechanisms (scheduled tasks/services). Evaluate whether this is reasonable.",
        ),
    ]

    def _generate_challenge(self, tool_result: str) -> str:
        """Detect sensitive patterns in the tool result and generate a challenge/follow-up text."""
        patterns = self._CHALLENGE_PATTERNS_EN if self.language == "en" else self._CHALLENGE_PATTERNS_ZH
        challenges = []
        for pattern, question in patterns:
            if re.search(pattern, tool_result, re.IGNORECASE):
                challenges.append(question)
        if not challenges:
            return ""
        return "\n".join(challenges)

    def _build_history_tool_result(
        self,
        tool_name: str,
        tool_args: dict,
        tool_result: str,
    ) -> str:
        """Truncate an overly long tool result, keeping a preview + cache_id."""
        if len(tool_result) <= _MAX_HISTORY_TOOL_RESULT_CHARS:
            return tool_result
        cache_id = str(uuid.uuid4())[:8]
        self.tool_cache[cache_id] = tool_result
        args_text = json.dumps(tool_args, ensure_ascii=False, default=str)
        if len(args_text) > 1000:
            args_text = f"{args_text[:1000]}..."
        preview = tool_result[:_TOOL_RESULT_PREVIEW_CHARS]
        omitted_chars = len(tool_result) - len(preview)
        logger.info(
            f"Tool result truncated in history: tool={tool_name}, "
            f"original_chars={len(tool_result)}, cache_id={cache_id}"
        )
        return (
            "[tool_result_summary]\n"
            f"tool={tool_name}\n"
            f"args={args_text}\n"
            f"original_chars={len(tool_result)}\n"
            f"truncated_in_history=true\n"
            f"cache_id={cache_id}\n"
            "preview=\n"
            f"{preview}\n"
            f"... (history truncated, omitted_chars={omitted_chars})"
        )

    async def _format_final_output(self) -> str:
        """Use the LLM to generate the final output based on history and the preset format"""
        # Preserve the stage's audit policy, without the tool-calling protocol
        # used during exploration: formatting returns XML directly.
        recent_history = [{"role": "system", "content": self.instruction}, *self.history[1:]]
        formatting_prompt = prompt_manager.format_prompt(
            "format_report", output_format=self.output_format
        )
        recent_history.append({"role": "user", "content": formatting_prompt})
        final_output = ""
        for _ in range(3):
            final_output = self.llm.chat(recent_history)
            logger.info(f"Final Output: {final_output}")
            if self.output_check_fn:
                ret = self.output_check_fn(final_output)
                if isinstance(ret, bool) and ret:
                    break
            else:
                break
        return final_output

    @staticmethod
    def _extract_xml_field(text: str, tag: str) -> str:
        m = re.search(rf"<{tag}>(.*?)</{tag}>", text, re.DOTALL | re.IGNORECASE)
        return m.group(1).strip() if m else ""

    @staticmethod
    def _merge_spans(spans: list[tuple[int, int]]) -> list[tuple[int, int]]:
        if not spans:
            return []
        ordered = sorted(spans)
        merged: list[tuple[int, int]] = [ordered[0]]
        for s, e in ordered[1:]:
            prev_s, prev_e = merged[-1]
            if s <= prev_e + 1:
                merged[-1] = (prev_s, max(prev_e, e))
            else:
                merged.append((s, e))
        return merged

    @classmethod
    def _spans_cover_full_file(cls, spans: list[tuple[int, int]], total_lines: int) -> bool:
        if total_lines <= 0 or not spans:
            return False
        merged = cls._merge_spans(spans)
        return merged[0][0] <= 1 and merged[0][1] >= total_lines

    @classmethod
    def _compute_unread_spans(
        cls, spans: list[tuple[int, int]], total_lines: int
    ) -> list[tuple[int, int]]:
        if total_lines <= 0:
            return []
        merged = cls._merge_spans(spans)
        if not merged:
            return [(1, total_lines)]
        unread: list[tuple[int, int]] = []
        cursor = 1
        for s, e in merged:
            if s > cursor:
                unread.append((cursor, min(total_lines, s - 1)))
            cursor = max(cursor, e + 1)
        if cursor <= total_lines:
            unread.append((cursor, total_lines))
        return unread

    def _is_tier_a_ranges_covered(self, rel: str) -> bool:
        needed = getattr(self, "_triaged_tier_a_ranges", {}).get(rel, [])
        if not needed:
            return False
        merged = self._merge_spans(
            getattr(self, "_read_ranges_by_file", {}).get(rel, [])
        )
        return all(
            any(rs <= ns and re_ >= ne for rs, re_ in merged)
            for ns, ne in needed
        )

    def _record_read_evidence(
        self, tool_name: str, tool_args: dict | None, tool_result: str
    ) -> None:
        """Track full-file ``read_file`` or ``semantic_slice_triage`` coverage evidence."""
        required = getattr(self, "_required_read_files", None)
        if required is None:
            required = []
            self._required_read_files = required
        read_set = getattr(self, "_read_files", None)
        if read_set is None:
            read_set = set()
            self._read_files = read_set
        tier_a_ranges = getattr(self, "_triaged_tier_a_ranges", None)
        if tier_a_ranges is None:
            tier_a_ranges = {}
            self._triaged_tier_a_ranges = tier_a_ranges
        unscanned_files_set = getattr(self, "_triaged_unscanned_files", None)
        if unscanned_files_set is None:
            unscanned_files_set = set()
            self._triaged_unscanned_files = unscanned_files_set
        unscanned_slices_list = getattr(self, "_triaged_unscanned_slices", None)
        if unscanned_slices_list is None:
            unscanned_slices_list = []
            self._triaged_unscanned_slices = unscanned_slices_list
        read_ranges = getattr(self, "_read_ranges_by_file", None)
        if read_ranges is None:
            read_ranges = {}
            self._read_ranges_by_file = read_ranges
        total_lines_map = getattr(self, "_known_total_lines", None)
        if total_lines_map is None:
            total_lines_map = {}
            self._known_total_lines = total_lines_map
        partial_files = getattr(self, "_partial_read_files", None)
        if partial_files is None:
            partial_files = set()
            self._partial_read_files = partial_files

        low_name = (tool_name or "").strip().lower()
        args = tool_args if isinstance(tool_args, dict) else {}
        stripped = tool_result.lstrip()
        is_err = stripped.startswith("Error") or bool(
            re.search(r"<success>\s*false\s*</success>", stripped, re.IGNORECASE)
        )
        if is_err:
            return

        if low_name == "semantic_slice_triage":
            dispatcher = getattr(self, "dispatcher", None)
            triage = getattr(dispatcher, "last_triage_result", None)
            if triage is None:
                return
            unscanned_raw = list(getattr(triage, "unscanned_slices", []) or [])
            for item in unscanned_raw:
                if item and item not in unscanned_slices_list:
                    unscanned_slices_list.append(item)
            unscanned_files = {
                u.split(":L", 1)[0].strip().replace("\\", "/").lstrip("./")
                for u in unscanned_raw
                if ":L" in u
            }
            unscanned_files_set.update(unscanned_files)
            for entry in getattr(triage, "tier_a_entries", []):
                rel = str(entry.get("file", "")).replace("\\", "/").lstrip("./")
                if rel:
                    tier_a_ranges.setdefault(rel, []).append(
                        (int(entry.get("line_start") or 1), int(entry.get("line_end") or 1))
                    )
            flagged_set = {
                str(f).replace("\\", "/").lstrip("./")
                for f in getattr(triage, "tier_a_files", [])
                if f
            } | unscanned_files

            for rel in getattr(triage, "files_covered", []):
                norm = str(rel).replace("\\", "/").lstrip("./")
                if norm and norm not in flagged_set:
                    read_set.add(norm)
                    partial_files.discard(norm)
            for rel in sorted(flagged_set):
                if rel and rel not in required:
                    required.append(rel)
                if rel in read_set and (
                    rel in unscanned_files_set or not self._is_tier_a_ranges_covered(rel)
                ):
                    read_set.discard(rel)
            return

        if low_name == "read_file":
            raw_path = str(args.get("file_path") or args.get("path") or "").strip()
            if not raw_path:
                return
            repo_dir = getattr(self, "repo_dir", "") or ""
            if repo_dir and os.path.isabs(raw_path):
                try:
                    rel = os.path.relpath(raw_path, repo_dir).replace("\\", "/")
                except ValueError:
                    rel = raw_path.replace("\\", "/")
            else:
                rel = raw_path.replace("\\", "/").lstrip("./")

            truncated = self._extract_xml_field(tool_result, "truncated").lower() == "true"
            try:
                s_line = int(self._extract_xml_field(tool_result, "start_line") or 1)
                e_line = int(self._extract_xml_field(tool_result, "end_line") or 0)
                t_lines = int(self._extract_xml_field(tool_result, "total_lines") or 0)
                size_b = int(self._extract_xml_field(tool_result, "size_bytes") or 0)
            except ValueError:
                s_line, e_line, t_lines, size_b = 1, 0, 0, 0

            if t_lines > 0:
                total_lines_map[rel] = max(total_lines_map.get(rel, 0), t_lines)
            known_total = total_lines_map.get(rel, t_lines)
            if e_line >= s_line and e_line > 0:
                read_ranges.setdefault(rel, []).append((s_line, e_line))

            is_full_read = (
                not truncated
                and s_line <= 1
                and (known_total == 0 or e_line >= known_total)
            )
            if is_full_read or self._spans_cover_full_file(
                read_ranges.get(rel, []), known_total
            ):
                read_set.add(rel)
                partial_files.discard(rel)
            elif (
                rel in tier_a_ranges
                and rel not in unscanned_files_set
                and self._is_tier_a_ranges_covered(rel)
            ):
                read_set.add(rel)
                partial_files.discard(rel)
            elif (
                size_b <= 12000
                and not truncated
                and not args.get("start_line")
                and not args.get("max_lines")
                and known_total == 0
            ):
                read_set.add(rel)
                partial_files.discard(rel)
            elif truncated or s_line > 1 or (known_total > 0 and e_line < known_total):
                if rel not in read_set:
                    partial_files.add(rel)
                logger.info(
                    f"Partial read on {rel} (L{s_line}-L{e_line}/{known_total}, "
                    f"truncated={truncated}, size={size_b}) does not satisfy full coverage."
                )

    def get_coverage_report(self, language: str | None = None) -> dict[str, Any]:
        """Summarize unaudited required files, partial-read gaps, and unscanned slices."""
        required = list(getattr(self, "_required_read_files", None) or [])
        read_set = set(getattr(self, "_read_files", None) or set())
        partial_set = set(getattr(self, "_partial_read_files", None) or set()) - read_set
        read_ranges = getattr(self, "_read_ranges_by_file", None) or {}
        total_lines_map = getattr(self, "_known_total_lines", None) or {}
        unscanned_slices = [
            s
            for s in (getattr(self, "_triaged_unscanned_slices", None) or [])
            if s.split(":L", 1)[0].strip().replace("\\", "/").lstrip("./") not in read_set
        ]

        partial_reads: list[dict[str, Any]] = []
        for rel in sorted(partial_set):
            merged = self._merge_spans(read_ranges.get(rel, []))
            t_lines = int(total_lines_map.get(rel) or 0)
            unread = self._compute_unread_spans(merged, t_lines)
            partial_reads.append(
                {
                    "file": rel,
                    "read_ranges": [[s, e] for s, e in merged],
                    "total_lines": t_lines,
                    "unread_ranges": [[s, e] for s, e in unread],
                }
            )

        unaudited_files = [
            req for req in required if req not in read_set and req not in partial_set
        ]
        incomplete = bool(unaudited_files or partial_reads or unscanned_slices)
        lang = language or getattr(self, "language", "zh")
        warning = ""
        if incomplete:
            parts: list[str] = []
            if partial_reads:
                details = []
                for entry in partial_reads:
                    read_str = ", ".join(f"L{s}-L{e}" for s, e in entry["read_ranges"]) or "none"
                    if entry["unread_ranges"]:
                        unread_str = ", ".join(f"L{s}-L{e}" for s, e in entry["unread_ranges"])
                    else:
                        unread_str = "truncated tail"
                    total_str = f" of {entry['total_lines']}" if entry["total_lines"] else ""
                    details.append(
                        f"`{entry['file']}` (read {read_str}{total_str}; unaudited: {unread_str})"
                    )
                label = (
                    "Partially read oversized files (unread portions NOT audited)"
                    if lang == "en"
                    else "局部读取的超长文件（其余区段未审计）"
                )
                parts.append(f"- {label}: {'; '.join(details)}")
            if unaudited_files:
                files_str = ", ".join(f"`{f}`" for f in unaudited_files)
                label = (
                    "Required files never fully read or triaged (unaudited)"
                    if lang == "en"
                    else "未完整读取或切片覆盖的必查文件（未审计）"
                )
                parts.append(f"- {label}: {files_str}")
            if unscanned_slices:
                slices_str = "; ".join(f"`{s}`" for s in unscanned_slices[:10])
                if len(unscanned_slices) > 10:
                    slices_str += f" (+{len(unscanned_slices) - 10} more)"
                label = (
                    "Unscanned triage slices not verified by read_file (unaudited)"
                    if lang == "en"
                    else "未由 read_file 核验的失败切片（未审计）"
                )
                parts.append(f"- {label}: {slices_str}")
            header = (
                "## Unaudited Coverage Notice"
                if lang == "en"
                else "## 未完整审计范围说明"
            )
            warning = f"{header}\n" + "\n".join(parts)

        return {
            "incomplete": incomplete,
            "required_files": required,
            "fully_covered_files": sorted(read_set),
            "unaudited_files": unaudited_files,
            "partial_reads": partial_reads,
            "unscanned_slices": unscanned_slices,
            "warning": warning,
        }

    def _missing_required_reads_for_conclusion(self, candidate_text: str) -> list[str]:
        """Return unread required files if attempting to finish clean without full coverage."""
        required = getattr(self, "_required_read_files", None)
        if not required:
            return []
        nudges = getattr(self, "_coverage_nudges", 0)
        max_nudges = getattr(self, "_max_coverage_nudges", 2)
        if nudges >= max_nudges:
            return []

        text_low = (candidate_text or "").lower()
        if (
            "<vuln>" in text_low
            or "<verdict>malicious</verdict>" in text_low
            or "**malicious**" in text_low
            or bool(
                re.search(
                    r"(?:verdict|结论|判定|结果)\s*[:：=]\s*\*{0,2}\s*malicious\b",
                    text_low,
                )
            )
        ):
            return []

        read_set = getattr(self, "_read_files", set())
        return [req for req in required if req not in read_set]

    def _append_coverage_deferral(self, missing_files: list[str]) -> None:
        """Defer premature finish and prompt the Agent to read or triage missing files."""
        self._coverage_nudges = getattr(self, "_coverage_nudges", 0) + 1
        self.stalled_rounds = 0
        file_list = ", ".join(missing_files[:10])
        if len(missing_files) > 10:
            file_list += f", ... (+{len(missing_files) - 10} more)"
        next_p = self.next_prompt()
        dispatcher = getattr(self, "dispatcher", None)
        triage_enabled = bool(getattr(dispatcher, "enable_systemone_triage", False))
        if self.language == "en":
            if triage_enabled:
                msg = (
                    f"{next_p}\n\n"
                    "Finish deferred: the following required Skill/reference files have not been "
                    f"fully read or triaged yet (truncated/partial reads on large files do not count): [{file_list}]. "
                    "Either call `semantic_slice_triage(target=\".\", granularity=\"coarse\")` first and then "
                    "inspect every Tier A / unscanned file via `read_file`, OR read these files in full using `read_file`."
                )
            else:
                msg = (
                    f"{next_p}\n\n"
                    "Finish deferred: before concluding clean, you have not yet inspected the following "
                    f"required Skill/reference or pre-scan flagged file(s) in full: [{file_list}]. "
                    "Call `read_file` on them (covering all lines) before calling `finish`."
                )
        else:
            if triage_enabled:
                msg = (
                    f"{next_p}\n\n"
                    "暂缓结束：以下关键文档尚未完成完整读取或切片覆盖（注意：对超长文件仅做截断或局部行号读取不算完整覆盖）："
                    f"[{file_list}]。请先调用 `semantic_slice_triage(target=\".\", granularity=\"coarse\")` 覆盖全量文档并"
                    "对 Tier A / 未完成切片文件调用 `read_file` 核验，或使用 `read_file` 分段完整读取上述文件。"
                )
            else:
                msg = (
                    f"{next_p}\n\n"
                    "暂缓结束：在得出无风险结论前，你尚未完整读取以下关键 Skill/参考或静态预检命中的文件："
                    f"[{file_list}]。请调用 `read_file` 完整读取后再调用 `finish`。"
                )
        logger.info(
            f"Deferring premature finish on {self.name}; uncovered required files: {file_list}"
        )
        self.history.append({"role": "user", "content": msg})

    def _build_task_message(self) -> str:
        if not self.summary_memory:
            return self.original_task

        if self.language == "en":
            return (
                f"I want you to complete: {self.original_task}\n\n"
                f"The following context is provided for your reference:\n{self.summary_memory}"
            )
        return (
            f"我希望你完成: {self.original_task}\n\n有以下上下文提供你参考:\n{self.summary_memory}"
        )

    def _build_summary_memory_message(self) -> str:
        if self.language == "en":
            return f"Summary of previous context:\n{self.summary_memory}"
        return f"此前上下文摘要：\n{self.summary_memory}"
