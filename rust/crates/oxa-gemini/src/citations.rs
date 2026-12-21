//! Gemini grounding/citation metadata parsing for the explicit WebCitation
//! companion (spec/18 N-GM-63–N-GM-65).

use std::collections::{BTreeMap, BTreeSet};

use oxa_ir::{Loss, LossReason, WebCitation};
use serde_json::{Map, Value};

use crate::error::Error;

const GROUNDING_SUPPORT_RANGE_DETAIL: &str =
    "Gemini grounding support segment has no verifiable text range";
const GROUNDING_CHUNK_INDEX_DETAIL: &str = "Gemini grounding chunk index is out of range";
const GROUNDING_CHUNK_DETAIL: &str = "Gemini grounding chunk is not a verifiable web citation";
const CITATION_SOURCE_URI_DETAIL: &str = "Gemini citation source has no verifiable web URI";
const CITATION_SOURCE_RANGE_DETAIL: &str = "Gemini citation source has no verifiable text range";

#[derive(Clone, Debug, Default)]
pub(crate) struct PendingCitationMetadata {
    pub grounding: Option<Value>,
    pub citation: Option<Value>,
}

pub(crate) struct CitationMetadataRef<'a> {
    pub grounding: Option<&'a Value>,
    pub citation: Option<&'a Value>,
}

pub(crate) struct CitationPart<'a> {
    pub block_index: i64,
    pub text: &'a str,
    pub is_text: bool,
}

#[derive(Default)]
struct CitationChunk {
    usable: bool,
    url: String,
    title: String,
}

struct CitationSupport {
    path: String,
    has_segment: bool,
    part_index: i64,
    has_start: bool,
    has_end: bool,
    start: i64,
    end: i64,
    has_text: bool,
    text: String,
    indices: Vec<i64>,
}

struct CitationSource {
    path: String,
    uri: String,
    has_uri: bool,
    title: String,
    has_title: bool,
    has_start: bool,
    has_end: bool,
    start: i64,
    end: i64,
}

/// Where a pending citation takes its native `url`/`title` from: a
/// grounding chunk (shared by many citations) or a citation source (moved
/// out once the citation is built).
enum CitationOrigin {
    Chunk(usize),
    Source(usize),
}

struct PendingCitation {
    part_index: usize,
    block_index: i64,
    origin: CitationOrigin,
    start_byte: i64,
    end_byte: i64,
}

fn err(what: &str, kind: &str) -> Error {
    Error::new(format!("gemini: {what} must be {kind}"))
}

fn object<'a>(value: Option<&'a Value>, what: &str) -> Result<&'a Map<String, Value>, Error> {
    value
        .and_then(Value::as_object)
        .ok_or_else(|| err(what, "an object"))
}

fn array<'a>(value: Option<&'a Value>, what: &str) -> Result<&'a Vec<Value>, Error> {
    value
        .and_then(Value::as_array)
        .ok_or_else(|| err(what, "an array"))
}

fn string(value: Option<&Value>, what: &str) -> Result<String, Error> {
    value
        .and_then(Value::as_str)
        .map(str::to_string)
        .ok_or_else(|| err(what, "a string"))
}

fn integer(value: Option<&Value>, what: &str) -> Result<i64, Error> {
    value
        .and_then(Value::as_i64)
        .ok_or_else(|| err(what, "an integer"))
}

fn unmapped_field(path: String, field: &str) -> Loss {
    Loss {
        path,
        field: field.to_string(),
        reason: LossReason::UnmappedField,
        detail: format!("Gemini candidate field {field} has no IR equivalent"),
    }
}

fn parse_chunk(
    fields: &Map<String, Value>,
    path: &str,
    losses: &mut Vec<Loss>,
) -> Result<CitationChunk, Error> {
    let mut chunk = CitationChunk::default();
    for (key, value) in fields {
        if key != "web" {
            losses.push(unmapped_field(format!("{path}.{key}"), key));
            continue;
        }
        let web = object(Some(value), &format!("{path}.web"))?;
        let mut has_uri = false;
        let mut uri = String::new();
        let mut title = String::new();
        for (web_key, web_value) in web {
            match web_key.as_str() {
                "uri" => {
                    uri = string(Some(web_value), &format!("{path}.web.uri"))?;
                    has_uri = true;
                }
                "title" => {
                    title = string(Some(web_value), &format!("{path}.web.title"))?;
                }
                _ => losses.push(unmapped_field(format!("{path}.web.{web_key}"), web_key)),
            }
        }
        if has_uri && !uri.is_empty() {
            chunk.usable = true;
            chunk.url = uri;
            chunk.title = title;
        }
    }
    Ok(chunk)
}

