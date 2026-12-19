//! Codex 请求元数据只读检查（spec/23），不做准入判断或协议转换。
use serde::de::{DeserializeSeed, IgnoredAny, MapAccess, Visitor};
use serde::{Deserialize, Deserializer, Serialize};
use serde_json::value::RawValue;
use std::fmt;

// 键名来自 codex_fields.rs（scripts/generate-codex-fields.py），不在此手写。
include!("codex_fields.rs");

/// 内层 turn 元数据的载体键，值为 "x-codex-turn-metadata"（spec/23）。
pub const CARRIER: &str = CARRIER_KEY;

type Checked<T> = Result<T, &'static str>;

const fn turn_fields<const N: usize>(entries: [(&'static str, &'static str); N]) -> [TurnField; N] {
    let mut fields = [TurnField { key: "", kind: "" }; N];
    let mut index = 0;
    while index < N {
        fields[index] = TurnField {
            key: entries[index].0,
            kind: entries[index].1,
        };
        index += 1;
    }
    fields
}

static TURN_FIELDS: [TurnField; TURN.len()] = turn_fields(TURN);

/// 内层已声明键及其声明类型。
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct TurnField {
    pub key: &'static str,
    pub kind: &'static str,
}

/// 本次发布内置的 Codex 字段清单（spec/23）；三个集合按键名升序。
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct FieldCatalog {
    pub declared_flat: &'static [&'static str],
    pub declared_turn: &'static [TurnField],
    pub observed_turn: &'static [&'static str],
}

/// 内层键的分类结果；kind 只在 declared 时存在。
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct TurnClassification {
    pub classification: &'static str,
    pub kind: Option<&'static str>,
    pub listed: bool,
}

/// 外层键的分类结果；外层没有 observed 分类。
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct FlatClassification {
    pub classification: &'static str,
    pub listed: bool,
}

/// 返回本次发布内置的字段清单；返回静态只读视图。
pub fn catalog() -> FieldCatalog {
    FieldCatalog {
        declared_flat: FLAT,
        declared_turn: &TURN_FIELDS,
        observed_turn: OBSERVED_TURN,
    }
}

/// 按清单对内层 turn 键分类；不读取载荷，不做类型匹配，键名区分大小写。
pub fn classify_turn_key(key: &str) -> TurnClassification {
    if let Some(kind) = turn_type(key) {
        return TurnClassification {
            classification: "declared",
            kind: Some(kind),
            listed: true,
        };
    }
    if OBSERVED_TURN.contains(&key) {
        return TurnClassification {
            classification: "observed",
            kind: None,
            listed: true,
        };
    }
    TurnClassification {
        classification: "unknown",
        kind: None,
        listed: false,
    }
}

/// 按清单对外层 client_metadata 键分类；外层没有观测分类。
pub fn classify_flat_key(key: &str) -> FlatClassification {
    if FLAT.contains(&key) {
        FlatClassification {
            classification: "declared",
            listed: true,
        }
    } else {
        FlatClassification {
            classification: "unknown",
            listed: false,
        }
    }
}

/// 零使用默认上限；max_fields 可调高到硬上限，其余只能收紧。
#[derive(Default, Deserialize)]
#[serde(default)]
pub struct Options {
    pub include_ui_locale: bool,
    pub max_request_bytes: usize,
    pub max_turn_bytes: usize,
    pub max_keys: usize,
    pub max_depth: usize,
    pub max_fields: usize,
}

#[derive(Serialize)]
pub struct Field {
    pub path: Vec<String>,
    pub classification: &'static str,
    #[serde(rename = "type")]
    pub kind: &'static str,
}

/// 除显式选择的界面语言外，不返回字段值。路径仍可能含有敏感键名。
#[derive(Serialize)]
pub struct Report {
    pub source: &'static str,
    pub status: &'static str,
    pub fields: Vec<Field>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub code: Option<&'static str>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub ui_locale: Option<String>,
}

