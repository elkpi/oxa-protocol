// Gemini GenerateContent explicit encode and streaming terminal tests
// (spec/18, spec/20 §2.2, spec/21).

#include "oxa/google/gemini.hpp"
#include "test_util.hpp"

#include <cstdio>
#include <limits>
#include <optional>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

using oxa::google::gemini::encode_response;
using oxa::google::gemini::encode_response_with_terminal;

namespace {

oxa::ir::Response response_with_text(std::string stop_reason) {
    oxa::ir::Response resp;
    resp.id = "r";
    resp.model = "m";
    resp.stop_reason = std::move(stop_reason);
    resp.content.push_back(oxa::ir::TextBlock{"ok"});
    return resp;
}

std::string finish_reason_of(
    const oxa::Conversion<std::optional<oxa::json::Value>>& conversion) {
    CHECK(conversion.value.has_value());
    const auto* candidates = conversion.value->find("candidates");
    CHECK(candidates != nullptr && candidates->is_array() &&
          !candidates->as_array().empty());
    return candidates->as_array()[0].find("finishReason")->as_string();
}

void apply_ok(oxa::google::gemini::StreamEncoder& encoder,
              const oxa::ir::Event& event) {
    auto result = encoder.apply(event);
    CHECK_MSG(result.ok(), std::string(result.status().message()));
}

void encode_status_tests() {
    {
        auto completed = encode_response_with_terminal(
            response_with_text("end_turn"), oxa::ir::Terminal{"completed", "completed"});
        CHECK(completed.ok());
        CHECK(finish_reason_of(*completed) == "STOP");
    }
    {
        auto refusal_response = response_with_text("refusal");
        refusal_response.content.push_back(oxa::ir::RefusalBlock{"no"});
        auto refusal = encode_response_with_terminal(
            refusal_response, oxa::ir::Terminal{"refusal", "refusal"});
        CHECK(refusal.ok());
        CHECK(finish_reason_of(*refusal) == "SAFETY");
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
        resp.content.push_back(oxa::ir::CustomToolUseBlock{"c", "name", "input"});
        auto result = encode_response_with_terminal(
            resp, oxa::ir::Terminal{"requires_action", "requires_action"});
        CHECK(result.ok());
        CHECK(!result->value.has_value());
        CHECK(result->losses.size() == 1);
    }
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
        oxa::ir::Response resp;
        resp.id = "r";
        resp.model = "m";
        resp.stop_reason = "tool_use";
        resp.content.push_back(oxa::ir::ToolUseBlock{"c", "f", "{}"});
        auto result = encode_response_with_terminal(
            resp, oxa::ir::Terminal{"requires_action", "requires_action"});
        CHECK(result.ok());
        CHECK(finish_reason_of(*result) == "STOP");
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

    auto too_much_reasoning = response_with_text("end_turn");
    too_much_reasoning.usage.input_tokens = 1;
    too_much_reasoning.usage.output_tokens = 1;
    too_much_reasoning.usage.output_tokens_details = oxa::ir::OutputTokensDetails{2};
    CHECK(!encode_response(too_much_reasoning).ok());

    auto overflow = response_with_text("end_turn");
    overflow.usage.input_tokens = std::numeric_limits<std::int64_t>::max();
    overflow.usage.output_tokens = 1;
    CHECK(!encode_response(overflow).ok());
}

void tool_name_validation_tests() {
    using oxa::google::gemini::Options;
    using oxa::google::gemini::StreamEncoder;
    auto nonstream = response_with_text("tool_use");
    nonstream.content.push_back(oxa::ir::ToolUseBlock{"c", "", "{}"});
    CHECK(!encode_response(nonstream).ok());
    CHECK(!encode_response_with_terminal(
               nonstream, oxa::ir::Terminal{"requires_action", "requires_action"})
               .ok());

    Options opts;
    opts.terminal_facts = true;
    StreamEncoder encoder(opts);
    apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
    CHECK(!encoder
               .apply(oxa::ir::ContentBlockStart{
                   0, oxa::ir::ToolUseBlock{"c", "", "{}"}})
               .ok());
    CHECK(!encoder
               .apply(oxa::ir::ContentBlockStart{
                   0, oxa::ir::ToolUseBlock{"", "f", "{}"}})
               .ok());
    apply_ok(encoder, oxa::ir::ContentBlockStart{0, oxa::ir::ToolUseBlock{"c", "f", "{}"}});
    apply_ok(encoder, oxa::ir::ContentBlockStop{0});
    auto result = encoder.apply(oxa::ir::MessageDelta{
        "tool_use", std::nullopt, oxa::ir::Usage{},
        oxa::ir::Terminal{"requires_action", "requires_action"}});
    CHECK(result.ok());
}

void stream_terminal_tests() {
    using oxa::google::gemini::Options;
    using oxa::google::gemini::StreamEncoder;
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
        auto done = encoder.apply(oxa::ir::MessageDone{});
        CHECK(done.ok());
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
            CHECK(retry->value[0]
                      .find("candidates")
                      ->as_array()[0]
                      .find("finishReason")
                      ->as_string() == "STOP");
        }
        auto done = encoder.apply(oxa::ir::MessageDone{});
        CHECK(done.ok());
    }
    {
        Options opts;
        opts.terminal_facts = true;
        StreamEncoder encoder(opts);
        apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
        apply_ok(encoder,
                 oxa::ir::ContentBlockStart{0, oxa::ir::ToolUseBlock{"c", "f", "{}"}});
        apply_ok(encoder, oxa::ir::ContentBlockStop{0});
        auto result = encoder.apply(oxa::ir::MessageDelta{
            "tool_use", std::nullopt, oxa::ir::Usage{},
            oxa::ir::Terminal{"requires_action", "requires_action"}});
        CHECK(result.ok());
        CHECK(result->value.size() == 1);
        if (result->value.size() == 1) {
            CHECK(result->value[0]
                      .find("candidates")
                      ->as_array()[0]
                      .find("finishReason")
                      ->as_string() == "STOP");
        }
    }
}

