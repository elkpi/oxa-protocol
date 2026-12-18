use oxa::jev as oxa_jev;
use oxa::chatcompletions::{
    decode_request, ChoiceDelta, Chunk, Config, ContentValue, DeltaPayload, FunctionDelta, Message,
    Request, StreamDecoder, ToolCallDelta, ROLE_USER, TOOL_TYPE_FUNCTION,
};

fn chunk(delta: DeltaPayload, finish_reason: Option<&str>) -> Chunk {
    Chunk {
        id: "stream-1".to_string(),
        object: "chat.completion.chunk".to_string(),
        created: 0,
        model: "gpt-4o-mini".to_string(),
        choices: vec![ChoiceDelta {
            index: 0,
            delta,
            finish_reason: finish_reason.map(str::to_string),
        }],
        usage: None,
    }
}

fn main() -> Result<(), Box<dyn std::error::Error>> {
    let (jev_request, jev_losses) = oxa_jev::decode_request_json(
        r#"{"model":"jev-latest","state":"s","questions":{"q":{"type":"noul","instructions":"ok?"}}}"#,
        &oxa_jev::Config::default(),
    )?;
    assert_eq!(jev_request.messages.len(), 1);
    assert!(jev_losses.is_empty());


    let request = Request {
        model: "gpt-4o-mini".to_string(),
        messages: vec![Message {
            role: ROLE_USER.to_string(),
            content: Some(ContentValue::Text("hello".to_string())),
            ..Default::default()
        }],
        ..Default::default()
    };
    let (decoded, losses) = decode_request(&request, &Config::default())?;
    assert_eq!(decoded.messages.len(), 1);
    assert!(losses.is_empty());

    let config = Config::default();
    let mut decoder = StreamDecoder::new(&config);
    let mut events = Vec::new();
    events.extend(decoder.feed(&chunk(
        DeltaPayload {
            role: "assistant".to_string(),
            ..Default::default()
        },
        None,
    ))?);
    events.extend(decoder.feed(&chunk(
        DeltaPayload {
            tool_calls: Some(vec![ToolCallDelta {
                index: 0,
                id: Some("call-1".to_string()),
                kind: Some(TOOL_TYPE_FUNCTION.to_string()),
                function: Some(FunctionDelta {
                    name: Some("lookup".to_string()),
                    arguments: Some("{\"q\"".to_string()),
                }),
                custom: None,
                extra_content: None,
            }]),
            ..Default::default()
        },
        None,
    ))?);
    events.extend(decoder.feed(&chunk(
        DeltaPayload {
            tool_calls: Some(vec![ToolCallDelta {
                index: 0,
                id: None,
                kind: None,
                function: Some(FunctionDelta {
                    arguments: Some(":1}".to_string()),
                    ..Default::default()
                }),
                custom: None,
                extra_content: None,
            }]),
            ..Default::default()
        },
        None,
    ))?);
    events.extend(decoder.feed(&chunk(
        DeltaPayload::default(),
        Some("tool_calls"),
    ))?);
    events.extend(decoder.flush()?);
    assert!(!events.is_empty());

    let ir_req = oxa::ir::Request {
        model: "m".to_string(),
        messages: vec![oxa::ir::Message {
            role: oxa::ir::Role::User,
            content: vec![oxa::ir::Block::Text {
                text: "hi".to_string(),
                citations: None,
                logprobs: None,
                signature: None,
                native: Vec::new(),
            }],
        }],
        system: Vec::new(),
        tools: None,
        tool_choice: None,
        params: None,
        metadata: None,
        native: vec![oxa::ir::NativeAnnotation {
            source: oxa::ir::NATIVE_SOURCE_ANTHROPIC.to_string(),
            kind: oxa::ir::NATIVE_KIND_THINKING_MODE.to_string(),
            value: "\"adaptive\"".to_string(),
            omission: None,
            projection: None,
        }],
        tool_change_groups: Vec::new(),
        compaction_items: Vec::new(),
    };
    oxa::ir::validate_native_request(&ir_req)?;

    let report = oxa::responses::codex::inspect_turn(
        "{\"request_kind\":\"turn\",\"ui_locale\":\"fr\"}",
        &oxa::responses::codex::Options { include_ui_locale: true, ..Default::default() },
    );
    assert_eq!(report.status, "parsed");
    assert_eq!(report.ui_locale.as_deref(), Some("fr"));

    let catalog = oxa::responses::codex::catalog();
    assert_eq!(catalog.declared_turn.len(), 30);
    let classified = oxa::responses::codex::classify_turn_key("workspaces");
    assert_eq!(classified.classification, "declared");
    assert_eq!(classified.kind, Some("object"));
    assert!(classified.listed);
    let flat = oxa::responses::codex::classify_flat_key(oxa::responses::codex::CARRIER);
    assert_eq!(flat.classification, "declared");
    assert!(flat.listed);

    println!("rust consumer: OK");
    Ok(())
}
