//! Interactions input audio opt-in behavior (spec/19 N-AUD-5).

use oxa_gemini::{Config, interactions};

fn enabled() -> Config {
    Config {
        input_audio: true,
        ..Config::default()
    }
}

#[test]
fn input_audio_decode_is_opt_in_and_preserves_order() {
    let wire = r#"{"model":"m","input":[{"type":"text","text":"Listen"},{"type":"audio","data":"QUJD","mime_type":"audio/OGG","channels":2,"sample_rate":16000},{"type":"text","text":"after"}]}"#;

    let (legacy, legacy_losses) =
        interactions::decode_request_json(wire, &Config::default()).unwrap();
    let legacy_json = serde_json::to_value(&legacy).unwrap();
    assert_eq!(
        legacy_json["messages"][0]["content"],
        serde_json::json!([
            {"type":"text","text":"Listen"},
            {"type":"text","text":"after"}
        ])
    );
    assert_eq!(legacy_losses.len(), 1);
    assert_eq!(legacy_losses[0].path, "input[1]");
    assert_eq!(
        legacy_losses[0].reason,
        oxa_ir::LossReason::UnsupportedSemantic
    );

    let (request, losses) = interactions::decode_request_json(wire, &enabled()).unwrap();
    let json = serde_json::to_value(&request).unwrap();
    assert_eq!(
        json["messages"][0]["content"],
        serde_json::json!([
            {"type":"text","text":"Listen"},
            {"type":"audio","source":{"type":"inline","media_type":"audio/OGG","data":"QUJD"}},
            {"type":"text","text":"after"}
        ])
    );
    assert_eq!(losses.len(), 2);
    let want: Vec<(&str, &str)> = vec![
        ("input[1].channels", "channels"),
        ("input[1].sample_rate", "sample_rate"),
    ];
    let got: Vec<(&str, &str)> = losses
        .iter()
        .map(|loss| (loss.path.as_str(), loss.field.as_str()))
        .collect();
    assert_eq!(got, want);
    assert!(
        losses
            .iter()
            .all(|loss| loss.reason == oxa_ir::LossReason::UnmappedField)
    );
}

#[test]
fn input_audio_uri_and_non_user_positions_are_losses() {
    let uri = r#"{"model":"m","input":[{"type":"text","text":"Listen"},{"type":"audio","uri":"https://example.test/a.wav","mime_type":"audio/wav","channels":2}]}"#;
    let (request, losses) = interactions::decode_request_json(uri, &enabled()).unwrap();
    let json = serde_json::to_value(&request).unwrap();
    assert_eq!(
        json["messages"][0]["content"],
        serde_json::json!([{"type":"text","text":"Listen"}])
    );
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "input[1]");
    assert_eq!(
        losses[0].detail,
        "audio input has no representation on the target face"
    );

    let assistant = r#"{"model":"m","input":[{"type":"user_input","content":[{"type":"text","text":"q"}]},{"type":"model_output","content":[{"type":"audio","data":5,"uri":null}]}]}"#;
    let (request, losses) = interactions::decode_request_json(assistant, &enabled()).unwrap();
    assert_eq!(request.messages.len(), 1);
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "input[1].content[0]");

    let response = r#"{"id":"r","model":"m","status":"completed","steps":[{"type":"model_output","content":[{"type":"audio","data":5}]}]}"#;
    let (resp, losses) = interactions::decode_response_json(response, &enabled()).unwrap();
    assert!(resp.content.is_empty());
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "steps[0].content[0]");
}

#[test]
fn input_audio_shape_errors_are_structural() {
    let bad = [
        r#"{"type":"audio"}"#,
        r#"{"type":"audio","data":"QQ==","mime_type":"audio/wav","uri":"https://x"}"#,
        r#"{"type":"audio","data":"QQ==","mime_type":"audio/wav","uri":null}"#,
        r#"{"type":"audio","data":null,"mime_type":"audio/wav"}"#,
        r#"{"type":"audio","data":"","mime_type":"audio/wav"}"#,
        r#"{"type":"audio","data":5,"mime_type":"audio/wav"}"#,
        r#"{"type":"audio","data":"QQ=="}"#,
        r#"{"type":"audio","data":"QQ==","mime_type":""}"#,
        r#"{"type":"audio","data":"QQ==","mime_type":5}"#,
        r#"{"type":"audio","data":"QQ==","mime_type":"audio/"}"#,
        r#"{"type":"audio","data":"QQ==","mime_type":"image/png"}"#,
        r#"{"type":"audio","uri":5}"#,
        r#"{"type":"audio","uri":""}"#,
        r#"{"type":"audio","uri":"https://x","mime_type":"image/png"}"#,
    ];
    for item in bad {
        let wire = format!(r#"{{"model":"m","input":[{{"type":"text","text":"hi"}},{item}]}}"#);
        assert!(
            interactions::decode_request_json(&wire, &enabled()).is_err(),
            "{item}"
        );
    }
    let malformed = r#"{"model":"m","input":[{"type":"text","text":"hi"},{"type":"audio","data":5,"mime_type":"image/png"}]}"#;
    let (_, losses) = interactions::decode_request_json(malformed, &Config::default()).unwrap();
    assert_eq!(losses.len(), 1);
}

#[test]
fn input_audio_encode_is_opt_in_and_maps_inline_blocks() {
    let request: oxa_ir::Request = oxa_ir::from_json(
        r#"{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"Listen"},{"type":"audio","source":{"type":"inline","media_type":"audio/ogg","data":"QUJD"}},{"type":"text","text":"after"}]}]}"#,
    )
    .unwrap();
    let (legacy, legacy_losses) =
        interactions::encode_request_json(&request, &Config::default()).unwrap();
    assert!(!legacy.contains("\"audio\""));
    assert_eq!(legacy_losses.len(), 1);
    assert_eq!(legacy_losses[0].path, "messages[0].content[1]");

    let (wire, losses) = interactions::encode_request_json(&request, &enabled()).unwrap();
    assert!(losses.is_empty(), "{losses:?}");
    let value: serde_json::Value = serde_json::from_str(&wire).unwrap();
    assert_eq!(
        value["input"][0]["content"],
        serde_json::json!([
            {"type":"text","text":"Listen"},
            {"type":"audio","mime_type":"audio/ogg","data":"QUJD"},
            {"type":"text","text":"after"}
        ])
    );

    let annotated: oxa_ir::Request = oxa_ir::from_json(
        r#"{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"audio","source":{"type":"inline","media_type":"audio/wav","data":"QQ=="},"native":[{"source":"future_provider","kind":"marker","value":"true"}]}]}]}"#,
    )
    .unwrap();
    let (_, losses) = interactions::encode_request_json(&annotated, &enabled()).unwrap();
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "messages[0].content[0].native[0]");
    assert_eq!(losses[0].field, "source");
}

