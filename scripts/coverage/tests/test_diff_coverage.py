from __future__ import annotations

import contextlib
import io
import json
import os
import shutil
import subprocess
import sys
import tempfile
import textwrap
import unittest
import urllib.error
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import diff_coverage as dc  # noqa: E402

REPO_ROOT = Path(__file__).resolve().parents[3]


def git(repo: Path, *args: str) -> str:
    result = subprocess.run(
        [
            "git",
            "-C",
            str(repo),
            "-c",
            "user.name=coverage-test",
            "-c",
            "user.email=coverage-test@example.com",
            *args,
        ],
        check=True,
        capture_output=True,
        text=True,
    )
    return result.stdout.strip()


def init_repo(files: dict[str, str]) -> Path:
    repo = Path(tempfile.mkdtemp(prefix="oxa-cov-repo-"))
    git(repo, "init", "-q")
    for rel, content in files.items():
        path = repo / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8")
    git(repo, "add", ".")
    git(repo, "commit", "-q", "-m", "init")
    return repo


class LanguageFilterTests(unittest.TestCase):
    def test_is_source_file_filters_tests_and_generated(self) -> None:
        included = {
            "go": ["go/ir/a.go", "go/openai/codex/inspect.go"],
            "ts": ["ts/src/ir/types.ts", "ts/src/openai/codex/index.ts"],
            "python": ["python/src/oxa/ir/types.py"],
            "rust": ["rust/crates/oxa-ir/src/lib.rs", "rust/crates/oxa-ir/src/deep/mod.rs"],
            "cpp": ["cpp/src/ir.cpp", "cpp/include/oxa/ir.hpp"],
        }
        excluded = {
            "go": ["go/ir/a_test.go", "go/openai/codex/fields_generated.go"],
            "ts": [
                "ts/src/generated/ir-schema.ts",
                "ts/src/openai/codex/fields.generated.ts",
                "ts/test/foo.test.ts",
            ],
            "python": ["python/src/oxa/openai/_codex_fields.py", "python/tests/test_smoke.py"],
            "rust": [
                "rust/crates/oxa-responses/src/codex_fields.rs",
                "rust/crates/oxa-ir/tests/vectors.rs",
                "rust/crates/oxa-ir/examples/bench.rs",
            ],
            "cpp": [
                "cpp/src/openai/codex_fields.hpp",
                "cpp/tests/test_ir.cpp",
                "cpp/benchmarks/bench.cpp",
            ],
        }
        for name, paths in included.items():
            lang = dc.LANGUAGES[name]
            for path in paths:
                self.assertTrue(dc.is_source_file(lang, path), f"{name}: {path}")
        for name, paths in excluded.items():
            lang = dc.LANGUAGES[name]
            for path in paths:
                self.assertFalse(dc.is_source_file(lang, path), f"{name}: {path}")

    def test_generated_markers_are_excluded(self) -> None:
        scan_dirs = {
            "go": ["go"],
            "ts": ["ts/src"],
            "python": ["python/src/oxa"],
            "rust": ["rust/crates"],
            "cpp": ["cpp/src", "cpp/include"],
        }
        found = 0
        for name, dirs in scan_dirs.items():
            lang = dc.LANGUAGES[name]
            for directory in dirs:
                base = REPO_ROOT / directory
                if not base.is_dir():
                    continue
                for path in base.rglob("*"):
                    if not path.is_file():
                        continue
                    try:
                        head = "".join(
                            path.read_text(encoding="utf-8", errors="ignore").splitlines(True)[:5]
                        )
                    except OSError:
                        continue
                    if "DO NOT EDIT" not in head:
                        continue
                    found += 1
                    rel = path.relative_to(REPO_ROOT).as_posix()
                    self.assertFalse(dc.is_source_file(lang, rel), rel)
        self.assertGreater(found, 0)


