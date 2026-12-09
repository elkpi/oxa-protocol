//! Strict schema planning (spec/23).
//!
//! A schema is carried verbatim, rewritten by a documented equivalence, or the
//! request is refused. Nothing is dropped silently: every unverifiable keyword
//! becomes a loss whose detail names the keyword and never quotes a value.

use serde_json::Value;

#[cfg(test)]
#[path = "schema_dialect_tests.rs"]
mod tests;

use crate::loss::{Loss, LossReason};
use crate::request::{NativeAnnotation, Request, ResponseFormat, Tool, ToolType};

/// The nesting bound of a schema (spec/23 N-SC-12).
const SCHEMA_MAX_DEPTH: usize = 128;

/// JSON Schema: the OpenAI faces, Anthropic Messages, Interactions, and
/// Gemini's `*JsonSchema` members.
pub const SCHEMA_DIALECT_JSON_SCHEMA: &str = "json-schema";
/// The OpenAPI-subset Schema object of Gemini `parameters` / `responseSchema`.
pub const SCHEMA_DIALECT_GEMINI_SCHEMA: &str = "gemini-schema";
/// The documented JSON Schema subset of Gemini `parametersJsonSchema` /
/// `responseJsonSchema`.
pub const SCHEMA_DIALECT_GEMINI_JSON_SCHEMA: &str = "gemini-json-schema";

/// The Chat Completions, Responses, Anthropic Messages, and Interactions faces.
pub const SCHEMA_TARGET_JSON_SCHEMA: &str = "json-schema";
/// The Gemini face, which chooses a host per schema.
pub const SCHEMA_TARGET_GEMINI: &str = "gemini";

const TYPE_UNSPECIFIED_DETAIL: &str = "schema type TYPE_UNSPECIFIED is not a usable type";
const NULLABLE_DETAIL: &str = "schema keyword \"nullable\" requires a single sibling type";
const REF_SIBLING_DETAIL: &str = "schema keyword \"$ref\" cannot be combined with sibling keywords";
const DEFS_ROOT_DETAIL: &str = "schema keyword \"$defs\" is only allowed at the schema root";

fn no_equivalent(keyword: &str) -> String {
    format!("schema keyword \"{keyword}\" has no verified equivalent on the target schema dialect")
}

fn invalid_value(keyword: &str) -> String {
    format!("schema keyword \"{keyword}\" has an invalid value")
}

fn not_object(keyword: &str) -> String {
    format!("schema keyword \"{keyword}\" requires a JSON object schema")
}

const TYPE_NAMES: [&str; 7] = [
    "string", "number", "integer", "boolean", "array", "object", "null",
];

/// The Table G members that may arrive as integer text (spec/23 R4).
const INTEGER_KEYWORDS: [&str; 6] = [
    "maxItems",
    "minItems",
    "minProperties",
    "maxProperties",
    "minLength",
    "maxLength",
];

/// One schema carried by a request (spec/23 §2–§3).
#[derive(Clone, Debug, PartialEq)]
pub struct SchemaSite {
    pub path: String,
    pub schema: String,
    pub source: String,
}

/// One strict-schema violation. `pointer` is relative to the schema root and
/// `detail` names the keyword without quoting a schema value (spec/23 §8).
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct SchemaIssue {
    pub pointer: String,
    pub keyword: String,
    pub detail: String,
}

/// The outcome of planning one site (spec/23 §7). Without issues the schema
/// can be written: `host` names the dialect and `schema` is the text. With
/// issues the site is refused and both are empty.
#[derive(Clone, Debug, PartialEq)]
pub struct SchemaPlan {
    pub host: String,
    pub schema: String,
    pub issues: Vec<SchemaIssue>,
}

/// Turns an issue of the site at `site_path` into its loss record (N-SC-11).
pub fn schema_loss(site_path: &str, issue: &SchemaIssue) -> Loss {
    Loss {
        path: format!("{site_path}{}", issue.pointer),
        field: issue.keyword.clone(),
        reason: LossReason::UnsupportedSemantic,
        detail: issue.detail.clone(),
    }
}

/// The schema sites of a request in loss order: function tools by index, then
/// the response format (spec/23 §2, §8).
pub fn request_schema_sites(req: &Request) -> Result<Vec<SchemaSite>, String> {
    let mut sites = Vec::new();
    if let Some(tools) = &req.tools {
        for (index, tool) in tools.iter().enumerate() {
            if tool.tool_type.is_some() && tool.tool_type != Some(ToolType::Function) {
                continue;
            }
            let Some(schema) = &tool.input_schema else {
                continue;
            };
            let text = match &tool.input_schema_raw {
                Some(raw) => match schema_source_matches(raw, schema)? {
                    SourceMatch::Yes => raw.clone(),
                    // A retained source that no longer describes the value (or
                    // is not valid JSON) is a structural error, never silent
                    // fallback to the value (spec/01 §3.7.1, N-SC-12).
                    SourceMatch::No => {
                        return Err(format!(
                            "ir: tools[{index}].input_schema schema source no longer matches its value"
                        ));
                    }
                    SourceMatch::Invalid => {
                        return Err(format!(
                            "ir: tools[{index}].input_schema schema source is not valid JSON"
                        ));
                    }
                },
                None => schema.to_string(),
            };
            sites.push(SchemaSite {
                path: format!("tools[{index}].input_schema"),
                schema: text,
                source: tool_schema_dialect(tool),
            });
        }
    }
    if let Some(ResponseFormat::JsonSchema {
        schema, schema_raw, ..
    }) = req
        .params
        .as_ref()
        .and_then(|params| params.response_format.as_ref())
    {
        let text = match schema_raw {
            Some(raw) => match schema_source_matches(raw, &Value::Object(schema.clone()))? {
                SourceMatch::Yes => raw.clone(),
                SourceMatch::No => {
                    return Err(
                        "ir: response format schema source no longer matches its value".to_string(),
                    );
                }
                SourceMatch::Invalid => {
                    return Err("ir: response format schema source is not valid JSON".to_string());
                }
            },
            None => Value::Object(schema.clone()).to_string(),
        };
        sites.push(SchemaSite {
            path: "params.response_format.schema".to_string(),
            schema: text,
            source: response_schema_dialect(req),
        });
    }
    Ok(sites)
}

/// The dialect a function tool's input schema was written in (N-SC-1).
pub fn tool_schema_dialect(tool: &Tool) -> String {
    dialect_from(&tool.native, "function_parameters", "parameters")
}

/// The dialect a response format schema was written in (N-SC-1).
pub fn response_schema_dialect(req: &Request) -> String {
    dialect_from(&req.native, "response_schema", "")
}

fn dialect_from(annotations: &[NativeAnnotation], kind: &str, gemini_member: &str) -> String {
    for annotation in annotations {
        if annotation.source != "google" || annotation.kind != kind {
            continue;
        }
        if gemini_member.is_empty() {
            return SCHEMA_DIALECT_GEMINI_SCHEMA.to_string();
        }
        if serde_json::from_str::<String>(&annotation.value)
            .ok()
            .as_deref()
            == Some(gemini_member)
        {
            return SCHEMA_DIALECT_GEMINI_SCHEMA.to_string();
        }
    }
    SCHEMA_DIALECT_JSON_SCHEMA.to_string()
}