fn parse_support(
    fields: &Map<String, Value>,
    path: &str,
    losses: &mut Vec<Loss>,
) -> Result<CitationSupport, Error> {
    let mut support = CitationSupport {
        path: path.to_string(),
        has_segment: false,
        part_index: 0,
        has_start: false,
        has_end: false,
        start: 0,
        end: 0,
        has_text: false,
        text: String::new(),
        indices: Vec::new(),
    };
    for (key, value) in fields {
        match key.as_str() {
            "segment" => {
                let segment = object(Some(value), &format!("{path}.segment"))?;
                support.has_segment = true;
                for (segment_key, segment_value) in segment {
                    match segment_key.as_str() {
                        "partIndex" => {
                            support.part_index =
                                integer(Some(segment_value), &format!("{path}.segment.partIndex"))?;
                        }
                        "startIndex" => {
                            support.start = integer(
                                Some(segment_value),
                                &format!("{path}.segment.startIndex"),
                            )?;
                            support.has_start = true;
                        }
                        "endIndex" => {
                            support.end =
                                integer(Some(segment_value), &format!("{path}.segment.endIndex"))?;
                            support.has_end = true;
                        }
                        "text" => {
                            support.text =
                                string(Some(segment_value), &format!("{path}.segment.text"))?;
                            support.has_text = true;
                        }
                        _ => losses.push(unmapped_field(
                            format!("{path}.segment.{segment_key}"),
                            segment_key,
                        )),
                    }
                }
            }
            "groundingChunkIndices" => {
                let items = array(Some(value), &format!("{path}.groundingChunkIndices"))?;
                for item in items {
                    support.indices.push(integer(
                        Some(item),
                        &format!("{path}.groundingChunkIndices"),
                    )?);
                }
            }
            _ => losses.push(unmapped_field(format!("{path}.{key}"), key)),
        }
    }
    Ok(support)
}

fn parse_source(
    fields: &Map<String, Value>,
    path: &str,
    losses: &mut Vec<Loss>,
) -> Result<CitationSource, Error> {
    let mut source = CitationSource {
        path: path.to_string(),
        uri: String::new(),
        has_uri: false,
        title: String::new(),
        has_title: false,
        has_start: false,
        has_end: false,
        start: 0,
        end: 0,
    };
    for (key, value) in fields {
        match key.as_str() {
            "uri" => {
                source.uri = string(Some(value), &format!("{path}.uri"))?;
                source.has_uri = true;
            }
            "title" => {
                source.title = string(Some(value), &format!("{path}.title"))?;
                source.has_title = true;
            }
            "startIndex" => {
                source.start = integer(Some(value), &format!("{path}.startIndex"))?;
                source.has_start = true;
            }
            "endIndex" => {
                source.end = integer(Some(value), &format!("{path}.endIndex"))?;
                source.has_end = true;
            }
            _ => losses.push(unmapped_field(format!("{path}.{key}"), key)),
        }
    }
    Ok(source)
}

fn valid_utf8_range(text: &str, start: i64, end: i64) -> bool {
    if start < 0 || end <= start {
        return false;
    }
    let Ok(s) = usize::try_from(start) else {
        return false;
    };
    let Ok(e) = usize::try_from(end) else {
        return false;
    };
    let bytes = text.as_bytes();
    if e > bytes.len() {
        return false;
    }
    if s > 0 && (bytes[s] & 0xC0) == 0x80 {
        return false;
    }
    if e < bytes.len() && (bytes[e] & 0xC0) == 0x80 {
        return false;
    }
    true
}

