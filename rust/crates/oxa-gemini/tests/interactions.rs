//! Interactions non-streaming behavior at the public converter boundary.

use std::cell::RefCell;
use std::path::Path;

use oxa_gemini::{Config, interactions};

#[test]
fn string_request_preserves_user_text_and_system_instruction() {
    let wire = r#"{"model":"gemini-test","system_instruction":"Be brief.","input":"Hello"}"#;
    let (request, losses) = interactions::decode_request_json(wire, &Config::default()).unwrap();
    let actual = serde_json::to_value(&request).unwrap();
    assert_eq!(actual["model"], "gemini-test");
    assert_eq!(actual["system"][0]["text"], "Be brief.");
    assert_eq!(actual["messages"][0]["role"], "user");
    assert_eq!(actual["messages"][0]["content"][0]["text"], "Hello");
    assert!(losses.is_empty());
}

#[test]
fn previous_interaction_id_is_retained_and_reports_missing_history() {
    let wire = r#"{"model":"m","previous_interaction_id":"int_1","input":"Next"}"#;
    let (request, losses) = interactions::decode_request_json(wire, &Config::default()).unwrap();
    let actual = serde_json::to_value(&request).unwrap();
    assert_eq!(actual["native"][0]["value"], "\"int_1\"");
    assert_eq!(losses[0].reason, oxa_ir::LossReason::UnsupportedSemantic);
    assert_eq!(actual["messages"][0]["content"][0]["text"], "Next");
}

#[test]
fn function_call_history_pairs_string_result_and_preserves_argument_text() {
    let wire = r#"{"model":"m","tools":[{"type":"function","name":"weather","description":"Weather","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}],"input":[{"type":"user_input","content":[{"type":"text","text":"Weather?"}]},{"type":"function_call","id":"fc_1","name":"weather","arguments":{"city":"Paris"}},{"type":"function_result","call_id":"fc_1","result":"18 C"}]}"#;
    let (request, losses) = interactions::decode_request_json(wire, &Config::default()).unwrap();
    let actual = serde_json::to_value(&request).unwrap();
    assert_eq!(
        actual["messages"][1]["content"][0]["input"],
        "{\"city\":\"Paris\"}"
    );
    assert_eq!(actual["messages"][2]["content"][0]["tool_use_id"], "fc_1");
    assert_eq!(
        actual["messages"][2]["content"][0]["content"][0]["text"],
        "18 C"
    );
    assert_eq!(actual["tools"][0]["name"], "weather");
    assert!(losses.is_empty());
}

