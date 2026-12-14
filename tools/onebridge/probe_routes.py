#!/usr/bin/env python3
"""OneBridge PR 1 route acceptance. No arguments plans the matrix without network or credentials."""

import argparse
import hashlib
import http.client
import io
import json
import os
import re
import signal
import sqlite3
import ssl
import sys
import time
import uuid
from contextlib import contextmanager, nullcontext
from datetime import datetime, timezone
from pathlib import Path
from urllib.parse import urlsplit

from fixture_transport import LocalStub, guard_results, load_fixtures, verify
from probe_budget import LABEL, auth_scheme, check_budget, configuration, digest, open_journal, reserve_case, route_credentials
from native_protocol import CAPS, CASES, ProbeError, check_result, parse_reply, request_body

HERE = Path(__file__).resolve().parent
OAS = HERE.parents[1] / "contracts/onebridge/v1/openapi.json"
SPEC_SHA = "a09daac48c63998fb9013c06ee2eef4f6c8297aab679a44102265fa9116a961b"
LEGS = ("supplier", "gateway")
PROTOCOLS = ("messages", "responses")
ONE_MIB = 1024 * 1024


def emit(**row):
    print(json.dumps(row, ensure_ascii=False, allow_nan=False), flush=True)


def public_ref(value):
    return digest(value)[:24] if value else None


class Timings:
    def __init__(self, offline):
        self.offline = offline
        self.start = time.monotonic()
        self.ttfb = self.ttft = None

    def first_byte(self):
        if self.ttfb is None:
            self.ttfb = 1 if self.offline else int((time.monotonic() - self.start) * 1000)

    def text(self, delta):
        if not isinstance(delta, str):
            raise ProbeError("invalid_protocol")
        if delta.strip() and self.ttft is None:
            self.ttft = 2 if self.offline else int((time.monotonic() - self.start) * 1000)


class TimedSocket:
    """Timestamp the first decrypted HTTP byte, before parsing the status line or SSE."""
    def __init__(self, sock, timing):
        self.sock = sock
        self.timing = timing

    def makefile(self, mode):
        sock, timing = self.sock, self.timing

        class Raw(io.RawIOBase):
            def readable(self):
                return True

            def readinto(self, buffer):
                sock.settimeout(15 if timing.ttfb is None else 10)
                size = sock.recv_into(buffer)
                if size:
                    timing.first_byte()
                return size

        return io.BufferedReader(Raw())


class HttpsTransport:
    @contextmanager
    def post(self, origin, path, headers, body, timing):
        target = urlsplit(origin)
        conn = http.client.HTTPSConnection(target.hostname, target.port, timeout=8,
                                           context=ssl.create_default_context())
        try:
            conn.connect()
            conn.request("POST", path, json.dumps(body).encode(), headers)
            with http.client.HTTPResponse(TimedSocket(conn.sock, timing)) as reply:
                reply.begin()
                yield reply
        finally:
            conn.close()


def limited_chunks(reply):
    total = 0
    while True:
        chunk = reply.read1(4096)
        if not chunk:
            break
        total += len(chunk)
        if total > ONE_MIB:
            raise ProbeError("response_too_large")
        yield chunk


def check_error_response(reply, protocol, media):
    if media != "application/json":
        raise ProbeError("wrong_content_type")
    try:
        payload = json.loads(b"".join(limited_chunks(reply)))
    except (ValueError, UnicodeError, RecursionError):
        raise ProbeError("invalid_native_error") from None
    if not isinstance(payload, dict):
        raise ProbeError("invalid_native_error")
    error = payload.get("error")
    if not isinstance(error, dict) or not isinstance(error.get("message"), str):
        raise ProbeError("invalid_native_error")
    for fields, names in ((payload, ("type", "request_id")), (error, ("type", "reason"))):
        if any(name in fields and not isinstance(fields[name], str) for name in names):
            raise ProbeError("invalid_native_error")
    if error.get("code") is not None and not isinstance(error["code"], str):
        raise ProbeError("invalid_native_error")
    if protocol == "messages" and payload.get("type", "error") != "error":
        raise ProbeError("invalid_native_error")


@contextmanager
def case_deadline(seconds):
    # The live runner executes on the SG Linux node, including a hard stop during DNS/headers.
    def expire(signum, frame):
        raise TimeoutError()
    old = signal.signal(signal.SIGALRM, expire)
    signal.setitimer(signal.ITIMER_REAL, seconds)
    try:
        yield
    finally:
        signal.setitimer(signal.ITIMER_REAL, 0)
        signal.signal(signal.SIGALRM, old)


