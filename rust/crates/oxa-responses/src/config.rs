//! Per-converter configuration. With no table installed the model mapping is
//! exactly the identity (no table installed is exactly an empty table,
//! spec/03 §2).

use oxa_modelmap::Table;

/// Configures a conversion call.
#[derive(Clone, Debug, Default)]
pub struct Config {
    /// Caller-supplied model-name table (spec/03 §2). Lookup is exact-match
    /// with identity fallback; the table applies on both conversion directions.
    pub models: Option<Table>,
    /// spec/19 N-AUD-2: opts request encoding into rendering plain wav/mp3
    /// inline audio as the nested `input_audio` object. Default off: inline
    /// audio is then an `audio_url` data URL, the only inline shape the Codex
    /// content model defines.
    pub official_audio_output: bool,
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
            ..Config::default()
        }
    }

    /// Opts request encoding into rendering plain wav/mp3 inline audio as the
    /// nested `input_audio` object (spec/19 N-AUD-2).
    pub fn with_official_audio_output() -> Self {
        Config {
            official_audio_output: true,
            ..Config::default()
        }
    }

    pub(crate) fn map_model(&self, model: &str) -> String {
        match &self.models {
            Some(table) => table.map(model),
            None => model.to_string(),
        }
    }
}
