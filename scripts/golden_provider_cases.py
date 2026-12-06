"""The scripted cases behind export_golden_providers.py: requests and canned HTTP replies."""

import json
from typing import Any

from forge.providers.base import (
    ChatRequest,
    ImagePart,
    Message,
    TextPart,
    ToolCall,
    ToolResult,
    ToolSpec,
    text_message,
)
from forge.providers.retry import RETRY_DELAYS

BASE = "https://llm.test/v1"
KEY = "sk-test"  # a placeholder, never a real key

PNG = ImagePart(media_type="image/png", data_b64="iVBORw0KGgo=")
READ_TOOL = ToolSpec(name="read_file", description="d", parameters={"type": "object"})

Spec = dict[str, Any]  # one scripted HTTP response, or one case definition
Cases = dict[str, Spec]


def case(
    description: str,
    request: ChatRequest,
    responses: list[Spec],
    *,
    base_url: str = BASE,
    headers: dict[str, str] | None = None,
    key: str | None = KEY,
    delays: tuple[float, ...] = RETRY_DELAYS,
) -> Spec:
    """A case definition; the last scripted response repeats when the provider asks again."""
    return {
        "description": description,
        "request": request,
        "responses": responses,
        "base_url": base_url,
        "headers": headers or {},
        "key": key,
        "delays": delays,
    }


def req(**fields: Any) -> ChatRequest:
    """The usual one-message request; fields override the defaults."""
    fields.setdefault("messages", [text_message("user", "hi")])
    fields.setdefault("system", "be brief")
    fields.setdefault("model", "m")
    return ChatRequest(**fields)


def http(status: int, body: str = "", **headers: str) -> Spec:
    """A plain (non-stream) HTTP response."""
    named = {k.replace("_", "-"): v for k, v in headers.items()}
    return {"status": status, "headers": named, "body": body}


def jbody(status: int, data: object, **headers: str) -> Spec:
    """A JSON error response."""
    return http(status, json.dumps(data), content_type="application/json", **headers)


def stream(body: str) -> Spec:
    """A 200 response with an event stream."""
    return http(200, body, content_type="text/event-stream")


def network(message: str = "refused") -> Spec:
    """A connection that fails before any response."""
    return {"network_error": f"ConnectError: {message}"}


# ---- Chat Completions wire -------------------------------------------------------------------


def csse(*chunks: dict[str, Any], done: bool = True) -> str:
    """Chat Completions SSE body: `data:` lines and the final [DONE]."""
    body = "".join(f"data: {json.dumps(c)}\n\n" for c in chunks)
    return body + ("data: [DONE]\n\n" if done else "")


def chunk(delta: dict[str, Any], finish: str | None = None) -> dict[str, Any]:
    """One choice delta."""
    return {"choices": [{"index": 0, "delta": delta, "finish_reason": finish}]}


def tcall(index: int, **fields: Any) -> dict[str, Any]:
    """A tool-call fragment delta."""
    return chunk({"tool_calls": [{"index": index, **fields}]})


def usage_chunk(**fields: Any) -> dict[str, Any]:
    """The final chunk that only carries usage."""
    return {"choices": [], "usage": fields}


OK = stream(csse(chunk({"content": "ok"}, "stop")))
HISTORY = [
    text_message("user", "read a.py"),
    Message(
        role="assistant",
        parts=[TextPart(text="reading")],
        tool_calls=[ToolCall(id="c1", name="read_file", arguments={"path": "a.py"})],
    ),
    Message(role="tool", tool_result=ToolResult(call_id="c1", ok=True, text="1\tprint()")),
]
IMAGES = [
    Message(role="user", parts=[TextPart(text="look"), PNG]),
    Message(role="assistant", tool_calls=[ToolCall(id="c2", name="shot", arguments={})]),
    Message(role="tool", tool_result=ToolResult(call_id="c2", ok=True, text="shot", images=[PNG])),
]
OVERFLOW = {"code": "context_length_exceeded", "message": "too long"}


