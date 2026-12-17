use oxa_responses::codex::{Options, inspect_request, inspect_turn};
use serde::Deserialize;
use serde_json::Value;

#[derive(Deserialize)]
struct Case {
    name: String,
    source: String,
    raw: String,
    options: Options,
    expected: Value,
}

#[test]
fn codex_metadata_corpus() {
    let cases: Vec<Case> =
        serde_json::from_str(include_str!("../../../../testdata/codex-metadata.json")).unwrap();
    assert!(!cases.is_empty());
    for c in cases {
        let inspect = match c.source.as_str() {
            "request" => inspect_request,
            "turn" => inspect_turn,
            _ => panic!("{}", c.source),
        };
        let actual = serde_json::to_value(inspect(&c.raw, &c.options)).unwrap();
        assert_eq!(actual, c.expected, "{}", c.name);
    }
}

// 默认预算下，大字节输入可接受；max_fields 默认 1,024，可调高到硬上限，
// 超过默认值的元数据不应被 1,024 硬截断（spec/23）。
#[test]
fn default_budgets_accept_large_realistic_input() {
    let build = |n: usize| -> String {
        let keys: Vec<String> = (0..n).map(|i| format!("\"k{i}\":0")).collect();
        format!("{{{}}}", keys.join(","))
    };
    let at_default = build(1024);
    let report = inspect_turn(&at_default, &Options::default());
    assert_eq!(report.code, None, "keys at default field limit");
    assert_eq!(report.fields.len(), 1024);
    let over_default = build(1025);
    let report = inspect_turn(&over_default, &Options::default());
    assert_eq!(report.status, "limit_exceeded");
    assert_eq!(report.code, Some("field_limit"));
    let raised = Options {
        max_fields: 1025,
        ..Options::default()
    };
    let report = inspect_turn(&over_default, &raised);
    assert_eq!(report.code, None, "raised field limit");
    assert_eq!(report.fields.len(), 1025);
    let large = build(20000);
    let raised_large = Options {
        max_fields: 20000,
        ..Options::default()
    };
    assert_eq!(inspect_turn(&large, &raised_large).fields.len(), 20000);
    let hard_cap = Options {
        max_fields: 2000000,
        ..Options::default()
    };
    assert_eq!(inspect_turn(&large, &hard_cap).fields.len(), 20000);
    let report = inspect_turn(
        &format!("{{\"x\":\"{}\"}}", "a".repeat(70000)),
        &Options::default(),
    );
    assert_eq!(report.code, None, "turn bytes");
    let report = inspect_request(
        &format!(
            "{{\"client_metadata\":{{\"x\":\"{}\"}}}}",
            "a".repeat(8500000)
        ),
        &Options::default(),
    );
    assert_eq!(report.code, None, "request bytes");
}

#[test]
fn field_budget_bounds_member_collection() {
    let keys: Vec<String> = (0..20000).map(|i| format!("\"k{i}\":0")).collect();
    let raw = format!("{{{}}}", keys.join(","));
    let options = Options {
        max_fields: 1,
        ..Options::default()
    };
    let report = inspect_turn(&raw, &options);
    assert_eq!(report.status, "limit_exceeded");
    assert_eq!(report.code, Some("field_limit"));
    assert!(report.fields.is_empty());
}

// 失败报告不保留字段容量（spec/23）。
#[test]
fn failed_report_releases_field_capacity() {
    let mut raw = String::from("{\"client_metadata\":{");
    for index in 0..1023 {
        raw.push_str(&format!("\"k{index}\":\"v\","));
    }
    raw.push_str("\"last\":false}}");
    let report = inspect_request(&raw, &Options::default());
    assert_eq!(
        (report.status, report.code),
        ("malformed", Some("type_mismatch"))
    );
    assert!(report.fields.is_empty());
    assert_eq!(report.fields.capacity(), 0);
}

// 通用向量比较器按无序集合核对 Loss；这里直接锁定 client_metadata 向量的源顺序（spec/02 §3）。
#[test]
fn conversion_vectors_keep_loss_order() {
    #[derive(Deserialize)]
    struct Vector {
        // 保留原始文本：serde_json::Value 的对象会按键排序，不能用于顺序断言。
        input: Box<serde_json::value::RawValue>,
        #[serde(rename = "expected_losses")]
        expected: Vec<LossPath>,
    }
    #[derive(Deserialize)]
    struct LossPath {
        path: String,
    }
    let vectors = [
        include_str!("../../../../vectors/responses/nonstream/codex-desktop-request-to-ir.json"),
        include_str!("../../../../vectors/responses/nonstream/codex-turn-request-to-ir.json"),
        include_str!("../../../../vectors/responses/nonstream/codex-unknown-request-to-ir.json"),
    ];
    for raw in vectors {
        let vector: Vector = serde_json::from_str(raw).unwrap();
        let (_, losses) = oxa_responses::decode_request_json(
            vector.input.get(),
            &oxa_responses::Config::default(),
        )
        .unwrap();
        let actual: Vec<&str> = losses.iter().map(|loss| loss.path.as_str()).collect();
        let expected: Vec<&str> = vector
            .expected
            .iter()
            .map(|loss| loss.path.as_str())
            .collect();
        assert_eq!(actual, expected);
    }
}

#[test]
fn invalid_numeric_option_is_rejected_by_deserialization() {
    for raw in [
        r#"{"max_depth":1.5}"#,
        r#"{"max_depth":"2"}"#,
        r#"{"max_fields":true}"#,
    ] {
        assert!(serde_json::from_str::<Options>(raw).is_err(), "{raw}");
    }
}

const RAW: &str = concat!(
    "{\"model\":\"m\",\"input\":[",
    "{\"role\":\"user\",\"content\":\"Weather?\"},",
    "{\"type\":\"function_call\",\"call_id\":\"c\",\"name\":\"weather\",\"arguments\":\"{ \\\"n\\\" : 1.00 }\"},",
    "{\"type\":\"function_call_output\",\"call_id\":\"c\",\"output\":\"ok\"}],",
    "\"metadata\":{\"visible\":\"yes\"},",
    "\"client_metadata\":{\"session_id\":\"PRIVATE\",\"x-codex-turn-metadata\":",
    "\"{\\\"ui_locale\\\":\\\"PRIVATE\\\",\\\"ui_locale\\\":\\\"PRIVATE\\\"}\"}}"
);

#[test]
fn inspection_stays_independent_of_conversion() {
    let options = Options {
        include_ui_locale: true,
        ..Options::default()
    };
    assert_eq!(inspect_request(RAW, &options).code, Some("duplicate_key"));
    let (request, losses) =
        oxa_responses::decode_request_json(RAW, &oxa_responses::Config::default()).unwrap();
    assert!(losses.iter().any(|loss| loss.path == "client_metadata"));
    let (wire, _) =
        oxa_responses::encode_request(&request, &oxa_responses::Config::default()).unwrap();
    let text = serde_json::to_string(&wire).unwrap();
    assert!(!text.contains("PRIVATE") && !text.contains("session_id") && text.contains("1.00"));
}
