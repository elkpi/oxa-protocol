// Responses explicit decode terminal companion tests (spec/11 Extended
// terminal entries, spec/20 §2.2).

#include "oxa/openai/responses.hpp"
#include "test_util.hpp"

#include <cstdio>
#include <optional>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

using oxa::openai::responses::decode_response;
using oxa::openai::responses::decode_response_with_terminal;
using oxa::openai::responses::encode_response_with_terminal;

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

oxa::ir::Response base_response(std::string stop_reason) {
    oxa::ir::Response resp;
    resp.id = "r";
    resp.model = "m";
    resp.stop_reason = std::move(stop_reason);
    resp.content.push_back(oxa::ir::TextBlock{"ok"});
    return resp;
}

std::string encoded_status(
    const oxa::Conversion<std::optional<oxa::json::Value>>& conversion) {
    CHECK(conversion.value.has_value());
    const auto* status = conversion.value->find("status");
    CHECK(status != nullptr);
    return status->as_string();
}

void encode_terminal_table_tests() {
    auto completed = encode_response_with_terminal(
        base_response("end_turn"), oxa::ir::Terminal{"completed", "completed"});
    CHECK(completed.ok());
    CHECK(encoded_status(*completed) == "completed");

    auto max_tokens = encode_response_with_terminal(
        base_response("max_tokens"),
        oxa::ir::Terminal{"incomplete", "max_output_tokens"});
    CHECK(max_tokens.ok());
    CHECK(encoded_status(*max_tokens) == "incomplete");
    CHECK(max_tokens->value->find("incomplete_details")->find("reason")->as_string() ==
          "max_output_tokens");

    auto content_filter = encode_response_with_terminal(
        base_response("other"),
        oxa::ir::Terminal{"incomplete", "content_filter"});
    CHECK(content_filter.ok());
    CHECK(encoded_status(*content_filter) == "incomplete");
    CHECK(content_filter->value->find("incomplete_details")->find("reason")->as_string() ==
          "content_filter");

    auto unknown_native = encode_response_with_terminal(
        base_response("other"), oxa::ir::Terminal{"incomplete", "future_reason"});
    CHECK(unknown_native.ok());
    CHECK(!unknown_native->value.has_value());
    CHECK(unknown_native->losses.size() == 1);
    CHECK(unknown_native->losses[0].path == "response.status");

    auto failed = encode_response_with_terminal(
        base_response("other"), oxa::ir::Terminal{"failed", "failed"});
    CHECK(failed.ok());
    CHECK(encoded_status(*failed) == "failed");
    CHECK(failed->value->find("error") == nullptr);

    for (const char* category : {"cancelled", "budget_exceeded"}) {
        auto refused = encode_response_with_terminal(
            base_response("other"), oxa::ir::Terminal{category, category});
        CHECK(refused.ok());
        CHECK(!refused->value.has_value());
        CHECK(refused->losses.size() == 1);
        CHECK(refused->losses[0].detail ==
              "terminal state \"" + std::string(category) +
                  "\" has no equivalent on the target face");
    }
}

void encode_requires_action_tests() {
    auto no_call = encode_response_with_terminal(
        base_response("tool_use"), oxa::ir::Terminal{"requires_action", "completed"});
    CHECK(!no_call.ok());

    auto apply_patch = base_response("tool_use");
    apply_patch.content.push_back(oxa::ir::ApplyPatchToolUseBlock{
        "c", "completed", oxa::ir::DeleteFileOperation{"a"}});
    auto apply_patch_result = encode_response_with_terminal(
        apply_patch, oxa::ir::Terminal{"requires_action", "completed"});
    CHECK(apply_patch_result.ok());
    CHECK(encoded_status(*apply_patch_result) == "completed");

    auto tool_call = base_response("tool_use");
    tool_call.content.push_back(oxa::ir::ToolUseBlock{"c", "f", "{}"});
    auto tool_result = encode_response_with_terminal(
        tool_call, oxa::ir::Terminal{"requires_action", "completed"});
    CHECK(tool_result.ok());
    CHECK(encoded_status(*tool_result) == "completed");
}

void encode_failed_refusal_roundtrip_tests() {
    auto with_refusal = base_response("other");
    with_refusal.content.push_back(oxa::ir::RefusalBlock{"no"});
    auto encoded = encode_response_with_terminal(
        with_refusal, oxa::ir::Terminal{"failed", "failed"});
    CHECK(encoded.ok());
    CHECK(encoded->value.has_value());
    const auto* error = encoded->value->find("error");
    CHECK(error != nullptr);
    if (error != nullptr) {
        CHECK(error->find("code")->as_string() == "server_error");
    }
    auto decoded = decode_response_with_terminal(*encoded->value);
    CHECK(decoded.ok());
    CHECK(decoded->terminal.has_value());
    if (decoded->terminal.has_value()) {
        CHECK(decoded->terminal->category == "failed");
    }

    auto refusal_response = base_response("refusal");
    refusal_response.content.push_back(oxa::ir::RefusalBlock{"no"});
    auto refusal = encode_response_with_terminal(
        refusal_response, oxa::ir::Terminal{"refusal", "refusal"});
    CHECK(refusal.ok());
    CHECK(encoded_status(*refusal) == "failed");
    CHECK(refusal->value->find("error")->find("code")->as_string() == "refusal");
}

