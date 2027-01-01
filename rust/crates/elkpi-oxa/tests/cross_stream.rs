//! Runs the cross-stream golden vectors (vectors/cross/stream/) through all
//! nine ordered face pairs of the Rust implementations (spec/21 §9).

use std::path::Path;

/// Face-generic stream adapter over one face's decoder/encoder pair; mirrors
/// the per-crate `StreamVectorConverter` adapters in the face test suites.
/// N-CC-18: only the chatcompletions adapter carries the flag; for other
/// faces this is a no-op. `is_cc` must be a plain `true`/`false` token so the
/// macro can dispatch on it (captured fragments cannot match tokens).
macro_rules! gemini_compat_reset {
    ($adapter:ident, true) => {{
        $adapter.config.gemini_compat_output = $adapter.gemini_compat;
        $adapter.decoder = oxa_chatcompletions::StreamDecoder::new(&$adapter.config);
        $adapter.encoder = oxa_chatcompletions::StreamEncoder::new(&$adapter.config);
    }};
    ($adapter:ident, false) => {
        let _ = &$adapter;
    };
}

macro_rules! stream_converter {
    ($name:ident, $face:literal, $crate_:ident) => {
        stream_converter!($name, $face, $crate_, false);
    };
    ($name:ident, $face:literal, $crate_:ident, $is_cc:tt) => {
        struct $name {
            config: $crate_::Config,
            decoder: $crate_::StreamDecoder,
            encoder: $crate_::StreamEncoder,
            gemini_compat: bool,
        }

        impl $name {
            fn new() -> Self {
                let config = $crate_::Config::default();
                let decoder = $crate_::StreamDecoder::new(&config);
                let encoder = $crate_::StreamEncoder::new(&config);
                $name {
                    config,
                    decoder,
                    encoder,
                    gemini_compat: false,
                }
            }
        }

        impl oxa_vectest::StreamConverter for $name {
            fn face(&self) -> &'static str {
                $face
            }

            fn set_vector_tags(&mut self, tags: &[String]) {
                // N-CC-18: only the chatcompletions face has a gemini-compat
                // encode option; other faces ignore the tag. The flag is stored
                // here and applied by reset_stream_vector through the
                // gemini_compat_reset! invocation below.
                self.gemini_compat = tags.iter().any(|tag| tag == "gemini-compat-encode");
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
                let (events, losses) = self.encoder.apply(event).map_err(|err| err.to_string())?;
                let values = events
                    .into_iter()
                    .map(|e| serde_json::to_value(e).map_err(|err| err.to_string()))
                    .collect::<Result<Vec<_>, _>>()?;
                Ok((values, losses))
            }

            fn reset_stream_vector(&mut self) {
                gemini_compat_reset!(self, $is_cc);
                self.decoder = $crate_::StreamDecoder::new(&self.config);
                self.encoder = $crate_::StreamEncoder::new(&self.config);
            }
        }
    };
}

stream_converter!(Anthropic, "anthropic", oxa_anthropic);
stream_converter!(
    ChatCompletions,
    "chatcompletions",
    oxa_chatcompletions,
    true
);
stream_converter!(Gemini, "gemini", oxa_gemini);
stream_converter!(Responses, "responses", oxa_responses);

#[derive(Default)]
struct Interactions {
    decoder: oxa_gemini::interactions::StreamDecoder,
    encoder: oxa_gemini::interactions::StreamEncoder,
}

impl oxa_vectest::StreamConverter for Interactions {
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
        *self = Self::default();
    }
}

fn assert_cross_stream(
    manifest_dir: &Path,
    source: &mut dyn oxa_vectest::StreamConverter,
    target: &mut dyn oxa_vectest::StreamConverter,
    expected: usize,
) {
    match oxa_vectest::run_cross_stream_in(manifest_dir, source, target) {
        Ok(oxa_vectest::Outcome::Skipped) => panic!(
            "cross stream vectors unexpectedly skipped; integration tests must locate the monorepo vectors"
        ),
        Ok(oxa_vectest::Outcome::Ran(report)) => {
            assert_eq!(
                report.executed,
                expected,
                "unexpected cross stream vector count for {} -> {}",
                source.face(),
                target.face()
            );
            assert!(
                report.failures.is_empty(),
                "cross stream vector failures for {} -> {}:\n{:#?}",
                source.face(),
                target.face(),
                report.failures
            );
        }
        Err(err) => panic!(
            "cross stream harness error for {} -> {}: {err}",
            source.face(),
            target.face()
        ),
    }
}