/// Rejects a fallback name the OpenAI faces cannot carry: letters, digits,
/// underscores, and dashes, 1 to 64 of them (N-SC-17).
pub fn validate_schema_fallback_name(name: &str) -> Result<(), String> {
    let valid = !name.is_empty()
        && name.len() <= 64
        && name
            .bytes()
            .all(|byte| byte.is_ascii_alphanumeric() || byte == b'_' || byte == b'-');
    if valid {
        Ok(())
    } else {
        Err("ir: schema fallback name must use letters, digits, underscores, and dashes, 1 to 64 of them".to_string())
    }
}

/// Prepares one site for a target (spec/23 §7). The error reports a structural
/// error of N-SC-12; violations come back in `issues`.
pub fn plan_schema(site: &SchemaSite, target: &str) -> Result<SchemaPlan, String> {
    let (mut root, text) = parse_schema_root(&site.schema)?;
    let gemini_source = site.source == SCHEMA_DIALECT_GEMINI_SCHEMA;
    match target {
        SCHEMA_TARGET_JSON_SCHEMA => {
            // N-SC-8: rewrite a Gemini source, then check Table J.
            let mut planner = Planner {
                dialect: SCHEMA_DIALECT_JSON_SCHEMA,
                rewrite: gemini_source,
                ..Planner::default()
            };
            planner.walk(&mut root, "", true);
            if !planner.issues.is_empty() {
                return Ok(SchemaPlan {
                    host: String::new(),
                    schema: String::new(),
                    issues: planner.issues,
                });
            }
            Ok(SchemaPlan {
                host: SCHEMA_DIALECT_JSON_SCHEMA.to_string(),
                schema: render(&root, &text, planner.changed),
                issues: Vec::new(),
            })
        }
        SCHEMA_TARGET_GEMINI => {
            if gemini_source {
                // N-SC-9: the schema came from this host and is written back as is.
                return Ok(SchemaPlan {
                    host: SCHEMA_DIALECT_GEMINI_SCHEMA.to_string(),
                    schema: text,
                    issues: Vec::new(),
                });
            }
            let mut preferred = Planner {
                dialect: SCHEMA_DIALECT_GEMINI_JSON_SCHEMA,
                rules: true,
                ..Planner::default()
            };
            preferred.walk(&mut root, "", true);
            if preferred.issues.is_empty() {
                return Ok(SchemaPlan {
                    host: SCHEMA_DIALECT_GEMINI_JSON_SCHEMA.to_string(),
                    schema: text,
                    issues: Vec::new(),
                });
            }
            let (mut root, text) = parse_schema_root(&site.schema)?;
            let mut fallback = Planner {
                dialect: SCHEMA_DIALECT_GEMINI_SCHEMA,
                upper: true,
                ..Planner::default()
            };
            fallback.walk(&mut root, "", true);
            if fallback.issues.is_empty() {
                return Ok(SchemaPlan {
                    host: SCHEMA_DIALECT_GEMINI_SCHEMA.to_string(),
                    schema: render(&root, &text, fallback.changed),
                    issues: Vec::new(),
                });
            }
            Ok(SchemaPlan {
                host: String::new(),
                schema: String::new(),
                issues: common_issues(&preferred.issues, &fallback.issues),
            })
        }
        other => Err(format!("ir: unsupported schema target \"{other}\"")),
    }
}

/// Configures [`plan_strict_request`].
#[derive(Clone, Debug, Default)]
pub struct StrictOptions {
    /// The target face requires a non-empty response format name (N-SC-16).
    pub response_format_name_required: bool,
    /// Names an anonymous response format.
    pub schema_fallback_name: String,
    /// The detail of the loss that refuses an anonymous response format. Empty
    /// selects [`ANONYMOUS_RESPONSE_FORMAT_LOSS_DETAIL`].
    pub anonymous_name_loss_detail: String,
}

/// The default detail of the loss that refuses an anonymous response format.
pub const ANONYMOUS_RESPONSE_FORMAT_LOSS_DETAIL: &str =
    "the target face requires a non-empty response format name";

/// The strict-schema plan of a whole request (N-SC-10). `request` is the
/// request to encode; `sites` holds, in [`request_schema_sites`] order, the
/// host and text planned for each of its sites. A refused plan has no
/// request: `losses` then holds the refusals and nothing else.
#[derive(Clone, Debug)]
pub struct StrictRequestPlan {
    pub request: Option<Request>,
    pub sites: Vec<SchemaPlan>,
    pub losses: Vec<Loss>,
    /// Host of `tools[i]`, empty when that tool has no schema.
    pub tool_hosts: Vec<String>,
    /// Host of the response format schema, empty when there is none.
    pub response_host: String,
}

impl StrictRequestPlan {
    /// The host dialect planned for `tools[index].input_schema`, or empty when
    /// that tool carries no schema site.
    pub fn tool_host(&self, index: usize) -> &str {
        self.tool_hosts.get(index).map(String::as_str).unwrap_or("")
    }

    /// The host dialect planned for the response format schema, or empty when
    /// the request carries none.
    pub fn response_format_host(&self) -> &str {
        &self.response_host
    }
}

