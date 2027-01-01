//! Focused Gemini face behaviors that the golden vectors do not pin.

use oxa_gemini::{Config, StreamDecoder, StreamEncoder};

fn config() -> Config {
    Config::default()
}

#[test]
fn audio_media_conflicts_and_source_order() {
    let conflict = r#"{"inlineData":{"mimeType":"audio/wav","data":"QQ=="},"fileData":{"mimeType":"audio/wav","fileUri":"fixture"}}"#;
    let direct = format!(r#"{{"model":"m","contents":[{{"role":"user","parts":[{conflict}]}}]}}"#);
    let nested = format!(
        r#"{{"model":"m","contents":[{{"role":"user","parts":[{{"text":"go"}}]}},{{"role":"model","parts":[{{"functionCall":{{"name":"f","id":"c"}}}}]}},{{"role":"user","parts":[{{"functionResponse":{{"name":"f","id":"c","response":{{"output":""}},"parts":[{conflict}]}}}}]}}]}}"#
    );
    assert!(oxa_gemini::decode_request_json(&direct, &config()).is_err());
    assert!(oxa_gemini::decode_request_json(&nested, &config()).is_err());
    let raw = r#"{"model":"m","contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ==","nested":true},"sibling":false}]}]}"#;
    let (_, losses) = oxa_gemini::decode_request_json(raw, &config()).unwrap();
    let paths: Vec<_> = losses.iter().map(|loss| loss.path.as_str()).collect();
    assert_eq!(
        paths,
        [
            "contents[0].parts[0].inlineData.nested",
            "contents[0].parts[0].sibling"
        ]
    );
}

#[test]
fn response_audio_is_dropped_and_dotted_fields_keep_source_order() {
    let response = r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"c","name":"f"}},{"functionResponse":{"id":"c","name":"f","response":{"output":""},"parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ=="}}]}}]},"finishReason":"STOP"}]}"#;
    let (decoded, losses) = oxa_gemini::decode_response_json(response, &config()).unwrap();
    let oxa_ir::Block::ToolResult { content, .. } = &decoded.content[1] else {
        panic!("expected tool result");
    };
    assert!(content.is_empty());
    assert_eq!(losses.len(), 1);
    let dropped = r#"{"model":"m","contents":[{"role":"user","parts":[{"text":"go"}]},{"role":"model","parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ=="},"sibling":false}]}]}"#;
    let (_, dropped_losses) = oxa_gemini::decode_request_json(dropped, &config()).unwrap();
    assert_eq!(dropped_losses.len(), 1);
    let raw = r#"{"model":"m","contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ==","nested":true},"sibling":false}]}],"contents[0].parts[0].inlineData.nested":false}"#;
    let (_, ordered) = oxa_gemini::decode_request_json(raw, &config()).unwrap();
    let fields: Vec<_> = ordered.iter().map(|loss| loss.field.as_str()).collect();
    assert_eq!(
        fields,
        [
            "nested",
            "sibling",
            "contents[0].parts[0].inlineData.nested"
        ]
    );
}

#[test]
fn response_losses_follow_source_order() {
    let raw = r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"c","name":"f","args":{},"callExtra":null},"partExtra":false},{"functionResponse":{"id":"c","name":"f","response":{"output":"ok"},"parts":[{"text":"detail","nestedExtra":1}],"afterParts":0}}]},"finishReason":"STOP"}]}"#;
    let (_, losses) = oxa_gemini::decode_response_json(raw, &config()).unwrap();
    let fields: Vec<_> = losses.iter().map(|loss| loss.field.as_str()).collect();
    assert_eq!(
        fields,
        ["callExtra", "partExtra", "nestedExtra", "afterParts"]
    );
}

#[test]
fn response_order_ignores_a_root_key_that_spells_a_part_path() {
    let raw = r#"{"candidates[0].content.parts[1]":false,"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"text":"go","extra":false},{"inlineData":{"mimeType":"audio/wav","data":"QQ=="}}]},"finishReason":"STOP"}]}"#;
    let (_, losses) = oxa_gemini::decode_response_json(raw, &config()).unwrap();
    let keys: Vec<_> = losses
        .iter()
        .map(|loss| (loss.path.as_str(), loss.field.as_str()))
        .collect();
    assert_eq!(
        keys,
        [
            (
                "candidates[0].content.parts[1]",
                "candidates[0].content.parts[1]"
            ),
            ("candidates[0].content.parts[0].extra", "extra"),
            ("candidates[0].content.parts[1]", "type"),
        ]
    );
}

#[test]
fn image_url_without_mime_is_omitted() {
    let request: oxa_ir::Request = oxa_ir::from_json(
        r#"{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"look"},{"type":"image","url":"https://example.test/picture"}]}]}"#,
    )
    .unwrap();
    let (wire, losses) = oxa_gemini::encode_request(&request, &config()).unwrap();
    let parts = &wire.contents[0].parts;
    assert_eq!(parts.len(), 1);
    assert_eq!(parts[0].text.as_deref(), Some("look"));
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "messages[0].content[1]");
    assert_eq!(losses[0].field, "media_type");
}

#[test]
fn dotted_media_members_keep_source_order() {
    let raw = r#"{"model":"m","contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ==","x.y":false},"after":true}]}]}"#;
    let (_, losses) = oxa_gemini::decode_request_json(raw, &config()).unwrap();
    let fields: Vec<_> = losses.iter().map(|loss| loss.field.as_str()).collect();
    assert_eq!(fields, ["x.y", "after"]);
}

