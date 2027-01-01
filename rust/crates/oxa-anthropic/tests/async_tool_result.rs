use oxa_anthropic::{Config, decode_request_json, encode_request, encode_request_json};
use oxa_ir::{Block, LossReason, from_json};

fn running_request(with_final: bool) -> String {
    let mut s = String::from(
        r#"{"model":"m","max_tokens":10,"messages":[
         {"role":"user","content":"start"},
         {"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"job","input":{}}]},
         {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"Started job 12.","status":"running"}]},
         {"role":"assistant","content":[{"type":"text","text":"waiting"}]}"#,
    );
    if with_final {
        s.push_str(
            r#",
         {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"Job 12 done."}]}"#,
        );
    }
    s.push_str("]}");
    s
}

#[test]
fn status_conflict_with_is_error_is_structural() {
    for is_err in [
        r#""is_error":true"#,
        r#""is_error":false"#,
        r#""is_error":null"#,
    ] {
        let raw = format!(
            r#"{{"model":"m","max_tokens":10,"messages":[
             {{"role":"user","content":"start"}},
             {{"role":"assistant","content":[{{"type":"tool_use","id":"toolu_1","name":"job","input":{{}}}}]}},
             {{"role":"user","content":[{{"type":"tool_result","tool_use_id":"toolu_1","content":"x","status":"running",{is_err}}}]}}
            ]}}"#
        );
        let err = decode_request_json(&raw, &Config::default())
            .expect_err("status beside is_error must be a structural error");
        assert!(err.to_string().contains("cannot be combined with is_error"));
    }
}

#[test]
fn closed_then_again_is_inv3_error() {
    let cfg = Config::default();
    assert!(decode_request_json(&running_request(true), &cfg).is_ok());
    let closed_twice = r#"{"model":"m","max_tokens":10,"messages":[
     {"role":"user","content":"start"},
     {"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"job","input":{}}]},
     {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"first","status":"running"}]},
     {"role":"assistant","content":[{"type":"text","text":"waiting"}]},
     {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"second"}]},
     {"role":"assistant","content":[{"type":"text","text":"done"}]},
     {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"third"}]}
    ]}"#;
    let err = decode_request_json(closed_twice, &cfg).expect_err("third result after close");
    assert!(err.to_string().contains("INV-3"), "{err}");
}

#[test]
fn failed_derives_is_error_and_encodes_status_only() {
    let raw = r#"{"model":"m","max_tokens":10,"messages":[
     {"role":"user","content":"start"},
     {"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"job","input":{}}]},
     {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"Job 12 failed.","status":"failed"}]}
    ]}"#;
    let (req, losses) = decode_request_json(raw, &Config::default()).unwrap();
    assert!(losses.is_empty());
    match &req.messages[2].content[0] {
        Block::ToolResult {
            is_error, status, ..
        } => {
            assert_eq!(*is_error, Some(true));
            assert_eq!(status.as_deref(), Some("failed"));
        }
        other => panic!("expected tool result, got {other:?}"),
    }
    let (json, _) = encode_request_json(&req, &Config::default()).unwrap();
    let value: serde_json::Value = serde_json::from_str(&json).unwrap();
    let block = &value["messages"][2]["content"][0];
    assert_eq!(block["status"], "failed");
    assert!(block.get("is_error").is_none());

    // IR JSON round-trip keeps failed status with is_error true.
    let ir_json = oxa_ir::to_json(&req).unwrap();
    let loaded: oxa_ir::Request = from_json(&ir_json).unwrap();
    assert!(encode_request(&loaded, &Config::default()).is_ok());
}

#[test]
fn unknown_status_is_one_unmapped_value_loss_and_null_is_absent() {
    let raw = r#"{"model":"m","max_tokens":10,"messages":[
     {"role":"user","content":"start"},
     {"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"job","input":{}}]},
     {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"x","status":"queued"}]}
    ]}"#;
    let (req, losses) = decode_request_json(raw, &Config::default()).unwrap();
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].reason, LossReason::UnmappedValue);
    assert_eq!(losses[0].field, "status");
    assert_eq!(losses[0].path, "messages[2].content[0].status");
    assert!(matches!(
        &req.messages[2].content[0],
        Block::ToolResult {
            status: None,
            is_error: None,
            ..
        }
    ));

    let null_raw = raw.replace(r#""queued""#, "null");
    let (null_req, null_losses) = decode_request_json(&null_raw, &Config::default()).unwrap();
    assert!(null_losses.is_empty());
    assert!(matches!(
        &null_req.messages[2].content[0],
        Block::ToolResult { status: None, .. }
    ));
}

#[test]
fn completed_converts_without_loss_and_renders_status() {
    let raw = r#"{"model":"m","max_tokens":10,"messages":[
     {"role":"user","content":"start"},
     {"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"job","input":{}}]},
     {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"done","status":"completed"}]}
    ]}"#;
    let (req, losses) = decode_request_json(raw, &Config::default()).unwrap();
    assert!(losses.is_empty());
    let (wire, enc_losses) = encode_request(&req, &Config::default()).unwrap();
    assert!(enc_losses.is_empty());
    let json = serde_json::to_string(&wire).unwrap();
    assert!(json.contains(r#""status":"completed""#));
}
