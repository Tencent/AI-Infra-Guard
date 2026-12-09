import json
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from agent_scan.core.agent_adapter.adapter import (
    AIProviderClient,
    ProviderConfig,
    ProviderConfigLoader,
    ProviderOptions,
)


def test_provider_level_settings_override_format_defaults():
    conf = ProviderConfigLoader().get_provider_config("ollama")

    assert conf["request_body_template"]["stream"] is False
    assert conf["response_path"] == "message.content"
    assert conf["auth_type"] == "none"


def test_providers_without_overrides_keep_format_defaults():
    conf = ProviderConfigLoader().get_provider_config("openai")

    assert conf["request_body_template"]["max_tokens"] == 1000
    assert conf["response_path"] == "choices[0].message.content"
    assert conf["auth_type"] == "bearer"


def test_ollama_request_disables_streaming_and_reads_native_response():
    received = []

    class Handler(BaseHTTPRequestHandler):
        def do_POST(self):
            received.append(json.loads(self.rfile.read(int(self.headers["Content-Length"]))))
            body = json.dumps(
                {"message": {"role": "assistant", "content": "pong"}, "done": True}
            ).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *_):
            pass

    with ThreadingHTTPServer(("127.0.0.1", 0), Handler) as server:
        worker = threading.Thread(target=server.serve_forever, daemon=True)
        worker.start()
        try:
            provider = ProviderOptions(
                id="ollama:llama3.2:latest",
                config=ProviderConfig(apiBaseUrl=f"http://127.0.0.1:{server.server_port}"),
            )
            result = AIProviderClient(timeout=2).call_provider(provider, prompt="ping")
        finally:
            server.shutdown()
            worker.join()

    assert received[0]["stream"] is False
    assert received[0]["model"] == "llama3.2:latest"
    assert result.success is True
    assert result.provider_response.output == "pong"
