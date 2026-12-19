// Gemini signature bindings, stream collection, transaction rollback and
// checked request gate tests (spec/01 §3.10, spec/02 §4.3, spec/20 §2.6).

#include "oxa/google/gemini.hpp"
#include "oxa/vectest.hpp"
#include "test_util.hpp"

#include <cstdint>
#include <cstdio>
#include <optional>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

using namespace oxa;
using namespace oxa::ir;
using oxa::google::gemini::Options;
using oxa::google::gemini::StreamDecoder;

namespace {

json::Value parse_json(std::string_view text) {
    auto parsed = json::parse(text);
    CHECK_MSG(parsed.ok(), std::string(parsed.status().message()));
    return std::move(*parsed);
}

ToolUseBlock make_tool(std::string id, std::string name, std::string input,
                       std::optional<std::string> signature = std::nullopt) {
    ToolUseBlock block{std::move(id), std::move(name), std::move(input)};
    block.signature = std::move(signature);
    return block;
}

Request signed_request(std::optional<std::string> signature) {
    Request req;
    req.model = "m";
    req.messages.push_back(Message{"user", {Block{TextBlock{"Weather?"}}}});
    req.messages.push_back(
        Message{"assistant", {Block{make_tool("call_1", "weather", "{\"city\":\"Paris\"}",
                                              std::move(signature))}}});
    req.messages.push_back(Message{
        "user",
        {Block{ToolResultBlock{"call_1", {BlockHolder{Block{TextBlock{"18 C"}}}}}}}});
    return req;
}

const json::Value* first_tool_part(const json::Value& wire) {
    const auto* contents = wire.find("contents");
    if (contents == nullptr || !contents->is_array() || contents->as_array().size() < 2) {
        return nullptr;
    }
    const auto* parts = contents->as_array()[1].find("parts");
    if (parts == nullptr || !parts->is_array() || parts->as_array().empty()) return nullptr;
    return &parts->as_array()[0];
}

void explicit_decode_tests() {
    const auto wire = parse_json(
        R"({"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model",)"
        R"("parts":[{"text":"plan","thought":true,"thoughtSignature":"A"},{"text":"answer"},)"
        R"({"text":"","thoughtSignature":"B"},{"functionCall":{"name":"f","args":{}},"thoughtSignature":"C"}]},)"
        R"("finishReason":"STOP"}]})");
    auto explicit_res = google::gemini::decode_response_with_signature_bindings(wire);
    CHECK_MSG(explicit_res.ok(), std::string(explicit_res.status().message()));
    const auto& conversion = *explicit_res;
    CHECK(conversion.losses.empty());
    CHECK(conversion.bindings.size() == 3);
    CHECK(conversion.bindings[0].origin == SIGNATURE_ORIGIN_GENERATE_CONTENT);
    CHECK(conversion.bindings[0].block_type == "thinking");
    CHECK(conversion.bindings[0].signature_fingerprint == signature_fingerprint("A"));
    CHECK(conversion.bindings[1].block_type == "text");
    CHECK(conversion.bindings[1].signature_fingerprint == signature_fingerprint("B"));
    CHECK(conversion.bindings[2].block_type == "tool_use");
    CHECK(conversion.bindings[2].signature_fingerprint == signature_fingerprint("C"));
    for (std::size_t i = 0; i < conversion.bindings.size(); ++i) {
        const auto ref = response_signature_ref(static_cast<std::int64_t>(i));
        CHECK(conversion.bindings[i].ref == ref);
        CHECK(conversion.bindings[i].matches(ref, conversion.value.content[i]));
    }
    auto legacy = google::gemini::decode_response(wire);
    CHECK(legacy.ok());
    auto cmp =
        vectest::compare_json(dump_response(legacy->value), dump_response(conversion.value));
    CHECK_MSG(cmp.ok(), std::string(cmp.message()));
    const std::string ir_json = json::serialize(dump_response(conversion.value));
    CHECK(ir_json.find("signatureFingerprint") == std::string::npos);
    CHECK(ir_json.find("callFingerprint") == std::string::npos);

    auto via_text = google::gemini::decode_response_with_signature_bindings(
        R"({"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model",)"
        R"("parts":[{"text":"s","thoughtSignature":"S"}]},"finishReason":"STOP"}]})");
    CHECK(via_text.ok());
    CHECK(via_text->bindings.size() == 1);
    CHECK(via_text->bindings[0].block_type == "text");
}

void stream_collector_tests() {
    Options opts;
    opts.signatures.bindings = std::vector<SignatureBinding>{};
    StreamDecoder decoder(opts);
    auto first = decoder.feed(std::string_view(
        R"({"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model",)"
        R"("parts":[{"text":"start"},{"text":"","thoughtSignature":"S"},)"
        R"({"functionCall":{"id":"c","name":"f","args":{"x":1}},"thoughtSignature":"T"}]}}]})"));
    CHECK_MSG(first.ok(), std::string(first.status().message()));
    CHECK(decoder.signature_bindings().size() == 1);
    CHECK(decoder.signature_bindings()[0].block_type == "text");
    CHECK(decoder.signature_bindings()[0].signature_fingerprint == signature_fingerprint("S"));
    auto second = decoder.feed(std::string_view(R"({"responseId":"r","modelVersion":"m","candidates":[{"finishReason":"STOP"}]})"));
    CHECK_MSG(second.ok(), std::string(second.status().message()));
    CHECK(decoder.flush().ok());
    const auto bindings = decoder.signature_bindings();
    CHECK(bindings.size() == 2);
    CHECK(bindings[1].block_type == "tool_use");
    CHECK(bindings[1].ref == response_signature_ref(1));
    CHECK(bindings[1].call_id == "c");
    CHECK(bindings[1].signature_fingerprint == signature_fingerprint("T"));
    const Block* tool_block = nullptr;
    for (const auto& event : *second) {
        if (const auto* start = std::get_if<ContentBlockStart>(&event)) {
            if (std::holds_alternative<ToolUseBlock>(start->block)) tool_block = &start->block;
        }
    }
    CHECK(tool_block != nullptr);
    const auto* call = std::get_if<ToolUseBlock>(tool_block);
    CHECK(call != nullptr);
    CHECK(bindings[1].call_fingerprint == call_fingerprint(call->name, call->input));
    CHECK(bindings[1].matches(bindings[1].ref, *tool_block));
    CHECK(decoder.losses().empty());

    // A default decoder collects nothing.
    StreamDecoder legacy;
    auto legacy_events = legacy.feed(std::string_view(
        R"({"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model",)"
        R"("parts":[{"text":"s","thoughtSignature":"S"}]},"finishReason":"STOP"}]})"));
    CHECK(legacy_events.ok());
    CHECK(legacy.signature_bindings().empty());
}

void rollback_tests() {
    Options opts;
    opts.signatures.bindings = std::vector<SignatureBinding>{};
    StreamDecoder decoder(opts);
    auto head = decoder.feed(std::string_view(
        R"({"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model",)"
        R"("parts":[{"text":"x"}]}}]})"));
    CHECK(head.ok());
    auto failed = decoder.feed(std::string_view(
        R"({"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[)"
        R"({"functionCall":{"id":"dup","name":"f","args":{}}},)"
        R"({"functionCall":{"id":"dup","name":"f","args":{}}}]}}]})"));
    CHECK(!failed.ok());
    CHECK(failed.status().message().find("duplicate function call id") != std::string_view::npos);
    auto retry = decoder.feed(std::string_view(
        R"({"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[)"
        R"({"functionCall":{"id":"dup","name":"f","args":{}},"thoughtSignature":"T"}]}}]})"));
    CHECK_MSG(retry.ok(), std::string(retry.status().message()));
    auto finish = decoder.feed(std::string_view(R"({"responseId":"r","modelVersion":"m","candidates":[{"finishReason":"STOP"}]})"));
    CHECK_MSG(finish.ok(), std::string(finish.status().message()));
    CHECK(decoder.flush().ok());
    const auto bindings = decoder.signature_bindings();
    CHECK(bindings.size() == 1);
    CHECK(bindings[0].block_type == "tool_use");
    CHECK(bindings[0].ref == response_signature_ref(1));
    CHECK(bindings[0].signature_fingerprint == signature_fingerprint("T"));
    CHECK(decoder.losses().empty());

    StreamDecoder bad_decoder(opts);
    auto bad_signature = bad_decoder.feed(std::string_view(
        R"({"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[)"
        R"({"text":"a","thoughtSignature":5}]}}]})"));
    CHECK(!bad_signature.ok());
    CHECK(bad_signature.status().message().find("thoughtSignature must be a string") !=
          std::string_view::npos);
}

void encode_gate_tests() {
    const Request req = signed_request(std::string("SIG_CALL"));
    auto legacy = google::gemini::encode_request(req);
    CHECK(legacy.ok());
    CHECK(legacy->losses.empty());
    const auto* legacy_part = first_tool_part(legacy->value);
    CHECK(legacy_part != nullptr);
    CHECK(legacy_part->find("thoughtSignature") != nullptr);
    CHECK(legacy_part->find("thoughtSignature")->as_string() == "SIG_CALL");

    Options declared;
    declared.signatures.expected_origin = std::string(SIGNATURE_ORIGIN_GENERATE_CONTENT);
    auto declared_res = google::gemini::encode_request(req, declared);
    CHECK(declared_res.ok());
    CHECK(declared_res->losses.empty());
    auto cmp = vectest::compare_json(legacy->value, declared_res->value);
    CHECK_MSG(cmp.ok(), std::string(cmp.message()));

    Options foreign;
    foreign.signatures.expected_origin = std::string(SIGNATURE_ORIGIN_INTERACTIONS);
    auto rejected = google::gemini::encode_request(req, foreign);
    CHECK(rejected.ok());
    CHECK(rejected->losses.size() == 1);
    CHECK(rejected->losses[0].path == "messages[1].content[0].signature");
    CHECK(rejected->losses[0].field == "signature");
    CHECK(rejected->losses[0].reason == "unmapped-field");
    CHECK(rejected->losses[0].detail ==
          "signature origin \"interactions\" is not accepted by target \"gemini\"");
    const auto* rejected_part = first_tool_part(rejected->value);
    CHECK(rejected_part != nullptr);
    CHECK(rejected_part->find("thoughtSignature") == nullptr);
    CHECK(json::serialize(rejected->value).find("SIG_CALL") == std::string::npos);

    Options empty;
    empty.signatures.bindings = std::vector<SignatureBinding>{};
    auto unverified = google::gemini::encode_request(req, empty);
    CHECK(unverified.ok());
    CHECK(unverified->losses.size() == 1);
    CHECK(unverified->losses[0].detail ==
          "signature origin is not verified for target \"gemini\"");

    const auto block = req.messages[1].content[0];
    auto binding = bind_signature(SIGNATURE_ORIGIN_GENERATE_CONTENT, request_signature_ref(1, 0),
                                  block);
    CHECK(binding.has_value());
    Options exact;
    exact.signatures.bindings = std::vector<SignatureBinding>{*binding};
    auto accepted = google::gemini::encode_request(req, exact);
    CHECK(accepted.ok());
    CHECK(accepted->losses.empty());
    const auto* accepted_part = first_tool_part(accepted->value);
    CHECK(accepted_part != nullptr);
    CHECK(accepted_part->find("thoughtSignature") != nullptr);
    CHECK(accepted_part->find("thoughtSignature")->as_string() == "SIG_CALL");

    Options moved;
    moved.signatures.bindings =
        std::vector<SignatureBinding>{binding->at(request_signature_ref(2, 0))};
    auto moved_res = google::gemini::encode_request(req, moved);
    CHECK(moved_res.ok());
    CHECK(moved_res->losses.size() == 1);
    CHECK(moved_res->losses[0].detail ==
          "signature origin is not verified for target \"gemini\"");

    Request edited = signed_request(std::string("SIG_CALL"));
    std::get<ToolUseBlock>(edited.messages[1].content[0]).input = "{}";
    Options stale;
    stale.signatures.bindings = std::vector<SignatureBinding>{*binding};
    stale.signatures.expected_origin = std::string(SIGNATURE_ORIGIN_GENERATE_CONTENT);
    auto stale_res = google::gemini::encode_request(edited, stale);
    CHECK(stale_res.ok());
    CHECK(stale_res->losses.size() == 1);
    CHECK(stale_res->losses[0].detail == "signature binding does not match this block");

    Options duplicate;
    duplicate.signatures.bindings = std::vector<SignatureBinding>{*binding, *binding};
    auto duplicate_res = google::gemini::encode_request(req, duplicate);
    CHECK(!duplicate_res.ok());
    CHECK(duplicate_res.status().message().find("duplicate signature binding") !=
          std::string_view::npos);

    auto strict_ok = google::gemini::encode_request_strict_schema(req, declared);
    CHECK_MSG(strict_ok.ok(), std::string(strict_ok.status().message()));
    CHECK(strict_ok->value.has_value());
    CHECK(strict_ok->losses.empty());
    CHECK(json::serialize(*strict_ok->value).find("SIG_CALL") != std::string::npos);
    auto strict_rejected = google::gemini::encode_request_strict_schema(req, empty);
    CHECK(strict_rejected.ok());
    CHECK(strict_rejected->value.has_value());
    CHECK(strict_rejected->losses.size() == 1);
    CHECK(json::serialize(*strict_rejected->value).find("SIG_CALL") == std::string::npos);

    // A checked strict encode keeps only the refusal losses when the schema is
    // refused.
    Request refused_req;
    refused_req.model = "m";
    refused_req.messages.push_back(Message{"user", {Block{TextBlock{"q"}}}});
    Tool bad_tool;
    bad_tool.name = "t";
    bad_tool.input_schema =
        parse_json(R"({"type":"object","properties":{"q":{"const":"x"}}})");
    refused_req.tools = std::vector<Tool>{bad_tool};
    Options refused_opts;
    refused_opts.signatures.bindings = std::vector<SignatureBinding>{};
    auto refused = google::gemini::encode_request_strict_schema(refused_req, refused_opts);
    CHECK_MSG(refused.ok(), std::string(refused.status().message()));
    CHECK(!refused->value.has_value());
    CHECK(!refused->losses.empty());
    CHECK(refused->losses[0].reason == "unsupported-semantic");
}

void empty_signature_tests() {
    const Request req = signed_request(std::string(""));
    auto legacy = google::gemini::encode_request(req);
    CHECK(legacy.ok());
    CHECK(legacy->losses.size() == 1);
    CHECK(legacy->losses[0].reason == "degraded");
    CHECK(legacy->losses[0].detail.find("carries no thought signature") != std::string::npos);
    const auto* legacy_part = first_tool_part(legacy->value);
    CHECK(legacy_part != nullptr);
    CHECK(legacy_part->find("thoughtSignature") != nullptr);
    CHECK(legacy_part->find("thoughtSignature")->as_string().empty());

    Options declared;
    declared.signatures.expected_origin = std::string(SIGNATURE_ORIGIN_GENERATE_CONTENT);
    auto gated = google::gemini::encode_request(req, declared);
    CHECK(gated.ok());
    CHECK(gated->losses.size() == 1);
    CHECK(gated->losses[0].reason == "degraded");
    const auto* gated_part = first_tool_part(gated->value);
    CHECK(gated_part != nullptr);
    CHECK(gated_part->find("thoughtSignature") == nullptr);

    // A later call with an empty signature keeps the loss-free mapping.
    Request trailing;
    trailing.model = "m";
    trailing.messages.push_back(Message{"user", {Block{TextBlock{"Weather?"}}}});
    trailing.messages.push_back(Message{
        "assistant",
        {Block{make_tool("call_1", "weather", "{}", std::string("SIG"))},
         Block{make_tool("call_2", "weather", "{}", std::string(""))}}});
    trailing.messages.push_back(Message{
        "user",
        {Block{ToolResultBlock{"call_1", {BlockHolder{Block{TextBlock{"1"}}}}}},
         Block{ToolResultBlock{"call_2", {BlockHolder{Block{TextBlock{"2"}}}}}}}});
    auto trailing_res = google::gemini::encode_request(trailing);
    CHECK(trailing_res.ok());
    CHECK(trailing_res->losses.empty());
}

void merge_position_tests() {
    TextBlock text{"A"};
    text.signature = std::string("TEXT");
    ThinkingBlock thinking{"B"};
    thinking.signature = std::string("THINK");
    Request req;
    req.model = "m";
    req.messages.push_back(Message{"user", {Block{TextBlock{"Q"}}}});
    req.messages.push_back(Message{"assistant", {Block{text}}});
    req.messages.push_back(Message{"assistant", {Block{thinking}}});
    auto binding = bind_signature(SIGNATURE_ORIGIN_GENERATE_CONTENT, request_signature_ref(2, 0),
                                  req.messages[2].content[0]);
    CHECK(binding.has_value());
    Options opts;
    opts.signatures.bindings = std::vector<SignatureBinding>{*binding};
    auto out = google::gemini::encode_request(req, opts);
    CHECK_MSG(out.ok(), std::string(out.status().message()));
    CHECK(out->losses.size() == 1);
    CHECK(out->losses[0].path == "messages[1].content[0].signature");
    CHECK(out->losses[0].detail == "signature origin is not verified for target \"gemini\"");
    const auto* contents = out->value.find("contents");
    CHECK(contents != nullptr && contents->is_array());
    CHECK(contents->as_array().size() == 2);
    const auto* parts = contents->as_array()[1].find("parts");
    CHECK(parts != nullptr && parts->is_array());
    CHECK(parts->as_array().size() == 2);
    CHECK(parts->as_array()[0].find("thoughtSignature") == nullptr);
    CHECK(parts->as_array()[1].find("thoughtSignature") != nullptr);
    CHECK(parts->as_array()[1].find("thoughtSignature")->as_string() == "THINK");
}

void null_signature_tests() {
    auto decoded = google::gemini::decode_response(parse_json(
        R"({"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model",)"
        R"("parts":[{"text":"answer","thoughtSignature":null},)"
        R"({"functionCall":{"name":"f","args":{}},"thoughtSignature":null}]},"finishReason":"STOP"}]})"));
    CHECK_MSG(decoded.ok(), std::string(decoded.status().message()));
    CHECK(decoded->losses.empty());
    CHECK(decoded->value.content.size() == 2);
    const auto* text = std::get_if<TextBlock>(&decoded->value.content[0]);
    CHECK(text != nullptr);
    CHECK(!text->signature.has_value());
    const auto* call = std::get_if<ToolUseBlock>(&decoded->value.content[1]);
    CHECK(call != nullptr);
    CHECK(!call->signature.has_value());

    Options opts;
    opts.signatures.bindings = std::vector<SignatureBinding>{};
    StreamDecoder decoder(opts);
    auto streamed = decoder.feed(std::string_view(
        R"({"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model",)"
        R"("parts":[{"text":"answer","thoughtSignature":null}]},"finishReason":"STOP"}]})"));
    CHECK_MSG(streamed.ok(), std::string(streamed.status().message()));
    CHECK(decoder.flush().ok());
    CHECK(decoder.signature_bindings().empty());
    CHECK(decoder.losses().empty());

    StreamDecoder call_decoder(opts);
    auto call_first = call_decoder.feed(std::string_view(
        R"({"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model",)"
        R"("parts":[{"functionCall":{"id":"c","name":"f","args":{}},"thoughtSignature":null}]}}]})"));
    CHECK_MSG(call_first.ok(), std::string(call_first.status().message()));
    auto call_finish = call_decoder.feed(std::string_view(
        R"({"responseId":"r","modelVersion":"m","candidates":[{"finishReason":"STOP"}]})"));
    CHECK_MSG(call_finish.ok(), std::string(call_finish.status().message()));
    CHECK(call_decoder.flush().ok());
    CHECK(call_decoder.signature_bindings().empty());
    CHECK(call_decoder.losses().empty());
    bool saw_call = false;
    for (const auto* events : {&*call_first, &*call_finish}) {
        for (const auto& event : *events) {
            const auto* start = std::get_if<ContentBlockStart>(&event);
            if (start == nullptr) continue;
            const auto* tool = std::get_if<ToolUseBlock>(&start->block);
            if (tool == nullptr) continue;
            saw_call = true;
            CHECK(!tool->signature.has_value());
        }
    }
    CHECK(saw_call);
}

}  // namespace

int main() {
    explicit_decode_tests();
    stream_collector_tests();
    rollback_tests();
    encode_gate_tests();
    empty_signature_tests();
    merge_position_tests();
    null_signature_tests();
    std::printf("test_signature_gemini: all checks passed\n");
    return 0;
}
