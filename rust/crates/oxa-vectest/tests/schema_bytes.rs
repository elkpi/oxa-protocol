//! Byte-level checks on the strict JSON entries: schema source bytes survive
//! the wire (N-SC-13) where the structural vector comparison cannot see them.

use oxa_anthropic as anthropic;
use oxa_chatcompletions as chatcompletions;
use oxa_gemini as gemini;
use oxa_responses as responses;

fn gemini_request() -> oxa_ir::Request {
    gemini::decode_request_json(
        r#"{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"f","parameters":{ "type":"NUMBER", "title":"test", "maximum":1E+2, "minimum":-0 }}]}],"generationConfig":{"responseMimeType":"application/json","responseSchema":{ "type":"NUMBER", "title":"test", "maximum":1E+2, "minimum":-0 }}}"#,
        &gemini::Config::default(),
    )
    .expect("decode")
    .0
}

#[test]
fn json_strict_entries_keep_schema_source_bytes() {
    let request = gemini_request();
    let (text, losses) = chatcompletions::encode_request_json_strict_schema(
        &request,
        &chatcompletions::Config::default(),
        "named",
    )
    .expect("chatcompletions strict json");
    let text = text.expect("document");
    assert!(
        text.contains(
            r#""parameters":{"type":"number","title":"test","maximum":1E+2,"minimum":-0}"#
        ),
        "{text}"
    );
    assert!(
        text.contains(r#""schema":{"type":"number","title":"test","maximum":1E+2,"minimum":-0}"#),
        "{text}"
    );
    assert!(losses.is_empty(), "{losses:?}");

    let (text, losses) = responses::encode_request_json_strict_schema(
        &request,
        &responses::Config::default(),
        "named",
    )
    .expect("responses strict json");
    let text = text.expect("document");
    assert!(
        text.contains(
            r#""parameters":{"type":"number","title":"test","maximum":1E+2,"minimum":-0}"#
        ),
        "{text}"
    );
    assert!(
        text.contains(r#""schema":{"type":"number","title":"test","maximum":1E+2,"minimum":-0}"#),
        "{text}"
    );
    assert!(losses.is_empty(), "{losses:?}");

    let (text, losses) = gemini::interactions::encode_request_json_strict_schema(
        &request,
        &gemini::Config::default(),
    )
    .expect("interactions strict json");
    let text = text.expect("document");
    assert!(
        text.contains(
            r#""parameters":{"type":"number","title":"test","maximum":1E+2,"minimum":-0}"#
        ),
        "{text}"
    );
    // Interactions reports one known loss for the response_schema annotation
    // itself; no schema loss may join it.
    assert!(
        losses
            .iter()
            .all(|l| l.path == "native[0]" && l.field == "response_schema"),
        "{losses:?}"
    );

    let (text, losses) =
        anthropic::encode_request_json_strict_schema(&request, &anthropic::Config::default(), "")
            .expect("anthropic strict json");
    let text = text.expect("document");
    assert!(
        text.contains(
            r#""input_schema":{"type":"number","title":"test","maximum":1E+2,"minimum":-0}"#
        ),
        "{text}"
    );
    // The google-native source and the missing max_tokens report their own
    // known losses; no schema loss may join them.
    assert!(
        losses.iter().all(|l| !l.path.contains("schema")),
        "{losses:?}"
    );
}

/// A stale tool source with a repeated member name fails closed (N-SC-12)
/// instead of silently using the merged value.
#[test]
fn duplicate_tool_source_keys_are_structural_errors() {
    let mut request = gemini_request();
    request.tools.as_mut().unwrap()[0].input_schema_raw = Some(
        r#"{"type":"NUMBER","title":"old","title":"test","maximum":1E+2,"minimum":-0}"#.into(),
    );
    let error = chatcompletions::encode_request_strict_schema(
        &request,
        &chatcompletions::Config::default(),
        "",
    )
    .expect_err("duplicate member");
    assert!(error.to_string().contains("repeats member name"), "{error}");
}
