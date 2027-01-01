//! Runs every non-streaming cross-protocol golden vector through the three
//! Rust faces without giving any production face a dependency on another face.

use std::path::Path;

use oxa_anthropic as anthropic;
use oxa_chatcompletions as chatcompletions;
use oxa_gemini as gemini;
use oxa_jev as jev;
use oxa_responses as responses;
use oxa_vectest::{Converter, Outcome, run_cross_in};

macro_rules! converter {
    ($name:ident, $face:literal, $provider:ident) => {
        converter!(@new $name, $face, $provider, with_strict, none);
    };
    ($name:ident, $face:literal, $provider:ident, citations) => {
        converter!(@new $name, $face, $provider, with_gemini_strict, citations);
    };
    // Jev has no strict entry (spec/24 §1). The trait default refuses a strict
    // vector instead of calling the default encoder.
    (plain $name:ident, $face:literal, $provider:ident) => {
        converter!(@new $name, $face, $provider, without_strict, none);
    };
    (@new $name:ident, $face:literal, $provider:ident, $mode:ident, $extra:ident) => {
        struct $name {
            config: $provider::Config,
            host: std::cell::Cell<bool>,
        }

        impl Converter for $name {
            fn face(&self) -> &'static str {
                $face
            }

            fn set_vector_tags(&self, tags: &[String]) {
                self.host
                    .set(tags.iter().any(|tag| tag == "host-schema-validation"));
            }

            fn decode_request_wire(
                &self,
                wire: &str,
            ) -> Result<(oxa_ir::Request, Vec<oxa_ir::Loss>), String> {
                $provider::decode_request_json(wire, &self.config).map_err(|err| err.to_string())
            }

            fn decode_response_wire(
                &self,
                wire: &str,
            ) -> Result<(oxa_ir::Response, Vec<oxa_ir::Loss>), String> {
                $provider::decode_response_json(wire, &self.config).map_err(|err| err.to_string())
            }

            fn encode_request_ir(
                &self,
                request: &oxa_ir::Request,
            ) -> Result<(String, Vec<oxa_ir::Loss>), String> {
                let (wire, losses) = $provider::encode_request(request, &self.config)
                    .map_err(|err| err.to_string())?;
                let wire = serde_json::to_string(&wire).map_err(|err| err.to_string())?;
                Ok((wire, losses))
            }

            fn encode_response_ir(
                &self,
                response: &oxa_ir::Response,
            ) -> Result<(String, Vec<oxa_ir::Loss>), String> {
                let (wire, losses) = $provider::encode_response(response, &self.config)
                    .map_err(|err| err.to_string())?;
                let wire = serde_json::to_string(&wire).map_err(|err| err.to_string())?;
                Ok((wire, losses))
            }

            converter!(@strict $mode, $provider);
            converter!(@extra $extra, $provider);
        }
    };
    (@extra citations, $provider:ident) => {
        fn decode_response_wire_with_citations(
            &self,
            wire: &str,
        ) -> Result<(oxa_ir::Response, Vec<oxa_ir::WebCitation>, Vec<oxa_ir::Loss>), String> {
            $provider::decode_response_json_with_citations(wire, &self.config)
                .map_err(|err| err.to_string())
        }
    };
    (@extra none, $provider:ident) => {};
    // The strict adapter compares rendered JSON text, so every face goes
    // through its JSON strict entry and keeps schema source bytes (N-SC-13).
    (@strict with_strict, $provider:ident) => {
        fn encode_request_ir_strict(
            &self,
            request: &oxa_ir::Request,
            fallback_name: &str,
        ) -> Result<oxa_vectest::StrictEncode, String> {
            let mut config = self.config.clone();
            config.host_schema_validation = self.host.get();
            strict_document($provider::encode_request_json_strict_schema(
                request,
                &config,
                fallback_name,
            ))
        }
    };
    (@strict with_gemini_strict, $provider:ident) => {
        fn encode_request_ir_strict(
            &self,
            request: &oxa_ir::Request,
            fallback_name: &str,
        ) -> Result<oxa_vectest::StrictEncode, String> {
            strict_document($provider::encode_request_json_strict_schema(
                request,
                &self.config,
                fallback_name,
            ))
        }
    };
    (@strict without_strict, $provider:ident) => {};
}

