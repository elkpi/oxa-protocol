"""Runs the shared Interactions vectors against the Python implementation."""

import json
import unittest

from oxa.google import interactions
from oxa.google.interactions import decode_request, decode_response, encode_request, encode_response
from oxa.vectest import find_repo_root, load_vectors, run_nonstream_vector


class InteractionsVectorsTest(unittest.TestCase):
    def test_function_arguments_preserve_source_json_in_request_and_response(self) -> None:
        arguments = '{ "city": "P\\u0061ris", "n": 1e+01 }'
        call = '{"type":"function_call","id":"c1","name":"weather","arguments":' + arguments + '}'
        request_raw = (
            '{"model":"m","input":[' + call
            + ',{"type":"function_result","call_id":"c1","result":"ok"}]}'
        )
        response_raw = (
            '{"id":"r","model":"m","status":"requires_action","steps":[' + call + ']}'
        )
        request, request_losses = decode_request(json.loads(request_raw), request_raw)
        response, response_losses = decode_response(json.loads(response_raw), response_raw)
        self.assertEqual(request.messages[0].content[0].input, arguments)
        self.assertEqual(response.content[0].input, arguments)
        self.assertEqual(request_losses + response_losses, [])

    def test_json_encoders_preserve_function_argument_bytes(self) -> None:
        arguments = '{ "city": "P\\u0061ris", "n": 1e+01 }'
        call = '{"type":"function_call","id":"c1","name":"weather","arguments":' + arguments + '}'
        request_raw = '{"model":"m","input":[' + call + ',{"type":"function_result","call_id":"c1","result":"ok"}]}'
        response_raw = '{"id":"r","model":"m","status":"requires_action","steps":[' + call + ']}'
        request, _ = decode_request(json.loads(request_raw), request_raw)
        response, _ = decode_response(json.loads(response_raw), response_raw)
        encode_req = getattr(interactions, "encode_request_json", None)
        encode_resp = getattr(interactions, "encode_response_json", None)
        self.assertTrue(callable(encode_req))
        self.assertTrue(callable(encode_resp))
        self.assertIn(arguments, encode_req(request)[0])
        self.assertIn(arguments, encode_resp(response)[0])

    def test_nonstream_vectors(self) -> None:
        root = find_repo_root()
        if root is None:
            self.skipTest("repository root not found")
            return
        vectors = load_vectors(root, "interactions", "nonstream")
        self.assertEqual(len(vectors), 16)
        for vector in vectors:
            with self.subTest(vector=vector.name):
                run_nonstream_vector(
                    vector,
                    decode_request=decode_request,
                    decode_response=decode_response,
                    encode_request=encode_request,
                    encode_response=encode_response,
                )


if __name__ == "__main__":
    unittest.main()