/// Plans every schema site of a request for a target (spec/23 §7, §12). A
/// structural error of any site, or a malformed fallback name, is the error.
pub fn plan_strict_request(
    req: &Request,
    target: &str,
    options: &StrictOptions,
) -> Result<StrictRequestPlan, String> {
    if !options.schema_fallback_name.is_empty() {
        validate_schema_fallback_name(&options.schema_fallback_name)?;
    }
    let sites = request_schema_sites(req)?;
    let mut planned = Vec::with_capacity(sites.len());
    let mut losses = Vec::new();
    let mut changed = false;
    for site in &sites {
        let plan = plan_schema(site, target).map_err(|error| format!("{}: {error}", site.path))?;
        if !plan.issues.is_empty() {
            losses.extend(
                plan.issues
                    .iter()
                    .map(|issue| schema_loss(&site.path, issue)),
            );
        } else {
            changed |= plan.schema.trim() != site.schema.trim();
        }
        planned.push(plan);
    }
    // N-SC-16: an anonymous format needs a name on the faces that have one.
    let format_name = response_format_name(req);
    let anonymous = options.response_format_name_required && format_name == Some("");
    if anonymous {
        let detail = if options.anonymous_name_loss_detail.is_empty() {
            ANONYMOUS_RESPONSE_FORMAT_LOSS_DETAIL
        } else {
            &options.anonymous_name_loss_detail
        };
        if options.schema_fallback_name.is_empty() {
            losses.push(Loss {
                path: "params.response_format".to_string(),
                field: "name".to_string(),
                reason: LossReason::UnsupportedSemantic,
                detail: detail.to_string(),
            });
        }
    }
    if !losses.is_empty() {
        return Ok(StrictRequestPlan {
            request: None,
            sites: Vec::new(),
            losses,
            tool_hosts: Vec::new(),
            response_host: String::new(),
        });
    }
    let (tool_hosts, response_host) = schema_hosts(req, &sites, &planned);
    if !changed && !(anonymous && !options.schema_fallback_name.is_empty()) {
        return Ok(StrictRequestPlan {
            request: Some(req.clone()),
            sites: planned,
            losses: Vec::new(),
            tool_hosts,
            response_host,
        });
    }
    // The plan never edits the caller's request: rewrite into a clone.
    let mut out = req.clone();
    for (site, plan) in sites.iter().zip(&planned) {
        if let Some(index) = tool_site_index(&site.path)
            && let Some(tool) = out.tools.as_mut().and_then(|tools| tools.get_mut(index))
            && (tool.input_schema.as_ref().map(Value::to_string).as_deref() != Some(&plan.schema)
                || tool.input_schema_raw.as_deref() != Some(plan.schema.as_str()))
        {
            tool.input_schema = Some(schema_value_from_text(&plan.schema, &site.path, "tools")?);
            tool.input_schema_raw = Some(plan.schema.clone());
            continue;
        }
        if let Some(params) = out.params.as_mut()
            && let Some(ResponseFormat::JsonSchema {
                schema, schema_raw, ..
            }) = params.response_format.as_mut()
        {
            *schema_raw = Some(plan.schema.clone());
            let Value::Object(object) =
                schema_value_from_text(&plan.schema, &site.path, "response format")?
            else {
                continue;
            };
            *schema = object;
        }
    }
    if anonymous
        && !options.schema_fallback_name.is_empty()
        && let Some(params) = out.params.as_mut()
        && let Some(ResponseFormat::JsonSchema { name, .. }) = params.response_format.as_mut()
    {
        *name = options.schema_fallback_name.clone();
    }
    Ok(StrictRequestPlan {
        request: Some(out),
        sites: planned,
        losses: Vec::new(),
        tool_hosts,
        response_host,
    })
}

fn schema_hosts(
    req: &Request,
    sites: &[SchemaSite],
    planned: &[SchemaPlan],
) -> (Vec<String>, String) {
    let mut hosts = vec![String::new(); req.tools.as_ref().map(Vec::len).unwrap_or(0)];
    let mut response = String::new();
    for (site, plan) in sites.iter().zip(planned) {
        if let Some(index) = tool_site_index(&site.path) {
            if let Some(slot) = hosts.get_mut(index) {
                *slot = plan.host.clone();
            }
        } else if site.path == "params.response_format.schema" {
            response = plan.host.clone();
        }
    }
    (hosts, response)
}

/// The response format name when the request carries a json_schema format.
fn response_format_name(req: &Request) -> Option<&str> {
    match req
        .params
        .as_ref()
        .and_then(|params| params.response_format.as_ref())
    {
        Some(ResponseFormat::JsonSchema { name, .. }) => Some(name),
        _ => None,
    }
}

/// Maps `tools[i].input_schema` back to `i`.
fn tool_site_index(path: &str) -> Option<usize> {
    let rest = path
        .strip_prefix("tools[")?
        .strip_suffix("].input_schema")?;
    rest.parse().ok()
}

// --- the lossless parse (N-SC-13) -----------------------------------------

/// One node of the lossless parse: every scalar keeps its token verbatim and
/// every object keeps its member order.
enum Node {
    Object {
        members: Vec<(String, String, Node)>,
    },
    Array {
        items: Vec<Node>,
    },
    Scalar {
        raw: String,
        text: String,
        kind: ScalarKind,
    },
}

#[derive(Clone, Copy, PartialEq, Eq)]
enum ScalarKind {
    String,
    Number,
    True,
    False,
    Null,
}

impl Node {
    fn scalar(&self) -> Option<(&str, &str, ScalarKind)> {
        match self {
            Node::Scalar { raw, text, kind } => Some((raw, text, *kind)),
            _ => None,
        }
    }

    fn is_string(&self) -> bool {
        matches!(self.scalar(), Some((_, _, ScalarKind::String)))
    }

    fn is_kind(&self, kind: ScalarKind) -> bool {
        matches!(self.scalar(), Some((_, _, found)) if found == kind)
    }

    fn members(&self) -> Option<&[(String, String, Node)]> {
        match self {
            Node::Object { members } => Some(members),
            _ => None,
        }
    }

    fn members_mut(&mut self) -> Option<&mut Vec<(String, String, Node)>> {
        match self {
            Node::Object { members } => Some(members),
            _ => None,
        }
    }

    fn items(&self) -> Option<&[Node]> {
        match self {
            Node::Array { items } => Some(items),
            _ => None,
        }
    }
}

/// Parses one schema site. The root must be a JSON object.
fn parse_schema_root(raw: &str) -> Result<(Node, String), String> {
    let text = raw.trim().to_string();
    if !text.starts_with('{') {
        return Err("ir: schema must be a JSON object".to_string());
    }
    let mut parser = Parser {
        src: text.as_bytes(),
        pos: 0,
        depth: 0,
    };
    let root = parser.parse_value()?;
    parser.skip_space();
    if parser.pos != parser.src.len() {
        return Err("ir: invalid schema JSON: trailing data".to_string());
    }
    if root.members().is_none() {
        return Err("ir: schema must be a JSON object".to_string());
    }
    Ok((root, text))
}

enum SourceMatch {
    Yes,
    No,
    Invalid,
}

/// Compares a schema's retained text with its value. serde_json rejects a
/// 128-level schema that N-SC-12 still accepts, so that boundary is the
/// planner's parser; only a deeper schema is a depth error. A repeated member
/// name is a structural error too, never a silent fall back to the merged
/// value.
fn classify_schema_source(raw: &str, value: &Value) -> Result<SourceMatch, String> {
    let node = match parse_schema_root(raw) {
        Ok((node, _)) => node,
        Err(error)
            if error.contains("schema nesting exceeds")
                || error.contains("repeats member name") =>
        {
            return Err(error);
        }
        Err(_) => return Ok(SourceMatch::Invalid),
    };
    match serde_json::from_str::<Value>(raw) {
        Ok(parsed) => Ok(if &parsed == value {
            SourceMatch::Yes
        } else {
            SourceMatch::No
        }),
        Err(error) if serde_hit_recursion_limit(&error) => {
            Ok(if node_matches_value(&node, value) {
                SourceMatch::Yes
            } else {
                SourceMatch::No
            })
        }
        Err(_) => Ok(SourceMatch::Invalid),
    }
}

fn schema_source_matches(raw: &str, value: &Value) -> Result<SourceMatch, String> {
    classify_schema_source(raw, value)
}

/// Reports whether `text` still describes `value`, at the schema depth
/// boundary. Used to confirm a wire slot holds the schema a source text
/// belongs to before splicing (N-SC-13).
pub fn schema_source_matches_value(text: &str, value: &Value) -> bool {
    matches!(schema_source_matches(text, value), Ok(SourceMatch::Yes))
}

