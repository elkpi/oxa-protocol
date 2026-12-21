use oxa_ir::{
    Block, LossReason, NativeAnnotation, NativeOmission, Params, ReasoningEffort, Request,
    SystemBlock, Tool, ToolChange, ToolChangeGroup, ToolChangeOp, ToolChangePart, from_json,
    to_json, validate_native_request,
};

#[test]
fn test_native_portable_round_trip() {
    let req = Request {
        model: "test-model".into(),
        system: vec![SystemBlock::Text {
            text: "System prompt".into(),
            role: String::new(),
            native: vec![NativeAnnotation {
                source: "anthropic".into(),
                kind: "cache_control".into(),
                value: r#"{"type":"ephemeral"}"#.into(),
                omission: Some(NativeOmission {
                    field: "cache_control".into(),
                    reason: LossReason::UnmappedField,
                    detail: None,
                }),
                projection: None,
            }],
        }],
        messages: vec![oxa_ir::Message {
            role: oxa_ir::Role::User,
            content: vec![Block::Text {
                logprobs: None,
                text: "Hello".into(),
                citations: None,
                native: vec![NativeAnnotation {
                    source: "anthropic".into(),
                    kind: "cache_control".into(),
                    value: r#"{"ttl":"1h","type":"ephemeral"}"#.into(),
                    omission: Some(NativeOmission {
                        field: "cache_control".into(),
                        reason: LossReason::UnmappedField,
                        detail: None,
                    }),
                    projection: None,
                }],
                signature: None,
                phase: None,
            }],
        }],
        tools: None,
        tool_choice: None,
        params: Some(Params {
            reasoning_effort: Some(ReasoningEffort::XHigh),
            ..Default::default()
        }),
        metadata: None,
        native: vec![
            NativeAnnotation {
                source: "anthropic".into(),
                kind: "thinking_mode".into(),
                value: r#""adaptive""#.into(),
                omission: Some(NativeOmission {
                    field: "type".into(),
                    reason: LossReason::UnmappedField,
                    detail: None,
                }),
                projection: None,
            },
            NativeAnnotation {
                source: "anthropic".into(),
                kind: "context_management".into(),
                value: r#"{"edits":[{"keep":"all","type":"clear_thinking_20251015"}]}"#.into(),
                omission: Some(NativeOmission {
                    field: "context_management".into(),
                    reason: LossReason::UnsupportedSemantic,
                    detail: None,
                }),
                projection: None,
            },
        ],
        tool_change_groups: Vec::new(),
        compaction_items: Vec::new(),
    };

    let json_str = to_json(&req).expect("to_json");
    let decoded: Request = from_json(&json_str).expect("from_json");

    assert_eq!(decoded.native.len(), 2);
    assert_eq!(decoded.native[0].value, r#""adaptive""#);
    assert_eq!(decoded.system.len(), 1);
    assert_eq!(
        decoded.params.as_ref().unwrap().reasoning_effort,
        Some(ReasoningEffort::XHigh)
    );
}

#[test]
fn test_validate_native_request() {
    let duplicate = Request {
        model: "m".into(),
        system: vec![],
        messages: vec![oxa_ir::Message {
            role: oxa_ir::Role::User,
            content: vec![Block::Text {
                logprobs: None,
                text: "hi".into(),
                citations: None,
                native: vec![],
                signature: None,
                phase: None,
            }],
        }],
        tools: None,
        tool_choice: None,
        params: None,
        metadata: None,
        native: vec![
            NativeAnnotation {
                source: "anthropic".into(),
                kind: "thinking_mode".into(),
                value: r#""adaptive""#.into(),
                omission: None,
                projection: None,
            },
            NativeAnnotation {
                source: "anthropic".into(),
                kind: "thinking_mode".into(),
                value: r#""enabled""#.into(),
                omission: None,
                projection: None,
            },
        ],
        tool_change_groups: Vec::new(),
        compaction_items: Vec::new(),
    };

    assert!(validate_native_request(&duplicate).is_err());
}

#[test]
fn test_cache_control_omission_loss_detail() {
    use oxa_ir::{CACHE_CONTROL_LOSS_DETAIL, omitted_native_request_losses};

    let req = Request {
        model: "m".into(),
        system: vec![],
        messages: vec![oxa_ir::Message {
            role: oxa_ir::Role::User,
            content: vec![Block::Text {
                logprobs: None,
                text: "hi".into(),
                citations: None,
                native: vec![NativeAnnotation {
                    source: "anthropic".into(),
                    kind: "cache_control".into(),
                    value: r#"{"type":"ephemeral"}"#.into(),
                    omission: Some(NativeOmission {
                        field: "cache_control".into(),
                        reason: LossReason::UnmappedField,
                        detail: Some(CACHE_CONTROL_LOSS_DETAIL.into()),
                    }),
                    projection: None,
                }],
                signature: None,
                phase: None,
            }],
        }],
        tools: None,
        tool_choice: None,
        params: None,
        metadata: None,
        native: vec![],
        tool_change_groups: Vec::new(),
        compaction_items: Vec::new(),
    };

    let losses = omitted_native_request_losses(&req, "chatcompletions").expect("losses");
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].field, "type");
    assert_eq!(losses[0].reason, LossReason::UnmappedField);
    assert_eq!(
        losses[0].detail,
        "cache_control.type is not represented by prompt_cache_breakpoint"
    );

    let req_no_om = Request {
        model: "m".into(),
        system: vec![],
        messages: vec![oxa_ir::Message {
            role: oxa_ir::Role::User,
            content: vec![Block::Text {
                logprobs: None,
                text: "hi".into(),
                citations: None,
                native: vec![NativeAnnotation {
                    source: "anthropic".into(),
                    kind: "cache_control".into(),
                    value: r#"{"type":"ephemeral"}"#.into(),
                    omission: None,
                    projection: None,
                }],
                signature: None,
                phase: None,
            }],
        }],
        tools: None,
        tool_choice: None,
        params: None,
        metadata: None,
        native: vec![],
        tool_change_groups: Vec::new(),
        compaction_items: Vec::new(),
    };
    let losses_no_om =
        omitted_native_request_losses(&req_no_om, "chatcompletions").expect("losses");
    assert_eq!(losses_no_om.len(), 1);
    assert_eq!(losses_no_om[0].field, "type");
    assert_eq!(losses_no_om[0].reason, LossReason::UnmappedField);
    assert_eq!(
        losses_no_om[0].detail,
        "cache_control.type is not represented by prompt_cache_breakpoint"
    );

    let req_empty_detail = Request {
        model: "m".into(),
        system: vec![],
        messages: vec![oxa_ir::Message {
            role: oxa_ir::Role::User,
            content: vec![Block::Text {
                logprobs: None,
                text: "hi".into(),
                citations: None,
                native: vec![NativeAnnotation {
                    source: "anthropic".into(),
                    kind: "cache_control".into(),
                    value: r#"{"type":"ephemeral"}"#.into(),
                    omission: Some(NativeOmission {
                        field: "cache_control".into(),
                        reason: LossReason::UnmappedField,
                        detail: None,
                    }),
                    projection: None,
                }],
                signature: None,
                phase: None,
            }],
        }],
        tools: None,
        tool_choice: None,
        params: None,
        metadata: None,
        native: vec![],
        tool_change_groups: Vec::new(),
        compaction_items: Vec::new(),
    };
    let losses_empty =
        omitted_native_request_losses(&req_empty_detail, "chatcompletions").expect("losses");
    assert_eq!(losses_empty.len(), 1);
    assert_eq!(losses_empty[0].field, "type");
    assert_eq!(
        losses_empty[0].detail,
        "cache_control.type is not represented by prompt_cache_breakpoint"
    );
}

