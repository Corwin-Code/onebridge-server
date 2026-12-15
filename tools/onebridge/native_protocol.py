"""Small, deliberately native Messages / Responses acceptance cases."""

import json
from dataclasses import dataclass, field


class ProbeError(Exception):
    """A fixed, public reason code, never a response body."""

    def __init__(self, reason, terminal=None):
        super().__init__(reason)
        self.terminal = terminal


def require(condition, reason="invalid_protocol"):
    if not condition:
        raise ProbeError(reason)


def decode(data):
    try:
        return json.loads(data)
    except (ValueError, UnicodeError, RecursionError):
        raise ProbeError("invalid_json") from None


CASES = {"text": 1, "stream": 1, "tool-roundtrip": 2, "output-cap": 1}
CAPS = {"text": 64, "stream": 64, "tool-roundtrip": 2048, "output-cap": 64}
PROMPTS = {
    "text": "Reply with exactly the word bridge.",
    "stream": "Reply with exactly the word bridge.",
    "tool-roundtrip": "Call echo_value with value bridge once. After its result, reply with exactly the word bridge.",
    "output-cap": "Write the word bridge 500 times, separated by spaces.",
}


def request_body(protocol, model, case, previous=None):
    prompt = PROMPTS[case]
    tool_schema = {"type": "object", "properties": {"value": {"type": "string", "enum": ["bridge"]}},
                   "required": ["value"], "additionalProperties": False}
    base = {"model": model, "stream": case != "text"}
    if protocol == "messages":
        messages = [{"role": "user", "content": prompt}]
        base.update(messages=messages, max_tokens=CAPS[case])
        if case == "tool-roundtrip":
            base["tools"] = [{"name": "echo_value", "input_schema": tool_schema}]
            if previous is None:
                base["tool_choice"] = {"type": "tool", "name": "echo_value"}
            else:
                messages.extend([{"role": "assistant", "content": previous.output},
                                 {"role": "user", "content": [{"type": "tool_result",
                                   "tool_use_id": previous.call_id, "content": "bridge"}]}])
        return base
    base.update(input=[{"role": "user", "content": prompt}], max_output_tokens=CAPS[case], store=False)
    if case == "tool-roundtrip":
        base["include"] = ["reasoning.encrypted_content"]
        base["tools"] = [{"type": "function", "name": "echo_value", "parameters": tool_schema, "strict": True}]
        if previous is None:
            base["tool_choice"] = {"type": "function", "name": "echo_value"}
        else:
            base["input"].extend(previous.output)
            base["input"].append({"type": "function_call_output", "call_id": previous.call_id, "output": "bridge"})
    return base


def events(chunks):
    """Frame before UTF-8 decoding. Dispatch only at a blank line, including at EOF."""
    pending = b""
    data = []
    name = ""
    for chunk in chunks:
        lines = (pending + chunk).split(b"\n")
        pending = lines.pop()
        for raw in lines:
            line = raw.rstrip(b"\r")
            if not line:
                if data:
                    payload = b"\n".join(data)
                    if payload != b"[DONE]":
                        event = decode(payload)
                        require(isinstance(event, dict) and isinstance(event.get("type"), str))
                        require(not name or name == event["type"], "event_type_mismatch")
                        yield event
                name, data = "", []
                continue
            key, _, value = line.partition(b":")
            value = value.removeprefix(b" ")
            if key == b"data":
                data.append(value)
            elif key == b"event":
                try:
                    name = value.decode("ascii")
                except UnicodeError:
                    raise ProbeError("event_type_mismatch") from None
    if pending or data:
        raise ProbeError("partial_frame")


@dataclass
class NativeResult:
    model: str = ""
    object_id: str = ""
    terminal: str = ""
    stop: str = ""
    output: list = field(default_factory=list)
    usage: dict = field(default_factory=dict)
    call_id: str = ""


def identity(obj, protocol, model):
    require(isinstance(obj, dict))
    marker = ("type", "message") if protocol == "messages" else ("object", "response")
    require(obj.get(marker[0]) == marker[1] and isinstance(obj.get("id"), str) and obj["id"])
    require(obj.get("model") == model, "model_mismatch")
    return obj["id"]


