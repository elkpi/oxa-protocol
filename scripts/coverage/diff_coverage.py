#!/usr/bin/env python3
"""Incremental (diff) line coverage for the oxa repository.

Shared, standard-library-only core used by the per-language collectors and
the CI workflow. Each language normalizes its test coverage to LCOV; this
script intersects the instrumented `DA:` lines with lines added by
`git diff -U0` against the base ref (merge-base for branches).
"""

from __future__ import annotations

import argparse
import json
import os
import re
import subprocess
import sys
import urllib.error
import urllib.request
from dataclasses import dataclass
from fnmatch import fnmatchcase
from pathlib import Path

GENERATED_MARKER = "DO NOT EDIT"
COMMENT_MARKER = "<!-- oxa-diff-coverage -->"
STATUS_CONTEXT = "diff-coverage-report"

HUNK_RE = re.compile(r"^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@")
GOPROFILE_RE = re.compile(
    r"^(?P<file>.+):(?P<start_line>\d+)\.\d+,(?P<end_line>\d+)\.\d+ \d+ (?P<count>\d+)$"
)


@dataclass(frozen=True)
class Language:
    name: str
    roots: tuple[str, ...]
    suffixes: tuple[str, ...]
    excludes: tuple[str, ...]
    lcov_base: str


LANGUAGES: dict[str, Language] = {
    "go": Language(
        name="go",
        roots=("go/*.go",),
        suffixes=(".go",),
        excludes=("*_test.go", "go/openai/codex/fields_generated.go"),
        lcov_base=".",
    ),
    "ts": Language(
        name="ts",
        roots=("ts/src/*.ts",),
        suffixes=(".ts",),
        excludes=("ts/src/generated/*", "*.generated.ts"),
        lcov_base="ts",
    ),
    "python": Language(
        name="python",
        roots=("python/src/oxa/*.py",),
        suffixes=(".py",),
        excludes=("python/src/oxa/openai/_codex_fields.py",),
        lcov_base="python",
    ),
    "rust": Language(
        name="rust",
        roots=("rust/crates/*/src/*.rs",),
        suffixes=(".rs",),
        excludes=("rust/crates/oxa-responses/src/codex_fields.rs",),
        lcov_base="rust",
    ),
    "cpp": Language(
        name="cpp",
        roots=("cpp/src/*", "cpp/include/*"),
        suffixes=(".cpp", ".hpp", ".h"),
        excludes=(
            "cpp/src/openai/codex_fields.hpp",
            "cpp/include/oxa/openai/codex_carrier.hpp",
        ),
        lcov_base="cpp",
    ),
}

LANGUAGE_ORDER: tuple[str, ...] = ("go", "ts", "python", "rust", "cpp")


def _run(cmd: list[str], *, cwd: Path | None = None, timeout: int = 1200) -> subprocess.CompletedProcess[str]:
    return subprocess.run(cmd, cwd=cwd, capture_output=True, text=True, timeout=timeout)


def resolve_repo_root(raw: str | None) -> Path:
    if raw:
        return Path(raw).resolve()
    proc = _run(["git", "rev-parse", "--show-toplevel"])
    if proc.returncode != 0:
        raise SystemExit("not inside a git repository; pass --repo-root")
    return Path(proc.stdout.strip()).resolve()


def is_source_file(lang: Language, path: str) -> bool:
    if not path.endswith(lang.suffixes):
        return False
    if not any(fnmatchcase(path, pattern) for pattern in lang.roots):
        return False
    return not any(fnmatchcase(path, pattern) for pattern in lang.excludes)


def git_merge_base(repo_root: Path, base_ref: str) -> str:
    proc = _run(["git", "merge-base", base_ref, "HEAD"], cwd=repo_root)
    if proc.returncode == 0 and proc.stdout.strip():
        return proc.stdout.strip()
    return base_ref


