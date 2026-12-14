// Interactions explicit decode terminal companion tests (spec/22 N-IX-13
// Extended terminal entries).

#include "oxa/google/interactions.hpp"
#include "test_util.hpp"

#include <cstdio>
#include <optional>
#include <string>
#include <string_view>

using oxa::google::interactions::decode_response;
using oxa::google::interactions::decode_response_with_terminal;

namespace {

oxa::StatusOr<oxa::ir::TerminalConversion<oxa::ir::Response>> decode_text(
    std::string_view wire) {
    auto parsed = oxa::json::parse(wire);
    CHECK(parsed.ok());
    return decode_response_with_terminal(*parsed);
}

void expect_terminal(std::string_view wire, const char* category,
                     const char* native, std::size_t losses) {
    auto result = decode_text(wire);
    CHECK_MSG(result.ok(), std::string(result.status().message()));
    CHECK(result->terminal.has_value());
    if (!result->terminal.has_value()) return;
    CHECK(result->terminal->category == category);
    CHECK(result->terminal->native.value_or("") == native);
    CHECK(result->losses.size() == losses);
}

void terminal_table_tests() {
    expect_terminal(
        R"({"id":"r","model":"m","status":"completed","steps":[]})",
        "completed", "completed", 0);
    expect_terminal(
        R"({"id":"r","model":"m","status":"requires_action","steps":[{"type":"function_call","id":"c1","name":"weather","arguments":{}}]})",
        "requires_action", "requires_action", 0);
    expect_terminal(R"({"id":"r","model":"m","status":"failed"})",
                    "failed", "failed", 1);
    expect_terminal(R"({"id":"r","model":"m","status":"cancelled"})",
                    "cancelled", "cancelled", 1);
    expect_terminal(R"({"id":"r","model":"m","status":"budget_exceeded"})",
                    "budget_exceeded", "budget_exceeded", 1);
    expect_terminal(R"({"id":"r","model":"m","status":"incomplete"})",
                    "incomplete", "incomplete", 1);
}

void native_status_fixtures() {
    for (const char* status : {"failed", "cancelled", "budget_exceeded", "incomplete"}) {
        const std::string wire =
            std::string(R"({"id":"r","model":"m","status":")") + status + R"("})";
        auto result = decode_text(wire);
        CHECK(result.ok());
        CHECK(result->value.stop_reason == "other");
        CHECK(result->losses.size() == 1);
        if (result->losses.size() == 1) {
            CHECK(result->losses[0].path == "status");
            CHECK(result->losses[0].reason == oxa::ir::LOSS_UNMAPPED_VALUE);
        }
    }
}

void unknown_status_tests() {
    auto result = decode_text(R"({"id":"r","model":"m","status":"future"})");
    CHECK(result.ok());
    CHECK(!result->terminal.has_value());
    CHECK(result->value.stop_reason == "other");
    CHECK(result->losses.size() == 1);
    if (result->losses.size() == 1) {
        CHECK(result->losses[0].path == "status");
        CHECK(result->losses[0].reason == oxa::ir::LOSS_UNMAPPED_VALUE);
    }
    CHECK(!decode_text(R"({"id":"r","model":"m","status":"in_progress"})").ok());
    CHECK(!decode_text(R"({"id":"r","model":"m","status":"queued"})").ok());
}

void usage_validation_tests() {
    auto result = decode_text(
        R"({"id":"r","model":"m","status":"completed","usage":{"total_input_tokens":-1,"total_output_tokens":0}})");
    CHECK(!result.ok());
    CHECK(result.status().message().find("total_input_tokens") != std::string_view::npos ||
          result.status().message().find("usage.input_tokens") != std::string_view::npos);
}

void default_entry_tests() {
    auto parsed = oxa::json::parse(R"({"id":"r","model":"m","status":"failed"})");
    CHECK(parsed.ok());
    auto legacy = decode_response(*parsed);
    CHECK(legacy.ok());
    CHECK(legacy->value.stop_reason == "other");
    CHECK(legacy->losses.size() == 1);
}

void case_variant_tests() {
    auto failed = decode_text(R"({"id":"r","model":"m","status":"failed","STATUS":"cancelled"})");
    CHECK(failed.ok());
    CHECK(failed->terminal.has_value());
    if (failed->terminal.has_value()) {
        CHECK(failed->terminal->category == "failed");
    }
    bool has_status_loss = false;
    for (const auto& loss : failed->losses) {
        if (loss.path == "status" && loss.reason == oxa::ir::LOSS_UNMAPPED_VALUE) {
            has_status_loss = true;
        }
    }
    CHECK(has_status_loss);

    auto future = decode_text(R"({"id":"r","model":"m","status":"future","Status":"failed"})");
    CHECK(future.ok());
    CHECK(!future->terminal.has_value());
    CHECK(future->value.stop_reason == "other");

    auto completed = decode_text(R"({"id":"r","model":"m","status":"completed","Status":{}})");
    CHECK(completed.ok());
    CHECK(completed->value.stop_reason == "end_turn");
    CHECK(completed->terminal.has_value());
    if (completed->terminal.has_value()) {
        CHECK(completed->terminal->category == "completed");
    }
}

}  // namespace

int main() {
    terminal_table_tests();
    native_status_fixtures();
    unknown_status_tests();
    usage_validation_tests();
    default_entry_tests();
    case_variant_tests();
    std::printf("test_terminal_interactions: all checks passed\n");
    return 0;
}
