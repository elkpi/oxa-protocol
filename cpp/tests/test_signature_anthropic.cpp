// Anthropic native thinking signature bindings, stream collection and checked
// request gate tests (spec/01 §3.10, spec/02 §4.3, spec/20 §2.6).

#include "oxa/anthropic/messages.hpp"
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
using oxa::anthropic::messages::Options;
using oxa::anthropic::messages::StreamDecoder;

namespace {

json::Value parse_json(std::string_view text) {
    auto parsed = json::parse(text);
    CHECK_MSG(parsed.ok(), std::string(parsed.status().message()));
    return std::move(*parsed);
}

ThinkingBlock make_thinking(std::string thinking, std::optional<std::string> signature) {
    ThinkingBlock block{std::move(thinking)};
    block.signature = std::move(signature);
    return block;
}

Request thinking_request(std::optional<std::string> signature) {
    Request req;
    req.model = "m";
    Params params;
    params.max_tokens = 64;
    req.params = params;
    req.messages.push_back(Message{"user", {Block{TextBlock{"hi"}}}});
    req.messages.push_back(
        Message{"assistant", {Block{make_thinking("Check", std::move(signature))}}});
    req.messages.push_back(Message{"user", {Block{TextBlock{"go"}}}});
    return req;
}

const json::Value* thinking_block_of(const json::Value& wire) {
    const auto* messages = wire.find("messages");
    if (messages == nullptr || !messages->is_array() || messages->as_array().size() < 2) {
        return nullptr;
    }
    const auto* content = messages->as_array()[1].find("content");
    if (content == nullptr || !content->is_array() || content->as_array().empty()) {
        return nullptr;
    }
    return &content->as_array()[0];
}

void decode_tests() {
    const auto wire = parse_json(
        R"({"id":"r","model":"m","content":[{"type":"thinking","thinking":"Check","signature":"ANTH_SIG"},)"
        R"({"type":"text","text":"Warm"}],"stop_reason":"end_turn",)"
        R"("usage":{"input_tokens":1,"output_tokens":1}})");
    auto explicit_res = anthropic::messages::decode_response_with_signature_bindings(wire);
    CHECK_MSG(explicit_res.ok(), std::string(explicit_res.status().message()));
    const auto& conversion = *explicit_res;
    CHECK(conversion.losses.empty());
    CHECK(conversion.bindings.size() == 1);
    CHECK(conversion.bindings[0].origin == SIGNATURE_ORIGIN_ANTHROPIC);
    CHECK(conversion.bindings[0].ref == response_signature_ref(0));
    CHECK(conversion.bindings[0].block_type == "thinking");
    CHECK(conversion.bindings[0].signature_fingerprint == signature_fingerprint("ANTH_SIG"));
    CHECK(conversion.bindings[0].matches(response_signature_ref(0), conversion.value.content[0]));
    auto legacy = anthropic::messages::decode_response(wire);
    CHECK(legacy.ok());
    auto cmp =
        vectest::compare_json(dump_response(legacy->value), dump_response(conversion.value));
    CHECK_MSG(cmp.ok(), std::string(cmp.message()));

    auto unsigned_wire = parse_json(
        R"({"id":"r","model":"m","content":[{"type":"thinking","thinking":"Check"}],)"
        R"("stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}})");
    auto unsigned_res =
        anthropic::messages::decode_response_with_signature_bindings(unsigned_wire);
    CHECK(unsigned_res.ok());
    CHECK(unsigned_res->bindings.empty());

    // A non-string wire signature is a structural error.
    auto bad = parse_json(
        R"({"id":"r","model":"m","content":[{"type":"thinking","thinking":"t","signature":5}],)"
        R"("stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}})");
    auto bad_res = anthropic::messages::decode_response(bad);
    CHECK(!bad_res.ok());
    CHECK(bad_res.status().message().find("signature must be a string") !=
          std::string_view::npos);
    auto bad_explicit = anthropic::messages::decode_response_with_signature_bindings(bad);
    CHECK(!bad_explicit.ok());

    // JSON null is treated as absent, matching the Go reference.
    auto null_wire = parse_json(
        R"({"id":"r","model":"m","content":[{"type":"thinking","thinking":"Check","signature":null}],)"
        R"("stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}})");
    auto null_res = anthropic::messages::decode_response_with_signature_bindings(null_wire);
    CHECK_MSG(null_res.ok(), std::string(null_res.status().message()));
    CHECK(null_res->bindings.empty());
    const auto* null_block = std::get_if<ThinkingBlock>(&null_res->value.content[0]);
    CHECK(null_block != nullptr);
    CHECK(!null_block->signature.has_value());
}