class DiffParsingTests(unittest.TestCase):
    def test_parse_added_lines_hunks_new_deleted_rename(self) -> None:
        repo = init_repo(
            {
                "go/a.go": "package a\n\nfunc A() int {\n\treturn 1\n}\n",
                "go/b.go": "package a\n\nfunc B() {}\n",
                "go/c.go": "package a\n\nfunc C() {}\n",
                "docs/x.md": "# doc\n",
            }
        )
        self.addCleanup(shutil.rmtree, repo, ignore_errors=True)
        (repo / "go/a.go").write_text("package a\n\nfunc A() int {\n\tx := 1\n\treturn x + 2\n}\n")
        (repo / "go/b.go").unlink()
        git(repo, "mv", "go/c.go", "go/d.go")
        with open(repo / "go/d.go", "a", encoding="utf-8") as fh:
            fh.write("\nfunc D() {}\n")
        (repo / "go/new.go").write_text("package a\n\nfunc N() {}\n")
        git(repo, "add", "-N", "go/new.go")
        (repo / "docs/x.md").write_text("# doc\n\nmore\n")

        added, merge_base = dc.parse_added_lines(repo, "HEAD", dc.LANGUAGES["go"])

        self.assertEqual(merge_base, git(repo, "rev-parse", "HEAD"))
        self.assertNotIn("go/b.go", added)
        self.assertNotIn("docs/x.md", added)
        self.assertNotIn("go/c.go", added)
        self.assertEqual(added["go/new.go"], {1, 2, 3})
        self.assertEqual(added["go/a.go"], {4, 5})
        self.assertIn(5, added["go/d.go"])

    def test_parse_added_lines_falls_back_when_merge_base_fails(self) -> None:
        repo = init_repo({"go/a.go": "package a\n"})
        self.addCleanup(shutil.rmtree, repo, ignore_errors=True)

        added, merge_base = dc.parse_added_lines(
            repo, "definitely-not-a-ref", dc.LANGUAGES["go"]
        )

        self.assertEqual(merge_base, "definitely-not-a-ref")
        self.assertEqual(added, {})


class LcovTests(unittest.TestCase):
    def test_parse_lcov_relative_base_absolute_and_merge_hits(self) -> None:
        repo = Path(tempfile.mkdtemp(prefix="oxa-cov-lcov-"))
        self.addCleanup(shutil.rmtree, repo, ignore_errors=True)
        (repo / "ts/src").mkdir(parents=True)
        (repo / "go").mkdir()
        lcov = repo / "cov.lcov"
        lcov.write_text(
            textwrap.dedent(
                f"""\
                SF:src/ir/types.ts
                DA:10,1
                DA:10,2
                DA:11,0
                end_of_record
                SF:{repo}/go/ir/a.go
                DA:3,1
                end_of_record
                SF:/outside/elsewhere.go
                DA:1,1
                end_of_record
                """
            ),
            encoding="utf-8",
        )

        lines = dc.parse_lcov(lcov, repo, dc.LANGUAGES["ts"])

        self.assertEqual(lines["ts/src/ir/types.ts"], {10: 3, 11: 0})
        self.assertEqual(lines["go/ir/a.go"], {3: 1})
        self.assertNotIn("/outside/elsewhere.go", lines)


class GoCoverprofileTests(unittest.TestCase):
    def test_convert_go_coverprofile_maps_module_and_merges_blocks(self) -> None:
        repo = init_repo({"go/go.mod": "module example.com/oxa/go/v4\n\ngo 1.23\n"})
        self.addCleanup(shutil.rmtree, repo, ignore_errors=True)
        profile = repo / "go.coverprofile"
        profile.write_text(
            textwrap.dedent(
                """\
                mode: atomic
                example.com/oxa/go/v4/ir/a.go:3.10,5.2 1 1
                example.com/oxa/go/v4/ir/a.go:3.10,5.2 1 2
                example.com/oxa/go/v4/ir/b.go:7.1,8.2 1 0
                """
            ),
            encoding="utf-8",
        )
        out = repo / "coverage" / "go.lcov"

        dc.convert_go_coverprofile(profile, repo, out)

        text = out.read_text(encoding="utf-8")
        self.assertNotIn("example.com", text)
        lines = dc.parse_lcov(out, repo, dc.LANGUAGES["go"])
        self.assertEqual(lines["go/ir/a.go"], {3: 3, 4: 3, 5: 3})
        self.assertEqual(lines["go/ir/b.go"], {7: 0, 8: 0})


