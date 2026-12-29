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

"""Outbound network policy for AgentScan.

Agent providers are scan targets, so loopback and RFC1918 addresses are valid
and cannot be rejected wholesale.  The policy instead blocks special-purpose
metadata addresses and AIG control-plane endpoints supplied by the trusted Go
launcher.  Hostnames are resolved once and the HTTP/WebSocket connection is
pinned to the validated numeric address to avoid DNS rebinding between a
preflight check and the actual connection.
"""

from __future__ import annotations

import errno
import ipaddress
import posixpath
import socket
from collections.abc import Iterable, Sequence
from dataclasses import dataclass
from urllib.parse import unquote, urlsplit

import httpx

IPAddress = ipaddress.IPv4Address | ipaddress.IPv6Address


class OutboundPolicyError(ValueError):
    """Raised before a disallowed outbound connection is attempted."""


@dataclass(frozen=True)
class _ProtectedTarget:
    host: str
    port: int
    wildcard: bool = False


_DEFAULT_PORTS = {
    "http": 80,
    "https": 443,
    "ws": 80,
    "wss": 443,
}

# Cloud credential endpoints that aren't covered consistently by
# ``ipaddress.is_link_local`` across Python versions and providers.
_METADATA_ADDRESSES = frozenset(
    {
        ipaddress.ip_address("169.254.169.254"),
        ipaddress.ip_address("169.254.170.2"),
        ipaddress.ip_address("100.100.100.200"),
        ipaddress.ip_address("192.0.0.192"),
        ipaddress.ip_address("fd00:ec2::254"),
    }
)

# These routes can create or recursively trigger AIG work.  Blocking them by
# path as well as origin closes alternate host-gateway / reverse-proxy routes
# that may lead back to the same control plane.
_AIG_SENSITIVE_PATHS = (
    "/api/v1/app/taskapi",
    "/api/v1/app/tasks",
    "/api/v1/knowledge/agent/connect",
    "/api/v1/knowledge/agent/prompt_test",
)

# Provider-supplied routing and hop-by-hop headers must not override the URL
# authority selected by the policy or create request-smuggling ambiguity.
_UNSAFE_PROVIDER_HEADERS = frozenset(
    {
        "connection",
        "content-length",
        "forwarded",
        "host",
        "keep-alive",
        "proxy-authorization",
        "proxy-connection",
        "te",
        "trailer",
        "transfer-encoding",
        "upgrade",
        "x-forwarded-host",
        "x-forwarded-server",
        "x-original-url",
        "x-rewrite-url",
    }
)
_UNSAFE_PROVIDER_HEADER_PREFIXES = (
    "x-envoy-original-",
    "x-forwarded-",
    "x-original-",
    "x-reproxy-",
    "x-rewrite-",
)


def _normalise_host(host: str) -> str:
    host = host.strip().rstrip(".").lower()
    if not host:
        raise OutboundPolicyError("outbound URL is missing a hostname")
    if "%" in host and ":" not in host:
        # Percent escapes aren't valid in DNS names and lead to parser
        # differences between URL libraries.
        raise OutboundPolicyError("outbound URL contains an invalid hostname")
    try:
        return host.encode("idna").decode("ascii")
    except UnicodeError as exc:
        raise OutboundPolicyError("outbound URL contains an invalid hostname") from exc


def _canonical_ip(value: str | IPAddress) -> IPAddress:
    if isinstance(value, (ipaddress.IPv4Address, ipaddress.IPv6Address)):
        address = value
    else:
        # Scope IDs are meaningful only for link-local IPv6, which is blocked.
        address = ipaddress.ip_address(value.split("%", 1)[0])
    if isinstance(address, ipaddress.IPv6Address) and address.ipv4_mapped:
        return address.ipv4_mapped
    return address


def _literal_ip(host: str) -> IPAddress | None:
    try:
        return _canonical_ip(host)
    except ValueError:
        pass
    # libc accepts historical IPv4 forms such as 127.1, 2130706433,
    # 0x7f000001, and octal components.  Canonicalise them before comparing
    # policy targets so string spelling cannot bypass the control-plane deny.
    try:
        return ipaddress.ip_address(socket.inet_aton(host))
    except OSError:
        return None