#[test]
fn media_requires_a_string_mime_type() {
    for inline in [
        r#"{"data":"QQ=="}"#,
        r#"{"mimeType":42,"data":"QQ=="}"#,
        r#"{"mimeType":null,"data":"QQ=="}"#,
        r#"{"mimeType":"","data":"QQ=="}"#,
    ] {
        let raw =
            format!(r#"{{"model":"m","contents":[{{"parts":[{{"inlineData":{inline}}}]}}]}}"#);
        assert!(
            oxa_gemini::decode_request_json(&raw, &config()).is_err(),
            "accepted media without a string mimeType: {inline}"
        );
    }
}

#[test]
fn function_object_members_and_response_native() {
    let request = r#"{"model":"m","contents":[{"role":"user","parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"c1","name":"f","args":{},"callInner":1}}]},{"role":"user","parts":[{"functionResponse":{"id":"c1","name":"f","response":{"output":"ok"},"respInner":1}}]}]}"#;
    let (_, losses) = oxa_gemini::decode_request_json(request, &config()).unwrap();
    let paths: Vec<_> = losses
        .iter()
        .map(|loss| (loss.path.as_str(), loss.field.as_str()))
        .collect();
    assert_eq!(
        paths,
        [
            ("contents[1].parts[0].functionCall.callInner", "callInner"),
            (
                "contents[2].parts[0].functionResponse.respInner",
                "respInner"
            ),
        ]
    );
    let response = r#"{"responseId":"resp_fr","modelVersion":"gemini-3-pro","candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"id":"c1","name":"f","args":{}}},{"functionResponse":{"id":"c1","name":"f","response":{"output":"ok"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":2}}"#;
    let (decoded, response_losses) = oxa_gemini::decode_response_json(response, &config()).unwrap();
    assert!(response_losses.is_empty());
    let oxa_ir::Block::ToolResult { native, .. } = &decoded.content[1] else {
        panic!("expected tool result");
    };
    assert!(native.is_empty());
}

#[test]
fn image_media_metadata_reports_losses_at_exact_paths() {
    let raw = r#"{"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"image/png","data":"AAA","displayName":"cat.png","mediaExtra":1}},{"fileData":{"mimeType":"application/pdf","fileUri":"https://example.test/a.pdf","fileExtra":2}}]}],"model":"gemini-2.5-flash"}"#;
    let (_, losses) = oxa_gemini::decode_request_json(raw, &config()).unwrap();
    let paths: Vec<_> = losses.iter().map(|loss| loss.path.as_str()).collect();
    assert_eq!(
        paths,
        [
            "contents[0].parts[0].inlineData.displayName",
            "contents[0].parts[0].inlineData.mediaExtra",
            "contents[0].parts[1].fileData.fileExtra",
        ]
    );
}

#[test]
fn response_audio_uses_the_candidate_source_path() {
    let raw = r#"{"responseId":"resp_audio","modelVersion":"gemini-3-pro","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hello"},{"inlineData":{"mimeType":"audio/wav","data":"QQ=="}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1}}"#;
    let (value, losses) = oxa_gemini::decode_response_json(raw, &config()).unwrap();
    assert_eq!(value.content.len(), 1);
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "candidates[0].content.parts[1]");
}

#[test]
fn invalid_tool_answer_turns_are_rejected() {
    let prefix = r#"{"contents":[{"parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"a","name":"f"}}]}"#;
    for suffix in [
        r#"]}"#,
        r#",{"role":"user","parts":[{"text":"next"}]}]}"#,
        r#",{"role":"model","parts":[{"functionResponse":{"id":"a","name":"f","response":{"output":"ok"}}}]}] }"#,
    ] {
        assert!(
            oxa_gemini::decode_request_json(&[prefix, suffix].concat(), &config()).is_err(),
            "{suffix}"
        );
    }
}

#[test]
fn cross_turn_function_response_is_rejected() {
    let wire = r#"{"model":"m","contents":[{"parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"c","name":"f","args":{}}}]},{"role":"user","parts":[{"text":"next"}]},{"role":"model","parts":[{"functionCall":{"id":"a","name":"f","args":{}}},{"functionCall":{"id":"b","name":"f","args":{}}}]},{"role":"user","parts":[{"functionResponse":{"id":"a","name":"f","response":{"output":"A"}}},{"functionResponse":{"id":"c","name":"f","response":{"output":"C"}}}]}]}"#;
    assert!(oxa_gemini::decode_request_json(wire, &config()).is_err());
}

#[test]
fn duplicate_call_ids_do_not_panic_when_sorting_results() {
    let wire = r#"{"model":"m","contents":[{"parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"b","name":"f","args":{}}}]},{"role":"user","parts":[{"text":"next"}]},{"role":"model","parts":[{"functionCall":{"id":"a","name":"f","args":{}}},{"functionCall":{"id":"a","name":"f","args":{}}}]},{"role":"user","parts":[{"functionResponse":{"id":"a","name":"f","response":{"output":"A"}}},{"functionResponse":{"id":"b","name":"f","response":{"output":"B"}}}]}]}"#;
    assert!(oxa_gemini::decode_request_json(wire, &config()).is_err());
}

#[test]
fn non_object_response_annotation_falls_back_to_object() {
    let wire = r#"{"contents":[{"parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"a","name":"f"},"thoughtSignature":"s"}]},{"role":"user","parts":[{"functionResponse":{"id":"a","name":"f","response":{"output":null}}}]}]}"#;
    let (mut request, _) = oxa_gemini::decode_request_json(wire, &config()).unwrap();
    for raw in ["null", "[]", "42"] {
        let oxa_ir::Block::ToolResult {
            native, content, ..
        } = &mut request.messages[2].content[0]
        else {
            panic!("result missing");
        };
        native[0].value = raw.to_owned();
        let oxa_ir::Block::Text { text, .. } = &mut content[0] else {
            panic!("text missing");
        };
        *text = raw.to_owned();
        let (encoded, _) = oxa_gemini::encode_request_json(&request, &config()).unwrap();
        let wire: serde_json::Value = serde_json::from_str(&encoded).unwrap();
        assert_eq!(
            wire["contents"][2]["parts"][0]["functionResponse"]["response"],
            serde_json::json!({"output": raw})
        );
    }
}

