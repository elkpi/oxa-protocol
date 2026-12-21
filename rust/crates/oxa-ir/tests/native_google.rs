use oxa_ir::NativeAnnotation;
use oxa_ir::{Block, LossReason, Request};

fn google_native(kind: &str, value: &str) -> NativeAnnotation {
    oxa_ir::NativeAnnotation {
        source: "google".into(),
        kind: kind.into(),
        value: value.into(),
        omission: None,
        projection: None,
    }
}

fn bare_google_request(native: Vec<oxa_ir::NativeAnnotation>) -> Request {
    Request {
        model: "m".into(),
        system: vec![],
        messages: vec![oxa_ir::Message {
            role: oxa_ir::Role::User,
            content: vec![Block::Text {
                text: "hi".into(),
                citations: None,
                logprobs: None,
                signature: None,
                native: vec![],
                phase: None,
            }],
        }],
        tools: None,
        tool_choice: None,
        params: None,
        metadata: None,
        native,
        tool_change_groups: Vec::new(),
        compaction_items: Vec::new(),
    }
}

#[test]
fn google_native_kind_losses_per_target() {
    use oxa_ir::omitted_native_request_losses;

    // safety_settings reports unsupported-semantic on every target.
    let req = bare_google_request(vec![google_native(
        "safety_settings",
        r#"[{"category":"H"}]"#,
    )]);
    for target in ["chatcompletions", "responses", "anthropic"] {
        let losses = omitted_native_request_losses(&req, target).expect("losses");
        assert_eq!(losses.len(), 1, "{target}");
        assert_eq!(losses[0].field, "safety_settings");
        assert_eq!(losses[0].reason, LossReason::UnsupportedSemantic);
        assert_eq!(
            losses[0].detail,
            "Gemini safety settings have no target equivalent"
        );
    }

    // top_k is silent on Anthropic, unmapped-field on CC/RE.
    let req = bare_google_request(vec![google_native("top_k", "40")]);
    assert!(
        omitted_native_request_losses(&req, "anthropic")
            .expect("losses")
            .is_empty()
    );
    for target in ["chatcompletions", "responses"] {
        let losses = omitted_native_request_losses(&req, target).expect("losses");
        assert_eq!(losses.len(), 1, "{target}");
        assert_eq!(losses[0].field, "top_k");
        assert_eq!(losses[0].reason, LossReason::UnmappedField);
        assert_eq!(losses[0].detail, "Gemini topK has no target equivalent");
    }

    // thinking_budget degrades when projected from a budget, unmapped beside a level.
    let mut projected = google_native("thinking_budget", "512");
    projected.projection = Some(oxa_ir::NativeProjection {
        origin: "budget".into(),
        effort: oxa_ir::ReasoningEffort::Low,
    });
    let req = bare_google_request(vec![projected]);
    let losses = omitted_native_request_losses(&req, "chatcompletions").expect("losses");
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].reason, LossReason::Degraded);
    assert_eq!(
        losses[0].detail,
        "thinking budget was projected to a reasoning effort"
    );

    let req = bare_google_request(vec![google_native("thinking_budget", "512")]);
    let losses = omitted_native_request_losses(&req, "chatcompletions").expect("losses");
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].reason, LossReason::UnmappedField);
    assert_eq!(
        losses[0].detail,
        "thinking budget has no field when a thinking level is set"
    );

    // includeThoughts reports unmapped-field everywhere.
    let req = bare_google_request(vec![google_native("thinking_include_thoughts", "true")]);
    let losses = omitted_native_request_losses(&req, "chatcompletions").expect("losses");
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].field, "thinking_include_thoughts");
    assert_eq!(losses[0].reason, LossReason::UnmappedField);

    // Projected kinds are silent everywhere.
    for kind in [
        "function_response",
        "function_parameters",
        "response_schema",
        "response_json_schema",
        "response_mime_type",
        "thinking_level",
        "text_enum_mime",
    ] {
        let req = bare_google_request(vec![google_native(kind, "\"x\"")]);
        for target in ["chatcompletions", "responses", "anthropic"] {
            assert!(
                omitted_native_request_losses(&req, target)
                    .expect("losses")
                    .is_empty(),
                "{kind}/{target}"
            );
        }
    }
}
