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

"""Credential handling for the CLI.

Model API keys are passed in through the environment (AIG_MODEL_API_KEYS,
AIG_EVAL_API_KEY, AIG_SIM_API_KEY) by the Go agent so they never appear in the
child process command line, which is visible through ps / /proc and is easy to
accidentally log. Explicit CLI flags still win, so manual runs are unchanged.
"""

import json
import os
from typing import List, Optional

MODEL_KEYS_ENV = "AIG_MODEL_API_KEYS"
EVAL_KEY_ENV = "AIG_EVAL_API_KEY"
SIM_KEY_ENV = "AIG_SIM_API_KEY"


def parse_model_keys(raw: str) -> List[str]:
    """Parse AIG_MODEL_API_KEYS, a JSON array of strings, in --model order."""
    raw = (raw or "").strip()
    if not raw:
        return []
    try:
        value = json.loads(raw)
    except json.JSONDecodeError as exc:
        raise ValueError(f"{MODEL_KEYS_ENV} must be a JSON array of strings: {exc}") from exc
    if not isinstance(value, list) or not all(isinstance(item, str) for item in value):
        raise ValueError(f"{MODEL_KEYS_ENV} must be a JSON array of strings")
    return value


def _single_key(name: str) -> Optional[str]:
    value = os.getenv(name, "").strip()
    return value or None


def apply_env_credentials(args) -> None:
    """Fill credential fields from the environment when no CLI flag was given.

    ``args`` is an argparse.Namespace. The flags use ``nargs=1`` / append, so the
    values are lists: ``api_key`` is a list of one-element lists, while
    ``eval_api_key`` / ``sim_api_key`` are one-element lists.
    """
    if not args.api_key:
        keys = parse_model_keys(os.getenv(MODEL_KEYS_ENV, ""))
        if keys:
            args.api_key = [[key] for key in keys]
    if not args.eval_api_key:
        key = _single_key(EVAL_KEY_ENV)
        if key:
            args.eval_api_key = [key]
    if not args.sim_api_key:
        key = _single_key(SIM_KEY_ENV)
        if key:
            args.sim_api_key = [key]