#[test]
fn function_response_preserves_compact_source() {
    let body = r#"{"output": { "2" : 1.00, "1": [1e400,{"z":"\u0061"}] }}"#;
    let wire = format!(
        r#"{{"model":"m","contents":[{{"parts":[{{"text":"go"}}]}},{{"role":"model","parts":[{{"functionCall":{{"id":"a","name":"f","args":{{}}}},"thoughtSignature":"s"}}]}},{{"role":"user","parts":[{{"functionResponse":{{"id":"a","name":"f","response":{body}}}}}]}}]}}"#
    );
    let (request, losses) = oxa_gemini::decode_request_json(&wire, &config()).unwrap();
    assert!(losses.is_empty());
    let oxa_ir::Block::ToolResult { content, .. } = &request.messages[2].content[0] else {
        panic!("result missing")
    };
    let oxa_ir::Block::Text { text, .. } = &content[0] else {
        panic!("text missing")
    };
    assert_eq!(text, r#"{"2":1.00,"1":[1e400,{"z":"\u0061"}]}"#);
    let (encoded, _) = oxa_gemini::encode_request_json(&request, &config()).unwrap();
    assert!(encoded.contains(body));
}

#[test]
fn both_response_schema_dialects_are_rejected() {
    let raw = r#"{"model":"m","contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"responseSchema":{"type":"STRING"}}}"#;
    let (mut request, _) = oxa_gemini::decode_request_json(raw, &config()).unwrap();
    let other = oxa_ir::NativeAnnotation {
        source: "google".into(),
        kind: "response_json_schema".into(),
        value: "{\"type\":\"STRING\"}".into(),
        omission: None,
        projection: None,
    };
    for native in [
        vec![request.native[0].clone(), other.clone()],
        vec![other.clone(), request.native[0].clone()],
    ] {
        request.native = native;
        assert!(oxa_gemini::encode_request(&request, &config()).is_err());
    }
    // The rule does not depend on params being present.
    request.params = None;
    assert!(oxa_gemini::encode_request(&request, &config()).is_err());
}

#[test]
fn tool_with_both_response_schema_dialects_is_rejected() {
    let raw = r#"{"model":"m","contents":[{"parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"f","response":{"type":"STRING"}}]}]}"#;
    let (mut request, _) = oxa_gemini::decode_request_json(raw, &config()).unwrap();
    let other = oxa_ir::NativeAnnotation {
        source: "google".into(),
        kind: "response_json_schema".into(),
        value: "{\"type\":\"STRING\"}".into(),
        omission: None,
        projection: None,
    };
    {
        let tools = request.tools.as_mut().expect("tools");
        tools[0].native = vec![tools[0].native[0].clone(), other.clone()];
    }
    assert!(oxa_gemini::encode_request(&request, &config()).is_err());
    {
        let tools = request.tools.as_mut().expect("tools");
        tools[0].native = vec![other, tools[0].native[0].clone()];
    }
    assert!(oxa_gemini::encode_request(&request, &config()).is_err());
}

#[test]
fn response_schema_sidecar_mismatch_is_rejected() {
    let raw = r#"{"model":"m","contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"responseSchema":{"type":"STRING","enum":["A"]}}}"#;
    let (mut request, _) = oxa_gemini::decode_request_json(raw, &config()).unwrap();
    let Some(oxa_ir::ResponseFormat::JsonSchema { schema, .. }) =
        request.params.as_mut().unwrap().response_format.as_mut()
    else {
        panic!("schema missing")
    };
    schema.insert("enum".into(), serde_json::json!(["B"]));
    assert!(oxa_gemini::encode_request(&request, &config()).is_err());
}

#[test]
fn in_memory_schema_uses_current_value_not_stale_annotation() {
    let raw = r#"{"model":"m","contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"responseSchema":{"type":"STRING","enum":["A"]}}}"#;
    let (mut request, _) = oxa_gemini::decode_request_json(raw, &config()).unwrap();
    let Some(oxa_ir::ResponseFormat::JsonSchema {
        schema, schema_raw, ..
    }) = request.params.as_mut().unwrap().response_format.as_mut()
    else {
        panic!("schema missing")
    };
    schema.insert("enum".into(), serde_json::json!(["B"]));
    *schema_raw = None;
    let (text, losses) = oxa_gemini::encode_request_json(&request, &config()).unwrap();
    assert!(losses.is_empty(), "{losses:?}");
    assert!(!text.contains(r#""A""#), "{text}");
    assert!(
        text.contains(r#""responseSchema":{"enum":["B"],"type":"STRING"}"#),
        "{text}"
    );
}

#[test]
fn native_only_params_survive_the_round_trip() {
    let raw = r#"{"model":"m","contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"topK":40,"thinkingConfig":{"includeThoughts":false}}}"#;
    let (request, _) = oxa_gemini::decode_request_json(raw, &config()).unwrap();
    assert!(request.params.is_none());
    let (text, losses) = oxa_gemini::encode_request_json(&request, &config()).unwrap();
    assert!(losses.is_empty(), "{losses:?}");
    assert!(text.contains(r#""topK":40"#), "{text}");
    assert!(text.contains(r#""includeThoughts":false"#), "{text}");
}

#[test]
fn explicit_false_is_error_maps_to_output() {
    let raw = r#"{"model":"m","contents":[{"role":"user","parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"a","name":"f"},"thoughtSignature":"s"}]},{"role":"user","parts":[{"functionResponse":{"id":"a","name":"f","response":{"output":"OK"}}}]}]}"#;
    let (mut request, _) = oxa_gemini::decode_request_json(raw, &config()).unwrap();
    let oxa_ir::Block::ToolResult { is_error, .. } = &mut request.messages[2].content[0] else {
        panic!("missing tool result")
    };
    *is_error = Some(false);
    let (text, losses) = oxa_gemini::encode_request_json(&request, &config()).unwrap();
    assert!(losses.is_empty(), "{losses:?}");
    assert!(text.contains(r#""output":"OK""#), "{text}");
    assert!(!text.contains(r#""error""#), "{text}");
}

#[test]
fn unowned_stream_signature_is_reported() {
    let mut decoder = StreamDecoder::new(&config());
    let events = decoder.feed_json(r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"text":"","thoughtSignature":"sig"}]},"finishReason":"STOP"}]}"#).unwrap();
    assert!(
        !events
            .iter()
            .any(|event| matches!(event, oxa_ir::Event::ContentBlockStart { .. }))
    );
    assert_eq!(decoder.losses().len(), 1);
    assert_eq!(decoder.losses()[0].field, "thoughtSignature");
}

#[test]
fn empty_text_survives_nonstream_round_trip() {
    let raw = r#"{"contents":[{"parts":[{"text":""}]}]}"#;
    let (request, _) = oxa_gemini::decode_request_json(raw, &config()).unwrap();
    assert!(
        matches!(&request.messages[0].content[..], [oxa_ir::Block::Text { text, .. }] if text.is_empty())
    );
    let (wire, _) = oxa_gemini::encode_request_json(&request, &config()).unwrap();
    let value: serde_json::Value = serde_json::from_str(&wire).unwrap();
    assert_eq!(value["contents"][0]["parts"][0]["text"], "");
}

#[test]
fn orphan_response_schema_annotation_is_dropped() {
    let raw = r#"{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"responseSchema":{"type":"STRING"}}}"#;
    let (mut request, _) = oxa_gemini::decode_request_json(raw, &config()).unwrap();
    request.params.as_mut().unwrap().response_format = None;
    let (text, losses) = oxa_gemini::encode_request_json(&request, &config()).unwrap();
    assert!(losses.is_empty(), "{losses:?}");
    assert!(!text.contains("responseSchema"), "{text}");
    assert!(!text.contains("generationConfig"), "{text}");
}

#[test]
fn response_schema_text_is_preserved() {
    let raw = r#"{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"responseSchema":{ "type" : "STRING" }}}"#;
    let (request, _) = oxa_gemini::decode_request_json(raw, &config()).unwrap();
    let (text, losses) = oxa_gemini::encode_request_json(&request, &config()).unwrap();
    assert!(losses.is_empty(), "{losses:?}");
    assert!(
        text.contains(r#""responseSchema":{ "type" : "STRING" }"#),
        "schema text was rewritten: {text}"
    );
}

#[test]
fn distinct_preview_calls_each_report_a_loss() {
    let mut decoder = StreamDecoder::new(&config());
    decoder.feed_json(r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"a","name":"f","partialArgs":[]}},{"functionCall":{"id":"b","name":"g","partialArgs":[]}}]},"finishReason":"STOP"}]}"#).unwrap();
    assert_eq!(decoder.losses().len(), 2);
}

#[test]
fn unsupported_preview_continuation_is_not_replayed() {
    let mut decoder = StreamDecoder::new(&config());
    decoder.feed_json(r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"c","name":"f","partialArgs":[],"willContinue":true}}]}}]}"#).unwrap();
    let events = decoder.feed_json(r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"c","name":"f","args":{"x":1}}}]},"finishReason":"STOP"}]}"#).unwrap();
    assert!(!events.iter().any(|e| matches!(
        e,
        oxa_ir::Event::ContentBlockStart {
            block: oxa_ir::Block::ToolUse { .. },
            ..
        }
    )));
    assert_eq!(decoder.losses().len(), 1);
}