fn strict_document(
    encoded: Result<(Option<String>, Vec<oxa_ir::Loss>), impl ToString>,
) -> Result<oxa_vectest::StrictEncode, String> {
    match encoded.map_err(|err| err.to_string())? {
        (None, losses) => Ok(oxa_vectest::StrictEncode::Refused(losses)),
        (Some(text), losses) => Ok(oxa_vectest::StrictEncode::Document(text, losses)),
    }
}

converter!(Anthropic, "anthropic", anthropic);
converter!(Gemini, "gemini", gemini, citations);
converter!(plain Jev, "jev", jev);

/// Responses supports the spec/19 N-AUD-2 "official-audio-encode" vector tag.
struct Responses {
    config: responses::Config,
    live: std::cell::RefCell<responses::Config>,
}

impl Converter for Responses {
    fn face(&self) -> &'static str {
        "responses"
    }

    fn set_vector_tags(&self, tags: &[String]) {
        let official = tags.iter().any(|tag| tag == "official-audio-encode");
        let host = tags.iter().any(|tag| tag == "host-schema-validation");
        let mut cfg = self.config.clone();
        cfg.official_audio_output = official;
        cfg.host_schema_validation = host;
        *self.live.borrow_mut() = cfg;
    }

    fn decode_request_wire(
        &self,
        wire: &str,
    ) -> Result<(oxa_ir::Request, Vec<oxa_ir::Loss>), String> {
        responses::decode_request_json(wire, &self.config).map_err(|err| err.to_string())
    }

    fn decode_response_wire(
        &self,
        wire: &str,
    ) -> Result<(oxa_ir::Response, Vec<oxa_ir::Loss>), String> {
        responses::decode_response_json(wire, &self.config).map_err(|err| err.to_string())
    }

    fn encode_request_ir(
        &self,
        request: &oxa_ir::Request,
    ) -> Result<(String, Vec<oxa_ir::Loss>), String> {
        let (wire, losses) = responses::encode_request(request, &self.live.borrow())
            .map_err(|err| err.to_string())?;
        let wire = serde_json::to_string(&wire).map_err(|err| err.to_string())?;
        Ok((wire, losses))
    }

    fn encode_response_ir(
        &self,
        response: &oxa_ir::Response,
    ) -> Result<(String, Vec<oxa_ir::Loss>), String> {
        let (wire, losses) = responses::encode_response(response, &self.live.borrow())
            .map_err(|err| err.to_string())?;
        let wire = serde_json::to_string(&wire).map_err(|err| err.to_string())?;
        Ok((wire, losses))
    }

    fn encode_response_ir_with_citations(
        &self,
        response: &oxa_ir::Response,
        citations: &[oxa_ir::WebCitation],
    ) -> Result<(String, Vec<oxa_ir::Loss>), String> {
        let (wire, losses) =
            responses::encode_response_with_citations(response, citations, &self.live.borrow())
                .map_err(|err| err.to_string())?;
        let wire = serde_json::to_string(&wire).map_err(|err| err.to_string())?;
        Ok((wire, losses))
    }

    fn encode_request_ir_strict(
        &self,
        request: &oxa_ir::Request,
        fallback_name: &str,
    ) -> Result<oxa_vectest::StrictEncode, String> {
        strict_document(responses::encode_request_json_strict_schema(
            request,
            &self.live.borrow(),
            fallback_name,
        ))
    }
}

/// ChatCompletions supports the N-CC-18 "gemini-compat-encode" vector tag.
struct ChatCompletions {
    config: chatcompletions::Config,
    live: std::cell::RefCell<chatcompletions::Config>,
}