#[test]
fn function_arguments_preserve_raw_json_through_request_and_response() {
    let args = r#"{ "city": "P\u0061ris", "n": 1e+01 }"#;
    let call =
        format!(r#"{{"type":"function_call","id":"c1","name":"weather","arguments":{args}}}"#);
    let request_wire = format!(
        r#"{{"model":"m","input":[{{"type":"user_input","content":[{{"type":"text","text":"hi"}}]}},{call},{{"type":"function_result","call_id":"c1","result":"ok"}}]}}"#
    );
    let response_wire =
        format!(r#"{{"id":"r","model":"m","status":"requires_action","steps":[{call}]}}"#);
    let (request, _) =
        interactions::decode_request_json(&request_wire, &Config::default()).unwrap();
    let (response, _) =
        interactions::decode_response_json(&response_wire, &Config::default()).unwrap();
    assert_eq!(
        serde_json::to_value(&request).unwrap()["messages"][1]["content"][0]["input"],
        args
    );
    assert_eq!(
        serde_json::to_value(&response).unwrap()["content"][0]["input"],
        args
    );
    let (request_encoded, _) =
        interactions::encode_request_json(&request, &Config::default()).unwrap();
    let (response_encoded, _) =
        interactions::encode_response_json(&response, &Config::default()).unwrap();
    assert!(request_encoded.contains(args), "{request_encoded}");
    assert!(response_encoded.contains(args), "{response_encoded}");
}

#[test]
fn thinking_and_function_calls_survive_a_response_round_trip() {
    let wire = r#"{"id":"r","model":"m","status":"requires_action","steps":[{"type":"thought","summary":[{"type":"text","text":"First"},{"type":"text","text":" second"}],"signature":"SIG"},{"type":"function_call","id":"c1","name":"weather","arguments":{"city":"Paris"}}],"usage":{"total_input_tokens":3,"total_output_tokens":4}}"#;
    let (response, losses) = interactions::decode_response_json(wire, &Config::default()).unwrap();
    assert!(losses.is_empty());
    let ir = serde_json::to_value(&response).unwrap();
    assert_eq!(ir["content"][0]["thinking"], "First second");
    assert_eq!(ir["content"][0]["signature"], "SIG");
    assert_eq!(ir["content"][1]["id"], "c1");
    let (encoded, losses) =
        interactions::encode_response_json(&response, &Config::default()).unwrap();
    assert!(losses.is_empty());
    let value: serde_json::Value = serde_json::from_str(&encoded).unwrap();
    assert_eq!(value["steps"][0]["signature"], "SIG");
    assert_eq!(value["steps"][1]["id"], "c1");
}

#[test]
fn parallel_function_calls_and_results_share_messages_in_order() {
    let wire = r#"{"model":"m","input":[{"type":"user_input","content":[{"type":"text","text":"hi"}]},{"type":"function_call","id":"c1","name":"first","arguments":{}},{"type":"function_call","id":"c2","name":"second","arguments":{}},{"type":"function_result","call_id":"c1","result":"one"},{"type":"function_result","call_id":"c2","result":"two"}]}"#;
    let (request, losses) = interactions::decode_request_json(wire, &Config::default()).unwrap();
    let value = serde_json::to_value(request).unwrap();
    assert_eq!(value["messages"].as_array().unwrap().len(), 3);
    assert_eq!(value["messages"][1]["content"].as_array().unwrap().len(), 2);
    assert_eq!(value["messages"][2]["content"].as_array().unwrap().len(), 2);
    assert!(losses.is_empty());
}

#[test]
fn function_results_must_match_the_preceding_calls() {
    let config = Config::default();
    let orphan =
        r#"{"model":"m","input":[{"type":"function_result","call_id":"missing","result":"ok"}]}"#;
    let mismatch = r#"{"model":"m","input":[{"type":"function_call","id":"c1","name":"f","arguments":{}},{"type":"function_result","call_id":"c2","result":"ok"}]}"#;
    let dropped = r#"{"model":"m","input":[{"type":"function_call","id":"c1","name":"f","arguments":{}},{"type":"function_result","call_id":"c1","result":{"data":"ok"}}]}"#;
    for wire in [orphan, mismatch, dropped] {
        assert!(
            interactions::decode_request_json(wire, &config).is_err(),
            "{wire}"
        );
    }
}

#[test]
fn response_status_must_agree_with_function_calls() {
    let config = Config::default();
    let no_call = r#"{"id":"r","model":"m","status":"requires_action","steps":[]}"#;
    let completed_call = r#"{"id":"r","model":"m","status":"completed","steps":[{"type":"function_call","id":"c1","name":"f","arguments":{}}]}"#;
    assert!(interactions::decode_response_json(no_call, &config).is_err());
    assert!(interactions::decode_response_json(completed_call, &config).is_err());
}

fn stream_start() -> oxa_ir::Event {
    oxa_ir::Event::MessageStart {
        id: "s".into(),
        model: "m".into(),
    }
}
fn stream_text(index: i64) -> oxa_ir::Event {
    oxa_ir::Event::ContentBlockStart {
        index,
        block: oxa_ir::Block::Text {
            text: String::new(),
            citations: None,
            logprobs: None,
            signature: None,
            native: Vec::new(),
            phase: None,
        },
    }
}
fn stream_tool(index: i64) -> oxa_ir::Event {
    oxa_ir::Event::ContentBlockStart {
        index,
        block: oxa_ir::Block::ToolUse {
            id: "c".into(),
            name: "f".into(),
            input: "{}".into(),
            signature: None,
            native: Vec::new(),
        },
    }
}
fn stream_delta(index: i64, delta: oxa_ir::Delta) -> oxa_ir::Event {
    oxa_ir::Event::ContentBlockDelta { index, delta }
}
fn stream_stop(index: i64) -> oxa_ir::Event {
    oxa_ir::Event::ContentBlockStop { index }
}
fn stream_message_delta() -> oxa_ir::Event {
    oxa_ir::Event::MessageDelta {
        stop_reason: oxa_ir::StopReason::EndTurn,
        stop_sequence: None,
        usage: oxa_ir::Usage::default(),
        resumption: None,
    }
}
fn stream_done() -> oxa_ir::Event {
    oxa_ir::Event::MessageDone {}
}
fn text_delta() -> oxa_ir::Delta {
    oxa_ir::Delta::TextDelta { text: "a".into() }
}
fn input_delta() -> oxa_ir::Delta {
    oxa_ir::Delta::InputJsonDelta {
        partial_json: "{}".into(),
    }
}

#[test]
fn stream_encoder_rejects_out_of_grammar_ir() {
    let cases = vec![
        vec![
            stream_delta(0, text_delta()),
            stream_message_delta(),
            stream_done(),
        ],
        vec![
            stream_text(0),
            stream_stop(0),
            stream_message_delta(),
            stream_done(),
        ],
        vec![
            stream_start(),
            stream_start(),
            stream_message_delta(),
            stream_done(),
        ],
        vec![
            stream_start(),
            stream_text(1),
            stream_message_delta(),
            stream_done(),
        ],
        vec![
            stream_start(),
            stream_delta(0, text_delta()),
            stream_message_delta(),
            stream_done(),
        ],
        vec![
            stream_start(),
            stream_text(0),
            stream_delta(0, input_delta()),
            stream_stop(0),
            stream_message_delta(),
            stream_done(),
        ],
        vec![
            stream_start(),
            stream_tool(0),
            stream_delta(0, text_delta()),
            stream_stop(0),
            stream_message_delta(),
            stream_done(),
        ],
        vec![
            stream_start(),
            oxa_ir::Event::ContentBlockStart {
                index: 0,
                block: oxa_ir::Block::Image {
                    media_type: Some("image/png".into()),
                    data: Some("QQ==".into()),
                    url: None,
                    native: Vec::new(),
                },
            },
            stream_delta(0, text_delta()),
            stream_stop(0),
            stream_message_delta(),
            stream_done(),
        ],
        vec![
            stream_start(),
            stream_text(0),
            stream_delta(1, text_delta()),
            stream_stop(0),
            stream_message_delta(),
            stream_done(),
        ],
        vec![
            stream_start(),
            stream_text(0),
            stream_stop(1),
            stream_message_delta(),
            stream_done(),
        ],
        vec![stream_start(), stream_text(0), stream_message_delta()],
        vec![stream_start(), stream_done()],
        vec![
            stream_start(),
            stream_message_delta(),
            stream_message_delta(),
            stream_done(),
        ],
    ];
    for events in cases {
        let mut encoder = interactions::StreamEncoder::new();
        let mut rejected = false;
        for event in events {
            if encoder.apply(&event).is_err() {
                rejected = true;
                break;
            }
        }
        assert!(rejected, "expected a structural error");
    }
}

#[test]
fn stream_encoder_accepts_well_formed_ir() {
    let mut encoder = interactions::StreamEncoder::new();
    for event in [
        stream_start(),
        stream_text(0),
        stream_delta(0, text_delta()),
        stream_stop(0),
        stream_tool(1),
        stream_delta(1, input_delta()),
        stream_stop(1),
        oxa_ir::Event::MessageDelta {
            stop_reason: oxa_ir::StopReason::ToolUse,
            stop_sequence: None,
            usage: Default::default(),
            resumption: None,
        },
        stream_done(),
    ] {
        encoder.apply(&event).unwrap();
    }
}

#[test]
fn response_rejects_unmapped_stop_reasons_and_empty_call_identifiers() {
    for stop in ["refusal", "stop_sequence", "other", "max_tokens"] {
        let raw = format!(
            r#"{{"specVersion":"0.3.0","id":"r","model":"m","content":[],"stop_reason":"{stop}","usage":{{"input_tokens":0,"output_tokens":0}}}}"#
        );
        let response: oxa_ir::Response = serde_json::from_str(&raw).unwrap();
        assert!(
            interactions::encode_response_json(&response, &Config::default()).is_err(),
            "{stop}"
        );
    }
    for (id, name) in [("", "f"), ("c", "")] {
        let raw = format!(
            r#"{{"id":"r","model":"m","status":"requires_action","steps":[{{"type":"function_call","id":"{id}","name":"{name}","arguments":{{}}}}]}}"#
        );
        assert!(interactions::decode_response_json(&raw, &Config::default()).is_err());
    }
}

#[test]
fn response_missing_id_is_a_structural_error_not_a_panic() {
    let wire = r#"{"status":"completed","steps":[]}"#;
    let result =
        std::panic::catch_unwind(|| interactions::decode_response_json(wire, &Config::default()));
    assert!(result.is_ok(), "decoder panicked");
    assert!(result.unwrap().is_err());
}

#[test]
fn non_function_tools_and_server_steps_report_losses_and_are_dropped() {
    let wire = r#"{"model":"m","input":[{"type":"google_search_call","query":"x"},{"type":"user_input","content":[{"type":"text","text":"hi"}]}],"tools":[{"type":"google_search"}]}"#;
    let (request, losses) = interactions::decode_request_json(wire, &Config::default()).unwrap();
    let value = serde_json::to_value(request).unwrap();
    assert_eq!(value["messages"][0]["content"][0]["text"], "hi");
    assert_eq!(losses.len(), 2);
    assert_eq!(
        losses
            .iter()
            .filter(|loss| loss.reason == oxa_ir::LossReason::UnsupportedSemantic)
            .count(),
        2
    );
}

#[test]
fn tool_parameters_are_required() {
    let wire = r#"{"model":"m","input":"hi","tools":[{"type":"function","name":"f"}]}"#;
    assert!(interactions::decode_request_json(wire, &Config::default()).is_err());
}

#[test]
fn audio_content_annotations_and_text_response_format_follow_the_spec() {
    let wire = r#"{"model":"m","input":[{"type":"audio","data":"AAA","mime_type":"audio/wav"},{"type":"text","text":"hi","annotations":[{"type":"url_citation"}]}],"response_format":{"type":"text","mime_type":"text/plain"}}"#;
    let (request, losses) = interactions::decode_request_json(wire, &Config::default()).unwrap();
    let value = serde_json::to_value(request).unwrap();
    assert_eq!(value["messages"][0]["content"][0]["text"], "hi");
    assert_eq!(value["params"]["response_format"]["type"], "text");
    assert_eq!(losses.len(), 2);
    assert!(losses.iter().any(|loss| loss.path == "input[0]"));
    assert!(
        losses
            .iter()
            .any(|loss| loss.path == "input[1].annotations")
    );
}

#[test]
fn response_extra_usage_fields_report_losses() {
    let wire = r#"{"id":"r","model":"m","status":"completed","usage":{"total_input_tokens":1,"total_output_tokens":2,"total_cached_tokens":3}}"#;
    let (response, losses) = interactions::decode_response_json(wire, &Config::default()).unwrap();
    assert_eq!(response.usage.input_tokens, 1);
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "usage.total_cached_tokens");
}

#[test]
fn empty_previous_interaction_id_is_a_structural_error() {
    let wire = r#"{"model":"m","input":"hi","previous_interaction_id":""}"#;
    assert!(interactions::decode_request_json(wire, &Config::default()).is_err());
}

#[test]
fn unknown_response_step_reports_a_loss() {
    let wire =
        r#"{"id":"r","model":"m","status":"completed","steps":[{"type":"code_execution_call"}]}"#;
    let (response, losses) = interactions::decode_response_json(wire, &Config::default()).unwrap();
    assert!(response.content.is_empty());
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].reason, oxa_ir::LossReason::UnsupportedSemantic);
}

