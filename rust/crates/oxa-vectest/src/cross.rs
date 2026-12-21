//! The cross-protocol vector runner (spec/02 §6): each vector composes
//! source decode → IR → target encode; losses concatenate in that order and
//! compare as an unordered set.

use std::path::Path;

use crate::compare::compare_json;
use crate::load::{Vector, find_repo_root, load_vectors};
use crate::run::{
    Converter, Outcome, Report, compare_reported_losses, finish_strict, is_strict_schema,
    schema_fallback_name,
};
use crate::stream::{StreamConverter, native_events, stream_from_ir, stream_to_ir_text};

fn v_target_protocol_gcc(vector: &Vector) -> bool {
    vector.target.protocol == "chatcompletions"
        && vector.tags.iter().any(|tag| tag == "gemini-compat-encode")
}

/// Executes every nonstream cross-protocol vector whose source and target
/// endpoints match the two converters' `face()` protocol names, locating the
/// repo root from the current working directory. A matched pair with no
/// vectors fails.
pub fn run_cross(source: &dyn Converter, target: &dyn Converter) -> Result<Outcome, String> {
    run_cross_in(Path::new("."), source, target)
}

/// [`run_cross`] with an explicit starting directory for the repo-root walk.
pub fn run_cross_in(
    dir: &Path,
    source: &dyn Converter,
    target: &dyn Converter,
) -> Result<Outcome, String> {
    let Some(root) = find_repo_root(dir) else {
        return Ok(Outcome::Skipped);
    };
    let vectors = load_vectors(&root, "cross", "nonstream")?;
    let matched = cross_vectors_for(source, target, &vectors);
    if matched.is_empty() {
        return Err(format!(
            "no cross vectors found for pair {} -> {}",
            source.face(),
            target.face()
        ));
    }
    let executed = matched.len();
    let mut report = Report::default();
    for vector in &matched {
        // A vector's tags carry its decode and encode options: each adapter
        // turns on the options it recognizes and ignores the rest.
        source.set_vector_tags(&vector.tags);
        target.set_vector_tags(&vector.tags);
        run_cross_vector(source, target, vector, &mut report);
        source.set_vector_tags(&[]);
        target.set_vector_tags(&[]);
    }
    source.set_vector_tags(&[]);
    target.set_vector_tags(&[]);
    report.executed = executed;
    Ok(Outcome::Ran(report))
}

/// Selects the vectors whose endpoints match the pair.
pub fn cross_vectors_for<'a>(
    source: &dyn Converter,
    target: &dyn Converter,
    vectors: &'a [Vector],
) -> Vec<&'a Vector> {
    vectors
        .iter()
        .filter(|vector| {
            vector.source.protocol == source.face() && vector.target.protocol == target.face()
        })
        .collect()
}