/// Verifies `raw` still describes `value` for a splice back onto the wire.
/// The error names the reason: mismatch, invalid JSON, or a depth violation.
pub fn verify_schema_source(raw: &str, value: &Value) -> Result<(), String> {
    match classify_schema_source(raw, value)? {
        SourceMatch::Yes => Ok(()),
        SourceMatch::No => Err("schema source does not match its value".to_string()),
        SourceMatch::Invalid => Err("schema source is not valid JSON".to_string()),
    }
}

fn serde_hit_recursion_limit(error: &serde_json::Error) -> bool {
    error.is_syntax() && error.to_string().contains("recursion limit exceeded")
}

/// Builds a `Value` from the planner's lossless parse. serde_json's recursion
/// cap rejects a 128-level document that N-SC-12 accepts, so a rewrite of such
/// a schema takes its value from this parse instead (N-SC-12, N-SC-13).
fn node_to_value(node: &Node) -> Option<Value> {
    match node {
        Node::Object { members } => {
            let mut map = serde_json::Map::new();
            for (name, _, child) in members {
                map.insert(name.clone(), node_to_value(child)?);
            }
            Some(Value::Object(map))
        }
        Node::Array { items } => {
            let mut values = Vec::with_capacity(items.len());
            for item in items {
                values.push(node_to_value(item)?);
            }
            Some(Value::Array(values))
        }
        Node::Scalar { kind, raw, text } => match kind {
            ScalarKind::String => Some(Value::String(text.clone())),
            ScalarKind::Number => serde_json::from_str(raw).ok(),
            ScalarKind::True => Some(Value::Bool(true)),
            ScalarKind::False => Some(Value::Bool(false)),
            ScalarKind::Null => Some(Value::Null),
        },
    }
}

/// Parses schema text into a `Value`, falling back to the planner's parser
/// when serde_json's recursion cap rejects depth the dialect still allows.
fn schema_value_from_text(text: &str, site_path: &str, what: &str) -> Result<Value, String> {
    match serde_json::from_str::<Value>(text) {
        Ok(value) => Ok(value),
        Err(error) if serde_hit_recursion_limit(&error) => {
            let (root, _) =
                parse_schema_root(text).map_err(|error| format!("{site_path}: {what}: {error}"))?;
            node_to_value(&root)
                .ok_or_else(|| format!("{site_path}: {what}: the rewritten schema is not JSON"))
        }
        Err(error) => Err(format!(
            "{site_path}: {what}: rewritten schema is not JSON: {error}"
        )),
    }
}

fn node_matches_value(node: &Node, value: &Value) -> bool {
    match (node, value) {
        (Node::Object { members }, Value::Object(map)) => {
            members.len() == map.len()
                && members.iter().all(|(name, _, child)| {
                    map.get(name)
                        .is_some_and(|found| node_matches_value(child, found))
                })
        }
        (Node::Array { items }, Value::Array(values)) => {
            items.len() == values.len()
                && items
                    .iter()
                    .zip(values)
                    .all(|(item, found)| node_matches_value(item, found))
        }
        (Node::Scalar { kind, text, raw }, value) => match kind {
            ScalarKind::String => matches!(value, Value::String(found) if found == text),
            ScalarKind::Number => value.as_number().is_some_and(|number| {
                // Exact equality on the numbers' canonical tokens. Float
                // rounding would call distinct integers equal (and bless a
                // stale token); the serde token form also treats 1E+2 and
                // 1e+2, or -0 and 0, as the same number (N-SC-13).
                serde_json::from_str::<serde_json::Number>(raw)
                    .map(|parsed| parsed == *number)
                    .unwrap_or(false)
            }),
            ScalarKind::True => matches!(value, Value::Bool(true)),
            ScalarKind::False => matches!(value, Value::Bool(false)),
            ScalarKind::Null => value.is_null(),
        },
        _ => false,
    }
}

struct Parser<'a> {
    src: &'a [u8],
    pos: usize,
    depth: usize,
}

impl<'a> Parser<'a> {
    fn parse_value(&mut self) -> Result<Node, String> {
        self.skip_space();
        // N-SC-12 counts objects and arrays. A scalar inside a container does
        // not add a level.
        let container = matches!(self.peek(), Some(b'{' | b'['));
        if container {
            self.depth += 1;
            if self.depth > SCHEMA_MAX_DEPTH {
                return Err(format!(
                    "ir: schema nesting exceeds {SCHEMA_MAX_DEPTH} levels"
                ));
            }
        }
        let node = match self.peek() {
            Some(b'{') => self.parse_object(),
            Some(b'[') => self.parse_array(),
            Some(b'"') => self.parse_string(),
            Some(b't') => self.parse_literal("true", ScalarKind::True),
            Some(b'f') => self.parse_literal("false", ScalarKind::False),
            Some(b'n') => self.parse_literal("null", ScalarKind::Null),
            Some(b'-') | Some(b'0'..=b'9') => self.parse_number(),
            _ => Err("ir: invalid schema JSON: unexpected token".to_string()),
        };
        if container {
            self.depth -= 1;
        }
        node
    }

    fn parse_object(&mut self) -> Result<Node, String> {
        self.bump(b'{')?;
        let mut members = Vec::new();
        let mut seen = Vec::new();
        loop {
            self.skip_space();
            if self.peek() == Some(b'}') {
                self.pos += 1;
                break;
            }
            if !members.is_empty() {
                self.bump(b',')?;
                self.skip_space();
            }
            let (raw, name) = self.parse_string_token()?;
            if seen.iter().any(|seen: &String| seen == &name) {
                return Err(format!("ir: schema repeats member name \"{name}\""));
            }
            seen.push(name.clone());
            self.skip_space();
            self.bump(b':')?;
            let value = self.parse_value()?;
            members.push((name, raw, value));
        }
        Ok(Node::Object { members })
    }

    fn parse_array(&mut self) -> Result<Node, String> {
        self.bump(b'[')?;
        let mut items = Vec::new();
        loop {
            self.skip_space();
            if self.peek() == Some(b']') {
                self.pos += 1;
                break;
            }
            if !items.is_empty() {
                self.bump(b',')?;
            }
            items.push(self.parse_value()?);
        }
        Ok(Node::Array { items })
    }

    fn parse_string(&mut self) -> Result<Node, String> {
        let (raw, text) = self.parse_string_token()?;
        Ok(Node::Scalar {
            raw,
            text,
            kind: ScalarKind::String,
        })
    }

