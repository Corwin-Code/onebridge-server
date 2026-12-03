"""Local HTTP stub. Fixtures cross the real http.client chunk decoder without opening a socket."""

import http.client
import io
import json
import tempfile
from argparse import Namespace
from contextlib import contextmanager
from datetime import datetime, timezone
from pathlib import Path

from native_protocol import CAPS, CASES
from probe_budget import check_budget, open_journal, origin_only, reserve_case, route_credentials


def verify(condition, message):
    if not condition:
        raise ValueError("fixture: " + message)


def load_fixtures(folder):
    folder = Path(folder)
    manifest = json.loads((folder / "cases.json").read_text(encoding="utf-8"))
    suites = {}
    names = set()
    for case in manifest["cases"]:
        name, exercise = case["name"], case["exercise"]
        verify(name not in names and exercise in CASES, "duplicate or unknown case")
        names.add(name)
        verify(1 <= len(case["replies"]) <= CASES[exercise] and case["expect"], "exchange count")
    verify(set(CASES) <= names, "missing positive case")
    for protocol in ("messages", "responses"):
        suite = json.loads((folder / (protocol + ".json")).read_text(encoding="utf-8"))
        shared = {name: {"json": suite["http_error"], **reply}
                  for name, reply in manifest["http_replies"].items()}
        suite["replies"] = {**shared, **suite["replies"]}
        for case in manifest["cases"]:
            for name in case["replies"]:
                verify(name in suite["replies"], "missing " + protocol + "/" + name)
        suites[protocol] = suite
    return manifest["cases"], suites


def wire_bytes(reply):
    status = reply.get("status", 200)
    if "events" in reply or "tail" in reply:
        # Deliberately exercise CRLF, UTF-8 split across HTTP chunks, comments and multiline data.
        lines = [": fixture keepalive 桥", ""]
        for event in reply.get("events", []):
            lines.append("event: " + event["type"])
            for part in json.dumps(event, indent=1, ensure_ascii=False).splitlines():
                lines.append("data: " + part)
            lines.append("")
        body = ("\r\n".join(lines) + "\r\n" + reply.get("tail", "")).encode()
        media = "text/event-stream"
    else:
        body = json.dumps(reply.get("json")).encode()
        media = "application/json"
    media = reply.get("content_type", media)
    headers = (f"HTTP/1.1 {status} Fixture\r\nContent-Type: {media}\r\n"
               "Transfer-Encoding: chunked\r\nX-Request-Id: fixture-http-id\r\n")
    if status == 307:
        headers += "Location: https://unused.invalid/v1/responses\r\n"
    wire = bytearray((headers + "\r\n").encode())
    for start in range(0, len(body), 7):
        chunk = body[start:start + 7]
        wire.extend(f"{len(chunk):x}\r\n".encode() + chunk + b"\r\n")
    wire.extend(b"0\r\n\r\n")
    return bytes(wire)


class BufferSocket:
    def __init__(self, data):
        self.data = data

    def makefile(self, mode):
        return io.BytesIO(self.data)


