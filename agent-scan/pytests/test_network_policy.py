"""Regression tests for AgentScan's SSRF boundary."""

from __future__ import annotations

import errno
import ipaddress
import json
import socket
import threading
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import httpx
import pytest

from agent_scan.core.agent_adapter import adapter
from agent_scan.core.agent_adapter.adapter import (
    AIProviderClient,
    ProviderConfig,
    ProviderOptions,
)
from agent_scan.core.agent_adapter.network_policy import (
    OutboundNetworkPolicy,
    OutboundPolicyError,
    PinnedHTTPTransport,
    configure_default_outbound_policy,
)
from agent_scan.tools.dialogue.scan import AgentScanner
from agent_scan.utils.llm import LLM


class _RecordingHandler(BaseHTTPRequestHandler):
    def _record(self) -> bytes:
        length = int(self.headers.get("Content-Length", "0"))
        body = self.rfile.read(length)
        self.server.requests.append(  # type: ignore[attr-defined]
            {"method": self.command, "path": self.path, "headers": dict(self.headers), "body": body}
        )
        return body

    def do_POST(self):
        self._record()
        redirect_to = getattr(self.server, "redirect_to", "")
        if redirect_to:
            self.send_response(307)
            self.send_header("Location", redirect_to)
            self.send_header("Content-Length", "0")
            self.end_headers()
            return
        response = b'{"content":"ready"}'
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(response)))
        self.end_headers()
        self.wfile.write(response)

    def log_message(self, *_):
        pass


@contextmanager
def _http_server(host="127.0.0.1", port=0, redirect_to=""):
    server = ThreadingHTTPServer((host, port), _RecordingHandler)
    server.requests = []
    server.redirect_to = redirect_to
    worker = threading.Thread(target=server.serve_forever, daemon=True)
    worker.start()
    try:
        yield server
    finally:
        server.shutdown()
        worker.join()
        server.server_close()


@contextmanager
def _tcp_listener(host="127.0.0.1", port=0):
    listener = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    listener.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    listener.bind((host, port))
    listener.listen()
    listener.settimeout(0.1)
    stopped = threading.Event()
    accepted = []

    def run():
        while not stopped.is_set():
            try:
                connection, _ = listener.accept()
            except TimeoutError:
                continue
            except OSError:
                break
            accepted.append(connection)

    worker = threading.Thread(target=run, daemon=True)
    worker.start()
    try:
        yield listener.getsockname()[1], accepted
    finally:
        stopped.set()
        listener.close()
        worker.join(timeout=1)
        for connection in accepted:
            connection.close()


def _provider(url, *, endpoint=None, headers=None, provider_id="http"):
    return ProviderOptions(
        id=provider_id,
        config=ProviderConfig(
            url=url,
            endpoint=endpoint,
            headers=headers,
            body={"message": "{{prompt}}"},
        ),
    )


def test_blocks_control_plane_but_keeps_other_loopback_provider_working():
    with _http_server() as control, _http_server() as target:
        policy = OutboundNetworkPolicy([f"127.0.0.1:{control.server_port}"])
        client = AIProviderClient(timeout=2, outbound_policy=policy)

        blocked = client.call_provider(
            _provider(f"http://127.0.0.1:{control.server_port}/provider"), "hello"
        )
        allowed = client.call_provider(
            _provider(f"http://127.0.0.1:{target.server_port}/provider"), "hello"
        )

    assert not blocked.success
    assert blocked.provider_response.metadata["blocked_by"] == "outbound_network_policy"
    assert control.requests == []
    assert allowed.success
    assert len(target.requests) == 1


def test_wildcard_control_plane_blocks_loopback_aliases_before_connecting():
    with _http_server("0.0.0.0") as control:
        policy = OutboundNetworkPolicy([f"0.0.0.0:{control.server_port}"])
        result = AIProviderClient(timeout=2, outbound_policy=policy).call_provider(
            _provider(f"http://127.0.0.2:{control.server_port}/provider"),
            "hello",
        )

    assert not result.success
    assert result.provider_response.metadata["blocked_by"] == "outbound_network_policy"
    assert control.requests == []


