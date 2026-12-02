use oxa_ir::{
    Block, InputTokensDetails, LossReason, Message, OutputTokensDetails, Params, ReasoningEffort,
    Request as IrRequest, Response as IrResponse, Role, StopReason, Usage,
};
use oxa_responses::{
    Config, ContentValue, Input, InputItem, OutputItem, OutputPart, Request, Response, UsageWire,
    decode_request, decode_response, encode_request, encode_response,
};

#[test]
fn decodes_function_call_arguments_without_normalizing_their_json_text() {
    let wire = Request {
        model: "gpt-4o-mini".to_string(),
        input: Input::Items(vec![InputItem {
            kind: "function_call".to_string(),
            call_id: "call_1".to_string(),
            name: "weather".to_string(),
            arguments: "{\"temperature\":1e+01}".to_string(),
            ..InputItem::default()
        }]),
        ..Request::default()
    };

    let (request, losses) = decode_request(&wire, &Config::default()).expect("decode request");

    assert!(losses.is_empty());
    assert_eq!(
        request.messages,
        vec![Message {
            role: Role::Assistant,
            content: vec![Block::ToolUse {
                id: "call_1".to_string(),
                name: "weather".to_string(),
                input: "{\"temperature\":1e+01}".to_string(),
                native: Vec::new(),
                signature: None
            }],
        }]
    );
}

#[test]
fn encodes_tool_results_before_normal_user_content_and_reports_reordering() {
    let request = IrRequest {
        model: "gpt-4o-mini".to_string(),
        system: Vec::new(),
        messages: vec![Message {
            role: Role::User,
            content: vec![
                Block::Text {
                    logprobs: None,
                    text: "Use the tool result.".to_string(),
                    citations: None,
                    native: Vec::new(),
                    signature: None,
                },
                Block::ToolResult {
                    tool_use_id: "call_1".to_string(),
                    content: vec![Block::Text {
                        logprobs: None,
                        text: "Sunny".to_string(),
                        citations: None,
                        native: Vec::new(),
                        signature: None,
                    }],
                    is_error: None,
                    native: Vec::new(),
                },
            ],
        }],
        tools: None,
        tool_choice: None,
        params: Some(Params {
            temperature: None,
            top_p: None,
            max_tokens: None,
            stop_sequences: None,
            reasoning_effort: None,
            verbosity: None,
            response_format: None,
            logprobs: None,
            top_logprobs: None,
        }),
        metadata: None,
        native: Vec::new(),
        tool_change_groups: Vec::new(),
        compaction_items: Vec::new(),
    };

    let (wire, losses) = encode_request(&request, &Config::default()).expect("encode request");

    assert_eq!(
        wire.input,
        Input::Items(vec![
            InputItem {
                kind: "function_call_output".to_string(),
                call_id: "call_1".to_string(),
                output: Some(oxa_responses::OutputValue::Text("Sunny".to_string())),
                ..InputItem::default()
            },
            InputItem {
                role: "user".to_string(),
                content: Some(ContentValue::Text("Use the tool result.".to_string())),
                ..InputItem::default()
            },
        ])
    );
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].reason, LossReason::Degraded);
    assert_eq!(losses[0].path, "messages[0].content");
}

#[test]
fn text_format_rejects_non_boolean_strict() {
    let wire: Request = serde_json::from_value(serde_json::json!({
        "model": "gpt-4o",
        "input": "json",
        "text": {
            "format": {
                "type": "json_schema",
                "name": "result",
                "schema": { "type": "object" },
                "strict": "false"
            }
        }
    }))
    .expect("wire request deserializes");
    let err = decode_request(&wire, &Config::default()).expect_err("strict must be boolean");
    assert!(
        err.to_string().contains("strict must be a boolean"),
        "{err}"
    );
}

#[test]
fn text_format_rejects_non_string_description() {
    let wire: Request = serde_json::from_value(serde_json::json!({
        "model": "gpt-4o",
        "input": "json",
        "text": {
            "format": {
                "type": "json_schema",
                "name": "result",
                "description": 17,
                "schema": { "type": "object" }
            }
        }
    }))
    .expect("wire request deserializes");
    let err = decode_request(&wire, &Config::default()).expect_err("description must be string");
    assert!(
        err.to_string().contains("description must be a string"),
        "{err}"
    );
}