#[test]
fn cross_stream_vectors() {
    let manifest_dir = Path::new(env!("CARGO_MANIFEST_DIR"));

    // Pair counts across the twelve vectors: one multi-delta-text vector per
    // ordered pair, plus two focused Chat Completions -> Anthropic vectors
    // (interleaved tool-argument fragments, usage-only terminal).
    {
        let mut source = ChatCompletions::new();
        let mut target = Anthropic::new();
        assert_cross_stream(manifest_dir, &mut source, &mut target, 2);
    }

    let mut source = ChatCompletions::new();
    let mut target = ChatCompletions::new();
    assert_cross_stream(manifest_dir, &mut source, &mut target, 1);

    let mut source = ChatCompletions::new();
    let mut target = Responses::new();
    assert_cross_stream(manifest_dir, &mut source, &mut target, 1);

    let mut source = Anthropic::new();
    let mut target = ChatCompletions::new();
    assert_cross_stream(manifest_dir, &mut source, &mut target, 1);

    let mut source = Anthropic::new();
    let mut target = Anthropic::new();
    assert_cross_stream(manifest_dir, &mut source, &mut target, 1);

    let mut source = Anthropic::new();
    let mut target = Responses::new();
    assert_cross_stream(manifest_dir, &mut source, &mut target, 2);

    let mut source = Responses::new();
    let mut target = ChatCompletions::new();
    assert_cross_stream(manifest_dir, &mut source, &mut target, 4);

    let mut source = Responses::new();
    let mut target = Anthropic::new();
    assert_cross_stream(manifest_dir, &mut source, &mut target, 4);

    let mut source = Responses::new();
    let mut target = Responses::new();
    assert_cross_stream(manifest_dir, &mut source, &mut target, 1);

    // Gemini cross-stream coverage: text, tool arguments, and thinking in
    // both directions of each face pair.
    for (source, target, expected) in [
        ("gemini", "chatcompletions", 3),
        ("chatcompletions", "gemini", 3),
        ("gemini", "responses", 3),
        ("responses", "gemini", 5),
        ("gemini", "anthropic", 3),
        ("anthropic", "gemini", 3),
    ] {
        let mut left: Box<dyn oxa_vectest::StreamConverter> = match source {
            "gemini" => Box::new(Gemini::new()),
            "chatcompletions" => Box::new(ChatCompletions::new()),
            "responses" => Box::new(Responses::new()),
            _ => Box::new(Anthropic::new()),
        };
        let mut right: Box<dyn oxa_vectest::StreamConverter> = match target {
            "gemini" => Box::new(Gemini::new()),
            "chatcompletions" => Box::new(ChatCompletions::new()),
            "responses" => Box::new(Responses::new()),
            _ => Box::new(Anthropic::new()),
        };
        assert_cross_stream(manifest_dir, left.as_mut(), right.as_mut(), expected);
    }
    for (face, inbound, outbound) in [
        ("chatcompletions", 1, 1),
        ("anthropic", 3, 1),
        ("responses", 3, 1),
        ("gemini", 2, 4),
    ] {
        let mut other: Box<dyn oxa_vectest::StreamConverter> = match face {
            "chatcompletions" => Box::new(ChatCompletions::new()),
            "anthropic" => Box::new(Anthropic::new()),
            "responses" => Box::new(Responses::new()),
            "gemini" => Box::new(Gemini::new()),
            _ => unreachable!(),
        };
        let mut interactions = Interactions::default();
        assert_cross_stream(manifest_dir, other.as_mut(), &mut interactions, inbound);
        assert_cross_stream(manifest_dir, &mut interactions, other.as_mut(), outbound);
    }
}

/// Regression: the target encoder must not mask an illegal decoder stream.
/// A decoder that emits a tool_use block whose input text never appears as
/// `input_json_delta` fragments violates the strict stream grammar even
/// though an encoder could synthesize the missing fragment; the runner must
/// report a stream-invariant failure instead of comparing outputs.
#[test]
fn cross_stream_rejects_illegal_decoder_output() {
    struct IllegalDecoder {
        encoder: oxa_anthropic::StreamEncoder,
        config: oxa_anthropic::Config,
        events: Vec<oxa_ir::Event>,
    }

    impl IllegalDecoder {
        fn new(events: Vec<oxa_ir::Event>) -> Self {
            let config = oxa_anthropic::Config::default();
            let encoder = oxa_anthropic::StreamEncoder::new(&config);
            IllegalDecoder {
                encoder,
                config,
                events,
            }
        }
    }

    impl oxa_vectest::StreamConverter for IllegalDecoder {
        fn face(&self) -> &'static str {
            "anthropic"
        }

        fn decode_native_event(&mut self, _event: &str) -> Result<Vec<oxa_ir::Event>, String> {
            Ok(self.events.clone())
        }

        fn flush_decoder(&mut self) -> Result<Vec<oxa_ir::Event>, String> {
            Ok(Vec::new())
        }

        fn decoder_losses(&self) -> Vec<oxa_ir::Loss> {
            Vec::new()
        }

        fn apply_ir_event(
            &mut self,
            event: &oxa_ir::Event,
        ) -> Result<(Vec<serde_json::Value>, Vec<oxa_ir::Loss>), String> {
            let (events, losses) = self.encoder.apply(event).map_err(|err| err.to_string())?;
            let values = events
                .into_iter()
                .map(|e| serde_json::to_value(e).map_err(|err| err.to_string()))
                .collect::<Result<Vec<_>, _>>()?;
            Ok((values, losses))
        }

        fn reset_stream_vector(&mut self) {
            self.encoder = oxa_anthropic::StreamEncoder::new(&self.config);
        }
    }

    let events = vec![
        oxa_ir::Event::MessageStart {
            id: "m".into(),
            model: "m".into(),
        },
        oxa_ir::Event::ContentBlockStart {
            index: 0,
            block: oxa_ir::Block::ToolUse {
                id: "t1".into(),
                name: "f".into(),
                input: "{}".into(),
                native: vec![],
                signature: None,
            },
        },
        oxa_ir::Event::ContentBlockStop { index: 0 },
        oxa_ir::Event::MessageDelta {
            stop_reason: oxa_ir::StopReason::ToolUse,
            stop_sequence: None,
            usage: oxa_ir::Usage::default(),
            resumption: None,
        },
        oxa_ir::Event::MessageDone {},
    ];

    let manifest_dir = Path::new(env!("CARGO_MANIFEST_DIR"));
    let mut source = IllegalDecoder::new(events);
    let mut target = Anthropic::new();
    match oxa_vectest::run_cross_stream_in(manifest_dir, &mut source, &mut target) {
        Ok(oxa_vectest::Outcome::Ran(report)) => {
            assert!(
                report
                    .failures
                    .iter()
                    .any(|(_, message)| message.contains("stream invariants")),
                "expected a stream-invariant failure, got: {:?}",
                report.failures
            );
        }
        other => panic!("expected a Ran outcome with failures, got: {other:?}"),
    }
}
