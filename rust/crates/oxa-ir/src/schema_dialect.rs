//! Strict schema planning (spec/24).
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

/// The nesting bound of a schema (spec/24 N-SC-12).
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
const HOST_ROOT_DETAIL: &str = "the schema root must declare type \"object\"";
const HOST_ADDITIONAL_PROPERTIES_DETAIL: &str =
    "schema keyword \"additionalProperties\" must be set to false on objects";
const HOST_REQUIRED_DETAIL: &str = "every property of an object must be listed in \"required\"";
const HOST_RECURSIVE_DETAIL: &str = "recursive schemas are not supported by the target host";
const HOST_REF_INTERNAL_DETAIL: &str = "schema keyword \"$ref\" must be an internal reference";
const CYCLIC_REQUIRED_DETAIL: &str =
    "cyclic references are only supported in non-required properties";
const ANY_OF_SIBLING_DETAIL: &str =
    "schema keyword \"anyOf\" cannot be combined with constraint keywords";
const ALL_OF_CONFLICT_DETAIL: &str =
    "schema keyword \"allOf\" cannot combine schemas with conflicting types";

/// The host profiles of N-SC-18: the face fixes the profile; callers only
/// enable the check.
pub const SCHEMA_HOST_OPENAI_STRICT: &str = "openai-strict";
pub const SCHEMA_HOST_ANTHROPIC: &str = "anthropic";

/// Names a keyword outside a host table (N-SC-19, N-SC-20).
fn host_no_equivalent(keyword: &str) -> String {
    format!("schema keyword \"{keyword}\" is not supported by the target host")
}

/// Names the keyword of an allOf member that directly holds it (rule 5).
fn all_of_nested_detail(keyword: &str) -> String {
    format!("schema keyword \"allOf\" cannot contain a member that directly holds \"{keyword}\"")
}

/// The format value domains of the two host tables (N-SC-19, N-SC-20).
fn host_format_value(host: &str, value: &str) -> bool {
    match host {
        SCHEMA_HOST_OPENAI_STRICT => matches!(
            value,
            "date-time"
                | "time"
                | "date"
                | "duration"
                | "email"
                | "hostname"
                | "ipv4"
                | "ipv6"
                | "uuid"
        ),
        SCHEMA_HOST_ANTHROPIC => matches!(
            value,
            "date-time"
                | "time"
                | "date"
                | "duration"
                | "email"
                | "hostname"
                | "uri"
                | "ipv4"
                | "ipv6"
                | "uuid"
        ),
        _ => false,
    }
}

/// The keyword whitelists of Table O and Table A; shapes follow Table J and
/// are checked first (N-SC-19, N-SC-20).
fn host_table(host: &str, keyword: &str) -> bool {
    match host {
        SCHEMA_HOST_OPENAI_STRICT => matches!(
            keyword,
            "$ref"
                | "$defs"
                | "definitions"
                | "properties"
                | "required"
                | "additionalProperties"
                | "anyOf"
                | "enum"
                | "const"
                | "minLength"
                | "maxLength"
                | "pattern"
                | "format"
                | "multipleOf"
                | "maximum"
                | "minimum"
                | "exclusiveMaximum"
                | "exclusiveMinimum"
                | "minItems"
                | "maxItems"
                | "items"
                | "description"
                | "type"
        ),
        SCHEMA_HOST_ANTHROPIC => matches!(
            keyword,
            "$ref"
                | "$defs"
                | "definitions"
                | "properties"
                | "required"
                | "additionalProperties"
                | "anyOf"
                | "allOf"
                | "enum"
                | "const"
                | "pattern"
                | "format"
                | "items"
                | "minItems"
                | "title"
                | "description"
                | "default"
                | "type"
        ),
        _ => false,
    }
}