def _resolve_host(host: str, port: int) -> tuple[IPAddress, ...]:
    literal = _literal_ip(host)
    if literal is not None:
        return (literal,)

    try:
        results = socket.getaddrinfo(
            host,
            port,
            family=socket.AF_UNSPEC,
            type=socket.SOCK_STREAM,
            proto=socket.IPPROTO_TCP,
        )
    except OSError as exc:
        raise OutboundPolicyError(f"cannot resolve outbound hostname {host!r}") from exc

    addresses: list[IPAddress] = []
    for family, _socktype, _proto, _canonname, sockaddr in results:
        if family not in (socket.AF_INET, socket.AF_INET6):
            continue
        try:
            address = _canonical_ip(sockaddr[0])
        except ValueError:
            continue
        if address not in addresses:
            addresses.append(address)
    if not addresses:
        raise OutboundPolicyError(f"hostname {host!r} did not resolve to an IP address")
    return tuple(addresses)


def _parse_protected_target(value: str) -> _ProtectedTarget:
    raw = value.strip()
    if not raw:
        raise OutboundPolicyError("protected control-plane target is empty")
    parsed = urlsplit(raw if "://" in raw else f"//{raw}")
    host = parsed.hostname
    if host is None and raw.startswith(":"):
        host = "0.0.0.0"
    if not host:
        raise OutboundPolicyError(f"invalid protected control-plane target: {value!r}")
    try:
        port = parsed.port
    except ValueError as exc:
        raise OutboundPolicyError(f"invalid protected control-plane port: {value!r}") from exc
    if port is None:
        port = _DEFAULT_PORTS.get(parsed.scheme.lower())
    if port is None and not parsed.scheme:
        # cmd/agent accepts a bare hostname and builds a ws:// URL from it.
        port = 80
    if port is None:
        raise OutboundPolicyError(
            f"protected control-plane target must include a port: {value!r}"
        )
    normalised = _normalise_host(host)
    literal = _literal_ip(normalised)
    return _ProtectedTarget(
        host=normalised,
        port=port,
        wildcard=bool(literal and literal.is_unspecified),
    )


def _normalise_path(path: str) -> str:
    decoded = path
    # Decode more than once to catch common double-encoding through a proxy,
    # while keeping work bounded for hostile input.
    for _ in range(3):
        next_value = unquote(decoded)
        if next_value == decoded:
            break
        decoded = next_value
    decoded = decoded.replace("\\", "/")
    normalised = posixpath.normpath("/" + decoded.lstrip("/"))
    return normalised.lower()


def _is_sensitive_aig_path(path: str) -> bool:
    normalised = _normalise_path(path)
    return any(
        normalised == prefix or normalised.startswith(prefix + "/")
        for prefix in _AIG_SENSITIVE_PATHS
    )


def sanitise_provider_headers(headers: dict[str, str] | None) -> dict[str, str]:
    """Drop provider-controlled headers that can change request routing/framing."""
    if not headers:
        return {}
    return {
        str(name): str(value)
        for name, value in headers.items()
        if str(name).strip().lower() not in _UNSAFE_PROVIDER_HEADERS
        and not str(name).strip().lower().startswith(_UNSAFE_PROVIDER_HEADER_PREFIXES)
    }