void encode_usage_validation_tests() {
    auto negative_total = base_response("end_turn");
    negative_total.usage.input_tokens = -1;
    CHECK(!encode_response_with_terminal(
               negative_total, oxa::ir::Terminal{"completed", "completed"})
               .ok());

    auto negative_detail = base_response("end_turn");
    negative_detail.usage.output_tokens_details = oxa::ir::OutputTokensDetails{-1};
    CHECK(!encode_response_with_terminal(
               negative_detail, oxa::ir::Terminal{"completed", "completed"})
               .ok());
}

const oxa::ir::MessageDelta* find_delta(const std::vector<oxa::ir::Event>& events) {
    for (const auto& event : events) {
        if (const auto* delta = std::get_if<oxa::ir::MessageDelta>(&event)) return delta;
    }
    return nullptr;
}

constexpr std::string_view kCreated =
    R"({"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}})";

void feed_refusal_lifecycle(oxa::openai::responses::StreamDecoder& decoder) {
    CHECK(decoder.feed(kCreated).ok());
    CHECK(decoder
              .feed(std::string_view(
                  R"({"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[]}})"))
              .ok());
    CHECK(decoder
              .feed(std::string_view(
                  R"({"type":"response.content_part.added","sequence_number":2,"output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"refusal","refusal":"no"}})"))
              .ok());
    CHECK(decoder
              .feed(std::string_view(
                  R"({"type":"response.content_part.done","sequence_number":3,"output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"refusal","refusal":"no"}})"))
              .ok());
    CHECK(decoder
              .feed(std::string_view(
                  R"({"type":"response.output_item.done","sequence_number":4,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"refusal","refusal":"no"}]}})"))
              .ok());
}

void stream_decoder_terminal_tests() {
    using oxa::openai::responses::Options;
    using oxa::openai::responses::StreamDecoder;
    constexpr std::string_view failed =
        R"({"type":"response.failed","sequence_number":1,"response":{"id":"r","object":"response","status":"failed","model":"m","output":[]}})";
    {
        Options opts;
        opts.terminal_facts = true;
        StreamDecoder decoder(opts);
        CHECK(decoder.feed(kCreated).ok());
        auto events = decoder.feed(failed);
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
        CHECK(decoder.feed(kCreated).ok());
        auto events = decoder.feed(failed);
        CHECK(events.ok());
        const auto* delta = find_delta(*events);
        CHECK(delta != nullptr);
        CHECK(!delta->terminal.has_value());
        CHECK(!decoder.terminal().has_value());
    }
}

void stream_decoder_status_consistency_tests() {
    using oxa::openai::responses::Options;
    using oxa::openai::responses::StreamDecoder;
    constexpr std::string_view mismatch =
        R"({"type":"response.failed","sequence_number":1,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[]}})";
    {
        StreamDecoder legacy;
        CHECK(legacy.feed(kCreated).ok());
        auto events = legacy.feed(mismatch);
        CHECK(events.ok());
        const auto* delta = find_delta(*events);
        CHECK(delta != nullptr);
        CHECK(delta->stop_reason == "end_turn");
        CHECK(legacy.losses().empty());
    }
    {
        Options opts;
        opts.terminal_facts = true;
        StreamDecoder decoder(opts);
        CHECK(decoder.feed(kCreated).ok());
        auto bad = decoder.feed(mismatch);
        CHECK(!bad.ok());
        CHECK(decoder.losses().empty());
        CHECK(!decoder.terminal().has_value());
        auto retry = decoder.feed(std::string_view(
            R"({"type":"response.completed","sequence_number":2,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[]}})"));
        CHECK(retry.ok());
        const auto* delta = find_delta(*retry);
        CHECK(delta != nullptr);
        CHECK(delta->terminal.has_value());
        if (delta->terminal.has_value()) {
            CHECK(delta->terminal->category == "completed");
        }
    }
    constexpr std::string_view queued_completed =
        R"({"type":"response.completed","sequence_number":1,"response":{"id":"r","object":"response","status":"queued","model":"m","output":[]}})";
    {
        Options opts;
        opts.terminal_facts = true;
        StreamDecoder decoder(opts);
        CHECK(decoder.feed(kCreated).ok());
        CHECK(!decoder.feed(queued_completed).ok());
        CHECK(decoder.losses().empty());
    }
    {
        StreamDecoder legacy;
        CHECK(legacy.feed(kCreated).ok());
        auto events = legacy.feed(queued_completed);
        CHECK(events.ok());
        const auto* delta = find_delta(*events);
        CHECK(delta != nullptr);
        CHECK(delta->stop_reason == "other");
        CHECK(!delta->terminal.has_value());
        CHECK(legacy.losses().size() == 1);
        if (legacy.losses().size() == 1) {
            CHECK(legacy.losses()[0].path == "response.status");
            CHECK(legacy.losses()[0].reason == oxa::ir::LOSS_UNMAPPED_VALUE);
        }
    }
}