void stream_requires_start_tests() {
    using oxa::google::gemini::Options;
    using oxa::google::gemini::StreamEncoder;
    Options opts;
    opts.terminal_facts = true;
    StreamEncoder encoder(opts);
    CHECK(!encoder
               .apply(oxa::ir::MessageDelta{
                   "end_turn", std::nullopt, oxa::ir::Usage{},
                   oxa::ir::Terminal{"completed", "completed"}})
               .ok());
    CHECK(!encoder
               .apply(oxa::ir::MessageDelta{
                   "other", std::nullopt, oxa::ir::Usage{},
                   oxa::ir::Terminal{"failed", "failed"}})
               .ok());
    apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
    auto result = encoder.apply(oxa::ir::MessageDelta{
        "end_turn", std::nullopt, oxa::ir::Usage{},
        oxa::ir::Terminal{"completed", "completed"}});
    CHECK(result.ok());
    CHECK(result->value.size() == 1);
}

void stream_legacy_tests() {
    using oxa::google::gemini::StreamEncoder;
    StreamEncoder encoder;
    apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
    auto result = encoder.apply(oxa::ir::MessageDelta{
        "end_turn", std::nullopt, oxa::ir::Usage{},
        oxa::ir::Terminal{"failed", "failed"}});
    CHECK(result.ok());
    CHECK(result->value.size() == 1);
    if (result->value.size() == 1) {
        CHECK(result->value[0]
                  .find("candidates")
                  ->as_array()[0]
                  .find("finishReason")
                  ->as_string() == "STOP");
    }
}

void stream_usage_validation_tests() {
    using oxa::google::gemini::Options;
    using oxa::google::gemini::StreamEncoder;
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

    oxa::ir::Usage too_much_reasoning{1, 1};
    too_much_reasoning.output_tokens_details = oxa::ir::OutputTokensDetails{2};
    StreamEncoder reasoning_encoder(opts);
    apply_ok(reasoning_encoder, oxa::ir::MessageStart{"r", "m"});
    CHECK(!reasoning_encoder
               .apply(oxa::ir::MessageDelta{
                   "end_turn", std::nullopt, too_much_reasoning,
                   oxa::ir::Terminal{"completed", "completed"}})
               .ok());

    const oxa::ir::Usage overflow{std::numeric_limits<std::int64_t>::max(), 1};
    StreamEncoder legacy;
    apply_ok(legacy, oxa::ir::MessageStart{"r", "m"});
    CHECK(!legacy.apply(oxa::ir::MessageDelta{"end_turn", std::nullopt, overflow}).ok());
}

void stream_unsupported_block_tests() {
    using oxa::google::gemini::Options;
    using oxa::google::gemini::StreamEncoder;
    Options opts;
    opts.terminal_facts = true;
    StreamEncoder encoder(opts);
    apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
    CHECK(!encoder
               .apply(oxa::ir::ContentBlockStart{
                   0, oxa::ir::CustomToolUseBlock{"c", "name", "input"}})
               .ok());
}

}  // namespace

int main() {
    encode_status_tests();
    encode_requires_action_tests();
    encode_usage_validation_tests();
    tool_name_validation_tests();
    stream_terminal_tests();
    stream_requires_start_tests();
    stream_legacy_tests();
    stream_usage_validation_tests();
    stream_unsupported_block_tests();
    std::printf("test_terminal_gemini: all checks passed\n");
    return 0;
}