void stream_tests() {
    Options opts;
    opts.signatures.bindings = std::vector<SignatureBinding>{};
    StreamDecoder decoder(opts);
    CHECK(decoder.feed(std::string_view(
              R"({"type":"message_start","message":{"id":"r","model":"m","content":[],)"
              R"("usage":{"input_tokens":1,"output_tokens":0}}})"))
              .ok());
    CHECK(decoder.feed(std::string_view(
              R"({"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}})"))
              .ok());
    CHECK(decoder.feed(std::string_view(
              R"({"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Check"}})"))
              .ok());
    CHECK(decoder.signature_bindings().empty());
    CHECK(decoder.feed(std::string_view(
              R"({"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"ANTH_SIG"}})"))
              .ok());
    CHECK(decoder.signature_bindings().empty());
    CHECK(decoder.feed(std::string_view(R"({"type":"content_block_stop","index":0})")).ok());
    const auto bindings = decoder.signature_bindings();
    CHECK(bindings.size() == 1);
    CHECK(bindings[0].origin == SIGNATURE_ORIGIN_ANTHROPIC);
    CHECK(bindings[0].ref == response_signature_ref(0));
    CHECK(bindings[0].signature_fingerprint == signature_fingerprint("ANTH_SIG"));
    CHECK(decoder.feed(std::string_view(
              R"({"type":"message_delta","delta":{"stop_reason":"end_turn"},)"
              R"("usage":{"input_tokens":1,"output_tokens":1}})"))
              .ok());
    CHECK(decoder.feed(std::string_view(R"({"type":"message_stop"})")).ok());
    CHECK(decoder.flush().ok());
    CHECK(decoder.losses().empty());

    // A default decoder collects nothing.
    StreamDecoder legacy;
    CHECK(legacy.feed(std::string_view(
              R"({"type":"message_start","message":{"id":"r","model":"m","content":[],)"
              R"("usage":{"input_tokens":1,"output_tokens":0}}})"))
              .ok());
    CHECK(legacy.feed(std::string_view(
              R"({"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":"X"}})"))
              .ok());
    CHECK(legacy.feed(std::string_view(R"({"type":"content_block_stop","index":0})")).ok());
    CHECK(legacy.signature_bindings().empty());

    // Non-string stream signatures are structural errors.
    StreamDecoder bad(opts);
    CHECK(bad.feed(std::string_view(
              R"({"type":"message_start","message":{"id":"r","model":"m","content":[],)"
              R"("usage":{"input_tokens":1,"output_tokens":0}}})"))
              .ok());
    auto bad_start = bad.feed(std::string_view(
        R"({"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":5}})"));
    CHECK(!bad_start.ok());
    CHECK(bad_start.status().message().find("signature must be a string") !=
          std::string_view::npos);
    CHECK(bad.feed(std::string_view(
              R"({"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}})"))
              .ok());
    auto bad_delta = bad.feed(std::string_view(
        R"({"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":{"a":1}}})"));
    CHECK(!bad_delta.ok());

    // A null start signature is treated as absent.
    StreamDecoder null_decoder(opts);
    CHECK(null_decoder
              .feed(std::string_view(
                  R"({"type":"message_start","message":{"id":"r","model":"m","content":[],"usage":{"input_tokens":1,"output_tokens":0}}})"))
              .ok());
    auto null_start = null_decoder.feed(std::string_view(
        R"({"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":null}})"));
    CHECK_MSG(null_start.ok(), std::string(null_start.status().message()));
    CHECK(null_decoder.feed(std::string_view(R"({"type":"content_block_stop","index":0})")).ok());
    CHECK(null_decoder.signature_bindings().empty());
}

