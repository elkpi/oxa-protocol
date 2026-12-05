"""Shared vector testing harness."""

from oxa.vectest.compare import FloatToken, compare_json, compare_losses
from oxa.vectest.load import (
    Endpoint,
    Vector,
    find_repo_root,
    load_cross_vectors,
    load_vectors,
)
from oxa.vectest.runner import (
    run_cross_stream_vector,
    run_cross_vector,
    run_nonstream_vector,
    run_stream_vector,
)

__all__ = [
    "FloatToken",
    "compare_json",
    "compare_losses",
    "Endpoint",
    "Vector",
    "find_repo_root",
    "load_vectors",
    "load_cross_vectors",
    "run_nonstream_vector",
    "run_cross_vector",
    "run_cross_stream_vector",
    "run_stream_vector",
]
