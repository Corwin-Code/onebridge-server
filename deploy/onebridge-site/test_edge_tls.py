"""Offline Caddy policy and TLS checks. Only loopback listeners and a disposable certificate."""
import contextlib
import hashlib
import io
import ipaddress
import json
import os
import socket
import ssl
import subprocess
import sys
import tempfile
import time
import unittest
from pathlib import Path
from unittest.mock import patch

import verify_tls

CADDYFILE = Path(__file__).with_name("Caddyfile")
LOOPBACK = ipaddress.ip_address("127.0.0.1")


def free_port():
    with socket.socket() as sock:
        sock.bind((str(LOOPBACK), 0))
        return sock.getsockname()[1]


class EdgeTLS(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        adapted = subprocess.check_output(
            ["caddy", "adapt", "--validate", "--adapter", "caddyfile", "--config", CADDYFILE])
        cls.servers = json.loads(adapted)["apps"]["http"]["servers"]

    def test_listener_protocols(self):
        listeners = {addr: server for server in self.servers.values() for addr in server["listen"]}
        self.assertEqual(set(listeners), {":80", ":443"})
        self.assertEqual(listeners[":80"].get("protocols"), ["h1"])
        self.assertEqual(listeners[":443"].get("protocols"), ["h1", "h2"])
        self.assertIn("session_id", listeners[":443"]["expected_underscore_headers"])

    def test_https(self):
        with tempfile.TemporaryDirectory(prefix="onebridge-tls-") as folder:
            root = Path(folder)
            cert, key = root / "cert.pem", root / "key.pem"
            subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                            "-subj", "/CN=localhost", "-addext", "subjectAltName=DNS:localhost,DNS:api.localhost",
                            "-keyout", key, "-out", cert], check=True, stderr=subprocess.PIPE)
            css = b"body{color:black}"
            name = f"landing.{hashlib.sha256(css).hexdigest()[:16]}.css"
            (root / "site-assets").mkdir()
            (root / "site-assets" / name).write_bytes(css)
            (root / "guide.html").write_text(f'<link href="/site-assets/{name}">')

            # Reuse the actual HTTPS routes and protocol settings. No ACME, admin API or trust install.
            port, backend = free_port(), free_port()
            while backend == port:
                backend = free_port()
            server = next(s for s in self.servers.values() if ":443" in s["listen"])
            local = json.loads(json.dumps(server).replace("onebridge.site", "localhost")
                               .replace("/srv/onebridge/current", folder)
                               .replace("app:8080", f"127.0.0.1:{backend}"))
            local.update(listen=[f"127.0.0.1:{port}"], automatic_https={"disable": True},
                         tls_connection_policies=[{}])
            stub = {"listen": [f"127.0.0.1:{backend}"], "protocols": ["h1"],
                    "routes": [{"match": [{"path": ["/health"]}],
                                "handle": [{"handler": "static_response", "body": '{"status":"ok"}'}]}]}
            config = {"admin": {"disabled": True}, "apps": {
                "http": {"servers": {"site": local, "stub": stub}},
                "tls": {"certificates": {"load_files": [{"certificate": str(cert), "key": str(key)}]}}}}
            fixture = root / "edge.json"
            fixture.write_text(json.dumps(config))
            env = dict(os.environ, HOME=folder, XDG_DATA_HOME=folder, XDG_CONFIG_HOME=folder)
            service = subprocess.Popen(["caddy", "run", "--config", fixture], env=env)
            try:
                for _ in range(100):
                    self.assertIsNone(service.poll(), "Caddy stopped")
                    try:
                        with socket.create_connection((str(LOOPBACK), port), timeout=0.2):
                            break
                    except OSError:
                        time.sleep(0.05)
                else:
                    self.fail("Caddy did not start")
                report = io.StringIO()
                resolve = socket.getaddrinfo

                def local_dns(host, *args, **kwargs):
                    self.assertIn(host, {"localhost", "api.localhost", "127.0.0.1"})
                    return resolve("127.0.0.1", *args, **kwargs)

                with patch.dict(os.environ, CURL_CA_BUNDLE=str(cert), SSL_CERT_FILE=str(cert)), \
                        patch("socket.getaddrinfo", local_dns), \
                        contextlib.redirect_stdout(report):
                    failures = verify_tls.check(LOOPBACK, hosts=("localhost", "api.localhost"), port=port)
                    with self.assertRaises(ssl.SSLError):
                        verify_tls.handshake("wrong.localhost", port, LOOPBACK, "2", ssl.TLSVersion.TLSv1_3)
                # Outside the test-only trust context the ephemeral certificate must fail.
                with self.assertRaises(ssl.SSLCertVerificationError):
                    verify_tls.handshake("localhost", port, LOOPBACK, "2", ssl.TLSVersion.TLSv1_3)
                self.assertEqual(failures, 0, report.getvalue())
                rows = [json.loads(line) for line in report.getvalue().splitlines()]
                self.assertEqual(len(rows), 28)
                self.assertEqual(sum("tls" in r for r in rows), 8)
                self.assertEqual(sum(r.get("status") == 200 for r in rows), 20)
                self.assertEqual({r["route"] for r in rows}, {"normal", "origin"})
                self.assertEqual({r["http"] for r in rows}, {"1.1", "2"})
            finally:
                service.terminate()
                service.wait(timeout=10)

    def test_reject_regressions(self):
        for status, version, peer, alt in [
            (200, "2", "127.0.0.1", ['h2=":443"', 'h2=":443", H3=":443"; ma=30']),
            (200, "2", "127.0.0.1", ['h3-29=":443"']),
            (200, "1.1", "127.0.0.1", []),
            (200, "2", "127.0.0.2", []),
            (302, "2", "127.0.0.1", []),
        ]:
            meta = f"{status} {version} 0 {peer} 0.01 0.02\n" + json.dumps({"alt-svc": alt})
            response = subprocess.CompletedProcess([], 0, b"body", meta.encode())
            with self.subTest(meta=meta), patch("subprocess.run", return_value=response):
                with self.assertRaises(verify_tls.CheckError):
                    verify_tls.fetch("localhost", verify_tls.GUIDE, "2", LOOPBACK, 443)

    def test_connection_failure(self):
        failure = subprocess.CompletedProcess([], 35, b"", b"SSL_ERROR_SYSCALL")
        for origin in (None, LOOPBACK):
            with patch("subprocess.run", return_value=failure) as call:
                with self.assertRaisesRegex(verify_tls.CheckError, "curl 35 SSL_ERROR_SYSCALL"):
                    verify_tls.fetch("localhost", verify_tls.GUIDE, "2", origin, 443)
            call.assert_called_once()
            command = call.call_args.args[0]
            self.assertEqual("--resolve" in command, origin is not None)
            self.assertEqual(command[-1], "https://localhost:443/guide?lang=zh")

    def test_mismatches_are_reported_and_do_not_hide_other_results(self):
        log = io.StringIO()
        report = verify_tls.Report()
        with contextlib.redirect_stdout(log):
            for route, digest in (("normal", "a"), ("origin", "b")):
                with report.record("localhost", route=route) as row:
                    row["sha256"] = digest
            with report.record("localhost", route="origin"):
                raise verify_tls.CheckError("curl 35 SSL_ERROR_SYSCALL")
        rows = [json.loads(line) for line in log.getvalue().splitlines()]
        self.assertEqual(report.failures, 2)
        self.assertNotIn("error", rows[0])
        self.assertIn("differs", rows[1]["error"])
        self.assertIn("curl 35", rows[2]["error"])

    def test_live_requires_explicit_opt_in_and_address(self):
        script = Path(verify_tls.__file__)
        for partial in ([], ["--live"], ["--origin-ip", "127.0.0.1"], ["--live", "--origin-ip", "bad"]):
            result = subprocess.run([sys.executable, "-B", script, *partial], capture_output=True)
            self.assertEqual(result.returncode, 2)


if __name__ == "__main__":
    unittest.main()
