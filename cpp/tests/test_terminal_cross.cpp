// Cross-face terminal integration tests: real decoders feed another face's
// encoders through IR events (spec/21, spec/22).

#include "oxa/anthropic/messages.hpp"
#include "oxa/google/interactions.hpp"
#include "oxa/openai/chatcompletions.hpp"
#include "oxa/openai/responses.hpp"
#include "test_util.hpp"

#include <cstdio>
#include <initializer_list>
#include <optional>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

namespace {

oxa::StatusOr<std::vector<oxa::ir::Event>> feed_all(
    oxa::google::interactions::StreamDecoder& decoder,
    std::initializer_list<std::string_view> wires) {
    std::vector<oxa::ir::Event> events;
    for (std::string_view wire : wires) {
        auto parsed = oxa::json::parse(wire);
        if (!parsed.ok()) return parsed.status();
        auto result = decoder.feed(*parsed);
        if (!result.ok()) return result.status();
        for (auto& event : *result) events.push_back(std::move(event));
    }
    return events;
}

oxa::StatusOr<std::vector<oxa::ir::Event>> feed_all(
    oxa::openai::responses::StreamDecoder& decoder,
    std::initializer_list<std::string_view> wires) {
    std::vector<oxa::ir::Event> events;
    for (std::string_view wire : wires) {
        auto result = decoder.feed(wire);
        if (!result.ok()) return result.status();
        for (auto& event : *result) events.push_back(std::move(event));
    }
    return events;
}

template <typename Encoder>
oxa::StatusOr<std::vector<oxa::json::Value>> apply_events(
    Encoder& encoder, const std::vector<oxa::ir::Event>& events,
    std::vector<oxa::ir::Loss>& losses) {
    std::vector<oxa::json::Value> chunks;
    for (const auto& event : events) {
        auto result = encoder.apply(event);
        if (!result.ok()) return result.status();
        for (auto& chunk : result->value) chunks.push_back(std::move(chunk));
        for (auto& loss : result->losses) losses.push_back(std::move(loss));
    }
    return chunks;
}

template <typename Encoder>
void apply_ok(Encoder& encoder, const oxa::ir::Event& event) {
    auto result = encoder.apply(event);
    CHECK_MSG(result.ok(), std::string(result.status().message()));
}

bool has_type(const std::vector<oxa::json::Value>& chunks, std::string_view type) {
    for (const auto& chunk : chunks) {
        const auto* value = chunk.find("type");
        if (value != nullptr && value->is_string() && value->as_string() == type) {
            return true;
        }
    }
    return false;
}

bool has_event_type(const std::vector<oxa::json::Value>& events,
                    std::string_view type) {
    for (const auto& event : events) {
        const auto* value = event.find("event_type");
        if (value != nullptr && value->is_string() && value->as_string() == type) {
            return true;
        }
    }
    return false;
}

bool has_loss(const std::vector<oxa::ir::Loss>& losses, std::string_view path) {
    for (const auto& loss : losses) {
        if (loss.path == path) return true;
    }
    return false;
}

constexpr std::string_view kInteractionCreated =
    R"({"event_type":"interaction.created","interaction":{"id":"r","model":"m","status":"in_progress","object":"interaction"}})";
constexpr std::string_view kInteractionTextStart =
    R"({"event_type":"step.start","index":0,"step":{"type":"model_output"}})";
constexpr std::string_view kInteractionTextDelta =
    R"({"event_type":"step.delta","index":0,"delta":{"type":"text","text":"hi"}})";
constexpr std::string_view kInteractionTextStop =
    R"({"event_type":"step.stop","index":0})";

void interactions_failed_stream_to_responses() {
    using oxa::google::interactions::Options;
    Options decoder_opts;
    decoder_opts.terminal_facts = true;
    oxa::google::interactions::StreamDecoder decoder(decoder_opts);
    auto events = feed_all(decoder, {kInteractionCreated, kInteractionTextStart,
                                     kInteractionTextDelta, kInteractionTextStop,
                                     R"({"event_type":"interaction.completed","interaction":{"status":"failed"}})"});
    CHECK(events.ok());
    oxa::openai::responses::Options encoder_opts;
    encoder_opts.terminal_facts = true;
    oxa::openai::responses::StreamEncoder encoder(encoder_opts);
    std::vector<oxa::ir::Loss> losses;
    auto chunks = apply_events(encoder, *events, losses);
    CHECK(chunks.ok());
    CHECK(has_type(*chunks, "response.output_text.delta"));
    CHECK(has_type(*chunks, "response.failed"));
    bool found_failed = false;
    for (const auto& chunk : *chunks) {
        if (chunk.find("type") != nullptr &&
            chunk.find("type")->as_string() == "response.failed") {
            found_failed = true;
            CHECK(chunk.find("response")->find("status")->as_string() == "failed");
        }
    }
    CHECK(found_failed);
}

void interactions_cancelled_stream_to_responses() {
    using oxa::google::interactions::Options;
    Options decoder_opts;
    decoder_opts.terminal_facts = true;
    oxa::google::interactions::StreamDecoder decoder(decoder_opts);
    auto events = feed_all(decoder, {kInteractionCreated, kInteractionTextStart,
                                     kInteractionTextDelta, kInteractionTextStop,
                                     R"({"event_type":"interaction.completed","interaction":{"status":"cancelled"}})"});
    CHECK(events.ok());
    oxa::openai::responses::Options encoder_opts;
    encoder_opts.terminal_facts = true;
    oxa::openai::responses::StreamEncoder encoder(encoder_opts);
    std::vector<oxa::ir::Loss> losses;
    auto chunks = apply_events(encoder, *events, losses);
    CHECK(chunks.ok());
    CHECK(has_type(*chunks, "response.output_text.delta"));
    CHECK(!has_type(*chunks, "response.failed"));
    CHECK(!has_type(*chunks, "response.completed"));
    CHECK(has_loss(losses, "response.status"));
}

void responses_refusal_stream_to_interactions() {
    oxa::openai::responses::Options decoder_opts;
    decoder_opts.terminal_facts = true;
    oxa::openai::responses::StreamDecoder decoder(decoder_opts);
    auto events = feed_all(decoder,
                           {R"({"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}})",
                            R"({"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[]}})",
                            R"({"type":"response.content_part.added","sequence_number":2,"output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"refusal","refusal":"no"}})",
                            R"({"type":"response.content_part.done","sequence_number":3,"output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"refusal","refusal":"no"}})",
                            R"({"type":"response.output_item.done","sequence_number":4,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"refusal","refusal":"no"}]}})",
                            R"({"type":"response.completed","sequence_number":5,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"refusal","refusal":"no"}]}]}})"});
    CHECK(events.ok());
    oxa::google::interactions::Options encoder_opts;
    encoder_opts.terminal_facts = true;
    oxa::google::interactions::StreamEncoder encoder(encoder_opts);
    std::vector<oxa::ir::Loss> losses;
    auto chunks = apply_events(encoder, *events, losses);
    CHECK(chunks.ok());
    CHECK(!has_event_type(*chunks, "interaction.completed"));
    CHECK(has_loss(losses, "response.status"));
}

