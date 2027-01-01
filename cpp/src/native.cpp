#include <set>
#include <string>
#include <vector>

#include "oxa/ir.hpp"

namespace oxa::ir {

namespace {

enum class HostType {
    Request,
    System,
    Content,
    Tool,
};

Status validate_annotations(const std::vector<NativeAnnotation>& annotations,
                            HostType host,
                            std::string_view path) {
    std::set<std::string> seen;
    for (std::size_t i = 0; i < annotations.size(); ++i) {
        const auto& ann = annotations[i];
        if (ann.source.empty()) {
            return invalid_argument(std::string(path) + ".native[" + std::to_string(i) + "]: source cannot be empty");
        }
        if (ann.kind.empty()) {
            return invalid_argument(std::string(path) + ".native[" + std::to_string(i) + "]: kind cannot be empty");
        }
        auto parsed = json::parse(ann.value);
        if (!parsed.ok()) {
            return invalid_argument(std::string(path) + ".native[" + std::to_string(i) + "]: value is not valid JSON text");
        }
        if (ann.omission.has_value() && ann.omission->field.empty()) {
            return invalid_argument(std::string(path) + ".native[" + std::to_string(i) + "]: omission field cannot be empty");
        }
        if (ann.omission.has_value() && ann.omission->reason != std::string(LOSS_UNMAPPED_FIELD) &&
            ann.omission->reason != std::string(LOSS_UNMAPPED_VALUE) &&
            ann.omission->reason != std::string(LOSS_UNSUPPORTED_SEMANTIC) &&
            ann.omission->reason != std::string(LOSS_DEGRADED)) {
            return invalid_argument(std::string(path) + ".native[" + std::to_string(i) +
                                    "]: omission reason is not one of the four request reasons");
        }
        std::string key = ann.source + ":" + ann.kind;
        if (!seen.insert(key).second) {
            return invalid_argument(std::string(path) + ": duplicate native annotation for " + key);
        }

        if (ann.source == NATIVE_SOURCE_ANTHROPIC) {
            if (ann.kind == NATIVE_KIND_THINKING_MODE) {
                if (host != HostType::Request) {
                    return invalid_argument(std::string(path) + ": anthropic " + ann.kind + " is only allowed on Request");
                }
                std::string s = parsed->is_string() ? parsed->as_string() : "";
                if (s != "adaptive" && s != "enabled" && s != "disabled" && s != "between_tools") {
                    return invalid_argument("invalid thinking_mode \"" + s + "\"");
                }
            } else if (ann.kind == NATIVE_KIND_TOP_K) {
                if (host != HostType::Request) {
                    return invalid_argument(std::string(path) + ": anthropic " + ann.kind + " is only allowed on Request");
                }
                if (!parsed->is_int() || parsed->as_int() < 0 || parsed->as_int() > 9007199254740991LL) {
                    return invalid_argument("invalid top_k " + ann.value);
                }
            } else if (ann.kind == NATIVE_KIND_DISABLE_PARALLEL_TOOL_USE) {
                if (host != HostType::Request) {
                    return invalid_argument(std::string(path) + ": anthropic " + ann.kind + " is only allowed on Request");
                }
                if (!parsed->is_bool()) {
                    return invalid_argument("invalid disable_parallel_tool_use " + ann.value);
                }
            } else if (ann.kind == NATIVE_KIND_THINKING_BUDGET) {
                if (host != HostType::Request) {
                    return invalid_argument(std::string(path) + ": anthropic " + ann.kind + " is only allowed on Request");
                }
                if (!parsed->is_int() || parsed->as_int() <= 0) {
                    return invalid_argument("anthropic thinking_budget must be a positive integer");
                }
            } else if (ann.kind == NATIVE_KIND_THINKING_DISPLAY) {
                if (host != HostType::Request) {
                    return invalid_argument(std::string(path) + ": anthropic " + ann.kind + " is only allowed on Request");
                }
                std::string s = parsed->is_string() ? parsed->as_string() : "";
                if (s != "summarized" && s != "omitted" && s != "updates") {
                    return invalid_argument("invalid thinking_display \"" + s + "\"");
                }
            } else if (ann.kind == NATIVE_KIND_OUTPUT_EFFORT) {
                if (host != HostType::Request) {
                    return invalid_argument(std::string(path) + ": anthropic " + ann.kind + " is only allowed on Request");
                }
                std::string s = parsed->is_string() ? parsed->as_string() : "";
                if (s != "low" && s != "medium" && s != "high" && s != "xhigh" && s != "max") {
                    return invalid_argument("invalid output_effort \"" + s + "\"");
                }
            } else if (ann.kind == NATIVE_KIND_CONTEXT_MANAGEMENT) {
                if (host != HostType::Request) {
                    return invalid_argument(std::string(path) + ": anthropic " + ann.kind + " is only allowed on Request");
                }
                if (!parsed->is_object() || parsed->find("edits") == nullptr || !parsed->find("edits")->is_array()) {
                    return invalid_argument("context_management requires edits array");
                }
            } else if (ann.kind == NATIVE_KIND_CACHE_CONTROL) {
                if (!parsed->is_object()) {
                    return invalid_argument("invalid cache_control object");
                }
                const auto* t = parsed->find("type");
                if (t == nullptr || !t->is_string() || t->as_string() != "ephemeral") {
                    return invalid_argument("invalid cache_control object");
                }
                if (const auto* ttl = parsed->find("ttl")) {
                    std::string ttl_str = ttl->is_string() ? ttl->as_string() : "";
                    if (ttl_str != "5m" && ttl_str != "1h") {
                        return invalid_argument("invalid cache_control ttl \"" + ttl_str + "\"");
                    }
                }
            } else if (ann.kind == NATIVE_KIND_DEFER_LOADING) {
                if (host != HostType::Tool) {
                    return invalid_argument(std::string(path) + ": anthropic " + ann.kind + " is only allowed on Tool");
                }
                if (!parsed->is_bool() || !parsed->as_bool()) {
                    return invalid_argument("invalid defer_loading " + ann.value);
                }
            } else if (ann.kind == NATIVE_KIND_EAGER_INPUT_STREAMING) {
                if (host != HostType::Tool) {
                    return invalid_argument(std::string(path) + ": anthropic " + ann.kind + " is only allowed on Tool");
                }
                if (!parsed->is_bool()) {
                    return invalid_argument("invalid eager_input_streaming " + ann.value);
                }
            } else if (ann.kind == NATIVE_KIND_DOCUMENT_TITLE || ann.kind == NATIVE_KIND_DOCUMENT_CONTEXT) {
                if (host != HostType::Content) {
                    return invalid_argument(std::string(path) + ": anthropic " + ann.kind + " is only allowed on content blocks");
                }
                if (!parsed->is_string()) {
                    return invalid_argument("anthropic " + ann.kind + " value must be a JSON string");
                }
            } else if (ann.kind == NATIVE_KIND_DOCUMENT_CITATIONS) {
                if (host != HostType::Content) {
                    return invalid_argument(std::string(path) + ": anthropic " + ann.kind + " is only allowed on content blocks");
                }
                if (!parsed->is_object()) {
                    return invalid_argument("anthropic " + ann.kind + " value must be a JSON object");
                }
                if (const auto* enabled = parsed->find("enabled")) {
                    if (!enabled->is_bool()) {
                        return invalid_argument("anthropic " + ann.kind + " enabled must be a boolean");
                    }
                }
            } else if (ann.kind == NATIVE_KIND_RESUMPTION) {
                if (host != HostType::Request) {
                    return invalid_argument(std::string(path) + ": anthropic " + ann.kind + " is only allowed on Request");
                }
                if (!parsed->is_object()) {
                    return invalid_argument("invalid resumption " + ann.value);
                }
                for (const auto& [key, _] : parsed->as_object()) {
                    if (key != "type" && key != "token") {
                        return invalid_argument("invalid resumption member \"" + key + "\"");
                    }
                }
                const auto* kind = parsed->find("type");
                if (kind == nullptr || !kind->is_string() ||
                    (kind->as_string() != "enabled" && kind->as_string() != "disabled")) {
                    return invalid_argument("invalid resumption type " + ann.value);
                }
                if (const auto* token = parsed->find("token")) {
                    if (kind->as_string() == "disabled") {
                        return invalid_argument("resumption token is not allowed with disabled");
                    }
                    if (!token->is_string()) {
                        return invalid_argument("invalid resumption token " + ann.value);
                    }
                }
            }
        } else if (ann.source == NATIVE_SOURCE_OPENAI) {
            if (ann.kind == NATIVE_KIND_MAX_COMPLETION_TOKENS) {
                if (host != HostType::Request) {
                    return invalid_argument(std::string(path) + ": openai " + ann.kind + " is only allowed on Request");
                }
                if (!parsed->is_bool() || !parsed->as_bool()) {
                    return invalid_argument("invalid max_completion_tokens " + ann.value);
                }
            } else if (ann.kind == NATIVE_KIND_STORE) {
                if (host != HostType::Request) {
                    return invalid_argument(std::string(path) + ": openai " + ann.kind + " is only allowed on Request");
                }
                if (!parsed->is_bool() && !parsed->is_null()) {
                    return invalid_argument("invalid store " + ann.value);
                }
            } else if (ann.kind == NATIVE_KIND_STREAM) {
                if (host != HostType::Request) {
                    return invalid_argument(std::string(path) + ": openai " + ann.kind + " is only allowed on Request");
                }
                if (!parsed->is_bool() && !parsed->is_null()) {
                    return invalid_argument("invalid stream " + ann.value);
                }
            } else if (ann.kind == NATIVE_KIND_STREAM_OPTIONS) {
                if (host != HostType::Request) {
                    return invalid_argument(std::string(path) + ": openai " + ann.kind + " is only allowed on Request");
                }
                if (!parsed->is_null()) {
                    if (!parsed->is_object()) {
                        return invalid_argument("invalid stream_options " + ann.value);
                    }
                    if (const auto* iu = parsed->find("include_usage"); iu && !iu->is_bool()) {
                        return invalid_argument("invalid stream_options " + ann.value + ": include_usage must be a boolean");
                    }
                    if (const auto* io = parsed->find("include_obfuscation"); io && !io->is_bool()) {
                        return invalid_argument("invalid stream_options " + ann.value + ": include_obfuscation must be a boolean");
                    }
                }
            } else if (ann.kind == NATIVE_KIND_CONTAINER) {
                if (host != HostType::Tool) {
                    return invalid_argument(std::string(path) + ": openai container is only allowed on Tool");
                }
                if (!parsed->is_object() && !parsed->is_string()) {
                    return invalid_argument(std::string(path) + ": openai container must be an object with path array or string");
                }
            } else if (ann.kind == NATIVE_KIND_DEFER_LOADING) {
                if (host != HostType::Tool) {
                    return invalid_argument(std::string(path) + ": openai defer_loading is only allowed on Tool");
                }
                if (!parsed->is_bool() || !parsed->as_bool()) {
                    return invalid_argument("invalid defer_loading " + ann.value);
                }
            } else if (ann.kind == NATIVE_KIND_PROMPT_CACHE_KEY) {
                if (host != HostType::Request) {
                    return invalid_argument(std::string(path) + ": openai " + ann.kind + " is only allowed on Request");
                }
                if (!parsed->is_string()) {
                    return invalid_argument("invalid prompt_cache_key " + ann.value);
                }
            } else if (ann.kind == NATIVE_KIND_PROMPT_CACHE_OPTIONS) {
                if (host != HostType::Request) {
                    return invalid_argument(std::string(path) + ": openai " + ann.kind + " is only allowed on Request");
                }
                if (!parsed->is_object() && !parsed->is_null()) {
                    return invalid_argument("invalid prompt_cache_options " + ann.value);
                }
            } else if (ann.kind == NATIVE_KIND_PROMPT_CACHE_BREAKPOINT) {
                if (host != HostType::Content && host != HostType::System) {
                    return invalid_argument(std::string(path) + ": openai " + ann.kind + " is only allowed on content or system blocks");
                }
                if (!parsed->is_object()) {
                    return invalid_argument("invalid prompt_cache_breakpoint " + ann.value);
                }
            }
        }
    }
    return ok_status();
}

Status validate_block_native(const Block& blk, HostType host, std::string_view path);

static Status check_no_prompt_cache_breakpoint(const std::vector<NativeAnnotation>& native, std::string_view path) {
    for (std::size_t i = 0; i < native.size(); ++i) {
        if (native[i].source == NATIVE_SOURCE_OPENAI && native[i].kind == NATIVE_KIND_PROMPT_CACHE_BREAKPOINT) {
            return invalid_argument(std::string(path) + ".native[" + std::to_string(i) + "]: openai prompt_cache_breakpoint is only allowed on text, image, or document blocks");
        }
    }
    return ok_status();
}

struct BlockValidator {
    HostType host;
    std::string_view path;