#[test]
fn input_audio_encode_omits_references_and_tool_result_audio() {
    let reference: oxa_ir::Request = oxa_ir::from_json(
        r#"{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"audio","source":{"type":"reference","provider":"google","reference_type":"file_uri","value":"https://x","media_type":"audio/ogg"}},{"type":"text","text":"Keep"}]}]}"#,
    )
    .unwrap();
    let (wire, losses) = interactions::encode_request_json(&reference, &enabled()).unwrap();
    assert!(!wire.contains("\"audio\""));
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "messages[0].content[0]");
    assert_eq!(
        losses[0].detail,
        "audio input has no representation on the target face"
    );

    let tool_turn: oxa_ir::Request = oxa_ir::from_json(
        r#"{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"go"}]},{"role":"assistant","content":[{"type":"tool_use","id":"c","name":"f","input":"{}"}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"c","content":[{"type":"text","text":"a"},{"type":"audio","source":{"type":"inline","media_type":"audio/wav","data":"QQ=="}},{"type":"text","text":"b"}]}]}]}"#,
    )
    .unwrap();
    let (wire, losses) = interactions::encode_request_json(&tool_turn, &enabled()).unwrap();
    assert!(wire.contains("\"result\":\"ab\""), "{wire}");
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "messages[2].content[0].content[1]");
    assert!(interactions::encode_request_json(&tool_turn, &Config::default()).is_err());

    // A tool result left with no text after the audio drop is a structural
    // error, and an assistant-position audio block keeps its loss.
    let audio_only_result: oxa_ir::Request = oxa_ir::from_json(
        r#"{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"go"}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"c","content":[{"type":"audio","source":{"type":"inline","media_type":"audio/wav","data":"QQ=="}}]}]}]}"#,
    )
    .unwrap();
    assert!(interactions::encode_request_json(&audio_only_result, &enabled()).is_err());

    // An assistant-position audio block cannot come from IR JSON (spec/19 §1
    // rejects it at decode), so this request is built through the plain serde
    // path like the Go structural-literal tests.
    let assistant: oxa_ir::Request = serde_json::from_str(
        r#"{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"go"}]},{"role":"assistant","content":[{"type":"text","text":"hi"},{"type":"audio","source":{"type":"inline","media_type":"audio/wav","data":"QQ=="}}]}]}"#,
    )
    .unwrap();
    let (_, losses) = interactions::encode_request_json(&assistant, &enabled()).unwrap();
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "messages[1].content[1]");
    assert_eq!(
        losses[0].detail,
        "audio input has no representation on the target face"
    );
    let (_, losses) = interactions::encode_request_json(&assistant, &Config::default()).unwrap();
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "messages[1].content[1]");
    assert_eq!(
        losses[0].detail,
        "Interactions has no representation for this block"
    );

    // Invalid inline sources (non-audio MIME, empty data) are losses, not
    // errors, and nothing audio-shaped reaches the wire. IR JSON rejects
    // these shapes itself, so the request comes from the plain serde path.
    let invalid: oxa_ir::Request = serde_json::from_str(
        r#"{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"Keep"},{"type":"audio","source":{"type":"inline","media_type":"image/png","data":"QQ=="}},{"type":"audio","source":{"type":"inline","media_type":"audio/wav","data":""}}]}]}"#,
    )
    .unwrap();
    let (wire, losses) = interactions::encode_request_json(&invalid, &enabled()).unwrap();
    assert!(!wire.contains("\"audio\""), "{wire}");
    let got: Vec<&str> = losses.iter().map(|loss| loss.path.as_str()).collect();
    assert_eq!(
        got,
        vec!["messages[0].content[1]", "messages[0].content[2]"]
    );
}

#[test]
fn input_audio_composes_with_strict_schema() {
    let request: oxa_ir::Request = oxa_ir::from_json(
        r#"{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"audio","source":{"type":"inline","media_type":"audio/wav","data":"QQ=="}}]}]}"#,
    )
    .unwrap();
    let (wire, losses) =
        interactions::encode_request_json_strict_schema(&request, &enabled()).unwrap();
    assert!(losses.is_empty());
    assert!(wire.unwrap().contains("\"audio\""));
}