void stream_decoder_refusal_tests() {
    using oxa::openai::responses::Options;
    using oxa::openai::responses::StreamDecoder;
    constexpr std::string_view completed_refusal =
        R"({"type":"response.completed","sequence_number":5,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"refusal","refusal":"no"}]}]}})";
    {
        Options opts;
        opts.terminal_facts = true;
        StreamDecoder decoder(opts);
        feed_refusal_lifecycle(decoder);
        auto events = decoder.feed(completed_refusal);
        CHECK(events.ok());
        const auto* delta = find_delta(*events);
        CHECK(delta != nullptr);
        CHECK(delta->stop_reason == "refusal");
        CHECK(delta->terminal.has_value());
        if (delta->terminal.has_value()) {
            CHECK(delta->terminal->category == "refusal");
            CHECK(delta->terminal->native.value_or("") == "refusal");
        }
        CHECK(decoder.losses().size() == 1);
    }
    {
        StreamDecoder decoder;
        feed_refusal_lifecycle(decoder);
        auto events = decoder.feed(completed_refusal);
        CHECK(events.ok());
        const auto* delta = find_delta(*events);
        CHECK(delta != nullptr);
        CHECK(delta->stop_reason == "end_turn");
        CHECK(!delta->terminal.has_value());
        CHECK(decoder.losses().size() == 1);
    }
    {
        Options opts;
        opts.terminal_facts = true;
        StreamDecoder decoder(opts);
        CHECK(decoder.feed(kCreated).ok());
        auto events = decoder.feed(completed_refusal);
        CHECK(events.ok());
        const auto* delta = find_delta(*events);
        CHECK(delta != nullptr);
        CHECK(delta->stop_reason == "refusal");
        CHECK(delta->terminal.has_value());
        if (delta->terminal.has_value()) {
            CHECK(delta->terminal->category == "refusal");
        }
    }
    {
        Options opts;
        opts.terminal_facts = true;
        StreamDecoder decoder(opts);
        feed_refusal_lifecycle(decoder);
        auto events = decoder.feed(std::string_view(
            R"({"type":"response.failed","sequence_number":5,"response":{"id":"r","object":"response","status":"failed","model":"m","output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"refusal","refusal":"no"}]}]}})"));
        CHECK(events.ok());
        const auto* delta = find_delta(*events);
        CHECK(delta != nullptr);
        CHECK(delta->stop_reason == "refusal");
        CHECK(delta->terminal.has_value());
        if (delta->terminal.has_value()) {
            CHECK(delta->terminal->category == "refusal");
        }
    }
    {
        Options opts;
        opts.terminal_facts = true;
        StreamDecoder decoder(opts);
        feed_refusal_lifecycle(decoder);
        auto events = decoder.feed(std::string_view(
            R"({"type":"response.failed","sequence_number":5,"response":{"id":"r","object":"response","status":"failed","model":"m","output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"refusal","refusal":"no"}]}],"error":{"code":"server_error","message":"down"}}})"));
        CHECK(events.ok());
        const auto* delta = find_delta(*events);
        CHECK(delta != nullptr);
        CHECK(delta->stop_reason == "other");
        CHECK(delta->terminal.has_value());
        if (delta->terminal.has_value()) {
            CHECK(delta->terminal->category == "failed");
        }
    }
}

void stream_decoder_usage_retry_tests() {
    using oxa::openai::responses::Options;
    using oxa::openai::responses::StreamDecoder;
    Options opts;
    opts.terminal_facts = true;
    StreamDecoder decoder(opts);
    CHECK(decoder.feed(kCreated).ok());
    auto bad = decoder.feed(std::string_view(
        R"({"type":"response.completed","sequence_number":1,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"refusal","refusal":"no"}]}],"usage":{"input_tokens":-1,"output_tokens":0}}})"));
    CHECK(!bad.ok());
    CHECK(decoder.losses().empty());
    CHECK(!decoder.terminal().has_value());
    auto retry = decoder.feed(std::string_view(
        R"({"type":"response.completed","sequence_number":2,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[]}})"));
    CHECK(retry.ok());
    const auto* delta = find_delta(*retry);
    CHECK(delta != nullptr);
    CHECK(delta->stop_reason == "end_turn");
    CHECK(delta->terminal.has_value());
    if (delta->terminal.has_value()) {
        CHECK(delta->terminal->category == "completed");
    }
}

}  // namespace

int main() {
    terminal_table_tests();
    refusal_priority_tests();
    unknown_status_tests();
    string_overload_tests();
    encode_terminal_table_tests();
    encode_requires_action_tests();
    encode_failed_refusal_roundtrip_tests();
    encode_usage_validation_tests();
    stream_decoder_terminal_tests();
    stream_decoder_status_consistency_tests();
    stream_decoder_refusal_tests();
    stream_decoder_usage_retry_tests();
    std::printf("test_terminal_responses: all checks passed\n");
    return 0;
}
