//! Per-converter configuration. With no table installed the model mapping is
//! exactly the identity (no table installed is exactly an empty table,
//! spec/03 §2).

use oxa_modelmap::Table;

/// Configures a conversion call.
#[derive(Clone, Debug, Default)]
pub struct Config {
    /// Caller-supplied model-name table (spec/03 §2). Lookup is exact-match
    /// with identity fallback; the table applies on both conversion
    /// directions.
    pub models: Option<Table>,
    /// Opts encode into rendering a `ToolUseBlock` signature as the Gemini
    /// extension `extra_content.google.thought_signature` (spec/10 N-CC-18).
    /// Decode always recognizes the extension. Default `false`: a tool
    /// signature is omitted with an unmapped-field loss so standard Chat
    /// Completions targets never receive the non-standard field.
    pub gemini_compat_output: bool,
    /// Enables the host keyword-subset check of spec/24 N-SC-18 on the
    /// strict-schema encoder (Table O on strict-flagged sites). Default
    /// `false`.
    pub host_schema_validation: bool,
}

impl Config {
    /// Installs a caller-supplied model-name table.
    pub fn with_model_map(table: Table) -> Self {
        Config {
            models: Some(table),
            gemini_compat_output: false,
            host_schema_validation: false,
        }
    }

    /// Opts encode into Gemini-compatible tool-signature output (N-CC-18).
    pub fn with_gemini_compat_output(mut self) -> Self {
        self.gemini_compat_output = true;
        self
    }

    pub(crate) fn map_model(&self, model: &str) -> String {
        match &self.models {
            Some(table) => table.map(model),
            None => model.to_string(),
        }
    }
}