#[test]
fn response_keeps_all_text_parts_and_reports_dropped_video() {
    let wire = r#"{"id":"r","model":"m","status":"completed","steps":[{"type":"model_output","content":[{"type":"text","text":"First"},{"type":"video","data":"ignored"},{"type":"text","text":"Second"}]}]}"#;
    let (response, losses) = interactions::decode_response_json(wire, &Config::default()).unwrap();
    let ir = serde_json::to_value(response).unwrap();
    assert_eq!(
        ir["content"],
        serde_json::json!([{"type":"text","text":"First"},{"type":"text","text":"Second"}])
    );
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].path, "steps[0].content[1]");
    assert_eq!(losses[0].reason, oxa_ir::LossReason::UnsupportedSemantic);
}

#[test]
fn request_with_inline_image_preserves_media_and_text_order() {
    let wire = r#"{"model":"m","input":[{"type":"image","mime_type":"image/png","data":"AAA"},{"type":"text","text":"Describe"}]}"#;
    let (request, losses) = interactions::decode_request_json(wire, &Config::default()).unwrap();
    let actual = serde_json::to_value(&request).unwrap();
    assert_eq!(
        actual["messages"][0]["content"],
        serde_json::json!([{"type":"image","media_type":"image/png","data":"AAA"},{"type":"text","text":"Describe"}])
    );
    assert!(losses.is_empty());
}

#[test]
fn request_generation_parameters_map_to_ir() {
    let wire = r#"{"model":"m","input":"Hi","generation_config":{"temperature":0.5,"top_p":0.25,"max_output_tokens":64,"stop_sequences":["END"]}}"#;
    let (request, losses) = interactions::decode_request_json(wire, &Config::default()).unwrap();
    let actual = serde_json::to_value(&request).unwrap();
    assert_eq!(
        actual["params"],
        serde_json::json!({"temperature": 0.5, "top_p": 0.25, "max_tokens": 64, "stop_sequences": ["END"]})
    );
    assert!(losses.is_empty());
}

struct InteractionsConverter {
    config: Config,
    live: RefCell<Config>,
}

impl InteractionsConverter {
    fn new(config: Config) -> Self {
        let live = RefCell::new(config.clone());
        Self { config, live }
    }
}

impl oxa_vectest::Converter for InteractionsConverter {
    fn face(&self) -> &'static str {
        "interactions"
    }
    fn set_vector_tags(&self, tags: &[String]) {
        let mut config = self.config.clone();
        config.input_audio = tags.iter().any(|tag| tag == "input-audio");
        *self.live.borrow_mut() = config;
    }
    fn decode_request_wire(
        &self,
        wire: &str,
    ) -> Result<(oxa_ir::Request, Vec<oxa_ir::Loss>), String> {
        interactions::decode_request_json(wire, &self.live.borrow()).map_err(|err| err.to_string())
    }
    fn decode_response_wire(
        &self,
        wire: &str,
    ) -> Result<(oxa_ir::Response, Vec<oxa_ir::Loss>), String> {
        interactions::decode_response_json(wire, &self.live.borrow()).map_err(|err| err.to_string())
    }
    fn encode_request_ir(
        &self,
        request: &oxa_ir::Request,
    ) -> Result<(String, Vec<oxa_ir::Loss>), String> {
        interactions::encode_request_json(request, &self.live.borrow())
            .map_err(|err| err.to_string())
    }
    fn encode_request_ir_strict(
        &self,
        request: &oxa_ir::Request,
        _fallback_name: &str,
    ) -> Result<oxa_vectest::StrictEncode, String> {
        match interactions::encode_request_json_strict_schema(request, &self.live.borrow())
            .map_err(|err| err.to_string())?
        {
            (None, losses) => Ok(oxa_vectest::StrictEncode::Refused(losses)),
            (Some(wire), losses) => Ok(oxa_vectest::StrictEncode::Document(wire, losses)),
        }
    }
    fn encode_response_ir(
        &self,
        response: &oxa_ir::Response,
    ) -> Result<(String, Vec<oxa_ir::Loss>), String> {
        interactions::encode_response_json(response, &self.live.borrow())
            .map_err(|err| err.to_string())
    }
}