def native_usage(raw, protocol):
    require(isinstance(raw, dict) and raw.get("input_tokens") is not None
            and raw.get("output_tokens") is not None, "missing_usage")
    if protocol == "messages":
        extra = {"cache_read_tokens": raw.get("cache_read_input_tokens"),
                 "cache_creation_tokens": raw.get("cache_creation_input_tokens"), "reasoning_tokens": None}
    else:
        extra = {"cache_read_tokens": (raw.get("input_tokens_details") or {}).get("cached_tokens"),
                 "cache_creation_tokens": None,
                 "reasoning_tokens": (raw.get("output_tokens_details") or {}).get("reasoning_tokens")}
    counts = {"input_tokens": raw["input_tokens"], "output_tokens": raw["output_tokens"], **extra}
    require(all(v is None or type(v) is int and v >= 0 for v in counts.values()), "invalid_usage")
    if protocol == "messages":
        # Messages input_tokens excludes cache reads and writes. Keep the raw count as evidence.
        counts["uncached_input_tokens"] = counts["input_tokens"]
        reads, writes = counts["cache_read_tokens"], counts["cache_creation_tokens"]
        counts["input_tokens"] = None if reads is None or writes is None else raw["input_tokens"] + reads + writes
    else:
        require((extra["cache_read_tokens"] or 0) <= counts["input_tokens"]
                and (extra["reasoning_tokens"] or 0) <= counts["output_tokens"], "invalid_usage")
    return counts


def message_stream(stream, model, mark_text):
    result = NativeResult(model=model)
    blocks, open_indices, arguments, usage = {}, set(), {}, {}
    for event in stream:
        kind = event["type"]
        if kind == "error":
            raise ProbeError("stream_error", "error")
        if kind == "ping":
            continue
        if kind == "message_start":
            require(not result.object_id)
            msg = event["message"]
            result.object_id = identity(msg, "messages", model)
            usage = dict(msg.get("usage") or {})
            continue
        require(result.object_id)
        if kind.startswith("content_block_"):
            index = event["index"]
            require(type(index) is int and index >= 0 and not result.stop)
            if kind == "content_block_start":
                require(index not in blocks)
                blocks[index] = dict(event["content_block"])
                open_indices.add(index)
                continue
            require(index in open_indices)
            block = blocks[index]
            if kind == "content_block_delta":
                delta = event["delta"]
                dt = delta["type"]
                if dt == "text_delta":
                    require(block["type"] == "text")
                    mark_text(delta["text"])
                    block["text"] += delta["text"]
                elif dt == "input_json_delta":
                    require(block["type"] == "tool_use")
                    arguments[index] = arguments.get(index, "") + delta["partial_json"]
                elif dt in ("thinking_delta", "signature_delta"):
                    field_name = dt.removesuffix("_delta")
                    block[field_name] = block.get(field_name, "") + delta[field_name]
            elif kind == "content_block_stop":
                open_indices.remove(index)
                if index in arguments:
                    block["input"] = decode(arguments[index])
        elif kind == "message_delta":
            require(not open_indices)
            result.stop = event["delta"].get("stop_reason") or result.stop
            usage.update(event.get("usage") or {})  # output_tokens is cumulative
        elif kind == "message_stop":
            require(result.stop and not open_indices)
            result.output = [blocks[i] for i in sorted(blocks)]
            result.usage = native_usage(usage, "messages")
            result.terminal = kind
            return result
    raise ProbeError("early_eof")


def response_record(obj, model, terminal):
    object_id = identity(obj, "responses", model)
    status = obj.get("status")
    if status == "failed":
        raise ProbeError("response_failed", terminal)
    require(status in ("completed", "incomplete") and isinstance(obj.get("output"), list))
    require(terminal == "json" or terminal == "response." + status)
    stop = (obj.get("incomplete_details") or {}).get("reason") if status == "incomplete" else status
    return NativeResult(model, object_id, terminal, stop, obj["output"], native_usage(obj.get("usage"), "responses"))


def text_content(output, protocol):
    if protocol == "messages":
        return "".join(b["text"] for b in output if b["type"] == "text")
    return "".join(part["text"] for item in output if item["type"] == "message"
                   for part in item["content"] if part["type"] == "output_text")


def empty_queue_event(event):
    """Only a metadata-only queue prelude may precede a second start."""
    response = event.get("response") or {}
    for part in (event, response):
        if part.get("usage") is not None or part.get("error") is not None:
            return False
        if part.get("output") not in (None, []):
            return False
        # response.text configures the output format. An event-level text field carries content.
        if part.get("text") is not None and (part is event or not isinstance(part["text"], dict)):
            return False
        if any(part.get(k) is not None for k in ("item", "delta", "content", "audio", "arguments")):
            return False
    return True