def parse_added_lines(repo_root: Path, base_ref: str, lang: Language) -> tuple[dict[str, set[int]], str]:
    merge_base = git_merge_base(repo_root, base_ref)
    proc = _run(
        [
            "git",
            "diff",
            "--unified=0",
            "--no-color",
            "--src-prefix=a/",
            "--dst-prefix=b/",
            "--diff-filter=d",
            merge_base,
            "--",
        ],
        cwd=repo_root,
    )
    if proc.returncode != 0:
        return {}, merge_base
    added: dict[str, set[int]] = {}
    current: str | None = None
    for line in proc.stdout.splitlines():
        if line.startswith("+++ b/"):
            path = line[len("+++ b/") :]
            current = path if is_source_file(lang, path) else None
            if current is not None:
                added.setdefault(current, set())
        elif line.startswith("+++ "):
            current = None
        elif current is not None:
            match = HUNK_RE.match(line)
            if match:
                start = int(match.group(1))
                count = int(match.group(2)) if match.group(2) is not None else 1
                if count > 0:
                    added[current].update(range(start, start + count))
    return added, merge_base


def _normalize_sf(sf: str, repo_root: Path, lang: Language) -> str | None:
    path = Path(sf)
    if path.is_absolute():
        candidate = path
    elif lang.lcov_base in ("", "."):
        candidate = repo_root / path
    else:
        candidate = repo_root / lang.lcov_base / path
    try:
        return candidate.resolve().relative_to(repo_root.resolve()).as_posix()
    except (ValueError, OSError):
        return None


def parse_lcov(lcov_path: Path, repo_root: Path, lang: Language) -> dict[str, dict[int, int]]:
    result: dict[str, dict[int, int]] = {}
    current_rel: str | None = None
    current_lines: dict[int, int] = {}

    def flush() -> None:
        nonlocal current_rel, current_lines
        if current_rel is not None:
            target = result.setdefault(current_rel, {})
            for line_no, hits in current_lines.items():
                target[line_no] = target.get(line_no, 0) + hits
        current_rel = None
        current_lines = {}

    for raw in lcov_path.read_text(encoding="utf-8").splitlines():
        if raw.startswith("SF:"):
            flush()
            current_rel = _normalize_sf(raw[3:].strip(), repo_root, lang)
        elif current_rel is not None and raw.startswith("DA:"):
            parts = raw[3:].strip().split(",")
            if len(parts) >= 2:
                try:
                    line_no, hits = int(parts[0]), int(parts[1])
                except ValueError:
                    continue
                current_lines[line_no] = current_lines.get(line_no, 0) + hits
        elif raw == "end_of_record":
            flush()
    flush()
    return result


def _go_module_path(repo_root: Path) -> str | None:
    gomod = repo_root / "go" / "go.mod"
    if not gomod.is_file():
        return None
    for line in gomod.read_text(encoding="utf-8").splitlines():
        if line.startswith("module "):
            return line[len("module ") :].strip()
    return None


def convert_go_coverprofile(profile_path: Path, repo_root: Path, out_path: Path) -> None:
    module = _go_module_path(repo_root)
    blocks: dict[str, dict[int, int]] = {}
    for raw in profile_path.read_text(encoding="utf-8").splitlines():
        if not raw or raw.startswith("mode:"):
            continue
        match = GOPROFILE_RE.match(raw)
        if not match:
            continue
        file_name = match.group("file")
        if module and file_name.startswith(module + "/"):
            rel = "go/" + file_name[len(module) + 1 :]
        elif file_name.startswith("go/"):
            rel = file_name
        else:
            rel = "go/" + file_name
        start = int(match.group("start_line"))
        end = int(match.group("end_line"))
        count = int(match.group("count"))
        target = blocks.setdefault(rel, {})
        for line_no in range(start, end + 1):
            target[line_no] = target.get(line_no, 0) + count

    lines: list[str] = []
    for rel in sorted(blocks):
        lines.append(f"SF:{rel}")
        for line_no in sorted(blocks[rel]):
            lines.append(f"DA:{line_no},{blocks[rel][line_no]}")
        lines.append("end_of_record")
    out_path.parent.mkdir(parents=True, exist_ok=True)
    out_path.write_text("\n".join(lines) + ("\n" if lines else ""), encoding="utf-8")


def format_ranges(lines: list[int]) -> str:
    if not lines:
        return ""
    ranges: list[str] = []
    start = prev = lines[0]
    for n in lines[1:]:
        if n == prev + 1:
            prev = n
            continue
        ranges.append(f"{start}-{prev}" if start != prev else f"{start}")
        start = prev = n
    ranges.append(f"{start}-{prev}" if start != prev else f"{start}")
    return ",".join(ranges)