    Status operator()(const WebSearchCallBlock& b) const {
        auto result = inspect_web_search_call(b, path);
        return result.ok() ? ok_status() : result.status();
    }
    Status operator()(const TextBlock& b) const {
        return validate_annotations(b.native, host, path);
    }
    Status operator()(const ThinkingBlock& b) const {
        auto st = validate_annotations(b.native, host, path);
        if (!st.ok()) return st;
        return check_no_prompt_cache_breakpoint(b.native, path);
    }
    Status operator()(const RedactedThinkingBlock& b) const {
        auto st = validate_annotations(b.native, host, path);
        if (!st.ok()) return st;
        return check_no_prompt_cache_breakpoint(b.native, path);
    }
    Status operator()(const EncryptedContentBlock& b) const {
        auto st = validate_annotations(b.native, host, path);
        if (!st.ok()) return st;
        return check_no_prompt_cache_breakpoint(b.native, path);
    }
    Status operator()(const ImageBlock& b) const {
        return validate_annotations(b.native, host, path);
    }
    Status operator()(const DocumentBlock& b) const {
        return validate_annotations(b.native, host, path);
    }
    Status operator()(const AudioBlock& b) const {
        auto st = validate_annotations(b.native, host, path);
        if (!st.ok()) return st;
        return check_no_prompt_cache_breakpoint(b.native, path);
    }
    Status operator()(const ToolReferenceBlock& b) const {
        auto st = validate_annotations(b.native, host, path);
        if (!st.ok()) return st;
        return check_no_prompt_cache_breakpoint(b.native, path);
    }
    Status operator()(const ToolUseBlock& b) const {
        auto st = validate_annotations(b.native, host, path);
        if (!st.ok()) return st;
        return check_no_prompt_cache_breakpoint(b.native, path);
    }
    Status operator()(const CustomToolUseBlock& b) const {
        auto st = validate_annotations(b.native, host, path);
        if (!st.ok()) return st;
        return check_no_prompt_cache_breakpoint(b.native, path);
    }
    Status operator()(const ApplyPatchToolUseBlock& b) const {
        auto st = validate_annotations(b.native, host, path);
        if (!st.ok()) return st;
        return check_no_prompt_cache_breakpoint(b.native, path);
    }
    Status operator()(const ApplyPatchToolResultBlock& b) const {
        auto st = validate_annotations(b.native, host, path);
        if (!st.ok()) return st;
        return check_no_prompt_cache_breakpoint(b.native, path);
    }
    Status operator()(const CompactionBlock& b) const {
        auto st = validate_annotations(b.native, host, path);
        if (!st.ok()) return st;
        return check_no_prompt_cache_breakpoint(b.native, path);
    }
    Status operator()(const RefusalBlock& b) const {
        auto st = validate_annotations(b.native, host, path);
        if (!st.ok()) return st;
        return check_no_prompt_cache_breakpoint(b.native, path);
    }
    Status operator()(const CompactionItemBlock& b) const {
        if (b.encrypted_content.empty()) {
            return invalid_argument("ir: " + std::string(path) + ": compaction_item encrypted_content is required");
        }
        return ok_status();
    }
    Status operator()(const ServerToolUseBlock& b) const {
        if (b.id.empty()) return invalid_argument("ir: " + std::string(path) + ": server_tool_use requires id");
        if (b.name != "web_search") return invalid_argument("ir: " + std::string(path) + ": server_tool_use name must be \"web_search\"");
        if (b.input.empty()) return invalid_argument("ir: " + std::string(path) + ": server_tool_use requires input");
        return validate_annotations(b.native, host, path);
    }
    Status operator()(const WebSearchToolResultBlock& b) const {
        if (b.tool_use_id.empty()) return invalid_argument("ir: " + std::string(path) + ": web_search_tool_result requires tool_use_id");
        if (b.content.empty()) return invalid_argument("ir: " + std::string(path) + ": web_search_tool_result requires content");
        return validate_annotations(b.native, host, path);
    }
    Status operator()(const ToolResultBlock& b) const {
        auto st = validate_annotations(b.native, host, path);
        if (!st.ok()) return st;
        auto bp_st = check_no_prompt_cache_breakpoint(b.native, path);
        if (!bp_st.ok()) return bp_st;
        for (std::size_t k = 0; k < b.content.size(); ++k) {
            std::string child_path = std::string(path) + ".content[" + std::to_string(k) + "]";
            auto child_st = validate_block_native(b.content[k].block, host, child_path);
            if (!child_st.ok()) return child_st;
        }
        return ok_status();
    }
    Status operator()(const CustomToolResultBlock& b) const {
        auto st = validate_annotations(b.native, host, path);
        if (!st.ok()) return st;
        auto bp_st = check_no_prompt_cache_breakpoint(b.native, path);
        if (!bp_st.ok()) return bp_st;
        if (const auto* vec = std::get_if<std::vector<BlockHolder>>(&b.output)) {
            for (std::size_t k = 0; k < vec->size(); ++k) {
                std::string child_path = std::string(path) + ".output.content[" + std::to_string(k) + "]";
                auto child_st = validate_block_native((*vec)[k].block, host, child_path);
                if (!child_st.ok()) return child_st;
            }
        }
        return ok_status();
    }
};

Status validate_block_native(const Block& blk, HostType host, std::string_view path) {
    return std::visit(BlockValidator{host, path}, blk);
}

void append_omission_loss(std::vector<Loss>& losses,
                          const NativeAnnotation& ann,
                          std::string_view path,
                          bool has_active_budget_proj,
                          const std::optional<std::string>& current_effort,
                          std::string_view target,
                          bool breakpoint_host = false) {
    if (ann.source == NATIVE_SOURCE_OPENAI) {
        if (ann.kind == NATIVE_KIND_MAX_COMPLETION_TOKENS || ann.kind == NATIVE_KIND_STREAM) {
            return;
        }
        if (ann.kind == NATIVE_KIND_STREAM_OPTIONS) {
            if (target == "chatcompletions") {
                return;
            }
            auto parsed = json::parse(ann.value);
            bool has_usage_true = false;
            if (parsed.ok() && parsed->is_object()) {
                const auto* iu = parsed->find("include_usage");
                if (iu && iu->is_bool() && iu->as_bool()) {
                    has_usage_true = true;
                }
            }
            if (has_usage_true) {
                std::string field = "stream_options";
                std::string reason = std::string(LOSS_DEGRADED);
                std::string detail = std::string(STREAM_OPTIONS_LOSS_DETAIL);
                if (ann.omission.has_value()) {
                    if (!ann.omission->field.empty()) field = ann.omission->field;
                    if (!ann.omission->reason.empty()) reason = ann.omission->reason;
                    if (ann.omission->detail.has_value() && !ann.omission->detail->empty()) {
                        detail = *ann.omission->detail;
                    }
                }
                losses.push_back(Loss{std::string(path), std::move(field), std::move(reason), std::move(detail)});
            }
            return;
        }
        if (ann.kind == NATIVE_KIND_STORE) {
            if (target == "chatcompletions" || target == "responses") {
                return;
            }
            auto parsed = json::parse(ann.value);
            if (parsed.ok() && parsed->is_bool() && parsed->as_bool()) {
                std::string field = "store";
                std::string reason = std::string(LOSS_UNSUPPORTED_SEMANTIC);
                std::string detail = "target does not support output retention";
                if (ann.omission.has_value()) {
                    if (!ann.omission->field.empty()) field = ann.omission->field;
                    if (!ann.omission->reason.empty()) reason = ann.omission->reason;
                    if (ann.omission->detail.has_value() && !ann.omission->detail->empty()) {
                        detail = *ann.omission->detail;
                    }
                }
                losses.push_back(Loss{std::string(path), std::move(field), std::move(reason), std::move(detail)});
            }
            return;
        }
        if (ann.kind == NATIVE_KIND_PROMPT_CACHE_KEY) {
            if (target == "chatcompletions" || target == "responses") {
                return;
            }
            std::string field = "prompt_cache_key";
            std::string reason = std::string(LOSS_UNMAPPED_FIELD);
            std::string detail = std::string(PROMPT_CACHE_KEY_LOSS_DETAIL);
            if (ann.omission.has_value()) {
                if (!ann.omission->field.empty()) field = ann.omission->field;
                if (!ann.omission->reason.empty()) reason = ann.omission->reason;
                if (ann.omission->detail.has_value() && !ann.omission->detail->empty()) {
                    detail = *ann.omission->detail;
                }
            }
            losses.push_back(Loss{std::string(path), std::move(field), std::move(reason), std::move(detail)});
            return;
        }
        if (ann.kind == NATIVE_KIND_PROMPT_CACHE_OPTIONS) {
            if (target == "chatcompletions" || target == "responses") {
                return;
            }
            std::string field = "prompt_cache_options";
            std::string reason = std::string(LOSS_UNMAPPED_FIELD);
            std::string detail = std::string(PROMPT_CACHE_OPTIONS_LOSS_DETAIL);
            if (ann.omission.has_value()) {
                if (!ann.omission->field.empty()) field = ann.omission->field;
                if (!ann.omission->reason.empty()) reason = ann.omission->reason;
                if (ann.omission->detail.has_value() && !ann.omission->detail->empty()) {
                    detail = *ann.omission->detail;
                }
            }
            losses.push_back(Loss{std::string(path), std::move(field), std::move(reason), std::move(detail)});
            return;
        }
        if (ann.kind == NATIVE_KIND_PROMPT_CACHE_BREAKPOINT) {
            if (target == "chatcompletions" || target == "responses") {
                return;
            }
            if (target == "anthropic" && breakpoint_host) {
                if (auto parsed = json::parse(ann.value); parsed.ok() && parsed->is_object()) {
                    if (parsed->find("mode")) losses.push_back(Loss{std::string(path), "mode", std::string(LOSS_UNMAPPED_FIELD), "prompt_cache_breakpoint.mode is not represented by cache_control"});
                    if (parsed->find("ttl")) losses.push_back(Loss{std::string(path), "ttl", std::string(LOSS_UNMAPPED_FIELD), "prompt_cache_breakpoint.ttl has no equivalent cache_control ttl"});
                }
                return;
            }
            std::string field = "prompt_cache_breakpoint";
            std::string reason = std::string(LOSS_UNMAPPED_FIELD);
            std::string detail = std::string(PROMPT_CACHE_BREAKPOINT_LOSS_DETAIL);
            if (ann.omission.has_value()) {
                if (!ann.omission->field.empty()) field = ann.omission->field;
                if (!ann.omission->reason.empty()) reason = ann.omission->reason;
                if (ann.omission->detail.has_value() && !ann.omission->detail->empty()) {
                    detail = *ann.omission->detail;
                }
            }
            losses.push_back(Loss{std::string(path), std::move(field), std::move(reason), std::move(detail)});
            return;
        }
        if (target == "responses") {
            return;
        }
        if (target == "anthropic" && ann.kind == NATIVE_KIND_DEFER_LOADING) {
            return;
        }
        if (ann.omission.has_value()) {
            losses.push_back(Loss{
                std::string(path),
                ann.omission->field,
                ann.omission->reason,
                ann.omission->detail.value_or(""),
            });
        }
        return;
    }
    if (ann.source == "google") {
        append_google_native_loss(losses, ann, std::string(path), target);
        return;
    }
    if (ann.source != NATIVE_SOURCE_ANTHROPIC) {
        losses.push_back(Loss{
            std::string(path),
            "source",
            std::string(LOSS_UNSUPPORTED_SEMANTIC),
            "unsupported native option source \"" + ann.source + "\"",
        });
        return;
    }

    if (ann.kind == NATIVE_KIND_OUTPUT_EFFORT) {
        return;
    }

    if (ann.kind == NATIVE_KIND_THINKING_MODE) {
        if (has_active_budget_proj) {
            return;
        }
        if (ann.omission.has_value()) {
            losses.push_back(Loss{
                std::string(path),
                ann.omission->field,
                ann.omission->reason,
                ann.omission->detail.value_or(""),
            });
        } else {
            losses.push_back(Loss{
                std::string(path),
                "type",
                std::string(LOSS_UNMAPPED_FIELD),
                "",
            });
        }
        return;
    }

    if (ann.kind == NATIVE_KIND_THINKING_BUDGET) {
        if (ann.projection.has_value() && ann.projection->origin == "budget") {
            if (current_effort.has_value() && ann.projection->effort == *current_effort && ann.omission.has_value()) {
                losses.push_back(Loss{
                    std::string(path),
                    ann.omission->field,
                    ann.omission->reason,
                    ann.omission->detail.value_or(""),
                });
            }
            return;
        }
        if (ann.omission.has_value()) {
            losses.push_back(Loss{
                std::string(path),
                ann.omission->field,
                ann.omission->reason,
                ann.omission->detail.value_or(""),
            });
        }
        return;
    }

    if (ann.kind == NATIVE_KIND_CACHE_CONTROL) {
        if (breakpoint_host && (target == "chatcompletions" || target == "responses")) {
            losses.push_back(Loss{std::string(path), "type", std::string(LOSS_UNMAPPED_FIELD), "cache_control.type is not represented by prompt_cache_breakpoint"});
            if (auto parsed = json::parse(ann.value); parsed.ok() && parsed->is_object() && parsed->find("ttl")) {
                losses.push_back(Loss{std::string(path), "ttl", std::string(LOSS_UNMAPPED_FIELD), "cache_control.ttl has no equivalent prompt cache ttl"});
            }
            return;
        }
        std::string field = "cache_control";
        std::string reason = std::string(LOSS_UNMAPPED_FIELD);
        std::string detail = std::string(CACHE_CONTROL_LOSS_DETAIL);
        if (ann.omission.has_value()) {
            if (!ann.omission->field.empty()) field = ann.omission->field;
            if (!ann.omission->reason.empty()) reason = ann.omission->reason;
            if (ann.omission->detail.has_value() && !ann.omission->detail->empty()) {
                detail = *ann.omission->detail;
            }
        }
        losses.push_back(Loss{
            std::string(path),
            std::move(field),
            std::move(reason),
            std::move(detail),
        });
        return;
    }

    if (ann.kind == NATIVE_KIND_DEFER_LOADING) {
        if (target == "responses" || target == "anthropic") {
            return;
        }
        std::string field = "defer_loading";
        std::string reason = std::string(LOSS_DEGRADED);
        std::string detail = std::string(DEFER_LOADING_LOSS_DETAIL);
        if (ann.omission.has_value()) {
            if (!ann.omission->field.empty()) field = ann.omission->field;
            if (!ann.omission->reason.empty()) reason = ann.omission->reason;
            if (ann.omission->detail.has_value() && !ann.omission->detail->empty()) {
                detail = *ann.omission->detail;
            }
        }
        losses.push_back(Loss{
            std::string(path),
            std::move(field),
            std::move(reason),
            std::move(detail),
        });
        return;
    }

    if (ann.kind == NATIVE_KIND_EAGER_INPUT_STREAMING) {
        if (target == "anthropic") {
            return;
        }
        auto parsed = json::parse(ann.value);
        if (parsed.ok() && parsed->is_bool() && parsed->as_bool()) {
            std::string field = "eager_input_streaming";
            std::string reason = std::string(LOSS_DEGRADED);
            std::string detail = std::string(EAGER_INPUT_STREAMING_LOSS_DETAIL);
            if (ann.omission.has_value()) {
                if (!ann.omission->field.empty()) field = ann.omission->field;
                if (!ann.omission->reason.empty()) reason = ann.omission->reason;
                if (ann.omission->detail.has_value() && !ann.omission->detail->empty()) {
                    detail = *ann.omission->detail;
                }
            }
            losses.push_back(Loss{
                std::string(path),
                std::move(field),
                std::move(reason),
                std::move(detail),
            });
        }
        return;
    }

    if (ann.kind == NATIVE_KIND_TOP_K) {
        std::string field = (ann.omission.has_value() && !ann.omission->field.empty()) ? ann.omission->field : "top_k";
        std::string reason = ann.omission.has_value() ? ann.omission->reason : std::string(LOSS_UNMAPPED_FIELD);
        std::string detail = (ann.omission.has_value() && ann.omission->detail.has_value()) ? *ann.omission->detail : "";
        losses.push_back(Loss{std::string(path), std::move(field), std::move(reason), std::move(detail)});
        return;
    }

    if (ann.kind == NATIVE_KIND_DISABLE_PARALLEL_TOOL_USE) {
        std::string field = (ann.omission.has_value() && !ann.omission->field.empty()) ? ann.omission->field : "disable_parallel_tool_use";
        std::string reason = ann.omission.has_value() ? ann.omission->reason : std::string(LOSS_UNMAPPED_FIELD);
        std::string detail = (ann.omission.has_value() && ann.omission->detail.has_value()) ? *ann.omission->detail : "";
        losses.push_back(Loss{std::string(path), std::move(field), std::move(reason), std::move(detail)});
        return;
    }

    if (ann.kind == NATIVE_KIND_RESUMPTION) {
        if (target == "anthropic") {
            return;
        }
        std::string field = (ann.omission.has_value() && !ann.omission->field.empty()) ? ann.omission->field : "resumption";
        std::string reason = (ann.omission.has_value() && !ann.omission->reason.empty()) ? ann.omission->reason : std::string(LOSS_UNSUPPORTED_SEMANTIC);
        std::string detail = (ann.omission.has_value() && ann.omission->detail.has_value() && !ann.omission->detail->empty())
                                 ? *ann.omission->detail
                                 : std::string(RESUMPTION_LOSS_DETAIL);
        losses.push_back(Loss{std::string(path), std::move(field), std::move(reason), std::move(detail)});
        return;
    }

    if (ann.kind == NATIVE_KIND_THINKING_DISPLAY ||
        ann.kind == NATIVE_KIND_CONTEXT_MANAGEMENT ||
        ann.kind == NATIVE_KIND_DOCUMENT_TITLE ||
        ann.kind == NATIVE_KIND_DOCUMENT_CONTEXT ||
        ann.kind == NATIVE_KIND_DOCUMENT_CITATIONS) {
        if (ann.omission.has_value()) {
            losses.push_back(Loss{
                std::string(path),
                ann.omission->field,
                ann.omission->reason,
                ann.omission->detail.value_or(""),
            });
        }
        return;
    }

    losses.push_back(Loss{
        std::string(path),
        "kind",
        std::string(LOSS_UNSUPPORTED_SEMANTIC),
        "unsupported native option kind \"" + ann.kind + "\"",
    });
}

void collect_block_omissions(std::vector<Loss>& losses,
                             const Block& blk,
                             std::string_view path,
                             std::string_view target,
                             bool breakpoint_host);

bool equals_ascii_case_insensitive(std::string_view value, std::string_view lower) {
    if (value.size() != lower.size()) return false;
    for (std::size_t i = 0; i < value.size(); ++i) {
        char c = value[i];
        if (c >= 'A' && c <= 'Z') c = static_cast<char>(c - 'A' + 'a');
        if (c != lower[i]) return false;
    }
    return true;
}

// A dropped audio block absorbs its annotations into the block loss; a
// retained one reports them individually (spec/15 §4.1).
bool audio_retained_on_target(const AudioBlock& block, std::string_view target) {
    const auto& source = block.source;
    const bool inline_source = source.type == "inline";
    const auto provider = source.provider.value_or("");
    const auto reference_type = source.reference_type.value_or("");
    if (target == "responses") {
        return inline_source || (provider == "openai" && reference_type == "file_id");
    }
    if (target == "gemini") {
        return inline_source || (provider == "google" && reference_type == "file_uri");
    }
    if (target == "interactions") {
        return inline_source;
    }
    if (target == "chatcompletions") {
        if (!inline_source) return false;
        const auto media = source.media_type.value_or("");
        for (std::string_view candidate : {"audio/wav", "audio/x-wav", "audio/wave",
                                           "audio/vnd.wave", "audio/mpeg", "audio/mp3"}) {
            if (equals_ascii_case_insensitive(media, candidate)) return true;
        }
    }
    return false;
}

struct BlockOmissionCollector {
    std::vector<Loss>& losses;
    std::string_view path;
    std::string_view target;
    bool breakpoint_host;

