// Responses explicit decode terminal companion tests (spec/11 Extended
// terminal entries, spec/20 §2.2).

#include "oxa/openai/responses.hpp"
#include "test_util.hpp"

#include <cstdio>
#include <optional>
#include <string>
#include <string_view>

using oxa::openai::responses::decode_response;
using oxa::openai::responses::decode_response_with_terminal;

namespace {

void expect_terminal(std::string_view wire, const char* category,
                     std::optional<std::string_view> native, std::size_t losses) {
    auto result = decode_response_with_terminal(wire);
    CHECK_MSG(result.ok(), std::string(result.status().message()));
    CHECK(result->terminal.has_value());
    if (!result->terminal.has_value()) return;
    CHECK(result->terminal->category == category);
    if (native.has_value()) {
        CHECK(result->terminal->native.has_value());
        CHECK(result->terminal->native.value_or("") == *native);
    } else {
        CHECK(!result->terminal->native.has_value());
    }
    CHECK(result->losses.size() == losses);
}

void terminal_table_tests() {
    expect_terminal(
        R"({"id":"r","object":"response","status":"completed","model":"m","output":[]})",
        "completed", "completed", 0);
    expect_terminal(
        R"({"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"function_call","call_id":"c","name":"f","arguments":"{}"}]})",
        "requires_action", "completed", 0);
    expect_terminal(
        R"({"id":"r","object":"response","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"model":"m","output":[]})",
        "incomplete", "max_output_tokens", 0);
    expect_terminal(
        R"({"id":"r","object":"response","status":"incomplete","incomplete_details":{"reason":"content_filter"},"model":"m","output":[]})",
        "incomplete", "content_filter", 1);
    expect_terminal(
        R"({"id":"r","object":"response","status":"incomplete","incomplete_details":{"reason":"future_reason"},"model":"m","output":[]})",
        "incomplete", std::nullopt, 1);
    expect_terminal(
        R"({"id":"r","object":"response","status":"failed","model":"m","error":{"code":"refusal","message":"no"},"output":[]})",
        "refusal", "refusal", 0);
    expect_terminal(
        R"({"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","role":"assistant","content":[{"type":"refusal","refusal":"no"}]}]})",
        "refusal", "refusal", 0);
    expect_terminal(
        R"({"id":"r","object":"response","status":"failed","model":"m","error":{"code":"server_error","message":"down"},"output":[]})",
        "failed", "failed", 1);
    expect_terminal(
        R"({"id":"r","object":"response","status":"failed","model":"m","output":[]})",
        "failed", "failed", 1);
}

void refusal_priority_tests() {
    const std::string_view failed_refusal =
        R"({"id":"r","object":"response","status":"failed","model":"m","output":[{"type":"message","role":"assistant","content":[{"type":"refusal","refusal":"no"}]}]})";
    expect_terminal(failed_refusal, "refusal", "refusal", 1);
    auto explicit_result = decode_response_with_terminal(failed_refusal);
    CHECK(explicit_result.ok());
    CHECK(explicit_result->value.stop_reason == "other");
    auto default_result = decode_response(failed_refusal);
    CHECK(default_result.ok());
    CHECK(default_result->value.stop_reason == "other");
    CHECK(default_result->losses.size() == explicit_result->losses.size());

    const std::string_view incomplete_refusal =
        R"({"id":"r","object":"response","status":"incomplete","incomplete_details":{"reason":"content_filter"},"model":"m","output":[{"type":"message","role":"assistant","content":[{"type":"refusal","refusal":"no"}]}]})";
    expect_terminal(incomplete_refusal, "refusal", "refusal", 1);
}

void unknown_status_tests() {
    const std::string_view wire =
        R"({"id":"r","object":"response","status":"queued","model":"m","output":[]})";
    auto result = decode_response_with_terminal(wire);
    CHECK(result.ok());
    CHECK(!result->terminal.has_value());
    CHECK(result->value.stop_reason == "other");
    CHECK(result->losses.size() == 1);
    if (result->losses.size() == 1) {
        CHECK(result->losses[0].path == "status");
        CHECK(result->losses[0].field == "status");
        CHECK(result->losses[0].reason == oxa::ir::LOSS_UNMAPPED_VALUE);
    }

    auto default_result = decode_response(wire);
    CHECK(default_result.ok());
    CHECK(default_result->value.stop_reason == "other");
    CHECK(default_result->losses.size() == 1);
}

void string_overload_tests() {
    const std::string_view wire =
        R"({"id":"r","object":"response","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"model":"m","output":[]})";
    auto from_json = oxa::json::parse(wire);
    CHECK(from_json.ok());
    auto value_result = decode_response_with_terminal(*from_json);
    auto text_result = decode_response_with_terminal(wire);
    CHECK(value_result.ok());
    CHECK(text_result.ok());
    CHECK(value_result->value.stop_reason == text_result->value.stop_reason);
    CHECK(value_result->terminal.has_value());
    CHECK(text_result->terminal.has_value());
    CHECK(value_result->terminal->category == text_result->terminal->category);
    CHECK(value_result->terminal->native == text_result->terminal->native);
    CHECK(value_result->losses.size() == text_result->losses.size());
}

}  // namespace

int main() {
    terminal_table_tests();
    refusal_priority_tests();
    unknown_status_tests();
    string_overload_tests();
    std::printf("test_terminal_responses: all checks passed\n");
    return 0;
}