fn limit(n: usize, max: usize) -> usize {
    if n == 0 { max } else { n.min(max) }
}

/// 报告字段数预算：默认 1,024，可调高到硬上限 1,048,576（spec/23）。
fn field_limit(n: usize) -> usize {
    if n == 0 { 1024 } else { n.min(1 << 20) }
}

/// 语法无关的预算扫描：深度、键数按首个超限返回，先于语法与重复键（spec/23）。
fn preflight(raw: &str, o: &Options) -> Checked<()> {
    let mut depth = 0usize;
    let mut keys = 0usize;
    let mut quoted = false;
    let mut escaped = false;
    for c in raw.bytes() {
        if escaped {
            escaped = false;
            continue;
        }
        match c {
            b'\\' if quoted => escaped = true,
            b'"' => quoted = !quoted,
            _ if quoted => (),
            b'{' | b'[' => {
                depth += 1;
                if depth > limit(o.max_depth, 128) {
                    return Err("depth_limit");
                }
            }
            b'}' | b']' => depth = depth.saturating_sub(1),
            b':' => {
                keys += 1;
                if keys > limit(o.max_keys, 1 << 20) {
                    return Err("key_limit");
                }
            }
            _ => (),
        }
    }
    Ok(())
}

// RawValue 跳过字符串内容；确认 Unicode 转义配对。该检查属于内容错误，
// 必须在预算预检之后执行（spec/23 错误优先级）。
fn validate_unicode(raw: &str) -> Checked<()> {
    let mut quoted = false;
    let mut escaped = false;
    let mut unicode = false;
    let mut start = 0usize;
    for (i, c) in raw.bytes().enumerate() {
        if escaped {
            unicode |= c == b'u';
            escaped = false;
            continue;
        }
        match c {
            b'\\' if quoted => escaped = true,
            b'"' => {
                if !quoted {
                    start = i;
                    unicode = false;
                } else if unicode {
                    serde_json::from_str::<String>(&raw[start..=i]).map_err(|_| "invalid_json")?;
                }
                quoted = !quoted;
            }
            _ if quoted => (),
            _ => (),
        }
    }
    Ok(())
}

/// 已通过字节/预检/Unicode/重复键校验的根值；此处只保留解析顺序。
fn validate<'a>(raw: &'a str, bytes: usize, o: &Options) -> Checked<&'a RawValue> {
    if raw.len() > bytes {
        return Err("byte_limit");
    }
    preflight(raw, o)?;
    validate_unicode(raw)?;
    let root: &RawValue = serde_json::from_str(raw).map_err(|_| "invalid_json")?;
    oxa_ir::reject_duplicate_keys(raw).map_err(|_| "duplicate_key")?;
    Ok(root)
}

/// 载体字面量（含引号）解码后的 UTF-8 字节数。字面量已通过语法校验，
/// 因此内层预算可以在分配解码结果之前判定。
fn decoded_len(literal: &str) -> usize {
    let bytes = literal.as_bytes();
    let (mut total, mut index) = (0, 1);
    while index + 1 < bytes.len() {
        if bytes[index] != b'\\' {
            // 原始文本按字节计数；合法 UTF-8 的多字节字符在此逐字节累加。
            total += 1;
            index += 1;
        } else if bytes[index + 1] != b'u' {
            total += 1;
            index += 2;
        } else {
            let code = |at: usize| u32::from_str_radix(&literal[at..at + 4], 16);
            let high = code(index + 2).unwrap_or(0);
            if (0xD800..=0xDBFF).contains(&high) {
                // 已校验：高代理后紧跟低代理转义。
                total += 4;
                index += 12;
            } else {
                total += match high {
                    0x00..=0x7F => 1,
                    0x80..=0x7FF => 2,
                    _ => 3,
                };
                index += 6;
            }
        }
    }
    total
}

struct Collected<'a> {
    entries: Vec<(String, &'a RawValue)>,
    truncated: bool,
}

/// 按字段数上限收集对象直接成员；超出后只跳过剩余值，不保留键值。
struct CappedSeed {
    cap: usize,
}

