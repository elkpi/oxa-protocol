//! The nonstream vector runner: the face-implementation surface and the
//! per-vector execution of `to-ir` / `from-ir` conversions.

use std::path::Path;

use oxa_ir::{Loss, Request, Response, WebCitation};
use serde_json::Value;

use crate::compare::{compare_json, compare_losses};
use crate::load::{LossRecord, Vector, find_repo_root, load_vectors};

/// The face-implementation surface the harness drives. The four methods
/// correspond exactly to the four conversion directions of a spoke:
/// `decode_*_wire` take face wire JSON and return an IR value plus losses
/// (face → IR); `encode_*_ir` take an IR value and return rendered face wire
/// JSON plus losses (IR → face). All comparisons are structural JSON
/// comparisons; there is no struct-equality shortcut, which serde skip
/// attributes would make fragile.
pub trait Converter {
    /// The vectors/ directory name of the face ("chatcompletions",
    /// "responses", "anthropic").
    fn face(&self) -> &'static str;
    fn decode_request_wire(&self, wire: &str) -> Result<(Request, Vec<Loss>), String>;
    fn decode_response_wire(&self, wire: &str) -> Result<(Response, Vec<Loss>), String>;
    fn encode_request_ir(&self, req: &Request) -> Result<(String, Vec<Loss>), String>;
    fn encode_response_ir(&self, resp: &Response) -> Result<(String, Vec<Loss>), String>;
    /// Explicit response decode entry carrying the non-document WebCitation
    /// companion (spec/18 N-GM-63–65); the default has no companion.
    fn decode_response_wire_with_citations(
        &self,
        wire: &str,
    ) -> Result<(Response, Vec<WebCitation>, Vec<Loss>), String> {
        let (response, losses) = self.decode_response_wire(wire)?;
        Ok((response, Vec::new(), losses))
    }
    /// Explicit response encode entry consuming the non-document WebCitation
    /// companion (spec/11 N-R-25, spec/10 N-CC-19); the default ignores the
    /// companion.
    fn encode_response_ir_with_citations(
        &self,
        resp: &Response,
        _citations: &[WebCitation],
    ) -> Result<(String, Vec<Loss>), String> {
        self.encode_response_ir(resp)
    }
    /// The face's strict-schema request encoder (spec/24 N-SC-2). `fallback_name`
    /// is the caller-supplied name of an anonymous response format, or empty.
    /// A refusal is [`StrictEncode::Refused`]: no document, only refusal losses.
    /// The default reports that this adapter has no strict encoder; the harness
    /// must not fall back to [`Self::encode_request_ir`].
    fn encode_request_ir_strict(
        &self,
        _req: &Request,
        _fallback_name: &str,
    ) -> Result<StrictEncode, String> {
        Err(format!(
            "face {:?} adapter has no strict-schema encoder",
            self.face()
        ))
    }
    /// Optional per-vector tags so adapters can toggle per-vector options
    /// (e.g. the N-CC-18 "gemini-compat-encode" tag). Defaults to a no-op.
    /// Takes `&mut self` via interior mutability when the adapter is shared.
    fn set_vector_tags(&self, _tags: &[String]) {}
}

/// Outcome of one strict-schema request encode (spec/24 N-SC-2).
#[derive(Clone, Debug, PartialEq)]
pub enum StrictEncode {
    /// The request was written. The string is face wire JSON.
    Document(String, Vec<Loss>),
    /// The request was refused. There is no document.
    Refused(Vec<Loss>),
}

const TAG_STRICT_SCHEMA: &str = "strict-schema";
const TAG_SCHEMA_FALLBACK_NAME: &str = "schema-fallback-name:";

pub(crate) fn schema_fallback_name(tags: &[String]) -> &str {
    tags.iter()
        .find_map(|tag| tag.strip_prefix(TAG_SCHEMA_FALLBACK_NAME))
        .unwrap_or("")
}

pub(crate) fn is_strict_schema(vector: &crate::load::Vector) -> bool {
    vector.tags.iter().any(|tag| tag == TAG_STRICT_SCHEMA)
}

/// Per-vector failure record: the vector name and the failure message. These
/// mirror Go's per-subtest `t.Errorf`/`t.Fatalf` outcomes.
#[derive(Debug, Default)]
pub struct Report {
    pub executed: usize,
    pub failures: Vec<(String, String)>,
}

/// Run outcome: `Skipped` mirrors Go's `t.Skip` in dependency mode (no repo
/// root found).
#[derive(Debug)]
pub enum Outcome {
    Skipped,
    Ran(Report),
}

/// Executes every nonstream golden vector of the converter's face, locating
/// the repo root from the current working directory. Inside the monorepo it
/// must find at least one vector.
pub fn run(conv: &dyn Converter) -> Result<Outcome, String> {
    run_in(Path::new("."), conv)
}

/// [`run`] with an explicit starting directory for the repo-root walk.
pub fn run_in(dir: &Path, conv: &dyn Converter) -> Result<Outcome, String> {
    let Some(root) = find_repo_root(dir) else {
        return Ok(Outcome::Skipped);
    };
    let vectors = load_vectors(&root, conv.face(), "nonstream")?;
    if vectors.is_empty() {
        return Err(format!(
            "no nonstream vectors found for face {}; the harness must execute at least one",
            conv.face()
        ));
    }
    let mut report = Report::default();
    for vector in &vectors {
        conv.set_vector_tags(&vector.tags);
        match vector.conversion.as_str() {
            "to-ir" => run_to_ir(conv, vector, &mut report),
            "from-ir" => run_from_ir(conv, vector, &mut report),
            other => report
                .failures
                .push((vector.name.clone(), format!("unknown conversion {other:?}"))),
        }
    }
    // Do not leave the last vector's per-vector options on the adapter.
    conv.set_vector_tags(&[]);
    report.executed = vectors.len();
    Ok(Outcome::Ran(report))
}

