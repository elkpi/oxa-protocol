use std::collections::BTreeMap;

use serde_json::{Map, Value, value::RawValue};
use std::collections::HashSet;

use crate::{Error, Request, ResponseFormat, from_json, to_json};

/// Rejects a raw JSON document that repeats any object member name (spec/02
/// §4). Raw decoding entrypoints must treat such a document as malformed JSON.
pub fn reject_duplicate_keys(raw: &str) -> Result<(), String> {
    let bytes = raw.as_bytes();
    let mut index = 0;
    let mut objects: Vec<HashSet<String>> = Vec::new();
    while index < bytes.len() {
        match bytes[index] {
            b'{' => {
                objects.push(HashSet::new());
                index += 1;
            }
            b'}' => {
                objects.pop();
                index += 1;
            }
            b'"' => {
                let start = index;
                index += 1;
                while index < bytes.len() {
                    match bytes[index] {
                        b'\\' => index += 2,
                        b'"' => {
                            index += 1;
                            break;
                        }
                        _ => index += 1,
                    }
                }
                let mut lookahead = index;
                while lookahead < bytes.len() && bytes[lookahead].is_ascii_whitespace() {
                    lookahead += 1;
                }
                if lookahead < bytes.len()
                    && bytes[lookahead] == b':'
                    && let Some(keys) = objects.last_mut()
                {
                    let token = &raw[start..index];
                    let key =
                        serde_json::from_str::<String>(token).unwrap_or_else(|_| token.to_owned());
                    if !keys.insert(key.clone()) {
                        return Err(format!("duplicate object key: {key}"));
                    }
                }
            }
            _ => index += 1,
        }
    }
    Ok(())
}

/// 提取对象成员并保留其原始 JSON 文本。
pub fn raw_json_at<'a>(text: &'a str, path: &[&str]) -> Result<Option<&'a str>, Error> {
    let mut current = text;
    for key in path {
        let object: BTreeMap<String, &RawValue> = serde_json::from_str(current)?;
        let Some(value) = object.get(*key) else {
            return Ok(None);
        };
        current = value.get();
    }
    Ok(Some(current))
}

/// 仅当原始文本与 IR schema 一致时替换序列化结果。
pub fn insert_schema_raw(
    text: String,
    path: &[&str],
    schema: &Map<String, Value>,
    raw: Option<&str>,
) -> Result<String, Error> {
    let Some(raw) = raw else { return Ok(text) };
    let source: Value = serde_json::from_str(raw)?;
    if source.as_object() != Some(schema) {
        return Err(Error::Custom(
            "response format schema_raw does not match schema".into(),
        ));
    }
    let existing = raw_json_at(&text, path)?
        .ok_or_else(|| Error::Custom("response format schema not found in encoded JSON".into()))?;
    let start = existing.as_ptr() as usize - text.as_ptr() as usize;
    let end = start + existing.len();
    let mut output = String::with_capacity(text.len() - existing.len() + raw.len());
    output.push_str(&text[..start]);
    output.push_str(raw);
    output.push_str(&text[end..]);
    Ok(output)
}

/// A segment of a wire JSON path: an array index or a member name.
#[derive(Clone, Debug)]
pub enum WirePath {
    Index(usize),
    Key(String),
}

impl WirePath {
    pub fn key(name: &str) -> Self {
        WirePath::Key(name.to_string())
    }
}

use WirePath::{Index, Key};

/// 提取 wire JSON 中带数组下标的路径原文。中途对象按 `RawValue` 读取，因此
/// 不会递归解析 schema 值，128 层的 schema 也能定位。
pub fn raw_json_at_wire<'a>(text: &'a str, path: &[WirePath]) -> Result<Option<&'a str>, Error> {
    let mut current = text;
    for segment in path {
        current = match segment {
            Key(key) => {
                let object: BTreeMap<String, &RawValue> = serde_json::from_str(current)?;
                let Some(value) = object.get(key.as_str()) else {
                    return Ok(None);
                };
                value.get()
            }
            Index(index) => {
                let array: Vec<&RawValue> = serde_json::from_str(current)?;
                let Some(value) = array.get(*index) else {
                    return Ok(None);
                };
                value.get()
            }
        };
    }
    Ok(Some(current))
}

/// One relative step into a wire tool object, used by [`splice_named_tool_schema`].
#[derive(Clone, Copy, Debug)]
pub enum WireStep<'a> {
    Key(&'a str),
    Index(usize),
}

