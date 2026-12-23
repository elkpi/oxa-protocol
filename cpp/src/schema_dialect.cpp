#include "oxa/schema_dialect.hpp"

#include "json_source.hpp"

#include <cctype>
#include <charconv>
#include <optional>
#include <map>
#include <regex>
#include <set>
#include <string>
#include <utility>
#include <vector>

namespace oxa::ir {
namespace {

constexpr int kSchemaMaxDepth = 128;

const char* kTypeUnspecified = "schema type TYPE_UNSPECIFIED is not a usable type";
const char* kNullableDetail = "schema keyword \"nullable\" requires a single sibling type";
const char* kRefSiblingDetail =
    "schema keyword \"$ref\" cannot be combined with sibling keywords";
const char* kDefsRootDetail = "schema keyword \"$defs\" is only allowed at the schema root";

const char* kTypeNames[] = {"string", "number", "integer", "boolean", "array", "object", "null"};
const char* kIntegerKeywords[] = {"maxItems", "minItems", "minProperties", "maxProperties",
                                  "minLength", "maxLength"};

enum class Shape {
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
};

// The reference-graph pass and the request gate of spec/24 §5a are defined
// after the planner; these declarations keep the early callers compiling.
std::vector<SchemaIssue> check_ref_cycles(const json::Value& root, bool required_only);
const json::Value* decode_ref_target(const json::Value& root, std::string_view reference);
std::string request_site_host(const Request& request, const SchemaSite& site,
                              std::string_view target, std::string_view profile);

std::string no_equivalent(std::string_view keyword) {
    return "schema keyword \"" + std::string(keyword) +
           "\" has no verified equivalent on the target schema dialect";
}

std::string invalid_value(std::string_view keyword) {
    return "schema keyword \"" + std::string(keyword) + "\" has an invalid value";
}

std::string not_object(std::string_view keyword) {
    return "schema keyword \"" + std::string(keyword) + "\" requires a JSON object schema";
}

// The fixed detail texts of the host checks (spec/24 §5a).
constexpr std::string_view kHostRootDetail = "the schema root must declare type \"object\"";
constexpr std::string_view kHostAdditionalPropertiesDetail =
    "schema keyword \"additionalProperties\" must be set to false on objects";
constexpr std::string_view kHostRequiredDetail =
    "every property of an object must be listed in \"required\"";
constexpr std::string_view kHostRecursiveDetail =
    "recursive schemas are not supported by the target host";
constexpr std::string_view kCyclicRequiredDetail =
    "cyclic references are only supported in non-required properties";
constexpr std::string_view kAnyOfSiblingDetail =
    "schema keyword \"anyOf\" cannot be combined with constraint keywords";
constexpr std::string_view kAllOfConflictDetail =
    "schema keyword \"allOf\" cannot combine schemas with conflicting types";

std::string host_no_equivalent(std::string_view keyword) {
    return "schema keyword \"" + std::string(keyword) +
           "\" is not supported by the target host";
}

std::string all_of_nested_detail(std::string_view keyword) {
    return "schema keyword \"allOf\" cannot contain a member that directly holds \"" +
           std::string(keyword) + "\"";
}

constexpr const char* kHostOpenAIFormats[] = {
    "date-time", "time", "date", "duration", "email", "hostname", "ipv4", "ipv6", "uuid"};
constexpr const char* kHostAnthropicFormats[] = {
    "date-time", "time", "date", "duration", "email", "hostname", "uri", "ipv4",
    "ipv6", "uuid"};

bool host_format_value(std::string_view host, std::string_view value) {
    if (host == oxa::ir::kSchemaHostOpenAIStrict)
        return contains(kHostOpenAIFormats, sizeof(kHostOpenAIFormats) / sizeof(kHostOpenAIFormats[0]), value);
    if (host == oxa::ir::kSchemaHostAnthropic)
        return contains(kHostAnthropicFormats, sizeof(kHostAnthropicFormats) / sizeof(kHostAnthropicFormats[0]), value);
    return false;
}

// The keyword whitelists of Table O and Table A; shapes follow Table J and
// are checked first (N-SC-19, N-SC-20).
bool host_table(std::string_view host, std::string_view keyword) {
    if (host == oxa::ir::kSchemaHostOpenAIStrict)
        return contains(
            kHostOpenAITable, sizeof(kHostOpenAITable) / sizeof(kHostOpenAITable[0]), keyword);
    if (host == oxa::ir::kSchemaHostAnthropic)
        return contains(kHostAnthropicTable, sizeof(kHostAnthropicTable) / sizeof(kHostAnthropicTable[0]),
                        keyword);
    return false;
}

constexpr const char* kHostOpenAITable[] = {
    "$ref", "$defs", "definitions", "properties", "required", "additionalProperties",
    "anyOf", "enum", "const", "minLength", "maxLength", "pattern", "format",
    "multipleOf", "maximum", "minimum", "exclusiveMaximum", "exclusiveMinimum",
    "minItems", "maxItems", "items", "description", "type"};
constexpr const char* kHostAnthropicTable[] = {
    "$ref", "$defs", "definitions", "properties", "required", "additionalProperties",
    "anyOf", "allOf", "enum", "const", "pattern", "format", "items", "minItems",
    "title", "description", "default", "type"};

// The constraint keywords Table A rule 3 forbids beside anyOf, covering
// keywords outside the table too (N-SC-20 rule 3).
bool host_any_of_sibling(std::string_view keyword) {
    return contains(kHostAnyOfSiblings, sizeof(kHostAnyOfSiblings) / sizeof(kHostAnyOfSiblings[0]),
                    keyword);
}

constexpr const char* kHostAnyOfSiblings[] = {
    "type", "properties", "additionalProperties", "required", "items", "enum",
    "const", "multipleOf", "maximum", "minimum", "exclusiveMaximum",
    "exclusiveMinimum", "maxLength", "minLength", "pattern", "minItems",
    "maxItems", "allOf", "oneOf", "not", "if", "then", "else"};

// An allowed Table A enum element or const value: string, number, boolean, or
// null.
bool host_scalar_enum(const json::Value& value) {
    return value.is_string() || value.is_number() || value.is_bool() || value.is_null();
}

// A subschema is an object schema for the structural rules when its type
// names object, or it has no type but has properties (N-SC-18).
bool host_is_object_schema(const json::Value& object) {
    const json::Value* type = object.find("type");
    if (type == nullptr) return object.find("properties") != nullptr;
    if (type->is_string()) return type->as_string() == "object";
    if (type->is_array()) {
        for (const json::Value& item : type->as_array()) {
            if (item.is_string() && item.as_string() == "object") return true;
        }
    }
    return false;
}

// The type names a subschema directly declares (Table A rule 4).
std::optional<std::set<std::string>> host_type_set(const json::Value& member) {
    const json::Value* type = member.find("type");
    if (type == nullptr) return std::nullopt;
    std::set<std::string> names;
    if (type->is_string()) {
        names.insert(type->as_string());
    } else if (type->is_array()) {
        for (const json::Value& item : type->as_array()) {
            if (item.is_string()) names.insert(item.as_string());
        }
    }
    return names;
}

bool contains(const char* const* items, std::size_t count, std::string_view text) {
    for (std::size_t i = 0; i < count; ++i) {
        if (text == items[i]) return true;
    }
    return false;
}

bool is_type_name(std::string_view text) {
    return contains(kTypeNames, sizeof(kTypeNames) / sizeof(kTypeNames[0]), text);
}

bool is_integer_keyword(std::string_view keyword) {
    return contains(kIntegerKeywords, sizeof(kIntegerKeywords) / sizeof(kIntegerKeywords[0]),
                    keyword);
}

std::string lower_copy(std::string_view text) {
    std::string out(text);
    for (char& c : out) c = static_cast<char>(std::tolower(static_cast<unsigned char>(c)));
    return out;
}

std::string upper_copy(std::string_view text) {
    std::string out(text);
    for (char& c : out) c = static_cast<char>(std::toupper(static_cast<unsigned char>(c)));
    return out;
}

std::string escape_pointer(std::string_view name) {
    std::string out;
    for (char c : name) {
        if (c == '~') out += "~0";
        else if (c == '/') out += "~1";
        else out += c;
    }
    return out;
}

bool integer_text(std::string_view text) {
    if (text.empty() || (text.size() > 1 && text.front() == '0')) return false;
    for (char c : text) {
        if (c < '0' || c > '9') return false;
    }
    return true;
}

std::string number_token(const json::Value& value) {
    if (value.is_raw()) return value.as_raw_text();
    const auto slice = value.raw_slice();
    if (!slice.empty()) return std::string(slice);
    return json::serialize(value);
}

bool non_negative_integer_token(std::string_view token) {
    const bool negative = !token.empty() && token.front() == '-';
    std::string_view digits = negative ? token.substr(1) : token;
    if (digits.find_first_of("eE") != std::string_view::npos) return false;
    const auto dot = digits.find('.');
    const auto integer = dot == std::string_view::npos ? digits : digits.substr(0, dot);
    const auto fraction = dot == std::string_view::npos ? std::string_view{} : digits.substr(dot + 1);
    if (integer.empty()) return false;
    if (fraction.find_first_not_of('0') != std::string_view::npos) return false;
    if (negative && integer.find_first_not_of('0') != std::string_view::npos) return false;
    return true;
}

bool positive_token(std::string_view token) {
    if (!token.empty() && token.front() == '-') return false;
    const auto exponent = token.find_first_of("eE");
    const auto significand = exponent == std::string_view::npos ? token : token.substr(0, exponent);
    return significand.find_first_of("123456789") != std::string_view::npos;
}

bool json_number_token(std::string_view token) {
    std::size_t i = 0;
    if (i < token.size() && token[i] == '-') ++i;
    if (i >= token.size()) return false;
    if (token[i] == '0') {
        ++i;
    } else if (token[i] >= '1' && token[i] <= '9') {
        while (i < token.size() && token[i] >= '0' && token[i] <= '9') ++i;
    } else {
        return false;
    }
    if (i < token.size() && token[i] == '.') {
        ++i;
        if (i >= token.size() || token[i] < '0' || token[i] > '9') return false;
        while (i < token.size() && token[i] >= '0' && token[i] <= '9') ++i;
    }
    if (i < token.size() && (token[i] == 'e' || token[i] == 'E')) {
        ++i;
        if (i < token.size() && (token[i] == '+' || token[i] == '-')) ++i;
        if (i >= token.size() || token[i] < '0' || token[i] > '9') return false;
        while (i < token.size() && token[i] >= '0' && token[i] <= '9') ++i;
    }
    return i == token.size();
}

bool numeric_value(const json::Value& value) {
    if (value.is_number()) return true;
    return value.is_raw() && json_number_token(value.as_raw_text());
}

bool type_name_spelled(std::string_view text, std::string_view dialect) {
    if (dialect == kSchemaDialectGeminiSchema) {
        return text == upper_copy(text) && is_type_name(lower_copy(text));
    }
    return is_type_name(text);
}

struct Child {
    json::Value* node = nullptr;
    std::string pointer;
};

std::optional<Shape> shape_of(std::string_view dialect, std::string_view keyword);

struct Planner {
    std::string dialect;
    bool rewrite = false;
    bool upper = false;
    bool rules = false;
    std::string host;
    bool changed = false;
    std::vector<SchemaIssue> issues;
    int depth = 0;