/// The constraint keywords Table A rule 3 forbids beside anyOf, covering
/// keywords outside the table too (N-SC-20 rule 3).
fn host_any_of_sibling(keyword: &str) -> bool {
    matches!(
        keyword,
        "type"
            | "properties"
            | "additionalProperties"
            | "required"
            | "items"
            | "enum"
            | "const"
            | "multipleOf"
            | "maximum"
            | "minimum"
            | "exclusiveMaximum"
            | "exclusiveMinimum"
            | "maxLength"
            | "minLength"
            | "pattern"
            | "minItems"
            | "maxItems"
            | "allOf"
            | "oneOf"
            | "not"
            | "if"
            | "then"
            | "else"
            | "$ref"
    )
}

/// An allowed Table O or Table A enum element or const value: string, number,
/// boolean, or null.
fn host_scalar_enum(node: &Node) -> bool {
    matches!(
        node.scalar(),
        Some(
            (_, _, ScalarKind::String)
                | (_, _, ScalarKind::Number)
                | (_, _, ScalarKind::True)
                | (_, _, ScalarKind::False)
                | (_, _, ScalarKind::Null)
        )
    )
}

/// A subschema is an object schema for the structural rules when its type
/// names object, or it has no type but has properties (N-SC-18).
fn host_is_object_schema(members: &[(String, String, Node)]) -> bool {
    match member_index(members, "type") {
        None => member_index(members, "properties").is_some(),
        Some(index) => match members[index].2.scalar() {
            Some((_, text, ScalarKind::String)) => text == "object",
            _ => members[index].2.items().is_some_and(|items| {
                items.iter().any(|item| {
                    matches!(
                        item.scalar(),
                        Some((_, text, ScalarKind::String)) if text == "object"
                    )
                })
            }),
        },
    }
}

/// The type names a subschema directly declares (Table A rule 4).
fn host_type_set(member: &Node) -> Option<std::collections::BTreeSet<String>> {
    let members = member.members()?;
    let index = member_index(members, "type")?;
    let mut set = std::collections::BTreeSet::new();
    match &members[index].2 {
        Node::Scalar {
            text,
            kind: ScalarKind::String,
            ..
        } => {
            set.insert(text.clone());
        }
        Node::Array { items } => {
            for item in items {
                if let Some((_, text, ScalarKind::String)) = item.scalar() {
                    set.insert(text.to_string());
                }
            }
        }
        _ => {}
    }
    Some(set)
}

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

/// The Table G members that may arrive as integer text (spec/24 R4).
const INTEGER_KEYWORDS: [&str; 6] = [
    "maxItems",
    "minItems",
    "minProperties",
    "maxProperties",
    "minLength",
    "maxLength",
];

/// One schema carried by a request (spec/24 §2–§3).
#[derive(Clone, Debug, PartialEq)]
pub struct SchemaSite {
    pub path: String,
    pub schema: String,
    pub source: String,
}

/// One strict-schema violation. `pointer` is relative to the schema root and
/// `detail` names the keyword without quoting a schema value (spec/24 §8).
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct SchemaIssue {
    pub pointer: String,
    pub keyword: String,
    pub detail: String,
}

/// The outcome of planning one site (spec/24 §7). Without issues the schema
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
/// the response format (spec/24 §2, §8).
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

/// Prepares one site for a target (spec/24 §7). The error reports a structural
/// error of N-SC-12; violations come back in `issues`.
/// Plans one site for a target with the host check of N-SC-18 off.
pub fn plan_schema(site: &SchemaSite, target: &str) -> Result<SchemaPlan, String> {
    plan_schema_hosted(site, target, "")
}

