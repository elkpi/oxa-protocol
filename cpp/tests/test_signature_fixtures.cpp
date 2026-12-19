// Shared P1b fixtures: checked request cases and the signed Gemini tool loop
// (testdata/signature-origin/*.json).

#include "oxa/anthropic/messages.hpp"
#include "oxa/google/gemini.hpp"
#include "oxa/google/interactions.hpp"
#include "oxa/openai/chatcompletions.hpp"
#include "oxa/vectest.hpp"
#include "test_util.hpp"

#include <cstdint>
#include <cstdio>
#include <filesystem>
#include <fstream>
#include <iterator>
#include <optional>
#include <string>
#include <string_view>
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

void set_signature_options(ir::SignatureOptions& signatures, const std::optional<std::string>& origin) {
    if (origin.has_value()) {
        signatures.expected_origin = *origin;
    } else {
        signatures.bindings = std::vector<SignatureBinding>{};
    }
}

std::vector<Loss> losses_from_json(const json::Value& value) {
    std::vector<Loss> losses;
    CHECK(value.is_array());
    for (const auto& item : value.as_array()) {
        losses.push_back(Loss{item.find("path")->as_string(), item.find("field")->as_string(),
                              item.find("reason")->as_string(), item.find("detail")->as_string()});
    }
    return losses;
}

void request_cases_tests(const std::filesystem::path& root) {
    const auto text = read_file(root / "testdata" / "signature-origin" / "request-cases.json");
    const auto cases = parse_json(text);
    CHECK(cases.is_object());
    CHECK(cases.as_object().size() == 6);
    for (const auto& [name, case_value] : cases.as_object()) {
        const auto first = name.find('.');
        const auto second = name.find('.', first + 1);
        CHECK(first != std::string::npos && second != std::string::npos);
        const std::string face = name.substr(0, first);
        const std::string short_name = name.substr(second + 1);
        const auto vector_text =
            read_file(root / "vectors" / face / "nonstream" / (short_name + ".json"));
        const auto vector_value = parse_json(vector_text);
        const auto* tags = vector_value.find("tags");
        CHECK(tags != nullptr && tags->is_array());
        bool tagged = false;
        for (const auto& tag : tags->as_array()) {
            if (tag.is_string() && tag.as_string() == "signature-origin") tagged = true;
        }
        CHECK(tagged);
        auto request_res = load_request(*vector_value.find("input"));
        CHECK_MSG(request_res.ok(), name + ": " + std::string(request_res.status().message()));
        const Request& request = *request_res;

        std::optional<std::string> origin;
        if (const auto* origin_value = case_value.find("origin");
            origin_value != nullptr && origin_value->is_string()) {
            origin = origin_value->as_string();
        }
        Conversion<json::Value> conversion;
        if (face == "gemini") {
            google::gemini::Options opts;
            set_signature_options(opts.signatures, origin);
            auto res = google::gemini::encode_request(request, opts);
            CHECK_MSG(res.ok(), name + ": " + std::string(res.status().message()));
            conversion = std::move(*res);
        } else if (face == "chatcompletions") {
            openai::chatcompletions::Options opts;
            opts.gemini_compat_output = true;
            set_signature_options(opts.signatures, origin);
            auto res = openai::chatcompletions::encode_request(request, opts);
            CHECK_MSG(res.ok(), name + ": " + std::string(res.status().message()));
            conversion = std::move(*res);
        } else if (face == "anthropic") {
            anthropic::messages::Options opts;
            set_signature_options(opts.signatures, origin);
            auto res = anthropic::messages::encode_request(request, opts);
            CHECK_MSG(res.ok(), name + ": " + std::string(res.status().message()));
            conversion = std::move(*res);
        } else if (face == "interactions") {
            google::interactions::Options opts;
            set_signature_options(opts.signatures, origin);
            auto res = google::interactions::encode_request(request, opts);
            CHECK_MSG(res.ok(), name + ": " + std::string(res.status().message()));
            conversion = std::move(*res);
        } else {
            CHECK_MSG(false, "unexpected face: " + face);
        }

        auto cmp = vectest::compare_json(*case_value.find("expected_output"), conversion.value);
        CHECK_MSG(cmp.ok(), name + ": " + std::string(cmp.message()));
        auto loss_cmp = vectest::compare_losses(losses_from_json(*case_value.find("expected_losses")),
                                                conversion.losses);
        CHECK_MSG(loss_cmp.ok(), name + ": " + std::string(loss_cmp.message()));
        for (const auto& loss : conversion.losses) {
            CHECK(loss.detail.find("SIG_") == std::string::npos);
        }
    }
}

