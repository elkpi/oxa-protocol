#!/usr/bin/env python3
"""Run the shared oxa performance baseline across selected language runners."""

from __future__ import annotations

import argparse
import json
import math
import os
import platform
import re
import statistics
import subprocess
import sys
import tempfile
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(Path(__file__).resolve().parent))

import generate  # noqa: E402

ALL_LANGUAGES = ("go", "ts", "python", "cpp", "rust")
GO_BENCH_LINE = re.compile(
    r"^BenchmarkWorkloads/([^/\s]+)/([^/\s]+?)(?:-\d+)?\s+(\d+)\s+([0-9.]+) ns/op"
    r"\s+([0-9]+) B/op\s+([0-9]+) allocs/op"
)


def _run(command: list[str], cwd: Path, env: dict[str, str] | None = None, timeout: int = 1800) -> str:
    try:
        completed = subprocess.run(
            command,
            cwd=cwd,
            env=env,
            text=True,
            capture_output=True,
            timeout=timeout,
            check=False,
        )
    except subprocess.TimeoutExpired as error:
        raise RuntimeError(f"command timed out after {timeout}s: {' '.join(command)}") from error
    if completed.returncode != 0:
        raise RuntimeError(
            f"command failed ({completed.returncode}): {' '.join(command)}\n"
            f"stdout:\n{completed.stdout}\nstderr:\n{completed.stderr}"
        )
    return completed.stdout


def _parse_go(stdout: str, sample_ms: int, samples: int) -> dict[tuple[str, str], dict[str, Any]]:
    collected: dict[tuple[str, str], list[tuple[float, int, int]]] = {}
    for line in stdout.splitlines():
        match = GO_BENCH_LINE.match(line.strip())
        if match is None:
            continue
        workload, operation = match.group(1), match.group(2)
        ns_per_op = float(match.group(4))
        bytes_per_op = int(match.group(5))
        allocs_per_op = int(match.group(6))
        collected.setdefault((workload, operation), []).append(
            (ns_per_op, bytes_per_op, allocs_per_op)
        )
    records: dict[tuple[str, str], dict[str, Any]] = {}
    for key, values in collected.items():
        if len(values) != samples:
            raise RuntimeError(
                f"go benchmark {key[0]}/{key[1]} emitted {len(values)} samples, expected {samples}"
            )
        records[key] = {
            "language": "go",
            "workload": key[0],
            "operation": key[1],
            "samples_ns_per_op": [value[0] for value in values],
            "bytes_per_op": statistics.median(value[1] for value in values),
            "allocs_per_op": statistics.median(value[2] for value in values),
        }
    if not records and sample_ms > 0:
        raise RuntimeError("go benchmark produced no result lines")
    return records


def _parse_jsonl(
    stdout: str, language: str
) -> dict[tuple[str, str], dict[str, Any]]:
    records: dict[tuple[str, str], dict[str, Any]] = {}
    for line in stdout.splitlines():
        stripped = line.strip()
        if not stripped:
            continue
        try:
            record = json.loads(stripped)
        except json.JSONDecodeError as error:
            raise RuntimeError(f"{language}: invalid JSONL output: {stripped!r}") from error
        if record.get("language") != language:
            raise RuntimeError(f"{language}: runner returned language {record.get('language')!r}")
        key = (record.get("workload"), record.get("operation"))
        if not isinstance(key[0], str) or not isinstance(key[1], str):
            raise RuntimeError(f"{language}: result is missing workload/operation")
        if key in records:
            raise RuntimeError(f"{language}: duplicate result {key[0]}/{key[1]}")
        samples = record.get("samples_ns_per_op")
        if (
            not isinstance(samples, list)
            or not samples
            or not all(isinstance(value, (int, float)) and value >= 0 for value in samples)
        ):
            raise RuntimeError(f"{language}: invalid samples for {key[0]}/{key[1]}")
        records[key] = record
    return records


def _go_records(workloads: Path, sample_ms: int, samples: int) -> dict[tuple[str, str], dict[str, Any]]:
    env = os.environ.copy()
    env["OXA_BENCH_WORKLOADS"] = str(workloads)
    stdout = _run(
        [
            "go",
            "test",
            "./benchmarks",
            "-run",
            "^$",
            "-bench",
            "^BenchmarkWorkloads$",
            "-benchmem",
            "-benchtime",
            f"{sample_ms}ms",
            "-count",
            str(samples),
        ],
        cwd=ROOT / "go",
        env=env,
    )
    return _parse_go(stdout, sample_ms, samples)