def build_report(
    lang: Language,
    added: dict[str, set[int]],
    lcov_lines: dict[str, dict[int, int]],
    *,
    base: str,
    merge_base: str,
    min_pct: float,
    enforced: bool,
) -> dict:
    files: list[dict] = []
    total_coverable = 0
    total_covered = 0
    for path in sorted(added):
        if not is_source_file(lang, path):
            continue
        instrumented = lcov_lines.get(path, {})
        coverable = sorted(line for line in added[path] if line in instrumented)
        if not coverable:
            continue
        covered = [line for line in coverable if instrumented[line] > 0]
        uncovered = [line for line in coverable if instrumented[line] <= 0]
        pct = round(len(covered) / len(coverable) * 100, 2)
        total_coverable += len(coverable)
        total_covered += len(covered)
        files.append(
            {
                "path": path,
                "covered": len(covered),
                "coverable": len(coverable),
                "pct": pct,
                "uncovered_ranges": format_ranges(uncovered),
            }
        )
    pct = round(total_covered / total_coverable * 100, 2) if total_coverable else 0.0
    no_lines = total_coverable == 0
    meets_threshold = no_lines or pct >= min_pct
    return {
        "lang": lang.name,
        "base": base,
        "merge_base": merge_base,
        "min_pct": float(min_pct),
        "enforced": bool(enforced),
        "covered": total_covered,
        "coverable": total_coverable,
        "pct": pct,
        "no_lines": no_lines,
        "skipped": False,
        "meets_threshold": meets_threshold,
        "ok": meets_threshold or not enforced,
        "files": files,
    }


def no_lines_report(
    lang: str,
    *,
    base: str,
    merge_base: str,
    min_pct: float,
    enforced: bool,
    skipped: bool = False,
) -> dict:
    return {
        "lang": lang,
        "base": base,
        "merge_base": merge_base,
        "min_pct": float(min_pct),
        "enforced": bool(enforced),
        "covered": 0,
        "coverable": 0,
        "pct": 0.0,
        "no_lines": True,
        "skipped": bool(skipped),
        "meets_threshold": True,
        "ok": True,
        "files": [],
    }


def merge_reports(
    reports: list[dict],
    *,
    min_pct: float,
    enforced: bool,
    expected: tuple[str, ...] | list[str] = LANGUAGE_ORDER,
) -> dict:
    by_lang: dict[str, dict] = {}
    for report in reports:
        name = report.get("lang")
        if name in LANGUAGES:
            by_lang[name] = report
    ordered: list[dict] = []
    total_covered = 0
    total_coverable = 0
    for name in expected:
        if name not in by_lang:
            continue
        report = dict(by_lang[name])
        report["min_pct"] = float(min_pct)
        report["enforced"] = bool(enforced)
        no_lines = bool(report.get("no_lines"))
        pct = float(report.get("pct", 0.0))
        report["meets_threshold"] = no_lines or pct >= min_pct
        report["ok"] = report["meets_threshold"] or not enforced
        ordered.append(report)
        total_covered += int(report.get("covered", 0))
        total_coverable += int(report.get("coverable", 0))
    missing = [name for name in expected if name not in by_lang]
    pct = round(total_covered / total_coverable * 100, 2) if total_coverable else 0.0
    all_meet = bool(ordered) and not missing and all(r["meets_threshold"] for r in ordered)
    no_lines = bool(ordered) and not missing and all(r.get("no_lines") for r in ordered)
    return {
        "base": ordered[0]["base"] if ordered else "",
        "merge_base": ordered[0]["merge_base"] if ordered else "",
        "min_pct": float(min_pct),
        "enforced": bool(enforced),
        "covered": total_covered,
        "coverable": total_coverable,
        "pct": pct,
        "no_lines": no_lines,
        "meets_threshold": all_meet,
        "ok": not missing and (all_meet or not enforced),
        "missing": missing,
        "languages": ordered,
    }