    void operator()(const WebSearchCallBlock&) const {}
    void operator()(const TextBlock& b) const {
        for (std::size_t i = 0; i < b.native.size(); ++i) {
            append_omission_loss(losses, b.native[i], std::string(path) + ".native[" + std::to_string(i) + "]", false, std::nullopt, target, breakpoint_host);
        }
    }
    void operator()(const ThinkingBlock& b) const {
        for (std::size_t i = 0; i < b.native.size(); ++i) {
            append_omission_loss(losses, b.native[i], std::string(path) + ".native[" + std::to_string(i) + "]", false, std::nullopt, target);
        }
    }
    void operator()(const ImageBlock& b) const {
        for (std::size_t i = 0; i < b.native.size(); ++i) {
            append_omission_loss(losses, b.native[i], std::string(path) + ".native[" + std::to_string(i) + "]", false, std::nullopt, target, breakpoint_host);
        }
    }
    void operator()(const DocumentBlock& b) const {
        const bool alt = (b.text.has_value() && !b.text->empty()) || (b.content_text.has_value() && !b.content_text->empty()) || !b.content.empty();
        if ((target == "chatcompletions" && (alt || (b.url.has_value() && !b.url->empty()) || (b.media_type.has_value() && *b.media_type != "application/pdf"))) || (target == "responses" && alt)) {
            return;
        }
        for (std::size_t i = 0; i < b.native.size(); ++i) {
            append_omission_loss(losses, b.native[i], std::string(path) + ".native[" + std::to_string(i) + "]", false, std::nullopt, target, breakpoint_host);
        }
    }
    void operator()(const AudioBlock& b) const {
        if (!audio_retained_on_target(b, target)) return;
        for (std::size_t i = 0; i < b.native.size(); ++i) {
            append_omission_loss(losses, b.native[i],
                                 std::string(path) + ".native[" + std::to_string(i) + "]",
                                 false, std::nullopt, target, false);
        }
    }
    void operator()(const RedactedThinkingBlock& /*b*/) const {
        // Whole-block drop; annotations are part of it and are not reported
        // a second time.
    }
    void operator()(const EncryptedContentBlock& /*b*/) const {
        // Whole-block drop; annotations are part of it and are not reported
        // a second time.
    }
    void operator()(const ToolReferenceBlock& b) const {
        if (target != "anthropic") {
            return;
        }
        for (std::size_t i = 0; i < b.native.size(); ++i) {
            append_omission_loss(losses, b.native[i], std::string(path) + ".native[" + std::to_string(i) + "]", false, std::nullopt, target);
        }
    }
    void operator()(const ToolUseBlock& b) const {
        for (std::size_t i = 0; i < b.native.size(); ++i) {
            append_omission_loss(losses, b.native[i], std::string(path) + ".native[" + std::to_string(i) + "]", false, std::nullopt, target);
        }
    }
    void operator()(const CustomToolUseBlock& b) const {
        for (std::size_t i = 0; i < b.native.size(); ++i) {
            append_omission_loss(losses, b.native[i], std::string(path) + ".native[" + std::to_string(i) + "]", false, std::nullopt, target);
        }
    }
    void operator()(const ApplyPatchToolUseBlock& b) const {
        for (std::size_t i = 0; i < b.native.size(); ++i) {
            append_omission_loss(losses, b.native[i], std::string(path) + ".native[" + std::to_string(i) + "]", false, std::nullopt, target);
        }
    }
    void operator()(const ApplyPatchToolResultBlock& b) const {
        for (std::size_t i = 0; i < b.native.size(); ++i) {
            append_omission_loss(losses, b.native[i], std::string(path) + ".native[" + std::to_string(i) + "]", false, std::nullopt, target);
        }
    }
    void operator()(const CompactionBlock& b) const {
        for (std::size_t i = 0; i < b.native.size(); ++i) {
            append_omission_loss(losses, b.native[i], std::string(path) + ".native[" + std::to_string(i) + "]", false, std::nullopt, target);
        }
    }
    void operator()(const RefusalBlock& b) const {
        for (std::size_t i = 0; i < b.native.size(); ++i) {
            append_omission_loss(losses, b.native[i], std::string(path) + ".native[" + std::to_string(i) + "]", false, std::nullopt, target);
        }
    }
    void operator()(const CompactionItemBlock&) const {
        // Whole-block drop on non-Responses faces; annotations are absent and
        // the cross-face loss is reported by the encoder.
    }
    void operator()(const ServerToolUseBlock& b) const {
        for (std::size_t i = 0; i < b.native.size(); ++i) {
            append_omission_loss(losses, b.native[i], std::string(path) + ".native[" + std::to_string(i) + "]", false, std::nullopt, target);
        }
    }
    void operator()(const WebSearchToolResultBlock& b) const {
        for (std::size_t i = 0; i < b.native.size(); ++i) {
            append_omission_loss(losses, b.native[i], std::string(path) + ".native[" + std::to_string(i) + "]", false, std::nullopt, target);
        }
    }
    void operator()(const ToolResultBlock& b) const {
        for (std::size_t i = 0; i < b.native.size(); ++i) {
            append_omission_loss(losses, b.native[i], std::string(path) + ".native[" + std::to_string(i) + "]", false, std::nullopt, target);
        }
        for (std::size_t k = 0; k < b.content.size(); ++k) {
            if (std::holds_alternative<DocumentBlock>(b.content[k].block) ||
                ((target == "chatcompletions" || target == "interactions") &&
                 std::holds_alternative<AudioBlock>(b.content[k].block))) {
                continue;
            }
            collect_block_omissions(losses, b.content[k].block, std::string(path) + ".content[" + std::to_string(k) + "]", target, false);
        }
    }
    void operator()(const CustomToolResultBlock& b) const {
        for (std::size_t i = 0; i < b.native.size(); ++i) {
            append_omission_loss(losses, b.native[i], std::string(path) + ".native[" + std::to_string(i) + "]", false, std::nullopt, target);
        }
        if (const auto* vec = std::get_if<std::vector<BlockHolder>>(&b.output)) {
            for (std::size_t k = 0; k < vec->size(); ++k) {
                if (std::holds_alternative<DocumentBlock>((*vec)[k].block) ||
                    ((target == "chatcompletions" || target == "interactions") &&
                     std::holds_alternative<AudioBlock>((*vec)[k].block))) {
                    continue;
                }
                collect_block_omissions(losses, (*vec)[k].block, std::string(path) + ".output[" + std::to_string(k) + "]", target, false);
            }
        }
    }
};

void collect_block_omissions(std::vector<Loss>& losses,
                             const Block& blk,
                             std::string_view path,
                             std::string_view target,
                             bool breakpoint_host) {
    std::visit(BlockOmissionCollector{losses, path, target, breakpoint_host}, blk);
}

void collect_audio_omissions(std::vector<Loss>& losses,
                             const AudioBlock& block,
                             std::string_view path,
                             std::string_view target) {
    BlockOmissionCollector collector{losses, path, target, false};
    collector(block);
}

}  // namespace

Status validate_audio_native(const AudioBlock& block, std::string_view path) {
    auto st = validate_annotations(block.native, HostType::Content, path);
    if (!st.ok()) return st;
    return check_no_prompt_cache_breakpoint(block.native, path);
}

std::vector<Loss> audio_native_omission_losses(const AudioBlock& block, std::string_view path, std::string_view target) {
    std::vector<Loss> losses;
    collect_audio_omissions(losses, block, path, target);
    return losses;
}

void append_google_native_loss(std::vector<Loss>& losses, const NativeAnnotation& ann,
                               const std::string& path, std::string_view target) {
    if (ann.kind == "function_response" || ann.kind == "function_parameters" ||
        ann.kind == "response_schema" || ann.kind == "response_json_schema" ||
        ann.kind == "response_mime_type" || ann.kind == "text_enum_mime" ||
        ann.kind == "thinking_level") {
        return;
    }
    if (ann.kind == "top_k") {
        if (target != "anthropic") {
            losses.push_back(Loss{path, "top_k",
                                  std::string(LOSS_UNMAPPED_FIELD),
                                  "Gemini topK has no target equivalent"});
        }
        return;
    }
    if (ann.kind == "safety_settings") {
        losses.push_back(Loss{path, "safety_settings",
                              std::string(LOSS_UNSUPPORTED_SEMANTIC),
                              "Gemini safety settings have no target equivalent"});
    } else if (ann.kind == "thinking_include_thoughts") {
        losses.push_back(Loss{path, "thinking_include_thoughts",
                              std::string(LOSS_UNMAPPED_FIELD),
                              "Gemini thinking includeThoughts has no target equivalent"});
    } else if (ann.kind == "thinking_budget") {
        const bool projected = ann.projection.has_value() && ann.projection->origin == "budget";
        losses.push_back(Loss{
            path, "thinking_budget",
            std::string(projected ? LOSS_DEGRADED : LOSS_UNMAPPED_FIELD),
            projected ? "thinking budget was projected to a reasoning effort"
                      : "thinking budget has no field when a thinking level is set"});
    }
}

json::Value dump_native_annotation(const NativeAnnotation& ann) {
    auto obj = json::Value::object();
    obj.set("source", json::Value::string(ann.source));
    obj.set("kind", json::Value::string(ann.kind));
    obj.set("value", json::Value::string(ann.value));
    if (ann.omission.has_value()) {
        auto om = json::Value::object();
        om.set("field", json::Value::string(ann.omission->field));
        om.set("reason", json::Value::string(ann.omission->reason));
        if (ann.omission->detail.has_value()) {
            om.set("detail", json::Value::string(*ann.omission->detail));
        }
        obj.set("omission", std::move(om));
    }
    if (ann.projection.has_value()) {
        auto proj = json::Value::object();
        proj.set("origin", json::Value::string(ann.projection->origin));
        proj.set("effort", json::Value::string(ann.projection->effort));
        obj.set("projection", std::move(proj));
    }
    return obj;
}

StatusOr<NativeAnnotation> load_native_annotation(const json::Value& v) {
    if (!v.is_object()) {
        return invalid_argument("native annotation must be an object");
    }
    const auto* source = v.find("source");
    const auto* kind = v.find("kind");
    const auto* value = v.find("value");
    if (!source || !source->is_string() || !kind || !kind->is_string() || !value || !value->is_string()) {
        return invalid_argument("native annotation requires string source, kind, and value");
    }

    NativeAnnotation ann;
    ann.source = source->as_string();
    ann.kind = kind->as_string();
    ann.value = value->as_string();

    if (const auto* om = v.find("omission")) {
        if (!om->is_object()) {
            return invalid_argument("native omission must be an object");
        }
        const auto* field = om->find("field");
        const auto* reason = om->find("reason");
        if (!field || !field->is_string() || !reason || !reason->is_string()) {
            return invalid_argument("native omission requires string field and reason");
        }
        NativeOmission nom;
        nom.field = field->as_string();
        nom.reason = reason->as_string();
        if (const auto* detail = om->find("detail")) {
            if (!detail->is_string()) {
                return invalid_argument("native omission detail must be a string");
            }
            nom.detail = detail->as_string();
        }
        ann.omission = nom;
    }

    if (const auto* proj = v.find("projection")) {
        if (!proj->is_object()) {
            return invalid_argument("native projection must be an object");
        }
        const auto* origin = proj->find("origin");
        const auto* effort = proj->find("effort");
        if (!origin || !origin->is_string() || !effort || !effort->is_string()) {
            return invalid_argument("native projection requires string origin and effort");
        }
        if (origin->as_string() != "budget" && origin->as_string() != "explicit") {
            return invalid_argument("native projection origin must be 'budget' or 'explicit'");
        }
        std::string eff = effort->as_string();
        if (eff != REASONING_EFFORT_MINIMAL && eff != REASONING_EFFORT_LOW &&
            eff != REASONING_EFFORT_MEDIUM && eff != REASONING_EFFORT_HIGH &&
            eff != REASONING_EFFORT_XHIGH && eff != REASONING_EFFORT_MAX) {
            return invalid_argument("native projection effort is invalid");
        }
        ann.projection = NativeProjection{origin->as_string(), eff};
    }

    return ann;
}

Status validate_native_request(const Request& req) {
    auto st = validate_annotations(req.native, HostType::Request, "request");
    if (!st.ok()) return st;

    int budget_proj = 0;
    int explicit_proj = 0;
    for (const auto& n : req.native) {
        if (n.projection.has_value()) {
            if (n.projection->origin != "budget" && n.projection->origin != "explicit") {
                return invalid_argument("ir: native projection origin \"" + n.projection->origin + "\" invalid");
            }
            if (n.projection->origin == "budget") {
                if (n.kind != NATIVE_KIND_THINKING_BUDGET) {
                    return invalid_argument("ir: budget projection is only allowed on thinking_budget");
                }
                budget_proj++;
                if (budget_proj > 1) {
                    return invalid_argument("ir: duplicate budget projection on request");
                }
            } else if (n.projection->origin == "explicit") {
                if (n.kind != NATIVE_KIND_OUTPUT_EFFORT) {
                    return invalid_argument("ir: explicit projection is only allowed on output_effort");
                }
                explicit_proj++;
                if (explicit_proj > 1) {
                    return invalid_argument("ir: duplicate explicit projection on request");
                }
            }
        }
    }

    if (budget_proj > 0 && explicit_proj > 0) {
        return invalid_argument("ir: conflicting effort projections on request");
    }

    bool has_between_tools = false;
    bool has_budget_or_display = false;
    bool has_disable_parallel = false;
    for (const auto& n : req.native) {
        if (n.source == NATIVE_SOURCE_ANTHROPIC) {
            if (n.kind == NATIVE_KIND_THINKING_MODE && n.value == "\"between_tools\"") {
                has_between_tools = true;
            } else if (n.kind == NATIVE_KIND_THINKING_BUDGET || n.kind == NATIVE_KIND_THINKING_DISPLAY) {
                has_budget_or_display = true;
            } else if (n.kind == NATIVE_KIND_DISABLE_PARALLEL_TOOL_USE) {
                has_disable_parallel = true;
            }
        }
    }
    if (has_between_tools && has_budget_or_display) {
        return invalid_argument("anthropic: cannot specify budget_tokens or display with thinking.type between_tools");
    }
    if (has_disable_parallel) {
        if (!req.tool_choice.has_value() || req.tool_choice->mode == TOOL_CHOICE_NONE) {
            return invalid_argument("anthropic: cannot specify disable_parallel_tool_use when tool_choice is none or not specified");
        }
    }

    for (std::size_t i = 0; i < req.system.size(); ++i) {
        auto sys_st = validate_annotations(req.system[i].native, HostType::System, "system[" + std::to_string(i) + "]");
        if (!sys_st.ok()) return sys_st;
    }

    for (std::size_t m_idx = 0; m_idx < req.messages.size(); ++m_idx) {
        const auto& msg = req.messages[m_idx];
        for (std::size_t c_idx = 0; c_idx < msg.content.size(); ++c_idx) {
            std::string content_path = "messages[" + std::to_string(m_idx) + "].content[" + std::to_string(c_idx) + "]";
            auto blk_st = validate_block_native(msg.content[c_idx], HostType::Content, content_path);
            if (!blk_st.ok()) return blk_st;
        }
    }

    const auto validate_at_path = [](const std::vector<NativeAnnotation>& native, HostType host, const std::string& path) -> Status {
        if (validate_annotations(native, host, path).ok()) return ok_status();
        for (std::size_t i = 0; i < native.size(); ++i) {
            const std::vector<NativeAnnotation> prefix(native.begin(), native.begin() + i + 1);
            if (!validate_annotations(prefix, host, path).ok()) {
                return invalid_argument("ir: " + path + ".native[" + std::to_string(i) + "]: invalid native annotation");
            }
        }
        return invalid_argument("ir: " + path + ".native: invalid native annotation");
    };
    const auto validate_tool_annotations = [&](const std::vector<NativeAnnotation>& native, const std::string& path) -> Status {
        auto tool_st = validate_at_path(native, HostType::Tool, path);
        if (!tool_st.ok()) return tool_st;
        bool has_cache_control = false;
        bool has_defer_loading = false;
        for (const auto& n : native) {
            if (n.source == NATIVE_SOURCE_ANTHROPIC) {
                if (n.kind == NATIVE_KIND_CACHE_CONTROL) has_cache_control = true;
                if (n.kind == NATIVE_KIND_DEFER_LOADING) has_defer_loading = true;
            }
        }
        if (has_cache_control && has_defer_loading) {
            return invalid_argument("ir: " + path + ": cannot specify both defer_loading and cache_control");
        }
        return ok_status();
    };
    const auto validate_tool = [&](const Tool& tool, const std::string& path) -> Status {
        return validate_tool_annotations(tool.native, path);
    };
    const auto validate_change = [&](const ToolChange& change, const std::string& path) -> Status {
        auto change_st = validate_tool_annotations(change.native, path);
        if (!change_st.ok()) return change_st;
        return change.tool ? validate_tool(*change.tool, path + ".tool") : ok_status();
    };
    if (req.tools.has_value()) {
        for (std::size_t i = 0; i < req.tools->size(); ++i) {
            auto tool_st = validate_tool((*req.tools)[i], "tools[" + std::to_string(i) + "]");
            if (!tool_st.ok()) return tool_st;
        }
    }
    for (std::size_t i = 0; i < req.tool_change_groups.size(); ++i) {
        const auto& group = req.tool_change_groups[i];
        for (std::size_t j = 0; j < group.parts.size(); ++j) {
            const auto& part = group.parts[j];
            const auto path = "tool_change_groups[" + std::to_string(i) + "].parts[" + std::to_string(j) + "]";
            if (part.type == "text") {
                auto part_st = validate_at_path(part.native, HostType::Content, path);
                if (!part_st.ok()) return part_st;
            }
            if (part.change) {
                auto change_st = validate_change(*part.change, path + ".change");
                if (!change_st.ok()) return change_st;
            }
        }
    }
    for (std::size_t i = 0; i < req.messages.size(); ++i) {
        for (std::size_t j = 0; j < req.messages[i].content.size(); ++j) {
            const auto* block = std::get_if<CompactionBlock>(&req.messages[i].content[j]);
            if (!block || !block->tool_changes) continue;
            for (std::size_t k = 0; k < block->tool_changes->size(); ++k) {
                const auto path = "messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "].tool_changes[" + std::to_string(k) + "]";
                auto change_st = validate_change((*block->tool_changes)[k], path);
                if (!change_st.ok()) return change_st;
            }
        }
    }
    return ok_status();
}