    void issue(std::string pointer, std::string keyword, std::string detail) {
        issues.push_back(SchemaIssue{std::move(pointer), std::move(keyword), std::move(detail)});
    }

    Status walk(json::Value& node, const std::string& pointer, bool at_root);
    void host_member(const std::string& keyword, const json::Value& value, const std::string& at);
    Status host_structural(const json::Value& node, const std::string& pointer, bool at_root);

    std::vector<Child> check_shape(json::Value& value, Shape shape, const std::string& at,
                                   const std::string& keyword);
};

json::Value* find_mut(json::Value& object, std::string_view key) {
    return object.is_object() ? object.find(key) : nullptr;
}

void erase_key(json::Value& object, std::string_view key) {
    if (!object.is_object()) return;
    auto& map = object.as_object();
    auto it = map.find(key);
    if (it != map.end()) map.erase(it);
}

bool is_array_member(const json::Value& object, std::string_view key) {
    const json::Value* value = object.find(key);
    return value != nullptr && value->is_array();
}

void Planner::host_member(const std::string& keyword, const json::Value& value,
                          const std::string& at) {
    if (!host_table(host, keyword)) return;
    if (keyword == "format") {
        const bool bad = !(value.is_string() && host_format_value(host, value.as_string()));
        if (bad) issue(at, keyword, invalid_value(keyword));
    } else if (keyword == "minItems") {
        // The Table A value domain is 0 or 1, judged on the token like the
        // integer shape of Table J (N-SC-20).
        if (host == oxa::ir::kSchemaHostAnthropic) {
            const bool bad = !(value.is_raw() &&
                               (value.as_raw_text() == "0" || value.as_raw_text() == "1"));
            if (bad) issue(at, keyword, invalid_value(keyword));
        }
    } else if (keyword == "enum") {
        if (host == oxa::ir::kSchemaHostAnthropic && value.is_array()) {
            for (const json::Value& item : value.as_array()) {
                if (!host_scalar_enum(item)) {
                    issue(at, keyword, invalid_value(keyword));
                    break;
                }
            }
        }
    } else if (keyword == "const") {
        if (host == oxa::ir::kSchemaHostAnthropic && !host_scalar_enum(value)) {
            issue(at, keyword, invalid_value(keyword));
        }
    } else if (keyword == "additionalProperties") {
        if (!(value.is_bool() && !value.as_bool())) {
            issue(at, keyword, invalid_value(keyword));
        }
    }
}

Status Planner::host_structural(const json::Value& node, const std::string& pointer,
                                bool at_root) {
    if (host == oxa::ir::kSchemaHostAnthropic) {
        // Rule 3: one loss for the combination, at the anyOf member position
        // (N-SC-22).
        if (node.find("anyOf") != nullptr) {
            for (const std::string& keyword : json::detail::ordered_keys(node)) {
                if (keyword != "anyOf" && host_any_of_sibling(keyword)) {
                    issue(pointer + "/anyOf", "anyOf", std::string(kAnyOfSiblingDetail));
                    break;
                }
            }
        }
        // Rules 4 and 5: allOf composition, on two or more members.
        if (const json::Value* all_of = node.find("allOf"); all_of != nullptr && all_of->is_array() &&
                                                              all_of->as_array().size() >= 2) {
            for (std::size_t mi = 0; mi < all_of->as_array().size(); ++mi) {
                const json::Value& member = all_of->as_array()[mi];
                if (!member.is_object()) continue;
                // Rule 5: a member directly carrying a composition keyword.
                for (const char* nested : {"$ref", "anyOf", "allOf"}) {
                    if (member.find(nested) != nullptr) {
                        issue(pointer + "/allOf/" + std::to_string(mi) + "/" + nested, nested,
                              all_of_nested_detail(nested));
                    }
                }
                // Rule 4: directly declared types disjoint from an earlier
                // member's, reported once at the later member.
                auto types = host_type_set(member);
                if (types && !types->empty()) {
                    for (std::size_t ei = 0; ei < mi; ++ei) {
                        const json::Value& earlier = all_of->as_array()[ei];
                        if (!earlier.is_object()) continue;
                        auto other = host_type_set(earlier);
                        if (!other || other->empty()) continue;
                        bool disjoint = true;
                        for (const std::string& name : *other) {
                            if (types->count(name) != 0) {
                                disjoint = false;
                                break;
                            }
                        }
                        if (disjoint) {
                            issue(pointer + "/allOf/" + std::to_string(mi), "allOf",
                                  std::string(kAllOfConflictDetail));
                            break;
                        }
                    }
                }
            }
        }
    }
    // Rules on every object schema: an explicit additionalProperties: false
    // (Table O rule 2, Table A rule 1) and, on OpenAI, every property in
    // required (Table O rule 3).
    if (host_is_object_schema(node)) {
        if (node.find("additionalProperties") == nullptr) {
            issue(pointer, "additionalProperties", std::string(kHostAdditionalPropertiesDetail));
        }
        if (host == oxa::ir::kSchemaHostOpenAIStrict) {
            std::set<std::string> required;
            if (const json::Value* req_list = node.find("required"); req_list != nullptr && req_list->is_array()) {
                for (const json::Value& item : req_list->as_array()) {
                    if (item.is_string()) required.insert(item.as_string());
                }
            }
            if (const json::Value* properties = node.find("properties");
                properties != nullptr && properties->is_object()) {
                for (const std::string& name : json::detail::ordered_keys(*properties)) {
                    if (required.count(name) == 0) {
                        issue(pointer + "/properties/" + escape_pointer(name), "required",
                              std::string(kHostRequiredDetail));
                    }
                }
            }
        }
    }
    // Table O rule 1: the root is a single-type object and not an anyOf.
    if (at_root && host == oxa::ir::kSchemaHostOpenAIStrict) {
        const json::Value* type = node.find("type");
        bool root_object = type != nullptr && type->is_string() && type->as_string() == "object";
        if (node.find("anyOf") != nullptr) root_object = false;
        if (!root_object) issue(pointer, "type", std::string(kHostRootDetail));
    }
    return oxa::ok_status();
}

Status Planner::walk(json::Value& node, const std::string& pointer, bool at_root) {
    if (++depth > kSchemaMaxDepth) {
        return oxa::invalid_argument("ir: schema nesting exceeds 128 levels");
    }
    struct DepthGuard {
        int& depth;
        ~DepthGuard() { --depth; }
    } guard{depth};
    if (!node.is_object()) return oxa::ok_status();

    int type_state = 0;
    std::vector<SchemaIssue> deferred_type;
    if (json::Value* type_value = find_mut(node, "type")) {
        if (rewrite) {
            auto saved_issues = std::move(issues);
            issues.clear();
            const auto before = issues.size();
            const std::string at = pointer + "/type";
            auto convert = [&](std::string_view text) -> std::optional<std::string> {
                const std::string name = lower_copy(text);
                if (name == "type_unspecified") {
                    issue(at, "type", kTypeUnspecified);
                    return std::nullopt;
                }
                if (!is_type_name(name)) {
                    issue(at, "type", invalid_value("type"));
                    return std::nullopt;
                }
                return name;
            };
            if (type_value->is_string()) {
                auto name = convert(type_value->as_string());
                if (name && *name != type_value->as_string()) {
                    node.set("type", json::Value::string(*name));
                    changed = true;
                }
            } else if (type_value->is_array()) {
                json::Value rewritten = json::Value::array();
                bool changed = false;
                bool failed = false;
                for (const json::Value& item : type_value->as_array()) {
                    if (!item.is_string()) {
                        issue(at, "type", invalid_value("type"));
                        failed = true;
                        break;
                    }
                    auto name = convert(item.as_string());
                    if (!name) {
                        failed = true;
                        break;
                    }
                    if (*name != item.as_string()) changed = true;
                    rewritten.push_back(json::Value::string(*name));
                }
                if (!failed && type_value->as_array().empty()) {
                    issue(at, "type", invalid_value("type"));
                }
                if (!failed && changed) {
                    node.set("type", std::move(rewritten));
                    this->changed = true;
                }
            } else {
                issue(at, "type", invalid_value("type"));
            }
            type_value = find_mut(node, "type");
            if (issues.size() != before) type_state = 3;
            else if (type_value != nullptr && type_value->is_string()) type_state = 1;
            else type_state = 2;
            deferred_type = std::move(issues);
            issues = std::move(saved_issues);
        } else if (upper && type_value->is_string() && is_type_name(type_value->as_string())) {
            node.set("type", json::Value::string(upper_copy(type_value->as_string())));
            changed = true;
        }
    }

    bool drop_format = false;
    bool drop_nullable = false;
    bool widen_type = false;
    std::vector<Child> children;
    std::vector<std::string> keys = json::detail::ordered_keys(node);
    for (const std::string& keyword : keys) {
        json::Value* value = find_mut(node, keyword);
        if (value == nullptr) continue;
        const std::string at = pointer + "/" + escape_pointer(keyword);
        if (rewrite) {
            if (keyword == "type") {
                issues.insert(issues.end(), deferred_type.begin(), deferred_type.end());
                continue;
            }
            if (keyword == "nullable") {
                if (value->is_bool() && !value->as_bool()) drop_nullable = true;
                else if (!value->is_bool() || !value->as_bool()) issue(at, "nullable", invalid_value("nullable"));
                else if (type_state == 1) {
                    widen_type = true;
                    drop_nullable = true;
                } else if (type_state == 0 || type_state == 2) {
                    issue(at, "nullable", kNullableDetail);
                    drop_nullable = true;
                } else {
                    drop_nullable = true;
                }
                continue;
            }
            if (keyword == "format") {
                if (value->is_string() && value->as_string() == "enum" && is_array_member(node, "enum")) {
                    drop_format = true;
                } else {
                    issue(at, "format", no_equivalent("format"));
                }
                continue;
            }
            if (is_integer_keyword(keyword) && value->is_string() && integer_text(value->as_string())) {
                const std::string digits = value->as_string();
                std::int64_t number = 0;
                const char* end = digits.data() + digits.size();
                auto [ptr, ec] = std::from_chars(digits.data(), end, number);
                json::Value rewritten = (ec == std::errc{} && ptr == end)
                                            ? json::Value::integer(number)
                                            : json::Value::raw(digits);
                node.set(keyword, std::move(rewritten));
                changed = true;
                continue;
            }
        }
        const auto shape = shape_of(dialect, keyword);
        const bool host_allowed = host.empty() || host_table(host, keyword);
        const bool any_of_sibling =
            host_any_of_sibling(keyword) && node.find("anyOf") != nullptr;
        if (!shape) {
            if (!host.empty()) {
                // A keyword neither table knows is reported in the host's own
                // wording, unless Table A rule 3 covers it beside an anyOf
                // (the structural pass reports that combination).
                if (!any_of_sibling) {
                    issue(at, keyword, host_no_equivalent(keyword));
                    continue;
                }
            } else {
                issue(at, keyword, no_equivalent(keyword));
                continue;
            }
        } else if (!host_allowed) {
            // In Table J but outside the host table (N-SC-19/20): refused
            // here, except a constraint keyword beside an anyOf, which the
            // structural pass reports once as rule 3 (N-SC-22) and whose
            // subschemas keep their own Table J checks.
            if (!any_of_sibling) {
                issue(at, keyword, host_no_equivalent(keyword));
                continue;
            }
        } else if (!host.empty()) {
            host_member(keyword, *value, at);
        }
        if (shape) {
            auto more = check_shape(*value, *shape, at, keyword);
            children.insert(children.end(), more.begin(), more.end());
        }
    }
    if (!host.empty()) {
        OXA_RETURN_IF_ERROR(host_structural(node, pointer, at_root));
    }
    if (rewrite && (drop_format || drop_nullable || widen_type)) {
        changed = true;
        if (drop_format) erase_key(node, "format");
        if (drop_nullable) erase_key(node, "nullable");
        if (widen_type) {
            json::Value* type_value = find_mut(node, "type");
            json::Value widened = json::Value::array();
            if (type_value != nullptr) widened.push_back(*type_value);
            widened.push_back(json::Value::string("null"));
            node.set("type", std::move(widened));
        }
    }
    if (rules) {
        if (node.find("$ref") != nullptr) {
            for (const auto& [keyword, _] : node.as_object()) {
                if (keyword != "$ref" && (keyword.empty() || keyword.front() != '$')) {
                    issue(pointer, "$ref", kRefSiblingDetail);
                    break;
                }
            }
        }
        if (!at_root && node.find("$defs") != nullptr) {
            issue(pointer + "/$defs", "$defs", kDefsRootDetail);
        }
    }
    for (const Child& child : children) {
        if (child.node == nullptr) continue;
        OXA_RETURN_IF_ERROR(walk(*child.node, child.pointer, false));
    }
    return oxa::ok_status();
}

std::vector<Child> Planner::check_shape(json::Value& value, Shape shape, const std::string& at,
                                        const std::string& keyword) {
    auto invalid = [&]() { issue(at, keyword, invalid_value(keyword)); };
    if (value.is_object()) {
        if (shape == Shape::Any) return {};
        if (shape == Shape::Schemas) {
            std::vector<Child> children;
            // N-SC-11: a schemas member is walked in document order, so losses
            // follow the schema as it arrived, not the sorted map order.
            for (const std::string& name : json::detail::ordered_keys(value)) {
                json::Value* child = find_mut(value, name);
                if (child == nullptr) continue;
                const std::string at_child = at + "/" + escape_pointer(name);
                if (child->is_object()) children.push_back(Child{child, at_child});
                else issue(at_child, keyword, not_object(keyword));
            }
            return children;
        }
        if (shape == Shape::StringMapArrays) {
            for (const std::string& name : json::detail::ordered_keys(value)) {
                const json::Value* child = value.find(name);
                if (child == nullptr) continue;
                const std::string at_child = at + "/" + escape_pointer(name);
                bool valid = child->is_array() && !child->as_array().empty();
                if (valid) {
                    for (const json::Value& item : child->as_array()) {
                        if (!item.is_string()) {
                            valid = false;
                            break;
                        }
                    }
                }
                if (!valid) issue(at_child, keyword, invalid_value(keyword));
            }
            return {};
        }
        if (shape == Shape::Schema || shape == Shape::BooleanOrSchema) {
            return {Child{&value, at}};
        }
        invalid();
        return {};
    }
    if (value.is_array()) {
        const auto& items = value.as_array();
        if (shape == Shape::Any || shape == Shape::Array || shape == Shape::Enum) return {};
        if (shape == Shape::StringArray || shape == Shape::NonEmptyStringArray ||
            shape == Shape::EnumScalars) {
            if (shape == Shape::NonEmptyStringArray && items.empty()) {
                invalid();
                return {};
            }
            for (const json::Value& item : items) {
                const bool number = shape == Shape::EnumScalars && numeric_value(item);
                if (!item.is_string() && !number) {
                    invalid();
                    break;
                }
            }
            return {};
        }
        if (shape == Shape::Type) {
            if (items.empty()) {
                invalid();
                return {};
            }
            for (const json::Value& item : items) {
                if (item.is_string() && lower_copy(item.as_string()) == "type_unspecified") {
                    issue(at, keyword, kTypeUnspecified);
                } else if (!item.is_string() || !is_type_name(item.as_string())) {
                    invalid();
                }
            }
            return {};
        }
        if (shape == Shape::SchemaArray) {
            std::vector<Child> children;
            for (std::size_t i = 0; i < items.size(); ++i) {
                const std::string at_item = at + "/" + std::to_string(i);
                if (value.as_array()[i].is_object()) {
                    children.push_back(Child{&value.as_array()[i], at_item});
                } else {
                    issue(at_item, keyword, not_object(keyword));
                }
            }
            return children;
        }
        invalid();
        return {};
    }
    bool valid = false;
    switch (shape) {
        case Shape::Any: valid = true; break;
        case Shape::String: valid = value.is_string(); break;
        case Shape::Boolean:
        case Shape::BooleanOrSchema: valid = value.is_bool(); break;
        case Shape::Number: valid = numeric_value(value); break;
        case Shape::PositiveNumber:
            valid = numeric_value(value) && positive_token(number_token(value));
            break;
        case Shape::Integer:
            valid = numeric_value(value) && non_negative_integer_token(number_token(value));
            break;
        case Shape::Type:
        case Shape::TypeUpper:
            if (value.is_string() && lower_copy(value.as_string()) == "type_unspecified") {
                issue(at, keyword, kTypeUnspecified);
                return {};
            }
            valid = value.is_string() && type_name_spelled(value.as_string(), dialect);
            break;
        case Shape::Schemas:
        case Shape::Schema:
        case Shape::SchemaArray:
            issue(at, keyword, not_object(keyword));
            return {};
        default: valid = false; break;
    }
    if (!valid) invalid();
    return {};
}

std::optional<Shape> shape_json(std::string_view keyword) {
    if (keyword == "$id" || keyword == "$schema" || keyword == "$ref" || keyword == "$anchor" ||
        keyword == "$dynamicRef" || keyword == "$dynamicAnchor" || keyword == "$comment" ||
        keyword == "pattern" || keyword == "format" || keyword == "contentEncoding" ||
        keyword == "contentMediaType" || keyword == "title" || keyword == "description") {
        return Shape::String;
    }
    if (keyword == "$defs" || keyword == "definitions" || keyword == "properties" ||
        keyword == "patternProperties" || keyword == "dependentSchemas") {
        return Shape::Schemas;
    }
    if (keyword == "items" || keyword == "contains" || keyword == "propertyNames" ||
        keyword == "unevaluatedItems" || keyword == "unevaluatedProperties" || keyword == "not" ||
        keyword == "if" || keyword == "then" || keyword == "else" || keyword == "contentSchema") {
        return Shape::Schema;
    }
    if (keyword == "additionalProperties") return Shape::BooleanOrSchema;
    if (keyword == "prefixItems" || keyword == "allOf" || keyword == "anyOf" || keyword == "oneOf") {
        return Shape::SchemaArray;
    }
    if (keyword == "type") return Shape::Type;
    if (keyword == "const" || keyword == "default") return Shape::Any;
    if (keyword == "enum") return Shape::Enum;
    if (keyword == "multipleOf") return Shape::PositiveNumber;
    if (keyword == "maximum" || keyword == "minimum" || keyword == "exclusiveMaximum" ||
        keyword == "exclusiveMinimum") {
        return Shape::Number;
    }
    if (keyword == "maxLength" || keyword == "minLength" || keyword == "maxItems" ||
        keyword == "minItems" || keyword == "maxContains" || keyword == "minContains" ||
        keyword == "maxProperties" || keyword == "minProperties") {
        return Shape::Integer;
    }
    if (keyword == "uniqueItems" || keyword == "deprecated" || keyword == "readOnly" ||
        keyword == "writeOnly") {
        return Shape::Boolean;
    }
    if (keyword == "required") return Shape::NonEmptyStringArray;
    if (keyword == "dependentRequired") return Shape::StringMapArrays;
    if (keyword == "examples") return Shape::Array;
    return std::nullopt;
}

std::optional<Shape> shape_gemini(std::string_view keyword) {
    if (keyword == "type") return Shape::TypeUpper;
    if (keyword == "format" || keyword == "title" || keyword == "description" || keyword == "pattern") {
        return Shape::String;
    }
    if (keyword == "nullable") return Shape::Boolean;
    if (keyword == "enum" || keyword == "propertyOrdering") return Shape::StringArray;
    if (keyword == "items") return Shape::Schema;
    if (is_integer_keyword(keyword)) return Shape::Integer;
    if (keyword == "properties") return Shape::Schemas;
    if (keyword == "required") return Shape::NonEmptyStringArray;
    if (keyword == "minimum" || keyword == "maximum") return Shape::Number;
    if (keyword == "example" || keyword == "default") return Shape::Any;
    if (keyword == "anyOf") return Shape::SchemaArray;
    return std::nullopt;
}

std::optional<Shape> shape_gemini_json(std::string_view keyword) {
    const char* keywords[] = {"$id", "$defs", "$ref", "$anchor", "type", "format", "title",
                              "description", "items", "prefixItems", "minItems", "maxItems",
                              "minimum", "maximum", "anyOf", "oneOf", "properties",
                              "additionalProperties", "required", "enum", "propertyOrdering"};
    if (!contains(keywords, sizeof(keywords) / sizeof(keywords[0]), keyword)) return std::nullopt;
    if (keyword == "enum") return Shape::EnumScalars;
    if (keyword == "propertyOrdering") return Shape::StringArray;
    return shape_json(keyword);
}

std::optional<Shape> shape_of(std::string_view dialect, std::string_view keyword) {
    if (dialect == kSchemaDialectGeminiSchema) return shape_gemini(keyword);
    if (dialect == kSchemaDialectGeminiJsonSchema) return shape_gemini_json(keyword);
    return shape_json(keyword);
}

std::vector<SchemaIssue> common_issues(const std::vector<SchemaIssue>& preferred,
                                       const std::vector<SchemaIssue>& fallback) {
    std::vector<SchemaIssue> common;
    for (const auto& issue : preferred) {
        for (const auto& other : fallback) {
            if (issue.pointer == other.pointer && issue.keyword == other.keyword) {
                common.push_back(issue);
                break;
            }
        }
    }
    return common.empty() ? preferred : common;
}

std::optional<std::size_t> tool_site_index(std::string_view path) {
    constexpr std::string_view prefix = "tools[";
    constexpr std::string_view suffix = "].input_schema";
    if (!path.starts_with(prefix) || !path.ends_with(suffix)) return std::nullopt;
    const auto body = path.substr(prefix.size(), path.size() - prefix.size() - suffix.size());
    if (body.empty()) return std::nullopt;
    std::size_t index = 0;
    for (char c : body) {
        if (c < '0' || c > '9') return std::nullopt;
        index = index * 10 + static_cast<std::size_t>(c - '0');
    }
    return index;
}

std::string annotation_string(const std::vector<NativeAnnotation>& annotations, std::string_view kind) {
    for (const auto& annotation : annotations) {
        if (annotation.source != "google" || annotation.kind != kind) continue;
        auto parsed = json::parse(annotation.value);
        if (parsed.ok() && parsed->is_string()) return parsed->as_string();
    }
    return {};
}

}  // namespace

Loss schema_loss(std::string_view site_path, const SchemaIssue& issue) {
    return Loss{std::string(site_path) + issue.pointer, issue.keyword,
                std::string(LOSS_UNSUPPORTED_SEMANTIC), issue.detail};
}

std::string tool_schema_dialect(const Tool& tool) {
    if (annotation_string(tool.native, "function_parameters") == "parameters") {
        return std::string(kSchemaDialectGeminiSchema);
    }
    return std::string(kSchemaDialectJsonSchema);
}

std::string response_schema_dialect(const Request& request) {
    for (const auto& annotation : request.native) {
        if (annotation.source == "google" && annotation.kind == "response_schema") {
            return std::string(kSchemaDialectGeminiSchema);
        }
    }
    return std::string(kSchemaDialectJsonSchema);
}

std::vector<SchemaSite> request_schema_sites(const Request& request) {
    std::vector<SchemaSite> sites;
    if (request.tools) {
        for (std::size_t i = 0; i < request.tools->size(); ++i) {
            const Tool& tool = (*request.tools)[i];
            if (!tool.type.empty() && tool.type != "function") continue;
            if (tool.input_schema.is_null()) continue;
            sites.push_back(SchemaSite{"tools[" + std::to_string(i) + "].input_schema",
                                       tool.input_schema, tool_schema_dialect(tool)});
        }
    }
    if (request.params && request.params->response_format &&
        request.params->response_format->type == "json_schema" &&
        request.params->response_format->schema) {
        sites.push_back(SchemaSite{"params.response_format.schema",
                                   *request.params->response_format->schema,
                                   response_schema_dialect(request)});
    }
    return sites;
}

Status validate_schema_fallback_name(std::string_view name) {
    if (name.empty() || name.size() > 64) {
        return oxa::invalid_argument(
            "ir: schema fallback name must use letters, digits, underscores, and dashes, 1 to 64 of them");
    }
    for (unsigned char c : name) {
        if (!std::isalnum(c) && c != '_' && c != '-') {
            return oxa::invalid_argument(
                "ir: schema fallback name must use letters, digits, underscores, and dashes, 1 to 64 of them");
        }
    }
    return oxa::ok_status();
}

Status check_container_depth(const json::Value& value, int depth) {
    if (!value.is_object() && !value.is_array()) return oxa::ok_status();
    if (depth > kSchemaMaxDepth) {
        return oxa::invalid_argument("ir: schema nesting exceeds 128 levels");
    }
    if (value.is_array()) {
        for (const json::Value& child : value.as_array()) {
            OXA_RETURN_IF_ERROR(check_container_depth(child, depth + 1));
        }
        return oxa::ok_status();
    }
    for (const auto& [_, child] : value.as_object()) {
        OXA_RETURN_IF_ERROR(check_container_depth(child, depth + 1));
    }
    return oxa::ok_status();
}

// Point schema at the compact source-order text of its current value so a later
// serialize replays member order and number tokens (N-SC-13).
void remember_schema_text(json::Value& schema) {
    const std::string text = json::detail::schema_text(schema);
    auto held = std::make_shared<const std::string>(text);
    schema.set_span(0, static_cast<std::uint32_t>(text.size()), std::move(held));
    schema.set_replay_source(true);
}

// Mark every schema the strict encoder will write, including one no rule
// changed, so its verified source slice is emitted verbatim (N-SC-13). A
// schema built in memory has no slice: replaying it would make serialize and
// preserve_source chase each other, so only values that carry text arm here.
void arm_schema_replay(Request& req, const std::vector<SchemaSite>& sites) {
    for (const SchemaSite& site : sites) {
        if (const auto index = tool_site_index(site.path)) {
            if (req.tools && *index < req.tools->size()) {
                json::Value& schema = (*req.tools)[*index].input_schema;
                if (!schema.raw_slice().empty()) schema.set_replay_source(true);
            }
            continue;
        }
        if (req.params && req.params->response_format && req.params->response_format->schema) {
            json::Value& schema = *req.params->response_format->schema;
            if (!schema.raw_slice().empty()) schema.set_replay_source(true);
        }
    }
}

StatusOr<SchemaPlan> plan_schema(const SchemaSite& site, std::string_view target) {
  return plan_schema_hosted(site, target, "");
}

StatusOr<SchemaPlan> plan_schema_hosted(const SchemaSite& site, std::string_view target,
                                        std::string_view host) {
    if (!site.schema.is_object()) {
        return oxa::invalid_argument("ir: schema must be a JSON object");
    }
    OXA_RETURN_IF_ERROR(check_container_depth(site.schema, 1));
    const bool gemini_source = site.source == kSchemaDialectGeminiSchema;
    if (target == kSchemaTargetJsonSchema) {
        Planner planner;
        planner.dialect = std::string(kSchemaDialectJsonSchema);
        planner.rewrite = gemini_source;
        planner.host = std::string(host);
        json::Value schema = site.schema;
        OXA_RETURN_IF_ERROR(planner.walk(schema, "", true));
        if (host == std::string(oxa::ir::kSchemaHostAnthropic)) {
            auto cycle_issues = check_ref_cycles(schema, false);
            planner.issues.insert(planner.issues.end(), cycle_issues.begin(), cycle_issues.end());
        }
        if (!planner.issues.empty()) return SchemaPlan{"", json::Value::null(), std::move(planner.issues)};
        if (planner.changed) remember_schema_text(schema);
        return SchemaPlan{std::string(kSchemaDialectJsonSchema), std::move(schema), {}};
    }
    if (target == kSchemaTargetGemini) {
        if (gemini_source) {
            return SchemaPlan{std::string(kSchemaDialectGeminiSchema), site.schema, {}};
        }
        Planner preferred;
        preferred.dialect = std::string(kSchemaDialectGeminiJsonSchema);
        preferred.rules = true;
        json::Value schema = site.schema;
        OXA_RETURN_IF_ERROR(preferred.walk(schema, "", true));
        // N-SC-21: the Table GJ cycle rule is part of the default check.
        auto cycle_issues = check_ref_cycles(schema, true);
        preferred.issues.insert(preferred.issues.end(), cycle_issues.begin(), cycle_issues.end());
        if (preferred.issues.empty()) {
            return SchemaPlan{std::string(kSchemaDialectGeminiJsonSchema), site.schema, {}};
        }
        Planner fallback;
        fallback.dialect = std::string(kSchemaDialectGeminiSchema);
        fallback.upper = true;
        json::Value openapi = site.schema;
        OXA_RETURN_IF_ERROR(fallback.walk(openapi, "", true));
        if (fallback.issues.empty()) {
            if (fallback.changed) remember_schema_text(openapi);
            return SchemaPlan{std::string(kSchemaDialectGeminiSchema), std::move(openapi), {}};
        }
        return SchemaPlan{"", json::Value::null(), common_issues(preferred.issues, fallback.issues)};
    }
    return oxa::invalid_argument("ir: unsupported schema target \"" + std::string(target) + "\"");
}

StatusOr<StrictRequestPlan> plan_strict_request(const Request& request, std::string_view target,
                                                const StrictOptions& options) {
    if (!options.schema_fallback_name.empty()) {
        OXA_RETURN_IF_ERROR(validate_schema_fallback_name(options.schema_fallback_name));
    }
    const auto sites = request_schema_sites(request);
    StrictRequestPlan plan;
    plan.tool_hosts.assign(request.tools ? request.tools->size() : 0, std::string{});
    bool changed = false;
    for (const SchemaSite& site : sites) {
        OXA_ASSIGN_OR_RETURN(auto planned,
                             plan_schema_hosted(site, target, request_site_host(request, site, target, options.host_schema)));
        if (!planned.issues.empty()) {
            for (const auto& issue : planned.issues) plan.losses.push_back(schema_loss(site.path, issue));
        } else if (!json::structurally_equal(planned.schema, site.schema)) {
            changed = true;
        }
        if (planned.issues.empty()) {
            if (const auto index = tool_site_index(site.path)) {
                if (*index < plan.tool_hosts.size()) plan.tool_hosts[*index] = planned.host;
            } else if (site.path == "params.response_format.schema") {
                plan.response_host = planned.host;
            }
        }
        plan.sites.push_back(std::move(planned));
    }
    const bool anonymous = options.response_format_name_required && request.params &&
                           request.params->response_format &&
                           request.params->response_format->type == "json_schema" &&
                           request.params->response_format->name.empty();
    if (anonymous && options.schema_fallback_name.empty()) {
        const std::string detail = options.anonymous_name_loss_detail.empty()
                                       ? std::string(kAnonymousResponseFormatLossDetail)
                                       : options.anonymous_name_loss_detail;
        plan.losses.push_back(Loss{"params.response_format", "name",
                                   std::string(LOSS_UNSUPPORTED_SEMANTIC), detail});
    }
    if (!plan.losses.empty()) {
        plan.sites.clear();
        return plan;
    }
    if (!changed && !(anonymous && !options.schema_fallback_name.empty())) {
        Request armed = request;
        arm_schema_replay(armed, sites);
        plan.request = std::move(armed);
        return plan;
    }
    Request out = request;
    for (std::size_t i = 0; i < sites.size(); ++i) {
        if (const auto index = tool_site_index(sites[i].path)) {
            if (out.tools && *index < out.tools->size()) {
                (*out.tools)[*index].input_schema = plan.sites[i].schema;
            }
            continue;
        }
        if (out.params && out.params->response_format) {
            out.params->response_format->schema = plan.sites[i].schema;
        }
    }
    if (anonymous && !options.schema_fallback_name.empty() && out.params &&
        out.params->response_format) {
        out.params->response_format->name = options.schema_fallback_name;
    }
    arm_schema_replay(out, sites);
    plan.request = std::move(out);
    return plan;
}

std::string StrictRequestPlan::tool_host(std::size_t index) const {
    if (index < tool_hosts.size()) return tool_hosts[index];
    return {};
}

std::string StrictRequestPlan::response_format_host() const {
    return response_host;
}

// --- spec/24 §5a: reference-graph analysis (N-SC-21) ---

namespace {

struct RefEdge {
    const json::Value* to;
    bool ref_edge;
    bool property;
    bool required;
};

struct RefNode {
    std::string pointer;
    std::vector<RefEdge> edges;
};

bool ref_keep(const RefEdge& edge, bool required_only) {
    if (!required_only) return true;
    return edge.ref_edge || !edge.property || edge.required;
}

// Walks the schema tree in pre-order; the walk order is the loss order of
// N-SC-11. Edges keep the child's address, resolved against the node list by
// cycle_members.
void visit_ref_node(const json::Value& node, const std::string& pointer,
                    const json::Value& root, std::vector<RefNode>& nodes,
                    std::vector<const json::Value*>& order,
                    std::map<const json::Value*, bool>& seen) {
    const json::Value* key = &node;
    if (seen.count(key) != 0) return;
    seen.emplace(key, true);
    order.push_back(key);
    nodes.push_back(RefNode{pointer, {}});
    std::vector<RefEdge>& edges = nodes.back().edges;
    const json::Value* req_list = node.find("required");
    std::set<std::string> required;
    if (req_list != nullptr && req_list->is_array()) {
        for (const json::Value& item : req_list->as_array()) {
            if (item.is_string()) required.insert(item.as_string());
        }
    }
    for (const std::string& keyword : json::detail::ordered_keys(node)) {
        const json::Value* value = node.find(keyword);
        if (value == nullptr) continue;
        const std::string at = pointer + "/" + escape_pointer(keyword);
        if (keyword == "$ref") {
            if (value->is_string()) {
                const json::Value* target = decode_ref_target(root, value->as_string());
                if (target != nullptr) {
                    edges.push_back(RefEdge{target, true, false, false});
                }
            }
        } else if (keyword == "properties") {
            if (value->is_object()) {
                for (const std::string& name : json::detail::ordered_keys(*value)) {
                    const json::Value* child = value->find(name);
                    if (child != nullptr && child->is_object()) {
                        edges.push_back(RefEdge{child, false, true, required.count(name) != 0});
                        visit_ref_node(*child, at + "/" + escape_pointer(name), root, nodes, order, seen);
                    }
                }
            }
        } else if (keyword == "$defs" || keyword == "definitions" ||
                   keyword == "patternProperties" || keyword == "dependentSchemas") {
            if (value->is_object()) {
                for (const std::string& name : json::detail::ordered_keys(*value)) {
                    const json::Value* child = value->find(name);
                    if (child != nullptr && child->is_object()) {
                        edges.push_back(RefEdge{child, false, false, false});
                        visit_ref_node(*child, at + "/" + escape_pointer(name), root, nodes, order, seen);
                    }
                }
            }
        } else if (keyword == "items" || keyword == "contains" || keyword == "propertyNames" ||
                   keyword == "unevaluatedItems" || keyword == "unevaluatedProperties" ||
                   keyword == "not" || keyword == "if" || keyword == "then" || keyword == "else" ||
                   keyword == "contentSchema" || keyword == "additionalProperties") {
            if (value->is_object()) {
                edges.push_back(RefEdge{value, false, false, false});
                visit_ref_node(*value, at, root, nodes, order, seen);
            }
        } else if (keyword == "prefixItems" || keyword == "anyOf" || keyword == "allOf" ||
                   keyword == "oneOf") {
            if (value->is_array()) {
                for (std::size_t index = 0; index < value->as_array().size(); ++index) {
                    const json::Value& item = value->as_array()[index];
                    if (item.is_object()) {
                        edges.push_back(RefEdge{&item, false, false, false});
                        visit_ref_node(item, at + "/" + std::to_string(index), root, nodes, order,
                                       seen);
                    }
                }
            }
        }
    }
}

const json::Value* schema_member(const json::Value& object, std::string_view name) {
    const json::Value* child = object.find(name);
    return child != nullptr && child->is_object() ? child : nullptr;
}

}  // namespace

// --- spec/24 §5a: reference-graph analysis (N-SC-21) ---

namespace {

struct RefEdge {
    const json::Value* to;
    bool ref_edge;
    bool property;
    bool required;
};

struct RefNode {
    std::string pointer;
    std::vector<RefEdge> edges;
};

bool ref_keep(const RefEdge& edge, bool required_only) {
    if (!required_only) return true;
    return edge.ref_edge || !edge.property || edge.required;
}

// Walks the schema tree in pre-order; the walk order is the loss order of
// N-SC-11. Edges keep the child's address, resolved against the node list by
// cycle_members.
void visit_ref_node(const json::Value& node, const std::string& pointer,
                    const json::Value& root, std::vector<RefNode>& nodes,
                    std::vector<const json::Value*>& order,
                    std::map<const json::Value*, bool>& seen) {
    const json::Value* key = &node;
    if (seen.count(key) != 0) return;
    seen.emplace(key, true);
    order.push_back(key);
    nodes.push_back(RefNode{pointer, {}});
    std::vector<RefEdge>& edges = nodes.back().edges;
    const json::Value* req_list = node.find("required");
    std::set<std::string> required;
    if (req_list != nullptr && req_list->is_array()) {
        for (const json::Value& item : req_list->as_array()) {
            if (item.is_string()) required.insert(item.as_string());
        }
    }
    for (const std::string& keyword : json::detail::ordered_keys(node)) {
        const json::Value* value = node.find(keyword);
        if (value == nullptr) continue;
        const std::string at = pointer + "/" + escape_pointer(keyword);
        if (keyword == "$ref") {
            if (value->is_string()) {
                const json::Value* target = decode_ref_target(root, value->as_string());
                if (target != nullptr) {
                    edges.push_back(RefEdge{target, true, false, false});
                }
            }
        } else if (keyword == "properties") {
            if (value->is_object()) {
                for (const std::string& name : json::detail::ordered_keys(*value)) {
                    const json::Value* child = value->find(name);
                    if (child != nullptr && child->is_object()) {
                        edges.push_back(RefEdge{child, false, true, required.count(name) != 0});
                        visit_ref_node(*child, at + "/" + escape_pointer(name), root, nodes, order, seen);
                    }
                }
            }
        } else if (keyword == "$defs" || keyword == "definitions" ||
                   keyword == "patternProperties" || keyword == "dependentSchemas") {
            if (value->is_object()) {
                for (const std::string& name : json::detail::ordered_keys(*value)) {
                    const json::Value* child = value->find(name);
                    if (child != nullptr && child->is_object()) {
                        edges.push_back(RefEdge{child, false, false, false});
                        visit_ref_node(*child, at + "/" + escape_pointer(name), root, nodes, order, seen);
                    }
                }
            }
        } else if (keyword == "items" || keyword == "contains" || keyword == "propertyNames" ||
                   keyword == "unevaluatedItems" || keyword == "unevaluatedProperties" ||
                   keyword == "not" || keyword == "if" || keyword == "then" || keyword == "else" ||
                   keyword == "contentSchema" || keyword == "additionalProperties") {
            if (value->is_object()) {
                edges.push_back(RefEdge{value, false, false, false});
                visit_ref_node(*value, at, root, nodes, order, seen);
            }
        } else if (keyword == "prefixItems" || keyword == "anyOf" || keyword == "allOf" ||
                   keyword == "oneOf") {
            if (value->is_array()) {
                for (std::size_t index = 0; index < value->as_array().size(); ++index) {
                    const json::Value& item = value->as_array()[index];
                    if (item.is_object()) {
                        edges.push_back(RefEdge{&item, false, false, false});
                        visit_ref_node(item, at + "/" + std::to_string(index), root, nodes, order,
                                       seen);
                    }
                }
            }
        }
    }
}

const json::Value* schema_member(const json::Value& object, std::string_view name) {
    const json::Value* child = object.find(name);
    return child != nullptr && child->is_object() ? child : nullptr;
}

}  // namespace

const json::Value* decode_ref_target(const json::Value& root, std::string_view reference) {
    if (reference == "#") return &root;
    if (reference.rfind("#/", 0) != 0) return nullptr;
    std::vector<std::string> segments;
    std::size_t begin = 2;
    while (begin <= reference.size()) {
        std::size_t slash = reference.find('/', begin);
        if (slash == std::string_view::npos) slash = reference.size();
        std::string segment(reference.substr(begin, slash - begin));
        // Unescape ~1 and ~0 in place.
        std::string out;
        for (std::size_t i = 0; i < segment.size(); ++i) {
            if (segment[i] == '~' && i + 1 < segment.size()) {
                if (segment[i + 1] == '1') {
                    out.push_back('/');
                    ++i;
                    continue;
                }
                if (segment[i + 1] == '0') {
                    out.push_back('~');
                    ++i;
                    continue;
                }
            }
            out.push_back(segment[i]);
        }
        segments.push_back(std::move(out));
        begin = slash + 1;
    }
    const json::Value* current = &root;
    bool in_group = false;
    for (std::size_t index = 0; index < segments.size(); ++index) {
        const std::string& segment = segments[index];
        if (in_group) {
            current = schema_member(*current, segment);
            if (current == nullptr) return nullptr;
            in_group = false;
            continue;
        }
        if (segment == "prefixItems" || segment == "anyOf" || segment == "allOf" ||
            segment == "oneOf") {
            const json::Value* array = current->find(segment);
            if (array == nullptr || !array->is_array() || index + 1 >= segments.size())
                return nullptr;
            ++index;
            std::string position_text = segments[index];
            std::int64_t position = 0;
            const char* data = position_text.data();
            auto [ptr, ec] = std::from_chars(data, data + position_text.size(), position);
            if (ec != std::errc{} || ptr != data + position_text.size() || position < 0 ||
                static_cast<std::size_t>(position) >= array->as_array().size())
                return nullptr;
            const json::Value& child = array->as_array()[static_cast<std::size_t>(position)];
            if (!child.is_object()) return nullptr;
            current = &child;
            continue;
        }
        if (segment == "properties" || segment == "$defs" || segment == "definitions") {
            const json::Value* group = current->find(segment);
            if (group == nullptr || !group->is_object()) return nullptr;
            current = group;
            in_group = true;
            continue;
        }
        if (segment == "items" || segment == "additionalProperties") {
            current = schema_member(*current, segment);
            if (current == nullptr) return nullptr;
            continue;
        }
        return nullptr;
    }
    return in_group ? nullptr : current;
}

// Returns, in discovery order, every node on a cycle of the graph kept by
// required_only's edge filter: a member of a strongly connected component of
// two or more nodes, or a node with an edge to itself (N-SC-21). Iterative
// Tarjan over explicit edge lists.
std::vector<std::size_t> cycle_members(const std::vector<RefNode>& nodes,
                                       const std::vector<const json::Value*>& order,
                                       bool required_only) {
    std::map<const json::Value*, std::size_t> positions;
    for (std::size_t index = 0; index < order.size(); ++index) positions.emplace(order[index], index);
    std::vector<std::vector<std::size_t>> adjacency(order.size());
    std::vector<bool> self_edge(order.size(), false);
    for (std::size_t from = 0; from < nodes.size(); ++from) {
        for (const RefEdge& edge : nodes[from].edges) {
            if (!ref_keep(edge, required_only)) continue;
            auto it = positions.find(edge.to);
            if (it == positions.end()) continue;
            adjacency[from].push_back(it->second);
            if (it->second == from) self_edge[from] = true;
        }
    }
    constexpr std::int64_t UNVISITED = -1;
    std::vector<std::int64_t> num(order.size(), UNVISITED);
    std::vector<std::int64_t> low(order.size(), UNVISITED);
    std::vector<bool> on_stack(order.size(), false);
    std::vector<std::size_t> stack;
    std::vector<bool> on_cycle(order.size(), false);
    std::int64_t counter = 0;
    std::vector<std::pair<std::size_t, std::size_t>> frames;
    for (std::size_t start = 0; start < order.size(); ++start) {
        if (num[start] != UNVISITED) continue;
        frames.push_back({start, 0});
        while (!frames.empty()) {
            auto& [v, next] = frames.back();
            if (next == 0 && num[v] == UNVISITED) {
                num[v] = counter;
                low[v] = counter;
                ++counter;
                stack.push_back(v);
                on_stack[v] = true;
            }
            if (next < adjacency[v].size()) {
                std::size_t successor = adjacency[v][next];
                ++next;
                if (num[successor] == UNVISITED) {
                    frames.push_back({successor, 0});
                } else if (on_stack[successor] && num[successor] < low[v]) {
                    low[v] = num[successor];
                }
                continue;
            }
            // Finish v: fold its lowlink into the parent's and pop the strongly
            // connected component when it closes here.
            frames.pop_back();
            if (low[v] == num[v]) {
                std::vector<std::size_t> component;
                while (!stack.empty()) {
                    std::size_t top = stack.back();
                    stack.pop_back();
                    on_stack[top] = false;
                    component.push_back(top);
                    if (top == v) break;
                }
                if (component.size() >= 2) {
                    for (std::size_t member : component) on_cycle[member] = true;
                }
            }
            if (!frames.empty()) {
                auto& parent = frames.back();
                if (low[v] < low[parent.first]) low[parent.first] = low[v];
            }
        }
    }
    std::vector<std::size_t> members;
    for (std::size_t index = 0; index < order.size(); ++index) {
        if (on_cycle[index] || self_edge[index]) members.push_back(index);
    }
    return members;
}

std::vector<SchemaIssue> check_ref_cycles(const json::Value& root, bool required_only) {
    std::vector<RefNode> nodes;
    std::vector<const json::Value*> order;
    std::map<const json::Value*, bool> seen;
    visit_ref_node(root, "", root, nodes, order, seen);
    std::vector<SchemaIssue> issues;
    for (std::size_t index : cycle_members(nodes, order, required_only)) {
        issues.push_back(SchemaIssue{
            nodes[index].pointer,
            "$ref",
            required_only ? std::string(kCyclicRequiredDetail) : std::string(kHostRecursiveDetail),
        });
    }
    return issues;
}

// Applies the gate of N-SC-18 to one site: an OpenAI profile checks a site
// only when its strict flag is true; the Anthropic profile checks the
// response-format site unconditionally and a tool only under strict.
std::string request_site_host(const Request& request, const SchemaSite& site,
                              std::string_view target, std::string_view profile) {
    if (target != kSchemaTargetJsonSchema || profile.empty()) return "";
    std::string static_profile;
    if (profile == std::string(oxa::ir::kSchemaHostOpenAIStrict))
        static_profile = std::string(oxa::ir::kSchemaHostOpenAIStrict);
    else if (profile == std::string(oxa::ir::kSchemaHostAnthropic))
        static_profile = std::string(oxa::ir::kSchemaHostAnthropic);
    else
        return "";
    if (site.path == "params.response_format.schema") {
        if (static_profile == std::string(oxa::ir::kSchemaHostAnthropic)) return static_profile;
        if (request.response_format.has_value() &&
            request.response_format->type == "json_schema" &&
            request.response_format->strict.has_value() && *request.response_format->strict) {
            return static_profile;
        }
        return "";
    }
    // tools[i].input_schema
    std::regex tool_pattern(R"(tools\[(\d+)\]\.input_schema)");
    std::smatch match;
    if (std::regex_match(site.path, match, tool_pattern)) {
        const std::size_t index = static_cast<std::size_t>(std::stoul(match[1].str()));
        if (index < request.tools.size() && request.tools[index].strict.has_value() &&
            *request.tools[index].strict) {
            return static_profile;
        }
    }
    return "";
}



}  // namespace oxa::ir