void tool_loop_tests(const std::filesystem::path& root) {
    const auto text =
        read_file(root / "testdata" / "signature-origin" / "gemini-chat-tool-loop.json");
    const auto document = parse_json(text);
    const auto* response_value = document.find("gemini_response");
    CHECK(response_value != nullptr);
    auto decoded = google::gemini::decode_response_with_signature_bindings(*response_value);
    CHECK_MSG(decoded.ok(), std::string(decoded.status().message()));
    CHECK(decoded->losses.empty());
    CHECK(decoded->bindings.size() == 1);
    CHECK(decoded->bindings[0].origin == SIGNATURE_ORIGIN_GENERATE_CONTENT);
    auto legacy = google::gemini::decode_response(*response_value);
    CHECK(legacy.ok());
    auto cmp = vectest::compare_json(dump_response(legacy->value), dump_response(decoded->value));
    CHECK_MSG(cmp.ok(), std::string(cmp.message()));
    const std::string ir_json = json::serialize(dump_response(decoded->value));
    CHECK(ir_json.find("bindings") == std::string::npos);
    CHECK(ir_json.find("signatureFingerprint") == std::string::npos);
    CHECK(ir_json.find("callFingerprint") == std::string::npos);
    CHECK(decoded->value.content.size() == 1);
    const auto* decoded_tool = std::get_if<ToolUseBlock>(&decoded->value.content[0]);
    CHECK(decoded_tool != nullptr);
    CHECK(decoded->bindings[0].call_fingerprint ==
          call_fingerprint("weather", "{\"city\": \"Paris\", \"unit\":\"c\"}"));
    CHECK(decoded->bindings[0].matches(response_signature_ref(0), decoded->value.content[0]));

    const auto* fragments_value = document.find("fragments");
    CHECK(fragments_value != nullptr && fragments_value->is_array());
    std::vector<std::string> fragments;
    for (const auto& fragment : fragments_value->as_array()) {
        fragments.push_back(fragment.as_string());
    }
    const auto* user_block_value = document.find("user_block");
    const auto* tool_result_value = document.find("tool_result");
    CHECK(user_block_value != nullptr && tool_result_value != nullptr);
    const std::string user_text = user_block_value->find("text")->as_string();
    const std::string result_text =
        tool_result_value->find("content")->as_array()[0].find("text")->as_string();

    // Build the Chat compatibility stream from the decoded response.
    openai::chatcompletions::Options encoder_opts;
    encoder_opts.gemini_compat_output = true;
    openai::chatcompletions::StreamEncoder encoder(encoder_opts);
    std::vector<Event> events;
    events.push_back(Event{MessageStart{decoded->value.id, decoded->value.model}});
    events.push_back(Event{ContentBlockStart{0, decoded->value.content[0]}});
    for (const auto& fragment : fragments) {
        events.push_back(Event{ContentBlockDelta{0, Delta{InputJsonDelta{fragment}}}});
    }
    events.push_back(Event{ContentBlockStop{0}});
    events.push_back(
        Event{MessageDelta{decoded->value.stop_reason, std::nullopt, decoded->value.usage}});
    events.push_back(Event{MessageDone{}});

    std::vector<json::Value> chunks;
    for (const auto& event : events) {
        auto produced = encoder.apply(event);
        CHECK_MSG(produced.ok(), std::string(produced.status().message()));
        CHECK(produced->losses.empty());
        for (auto& chunk : produced->value) chunks.push_back(std::move(chunk));
    }
    std::size_t signature_chunks = 0;
    for (const auto& chunk : chunks) {
        if (json::serialize(chunk).find("thought_signature") != std::string::npos) {
            ++signature_chunks;
        }
    }
    CHECK(signature_chunks == 1);

    struct Mode {
        std::string name;
        std::optional<std::string> declared;
    };
    const std::vector<Mode> modes = {
        {"declared", std::string(SIGNATURE_ORIGIN_GENERATE_CONTENT)},
        {"saved", std::nullopt},
        {"unverified", std::nullopt},
        {"foreign", std::string(SIGNATURE_ORIGIN_INTERACTIONS)},
        {"stale", std::nullopt},
        {"changed-token", std::nullopt},
        {"changed-id", std::nullopt},
        {"wrong-result", std::nullopt},
        {"duplicate-call", std::nullopt},
    };
    for (const auto& mode : modes) {
        openai::chatcompletions::Options decoder_opts;
        decoder_opts.signatures.bindings = std::vector<SignatureBinding>{};
        if (mode.declared.has_value()) {
            decoder_opts.signatures.expected_origin = *mode.declared;
        }
        openai::chatcompletions::StreamDecoder decoder(decoder_opts);
        std::vector<Event> stream_events;
        for (const auto& chunk : chunks) {
            auto produced = decoder.feed(chunk);
            CHECK_MSG(produced.ok(), mode.name + ": " + std::string(produced.status().message()));
            for (auto& event : *produced) stream_events.push_back(std::move(event));
            CHECK(decoder.signature_bindings().empty());
        }
        auto flushed = decoder.flush();
        CHECK_MSG(flushed.ok(), mode.name + ": " + std::string(flushed.status().message()));
        for (auto& event : *flushed) stream_events.push_back(std::move(event));
        CHECK(decoder.losses().empty());

        const Block* streamed_block = nullptr;
        for (const auto& event : stream_events) {
            if (const auto* start = std::get_if<ContentBlockStart>(&event)) {
                if (std::holds_alternative<ToolUseBlock>(start->block)) {
                    streamed_block = &start->block;
                }
            }
        }
        CHECK(streamed_block != nullptr);
        const auto& streamed_call = std::get<ToolUseBlock>(*streamed_block);
        CHECK(streamed_call.input == "{\"city\": \"Paris\", \"unit\":\"c\"}");
        CHECK(streamed_call.signature.has_value());
        CHECK(*streamed_call.signature == " SIG_TOOL+/= ");
        CHECK(decoded->bindings[0].matches(response_signature_ref(0), *streamed_block));

        const auto decoder_bindings = decoder.signature_bindings();
        std::vector<SignatureBinding> request_bindings;
        if (mode.name == "declared" || mode.name == "foreign") {
            CHECK(decoder_bindings.size() == 1);
            request_bindings.push_back(decoder_bindings[0].at(request_signature_ref(1, 0)));
        } else if (mode.name == "unverified") {
            CHECK(decoder_bindings.empty());
        } else {
            CHECK(decoder_bindings.empty());
            request_bindings.push_back(decoded->bindings[0].at(request_signature_ref(1, 0)));
        }

        ToolUseBlock call_block = streamed_call;
        if (mode.name == "stale") {
            call_block.input = "{}";
        } else if (mode.name == "changed-token") {
            call_block.signature = streamed_call.signature.value_or("") + "!";
        } else if (mode.name == "changed-id") {
            call_block.id = "other";
        }

        const std::string result_id =
            (mode.name == "wrong-result" || mode.name == "changed-id") ? "other" : "call_1";
        ToolResultBlock result_block{result_id,
                                     {BlockHolder{Block{TextBlock{result_text}}}}};
        Request request;
        request.model = decoded->value.model;
        request.messages.push_back(Message{"user", {Block{TextBlock{user_text}}}});
        if (mode.name == "duplicate-call") {
            request.messages.push_back(
                Message{"assistant", {Block{call_block}, Block{call_block}}});
            request.messages.push_back(
                Message{"user", {Block{result_block}, Block{result_block}}});
        } else {
            request.messages.push_back(Message{"assistant", {Block{call_block}}});
            request.messages.push_back(Message{"user", {Block{result_block}}});
        }

        google::gemini::Options encode_opts;
        encode_opts.signatures.bindings = request_bindings;
        auto encoded = google::gemini::encode_request(request, encode_opts);
        if (mode.name == "wrong-result" || mode.name == "duplicate-call") {
            CHECK(!encoded.ok());
            const std::string message(encoded.status().message());
            CHECK(message.find("INV-3") != std::string::npos ||
                  message.find("duplicate") != std::string::npos);
            continue;
        }
        CHECK_MSG(encoded.ok(), mode.name + ": " + std::string(encoded.status().message()));
        if (mode.name == "declared" || mode.name == "saved") {
            CHECK(encoded->losses.empty());
            auto expected_cmp = vectest::compare_json(*document.find("expected_gemini_request"),
                                                      encoded->value);
            CHECK_MSG(expected_cmp.ok(), mode.name + ": " + std::string(expected_cmp.message()));
            CHECK(json::serialize(encoded->value)
                      .find("{\"city\": \"Paris\", \"unit\":\"c\"}") != std::string::npos);
        } else if (mode.name == "unverified") {
            CHECK(encoded->losses.size() == 1);
            CHECK(encoded->losses[0].detail ==
                  "signature origin is not verified for target \"gemini\"");
        } else if (mode.name == "foreign") {
            CHECK(encoded->losses.size() == 1);
            CHECK(encoded->losses[0].detail ==
                  "signature origin \"interactions\" is not accepted by target \"gemini\"");
        } else {
            CHECK(encoded->losses.size() == 1);
            CHECK(encoded->losses[0].detail == "signature binding does not match this block");
        }
        for (const auto& loss : encoded->losses) {
            CHECK(loss.detail.find("SIG_TOOL") == std::string::npos);
        }
    }
}

}  // namespace

int main() {
    const auto root = vectest::find_repo_root();
    CHECK(root.has_value());
    request_cases_tests(*root);
    tool_loop_tests(*root);
    std::printf("test_signature_fixtures: all checks passed\n");
    return 0;
}