class OutboundNetworkPolicy:
    """Validate and pin AgentScan outbound HTTP and WebSocket connections."""

    def __init__(self, protected_targets: Iterable[str] = ()) -> None:
        self._protected_targets = tuple(
            _parse_protected_target(target)
            for target in protected_targets
            if target and target.strip()
        )

    @property
    def protected_targets(self) -> tuple[tuple[str, int], ...]:
        return tuple((target.host, target.port) for target in self._protected_targets)

    def validate_url(self, url: str, allowed_schemes: Sequence[str]) -> tuple[str, int]:
        """Validate URL syntax/path without performing a DNS lookup."""
        if not isinstance(url, str) or not url or url != url.strip():
            raise OutboundPolicyError("outbound URL is empty or contains outer whitespace")
        if any(ord(character) < 32 or ord(character) == 127 for character in url):
            raise OutboundPolicyError("outbound URL contains control characters")
        try:
            parsed = urlsplit(url)
            port = parsed.port
        except ValueError as exc:
            raise OutboundPolicyError("outbound URL contains an invalid port") from exc
        scheme = parsed.scheme.lower()
        allowed = tuple(item.lower() for item in allowed_schemes)
        if scheme not in allowed:
            raise OutboundPolicyError(
                f"outbound URL scheme {scheme!r} is not allowed; expected {', '.join(allowed)}"
            )
        if parsed.username is not None or parsed.password is not None:
            raise OutboundPolicyError("outbound URL must not contain userinfo")
        if "\\" in parsed.netloc:
            raise OutboundPolicyError("outbound URL authority must not contain backslashes")
        host = _normalise_host(parsed.hostname or "")
        effective_port = port or _DEFAULT_PORTS[scheme]
        if self._protected_targets and _is_sensitive_aig_path(parsed.path):
            raise OutboundPolicyError("AIG control-plane API paths cannot be provider targets")
        # Numeric literals don't involve DNS, so checking them here also gives
        # deterministic policy errors for legacy forms rejected by newer URL
        # parsers before the pinned transport is reached.
        if _literal_ip(host) is not None:
            self.resolve_and_validate(host, effective_port)
        return host, effective_port

    def append_same_origin(
        self,
        base_url: str,
        endpoint: str | None,
        allowed_schemes: Sequence[str],
    ) -> str:
        """Append a configured endpoint without allowing an authority change."""
        base_host, base_port = self.validate_url(base_url, allowed_schemes)
        if not endpoint:
            return base_url
        final_url = f"{base_url}{endpoint}"
        final_host, final_port = self.validate_url(final_url, allowed_schemes)
        base_scheme = urlsplit(base_url).scheme.lower()
        final_scheme = urlsplit(final_url).scheme.lower()
        if (base_scheme, base_host, base_port) != (final_scheme, final_host, final_port):
            raise OutboundPolicyError("provider endpoint must not change the configured origin")
        return final_url

    def _local_addresses(self) -> set[IPAddress]:
        addresses: set[IPAddress] = {
            ipaddress.ip_address("127.0.0.1"),
            ipaddress.ip_address("::1"),
        }
        for name in {socket.gethostname(), socket.getfqdn()}:
            if not name:
                continue
            try:
                addresses.update(_resolve_host(name, 0))
            except OutboundPolicyError:
                continue
        return addresses

    @staticmethod
    def _is_local_address(address: IPAddress) -> bool:
        """Return whether the kernel considers *address* local to this host.

        A listener bound to ``0.0.0.0`` or ``::`` is reachable through every
        local interface address.  Hostname resolution alone doesn't enumerate
        loopback aliases (for example 127.0.0.2) or every interface alias, so
        probe locality with a non-listening ephemeral bind.  This doesn't send
        traffic; it asks the kernel whether the address can be bound locally.
        """
        address = _canonical_ip(address)
        if address.is_loopback:
            return True
        family = socket.AF_INET6 if isinstance(address, ipaddress.IPv6Address) else socket.AF_INET
        try:
            with socket.socket(family, socket.SOCK_STREAM) as probe:
                probe.bind((str(address), 0))
            return True
        except OSError as exc:
            # EADDRNOTAVAIL is the kernel's definitive "not local" result.
            # Permission, seccomp, descriptor exhaustion, and other probe
            # failures must fail closed instead of turning into an SSRF bypass.
            return exc.errno != errno.EADDRNOTAVAIL

    def _protected_addresses(self, target: _ProtectedTarget) -> set[IPAddress]:
        if target.wildcard:
            return self._local_addresses()
        try:
            return set(_resolve_host(target.host, target.port))
        except OutboundPolicyError as exc:
            # If a trusted control-plane hostname can't be resolved, fail closed
            # for that port rather than silently allowing an alias bypass.
            raise OutboundPolicyError(
                f"cannot resolve protected control-plane hostname {target.host!r}"
            ) from exc

    @staticmethod
    def _is_special_address(address: IPAddress) -> bool:
        address = _canonical_ip(address)
        if address in _METADATA_ADDRESSES:
            return True
        if address.is_unspecified or address.is_link_local or address.is_multicast:
            return True
        # Loopback is a valid AgentScan target even though Python classifies
        # IPv6 ::1 as reserved. It is checked against AIG origins separately.
        if address.is_loopback:
            return False
        if address.is_reserved:
            return True
        # RFC1918 and IPv6 ULA are valid AgentScan targets.
        return False

    def resolve_and_validate(self, host: str, port: int) -> tuple[IPAddress, ...]:
        """Resolve once, reject disallowed answers, and return addresses to pin."""
        normalised_host = _normalise_host(host)
        matching_targets = [
            target for target in self._protected_targets if target.port == port
        ]
        for target in matching_targets:
            if normalised_host == target.host:
                raise OutboundPolicyError(
                    f"outbound target {normalised_host}:{port} is the AIG control plane"
                )

        addresses = _resolve_host(normalised_host, port)
        special = [address for address in addresses if self._is_special_address(address)]
        if special:
            raise OutboundPolicyError(
                f"outbound target {normalised_host}:{port} resolves to a blocked special address"
            )

        candidate_set = set(addresses)
        for target in matching_targets:
            if target.wildcard and any(
                self._is_local_address(address) for address in candidate_set
            ):
                raise OutboundPolicyError(
                    f"outbound target {normalised_host}:{port} resolves to the AIG control plane"
                )
            if candidate_set & self._protected_addresses(target):
                raise OutboundPolicyError(
                    f"outbound target {normalised_host}:{port} resolves to the AIG control plane"
                )
        return addresses

    def open_pinned_socket(self, host: str, port: int, timeout: float) -> socket.socket:
        """Connect a raw TCP socket to one of the already-validated addresses."""
        addresses = self.resolve_and_validate(host, port)
        last_error: OSError | None = None
        for address in addresses:
            try:
                return socket.create_connection((str(address), port), timeout=timeout)
            except OSError as exc:
                last_error = exc
        if last_error is not None:
            raise last_error
        raise OutboundPolicyError(f"no usable address found for {host}:{port}")

    def http_client(self, *, timeout: float) -> httpx.Client:
        """Create a sync HTTP client with pinned DNS and no ambient proxy."""
        return httpx.Client(
            timeout=timeout,
            follow_redirects=False,
            trust_env=False,
            transport=PinnedHTTPTransport(self),
        )


