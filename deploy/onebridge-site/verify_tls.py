"""Check TLS and public GETs via system DNS and a fixed IP, preserving the hostname and SNI."""
import argparse
import contextlib
import datetime
import hashlib
import ipaddress
import json
import re
import socket
import ssl
import subprocess
import sys

from verify import APEX, API

GUIDE = "/guide?lang=zh"
STYLESHEET = re.compile(rb'href="(/site-assets/landing\.[0-9a-f]{16}\.css)"')
PROTOCOLS = (("1.1", ssl.TLSVersion.TLSv1_2), ("2", ssl.TLSVersion.TLSv1_3))


class CheckError(Exception):
    """Only diagnostics safe to include in the release record."""


def handshake(host, port, origin, http, version):
    # Apple's system curl cannot always force TLS 1.3. Verify each version independently.
    context = ssl.create_default_context()
    context.minimum_version = context.maximum_version = version
    alpn = "h2" if http == "2" else "http/1.1"
    context.set_alpn_protocols([alpn])
    with socket.create_connection((str(origin or host), port), timeout=8) as conn:
        with context.wrap_socket(conn, server_hostname=host) as stream:
            if stream.selected_alpn_protocol() != alpn:
                raise CheckError("ALPN mismatch")
            return hashlib.sha256(stream.getpeercert(binary_form=True)).hexdigest()


def fetch(host, path, http, origin, port):
    # -q must be first. No curlrc, redirects, retries or proxy environment overrides.
    args = ["curl", "-q", "-sS", "--proto", "=https", "--noproxy", "*", "--connect-timeout", "6",
            "--max-time", "15", "--http" + http, "--tlsv1.2"]
    if origin:
        address = f"[{origin}]" if origin.version == 6 else str(origin)
        args += ["--resolve", f"{host}:{port}:{address}"]
    # Keep headers and bodies in memory. Never print them or raw curl errors.
    args += ["--write-out", "%{stderr}%{response_code} %{http_version} %{ssl_verify_result} "
             "%{remote_ip} %{time_connect} %{time_appconnect}\n%{header_json}",
             f"https://{host}:{port}{path}"]
    result = subprocess.run(args, capture_output=True, timeout=20)
    if result.returncode:
        detail = re.search(rb"\bSSL_ERROR_[A-Z_]+\b", result.stderr)
        raise CheckError(f"curl {result.returncode}" + (" " + detail[0].decode() if detail else ""))
    first, _, raw_headers = result.stderr.partition(b"\n")
    status, version, verify, peer, tcp, handshake_end = first.decode().split()
    if verify != "0" or (origin and ipaddress.ip_address(peer) != origin):
        raise CheckError("TLS verification or origin address mismatch")
    if status != "200" or version != http:
        raise CheckError(f"HTTP/{version} status {status}")
    headers = json.loads(raw_headers)
    if any(re.search(r"(?:^|,)\s*h3(?:-\d+)?\s*=", value, re.I)
           for name, values in headers.items() if name.lower() == "alt-svc" for value in values):
        raise CheckError("HTTP/3 advertised in Alt-Svc")
    if path == "/health" and json.loads(result.stdout) != {"status": "ok"}:
        raise CheckError("unexpected health response")
    return result.stdout, round(1000 * (float(handshake_end) - float(tcp)), 1)


class Report:
    def __init__(self):
        self.digests = {}
        self.failures = 0

    @contextlib.contextmanager
    def record(self, key, **row):
        row["utc"] = datetime.datetime.now(datetime.timezone.utc).isoformat()
        try:
            yield row
            if self.digests.setdefault(key, row["sha256"]) != row["sha256"]:
                raise CheckError("certificate or content differs across routes or protocols")
        except (CheckError, OSError, ValueError, subprocess.TimeoutExpired) as exc:
            self.failures += 1
            row["error"] = str(exc) if isinstance(exc, CheckError) else type(exc).__name__
        print(json.dumps(row), flush=True)


def check(origin, *, hosts=(APEX, API), port=443):
    report = Report()
    for host in hosts:
        for http, version in PROTOCOLS:
            for target in (None, origin):
                meta = dict(host=host, route="origin" if target else "normal", http=http)
                with report.record(host, tls=version.name, **meta) as row:
                    row["sha256"] = handshake(host, port, target, http, version)

                # Only accept the site's content-addressed CSS path, never arbitrary links.
                paths = ["/health", GUIDE] if host == hosts[1] else [GUIDE]
                while paths:
                    path = paths.pop()
                    with report.record(path, path=path, **meta) as row:
                        body, row["handshake_ms"] = fetch(host, path, http, target, port)
                        row["status"] = 200
                        row["sha256"] = hashlib.sha256(body).hexdigest()
                        if path == GUIDE:
                            match = STYLESHEET.search(body)
                            if not match:
                                raise CheckError("missing versioned stylesheet")
                            paths.append(match[1].decode())
                        elif path.startswith("/site-assets/") and row["sha256"][:16] != path.split(".")[1]:
                            raise CheckError("stylesheet hash mismatch")
    return report.failures


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--live", action="store_true", required=True, help="allow public HTTPS GETs")
    parser.add_argument("--origin-ip", type=ipaddress.ip_address, required=True)
    args = parser.parse_args()
    sys.exit(1 if check(args.origin_ip) else 0)