#[test]
fn test_fingerprint_losses() {
    use oxa_ir::{Loss, LossReason, fingerprint_losses};

    let losses = vec![
        Loss {
            path: "tools[0]".into(),
            field: "eager_input_streaming".into(),
            reason: LossReason::Degraded,
            detail: "sensitive detail 1".into(),
        },
        Loss {
            path: "native[1]".into(),
            field: "store".into(),
            reason: LossReason::UnsupportedSemantic,
            detail: "sensitive detail 2".into(),
        },
        Loss {
            path: "stream_options".into(),
            field: "extra".into(),
            reason: LossReason::UnmappedField,
            detail: "sensitive detail 3".into(),
        },
    ];

    let all = fingerprint_losses(&losses, 0);
    assert_eq!(all.len(), 3);
    assert_eq!(all[0].path, "tools[0]");
    assert_eq!(all[0].field, "eager_input_streaming");
    assert_eq!(all[0].reason, LossReason::Degraded);

    let truncated = fingerprint_losses(&losses, 2);
    assert_eq!(truncated.len(), 2);
    assert_eq!(truncated[1].field, "store");
}

#[test]
fn test_validate_native_request_new_kinds() {
    use oxa_ir::{
        NATIVE_KIND_EAGER_INPUT_STREAMING, NATIVE_KIND_MAX_COMPLETION_TOKENS, NATIVE_KIND_STORE,
        NATIVE_KIND_STREAM, NATIVE_KIND_STREAM_OPTIONS, NATIVE_SOURCE_ANTHROPIC,
        NATIVE_SOURCE_OPENAI, Tool, validate_native_request,
    };

    let req = Request {
        model: "m".into(),
        system: vec![],
        messages: vec![oxa_ir::Message {
            role: oxa_ir::Role::User,
            content: vec![Block::Text {
                logprobs: None,
                text: "hi".into(),
                citations: None,
                native: vec![],
                signature: None,
                phase: None,
            }],
        }],
        tools: Some(vec![Tool {
            input_schema_raw: None,
            name: "t1".into(),
            description: None,
            input_schema: Some(serde_json::json!({"type": "object"})),
            strict: None,
            tool_type: None,
            format: None,
            source: None,
            definition: None,
            native: vec![NativeAnnotation {
                source: NATIVE_SOURCE_ANTHROPIC.into(),
                kind: NATIVE_KIND_EAGER_INPUT_STREAMING.into(),
                value: "true".into(),
                omission: None,
                projection: None,
            }],
        }]),
        tool_choice: None,
        params: None,
        metadata: None,
        native: vec![
            NativeAnnotation {
                source: NATIVE_SOURCE_OPENAI.into(),
                kind: NATIVE_KIND_MAX_COMPLETION_TOKENS.into(),
                value: "true".into(),
                omission: None,
                projection: None,
            },
            NativeAnnotation {
                source: NATIVE_SOURCE_OPENAI.into(),
                kind: NATIVE_KIND_STORE.into(),
                value: "false".into(),
                omission: None,
                projection: None,
            },
            NativeAnnotation {
                source: NATIVE_SOURCE_OPENAI.into(),
                kind: NATIVE_KIND_STREAM.into(),
                value: "true".into(),
                omission: None,
                projection: None,
            },
            NativeAnnotation {
                source: NATIVE_SOURCE_OPENAI.into(),
                kind: NATIVE_KIND_STREAM_OPTIONS.into(),
                value: r#"{"include_usage":true}"#.into(),
                omission: None,
                projection: None,
            },
        ],
        tool_change_groups: Vec::new(),
        compaction_items: Vec::new(),
    };
    assert!(validate_native_request(&req).is_ok());

    let mut invalid = req.clone();
    invalid.tools.as_mut().unwrap()[0].native[0].value = r#""not_bool""#.into();
    assert!(validate_native_request(&invalid).is_err());

    let mut invalid_null = req.clone();
    invalid_null.tools.as_mut().unwrap()[0].native[0].value = "null".into();
    assert!(validate_native_request(&invalid_null).is_err());

    let mut invalid_so = req.clone();
    invalid_so.native[3].value = r#"{"include_usage":"yes"}"#.into();
    assert!(validate_native_request(&invalid_so).is_err());
}

