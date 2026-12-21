//! Runs the shared Gemini golden vectors through the Rust face via the
//! oxa-vectest harness (vectors/README.md comparison rules).

use std::path::Path;

use oxa_gemini::{Config, StreamDecoder, StreamEncoder};

struct VectorConverter {
    config: Config,
}

impl oxa_vectest::Converter for VectorConverter {
    fn face(&self) -> &'static str {
        "gemini"
    }

    fn decode_request_wire(
        &self,
        wire: &str,
    ) -> Result<(oxa_ir::Request, Vec<oxa_ir::Loss>), String> {
        oxa_gemini::decode_request_json(wire, &self.config).map_err(|err| err.to_string())
    }

    fn decode_response_wire(
        &self,
        wire: &str,
    ) -> Result<(oxa_ir::Response, Vec<oxa_ir::Loss>), String> {
        oxa_gemini::decode_response_json(wire, &self.config).map_err(|err| err.to_string())
    }

    fn encode_request_ir(
        &self,
        request: &oxa_ir::Request,
    ) -> Result<(String, Vec<oxa_ir::Loss>), String> {
        oxa_gemini::encode_request_json(request, &self.config).map_err(|err| err.to_string())
    }

    fn encode_request_ir_strict(
        &self,
        request: &oxa_ir::Request,
        fallback_name: &str,
    ) -> Result<oxa_vectest::StrictEncode, String> {
        match oxa_gemini::encode_request_json_strict_schema(request, &self.config, fallback_name)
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
        oxa_gemini::encode_response_json(response, &self.config).map_err(|err| err.to_string())
    }
}

#[test]
fn vectors() {
    let manifest_dir = Path::new(env!("CARGO_MANIFEST_DIR"));
    match oxa_vectest::run_in(
        manifest_dir,
        &VectorConverter {
            config: Config::default(),
        },
    ) {
        Ok(oxa_vectest::Outcome::Skipped) => panic!(
            "nonstream vectors unexpectedly skipped; integration tests must locate the monorepo vectors"
        ),
        Ok(oxa_vectest::Outcome::Ran(report)) => {
            assert!(report.executed > 0, "nonstream vectors must execute");
            assert!(
                report.failures.is_empty(),
                "vector failures:\n{:#?}",
                report.failures
            );
        }
        Err(err) => panic!("vectest harness error: {err}"),
    }
}

struct StreamVectorConverter {
    config: Config,
    decoder: StreamDecoder,
    encoder: StreamEncoder,
    citations: bool,
}

impl StreamVectorConverter {
    fn new(config: Config) -> Self {
        StreamVectorConverter {
            decoder: StreamDecoder::new(&config),
            encoder: StreamEncoder::new(&config),
            config,
            citations: false,
        }
    }
}

impl oxa_vectest::StreamConverter for StreamVectorConverter {
    fn face(&self) -> &'static str {
        "gemini"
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

    fn decoder_citations(&self) -> Vec<oxa_ir::WebCitation> {
        self.decoder.citations()
    }

    fn set_vector_tags(&mut self, tags: &[String]) {
        self.citations = tags.iter().any(|tag| tag == "grounding-citations");
    }

    fn apply_ir_event(
        &mut self,
        event: &oxa_ir::Event,
    ) -> Result<(Vec<serde_json::Value>, Vec<oxa_ir::Loss>), String> {
        let (chunks, losses) = self.encoder.apply(event).map_err(|err| err.to_string())?;
        let values = chunks
            .into_iter()
            .map(|chunk| serde_json::to_value(chunk).map_err(|err| err.to_string()))
            .collect::<Result<Vec<_>, _>>()?;
        Ok((values, losses))
    }

    fn reset_stream_vector(&mut self) {
        self.decoder = if self.citations {
            StreamDecoder::new(&self.config).with_citations()
        } else {
            StreamDecoder::new(&self.config)
        };
        self.encoder = StreamEncoder::new(&self.config);
    }
}

#[test]
fn stream_vectors() {
    let manifest_dir = Path::new(env!("CARGO_MANIFEST_DIR"));
    let mut conv = StreamVectorConverter::new(Config::default());
    match oxa_vectest::run_stream_in(manifest_dir, &mut conv) {
        Ok(oxa_vectest::Outcome::Skipped) => panic!(
            "stream vectors unexpectedly skipped; integration tests must locate the monorepo vectors"
        ),
        Ok(oxa_vectest::Outcome::Ran(report)) => {
            assert!(report.executed > 0, "stream vectors must execute");
            assert!(
                report.failures.is_empty(),
                "stream vector failures:\n{:#?}",
                report.failures
            );
        }
        Err(err) => panic!("vectest harness error: {err}"),
    }
}