def post_attempt(transport, origin, key, protocol, scheme, case, turn, body, attempt_id, row, private):
    timing = Timings(isinstance(transport, LocalStub))
    headers = {"Content-Type": "application/json", "Accept": "text/event-stream" if body["stream"] else "application/json",
               "X-Client-Request-Id": attempt_id}
    if protocol == "messages":
        headers["anthropic-version"] = "2023-06-01"
    if scheme == "bearer":
        headers["Authorization"] = "Bearer " + key
    else:
        headers["x-api-key"] = key
    try:
        with transport.post(origin, "/v1/" + protocol, headers, body, timing) as reply:
            row["http_status"] = reply.status
            for header in ("x-request-id", "request-id", "x-upstream-request-id"):
                value = reply.getheader(header)
                if value and LABEL.fullmatch(value) and key not in value:
                    private[header] = value
            if 300 <= reply.status < 400:
                raise ProbeError("redirect_refused")
            media = reply.getheader("Content-Type", "").split(";")[0].strip().lower()
            if reply.status != 200:
                check_error_response(reply, protocol, media)
                raise ProbeError(f"http_{reply.status}")
            if media != ("text/event-stream" if body["stream"] else "application/json"):
                raise ProbeError("wrong_content_type")
            native = parse_reply(protocol, body["model"], body["stream"], limited_chunks(reply), timing.text)
            if LABEL.fullmatch(native.object_id) and key not in native.object_id:
                private["object_id"] = native.object_id
            row.update(terminal_event=native.terminal, stop_reason=native.stop if native.stop in
                       ("end_turn", "tool_use", "max_tokens", "completed", "max_output_tokens",
                        "content_filter") else None, usage=native.usage)
            check_result(native, protocol, case, turn)
            return native
    except ProbeError as exc:
        if exc.terminal:
            row["terminal_event"] = exc.terminal
        raise
    except (OSError, http.client.HTTPException):
        raise ProbeError("transport_unknown") from None
    except (KeyError, TypeError, IndexError, AttributeError):
        raise ProbeError("invalid_protocol") from None
    finally:
        elapsed = 3 if timing.offline else int((time.monotonic() - timing.start) * 1000)
        row.update(ttfb_ms=timing.ttfb, ttft_ms=timing.ttft, elapsed_ms=elapsed,
                   id_refs={k: public_ref(v) for k, v in private.items()})


def run_case(transport, origin, key, protocol, model, exercise, run_id, db=None, expires=None, scheme=None):
    rows, previous, reason = [], None, "ok"
    deadline = time.monotonic() + 90
    scheme = scheme or auth_scheme(protocol, {})
    for turn in range(1, CASES[exercise] + 1):
        if expires and datetime.now(timezone.utc) >= expires:
            reason = "budget_expired"
            break
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            reason = "transport_unknown"
            break
        body = request_body(protocol, model, exercise, previous)
        identifier = f"{run_id}-{turn}"
        row = {"attempt_ref": public_ref(identifier), "sent_output_cap": CAPS[exercise], "effective_out_cap": None,
               "http_status": None, "terminal_event": None, "usage": None, "charge_amount": None,
               "charge_state": "pending_evidence" if db is not None else "synthetic"}
        private = {}
        if db is not None:
            db.execute("UPDATE attempts SET status='sending' WHERE id=?", (identifier,))
        rows.append(row)
        try:
            limit = case_deadline(remaining) if db is not None else nullcontext()
            with limit:
                previous = post_attempt(transport, origin, key, protocol, scheme, exercise, turn, body, identifier, row, private)
        except ProbeError as exc:
            reason = str(exc)
        except TimeoutError:
            reason = "transport_unknown"
        row["observation"] = reason
        if db is not None:
            db.execute("UPDATE attempts SET status=?, evidence=? WHERE id=?",
                       (reason, json.dumps(private), identifier))
        if reason != "ok":
            break
    return reason, rows


def selected(args):
    return [(leg, proto) for leg in LEGS for proto in PROTOCOLS
            if args.leg in (None, leg) and args.protocol in (None, proto)]


def verify_local(case, suite, proto, observed, rows):
    expected = case["expect"]
    if isinstance(expected, dict):
        expected = expected[proto]
    verify(observed == expected and len(rows) == len(case["replies"]), "unexpected observation or POST count")
    for name, row in zip(case["replies"], rows):
        if name in suite["checks"] and row["observation"] == "ok":
            check = suite["checks"][name]
            verify(row["usage"] == check["usage"] and row["terminal_event"] == check["terminal"],
                   "usage or terminal event")
            verify(row["ttfb_ms"] is not None and (row["ttft_ms"] is not None) == check["text_delta"], "TTFB/TTFT")