def render_markdown(summary: dict, run_url: str = "") -> str:
    lines = [COMMENT_MARKER, "## 增量单测覆盖率", ""]
    missing = summary.get("missing") or []
    trial = not summary.get("enforced", True)
    if summary.get("no_lines") and not missing:
        lines.append("- 本次改动没有可执行变更行，视为 **PASS** ✅")
    else:
        icon = "✅" if summary.get("ok") else "❌"
        if missing:
            verdict = "未达标"
        elif trial and not summary.get("meets_threshold"):
            verdict = "未达标（试运行，不阻断）"
        elif trial:
            verdict = "通过（试运行）"
        else:
            verdict = "通过" if summary.get("ok") else "未达标"
        lines.append(
            f"- **合计覆盖率：{summary['pct']:.2f}%（{summary['covered']}/{summary['coverable']}）**"
            f"　|　门槛：{summary['min_pct']:.2f}%（按语言）　|　结果：{icon} {verdict}"
        )
    if trial:
        lines.append("- ⚠️ 试运行（未达标不阻断）：设置 `COVERAGE_ENFORCE=1` 启用门禁")
    if missing:
        lines.append(f"- 缺少报告：{', '.join(f'`{name}`' for name in missing)}（测试/采集失败）")
    link = f"　·　[查看运行详情]({run_url})" if run_url else ""
    merge_base = summary.get("merge_base", "") or ""
    lines.append(f"- 对比基准：`{summary.get('base', '')}`（merge-base `{merge_base[:8]}`）{link}")
    lines.append("")
    if summary.get("languages"):
        lines.append("| 语言 | 覆盖行 / 可执行变更行 | 覆盖率 | 门槛 | 结果 |")
        lines.append("|---|---:|---:|---:|---|")
        for report in summary["languages"]:
            if report.get("no_lines"):
                lines.append(
                    f"| {report['lang']} | 0/0 | - | {report['min_pct']:.2f}% | ✅ 无变更可执行行 |"
                )
                continue
            icon = "✅" if report.get("ok") else "❌"
            if report.get("meets_threshold"):
                status = "通过"
            elif not report.get("enforced", True):
                status = "未达标（试运行）"
            else:
                status = "未达标"
            lines.append(
                f"| {report['lang']} | {report['covered']}/{report['coverable']} | "
                f"{report['pct']:.2f}% | {report['min_pct']:.2f}% | {icon} {status} |"
            )
        for name in missing:
            lines.append(f"| {name} | - | - | {summary['min_pct']:.2f}% | ❌ 缺失 |")
        lines.append("")
        for report in summary["languages"]:
            if not report.get("files"):
                continue
            lines.append(f"<details><summary>{report['lang']} 文件明细</summary>")
            lines.append("")
            lines.append("| 文件 | 覆盖行 / 可执行变更行 | 覆盖率 | 未覆盖行 |")
            lines.append("|---|---:|---:|---|")
            for f in report["files"]:
                uncovered = f"`{f['uncovered_ranges']}`" if f["uncovered_ranges"] else "-"
                lines.append(
                    f"| `{f['path']}` | {f['covered']}/{f['coverable']} | {f['pct']:.2f}% | {uncovered} |"
                )
            lines.append("")
            lines.append("</details>")
            lines.append("")
    return "\n".join(lines).rstrip() + "\n"


def status_description(summary: dict) -> str:
    missing = summary.get("missing") or []
    if missing:
        return f"增量覆盖率：缺少报告 {', '.join(missing)}（测试/采集失败）"[:140]
    label = "增量覆盖率（试运行）" if not summary.get("enforced", True) else "增量覆盖率"
    parts = [f"合计 {summary['pct']:.2f}%"]
    for report in summary.get("languages", []):
        parts.append(f"{report['lang']} {report['pct']:.2f}%")
    return (f"{label} " + "，".join(parts))[:140]


def github_api(method: str, url: str, token: str, payload: dict | None = None):
    data = json.dumps(payload).encode("utf-8") if payload is not None else None
    req = urllib.request.Request(url, data=data, method=method)
    req.add_header("Authorization", f"Bearer {token}")
    req.add_header("Accept", "application/vnd.github+json")
    req.add_header("X-GitHub-Api-Version", "2022-11-28")
    req.add_header("Content-Type", "application/json")
    with urllib.request.urlopen(req, timeout=30) as resp:
        body = resp.read().decode("utf-8")
        return json.loads(body) if body else {}