def chat_usage_cases(c: Cases) -> None:
    """Text, usage and tool-call assembly."""
    split = [
        tcall(0, id="call_a", function={"name": "read_file"}),
        tcall(0, function={"arguments": '{"pa'}),
        tcall(0, function={"arguments": 'th": "a.py"}'}),
        tcall(1, function={"name": "glob", "arguments": "{}"}),
        chunk({}, "tool_calls"),
    ]
    first = [chunk({"role": "assistant", "content": "Hel"}), chunk({"content": "lo"}, "stop")]
    c["text_and_usage"] = case(
        "Text deltas, then the final message and usage; system message, stream_options, key.",
        req(),
        [stream(csse(*first, usage_chunk(prompt_tokens=12, completion_tokens=3)))],
    )
    details = {"cached_tokens": 640}
    c["usage_cached_and_priced"] = case(
        "A priced model: cached tokens from prompt_tokens_details and a cost_usd.",
        req(model="gpt-5-mini"),
        [
            stream(
                csse(
                    chunk({"content": "x"}, "stop"),
                    usage_chunk(
                        prompt_tokens=1000, completion_tokens=200, prompt_tokens_details=details
                    ),
                )
            )
        ],
    )
    c["usage_deepseek_cache_hit"] = case(
        "Cached tokens from prompt_cache_hit_tokens.",
        req(),
        [
            stream(
                csse(
                    chunk({"content": "x"}, "stop"),
                    usage_chunk(prompt_tokens=50, completion_tokens=5, prompt_cache_hit_tokens=30),
                )
            )
        ],
    )
    c["empty_stream"] = case("Only [DONE]: an empty assistant message.", req(), [stream(csse())])
    c["stream_without_done_marker"] = case(
        "The stream just ends, no [DONE].",
        req(),
        [stream(csse(chunk({"content": "a"}), done=False))],
    )
    c["tool_call_split_across_chunks"] = case(
        "Two tool calls from fragments; the first is emitted early, when the second starts.",
        req(tools=[READ_TOOL]),
        [stream(csse(*split))],
    )
    bare = tcall(0, function={"name": "glob", "arguments": "{}"})
    c["tool_call_without_id"] = case(
        "A call without id gets call_<index>.", req(), [stream(csse(bare))]
    )
    as_object = tcall(0, id="c", function={"name": "x", "arguments": {"a": 1}})
    c["tool_arguments_as_object"] = case(
        "Some servers send arguments as an object instead of a string.",
        req(),
        [stream(csse(as_object))],
    )
    broken = tcall(0, id="c", function={"name": "x", "arguments": "{oops"})
    c["invalid_tool_arguments_are_kept_raw"] = case(
        "Unparsable arguments become {_raw_arguments}.", req(), [stream(csse(broken))]
    )


def chat_retry_cases(c: Cases) -> None:
    """Waits, retries and HTTP error mapping."""
    slow = {"error": {"message": "slow"}}
    c["rate_limit_then_success"] = case(
        "429 with retry-after 0, then success: one wait of 0.",
        req(),
        [jbody(429, slow, retry_after="0"), OK],
    )
    c["rate_limit_retry_after_seconds"] = case(
        "429 with retry-after 3: the wait is 3, not the backoff step.",
        req(),
        [jbody(429, slow, retry_after="3"), OK],
    )
    c["rate_limit_retry_after_ms"] = case(
        "retry-after-ms wins over retry-after: 1.5 seconds.",
        req(),
        [jbody(429, slow, retry_after_ms="1500", retry_after="9"), OK],
    )
    c["rate_limit_retry_in_body"] = case(
        "No header; the wait is read from the body ('retry in 4.5s').",
        req(),
        [http(429, "Please retry in 4.5s", content_type="text/plain"), OK],
    )
    c["rate_limit_wait_too_long"] = case(
        "retry-after above 60 seconds is not waited for: raised at once.",
        req(),
        [jbody(429, slow, retry_after="120")],
    )
    c["overloaded_backoff_then_success"] = case(
        "Two 503, then success: waits 1 and 2.", req(), [http(503, "busy"), http(503, "busy"), OK]
    )
    c["retries_are_exhausted"] = case(
        "503 forever: six requests, waits 1, 2, 4, 8, 16, then the error.",
        req(),
        [http(503, "overloaded")],
    )
    c["server_error_500_is_overloaded"] = case(
        "500 counts as overloaded (retried).", req(), [http(500, "oops"), OK]
    )
    c["request_timeout_408_is_network"] = case(
        "408 maps to network (retried).", req(), [http(408, "timeout"), OK]
    )
    c["unauthorized_without_retry"] = case(
        "401: auth, one request, no wait.", req(), [jbody(401, {"error": {"message": "bad key"}})]
    )
    c["forbidden_is_auth"] = case("403 maps to auth.", req(), [http(403, "no")])
    quota = {"error": {"code": "insufficient_quota", "message": "billing"}}
    c["insufficient_quota_is_auth"] = case(
        "429 with insufficient_quota is auth, not a retry.", req(), [jbody(429, quota)]
    )
    c["context_overflow_400"] = case(
        "400 with context_length_exceeded: context_overflow.",
        req(),
        [jbody(400, {"error": OVERFLOW})],
    )
    c["payload_too_large_413"] = case("413: context_overflow.", req(), [http(413, "too big")])
    c["per_minute_quota_413"] = case(
        "413 with a per-minute token quota: bad_request with an explanation.",
        req(),
        [http(413, "Request too large: tokens per minute (TPM) limit")],
    )
    schema = {"type": "object"}
    c["bad_request_400"] = case(
        "400 retries once with the minimal body; it fails again: bad_request.",
        req(json_schema=schema),
        [jbody(400, {"error": {"message": "nope"}})],
    )
    c["bad_request_retries_with_minimal_body"] = case(
        "422 once, then the minimal body (no stream_options, response_format, reasoning_effort).",
        req(json_schema=schema, reasoning_effort="low"),
        [
            jbody(422, {"detail": "extra fields not permitted: stream_options"}),
            stream(csse(chunk({"content": "fine"}, "stop"))),
        ],
    )
    c["network_error_then_success"] = case(
        "A refused connection, then success.", req(), [network(), OK]
    )
    c["network_error_is_retried_then_raised"] = case(
        "Network errors forever: six attempts, kind network.", req(), [network()]
    )


