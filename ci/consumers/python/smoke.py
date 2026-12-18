from oxa.openai.chatcompletions import StreamDecoder, decode_request

request, losses = decode_request(
    {
        "model": "gpt-4o-mini",
        "messages": [{"role": "user", "content": "hello"}],
    }
)
assert request.model == "gpt-4o-mini"
assert len(request.messages) == 1
assert losses == []

decoder = StreamDecoder()
events = []
base = {
    "id": "stream-1",
    "object": "chat.completion.chunk",
    "created": 0,
    "model": "gpt-4o-mini",
}
events.extend(
    decoder.feed(
        {
            **base,
            "choices": [
                {
                    "index": 0,
                    "delta": {"role": "assistant"},
                    "finish_reason": None,
                }
            ],
        }
    )
)
events.extend(
    decoder.feed(
        {
            **base,
            "choices": [
                {
                    "index": 0,
                    "delta": {
                        "tool_calls": [
                            {
                                "index": 0,
                                "id": "call-1",
                                "type": "function",
                                "function": {
                                    "name": "lookup",
                                    "arguments": '{"q"',
                                },
                            }
                        ]
                    },
                    "finish_reason": None,
                }
            ],
        }
    )
)
events.extend(
    decoder.feed(
        {
            **base,
            "choices": [
                {
                    "index": 0,
                    "delta": {
                        "tool_calls": [
                            {"index": 0, "function": {"arguments": ":1}"}}
                        ]
                    },
                    "finish_reason": None,
                }
            ],
        }
    )
)
events.extend(
    decoder.feed(
        {
            **base,
            "choices": [
                {
                    "index": 0,
                    "delta": {},
                    "finish_reason": "tool_calls",
                }
            ],
        }
    )
)
events.extend(decoder.flush())
assert events

from oxa.ir import Message as IrMessage  # noqa: E402
from oxa.ir import Request as IrRequest  # noqa: E402
from oxa.ir import TextBlock as IrTextBlock  # noqa: E402
from oxa.ir.native import (  # noqa: E402
    NATIVE_KIND_THINKING_MODE,
    NATIVE_SOURCE_ANTHROPIC,
    NativeAnnotation,
    validate_native_request,
)

ir_req = IrRequest(
    model="m",
    messages=[IrMessage(role="user", content=[IrTextBlock(text="hi")])],
    native=(
        NativeAnnotation(
            source=NATIVE_SOURCE_ANTHROPIC,
            kind=NATIVE_KIND_THINKING_MODE,
            value='"adaptive"',
        ),
    ),
)
validate_native_request(ir_req)

from oxa.jev import (  # noqa: E402
    decode_request_json,
    decode_response_json,
    encode_request,
    encode_response,
)

jev_req, jev_losses = decode_request_json(
    '{"model":"jev-latest","state":"state text","questions":{"q":{"type":"noul"}}}'
)
assert jev_losses == []
jev_wire, _ = encode_request(jev_req)
assert jev_wire["questions"]["q"]["type"] == "noul"
jev_resp, _ = decode_response_json(
    '{"model":"m","answers":{"q":{"type":"noul","noul":1}},"usage":{"input_tokens":1,"output_tokens":2}}'
)
jev_resp_wire, _ = encode_response(jev_resp)
assert jev_resp_wire["answers"]["q"]["noul"] == 1

from oxa.google.interactions import decode_request as interactions_decode  # noqa: E402
from oxa.google.interactions import encode_request_json as interactions_encode  # noqa: E402

interactions_req, interactions_losses = interactions_decode({"model": "m", "input": "hello"})
assert interactions_losses == []
interactions_wire, _ = interactions_encode(interactions_req)
assert interactions_wire

from oxa.openai.codex import CARRIER as CODEX_CARRIER  # noqa: E402
from oxa.openai.codex import Options as CodexOptions  # noqa: E402
from oxa.openai.codex import catalog as codex_catalog  # noqa: E402
from oxa.openai.codex import classify_flat_key as codex_classify_flat_key  # noqa: E402
from oxa.openai.codex import classify_turn_key as codex_classify_turn_key  # noqa: E402
from oxa.openai.codex import inspect_turn  # noqa: E402

codex_report = inspect_turn(
    '{"request_kind":"turn","ui_locale":"fr"}', CodexOptions(include_ui_locale=True)
)
assert codex_report.status == "parsed" and codex_report.ui_locale == "fr"
assert len(codex_catalog().declared_turn) > 0
codex_turn = codex_classify_turn_key("workspaces")
assert codex_turn.classification == "declared" and codex_turn.kind == "object" and codex_turn.listed
codex_flat = codex_classify_flat_key(CODEX_CARRIER)
assert codex_flat.classification == "declared" and codex_flat.listed

print("python consumer: OK")