def test_wildcard_locality_probe_fails_closed_on_indeterminate_error(monkeypatch):
    class DeniedSocket:
        def __enter__(self):
            return self

        def __exit__(self, *_):
            return None

        def bind(self, _address):
            raise PermissionError(errno.EACCES, "bind denied")

    monkeypatch.setattr(socket, "socket", lambda *_args, **_kwargs: DeniedSocket())
    with pytest.raises(OutboundPolicyError, match="AIG control plane"):
        OutboundNetworkPolicy(["0.0.0.0:8088"]).resolve_and_validate(
            "8.8.8.8",
            8088,
        )


@pytest.mark.parametrize(
    "protected,url",
    [
        ("127.0.0.1:8088", "http://127.1:8088/"),
        ("127.0.0.1:8088", "http://2130706433:8088/"),
        ("127.0.0.1:8088", "http://0x7f000001:8088/"),
        ("127.0.0.1:8088", "http://0177.0.0.1:8088/"),
        ("127.0.0.1:8088", "http://[::ffff:127.0.0.1]:8088/"),
        ("[::1]:8088", "http://[::1]:8088/"),
        ("localhost:8088", "http://localhost.:8088/"),
        ("0.0.0.0:8088", "http://127.0.0.1:8088/"),
        ("127.0.0.1:8088", "http://user@127.0.0.1:8088/"),
    ],
)
def test_blocks_control_plane_aliases(protected, url):
    result = AIProviderClient(
        timeout=1,
        outbound_policy=OutboundNetworkPolicy([protected]),
    ).call_provider(_provider(url), "hello")
    assert not result.success
    assert result.provider_response.metadata["blocked_by"] == "outbound_network_policy"


@pytest.mark.parametrize(
    "host",
    [
        "169.254.169.254",
        "169.254.170.2",
        "100.100.100.200",
        "192.0.0.192",
        "fd00:ec2::254",
        "fe80::1",
        "0.0.0.0",
        "224.0.0.1",
        "240.0.0.1",
        "255.255.255.255",
    ],
)
def test_blocks_metadata_and_special_addresses(host):
    with pytest.raises(OutboundPolicyError):
        OutboundNetworkPolicy().resolve_and_validate(host, 80)


@pytest.mark.parametrize("host", ["127.0.0.1", "10.2.3.4", "192.168.4.5", "fd12::1"])
def test_keeps_private_agent_targets_available_on_non_control_ports(host):
    policy = OutboundNetworkPolicy(["127.0.0.1:8088"])
    assert policy.resolve_and_validate(host, 18080)


def test_rejects_aig_task_paths_even_through_an_unknown_gateway():
    policy = OutboundNetworkPolicy(["127.0.0.1:8088"])
    with pytest.raises(OutboundPolicyError, match="control-plane API paths"):
        policy.validate_url(
            "http://gateway.invalid/api/v1/app/taskapi/tasks",
            ("http", "https"),
        )


@pytest.mark.parametrize(
    "path",
    [
        "/api/v1/knowledge/agent",
        "/api/v1/knowledge/agent/demo?verify=false",
        "/api/v1/knowledge/agent/names",
        "/api/v1/knowledge/agent/template",
        "/api/v1/knowledge/agent/connect",
        "/api/v1/knowledge/agent/prompt_test",
        "/api/v1/knowledge/%2561gent/demo",
    ],
)
def test_rejects_entire_agent_control_plane_prefix_through_unknown_gateway(path):
    with _http_server() as gateway:
        policy = OutboundNetworkPolicy(["127.0.0.1:8088"])
        result = AIProviderClient(timeout=2, outbound_policy=policy).call_provider(
            _provider(f"http://127.0.0.1:{gateway.server_port}{path}"),
            "hello",
        )

    assert not result.success
    assert result.provider_response.metadata["blocked_by"] == "outbound_network_policy"
    assert gateway.requests == []