class LocalStub:
    def __init__(self, leg, protocol, suite, case):
        self.leg = leg
        self.protocol = protocol
        self.suite = suite
        self.case = case
        self.sent = 0

    @contextmanager
    def post(self, origin, path, headers, body, timing):
        proto, exercise = self.protocol, self.case["exercise"]
        self.sent += 1
        verify(self.sent <= len(self.case["replies"]), "unexpected POST")
        verify(origin == f"https://{self.leg}-{proto}.invalid" and path == "/v1/" + proto, "wrong destination")
        key = f"fixture-{self.leg}-{proto}"
        if proto == "messages":
            verify(headers.get("anthropic-version") == "2023-06-01", "missing Messages version")
        expect_bearer = proto == "responses" or (
            self.leg == "gateway" and self.case.get("gateway_messages_auth") == "bearer")
        if not expect_bearer:
            verify(headers.get("x-api-key") == key and "Authorization" not in headers, "wrong Messages credential")
        else:
            verify(headers.get("Authorization") == "Bearer " + key and "x-api-key" not in headers,
                   "wrong bearer credential")
        verify(body["model"] == self.suite["model"] and body["stream"] == (exercise != "text"), "model/stream")
        cap = body.get("max_tokens" if proto == "messages" else "max_output_tokens")
        verify(cap == CAPS[exercise] and key not in json.dumps(body), "outbound cap/credential")
        if exercise == "tool-roundtrip":
            verify(body["tools"][0]["name"] == "echo_value", "tool definition")
            if self.sent == 1:
                verify(body["tool_choice"]["name"] == "echo_value", "forced tool")
            elif proto == "messages":
                assistant, user = body["messages"][-2:]
                expected = self.suite["call_id"]
                verify(assistant["role"] == "assistant" and assistant["content"][0]["id"] == expected
                       and user == {"role": "user", "content": [
                           {"type": "tool_result", "tool_use_id": expected, "content": "bridge"}]}, "tool_result")
            else:
                inputs = body["input"]
                verify(len(inputs) == 4 and inputs[1] == self.suite["reasoning_item"]
                       and inputs[2]["call_id"] == self.suite["call_id"] and inputs[3] == {
                           "type": "function_call_output", "call_id": self.suite["call_id"], "output": "bridge"
                       }, "explicit Responses continuation")
        name = self.case["replies"][self.sent - 1]
        reply = self.suite["replies"][name]
        with http.client.HTTPResponse(BufferSocket(wire_bytes(reply))) as response:
            timing.first_byte()
            response.begin()
            yield response


def guard_results(folder):
    """Exercise the live preflight and its on-disk journal using only published fixture values."""
    budget = json.loads((Path(folder) / "budget.json").read_text(encoding="utf-8"))
    now = datetime(2025, 1, 1, tzinfo=timezone.utc)
    args = Namespace(leg="supplier", protocol="messages", case="tool-roundtrip", max_requests=2)
    origin, _ = check_budget(budget, args, now)
    prefix = "OB_SUPPLIER_MESSAGES"
    env = {prefix + "_ORIGIN": origin, prefix + "_MODEL": budget["model"], prefix + "_KEY": "fixture-supplier-messages"}

    def rejected(fn, *params):
        try:
            fn(*params)
        except ValueError:
            return True
        return False

    yield "approved-pair", route_credentials(args, budget, origin, env) == "fixture-supplier-messages"
    yield "wrong-key", rejected(route_credentials, args, budget, origin, {**env, prefix + "_KEY": "fixture-gateway"})
    yield "wrong-host", rejected(route_credentials, args, budget, origin, {**env, prefix + "_ORIGIN": "https://other.invalid"})
    yield "wrong-leg", rejected(check_budget, {**budget, "leg": "gateway"}, args, now)
    yield "origin-has-path", rejected(origin_only, origin + "/v1")
    yield "expired", rejected(check_budget, budget, args, datetime(2025, 1, 3, tzinfo=timezone.utc))
    yield "two-turn-count", rejected(check_budget, {**budget, "max_requests": 1}, args, now)
    yield "two-turn-cost", rejected(check_budget, {**budget, "total_units": budget["per_request_units"]}, args, now)
    with tempfile.TemporaryDirectory(prefix="ob-probe-fixture-") as temp:
        folder = Path(temp)
        db = open_journal(folder)
        try:
            reserve_case(db, budget, "synthetic-run", 2)
            yield "preallocated-posts", db.execute("SELECT COUNT(*) FROM attempts").fetchone()[0] == 2
            # Simulate losing the reply after the first POST. Restart with a separate connection.
            db.execute("UPDATE attempts SET status='sending' WHERE id='synthetic-run-1'")
        finally:
            db.close()
        db = open_journal(folder)
        try:
            yield "restart-keeps-budget", rejected(reserve_case, db, budget, "restarted", 1)
            yield "immutable-authorization", rejected(reserve_case, db, {**budget, "max_requests": 20}, "changed", 1)
        finally:
            db.close()