def local(args):
    cases, suites = load_fixtures(args.fixtures)
    if args.case:
        cases = [c for c in cases if c["name"] == args.case]
    totals = {}
    failures = 0
    mode = "offline" if args.offline else "dry-run"
    for leg, proto in selected(args):
        suite = suites[proto]
        passed = attempts = 0
        for case in cases:
            name, exercise = case["name"], case["exercise"]
            common = dict(mode=mode, leg=leg, protocol=proto, case=name, path="/v1/" + proto)
            if not args.offline:
                emit(**common, result="PLANNED", expected_stub_posts=len(case["replies"]),
                     max_case_posts=CASES[exercise], sent_output_cap=CAPS[exercise])
                continue
            stub = LocalStub(leg, proto, suite, case)
            run_id = f"local-{leg}-{proto}-{name}"
            reason, rows = "fixture_mismatch", []
            try:
                reason, rows = run_case(stub, f"https://{leg}-{proto}.invalid", f"fixture-{leg}-{proto}",
                                        proto, suite["model"], exercise, run_id,
                                        scheme=case.get("gateway_messages_auth") if (leg, proto) == ("gateway", "messages") else None)
                verify_local(case, suite, proto, reason, rows)
                result = "PASS"
                passed += 1
            except (ValueError, KeyError, TypeError, IndexError):
                result = "FAIL"
                failures += 1
            attempts += stub.sent
            emit(**common, run_id=run_id, result=result, observed=reason, attempts=rows)
        totals[leg + "/" + proto] = {"cases": len(cases), "passed": passed, "stub_posts": attempts}
    guards = {}
    if args.offline:
        for name, passed in guard_results(args.fixtures):
            guards[name] = "PASS" if passed else "FAIL"
            failures += int(not passed)
    emit(mode=mode, type="matrix", routes=totals, guard_checks=guards, failures=failures, live="NOT_RUN")
    return int(bool(failures))


def live(args):
    configuration(args.leg and args.protocol and args.case and args.location == "sg" and
                  args.budget_file and args.max_requests, "live requires an explicit SG route, case and budget")
    budget = json.loads(args.budget_file.read_text(encoding="utf-8"))
    started = datetime.now(timezone.utc)
    origin, expires = check_budget(budget, args, started)
    key = route_credentials(args, budget, origin, os.environ)
    run_id = str(uuid.uuid4())
    db = open_journal(args.budget_file.resolve().parent)
    try:
        reserve_case(db, budget, run_id, CASES[args.case])
        reason, rows = run_case(HttpsTransport(), origin, key, args.protocol, budget["model"], args.case,
                                run_id, db, expires, scheme=auth_scheme(args.protocol, budget))
    finally:
        db.close()
    pending = reason in ("ok", "transport_unknown", "early_eof", "partial_frame", "budget_expired")
    emit(mode="live", result="BLOCKED" if pending else "FAIL", run_id=run_id, leg=args.leg,
         protocol_result="PASS" if reason == "ok" else ("UNKNOWN" if pending else "FAIL"),
         protocol=args.protocol, case=args.case, origin=origin, path="/v1/" + args.protocol,
         started_at=started.isoformat(), completed_at=datetime.now(timezone.utc).isoformat(), cli_version=None,
         contract_sha256=SPEC_SHA, group=budget["group"], model=budget["model"], charge_unit=budget["charge_unit"],
         reserved_case_units=str(CASES[args.case] * budget["per_request_units"]),
         unit_scale=budget["unit_scale"], sg_egress_ref=budget["sg_egress_ref"], tariff_version=budget["tariff_version"],
         observed=reason, reason="reconciliation_required" if reason == "ok" else reason, attempts=rows)
    return 3 if pending else 1


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    for option in ("--dry-run", "--offline", "--live"):
        mode.add_argument(option, action="store_true")
    parser.add_argument("--matrix", choices=["all"])
    parser.add_argument("--fixtures", type=Path, default=HERE / "fixtures")
    parser.add_argument("--leg", choices=LEGS)
    parser.add_argument("--protocol", choices=PROTOCOLS)
    parser.add_argument("--case", choices=CASES)
    parser.add_argument("--from", dest="location", choices=["sg", "us-ca"])
    parser.add_argument("--max-requests", type=int)
    parser.add_argument("--budget-file", type=Path)
    args = parser.parse_args(argv)
    try:
        configuration(hashlib.sha256(OAS.read_bytes()).hexdigest() == SPEC_SHA, "unexpected OpenAPI digest")
        if args.location == "us-ca":
            from pilot_ca import rehearse
            return rehearse(args, emit)
        if args.matrix and (args.leg or args.protocol or args.live):
            raise ValueError("use matrix or a selected route")
        if args.live:
            return live(args)
        configuration(not (args.location or args.budget_file or args.max_requests is not None), "live-only options")
        return local(args)
    except (ValueError, OSError, KeyError, TypeError, AttributeError, IndexError, sqlite3.Error, OverflowError) as exc:
        # Never echo untrusted input, raw server errors, environment values or SQL.
        reason = str(exc) if type(exc) is ValueError and re.fullmatch(r"[A-Za-z0-9 :/_-]{1,95}", str(exc)) else "invalid_configuration_or_io"
        emit(mode="live" if args.live else ("offline" if args.offline else "dry-run"),
             result="BLOCKED", reason=reason)
        return 2


if __name__ == "__main__":
    sys.exit(main())
