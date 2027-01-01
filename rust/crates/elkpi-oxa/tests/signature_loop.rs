//! The shared P1b fixtures (spec/01 §3.10): `request-cases.json` drives the
//! checked request entries per face, and `gemini-chat-tool-loop.json` drives
//! the public stream and next-request APIs end to end.

use std::path::{Path, PathBuf};

use oxa_chatcompletions::{
    Config as ChatConfig, StreamDecoder as ChatDecoder, StreamEncoder as ChatEncoder,
};
use oxa_gemini::Config as GeminiConfig;
use oxa_ir::{
    Block, Delta, Event, Loss, SignatureBinding, SignatureOptions, SignatureOrigin, Usage,
    request_from_json,
};

fn repo_root() -> PathBuf {
    oxa_vectest::find_repo_root(Path::new(env!("CARGO_MANIFEST_DIR"))).expect("repo root")
}

fn fixture_text(name: &str) -> String {
    let path = repo_root()
        .join("testdata")
        .join("signature-origin")
        .join(name);
    std::fs::read_to_string(path).expect("fixture")
}

fn fixture(name: &str) -> serde_json::Value {
    serde_json::from_str(&fixture_text(name)).expect("fixture json")
}

fn vector_document(face: &str, name: &str) -> serde_json::Value {
    let path = repo_root()
        .join("vectors")
        .join(face)
        .join("nonstream")
        .join(format!("{name}.json"));
    serde_json::from_str(&std::fs::read_to_string(path).expect("vector")).expect("vector json")
}

fn json_wire(raw: String) -> serde_json::Value {
    serde_json::from_str(&raw).expect("wire json")
}

#[test]
fn request_cases_drive_the_checked_entries_in_order() {
    let cases = fixture("request-cases.json");
    let cases = cases.as_object().expect("request-cases object");
    assert_eq!(cases.len(), 6);

    for (name, case) in cases {
        let face = name.split('.').next().expect("face prefix");
        let short = name.split('.').skip(2).collect::<Vec<_>>().join(".");
        let vector = vector_document(face, &short);
        let tags = vector["tags"].as_array().expect("tags");
        assert!(
            tags.iter()
                .any(|tag| tag.as_str() == Some("signature-origin")),
            "{name} carries the signature-origin tag"
        );
        let request = request_from_json(&serde_json::to_string(&vector["input"]).expect("raw"))
            .expect("IR request");
        // vectors/README.md: a null origin means explicitly empty bindings.
        let options = match case["origin"].as_str() {
            Some(token) => SignatureOptions {
                bindings: None,
                expected_origin: Some(
                    SignatureOrigin::parse(token)
                        .unwrap_or_else(|| panic!("{name}: unknown origin {token}")),
                ),
            },
            None => SignatureOptions {
                bindings: Some(Vec::new()),
                expected_origin: None,
            },
        };
        match face {
            "gemini" => {
                let (wire, losses) = oxa_gemini::encode_request_json_with_signatures(
                    &request,
                    &options,
                    &GeminiConfig::default(),
                )
                .expect("checked encode");
                compare_case(name, case, json_wire(wire), losses);
            }
            "chatcompletions" => {
                assert!(
                    tags.iter()
                        .any(|tag| tag.as_str() == Some("gemini-compat-encode")),
                    "chat case requires the compat tag"
                );
                let config = ChatConfig::default().with_gemini_compat_output();
                let (wire, losses) = oxa_chatcompletions::encode_request_with_signatures(
                    &request, &options, &config,
                )
                .expect("checked encode");
                compare_case(
                    name,
                    case,
                    serde_json::to_value(&wire).expect("render"),
                    losses,
                );
            }
            "anthropic" => {
                let (wire, losses) = oxa_anthropic::encode_request_json_with_signatures(
                    &request,
                    &options,
                    &oxa_anthropic::Config::default(),
                )
                .expect("checked encode");
                compare_case(name, case, json_wire(wire), losses);
            }
            "interactions" => {
                let (raw, losses) = oxa_gemini::interactions::encode_request_json_with_signatures(
                    &request,
                    &options,
                    &GeminiConfig::default(),
                )
                .expect("checked encode");
                compare_case(name, case, json_wire(raw), losses);
            }
            other => panic!("unexpected face {other}"),
        }
    }
}

