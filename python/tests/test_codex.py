import importlib.util
import json
import subprocess
import sys
import tempfile
import tracemalloc
import unittest
from pathlib import Path
from typing import Any, cast

from oxa.openai.codex import (
    CARRIER,
    FieldCatalog,
    FlatClassification,
    Options,
    TurnClassification,
    TurnField,
    catalog,
    classify_flat_key,
    classify_turn_key,
    inspect_request,
    inspect_turn,
)

ROOT = Path(__file__).resolve().parents[2]
CASES = json.loads((ROOT / "testdata/codex-metadata.json").read_text("utf-8"))


def _catalog_kinds() -> tuple[str, ...]:
    """生成器认可的类型桶。测试直接读取它，避免两边各自维护类型集合。"""
    spec = importlib.util.spec_from_file_location(
        "generate_codex_fields", ROOT / "scripts" / "generate-codex-fields.py"
    )
    assert spec is not None and spec.loader is not None
    generator = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(generator)
    return cast(tuple[str, ...], cast(Any, generator).KINDS)


def _catalog_expectation(catalog: dict[str, object]) -> dict[tuple[str, ...], tuple[str, str]]:
    """清单中每个键的路径 →（分类, 类型）。"""
    expected: dict[tuple[str, ...], tuple[str, str]] = {}
    groups = catalog["groups"]
    assert isinstance(groups, list)
    for group in groups:
        for kind in _catalog_kinds():
            names = group.get(kind, [])
            assert isinstance(names, list)
            for name in names:
                path = (*group["path"], name)
                assert path not in expected
                expected[path] = (group["classification"], kind)
    return expected


