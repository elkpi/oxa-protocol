// IR terminal companion and usage-validation tests (spec/01 §4.1–4.2,
// spec/02 §4.2, spec/20 §2.2).

#include "oxa/ir.hpp"
#include "test_util.hpp"

#include <cstdio>
#include <limits>
#include <optional>
#include <string>
#include <string_view>
#include <vector>

using namespace oxa::ir;
using oxa::json::Value;

namespace {

void classify_tests() {
    {
        std::vector<Block> blocks{TextBlock{"hi"}};
        const auto presence = classify_tool_calls(blocks);
        CHECK(!presence.any);
        CHECK(!presence.function_like);
        CHECK(!presence.function);
    }
    {
        std::vector<Block> blocks{ToolUseBlock{"id", "name", "{}"}};
        const auto presence = classify_tool_calls(blocks);
        CHECK(presence.any);
        CHECK(presence.function_like);
        CHECK(presence.function);
    }
    {
        std::vector<Block> blocks{CustomToolUseBlock{"id", "name", "input"}};
        const auto presence = classify_tool_calls(blocks);
        CHECK(presence.any);
        CHECK(presence.function_like);
        CHECK(!presence.function);
    }
    {
        std::vector<Block> blocks{
            ApplyPatchToolUseBlock{"id", "completed", DeleteFileOperation{"a"}}};
        const auto presence = classify_tool_calls(blocks);
        CHECK(presence.any);
        CHECK(!presence.function_like);
        CHECK(!presence.function);
    }
    {
        ServerToolUseBlock server;
        server.id = "id";
        server.name = "web_search";
        server.input = "{}";
        std::vector<Block> blocks{server};
        const auto presence = classify_tool_calls(blocks);
        CHECK(!presence.any);
    }
    {
        std::vector<Block> blocks{
            TextBlock{"t"},
            ToolUseBlock{"1", "f", "{}"},
            CustomToolUseBlock{"2", "c", "input"},
            ApplyPatchToolUseBlock{"3", "completed", DeleteFileOperation{"a"}},
        };
        const auto presence = classify_tool_calls(blocks);
        CHECK(presence.any);
        CHECK(presence.function_like);
        CHECK(presence.function);
    }
}

void loss_tests() {
    const auto loss =
        terminal_not_encodable_loss(Terminal{"budget_exceeded", "budget_exceeded"});
    CHECK(loss.path == "response.status");
    CHECK(loss.field == "status");
    CHECK(loss.reason == oxa::ir::LOSS_UNSUPPORTED_SEMANTIC);
    CHECK(loss.detail ==
          "terminal state \"budget_exceeded\" has no equivalent on the target face");
}

void validate_terminal_tests() {
    const auto ok = [](const Terminal& terminal, std::string_view stop) {
        return validate_terminal(terminal, stop).ok();
    };
    CHECK(ok(Terminal{"completed", "completed"}, STOP_END_TURN));
    CHECK(!ok(Terminal{"completed", "completed"}, STOP_STOP_SEQUENCE));
    CHECK(ok(Terminal{"requires_action", "completed"}, STOP_TOOL_USE));
    CHECK(ok(Terminal{"refusal", "refusal"}, STOP_REFUSAL));
    CHECK(ok(Terminal{"incomplete", "max_output_tokens"}, STOP_MAX_TOKENS));
    CHECK(!ok(Terminal{"incomplete", "max_output_tokens"}, STOP_OTHER));
    CHECK(ok(Terminal{"incomplete", "content_filter"}, STOP_OTHER));
    CHECK(!ok(Terminal{"incomplete", "content_filter"}, STOP_MAX_TOKENS));
    CHECK(ok(Terminal{"incomplete", std::nullopt}, STOP_MAX_TOKENS));
    CHECK(ok(Terminal{"incomplete", std::nullopt}, STOP_OTHER));
    CHECK(ok(Terminal{"failed", "failed"}, STOP_OTHER));
    CHECK(ok(Terminal{"cancelled", "cancelled"}, STOP_OTHER));
    CHECK(ok(Terminal{"budget_exceeded", "budget_exceeded"}, STOP_OTHER));
    CHECK(!ok(Terminal{"failed", "failed"}, STOP_END_TURN));
    CHECK(!ok(Terminal{"refusal", "refusal"}, STOP_OTHER));
    CHECK(!ok(Terminal{"future", "future"}, STOP_OTHER));

    const auto mismatch =
        validate_terminal(Terminal{"completed", "completed"}, STOP_TOOL_USE);
    CHECK(!mismatch.ok());
    CHECK(mismatch.message().find(
              "ir: terminal category \"completed\" does not match stop reason \"tool_use\"") !=
          std::string_view::npos);
}

void usage_tests() {
    CHECK(validate_usage(Usage{0, 0}).ok());
    const auto expect_bad = [](const Usage& usage, const char* path) {
        const auto status = validate_usage(usage);
        CHECK(!status.ok());
        CHECK(status.message().find(path) != std::string_view::npos);
    };
    expect_bad(Usage{-1, 0}, "usage.input_tokens");
    expect_bad(Usage{0, -1}, "usage.output_tokens");
    {
        Usage usage{1, 1};
        usage.cache_read_input_tokens = -1;
        expect_bad(usage, "usage.cache_read_input_tokens");
    }
    {
        Usage usage{1, 1};
        usage.cache_creation_input_tokens = -1;
        expect_bad(usage, "usage.cache_creation_input_tokens");
    }
    {
        Usage usage{1, 1};
        usage.input_tokens_details = InputTokensDetails{-1};
        expect_bad(usage, "usage.input_tokens_details.cached_tokens");
    }
    {
        Usage usage{1, 1};
        usage.output_tokens_details = OutputTokensDetails{-1};
        expect_bad(usage, "usage.output_tokens_details.reasoning_tokens");
    }

    const auto total = derived_usage_total(1, 2);
    CHECK(total.ok());
    CHECK(total.value() == 3);
    CHECK(!derived_usage_total(-1, 0).ok());
    CHECK(!derived_usage_total(std::numeric_limits<std::int64_t>::max(), 1).ok());
}

void message_delta_json_tests() {
    const MessageDelta with_terminal{"end_turn", std::nullopt, Usage{},
                                     Terminal{"completed", "completed"}};
    const Value encoded = dump_event(Event{with_terminal});
    CHECK(encoded.find("terminal") == nullptr);
    CHECK(encoded.find("stop_reason") != nullptr);
    CHECK(encoded.find("stop_reason")->as_string() == "end_turn");

    auto decoded = load_event(encoded);
    CHECK(decoded.ok());
    const auto* delta = std::get_if<MessageDelta>(&*decoded);
    CHECK(delta != nullptr);
    CHECK(!delta->terminal.has_value());

    const MessageDelta legacy{"end_turn", std::nullopt, Usage{}};
    CHECK(!legacy.terminal.has_value());
}

}  // namespace

int main() {
    classify_tests();
    loss_tests();
    validate_terminal_tests();
    usage_tests();
    message_delta_json_tests();
    std::printf("test_terminal_ir: all checks passed\n");
    return 0;
}