def _run_url_from_env() -> str:
    repo = os.environ.get("GITHUB_REPOSITORY", "")
    run_id = os.environ.get("GITHUB_RUN_ID", "")
    if not repo or not run_id:
        return ""
    server_url = os.environ.get("GITHUB_SERVER_URL", "https://github.com")
    return f"{server_url}/{repo}/actions/runs/{run_id}"


def publish_github_report(summary: dict) -> None:
    token = os.environ.get("GITHUB_TOKEN", "")
    repo = os.environ.get("GITHUB_REPOSITORY", "")
    if not token or not repo:
        print("未设置 GITHUB_TOKEN / GITHUB_REPOSITORY，跳过 PR 评论与状态上报")
        return
    api_base = os.environ.get("GITHUB_API_URL", "https://api.github.com").rstrip("/")
    event_name = os.environ.get("GITHUB_EVENT_NAME", "")
    event: dict = {}
    event_path = os.environ.get("GITHUB_EVENT_PATH", "")
    if event_path and os.path.exists(event_path):
        try:
            event = json.loads(Path(event_path).read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError):
            event = {}
    run_url = _run_url_from_env()
    head_sha = (event.get("pull_request") or {}).get("head", {}).get("sha") or event.get("after")
    if not head_sha:
        proc = _run(["git", "rev-parse", "HEAD"])
        head_sha = proc.stdout.strip() if proc.returncode == 0 else ""
    try:
        if event_name == "pull_request":
            pr_number = (event.get("pull_request") or {}).get("number")
            if pr_number:
                md = render_markdown(summary, run_url)
                comments = github_api(
                    "GET",
                    f"{api_base}/repos/{repo}/issues/{pr_number}/comments?per_page=100",
                    token,
                )
                existing = next(
                    (c for c in comments if COMMENT_MARKER in (c.get("body") or "")),
                    None,
                )
                if existing:
                    github_api(
                        "PATCH",
                        f"{api_base}/repos/{repo}/issues/comments/{existing['id']}",
                        token,
                        {"body": md},
                    )
                else:
                    github_api(
                        "POST",
                        f"{api_base}/repos/{repo}/issues/{pr_number}/comments",
                        token,
                        {"body": md},
                    )
                print(f"PR #{pr_number} 覆盖率评论已更新")
        desc = status_description(summary)[:140]
        github_api(
            "POST",
            f"{api_base}/repos/{repo}/statuses/{head_sha}",
            token,
            {
                "context": STATUS_CONTEXT,
                "state": "success" if summary.get("ok") else "failure",
                "description": desc,
                "target_url": run_url or None,
            },
        )
        print(f"Commit status 已上报: {desc}")
    except (urllib.error.URLError, urllib.error.HTTPError, OSError, KeyError) as exc:
        print(f"WARNING: 上报覆盖率到 PR 失败（不影响测试结果判定）: {exc}", file=sys.stderr)


def print_report_text(report: dict) -> None:
    for f in report["files"]:
        extra = f"  未覆盖行: {f['uncovered_ranges']}" if f["uncovered_ranges"] else ""
        print(f"  {f['path']}: {f['covered']}/{f['coverable']} ({f['pct']:.2f}%){extra}")
    prefix = f"[{report['lang']}] "
    if report["no_lines"]:
        print(f"{prefix}无变更可执行行，视为通过")
    else:
        verdict = "PASS" if report["ok"] else "FAIL"
        print(
            f"{prefix}增量覆盖率: {report['covered']}/{report['coverable']} = "
            f"{report['pct']:.2f}%（门槛 {report['min_pct']:.2f}%）→ {verdict}"
        )


def _print_merge_text(summary: dict) -> None:
    for report in summary.get("languages", []):
        print_report_text(report)
    for name in summary.get("missing", []):
        print(f"[{name}] 缺少报告（测试/采集失败）")
    verdict = "PASS" if summary["ok"] else "FAIL"
    print(
        f"合计增量覆盖率: {summary['covered']}/{summary['coverable']} = "
        f"{summary['pct']:.2f}%（门槛 {summary['min_pct']:.2f}%）→ {verdict}"
    )


