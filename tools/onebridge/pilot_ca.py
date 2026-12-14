"""Zero-network CA rehearsal. No transport, credentials or live defaults."""

import hashlib
import json
import sqlite3
from contextlib import closing
from copy import deepcopy

from fixture_transport import load_fixtures
from native_protocol import ProbeError, check_result, parse_reply, request_body, require

# The compatible Messages fixture is not evidence of a particular model.
LANES = (("supplier", "codex_cli", "responses"), ("gateway", "codex_cli", "responses"),
         ("gateway", "workbuddy", "chat"), ("supplier", "compatibility", "messages"),
         ("gateway", "compatibility", "messages"))
STEPS = ("stream", "cap", "tool", "result", "cold", "warm")


def reserve(db, attempt, lane, units, limit, posts, total, expires, now):
    """Reserve a full, non-refundable slot before a direct fixture POST."""
    require(all(type(v) is int and v > 0 for v in (units, limit, posts, total, expires, now)))
    require(now < expires and units <= limit, "expired_or_over_cap")
    with db:
        db.execute("BEGIN IMMEDIATE")
        db.execute("CREATE TABLE IF NOT EXISTS attempts(id TEXT PRIMARY KEY, lane TEXT, units INTEGER)")
        count, spent = db.execute("SELECT count(*),coalesce(sum(units),0) FROM attempts WHERE lane=?",
                                  (lane,)).fetchone()
        require(count < posts and spent + units <= posts * limit, "lane_exhausted")
        require(db.execute("SELECT coalesce(sum(units),0) FROM attempts").fetchone()[0] + units <= total,
                "campaign_exhausted")
        db.execute("INSERT INTO attempts VALUES (?,?,?)", (attempt, lane, units))


def check_chat(chunks, model, native, step):
    """Verify the Chat stream independently of the native Responses receipt."""
    chunks = list(chunks)
    require(chunks and chunks[-1] == b"data: [DONE]\n\n", "missing_done")
    finish, usage, call, arguments, text = None, None, "", "", ""
    for raw in chunks[:-1]:
        require(raw.startswith(b"data: ") and raw.endswith(b"\n\n") and usage is None)
        row = json.loads(raw[6:])
        require(row.get("model") == model and row.get("object") == "chat.completion.chunk")
        if not row["choices"]:
            require(finish is not None)
            usage = row["usage"]
            continue
        require(len(row["choices"]) == 1 and finish is None)
        choice = row["choices"][0]
        require(choice["index"] == 0)
        finish = choice.get("finish_reason")
        delta = choice["delta"]
        text += delta.get("content", "")
        for item in delta.get("tool_calls", []):
            require(item["index"] == 0)
            if item.get("id"):
                require(not call and item["function"]["name"] == "echo_value")
                call = item["id"]
            require(call)
            arguments += item["function"].get("arguments", "")
    require(finish == {"tool": "tool_calls", "cap": "length"}.get(step, "stop"), "wrong_finish")
    if step == "tool":
        require(call == native.call_id and json.loads(arguments) == {"value": "bridge"}, "wrong_tool")
    else:
        require(not call and (step == "cap" or text == "bridge"))
    require(usage is not None and usage["prompt_tokens"] == native.usage["input_tokens"]
            and usage["completion_tokens"] == native.usage["output_tokens"]
            and usage["prompt_tokens_details"]["cached_tokens"] == native.usage["cache_read_tokens"],
            "usage_mismatch")


def chat_fixture(step, model, native):
    def record(choices, usage=None):
        return b"data: " + json.dumps(dict(object="chat.completion.chunk", model=model,
                                             choices=choices, usage=usage)).encode() + b"\n\n"

    def delta(content, reason=None):
        return record([dict(index=0, delta=content, finish_reason=reason)])

    if step == "tool":
        yield delta({"tool_calls": [{"index": 0, "id": native.call_id,
                                     "function": {"name": "echo_value", "arguments": '{"value":'}}]})
        yield delta({"tool_calls": [{"index": 0, "function": {"arguments": '"bridge"}'}}]})
    elif step != "cap":
        yield delta({"content": "bridge"})
    yield delta({}, {"tool": "tool_calls", "cap": "length"}.get(step, "stop"))
    yield record([], {"prompt_tokens": native.usage["input_tokens"],
                      "completion_tokens": native.usage["output_tokens"],
                      "prompt_tokens_details": {"cached_tokens": native.usage["cache_read_tokens"]}})
    yield b"data: [DONE]\n\n"


def native_fixture(suite, proto, step):
    events = deepcopy(suite["replies"][step if step in ("cap", "tool") else "stream"]["events"])
    if step in ("cold", "warm"):
        reads = 0 if step == "cold" else 4
        if proto == "responses":
            events[-1]["response"]["usage"]["input_tokens_details"]["cached_tokens"] = reads
        else:
            events[0]["message"]["usage"]["cache_read_input_tokens"] = reads
    data = b"".join(b"data: " + json.dumps(event).encode() + b"\n\n" for event in events)
    return parse_reply(proto, suite["model"], True, [data[:13], data[13:]], lambda _: None)


def exercise(db, lane, suite, proto, entry):
    model = suite["model"]
    tool_reply, cold = None, None
    for step in STEPS:
        case = {"cap": "output-cap", "tool": "tool-roundtrip", "result": "tool-roundtrip"}.get(step, "stream")
        body = request_body(proto, model, case, tool_reply if step == "result" else None)
        cap_key = "max_tokens" if proto == "messages" else "max_output_tokens"
        if case == "tool-roundtrip":
            body[cap_key] = 4096
        if step == "result":
            require(tool_reply.call_id in json.dumps(body))
        if step in ("cold", "warm"):
            field = "messages" if proto == "messages" else "input"
            body[field][0]["content"] = "bridge " * 1200 + body[field][0]["content"]
        payload = json.dumps(body, sort_keys=True).encode()
        fingerprint = hashlib.sha256(lane.encode() + payload).digest()
        reserve(db, lane + "/" + step, lane, 1, 1, len(STEPS), len(LANES) * len(STEPS), 2, 1)
        result = native_fixture(suite, proto, step)
        require(result.usage["output_tokens"] <= body[cap_key], "cap_exceeded")
        check_result(result, proto, case, 2 if step == "result" else 1)
        if step == "tool":
            tool_reply = result
        if step == "cold":
            require(result.usage["cache_read_tokens"] == 0)
            cold = fingerprint
        if step == "warm":
            require(fingerprint == cold and result.usage["cache_read_tokens"] > 0, "cache_not_verified")
        if entry == "chat":
            check_chat(chat_fixture(step, model, result), model, result, step)


def rehearse(args, emit):
    if args.live or args.budget_file or args.max_requests is not None or args.leg or args.protocol or args.case:
        raise ValueError("CA accepts only an offline rehearsal")
    _, suites = load_fixtures(args.fixtures)
    errors = 0
    with closing(sqlite3.connect(":memory:")) as db:
        for leg, tool, entry in LANES:
            proto = "responses" if entry == "chat" else entry
            result = "PLANNED"
            if args.offline:
                try:
                    exercise(db, leg + "/" + tool, suites[proto], proto, entry)
                    result = "PASS"
                except (ProbeError, ValueError, TypeError, KeyError, IndexError, sqlite3.Error):
                    errors += 1
                    result = "FAIL"
            emit(leg=leg, tool=tool, entry=entry, metered=proto, steps=STEPS, result=result)
    emit(location="us-ca", mode="offline" if args.offline else "dry-run", failures=errors,
         planned_posts=len(LANES) * len(STEPS), external_posts=0, live="NOT_RUN")
    return int(bool(errors))