impl<'de> DeserializeSeed<'de> for CappedSeed {
    type Value = Collected<'de>;
    fn deserialize<D: Deserializer<'de>>(self, deserializer: D) -> Result<Self::Value, D::Error> {
        struct CappedVisitor {
            cap: usize,
        }
        impl<'de> Visitor<'de> for CappedVisitor {
            type Value = Collected<'de>;
            fn expecting(&self, f: &mut fmt::Formatter) -> fmt::Result {
                f.write_str("a JSON object")
            }
            fn visit_map<A: MapAccess<'de>>(self, mut map: A) -> Result<Self::Value, A::Error> {
                let mut entries = Vec::new();
                let mut truncated = false;
                while let Some(key) = map.next_key::<String>()? {
                    if entries.len() < self.cap {
                        entries.push((key, map.next_value::<&'de RawValue>()?));
                    } else {
                        truncated = true;
                        map.next_value::<IgnoredAny>()?;
                    }
                }
                Ok(Collected { entries, truncated })
            }
        }
        deserializer.deserialize_map(CappedVisitor { cap: self.cap })
    }
}

/// 根值已是合法 JSON；仅根不是对象时返回 type_mismatch。
fn object<'a>(root: &'a RawValue, cap: usize) -> Checked<Collected<'a>> {
    let mut de = serde_json::Deserializer::from_str(root.get());
    let collected = CappedSeed { cap }
        .deserialize(&mut de)
        .map_err(|_| "type_mismatch")?;
    de.end().map_err(|_| "invalid_json")?;
    Ok(collected)
}

/// 请求根只查找 client_metadata，不保留其他顶层成员。
struct CarrierSeed;

impl<'de> DeserializeSeed<'de> for CarrierSeed {
    type Value = Option<&'de RawValue>;
    fn deserialize<D: Deserializer<'de>>(self, deserializer: D) -> Result<Self::Value, D::Error> {
        struct CarrierVisitor;
        impl<'de> Visitor<'de> for CarrierVisitor {
            type Value = Option<&'de RawValue>;
            fn expecting(&self, f: &mut fmt::Formatter) -> fmt::Result {
                f.write_str("a JSON object")
            }
            fn visit_map<A: MapAccess<'de>>(self, mut map: A) -> Result<Self::Value, A::Error> {
                let mut found = None;
                while let Some(key) = map.next_key::<String>()? {
                    if key == "client_metadata" {
                        let value = map.next_value::<&'de RawValue>()?;
                        if found.is_none() {
                            found = Some(value);
                        }
                    } else {
                        map.next_value::<IgnoredAny>()?;
                    }
                }
                Ok(found)
            }
        }
        deserializer.deserialize_map(CarrierVisitor)
    }
}

fn carrier(root: &RawValue) -> Checked<Option<&RawValue>> {
    let mut de = serde_json::Deserializer::from_str(root.get());
    let found = CarrierSeed
        .deserialize(&mut de)
        .map_err(|_| "type_mismatch")?;
    de.end().map_err(|_| "invalid_json")?;
    Ok(found)
}

fn remaining_fields(o: &Options, report: &Report) -> usize {
    field_limit(o.max_fields).saturating_sub(report.fields.len())
}

fn turn_type(key: &str) -> Option<&'static str> {
    TURN.iter()
        .find(|(name, _)| *name == key)
        .map(|(_, kind)| *kind)
}

/// spec/23：include_ui_locale 只提取 ui_locale。observed 集合只用于分类，
/// 这样清单新增 observed 键时不会把它当成界面语言提取。
fn is_ui_locale(key: &str) -> bool {
    key == "ui_locale"
}

/// 追加字段并执行跨层累计的字段数预算（spec/23）。
fn push_field(report: &mut Report, o: &Options, field: Field) -> Checked<()> {
    if report.fields.len() + 1 > field_limit(o.max_fields) {
        return Err("field_limit");
    }
    report.fields.push(field);
    Ok(())
}

