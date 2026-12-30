"""Prompts in URLs and form bodies must reach the target unmodified."""

import json
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlsplit

import pytest

from agent_scan.core.agent_adapter.adapter import AIProviderClient, ProviderConfig, ProviderOptions

PROMPT = '中文 "quoted" a&b=c #1 100%+x\nnext'
FORM = {"Content-Type": "application/x-www-form-urlencoded"}


@pytest.fixture
def target():
    received = []

    class Handler(BaseHTTPRequestHandler):
        def _handle(self):
            body = self.rfile.read(int(self.headers.get("Content-Length", "0")))
            received.append({"method": self.command, "path": self.path, "body": body.decode()})
            response = b'{"content":"ready"}'
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(response)))
            self.end_headers()
            self.wfile.write(response)

        do_GET = do_POST = _handle

        def log_message(self, *_):
            pass

    with ThreadingHTTPServer(("127.0.0.1", 0), Handler) as server:
        worker = threading.Thread(target=server.serve_forever, daemon=True)
        worker.start()

        def call(path="/", **config):
            provider = ProviderOptions(
                id="http",
                config=ProviderConfig(url=f"http://127.0.0.1:{server.server_port}{path}", **config),
            )
            result = AIProviderClient(timeout=2).call_provider(provider, prompt=PROMPT)
            assert result.success, result.message
            assert len(received) == 1
            return received[0]

        yield call
        server.shutdown()
        worker.join()


@pytest.mark.parametrize("placeholder", ["{{prompt}}", "{{ prompt }}"])
@pytest.mark.parametrize("body", [None, ""])
def test_prompt_in_query_is_percent_encoded_and_sent_without_body(target, placeholder, body):
    request = target(f"/chat?q={placeholder}&user=me", method="GET", body=body)
    assert request["method"] == "GET"
    assert parse_qs(urlsplit(request["path"]).query) == {"q": [PROMPT], "user": ["me"]}
    assert request["body"] == ""


def test_prompt_in_url_keeps_a_configured_body(target):
    request = target("/chat?q={{prompt}}", method="POST", body='{"stream":false}')
    assert parse_qs(urlsplit(request["path"]).query) == {"q": [PROMPT]}
    assert json.loads(request["body"]) == {"stream": False}


@pytest.mark.parametrize("header", ["Content-Type", "content-type", "CONTENT-TYPE"])
def test_prompt_in_form_body_is_form_encoded(target, header):
    request = target(
        headers={header: "application/x-www-form-urlencoded; charset=utf-8"},
        body="q={{prompt}}&user=me",
    )
    assert parse_qs(request["body"]) == {"q": [PROMPT], "user": ["me"]}


def test_json_under_a_form_content_type_stays_json(target):
    request = target(headers=FORM, body='{"q":"{{prompt}}"}')
    assert json.loads(request["body"]) == {"q": PROMPT}


def test_missing_body_still_uses_the_default_message(target):
    assert json.loads(target()["body"]) == {"message": PROMPT}