struct StreamVectorConverter {
    decoder: interactions::StreamDecoder,
    encoder: interactions::StreamEncoder,
}

impl oxa_vectest::StreamConverter for StreamVectorConverter {
    fn face(&self) -> &'static str {
        "interactions"
    }
    fn decode_native_event(&mut self, event: &str) -> Result<Vec<oxa_ir::Event>, String> {
        self.decoder.feed_json(event).map_err(|err| err.to_string())
    }
    fn flush_decoder(&mut self) -> Result<Vec<oxa_ir::Event>, String> {
        self.decoder.flush().map_err(|err| err.to_string())
    }
    fn decoder_losses(&self) -> Vec<oxa_ir::Loss> {
        self.decoder.losses().to_vec()
    }
    fn apply_ir_event(
        &mut self,
        event: &oxa_ir::Event,
    ) -> Result<(Vec<serde_json::Value>, Vec<oxa_ir::Loss>), String> {
        self.encoder.apply(event).map_err(|err| err.to_string())
    }
    fn reset_stream_vector(&mut self) {
        self.decoder = interactions::StreamDecoder::new();
        self.encoder = interactions::StreamEncoder::new();
    }
}

#[test]
fn shared_stream_vectors_match_the_public_converter() {
    let mut conv = StreamVectorConverter {
        decoder: interactions::StreamDecoder::new(),
        encoder: interactions::StreamEncoder::new(),
    };
    match oxa_vectest::run_stream_in(Path::new(env!("CARGO_MANIFEST_DIR")), &mut conv) {
        Ok(oxa_vectest::Outcome::Ran(report)) => {
            assert_eq!(report.executed, 11, "{:#?}", report.failures);
            assert!(report.failures.is_empty(), "{:#?}", report.failures);
        }
        other => panic!("stream vector run failed: {other:?}"),
    }
}

#[test]
fn shared_nonstream_vectors_match_the_public_converter() {
    let converter = InteractionsConverter::new(Config::default());
    match oxa_vectest::run_in(Path::new(env!("CARGO_MANIFEST_DIR")), &converter) {
        Ok(oxa_vectest::Outcome::Ran(report)) => {
            assert!(report.failures.is_empty(), "{:#?}", report.failures)
        }
        other => panic!("vector run failed: {other:?}"),
    }
}

#[test]
fn malformed_field_types_are_structural_errors() {
    let config = Config::default();
    let request_cases = [
        r#"{"model":"m","input":"hi","system_instruction":null}"#,
        r#"{"model":"m","input":"hi","tools":null}"#,
        r#"{"model":"m","input":"hi","tools":{}}"#,
        r#"{"model":"m","input":"hi","tools":[5]}"#,
        r#"{"model":"m","input":"hi","generation_config":null}"#,
        r#"{"model":"m","input":"hi","generation_config":{"temperature":"0.5"}}"#,
        r#"{"model":"m","input":"hi","generation_config":{"temperature":null}}"#,
        r#"{"model":"m","input":"hi","generation_config":{"top_p":true}}"#,
        r#"{"model":"m","input":"hi","generation_config":{"max_output_tokens":1.7}}"#,
        r#"{"model":"m","input":"hi","generation_config":{"max_output_tokens":"64"}}"#,
        r#"{"model":"m","input":"hi","generation_config":{"stop_sequences":"END"}}"#,
        r#"{"model":"m","input":"hi","generation_config":{"stop_sequences":[5]}}"#,
        r#"{"model":"m","input":"hi","generation_config":{"stop_sequences":[null]}}"#,
        r#"{"model":"m","input":[{"type":"text","text":null}]}"#,
        r#"{"model":"m","input":"hi","generation_config":{"tool_choice":null}}"#,
        r#"{"model":"m","input":"hi","generation_config":{"tool_choice":5}}"#,
        r#"{"model":"m","input":"hi","response_format":null}"#,
        r#"{"model":"m","input":"hi","response_format":{"type":"text","mime_type":"application/json","schema":null}}"#,
        r#"{"model":"m","input":[{"type":"text"}]}"#,
        r#"{"model":"m","input":[5]}"#,
        r#"{"model":"m","input":[{"type":"thought","summary":[5]}]}"#,
        r#"{"model":"m","input":[{"type":"thought","summary":[{"type":"text","text":"t"}],"signature":5}]}"#,
        r#"{"model":"m","input":[{"type":"function_call","id":"c","name":"f","arguments":{}},{"type":"function_result","call_id":"c","result":"ok","is_error":"false"}]}"#,
        r#"{"model":"m","input":[{"type":"function_call","id":"c","name":"f","arguments":{}},{"type":"function_result","call_id":"c","result":"ok","is_error":null}]}"#,
        r#"{"model":"m","input":[{"type":"image","mime_type":"image/png"}]}"#,
        r#"{"model":"m","input":[{"type":"image","mime_type":"image/png","data":""}]}"#,
        r#"{"model":"m","input":[{"type":"image","mime_type":"","data":"QQ=="}]}"#,
    ];
    for wire in request_cases {
        assert!(
            interactions::decode_request_json(wire, &config).is_err(),
            "{wire}"
        );
    }
    let response_cases = [
        r#"{"id":"r","model":"m","status":"completed","usage":[1,2]}"#,
        r#"{"id":"r","model":"m","status":"completed","usage":{"total_input_tokens":"3"}}"#,
        r#"{"id":"r","model":"m","status":"completed","usage":{"total_output_tokens":1.7}}"#,
        r#"{"id":"r","model":"m","status":"completed","usage":null}"#,
        r#"{"id":"r","model":"m","status":"completed","steps":[5]}"#,
    ];
    for wire in response_cases {
        assert!(
            interactions::decode_response_json(wire, &config).is_err(),
            "{wire}"
        );
    }
}