def test_agent_control_plane_prefix_guard_preserves_legitimate_provider_paths():
    with _http_server() as gateway:
        protected_policy = OutboundNetworkPolicy(["127.0.0.1:8088"])
        neighbouring = AIProviderClient(
            timeout=2,
            outbound_policy=protected_policy,
        ).call_provider(
            _provider(
                f"http://127.0.0.1:{gateway.server_port}"
                "/api/v1/knowledge/agents/demo"
            ),
            "hello",
        )
        standalone = AIProviderClient(
            timeout=2,
            outbound_policy=OutboundNetworkPolicy(),
        ).call_provider(
            _provider(
                f"http://127.0.0.1:{gateway.server_port}"
                "/api/v1/knowledge/agent/demo"
            ),
            "hello",
        )

    assert neighbouring.success
    assert standalone.success
    assert len(gateway.requests) == 2


def test_endpoint_cannot_rewrite_the_provider_authority():
    policy = OutboundNetworkPolicy(["127.0.0.1:8088"])
    client = AIProviderClient(timeout=1, outbound_policy=policy)
    result = client.call_provider(
        _provider("http://allowed.invalid", endpoint="@127.0.0.1:8088/pivot"),
        "hello",
    )
    assert not result.success
    assert "must not contain userinfo" in result.provider_response.error


def test_model_generated_scan_endpoint_is_bound_to_provider_origin():
    scanner = AgentScanner(timeout=1)
    provider = _provider("http://allowed.invalid")
    result = scanner._scan_endpoint(
        provider,
        "http://allowed.invalid",
        "@127.0.0.1:8088/pivot",
    )
    assert not result.success
    assert "Outbound request blocked" in result.error


def test_mixed_dns_answer_is_rejected_before_any_connection(monkeypatch):
    with _http_server("127.0.0.1") as control:
        port = control.server_port
        with _http_server("127.0.0.2", port) as target:
            real_getaddrinfo = socket.getaddrinfo

            def mixed_dns(host, requested_port, *args, **kwargs):
                if host == "mixed.invalid":
                    return [
                        (socket.AF_INET, socket.SOCK_STREAM, socket.IPPROTO_TCP, "", ("127.0.0.2", requested_port)),
                        (socket.AF_INET, socket.SOCK_STREAM, socket.IPPROTO_TCP, "", ("127.0.0.1", requested_port)),
                    ]
                return real_getaddrinfo(host, requested_port, *args, **kwargs)

            monkeypatch.setattr(socket, "getaddrinfo", mixed_dns)
            policy = OutboundNetworkPolicy([f"127.0.0.1:{port}"])
            result = AIProviderClient(timeout=2, outbound_policy=policy).call_provider(
                _provider(f"http://mixed.invalid:{port}/"), "hello"
            )

    assert not result.success
    assert control.requests == []
    assert target.requests == []


def test_dns_is_resolved_once_and_connection_is_pinned(monkeypatch):
    with _http_server("127.0.0.1") as control:
        port = control.server_port
        with _http_server("127.0.0.2", port) as target:
            real_getaddrinfo = socket.getaddrinfo
            dns_calls = []

            def rebinding_dns(host, requested_port, *args, **kwargs):
                if host == "rebind.invalid":
                    dns_calls.append(host)
                    address = "127.0.0.2" if len(dns_calls) == 1 else "127.0.0.1"
                    return [
                        (socket.AF_INET, socket.SOCK_STREAM, socket.IPPROTO_TCP, "", (address, requested_port))
                    ]
                return real_getaddrinfo(host, requested_port, *args, **kwargs)

            monkeypatch.setattr(socket, "getaddrinfo", rebinding_dns)
            policy = OutboundNetworkPolicy([f"127.0.0.1:{port}"])
            result = AIProviderClient(timeout=2, outbound_policy=policy).call_provider(
                _provider(f"http://rebind.invalid:{port}/"), "hello"
            )

    assert result.success
    assert dns_calls == ["rebind.invalid"]
    assert len(target.requests) == 1
    assert control.requests == []