    /// Reads one JSON string token and returns the token verbatim plus the
    /// decoded text.
    fn parse_string_token(&mut self) -> Result<(String, String), String> {
        let start = self.pos;
        self.bump(b'"')?;
        let mut text = String::new();
        loop {
            let byte = self.next()?;
            match byte {
                b'"' => break,
                b'\\' => {
                    let escaped = self.next()?;
                    match escaped {
                        b'"' | b'\\' | b'/' => text.push(escaped as char),
                        b'b' => text.push('\u{0008}'),
                        b'f' => text.push('\u{000c}'),
                        b'n' => text.push('\n'),
                        b'r' => text.push('\r'),
                        b't' => text.push('\t'),
                        b'u' => text.push(self.parse_hex_escape()?),
                        _ => return Err("ir: invalid schema JSON: bad string escape".to_string()),
                    }
                }
                0x00..=0x1f => {
                    return Err("ir: invalid schema JSON: raw control character".to_string());
                }
                _ => {
                    let width = utf8_width(byte);
                    let mut buf = [byte, 0, 0, 0];
                    for slot in buf.iter_mut().take(width).skip(1) {
                        *slot = self.next()?;
                    }
                    text.push_str(
                        std::str::from_utf8(&buf[..width])
                            .map_err(|_| "ir: invalid schema JSON: bad UTF-8".to_string())?,
                    );
                }
            }
        }
        Ok((bytes_to_string(&self.src[start..self.pos])?, text))
    }

    fn parse_hex_escape(&mut self) -> Result<char, String> {
        let mut unit = 0u32;
        for _ in 0..4 {
            unit = (unit << 4) | hex_value(self.next()?)?;
        }
        // A surrogate pair is one character.
        if (0xD800..=0xDBFF).contains(&unit) {
            if self.peek() == Some(b'\\') {
                self.pos += 1;
                if self.peek() == Some(b'u') {
                    self.pos += 1;
                    let mut low = 0u32;
                    for _ in 0..4 {
                        low = (low << 4) | hex_value(self.next()?)?;
                    }
                    if (0xDC00..=0xDFFF).contains(&low) {
                        let code = 0x10000 + ((unit - 0xD800) << 10) + (low - 0xDC00);
                        return char::from_u32(code)
                            .ok_or_else(|| "ir: invalid schema JSON: bad escape".to_string());
                    }
                }
            }
            return Err("ir: invalid schema JSON: lone surrogate".to_string());
        }
        char::from_u32(unit).ok_or_else(|| "ir: invalid schema JSON: bad escape".to_string())
    }

    fn parse_literal(&mut self, literal: &str, kind: ScalarKind) -> Result<Node, String> {
        let bytes = literal.as_bytes();
        if self.src[self.pos..].starts_with(bytes) {
            self.pos += bytes.len();
            return Ok(Node::Scalar {
                raw: literal.to_string(),
                text: String::new(),
                kind,
            });
        }
        Err("ir: invalid schema JSON: unexpected token".to_string())
    }

    fn parse_number(&mut self) -> Result<Node, String> {
        let start = self.pos;
        if self.peek() == Some(b'-') {
            self.pos += 1;
        }
        match self.peek() {
            Some(b'0') => self.pos += 1,
            Some(b'1'..=b'9') => {
                while matches!(self.peek(), Some(b'0'..=b'9')) {
                    self.pos += 1;
                }
            }
            _ => return Err("ir: invalid schema JSON: bad number".to_string()),
        }
        if self.peek() == Some(b'.') {
            self.pos += 1;
            if !matches!(self.peek(), Some(b'0'..=b'9')) {
                return Err("ir: invalid schema JSON: bad number".to_string());
            }
            while matches!(self.peek(), Some(b'0'..=b'9')) {
                self.pos += 1;
            }
        }
        if matches!(self.peek(), Some(b'e' | b'E')) {
            self.pos += 1;
            if matches!(self.peek(), Some(b'+' | b'-')) {
                self.pos += 1;
            }
            if !matches!(self.peek(), Some(b'0'..=b'9')) {
                return Err("ir: invalid schema JSON: bad number".to_string());
            }
            while matches!(self.peek(), Some(b'0'..=b'9')) {
                self.pos += 1;
            }
        }
        Ok(Node::Scalar {
            raw: bytes_to_string(&self.src[start..self.pos])?,
            text: String::new(),
            kind: ScalarKind::Number,
        })
    }

    fn skip_space(&mut self) {
        while matches!(self.peek(), Some(b' ' | b'\t' | b'\r' | b'\n')) {
            self.pos += 1;
        }
    }

    fn bump(&mut self, expected: u8) -> Result<(), String> {
        self.skip_space();
        if self.peek() == Some(expected) {
            self.pos += 1;
            Ok(())
        } else {
            Err("ir: invalid schema JSON: unexpected token".to_string())
        }
    }

    fn peek(&self) -> Option<u8> {
        self.src.get(self.pos).copied()
    }

    fn next(&mut self) -> Result<u8, String> {
        let byte = self
            .peek()
            .ok_or_else(|| "ir: invalid schema JSON: unexpected end".to_string())?;
        self.pos += 1;
        Ok(byte)
    }
}

fn utf8_width(byte: u8) -> usize {
    match byte {
        0x00..=0x7f => 1,
        0xc0..=0xdf => 2,
        0xe0..=0xef => 3,
        0xf0..=0xf7 => 4,
        _ => 1,
    }
}

fn hex_value(byte: u8) -> Result<u32, String> {
    match byte {
        b'0'..=b'9' => Ok(u32::from(byte - b'0')),
        b'a'..=b'f' => Ok(u32::from(byte - b'a') + 10),
        b'A'..=b'F' => Ok(u32::from(byte - b'A') + 10),
        _ => Err("ir: invalid schema JSON: bad hex escape".to_string()),
    }
}

fn bytes_to_string(bytes: &[u8]) -> Result<String, String> {
    std::str::from_utf8(bytes)
        .map(str::to_string)
        .map_err(|_| "ir: invalid schema JSON: bad UTF-8".to_string())
}

/// Serializes a parsed schema compactly: members in source order and scalar
/// tokens verbatim (N-SC-13).
fn write_node(out: &mut String, node: &Node) {
    match node {
        Node::Scalar { raw, .. } => out.push_str(raw),
        Node::Array { items } => {
            out.push('[');
            for (index, item) in items.iter().enumerate() {
                if index > 0 {
                    out.push(',');
                }
                write_node(out, item);
            }
            out.push(']');
        }
        Node::Object { members } => {
            out.push('{');
            for (index, (_, raw, value)) in members.iter().enumerate() {
                if index > 0 {
                    out.push(',');
                }
                out.push_str(raw);
                out.push(':');
                write_node(out, value);
            }
            out.push('}');
        }
    }
}

/// Keeps the original text unless a rule changed the schema.
fn render(root: &Node, text: &str, changed: bool) -> String {
    if !changed {
        return text.to_string();
    }
    let mut out = String::new();
    write_node(&mut out, root);
    out
}

/// Escapes a property name for an RFC 6901 pointer token.
fn escape_pointer(name: &str) -> String {
    name.replace('~', "~0").replace('/', "~1")
}

// --- the walk --------------------------------------------------------------

#[derive(Default)]
struct Planner {
    dialect: &'static str,
    /// Source gemini-schema to json-schema: apply R1–R5.
    rewrite: bool,
    /// Source json-schema to gemini-schema: apply R1.
    upper: bool,
    /// Apply the Table GJ structural rules (N-SC-6).
    rules: bool,
    issues: Vec<SchemaIssue>,
    changed: bool,
}