class ReportTests(unittest.TestCase):
    def test_build_report_threshold_trial_no_lines(self) -> None:
        lang = dc.LANGUAGES["go"]
        added = {"go/a.go": {1, 2, 3}}
        lcov = {"go/a.go": {1: 1, 2: 0}}

        report = dc.build_report(
            lang, added, lcov, base="main", merge_base="abc", min_pct=80.0, enforced=True
        )
        self.assertEqual(report["covered"], 1)
        self.assertEqual(report["coverable"], 2)
        self.assertEqual(report["pct"], 50.0)
        self.assertEqual(report["files"][0]["uncovered_ranges"], "2")
        self.assertFalse(report["meets_threshold"])
        self.assertFalse(report["ok"])

        trial = dc.build_report(
            lang, added, lcov, base="main", merge_base="abc", min_pct=80.0, enforced=False
        )
        self.assertFalse(trial["meets_threshold"])
        self.assertTrue(trial["ok"])

        comment_only = dc.build_report(
            lang, {"go/a.go": {9}}, lcov, base="main", merge_base="abc", min_pct=80.0, enforced=True
        )
        self.assertTrue(comment_only["no_lines"])
        self.assertTrue(comment_only["ok"])
        self.assertEqual(comment_only["pct"], 0.0)
        self.assertEqual(comment_only["files"], [])

    def test_format_ranges_compresses_runs(self) -> None:
        self.assertEqual(dc.format_ranges([2, 3, 5]), "2-3,5")
        self.assertEqual(dc.format_ranges([]), "")


class CliTests(unittest.TestCase):
    def test_cli_changed_no_source_changes_writes_no_lines_report(self) -> None:
        repo = init_repo({"docs/x.md": "# doc\n"})
        self.addCleanup(shutil.rmtree, repo, ignore_errors=True)
        (repo / "docs/x.md").write_text("# doc\n\nmore\n")
        out = repo / "report.json"
        gh_out = repo / "gh_output.txt"
        gh_out.touch()

        with mock.patch.dict(os.environ, {"GITHUB_OUTPUT": str(gh_out)}, clear=False):
            rc = dc.main(
                [
                    "--repo-root",
                    str(repo),
                    "changed",
                    "--lang",
                    "go",
                    "--base",
                    "HEAD",
                    "--min",
                    "80",
                    "--enforce",
                    "0",
                    "--out",
                    str(out),
                    "--github-output",
                ]
            )

        self.assertEqual(rc, 0)
        self.assertIn("has_changes=false", gh_out.read_text(encoding="utf-8"))
        report = json.loads(out.read_text(encoding="utf-8"))
        self.assertTrue(report["no_lines"])
        self.assertTrue(report["skipped"])
        self.assertTrue(report["ok"])

    def test_cli_analyze_exit_codes(self) -> None:
        repo = init_repo({"go/a.go": "package a\n"})
        self.addCleanup(shutil.rmtree, repo, ignore_errors=True)
        (repo / "go/a.go").write_text("package a\n\nfunc A() int {\n\treturn 1\n}\n")
        lcov = repo / "go.lcov"
        lcov.write_text("SF:go/a.go\nDA:3,1\nDA:4,0\nend_of_record\n", encoding="utf-8")

        trial_out = repo / "trial.json"
        rc_trial = dc.main(
            [
                "--repo-root",
                str(repo),
                "analyze",
                "--lang",
                "go",
                "--lcov",
                str(lcov),
                "--base",
                "HEAD",
                "--min",
                "80",
                "--enforce",
                "0",
                "--out",
                str(trial_out),
            ]
        )
        self.assertEqual(rc_trial, 0)
        trial = json.loads(trial_out.read_text(encoding="utf-8"))
        self.assertFalse(trial["meets_threshold"])
        self.assertTrue(trial["ok"])

        enforce_out = repo / "enforce.json"
        rc_enforce = dc.main(
            [
                "--repo-root",
                str(repo),
                "analyze",
                "--lang",
                "go",
                "--lcov",
                str(lcov),
                "--base",
                "HEAD",
                "--min",
                "80",
                "--enforce",
                "1",
                "--out",
                str(enforce_out),
            ]
        )
        self.assertEqual(rc_enforce, 1)
        enforced = json.loads(enforce_out.read_text(encoding="utf-8"))
        self.assertFalse(enforced["meets_threshold"])
        self.assertFalse(enforced["ok"])


def make_report(
    lang: str,
    *,
    covered: int = 0,
    coverable: int = 0,
    pct: float = 0.0,
    no_lines: bool = True,
    files: list[dict] | None = None,
    enforced: bool = False,
) -> dict:
    return {
        "lang": lang,
        "base": "origin/main",
        "merge_base": "abcdef1234567890",
        "min_pct": 80.0,
        "enforced": enforced,
        "covered": covered,
        "coverable": coverable,
        "pct": pct,
        "no_lines": no_lines,
        "skipped": False,
        "meets_threshold": no_lines or pct >= 80.0,
        "ok": True,
        "files": files or [],
    }


