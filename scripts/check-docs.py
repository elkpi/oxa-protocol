#!/usr/bin/env python3
"""Validate the repository documentation hierarchy.

The checks enforce the structural rules in docs/README.md:

* normative documentation lives flat under spec/ and is indexed by spec/README.md;
* design decisions live under docs/decisions/ and carry a non-normative banner;
* research records live under docs/research/ and carry a non-normative banner;
* neither directory may use date-prefixed filenames;
* every document is registered in its directory README and docs/README.md;
* local Markdown links resolve;
* docs/superpowers must not reappear.
"""

from __future__ import annotations

import re
import sys
from pathlib import Path
from urllib.parse import unquote

ROOT = Path(__file__).resolve().parent.parent
DECISIONS = ROOT / "docs" / "decisions"
RESEARCH = ROOT / "docs" / "research"
SPEC = ROOT / "spec"
DOCS_README = ROOT / "docs" / "README.md"
SPEC_README = SPEC / "README.md"

DATE_PREFIX = re.compile(r"^\d{4}-\d{2}-\d{2}-")
LINK = re.compile(r"\[[^\]]*\]\(([^)]+)\)")


def fail(errors: list[str], message: str) -> None:
    errors.append(message)


def markdown_files(directory: Path) -> list[Path]:
    return sorted(p for p in directory.glob("*.md") if p.name != "README.md")


def require_indexed(errors: list[str], index: Path, files: list[Path], label: str) -> None:
    text = index.read_text(encoding="utf-8")
    for path in files:
        if path.name not in text:
            fail(errors, f"{label}: {path.name} is not listed in {index.relative_to(ROOT)}")


def check_directory(errors: list[str], directory: Path, banner: str, label: str) -> None:
    index = directory / "README.md"
    if not index.exists():
        fail(errors, f"{label}: missing {index.relative_to(ROOT)}")
        return
    files = markdown_files(directory)
    require_indexed(errors, index, files, label)
    for path in files:
        if DATE_PREFIX.match(path.name):
            fail(errors, f"{label}: date-prefixed filename {path.name}")
        text = path.read_text(encoding="utf-8")
        if banner not in text:
            fail(errors, f"{label}: {path.name} lacks banner '{banner}'")
    # Every decision/research document must also appear in docs/README.md.
    docs_text = DOCS_README.read_text(encoding="utf-8")
    for path in files:
        if path.name not in docs_text:
            fail(errors, f"{label}: {path.name} is not listed in docs/README.md")


def check_spec_index(errors: list[str]) -> None:
    files = sorted(p for p in SPEC.glob("*.md") if p.name not in {"README.md", "CHANGELOG.md"})
    text = SPEC_README.read_text(encoding="utf-8")
    for path in files:
        if path.name not in text:
            fail(errors, f"spec: {path.name} is not listed in spec/README.md")


def check_links(errors: list[str], paths: list[Path]) -> None:
    for path in paths:
        text = path.read_text(encoding="utf-8")
        for target in LINK.findall(text):
            target = target.strip()
            if not target or target.startswith(("#", "http://", "https://", "mailto:")):
                continue
            target = unquote(target.split("#", 1)[0])
            if not target:
                continue
            resolved = (path.parent / target).resolve()
            if not resolved.exists():
                fail(errors, f"link: {path.relative_to(ROOT)} -> {target} does not resolve")


def main() -> int:
    errors: list[str] = []
    if (ROOT / "docs" / "superpowers").exists():
        fail(errors, "docs/superpowers must not exist")
    if not DOCS_README.exists():
        fail(errors, "docs/README.md is missing")
    check_directory(errors, DECISIONS, "NON-NORMATIVE DESIGN DECISION RECORD", "decisions")
    check_directory(errors, RESEARCH, "NON-NORMATIVE RESEARCH RECORD", "research")
    check_spec_index(errors)
    docs_paths = [DOCS_README, DECISIONS / "README.md", RESEARCH / "README.md"]
    docs_paths += markdown_files(DECISIONS) + markdown_files(RESEARCH)
    check_links(errors, docs_paths + sorted(SPEC.glob("*.md")) + [ROOT / "README.md"])

    if errors:
        for error in errors:
            print(f"check-docs: {error}", file=sys.stderr)
        return 1
    print("check-docs: documentation hierarchy is consistent")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
