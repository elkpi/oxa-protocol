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
