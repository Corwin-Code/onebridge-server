"""Regression tests for paid POST containment, protocol failures and the real TLS reader."""

import http.client
import io
import json
import shutil
import socket
import ssl
import subprocess
import tempfile
import unittest
from concurrent.futures import ThreadPoolExecutor
from contextlib import redirect_stdout
from pathlib import Path
from threading import Barrier
from unittest.mock import patch

import probe_routes as probe
from fixture_transport import load_fixtures, wire_bytes
from native_protocol import ProbeError, events
from probe_budget import open_journal, reserve_case


FIXTURES = probe.HERE / "fixtures"


class QueuedResponsesTests(unittest.TestCase):
    def setUp(self):
        suite = load_fixtures(FIXTURES)[1]["responses"]
        self.model, self.replies = suite["model"], suite["replies"]

    def queued(self, kind="stream"):
        started, *rest = self.replies[kind]["events"]
        pending = {**started["response"], "status": "queued", "text": {"format": {"type": "text"}}}
        first = {**started, "response": pending}
        return [first, {"type": "response.queued", "response": first["response"]},
                {"type": "response.audio.done"}, started, *rest]

    def parse(self, frames, mark=lambda _: None):
        wire = b"".join(b"data: " + json.dumps(f).encode() + b"\r\n\r\n" for f in frames)
        wire += b": keepalive\r\n\r\ndata: [DONE]\r\n\r\n"
        chunks = (wire[i:i + 7] for i in range(0, len(wire), 7))
        return probe.parse_reply("responses", self.model, True, chunks, mark)

    def test_queued_to_running_is_one_generation(self):
        for fixture, case in (("stream", "stream"), ("cap", "output-cap"), ("tool", "tool-roundtrip")):
            with self.subTest(case=case):
                frames = self.queued(fixture)
                seen = []
                result = self.parse(frames, seen.append)
                self.assertEqual(result, self.parse(frames[3:]))
                probe.check_result(result, "responses", case, 1)
                if case == "stream":
                    self.assertEqual("".join(seen), "bridge")
                    self.assertEqual(self.parse(frames[:1] + frames[3:]), result)

    def test_reject_inconsistent_or_billable_starts(self):
        first, queued, _, second, *rest = self.queued()
        for index, change in ((0, {"status": "in_progress"}), (0, {"usage": {}}),
                              (1, {"id": "other"}), (1, {"model": "other"}), (1, {"usage": {}}),
                              (3, {"id": "other"}), (3, {"model": "other"}), (3, {"status": "queued"}),
                              (3, {"usage": {"input_tokens": 3}}), (3, {"output": [{}]})):
            with self.subTest(index=index, change=change), self.assertRaises(ProbeError):
                frames = self.queued()
                frames[index] = {**frames[index], "response": {**frames[index]["response"], **change}}
                self.parse(frames)
        for interloper in (rest[0], {"type": "response.output_item.added", "item": {"type": "message"}},
                           {"type": "response.audio.done", "delta": "x"},
                           {"type": "response.queued", "response_id": "other"},
                           {"type": "response.queued", "usage": {"output_tokens": 1}},
                           {"type": "response.in_progress"}, second):
            with self.subTest(event=interloper["type"]), self.assertRaises(ProbeError):
                self.parse([first, queued, interloper, second, *rest])

    def test_queue_transition_never_relaxes_output_cap(self):
        for fixture in ("cap", "stream"):
            with self.subTest(terminal=fixture):
                frames = self.queued(fixture)
                frames[-1]["response"]["usage"]["output_tokens"] = probe.CAPS["output-cap"] + 1
                result = self.parse(frames)
                with self.assertRaisesRegex(ProbeError, "output_exceeds_cap"):
                    probe.check_result(result, "responses", "output-cap", 1)

    def test_no_second_terminal_or_late_output(self):
        for fixture in ("stream", "cap"):
            for frames in (self.queued(fixture), self.replies[fixture]["events"]):
                for stray in (frames[-1], frames[0], {"type": "response.output_text.delta", "delta": "late"}):
                    with self.subTest(fixture=fixture, event=stray["type"]), self.assertRaises(ProbeError):
                        self.parse(frames + [stray])