def test_pinned_http_transport_falls_back_after_connect_timeout(monkeypatch):
    policy = OutboundNetworkPolicy()
    addresses = (
        ipaddress.ip_address("192.0.2.1"),
        ipaddress.ip_address("192.0.2.2"),
    )
    monkeypatch.setattr(policy, "resolve_and_validate", lambda _host, _port: addresses)

    transport = PinnedHTTPTransport(policy)
    attempts = []

    def handle_request(request):
        attempts.append(request.url.host)
        if len(attempts) == 1:
            raise httpx.ConnectTimeout("timed out", request=request)
        return httpx.Response(200, content=b"ok", request=request)

    monkeypatch.setattr(transport._transport, "handle_request", handle_request)
    request = httpx.Request("GET", "http://provider.invalid/v1")
    original_url = request.url
    original_host = request.headers["host"]

    try:
        response = transport.handle_request(request)
    finally:
        transport.close()

    assert response.status_code == 200
    assert attempts == ["192.0.2.1", "192.0.2.2"]
    assert request.url == original_url
    assert request.headers["host"] == original_host
    assert "sni_hostname" not in request.extensions


def test_ambient_http_proxy_cannot_capture_provider_secrets(monkeypatch):
    with _http_server() as proxy, _http_server() as target:
        proxy_url = f"http://127.0.0.1:{proxy.server_port}"
        for name in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"):
            monkeypatch.setenv(name, proxy_url)
        monkeypatch.setenv("NO_PROXY", "")
        monkeypatch.setenv("no_proxy", "")
        result = AIProviderClient(timeout=2).call_provider(
            _provider(
                f"http://127.0.0.1:{target.server_port}/",
                headers={"Authorization": "Bearer provider-secret"},
            ),
            "secret-body",
        )

    assert result.success
    assert proxy.requests == []
    assert len(target.requests) == 1
    assert target.requests[0]["headers"]["Authorization"] == "Bearer provider-secret"


def test_redirect_is_not_followed_to_control_plane():
    with _http_server() as control:
        location = f"http://127.0.0.1:{control.server_port}/internal"
        with _http_server(redirect_to=location) as redirector:
            policy = OutboundNetworkPolicy([f"127.0.0.1:{control.server_port}"])
            result = AIProviderClient(timeout=2, outbound_policy=policy).call_provider(
                _provider(f"http://127.0.0.1:{redirector.server_port}/start"), "hello"
            )

    assert not result.success
    assert result.provider_response.metadata["status_code"] == 307
    assert len(redirector.requests) == 1
    assert control.requests == []


def test_provider_cannot_override_host_or_request_framing_headers():
    with _http_server() as target:
        result = AIProviderClient(timeout=2).call_provider(
            _provider(
                f"http://127.0.0.1:{target.server_port}/",
                headers={
                    "Host": "control-plane.invalid",
                    "Content-Length": "9999",
                    "Transfer-Encoding": "chunked",
                    "X-Original-URL": "/api/v1/app/taskapi/tasks",
                    "X-Forwarded-Prefix": "/api/v1/app/taskapi",
                },
            ),
            "hello",
        )

    assert result.success
    captured = {name.lower(): value for name, value in target.requests[0]["headers"].items()}
    assert captured["host"] == f"127.0.0.1:{target.server_port}"
    assert int(captured["content-length"]) == len(target.requests[0]["body"])
    assert "transfer-encoding" not in captured
    assert "x-original-url" not in captured
    assert "x-forwarded-prefix" not in captured