def _ts_records(workloads: Path, sample_ms: int, samples: int) -> dict[tuple[str, str], dict[str, Any]]:
    _run(["npm", "run", "bench:build"], cwd=ROOT / "ts")
    stdout = _run(
        [
            "node",
            "dist-bench/bench/run.js",
            "--workloads",
            str(workloads),
            "--sample-ms",
            str(sample_ms),
            "--samples",
            str(samples),
        ],
        cwd=ROOT / "ts",
    )
    return _parse_jsonl(stdout, "ts")


def _python_records(
    workloads: Path, sample_ms: int, samples: int
) -> dict[tuple[str, str], dict[str, Any]]:
    env = os.environ.copy()
    source = str(ROOT / "python" / "src")
    current = env.get("PYTHONPATH")
    env["PYTHONPATH"] = source if not current else source + os.pathsep + current
    env["PYTHONDONTWRITEBYTECODE"] = "1"
    stdout = _run(
        [
            sys.executable,
            "-B",
            str(ROOT / "python" / "benchmarks" / "bench.py"),
            "--workloads",
            str(workloads),
            "--sample-ms",
            str(sample_ms),
            "--samples",
            str(samples),
        ],
        cwd=ROOT,
        env=env,
    )
    return _parse_jsonl(stdout, "python")


def _cpp_records(workloads: Path, sample_ms: int, samples: int) -> dict[tuple[str, str], dict[str, Any]]:
    build_dir = ROOT / "cpp" / "build" / "perf"
    _run(
        [
            "cmake",
            "-S",
            str(ROOT / "cpp"),
            "-B",
            str(build_dir),
            "-DCMAKE_BUILD_TYPE=Release",
        ],
        cwd=ROOT,
    )
    _run(
        ["cmake", "--build", str(build_dir), "--target", "oxa_bench", "--parallel", "1", "--config", "Release"],
        cwd=ROOT,
    )
    suffix = ".exe" if os.name == "nt" else ""
    binary = build_dir / f"oxa_bench{suffix}"
    if not binary.exists():
        binary = build_dir / "Release" / f"oxa_bench{suffix}"
    if not binary.exists():
        raise RuntimeError(f"cpp benchmark binary not found under {build_dir}")
    stdout = _run(
        [
            str(binary),
            "--workloads",
            str(workloads),
            "--sample-ms",
            str(sample_ms),
            "--samples",
            str(samples),
        ],
        cwd=ROOT,
    )
    return _parse_jsonl(stdout, "cpp")


def _rust_records(workloads: Path, sample_ms: int, samples: int) -> dict[tuple[str, str], dict[str, Any]]:
    env = os.environ.copy()
    env["CARGO_BUILD_JOBS"] = "1"
    stdout = _run(
        [
            "cargo",
            "run",
            "--release",
            "--example",
            "bench",
            "-p",
            "oxa-vectest",
            "--",
            "--workloads",
            str(workloads),
            "--sample-ms",
            str(sample_ms),
            "--samples",
            str(samples),
        ],
        cwd=ROOT / "rust",
        env=env,
    )
    return _parse_jsonl(stdout, "rust")


RUNNERS = {
    "go": _go_records,
    "ts": _ts_records,
    "python": _python_records,
    "cpp": _cpp_records,
    "rust": _rust_records,
}


def _expected_cases(manifest: dict[str, Any], language: str) -> set[tuple[str, str]]:
    expected: set[tuple[str, str]] = set()
    for workload in manifest["workloads"]:
        if language not in workload["languages"]:
            continue
        for operation in workload["operations"]:
            expected.add((workload["name"], operation))
    return expected


def _finalize(record: dict[str, Any]) -> dict[str, Any]:
    samples = sorted(float(value) for value in record["samples_ns_per_op"])
    record = dict(record)
    record["median_ns_per_op"] = statistics.median(samples)
    record["p95_ns_per_op"] = samples[max(0, math.ceil(0.95 * len(samples)) - 1)]
    record["min_ns_per_op"] = samples[0]
    return record


def _tool_versions(languages: list[str]) -> dict[str, str]:
    commands: dict[str, list[list[str]]] = {
        "go": [["go", "version"]],
        "ts": [["node", "--version"]],
        "python": [[sys.executable, "--version"]],
        "cpp": [["cmake", "--version"], ["g++", "--version"]],
        "rust": [["cargo", "--version"]],
    }
    versions: dict[str, str] = {}
    for language in languages:
        for command in commands.get(language, []):
            try:
                output = subprocess.run(
                    command, text=True, capture_output=True, timeout=10, check=False
                )
            except (OSError, subprocess.TimeoutExpired):
                continue
            first = (output.stdout or output.stderr).splitlines()
            if output.returncode == 0 and first:
                key = language if len(commands[language]) == 1 else f"{language}:{Path(command[0]).name}"
                versions[key] = first[0].strip()
    return versions


