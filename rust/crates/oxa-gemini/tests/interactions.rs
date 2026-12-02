//! Interactions non-streaming behavior at the public converter boundary.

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
        r#"{{"model":"m","input":[{call},{{"type":"function_result","call_id":"c1","result":"ok"}}]}}"#
    );
    let response_wire =
        format!(r#"{{"id":"r","model":"m","status":"requires_action","steps":[{call}]}}"#);
    let (request, _) =
        interactions::decode_request_json(&request_wire, &Config::default()).unwrap();
    let (response, _) =
        interactions::decode_response_json(&response_wire, &Config::default()).unwrap();
    assert_eq!(
        serde_json::to_value(&request).unwrap()["messages"][0]["content"][0]["input"],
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
    let wire = r#"{"model":"m","input":[{"type":"function_call","id":"c1","name":"first","arguments":{}},{"type":"function_call","id":"c2","name":"second","arguments":{}},{"type":"function_result","call_id":"c1","result":"one"},{"type":"function_result","call_id":"c2","result":"two"}]}"#;
    let (request, losses) = interactions::decode_request_json(wire, &Config::default()).unwrap();
    let value = serde_json::to_value(request).unwrap();
    assert_eq!(value["messages"].as_array().unwrap().len(), 2);
    assert_eq!(value["messages"][0]["content"].as_array().unwrap().len(), 2);
    assert_eq!(value["messages"][1]["content"].as_array().unwrap().len(), 2);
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

struct InteractionsConverter;

impl oxa_vectest::Converter for InteractionsConverter {
    fn face(&self) -> &'static str {
        "interactions"
    }
    fn decode_request_wire(
        &self,
        wire: &str,
    ) -> Result<(oxa_ir::Request, Vec<oxa_ir::Loss>), String> {
        interactions::decode_request_json(wire, &Config::default()).map_err(|err| err.to_string())
    }
    fn decode_response_wire(
        &self,
        wire: &str,
    ) -> Result<(oxa_ir::Response, Vec<oxa_ir::Loss>), String> {
        interactions::decode_response_json(wire, &Config::default()).map_err(|err| err.to_string())
    }
    fn encode_request_ir(
        &self,
        request: &oxa_ir::Request,
    ) -> Result<(String, Vec<oxa_ir::Loss>), String> {
        interactions::encode_request_json(request, &Config::default())
            .map_err(|err| err.to_string())
    }
    fn encode_response_ir(
        &self,
        response: &oxa_ir::Response,
    ) -> Result<(String, Vec<oxa_ir::Loss>), String> {
        interactions::encode_response_json(response, &Config::default())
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
            assert_eq!(report.executed, 3, "{:#?}", report.failures);
            assert!(report.failures.is_empty(), "{:#?}", report.failures);
        }
        other => panic!("stream vector run failed: {other:?}"),
    }
}

#[test]
fn shared_nonstream_vectors_match_the_public_converter() {
    match oxa_vectest::run_in(
        Path::new(env!("CARGO_MANIFEST_DIR")),
        &InteractionsConverter,
    ) {
        Ok(oxa_vectest::Outcome::Ran(report)) => {
            assert!(report.failures.is_empty(), "{:#?}", report.failures)
        }
        other => panic!("vector run failed: {other:?}"),
    }
}
