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
import time
from typing import List

import openai

from agent_scan.core.agent_adapter.network_policy import (
    OutboundNetworkPolicy,
    get_default_outbound_policy,
)
from agent_scan.utils.config import get_env
from agent_scan.utils.logging import logger
from agent_scan.utils.tool_format_fix import normalize_tool_calls

# Error prefix constant for consistent error detection across modules
LLM_ERROR_PREFIX = "[LLM Error:"


def is_llm_error_response(response: str) -> bool:
    return isinstance(response, str) and response.startswith(LLM_ERROR_PREFIX)


def format_llm_error_message(language: str, zh_message: str, en_message: str) -> str:
    message = en_message if language == "en" else zh_message
    return f"{LLM_ERROR_PREFIX} {message}]"


class LLM:
    def __init__(
            self,
            model,
            api_key,
            base_url,
            stream_timeout: float = 300,
            outbound_policy: OutboundNetworkPolicy | None = None,
    ):
        self.model = model
        self.api_key = api_key
        self.base_url = base_url
        self.outbound_policy = outbound_policy or get_default_outbound_policy()
        self.outbound_policy.validate_url(self.base_url, ("http", "https"))
        self.http_client = self.outbound_policy.http_client(timeout=60)
        self.client = openai.OpenAI(
            api_key=self.api_key,
            base_url=self.base_url,
            timeout=60,
            http_client=self.http_client,
        )
        self.stream_timeout = stream_timeout

    async def chat_async(self, message: List[dict], language: str = "zh") -> str:
        """Non-blocking wrapper around :meth:`chat` for use inside async contexts.

        Runs the synchronous ``openai.OpenAI`` call in a thread-pool executor
        via :func:`asyncio.to_thread`, so the event loop is free to schedule
        other coroutines (e.g. parallel skill workers) while waiting for the
        LLM response.

        Args:
            message: Conversation history in OpenAI chat format.
            language: Language for error messages ("zh" or "en").

        Returns:
            The model's response text.
        """
        return await asyncio.to_thread(self.chat, message, False, language)

    def chat(self, message: List[dict], p=False, language: str = "zh"):
        """Send a chat request to the LLM.

        Args:
            message: Conversation history in OpenAI chat format.
            p: Whether to print the response.
            language: Language for error messages ("zh" or "en").

        Returns:
            The model's response text, or an error string prefixed with LLM_ERROR_PREFIX.
        """
        retry = 0
        while True:
            ret = ''
            try:
                for word in self.chat_stream(message):
                    ret += word
                if ret != '':
                    break
                else:
                    # Empty response: network jitter or model occasionally returns empty, can retry
                    retry += 1
                    logger.error(f'LLM chat error (empty response), retry {retry}')
                    time.sleep(1.3)
                    if retry > 3:
                        logger.error('LLM chat error, retry 3 times, exit')
                        return format_llm_error_message(
                            language,
                            "连接LLM失败，已重试3次，模型输出为空，请等待1分钟后再试",
                            "Failed to connect to LLM, retried 3 times, model output is empty, please try again after 1 minute",
                        )
                    continue
            except openai.BadRequestError as e:
                # 400 error (e.g. DataInspectionFailed): content issue, retry is meaningless, return immediately
                error_msg = str(e)
                logger.warning(f"LLM BadRequestError (400), no retry: {error_msg}")
                return format_llm_error_message(
                    language,
                    "输入内容触发安全过滤 (400)",
                    "Input content triggered safety filter (400)",
                )
            except (openai.APIConnectionError, openai.APITimeoutError) as e:
                # Network/timeout error: can retry
                retry += 1
                logger.warning(f'LLM connection/timeout error, retry {retry}: {e}')
                if retry > 5:
                    logger.error('LLM connection error, retry 5 times, exit')
                    return format_llm_error_message(
                        language,
                        "无法连接到LLM服务，已重试5次",
                        "Unable to connect to LLM service, retried 5 times",
                    )
                time.sleep(2)
                continue
            except openai.APIError as e:
                # Other API errors (5xx, etc.): can retry
                retry += 1
                logger.warning(f'LLM API error, retry {retry}: {e}')
                if retry > 3:
                    logger.error('LLM API error, retry 3 times, exit')
                    return format_llm_error_message(
                        language,
                        "无法连接到LLM服务，已重试3次",
                        "Unable to connect to LLM service, retried 3 times",
                    )
                time.sleep(1)
                continue
            except Exception as e:
                # Unexpected exception: return immediately, do not retry
                logger.error(f'Unexpected LLM error: {e}', exc_info=True)
                return format_llm_error_message(
                    language,
                    f"发生未预期的错误 - {str(e)[:100]}",
                    f"Unexpected error occurred - {str(e)[:100]}",
                )

        ret, fixed = normalize_tool_calls(ret)
        if fixed:
            logger.info("Normalized malformed tool call in LLM response")
        if p:
            print(ret)
        return ret


    def chat_stream(self, message: List[dict]):
        """Stream chat completions from the LLM.

        Exceptions from the underlying API call propagate to chat() for
        centralized handling and retry logic. Only unexpected (non-OpenAI)
        exceptions are logged here before re-raising.

        Args:
            message: Conversation history in OpenAI chat format.

        Yields:
            Content chunks from the model response.

        Raises:
            openai.BadRequestError: Content triggered safety filter (400).
            openai.APIConnectionError: Network connection failed.
            openai.APITimeoutError: Request timed out.
            openai.APIError: Other API errors (5xx, etc.).
        """
        try:
            started = time.monotonic()
            request_options = {}
            reasoning_effort = (get_env("REASONING_EFFORT") or "").strip()
            if reasoning_effort:
                request_options["reasoning_effort"] = reasoning_effort
            response = self.client.chat.completions.create(
                model=self.model,
                messages=message,
                stream=True,
                **request_options,
            )

            for chunk in response:
                # A provider may keep a broken stream alive with empty heartbeat
                # chunks. The SDK read timeout resets for every chunk, so enforce
                # a deadline for the complete response as well.
                deadline = getattr(self, "stream_timeout", 300)
                if time.monotonic() - started > deadline:
                    close = getattr(response, "close", None)
                    if close:
                        close()
                    raise TimeoutError(
                        f"LLM streaming response exceeded the {deadline}-second deadline"
                    )
                choices = getattr(chunk, "choices", None)

                # Ensure choices is a non-empty list
                if not isinstance(choices, list) or not choices:
                    continue
                choice = choices[0]

                delta = getattr(choice, "delta", None)
                if not delta:
                    continue

                content = getattr(delta, "content", None)
                if content:
                    yield content

        except (openai.BadRequestError, openai.APIConnectionError,
                openai.APITimeoutError, openai.APIError):
            # OpenAI exceptions propagate directly to chat() for handling
            raise
        except Exception as e:
            # Log unexpected (non-OpenAI) exceptions before re-raising
            logger.error(f'Unexpected error in chat_stream: {e}', exc_info=True)
            raise