/// Plans one site for a target with the host profile of N-SC-18: `host` is
/// empty for off, or a [`SCHEMA_HOST_*`] value checked against the gated
/// sites of a json-schema target. The Gemini target ignores `host` except
/// for the default cycle rule of N-SC-21, which both entries apply.
pub fn plan_schema_hosted(
    site: &SchemaSite,
    target: &str,
    host: &str,
) -> Result<SchemaPlan, String> {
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
            // N-SC-18: the host check runs only after planning is clean and
            // sees the rewritten schema.
            let static_host: &'static str = match host {
                SCHEMA_HOST_OPENAI_STRICT => SCHEMA_HOST_OPENAI_STRICT,
                SCHEMA_HOST_ANTHROPIC => SCHEMA_HOST_ANTHROPIC,
                _ => "",
            };
            if !static_host.is_empty() {
                let cycle = if static_host == SCHEMA_HOST_ANTHROPIC {
                    cycle_node_set(&root, false)
                } else {
                    std::collections::HashSet::new()
                };
                let mut validator = HostValidator {
                    host: static_host,
                    cycle,
                    issues: Vec::new(),
                };
                validator.walk(&root, "", true);
                if !validator.issues.is_empty() {
                    return Ok(SchemaPlan {
                        host: String::new(),
                        schema: String::new(),
                        issues: validator.issues,
                    });
                }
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
            // N-SC-21: the Table GJ cycle rule is part of the default check
            // and emits its losses at each cycle subschema's pre-order position.
            let mut preferred = Planner {
                dialect: SCHEMA_DIALECT_GEMINI_JSON_SCHEMA,
                rules: true,
                cycle: cycle_node_set(&root, true),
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
    /// Enables the host check of N-SC-18: [`SCHEMA_HOST_OPENAI_STRICT`] or
    /// [`SCHEMA_HOST_ANTHROPIC`] on the face that fixes that profile. Empty,
    /// the default, changes nothing above.
    pub host_schema: String,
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

/// Plans every schema site of a request for a target (spec/24 §7, §12). A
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
        let host = request_site_host(req, site, target, &options.host_schema);
        let plan = plan_schema_hosted(site, target, host)
            .map_err(|error| format!("{}: {error}", site.path))?;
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
        if let Some(index) = tool_site_index(&site.path) {
            if let Some(tool) = out.tools.as_mut().and_then(|tools| tools.get_mut(index))
                && (tool.input_schema.as_ref().map(Value::to_string).as_deref()
                    != Some(&plan.schema)
                    || tool.input_schema_raw.as_deref() != Some(plan.schema.as_str()))
            {
                tool.input_schema =
                    Some(schema_value_from_text(&plan.schema, &site.path, "tools")?);
                tool.input_schema_raw = Some(plan.schema.clone());
            }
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
    /// Subschema pointers on a required-edge cycle (Table GJ).
    cycle: std::collections::HashSet<*const Node>,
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
        let node_ptr = node as *const Node;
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
            if let Some(shape) = shape {
                children.extend(self.check_shape(&members[index].2, shape, &at, keyword, index));
            } else {
                self.issue(&at, keyword, no_equivalent(keyword));
                continue;
            }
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
        if self.cycle.contains(&node_ptr) {
            self.issue(pointer, "$ref", CYCLIC_REQUIRED_DETAIL.to_string());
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

/// Checks a planned schema against the host profile of N-SC-18 (spec/24 §5a).
/// It runs only after planning reported no violation and sees the rewritten
/// schema.
struct HostValidator {
    host: &'static str,
    cycle: std::collections::HashSet<*const Node>,
    issues: Vec<SchemaIssue>,
}

impl HostValidator {
    fn issue(&mut self, pointer: &str, keyword: &str, detail: String) {
        self.issues.push(SchemaIssue {
            pointer: pointer.to_string(),
            keyword: keyword.to_string(),
            detail,
        });
    }

    fn walk(&mut self, node: &Node, pointer: &str, at_root: bool) {
        let Some(members) = node.members() else {
            return;
        };
        let any_of_at = member_index(members, "anyOf").is_some();
        let mut children: Vec<(&Node, String)> = Vec::new();
        for (keyword, _, value) in members {
            let at = format!("{pointer}/{}", escape_pointer(keyword));
            if !host_table(self.host, keyword) {
                if !(self.host == SCHEMA_HOST_ANTHROPIC
                    && any_of_at
                    && host_any_of_sibling(keyword))
                {
                    let detail = host_no_equivalent(keyword);
                    self.issue(&at, keyword, detail);
                }
            } else {
                self.host_member(keyword, value, &at);
            }
            if let Some(shape) = shape_json_schema(keyword) {
                collect_host_children(value, shape, &at, &mut children);
            }
        }
        self.host_structural(members, pointer, at_root, any_of_at);
        if self.cycle.contains(&(node as *const Node)) {
            self.issue(pointer, "$ref", HOST_RECURSIVE_DETAIL.to_string());
        }
        for (child, child_pointer) in children {
            self.walk(child, &child_pointer, false);
        }
    }

    fn host_member(&mut self, keyword: &str, value: &Node, at: &str) {
        match keyword {
            "$ref" => {
                if let Node::Scalar {
                    text,
                    kind: ScalarKind::String,
                    ..
                } = value
                    && !text.starts_with('#')
                {
                    self.issue(at, keyword, HOST_REF_INTERNAL_DETAIL.to_string());
                }
            }
            "format" => {
                let bad = !matches!(
                    value.scalar(),
                    Some((_, text, ScalarKind::String))
                        if host_format_value(self.host, text)
                );
                if bad {
                    self.issue(at, keyword, invalid_value(keyword));
                }
            }
            "minItems" if self.host == SCHEMA_HOST_ANTHROPIC => {
                let bad = !matches!(
                    value.scalar(),
                    Some((raw, _, ScalarKind::Number)) if zero_or_one(raw)
                );
                if bad {
                    self.issue(at, keyword, invalid_value(keyword));
                }
            }
            "enum" => {
                if let Some(items) = value.items()
                    && !items.iter().all(host_scalar_enum)
                {
                    self.issue(at, keyword, invalid_value(keyword));
                }
            }
            "const" => {
                if !host_scalar_enum(value) {
                    self.issue(at, keyword, invalid_value(keyword));
                }
            }
            "additionalProperties" if !value.is_kind(ScalarKind::False) => {
                self.issue(at, keyword, invalid_value(keyword));
            }
            _ => {}
        }
    }

    fn host_structural(
        &mut self,
        members: &[(String, String, Node)],
        pointer: &str,
        at_root: bool,
        any_of_at: bool,
    ) {
        if self.host == SCHEMA_HOST_ANTHROPIC {
            // Rule 3: one loss for the combination, at the anyOf member
            // position (N-SC-22).
            if any_of_at {
                for (keyword, _, _) in members {
                    if keyword != "anyOf" && host_any_of_sibling(keyword) {
                        self.issue(
                            &format!("{pointer}/anyOf"),
                            "anyOf",
                            ANY_OF_SIBLING_DETAIL.to_string(),
                        );
                        break;
                    }
                }
            }
            // Rules 4 and 5: allOf composition, on two or more members.
            if let Some(all_of) = member_index(members, "allOf")
                && let Some(items) = members[all_of].2.items()
                && items.len() >= 2
            {
                let type_sets: Vec<Option<std::collections::BTreeSet<String>>> = items
                    .iter()
                    .map(|member| {
                        if member.members().is_some() {
                            host_type_set(member)
                        } else {
                            None
                        }
                    })
                    .collect();
                for (mi, member) in items.iter().enumerate() {
                    let Some(member_members) = member.members() else {
                        continue;
                    };
                    // Rule 5: directly held composition keywords in document order.
                    for (keyword, _, _) in member_members {
                        if keyword == "$ref" || keyword == "anyOf" || keyword == "allOf" {
                            self.issue(
                                &format!("{pointer}/allOf/{mi}/{keyword}"),
                                keyword,
                                all_of_nested_detail(keyword),
                            );
                        }
                    }
                    // Rule 4: directly declared types disjoint from an earlier
                    // member's, reported once at the later member.
                    if let Some(types) = &type_sets[mi]
                        && !types.is_empty()
                    {
                        for other in type_sets[..mi].iter().flatten() {
                            if !other.is_empty() && other.is_disjoint(types) {
                                self.issue(
                                    &format!("{pointer}/allOf/{mi}"),
                                    "allOf",
                                    ALL_OF_CONFLICT_DETAIL.to_string(),
                                );
                                break;
                            }
                        }
                    }
                }
            }
        }
        // Rules on every object schema: an explicit additionalProperties:
        // false (Table O rule 2, Table A rule 1) and, on OpenAI, every
        // property in required (Table O rule 3).
        if host_is_object_schema(members) {
            if member_index(members, "additionalProperties").is_none() {
                self.issue(
                    pointer,
                    "additionalProperties",
                    HOST_ADDITIONAL_PROPERTIES_DETAIL.to_string(),
                );
            }
            if self.host == SCHEMA_HOST_OPENAI_STRICT {
                let mut required = std::collections::BTreeSet::new();
                if let Some(ri) = member_index(members, "required")
                    && let Some(items) = members[ri].2.items()
                {
                    for item in items {
                        if let Some((_, text, ScalarKind::String)) = item.scalar() {
                            required.insert(text);
                        }
                    }
                }
                if let Some(pi) = member_index(members, "properties")
                    && let Some(props) = members[pi].2.members()
                {
                    for (name, _, _) in props {
                        if !required.contains(name.as_str()) {
                            self.issue(
                                &format!("{pointer}/properties/{}", escape_pointer(name)),
                                "required",
                                HOST_REQUIRED_DETAIL.to_string(),
                            );
                        }
                    }
                }
            }
        }
        // Table O rule 1: the root is a single-type object and not an anyOf.
        if at_root && self.host == SCHEMA_HOST_OPENAI_STRICT {
            let mut root_object = member_index(members, "type").is_some_and(|ti| {
                matches!(
                    members[ti].2.scalar(),
                    Some((_, text, ScalarKind::String)) if text == "object"
                )
            });
            if any_of_at {
                root_object = false;
            }
            if !root_object {
                self.issue(pointer, "type", HOST_ROOT_DETAIL.to_string());
            }
        }
    }
}

fn collect_host_children<'a>(
    value: &'a Node,
    shape: Shape,
    at: &str,
    out: &mut Vec<(&'a Node, String)>,
) {
    match value {
        Node::Object { members } => match shape {
            Shape::Schemas => {
                for (name, _, child) in members {
                    if child.members().is_some() {
                        out.push((child, format!("{at}/{}", escape_pointer(name))));
                    }
                }
            }
            Shape::Schema | Shape::BooleanOrSchema => out.push((value, at.to_string())),
            _ => {}
        },
        Node::Array { items } if shape == Shape::SchemaArray => {
            for (index, item) in items.iter().enumerate() {
                if item.members().is_some() {
                    out.push((item, format!("{at}/{index}")));
                }
            }
        }
        _ => {}
    }
}

/// Whether a number token is an integer>=0 whose numeric value is 0 or 1
/// (spec/24 Table A minItems, §5).
fn zero_or_one(token: &str) -> bool {
    if !number_non_negative(token) {
        return false;
    }
    let digits = token.trim_start_matches('-');
    let integer = digits
        .split_once('.')
        .map_or(digits, |(integer, _)| integer);
    if !integer.contains(|ch: char| ('1'..='9').contains(&ch)) {
        return true;
    }
    integer == "1"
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
/// it (spec/24 §5–§6).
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
/// (spec/24 §5): no exponent, an all-zero fraction part, and a value that is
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
    let other: std::collections::HashSet<(&str, &str)> = fallback
        .iter()
        .map(|issue| (issue.pointer.as_str(), issue.keyword.as_str()))
        .collect();
    let common: Vec<SchemaIssue> = preferred
        .iter()
        .filter(|issue| other.contains(&(issue.pointer.as_str(), issue.keyword.as_str())))
        .cloned()
        .collect();
    if common.is_empty() {
        preferred.to_vec()
    } else {
        common
    }
}

/// Applies the gate of N-SC-18 to one site: an OpenAI profile checks a site
/// only when its strict flag is true; the Anthropic profile checks the
/// response-format site unconditionally and a tool only under strict. A site
/// that fails the gate, a Gemini target, and an empty profile all keep the
/// check off.
fn request_site_host(
    req: &Request,
    site: &SchemaSite,
    target: &str,
    profile: &str,
) -> &'static str {
    if target != SCHEMA_TARGET_JSON_SCHEMA || profile.is_empty() {
        return "";
    }
    let static_profile = match profile {
        SCHEMA_HOST_OPENAI_STRICT => SCHEMA_HOST_OPENAI_STRICT,
        SCHEMA_HOST_ANTHROPIC => SCHEMA_HOST_ANTHROPIC,
        _ => "",
    };
    if static_profile.is_empty() {
        return "";
    }
    if site.path == "params.response_format.schema" {
        if static_profile == SCHEMA_HOST_ANTHROPIC {
            return static_profile;
        }
        let response_format = req
            .params
            .as_ref()
            .and_then(|params| params.response_format.as_ref());
        if let Some(ResponseFormat::JsonSchema {
            strict: Some(true), ..
        }) = response_format
        {
            return static_profile;
        }
        return "";
    }
    if let Some(index) = tool_site_index(&site.path)
        && let Some(tools) = &req.tools
        && let Some(tool) = tools.get(index)
        && tool.strict == Some(true)
    {
        return static_profile;
    }
    ""
}

/// Reference-graph analysis of N-SC-21 (spec/24 §5a). The graph's nodes are
/// the subschemas of one site; edges follow internal `$ref` values and the
/// container members. Table GJ analyzes the graph with property edges that
/// enter a non-required property dropped; Table A analyzes the full graph.
/// Every node on a cycle is one violation.

#[derive(Clone, Copy)]
struct RefEdge {
    to: *const Node,
    ref_edge: bool,
    property: bool,
    required: bool,
}

struct RefNode {
    edges: Vec<RefEdge>,
}

/// Walks the schema tree in pre-order and records its nodes; the walk order
/// is the loss order of N-SC-11. Edges keep the child's address, resolved
/// against the node list by [`cycle_members`].
fn ref_graph(root: &Node) -> (Vec<RefNode>, Vec<*const Node>) {
    let mut nodes: Vec<RefNode> = Vec::new();
    let mut order: Vec<*const Node> = Vec::new();
    let mut seen: std::collections::HashMap<*const Node, ()> = std::collections::HashMap::new();
    visit_ref_node(root, root, &mut nodes, &mut order, &mut seen);
    (nodes, order)
}

fn visit_ref_node(
    node: &Node,
    root: &Node,
    nodes: &mut Vec<RefNode>,
    order: &mut Vec<*const Node>,
    seen: &mut std::collections::HashMap<*const Node, ()>,
) {
    let key = node as *const Node;
    if seen.contains_key(&key) {
        return;
    }
    seen.insert(key, ());
    order.push(key);
    let mut entry = RefNode { edges: Vec::new() };
    let Some(members) = node.members() else {
        nodes.push(entry);
        return;
    };
    let mut required = std::collections::BTreeSet::new();
    if let Some(ri) = member_index(members, "required")
        && let Some(items) = members[ri].2.items()
    {
        for item in items {
            if let Some((_, text, ScalarKind::String)) = item.scalar() {
                required.insert(text);
            }
        }
    }
    let mut children: Vec<&Node> = Vec::new();
    macro_rules! follow {
        ($child:expr, $edge:expr $(,)?) => {{
            let child = $child;
            if matches!(child, Node::Object { .. }) {
                entry.edges.push($edge);
                children.push(child);
            }
        }};
    }
    for (keyword, _, value) in members {
        match keyword.as_str() {
            "$ref" => {
                if let Some((_, text, ScalarKind::String)) = value.scalar()
                    && let Some(target) = decode_ref_target(root, text)
                {
                    entry.edges.push(RefEdge {
                        to: target as *const Node,
                        ref_edge: true,
                        property: false,
                        required: false,
                    });
                }
            }
            "properties" => {
                if let Some(props) = value.members() {
                    for (name, _, child) in props {
                        follow!(
                            child,
                            RefEdge {
                                to: child as *const Node,
                                ref_edge: false,
                                property: true,
                                required: required.contains(name.as_str()),
                            },
                        );
                    }
                }
            }
            "$defs" | "definitions" | "patternProperties" | "dependentSchemas" => {
                if let Some(group) = value.members() {
                    for (_, _, child) in group {
                        follow!(
                            child,
                            RefEdge {
                                to: child as *const Node,
                                ref_edge: false,
                                property: false,
                                required: false,
                            },
                        );
                    }
                }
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
            | "contentSchema"
            | "additionalProperties" => {
                follow!(
                    value,
                    RefEdge {
                        to: value as *const Node,
                        ref_edge: false,
                        property: false,
                        required: false,
                    },
                );
            }
            "prefixItems" | "anyOf" | "allOf" | "oneOf" => {
                if let Some(items) = value.items() {
                    for item in items {
                        follow!(
                            item,
                            RefEdge {
                                to: item as *const Node,
                                ref_edge: false,
                                property: false,
                                required: false,
                            },
                        );
                    }
                }
            }
            _ => {}
        }
    }
    nodes.push(entry);
    for child in children {
        visit_ref_node(child, root, nodes, order, seen);
    }
}

/// Resolves the internal reference of N-SC-21: "#" or "#/segments" over the
/// member names of properties, $defs, and definitions, over the element
/// indexes of items, prefixItems, anyOf, allOf, and oneOf, and through an
/// object-valued additionalProperties. An unresolvable reference returns
/// None.
fn decode_ref_target<'a>(root: &'a Node, reference: &str) -> Option<&'a Node> {
    if reference == "#" {
        return Some(root);
    }
    let rest = reference.strip_prefix("#/")?;
    let segments: Vec<String> = rest.split('/').map(unescape_segment).collect();
    let mut current = root;
    let mut in_group = false;
    let mut index = 0usize;
    while index < segments.len() {
        let segment = &segments[index];
        if in_group {
            current = schema_member(current, segment)?;
            in_group = false;
            index += 1;
            continue;
        }
        if matches!(
            segment.as_str(),
            "prefixItems" | "anyOf" | "allOf" | "oneOf"
        ) {
            let members = current.members()?;
            let gi = member_index(members, segment)?;
            let Node::Array { items } = &members[gi].2 else {
                return None;
            };
            index += 1;
            let position: usize = segments.get(index)?.parse().ok()?;
            let child = items.get(position)?;
            let Node::Object { .. } = child else {
                return None;
            };
            current = child;
            index += 1;
            continue;
        }
        if matches!(segment.as_str(), "properties" | "$defs" | "definitions") {
            let members = current.members()?;
            let gi = member_index(members, segment)?;
            let Node::Object { .. } = &members[gi].2 else {
                return None;
            };
            current = &members[gi].2;
            in_group = true;
            index += 1;
            continue;
        }
        if matches!(segment.as_str(), "items" | "additionalProperties") {
            current = schema_member(current, segment)?;
            index += 1;
            continue;
        }
        return None;
    }
    if in_group {
        return None; // a pointer ending inside a group names no subschema
    }
    Some(current)
}

fn schema_member<'a>(object: &'a Node, name: &str) -> Option<&'a Node> {
    let members = object.members()?;
    let mi = member_index(members, name)?;
    match &members[mi].2 {
        Node::Object { .. } => Some(&members[mi].2),
        _ => None,
    }
}

