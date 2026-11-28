//! Focused Gemini face behaviors that the golden vectors do not pin.

use oxa_gemini::{Config, StreamDecoder, StreamEncoder};

fn config() -> Config {
    Config::default()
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
            },
        })
        .expect("block");
    let err = encoder
        .apply(&oxa_ir::Event::MessageDelta {
            stop_reason: oxa_ir::StopReason::EndTurn,
            stop_sequence: None,
            usage: oxa_ir::Usage::default(),
        })
        .expect_err("open block must reject the terminal");
    assert!(err.to_string().contains("open block"));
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
            },
        })
        .expect("block");
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "events[1].block");
}