#[test]
fn decodes_request_reasoning_items_and_effort() {
    let wire = Request {
        model: "o3-mini".to_string(),
        input: Input::Items(vec![
            InputItem {
                kind: "message".to_string(),
                role: "user".to_string(),
                content: Some(ContentValue::Text("question".to_string())),
                ..InputItem::default()
            },
            InputItem {
                kind: "reasoning".to_string(),
                id: "rs_1".to_string(),
                summary: vec![OutputPart {
                    kind: "summary_text".to_string(),
                    text: "Think first.".to_string(),
                    ..OutputPart::default()
                }],
                ..InputItem::default()
            },
            InputItem {
                kind: "message".to_string(),
                role: "assistant".to_string(),
                content: Some(ContentValue::Text("answer".to_string())),
                ..InputItem::default()
            },
        ]),
        reasoning: Some(serde_json::json!({
            "effort": "high",
            "summary": "auto"
        })),
        ..Request::default()
    };
    let (request, losses) = decode_request(&wire, &Config::default()).expect("decode request");

    assert_eq!(
        request
            .params
            .as_ref()
            .and_then(|params| params.reasoning_effort),
        Some(ReasoningEffort::High)
    );
    assert!(matches!(
        request.messages[1].content.first(),
        Some(Block::Thinking { thinking, signature: None, .. }) if thinking == "Think first."
    ));
    assert!(
        matches!(request.messages[1].content.get(1), Some(Block::Text { text, .. }) if text == "answer")
    );
    assert!(losses.iter().any(|loss| {
        loss.path == "reasoning.summary"
            && loss.field == "summary"
            && loss.reason == LossReason::UnmappedField
    }));
}

#[test]
fn drops_unknown_responses_reasoning_effort() {
    let wire = Request {
        model: "o3-mini".to_string(),
        input: Input::Text("question".to_string()),
        reasoning: Some(serde_json::json!({ "effort": "ultra" })),
        ..Request::default()
    };
    let (request, losses) = decode_request(&wire, &Config::default()).expect("decode request");
    assert_eq!(
        request
            .params
            .as_ref()
            .and_then(|params| params.reasoning_effort),
        None
    );
    assert!(losses.iter().any(|loss| {
        loss.path == "reasoning.effort"
            && loss.field == "effort"
            && loss.reason == LossReason::UnmappedValue
    }));
}

#[test]
fn decodes_reasoning_output_encrypted_content_and_usage_details() {
    let wire = Response {
        id: "resp_reasoning".to_string(),
        object: "response".to_string(),
        status: "completed".to_string(),
        model: "o3-mini".to_string(),
        output: vec![
            OutputItem {
                kind: "reasoning".to_string(),
                id: "rs_1".to_string(),
                summary: vec![OutputPart {
                    kind: "output_text".to_string(),
                    text: "Analyze.".to_string(),
                    ..OutputPart::default()
                }],
                encrypted_content: "opaque".to_string(),
                ..OutputItem::default()
            },
            OutputItem {
                kind: "message".to_string(),
                id: "msg_1".to_string(),
                role: "assistant".to_string(),
                content: vec![OutputPart {
                    kind: "output_text".to_string(),
                    text: "Answer.".to_string(),
                    ..OutputPart::default()
                }],
                ..OutputItem::default()
            },
        ],
        usage: Some(UsageWire {
            input_tokens: 10,
            output_tokens: 15,
            total_tokens: 25,
            input_token_details: Some(oxa_responses::InputTokenDetailsWire { cached_tokens: 4 }),
            output_token_details: Some(oxa_responses::OutputTokenDetailsWire {
                reasoning_tokens: 8,
            }),
        }),
        ..Response::default()
    };
    let (decoded, losses) = decode_response(&wire, &Config::default()).expect("decode response");

    assert!(matches!(
        decoded.content.first(),
        Some(Block::Thinking { thinking, .. }) if thinking == "Analyze."
    ));
    assert!(matches!(
        decoded.content.get(1),
        Some(Block::EncryptedContent { data, .. }) if data == "opaque"
    ));
    assert!(matches!(decoded.content.get(2), Some(Block::Text { text, .. }) if text == "Answer."));
    assert_eq!(
        decoded.usage.input_tokens_details,
        Some(InputTokensDetails { cached_tokens: 4 })
    );
    assert_eq!(
        decoded.usage.output_tokens_details,
        Some(OutputTokensDetails {
            reasoning_tokens: 8
        })
    );
    assert!(
        !losses
            .iter()
            .any(|loss| loss.path == "output[0].encrypted_content")
    );
}