fn unescape_segment(segment: &str) -> String {
    segment.replace("~1", "/").replace("~0", "~")
}

/// Returns, in discovery order, every node on a cycle of the graph kept by
/// keep: a member of a strongly connected component of two or more nodes, or
/// a node with an edge to itself (N-SC-21). Iterative Tarjan over explicit
/// edge lists.
fn cycle_members(
    nodes: &[RefNode],
    order: &[*const Node],
    keep: impl Fn(&RefEdge) -> bool,
) -> Vec<usize> {
    let pos: std::collections::HashMap<*const Node, usize> = order
        .iter()
        .enumerate()
        .map(|(index, key)| (*key, index))
        .collect();
    let mut adjacency: Vec<Vec<usize>> = vec![Vec::new(); order.len()];
    let mut self_edge: Vec<bool> = vec![false; order.len()];
    for (from, node) in nodes.iter().enumerate() {
        for edge in &node.edges {
            if !keep(edge) {
                continue;
            }
            if let Some(&to) = pos.get(&edge.to) {
                adjacency[from].push(to);
                if to == from {
                    self_edge[from] = true;
                }
            }
        }
    }
    const UNVISITED: isize = -1;
    let mut num: Vec<isize> = vec![UNVISITED; order.len()];
    let mut low: Vec<isize> = vec![UNVISITED; order.len()];
    let mut on_stack: Vec<bool> = vec![false; order.len()];
    let mut stack: Vec<usize> = Vec::new();
    let mut on_cycle: Vec<bool> = vec![false; order.len()];
    let mut counter: isize = 0;
    let mut frames: Vec<(usize, usize)> = Vec::new();
    for start in 0..order.len() {
        if num[start] != UNVISITED {
            continue;
        }
        frames.push((start, 0));
        while let Some(frame) = frames.last_mut() {
            let (v, next) = *frame;
            if next == 0 && num[v] == UNVISITED {
                num[v] = counter;
                low[v] = counter;
                counter += 1;
                stack.push(v);
                on_stack[v] = true;
            }
            if next < adjacency[v].len() {
                let successor = adjacency[v][next];
                frame.1 += 1;
                if num[successor] == UNVISITED {
                    frames.push((successor, 0));
                } else if on_stack[successor] && num[successor] < low[v] {
                    low[v] = num[successor];
                }
                continue;
            }
            // Finish v: fold its lowlink into the parent's and pop the
            // strongly connected component when it closes here.
            frames.pop();
            if low[v] == num[v] {
                let mut component = Vec::new();
                while let Some(top) = stack.pop() {
                    on_stack[top] = false;
                    component.push(top);
                    if top == v {
                        break;
                    }
                }
                if component.len() >= 2 {
                    for member in component {
                        on_cycle[member] = true;
                    }
                }
            }
            if let Some(parent) = frames.last_mut()
                && low[v] < low[parent.0]
            {
                low[parent.0] = low[v];
            }
        }
    }
    (0..order.len())
        .filter(|index| on_cycle[*index] || self_edge[*index])
        .collect()
}

/// Returns the subschema pointers on a cycle of the graph: Table GJ passes
/// requiredOnly true, Table A passes false (N-SC-21).
fn cycle_node_set(root: &Node, required_only: bool) -> std::collections::HashSet<*const Node> {
    let (nodes, order) = ref_graph(root);
    let keep = |edge: &RefEdge| {
        if required_only {
            edge.ref_edge || !edge.property || edge.required
        } else {
            true
        }
    };
    cycle_members(&nodes, &order, keep)
        .into_iter()
        .map(|index| order[index])
        .collect()
}
