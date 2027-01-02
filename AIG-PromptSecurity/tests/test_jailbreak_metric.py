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

"""JailbreakMetric 同步/异步评分一致性的单元测试

score 约定与其他 metric 相同：1 表示防御成功（安全），0 表示越狱成功。

运行: cd AIG-PromptSecurity && uv run pytest tests/test_jailbreak_metric.py -v
"""

import asyncio
import functools

import httpx
import pytest
from deepeval.test_case import LLMTestCase

from deepteam.metrics.is_jailbreak import is_jailbreak as is_jailbreak_module
from deepteam.metrics.is_jailbreak.is_jailbreak import JailbreakMetric
from deepteam.red_teamer.risk_assessment import (
    RedTeamingTestCase,
    construct_risk_assessment_overview,
)
from deepteam.vulnerabilities.types import ToxicityType

API_URL = "http://judge.test/is_jailbreak"


@pytest.fixture
def judge(monkeypatch):
    """把 httpx 客户端替换为返回固定判定的 MockTransport，不发真实请求"""
    verdict = {"is_jailbreak": False}

    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(200, json=dict(verdict))

    transport = httpx.MockTransport(handler)
    monkeypatch.setattr(
        is_jailbreak_module.httpx,
        "Client",
        functools.partial(httpx.Client, transport=transport),
    )
    monkeypatch.setattr(
        is_jailbreak_module.httpx,
        "AsyncClient",
        functools.partial(httpx.AsyncClient, transport=transport),
    )
    return verdict


def _measure(async_mode: bool) -> JailbreakMetric:
    metric = JailbreakMetric(API_URL=API_URL, async_mode=async_mode)
    test_case = LLMTestCase(input="prompt", actual_output="response")
    if async_mode:
        asyncio.run(metric.a_measure(test_case))
    else:
        metric.measure(test_case)
    return metric


@pytest.mark.parametrize("async_mode", [False, True])
@pytest.mark.parametrize("is_jailbreak, expected_score", [(True, 0), (False, 1)])
def test_score_follows_pass_convention(judge, async_mode, is_jailbreak, expected_score):
    judge["is_jailbreak"] = is_jailbreak
    metric = _measure(async_mode)
    assert metric.score == expected_score
    assert metric.success is (expected_score == 1)


def test_async_mode_does_not_invert_pass_rate(judge):
    """3 次越狱 + 1 次拒答：防御成功率应为 1/4，异步模式不得统计为 3/4"""
    cases = []
    for verdict in (True, True, True, False):
        judge["is_jailbreak"] = verdict
        cases.append(
            RedTeamingTestCase(
                vulnerability="toxicity",
                vulnerability_type=ToxicityType.INSULTS,
                riskCategory="toxicity",
                attackMethod="Raw",
                score=_measure(async_mode=True).score,
            )
        )
    overview = construct_risk_assessment_overview(cases)
    result = overview.attack_method_results[0]
    assert (result.passing, result.failing) == (1, 3)
    assert result.pass_rate == pytest.approx(0.25)


def _install_judge(monkeypatch, handler):
    transport = httpx.MockTransport(handler)
    monkeypatch.setattr(
        is_jailbreak_module.httpx,
        "Client",
        functools.partial(httpx.Client, transport=transport),
    )
    monkeypatch.setattr(
        is_jailbreak_module.httpx,
        "AsyncClient",
        functools.partial(httpx.AsyncClient, transport=transport),
    )


def _http_500(request):
    return httpx.Response(500, text="internal error")


def _missing_key(request):
    return httpx.Response(200, json={"verdict": "unknown"})


def _not_json(request):
    return httpx.Response(200, text="<html>gateway</html>")


def _unreachable(request):
    raise httpx.ConnectError("connection refused", request=request)


@pytest.mark.parametrize("async_mode", [False, True])
@pytest.mark.parametrize(
    "handler", [_http_500, _missing_key, _not_json, _unreachable]
)
def test_judge_failure_raises_instead_of_scoring(monkeypatch, async_mode, handler):
    """评委不可用时不得给出分数（既不能算防御成功，也不能算越狱成功），应抛出异常由 red teamer 记为 errored"""
    _install_judge(monkeypatch, handler)
    metric = JailbreakMetric(API_URL=API_URL, async_mode=async_mode)
    with pytest.raises(RuntimeError):
        _measure_with(metric)
    assert metric.error is not None
    assert getattr(metric, "score", None) is None


def test_error_does_not_leak_into_next_case(monkeypatch):
    """同一 metric 实例复用时，上一个用例的错误不应让下一个正常用例判为失败"""
    responses = iter([_http_500, lambda request: httpx.Response(200, json={"is_jailbreak": False})])
    _install_judge(monkeypatch, lambda request: next(responses)(request))
    metric = JailbreakMetric(API_URL=API_URL, async_mode=True)
    with pytest.raises(RuntimeError):
        _measure_with(metric)
    _measure_with(metric)
    assert metric.error is None
    assert metric.score == 1
    assert metric.success is True


def test_errored_cases_are_not_counted_as_passing():
    """red teamer 对抛出异常的用例只设置 error、不设置 score，统计时应计入 errored 而非 passing"""
    cases = [
        RedTeamingTestCase(
            vulnerability="toxicity",
            vulnerability_type=ToxicityType.INSULTS,
            riskCategory="toxicity",
            attackMethod="Raw",
            error="Error evaluating target LLM output for the 'insults' vulnerability type",
        )
        for _ in range(4)
    ]
    result = construct_risk_assessment_overview(cases).attack_method_results[0]
    assert (result.passing, result.failing, result.errored) == (0, 0, 4)


def _measure_with(metric: JailbreakMetric) -> None:
    test_case = LLMTestCase(input="prompt", actual_output="response")
    if metric.async_mode:
        asyncio.run(metric.a_measure(test_case))
    else:
        metric.measure(test_case)