#[test]
fn encoders_validate_tools_tool_use_and_unmapped_params() {
    let config = Config::default();
    let invalid_requests = [
        r#"{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}],"tools":[{"type":"function","name":"f"}]}"#,
        r#"{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}],"tools":[{"type":"function","name":"f","input_schema":[]}]}"#,
        r#"{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}],"tools":[{"type":"function","name":"","input_schema":{}}]}"#,
        r#"{"specVersion":"0.3.0","model":"m","messages":[{"role":"assistant","content":[{"type":"tool_use","id":"","name":"","input":"{}"}]}]}"#,
    ];
    for wire in invalid_requests {
        let request: oxa_ir::Request = serde_json::from_str(wire).unwrap();
        assert!(
            interactions::encode_request_json(&request, &config).is_err(),
            "{wire}"
        );
    }
    let request: oxa_ir::Request = serde_json::from_str(
        r#"{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}],"params":{"verbosity":"low","logprobs":true,"top_logprobs":3}}"#,
    )
    .unwrap();
    let (_, losses) = interactions::encode_request_json(&request, &config).unwrap();
    let paths: Vec<&str> = losses.iter().map(|loss| loss.path.as_str()).collect();
    for expected in ["params.verbosity", "params.logprobs", "params.top_logprobs"] {
        assert!(paths.contains(&expected), "missing {expected}: {paths:?}");
    }
    let response: oxa_ir::Response = serde_json::from_str(
        r#"{"specVersion":"0.3.0","id":"r","model":"m","content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":4,"input_tokens_details":{"cached_tokens":5}}}"#,
    )
    .unwrap();
    let (_, losses) = interactions::encode_response_json(&response, &config).unwrap();
    let paths: Vec<&str> = losses.iter().map(|loss| loss.path.as_str()).collect();
    for expected in [
        "usage.cache_read_input_tokens",
        "usage.cache_creation_input_tokens",
        "usage.cached_tokens",
    ] {
        assert!(paths.contains(&expected), "missing {expected}: {paths:?}");
    }
}

#[test]
fn stream_decoder_requires_delta_fields_and_consistent_status() {
    let created = r#"{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}"#;
    let completed =
        r#"{"event_type":"interaction.completed","interaction":{"status":"completed"}}"#;
    let start = r#"{"event_type":"step.start","index":0,"step":{"type":"model_output"}}"#;
    let stop = r#"{"event_type":"step.stop","index":0}"#;
    let tool_start = r#"{"event_type":"step.start","index":0,"step":{"type":"function_call","id":"c","name":"f"}}"#;
    let rejected: Vec<Vec<&str>> = vec![
        vec![
            created,
            start,
            r#"{"event_type":"step.delta","index":0,"delta":{"type":"text"}}"#,
            stop,
            completed,
        ],
        vec![
            created,
            start,
            r#"{"event_type":"step.delta","index":0,"delta":{"type":"text","text":null}}"#,
            stop,
            completed,
        ],
        vec![
            created,
            r#"{"event_type":"step.start","index":0,"step":{"type":"thought"}}"#,
            r#"{"event_type":"step.delta","index":0,"delta":{"type":"thought_summary"}}"#,
            stop,
            completed,
        ],
        vec![
            created,
            tool_start,
            r#"{"event_type":"step.delta","index":0,"delta":{"type":"arguments_delta","arguments":null}}"#,
            stop,
            r#"{"event_type":"interaction.completed","interaction":{"status":"requires_action"}}"#,
        ],
        vec![
            created,
            start,
            r#"{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature"}}"#,
            stop,
            completed,
        ],
        vec![
            created,
            r#"{"event_type":"interaction.completed","interaction":{"status":"completed","usage":null}}"#,
        ],
        vec![
            created,
            start,
            r#"{"event_type":"step.delta","index":0,"delta":{"type":"text","text":"a"}}"#,
            stop,
            r#"{"event_type":"interaction.completed","interaction":{"status":"requires_action"}}"#,
        ],
    ];
    for events in rejected {
        let mut decoder = interactions::StreamDecoder::new();
        let mut failed = false;
        for event in &events {
            if decoder.feed_json(event).is_err() {
                failed = true;
                break;
            }
        }
        if !failed && decoder.flush().is_ok() {
            panic!("expected a structural error for {events:?}");
        }
    }
    let accepted: Vec<Vec<&str>> = vec![
        vec![
            created,
            start,
            r#"{"event_type":"step.delta","index":0,"delta":{"type":"text","text":"a"}}"#,
            stop,
            completed,
        ],
        vec![
            created,
            tool_start,
            stop,
            r#"{"event_type":"interaction.completed","interaction":{"status":"requires_action"}}"#,
        ],
    ];
    for events in accepted {
        let mut decoder = interactions::StreamDecoder::new();
        for event in &events {
            decoder
                .feed_json(event)
                .unwrap_or_else(|err| panic!("{err}: {events:?}"));
        }
        decoder
            .flush()
            .unwrap_or_else(|err| panic!("{err}: {events:?}"));
    }
}

#[test]
fn stream_encoder_validates_identity_and_tool_blocks() {
    use oxa_ir::{Block, Event};
    let message_start = |id: &str, model: &str| Event::MessageStart {
        id: id.into(),
        model: model.into(),
    };
    let tool = |id: &str, name: &str, input: &str| Event::ContentBlockStart {
        index: 0,
        block: Block::ToolUse {
            id: id.into(),
            name: name.into(),
            input: input.into(),
            signature: None,
            native: Vec::new(),
        },
    };
    let cases: Vec<Vec<Event>> = vec![
        vec![message_start("", "m")],
        vec![message_start("i", "")],
        vec![message_start("i", "m"), tool("", "f", "{}")],
        vec![message_start("i", "m"), tool("c", "", "{}")],
        vec![message_start("i", "m"), tool("c", "f", "null")],
        vec![message_start("i", "m"), tool("c", "f", "[]")],
        vec![message_start("i", "m"), tool("c", "f", "{a:}")],
    ];
    for events in cases {
        let mut encoder = interactions::StreamEncoder::new();
        let mut failed = false;
        for event in &events {
            if encoder.apply(event).is_err() {
                failed = true;
                break;
            }
        }
        assert!(failed, "expected a structural error for {events:?}");
    }
}

#[test]
fn raw_request_losses_follow_source_order() {
    let raw = r#"{"z":1,"model":"m","input":[{"type":"text","text":"hi","future":null}],"a":3}"#;
    let (_, losses) = interactions::decode_request_json(raw, &Config::default()).unwrap();
    let paths: Vec<_> = losses.iter().map(|loss| loss.path.as_str()).collect();
    assert_eq!(paths, ["z", "input[0].future", "a"]);
}