pub(crate) fn extract_web_citations(
    docs: &[CitationMetadataRef<'_>],
    parts: &[CitationPart<'_>],
) -> Result<(Vec<WebCitation>, Vec<Loss>), Error> {
    let mut chunks: Vec<CitationChunk> = Vec::new();
    let mut supports: Vec<CitationSupport> = Vec::new();
    let mut sources: Vec<CitationSource> = Vec::new();
    let mut losses: Vec<Loss> = Vec::new();

    for doc in docs {
        if let Some(grounding) = doc.grounding {
            let fields = object(Some(grounding), "candidates[0].groundingMetadata")?;
            for (key, value) in fields {
                match key.as_str() {
                    "groundingChunks" => {
                        let items = array(
                            Some(value),
                            "candidates[0].groundingMetadata.groundingChunks",
                        )?;
                        for item in items {
                            let path = format!(
                                "candidates[0].groundingMetadata.groundingChunks[{}]",
                                chunks.len()
                            );
                            let item_fields = object(Some(item), &path)?;
                            let chunk = parse_chunk(item_fields, &path, &mut losses)?;
                            chunks.push(chunk);
                        }
                    }
                    "groundingSupports" => {
                        let items = array(
                            Some(value),
                            "candidates[0].groundingMetadata.groundingSupports",
                        )?;
                        for item in items {
                            let path = format!(
                                "candidates[0].groundingMetadata.groundingSupports[{}]",
                                supports.len()
                            );
                            let item_fields = object(Some(item), &path)?;
                            let support = parse_support(item_fields, &path, &mut losses)?;
                            supports.push(support);
                        }
                    }
                    _ => losses.push(unmapped_field(
                        format!("candidates[0].groundingMetadata.{key}"),
                        key,
                    )),
                }
            }
        }
        if let Some(citation) = doc.citation {
            let fields = object(Some(citation), "candidates[0].citationMetadata")?;
            for (key, value) in fields {
                if key != "citationSources" {
                    losses.push(unmapped_field(
                        format!("candidates[0].citationMetadata.{key}"),
                        key,
                    ));
                    continue;
                }
                let items = array(
                    Some(value),
                    "candidates[0].citationMetadata.citationSources",
                )?;
                for item in items {
                    let path = format!(
                        "candidates[0].citationMetadata.citationSources[{}]",
                        sources.len()
                    );
                    let item_fields = object(Some(item), &path)?;
                    let source = parse_source(item_fields, &path, &mut losses)?;
                    sources.push(source);
                }
            }
        }
    }

    let mut text_part_indexes: Vec<usize> = Vec::new();
    let mut seen_text_blocks: Vec<i64> = Vec::new();
    for (index, part) in parts.iter().enumerate() {
        if part.is_text && !seen_text_blocks.contains(&part.block_index) {
            seen_text_blocks.push(part.block_index);
            text_part_indexes.push(index);
        }
    }
    let mut pending: Vec<PendingCitation> = Vec::new();
    for support in &supports {
        if support.indices.is_empty() {
            continue;
        }
        let mut valid = support.has_segment
            && support.has_start
            && support.has_end
            && support.part_index >= 0
            && (support.part_index as usize) < parts.len()
            && parts[support.part_index as usize].is_text;
        if valid {
            let part_index = support.part_index as usize;
            let part = &parts[part_index];
            valid = valid_utf8_range(part.text, support.start, support.end);
            if valid && support.has_text {
                valid = part.text.get(support.start as usize..support.end as usize)
                    == Some(support.text.as_str());
            }
            if valid {
                for (k, chunk_index) in support.indices.iter().enumerate() {
                    let path = format!("{}.groundingChunkIndices[{k}]", support.path);
                    if *chunk_index < 0 || (*chunk_index as usize) >= chunks.len() {
                        losses.push(Loss {
                            path,
                            field: "groundingChunkIndices".to_string(),
                            reason: LossReason::UnsupportedSemantic,
                            detail: GROUNDING_CHUNK_INDEX_DETAIL.to_string(),
                        });
                        continue;
                    }
                    let chunk = &chunks[*chunk_index as usize];
                    if !chunk.usable {
                        losses.push(Loss {
                            path,
                            field: "groundingChunkIndices".to_string(),
                            reason: LossReason::UnsupportedSemantic,
                            detail: GROUNDING_CHUNK_DETAIL.to_string(),
                        });
                        continue;
                    }
                    pending.push(PendingCitation {
                        part_index,
                        block_index: part.block_index,
                        origin: CitationOrigin::Chunk(*chunk_index as usize),
                        start_byte: support.start,
                        end_byte: support.end,
                    });
                }
                continue;
            }
        }
        losses.push(Loss {
            path: support.path.clone(),
            field: "segment".to_string(),
            reason: LossReason::UnsupportedSemantic,
            detail: GROUNDING_SUPPORT_RANGE_DETAIL.to_string(),
        });
    }

    for (source_index, source) in sources.iter().enumerate() {
        if !source.has_uri || source.uri.is_empty() {
            losses.push(Loss {
                path: source.path.clone(),
                field: "uri".to_string(),
                reason: LossReason::UnsupportedSemantic,
                detail: CITATION_SOURCE_URI_DETAIL.to_string(),
            });
            continue;
        }
        if text_part_indexes.len() != 1 {
            losses.push(Loss {
                path: source.path.clone(),
                field: "startIndex".to_string(),
                reason: LossReason::UnsupportedSemantic,
                detail: CITATION_SOURCE_RANGE_DETAIL.to_string(),
            });
            continue;
        }
        let part_index = text_part_indexes[0];
        let part = &parts[part_index];
        if !source.has_start
            || !source.has_end
            || !valid_utf8_range(part.text, source.start, source.end)
        {
            losses.push(Loss {
                path: source.path.clone(),
                field: "startIndex".to_string(),
                reason: LossReason::UnsupportedSemantic,
                detail: CITATION_SOURCE_RANGE_DETAIL.to_string(),
            });
            continue;
        }
        pending.push(PendingCitation {
            part_index,
            block_index: part.block_index,
            origin: CitationOrigin::Source(source_index),
            start_byte: source.start,
            end_byte: source.end,
        });
    }

    let mut offsets_by_part: BTreeMap<usize, BTreeSet<i64>> = BTreeMap::new();
    for citation in &pending {
        let offsets = offsets_by_part.entry(citation.part_index).or_default();
        offsets.insert(citation.start_byte);
        offsets.insert(citation.end_byte);
    }
    let mut scalars_by_part: BTreeMap<usize, BTreeMap<i64, i64>> = BTreeMap::new();
    for (part_index, offsets) in offsets_by_part {
        let bytes = parts[part_index].text.as_bytes();
        let mut scalars = BTreeMap::new();
        let mut scalar = 0i64;
        let mut pos = 0usize;
        for offset in offsets {
            let target = offset as usize;
            for &byte in &bytes[pos..target] {
                if byte & 0xC0 != 0x80 {
                    scalar += 1;
                }
            }
            scalars.insert(offset, scalar);
            pos = target;
        }
        scalars_by_part.insert(part_index, scalars);
    }
    let citations: Vec<WebCitation> = pending
        .into_iter()
        .map(|citation| {
            let scalars = scalars_by_part
                .get(&citation.part_index)
                .expect("pending citation part has a scalar table");
            let (url, title) = match citation.origin {
                CitationOrigin::Chunk(index) => {
                    let chunk = &chunks[index];
                    (chunk.url.clone(), chunk.title.clone())
                }
                CitationOrigin::Source(index) => {
                    let source = &mut sources[index];
                    (
                        std::mem::take(&mut source.uri),
                        std::mem::take(&mut source.title),
                    )
                }
            };
            WebCitation {
                block_index: citation.block_index,
                url,
                title,
                start_index: scalars
                    .get(&citation.start_byte)
                    .copied()
                    .expect("pending citation start offset has a scalar index"),
                end_index: scalars
                    .get(&citation.end_byte)
                    .copied()
                    .expect("pending citation end offset has a scalar index"),
            }
        })
        .collect();

    losses.sort_by(|left, right| {
        left.path
            .cmp(&right.path)
            .then_with(|| left.field.cmp(&right.field))
            .then_with(|| left.reason.as_str().cmp(right.reason.as_str()))
    });
    Ok((citations, losses))
}