class PinnedHTTPTransport(httpx.BaseTransport):
    """Resolve via policy, then make HTTPX connect only to validated IPs."""

    def __init__(self, policy: OutboundNetworkPolicy) -> None:
        self._policy = policy
        self._transport = httpx.HTTPTransport(trust_env=False)

    @staticmethod
    def _authority(host: str, port: int, scheme: str) -> str:
        rendered_host = f"[{host}]" if ":" in host else host
        if port == _DEFAULT_PORTS[scheme]:
            return rendered_host
        return f"{rendered_host}:{port}"

    def handle_request(self, request: httpx.Request) -> httpx.Response:
        scheme = request.url.scheme.lower()
        if scheme not in ("http", "https"):
            raise OutboundPolicyError(f"HTTP transport rejected scheme {scheme!r}")
        if request.url.userinfo:
            raise OutboundPolicyError("outbound URL must not contain userinfo")
        host = _normalise_host(request.url.host or "")
        port = request.url.port or _DEFAULT_PORTS[scheme]
        if self._policy._protected_targets and _is_sensitive_aig_path(request.url.path):
            raise OutboundPolicyError("AIG control-plane API paths cannot be provider targets")

        addresses = self._policy.resolve_and_validate(host, port)
        original_url = request.url
        original_host = request.headers.get("host")
        missing = object()
        original_sni: object | str = request.extensions.get("sni_hostname", missing)
        last_error: httpx.ConnectError | None = None

        for address in addresses:
            try:
                request.url = original_url.copy_with(host=str(address))
                request.headers["host"] = self._authority(host, port, scheme)
                request.extensions["sni_hostname"] = host
                return self._transport.handle_request(request)
            except httpx.ConnectError as exc:
                last_error = exc
            finally:
                request.url = original_url
                if original_host is None:
                    request.headers.pop("host", None)
                else:
                    request.headers["host"] = original_host
                if original_sni is missing:
                    request.extensions.pop("sni_hostname", None)
                else:
                    request.extensions["sni_hostname"] = original_sni

        if last_error is not None:
            raise last_error
        raise OutboundPolicyError(f"no usable address found for {host}:{port}")

    def close(self) -> None:
        self._transport.close()


_default_policy = OutboundNetworkPolicy()


def configure_default_outbound_policy(
    protected_targets: Iterable[str] = (),
) -> OutboundNetworkPolicy:
    """Replace the process policy from trusted launcher configuration."""
    global _default_policy
    _default_policy = OutboundNetworkPolicy(protected_targets)
    return _default_policy


def get_default_outbound_policy() -> OutboundNetworkPolicy:
    return _default_policy