void interactions_failed_nonstream_to_responses() {
    auto wire = oxa::json::parse(
        R"({"id":"r","model":"m","status":"failed","steps":[{"type":"model_output","content":[{"type":"text","text":"hi"}]}]})");
    CHECK(wire.ok());
    auto decoded = oxa::google::interactions::decode_response_with_terminal(*wire);
    CHECK(decoded.ok());
    CHECK(decoded->terminal.has_value());
    auto encoded = oxa::openai::responses::encode_response_with_terminal(
        decoded->value, *decoded->terminal);
    CHECK(encoded.ok());
    CHECK(encoded->value.has_value());
    if (encoded->value.has_value()) {
        CHECK(encoded->value->find("status")->as_string() == "failed");
        const auto* output = encoded->value->find("output");
        CHECK(output != nullptr && output->is_array() && !output->as_array().empty());
    }
}

void responses_failed_to_interactions() {
    auto wire = oxa::json::parse(
        R"({"id":"r","object":"response","status":"failed","model":"m","output":[{"type":"message","id":"m1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"hi"}]}]})");
    CHECK(wire.ok());
    auto decoded = oxa::openai::responses::decode_response_with_terminal(*wire);
    CHECK(decoded.ok());
    CHECK(decoded->terminal.has_value());
    auto encoded = oxa::google::interactions::encode_response_with_terminal(
        decoded->value, *decoded->terminal);
    CHECK(encoded.ok());
    CHECK(encoded->value.has_value());
    if (encoded->value.has_value()) {
        CHECK(encoded->value->find("status")->as_string() == "failed");
    }
}

void interactions_budget_exceeded_to_chat() {
    auto wire = oxa::json::parse(R"({"id":"r","model":"m","status":"budget_exceeded"})");
    CHECK(wire.ok());
    auto decoded = oxa::google::interactions::decode_response_with_terminal(*wire);
    CHECK(decoded.ok());
    CHECK(decoded->terminal.has_value());
    auto encoded = oxa::openai::chatcompletions::encode_response_with_terminal(
        decoded->value, *decoded->terminal);
    CHECK(encoded.ok());
    CHECK(!encoded->value.has_value());
    CHECK(encoded->losses.size() == 1);
    if (encoded->losses.size() == 1) {
        CHECK(encoded->losses[0].path == "response.status");
    }
}