def chat_stream_error_cases(c: Cases) -> None:
    """Errors announced inside a 200 stream."""
    limit = {"error": {"message": "Rate limit reached", "type": "rate_limit"}}
    c["error_event_rate_limit_retried"] = case(
        "An error object in the stream before any item is retried like a 429.",
        req(),
        [stream(csse(limit)), OK],
    )
    c["error_event_overloaded"] = case(
        "An 'overloaded' error object in the stream (no retries left).",
        req(),
        [stream(csse({"error": {"message": "server overloaded"}}))],
        delays=(),
    )
    c["error_event_context_overflow"] = case(
        "A context error object in the stream.", req(), [stream(csse({"error": OVERFLOW}))]
    )
    c["error_event_unknown_is_bad_request"] = case(
        "Any other error object: bad_request after the minimal retry.",
        req(),
        [stream(csse({"error": {"message": "weird"}}))],
    )
    late = {"error": {"message": "server overloaded"}}
    c["error_after_text_is_final"] = case(
        "An error after text was shown is not retried.",
        req(),
        [stream(csse(chunk({"content": "partial"}), late))],
    )


def chat_request_cases(c: Cases) -> None:
    """How the request body and headers are built."""
    c["messages_are_translated"] = case(
        "History with a tool call and result; max_tokens on a non-OpenAI host.",
        req(system="s", messages=HISTORY, max_output=50, temperature=0.2, tools=[READ_TOOL]),
        [OK],
    )
    c["images_are_sent_as_user_message"] = case(
        "User image parts, and tool-result images following as a user message.",
        req(messages=IMAGES),
        [OK],
    )
    c["no_system_prompt"] = case(
        "An empty system prompt adds no system message.", req(system=""), [OK]
    )
    c["openai_host_uses_max_completion_tokens"] = case(
        "api.openai.com wants max_completion_tokens; reasoning_effort and json_schema are sent.",
        req(max_output=99, reasoning_effort="high", json_schema={"type": "object"}),
        [OK],
        base_url="https://api.openai.com/v1",
    )
    c["azure_uses_api_key_header"] = case(
        "An Azure host takes the key in api-key, not Authorization.",
        req(),
        [OK],
        base_url="https://res.openai.azure.com/openai/v1",
    )
    c["custom_headers_without_key"] = case(
        "No key in the environment: no authorization header; configured headers are sent.",
        req(),
        [OK],
        headers={"X-Org": "acme"},
        key=None,
    )


def chat_cases() -> Cases:
    """Every Chat Completions case."""
    cases: Cases = {}
    for build in (
        chat_usage_cases,
        chat_retry_cases,
        chat_stream_error_cases,
        chat_request_cases,
    ):
        build(cases)
    return cases


# ---- Responses wire --------------------------------------------------------------------------


def rsse(*events: dict[str, Any]) -> str:
    """Responses SSE body: `event:` and `data:` lines per event."""
    return "".join(f"event: {e['type']}\ndata: {json.dumps(e)}\n\n" for e in events)


def text_delta(text: str) -> dict[str, Any]:
    """An output text delta event."""
    return {"type": "response.output_text.delta", "output_index": 0, "delta": text}


def item_done(item: dict[str, Any]) -> dict[str, Any]:
    """An output item finished event."""
    return {"type": "response.output_item.done", "item": item}


def fcall(call_id: str, name: str, arguments: str) -> dict[str, Any]:
    """A finished function_call item."""
    item = {"type": "function_call", "id": f"fc_{call_id}", "call_id": call_id, "name": name}
    return item_done({**item, "arguments": arguments})


def completed(
    tokens_in: int = 0, tokens_out: int = 0, cached: int = 0, kind: str = "response.completed"
) -> dict[str, Any]:
    """A completed (or incomplete) event with usage."""
    details = {"cached_tokens": cached}
    usage = {
        "input_tokens": tokens_in,
        "output_tokens": tokens_out,
        "input_tokens_details": details,
    }
    return {"type": kind, "response": {"status": "completed", "usage": usage}}


