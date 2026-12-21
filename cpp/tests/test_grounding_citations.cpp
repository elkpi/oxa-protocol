// Shared grounding web-citation fixture (P2a).

#include "oxa/google/gemini.hpp"
#include "oxa/openai/responses.hpp"
#include "oxa/vectest.hpp"
#include "test_util.hpp"

#include <algorithm>
#include <cstdint>
#include <filesystem>
#include <fstream>
#include <iterator>
#include <optional>
#include <string>
#include <string_view>
#include <tuple>
#include <utility>
#include <vector>

using namespace oxa;
using namespace oxa::ir;

namespace {

std::string read_file(const std::filesystem::path& path) {
    std::ifstream in(path, std::ios::binary);
    CHECK_MSG(in.good(), "cannot open " + path.string());
    return std::string((std::istreambuf_iterator<char>(in)), std::istreambuf_iterator<char>());
}

json::Value parse_json(std::string_view text) {
    auto parsed = json::parse(text);
    CHECK_MSG(parsed.ok(), std::string(parsed.status().message()));
    return std::move(*parsed);
}

std::vector<Loss> losses_from_json(const json::Value& value) {
    std::vector<Loss> losses;
    CHECK(value.is_array());
    for (const auto& item : value.as_array()) {
        std::string detail;
        if (const auto* d = item.find("detail"); d != nullptr && d->is_string()) {
            detail = d->as_string();
        }
        losses.push_back(Loss{item.find("path")->as_string(), item.find("field")->as_string(),
                              item.find("reason")->as_string(), std::move(detail)});
    }
    return losses;
}

std::vector<std::string> loss_keys(std::vector<Loss> losses) {
    std::vector<std::string> keys;
    keys.reserve(losses.size());
    for (const auto& loss : losses) {
        keys.push_back(loss.path + '\0' + loss.field + '\0' + loss.reason + '\0' + loss.detail);
    }
    std::sort(keys.begin(), keys.end());
    return keys;
}

void check_losses(const std::vector<Loss>& actual, const std::vector<Loss>& expected,
                  const std::string& label) {
    const auto wanted = loss_keys(expected);
    const auto got = loss_keys(actual);
    if (got != wanted) {
        std::string detail = label + " losses differ";
        for (const auto& key : got) detail += "\n got: " + key;
        for (const auto& key : wanted) detail += "\n want: " + key;
        CHECK_MSG(false, detail);
    }
}

void check_losses(const std::vector<Loss>& actual, const json::Value& expected,
                  const std::string& label) {
    check_losses(actual, losses_from_json(expected), label);
}

std::vector<Loss> optional_losses(const json::Value& tc, const char* key) {
    if (const auto* value = tc.find(key); value != nullptr) return losses_from_json(*value);
    return {};
}

json::Value citations_json(const std::vector<WebCitation>& citations) {
    json::Value out = json::Value::array();
    for (const auto& citation : citations) {
        json::Value item = json::Value::object();
        item.set("block_index", json::Value::integer(citation.block_index));
        item.set("url", json::Value::string(citation.url));
        item.set("title", json::Value::string(citation.title));
        item.set("start_index", json::Value::integer(citation.start_index));
        item.set("end_index", json::Value::integer(citation.end_index));
        out.push_back(std::move(item));
    }
    return out;
}

void check_nonstream(const json::Value& cases) {
    for (const auto& tc : cases.as_array()) {
        const std::string name = tc.find("name")->as_string();
        const auto& wire_value = *tc.find("gemini_response");
        const auto raw = json::serialize(wire_value);
        const auto& expected_ir = *tc.find("expected_ir");
        const auto& expected_citations = *tc.find("expected_citations");
        const auto& expected_losses = *tc.find("expected_losses");
        const auto& default_losses = *tc.find("default_losses");
        const auto& responses_output = *tc.find("responses_output");
        const auto expected_encode_losses = optional_losses(tc, "responses_encode_losses");

        auto explicit_result = google::gemini::decode_response_with_citations(wire_value);
        CHECK_MSG(explicit_result.ok(),
                  name + ": " + std::string(explicit_result.status().message()));
        auto ir_cmp = vectest::compare_json(expected_ir, dump_response(explicit_result->value));
        CHECK_MSG(ir_cmp.ok(), name + ": IR " + std::string(ir_cmp.message()));
        auto cit_cmp = vectest::compare_json(expected_citations,
                                             citations_json(explicit_result->citations));
        CHECK_MSG(cit_cmp.ok(), name + ": citations " + std::string(cit_cmp.message()));
        check_losses(explicit_result->losses, expected_losses, name + " explicit decode");

        auto json_result = google::gemini::decode_response_with_citations(raw);
        CHECK_MSG(json_result.ok(),
                  name + ": " + std::string(json_result.status().message()));
        CHECK(json_result->citations.size() == explicit_result->citations.size());
        for (std::size_t i = 0; i < json_result->citations.size(); ++i) {
            const auto& a = json_result->citations[i];
            const auto& b = explicit_result->citations[i];
            CHECK(a.block_index == b.block_index && a.url == b.url && a.title == b.title &&
                  a.start_index == b.start_index && a.end_index == b.end_index);
        }
        check_losses(json_result->losses, expected_losses, name + " JSON decode");

        auto default_result = google::gemini::decode_response(wire_value);
        CHECK_MSG(default_result.ok(),
                  name + ": " + std::string(default_result.status().message()));
        auto default_cmp =
            vectest::compare_json(expected_ir, dump_response(default_result->value));
        CHECK_MSG(default_cmp.ok(), name + ": default IR " + std::string(default_cmp.message()));
        check_losses(default_result->losses, default_losses, name + " default decode");

        auto encoded = openai::responses::encode_response_with_citations(
            explicit_result->value, explicit_result->citations);
        CHECK_MSG(encoded.ok(), name + ": " + std::string(encoded.status().message()));
        check_losses(encoded->losses, expected_encode_losses, name + " responses encode");
        auto out_cmp = vectest::compare_json(responses_output, encoded->value);
        CHECK_MSG(out_cmp.ok(), name + ": responses output " + std::string(out_cmp.message()));

        auto plain = openai::responses::encode_response(explicit_result->value);
        CHECK_MSG(plain.ok(), name + ": " + std::string(plain.status().message()));
        check_losses(plain->losses, expected_encode_losses, name + " default encode");
        CHECK(json::serialize(plain->value).find("url_citation") == std::string::npos);
    }
}

void check_stream(const json::Value& cases) {
    for (const auto& tc : cases.as_array()) {
        const std::string name = tc.find("name")->as_string();
        const auto& chunks = tc.find("chunks")->as_array();
        const auto& expected_events = *tc.find("expected_events");
        const auto& expected_citations = *tc.find("expected_citations");
        const auto& expected_losses = *tc.find("expected_losses");
        const auto& default_losses = *tc.find("default_losses");
        const auto& responses_stream_losses = *tc.find("responses_stream_losses");

        const auto decode = [&](bool citations) {
            google::gemini::Options opts;
            opts.citations = citations;
            google::gemini::StreamDecoder decoder(opts);
            std::vector<Event> events;
            std::vector<WebCitation> found;
            for (const auto& chunk : chunks) {
                auto emitted = decoder.feed(chunk);
                CHECK_MSG(emitted.ok(), name + ": " + std::string(emitted.status().message()));
                for (auto& event : *emitted) {
                    if (const auto* delta = std::get_if<MessageDelta>(&event);
                        delta != nullptr && !delta->citations.empty()) {
                        found = delta->citations;
                    }
                    events.push_back(std::move(event));
                }
            }
            return std::make_tuple(std::move(events), std::move(found), decoder.losses());
        };

        auto [events, citations, losses] = decode(true);
        auto events_json = dump_event_stream(events);
        auto events_cmp = vectest::compare_json(expected_events, *events_json.find("events"));
        CHECK_MSG(events_cmp.ok(), name + ": events " + std::string(events_cmp.message()));
        auto cit_cmp = vectest::compare_json(expected_citations, citations_json(citations));
        CHECK_MSG(cit_cmp.ok(), name + ": citations " + std::string(cit_cmp.message()));
        check_losses(losses, expected_losses, name + " stream decode");

        auto [default_events, ignored_citations, default_stream_losses] = decode(false);
        (void)ignored_citations;
        auto default_events_json = dump_event_stream(default_events);
        auto default_events_cmp =
            vectest::compare_json(expected_events, *default_events_json.find("events"));
        CHECK_MSG(default_events_cmp.ok(),
                  name + ": default events " + std::string(default_events_cmp.message()));
        check_losses(default_stream_losses, default_losses, name + " default stream decode");

        openai::responses::Options opts;
        opts.citations = true;
        openai::responses::StreamEncoder encoder(opts);
        std::vector<Loss> encoded_losses;
        for (const auto& event : events) {
            auto applied = encoder.apply(event);
            CHECK_MSG(applied.ok(), name + ": " + std::string(applied.status().message()));
            encoded_losses.insert(encoded_losses.end(), applied->losses.begin(),
                                  applied->losses.end());
        }
        check_losses(encoded_losses, responses_stream_losses, name + " responses stream encode");
    }
}

void malformed_companion_tests() {
    const auto wire = parse_json(R"({"candidates":[{"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP"}]})");
    auto decoded = google::gemini::decode_response_with_citations(wire);
    CHECK(decoded.ok());
    CHECK(decoded->citations.empty());

    WebCitation out_of_range{0, "https://example.test/x", "", 0, 6};
    auto rejected =
        openai::responses::encode_response_with_citations(decoded->value, {out_of_range});
    CHECK(!rejected.ok());

    const auto bad_metadata = parse_json(
        R"({"candidates":[{"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP","groundingMetadata":"invalid"}]})");
    auto bad = google::gemini::decode_response_with_citations(bad_metadata);
    CHECK(!bad.ok());

    const auto bad_field_type = parse_json(
        R"({"candidates":[{"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP","finishMessage":5}]})");
    CHECK(!google::gemini::decode_response(bad_field_type).ok());

    const std::string bad_candidate_fields[] = {
        R"({"responseId":"r","modelVersion":"m","candidates":[{"index":"0","content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP"}]})",
        R"({"responseId":"r","modelVersion":"m","candidates":[{"index":9223372036854775808,"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP"}]})",
        R"({"responseId":"r","modelVersion":"m","candidates":[{"finishMessage":5,"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP"}]})",
        R"({"responseId":"r","modelVersion":"m","candidates":[{"continuationToken":[],"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP"}]})",
        R"({"responseId":"r","modelVersion":"m","candidates":[{"avgLogprobs":"x","content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP"}]})",
        R"({"responseId":"r","modelVersion":"m","candidates":[{"avgLogprobs":1e400,"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP"}]})",
        R"({"responseId":"r","modelVersion":"m","candidates":[{"tokenCount":1.5,"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP"}]})",
        R"({"responseId":"r","modelVersion":"m","candidates":[{"tokenCount":9223372036854775808,"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP"}]})",
    };
    for (const auto& raw : bad_candidate_fields) {
        CHECK(!google::gemini::decode_response(raw).ok());
        google::gemini::StreamDecoder decoder;
        CHECK(!decoder.feed(raw).ok());
        auto retried = decoder.feed(
            R"({"responseId":"r","modelVersion":"m","candidates":[{"index":0,"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP","finishMessage":null}]})");
        CHECK(retried.ok());
        if (retried.ok()) CHECK(decoder.losses().empty());
    }
    const auto null_candidate_fields = parse_json(
        R"({"candidates":[{"index":null,"content":{"parts":[{"text":"Hello"}]},"finishReason":"STOP","finishMessage":null,"continuationToken":null,"avgLogprobs":null,"tokenCount":null}]})");
    auto null_decoded = google::gemini::decode_response(null_candidate_fields);
    CHECK(null_decoded.ok());
    if (null_decoded.ok()) CHECK(null_decoded->losses.empty());

    ir::Response tool_response;
    tool_response.id = "r";
    tool_response.model = "m";
    tool_response.content.push_back(ir::Block{ir::ToolUseBlock("t", "f", "{}")});
    tool_response.stop_reason = std::string(ir::STOP_TOOL_USE);
    auto non_text = openai::responses::encode_response_with_citations(
        tool_response, {WebCitation{0, "https://example.test/u", "", 0, 1}});
    CHECK(!non_text.ok());

    openai::responses::Options stream_opts;
    stream_opts.citations = true;
    openai::responses::StreamEncoder encoder(stream_opts);
    CHECK(encoder.apply(ir::Event{ir::MessageStart{"r", "m"}}).ok());
    CHECK(encoder.apply(ir::Event{ir::ContentBlockStart{0, ir::Block{ir::TextBlock{"Hi"}}}}).ok());
    CHECK(encoder.apply(ir::Event{ir::ContentBlockDelta{0, ir::Delta{ir::TextDelta{"Hi"}}}}).ok());
    CHECK(encoder.apply(ir::Event{ir::ContentBlockStop{0}}).ok());
    auto rejected_delta = encoder.apply(ir::Event{ir::MessageDelta{
        "end_turn", std::nullopt, ir::Usage{}, std::nullopt,
        {WebCitation{0, "", "", 0, 1}}}});
    CHECK(!rejected_delta.ok());
    auto retried = encoder.apply(ir::Event{ir::MessageDelta{
        "end_turn", std::nullopt, ir::Usage{}, std::nullopt,
        {WebCitation{0, "u", "", 0, 1}, WebCitation{0, "v", "", 0, 1}}}});
    CHECK(retried.ok());
    if (retried.ok()) {
        CHECK(retried->losses.size() == 2);
        if (retried->losses.size() == 2) {
            CHECK(retried->losses[0].path == "events[4].delta.citations[0]");
            CHECK(retried->losses[1].path == "events[4].delta.citations[1]");
        }
    }
    CHECK(encoder.apply(ir::Event{ir::MessageDone{}}).ok());
}

}  // namespace

int main() {
    const auto root = vectest::find_repo_root();
    CHECK(root.has_value());
    const auto fixture =
        parse_json(read_file(*root / "testdata" / "grounding-citations" / "cases.json"));
    check_nonstream(*fixture.find("nonstream_cases"));
    check_stream(*fixture.find("stream_cases"));
    malformed_companion_tests();
    std::printf("test_grounding_citations: all checks passed\n");
    return 0;
}