fn compare_case(name: &str, case: &serde_json::Value, value: serde_json::Value, losses: Vec<Loss>) {
    let expected = &case["expected_output"];
    assert_eq!(
        &value, expected,
        "{name}: checked output diverged from the fixture"
    );
    let expected_losses = case["expected_losses"].as_array().expect("losses");
    let actual: Vec<serde_json::Value> = losses
        .iter()
        .map(|loss| serde_json::to_value(loss).expect("loss"))
        .collect();
    assert_eq!(&actual, expected_losses, "{name}: ordered losses");
    let rendered = serde_json::to_string(&actual).expect("losses");
    assert!(!rendered.contains("SIG_"), "{name} leaked a signature");
}

struct LoopFixture {
    /// The raw fixture text: the Gemini decode retains argument bytes, so
    /// the response must be handed over verbatim (INV-1).
    gemini_response: String,
    fragments: Vec<String>,
    expected_request: serde_json::Value,
    user_block: Block,
    tool_result: Block,
}

fn load_loop() -> LoopFixture {
    #[derive(serde::Deserialize)]
    struct LoopRaw<'a> {
        #[serde(borrow)]
        gemini_response: &'a serde_json::value::RawValue,
        fragments: Vec<String>,
        user_block: serde_json::Value,
        tool_result: serde_json::Value,
        expected_gemini_request: serde_json::Value,
    }
    let text = fixture_text("gemini-chat-tool-loop.json");
    let raw: LoopRaw = serde_json::from_str(&text).expect("fixture");
    let user = &raw.user_block;
    let result = &raw.tool_result;
    LoopFixture {
        gemini_response: raw.gemini_response.get().to_string(),
        fragments: raw.fragments,
        expected_request: raw.expected_gemini_request,
        user_block: Block::Text {
            text: user["text"].as_str().expect("text").to_string(),
            citations: None,
            logprobs: None,
            signature: None,
            native: Vec::new(),
            phase: None,
        },
        tool_result: Block::ToolResult {
            tool_use_id: result["tool_use_id"].as_str().expect("id").to_string(),
            content: vec![Block::Text {
                text: result["content"][0]["text"]
                    .as_str()
                    .expect("text")
                    .to_string(),
                citations: None,
                logprobs: None,
                signature: None,
                native: Vec::new(),
                phase: None,
            }],
            is_error: None,
            status: None,
            native: Vec::new(),
        },
    }
}