REASONING = {"type": "reasoning", "id": "rs_1", "summary": [], "encrypted_content": "enc"}
RESP_OK = stream(rsse(text_delta("ok"), completed()))


def responses_cases() -> Cases:
    """Every Responses case."""
    failed = {"type": "response.failed", "response": {"error": OVERFLOW}}
    limit = {"type": "error", "error": {"message": "Rate limit reached"}}
    late = {"type": "error", "error": {"message": "server overloaded"}}
    calls = [ToolCall(id="call_a", name="read_file", arguments={"path": "a.py"})]
    answer = Message(role="assistant", tool_calls=calls, reasoning=json.dumps([REASONING]))
    result = Message(role="tool", tool_result=ToolResult(call_id="call_a", ok=True, text="x"))
    slow = jbody(429, {"error": {"message": "slow down"}}, retry_after="0")
    data_only = f"data: {json.dumps(text_delta('a'))}\n\ndata: {json.dumps(completed(1, 1))}\n\n"
    both = [fcall("call_a", "read_file", '{"path": "a.py"}'), fcall("call_b", "glob", "{}")]
    c: Cases = {}
    c["text_and_usage"] = case(
        "Text deltas and usage with cached tokens; instructions, input items, store=false.",
        req(),
        [stream(rsse(text_delta("Hel"), text_delta("lo"), completed(12, 3, cached=8)))],
    )
    c["usage_priced_incomplete"] = case(
        "A priced model ending in response.incomplete.",
        req(model="gpt-5-mini"),
        [stream(rsse(text_delta("x"), completed(1000, 200, 640, "response.incomplete")))],
    )
    c["data_only_events"] = case(
        "Events without an `event:` line are told apart by their type field.",
        req(),
        [stream(data_only + "data: [DONE]\n\n")],
    )
    c["tool_calls_and_reasoning"] = case(
        "A reasoning item and two function calls; reasoning is kept as JSON on the message.",
        req(tools=[READ_TOOL], reasoning_effort="high"),
        [stream(rsse(item_done(REASONING), *both, completed()))],
    )
    c["reasoning_round_trip_request"] = case(
        "The next request sends the reasoning item back, then the call and its output.",
        req(messages=[text_message("user", "hi"), answer, result]),
        [RESP_OK],
    )
    c["invalid_tool_arguments_are_kept_raw"] = case(
        "Unparsable arguments become {_raw_arguments}.",
        req(),
        [stream(rsse(fcall("c", "x", "{oops"), completed()))],
    )
    c["rate_limit_then_success"] = case(
        "429 with retry-after 0, then success.", req(), [slow, RESP_OK]
    )
    c["overloaded_backoff_then_success"] = case(
        "Two 503, then success: waits 1 and 2.",
        req(),
        [http(503, "busy"), http(503, "busy"), RESP_OK],
    )
    c["retries_are_exhausted"] = case(
        "503 forever: six requests, five waits.", req(), [http(503, "overloaded")]
    )
    c["unauthorized_without_retry"] = case(
        "401: auth, one request.", req(), [jbody(401, {"error": {"message": "bad key"}})]
    )
    c["context_overflow_in_stream"] = case(
        "response.failed with a context error inside a 200 stream.",
        req(),
        [stream(rsse(failed))],
    )
    c["error_event_rate_limit_retried"] = case(
        "An `error` event before any item is retried like a 429.",
        req(),
        [stream(rsse(limit)), RESP_OK],
    )
    c["error_after_text_is_final"] = case(
        "An error event after text was shown is not retried.",
        req(),
        [stream(rsse(text_delta("partial"), late))],
    )
    c["network_error_is_retried_then_raised"] = case(
        "Network errors forever: six attempts.", req(), [network()]
    )
    c["bad_request_retries_with_minimal_body"] = case(
        "422 once, then the minimal body (no include, text, store, reasoning).",
        req(json_schema={"type": "object"}, reasoning_effort="low"),
        [jbody(422, {"detail": "unknown field: include"}), RESP_OK],
    )
    c["messages_are_translated"] = case(
        "History with a tool call and result; max_output_tokens and temperature.",
        req(system="s", messages=HISTORY, max_output=50, temperature=0.2),
        [RESP_OK],
    )
    c["images_are_sent_as_user_message"] = case(
        "User image parts, and tool-result images following as a user message.",
        req(messages=IMAGES),
        [RESP_OK],
    )
    c["no_system_prompt"] = case(
        "An empty system prompt sends no instructions.", req(system=""), [RESP_OK]
    )
    return c