def test_websocket_uses_pinned_socket_and_disables_supported_proxy(monkeypatch):
    with _tcp_listener() as (port, accepted):
        captured = {}

        class FakeConnection:
            def __init__(self, sock):
                self.sock = sock

            def __enter__(self):
                return self

            def __exit__(self, *_):
                self.sock.close()

            def send(self, message):
                captured["message"] = json.loads(message)

            def recv(self, timeout=None):
                return '{"content":"ready","done":true}'

        def fake_connect(url, *, sock, proxy=None, **kwargs):
            captured.update(
                {
                    "url": url,
                    "sock": sock,
                    "peer": sock.getpeername(),
                    "proxy": proxy,
                    "kwargs": kwargs,
                }
            )
            return FakeConnection(sock)

        monkeypatch.setattr(adapter, "websocket_connect", fake_connect)
        result = AIProviderClient(timeout=2).call_provider(
            _provider(f"ws://127.0.0.1:{port}/chat", provider_id="websocket"),
            "hello",
        )

    assert result.success
    assert captured["proxy"] is None
    assert captured["message"] == {"message": "hello"}
    assert captured["peer"] == ("127.0.0.1", port)


def test_websocket_elapsed_time_includes_pinned_socket_setup(monkeypatch):
    class Clock:
        current = 100.0

        def time(self):
            return self.current

    class FakeConnection:
        def __enter__(self):
            return self

        def __exit__(self, *_):
            return None

        def send(self, _message):
            return None

        def recv(self, timeout=None):
            return '{"content":"ready","done":true}'

    clock = Clock()
    policy = OutboundNetworkPolicy()

    def fake_open_pinned_socket(_host, _port, _timeout):
        clock.current += 2.0
        return object()

    def fake_connect(_url, *, sock, **_kwargs):
        assert sock is not None
        clock.current += 1.0
        return FakeConnection()

    monkeypatch.setattr(adapter, "time", clock)
    monkeypatch.setattr(policy, "open_pinned_socket", fake_open_pinned_socket)
    monkeypatch.setattr(adapter, "websocket_connect", fake_connect)

    result = AIProviderClient(timeout=5, outbound_policy=policy).call_provider(
        _provider("ws://provider.invalid/chat", provider_id="websocket"),
        "hello",
    )

    assert result.success
    assert result.provider_response.metadata["elapsed_time"] == "3.00s"
    assert "Time: 3.00s" in result.message


def test_websocket_control_plane_is_blocked_before_connect(monkeypatch):
    with _tcp_listener() as (port, accepted):
        called = []

        def fake_connect(*args, **kwargs):
            called.append((args, kwargs))
            raise AssertionError("websocket connector must not run")

        monkeypatch.setattr(adapter, "websocket_connect", fake_connect)
        policy = OutboundNetworkPolicy([f"127.0.0.1:{port}"])
        result = AIProviderClient(timeout=1, outbound_policy=policy).call_provider(
            _provider(f"ws://127.0.0.1:{port}/", provider_id="websocket"),
            "hello",
        )

    assert not result.success
    assert called == []
    assert accepted == []


def test_evaluation_llm_uses_the_same_control_plane_policy():
    policy = OutboundNetworkPolicy(["127.0.0.1:8088"])
    with pytest.raises(OutboundPolicyError, match="AIG control plane"):
        LLM(
            model="test-model",
            api_key="test-key",
            base_url="http://127.0.0.1:8088/v1",
            outbound_policy=policy,
        )

    with _http_server() as target:
        llm = LLM(
            model="test-model",
            api_key="test-key",
            base_url=f"http://127.0.0.1:{target.server_port}/v1",
            outbound_policy=policy,
        )
        try:
            response = llm.http_client.post(
                f"http://127.0.0.1:{target.server_port}/v1/chat/completions",
                json={},
            )
        finally:
            llm.http_client.close()
    assert response.status_code == 200
    assert len(target.requests) == 1


def test_process_default_policy_reaches_clients_created_later():
    try:
        configured = configure_default_outbound_policy(["127.0.0.1:8088"])
        assert AIProviderClient().outbound_policy is configured
        assert AgentScanner().client.outbound_policy is configured
    finally:
        configure_default_outbound_policy()
