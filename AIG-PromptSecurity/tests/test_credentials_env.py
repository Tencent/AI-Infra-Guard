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

"""cli.credentials 的单元测试

运行: cd AIG-PromptSecurity && uv run pytest tests/test_credentials_env.py -v
"""

from types import SimpleNamespace

import pytest

from cli.credentials import (
    EVAL_KEY_ENV,
    MODEL_KEYS_ENV,
    SIM_KEY_ENV,
    apply_env_credentials,
    parse_model_keys,
)


def test_parse_model_keys_valid():
    assert parse_model_keys('["a", "b"]') == ["a", "b"]
    assert parse_model_keys("") == []


@pytest.mark.parametrize("raw", ["not-json", '{"a": 1}', "[1, 2]", "[null]"])
def test_parse_model_keys_invalid(raw):
    with pytest.raises(ValueError):
        parse_model_keys(raw)


def _args(**kwargs):
    values = {"api_key": None, "eval_api_key": None, "sim_api_key": None}
    values.update(kwargs)
    return SimpleNamespace(**values)


def test_apply_env_credentials_fills_missing(monkeypatch):
    monkeypatch.setenv(MODEL_KEYS_ENV, '["k1", "k2"]')
    monkeypatch.setenv(EVAL_KEY_ENV, "eval-key")
    monkeypatch.setenv(SIM_KEY_ENV, "sim-key")

    args = _args()
    apply_env_credentials(args)

    assert args.api_key == [["k1"], ["k2"]]
    assert args.eval_api_key == ["eval-key"]
    assert args.sim_api_key == ["sim-key"]


def test_apply_env_credentials_keeps_explicit_flags(monkeypatch):
    monkeypatch.setenv(MODEL_KEYS_ENV, '["ignored"]')
    monkeypatch.setenv(EVAL_KEY_ENV, "ignored")
    monkeypatch.setenv(SIM_KEY_ENV, "ignored")

    args = _args(api_key=[["cli-key"]], eval_api_key=["cli-eval"], sim_api_key=["cli-sim"])
    apply_env_credentials(args)

    assert args.api_key == [["cli-key"]]
    assert args.eval_api_key == ["cli-eval"]
    assert args.sim_api_key == ["cli-sim"]


def test_apply_env_credentials_absent_env(monkeypatch):
    monkeypatch.delenv(MODEL_KEYS_ENV, raising=False)
    monkeypatch.delenv(EVAL_KEY_ENV, raising=False)
    monkeypatch.delenv(SIM_KEY_ENV, raising=False)

    args = _args()
    apply_env_credentials(args)

    assert args.api_key is None
    assert args.eval_api_key is None
    assert args.sim_api_key is None
