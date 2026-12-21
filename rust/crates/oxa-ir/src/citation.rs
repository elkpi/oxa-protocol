//! Web citation companion validation (spec/01 §4.3).

use crate::{Block, Error};

/// Non-document companion data for an explicit response entry. Offsets are
/// inclusive/exclusive Unicode scalar values relative to the bound TextBlock's
/// text. It is never serialized into IR JSON.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct WebCitation {
    pub block_index: i64,
    pub url: String,
    pub title: String,
    pub start_index: i64,
    pub end_index: i64,
}

/// Checks the fields that do not depend on response content.
pub fn validate_web_citation(citation: &WebCitation) -> Result<(), Error> {
    if citation.block_index < 0 {
        return Err(Error::Custom(
            "ir: web citation block index must be non-negative".to_string(),
        ));
    }
    if citation.url.is_empty() {
        return Err(Error::Custom(
            "ir: web citation URL cannot be empty".to_string(),
        ));
    }
    if citation.start_index < 0 || citation.end_index <= citation.start_index {
        return Err(Error::Custom(
            "ir: web citation range must satisfy 0 <= start < end".to_string(),
        ));
    }
    Ok(())
}

/// Validates a companion against the response content (spec/01 §4.3). A
/// malformed companion is a structural error.
pub fn validate_web_citations(blocks: &[Block], citations: &[WebCitation]) -> Result<(), Error> {
    for citation in citations {
        validate_web_citation(citation)?;
        let Some(index) = usize::try_from(citation.block_index).ok() else {
            return Err(Error::Custom(format!(
                "ir: web citation block index {} is out of range",
                citation.block_index
            )));
        };
        let Some(block) = blocks.get(index) else {
            return Err(Error::Custom(format!(
                "ir: web citation block index {} is out of range",
                citation.block_index
            )));
        };
        let Block::Text { text, .. } = block else {
            return Err(Error::Custom(format!(
                "ir: web citation block {} is not a text block",
                citation.block_index
            )));
        };
        if citation.end_index as usize > text.chars().count() {
            return Err(Error::Custom(
                "ir: web citation range is out of bounds".to_string(),
            ));
        }
    }
    Ok(())
}