/// Splices a tool's verified schema text onto the wire tool of the same name.
///
/// The target encoder filters, merges, or groups tools, so an IR index does not
/// name the wire slot. Matching on the tool's own `name` keeps the schema with
/// its tool, and the slot's current value must equal `schema` before the splice,
/// so two tools that share a wire name cannot capture each other's text. Scan
/// candidates from `start`; `Ok(None)` means no such tool reached the wire. A
/// tool without source text still occupies its slot: the scan locates it and
/// returns its index without writing, so later same-name tools start after it.
pub fn splice_named_tool_schema(
    text: String,
    name: &str,
    name_steps: &[WireStep],
    schema_steps: &[WireStep],
    schema: &Value,
    raw: Option<&str>,
    start: usize,
) -> Result<(String, Option<usize>), Error> {
    let Some(tools_text) = raw_json_at_wire(&text, &[WirePath::key("tools")])? else {
        return Ok((text, None));
    };
    let items: Vec<&RawValue> = serde_json::from_str(tools_text)?;
    for (index, item) in items.iter().enumerate().skip(start) {
        // Native declarations restore their bytes verbatim from `definition`
        // (spec/16); only function-shaped declarations take schema source
        // text. A top-level string `type` names the shape on every face that
        // renders one; function declarations either say `function` or carry
        // no type at all.
        if let Some(kind) = raw_json_at_wire(item.get(), &[WirePath::key("type")])? {
            let kind: Value = serde_json::from_str(kind)?;
            if kind.as_str().is_some_and(|kind| kind != "function") {
                continue;
            }
        }
        let Some(found) = raw_json_at_wire(item.get(), &wire_steps(name_steps))? else {
            continue;
        };
        if serde_json::from_str::<Value>(found)?.as_str() != Some(name) {
            continue;
        }
        let Some(slot) = raw_json_at_wire(item.get(), &wire_steps(schema_steps))? else {
            continue;
        };
        if !crate::schema_dialect::schema_source_matches_value(slot, schema) {
            continue;
        }
        let Some(raw) = raw else {
            return Ok((text, Some(index)));
        };
        let mut path = vec![WirePath::key("tools"), WirePath::Index(index)];
        path.extend(wire_steps(schema_steps));
        let text = insert_schema_raw_wire(text, &path, schema, Some(raw))?;
        return Ok((text, Some(index)));
    }
    Ok((text, None))
}

fn wire_steps(steps: &[WireStep]) -> Vec<WirePath> {
    steps
        .iter()
        .map(|step| match step {
            WireStep::Key(name) => WirePath::key(name),
            WireStep::Index(index) => WirePath::Index(*index),
        })
        .collect()
}

/// One tool's schema source for [`splice_named_tool_schemas`]. `schema_steps`
/// names the tool's schema member (it differs between faces and, for Gemini,
/// between hosts).
pub struct ToolSchemaSplice<'a> {
    pub name: &'a str,
    pub schema: &'a Value,
    pub raw: Option<&'a str>,
    pub schema_steps: Vec<WireStep<'a>>,
}

/// Locates every tool's schema slot in one pass over the wire `tools` array and
/// writes all retained sources together, instead of re-parsing the array for
/// each tool. Matching keeps a source with its own tool: the wire name must
/// equal the IR name, the slot must currently hold the schema, and tools are
/// consumed in order (a sourceless tool still occupies its slot). An error
/// names a tool whose source found no slot.
pub fn splice_named_tool_schemas(
    text: String,
    name_steps: &[WireStep],
    splices: &[ToolSchemaSplice],
) -> Result<String, String> {
    let Some(tools_text) =
        raw_json_at_wire(&text, &[WirePath::key("tools")]).map_err(|error| error.to_string())?
    else {
        if let Some(missing) = splices.iter().find(|splice| splice.raw.is_some()) {
            return Err(format!(
                "tool {:?} reached no wire slot for its schema",
                missing.name
            ));
        }
        return Ok(text);
    };
    let items: Vec<&RawValue> =
        serde_json::from_str(tools_text).map_err(|error| error.to_string())?;
    let mut cursor = 0;
    let mut sources: Vec<(usize, usize, String)> = Vec::new();
    for splice in splices {
        let mut scan = cursor;
        let mut found = None;
        while scan < items.len() {
            let index = scan;
            scan += 1;
            let item = items[index];
            // Native declarations keep their `definition` bytes (spec/16).
            if let Some(kind) = raw_json_at_wire(item.get(), &[WirePath::key("type")])
                .map_err(|error| error.to_string())?
            {
                let kind: Value = serde_json::from_str(kind).map_err(|error| error.to_string())?;
                if kind.as_str().is_some_and(|kind| kind != "function") {
                    continue;
                }
            }
            let Some(name) = raw_json_at_wire(item.get(), &wire_steps(name_steps))
                .map_err(|error| error.to_string())?
            else {
                continue;
            };
            if serde_json::from_str::<Value>(name)
                .map_err(|error| error.to_string())?
                .as_str()
                != Some(splice.name)
            {
                continue;
            }
            let Some(slot) = raw_json_at_wire(item.get(), &wire_steps(&splice.schema_steps))
                .map_err(|error| error.to_string())?
            else {
                continue;
            };
            if !crate::schema_dialect::schema_source_matches_value(slot, splice.schema) {
                continue;
            }
            let start = slot.as_ptr() as usize - text.as_ptr() as usize;
            found = Some((index, start, start + slot.len()));
            break;
        }
        match found {
            Some((index, start, end)) => {
                cursor = index + 1;
                if let Some(raw) = splice.raw {
                    sources.push((start, end, raw.to_string()));
                }
            }
            None if splice.raw.is_none() => {}
            None => {
                return Err(format!(
                    "tool {:?} reached no wire slot for its schema",
                    splice.name
                ));
            }
        }
    }
    splice_schema_spans_at(text, &sources).map_err(|error| error.to_string())
}