#[test]
fn invalid_completion_usage_preserves_block_and_discards_partial_losses() {
    let mut decoder = interactions::StreamDecoder::new();
    for raw in [
        r#"{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}"#,
        r#"{"event_type":"step.start","index":0,"step":{"type":"model_output"}}"#,
    ] {
        decoder.feed_json(raw).unwrap();
    }
    let bad = r#"{"event_type":"interaction.completed","interaction":{"status":"failed","usage":{"extra":1,"total_input_tokens":"bad"}}}"#;
    assert!(decoder.feed_json(bad).is_err());
    assert!(decoder.losses().is_empty());
    let good = r#"{"event_type":"interaction.completed","interaction":{"usage":{"extra":1,"total_input_tokens":1},"status":"failed"}}"#;
    let events = decoder.feed_json(good).unwrap();
    assert!(matches!(
        events.first(),
        Some(oxa_ir::Event::ContentBlockStop { index: 0 })
    ));
    let paths: Vec<_> = decoder
        .losses()
        .iter()
        .map(|loss| loss.path.as_str())
        .collect();
    assert_eq!(paths, ["interaction.usage.extra", "interaction.status"]);
}

#[test]
fn tool_choice_object_requires_allowed_tools() {
    let error = interactions::decode_request_json(
        r#"{"model":"m","input":"hi","generation_config":{"tool_choice":{"disable":true}}}"#,
        &Config::default(),
    )
    .unwrap_err();
    assert!(error.to_string().contains("allowed_tools"), "{error}");
    let (request, losses) = interactions::decode_request_json(
        r#"{"model":"m","input":"hi","generation_config":{"tool_choice":{"allowed_tools":[{"name":"f"}]}}}"#,
        &Config::default(),
    )
    .unwrap();
    let actual = serde_json::to_value(&request).unwrap();
    assert_eq!(actual["tool_choice"]["mode"], "auto");
    assert_eq!(losses.len(), 1);
    assert_eq!(losses[0].reason, oxa_ir::LossReason::Degraded);
}

#[test]
fn stream_event_type_null_does_not_fall_back() {
    let mut decoder = interactions::StreamDecoder::new();
    assert!(decoder
        .feed_json(
            r#"{"event_type":null,"type":"interaction.created","interaction":{"id":"r","model":"m"}}"#,
        )
        .is_err());
}

