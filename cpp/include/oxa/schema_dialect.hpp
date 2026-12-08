#pragma once

// Strict schema planning (spec/23). A schema is carried verbatim, rewritten by
// a documented equivalence, or the request is refused.

#include <optional>
#include <string>
#include <string_view>
#include <vector>

#include "oxa/ir.hpp"
#include "oxa/json.hpp"
#include "oxa/status.hpp"

namespace oxa::ir {

inline constexpr std::string_view kSchemaDialectJsonSchema = "json-schema";
inline constexpr std::string_view kSchemaDialectGeminiSchema = "gemini-schema";
inline constexpr std::string_view kSchemaDialectGeminiJsonSchema = "gemini-json-schema";
inline constexpr std::string_view kSchemaTargetJsonSchema = "json-schema";
inline constexpr std::string_view kSchemaTargetGemini = "gemini";
inline constexpr std::string_view kAnonymousResponseFormatLossDetail =
    "the target face requires a non-empty response format name";

struct SchemaSite {
    std::string path;
    json::Value schema;
    std::string source;
};

struct SchemaIssue {
    std::string pointer;
    std::string keyword;
    std::string detail;

    bool operator==(const SchemaIssue& other) const {
        return pointer == other.pointer && keyword == other.keyword && detail == other.detail;
    }
};

struct SchemaPlan {
    std::string host;
    json::Value schema;
    std::vector<SchemaIssue> issues;
};

struct StrictOptions {
    bool response_format_name_required = false;
    std::string schema_fallback_name;
    std::string anonymous_name_loss_detail;
};

// `request` is the request to encode. A refusal has no request: `losses` then
// holds the refusals and nothing else (spec/23 N-SC-10).
struct StrictRequestPlan {
    std::optional<Request> request;
    std::vector<SchemaPlan> sites;
    std::vector<Loss> losses;
    // Host of tools[i], empty when that tool has no schema. Indexed for O(1) lookup.
    std::vector<std::string> tool_hosts;
    std::string response_host;

    std::string tool_host(std::size_t index) const;
    std::string response_format_host() const;
};

// A strict encode. No value means the request was refused (spec/23 N-SC-2).
struct StrictWire {
    std::optional<json::Value> value;
    std::vector<Loss> losses;
};

Loss schema_loss(std::string_view site_path, const SchemaIssue& issue);
std::vector<SchemaSite> request_schema_sites(const Request& request);
std::string tool_schema_dialect(const Tool& tool);
std::string response_schema_dialect(const Request& request);
Status validate_schema_fallback_name(std::string_view name);
StatusOr<SchemaPlan> plan_schema(const SchemaSite& site, std::string_view target);
StatusOr<StrictRequestPlan> plan_strict_request(const Request& request, std::string_view target,
                                                const StrictOptions& options);

}  // namespace oxa::ir