#[test]
fn synthetic_call_ids_are_unique_across_chunks() {
    let mut decoder = StreamDecoder::new(&config());
    decoder.feed_json(r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"name":"a","args":{}}}]}}]}"#).unwrap();
    let events = decoder.feed_json(r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"name":"b","args":{}}}]},"finishReason":"STOP"}]}"#).unwrap();
    let ids: Vec<_> = events
        .iter()
        .filter_map(|e| match e {
            oxa_ir::Event::ContentBlockStart {
                block: oxa_ir::Block::ToolUse { id, .. },
                ..
            } => Some(id),
            _ => None,
        })
        .collect();
    assert_eq!(ids.len(), 2);
    assert_ne!(ids[0], ids[1]);
}

#[test]
fn function_response_parts_decode_to_additional_blocks() {
    let raw = r#"{"contents":[
        {"role":"model","parts":[{"functionCall":{"id":"c1","name":"weather","args":{}},"thoughtSignature":"SIG"}]},
        {"role":"user","parts":[{"functionResponse":{"id":"c1","name":"weather","response":{"output":""},"parts":[
            {"text":"detail"},{"inlineData":{"mimeType":"image/png","data":"QQ=="}}
        ]}}]}
    ]}"#;
    let (request, losses) = oxa_gemini::decode_request_json(raw, &config()).expect("decode");
    assert!(losses.is_empty(), "{losses:?}");
    let result = request
        .messages
        .iter()
        .flat_map(|message| &message.content)
        .find_map(|block| match block {
            oxa_ir::Block::ToolResult { content, .. } => Some(content.clone()),
            _ => None,
        })
        .expect("tool result");
    assert_eq!(result.len(), 2);
    assert!(matches!(&result[0], oxa_ir::Block::Text { text, .. } if text == "detail"));
    assert!(matches!(&result[1], oxa_ir::Block::Image { data: Some(data), .. } if data == "QQ=="));
}

#[test]
fn pdf_url_decodes_to_a_schema_valid_document() {
    let raw = r#"{"model":"m","contents":[{"role":"user","parts":[{"fileData":{"mimeType":"application/pdf","fileUri":"https://example.com/a.pdf"}}]}]}"#;
    let (request, losses) = oxa_gemini::decode_request_json(raw, &config()).expect("decode");
    assert!(losses.is_empty(), "{losses:?}");
    assert!(
        matches!(
            &request.messages[0].content[0],
            oxa_ir::Block::Document { media_type: None, url: Some(url), .. }
                if url == "https://example.com/a.pdf"
        ),
        "{:?}",
        request.messages[0].content[0]
    );
}

#[test]
fn thinking_budget_projects_effort_and_round_trips() {
    let raw = r#"{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"thinkingConfig":{"thinkingBudget":8192}}}"#;
    let (request, losses) = oxa_gemini::decode_request_json(raw, &config()).expect("decode");
    assert!(losses.is_empty(), "{losses:?}");
    assert_eq!(
        request.params.as_ref().and_then(|p| p.reasoning_effort),
        Some(oxa_ir::ReasoningEffort::Medium)
    );
    assert_eq!(request.native.len(), 1);
    assert_eq!(request.native[0].kind, "thinking_budget");
    assert_eq!(request.native[0].value, "8192");
    let projection = request.native[0].projection.as_ref().expect("projection");
    assert_eq!(projection.origin, "budget");
    assert_eq!(projection.effort, oxa_ir::ReasoningEffort::Medium);
    let (wire, encode_losses) = oxa_gemini::encode_request(&request, &config()).expect("encode");
    assert!(encode_losses.is_empty(), "{encode_losses:?}");
    let value = serde_json::to_value(&wire).expect("wire");
    let thinking = &value["generationConfig"]["thinkingConfig"];
    assert_eq!(thinking["thinkingBudget"], 8192);
    assert!(thinking.get("thinkingLevel").is_none());
}

