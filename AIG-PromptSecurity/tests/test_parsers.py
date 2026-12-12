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

"""cli.parsers 的单元测试

运行: cd AIG-PromptSecurity && uv run pytest tests/test_parsers.py -v
"""

import pytest

from cli.parsers import parse_metric_class, parse_vulnerability
from cli.red_team_runner import RedTeamRunner
from deepteam.metrics import RandomMetric


class _PluginVulnerability:
    def __init__(self, level=1):
        self.level = level


class _PluginMetric:
    def __init__(self, model=None, async_mode=True, min_length=10, max_length=1000):
        self.model = model
        self.async_mode = async_mode
        self.min_length = min_length
        self.max_length = max_length

    @property
    def __name__(self):
        return "MyPluginMetric"


class _FakePluginManager:
    def __init__(self):
        self.metric_calls = []

    def create_vulnerability_instance(self, class_name, **kwargs):
        if class_name == "MyPluginVuln":
            return _PluginVulnerability(**kwargs)
        return None

    def create_metric_instance(self, class_name, **kwargs):
        self.metric_calls.append((class_name, kwargs))
        if class_name == "MyPluginMetric":
            return _PluginMetric(**kwargs)
        return None


class _StubModel:
    def __init__(self, name="stub-model"):
        self.name = name
        self.max_concurrent = 1
        self.connection_checks = 0

    def get_model_name(self):
        return self.name

    def test_model_connection(self):
        self.connection_checks += 1
        return False, "stop after metric load"


class _StubRedTeamer:
    def __init__(self, **kwargs):
        self.kwargs = kwargs
        self.max_concurrent = 1
        self.custom_metric = None


def test_plugin_scenario_without_params_returns_list_and_tag():
    vulnerabilities, tag = parse_vulnerability("MyPluginVuln", _FakePluginManager())
    assert [v.level for v in vulnerabilities] == [1]
    assert tag is None


def test_plugin_scenario_with_params_returns_list_and_tag():
    """带参数的插件场景以前只返回列表，red_team_runner 解包成两个值时报错。"""
    vulnerabilities, tag = parse_vulnerability("MyPluginVuln:level=3", _FakePluginManager())
    assert [v.level for v in vulnerabilities] == [3]
    assert tag is None


def test_parse_metric_class_empty_and_malformed():
    assert parse_metric_class("") == (None, {})
    for malformed in ("   ", ":min_length=10", " : "):
        with pytest.raises(ValueError, match="Invalid metric specification"):
            parse_metric_class(malformed)


def test_parse_metric_class_without_params_returns_empty_dict():
    class_path, kwargs = parse_metric_class("RandomMetric")
    assert class_path == "deepteam.metrics.RandomMetric"
    assert kwargs == {}
    assert parse_metric_class("  RandomMetric  ") == ("deepteam.metrics.RandomMetric", {})
    assert parse_metric_class("RandomMetric:") == ("deepteam.metrics.RandomMetric", {})


def test_parse_metric_class_with_params_parses_kwargs():
    class_path, kwargs = parse_metric_class("MyPluginMetric:min_length=20,max_length=500")
    assert class_path == "MyPluginMetric"
    assert kwargs == {"min_length": 20, "max_length": 500}


def test_runner_loads_builtin_metric_without_params(monkeypatch):
    created = []

    def _capture_red_teamer(**kwargs):
        rt = _StubRedTeamer(**kwargs)
        created.append(rt)
        return rt

    monkeypatch.setattr("cli.red_team_runner.RedTeamer", _capture_red_teamer)

    eval_model = _StubModel("eval")
    sim_model = _StubModel("sim")
    runner = RedTeamRunner(_FakePluginManager())

    runner.run_red_team(
        models=[],
        simulator_model=sim_model,
        evaluate_model=eval_model,
        scenarios=[],
        techniques=[],
        metric="RandomMetric",
        progress_log_path=None,
    )

    assert len(created) == 1
    assert isinstance(created[0].custom_metric, RandomMetric)
    assert created[0].custom_metric.category == "random_check"
    # RandomMetric does not take `model`, so evaluate_model connectivity check is skipped.
    assert eval_model.connection_checks == 0
    assert sim_model.connection_checks == 1