def _cpu_model() -> str:
    try:
        for line in Path("/proc/cpuinfo").read_text(encoding="utf-8").splitlines():
            if line.lower().startswith(("model name", "hardware")):
                _, _, value = line.partition(":")
                if value.strip():
                    return value.strip()
    except OSError:
        pass
    return platform.processor() or "unknown"


def _environment(languages: list[str]) -> dict[str, Any]:
    try:
        commit = _run(["git", "rev-parse", "HEAD"], cwd=ROOT).strip()
        commit = commit[:12] if commit else ""
    except RuntimeError:
        commit = ""
    try:
        version = json.loads((ROOT / "ts" / "package.json").read_text(encoding="utf-8"))["version"]
    except (OSError, KeyError, json.JSONDecodeError):
        version = ""
    return {
        "commit": commit,
        "version": version,
        "platform": platform.platform(),
        "machine": platform.machine(),
        "cpu_model": _cpu_model(),
        "cpu_count": os.cpu_count(),
        "python": platform.python_version(),
        "tools": _tool_versions(languages),
    }


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--workloads", type=Path, help="existing generated workload directory")
    parser.add_argument(
        "--languages",
        default=",".join(ALL_LANGUAGES),
        help=f"comma-separated runner subset from {','.join(ALL_LANGUAGES)}",
    )
    parser.add_argument("--sample-ms", type=int, default=100)
    parser.add_argument("--samples", type=int, default=5)
    parser.add_argument("--output", type=Path, help="write the combined JSON report here")
    args = parser.parse_args()

    languages = [item.strip() for item in args.languages.split(",") if item.strip()]
    unknown = [language for language in languages if language not in RUNNERS]
    if unknown:
        parser.error(f"unknown language(s): {', '.join(unknown)}")
    if not languages:
        parser.error("at least one language is required")
    if args.sample_ms <= 0 or args.samples <= 0:
        parser.error("--sample-ms and --samples must be positive")

    temporary: tempfile.TemporaryDirectory[str] | None = None
    if args.workloads is None:
        temporary = tempfile.TemporaryDirectory(prefix="oxa-bench-")
        workloads = Path(temporary.name)
        manifest = generate.generate_workloads(workloads)
    else:
        workloads = args.workloads.resolve()
        manifest_path = workloads / "manifest.json"
        if not manifest_path.is_file():
            print(f"run.py: generating missing workloads in {workloads}", file=sys.stderr)
            manifest = generate.generate_workloads(workloads)
        else:
            manifest = json.loads(manifest_path.read_text(encoding="utf-8"))

    try:
        records: dict[str, dict[tuple[str, str], dict[str, Any]]] = {}
        for language in languages:
            print(f"run.py: running {language} benchmarks", file=sys.stderr)
            parsed = RUNNERS[language](workloads, args.sample_ms, args.samples)
            expected = _expected_cases(manifest, language)
            missing = sorted(expected - set(parsed))
            extra = sorted(set(parsed) - expected)
            if missing or extra:
                raise RuntimeError(
                    f"{language}: result mismatch; missing={missing} extra={extra}"
                )
            records[language] = parsed

        results = []
        for language in languages:
            for workload in manifest["workloads"]:
                if language not in workload["languages"]:
                    continue
                for operation in workload["operations"]:
                    results.append(
                        _finalize(records[language][(workload["name"], operation)])
                    )

        report = {
            "schema_version": 1,
            "generated_at": datetime.now(timezone.utc).isoformat(timespec="seconds"),
            "sample_ms": args.sample_ms,
            "samples": args.samples,
            "environment": _environment(languages),
            "workloads": manifest["workloads"],
            "results": results,
        }

        print(
            f"{'language':<8} {'workload':<34} {'operation':<31} "
            f"{'median ns/op':>14} {'p95 ns/op':>14} {'B/op':>10} {'allocs/op':>9}"
        )
        for record in results:
            bytes_per_op = record.get("bytes_per_op")
            allocs_per_op = record.get("allocs_per_op")
            print(
                f"{record['language']:<8} {record['workload']:<34} {record['operation']:<31} "
                f"{record['median_ns_per_op']:>14,.1f} {record['p95_ns_per_op']:>14,.1f} "
                f"{'' if bytes_per_op is None else f'{bytes_per_op:,.0f}':>10} "
                f"{'' if allocs_per_op is None else f'{allocs_per_op:,.0f}':>9}"
            )

        if args.output is not None:
            args.output.parent.mkdir(parents=True, exist_ok=True)
            args.output.write_text(
                json.dumps(report, ensure_ascii=False, indent=2, sort_keys=True) + "\n",
                encoding="utf-8",
            )
            print(f"run.py: wrote {args.output}", file=sys.stderr)
    finally:
        if temporary is not None:
            temporary.cleanup()
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except RuntimeError as error:
        print(f"run.py: {error}", file=sys.stderr)
        raise SystemExit(1) from None