void encode_tests() {
    const Request req = thinking_request(std::string("ANTH_SIG"));
    auto legacy = anthropic::messages::encode_request(req);
    CHECK_MSG(legacy.ok(), std::string(legacy.status().message()));
    CHECK(legacy->losses.empty());
    const auto* legacy_block = thinking_block_of(legacy->value);
    CHECK(legacy_block != nullptr);
    CHECK(legacy_block->find("signature") != nullptr);
    CHECK(legacy_block->find("signature")->as_string() == "ANTH_SIG");

    Options declared;
    declared.signatures.expected_origin = std::string(SIGNATURE_ORIGIN_ANTHROPIC);
    auto declared_res = anthropic::messages::encode_request(req, declared);
    CHECK(declared_res.ok());
    CHECK(declared_res->losses.empty());
    auto cmp = vectest::compare_json(legacy->value, declared_res->value);
    CHECK_MSG(cmp.ok(), std::string(cmp.message()));

    Options foreign;
    foreign.signatures.expected_origin = std::string(SIGNATURE_ORIGIN_GENERATE_CONTENT);
    auto rejected = anthropic::messages::encode_request(req, foreign);
    CHECK(rejected.ok());
    CHECK(rejected->losses.size() == 1);
    CHECK(rejected->losses[0].path == "messages[1].content[0].signature");
    CHECK(rejected->losses[0].field == "signature");
    CHECK(rejected->losses[0].reason == "unmapped-field");
    CHECK(rejected->losses[0].detail ==
          "signature origin \"generate_content\" is not accepted by target \"anthropic\"");
    const auto* rejected_block = thinking_block_of(rejected->value);
    CHECK(rejected_block != nullptr);
    CHECK(rejected_block->find("type")->as_string() == "thinking");
    CHECK(rejected_block->find("thinking")->as_string() == "Check");
    CHECK(rejected_block->find("signature") == nullptr);
    CHECK(json::serialize(rejected->value).find("ANTH_SIG") == std::string::npos);

    Options empty;
    empty.signatures.bindings = std::vector<SignatureBinding>{};
    auto unverified = anthropic::messages::encode_request(req, empty);
    CHECK(unverified.ok());
    CHECK(unverified->losses.size() == 1);
    CHECK(unverified->losses[0].detail ==
          "signature origin is not verified for target \"anthropic\"");

    const auto block = req.messages[1].content[0];
    auto binding = bind_signature(SIGNATURE_ORIGIN_ANTHROPIC, request_signature_ref(1, 0), block);
    CHECK(binding.has_value());
    Options exact;
    exact.signatures.bindings = std::vector<SignatureBinding>{*binding};
    auto replay = anthropic::messages::encode_request(req, exact);
    CHECK(replay.ok());
    CHECK(replay->losses.empty());
    const auto* replay_block = thinking_block_of(replay->value);
    CHECK(replay_block != nullptr);
    CHECK(replay_block->find("signature") != nullptr);
    CHECK(replay_block->find("signature")->as_string() == "ANTH_SIG");

    const Request changed = thinking_request(std::string("ANTH_SIG!"));
    auto stale = anthropic::messages::encode_request(changed, exact);
    CHECK(stale.ok());
    CHECK(stale->losses.size() == 1);
    CHECK(stale->losses[0].detail == "signature binding does not match this block");
    const auto* stale_block = thinking_block_of(stale->value);
    CHECK(stale_block != nullptr);
    CHECK(stale_block->find("signature") == nullptr);

    // An unsigned thinking block keeps its degraded loss on both paths.
    const Request unsigned_req = thinking_request(std::nullopt);
    auto unsigned_legacy = anthropic::messages::encode_request(unsigned_req);
    CHECK(unsigned_legacy.ok());
    CHECK(unsigned_legacy->losses.size() == 1);
    CHECK(unsigned_legacy->losses[0].reason == "degraded");
    auto unsigned_declared = anthropic::messages::encode_request(unsigned_req, declared);
    CHECK(unsigned_declared.ok());
    CHECK(unsigned_declared->losses.size() == 1);
    CHECK(unsigned_declared->losses[0].reason == "degraded");
    CHECK(unsigned_declared->losses[0].detail == unsigned_legacy->losses[0].detail);

    // Strict-schema composition.
    auto strict_ok = anthropic::messages::encode_request_strict_schema(req, declared);
    CHECK_MSG(strict_ok.ok(), std::string(strict_ok.status().message()));
    CHECK(strict_ok->value.has_value());
    CHECK(strict_ok->losses.empty());
    CHECK(json::serialize(*strict_ok->value).find("ANTH_SIG") != std::string::npos);
    auto strict_rejected = anthropic::messages::encode_request_strict_schema(req, foreign);
    CHECK(strict_rejected.ok());
    CHECK(strict_rejected->value.has_value());
    CHECK(strict_rejected->losses.size() == 1);
    CHECK(json::serialize(*strict_rejected->value).find("ANTH_SIG") == std::string::npos);

    // A checked strict encode keeps only the refusal losses when the schema is
    // refused.
    Request refused_req;
    refused_req.model = "m";
    Params refused_params;
    refused_params.max_tokens = 64;
    refused_req.params = refused_params;
    refused_req.messages.push_back(Message{"user", {Block{TextBlock{"q"}}}});
    Tool bad_tool;
    bad_tool.name = "t";
    bad_tool.input_schema =
        parse_json(R"({"type":"object","properties":{"q":{"const":"x"}}})");
    refused_req.tools = std::vector<Tool>{bad_tool};
    Options refused_opts;
    refused_opts.signatures.bindings = std::vector<SignatureBinding>{};
    auto refused = anthropic::messages::encode_request_strict_schema(refused_req, refused_opts);
    CHECK_MSG(refused.ok(), std::string(refused.status().message()));
    CHECK(!refused->value.has_value());
    CHECK(!refused->losses.empty());
    CHECK(refused->losses[0].reason == "unsupported-semantic");

    // Face validation still runs before the signature gate is built.
    CompactionBlock invalid_compaction;
    invalid_compaction.content = json::Value::string("");
    Request precedence_req;
    precedence_req.model = "m";
    precedence_req.messages.push_back(Message{"user", {Block{invalid_compaction}}});
    precedence_req.messages.push_back(Message{"user", {Block{ToolResultBlock{"c1", {}}}}});
    auto precedence =
        anthropic::messages::encode_request_strict_schema(precedence_req, refused_opts);
    CHECK(!precedence.ok());
    CHECK(precedence.status().message().find("invalid compaction content") !=
          std::string_view::npos);
}

}  // namespace

int main() {
    decode_tests();
    stream_tests();
    encode_tests();
    std::printf("test_signature_anthropic: all checks passed\n");
    return 0;
}
