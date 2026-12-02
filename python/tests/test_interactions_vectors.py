"""Runs the shared Interactions vectors against the Python implementation."""

import unittest

from oxa.google.interactions import decode_request, decode_response, encode_request, encode_response
from oxa.vectest import find_repo_root, load_vectors, run_nonstream_vector


class InteractionsVectorsTest(unittest.TestCase):
    def test_nonstream_vectors(self) -> None:
        root = find_repo_root()
        if root is None:
            self.skipTest("repository root not found")
            return
        vectors = load_vectors(root, "interactions", "nonstream")
        self.assertEqual(len(vectors), 15)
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