def _write_json(path: Path, data: dict) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(data, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


def _default_min() -> float:
    return float(os.environ.get("COVERAGE_MIN", "80"))


def _default_enforce() -> bool:
    return os.environ.get("COVERAGE_ENFORCE", "1") not in ("0", "false", "False", "")


def _enforce_arg(value: str) -> bool:
    if value in ("1", "true", "True"):
        return True
    if value in ("0", "false", "False"):
        return False
    raise argparse.ArgumentTypeError("expected 0 or 1")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Incremental (diff) line coverage for oxa")
    parser.add_argument("--repo-root", default=None, help="repository root (default: git toplevel)")
    sub = parser.add_subparsers(dest="command", required=True)

    p_changed = sub.add_parser("changed", help="detect changed source lines")
    p_changed.add_argument("--lang", required=True, choices=LANGUAGE_ORDER)
    p_changed.add_argument("--base", default=os.environ.get("COVERAGE_BASE", "HEAD"))
    p_changed.add_argument("--min", type=float, default=_default_min())
    p_changed.add_argument("--enforce", type=_enforce_arg, default=_default_enforce())
    p_changed.add_argument("--out", default=None)
    p_changed.add_argument("--github-output", action="store_true")

    p_analyze = sub.add_parser("analyze", help="compute diff coverage from an LCOV file")
    p_analyze.add_argument("--lang", required=True, choices=LANGUAGE_ORDER)
    p_analyze.add_argument("--lcov", required=True)
    p_analyze.add_argument("--base", default=os.environ.get("COVERAGE_BASE", "HEAD"))
    p_analyze.add_argument("--min", type=float, default=_default_min())
    p_analyze.add_argument("--enforce", type=_enforce_arg, default=_default_enforce())
    p_analyze.add_argument("--out", required=True)

    p_convert = sub.add_parser("convert-go", help="convert a Go coverprofile to LCOV")
    p_convert.add_argument("--input", required=True)
    p_convert.add_argument("--output", required=True)

    p_merge = sub.add_parser("merge", help="merge per-language reports")
    p_merge.add_argument("--reports-dir", required=True)
    p_merge.add_argument("--min", type=float, default=_default_min())
    p_merge.add_argument("--enforce", type=_enforce_arg, default=_default_enforce())
    p_merge.add_argument("--out", required=True)
    p_merge.add_argument("--markdown", required=True)

    p_publish = sub.add_parser("publish", help="publish a merged report to GitHub")
    p_publish.add_argument("--report", required=True)

    p_local = sub.add_parser("local", help="run collectors and compute coverage locally")
    p_local.add_argument("langs", help="comma-separated language list or 'all'")
    p_local.add_argument("base", nargs="?", default="HEAD")
    p_local.add_argument("--min", type=float, default=_default_min())
    p_local.add_argument("--enforce", type=_enforce_arg, default=_default_enforce())

    args = parser.parse_args(argv)

    if args.command == "convert-go":
        repo_root = resolve_repo_root(args.repo_root)
        convert_go_coverprofile(Path(args.input), repo_root, Path(args.output))
        return 0

    if args.command == "changed":
        repo_root = resolve_repo_root(args.repo_root)
        lang = LANGUAGES[args.lang]
        added, merge_base = parse_added_lines(repo_root, args.base, lang)
        has_changes = any(added.values())
        if not has_changes and args.out:
            report = no_lines_report(
                lang.name,
                base=args.base,
                merge_base=merge_base,
                min_pct=args.min,
                enforced=args.enforce,
                skipped=True,
            )
            _write_json(Path(args.out), report)
        if args.github_output:
            gh_output = os.environ.get("GITHUB_OUTPUT", "")
            if gh_output:
                with open(gh_output, "a", encoding="utf-8") as fh:
                    fh.write(f"has_changes={'true' if has_changes else 'false'}\n")
                    fh.write(f"merge_base={merge_base}\n")
        print(
            json.dumps(
                {"lang": lang.name, "has_changes": has_changes, "merge_base": merge_base},
                ensure_ascii=False,
            )
        )
        return 0

    if args.command == "analyze":
        repo_root = resolve_repo_root(args.repo_root)
        lang = LANGUAGES[args.lang]
        added, merge_base = parse_added_lines(repo_root, args.base, lang)
        lcov_lines = parse_lcov(Path(args.lcov), repo_root, lang)
        report = build_report(
            lang,
            added,
            lcov_lines,
            base=args.base,
            merge_base=merge_base,
            min_pct=args.min,
            enforced=args.enforce,
        )
        _write_json(Path(args.out), report)
        print_report_text(report)
        return 0 if report["ok"] else 1

    if args.command == "merge":
        reports_path = Path(args.reports_dir)
        reports: list[dict] = []
        if reports_path.is_dir():
            for path in sorted(reports_path.glob("report-*.json")):
                try:
                    data = json.loads(path.read_text(encoding="utf-8"))
                except (OSError, json.JSONDecodeError) as exc:
                    print(f"WARNING: 忽略无法解析的报告 {path}: {exc}", file=sys.stderr)
                    continue
                if isinstance(data, dict) and "lang" in data:
                    reports.append(data)
        summary = merge_reports(reports, min_pct=args.min, enforced=args.enforce)
        md = render_markdown(summary, _run_url_from_env())
        _write_json(Path(args.out), summary)
        md_path = Path(args.markdown)
        md_path.parent.mkdir(parents=True, exist_ok=True)
        md_path.write_text(md, encoding="utf-8")
        step_summary = os.environ.get("GITHUB_STEP_SUMMARY", "")
        if step_summary:
            with open(step_summary, "a", encoding="utf-8") as fh:
                fh.write(md)
        _print_merge_text(summary)
        return 0 if summary["ok"] else 1

    if args.command == "publish":
        report_path = Path(args.report)
        if not report_path.is_file():
            print(f"未找到 {report_path}（测试或构建阶段已提前失败），跳过上报")
            return 0
        try:
            summary = json.loads(report_path.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError) as exc:
            print(f"WARNING: 无法读取 {report_path}: {exc}", file=sys.stderr)
            return 0
        publish_github_report(summary)
        return 0

    if args.command == "local":
        repo_root = resolve_repo_root(args.repo_root)
        if args.langs == "all":
            langs = list(LANGUAGE_ORDER)
        else:
            langs = [part.strip() for part in args.langs.split(",") if part.strip()]
            unknown = [name for name in langs if name not in LANGUAGES]
            if unknown:
                print(f"unknown language: {', '.join(unknown)}", file=sys.stderr)
                return 2
            if not langs:
                print("no languages selected", file=sys.stderr)
                return 2
        coverage_dir = repo_root / "coverage"
        coverage_dir.mkdir(parents=True, exist_ok=True)
        reports: list[dict] = []
        for name in langs:
            lang = LANGUAGES[name]
            added, merge_base = parse_added_lines(repo_root, args.base, lang)
            report_path = coverage_dir / f"report-{name}.json"
            if not any(added.values()):
                report = no_lines_report(
                    lang.name,
                    base=args.base,
                    merge_base=merge_base,
                    min_pct=args.min,
                    enforced=args.enforce,
                    skipped=True,
                )
                _write_json(report_path, report)
                reports.append(report)
                continue
            collector = repo_root / "scripts" / "coverage" / f"collect-{name}.sh"
            env = dict(os.environ)
            env["OXA_ROOT"] = str(repo_root)
            result = subprocess.run(["bash", str(collector)], cwd=repo_root, env=env)
            if result.returncode != 0:
                print(
                    f"[{name}] collector failed with exit code {result.returncode}",
                    file=sys.stderr,
                )
                return result.returncode
            lcov_path = coverage_dir / f"{name}.lcov"
            lcov_lines = parse_lcov(lcov_path, repo_root, lang)
            report = build_report(
                lang,
                added,
                lcov_lines,
                base=args.base,
                merge_base=merge_base,
                min_pct=args.min,
                enforced=args.enforce,
            )
            _write_json(report_path, report)
            reports.append(report)
        summary = merge_reports(
            reports, min_pct=args.min, enforced=args.enforce, expected=tuple(langs)
        )
        md = render_markdown(summary)
        _write_json(coverage_dir / "report.json", summary)
        (coverage_dir / "report.md").write_text(md, encoding="utf-8")
        _print_merge_text(summary)
        return 0 if summary["ok"] else 1

    parser.error(f"unknown command: {args.command}")
    return 2


if __name__ == "__main__":
    sys.exit(main())
