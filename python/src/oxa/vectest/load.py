"""Vector loading and repository-root discovery (vectors/README.md)."""

from __future__ import annotations

import json
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from oxa._wire import RawDocument
from oxa.ir import Loss
from oxa.vectest.compare import FloatToken


def find_repo_root(start_dir: Path | str | None = None) -> Path | None:
    """Walks up looking for a directory containing both vectors/ and .git/."""
    current = Path(start_dir) if start_dir is not None else Path(__file__).resolve().parent
    if current.is_file():
        current = current.parent
    current = current.resolve()

    while True:
        if (current / "vectors").is_dir() and (current / ".git").exists():
            return current
        if current.parent == current:
            return None
        current = current.parent


@dataclass(slots=True)
class Endpoint:
    protocol: str = ""


@dataclass(slots=True)
class Vector:
    name: str
    description: str
    mode: str
    conversion: str
    source: Endpoint
    target: Endpoint
    input: Any
    input_raw: str
    expected_ir: Any | None = None
    expected_citations: Any | None = None
    expected_output: Any | None = None
    expected_losses: list[Loss] = field(default_factory=list)
    # spec/24: a conversion that must report losses and produce no document.
    expected_omitted: bool = False
    tags: list[str] = field(default_factory=list)
    spec_version: str = ""

    def is_request(self) -> bool:
        return "response" not in self.tags


def _extract_field_raw(text: str, field_name: str) -> str:
    return RawDocument(text).field((field_name,)) or ""


def load_vectors(root: Path | str, face: str, mode: str) -> list[Vector]:
    """Reads all vector files of one face and mode sorted by filename."""
    dir_path = Path(root) / "vectors" / face / mode
    if not dir_path.is_dir():
        return []

    filenames = sorted(
        entry.name for entry in dir_path.iterdir() if entry.is_file() and entry.suffix == ".json"
    )

    vectors: list[Vector] = []
    for filename in filenames:
        path = dir_path / filename
        with open(path, encoding="utf-8") as f:
            text = f.read()
        data = json.loads(text)
        # Expected numbers keep their exact decimal token; a plain float parse
        # would round long decimals and hide precision loss during comparison.
        exact = json.loads(text, parse_float=FloatToken)
        if data.get("spec_version") not in (None, "", "0.1.0", "0.2.0", "0.3.0"):
            raise ValueError(
                f"unsupported vector spec_version {data.get('spec_version')!r}: {path}"
            )
        input_raw = _extract_field_raw(text, "input")
        if not input_raw and "input" in data:
            input_raw = json.dumps(data["input"], ensure_ascii=False)

        source_proto = data.get("source", {}).get("protocol", "")
        target_proto = data.get("target", {}).get("protocol", "")
        losses_raw = data.get("expected_losses", [])
        expected_losses = [Loss.from_dict(item) for item in losses_raw]

        vectors.append(
            Vector(
                name=data.get("name", filename[:-5]),
                description=data.get("description", ""),
                mode=data.get("mode", mode),
                conversion=data.get("conversion", ""),
                source=Endpoint(protocol=source_proto),
                target=Endpoint(protocol=target_proto),
                input=data.get("input"),
                input_raw=input_raw,
                expected_ir=exact.get("expected_ir"),
                expected_citations=exact.get("expected_citations"),
                expected_output=exact.get("expected_output"),
                expected_losses=expected_losses,
                expected_omitted=data.get("expected_omitted", False) is True,
                tags=data.get("tags", []),
                spec_version=data.get("spec_version", ""),
            )
        )
    return vectors


def load_cross_vectors(root: Path | str) -> list[Vector]:
    """Reads all cross-protocol vectors sorted by filename."""
    return load_vectors(root, "cross", "nonstream")