#[test]
fn encode_preserves_function_argument_bytes() {
    let raw = r#"{"model":"m","contents":[{"role":"user","parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"call","name":"f","args":{ "x" : 1e+02 }},"thoughtSignature":"SIG"}]},{"role":"user","parts":[{"functionResponse":{"id":"call","name":"f","response":{"output":"ok"}}}]}]}"#;
    let (request, losses) = oxa_gemini::decode_request_json(raw, &config()).expect("decode");
    assert!(losses.is_empty(), "{losses:?}");
    let (wire, encode_losses) = oxa_gemini::encode_request(&request, &config()).expect("encode");
    assert!(encode_losses.is_empty(), "{encode_losses:?}");
    let text = serde_json::to_string(&wire).expect("wire");
    assert!(
        text.contains(r#""args":{ "x" : 1e+02 }"#),
        "argument text was rewritten: {text}"
    );
}

#[test]
fn encode_multiblock_tool_result_writes_parts_and_empty_response() {
    let raw = r#"{"specVersion":"0.3.0","model":"m","messages":[
        {"role":"user","content":[{"type":"text","text":"go"}]},
        {"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"weather","input":"{\"city\":\"Paris\"}","signature":"SIG"}]},
        {"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","content":[
            {"type":"text","text":"detail"},
            {"type":"image","media_type":"image/png","data":"QQ=="}
        ]}]}
    ]}"#;
    let request = oxa_ir::from_json(raw).expect("parse IR");
    let (wire, losses) = oxa_gemini::encode_request(&request, &config()).expect("encode");
    assert!(losses.is_empty(), "{losses:?}");
    let encoded = serde_json::to_value(&wire).expect("json");
    let response = &encoded["contents"][2]["parts"][0]["functionResponse"];
    assert_eq!(response["response"]["output"], "");
    assert_eq!(response["parts"][0]["text"], "detail");
    assert_eq!(response["parts"][1]["inlineData"]["data"], "QQ==");
}

#[test]
fn stream_json_feed_keeps_raw_function_arguments() {
    let mut decoder = StreamDecoder::new(&config());
    let events = decoder
        .feed_json(
            r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"f","args":{ "x" : 1e+02 }}}]},"finishReason":"STOP"}]}"#,
        )
        .expect("feed");
    let start = events
        .iter()
        .find_map(|event| match event {
            oxa_ir::Event::ContentBlockStart { block, .. } => Some(block),
            _ => None,
        })
        .expect("block start");
    assert!(matches!(
        start,
        oxa_ir::Block::ToolUse { input, .. } if input == "{ \"x\" : 1e+02 }"
    ));
}

#[test]
fn stream_encoder_buffers_tool_arguments_and_omits_synthetic_ids() {
    let mut encoder = StreamEncoder::new(&config());
    let events = [
        oxa_ir::Event::MessageStart {
            id: "r".into(),
            model: "m".into(),
        },
        oxa_ir::Event::ContentBlockStart {
            index: 0,
            block: oxa_ir::Block::ToolUse {
                id: "gemini_call_0_0".into(),
                name: "f".into(),
                input: "{\"x\":1e+02}".into(),
                signature: Some("SIG".into()),
                native: Vec::new(),
            },
        },
        oxa_ir::Event::ContentBlockDelta {
            index: 0,
            delta: oxa_ir::Delta::InputJsonDelta {
                partial_json: "{\"x\":".into(),
            },
        },
        oxa_ir::Event::ContentBlockDelta {
            index: 0,
            delta: oxa_ir::Delta::InputJsonDelta {
                partial_json: "1e+02}".into(),
            },
        },
        oxa_ir::Event::ContentBlockStop { index: 0 },
    ];
    let mut chunks = Vec::new();
    for event in events {
        let (out, _) = encoder.apply(&event).expect("apply");
        chunks.extend(out);
    }
    assert_eq!(chunks.len(), 1);
    let call = &chunks[0].candidates[0]
        .content
        .as_ref()
        .expect("content")
        .parts[0]
        .function_call
        .as_ref()
        .expect("call");
    assert!(call.id.is_empty(), "synthetic id must be omitted");
    assert_eq!(call.args.as_ref().expect("args").get(), "{\"x\":1e+02}");
}

