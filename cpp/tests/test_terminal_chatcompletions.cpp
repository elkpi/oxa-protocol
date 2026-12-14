// Chat Completions explicit encode and streaming terminal tests (spec/10,
// spec/20 §2.2, spec/21).

#include "oxa/openai/chatcompletions.hpp"
#include "test_util.hpp"

#include <cstdio>
#include <limits>
#include <optional>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

using oxa::openai::chatcompletions::encode_response;
using oxa::openai::chatcompletions::encode_response_with_terminal;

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
    const auto* choices = conversion.value->find("choices");
    CHECK(choices != nullptr && choices->is_array() && !choices->as_array().empty());
    return choices->as_array()[0].find("finish_reason")->as_string();
}

void apply_ok(oxa::openai::chatcompletions::StreamEncoder& encoder,
              const oxa::ir::Event& event) {
    auto result = encoder.apply(event);
    CHECK_MSG(result.ok(), std::string(result.status().message()));
}

void encode_status_tests() {
    {
        auto completed = encode_response_with_terminal(
            response_with_text("end_turn"), oxa::ir::Terminal{"completed", "completed"});
        CHECK(completed.ok());
        CHECK(finish_reason_of(*completed) == "stop");
    }
    {
        auto refusal_response = response_with_text("refusal");
        refusal_response.content.push_back(oxa::ir::RefusalBlock{"no"});
        auto refusal = encode_response_with_terminal(
            refusal_response, oxa::ir::Terminal{"refusal", "refusal"});
        CHECK(refusal.ok());
        CHECK(finish_reason_of(*refusal) == "content_filter");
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
        oxa::ir::Response resp;
        resp.id = "r";
        resp.model = "m";
        resp.stop_reason = "tool_use";
        resp.content.push_back(oxa::ir::ToolUseBlock{"c", "f", "{}"});
        auto result = encode_response_with_terminal(
            resp, oxa::ir::Terminal{"requires_action", "requires_action"});
        CHECK(result.ok());
        CHECK(finish_reason_of(*result) == "tool_calls");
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

    auto overflow = response_with_text("end_turn");
    overflow.usage.input_tokens = std::numeric_limits<std::int64_t>::max();
    overflow.usage.output_tokens = 1;
    CHECK(!encode_response(overflow).ok());
    CHECK(!encode_response_with_terminal(
               overflow, oxa::ir::Terminal{"completed", "completed"})
               .ok());
}

void stream_terminal_tests() {
    using oxa::openai::chatcompletions::Options;
    using oxa::openai::chatcompletions::StreamEncoder;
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
            const auto& choice = retry->value[0].find("choices")->as_array()[0];
            CHECK(choice.find("finish_reason")->as_string() == "stop");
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
                 oxa::ir::ContentBlockStart{0, oxa::ir::ToolUseBlock{"c", "f", "{}"}});
        apply_ok(encoder, oxa::ir::ContentBlockStop{0});
        auto result = encoder.apply(oxa::ir::MessageDelta{
            "tool_use", std::nullopt, oxa::ir::Usage{},
            oxa::ir::Terminal{"requires_action", "requires_action"}});
        CHECK(result.ok());
        CHECK(!result->value.empty());
        if (!result->value.empty()) {
            const auto& choice =
                result->value.back().find("choices")->as_array()[0];
            CHECK(choice.find("finish_reason")->as_string() == "tool_calls");
        }
    }
}

void stream_legacy_tests() {
    using oxa::openai::chatcompletions::StreamEncoder;
    StreamEncoder encoder;
    apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
    auto result = encoder.apply(oxa::ir::MessageDelta{
        "end_turn", std::nullopt, oxa::ir::Usage{},
        oxa::ir::Terminal{"failed", "failed"}});
    CHECK(result.ok());
    CHECK(result->value.size() == 1);
    if (result->value.size() == 1) {
        const auto& choice = result->value[0].find("choices")->as_array()[0];
        CHECK(choice.find("finish_reason")->as_string() == "stop");
    }
}