class CodexMetadataTest(unittest.TestCase):
    def test_corpus(self) -> None:
        self.assertTrue(CASES)
        for case in CASES:
            with self.subTest(case=case["name"]):
                inspect = inspect_request if case["source"] == "request" else inspect_turn
                opts = Options(**case["options"])
                self.assertEqual(inspect(case["raw"], opts).to_dict(), case["expected"])
                self.assertEqual(inspect(case["raw"].encode(), opts).to_dict(), case["expected"])

    def test_every_catalog_type_bucket_is_covered(self) -> None:
        inner = ["client_metadata", "x-codex-turn-metadata"]
        group: dict[str, object] = {
            "path": inner,
            "classification": "declared",
            "source": "test",
        }
        for kind in _catalog_kinds():
            group[kind] = [f"sample_{kind}"]
        self.assertEqual(
            _catalog_expectation({"groups": [group]}),
            {(*inner, f"sample_{kind}"): ("declared", kind) for kind in _catalog_kinds()},
        )

    def test_profile_matches_corpus(self) -> None:
        catalog = json.loads((ROOT / "docs/codex-metadata-fields.json").read_text("utf-8"))
        expected = _catalog_expectation(catalog)
        seen = set()
        for case in CASES:
            for field in case["expected"]["fields"]:
                path = tuple(field["path"])
                classification, kind = expected.get(path, ("unknown", "any"))
                self.assertEqual(field["classification"], classification)
                if classification == "declared" and kind != "any":
                    self.assertEqual(field["type"], kind)
                if classification != "unknown":
                    seen.add(path)
        self.assertEqual(seen, set(expected))

    def test_invalid_utf8(self) -> None:
        self.assertEqual(inspect_turn(b'{"ui_locale":"\xff"}').code, "invalid_json")

    def test_only_explicit_true_extracts_locale(self) -> None:
        options = Options(**json.loads('{"include_ui_locale":"false"}'))
        self.assertIsNone(inspect_turn('{"ui_locale":"private"}', options).ui_locale)

    # 默认预算下，大字节输入可接受；max_fields 默认 1,024，可调高到硬上限，
    # 超过默认值的元数据不应被 1,024 硬截断（spec/23）。
    def test_default_budgets_accept_large_realistic_input(self) -> None:
        def build(n: int) -> str:
            return "{" + ",".join(f'"k{i}":0' for i in range(n)) + "}"

        at_default = build(1024)
        report = inspect_turn(at_default)
        self.assertEqual(report.code, None, "keys at default field limit")
        self.assertEqual(len(report.fields), 1024)
        over_default = build(1025)
        report = inspect_turn(over_default)
        self.assertEqual(report.status, "limit_exceeded")
        self.assertEqual(report.code, "field_limit")
        report = inspect_turn(over_default, Options(max_fields=1025))
        self.assertEqual(report.code, None, "raised field limit")
        self.assertEqual(len(report.fields), 1025)
        large = build(20000)
        self.assertEqual(len(inspect_turn(large, Options(max_fields=20000)).fields), 20000)
        self.assertEqual(len(inspect_turn(large, Options(max_fields=2000000)).fields), 20000)
        report = inspect_turn('{"x":"' + "a" * 70000 + '"}')
        self.assertEqual(report.code, None, "turn bytes")
        report = inspect_request('{"client_metadata":{"x":"' + "a" * 8500000 + '"}}')
        self.assertEqual(report.code, None, "request bytes")

    # 字节预算按码点的 UTF-8 宽度计：孤立代理码点算 3 字节，预算先于编码合法性（spec/23）。
    def test_budget_precedes_surrogate_invalidation(self) -> None:
        raw = '{"x":"\ud800中"}'
        self.assertEqual(len(raw.encode("utf-8", "surrogatepass")), 14)
        self.assertEqual(inspect_turn(raw, Options(max_turn_bytes=12)).code, "byte_limit")
        self.assertEqual(inspect_request(raw, Options(max_request_bytes=12)).code, "byte_limit")
        self.assertEqual(inspect_turn(raw, Options(max_turn_bytes=14)).code, "invalid_json")
        invalid = raw.encode("utf-8", "surrogatepass")
        self.assertEqual(inspect_turn(invalid, Options(max_turn_bytes=12)).code, "byte_limit")
        self.assertEqual(inspect_turn(invalid, Options(max_turn_bytes=14)).code, "invalid_json")

    # 合法的 U+D000..U+D7FF 字符（例如韩文）不能因为 UTF-8 首字节是 ED 被当作孤立代理码点。
    def test_valid_bmp_characters_before_surrogates_are_accepted(self) -> None:
        for codepoint in (0xD000, 0xD55C, 0xD7A3, 0xD7FF):
            char = chr(codepoint)
            with self.subTest(codepoint=hex(codepoint)):
                raw = '{"ui_locale":"' + char + '"}'
                for data in (raw, raw.encode()):
                    report = inspect_turn(data, Options(include_ui_locale=True))
                    self.assertEqual((report.status, report.ui_locale), ("parsed", char))
                request = '{"input":"' + char + '"}'
                self.assertEqual(inspect_request(request).status, "absent")
                self.assertEqual(inspect_request(request.encode()).status, "absent")

    # 载体字面量含代理对转义时，内层预算按解码后的字节数判定，且不受其他字段是否非 ASCII 影响。
    def test_carrier_decoded_byte_budget_with_surrogate_pair(self) -> None:
        for note in ("ok", "é"):
            with self.subTest(note=note):
                raw = (
                    '{"client_metadata":{"x-codex-turn-metadata":'
                    '"{\\"a\\":\\"\\ud83d\\ude00\\"}"'
                    ',"note":"' + note + '"}}'
                )
                parsed = inspect_request(raw, Options(max_turn_bytes=12))
                self.assertEqual((parsed.status, len(parsed.fields)), ("parsed", 3), raw)
                self.assertEqual(
                    inspect_request(raw, Options(max_turn_bytes=11)).code, "byte_limit", raw
                )

    # 逐个转义生成中间字符串会把分配量放大到输入的十倍以上（spec/23：报告不得按输入放大内存）。
    def test_dense_escape_keys_do_not_amplify_memory(self) -> None:
        inputs = {
            token: '{"client_metadata":{"' + token * ((1 << 20) // len(token)) + '":"x"}}'
            for token in ("\\n", "\\u4e2d")
        }
        for raw in inputs.values():  # 预热，不计入跟踪
            self.assertEqual(inspect_request(raw).status, "parsed")
        tracemalloc.start()
        try:
            for token, raw in inputs.items():
                with self.subTest(token=token):
                    tracemalloc.reset_peak()
                    before = tracemalloc.get_traced_memory()[0]
                    report = inspect_request(raw)
                    peak = tracemalloc.get_traced_memory()[1] - before
                    self.assertEqual((report.status, len(report.fields)), ("parsed", 1))
                    self.assertLess(peak, 3 * len(raw), f"peak {peak} bytes for {len(raw)} input")
        finally:
            tracemalloc.stop()

    def test_option_type_validation(self) -> None:
        for bad in ({"max_depth": "2"}, {"max_depth": 1.5}, {"max_depth": True}, {"max_keys": 2.9}):
            with self.subTest(bad=bad):
                with self.assertRaises(TypeError):
                    inspect_turn("{}", Options(**bad))


class CodexCatalogTest(unittest.TestCase):
    def _expected(self) -> FieldCatalog:
        manifest = json.loads((ROOT / "docs/codex-metadata-fields.json").read_text("utf-8"))
        expected = _catalog_expectation(manifest)
        flat = tuple(
            sorted(
                path[1]
                for path, (classification, _) in expected.items()
                if len(path) == 2 and classification == "declared"
            )
        )
        turn: list[TurnField] = [
            TurnField(path[2], kind)
            for path, (c, kind) in expected.items()
            if len(path) == 3 and c == "declared"
        ]
        turn.sort(key=lambda field: field.key)
        observed = tuple(sorted(path[2] for path, (c, _) in expected.items() if c == "observed"))
        return FieldCatalog(flat, tuple(turn), observed)

    def test_catalog_matches_manifest(self) -> None:
        self.assertEqual(catalog(), self._expected())

    def test_catalog_is_sorted_and_unique(self) -> None:
        fields = catalog()
        kinds = set(_catalog_kinds())

        def check(name: str, keys: tuple[str, ...]) -> None:
            for previous, current in zip(keys, keys[1:], strict=False):
                self.assertLess(previous, current, f"{name}: {current} after {previous}")

        check("declared_flat", fields.declared_flat)
        for field in fields.declared_turn:
            self.assertIn(field.kind, kinds, field.key)
            self.assertIsInstance(field, TurnField)
        check("declared_turn", tuple(field.key for field in fields.declared_turn))
        check("observed_turn", fields.observed_turn)

    def _inspect_turn_field(self, key: str, value: str) -> Any:
        report = inspect_turn(f"{{{json.dumps(key)}:{value}}}")
        self.assertIsNone(report.code, key)
        self.assertEqual(len(report.fields), 1, key)
        return report.fields[0]

    def _inspect_flat_field(self, key: str, value: str) -> Any:
        report = inspect_request(f'{{"client_metadata":{{{json.dumps(key)}:{value}}}}}')
        self.assertIsNone(report.code, key)
        self.assertTrue(report.fields, key)
        return report.fields[0]

    def test_classifications_agree_with_inspector(self) -> None:
        probes = {
            "string": '"probe"',
            "number": "1",
            "boolean": "true",
            "object": "{}",
            "array": "[]",
            "null": "null",
            "any": '"probe"',
        }
        fields = catalog()
        for field in fields.declared_turn:
            self.assertEqual(
                classify_turn_key(field.key),
                TurnClassification("declared", field.kind, True),
            )
            inspected = self._inspect_turn_field(field.key, probes[field.kind])
            self.assertEqual(inspected.classification, "declared")
            if field.kind != "any":
                self.assertEqual(inspected.type, field.kind)
        for key in fields.observed_turn:
            self.assertEqual(classify_turn_key(key), TurnClassification("observed", None, True))
            self.assertEqual(self._inspect_turn_field(key, '"probe"').classification, "observed")
        for key in fields.declared_flat:
            self.assertEqual(classify_flat_key(key), FlatClassification("declared", True))
            value = '"{}"' if key == CARRIER else '"probe"'
            self.assertEqual(self._inspect_flat_field(key, value).classification, "declared")
        for key in (
            "parent_response_id",
            CARRIER,
            "UI_locale",
            "ui_locale.",
            "a.b",
            "",
        ):
            self.assertEqual(classify_turn_key(key), TurnClassification("unknown", None, False))
            self.assertEqual(self._inspect_turn_field(key, '"probe"').classification, "unknown")
        for key in (
            "ui_locale",
            "request_kind",
            "workspaces",
            "UI_locale",
            "a.b",
            "",
        ):
            self.assertEqual(classify_flat_key(key), FlatClassification("unknown", False))
            self.assertEqual(self._inspect_flat_field(key, '"probe"').classification, "unknown")

    def test_classifiers_do_not_read_or_type_match_payloads(self) -> None:
        self.assertEqual(
            classify_turn_key("workspaces"), TurnClassification("declared", "object", True)
        )
        self.assertEqual(inspect_turn('{"workspaces":"wrong"}').code, "type_mismatch")
        self.assertEqual(classify_flat_key(CARRIER), FlatClassification("declared", True))
        self.assertEqual(
            inspect_request('{"client_metadata":{"x-codex-turn-metadata":42}}').code,
            "type_mismatch",
        )

    def test_carrier_constant_and_layers(self) -> None:
        self.assertEqual(CARRIER, "x-codex-turn-metadata")
        report = inspect_request(
            '{"client_metadata":{"x-codex-turn-metadata":"{\\"request_kind\\":\\"turn\\"}"}}'
        )
        self.assertIsNone(report.code)
        self.assertEqual(
            report.fields[1].path,
            ("client_metadata", CARRIER, "request_kind"),
        )
        self.assertEqual(classify_flat_key(CARRIER), FlatClassification("declared", True))
        self.assertEqual(classify_turn_key(CARRIER), TurnClassification("unknown", None, False))


class CodexIndependenceTest(unittest.TestCase):
    # 通用向量比较器按无序集合核对 Loss；这里直接锁定 client_metadata 向量的源顺序（spec/02 §3）。
    def test_conversion_vectors_keep_loss_order(self) -> None:
        from oxa.openai.responses import decode_request_json

        for name in ("desktop", "turn", "unknown"):
            with self.subTest(vector=name):
                vector = json.loads(
                    (
                        ROOT
                        / "vectors"
                        / "responses"
                        / "nonstream"
                        / f"codex-{name}-request-to-ir.json"
                    ).read_text("utf-8")
                )
                # dict 保留插入顺序，重新序列化不会打乱成员次序。
                raw = json.dumps(vector["input"], ensure_ascii=False)
                _, losses = decode_request_json(raw)
                self.assertEqual(
                    [loss.path for loss in losses],
                    [loss["path"] for loss in vector["expected_losses"]],
                )

    RAW = (
        '{"model":"m","input":[{"role":"user","content":"Weather?"},'
        '{"type":"function_call","call_id":"c","name":"weather","arguments":"{ \\"n\\" : 1.00 }"},'
        '{"type":"function_call_output","call_id":"c","output":"ok"}],'
        '"metadata":{"visible":"yes"},'
        '"client_metadata":{"session_id":"PRIVATE","x-codex-turn-metadata":'
        '"{\\"ui_locale\\":\\"PRIVATE\\",\\"ui_locale\\":\\"PRIVATE\\"}"}}'
    )

    def test_inspection_is_independent_of_conversion(self) -> None:
        from oxa.openai.chatcompletions import encode_request as cc_encode
        from oxa.openai.responses import decode_request_json, encode_request

        self.assertEqual(
            inspect_request(self.RAW, Options(include_ui_locale=True)).code, "duplicate_key"
        )
        request, losses = decode_request_json(self.RAW)
        self.assertTrue(any(loss.path == "client_metadata" for loss in losses))
        encoded, _ = encode_request(request)
        text = json.dumps(encoded)
        self.assertNotIn("PRIVATE", text)
        self.assertNotIn("session_id", text)
        self.assertIn("1.00", text)
        cross, _ = cc_encode(request)
        self.assertNotIn("PRIVATE", json.dumps(cross))


class CodexGeneratedFieldsTest(unittest.TestCase):
    def test_generated_tables_match_catalog(self) -> None:
        result = subprocess.run(
            [
                sys.executable,
                str(ROOT / "scripts" / "generate-codex-fields.py"),
                "--check",
                "--root",
                str(ROOT),
            ],
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    # derive() 承诺按键排序；Rust 与 C++ 的公开清单直接返回静态表，无法在包装层再排。
    def test_observed_keys_are_sorted(self) -> None:
        inner = ["client_metadata", "x-codex-turn-metadata"]
        observed: dict[str, object] = {
            "path": inner,
            "classification": "observed",
            "source": "test",
            "string": ["zeta", "alpha"],
        }
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "docs").mkdir()
            (root / "docs" / "codex-metadata-fields.json").write_text(
                json.dumps(_catalog([observed])), encoding="utf-8"
            )
            result = subprocess.run(
                [
                    sys.executable,
                    str(ROOT / "scripts" / "generate-codex-fields.py"),
                    "--root",
                    tmp,
                ],
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            python_table = (root / "python" / "src/oxa/openai/_codex_fields.py").read_text("utf-8")
            go_table = (root / "go" / "openai/codex/fields_generated.go").read_text("utf-8")
        self.assertIn('OBSERVED_TURN = frozenset({"alpha", "zeta"})', python_table)
        self.assertLess(go_table.index('"alpha"'), go_table.index('"zeta"'))


def _run_generator(catalog: dict[str, object]) -> "subprocess.CompletedProcess[str]":
    return _run_generator_raw(json.dumps(catalog))


def _run_generator_raw(raw: str) -> "subprocess.CompletedProcess[str]":
    with tempfile.TemporaryDirectory() as tmp:
        docs = Path(tmp) / "docs"
        docs.mkdir()
        (docs / "codex-metadata-fields.json").write_text(raw, encoding="utf-8")
        return subprocess.run(
            [
                sys.executable,
                str(ROOT / "scripts" / "generate-codex-fields.py"),
                "--check",
                "--root",
                tmp,
            ],
            capture_output=True,
            text=True,
            check=False,
        )


def _catalog(groups: list[dict[str, object]]) -> dict[str, object]:
    return {"profile": 1, "upstream": "test", "groups": groups}


class CodexGeneratorErrorTest(unittest.TestCase):
    """清单不合法时生成器必须失败，而不是静默丢弃（spec/23 演进）。"""

    def test_duplicate_key_at_same_layer(self) -> None:
        group: dict[str, object] = {
            "path": ["client_metadata"],
            "classification": "declared",
            "source": "test",
            "string": ["x"],
        }
        result = _run_generator(_catalog([group, dict(group)]))
        self.assertEqual(result.returncode, 1)
        self.assertIn("duplicate key", result.stderr)

    def test_unsupported_layer(self) -> None:
        group: dict[str, object] = {
            "path": ["client_metadata", "other"],
            "classification": "declared",
            "source": "test",
            "string": ["x"],
        }
        result = _run_generator(_catalog([group]))
        self.assertEqual(result.returncode, 1)
        self.assertIn("unsupported layer", result.stderr)

    def test_unknown_classification(self) -> None:
        group: dict[str, object] = {
            "path": ["client_metadata"],
            "classification": "maybe",
            "source": "test",
            "string": ["x"],
        }
        result = _run_generator(_catalog([group]))
        self.assertEqual(result.returncode, 1)
        self.assertIn("unknown classification", result.stderr)

    def test_invalid_type_bucket(self) -> None:
        group: dict[str, object] = {
            "path": ["client_metadata"],
            "classification": "declared",
            "source": "test",
            "integer": ["x"],
        }
        result = _run_generator(_catalog([group]))
        self.assertEqual(result.returncode, 1)
        self.assertIn("invalid type bucket", result.stderr)

    def test_outer_observed_is_rejected(self) -> None:
        group: dict[str, object] = {
            "path": ["client_metadata"],
            "classification": "observed",
            "source": "test",
            "string": ["x"],
        }
        result = _run_generator(_catalog([group]))
        self.assertEqual(result.returncode, 1)
        self.assertIn("outer observed", result.stderr)

    def test_missing_source_is_rejected(self) -> None:
        group: dict[str, object] = {
            "path": ["client_metadata"],
            "classification": "declared",
            "string": ["x"],
        }
        result = _run_generator(_catalog([group]))
        self.assertEqual(result.returncode, 1)
        self.assertIn("source", result.stderr)

    def test_invalid_profile_is_rejected(self) -> None:
        group: dict[str, object] = {
            "path": ["client_metadata"],
            "classification": "declared",
            "source": "test",
            "string": ["x"],
        }
        for profile in (0, -1, True, "1"):
            with self.subTest(profile=profile):
                catalog = _catalog([group])
                catalog["profile"] = profile
                result = _run_generator(catalog)
                self.assertEqual(result.returncode, 1)
                self.assertIn("profile", result.stderr)

    def test_duplicate_json_bucket_is_rejected(self) -> None:
        raw = (
            '{"profile":1,"upstream":"test","groups":[{"path":["client_metadata"],'
            '"classification":"declared","source":"test","string":["x"],"string":["y"]}]}'
        )
        result = _run_generator_raw(raw)
        self.assertEqual(result.returncode, 1)
        self.assertIn("duplicate JSON key", result.stderr)
        self.assertNotIn("Traceback", result.stderr)

    def test_non_ascii_key_name_is_rejected(self) -> None:
        group: dict[str, object] = {
            "path": ["client_metadata"],
            "classification": "declared",
            "source": "test",
            "string": ["界面"],
        }
        result = _run_generator(_catalog([group]))
        self.assertEqual(result.returncode, 1)
        self.assertIn("printable ASCII", result.stderr)
        self.assertNotIn("Traceback", result.stderr)

    def test_non_array_path_is_rejected(self) -> None:
        for path in (None, "client_metadata", ["client_metadata", 1]):
            with self.subTest(path=path):
                group: dict[str, object] = {
                    "path": path,
                    "classification": "declared",
                    "source": "test",
                    "string": ["x"],
                }
                result = _run_generator(_catalog([group]))
                self.assertEqual(result.returncode, 1)
                self.assertIn("path array", result.stderr)
                self.assertNotIn("Traceback", result.stderr)

    def test_declared_ui_locale_without_observed_compiles_cpp_table(self) -> None:
        group: dict[str, object] = {
            "path": ["client_metadata", "x-codex-turn-metadata"],
            "classification": "declared",
            "source": "test",
            "string": ["ui_locale"],
        }
        catalog = _catalog([group])
        catalog["profile"] = 2
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "docs").mkdir()
            (root / "docs" / "codex-metadata-fields.json").write_text(
                json.dumps(catalog), encoding="utf-8"
            )
            for check in (False, True):
                args = [
                    sys.executable,
                    str(ROOT / "scripts" / "generate-codex-fields.py"),
                    "--root",
                    tmp,
                ]
                if check:
                    args.append("--check")
                result = subprocess.run(args, capture_output=True, text=True, check=False)
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            cpp = (root / "cpp" / "src" / "openai" / "codex_fields.hpp").read_text("utf-8")
            self.assertIn("(profile 2)", cpp)
            self.assertIn("std::array<std::string_view, 0> kObservedTurn", cpp)


class CodexReportSchemaTest(unittest.TestCase):
    """报告结构镜像 spec/schema/codex-report.schema.json（stdlib 无 jsonschema 依赖）。"""

    SOURCES = {"request", "turn"}
    STATUSES = {"absent", "parsed", "malformed", "limit_exceeded"}
    MALFORMED_CODES = {"invalid_json", "duplicate_key", "type_mismatch"}
    LIMIT_CODES = {"byte_limit", "depth_limit", "key_limit", "field_limit"}
    CLASSIFICATIONS = {"declared", "observed", "unknown"}
    TYPES = {"string", "boolean", "number", "object", "array", "null"}

    def check(self, report: dict[str, object]) -> None:
        self.assertLessEqual(set(report), {"source", "status", "fields", "code", "ui_locale"})
        self.assertLessEqual({"source", "status", "fields"}, set(report))
        self.assertIn(report["source"], self.SOURCES)
        self.assertIn(report["status"], self.STATUSES)
        fields = report["fields"]
        if not isinstance(fields, list):
            self.fail("fields must be a list")
        for entry in fields:
            self.assertEqual(set(entry), {"path", "classification", "type"})
            path = entry["path"]
            self.assertIsInstance(path, list)
            self.assertTrue(all(isinstance(part, str) for part in path))
            if len(path) == 2:
                self.assertEqual(path[0], "client_metadata")
                self.assertEqual(entry["type"], "string")
                # 清单不允许外层 observed。
                self.assertIn(entry["classification"], {"declared", "unknown"})
            elif len(path) == 3:
                self.assertEqual(path[:2], ["client_metadata", "x-codex-turn-metadata"])
            else:
                self.fail(f"invalid path {path!r}")
            if report["source"] == "turn":
                self.assertEqual(len(path), 3)
            self.assertIn(entry["classification"], self.CLASSIFICATIONS)
            self.assertIn(entry["type"], self.TYPES)
        if report["source"] == "request":
            paths = [entry["path"] for entry in fields]
            # 请求报告的内层成员必须伴随外层载体字段（spec/23）。
            if any(len(path) == 3 for path in paths):
                self.assertIn(["client_metadata", "x-codex-turn-metadata"], paths)
        status = report["status"]
        if status == "absent":
            self.assertEqual(report["source"], "request")
            self.assertEqual(fields, [])
            self.assertNotIn("code", report)
        elif status == "parsed":
            self.assertNotIn("code", report)
        elif status == "malformed":
            self.assertIn(report.get("code"), self.MALFORMED_CODES)
            self.assertEqual(fields, [])
        else:
            self.assertIn(report.get("code"), self.LIMIT_CODES)
            self.assertEqual(fields, [])
        if status != "parsed":
            self.assertNotIn("ui_locale", report)
        if "ui_locale" in report:
            self.assertIsInstance(report["ui_locale"], str)
            self.assertTrue(
                any(
                    entry["path"] == ["client_metadata", "x-codex-turn-metadata", "ui_locale"]
                    and entry["type"] == "string"
                    for entry in fields
                )
            )

    def test_corpus_expected_matches_schema(self) -> None:
        for case in CASES:
            with self.subTest(case=case["name"]):
                self.check(case["expected"])

    def test_invalid_reports_are_rejected(self) -> None:
        invalid = [
            {
                "source": "request",
                "status": "malformed",
                "code": "invalid_json",
                "fields": [
                    {
                        "path": ["client_metadata", "x"],
                        "classification": "unknown",
                        "type": "string",
                    }
                ],
            },
            {"source": "turn", "status": "limit_exceeded", "code": "duplicate_key", "fields": []},
            {"source": "turn", "status": "absent", "fields": []},
            {
                "source": "turn",
                "status": "parsed",
                "fields": [
                    {"path": ["other", "key"], "classification": "unknown", "type": "array"}
                ],
            },
            {
                "source": "turn",
                "status": "parsed",
                "fields": [
                    {
                        "path": ["client_metadata", "outer"],
                        "classification": "unknown",
                        "type": "string",
                    }
                ],
            },
            {
                "source": "request",
                "status": "parsed",
                "fields": [
                    {
                        "path": ["client_metadata", "outer"],
                        "classification": "unknown",
                        "type": "array",
                    }
                ],
            },
            {
                "source": "request",
                "status": "parsed",
                "fields": [
                    {
                        "path": ["client_metadata", "x-codex-turn-metadata", "ui_locale"],
                        "classification": "observed",
                        "type": "string",
                    }
                ],
                "ui_locale": "zh-CN",
            },
            {
                "source": "request",
                "status": "parsed",
                "fields": [
                    {
                        "path": ["client_metadata", "ui_locale"],
                        "classification": "observed",
                        "type": "string",
                    }
                ],
            },
            {"source": "turn", "status": "parsed", "fields": [], "ui_locale": "test"},
        ]
        for report in invalid:
            with self.subTest(report=report):
                with self.assertRaises(AssertionError):
                    self.check(report)  # type: ignore[arg-type]

    def test_schema_file_is_present(self) -> None:
        path = ROOT / "spec" / "schema" / "codex-report.schema.json"
        schema = json.loads(path.read_text("utf-8"))
        self.assertEqual(schema["type"], "object")
        self.assertIn("field", schema["$defs"])
