// Anthropic Messages explicit encode and streaming terminal tests (spec/12,
// spec/20 §2.2, spec/21).

#include "oxa/anthropic/messages.hpp"
#include "test_util.hpp"

#include <cstdio>
#include <optional>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

using oxa::anthropic::messages::encode_response;
using oxa::anthropic::messages::encode_response_with_terminal;

namespace {

oxa::ir::Response response_with_text(std::string stop_reason) {
    oxa::ir::Response resp;
    resp.id = "r";
    resp.model = "m";
    resp.stop_reason = std::move(stop_reason);
    resp.content.push_back(oxa::ir::TextBlock{"ok"});
    return resp;
}

std::string stop_reason_of(
    const oxa::Conversion<std::optional<oxa::json::Value>>& conversion) {
    CHECK(conversion.value.has_value());
    const auto* reason = conversion.value->find("stop_reason");
    CHECK(reason != nullptr);
    return reason->as_string();
}

void apply_ok(oxa::anthropic::messages::StreamEncoder& encoder,
              const oxa::ir::Event& event) {
    auto result = encoder.apply(event);
    CHECK_MSG(result.ok(), std::string(result.status().message()));
}

void encode_status_tests() {
    {
        auto completed = encode_response_with_terminal(
            response_with_text("end_turn"), oxa::ir::Terminal{"completed", "completed"});
        CHECK(completed.ok());
        CHECK(stop_reason_of(*completed) == "end_turn");
    }
    {
        auto refusal_response = response_with_text("refusal");
        refusal_response.content.push_back(oxa::ir::RefusalBlock{"no"});
        auto refusal = encode_response_with_terminal(
            refusal_response, oxa::ir::Terminal{"refusal", "refusal"});
        CHECK(refusal.ok());
        CHECK(stop_reason_of(*refusal) == "refusal");
    }
    {
        auto failed = encode_response_with_terminal(
            response_with_text("other"), oxa::ir::Terminal{"failed", "failed"});
        CHECK(failed.ok());
        CHECK(!failed->value.has_value());
        CHECK(failed->losses.size() == 1);
        if (failed->losses.size() == 1) {
            CHECK(failed->losses[0].path == "response.status");
        }
    }
}

void encode_requires_action_tests() {
    auto no_call = encode_response_with_terminal(
        response_with_text("tool_use"),
        oxa::ir::Terminal{"requires_action", "requires_action"});
    CHECK(!no_call.ok());

    {
        auto resp = response_with_text("tool_use");
        resp.content.push_back(oxa::ir::ApplyPatchToolUseBlock{
            "c", "completed", oxa::ir::DeleteFileOperation{"a"}});
        auto result = encode_response_with_terminal(
            resp, oxa::ir::Terminal{"requires_action", "requires_action"});
        CHECK(result.ok());
        CHECK(!result->value.has_value());
        CHECK(result->losses.size() == 1);
    }
    {
        auto resp = response_with_text("tool_use");
        resp.content.push_back(oxa::ir::CustomToolUseBlock{"c", "name", "input"});
        auto result = encode_response_with_terminal(
            resp, oxa::ir::Terminal{"requires_action", "requires_action"});
        CHECK(result.ok());
        CHECK(stop_reason_of(*result) == "tool_use");
    }
    {
        oxa::ir::Response resp;
        resp.id = "r";
        resp.model = "m";
        resp.stop_reason = "tool_use";
        resp.content.push_back(oxa::ir::ToolUseBlock{"c", "f", "{}"});
        auto result = encode_response_with_terminal(
            resp, oxa::ir::Terminal{"requires_action", "requires_action"});
        CHECK(result.ok());
        CHECK(stop_reason_of(*result) == "tool_use");
    }
}

void encode_usage_validation_tests() {
    auto negative_total = response_with_text("end_turn");
    negative_total.usage.input_tokens = -1;
    CHECK(!encode_response_with_terminal(
               negative_total, oxa::ir::Terminal{"completed", "completed"})
               .ok());

    auto negative_detail = response_with_text("end_turn");
    negative_detail.usage.output_tokens_details = oxa::ir::OutputTokensDetails{-1};
    CHECK(!encode_response_with_terminal(
               negative_detail, oxa::ir::Terminal{"completed", "completed"})
               .ok());
}

void tool_argument_fidelity_tests() {
    const std::string args = R"({ "key": 1e+01, "b": "A" })";
    oxa::ir::Response resp;
    resp.id = "r";
    resp.model = "m";
    resp.stop_reason = "tool_use";
    resp.content.push_back(oxa::ir::ToolUseBlock{"c", "f", args});
    auto encoded = encode_response_with_terminal(
        resp, oxa::ir::Terminal{"requires_action", "requires_action"});
    CHECK(encoded.ok());
    CHECK(encoded->value.has_value());
    if (encoded->value.has_value()) {
        const auto* input = encoded->value->find("content")->as_array()[0].find("input");
        CHECK(input != nullptr);
        if (input != nullptr) CHECK(oxa::json::serialize(*input) == args);
    }
    for (const char* bad : {"{", "[]"}) {
        oxa::ir::Response invalid = resp;
        invalid.content = {oxa::ir::ToolUseBlock{"c", "f", bad}};
        CHECK(!encode_response(invalid).ok());
        CHECK(!encode_response_with_terminal(
                   invalid, oxa::ir::Terminal{"requires_action", "requires_action"})
                   .ok());
    }

    using oxa::anthropic::messages::Options;
    using oxa::anthropic::messages::StreamEncoder;
    Options opts;
    opts.terminal_facts = true;
    StreamEncoder encoder(opts);
    apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
    CHECK(!encoder
               .apply(oxa::ir::ContentBlockStart{
                   0, oxa::ir::ToolUseBlock{"c", "f", "{"}})
               .ok());
    apply_ok(encoder, oxa::ir::ContentBlockStart{0, oxa::ir::ToolUseBlock{"c", "f", args}});
    auto stopped = encoder.apply(oxa::ir::ContentBlockStop{0});
    CHECK(stopped.ok());
    bool found_fragment = false;
    for (const auto& chunk : stopped->value) {
        const auto* type = chunk.find("type");
        if (type == nullptr || type->as_string() != "content_block_delta") continue;
        const auto* delta = chunk.find("delta");
        if (delta != nullptr && delta->find("partial_json") != nullptr &&
            delta->find("partial_json")->as_string() == args) {
            found_fragment = true;
        }
    }
    CHECK(found_fragment);
}

void stream_terminal_tests() {
    using oxa::anthropic::messages::Options;
    using oxa::anthropic::messages::StreamEncoder;
    {
        Options opts;
        opts.terminal_facts = true;
        StreamEncoder encoder(opts);
        apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
        auto failed = encoder.apply(oxa::ir::MessageDelta{
            "other", std::nullopt, oxa::ir::Usage{},
            oxa::ir::Terminal{"failed", "failed"}});
        CHECK(failed.ok());
        CHECK(failed->value.empty());
        CHECK(failed->losses.size() == 1);
        if (failed->losses.size() == 1) {
            CHECK(failed->losses[0].path == "response.status");
        }
        CHECK(!encoder
                   .apply(oxa::ir::ContentBlockStart{0, oxa::ir::TextBlock{"late"}})
                   .ok());
        auto done = encoder.apply(oxa::ir::MessageDone{});
        CHECK(done.ok());
        CHECK(done->value.empty());
        CHECK(!encoder.apply(oxa::ir::MessageDone{}).ok());
    }
    {
        Options opts;
        opts.terminal_facts = true;
        StreamEncoder encoder(opts);
        apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
        auto bad = encoder.apply(oxa::ir::MessageDelta{
            "tool_use", std::nullopt, oxa::ir::Usage{},
            oxa::ir::Terminal{"requires_action", "requires_action"}});
        CHECK(!bad.ok());
        auto retry = encoder.apply(oxa::ir::MessageDelta{
            "end_turn", std::nullopt, oxa::ir::Usage{},
            oxa::ir::Terminal{"completed", "completed"}});
        CHECK(retry.ok());
        CHECK(retry->value.size() == 1);
        if (retry->value.size() == 1) {
            CHECK(retry->value[0].find("type")->as_string() == "message_delta");
        }
        auto done = encoder.apply(oxa::ir::MessageDone{});
        CHECK(done.ok());
        CHECK(done->value.size() == 1);
        if (!done->value.empty()) {
            CHECK(done->value[0].find("type")->as_string() == "message_stop");
        }
    }
    {
        Options opts;
        opts.terminal_facts = true;
        StreamEncoder encoder(opts);
        apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
        apply_ok(encoder,
                 oxa::ir::ContentBlockStart{
                     0, oxa::ir::ApplyPatchToolUseBlock{
                            "c", "completed", oxa::ir::DeleteFileOperation{"a"}}});
        apply_ok(encoder, oxa::ir::ContentBlockStop{0});
        auto result = encoder.apply(oxa::ir::MessageDelta{
            "tool_use", std::nullopt, oxa::ir::Usage{},
            oxa::ir::Terminal{"requires_action", "requires_action"}});
        CHECK(result.ok());
        CHECK(result->value.empty());
        CHECK(result->losses.size() == 1);
    }
    {
        Options opts;
        opts.terminal_facts = true;
        StreamEncoder encoder(opts);
        apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
        apply_ok(encoder,
                 oxa::ir::ContentBlockStart{
                     0, oxa::ir::CustomToolUseBlock{"c", "name", "input"}});
        apply_ok(encoder, oxa::ir::ContentBlockStop{0});
        auto result = encoder.apply(oxa::ir::MessageDelta{
            "tool_use", std::nullopt, oxa::ir::Usage{},
            oxa::ir::Terminal{"requires_action", "requires_action"}});
        CHECK(result.ok());
        CHECK(result->value.size() == 1);
        if (result->value.size() == 1) {
            CHECK(result->value[0].find("type")->as_string() == "message_delta");
            CHECK(result->value[0].find("delta")->find("stop_reason")->as_string() ==
                  "tool_use");
        }
    }
}

void stream_legacy_tests() {
    using oxa::anthropic::messages::StreamEncoder;
    StreamEncoder encoder;
    apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
    auto result = encoder.apply(oxa::ir::MessageDelta{
        "end_turn", std::nullopt, oxa::ir::Usage{},
        oxa::ir::Terminal{"failed", "failed"}});
    CHECK(result.ok());
    CHECK(result->value.size() == 1);
    if (result->value.size() == 1) {
        CHECK(result->value[0].find("delta")->find("stop_reason")->as_string() ==
              "end_turn");
    }
}

void stream_usage_validation_tests() {
    using oxa::anthropic::messages::Options;
    using oxa::anthropic::messages::StreamEncoder;
    Options opts;
    opts.terminal_facts = true;
    StreamEncoder encoder(opts);
    apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
    CHECK(!encoder
               .apply(oxa::ir::MessageDelta{
                   "other", std::nullopt, oxa::ir::Usage{-1, 0},
                   oxa::ir::Terminal{"failed", "failed"}})
               .ok());
    oxa::ir::Usage negative_detail{1, 1};
    negative_detail.output_tokens_details = oxa::ir::OutputTokensDetails{-1};
    CHECK(!encoder
               .apply(oxa::ir::MessageDelta{
                   "other", std::nullopt, negative_detail,
                   oxa::ir::Terminal{"failed", "failed"}})
               .ok());
    auto retry = encoder.apply(oxa::ir::MessageDelta{
        "other", std::nullopt, oxa::ir::Usage{},
        oxa::ir::Terminal{"failed", "failed"}});
    CHECK(retry.ok());
    CHECK(retry->value.empty());
}

void stream_refusal_tests() {
    using oxa::anthropic::messages::Options;
    using oxa::anthropic::messages::StreamEncoder;
    Options opts;
    opts.terminal_facts = true;
    StreamEncoder encoder(opts);
    apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
    auto result = encoder.apply(oxa::ir::MessageDelta{
        "refusal", std::nullopt, oxa::ir::Usage{},
        oxa::ir::Terminal{"refusal", "refusal"}});
    CHECK(result.ok());
    CHECK(result->value.size() == 1);
    CHECK(result->losses.empty());
    if (result->value.size() == 1) {
        CHECK(result->value[0].find("type")->as_string() == "message_delta");
        CHECK(result->value[0].find("delta")->find("stop_reason")->as_string() ==
              "refusal");
    }
    auto done = encoder.apply(oxa::ir::MessageDone{});
    CHECK(done.ok());
    CHECK(done->value.size() == 1);
    if (done->value.size() == 1) {
        CHECK(done->value[0].find("type")->as_string() == "message_stop");
    }
    CHECK(done->losses.empty());
}

void stream_invalid_start_tests() {
    using oxa::anthropic::messages::Options;
    using oxa::anthropic::messages::StreamEncoder;
    Options opts;
    opts.terminal_facts = true;
    StreamEncoder encoder(opts);
    apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
    CHECK(!encoder
               .apply(oxa::ir::ContentBlockStart{
                   0, oxa::ir::ToolUseBlock{"", "f", "{}"}})
               .ok());
    auto retried_start =
        encoder.apply(oxa::ir::ContentBlockStart{0, oxa::ir::TextBlock{"ok"}});
    CHECK(retried_start.ok());
    auto retried_stop = encoder.apply(oxa::ir::ContentBlockStop{0});
    CHECK(retried_stop.ok());
    CHECK(!encoder
               .apply(oxa::ir::MessageDelta{
                   "tool_use", std::nullopt, oxa::ir::Usage{},
                   oxa::ir::Terminal{"requires_action", "requires_action"}})
               .ok());
    auto completed = encoder.apply(oxa::ir::MessageDelta{
        "end_turn", std::nullopt, oxa::ir::Usage{},
        oxa::ir::Terminal{"completed", "completed"}});
    CHECK(completed.ok());
    CHECK(encoder.apply(oxa::ir::MessageDone{}).ok());
}

}  // namespace

int main() {
    encode_status_tests();
    encode_requires_action_tests();
    encode_usage_validation_tests();
    tool_argument_fidelity_tests();
    stream_terminal_tests();
    stream_refusal_tests();
    stream_legacy_tests();
    stream_usage_validation_tests();
    stream_invalid_start_tests();
    std::printf("test_terminal_anthropic: all checks passed\n");
    return 0;
}