void stream_usage_validation_tests() {
    using oxa::openai::chatcompletions::Options;
    using oxa::openai::chatcompletions::StreamEncoder;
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

    const oxa::ir::Usage overflow{std::numeric_limits<std::int64_t>::max(), 1};
    StreamEncoder legacy;
    apply_ok(legacy, oxa::ir::MessageStart{"r", "m"});
    CHECK(!legacy.apply(oxa::ir::MessageDelta{"end_turn", std::nullopt, overflow}).ok());
}

void stream_invalid_start_tests() {
    using oxa::openai::chatcompletions::Options;
    using oxa::openai::chatcompletions::StreamEncoder;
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
    auto result = encoder.apply(oxa::ir::MessageDelta{
        "tool_use", std::nullopt, oxa::ir::Usage{},
        oxa::ir::Terminal{"requires_action", "requires_action"}});
    CHECK(!result.ok());
    auto completed = encoder.apply(oxa::ir::MessageDelta{
        "end_turn", std::nullopt, oxa::ir::Usage{},
        oxa::ir::Terminal{"completed", "completed"}});
    CHECK(completed.ok());
    CHECK(encoder.apply(oxa::ir::MessageDone{}).ok());
}

std::string signature_loss_path(const std::vector<oxa::ir::Loss>& losses) {
    for (const auto& loss : losses) {
        if (loss.field == "signature") return loss.path;
    }
    return {};
}

void stream_terminal_ordinal_rollback_tests() {
    using oxa::openai::chatcompletions::Options;
    using oxa::openai::chatcompletions::StreamEncoder;
    oxa::ir::TextBlock signed_text{"x"};
    signed_text.signature = "sig";
    Options opts;
    opts.terminal_facts = true;

    StreamEncoder with_error(opts);
    apply_ok(with_error, oxa::ir::MessageStart{"r", "m"});
    CHECK(!with_error
               .apply(oxa::ir::MessageDelta{
                   "end_turn", std::nullopt, oxa::ir::Usage{},
                   oxa::ir::Terminal{"failed", "failed"}})
               .ok());
    auto started = with_error.apply(oxa::ir::ContentBlockStart{0, signed_text});
    CHECK(started.ok());

    StreamEncoder control(opts);
    apply_ok(control, oxa::ir::MessageStart{"r", "m"});
    auto control_start = control.apply(oxa::ir::ContentBlockStart{0, signed_text});
    CHECK(control_start.ok());

    const std::string error_path = signature_loss_path(started->losses);
    const std::string control_path = signature_loss_path(control_start->losses);
    CHECK(error_path == "events[1].block");
    CHECK(error_path == control_path);
}

void stream_retry_loss_tests() {
    using oxa::openai::chatcompletions::Options;
    using oxa::openai::chatcompletions::StreamEncoder;
    Options opts;
    opts.terminal_facts = true;
    StreamEncoder encoder(opts);
    apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
    apply_ok(encoder,
             oxa::ir::ContentBlockStart{0, oxa::ir::ToolUseBlock{"c", "f", "{}"}});
    apply_ok(encoder, oxa::ir::ContentBlockStop{0});
    apply_ok(encoder, oxa::ir::ContentBlockStart{1, oxa::ir::TextBlock{"late"}});
    apply_ok(encoder, oxa::ir::ContentBlockStop{1});
    auto bad = encoder.apply(oxa::ir::MessageDelta{
        "end_turn", std::nullopt, oxa::ir::Usage{},
        oxa::ir::Terminal{"failed", "failed"}});
    CHECK(!bad.ok());
    auto retry = encoder.apply(oxa::ir::MessageDelta{
        "end_turn", std::nullopt, oxa::ir::Usage{},
        oxa::ir::Terminal{"completed", "completed"}});
    CHECK(retry.ok());
    int ordering_losses = 0;
    for (const auto& loss : retry->losses) {
        if (loss.field == "ordering") ++ordering_losses;
    }
    CHECK(ordering_losses == 1);
}

}  // namespace

int main() {
    encode_status_tests();
    encode_requires_action_tests();
    encode_usage_validation_tests();
    stream_terminal_tests();
    stream_legacy_tests();
    stream_usage_validation_tests();
    stream_invalid_start_tests();
    stream_terminal_ordinal_rollback_tests();
    stream_retry_loss_tests();
    std::printf("test_terminal_chatcompletions: all checks passed\n");
    return 0;
}
