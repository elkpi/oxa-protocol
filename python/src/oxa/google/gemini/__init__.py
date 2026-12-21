"""Google Gemini native generateContent face (spec/18).

Face → IR and IR → face only; every cross-face conversion composes through
the IR (spec/00). Opaque payloads (`args`, `response`, schemas, safety
settings) are kept as exact source text (INV-1).
"""

from oxa.google.gemini.decode import (
    DEFAULT_TOOL_ID_PREFIX,
    decode_request,
    decode_request_json,
    decode_response,
    decode_response_json,
    decode_response_json_with_citations,
    decode_response_json_with_signature_bindings,
    decode_response_with_citations,
    decode_response_with_signature_bindings,
)
from oxa.google.gemini.encode import (
    encode_request,
    encode_request_json,
    encode_request_json_strict_schema,
    encode_request_strict_schema,
    encode_response,
    encode_response_json,
    encode_response_with_terminal,
    encode_response_json_with_terminal,
)
from oxa.google.gemini.streamin import GeminiStreamError, StreamDecoder
from oxa.google.gemini.streamout import StreamEncoder

__all__ = [
    "DEFAULT_TOOL_ID_PREFIX",
    "decode_request",
    "decode_request_json",
    "decode_response",
    "decode_response_json",
    "decode_response_json_with_citations",
    "decode_response_json_with_signature_bindings",
    "decode_response_with_citations",
    "decode_response_with_signature_bindings",
    "encode_request",
    "encode_request_json",
    "encode_request_json_strict_schema",
    "encode_request_strict_schema",
    "encode_response",
    "encode_response_json",
    "encode_response_with_terminal",
    "encode_response_json_with_terminal",
    "GeminiStreamError",
    "StreamDecoder",
    "StreamEncoder",
]