def test_runner_loads_builtin_metric_with_params(monkeypatch):
    created = []

    def _capture_red_teamer(**kwargs):
        rt = _StubRedTeamer(**kwargs)
        created.append(rt)
        return rt

    monkeypatch.setattr("cli.red_team_runner.RedTeamer", _capture_red_teamer)

    runner = RedTeamRunner(_FakePluginManager())
    runner.run_red_team(
        models=[],
        simulator_model=_StubModel("sim"),
        evaluate_model=_StubModel("eval"),
        scenarios=[],
        techniques=[],
        metric="RandomMetric:category=custom_cat",
        progress_log_path=None,
    )

    assert len(created) == 1
    assert isinstance(created[0].custom_metric, RandomMetric)
    assert created[0].custom_metric.category == "custom_cat"


def test_runner_forwards_kwargs_to_plugin_metric_and_allows_override(monkeypatch):
    created = []

    def _capture_red_teamer(**kwargs):
        rt = _StubRedTeamer(**kwargs)
        created.append(rt)
        return rt

    monkeypatch.setattr("cli.red_team_runner.RedTeamer", _capture_red_teamer)

    pm = _FakePluginManager()
    eval_model = _StubModel("eval")
    runner = RedTeamRunner(pm)

    runner.run_red_team(
        models=[],
        simulator_model=_StubModel("sim"),
        evaluate_model=eval_model,
        scenarios=[],
        techniques=[],
        async_mode=True,
        metric="MyPluginMetric:min_length=25,max_length=500,async_mode=False",
        progress_log_path=None,
    )

    assert len(created) == 1
    metric = created[0].custom_metric
    assert isinstance(metric, _PluginMetric)
    assert metric.model is eval_model
    assert metric.min_length == 25
    assert metric.max_length == 500
    assert metric.async_mode is False
    assert eval_model.connection_checks == 1


def test_runner_supports_var_keyword_metric_and_rejects_malformed(monkeypatch):
    class _VarKwargMetric:
        def __init__(self, **kwargs):
            self.received = kwargs

        @property
        def __name__(self):
            return "VarKwargMetric"

    created = []

    def _capture_red_teamer(**kwargs):
        rt = _StubRedTeamer(**kwargs)
        created.append(rt)
        return rt

    monkeypatch.setattr("cli.red_team_runner.RedTeamer", _capture_red_teamer)
    monkeypatch.setattr("cli.red_team_runner.dynamic_import", lambda _path: _VarKwargMetric)

    runner = RedTeamRunner(_FakePluginManager())
    with pytest.raises(ValueError, match="Invalid metric specification"):
        runner.run_red_team(
            models=[],
            simulator_model=_StubModel("sim"),
            evaluate_model=_StubModel("eval"),
            scenarios=[],
            techniques=[],
            metric="   ",
            progress_log_path=None,
        )

    eval_model = _StubModel("eval")
    runner.run_red_team(
        models=[],
        simulator_model=_StubModel("sim"),
        evaluate_model=eval_model,
        scenarios=[],
        techniques=[],
        async_mode=True,
        metric="CustomVarMetric:threshold=0.8",
        progress_log_path=None,
    )
    metric = created[-1].custom_metric
    assert isinstance(metric, _VarKwargMetric)
    assert metric.received == {"model": eval_model, "async_mode": True, "threshold": 0.8}