def five_reports(*, go_pct: float = 100.0, enforced: bool = False) -> list[dict]:
    reports: list[dict] = []
    for name in dc.LANGUAGE_ORDER:
        if name == "go" and go_pct < 100.0:
            reports.append(
                make_report(
                    name,
                    covered=1,
                    coverable=2,
                    pct=go_pct,
                    no_lines=False,
                    files=[
                        {
                            "path": "go/a.go",
                            "covered": 1,
                            "coverable": 2,
                            "pct": go_pct,
                            "uncovered_ranges": "2",
                        }
                    ],
                    enforced=enforced,
                )
            )
        elif name == "go":
            reports.append(make_report(name, covered=2, coverable=2, pct=100.0, no_lines=False))
        else:
            reports.append(make_report(name))
    return reports


class MergeRenderPublishTests(unittest.TestCase):
    def test_merge_reports_missing_language_fails_even_in_trial(self) -> None:
        go = dc.no_lines_report(
            "go", base="origin/main", merge_base="abc", min_pct=80.0, enforced=False
        )
        rust = dc.build_report(
            dc.LANGUAGES["rust"],
            {"rust/crates/oxa-ir/src/lib.rs": {1, 2}},
            {"rust/crates/oxa-ir/src/lib.rs": {1: 1, 2: 1}},
            base="origin/main",
            merge_base="abc",
            min_pct=80.0,
            enforced=False,
        )

        summary = dc.merge_reports([go, rust], min_pct=80.0, enforced=False)

        self.assertEqual(summary["missing"], ["ts", "python", "cpp"])
        self.assertFalse(summary["ok"])
        self.assertFalse(summary["meets_threshold"])
        self.assertEqual(summary["covered"], 2)
        self.assertEqual(summary["coverable"], 2)
        self.assertEqual(summary["pct"], 100.0)

    def test_merge_reports_trial_vs_enforced_and_all_no_lines(self) -> None:
        reports = five_reports(go_pct=50.0, enforced=False)

        trial = dc.merge_reports(reports, min_pct=80.0, enforced=False)
        self.assertTrue(trial["ok"])
        self.assertFalse(trial["meets_threshold"])
        trial_go = next(r for r in trial["languages"] if r["lang"] == "go")
        self.assertFalse(trial_go["meets_threshold"])
        self.assertTrue(trial_go["ok"])

        enforced = dc.merge_reports(reports, min_pct=80.0, enforced=True)
        self.assertFalse(enforced["ok"])
        enforced_go = next(r for r in enforced["languages"] if r["lang"] == "go")
        self.assertFalse(enforced_go["meets_threshold"])
        self.assertFalse(enforced_go["ok"])

        all_none = [
            dc.no_lines_report(
                name, base="origin/main", merge_base="abc", min_pct=80.0, enforced=True
            )
            for name in dc.LANGUAGE_ORDER
        ]
        summary = dc.merge_reports(all_none, min_pct=80.0, enforced=True)
        self.assertTrue(summary["ok"])
        self.assertTrue(summary["meets_threshold"])
        self.assertTrue(summary["no_lines"])
        self.assertEqual(summary["missing"], [])

    def test_render_markdown_marker_trial_and_uncovered(self) -> None:
        reports = five_reports(go_pct=50.0, enforced=False)
        summary = dc.merge_reports(reports, min_pct=80.0, enforced=False)

        md = dc.render_markdown(summary, run_url="https://example.test/run/1")

        self.assertTrue(md.startswith(dc.COMMENT_MARKER))
        self.assertIn("试运行（未达标不阻断）", md)
        self.assertIn("go/a.go", md)
        self.assertIn("未覆盖行", md)
        self.assertIn("`2`", md)
        self.assertIn("https://example.test/run/1", md)
        self.assertIn("abcdef12", md)

        partial = dc.merge_reports([reports[0]], min_pct=80.0, enforced=True)
        md2 = dc.render_markdown(partial)
        for name in ("ts", "python", "rust", "cpp"):
            self.assertIn(name, md2)
        self.assertIn("缺失", md2)

    def test_status_description_length(self) -> None:
        summary = dc.merge_reports(
            five_reports(go_pct=50.0, enforced=False), min_pct=80.0, enforced=False
        )
        desc = dc.status_description(summary)
        self.assertLessEqual(len(desc), 140)
        self.assertIn("试运行", desc)
        self.assertIn("50.00%", desc)

        partial = dc.merge_reports([five_reports(go_pct=50.0)[0]], min_pct=80.0, enforced=True)
        desc2 = dc.status_description(partial)
        self.assertLessEqual(len(desc2), 140)
        self.assertIn("ts", desc2)

    def test_publish_skips_without_token(self) -> None:
        summary = dc.merge_reports(five_reports(), min_pct=80.0, enforced=False)
        env = {
            key: value
            for key, value in os.environ.items()
            if key not in ("GITHUB_TOKEN", "GITHUB_REPOSITORY")
        }
        out = io.StringIO()
        with mock.patch.dict(os.environ, env, clear=True):
            with contextlib.redirect_stdout(out):
                dc.publish_github_report(summary)
        self.assertIn("跳过", out.getvalue())

    def test_publish_api_failure_only_warns(self) -> None:
        summary = dc.merge_reports(five_reports(), min_pct=80.0, enforced=False)
        tmp = Path(tempfile.mkdtemp(prefix="oxa-cov-pub-"))
        self.addCleanup(shutil.rmtree, tmp, ignore_errors=True)
        event_path = tmp / "event.json"
        event_path.write_text(
            json.dumps({"pull_request": {"number": 7, "head": {"sha": "abc123"}}}),
            encoding="utf-8",
        )
        env = {
            "GITHUB_TOKEN": "token",
            "GITHUB_REPOSITORY": "elkpi/oxa-protocol",
            "GITHUB_EVENT_NAME": "pull_request",
            "GITHUB_EVENT_PATH": str(event_path),
            "GITHUB_RUN_ID": "42",
            "GITHUB_SERVER_URL": "https://github.com",
        }
        stderr = io.StringIO()
        with mock.patch.dict(os.environ, env, clear=True):
            with mock.patch.object(dc, "github_api", side_effect=urllib.error.URLError("boom")):
                with contextlib.redirect_stderr(stderr):
                    dc.publish_github_report(summary)
        self.assertIn("WARNING", stderr.getvalue())

    def test_cli_merge_writes_report_and_exit_code(self) -> None:
        tmp = Path(tempfile.mkdtemp(prefix="oxa-cov-merge-"))
        self.addCleanup(shutil.rmtree, tmp, ignore_errors=True)
        reports_dir = tmp / "reports"
        reports_dir.mkdir()
        for report in five_reports(go_pct=50.0, enforced=False):
            (reports_dir / f"report-{report['lang']}.json").write_text(
                json.dumps(report), encoding="utf-8"
            )
        out = tmp / "report.json"
        md = tmp / "report.md"

        base_args = [
            "--repo-root",
            str(REPO_ROOT),
            "merge",
            "--reports-dir",
            str(reports_dir),
            "--min",
            "80",
            "--out",
            str(out),
            "--markdown",
            str(md),
        ]
        rc_trial = dc.main([*base_args, "--enforce", "0"])
        self.assertEqual(rc_trial, 0)
        self.assertTrue(out.is_file())
        self.assertTrue(md.is_file())
        self.assertTrue(json.loads(out.read_text(encoding="utf-8"))["ok"])

        rc_enforce = dc.main([*base_args, "--enforce", "1"])
        self.assertEqual(rc_enforce, 1)
        self.assertFalse(json.loads(out.read_text(encoding="utf-8"))["ok"])

    def test_cli_local_no_changes_writes_merged_report(self) -> None:
        repo = init_repo({"docs/x.md": "# doc\n"})
        self.addCleanup(shutil.rmtree, repo, ignore_errors=True)
        (repo / "docs/x.md").write_text("# doc\n\nmore\n")

        rc = dc.main(["--repo-root", str(repo), "local", "all", "--min", "80", "--enforce", "0"])

        self.assertEqual(rc, 0)
        report = json.loads(
            (repo / "coverage" / "report.json").read_text(encoding="utf-8")
        )
        self.assertTrue(report["ok"])
        self.assertTrue(report["no_lines"])
        self.assertEqual(report["missing"], [])
        self.assertEqual(len(report["languages"]), 5)
        self.assertTrue((repo / "coverage" / "report.md").is_file())


if __name__ == "__main__":
    unittest.main()