#[test]
fn encodes_reasoning_summary_and_usage_details() {
    let response = IrResponse {
        id: "resp_reasoning".to_string(),
        model: "o3-mini".to_string(),
        content: vec![
            Block::Thinking {
                thinking: "Analyze.".to_string(),
                signature: Some("opaque".to_string()),
                native: Vec::new(),
            },
            Block::Text {
                logprobs: None,
                text: "Answer.".to_string(),
                citations: None,
                native: Vec::new(),
                signature: None,
            },
        ],
        stop_reason: StopReason::EndTurn,
        stop_sequence: None,
        usage: Usage {
            input_tokens: 10,
            output_tokens: 15,
            input_tokens_details: Some(InputTokensDetails { cached_tokens: 4 }),
            output_tokens_details: Some(OutputTokensDetails {
                reasoning_tokens: 8,
            }),
            ..Usage::default()
        },
    };
    let (wire, losses) = encode_response(&response, &Config::default()).expect("encode response");

    assert_eq!(wire.output[0].kind, "reasoning");
    assert_eq!(wire.output[0].summary[0].text, "Analyze.");
    assert_eq!(wire.output[1].kind, "message");
    assert_eq!(
        wire.usage
            .as_ref()
            .unwrap()
            .input_token_details
            .as_ref()
            .unwrap()
            .cached_tokens,
        4
    );
    assert_eq!(
        wire.usage
            .as_ref()
            .unwrap()
            .output_token_details
            .as_ref()
            .unwrap()
            .reasoning_tokens,
        8
    );
    assert!(
        losses
            .iter()
            .any(|loss| loss.field == "signature" && loss.reason == LossReason::UnmappedField)
    );
}

#[test]
fn empty_signature_records_no_signature_loss() {
    let response = IrResponse {
        id: "resp_empty_sig".to_string(),
        model: "o3-mini".to_string(),
        content: vec![Block::Thinking {
            thinking: "Analyze.".to_string(),
            signature: Some(String::new()),
            native: Vec::new(),
        }],
        stop_reason: StopReason::EndTurn,
        stop_sequence: None,
        usage: Usage::default(),
    };
    let (wire, losses) = encode_response(&response, &Config::default()).expect("encode response");
    assert!(
        !losses.iter().any(|loss| loss.field == "signature"),
        "an empty signature is absent, not a loss: {losses:?}"
    );
    assert_eq!(wire.output[0].summary[0].text, "Analyze.");
}

#[test]
fn encodes_refusal_with_the_required_empty_error_message() {
    let response = IrResponse {
        id: "resp_1".to_string(),
        model: "gpt-4o-mini".to_string(),
        content: vec![Block::Text {
            logprobs: None,
            text: "I cannot help with that.".to_string(),
            citations: None,
            native: Vec::new(),
            signature: None,
        }],
        stop_reason: StopReason::Refusal,
        stop_sequence: None,
        usage: Usage {
            input_tokens: 5,
            output_tokens: 6,
            ..Usage::default()
        },
    };

    let (wire, losses) = encode_response(&response, &Config::default()).expect("encode response");
    let rendered = serde_json::to_value(wire).expect("serialize response");

    assert!(losses.is_empty());
    assert_eq!(rendered["error"]["code"], "refusal");
    assert_eq!(rendered["error"]["message"], "");
}

#[test]
fn prompt_cache_key_rejects_null_and_non_string() {
    let wire: Request = serde_json::from_value(serde_json::json!({
        "model": "gpt-4o",
        "input": "hi",
        "prompt_cache_key": null
    }))
    .expect("wire");
    assert!(decode_request(&wire, &Config::default()).is_err());

    let raw = r#"{"model":"gpt-4o","input":"hi","prompt_cache_key":null}"#;
    assert!(oxa_responses::decode_request_json(raw, &Config::default()).is_err());

    let wire_non_str: Request = serde_json::from_value(serde_json::json!({
        "model": "gpt-4o",
        "input": "hi",
        "prompt_cache_key": 123
    }))
    .expect("wire");
    assert!(decode_request(&wire_non_str, &Config::default()).is_err());
}

#[test]
fn parallel_tool_calls_rejects_null() {
    let wire: Request = serde_json::from_value(serde_json::json!({
        "model": "gpt-4o",
        "input": "hi",
        "parallel_tool_calls": null
    }))
    .expect("wire");
    assert!(decode_request(&wire, &Config::default()).is_err());

    let raw = r#"{"model":"gpt-4o","input":"hi","parallel_tool_calls":null}"#;
    assert!(oxa_responses::decode_request_json(raw, &Config::default()).is_err());
}