void responses_tool_call_to_interactions() {
    auto wire = oxa::json::parse(
        R"({"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"function_call","call_id":"c","name":"weather","arguments":"{\"city\":\"Paris\"}"}]})");
    CHECK(wire.ok());
    auto decoded = oxa::openai::responses::decode_response_with_terminal(*wire);
    CHECK(decoded.ok());
    CHECK(decoded->terminal.has_value());
    if (!decoded->terminal.has_value()) return;
    CHECK(decoded->terminal->category == "requires_action");
    auto encoded = oxa::google::interactions::encode_response_with_terminal(
        decoded->value, *decoded->terminal);
    CHECK(encoded.ok());
    CHECK(encoded->value.has_value());
    if (encoded->value.has_value()) {
        CHECK(encoded->value->find("status")->as_string() == "requires_action");
        const auto* steps = encoded->value->find("steps");
        CHECK(steps != nullptr && steps->is_array() && !steps->as_array().empty());
        if (steps != nullptr && steps->is_array() && !steps->as_array().empty()) {
            CHECK(steps->as_array()[0].find("type")->as_string() == "function_call");
        }
    }
}

void responses_refusal_to_interactions() {
    auto wire = oxa::json::parse(
        R"({"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","id":"m1","role":"assistant","status":"completed","content":[{"type":"refusal","refusal":"no"}]}]})");
    CHECK(wire.ok());
    auto decoded = oxa::openai::responses::decode_response_with_terminal(*wire);
    CHECK(decoded.ok());
    CHECK(decoded->terminal.has_value());
    auto encoded = oxa::google::interactions::encode_response_with_terminal(
        decoded->value, *decoded->terminal);
    CHECK(encoded.ok());
    CHECK(!encoded->value.has_value());
    CHECK(encoded->losses.size() == 1);
}

void responses_incomplete_same_face() {
    auto wire = oxa::json::parse(
        R"({"id":"r","object":"response","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"model":"m","output":[]})");
    CHECK(wire.ok());
    auto decoded = oxa::openai::responses::decode_response_with_terminal(*wire);
    CHECK(decoded.ok());
    CHECK(decoded->terminal.has_value());
    auto encoded = oxa::openai::responses::encode_response_with_terminal(
        decoded->value, *decoded->terminal);
    CHECK(encoded.ok());
    CHECK(encoded->value.has_value());
    if (encoded->value.has_value()) {
        CHECK(encoded->value->find("status")->as_string() == "incomplete");
        CHECK(encoded->value->find("incomplete_details")->find("reason")->as_string() ==
              "max_output_tokens");
    }
}

void interactions_unknown_status() {
    auto wire = oxa::json::parse(R"({"id":"r","model":"m","status":"future"})");
    CHECK(wire.ok());
    auto decoded = oxa::google::interactions::decode_response_with_terminal(*wire);
    CHECK(decoded.ok());
    CHECK(!decoded->terminal.has_value());
    CHECK(decoded->value.stop_reason == "other");
    CHECK(decoded->losses.size() == 1);
}

void terminal_error_retry() {
    {
        oxa::openai::chatcompletions::Options opts;
        opts.terminal_facts = true;
        oxa::openai::chatcompletions::StreamEncoder encoder(opts);
        apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
        CHECK(!encoder
                   .apply(oxa::ir::MessageDelta{
                       "tool_use", std::nullopt, oxa::ir::Usage{},
                       oxa::ir::Terminal{"requires_action", "requires_action"}})
                   .ok());
        apply_ok(encoder, oxa::ir::MessageDelta{
                             "end_turn", std::nullopt, oxa::ir::Usage{},
                             oxa::ir::Terminal{"completed", "completed"}});
        apply_ok(encoder, oxa::ir::MessageDone{});
    }
    {
        oxa::anthropic::messages::Options opts;
        opts.terminal_facts = true;
        oxa::anthropic::messages::StreamEncoder encoder(opts);
        apply_ok(encoder, oxa::ir::MessageStart{"r", "m"});
        CHECK(!encoder
                   .apply(oxa::ir::MessageDelta{
                       "tool_use", std::nullopt, oxa::ir::Usage{},
                       oxa::ir::Terminal{"requires_action", "requires_action"}})
                   .ok());
        apply_ok(encoder, oxa::ir::MessageDelta{
                             "end_turn", std::nullopt, oxa::ir::Usage{},
                             oxa::ir::Terminal{"completed", "completed"}});
        apply_ok(encoder, oxa::ir::MessageDone{});
    }
}

void interactions_early_eof() {
    oxa::google::interactions::Options opts;
    opts.terminal_facts = true;
    oxa::google::interactions::StreamDecoder decoder(opts);
    auto created = oxa::json::parse(kInteractionCreated);
    CHECK(created.ok());
    CHECK(decoder.feed(*created).ok());
    CHECK(!decoder.flush().ok());
}

}  // namespace

int main() {
    interactions_failed_stream_to_responses();
    interactions_cancelled_stream_to_responses();
    responses_refusal_stream_to_interactions();
    interactions_failed_nonstream_to_responses();
    responses_failed_to_interactions();
    interactions_budget_exceeded_to_chat();
    responses_tool_call_to_interactions();
    responses_refusal_to_interactions();
    responses_incomplete_same_face();
    interactions_unknown_status();
    terminal_error_retry();
    interactions_early_eof();
    std::printf("test_terminal_cross: all checks passed\n");
    return 0;
}