impl Planner {
    fn issue(&mut self, pointer: &str, keyword: &str, detail: String) {
        self.issues.push(SchemaIssue {
            pointer: pointer.to_string(),
            keyword: keyword.to_string(),
            detail,
        });
    }

    /// Checks one subschema. Members are visited in document order and the
    /// edits of the rewriting modes are applied after the visit, so a rule
    /// can look at a sibling wherever it appears.
    fn walk(&mut self, node: &mut Node, pointer: &str, at_root: bool) {
        let Some(members) = node.members_mut() else {
            return;
        };
        // type_state: 0 absent, 1 one type name, 2 a type array, 3 rejected.
        let mut type_state = 0;
        // Type issues are found first because nullable needs the rewritten type,
        // then emitted when the walk reaches type (N-SC-11 document order).
        let mut deferred_type = Vec::new();
        if let Some(index) = member_index(members, "type") {
            if self.rewrite {
                let saved = std::mem::take(&mut self.issues);
                let at = format!("{pointer}/type");
                if let Some(value) = self.rewrite_type(&members[index].2, &at) {
                    members[index].2 = value;
                }
                if members[index]
                    .2
                    .items()
                    .is_some_and(|items| items.is_empty())
                    && self.issues.is_empty()
                {
                    self.issue(&at, "type", invalid_value("type"));
                }
                deferred_type = std::mem::take(&mut self.issues);
                self.issues = saved;
                type_state = match () {
                    () if !deferred_type.is_empty() => 3,
                    () if members[index].2.is_string() => 1,
                    () => 2,
                };
            } else if self.upper {
                // R1: only a lowercase type name is rewritten; anything else is
                // left for Table G to judge.
                if let Some((_, text, ScalarKind::String)) = members[index].2.scalar()
                    && TYPE_NAMES.contains(&text)
                {
                    members[index].2 = string_node(text.to_ascii_uppercase());
                    self.changed = true;
                }
            }
        }
        let mut drop_format = false;
        let mut drop_nullable = false;
        let mut widen_type = false;
        let mut children: Vec<(String, ChildIndex)> = Vec::new();
        let keywords: Vec<String> = members.iter().map(|(name, _, _)| name.clone()).collect();
        for (index, keyword) in keywords.iter().enumerate() {
            let at = format!("{pointer}/{}", escape_pointer(keyword));
            if self.rewrite {
                if keyword == "type" {
                    self.issues.append(&mut deferred_type);
                    continue;
                }
                if keyword == "nullable" {
                    let value = &members[index].2;
                    match () {
                        () if value.is_kind(ScalarKind::False) => drop_nullable = true,
                        () if !value.is_kind(ScalarKind::True) => {
                            self.issue(&at, "nullable", invalid_value("nullable"));
                        }
                        () if type_state == 1 => {
                            widen_type = true;
                            drop_nullable = true;
                        }
                        () if type_state == 0 || type_state == 2 => {
                            self.issue(&at, "nullable", NULLABLE_DETAIL.to_string());
                            drop_nullable = true;
                        }
                        () => {
                            // A rejected type already reported its own issue.
                            drop_nullable = true;
                        }
                    }
                    continue;
                }
                if keyword == "format" {
                    let enum_marker = members[index]
                        .2
                        .scalar()
                        .map(|(_, text, kind)| (text, kind) == ("enum", ScalarKind::String))
                        == Some(true)
                        && member_is_array(members, "enum");
                    if enum_marker {
                        drop_format = true;
                    } else {
                        self.issue(&at, "format", no_equivalent("format"));
                    }
                    continue;
                }
                if INTEGER_KEYWORDS.contains(&keyword.as_str())
                    && let Some((_, text, ScalarKind::String)) = members[index].2.scalar()
                    && integer_text(text)
                {
                    members[index].2 = number_node(text);
                    self.changed = true;
                    continue;
                }
            }
            let shape = shape_table(self.dialect).get(keyword.as_str());
            let Some(shape) = shape else {
                self.issue(&at, keyword, no_equivalent(keyword));
                continue;
            };
            children.extend(self.check_shape(&members[index].2, shape, &at, keyword, index));
        }
        // Walk before removing members. Child indexes address the object as it
        // was checked; deleting nullable/format first makes them point at the
        // wrong member, or off the end.
        if self.rules {
            let members = node.members().expect("walked an object");
            if let Some(reference) = member_index(members, "$ref") {
                for (index, (keyword, _, _)) in members.iter().enumerate() {
                    if index != reference && !keyword.starts_with('$') {
                        self.issue(pointer, "$ref", REF_SIBLING_DETAIL.to_string());
                        break;
                    }
                }
            }
            if !at_root && member_index(members, "$defs").is_some() {
                self.issue(
                    &format!("{pointer}/$defs"),
                    "$defs",
                    DEFS_ROOT_DETAIL.to_string(),
                );
            }
        }
        for (child_pointer, child_index) in children {
            let members = node.members_mut().expect("walked an object");
            self.walk_child(members, child_index, &child_pointer);
        }
        if self.rewrite && (drop_format || drop_nullable || widen_type) {
            let members = node.members_mut().expect("walked an object");
            if drop_format {
                remove_member(members, "format");
            }
            if drop_nullable {
                remove_member(members, "nullable");
            }
            if widen_type {
                let index = member_index(members, "type").expect("type present");
                let current =
                    std::mem::replace(&mut members[index].2, string_node("null".to_string()));
                members[index].2 = Node::Array {
                    items: vec![current, string_node("null".to_string())],
                };
            }
            self.changed = true;
        }
    }

    /// Continues the walk into the subschema a shape check located. A child
    /// index addresses either an object member or an element of a member that
    /// is an array of schemas.
    fn walk_child(
        &mut self,
        members: &mut [(String, String, Node)],
        child: ChildIndex,
        pointer: &str,
    ) {
        match child {
            ChildIndex::Member(index) => self.walk(&mut members[index].2, pointer, false),
            ChildIndex::Element(index, element) => {
                if let Node::Array { items } = &mut members[index].2 {
                    self.walk(&mut items[element], pointer, false);
                }
            }
            ChildIndex::Nested(index, child) => {
                if let Node::Object { members } = &mut members[index].2 {
                    self.walk(&mut members[child].2, pointer, false);
                }
            }
        }
    }

