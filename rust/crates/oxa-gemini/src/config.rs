//! Face configuration: model table, request model, and the synthetic
//! tool-call ID prefix (spec/18 N-GM-5, N-GM-8, N-GM-28).

use oxa_modelmap::Table;

pub const DEFAULT_TOOL_ID_PREFIX: &str = "gemini_call_";

#[derive(Clone, Debug, Default)]
pub struct Config {
    /// Exact-match model renaming applied on both directions (spec/03).
    pub model_map: Table,
    /// Supplies the IR request model when the body carries no `model`.
    pub request_model: String,
    /// Prefix of synthetic tool-call IDs; the encoder omits IDs that carry it.
    pub tool_id_prefix: String,
    /// Opts Interactions request decode and encode into input audio
    /// (spec/19 N-AUD-5). Off by default.
    pub input_audio: bool,
}

impl Config {
    pub fn prefix(&self) -> &str {
        if self.tool_id_prefix.is_empty() {
            DEFAULT_TOOL_ID_PREFIX
        } else {
            &self.tool_id_prefix
        }
    }

    pub fn map_model(&self, model: &str) -> String {
        self.model_map.map(model)
    }

    pub fn is_synthetic_id(&self, id: &str) -> bool {
        let prefix = self.prefix();
        id.len() > prefix.len() && id.starts_with(prefix)
    }
}
