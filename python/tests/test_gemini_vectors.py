"""Runs the shared Gemini face vectors against the Python implementation."""

import unittest

from oxa.google.gemini import (
    StreamDecoder,
    StreamEncoder,
    decode_request,
    decode_response,
    encode_request,
    encode_response,
)
from oxa.vectest import (
    find_repo_root,
    load_vectors,
    run_nonstream_vector,
    run_stream_vector,
)


class GeminiVectorsTest(unittest.TestCase):
    def test_nonstream_vectors(self) -> None:
        root = find_repo_root()
        if root is None:
            self.skipTest("repository root not found (running as standalone package)")
            return
        vectors = load_vectors(root, "gemini", "nonstream")
        self.assertGreater(len(vectors), 0)
        for vector in vectors:
            with self.subTest(vector=vector.name):
                run_nonstream_vector(
                    vector,
                    decode_request=decode_request,
                    decode_response=decode_response,
                    encode_request=encode_request,
                    encode_response=encode_response,
                )

    def test_stream_vectors(self) -> None:
        root = find_repo_root()
        if root is None:
            self.skipTest("repository root not found (running as standalone package)")
            return
        vectors = load_vectors(root, "gemini", "stream")
        self.assertGreater(len(vectors), 0)
        for vector in vectors:
            with self.subTest(vector=vector.name):
                run_stream_vector(
                    vector,
                    decoder_factory=StreamDecoder,
                    encoder_factory=StreamEncoder,
                )


if __name__ == "__main__":
    unittest.main()
