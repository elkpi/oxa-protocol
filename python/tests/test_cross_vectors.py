"""Runs all shared cross-protocol vectors against the Python implementation."""

import unittest

from oxa.google.interactions import (
    decode_request as ix_decode_request,
    decode_response as ix_decode_response,
    encode_request as ix_encode_request,
    encode_response as ix_encode_response,
)
from oxa.google.gemini import (
    decode_request as gm_decode_request,
)
from oxa.google.gemini import (
    decode_response as gm_decode_response,
)
from oxa.google.gemini import (
    decode_response_with_citations as gm_decode_response_with_citations,
)
from oxa.google.gemini import (
    encode_request as gm_encode_request,
)
from oxa.google.gemini import (
    encode_response as gm_encode_response,
)
from oxa.anthropic.messages import (
    decode_request as an_decode_request,
)
from oxa.anthropic.messages import (
    decode_response as an_decode_response,
)
from oxa.anthropic.messages import (
    encode_request as an_encode_request,
)
from oxa.anthropic.messages import (
    encode_response as an_encode_response,
)
from oxa.openai.chatcompletions import (
    decode_request as cc_decode_request,
)
from oxa.openai.chatcompletions import (
    decode_response as cc_decode_response,
)
from oxa.openai.chatcompletions import (
    encode_request as cc_encode_request,
)
from oxa.openai.chatcompletions import (
    encode_response as cc_encode_response,
)
from oxa.openai.chatcompletions import (
    encode_response_with_citations as cc_encode_response_with_citations,
)
from oxa.openai.responses import (
    decode_request as resp_decode_request,
)
from oxa.openai.responses import (
    decode_response as resp_decode_response,
)
from oxa.openai.responses import (
    encode_request as resp_encode_request,
)
from oxa.openai.responses import (
    encode_response as resp_encode_response,
)
from oxa.openai.responses import (
    encode_response_with_citations as resp_encode_response_with_citations,
)
from oxa.jev import (
    decode_request_json as jev_decode_request_json,
)
from oxa.jev import (
    decode_response_json as jev_decode_response_json,
)
from oxa.jev import (
    encode_request as jev_encode_request,
)
from oxa.jev import (
    encode_response as jev_encode_response,
)
from oxa.vectest import (
    find_repo_root,
    load_cross_vectors,
    run_cross_vector,
)

DECODERS = {
    "chatcompletions": (cc_decode_request, cc_decode_response),
    "openai/chatcompletions": (cc_decode_request, cc_decode_response),
    "anthropic": (an_decode_request, an_decode_response),
    "anthropic/messages": (an_decode_request, an_decode_response),
    "responses": (resp_decode_request, resp_decode_response),
    "openai/responses": (resp_decode_request, resp_decode_response),
    "jev": (
        lambda wire, raw_text, table: jev_decode_request_json(raw_text, table),
        lambda wire, raw_text, table: jev_decode_response_json(raw_text, table),
    ),
    "gemini": (gm_decode_request, gm_decode_response),
    "interactions": (ix_decode_request, ix_decode_response),
}

ENCODERS = {
    "chatcompletions": (cc_encode_request, cc_encode_response),
    "openai/chatcompletions": (cc_encode_request, cc_encode_response),
    "anthropic": (an_encode_request, an_encode_response),
    "anthropic/messages": (an_encode_request, an_encode_response),
    "responses": (resp_encode_request, resp_encode_response),
    "openai/responses": (resp_encode_request, resp_encode_response),
    "jev": (
        lambda req, table: jev_encode_request(req, table),
        lambda resp, table: jev_encode_response(resp, table),
    ),
    "gemini": (gm_encode_request, gm_encode_response),
    "interactions": (ix_encode_request, ix_encode_response),
}


class CrossVectorsTest(unittest.TestCase):
    def test_all_cross_vectors(self) -> None:
        root = find_repo_root()
        if root is None:
            self.skipTest("repository root not found (running as standalone package)")
            return

        vectors = load_cross_vectors(root)
        import json

        manifest = json.loads((root / "vectors" / "manifest.json").read_text())
        expected = sum(item["file"].startswith("cross/nonstream/") for item in manifest["vectors"])
        self.assertEqual(len(vectors), expected, "all cross nonstream vectors must execute")

        for vector in vectors:
            with self.subTest(vector=vector.name):
                src_proto = vector.source.protocol
                tgt_proto = vector.target.protocol

                self.assertIn(src_proto, DECODERS, f"unknown source protocol {src_proto}")
                self.assertIn(tgt_proto, ENCODERS, f"unknown target protocol {tgt_proto}")

                src_dec_req, src_dec_resp = DECODERS[src_proto]
                tgt_enc_req, tgt_enc_resp = ENCODERS[tgt_proto]

                source_citations = (
                    gm_decode_response_with_citations if src_proto == "gemini" else None
                )
                target_citations = (
                    (
                        lambda resp, citations, table: resp_encode_response_with_citations(
                            resp, citations, table
                        )
                    )
                    if tgt_proto == "responses"
                    else (
                        lambda resp, citations, table: cc_encode_response_with_citations(
                            resp, citations, table
                        )
                    )
                    if tgt_proto == "chatcompletions"
                    else None
                )
                run_cross_vector(
                    vector,
                    source_decode_request=src_dec_req,
                    source_decode_response=src_dec_resp,
                    target_encode_request=tgt_enc_req,
                    target_encode_response=tgt_enc_resp,
                    source_decode_response_with_citations=source_citations,
                    target_encode_response_with_citations=target_citations,
                )


if __name__ == "__main__":
    unittest.main()