fn run_cross_vector(
    source: &dyn Converter,
    target: &dyn Converter,
    vector: &Vector,
    report: &mut Report,
) {
    if vector.conversion != "protocol-to-protocol" {
        report.failures.push((
            vector.name.clone(),
            format!(
                "cross vector has conversion {:?}, want protocol-to-protocol",
                vector.conversion
            ),
        ));
        return;
    }
    if vector.is_request() && is_strict_schema(vector) {
        let outcome: Result<(crate::run::StrictEncode, Vec<oxa_ir::Loss>), String> = (|| {
            let (req, decode_losses) = source.decode_request_wire(&vector.input_text())?;
            let encoded =
                target.encode_request_ir_strict(&req, schema_fallback_name(&vector.tags))?;
            Ok((encoded, decode_losses))
        })();
        match outcome {
            Ok((encoded, decode_losses)) => {
                finish_strict(vector, Ok(encoded), decode_losses, report);
            }
            Err(err) => report
                .failures
                .push((vector.name.clone(), format!("strict encode failed: {err}"))),
        }
        return;
    }
    if vector.expected_omitted {
        report.failures.push((
            vector.name.clone(),
            "expected_omitted needs the \"strict-schema\" tag on a request vector".to_string(),
        ));
        return;
    }
    let Some(expected) = vector.expected_output.as_ref() else {
        report.failures.push((
            vector.name.clone(),
            "cross vector is missing expected_output".to_string(),
        ));
        return;
    };
    let outcome: Result<(serde_json::Value, Vec<oxa_ir::Loss>), String> = (|| {
        let input = vector.input_text();
        let tagged = vector.tags.iter().any(|tag| tag == "grounding-citations");
        let (out, losses) = if vector.is_request() {
            let (req, decode_losses) = source.decode_request_wire(&input)?;
            let (out, encode_losses) = target.encode_request_ir(&req)?;
            (out, [decode_losses, encode_losses].concat())
        } else if tagged {
            let (resp, citations, decode_losses) =
                source.decode_response_wire_with_citations(&input)?;
            let (out, encode_losses) =
                target.encode_response_ir_with_citations(&resp, &citations)?;
            (out, [decode_losses, encode_losses].concat())
        } else {
            let (resp, decode_losses) = source.decode_response_wire(&input)?;
            let (out, encode_losses) = target.encode_response_ir(&resp)?;
            (out, [decode_losses, encode_losses].concat())
        };
        let out: serde_json::Value = serde_json::from_str(&out).map_err(|err| err.to_string())?;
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
        Err(err) => report.failures.push((
            vector.name.clone(),
            format!("cross conversion failed: {err}"),
        )),
    }
}

/// Executes every cross-stream vector whose source and target endpoints
/// match the two stream converters' `face()` protocol names, locating the
/// repo root from the current working directory. A matched pair with no
/// vectors fails the run.
pub fn run_cross_stream(
    source: &mut dyn StreamConverter,
    target: &mut dyn StreamConverter,
) -> Result<Outcome, String> {
    run_cross_stream_in(Path::new("."), source, target)
}

/// [`run_cross_stream`] with an explicit starting directory for the
/// repo-root walk.
pub fn run_cross_stream_in(
    dir: &Path,
    source: &mut dyn StreamConverter,
    target: &mut dyn StreamConverter,
) -> Result<Outcome, String> {
    let Some(root) = find_repo_root(dir) else {
        return Ok(Outcome::Skipped);
    };
    let vectors = load_vectors(&root, "cross", "stream")?;
    let matched: Vec<&Vector> = vectors
        .iter()
        .filter(|v| {
            v.conversion == "protocol-to-protocol"
                && v.source.protocol == source.face()
                && v.target.protocol == target.face()
        })
        .collect();
    if matched.is_empty() {
        return Err(format!(
            "no cross stream vectors found for pair {} -> {}",
            source.face(),
            target.face()
        ));
    }
    let mut report = Report::default();
    for vector in &matched {
        if v_target_protocol_gcc(vector) {
            target.set_vector_tags(&["gemini-compat-encode".to_string()]);
        } else {
            target.set_vector_tags(&[]);
        }
        source.set_vector_tags(&vector.tags);
        source.reset_stream_vector();
        target.reset_stream_vector();
        let Some(expected) = vector.expected_output.as_ref() else {
            report.failures.push((
                vector.name.clone(),
                "cross stream vector is missing expected_output".to_string(),
            ));
            continue;
        };
        if let Err(err) = native_events(expected) {
            report.failures.push((
                vector.name.clone(),
                format!("expected_output events envelope: {err}"),
            ));
            continue;
        }
        let outcome = (|| -> Result<(serde_json::Value, Vec<oxa_ir::Loss>), String> {
            let (ir_doc, decode_losses) = stream_to_ir_text(source, &vector.input_text())?;
            // Decoder output must satisfy the strict INV-5/INV-6 grammar on
            // its own: the target encoder may legally synthesize fragments,
            // so a successful encode must never mask an illegal decoder
            // stream (vectors/README stream self-consistency assertions).
            let stream: oxa_ir::EventStream = oxa_ir::from_json(&crate::run::json_text(&ir_doc))
                .map_err(|err| format!("re-parse IR event stream: {err}"))?;
            oxa_ir::validate_event_stream(&stream)
                .map_err(|v| format!("decoder output violates stream invariants: {v:?}"))?;
            let (native, encode_losses) = stream_from_ir(target, &ir_doc)?;
            Ok((
                native,
                decode_losses.into_iter().chain(encode_losses).collect(),
            ))
        })();
        match outcome {
            Ok((out, losses)) => {
                if let Err(err) = compare_json(expected, &out) {
                    report.failures.push((
                        vector.name.clone(),
                        format!("expected_output mismatch: {err}"),
                    ));
                }
                compare_reported_losses(vector, &losses, &mut report);
            }
            Err(err) => report.failures.push((
                vector.name.clone(),
                format!("cross stream conversion failed: {err}"),
            )),
        }
    }
    // Do not leave the last vector's per-vector options on either adapter.
    source.set_vector_tags(&[]);
    target.set_vector_tags(&[]);
    source.reset_stream_vector();
    target.reset_stream_vector();
    report.executed = matched.len();
    Ok(Outcome::Ran(report))
}