def response_stream(stream, model, mark_text):
    object_id = ""
    queued = False
    result = None
    partials, calls, text = {}, {}, []
    for event in stream:
        require(result is None, "event_after_terminal")
        kind = event["type"]
        if kind in ("error", "response.failed"):
            raise ProbeError("stream_error" if kind == "error" else "response_failed", kind)
        if kind == "response.created":
            obj = event["response"]
            ref = identity(obj, "responses", model)
            require(event.get("response_id", ref) == ref)
            if not object_id:
                object_id = ref
                queued = obj.get("status") == "queued" and empty_queue_event(event)
            else:
                # A queued request may be announced once more when execution starts.
                # Keep the original ID and accumulators, never restart or count it twice.
                require(queued and ref == object_id and obj.get("status") == "in_progress"
                        and empty_queue_event(event), "unexpected_response_restart")
                queued = False
            continue
        require(object_id and event.get("response_id", object_id) == object_id)
        if queued and kind in ("response.queued", "response.audio.done"):
            require(empty_queue_event(event), "unexpected_queue_payload")
            pending = event.get("response")
            if pending is not None:
                require(identity(pending, "responses", model) == object_id and pending.get("status") == "queued")
            continue
        queued = False
        if kind == "response.output_text.delta":
            mark_text(event["delta"])
            text.append(event["delta"])
        elif kind == "response.output_item.added" and event["item"]["type"] == "function_call":
            item = event["item"]
            require(item["id"] not in calls)
            calls[item["id"]] = (item["call_id"], item["name"])
            partials[item["id"]] = ""
        elif kind == "response.function_call_arguments.delta":
            require(event["item_id"] in calls)
            partials[event["item_id"]] += event["delta"]
        elif kind in ("response.completed", "response.incomplete"):
            result = response_record(event["response"], model, kind)
            require(result.object_id == object_id)
            if kind == "response.completed":
                require("".join(text) == text_content(result.output, "responses"), "text_delta_mismatch")
                final_calls = {item["id"]: item for item in result.output if item["type"] == "function_call"}
                require(final_calls.keys() == calls.keys(), "tool_delta_mismatch")
                for item_id, item in final_calls.items():
                    require(calls[item_id] == (item["call_id"], item["name"]) and
                            decode(partials[item_id]) == decode(item["arguments"]), "tool_delta_mismatch")
    require(result is not None, "early_eof")
    return result


def parse_reply(protocol, model, stream, chunks, mark_text):
    try:
        if stream:
            parser = message_stream if protocol == "messages" else response_stream
            return parser(events(chunks), model, mark_text)
        obj = decode(b"".join(chunks))
        if protocol == "responses":
            return response_record(obj, model, "json")
        obj_id = identity(obj, protocol, model)
        require(isinstance(obj.get("content"), list))
        return NativeResult(model, obj_id, "json", obj.get("stop_reason"), obj["content"],
                            native_usage(obj.get("usage"), protocol))
    except (KeyError, TypeError, AttributeError, IndexError, UnicodeError):
        raise ProbeError("invalid_protocol") from None


def check_result(result, protocol, case, round_number):
    require(result.usage["output_tokens"] <= CAPS[case], "output_exceeds_cap")
    if case == "output-cap":
        expected = "max_tokens" if protocol == "messages" else "max_output_tokens"
        require(result.stop == expected and result.usage["output_tokens"] > 0, "cap_not_observed")
        return
    if result.stop in ("max_tokens", "max_output_tokens") or result.terminal == "response.incomplete":
        raise ProbeError("unexpected_incomplete")
    if case == "tool-roundtrip" and round_number == 1:
        item_type = "tool_use" if protocol == "messages" else "function_call"
        calls = [obj for obj in result.output if obj["type"] == item_type]
        require(len(calls) == 1 and calls[0].get("name") == "echo_value", "invalid_tool")
        call = calls[0]
        value = call["input"] if protocol == "messages" else decode(call["arguments"])
        require(value == {"value": "bridge"}, "invalid_tool")
        require(result.stop == ("tool_use" if protocol == "messages" else "completed"), "invalid_tool")
        result.call_id = call.get("id" if protocol == "messages" else "call_id")
        require(isinstance(result.call_id, str) and result.call_id, "invalid_tool")
    else:
        require(result.stop == ("end_turn" if protocol == "messages" else "completed"), "unexpected_stop")
        require(not any(b.get("type") in ("tool_use", "function_call") for b in result.output), "invalid_tool")
        require(text_content(result.output, protocol).strip().casefold() == "bridge", "unexpected_text")
