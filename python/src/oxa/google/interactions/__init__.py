"""Gemini Interactions face."""

from oxa.google.interactions.decode import InteractionsError, decode_request, decode_response, decode_response_with_signature_bindings, decode_response_with_terminal
from oxa.google.interactions.encode import (
    encode_request,
    encode_request_json,
    encode_request_json_strict_schema,
    encode_request_strict_schema,
    encode_response,
    encode_response_json,
    encode_response_with_terminal,
    encode_response_json_with_terminal,
)
from oxa.google.interactions.stream import (
    InteractionsStreamError,
    StreamDecoder,
    StreamEncoder,
)

__all__ = [
    "InteractionsError",
    "InteractionsStreamError",
    "StreamDecoder",
    "StreamEncoder",
    "decode_request",
    "decode_response",
    "decode_response_with_signature_bindings",
    "decode_response_with_terminal",
    "encode_request",
    "encode_request_json",
    "encode_request_json_strict_schema",
    "encode_request_strict_schema",
    "encode_response",
    "encode_response_json",
    "encode_response_with_terminal",
    "encode_response_json_with_terminal",
]