#[test]
fn stream_serialization_preserves_function_argument_bytes() {
    let mut encoder = StreamEncoder::new(&config());
    let events = [
        oxa_ir::Event::MessageStart {
            id: "r".into(),
            model: "m".into(),
        },
        oxa_ir::Event::ContentBlockStart {
            index: 0,
            block: oxa_ir::Block::ToolUse {
                id: "call".into(),
                name: "f".into(),
                input: "{ \"x\" : 1e+02 }".into(),
                signature: None,
                native: Vec::new(),
            },
        },
        oxa_ir::Event::ContentBlockStop { index: 0 },
    ];
    let mut chunks = Vec::new();
    for event in events {
        chunks.extend(encoder.apply(&event).unwrap().0);
    }
    assert_eq!(chunks.len(), 1);
    let raw = serde_json::to_string(&chunks[0]).unwrap();
    assert!(raw.contains(r#""args":{ "x" : 1e+02 }"#), "{raw}");
}

#[test]
fn encoder_rejects_terminal_event_with_open_block() {
    let mut encoder = StreamEncoder::new(&config());
    encoder
        .apply(&oxa_ir::Event::MessageStart {
            id: "r".into(),
            model: "m".into(),
        })
        .expect("start");
    encoder
        .apply(&oxa_ir::Event::ContentBlockStart {
            index: 0,
            block: oxa_ir::Block::Text {
                text: String::new(),
                citations: None,
                logprobs: None,
                signature: None,
                native: Vec::new(),
                phase: None,
            },
        })
        .expect("block");
    let err = encoder
        .apply(&oxa_ir::Event::MessageDelta {
            stop_reason: oxa_ir::StopReason::EndTurn,
            stop_sequence: None,
            usage: oxa_ir::Usage::default(),
            resumption: None,
        })
        .expect_err("open block must reject the terminal");
    assert!(err.to_string().contains("open block"));
}

#[test]
fn rejects_empty_audio_and_audits_nested_media_fields() {
    for part in [
        r#"{"inlineData":{"mimeType":"audio/wav","data":""}}"#,
        r#"{"fileData":{"mimeType":"audio/wav","fileUri":""}}"#,
        r#"{"inlineData":{"mimeType":"audio/","data":"QQ=="}}"#,
        r#"{"fileData":{"mimeType":"audio/","fileUri":"https://example.test/f"}}"#,
    ] {
        let wire = format!(r#"{{"model":"m","contents":[{{"role":"user","parts":[{part}]}}]}}"#);
        assert!(
            oxa_gemini::decode_request_json(&wire, &config()).is_err(),
            "{part}"
        );
    }
    let wire = r#"{"model":"m","contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/wav","extension":true,"displayName":"clip","data":"QQ=="}},{"fileData":{"mimeType":"audio/wav","fileUri":"fixture","extension":false}}]}]}"#;
    let (_, losses) = oxa_gemini::decode_request_json(wire, &config()).expect("decode");
    let got: Vec<_> = losses
        .iter()
        .map(|loss| (loss.path.as_str(), loss.reason))
        .collect();
    assert_eq!(
        got,
        vec![
            (
                "contents[0].parts[0].inlineData.extension",
                oxa_ir::LossReason::UnmappedField
            ),
            (
                "contents[0].parts[0].inlineData.displayName",
                oxa_ir::LossReason::UnmappedField
            ),
            (
                "contents[0].parts[1].fileData.extension",
                oxa_ir::LossReason::UnmappedField
            ),
        ]
    );
}

#[test]
fn cc_and_responses_thinking_signature_loss_uses_the_part_path() {
    // The part-level path rule (spec/20 §9) applies to thinking blocks too.
    let mut cc = oxa_chatcompletions::StreamEncoder::new(&oxa_chatcompletions::Config::default());
    cc.apply(&oxa_ir::Event::MessageStart {
        id: "r".into(),
        model: "m".into(),
    })
    .expect("start");
    let (_, losses) = cc
        .apply(&oxa_ir::Event::ContentBlockStart {
            index: 0,
            block: oxa_ir::Block::Thinking {
                thinking: String::new(),
                signature: Some("SIG".into()),
                native: Vec::new(),
                kind: None,
            },
        })
        .expect("block");
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "events[1].block");
}

#[test]
fn public_response_wire_preserves_all_candidates() {
    let raw = r#"{"candidates":[{"index":0,"content":{"parts":[{"text":"first"}]},"finishReason":"STOP"},{"index":1,"content":{"parts":[{"text":"second"}]},"finishReason":"MAX_TOKENS"}]}"#;
    let wire: oxa_gemini::Response = serde_json::from_str(raw).expect("wire");
    assert_eq!(wire.candidates[1].index, 1);
    assert_eq!(wire.candidates[1].finish_reason, "MAX_TOKENS");
    let encoded = serde_json::to_value(&wire).expect("serialize");
    assert_eq!(
        encoded["candidates"][1]["content"]["parts"][0]["text"],
        "second"
    );
}

#[test]
fn encode_rejects_invalid_audio_sources_and_native_hosts() {
    let text = r#"{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"go"}]}]}"#;
    let mut request: oxa_ir::Request = oxa_ir::from_json(text).expect("ir");
    request.messages = vec![oxa_ir::Message {
        role: oxa_ir::Role::User,
        content: vec![oxa_ir::Block::Audio {
            source: oxa_ir::AudioSource::Inline {
                media_type: "audio/wav".into(),
                data: String::new(),
            },
            native: Vec::new(),
        }],
    }];
    assert!(oxa_gemini::encode_request_json(&request, &config()).is_err());

    request.messages[0].content = vec![oxa_ir::Block::Audio {
        source: oxa_ir::AudioSource::Inline {
            media_type: "audio/wav".into(),
            data: "QQ==".into(),
        },
        native: vec![oxa_ir::NativeAnnotation {
            source: "openai".into(),
            kind: "prompt_cache_breakpoint".into(),
            value: "{}".into(),
            omission: None,
            projection: None,
        }],
    }];
    assert!(oxa_gemini::encode_request_json(&request, &config()).is_err());
}

#[test]
fn malformed_extra_candidate_does_not_fail_the_retained_one() {
    let raw = r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"},{"content":{"role":"model","parts":[{"inlineData":{"mimeType":null}}]}}]}"#;

    let (response, losses) = oxa_gemini::decode_response_json(raw, &config()).expect("response");
    assert_eq!(response.content.len(), 1);
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "candidates[1]");

    let mut decoder = StreamDecoder::new(&config());
    let events = decoder.feed_json(raw).expect("stream chunk");
    assert!(!events.is_empty());
    assert_eq!(decoder.losses().len(), 1);
    assert_eq!(decoder.losses()[0].path, "candidates[1]");
}

#[test]
fn stream_usage_validation_is_retryable_and_refusal_keeps_usage() {
    let mut decoder = StreamDecoder::new(&config());
    let invalid = r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":-1}}"#;
    assert!(decoder.feed_json(invalid).is_err());
    assert!(decoder.losses().is_empty());

    let first = decoder
        .feed_json(
            r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":2,"vendor":3}}"#,
        )
        .expect("first chunk after retry");
    assert!(first.len() >= 2);
    assert!(decoder.losses().iter().any(|loss| {
        loss.path == "usageMetadata.vendor" && loss.reason.as_str() == "unmapped-field"
    }));

    let refusal = decoder
        .feed_json(
            r#"{"responseId":"r","modelVersion":"m","promptFeedback":{"blockReason":"SAFETY"}}"#,
        )
        .expect("refusal chunk");
    let Some((stop_reason, usage)) = refusal.iter().find_map(|event| match event {
        oxa_ir::Event::MessageDelta {
            stop_reason, usage, ..
        } => Some((stop_reason, usage)),
        _ => None,
    }) else {
        panic!("expected message_delta terminal event");
    };
    assert_eq!(*stop_reason, oxa_ir::StopReason::Refusal);
    assert_eq!(usage.input_tokens, 1);
    assert_eq!(usage.output_tokens, 2);
    assert!(decoder.losses().iter().any(|loss| {
        loss.path == "promptFeedback.blockReason" && loss.reason.as_str() == "degraded"
    }));
}

#[test]
fn usage_encode_rejects_reasoning_exceeding_output_and_overflow() {
    let mut encoder = StreamEncoder::new(&config());
    encoder
        .apply(&oxa_ir::Event::MessageStart {
            id: "r".into(),
            model: "m".into(),
        })
        .unwrap();
    let err = encoder.apply(&oxa_ir::Event::MessageDelta {
        stop_reason: oxa_ir::StopReason::EndTurn,
        stop_sequence: None,
        usage: oxa_ir::Usage {
            input_tokens: 1,
            output_tokens: 2,
            output_tokens_details: Some(oxa_ir::OutputTokensDetails {
                reasoning_tokens: 3,
            }),
            ..oxa_ir::Usage::default()
        },
        resumption: None,
    });
    assert!(err.is_err());

    let response = oxa_ir::Response {
        id: "r".into(),
        model: "m".into(),
        content: vec![oxa_ir::Block::Text {
            logprobs: None,
            text: "x".into(),
            citations: None,
            native: Vec::new(),
            signature: None,
            phase: None,
        }],
        stop_reason: oxa_ir::StopReason::EndTurn,
        stop_sequence: None,
        usage: oxa_ir::Usage {
            input_tokens: i64::MAX,
            output_tokens: 1,
            ..oxa_ir::Usage::default()
        },
        resumption: None,
    };
    assert!(oxa_gemini::encode_response(&response, &config()).is_err());
}

#[test]
fn stream_first_chunk_part_error_is_retryable() {
    let mut decoder = StreamDecoder::new(&config());
    let invalid = r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{}]}}]}"#;
    assert!(decoder.feed_json(invalid).is_err());
    let events = decoder
        .feed_json(
            r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}"#,
        )
        .expect("retried first chunk");
    assert!(matches!(
        events.first(),
        Some(oxa_ir::Event::MessageStart { .. })
    ));
}

