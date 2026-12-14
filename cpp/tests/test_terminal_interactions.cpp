// Interactions explicit decode terminal companion tests (spec/22 N-IX-13
// Extended terminal entries).

#include "oxa/google/interactions.hpp"
#include "test_util.hpp"

#include <cstdio>
#include <initializer_list>
#include <optional>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

using oxa::google::interactions::decode_response;
using oxa::google::interactions::decode_response_with_terminal;
using oxa::google::interactions::encode_response_with_terminal;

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

oxa::ir::Response response_with_text(std::string stop_reason) {
    oxa::ir::Response resp;
    resp.id = "r";
    resp.model = "m";
    resp.stop_reason = std::move(stop_reason);
    resp.content.push_back(oxa::ir::TextBlock{"ok"});
    return resp;
}

void encode_status_tests() {
    {
        auto result = encode_response_with_terminal(
            response_with_text("end_turn"), oxa::ir::Terminal{"completed", "completed"});
        CHECK(result.ok());
        CHECK(result->value.has_value());
        if (result->value.has_value()) {
            CHECK(result->value->find("status")->as_string() == "completed");
        }
    }
    {
        oxa::ir::Response resp;
        resp.id = "r";
        resp.model = "m";
        resp.stop_reason = "tool_use";
        resp.content.push_back(oxa::ir::ToolUseBlock{"c1", "weather", "{}"});
        auto result = encode_response_with_terminal(
            resp, oxa::ir::Terminal{"requires_action", "requires_action"});
        CHECK(result.ok());
        CHECK(result->value.has_value());
        if (result->value.has_value()) {
            CHECK(result->value->find("status")->as_string() == "requires_action");
            const auto* steps = result->value->find("steps");
            CHECK(steps != nullptr && steps->is_array() && steps->as_array().size() == 1);
            if (steps != nullptr && steps->is_array() && steps->as_array().size() == 1) {
                CHECK(steps->as_array()[0].find("type")->as_string() == "function_call");
            }
        }
    }
    for (const auto& [category, status] :
         std::initializer_list<std::pair<const char*, const char*>>{
             {"failed", "failed"},
             {"cancelled", "cancelled"},
             {"incomplete", "incomplete"},
             {"budget_exceeded", "incomplete"},
         }) {
        auto result = encode_response_with_terminal(
            response_with_text("other"), oxa::ir::Terminal{category, category});
        CHECK_MSG(result.ok(), std::string(result.status().message()));
        CHECK(result->value.has_value());
        if (result->value.has_value()) {
            CHECK(result->value->find("status")->as_string() == status);
        }
    }
    {
        auto refusal_response = response_with_text("refusal");
        refusal_response.content.push_back(oxa::ir::RefusalBlock{"no"});
        auto result = encode_response_with_terminal(
            refusal_response, oxa::ir::Terminal{"refusal", "refusal"});
        CHECK(result.ok());
        CHECK(!result->value.has_value());
        CHECK(result->losses.size() == 1);
        if (result->losses.size() == 1) {
            CHECK(result->losses[0].path == "response.status");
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
        resp.content.push_back(oxa::ir::CustomToolUseBlock{"c1", "name", "input"});
        auto result = encode_response_with_terminal(
            resp, oxa::ir::Terminal{"requires_action", "requires_action"});
        CHECK(result.ok());
        CHECK(!result->value.has_value());
        CHECK(result->losses.size() == 1);
    }
    {
        auto resp = response_with_text("tool_use");
        resp.content.push_back(oxa::ir::ApplyPatchToolUseBlock{
            "c1", "completed", oxa::ir::DeleteFileOperation{"a"}});
        auto result = encode_response_with_terminal(
            resp, oxa::ir::Terminal{"requires_action", "requires_action"});
        CHECK(result.ok());
        CHECK(!result->value.has_value());
        CHECK(result->losses.size() == 1);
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

void encode_arguments_preservation_tests() {
    const std::string arguments = R"({ "city": "Paris", "n": 1e+01 })";
    auto resp = response_with_text("tool_use");
    resp.content.push_back(oxa::ir::ToolUseBlock{"c1", "weather", arguments});
    auto result = encode_response_with_terminal(
        resp, oxa::ir::Terminal{"requires_action", "requires_action"});
    CHECK(result.ok());
    CHECK(result->value.has_value());
    if (result->value.has_value()) {
        CHECK(oxa::json::serialize(*result->value).find(arguments) != std::string::npos);
    }
}

void encode_roundtrip_tests() {
    auto encoded = encode_response_with_terminal(
        response_with_text("other"), oxa::ir::Terminal{"failed", "failed"});
    CHECK(encoded.ok());
    CHECK(encoded->value.has_value());
    if (!encoded->value.has_value()) return;
    auto decoded = decode_response_with_terminal(*encoded->value);
    CHECK(decoded.ok());
    CHECK(decoded->terminal.has_value());
    if (decoded->terminal.has_value()) {
        CHECK(decoded->terminal->category == "failed");
        CHECK(decoded->terminal->native.value_or("") == "failed");
    }
}

const oxa::ir::MessageDelta* find_delta(const std::vector<oxa::ir::Event>& events) {
    for (const auto& event : events) {
        if (const auto* delta = std::get_if<oxa::ir::MessageDelta>(&event)) return delta;
    }
    return nullptr;
}

void apply_ok(oxa::google::interactions::StreamEncoder& encoder,
              const oxa::ir::Event& event) {
    auto result = encoder.apply(event);
    CHECK_MSG(result.ok(), std::string(result.status().message()));
}

void stream_decoder_terminal_tests() {
    using oxa::google::interactions::Options;
    using oxa::google::interactions::StreamDecoder;
    constexpr std::string_view created =
        R"({"event_type":"interaction.created","interaction":{"id":"r","model":"m","status":"in_progress","object":"interaction"}})";
    constexpr std::string_view completed_failed =
        R"({"event_type":"interaction.completed","interaction":{"status":"failed"}})";
    {
        Options opts;
        opts.terminal_facts = true;
        StreamDecoder decoder(opts);
        auto created_parsed = oxa::json::parse(created);
        auto completed_parsed = oxa::json::parse(completed_failed);
        CHECK(created_parsed.ok());
        CHECK(completed_parsed.ok());
        CHECK(decoder.feed(*created_parsed).ok());
        auto events = decoder.feed(*completed_parsed);
        CHECK(events.ok());
        const auto* delta = find_delta(*events);
        CHECK(delta != nullptr);
        CHECK(delta->stop_reason == "other");
        CHECK(delta->terminal.has_value());
        if (delta->terminal.has_value()) {
            CHECK(delta->terminal->category == "failed");
            CHECK(delta->terminal->native.value_or("") == "failed");
        }
        CHECK(decoder.terminal().has_value());
    }
    {
        StreamDecoder decoder;
        auto created_parsed = oxa::json::parse(created);
        auto completed_parsed = oxa::json::parse(completed_failed);
        CHECK(created_parsed.ok());
        CHECK(completed_parsed.ok());
        CHECK(decoder.feed(*created_parsed).ok());
        auto events = decoder.feed(*completed_parsed);
        CHECK(events.ok());
        const auto* delta = find_delta(*events);
        CHECK(delta != nullptr);
        CHECK(!delta->terminal.has_value());
        CHECK(!decoder.terminal().has_value());
    }
    {
        Options opts;
        opts.terminal_facts = true;
        StreamDecoder decoder(opts);
        auto created_parsed = oxa::json::parse(created);
        CHECK(created_parsed.ok());
        CHECK(decoder.feed(*created_parsed).ok());
        CHECK(!decoder.flush().ok());
    }
}

void stream_decoder_usage_retry_tests() {
    using oxa::google::interactions::Options;
    using oxa::google::interactions::StreamDecoder;
    Options opts;
    opts.terminal_facts = true;
    StreamDecoder decoder(opts);
    auto created = oxa::json::parse(
        R"({"event_type":"interaction.created","interaction":{"id":"r","model":"m","status":"in_progress","object":"interaction"}})");
    auto start = oxa::json::parse(
        R"({"event_type":"step.start","index":0,"step":{"type":"model_output"}})");
    auto delta = oxa::json::parse(
        R"({"event_type":"step.delta","index":0,"delta":{"type":"text","text":"hi"}})");
    CHECK(created.ok());
    CHECK(start.ok());
    CHECK(delta.ok());
    CHECK(decoder.feed(*created).ok());
    CHECK(decoder.feed(*start).ok());
    CHECK(decoder.feed(*delta).ok());
    const std::size_t losses_before = decoder.losses().size();

    auto bad = oxa::json::parse(
        R"({"event_type":"interaction.completed","interaction":{"status":"failed","usage":{"total_input_tokens":-1}}})");
    CHECK(bad.ok());
    CHECK(!decoder.feed(*bad).ok());
    CHECK(decoder.losses().size() == losses_before);
    CHECK(!decoder.terminal().has_value());

    auto retry = oxa::json::parse(
        R"({"event_type":"interaction.completed","interaction":{"status":"failed"}})");
    CHECK(retry.ok());
    auto events = decoder.feed(*retry);
    CHECK(events.ok());
    CHECK(decoder.losses().size() == losses_before + 1);
    int stops = 0;
    const auto* message_delta = find_delta(*events);
    CHECK(message_delta != nullptr);
    for (const auto& event : *events) {
        if (std::holds_alternative<oxa::ir::ContentBlockStop>(event)) ++stops;
    }
    CHECK(stops == 1);
    CHECK(message_delta != nullptr && message_delta->terminal.has_value());
    CHECK(decoder.flush().ok());
}

void stream_encoder_terminal_tests() {
    using oxa::google::interactions::Options;
    using oxa::google::interactions::StreamEncoder;
    for (const auto& [category, status] :
         std::initializer_list<std::pair<const char*, const char*>>{
             {"failed", "failed"},
             {"cancelled", "cancelled"},
             {"incomplete", "incomplete"},
             {"budget_exceeded", "incomplete"},
         }) {
        Options opts;
        opts.terminal_facts = true;
        StreamEncoder encoder(opts);
        apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
        auto result = encoder.apply(oxa::ir::MessageDelta{
            "other", std::nullopt, oxa::ir::Usage{},
            oxa::ir::Terminal{category, category}});
        CHECK_MSG(result.ok(), std::string(result.status().message()));
        CHECK(result->value.size() == 1);
        if (result->value.size() == 1) {
            const auto& event = result->value[0];
            CHECK(event.find("event_type")->as_string() == "interaction.completed");
            CHECK(event.find("interaction")->find("status")->as_string() == status);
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
        auto refused = encoder.apply(oxa::ir::MessageDelta{
            "refusal", std::nullopt, oxa::ir::Usage{},
            oxa::ir::Terminal{"refusal", "refusal"}});
        CHECK(refused.ok());
        CHECK(refused->value.empty());
        CHECK(refused->losses.size() == 1);
        if (refused->losses.size() == 1) {
            CHECK(refused->losses[0].path == "response.status");
        }
        auto done = encoder.apply(oxa::ir::MessageDone{});
        CHECK(done.ok());
        CHECK(done->value.empty());
        CHECK(!encoder.apply(oxa::ir::MessageDone{}).ok());
    }
}

void stream_encoder_requires_action_tests() {
    using oxa::google::interactions::Options;
    using oxa::google::interactions::StreamEncoder;
    {
        Options opts;
        opts.terminal_facts = true;
        StreamEncoder encoder(opts);
        apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
        auto result = encoder.apply(oxa::ir::MessageDelta{
            "tool_use", std::nullopt, oxa::ir::Usage{},
            oxa::ir::Terminal{"requires_action", "requires_action"}});
        CHECK(!result.ok());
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
        CHECK(result->value.empty());
        CHECK(result->losses.size() == 1);
    }
    {
        Options opts;
        opts.terminal_facts = true;
        StreamEncoder encoder(opts);
        apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
        apply_ok(encoder, oxa::ir::ContentBlockStart{0, oxa::ir::ToolUseBlock{"c", "f", "{}"}});
        apply_ok(encoder, oxa::ir::ContentBlockStop{0});
        auto result = encoder.apply(oxa::ir::MessageDelta{
            "tool_use", std::nullopt, oxa::ir::Usage{},
            oxa::ir::Terminal{"requires_action", "requires_action"}});
        CHECK(result.ok());
        CHECK(result->value.size() == 1);
        if (result->value.size() == 1) {
            CHECK(result->value[0].find("event_type")->as_string() ==
                  "interaction.completed");
            CHECK(result->value[0].find("interaction")->find("status")->as_string() ==
                  "requires_action");
        }
    }
}

void stream_encoder_usage_retry_tests() {
    using oxa::google::interactions::Options;
    using oxa::google::interactions::StreamEncoder;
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
    CHECK(retry->value.size() == 1);
}

void stream_encoder_invalid_start_tests() {
    using oxa::google::interactions::Options;
    using oxa::google::interactions::StreamEncoder;
    Options opts;
    opts.terminal_facts = true;
    StreamEncoder encoder(opts);
    apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
    CHECK(!encoder
               .apply(oxa::ir::ContentBlockStart{
                   0, oxa::ir::ToolUseBlock{"", "f", "{}"}})
               .ok());
    auto result = encoder.apply(oxa::ir::MessageDelta{
        "tool_use", std::nullopt, oxa::ir::Usage{},
        oxa::ir::Terminal{"requires_action", "requires_action"}});
    CHECK(!result.ok());
}

void stream_encoder_legacy_tests() {
    using oxa::google::interactions::StreamEncoder;
    StreamEncoder encoder;
    apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
    auto result = encoder.apply(oxa::ir::MessageDelta{
        "end_turn", std::nullopt, oxa::ir::Usage{},
        oxa::ir::Terminal{"failed", "failed"}});
    CHECK(result.ok());
    CHECK(result->value.size() == 1);
    if (result->value.size() == 1) {
        CHECK(result->value[0].find("interaction")->find("status")->as_string() ==
              "completed");
    }
}

void unknown_member_audit_tests() {
    auto result = decode_text(
        R"({"id":"r","model":"m","status":"completed","STATUS":"failed","vendor":true})");
    CHECK(result.ok());
    CHECK(result->terminal.has_value());
    if (result->terminal.has_value()) {
        CHECK(result->terminal->category == "completed");
    }
    bool status_loss = false;
    bool vendor_loss = false;
    for (const auto& loss : result->losses) {
        if (loss.path == "STATUS" && loss.reason == oxa::ir::LOSS_UNMAPPED_FIELD) {
            status_loss = true;
        }
        if (loss.path == "vendor" && loss.reason == oxa::ir::LOSS_UNMAPPED_FIELD) {
            vendor_loss = true;
        }
    }
    CHECK(status_loss);
    CHECK(vendor_loss);

    auto helper = decode_text(
        R"({"id":"r","model":"m","status":"completed","output_text":"ignored"})");
    CHECK(helper.ok());
    CHECK(helper->losses.empty());
}

}  // namespace

int main() {
    terminal_table_tests();
    native_status_fixtures();
    unknown_status_tests();
    usage_validation_tests();
    default_entry_tests();
    case_variant_tests();
    encode_status_tests();
    encode_requires_action_tests();
    encode_usage_validation_tests();
    encode_arguments_preservation_tests();
    encode_roundtrip_tests();
    unknown_member_audit_tests();
    stream_decoder_terminal_tests();
    stream_decoder_usage_retry_tests();
    stream_encoder_terminal_tests();
    stream_encoder_requires_action_tests();
    stream_encoder_usage_retry_tests();
    stream_encoder_invalid_start_tests();
    stream_encoder_legacy_tests();
    std::printf("test_terminal_interactions: all checks passed\n");
    return 0;
}
