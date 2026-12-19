use crate::{
    Config, Error, Request, Response, decode_request, decode_response,
    decode_response_with_terminal,
};
use oxa_ir::{Loss, Request as IrRequest, Response as IrResponse};
use serde_json::value::RawValue;
use std::collections::BTreeMap;

fn web_search_extra(raw: &RawValue) -> Result<BTreeMap<String, serde_json::Value>, Error> {
    let fields: BTreeMap<String, &RawValue> =
        serde_json::from_str(raw.get()).map_err(|error| Error::new(error.to_string()))?;
    let mut extra = BTreeMap::new();
    for (key, value) in fields {
        if matches!(key.as_str(), "type" | "id" | "status" | "action") {
            continue;
        }
        extra.insert(
            key,
            serde_json::from_str(value.get()).map_err(|error| Error::new(error.to_string()))?,
        );
    }
    Ok(extra)
}

fn original_array<'a>(raw: &'a str, key: &str) -> Result<Option<Vec<&'a RawValue>>, Error> {
    let Some(value) =
        oxa_ir::raw_json_at(raw, &[key]).map_err(|error| Error::new(error.to_string()))?
    else {
        return Ok(None);
    };
    if !value.trim_start().starts_with('[') {
        return Ok(None);
    }
    serde_json::from_str(value)
        .map(Some)
        .map_err(|error| Error::new(error.to_string()))
}

fn collect_tool_schemas(
    raw: &str,
    parents: &[String],
    out: &mut BTreeMap<String, String>,
) -> Result<(), Error> {
    let fields: BTreeMap<String, &RawValue> =
        serde_json::from_str(raw).map_err(|error| Error::new(error.to_string()))?;
    let kind = fields
        .get("type")
        .and_then(|raw| serde_json::from_str::<String>(raw.get()).ok())
        .unwrap_or_else(|| "function".into());
    let name = fields
        .get("name")
        .and_then(|raw| serde_json::from_str::<String>(raw.get()).ok())
        .unwrap_or_default();
    if kind == "namespace" || kind == "toolbox" {
        if let Some(children) = fields.get("tools") {
            let children: Vec<&RawValue> = serde_json::from_str(children.get())
                .map_err(|error| Error::new(error.to_string()))?;
            let mut path = parents.to_vec();
            path.push(name);
            for child in children {
                collect_tool_schemas(child.get(), &path, out)?;
            }
        }
    } else if kind == "function"
        && let Some(schema) = fields.get("parameters")
    {
        let prefix = parents.join(".");
        let full_name = if !prefix.is_empty() && !name.starts_with(&format!("{prefix}.")) {
            format!("{prefix}.{name}")
        } else {
            name
        };
        out.insert(full_name, schema.get().to_owned());
    }
    Ok(())
}

pub fn decode_request_json(raw: &str, config: &Config) -> Result<(IrRequest, Vec<Loss>), Error> {
    oxa_ir::reject_duplicate_keys(raw).map_err(Error::new)?;
    let root: &RawValue =
        serde_json::from_str(raw).map_err(|error| Error::new(error.to_string()))?;
    let cleaned = crate::audit::clean_json(root, "request")?;
    let mut wire: Request =
        serde_json::from_str(&cleaned).map_err(|error| Error::new(error.to_string()))?;
    if let (Some(original), crate::types::Input::Items(items)) =
        (original_array(raw, "input")?, &mut wire.input)
    {
        for (source, item) in original.iter().zip(items.iter_mut()) {
            if item.kind == "web_search_call" {
                item.extra = web_search_extra(source)?;
            }
        }
    }
    let (mut value, losses) = decode_request(&wire, config)?;
    if let (Some(tools), Some(original)) = (value.tools.as_mut(), original_array(raw, "tools")?) {
        let mut sources = BTreeMap::new();
        for item in original {
            collect_tool_schemas(item.get(), &[], &mut sources)?;
        }
        for tool in tools {
            if tool.input_schema.is_some() {
                tool.input_schema_raw = sources.remove(&tool.name);
            }
        }
    }
    if let Some(oxa_ir::ResponseFormat::JsonSchema { schema_raw, .. }) = value
        .params
        .as_mut()
        .and_then(|p| p.response_format.as_mut())
    {
        *schema_raw = oxa_ir::raw_json_at(raw, &["text", "format", "schema"])
            .map_err(|error| Error::new(error.to_string()))?
            .map(str::to_owned);
    }
    Ok((
        value,
        crate::audit::audit_losses(raw, "request", losses, &[])?,
    ))
}

pub fn decode_response_json(raw: &str, config: &Config) -> Result<(IrResponse, Vec<Loss>), Error> {
    let wire = parse_response(raw)?;
    let (value, losses) = decode_response(&wire, config)?;
    Ok((
        value,
        crate::audit::audit_losses(raw, "response", losses, &[])?,
    ))
}

pub fn decode_response_json_with_terminal(
    raw: &str,
    config: &Config,
) -> Result<(IrResponse, Option<oxa_ir::Terminal>, Vec<Loss>), Error> {
    let wire = parse_response(raw)?;
    let (value, terminal, losses) = decode_response_with_terminal(&wire, config)?;
    Ok((
        value,
        terminal,
        crate::audit::audit_losses(raw, "response", losses, &[])?,
    ))
}

fn parse_response(raw: &str) -> Result<Response, Error> {
    oxa_ir::reject_duplicate_keys(raw).map_err(Error::new)?;
    let root: &RawValue =
        serde_json::from_str(raw).map_err(|error| Error::new(error.to_string()))?;
    let cleaned = crate::audit::clean_json(root, "response")?;
    let mut wire: Response =
        serde_json::from_str(&cleaned).map_err(|error| Error::new(error.to_string()))?;
    if let Some(original) = original_array(raw, "output")? {
        for (source, item) in original.iter().zip(wire.output.iter_mut()) {
            if item.kind == "web_search_call" {
                item.extra = web_search_extra(source)?;
            }
        }
    }
    Ok(wire)
}