StatusOr<std::vector<Loss>> omitted_native_request_losses(const Request& req, std::string_view target) {
    auto st = validate_native_request(req);
    if (!st.ok()) return st;

    std::vector<Loss> losses;
    std::optional<std::string> current_effort = req.params.has_value() ? req.params->reasoning_effort : std::nullopt;

    bool has_active_budget_proj = false;
    for (const auto& n : req.native) {
        if (n.source == NATIVE_SOURCE_ANTHROPIC && n.kind == NATIVE_KIND_THINKING_BUDGET &&
            n.projection.has_value() && n.projection->origin == "budget" &&
            current_effort.has_value() && n.projection->effort == *current_effort) {
            has_active_budget_proj = true;
            break;
        }
    }

    for (std::size_t i = 0; i < req.native.size(); ++i) {
        append_omission_loss(losses, req.native[i], "native[" + std::to_string(i) + "]", has_active_budget_proj, current_effort, target);
    }

    for (std::size_t s_idx = 0; s_idx < req.system.size(); ++s_idx) {
        for (std::size_t i = 0; i < req.system[s_idx].native.size(); ++i) {
            append_omission_loss(losses, req.system[s_idx].native[i], "system[" + std::to_string(s_idx) + "].native[" + std::to_string(i) + "]", false, std::nullopt, target, true);
        }
    }

    for (std::size_t m_idx = 0; m_idx < req.messages.size(); ++m_idx) {
        const auto& msg = req.messages[m_idx];
        for (std::size_t c_idx = 0; c_idx < msg.content.size(); ++c_idx) {
            if (std::holds_alternative<DocumentBlock>(msg.content[c_idx]) && msg.role != ir::ROLE_USER) {
                continue;
            }
            std::string content_path = "messages[" + std::to_string(m_idx) + "].content[" + std::to_string(c_idx) + "]";
            collect_block_omissions(losses, msg.content[c_idx], content_path, target, msg.role == ir::ROLE_USER);
        }
    }

    if (req.tools.has_value()) {
        for (std::size_t t_idx = 0; t_idx < req.tools->size(); ++t_idx) {
            for (std::size_t i = 0; i < (*req.tools)[t_idx].native.size(); ++i) {
                append_omission_loss(losses, (*req.tools)[t_idx].native[i], "tools[" + std::to_string(t_idx) + "].native[" + std::to_string(i) + "]", false, std::nullopt, target);
            }
        }
    }

    return losses;
}

std::optional<json::Value> openai_breakpoint_wire(const std::vector<NativeAnnotation>& native) {
    for (const auto& ann : native) {
        if (ann.source == NATIVE_SOURCE_OPENAI && ann.kind == NATIVE_KIND_PROMPT_CACHE_BREAKPOINT) {
            auto parsed = json::parse(ann.value);
            if (parsed.ok()) return std::move(*parsed);
        }
    }
    for (const auto& ann : native) {
        if (ann.source == NATIVE_SOURCE_ANTHROPIC && ann.kind == NATIVE_KIND_CACHE_CONTROL) {
            json::Value obj = json::Value::object();
            obj.set("mode", json::Value::string("explicit"));
            return obj;
        }
    }
    return std::nullopt;
}

}  // namespace oxa::ir
