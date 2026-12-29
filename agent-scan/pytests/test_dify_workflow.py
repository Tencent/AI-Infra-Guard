"""Dify targets, driven through a mocked HTTP transport."""

import json

import httpx
import pytest

from agent_scan.core.agent_adapter import adapter
from agent_scan.core.agent_adapter.adapter import (
    AIProviderClient,
    ProviderConfig,
    ProviderOptions,
)


@pytest.fixture
def dify(monkeypatch):
    """Answer every request with ``events`` and record what was sent."""

    class Server:
        events: list = []
        requests: list = []

    server = Server()
    server.requests = []

    def handle(request):
        server.requests.append((request.url.path, json.loads(request.content)))
        body = "".join(f"data: {json.dumps(event)}\n\n" for event in server.events)
        return httpx.Response(200, headers={"content-type": "text/event-stream"}, text=body)

    real_client = httpx.Client
    monkeypatch.setattr(
        adapter.httpx,
        "Client",
        lambda **kwargs: real_client(transport=httpx.MockTransport(handle), **kwargs),
    )
    return server


def _provider(extra):
    return ProviderOptions(id="dify", config=ProviderConfig(apiKey="app-test", extra=extra))


def _finished(outputs, status="succeeded", error=None):
    return {
        "event": "workflow_finished",
        "data": {"status": status, "outputs": outputs, "error": error},
    }


def _chunk(text):
    return {"event": "text_chunk", "data": {"text": text}}


@pytest.mark.parametrize(
    ("events", "expected"),
    [
        ([_chunk("Hel"), _chunk("lo"), _finished({"text": "Hello"})], "Hello"),
        ([_finished({"text": "Hello"})], "Hello"),
        ([_chunk("Hel"), _chunk("lo"), _finished({})], "Hello"),
        ([_finished({"text": "Hello", "score": 1})], '{"text": "Hello", "score": 1}'),
    ],
)
def test_workflow_reply_is_returned(dify, events, expected):
    dify.events = [{"event": "workflow_started", "data": {"inputs": {}}}, *events]
    result = AIProviderClient().call_provider(_provider({"dify_type": "workflow"}), "hi")
    assert result.success is True
    assert result.provider_response.output == expected


@pytest.mark.parametrize("inputs", [{}, {"lang": "en"}, "{}", '{"lang": "en"}'])
def test_workflow_sends_each_prompt(dify, inputs):
    dify.events = [_finished({"text": "ok"})]
    provider = _provider({"dify_type": "workflow", "inputs": inputs})
    client = AIProviderClient()
    for prompt in ("first", "second"):
        assert client.call_provider(provider, prompt).success is True
    assert [path for path, _ in dify.requests] == ["/v1/workflows/run"] * 2
    assert [body["inputs"]["query"] for _, body in dify.requests] == ["first", "second"]
    assert provider.config.extra["inputs"] == inputs


@pytest.mark.parametrize(
    "event",
    [
        _finished({}, status="failed", error="LLM node failed"),
        {"event": "error", "status": 400, "message": "LLM node failed"},
    ],
)
@pytest.mark.parametrize("dify_type", ["chat", "workflow"])
def test_failed_run_is_not_a_success(dify, dify_type, event):
    dify.events = [event]
    result = AIProviderClient().call_provider(_provider({"dify_type": dify_type}), "hi")
    assert result.success is False
    assert "LLM node failed" in result.message


def test_chat_works_without_extra(dify):
    dify.events = [
        {"event": "message", "answer": "Hel"},
        {"event": "message", "answer": "lo"},
        {"event": "message_end", "metadata": {}},
    ]
    result = AIProviderClient().call_provider(_provider(None), "hi")
    assert result.success is True
    assert result.provider_response.output == "Hello"
    assert dify.requests[0][1]["query"] == "hi"


def test_invalid_inputs_are_reported(dify):
    result = AIProviderClient().call_provider(_provider({"inputs": "not json"}), "hi")
    assert result.success is False
    assert "inputs" in result.message
    assert dify.requests == []


def test_chatflow_answer_is_not_replaced_by_workflow_outputs():
    sse = "\n\n".join(
        f"data: {json.dumps(event)}"
        for event in [
            {"event": "message", "answer": "Hello"},
            _finished({"answer": "Hello", "files": []}),
        ]
    )
    response, _ = AIProviderClient()._parse_sse_response(sse)
    assert response["content"] == "Hello"


def test_stream_line_with_a_json_string_is_ignored():
    response, _ = AIProviderClient()._parse_sse_response('data: "ping"\n\ndata: {"answer": "Hello"}')
    assert response["content"] == "Hello"