#[test]
fn prompt_cache_breakpoint_mode_is_optional_and_values_validated() {
    for value in ["{}", r#"{"ttl":"30m"}"#] {
        let raw = format!(
            r#"{{"model":"gpt-4o","input":[{{"role":"user","content":[{{"type":"input_text","text":"hi","prompt_cache_breakpoint":{value}}}]}}]}}"#
        );
        let (req, losses) = oxa_responses::decode_request_json(&raw, &Config::default())
            .expect("breakpoint without mode is valid");
        assert!(losses.is_empty());
        let Block::Text { native, .. } = &req.messages[0].content[0] else {
            panic!("expected text block");
        };
        assert_eq!(native.len(), 1);
    }

    for value in [r#"{"mode":"bad"}"#, r#"{"ttl":"wrong"}"#, r#"{"mode":1}"#] {
        let raw = format!(
            r#"{{"model":"gpt-4o","input":[{{"role":"user","content":[{{"type":"input_text","text":"hi","prompt_cache_breakpoint":{value}}}]}}]}}"#
        );
        assert!(
            oxa_responses::decode_request_json(&raw, &Config::default()).is_err(),
            "expected rejection for {value}"
        );
    }
}

#[test]
fn prompt_cache_options_rejects_invalid_values() {
    for value in [
        r#"{"mode":"bad"}"#,
        r#"{"ttl":"1h"}"#,
        r#"{"mode":123}"#,
        r#"{"ttl":30}"#,
    ] {
        let raw = format!(r#"{{"model":"gpt-4o","input":"hi","prompt_cache_options":{value}}}"#);
        assert!(
            oxa_responses::decode_request_json(&raw, &Config::default()).is_err(),
            "expected rejection for {value}"
        );
    }
}

#[test]
fn content_part_with_file_id_round_trips_equal() {
    let part = oxa_responses::ContentPart {
        kind: "input_file".into(),
        file_id: Some("fixture".into()),
        ..Default::default()
    };
    let encoded = serde_json::to_string(&part).unwrap();
    let decoded: oxa_responses::ContentPart = serde_json::from_str(&encoded).unwrap();
    assert_eq!(part, decoded);
}

#[test]
fn input_file_with_null_id_round_trips_equal() {
    let raw = r#"{"type":"input_file","file_id":null,"file_url":"https://example.test/a.pdf"}"#;
    let part: oxa_responses::ContentPart = serde_json::from_str(raw).unwrap();
    let decoded: oxa_responses::ContentPart =
        serde_json::from_str(&serde_json::to_string(&part).unwrap()).unwrap();
    assert_eq!(part, decoded);
}

#[test]
fn explicit_null_audio_sources_are_rejected_with_path_context() {
    for source in [r#""audio_url":null"#, r#""file_id":null"#] {
        let raw = format!(
            r#"{{"model":"gpt-4o","input":[{{"role":"user","content":[{{"type":"input_audio",{source}}}]}}]}}"#
        );
        let error = oxa_responses::decode_request_json(&raw, &Config::default())
            .expect_err("accepted a null audio source")
            .to_string();
        assert!(
            error.contains("input[0].content[0]"),
            "error lacks path: {error}"
        );
        assert!(
            error.contains("must be a string"),
            "error lacks cause: {error}"
        );
    }
}

#[test]
fn explicit_null_file_id_stays_absent_for_input_file() {
    let raw = r#"{"model":"gpt-4o","input":[{"role":"user","content":[{"type":"input_file","file_id":null,"file_url":"https://example.test/a.pdf"}]}]}"#;
    let (request, losses) = oxa_responses::decode_request_json(raw, &Config::default())
        .expect("null file_id must be treated as absent for input_file");
    assert!(losses.is_empty());
    assert_eq!(request.messages[0].content.len(), 1);
}

#[test]
fn null_audio_in_assistant_history_is_a_loss_not_an_error() {
    let raw = r#"{"model":"gpt-4o","input":[{"role":"user","content":"go"},{"role":"assistant","content":[{"type":"output_text","text":"keep"},{"type":"input_audio","audio_url":null}]}]}"#;
    let (request, losses) = oxa_responses::decode_request_json(raw, &Config::default())
        .expect("assistant history audio is a loss, not a structural error");
    assert_eq!(request.messages[1].content.len(), 1);
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "input[1].content[1]");
}

#[test]
fn system_breakpoint_emits_items_not_instructions() {
    let req: IrRequest = oxa_ir::from_json(
        r#"{"specVersion":"0.2.0","model":"gpt-4o","system":[{"type":"text","text":"policy","native":[{"source":"openai","kind":"prompt_cache_breakpoint","value":"{\"mode\":\"explicit\"}"}]}],"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}"#,
    )
    .expect("ir");
    let (wire, losses) = encode_request(&req, &Config::default()).expect("encode");
    assert!(losses.is_empty());
    assert!(wire.instructions.is_none());
    let Input::Items(items) = &wire.input else {
        panic!("expected input items");
    };
    let system_item = &items[0];
    assert_eq!(system_item.role, "system");
    let Some(ContentValue::Parts(parts)) = &system_item.content else {
        panic!(
            "expected system content parts, got {:?}",
            system_item.content
        );
    };
    assert!(parts[0].prompt_cache_breakpoint.is_some());
}