class OfflineTests(unittest.TestCase):
    def capture(self, *args):
        out = io.StringIO()
        with redirect_stdout(out):
            code = probe.main(args)
        return code, [json.loads(line) for line in out.getvalue().splitlines()]

    def test_offline_and_dry_run_are_isolated_and_reproducible(self):
        with patch.object(socket, "create_connection", side_effect=AssertionError("network")), \
                patch.object(probe, "route_credentials", side_effect=AssertionError("real credential lookup")):
            code, dry = self.capture("--dry-run", "--matrix", "all")
            self.assertEqual(code, 0)
            self.assertTrue(all(row["result"] == "PLANNED" for row in dry[:-1]))
            code, actual = self.capture("--offline", "--matrix", "all")
            self.assertEqual(code, 0)
            self.assertEqual((code, actual), self.capture("--offline", "--matrix", "all"))
        self.assertEqual(len(dry), len(actual))
        self.assertEqual(len(actual[-1]["routes"]), 4)
        self.assertTrue(all(route == {"cases": 24, "passed": 24, "stub_posts": 25}
                            for route in actual[-1]["routes"].values()))
        self.assertEqual(len(actual[-1]["guard_checks"]), 11)
        self.assertTrue(all(v == "PASS" for v in actual[-1]["guard_checks"].values()))
        public = json.dumps(actual)
        for value in ("fixture-supplier-messages", "fixture-gateway-responses", "fixture-http-id",
                      "msg_fixture", "resp_fixture", "fixture-opaque", "Authorization", "x-api-key"):
            self.assertNotIn(value, public)

    def test_failed_oracle_is_nonzero(self):
        with tempfile.TemporaryDirectory() as temp:
            copied = Path(temp) / "fixtures"
            shutil.copytree(FIXTURES, copied)
            path = copied / "messages.json"
            suite = json.loads(path.read_text())
            suite["checks"]["stream"]["usage"]["input_tokens"] += 1
            path.write_text(json.dumps(suite))
            code, rows = self.capture("--offline", "--fixtures", str(copied), "--leg", "gateway",
                                      "--protocol", "messages", "--case", "stream")
            self.assertEqual((code, rows[0]["result"], rows[-1]["failures"]), (1, "FAIL", 1))

    def test_sse_byte_boundaries_and_unfinished_frame(self):
        raw = ': keepalive\r\nevent: ping\r\ndata: {"type":"ping",\r\ndata: "x":"桥"}\r\n\r\n'.encode()
        self.assertEqual(list(events(bytes([byte]) for byte in raw)), [{"type": "ping", "x": "桥"}])
        with self.assertRaisesRegex(ProbeError, "partial_frame"):
            list(events([b'data: {"type":"ping"}\n']))

    def test_native_error_oracle_and_gateway_authentication(self):
        with tempfile.TemporaryDirectory() as temp:
            copied = Path(temp) / "fixtures"
            shutil.copytree(FIXTURES, copied)
            path = copied / "cases.json"
            manifest = json.loads(path.read_text())
            for status in (402, 422, 429, 503):
                response = manifest["http_replies"][f"http-{status}"]
                response["json"] = {"code": status, "message": "private-error-marker"}
            path.write_text(json.dumps(manifest))
            code, rows = self.capture("--offline", "--fixtures", str(copied))
            self.assertEqual((code, rows[-1]["failures"]), (1, 16))
            self.assertEqual({r["observed"] for r in rows[:-1] if r["result"] == "FAIL"},
                             {"invalid_native_error"})
            self.assertNotIn("private-error-marker", json.dumps(rows))
            manifest["http_replies"]["http-402"]["content_type"] = "text/html"
            path.write_text(json.dumps(manifest))
            _, rows = self.capture("--offline", "--fixtures", str(copied))
            self.assertEqual([r["observed"] for r in rows[:-1] if r["case"] == "http-402"],
                             ["wrong_content_type"] * 4)

        schemes = set()
        post = probe.LocalStub.post

        def observe(stub, origin, path, headers, body, timing):
            schemes.add(("x-api-key" in headers, "Authorization" in headers))
            return post(stub, origin, path, headers, body, timing)

        with patch.object(probe.LocalStub, "post", observe):
            code, _ = self.capture("--offline", "--leg", "gateway", "--protocol", "messages")
        self.assertEqual(code, 0)
        self.assertEqual(schemes, {(True, False), (False, True)})

    def test_concurrent_permit_is_spent_once(self):
        budget = json.loads((FIXTURES / "budget.json").read_text())
        barrier = Barrier(2)
        with tempfile.TemporaryDirectory() as temp:
            folder = Path(temp)
            open_journal(folder).close()

            def claim(run):
                db = open_journal(folder)
                try:
                    barrier.wait(timeout=5)
                    reserve_case(db, budget, run, 2)
                    return True
                except ValueError:
                    return False
                finally:
                    db.close()

            with ThreadPoolExecutor(max_workers=2) as workers:
                self.assertEqual(sorted(workers.map(claim, ["a", "b"])), [False, True])
            db = open_journal(folder)
            try:
                self.assertEqual(db.execute("SELECT COUNT(*) FROM attempts").fetchone(), (2,))
            finally:
                db.close()

    def test_tls_chunked_transport_using_only_a_local_socket_pair(self):
        # Trust a disposable test CA only for this test. There is no resolver or network listener.
        host = "fixture.invalid"
        proto = "responses"
        _, suites = load_fixtures(FIXTURES)
        suite = suites[proto]
        with tempfile.TemporaryDirectory() as temp:
            folder = Path(temp)
            key, cert, config = [folder / s for s in ("key.pem", "cert.pem", "cert.cnf")]
            config.write_text("[req]\nprompt=no\ndistinguished_name=dn\nx509_extensions=ext\n"
                              "[dn]\nCN=fixture.invalid\n[ext]\nsubjectAltName=DNS:fixture.invalid\n"
                              "basicConstraints=critical,CA:TRUE\n")
            subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                            "-config", str(config), "-keyout", str(key), "-out", str(cert)],
                           check=True, capture_output=True)
            server_context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
            server_context.load_cert_chain(cert, key)
            client_context = ssl.create_default_context(cafile=str(cert))
            # http.client sets TCP_NODELAY before TLS. AF_UNIX has no TCP layer.
            class LocalClientSocket(socket.socket):
                def setsockopt(self, level, option, value):
                    if (level, option) != (socket.IPPROTO_TCP, socket.TCP_NODELAY):
                        super().setsockopt(level, option, value)

            local, server = socket.socketpair()
            client = LocalClientSocket(fileno=local.detach())
            client.settimeout(5)
            server.settimeout(5)

            def serve():
                with server_context.wrap_socket(server, server_side=True) as tls, tls.makefile("rb") as source:
                    self.assertEqual(source.readline(), b"POST /v1/responses HTTP/1.1\r\n")
                    headers = http.client.parse_headers(source)
                    self.assertEqual(headers["Authorization"], "Bearer synthetic-tls")
                    body = json.loads(source.read(int(headers["Content-Length"])))
                    self.assertEqual(body["max_output_tokens"], 64)
                    tls.sendall(wire_bytes(suite["replies"]["stream"]))

            def dial(address, *args):
                self.assertEqual(address, (host, 443))
                return client

            with ThreadPoolExecutor(max_workers=1) as workers, patch.object(ssl, "create_default_context", return_value=client_context), \
                    patch.object(socket, "create_connection", side_effect=dial) as spy:
                process = workers.submit(serve)
                reason, rows = probe.run_case(probe.HttpsTransport(), "https://" + host, "synthetic-tls",
                                              proto, suite["model"], "stream", "local-tls")
                process.result(timeout=8)
            self.assertEqual(spy.call_count, 1)
            self.assertEqual(reason, "ok")
            self.assertEqual(rows[0]["usage"], suite["checks"]["stream"]["usage"])
            self.assertLessEqual(rows[0]["ttfb_ms"], rows[0]["ttft_ms"])


if __name__ == "__main__":
    unittest.main()