impl Converter for ChatCompletions {
    fn face(&self) -> &'static str {
        "chatcompletions"
    }

    fn set_vector_tags(&self, tags: &[String]) {
        let compat = tags.iter().any(|tag| tag == "gemini-compat-encode");
        let host = tags.iter().any(|tag| tag == "host-schema-validation");
        let mut cfg = self.config.clone();
        cfg.gemini_compat_output = compat;
        cfg.host_schema_validation = host;
        *self.live.borrow_mut() = cfg;
    }

    fn decode_request_wire(
        &self,
        wire: &str,
    ) -> Result<(oxa_ir::Request, Vec<oxa_ir::Loss>), String> {
        chatcompletions::decode_request_json(wire, &self.config).map_err(|err| err.to_string())
    }

    fn decode_response_wire(
        &self,
        wire: &str,
    ) -> Result<(oxa_ir::Response, Vec<oxa_ir::Loss>), String> {
        chatcompletions::decode_response_json(wire, &self.config).map_err(|err| err.to_string())
    }

    fn encode_request_ir(
        &self,
        request: &oxa_ir::Request,
    ) -> Result<(String, Vec<oxa_ir::Loss>), String> {
        let (wire, losses) = chatcompletions::encode_request(request, &self.live.borrow())
            .map_err(|err| err.to_string())?;
        let wire = serde_json::to_string(&wire).map_err(|err| err.to_string())?;
        Ok((wire, losses))
    }

    fn encode_response_ir(
        &self,
        response: &oxa_ir::Response,
    ) -> Result<(String, Vec<oxa_ir::Loss>), String> {
        let (wire, losses) = chatcompletions::encode_response(response, &self.live.borrow())
            .map_err(|err| err.to_string())?;
        let wire = serde_json::to_string(&wire).map_err(|err| err.to_string())?;
        Ok((wire, losses))
    }

    fn encode_response_ir_with_citations(
        &self,
        response: &oxa_ir::Response,
        citations: &[oxa_ir::WebCitation],
    ) -> Result<(String, Vec<oxa_ir::Loss>), String> {
        let (wire, losses) = chatcompletions::encode_response_with_citations(
            response,
            citations,
            &self.live.borrow(),
        )
        .map_err(|err| err.to_string())?;
        let wire = serde_json::to_string(&wire).map_err(|err| err.to_string())?;
        Ok((wire, losses))
    }

    fn encode_request_ir_strict(
        &self,
        request: &oxa_ir::Request,
        fallback_name: &str,
    ) -> Result<oxa_vectest::StrictEncode, String> {
        strict_document(chatcompletions::encode_request_json_strict_schema(
            request,
            &self.live.borrow(),
            fallback_name,
        ))
    }
}

fn assert_cross(source: &dyn Converter, target: &dyn Converter, expected: usize) {
    let manifest_dir = Path::new(env!("CARGO_MANIFEST_DIR"));
    match run_cross_in(manifest_dir, source, target) {
        Ok(Outcome::Skipped) => panic!(
            "cross vectors unexpectedly skipped; integration tests must locate the monorepo vectors"
        ),
        Ok(Outcome::Ran(report)) => {
            assert_eq!(
                report.executed,
                expected,
                "unexpected cross vector count for {} -> {}",
                source.face(),
                target.face()
            );
            assert!(
                report.failures.is_empty(),
                "cross vector failures for {} -> {}:\n{:#?}",
                source.face(),
                target.face(),
                report.failures
            );
        }
        Err(err) => panic!(
            "cross vector harness error for {} -> {}: {err}",
            source.face(),
            target.face()
        ),
    }
}