/// 仅当原始文本与 IR schema 一致时替换 wire JSON 的对应子串。校验使用
/// schema 深度边界，serde_json 递归上限之内的 128 层 schema 仍可拼接。
pub fn insert_schema_raw_wire(
    text: String,
    path: &[WirePath],
    schema: &Value,
    raw: Option<&str>,
) -> Result<String, Error> {
    let Some(raw) = raw else { return Ok(text) };
    crate::schema_dialect::verify_schema_source(raw, schema).map_err(Error::Custom)?;
    let existing = raw_json_at_wire(&text, path)?
        .ok_or_else(|| Error::Custom("schema not found in encoded JSON".into()))?;
    let start = existing.as_ptr() as usize - text.as_ptr() as usize;
    let end = start + existing.len();
    let mut output = String::with_capacity(text.len() - existing.len() + raw.len());
    output.push_str(&text[..start]);
    output.push_str(raw);
    output.push_str(&text[end..]);
    Ok(output)
}

/// 按调用方已解析好的字节区间一次遍历写入 schema 原文。区间必须互不重叠且
/// 都以原始文本为基准；调用前需逐份完成原文校验。
pub fn splice_schema_spans_at(
    text: String,
    spans: &[(usize, usize, String)],
) -> Result<String, Error> {
    if spans.is_empty() {
        return Ok(text);
    }
    let mut ordered: Vec<(usize, usize, &str)> = spans
        .iter()
        .map(|(s, e, raw)| (*s, *e, raw.as_str()))
        .collect();
    ordered.sort_by_key(|span| span.0);
    let mut output = String::with_capacity(text.len());
    let mut position = 0;
    for (start, end, raw) in ordered {
        // A span must sit on character boundaries and advance monotonically;
        // otherwise the slice below would panic on caller-supplied offsets.
        if start < position || end < start || end > text.len() {
            return Err(Error::Custom("schema splice ranges are invalid".into()));
        }
        if !text.is_char_boundary(start) || !text.is_char_boundary(end) {
            return Err(Error::Custom(
                "schema splice range is not on a character boundary".into(),
            ));
        }
        output.push_str(&text[position..start]);
        output.push_str(raw);
        position = end;
    }
    output.push_str(&text[position..]);
    Ok(output)
}

/// 解析 IR 请求并保留响应 schema 的原始文本。
pub fn request_from_json(text: &str) -> Result<Request, Error> {
    reject_duplicate_keys(text).map_err(|error| Error::Custom(format!("IR JSON: {error}")))?;
    let mut req: Request = from_json(text)?;
    if let Some(ResponseFormat::JsonSchema { schema_raw, .. }) =
        req.params.as_mut().and_then(|p| p.response_format.as_mut())
    {
        *schema_raw =
            raw_json_at(text, &["params", "response_format", "schema"])?.map(str::to_owned);
    }
    Ok(req)
}

/// 序列化 IR 请求并保留响应 schema 的原始文本。
pub fn request_to_json(req: &Request) -> Result<String, Error> {
    let text = to_json(req)?;
    if let Some(ResponseFormat::JsonSchema {
        schema, schema_raw, ..
    }) = req.params.as_ref().and_then(|p| p.response_format.as_ref())
    {
        return insert_schema_raw(
            text,
            &["params", "response_format", "schema"],
            schema,
            schema_raw.as_deref(),
        );
    }
    Ok(text)
}

#[cfg(test)]
mod reject_duplicate_tests {
    use super::reject_duplicate_keys;

    #[test]
    fn from_json_rejects_duplicate_member_names() {
        let error = crate::from_json::<crate::Request>(
            r#"{"specVersion":"0.3.0","model":"m","model":"other","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}"#,
        )
        .unwrap_err()
        .to_string();
        assert!(error.contains("duplicate object key"), "{error}");
    }

    #[test]
    fn rejects_repeated_member_names() {
        for raw in [r#"{"a":1,"a":2}"#, r#"{"nested":{"k":1,"k":2}}"#] {
            let error = reject_duplicate_keys(raw).unwrap_err();
            assert!(error.contains("duplicate object key"), "{error}");
        }
        assert!(reject_duplicate_keys(r#"{"arguments":"{\"a\":1}"}"#).is_ok());
    }
}