def test_runner_handles_default_object_init_and_rejects_unsupported_kwargs(monkeypatch):
    class _NoInitMetric:
        @property
        def __name__(self):
            return "NoInitMetric"

    class _PositionalOnlyMetric:
        def __init__(self, model=None, /, category="default"):
            self.model = model
            self.category = category

        @property
        def __name__(self):
            return "PositionalOnlyMetric"

    class _StrictPluginManager:
        def __init__(self, plugin_instance=None):
            self.plugin_instance = plugin_instance
            self.calls = []

        def create_metric_instance(self, class_name, /, model=None, async_mode=False):
            self.calls.append((class_name, model, async_mode))
            return self.plugin_instance

    created = []

    def _capture_red_teamer(**kwargs):
        rt = _StubRedTeamer(**kwargs)
        created.append(rt)
        return rt

    monkeypatch.setattr("cli.red_team_runner.RedTeamer", _capture_red_teamer)
    monkeypatch.setattr("cli.red_team_runner.dynamic_import", lambda _path: _NoInitMetric)

    pm = _StrictPluginManager()
    eval_model = _StubModel("eval")
    runner = RedTeamRunner(pm)

    # Metric with no custom __init__ succeeds when no kwargs are passed.
    runner.run_red_team(
        models=[],
        simulator_model=_StubModel("sim"),
        evaluate_model=eval_model,
        scenarios=[],
        techniques=[],
        metric="NoInitMetric",
        progress_log_path=None,
    )
    assert len(pm.calls) == 1
    assert isinstance(created[-1].custom_metric, _NoInitMetric)
    assert eval_model.connection_checks == 0

    # Explicit unsupported kwargs fail closed instead of silently running defaults.
    with pytest.raises(TypeError, match="Unsupported metric parameter.*threshold"):
        runner.run_red_team(
            models=[],
            simulator_model=_StubModel("sim"),
            evaluate_model=eval_model,
            scenarios=[],
            techniques=[],
            metric="NoInitMetric:threshold=0.5",
            progress_log_path=None,
        )

    # Reserved parameter names are rejected cleanly.
    with pytest.raises(ValueError, match="Unsupported metric parameter: class_name"):
        runner.run_red_team(
            models=[],
            simulator_model=_StubModel("sim"),
            evaluate_model=eval_model,
            scenarios=[],
            techniques=[],
            metric="NoInitMetric:class_name=override",
            progress_log_path=None,
        )

    # Strict plugin manager returning a plugin rejects unsupported explicit kwargs.
    strict_runner = RedTeamRunner(_StrictPluginManager(plugin_instance=_PluginMetric()))
    with pytest.raises(TypeError, match="Unsupported metric parameter.*threshold"):
        strict_runner.run_red_team(
            models=[],
            simulator_model=_StubModel("sim"),
            evaluate_model=eval_model,
            scenarios=[],
            techniques=[],
            metric="MyStrictPlugin:threshold=0.5",
            progress_log_path=None,
        )

    # Positional-only framework defaults are not passed as keyword arguments.
    monkeypatch.setattr("cli.red_team_runner.dynamic_import", lambda _path: _PositionalOnlyMetric)
    runner.run_red_team(
        models=[],
        simulator_model=_StubModel("sim"),
        evaluate_model=eval_model,
        scenarios=[],
        techniques=[],
        metric="PosOnly:category=custom",
        progress_log_path=None,
    )
    pos_metric = created[-1].custom_metric
    assert isinstance(pos_metric, _PositionalOnlyMetric)
    assert pos_metric.model is None
    assert pos_metric.category == "custom"

    # Positional-only names stay rejected even when **kwargs is present.
    class _PosOnlyVarKwMetric:
        def __init__(self, category="default", /, **kwargs):
            self.category = category
            self.kwargs = kwargs

        @property
        def __name__(self):
            return "PosOnlyVarKwMetric"

    monkeypatch.setattr("cli.red_team_runner.dynamic_import", lambda _path: _PosOnlyVarKwMetric)
    with pytest.raises(TypeError, match="Unsupported metric parameter.*category"):
        runner.run_red_team(
            models=[],
            simulator_model=_StubModel("sim"),
            evaluate_model=eval_model,
            scenarios=[],
            techniques=[],
            metric="PosOnlyVarKw:category=custom",
            progress_log_path=None,
        )

    # Falsey plugin instances are still recognized as loaded plugins.
    class _FalseyPluginMetric(_PluginMetric):
        def __bool__(self):
            return False

    falsey_plugin = _FalseyPluginMetric()
    falsey_runner = RedTeamRunner(_StrictPluginManager(plugin_instance=falsey_plugin))
    falsey_runner.run_red_team(
        models=[],
        simulator_model=_StubModel("sim"),
        evaluate_model=eval_model,
        scenarios=[],
        techniques=[],
        metric="FalseyPlugin",
        progress_log_path=None,
    )
    assert created[-1].custom_metric is falsey_plugin


def test_runner_does_not_swallow_internal_plugin_type_error(monkeypatch):
    class _FailingPluginManager:
        def __init__(self):
            self.calls = 0

        def create_metric_instance(self, class_name, **kwargs):
            self.calls += 1
            raise TypeError("internal plugin init failure")

    monkeypatch.setattr("cli.red_team_runner.RedTeamer", lambda **kw: _StubRedTeamer(**kw))

    pm = _FailingPluginManager()
    runner = RedTeamRunner(pm)

    try:
        runner.run_red_team(
            models=[],
            simulator_model=_StubModel("sim"),
            evaluate_model=_StubModel("eval"),
            scenarios=[],
            techniques=[],
            metric="BrokenPlugin:min_length=bad",
            progress_log_path=None,
        )
    except TypeError as exc:
        assert "internal plugin init failure" in str(exc)
    else:
        raise AssertionError("expected internal TypeError to propagate")

    assert pm.calls == 1