#[test]
fn typed_non_function_strict_is_rejected_by_encoders() {
    let mut req: oxa_ir::Request = oxa_ir::from_json(r#"{"specVersion":"0.2.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}],"tools":[{"type":"custom","name":"x"}]}"#).unwrap();
    req.tools.as_mut().unwrap()[0].strict = Some(false);
    assert!(oxa_ir::to_json(&req).is_err());
    assert!(anthropic::encode_request(&req, &anthropic::Config::default()).is_err());
    assert!(chatcompletions::encode_request(&req, &chatcompletions::Config::default()).is_err());
    assert!(responses::encode_request(&req, &responses::Config::default()).is_err());
}

#[test]
fn nonstream_cross_vectors() {
    let anthropic = Anthropic {
        config: anthropic::Config::default(),
        host: std::cell::Cell::new(false),
    };
    let chatcompletions = ChatCompletions {
        config: chatcompletions::Config::default(),
        live: std::cell::RefCell::new(chatcompletions::Config::default()),
    };
    let responses = Responses {
        config: responses::Config::default(),
        live: std::cell::RefCell::new(responses::Config::default()),
    };
    let jev = Jev {
        config: jev::Config::default(),
        host: std::cell::Cell::new(false),
    };

    assert_cross(&anthropic, &chatcompletions, 31);
    assert_cross(&anthropic, &responses, 29);
    assert_cross(&anthropic, &anthropic, 14);
    assert_cross(&chatcompletions, &anthropic, 17);
    assert_cross(&chatcompletions, &responses, 14);
    assert_cross(&chatcompletions, &jev, 1);
    assert_cross(&responses, &anthropic, 31);
    assert_cross(&responses, &chatcompletions, 26);
    assert_cross(&responses, &responses, 19);
    assert_cross(&responses, &jev, 1);
    assert_cross(&jev, &anthropic, 1);
    assert_cross(&jev, &chatcompletions, 1);
    assert_cross(&jev, &responses, 1);

    let gemini = Gemini {
        config: gemini::Config::default(),
        host: std::cell::Cell::new(false),
    };
    assert_cross(&gemini, &chatcompletions, 8);
    assert_cross(&chatcompletions, &gemini, 7);
    assert_cross(&gemini, &responses, 7);
    assert_cross(&responses, &gemini, 8);
    assert_cross(&gemini, &anthropic, 6);
    assert_cross(&anthropic, &gemini, 9);
    assert_cross(&gemini, &jev, 1);
    assert_cross(&jev, &gemini, 1);
    assert_cross(&gemini, &gemini, 4);

    let interactions = Interactions {
        config: gemini::Config::default(),
        live: std::cell::RefCell::new(gemini::Config::default()),
    };
    assert_cross(&interactions, &chatcompletions, 10);
    assert_cross(&chatcompletions, &interactions, 5);
    assert_cross(&interactions, &anthropic, 8);
    assert_cross(&anthropic, &interactions, 11);
    assert_cross(&interactions, &responses, 7);
    assert_cross(&responses, &interactions, 9);
    assert_cross(&interactions, &gemini, 8);
    assert_cross(&gemini, &interactions, 8);
}

struct Interactions {
    config: gemini::Config,
    live: std::cell::RefCell<gemini::Config>,
}

impl Converter for Interactions {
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
        gemini::interactions::decode_request_json(wire, &self.live.borrow())
            .map_err(|err| err.to_string())
    }

    fn decode_response_wire(
        &self,
        wire: &str,
    ) -> Result<(oxa_ir::Response, Vec<oxa_ir::Loss>), String> {
        gemini::interactions::decode_response_json(wire, &self.live.borrow())
            .map_err(|err| err.to_string())
    }

    fn encode_request_ir(
        &self,
        request: &oxa_ir::Request,
    ) -> Result<(String, Vec<oxa_ir::Loss>), String> {
        gemini::interactions::encode_request_json(request, &self.live.borrow())
            .map_err(|err| err.to_string())
    }

    fn encode_request_ir_strict(
        &self,
        request: &oxa_ir::Request,
        _fallback_name: &str,
    ) -> Result<oxa_vectest::StrictEncode, String> {
        strict_document(gemini::interactions::encode_request_json_strict_schema(
            request,
            &self.live.borrow(),
        ))
    }

    fn encode_response_ir(
        &self,
        response: &oxa_ir::Response,
    ) -> Result<(String, Vec<oxa_ir::Loss>), String> {
        gemini::interactions::encode_response_json(response, &self.live.borrow())
            .map_err(|err| err.to_string())
    }
}