#[test]
fn signed_gemini_tool_loop_survives_the_chat_compat_stream() {
    let data = load_loop();

    // 1. Native Gemini decode publishes one generate_content binding.
    let (response, bindings, losses) = oxa_gemini::decode_response_json_with_signature_bindings(
        &data.gemini_response,
        &GeminiConfig::default(),
    )
    .expect("decode");
    assert_eq!(losses.len(), 0);
    assert_eq!(bindings.len(), 1);
    assert_eq!(bindings[0].origin, SignatureOrigin::GenerateContent);
    let legacy = oxa_gemini::decode_response_json(&data.gemini_response, &GeminiConfig::default())
        .expect("legacy");
    assert_eq!(legacy.0, response);
    // Bindings are in-memory companion data: the IR document must not
    // mention them (spec/01 §3.10).
    let ir_json = serde_json::to_string(&oxa_ir::to_json(&response).expect("ir")).expect("render");
    for field in ["bindings", "signatureFingerprint", "callFingerprint"] {
        assert!(!ir_json.contains(field), "IR leaked {field}");
    }
    let tool = match &response.content[0] {
        Block::ToolUse { .. } => response.content[0].clone(),
        other => panic!("expected tool_use, got {other:?}"),
    };
    assert_eq!(
        bindings[0].call_fingerprint,
        oxa_ir::call_fingerprint("weather", "{\"city\": \"Paris\", \"unit\":\"c\"}"),
    );

    // 2. The Chat compat stream replays the signed call with ordered
    //    argument fragments.
    let chat_config = ChatConfig::default().with_gemini_compat_output();
    let mut encoder = ChatEncoder::new(&chat_config);
    let events = vec![
        Event::MessageStart {
            id: response.id.clone(),
            model: response.model.clone(),
        },
        Event::ContentBlockStart {
            index: 0,
            block: tool.clone(),
        },
    ];
    let mut events: Vec<Event> = events;
    for fragment in &data.fragments {
        events.push(Event::ContentBlockDelta {
            index: 0,
            delta: Delta::InputJsonDelta {
                partial_json: fragment.clone(),
            },
        });
    }
    events.push(Event::ContentBlockStop { index: 0 });
    let usage = response.usage;
    let stop_reason = response.stop_reason;
    events.push(Event::MessageDelta {
        stop_reason,
        stop_sequence: None,
        usage,
        resumption: None,
    });
    events.push(Event::MessageDone {});
    let mut chunk_json = Vec::new();
    let mut signature_count = 0usize;
    for event in &events {
        let (chunks, chunk_losses) = encoder.apply(event).expect("apply");
        assert_eq!(chunk_losses.len(), 0);
        for chunk in chunks {
            let rendered = serde_json::to_string(&chunk).expect("chunk");
            signature_count += rendered.matches("thought_signature").count();
            chunk_json.push(rendered);
        }
    }
    assert_eq!(
        signature_count, 1,
        "exactly one chunk carries the signature"
    );

    // 3-4. Decode the stream under every mode and assemble the next request.
    for (mode, declaration) in [
        ("declared", Some(SignatureOrigin::GenerateContent)),
        ("saved", None),
        ("unverified", None),
        ("foreign", Some(SignatureOrigin::Interactions)),
        ("stale", None),
        ("changed-token", None),
        ("changed-id", None),
        ("wrong-result", None),
        ("duplicate-call", None),
    ] {
        let mut decoder = ChatDecoder::new(&chat_config);
        decoder = decoder.with_signature_bindings();
        if let Some(origin) = declaration {
            decoder = decoder.with_expected_signature_origin(origin);
        }
        for raw in &chunk_json {
            let chunk: oxa_chatcompletions::Chunk = serde_json::from_str(raw).expect("chunk json");
            decoder.feed(&chunk).expect("feed");
            assert_eq!(
                decoder.signature_bindings().len(),
                0,
                "{mode}: published before the tool block stop"
            );
        }
        let batch = decoder.flush().expect("flush");
        assert_eq!(decoder.losses().len(), 0, "{mode}");
        let mut streamed_call: Option<Block> = None;
        let mut parts = Vec::new();
        for event in &batch {
            match event {
                Event::ContentBlockStart { block, .. } => {
                    if matches!(block, Block::ToolUse { .. }) {
                        streamed_call = Some(block.clone());
                    }
                }
                Event::ContentBlockDelta {
                    delta: Delta::InputJsonDelta { partial_json },
                    ..
                } => parts.push(partial_json.clone()),
                _ => {}
            }
        }
        let call = streamed_call.unwrap_or_else(|| panic!("{mode}: missing tool block"));
        assert_eq!(parts, data.fragments, "{mode}: fragment order");
        let Block::ToolUse {
            name,
            input,
            signature,
            ..
        } = &call
        else {
            panic!("expected tool_use");
        };
        assert_eq!(input, &data.fragments.concat(), "{mode}");
        assert_eq!(signature.as_deref(), Some(" SIG_TOOL+/= "), "{mode}");
        assert!(
            bindings[0].matches(oxa_ir::response_signature_ref(0), &call),
            "{mode}: the saved binding must match the replayed call"
        );

        let decoder_bindings = decoder.signature_bindings();
        let bindings_for_request: Vec<SignatureBinding> = match mode {
            "declared" | "foreign" => {
                assert_eq!(decoder_bindings.len(), 1, "{mode}");
                vec![decoder_bindings[0].at(oxa_ir::request_signature_ref(1, 0))]
            }
            "unverified" => Vec::new(),
            _ => vec![bindings[0].at(oxa_ir::request_signature_ref(1, 0))],
        };
        let _ = name;

        // Assemble the next request, mutating blocks per mode.
        let call_block = match mode {
            "stale" => match &call {
                Block::ToolUse {
                    id,
                    name,
                    signature,
                    ..
                } => Block::ToolUse {
                    id: id.clone(),
                    name: name.clone(),
                    input: "{}".to_string(),
                    signature: signature.clone(),
                    native: Vec::new(),
                },
                _ => unreachable!(),
            },
            "changed-token" => match &call {
                Block::ToolUse {
                    id,
                    name,
                    input,
                    signature,
                    ..
                } => Block::ToolUse {
                    id: id.clone(),
                    name: name.clone(),
                    input: input.clone(),
                    signature: Some(format!("{}!", signature.clone().expect("signature"))),
                    native: Vec::new(),
                },
                _ => unreachable!(),
            },
            "changed-id" => match &call {
                Block::ToolUse {
                    id: _,
                    name,
                    input,
                    signature,
                    ..
                } => Block::ToolUse {
                    id: "other".to_string(),
                    name: name.clone(),
                    input: input.clone(),
                    signature: signature.clone(),
                    native: Vec::new(),
                },
                _ => unreachable!(),
            },
            _ => call.clone(),
        };
        let mismatched_result = |tool_use_id: &str| match &data.tool_result {
            Block::ToolResult {
                content,
                is_error,
                native,
                ..
            } => Block::ToolResult {
                tool_use_id: tool_use_id.to_string(),
                content: content.clone(),
                is_error: *is_error,
                status: None,
                native: native.clone(),
            },
            _ => unreachable!(),
        };
        let result_block = match mode {
            "wrong-result" | "changed-id" => mismatched_result("other"),
            _ => data.tool_result.clone(),
        };
        let assistant_content = if mode == "duplicate-call" {
            vec![call_block.clone(), call_block]
        } else {
            vec![call_block]
        };
        let user_content = if mode == "duplicate-call" {
            vec![result_block.clone(), result_block]
        } else {
            vec![result_block]
        };
        let request = oxa_ir::Request {
            model: response.model.clone(),
            system: Vec::new(),
            messages: vec![
                oxa_ir::Message {
                    role: oxa_ir::Role::User,
                    content: vec![data.user_block.clone()],
                },
                oxa_ir::Message {
                    role: oxa_ir::Role::Assistant,
                    content: assistant_content,
                },
                oxa_ir::Message {
                    role: oxa_ir::Role::User,
                    content: user_content,
                },
            ],
            tools: None,
            tool_choice: None,
            params: None,
            metadata: None,
            native: Vec::new(),
            tool_change_groups: Vec::new(),
            compaction_items: Vec::new(),
        };
        let options = SignatureOptions {
            bindings: Some(bindings_for_request),
            expected_origin: None,
        };
        if mode == "wrong-result" || mode == "duplicate-call" {
            let error = oxa_gemini::encode_request_json_with_signatures(
                &request,
                &options,
                &GeminiConfig::default(),
            )
            .expect_err("{mode}: broken pairing must fail");
            assert!(
                error.to_string().contains("INV-3") || error.to_string().contains("duplicate"),
                "{mode}: unexpected error {error}"
            );
            continue;
        }
        let (raw, losses) = oxa_gemini::encode_request_json_with_signatures(
            &request,
            &options,
            &GeminiConfig::default(),
        )
        .unwrap_or_else(|error| panic!("{mode}: encode failed: {error}"));
        let value: serde_json::Value = serde_json::from_str(&raw).expect("json");
        match mode {
            "declared" | "saved" => {
                assert_eq!(losses.len(), 0, "{mode}");
                assert_eq!(value, data.expected_request, "{mode}");
                assert!(
                    raw.contains("{\"city\": \"Paris\", \"unit\":\"c\"}"),
                    "{mode}"
                );
            }
            "unverified" => {
                assert_eq!(losses.len(), 1, "{mode}");
                assert_eq!(
                    losses[0].detail,
                    "signature origin is not verified for target \"gemini\""
                );
            }
            "foreign" => {
                assert_eq!(losses.len(), 1, "{mode}");
                assert_eq!(
                    losses[0].detail,
                    "signature origin \"interactions\" is not accepted by target \"gemini\""
                );
            }
            _ => {
                assert_eq!(losses.len(), 1, "{mode}");
                assert_eq!(
                    losses[0].detail, "signature binding does not match this block",
                    "{mode}"
                );
            }
        }
        if mode == "declared" || mode == "saved" {
            // The signature text survives only in the wire, never in
            // diagnostics.
            assert!(value["contents"][1]["parts"][0]["thoughtSignature"] == " SIG_TOOL+/= ");
        }
    }
}

#[test]
fn loop_fixture_decodes_usage_for_the_message_delta() {
    // Sanity for the fixture loader: the decoded response carries the tool
    // call the loop test re-encodes.
    let data = load_loop();
    let (response, _, _) = oxa_gemini::decode_response_json_with_signature_bindings(
        &data.gemini_response,
        &GeminiConfig::default(),
    )
    .expect("decode");
    assert_eq!(response.stop_reason, oxa_ir::StopReason::ToolUse);
    let usage: Usage = response.usage;
    assert!(usage.input_tokens >= 0);
}