    /// Applies R1 and R5 to a type member of a Gemini source and returns its
    /// replacement, or `None` when the member stays as it is.
    fn rewrite_type(&mut self, value: &Node, at: &str) -> Option<Node> {
        let convert = |planner: &mut Planner, text: &str| -> Option<String> {
            let name = text.to_ascii_lowercase();
            if name == "type_unspecified" {
                planner.issue(at, "type", TYPE_UNSPECIFIED_DETAIL.to_string());
                return None;
            }
            if !TYPE_NAMES.contains(&name.as_str()) {
                planner.issue(at, "type", invalid_value("type"));
                return None;
            }
            Some(name)
        };
        match value {
            Node::Scalar {
                text,
                kind: ScalarKind::String,
                ..
            } => {
                let name = convert(self, text)?;
                if name == *text {
                    return None;
                }
                self.changed = true;
                Some(string_node(name))
            }
            Node::Array { items } => {
                let mut rewritten = Vec::new();
                let mut changed = false;
                for item in items {
                    let Some((_, text, ScalarKind::String)) = item.scalar() else {
                        self.issue(at, "type", invalid_value("type"));
                        return None;
                    };
                    let name = convert(self, text)?;
                    if name == text {
                        rewritten.push(clone_node(item));
                        continue;
                    }
                    changed = true;
                    rewritten.push(string_node(name));
                }
                if !changed {
                    return None;
                }
                self.changed = true;
                Some(Node::Array { items: rewritten })
            }
            Node::Scalar { .. } | Node::Object { .. } => {
                self.issue(at, "type", invalid_value("type"));
                None
            }
        }
    }

    /// Validates one member's value against its shape and returns the
    /// subschemas the walk continues into.
    fn check_shape(
        &mut self,
        value: &Node,
        shape: Shape,
        at: &str,
        keyword: &str,
        member: usize,
    ) -> Vec<(String, ChildIndex)> {
        match value {
            Node::Object { members } => match shape {
                Shape::Any => Vec::new(),
                Shape::Schemas => members
                    .iter()
                    .enumerate()
                    .filter_map(|(index, (name, _, child))| {
                        let at_child = format!("{at}/{}", escape_pointer(name));
                        if child.members().is_some() {
                            Some((at_child, ChildIndex::Nested(member, index)))
                        } else {
                            self.issue(&at_child, keyword, not_object(keyword));
                            None
                        }
                    })
                    .collect(),
                Shape::StringMapArrays => {
                    for (name, _, child) in members {
                        let at_child = format!("{at}/{}", escape_pointer(name));
                        let valid = child.items().is_some_and(|items| {
                            !items.is_empty() && items.iter().all(Node::is_string)
                        });
                        if !valid {
                            self.issue(&at_child, keyword, invalid_value(keyword));
                        }
                    }
                    Vec::new()
                }
                Shape::Schema | Shape::BooleanOrSchema => {
                    vec![(at.to_string(), ChildIndex::Member(member))]
                }
                _ => {
                    self.issue(at, keyword, invalid_value(keyword));
                    Vec::new()
                }
            },
            Node::Array { items } => match shape {
                Shape::Any | Shape::Array | Shape::Enum => Vec::new(),
                Shape::StringArray | Shape::NonEmptyStringArray | Shape::EnumScalars => {
                    if shape == Shape::NonEmptyStringArray && items.is_empty() {
                        self.issue(at, keyword, invalid_value(keyword));
                        return Vec::new();
                    }
                    for item in items {
                        let string = item.is_string();
                        let number =
                            shape == Shape::EnumScalars && item.is_kind(ScalarKind::Number);
                        if !string && !number {
                            self.issue(at, keyword, invalid_value(keyword));
                            break;
                        }
                    }
                    Vec::new()
                }
                Shape::Type => {
                    if items.is_empty() {
                        self.issue(at, keyword, invalid_value(keyword));
                        return Vec::new();
                    }
                    for item in items {
                        match item.scalar() {
                            Some((_, text, ScalarKind::String))
                                if text.eq_ignore_ascii_case("type_unspecified") =>
                            {
                                self.issue(at, keyword, TYPE_UNSPECIFIED_DETAIL.to_string());
                            }
                            Some((_, text, ScalarKind::String)) if TYPE_NAMES.contains(&text) => {}
                            _ => {
                                self.issue(at, keyword, invalid_value(keyword));
                            }
                        }
                    }
                    Vec::new()
                }
                Shape::SchemaArray => items
                    .iter()
                    .enumerate()
                    .filter_map(|(element, item)| {
                        let at_item = format!("{at}/{element}");
                        if item.members().is_some() {
                            Some((at_item, ChildIndex::Element(member, element)))
                        } else {
                            self.issue(&at_item, keyword, not_object(keyword));
                            None
                        }
                    })
                    .collect(),
                _ => {
                    self.issue(at, keyword, invalid_value(keyword));
                    Vec::new()
                }
            },
            Node::Scalar { raw, text, kind } => {
                let valid = match shape {
                    Shape::Any => true,
                    Shape::String => *kind == ScalarKind::String,
                    // additionalProperties is a boolean or a schema; the object
                    // case returned above.
                    Shape::Boolean | Shape::BooleanOrSchema => {
                        matches!(*kind, ScalarKind::True | ScalarKind::False)
                    }
                    Shape::Number => *kind == ScalarKind::Number,
                    Shape::PositiveNumber => *kind == ScalarKind::Number && number_positive(raw),
                    Shape::Integer => *kind == ScalarKind::Number && number_non_negative(raw),
                    Shape::Type | Shape::TypeUpper => {
                        if *kind == ScalarKind::String
                            && text.eq_ignore_ascii_case("type_unspecified")
                        {
                            self.issue(at, keyword, TYPE_UNSPECIFIED_DETAIL.to_string());
                            return Vec::new();
                        }
                        *kind == ScalarKind::String && type_name_spelled(text, self.dialect)
                    }
                    Shape::Schemas | Shape::Schema | Shape::SchemaArray => {
                        // A schema position that holds a scalar (N-SC-7).
                        self.issue(at, keyword, not_object(keyword));
                        return Vec::new();
                    }
                    Shape::Enum
                    | Shape::EnumScalars
                    | Shape::StringMapArrays
                    | Shape::Array
                    | Shape::StringArray
                    | Shape::NonEmptyStringArray => false,
                };
                if !valid {
                    self.issue(at, keyword, invalid_value(keyword));
                }
                Vec::new()
            }
        }
    }
}

/// Where a subschema lives inside the object being walked.
#[derive(Clone)]
enum ChildIndex {
    /// The member itself is the subschema.
    Member(usize),
    /// An element of a member that is an array of schemas.
    Element(usize, usize),
    /// A member of an object-valued member: the map member, then the child
    /// member inside it. `properties` and its siblings walk this way.
    Nested(usize, usize),
}

fn member_index(members: &[(String, String, Node)], name: &str) -> Option<usize> {
    members.iter().position(|(key, _, _)| key == name)
}

fn remove_member(members: &mut Vec<(String, String, Node)>, name: &str) {
    if let Some(index) = member_index(members, name) {
        members.remove(index);
    }
}

fn member_is_array(members: &[(String, String, Node)], name: &str) -> bool {
    member_index(members, name).is_some_and(|index| members[index].2.items().is_some())
}

fn string_node(text: String) -> Node {
    Node::Scalar {
        raw: serde_json::to_string(&text).expect("a string is always valid JSON"),
        text,
        kind: ScalarKind::String,
    }
}

fn number_node(text: &str) -> Node {
    Node::Scalar {
        raw: text.to_string(),
        text: String::new(),
        kind: ScalarKind::Number,
    }
}