#[test]
fn stream_refusal_invalid_usage_is_retryable() {
    let mut decoder = StreamDecoder::new(&config());
    decoder
        .feed_json(
            r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":2}}"#,
        )
        .expect("first chunk");
    assert!(
        decoder
            .feed_json(
                r#"{"responseId":"r","modelVersion":"m","promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":-1}}"#,
            )
            .is_err()
    );
    assert!(decoder.losses().is_empty());
    let events = decoder
        .feed_json(
            r#"{"responseId":"r","modelVersion":"m","promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":4,"vendor":1}}"#,
        )
        .expect("retried refusal");
    let usage = events
        .iter()
        .find_map(|event| match event {
            oxa_ir::Event::MessageDelta { usage, .. } => Some(usage),
            _ => None,
        })
        .expect("message_delta");
    assert_eq!(usage.input_tokens, 3);
    assert_eq!(usage.output_tokens, 4);
    assert_eq!(decoder.losses().len(), 2);
}

#[test]
fn usage_metadata_reports_typed_unmapped_fields() {
    let mut decoder = StreamDecoder::new(&config());
    let raw = r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":2,"toolUsePromptTokenCount":1,"promptTokensDetails":[{"modality":"TEXT"}],"candidatesTokensDetails":[{"modality":"TEXT"}]}}"#;
    decoder.feed_json(raw).expect("chunk");
    let paths: Vec<_> = decoder
        .losses()
        .iter()
        .map(|loss| loss.path.as_str())
        .collect();
    assert_eq!(paths.len(), 3, "{paths:?}");
    for path in [
        "usageMetadata.toolUsePromptTokenCount",
        "usageMetadata.promptTokensDetails",
        "usageMetadata.candidatesTokensDetails",
    ] {
        assert!(paths.contains(&path), "{paths:?}");
    }
}

#[test]
fn stream_terminal_chunk_part_error_is_retryable() {
    let mut decoder = StreamDecoder::new(&config());
    decoder
        .feed_json(
            r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]}}]}"#,
        )
        .expect("first chunk");
    assert!(
        decoder
            .feed_json(
                r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3,"vendor":1}}"#,
            )
            .is_err()
    );
    assert!(decoder.losses().is_empty());
    decoder
        .feed_json(
            r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"text":"done"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3}}"#,
        )
        .expect("retried terminal chunk");
    assert!(decoder.losses().is_empty());
}

#[test]
fn stream_terminal_chunk_restores_buffered_call_state() {
    let mut decoder = StreamDecoder::new(&config());
    decoder
        .feed_json(
            r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"c1","name":"f","args":{}}}]}}]}"#,
        )
        .expect("first chunk");
    assert!(
        decoder
            .feed_json(
                r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"c2","name":"g","args":{}}},{}]},"finishReason":"STOP"}]}"#,
            )
            .is_err()
    );
    assert!(decoder.losses().is_empty());
    let events = decoder
        .feed_json(
            r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"c2","name":"g","args":{}}}]},"finishReason":"STOP"}]}"#,
        )
        .expect("retried terminal chunk");
    let ids: Vec<_> = events
        .iter()
        .filter_map(|event| match event {
            oxa_ir::Event::ContentBlockStart {
                block: oxa_ir::Block::ToolUse { id, .. },
                ..
            } => Some(id.as_str()),
            _ => None,
        })
        .collect();
    assert_eq!(ids, vec!["c1", "c2"]);
}

#[test]
fn stream_classifies_unsupported_parts() {
    let mut server = StreamDecoder::new(&config());
    server
        .feed_json(
            r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"toolCall":{}}]},"finishReason":"STOP"}]}"#,
        )
        .expect("server chunk");
    assert_eq!(server.losses().len(), 1);
    assert_eq!(server.losses()[0].path, "candidates[0].content.parts[0]");
    assert_eq!(
        server.losses()[0].detail,
        "Gemini server tool history has no IR equivalent"
    );
    let mut media = StreamDecoder::new(&config());
    media
        .feed_json(
            r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"inlineData":{"mimeType":"video/mp4","data":"QQ=="}}]},"finishReason":"STOP"}]}"#,
        )
        .expect("media chunk");
    assert_eq!(media.losses().len(), 1);
    assert_eq!(
        media.losses()[0].detail,
        "Gemini part has no supported IR representation"
    );
    let mut unknown = StreamDecoder::new(&config());
    assert!(
        unknown
            .feed_json(
                r#"{"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"vendor":1}]}}]}"#,
            )
            .is_err()
    );
    assert!(unknown.losses().is_empty());
}