fn run_to_ir(conv: &dyn Converter, vector: &Vector, report: &mut Report) {
    let Some(expected) = vector.expected_ir.as_ref() else {
        report.failures.push((
            vector.name.clone(),
            "to-ir vector is missing expected_ir".to_string(),
        ));
        return;
    };
    let outcome: Result<(Value, Vec<Loss>), String> = (|| {
        let input = vector.input_text();
        let (doc, losses) = if vector.is_request() {
            let (req, losses) = conv.decode_request_wire(&input)?;
            (
                oxa_ir::to_json(&req).map_err(|err| err.to_string())?,
                losses,
            )
        } else {
            let (resp, losses) = conv.decode_response_wire(&input)?;
            (
                oxa_ir::to_json(&resp).map_err(|err| err.to_string())?,
                losses,
            )
        };
        let doc: Value = serde_json::from_str(&doc).map_err(|err| err.to_string())?;
        Ok((doc, losses))
    })();
    match outcome {
        Ok((doc, losses)) => {
            if let Err(err) = compare_json(expected, &doc) {
                report
                    .failures
                    .push((vector.name.clone(), format!("expected_ir mismatch: {err}")));
            }
            compare_reported_losses(vector, &losses, report);
        }
        Err(err) => report
            .failures
            .push((vector.name.clone(), format!("decode failed: {err}"))),
    }
}

fn run_from_ir(conv: &dyn Converter, vector: &Vector, report: &mut Report) {
    if vector.is_request() && is_strict_schema(vector) {
        run_strict_from_ir(conv, vector, report);
        return;
    }
    if vector.expected_omitted {
        report.failures.push((
            vector.name.clone(),
            format!("expected_omitted needs the {TAG_STRICT_SCHEMA:?} tag on a request vector"),
        ));
        return;
    }
    let Some(expected) = vector.expected_output.as_ref() else {
        report.failures.push((
            vector.name.clone(),
            "from-ir vector is missing expected_output".to_string(),
        ));
        return;
    };
    let outcome: Result<(Value, Vec<Loss>), String> = (|| {
        let (out, losses) = if vector.is_request() {
            let req: Request =
                oxa_ir::from_json(&json_text(&vector.input)).map_err(|err| err.to_string())?;
            conv.encode_request_ir(&req)?
        } else {
            let resp: Response =
                oxa_ir::from_json(&json_text(&vector.input)).map_err(|err| err.to_string())?;
            conv.encode_response_ir(&resp)?
        };
        let out: Value = serde_json::from_str(&out).map_err(|err| err.to_string())?;
        Ok((out, losses))
    })();
    match outcome {
        Ok((out, losses)) => {
            if let Err(err) = compare_json(expected, &out) {
                report.failures.push((
                    vector.name.clone(),
                    format!("expected_output mismatch: {err}"),
                ));
            }
            compare_reported_losses(vector, &losses, report);
        }
        Err(err) => report
            .failures
            .push((vector.name.clone(), format!("encode failed: {err}"))),
    }
}

fn run_strict_from_ir(conv: &dyn Converter, vector: &Vector, report: &mut Report) {
    let outcome = (|| {
        let req: Request =
            oxa_ir::from_json(&json_text(&vector.input)).map_err(|err| err.to_string())?;
        conv.encode_request_ir_strict(&req, schema_fallback_name(&vector.tags))
    })();
    finish_strict(vector, outcome, Vec::new(), report);
}

pub(crate) fn finish_strict(
    vector: &Vector,
    outcome: Result<StrictEncode, String>,
    prefix: Vec<Loss>,
    report: &mut Report,
) {
    match outcome {
        Ok(StrictEncode::Refused(losses)) => {
            if !vector.expected_omitted {
                report.failures.push((
                    vector.name.clone(),
                    "unexpected refusal: the conversion returned no output document".to_string(),
                ));
            }
            compare_reported_losses(vector, &[prefix, losses].concat(), report);
        }
        Ok(StrictEncode::Document(out, losses)) => {
            if vector.expected_omitted {
                report.failures.push((
                    vector.name.clone(),
                    format!("expected no output document, got {out}"),
                ));
                compare_reported_losses(vector, &[prefix, losses].concat(), report);
                return;
            }
            let Some(expected) = vector.expected_output.as_ref() else {
                report.failures.push((
                    vector.name.clone(),
                    "from-ir vector is missing expected_output".to_string(),
                ));
                return;
            };
            match serde_json::from_str::<Value>(&out) {
                Ok(out) => {
                    if let Err(err) = compare_json(expected, &out) {
                        report.failures.push((
                            vector.name.clone(),
                            format!("expected_output mismatch: {err}"),
                        ));
                    }
                }
                Err(err) => report.failures.push((
                    vector.name.clone(),
                    format!("strict encode returned invalid JSON: {err}"),
                )),
            }
            compare_reported_losses(vector, &[prefix, losses].concat(), report);
        }
        Err(err) => report
            .failures
            .push((vector.name.clone(), format!("strict encode failed: {err}"))),
    }
}

pub(crate) fn compare_reported_losses(vector: &Vector, losses: &[Loss], report: &mut Report) {
    let reported: Vec<LossRecord> = losses.iter().map(LossRecord::from).collect();
    if let Err(err) = compare_losses(&vector.expected_losses, &reported) {
        report
            .failures
            .push((vector.name.clone(), format!("losses mismatch: {err}")));
    }
}

pub(crate) fn json_text(value: &Value) -> String {
    serde_json::to_string(value).expect("vector JSON re-serialization cannot fail")
}