fn clone_node(node: &Node) -> Node {
    match node {
        Node::Scalar { raw, text, kind } => Node::Scalar {
            raw: raw.clone(),
            text: text.clone(),
            kind: *kind,
        },
        Node::Array { items } => Node::Array {
            items: items.iter().map(clone_node).collect(),
        },
        Node::Object { members } => Node::Object {
            members: members
                .iter()
                .map(|(name, raw, value)| (name.clone(), raw.clone(), clone_node(value)))
                .collect(),
        },
    }
}

/// Reports whether `text` is a usable type name spelled as the dialect writes
/// it (spec/23 §5–§6).
fn type_name_spelled(text: &str, dialect: &str) -> bool {
    if dialect == SCHEMA_DIALECT_GEMINI_SCHEMA {
        return text == text.to_ascii_uppercase()
            && TYPE_NAMES.contains(&text.to_ascii_lowercase().as_str());
    }
    TYPE_NAMES.contains(&text)
}

/// Reports whether `text` is the digits of a non-negative integer (R4).
fn integer_text(text: &str) -> bool {
    let digits = text.bytes().all(|byte| byte.is_ascii_digit());
    digits && !text.is_empty() && !(text.len() > 1 && text.starts_with('0'))
}

/// Reports whether a number token is an integer that is not negative
/// (spec/23 §5): no exponent, an all-zero fraction part, and a value that is
/// not below zero.
fn number_non_negative(token: &str) -> bool {
    let negative = token.starts_with('-');
    let digits = token.trim_start_matches('-');
    if digits.contains(['e', 'E']) {
        return false;
    }
    let (integer, fraction) = digits.split_once('.').unwrap_or((digits, ""));
    !integer.is_empty()
        && !fraction.contains(|ch: char| ('1'..='9').contains(&ch))
        && !(negative && integer.contains(|ch: char| ('1'..='9').contains(&ch)))
}

/// Reports whether a number token is greater than zero.
fn number_positive(token: &str) -> bool {
    if token.starts_with('-') {
        return false;
    }
    let significand = token.split(['e', 'E']).next().unwrap_or(token);
    significand.contains(|ch: char| ('1'..='9').contains(&ch))
}

/// The value shape a keyword table assigns.
#[derive(Clone, Copy, PartialEq, Eq)]
enum Shape {
    Any,
    String,
    Boolean,
    Number,
    PositiveNumber,
    Integer,
    Array,
    StringArray,
    NonEmptyStringArray,
    StringMapArrays,
    Enum,
    EnumScalars,
    Type,
    TypeUpper,
    Schema,
    BooleanOrSchema,
    Schemas,
    SchemaArray,
}

/// Table J (N-SC-4).
fn shape_json_schema(keyword: &str) -> Option<Shape> {
    use Shape::*;
    Some(match keyword {
        "$id" | "$schema" | "$ref" | "$anchor" | "$dynamicRef" | "$dynamicAnchor" | "$comment"
        | "pattern" | "format" | "contentEncoding" | "contentMediaType" | "title"
        | "description" => String,
        "$defs" | "definitions" | "properties" | "patternProperties" | "dependentSchemas" => {
            Schemas
        }
        "items"
        | "contains"
        | "propertyNames"
        | "unevaluatedItems"
        | "unevaluatedProperties"
        | "not"
        | "if"
        | "then"
        | "else"
        | "contentSchema" => Schema,
        "additionalProperties" => BooleanOrSchema,
        "prefixItems" | "allOf" | "anyOf" | "oneOf" => SchemaArray,
        "type" => Type,
        "const" | "default" => Any,
        "enum" => Enum,
        "multipleOf" => PositiveNumber,
        "maximum" | "minimum" | "exclusiveMaximum" | "exclusiveMinimum" => Number,
        "maxLength" | "minLength" | "maxItems" | "minItems" | "maxContains" | "minContains"
        | "maxProperties" | "minProperties" => Integer,
        "uniqueItems" | "deprecated" | "readOnly" | "writeOnly" => Boolean,
        "required" => NonEmptyStringArray,
        "dependentRequired" => StringMapArrays,
        "examples" => Array,
        _ => return None,
    })
}

/// Table G (N-SC-5). A type reaches this table after R1, so it is the single
/// uppercase name the host documents.
fn shape_gemini_schema(keyword: &str) -> Option<Shape> {
    use Shape::*;
    Some(match keyword {
        "type" => TypeUpper,
        "format" | "title" | "description" | "pattern" => String,
        "nullable" => Boolean,
        "enum" | "propertyOrdering" => StringArray,
        "items" => Schema,
        "maxItems" | "minItems" | "minProperties" | "maxProperties" | "maxLength" | "minLength" => {
            Integer
        }
        "properties" => Schemas,
        "required" => NonEmptyStringArray,
        "minimum" | "maximum" => Number,
        "example" | "default" => Any,
        "anyOf" => SchemaArray,
        _ => return None,
    })
}

/// Table GJ (N-SC-6): a fixed keyword list whose shapes follow Table J, with
/// enum limited to strings and numbers.
fn shape_gemini_json_schema(keyword: &str) -> Option<Shape> {
    const KEYWORDS: [&str; 21] = [
        "$id",
        "$defs",
        "$ref",
        "$anchor",
        "type",
        "format",
        "title",
        "description",
        "items",
        "prefixItems",
        "minItems",
        "maxItems",
        "minimum",
        "maximum",
        "anyOf",
        "oneOf",
        "properties",
        "additionalProperties",
        "required",
        "enum",
        "propertyOrdering",
    ];
    if !KEYWORDS.contains(&keyword) {
        return None;
    }
    match keyword {
        "enum" => Some(Shape::EnumScalars),
        "propertyOrdering" => Some(Shape::StringArray),
        _ => shape_json_schema(keyword),
    }
}

fn shape_table(dialect: &str) -> ShapeLookup {
    match dialect {
        SCHEMA_DIALECT_GEMINI_SCHEMA => ShapeLookup(shape_gemini_schema),
        SCHEMA_DIALECT_GEMINI_JSON_SCHEMA => ShapeLookup(shape_gemini_json_schema),
        _ => ShapeLookup(shape_json_schema),
    }
}

struct ShapeLookup(fn(&str) -> Option<Shape>);

impl ShapeLookup {
    fn get(&self, keyword: &str) -> Option<Shape> {
        (self.0)(keyword)
    }
}

/// The violations two host checks share; when they share none, the preferred
/// host's violations are the ones to fix (N-SC-9).
fn common_issues(preferred: &[SchemaIssue], fallback: &[SchemaIssue]) -> Vec<SchemaIssue> {
    let common: Vec<SchemaIssue> = preferred
        .iter()
        .filter(|issue| {
            fallback
                .iter()
                .any(|other| other.pointer == issue.pointer && other.keyword == issue.keyword)
        })
        .cloned()
        .collect();
    if common.is_empty() {
        preferred.to_vec()
    } else {
        common
    }
}