#[test]
fn default_json_entry_keeps_the_released_tool_schema_bytes() {
    let schema = "{ \"type\" : \"OBJECT\", \"title\" : \"A&B\", \"maximum\" : 1.00 }";
    let raw = format!(
        r#"{{"model":"m","contents":[{{"role":"user","parts":[{{"text":"hi"}}]}}],"tools":[{{"functionDeclarations":[{{"name":"f","parameters":{}}}]}}]}}"#,
        schema
    );
    let (request, losses) = oxa_gemini::decode_request_json(&raw, &config()).unwrap();
    assert!(losses.is_empty());
    // Released v4.0.0: the default JSON entry writes the parsed value with
    // sorted members, not the retained source text (spec/24 §13).
    let (text, losses) = oxa_gemini::encode_request_json(&request, &config()).unwrap();
    assert!(losses.is_empty());
    assert!(
        text.contains(r#""parameters":{"maximum":1.00,"title":"A&B","type":"OBJECT"}"#),
        "{text}"
    );
    assert!(!text.contains(schema), "{text}");
    // The strict entry is the one that keeps the arrived bytes (N-SC-13).
    let (strict, losses) =
        oxa_gemini::encode_request_json_strict_schema(&request, &config(), "").unwrap();
    assert!(losses.is_empty());
    assert!(strict.unwrap().contains(schema));
}

#[test]
fn function_declaration_keeps_its_released_fields() {
    let declaration = oxa_gemini::FunctionDeclaration {
        name: "f".into(),
        description: None,
        parameters: None,
        parameters_json_schema: Some(serde_json::json!({"type": "object"})),
        response: None,
        response_json_schema: None,
        extra: Default::default(),
    };
    let text = serde_json::to_string(&declaration).unwrap();
    assert!(
        text.contains(r#""parametersJsonSchema":{"type":"object"}"#),
        "{text}"
    );
}

#[test]
fn schema_sources_follow_tools_past_a_native_member() {
    // A native member sits between two function tools. Decode emits the native
    // tool after the declarations of its own wire tool, so the source text of
    // the second function tool must skip that slot (spec/24 N-SC-13).
    let raw = r#"{"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"first","parameters":{ "type":"OBJECT", "title":"first" }}],"googleSearch":{}},{"functionDeclarations":[{"name":"second","parametersJsonSchema":{ "type":"OBJECT", "title":"second" }}]}]}"#;
    let (request, losses) = oxa_gemini::decode_request_json(raw, &Default::default()).unwrap();
    assert!(losses.is_empty(), "{losses:?}");
    let tools = request.tools.as_ref().unwrap();
    let names: Vec<_> = tools.iter().map(|tool| tool.name.as_str()).collect();
    assert_eq!(names, ["first", "googleSearch", "second"], "{names:?}");
    assert_eq!(
        tools[0].input_schema_raw.as_deref(),
        Some(r#"{ "type":"OBJECT", "title":"first" }"#)
    );
    assert!(tools[1].input_schema_raw.is_none());
    assert_eq!(
        tools[2].input_schema_raw.as_deref(),
        Some(r#"{ "type":"OBJECT", "title":"second" }"#)
    );
}

#[test]
fn gemini_request_losses_use_fixed_details() {
    let request: oxa_ir::Request = oxa_ir::from_json(
        r#"{
            "specVersion":"0.3.0","model":"m",
            "system":[{"type":"text","text":"sys","native":[{"source":"anthropic","kind":"cache_control","value":"{\"type\":\"ephemeral\"}"}]}],
            "messages":[{"role":"user","content":[{"type":"compaction","content":null},{"type":"text","text":"hi"}]}],
            "compaction_items":[{"encrypted_content":"cipher","after_message":-1}]
        }"#,
    )
    .unwrap();
    let (_, losses) = oxa_gemini::encode_request(&request, &Config::default()).unwrap();
    fn detail<'a>(losses: &'a [oxa_ir::Loss], path: &str) -> &'a str {
        losses
            .iter()
            .find(|loss| loss.path == path)
            .unwrap_or_else(|| panic!("missing loss at {path}: {losses:?}"))
            .detail
            .as_str()
    }
    assert_eq!(
        detail(&losses, "system[0].native.cache_control"),
        "Gemini cache_control has no IR equivalent"
    );
    assert_eq!(
        detail(&losses, "messages[0].content[0]"),
        "Anthropic compaction block cannot be represented on the target face"
    );
    assert_eq!(
        detail(&losses, "compaction_items[0]"),
        oxa_ir::COMPACTION_ITEM_LOSS_DETAIL
    );
}

#[test]
fn positional_tool_changes_are_validated_and_compaction_uses_canonical_loss() {
    let base: oxa_ir::Request = serde_json::from_value(serde_json::json!({
        "model": "m",
        "messages": [
            {"role": "user", "content": [{"type": "text", "text": "a"}]},
            {"role": "user", "content": [{"type": "text", "text": "b"}]}
        ]
    }))
    .unwrap();
    let group = |index: usize, dual: bool| oxa_ir::ToolChangeGroup {
        message_index: index,
        content_index: -1,
        parts: vec![oxa_ir::ToolChangePart::Change {
            change: Box::new(oxa_ir::ToolChange {
                op: oxa_ir::ToolChangeOp::Add,
                tool: Some(
                    serde_json::from_value(
                        serde_json::json!({"name":"f","input_schema":{"type":"object"}}),
                    )
                    .unwrap(),
                ),
                reference: if dual {
                    Some(oxa_ir::ToolChangeRef {
                        ref_type: "tool_reference".into(),
                        name: "f".into(),
                        server_name: None,
                        extra: None,
                    })
                } else {
                    None
                },
                native: Vec::new(),
                extra: None,
                tool_extra: None,
                definition_extra: None,
            }),
        }],
        id: None,
        extra: None,
    };
    for req in [
        oxa_ir::Request {
            tool_change_groups: vec![group(99, false)],
            ..base.clone()
        },
        oxa_ir::Request {
            tool_change_groups: vec![group(1, true)],
            ..base.clone()
        },
    ] {
        assert!(oxa_gemini::encode_request(&req, &oxa_gemini::Config::default()).is_err());
        assert!(
            oxa_gemini::interactions::encode_request_json(&req, &oxa_gemini::Config::default())
                .is_err()
        );
    }

    let resp: oxa_ir::Response = serde_json::from_value(serde_json::json!({
        "id": "r",
        "model": "m",
        "content": [
            {"type": "compaction_item", "encrypted_content": "cipher"},
            {"type": "text", "text": "hi"}
        ],
        "stop_reason": "end_turn",
        "usage": {"input_tokens": 1, "output_tokens": 1}
    }))
    .unwrap();
    let (_, g_losses) = oxa_gemini::encode_response(&resp, &oxa_gemini::Config::default()).unwrap();
    assert_eq!(g_losses[0].detail, oxa_ir::COMPACTION_ITEM_LOSS_DETAIL);
    let (_, ix_losses) =
        oxa_gemini::interactions::encode_response_json(&resp, &oxa_gemini::Config::default())
            .unwrap();
    assert_eq!(ix_losses[0].detail, oxa_ir::COMPACTION_ITEM_LOSS_DETAIL);
}