#[test]
fn test_prompt_cache_breakpoint_host_and_null_value() {
    use oxa_ir::{NATIVE_KIND_PROMPT_CACHE_BREAKPOINT, NATIVE_SOURCE_OPENAI};

    fn breakpoint_req(block: Block) -> Request {
        Request {
            model: "m".into(),
            system: vec![],
            messages: vec![oxa_ir::Message {
                role: oxa_ir::Role::User,
                content: vec![block],
            }],
            tools: None,
            tool_choice: None,
            params: None,
            metadata: None,
            native: vec![],
            tool_change_groups: Vec::new(),
            compaction_items: Vec::new(),
        }
    }

    fn breakpoint_ann(value: &str) -> NativeAnnotation {
        NativeAnnotation {
            source: NATIVE_SOURCE_OPENAI.into(),
            kind: NATIVE_KIND_PROMPT_CACHE_BREAKPOINT.into(),
            value: value.into(),
            omission: None,
            projection: None,
        }
    }

    // Null values are rejected (a JSON null is not an object).
    let null_req = breakpoint_req(Block::Text {
        logprobs: None,
        text: "hi".into(),
        citations: None,
        native: vec![breakpoint_ann("null")],
        signature: None,
        phase: None,
    });
    assert!(validate_native_request(&null_req).is_err());

    // Breakpoints are not allowed on thinking blocks (spec/15 §6).
    let thinking_req = breakpoint_req(Block::Thinking {
        thinking: "hmm".into(),
        signature: None,
        native: vec![breakpoint_ann(r#"{"mode":"explicit"}"#)],
        kind: None,
    });
    assert!(validate_native_request(&thinking_req).is_err());
}

#[test]
fn test_validate_native_request_positional_and_compaction() {
    fn bad_tool() -> Tool {
        Tool {
            input_schema_raw: None,
            tool_type: None,
            name: "read".into(),
            description: None,
            input_schema: Some(serde_json::json!({"type": "object"})),
            strict: None,
            format: None,
            native: vec![NativeAnnotation {
                source: "anthropic".into(),
                kind: "cache_control".into(),
                value: r#"{"type":"bad"}"#.into(),
                omission: None,
                projection: None,
            }],
            source: None,
            definition: None,
        }
    }

    fn base() -> Request {
        Request {
            model: "m".into(),
            system: vec![],
            messages: vec![oxa_ir::Message {
                role: oxa_ir::Role::User,
                content: vec![Block::Text {
                    logprobs: None,
                    text: "go".into(),
                    citations: None,
                    native: vec![],
                    signature: None,
                    phase: None,
                }],
            }],
            tools: None,
            tool_choice: None,
            params: None,
            metadata: None,
            native: vec![],
            tool_change_groups: Vec::new(),
            compaction_items: Vec::new(),
        }
    }

    // 1. Invalid cache_control on change.tool
    let mut req = base();
    req.tool_change_groups = vec![ToolChangeGroup {
        message_index: 1,
        content_index: -1,
        id: None,
        parts: vec![ToolChangePart::Change {
            change: Box::new(ToolChange {
                op: ToolChangeOp::Add,
                tool: Some(bad_tool()),
                reference: None,
                native: vec![],
                extra: None,
                tool_extra: None,
                definition_extra: None,
            }),
        }],
        extra: None,
    }];
    let error = validate_native_request(&req).unwrap_err().to_string();
    assert!(
        error.contains("tool_change_groups[0].parts[0].change.tool.native"),
        "{error}"
    );
    assert!(!error.contains("bad"), "{error}");

    // 2. defer_loading + cache_control mutual exclusion on positional tool
    let mut req = base();
    let mut excl = bad_tool();
    excl.native[0].value = r#"{"type":"ephemeral"}"#.into();
    excl.native.push(NativeAnnotation {
        source: "anthropic".into(),
        kind: "defer_loading".into(),
        value: "true".into(),
        omission: None,
        projection: None,
    });
    req.tool_change_groups = vec![ToolChangeGroup {
        message_index: 1,
        content_index: -1,
        id: None,
        parts: vec![ToolChangePart::Change {
            change: Box::new(ToolChange {
                op: ToolChangeOp::Add,
                tool: Some(excl),
                reference: None,
                native: vec![],
                extra: None,
                tool_extra: None,
                definition_extra: None,
            }),
        }],
        extra: None,
    }];
    assert!(validate_native_request(&req).is_err());

    // 3. Text part native with invalid JSON value
    let mut req = base();
    req.tool_change_groups = vec![ToolChangeGroup {
        message_index: 1,
        content_index: -1,
        id: None,
        parts: vec![ToolChangePart::Text {
            text: "note".into(),
            native: vec![NativeAnnotation {
                source: "anthropic".into(),
                kind: "cache_control".into(),
                value: "{bad".into(),
                omission: None,
                projection: None,
            }],
        }],
        extra: None,
    }];
    assert!(validate_native_request(&req).is_err());

    // 4. Compaction tool_changes with invalid annotation
    let mut req = base();
    req.messages[0].content = vec![Block::Compaction {
        content: None,
        encrypted_content: None,
        signature: None,
        tool_changes: Some(vec![ToolChange {
            op: ToolChangeOp::Add,
            tool: Some(bad_tool()),
            reference: None,
            native: vec![],
            extra: None,
            tool_extra: None,
            definition_extra: None,
        }]),
        native: vec![],
        extra: Default::default(),
    }];
    assert!(validate_native_request(&req).is_err());

    // 5. Valid positional native (valid cache_control + unknown source) passes
    let mut req = base();
    req.tool_change_groups = vec![ToolChangeGroup {
        message_index: 1,
        content_index: -1,
        id: None,
        parts: vec![ToolChangePart::Change {
            change: Box::new(ToolChange {
                op: ToolChangeOp::Add,
                tool: Some(Tool {
                    input_schema_raw: None,
                    tool_type: None,
                    name: "read".into(),
                    description: None,
                    input_schema: Some(serde_json::json!({"type": "object"})),
                    strict: None,
                    format: None,
                    native: vec![
                        NativeAnnotation {
                            source: "anthropic".into(),
                            kind: "cache_control".into(),
                            value: r#"{"type":"ephemeral"}"#.into(),
                            omission: None,
                            projection: None,
                        },
                        NativeAnnotation {
                            source: "future_provider".into(),
                            kind: "future_kind".into(),
                            value: "{}".into(),
                            omission: None,
                            projection: None,
                        },
                    ],
                    source: None,
                    definition: None,
                }),
                reference: None,
                native: vec![],
                extra: None,
                tool_extra: None,
                definition_extra: None,
            }),
        }],
        extra: None,
    }];
    validate_native_request(&req).expect("valid positional native should pass");
}

#[test]
fn audio_native_omission_follows_target_support() {
    use oxa_ir::omitted_native_request_losses;

    let request = |source: &str| -> Request {
        from_json(&format!(
            r#"{{"specVersion":"0.3.0","model":"m","messages":[{{"role":"user","content":[{{"type":"audio","source":{source},"native":[{{"source":"future_provider","kind":"marker","value":"true"}}]}}]}}]}}"#
        ))
        .expect("ir")
    };
    let inline = r#"{"type":"inline","media_type":"audio/wav","data":"QQ=="}"#;
    let ogg = r#"{"type":"inline","media_type":"audio/ogg","data":"QQ=="}"#;
    let google = r#"{"type":"reference","provider":"google","reference_type":"file_uri","value":"fixture","media_type":"audio/wav"}"#;
    let openai =
        r#"{"type":"reference","provider":"openai","reference_type":"file_id","value":"file_1"}"#;
    let cases = [
        ("responses", inline, 1),
        ("responses", google, 0),
        ("responses", openai, 1),
        ("chatcompletions", inline, 1),
        ("chatcompletions", ogg, 0),
        ("chatcompletions", openai, 0),
        ("gemini", inline, 1),
        ("gemini", google, 1),
        ("interactions", inline, 1),
        ("interactions", openai, 0),
        ("anthropic", inline, 0),
    ];
    for (target, source, want) in cases {
        let losses = omitted_native_request_losses(&request(source), target).expect("losses");
        assert_eq!(losses.len(), want, "{target}: {losses:?}");
        if want == 1 {
            assert_eq!(losses[0].path, "messages[0].content[0].native[0]");
            assert_eq!(losses[0].field, "source");
        }
    }
}

#[test]
fn audio_block_rejects_prompt_cache_breakpoint() {
    let request: Request = from_json(
        r#"{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"audio","source":{"type":"inline","media_type":"audio/wav","data":"QQ=="},"native":[{"source":"openai","kind":"prompt_cache_breakpoint","value":"{}"}]}]}]}"#,
    )
    .expect("ir");
    assert!(validate_native_request(&request).is_err());
}
