// Terminal companion helpers and IR usage validation (spec/01 §4.1–4.2,
// spec/02 §4.2, spec/20 §2.2).

#include "oxa/ir.hpp"

#include <limits>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

namespace oxa::ir {
namespace {

Status check_usage_count(std::int64_t value, std::string_view path) {
    if (value < 0) {
        return invalid_argument(std::string(path) + " must be a non-negative integer");
    }
    return ok_status();
}

}  // namespace

ToolCallPresence classify_tool_calls(const std::vector<Block>& blocks) {
    ToolCallPresence presence;
    for (const auto& block : blocks) {
        if (std::holds_alternative<ToolUseBlock>(block)) {
            presence.any = true;
            presence.function_like = true;
            presence.function = true;
        } else if (std::holds_alternative<CustomToolUseBlock>(block)) {
            presence.any = true;
            presence.function_like = true;
        } else if (std::holds_alternative<ApplyPatchToolUseBlock>(block)) {
            presence.any = true;
        }
    }
    return presence;
}

Loss terminal_not_encodable_loss(const Terminal& terminal) {
    return make_loss("response.status", "status", LOSS_UNSUPPORTED_SEMANTIC,
                     "terminal state \"" + terminal.category +
                         "\" has no equivalent on the target face");
}

Status validate_terminal(const Terminal& terminal, std::string_view stop_reason) {
    bool ok = false;
    if (terminal.category == TERMINAL_COMPLETED) {
        ok = stop_reason == STOP_END_TURN;
    } else if (terminal.category == TERMINAL_REQUIRES_ACTION) {
        ok = stop_reason == STOP_TOOL_USE;
    } else if (terminal.category == TERMINAL_REFUSAL) {
        ok = stop_reason == STOP_REFUSAL;
    } else if (terminal.category == TERMINAL_INCOMPLETE) {
        if (terminal.native == "max_output_tokens") {
            ok = stop_reason == STOP_MAX_TOKENS;
        } else if (terminal.native == "content_filter") {
            ok = stop_reason == STOP_OTHER;
        } else {
            ok = stop_reason == STOP_MAX_TOKENS || stop_reason == STOP_OTHER;
        }
    } else if (terminal.category == TERMINAL_FAILED ||
               terminal.category == TERMINAL_CANCELLED ||
               terminal.category == TERMINAL_BUDGET_EXCEEDED) {
        ok = stop_reason == STOP_OTHER;
    }
    if (!ok) {
        return invalid_argument("ir: terminal category \"" + terminal.category +
                                "\" does not match stop reason \"" +
                                std::string(stop_reason) + "\"");
    }
    return ok_status();
}

Status validate_usage(const Usage& usage) {
    OXA_RETURN_IF_ERROR(check_usage_count(usage.input_tokens, "usage.input_tokens"));
    OXA_RETURN_IF_ERROR(check_usage_count(usage.output_tokens, "usage.output_tokens"));
    if (usage.cache_read_input_tokens.has_value()) {
        OXA_RETURN_IF_ERROR(
            check_usage_count(*usage.cache_read_input_tokens, "usage.cache_read_input_tokens"));
    }
    if (usage.cache_creation_input_tokens.has_value()) {
        OXA_RETURN_IF_ERROR(check_usage_count(*usage.cache_creation_input_tokens,
                                              "usage.cache_creation_input_tokens"));
    }
    if (usage.input_tokens_details.has_value()) {
        OXA_RETURN_IF_ERROR(check_usage_count(usage.input_tokens_details->cached_tokens,
                                              "usage.input_tokens_details.cached_tokens"));
    }
    if (usage.output_tokens_details.has_value()) {
        OXA_RETURN_IF_ERROR(check_usage_count(usage.output_tokens_details->reasoning_tokens,
                                              "usage.output_tokens_details.reasoning_tokens"));
    }
    return ok_status();
}

StatusOr<std::int64_t> derived_usage_total(std::int64_t input_tokens,
                                           std::int64_t output_tokens) {
    if (input_tokens < 0 || output_tokens < 0) {
        return invalid_argument("usage tokens must be non-negative");
    }
    if (input_tokens > std::numeric_limits<std::int64_t>::max() - output_tokens) {
        return invalid_argument("derived total_tokens exceeds int64");
    }
    return input_tokens + output_tokens;
}

}  // namespace oxa::ir