#[test]
fn empty_signature_does_not_poison_block() {
    let mut decoder = interactions::StreamDecoder::new();
    decoder
        .feed_json(r#"{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}"#)
        .unwrap();
    decoder
        .feed_json(r#"{"event_type":"step.start","index":0,"step":{"type":"model_output"}}"#)
        .unwrap();
    assert!(decoder
        .feed_json(
            r#"{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":""}}"#,
        )
        .is_err());
    decoder
        .feed_json(
            r#"{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"S"}}"#,
        )
        .unwrap();
}

#[test]
fn completion_identity_mismatch_is_rejected() {
    let mut decoder = interactions::StreamDecoder::new();
    decoder
        .feed_json(r#"{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}"#)
        .unwrap();
    decoder
        .feed_json(r#"{"event_type":"step.start","index":0,"step":{"type":"model_output"}}"#)
        .unwrap();
    assert!(decoder
        .feed_json(
            r#"{"event_type":"interaction.completed","interaction":{"id":"other","status":"completed"}}"#,
        )
        .is_err());
    decoder
        .feed_json(
            r#"{"event_type":"interaction.completed","interaction":{"id":"r","status":"completed"}}"#,
        )
        .unwrap();
}

#[test]
fn tool_call_with_text_run_and_thought_round_trips() {
    let mut schema = serde_json::Map::new();
    schema.insert("type".into(), serde_json::json!("object"));
    let request = oxa_ir::Request {
        model: "m".into(),
        system: Vec::new(),
        messages: vec![
            oxa_ir::Message {
                role: oxa_ir::Role::User,
                content: vec![oxa_ir::Block::Text {
                    text: "Weather?".into(),
                    citations: None,
                    logprobs: None,
                    native: Vec::new(),
                    signature: None,
                    phase: None,
                }],
            },
            oxa_ir::Message {
                role: oxa_ir::Role::Assistant,
                content: vec![
                    oxa_ir::Block::ToolUse {
                        id: "fc_1".into(),
                        name: "weather".into(),
                        input: "{}".into(),
                        native: Vec::new(),
                        signature: None,
                    },
                    oxa_ir::Block::Text {
                        text: "Checking.".into(),
                        citations: None,
                        logprobs: None,
                        native: Vec::new(),
                        signature: None,
                        phase: None,
                    },
                    oxa_ir::Block::Text {
                        text: "Still checking.".into(),
                        citations: None,
                        logprobs: None,
                        native: Vec::new(),
                        signature: None,
                        phase: None,
                    },
                    oxa_ir::Block::Thinking {
                        thinking: "Hmm".into(),
                        signature: None,
                        native: Vec::new(),
                        kind: None,
                    },
                ],
            },
            oxa_ir::Message {
                role: oxa_ir::Role::User,
                content: vec![oxa_ir::Block::ToolResult {
                    tool_use_id: "fc_1".into(),
                    content: vec![oxa_ir::Block::Text {
                        text: "18 C".into(),
                        citations: None,
                        logprobs: None,
                        native: Vec::new(),
                        signature: None,
                        phase: None,
                    }],
                    is_error: None,
                    status: None,
                    native: Vec::new(),
                }],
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
    let (wire, _) = interactions::encode_request_json(&request, &Config::default()).unwrap();
    let (got, _) = interactions::decode_request_json(&wire, &Config::default()).unwrap();
    let shapes: Vec<(String, usize)> = got
        .messages
        .iter()
        .map(|message| {
            (
                serde_json::to_value(message.role)
                    .unwrap()
                    .as_str()
                    .unwrap_or("")
                    .to_string(),
                serde_json::to_value(message).unwrap()["content"]
                    .as_array()
                    .unwrap()
                    .len(),
            )
        })
        .collect();
    assert_eq!(
        shapes,
        vec![
            ("user".into(), 1),
            ("assistant".into(), 4),
            ("user".into(), 1),
        ]
    );
}

#[test]
fn response_media_is_dropped_with_loss() {
    let raw = r#"{"id":"r","model":"m","status":"completed","steps":[{"type":"model_output","content":[{"type":"text","text":"chart"},{"type":"image","mime_type":"image/png","data":"AA=="},{"type":"document","mime_type":"application/pdf","data":"AA=="}]}]}"#;
    let (response, losses) = interactions::decode_response_json(raw, &Config::default()).unwrap();
    let actual = serde_json::to_value(&response).unwrap();
    let kinds: Vec<&str> = actual["content"]
        .as_array()
        .unwrap()
        .iter()
        .map(|block| block["type"].as_str().unwrap())
        .collect();
    assert_eq!(kinds, vec!["text"]);
    assert_eq!(losses.len(), 2);
    assert!(
        losses
            .iter()
            .all(|item| item.reason == oxa_ir::LossReason::UnsupportedSemantic)
    );
}

#[test]
fn completion_empty_id_is_rejected() {
    let mut decoder = interactions::StreamDecoder::new();
    decoder
        .feed_json(r#"{"event_type":"interaction.created","interaction":{"id":"r","model":"m"}}"#)
        .unwrap();
    assert!(decoder
        .feed_json(
            r#"{"event_type":"interaction.completed","interaction":{"id":"","status":"completed"}}"#,
        )
        .is_err());
    decoder
        .feed_json(
            r#"{"event_type":"interaction.completed","interaction":{"id":null,"status":"completed"}}"#,
        )
        .unwrap();
}

#[test]
fn response_format_schema_source_text_round_trips() {
    let raw = r#"{"model":"m","input":"hi","response_format":{"type":"text","mime_type":"application/json","schema":{ "type" : "object", "title" : "Test" }}}"#;
    let config = Config::default();
    let (request, _) = interactions::decode_request_json(raw, &config).unwrap();
    let (wire, _) = interactions::encode_request_json(&request, &config).unwrap();
    assert!(
        wire.contains(r#"{ "type" : "object", "title" : "Test" }"#),
        "{wire}"
    );
    let mut edited = request.clone();
    if let Some(oxa_ir::ResponseFormat::JsonSchema { schema, .. }) = edited
        .params
        .as_mut()
        .and_then(|p| p.response_format.as_mut())
        && let Some(value) = schema.get_mut("title")
    {
        *value = serde_json::json!("Edited");
    }
    assert!(interactions::encode_request_json(&edited, &config).is_err());
}

#[test]
fn assistant_first_input_is_a_structural_error() {
    let config = Config::default();
    for wire in [
        r#"{"model":"m","input":[{"type":"model_output","content":[{"type":"text","text":"hi"}]}]}"#,
        r#"{"model":"m","input":{"type":"future_step"}}"#,
    ] {
        assert!(
            interactions::decode_request_json(wire, &config).is_err(),
            "{wire}"
        );
    }
}

#[test]
fn dropped_step_is_transparent_to_joining() {
    let wire = r#"{"model":"m","input":[{"type":"user_input","content":[{"type":"text","text":"q"}]},{"type":"function_call","id":"c","name":"f","arguments":{}},{"type":"future_step"},{"type":"model_output","content":[{"type":"text","text":"check"}]},{"type":"function_result","call_id":"c","result":"ok"}]}"#;
    let (request, losses) = interactions::decode_request_json(wire, &Config::default()).unwrap();
    let value = serde_json::to_value(request).unwrap();
    assert_eq!(value["messages"].as_array().unwrap().len(), 3);
    assert_eq!(value["messages"][1]["content"].as_array().unwrap().len(), 2);
    assert!(
        losses
            .iter()
            .any(|l| l.reason == oxa_ir::LossReason::UnsupportedSemantic)
    );
}

#[test]
fn encoder_rejects_an_assistant_first_request() {
    let request = oxa_ir::Request {
        model: "m".into(),
        system: Vec::new(),
        messages: vec![oxa_ir::Message {
            role: oxa_ir::Role::Assistant,
            content: vec![oxa_ir::Block::Text {
                text: "x".into(),
                citations: None,
                logprobs: None,
                native: Vec::new(),
                signature: None,
                phase: None,
            }],
        }],
        tools: None,
        tool_choice: None,
        params: None,
        metadata: None,
        native: Vec::new(),
        tool_change_groups: Vec::new(),
        compaction_items: Vec::new(),
    };
    assert!(interactions::encode_request_json(&request, &Config::default()).is_err());
}

#[test]
fn encode_applies_the_model_map() {
    let mut config = Config::default();
    config.model_map.insert("ir-model", "wire-model");
    let (request, _) = interactions::decode_request_json(
        r#"{"model":"ir-model","input":"hello"}"#,
        &Config::default(),
    )
    .unwrap();
    let (request_wire, _) = interactions::encode_request_json(&request, &config).unwrap();
    assert!(
        request_wire.contains("\"model\":\"wire-model\""),
        "{request_wire}"
    );
    let (response, _) = interactions::decode_response_json(
        r#"{"id":"r","model":"ir-model","status":"completed"}"#,
        &Config::default(),
    )
    .unwrap();
    let (response_wire, _) = interactions::encode_response_json(&response, &config).unwrap();
    assert!(
        response_wire.contains("\"model\":\"wire-model\""),
        "{response_wire}"
    );
}

#[test]
fn tool_result_concatenates_text_blocks() {
    let text = |value: &str| oxa_ir::Block::Text {
        text: value.into(),
        citations: None,
        logprobs: None,
        signature: None,
        native: Vec::new(),
        phase: None,
    };
    let request = oxa_ir::Request {
        model: "m".into(),
        system: Vec::new(),
        messages: vec![
            oxa_ir::Message {
                role: oxa_ir::Role::User,
                content: vec![text("Weather?")],
            },
            oxa_ir::Message {
                role: oxa_ir::Role::Assistant,
                content: vec![oxa_ir::Block::ToolUse {
                    id: "fc_1".into(),
                    name: "weather".into(),
                    input: "{}".into(),
                    signature: None,
                    native: Vec::new(),
                }],
            },
            oxa_ir::Message {
                role: oxa_ir::Role::User,
                content: vec![oxa_ir::Block::ToolResult {
                    tool_use_id: "fc_1".into(),
                    content: vec![text("18 "), text("C")],
                    is_error: None,
                    status: None,
                    native: Vec::new(),
                }],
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
    let (wire, _) = interactions::encode_request_json(&request, &Config::default()).unwrap();
    assert!(wire.contains("\"result\":\"18 C\""), "{wire}");
}

#[test]
fn stream_encoder_rejects_custom_fragment_mismatch() {
    use oxa_ir::{Block, Delta, Event};
    let mut encoder = interactions::StreamEncoder::new();
    encoder
        .apply(&Event::MessageStart {
            id: "r".into(),
            model: "m".into(),
        })
        .unwrap();
    encoder
        .apply(&Event::ContentBlockStart {
            index: 0,
            block: Block::CustomToolUse {
                id: "c".into(),
                name: "f".into(),
                input: "abc".into(),
                native: Vec::new(),
            },
        })
        .unwrap();
    encoder
        .apply(&Event::ContentBlockDelta {
            index: 0,
            delta: Delta::CustomToolInputDelta { text: "xyz".into() },
        })
        .unwrap();
    assert!(
        encoder
            .apply(&Event::ContentBlockStop { index: 0 })
            .is_err()
    );
}

#[test]
fn interactions_model_map_applies_on_both_directions() {
    let mut table = oxa_modelmap::Table::new();
    table.insert("in", "ir");
    let config = Config {
        model_map: table.clone(),
        ..Default::default()
    };
    let (request, _) =
        interactions::decode_request_json(r#"{"model":"in","input":"hi"}"#, &config).unwrap();
    assert_eq!(request.model, "ir");

    let mut out_table = oxa_modelmap::Table::new();
    out_table.insert("ir", "out");
    let out_config = Config {
        model_map: out_table,
        ..Default::default()
    };
    let (wire, _) = interactions::encode_request_json(&request, &out_config).unwrap();
    assert!(wire.contains("\"out\""), "{wire}");

    let mut decoder = interactions::StreamDecoder::with_config(config);
    let events = decoder
        .feed_json(r#"{"event_type":"interaction.created","interaction":{"id":"r","model":"in"}}"#)
        .unwrap();
    match &events[0] {
        oxa_ir::Event::MessageStart { model, .. } => assert_eq!(model, "ir"),
        other => panic!("unexpected event: {other:?}"),
    }

    let mut encoder = interactions::StreamEncoder::with_config(out_config);
    let (values, _) = encoder
        .apply(&oxa_ir::Event::MessageStart {
            id: "r".into(),
            model: "ir".into(),
        })
        .unwrap();
    assert!(values[0].to_string().contains("\"out\""));
}

#[test]
fn interactions_request_losses_use_fixed_details() {
    let request: oxa_ir::Request = oxa_ir::from_json(
        r#"{
            "specVersion":"0.3.0","model":"m",
            "system":[{"type":"text","text":"sys","native":[{"source":"anthropic","kind":"cache_control","value":"{\"type\":\"ephemeral\"}"}]}],
            "messages":[{"role":"user","content":[{"type":"compaction","content":null},{"type":"text","text":"hi"}]}],
            "metadata":{"user_id":"opaque"},
            "compaction_items":[{"encrypted_content":"cipher","after_message":-1}],
            "tool_change_groups":[{"message_index":1,"content_index":-1,"parts":[{"type":"tool_change","change":{"op":"add","tool":{"name":"f","input_schema":{"type":"object"},"native":[{"source":"anthropic","kind":"cache_control","value":"{\"type\":\"ephemeral\"}"}]},"extra":{"future":true}}}]}]
        }"#,
    )
    .unwrap();
    let (_, losses) = interactions::encode_request_json(&request, &Config::default()).unwrap();
    fn detail<'a>(losses: &'a [oxa_ir::Loss], path: &str) -> &'a str {
        losses
            .iter()
            .find(|loss| loss.path == path)
            .unwrap_or_else(|| panic!("missing loss at {path}: {losses:?}"))
            .detail
            .as_str()
    }
    assert_eq!(
        detail(&losses, "system[0].native[0]"),
        "Interactions has no native annotation representation"
    );
    assert_eq!(
        detail(&losses, "messages[0].content[0]"),
        "Anthropic compaction block cannot be represented on the target face"
    );
    assert_eq!(
        detail(&losses, "metadata"),
        "Interactions has no metadata field"
    );
    assert_eq!(
        detail(&losses, "compaction_items[0]"),
        oxa_ir::COMPACTION_ITEM_LOSS_DETAIL
    );
    assert_eq!(
        detail(
            &losses,
            "tool_change_groups[0].parts[0].change.tool.native[0]"
        ),
        "Interactions has no native annotation representation"
    );
    assert_eq!(
        detail(&losses, "tool_change_groups[0].parts[0].change.extra"),
        "source-native tool change extension cannot be represented on the target face"
    );
}

#[test]
fn response_logprobs_reports_loss() {
    let response = oxa_ir::Response {
        id: "r".into(),
        model: "m".into(),
        content: vec![oxa_ir::Block::Text {
            text: "x".into(),
            citations: None,
            logprobs: Some("[{\"token\":\"x\",\"logprob\":-1}]".into()),
            signature: None,
            native: Vec::new(),
            phase: None,
        }],
        stop_reason: oxa_ir::StopReason::EndTurn,
        stop_sequence: None,
        usage: Default::default(),
        resumption: None,
    };
    let (wire, losses) = interactions::encode_response_json(&response, &Config::default()).unwrap();
    assert!(wire.contains("\"text\":\"x\""), "{wire}");
    assert!(
        losses
            .iter()
            .any(|l| l.path == "content[0]" && l.field == "logprobs")
    );
}

#[test]
fn tool_parameters_source_text_survives_the_strict_json_entry() {
    let schema = "{\n  \"type\" : \"object\",\n  \"maximum\" : 1.00,\n  \"default\" : -0\n}";
    let raw = format!(
        r#"{{"model":"m","input":"hi","tools":[{{"type":"function","name":"f","parameters":{}}}]}}"#,
        schema
    );
    let config = Config::default();
    let (request, losses) = interactions::decode_request_json(&raw, &config).unwrap();
    assert!(losses.is_empty());
    assert_eq!(
        request.tools.as_ref().unwrap()[0]
            .input_schema_raw
            .as_deref(),
        Some(schema),
        "the decoder must retain the parameters source"
    );
    let (wire, losses) =
        interactions::encode_request_json_strict_schema(&request, &config).unwrap();
    assert!(losses.is_empty());
    assert!(
        wire.unwrap().contains(schema),
        "an unrewritten tool schema is written exactly as it arrived (N-SC-13)"
    );
}

#[test]
fn dropped_tools_do_not_shift_tool_parameter_sources() {
    let kept = "{\n  \"type\" : \"object\",\n  \"default\" : -0\n}";
    let raw = format!(
        r#"{{"model":"m","input":"hi","tools":[{{"type":"google_search"}},{{"type":"function","name":"f","parameters":{}}},{{"type":"code_execution"}}]}}"#,
        kept
    );
    let config = Config::default();
    let (request, losses) = interactions::decode_request_json(&raw, &config).unwrap();
    assert_eq!(losses.len(), 2, "both non-function tools report a loss");
    let tools = request.tools.as_ref().unwrap();
    assert_eq!(tools.len(), 1);
    assert_eq!(tools[0].input_schema_raw.as_deref(), Some(kept));
    let (wire, _) = interactions::encode_request_json_strict_schema(&request, &config).unwrap();
    assert!(wire.unwrap().contains(kept));
}