fn turn(raw: &str, o: &Options, report: &mut Report) -> Checked<()> {
    let root = validate(raw, limit(o.max_turn_bytes, 1 << 20), o)?;
    let collected = object(root, remaining_fields(o, report))?;
    if collected.truncated {
        return Err("field_limit");
    }
    for (key, value) in collected.entries {
        let kind = match value.get().as_bytes()[0] {
            b'"' => "string",
            b'{' => "object",
            b'[' => "array",
            b'n' => "null",
            b't' | b'f' => "boolean",
            _ => "number",
        };
        let classified = classify_turn_key(&key);
        if classified.classification == "declared"
            && let Some(expected) = classified.kind
            && expected != "any"
            && expected != kind
        {
            return Err("type_mismatch");
        }
        push_field(
            report,
            o,
            Field {
                path: vec!["client_metadata".into(), CARRIER.into(), key.clone()],
                classification: classified.classification,
                kind,
            },
        )?;
        // 提取与分类相互独立：ui_locale 将来升级为 declared 仍可显式提取（spec/23）。
        if is_ui_locale(&key) && o.include_ui_locale && kind == "string" {
            report.ui_locale = Some(serde_json::from_str(value.get()).map_err(|_| "invalid_json")?);
        }
    }
    Ok(())
}

fn request(raw: &str, o: &Options, report: &mut Report) -> Checked<()> {
    let root = validate(raw, limit(o.max_request_bytes, 32 << 20), o)?;
    let Some(meta) = carrier(root)? else {
        report.status = "absent";
        return Ok(());
    };
    if !meta.get().starts_with('{') {
        return Err("type_mismatch");
    }
    let collected = object(meta, remaining_fields(o, report))?;
    if collected.truncated {
        return Err("field_limit");
    }
    for (key, value) in collected.entries {
        if !value.get().starts_with('"') {
            return Err("type_mismatch");
        }
        let classification = classify_flat_key(&key).classification;
        let nested = key == CARRIER;
        push_field(
            report,
            o,
            Field {
                path: vec!["client_metadata".into(), key],
                classification,
                kind: "string",
            },
        )?;
        if nested {
            // 内层字节预算先于载体解码（spec/23）：超限时不构造解码副本。
            if decoded_len(value.get()) > limit(o.max_turn_bytes, 1 << 20) {
                return Err("byte_limit");
            }
            let text: String = serde_json::from_str(value.get()).map_err(|_| "type_mismatch")?;
            turn(&text, o, report)?;
        }
    }
    Ok(())
}

fn inspect(source: &'static str, check: impl FnOnce(&mut Report) -> Checked<()>) -> Report {
    let mut report = Report {
        source,
        status: "parsed",
        fields: vec![],
        code: None,
        ui_locale: None,
    };
    if let Err(code) = check(&mut report) {
        report.status = if code.ends_with("_limit") {
            "limit_exceeded"
        } else {
            "malformed"
        };
        report.code = Some(code);
        // 释放而不是清空：失败报告不保留已分配的字段容量。
        report.fields = Vec::new();
        report.ui_locale = None;
    }
    report
}

/// 检查请求体，忽略其他业务字段的语义。
pub fn inspect_request(raw: &str, o: &Options) -> Report {
    inspect("request", |r| request(raw, o, r))
}

/// 直接检查 turn JSON 文本，例如兼容头值。
pub fn inspect_turn(raw: &str, o: &Options) -> Report {
    inspect("turn", |r| turn(raw, o, r))
}

#[cfg(test)]
mod tests {
    use super::is_ui_locale;

    // spec/23：观测集合只用于分类；只有 ui_locale 可被提取。
    #[test]
    fn only_ui_locale_is_extractable() {
        assert!(is_ui_locale("ui_locale"));
        for key in ["ui_language", "locale", "ui_locale_extra", ""] {
            assert!(!is_ui_locale(key), "{key} must not be extractable");
        }
    }
}
