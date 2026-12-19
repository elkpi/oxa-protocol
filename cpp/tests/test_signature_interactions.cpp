// Interactions native thought signature bindings, stream collection and
// checked request gate tests (spec/01 §3.10, spec/02 §4.3, spec/20 §2.6).

#include "oxa/google/interactions.hpp"
#include "oxa/vectest.hpp"
#include "test_util.hpp"

#include <cstdint>
#include <cstdio>
#include <optional>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

namespace interactions = oxa::google::interactions;

using namespace oxa;
using namespace oxa::ir;
using oxa::google::interactions::Options;
using oxa::google::interactions::StreamDecoder;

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

Request thought_request(std::vector<Block> assistant_content) {
    Request req;
    req.model = "m";
    req.messages.push_back(Message{"user", {Block{TextBlock{"Weather?"}}}});
    req.messages.push_back(Message{"assistant", std::move(assistant_content)});
    return req;
}

Request signed_thought_request() {
    return thought_request({Block{make_thinking("Check", std::string("IX_SIG"))}});
}

void decode_tests() {
    const auto wire = parse_json(
        R"({"id":"r","model":"m","status":"completed","steps":[)"
        R"({"type":"thought","summary":[{"type":"text","text":"Check"}],"signature":"IX_SIG"},)"
        R"({"type":"model_output","content":[{"type":"text","text":"Warm"}]}],)"
        R"("usage":{"total_input_tokens":1,"total_output_tokens":1}})");
    auto explicit_res = interactions::decode_response_with_signature_bindings(wire);
    CHECK_MSG(explicit_res.ok(), std::string(explicit_res.status().message()));
    const auto& conversion = *explicit_res;
    CHECK(conversion.losses.empty());
    CHECK(conversion.bindings.size() == 1);
    CHECK(conversion.bindings[0].origin == SIGNATURE_ORIGIN_INTERACTIONS);
    CHECK(conversion.bindings[0].ref == response_signature_ref(0));
    CHECK(conversion.bindings[0].block_type == "thinking");
    CHECK(conversion.bindings[0].signature_fingerprint == signature_fingerprint("IX_SIG"));
    CHECK(conversion.bindings[0].matches(response_signature_ref(0), conversion.value.content[0]));
    auto legacy = interactions::decode_response(wire);
    CHECK(legacy.ok());
    auto cmp =
        vectest::compare_json(dump_response(legacy->value), dump_response(conversion.value));
    CHECK_MSG(cmp.ok(), std::string(cmp.message()));

    const auto unsigned_wire = parse_json(
        R"({"id":"r","model":"m","status":"completed","steps":[)"
        R"({"type":"thought","summary":[{"type":"text","text":"Check"}]}]})");
    auto unsigned_res = interactions::decode_response_with_signature_bindings(unsigned_wire);
    CHECK(unsigned_res.ok());
    CHECK(unsigned_res->bindings.empty());

    // JSON null is treated as absent, matching the Go reference.
    const auto null_wire = parse_json(
        R"({"id":"r","model":"m","status":"completed","steps":[)"
        R"({"type":"thought","summary":[{"type":"text","text":"Check"}],"signature":null}]})");
    auto null_res = interactions::decode_response_with_signature_bindings(null_wire);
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
    CHECK(decoder.feed(parse_json(
              R"({"event_type":"interaction.created","interaction":{"id":"r","model":"m"}})"))
              .ok());
    CHECK(decoder.feed(parse_json(
              R"({"event_type":"step.start","index":0,"step":{"type":"thought","summary":[]}})"))
              .ok());
    CHECK(decoder.feed(parse_json(
              R"({"event_type":"step.delta","index":0,"delta":{"type":"thought_summary","content":{"type":"text","text":"Check"}}})"))
              .ok());
    CHECK(decoder.feed(parse_json(
              R"({"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"IX_SIG"}})"))
              .ok());
    CHECK(decoder.signature_bindings().empty());
    CHECK(decoder.feed(parse_json(R"({"event_type":"step.stop","index":0})")).ok());
    const auto bindings = decoder.signature_bindings();
    CHECK(bindings.size() == 1);
    CHECK(bindings[0].origin == SIGNATURE_ORIGIN_INTERACTIONS);
    CHECK(bindings[0].ref == response_signature_ref(0));
    CHECK(bindings[0].signature_fingerprint == signature_fingerprint("IX_SIG"));

    // A signature delta on a function_call binds the complete tool block.
    StreamDecoder tool_decoder(opts);
    CHECK(tool_decoder.feed(parse_json(
              R"({"event_type":"interaction.created","interaction":{"id":"r","model":"m"}})"))
              .ok());
    CHECK(tool_decoder.feed(parse_json(
              R"({"event_type":"step.start","index":0,"step":{"type":"function_call","id":"c","name":"f"}})"))
              .ok());
    CHECK(tool_decoder.feed(parse_json(
              R"({"event_type":"step.delta","index":0,"delta":{"type":"arguments_delta","arguments":"{}"}})"))
              .ok());
    CHECK(tool_decoder.feed(parse_json(
              R"({"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"T"}})"))
              .ok());
    CHECK(tool_decoder.signature_bindings().empty());
    CHECK(tool_decoder.feed(parse_json(R"({"event_type":"step.stop","index":0})")).ok());
    const auto tool_bindings = tool_decoder.signature_bindings();
    CHECK(tool_bindings.size() == 1);
    CHECK(tool_bindings[0].block_type == "tool_use");
    CHECK(tool_bindings[0].call_id == "c");
    CHECK(tool_bindings[0].call_fingerprint == call_fingerprint("f", "{}"));
    CHECK(tool_bindings[0].signature_fingerprint == signature_fingerprint("T"));

    // A default decoder collects nothing.
    StreamDecoder legacy;
    CHECK(legacy.feed(parse_json(
              R"({"event_type":"interaction.created","interaction":{"id":"r","model":"m"}})"))
              .ok());
    CHECK(legacy.feed(parse_json(
              R"({"event_type":"step.start","index":0,"step":{"type":"thought","summary":[]}})"))
              .ok());
    CHECK(legacy.feed(parse_json(
              R"({"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"X"}})"))
              .ok());
    CHECK(legacy.feed(parse_json(R"({"event_type":"step.stop","index":0})")).ok());
    CHECK(legacy.signature_bindings().empty());

    // A failed step.start commits no state and can be retried.
    StreamDecoder retry;
    CHECK(retry.feed(parse_json(
              R"({"event_type":"interaction.created","interaction":{"id":"r","model":"m"}})"))
              .ok());
    CHECK(!retry.feed(parse_json(R"({"event_type":"step.start","index":0,"step":5})")).ok());
    CHECK(!retry
               .feed(parse_json(
                   R"({"event_type":"step.start","index":0,"step":{"type":"function_call","name":"f"}})"))
               .ok());
    auto started = retry.feed(parse_json(
        R"({"event_type":"step.start","index":0,"step":{"type":"model_output"}})"));
    CHECK_MSG(started.ok(), std::string(started.status().message()));
}

void encode_tests() {
    const Request req = signed_thought_request();
    auto legacy = interactions::encode_request(req);
    CHECK_MSG(legacy.ok(), std::string(legacy.status().message()));
    CHECK(legacy->losses.empty());
    const auto* legacy_input = legacy->value.find("input");
    CHECK(legacy_input != nullptr && legacy_input->is_array());
    CHECK(legacy_input->as_array().size() == 2);
    CHECK(legacy_input->as_array()[1].find("signature") != nullptr);
    CHECK(legacy_input->as_array()[1].find("signature")->as_string() == "IX_SIG");

    Options declared;
    declared.signatures.expected_origin = std::string(SIGNATURE_ORIGIN_INTERACTIONS);
    auto declared_res = interactions::encode_request(req, declared);
    CHECK(declared_res.ok());
    CHECK(declared_res->losses.empty());
    auto cmp = vectest::compare_json(legacy->value, declared_res->value);
    CHECK_MSG(cmp.ok(), std::string(cmp.message()));

    Options foreign;
    foreign.signatures.expected_origin = std::string(SIGNATURE_ORIGIN_GENERATE_CONTENT);
    auto rejected = interactions::encode_request(req, foreign);
    CHECK(rejected.ok());
    CHECK(rejected->losses.size() == 1);
    CHECK(rejected->losses[0].path == "messages[1].content[0].signature");
    CHECK(rejected->losses[0].field == "signature");
    CHECK(rejected->losses[0].reason == "unmapped-field");
    CHECK(rejected->losses[0].detail ==
          "signature origin \"generate_content\" is not accepted by target \"interactions\"");
    const auto* rejected_input = rejected->value.find("input");
    CHECK(rejected_input != nullptr && rejected_input->is_array());
    CHECK(rejected_input->as_array().size() == 2);
    CHECK(rejected_input->as_array()[1].find("type")->as_string() == "thought");
    CHECK(rejected_input->as_array()[1].find("signature") == nullptr);
    CHECK(json::serialize(rejected->value).find("IX_SIG") == std::string::npos);

    Options empty;
    empty.signatures.bindings = std::vector<SignatureBinding>{};
    auto unverified = interactions::encode_request(req, empty);
    CHECK(unverified.ok());
    CHECK(unverified->losses.size() == 1);
    CHECK(unverified->losses[0].detail ==
          "signature origin is not verified for target \"interactions\"");

    const auto block = req.messages[1].content[0];
    auto binding = bind_signature(SIGNATURE_ORIGIN_INTERACTIONS, request_signature_ref(1, 0),
                                  block);
    CHECK(binding.has_value());
    Options exact;
    exact.signatures.bindings = std::vector<SignatureBinding>{*binding};
    auto replay = interactions::encode_request(req, exact);
    CHECK(replay.ok());
    CHECK(replay->losses.empty());
    CHECK(replay->value.find("input")->as_array()[1].find("signature") != nullptr);

    const Request changed = thought_request({Block{make_thinking("Check", std::string("IX_SIG!"))}});
    auto stale = interactions::encode_request(changed, exact);
    CHECK(stale.ok());
    CHECK(stale->losses.size() == 1);
    CHECK(stale->losses[0].detail == "signature binding does not match this block");

    // A rejected signature-only thought disappears with its loss.
    const Request only_signature =
        thought_request({Block{make_thinking("", std::string("IX_SIG"))}});
    auto omitted = interactions::encode_request(only_signature, foreign);
    CHECK_MSG(omitted.ok(), std::string(omitted.status().message()));
    CHECK(omitted->losses.size() == 1);
    CHECK(omitted->value.find("input")->as_array().size() == 1);

    // A thought that was always empty stays a structural error.
    const Request empty_thought = thought_request({Block{make_thinking("", std::nullopt)}});
    auto empty_res = interactions::encode_request(empty_thought, declared);
    CHECK(!empty_res.ok());
    CHECK(empty_res.status().message().find("thought is empty") != std::string_view::npos);

    // Strict-schema composition.
    auto strict_ok = interactions::encode_request_strict_schema(req, declared);
    CHECK_MSG(strict_ok.ok(), std::string(strict_ok.status().message()));
    CHECK(strict_ok->value.has_value());
    CHECK(strict_ok->losses.empty());
    CHECK(json::serialize(*strict_ok->value).find("IX_SIG") != std::string::npos);
    auto strict_rejected = interactions::encode_request_strict_schema(req, foreign);
    CHECK(strict_rejected.ok());
    CHECK(strict_rejected->value.has_value());
    CHECK(strict_rejected->losses.size() == 1);
    CHECK(json::serialize(*strict_rejected->value).find("IX_SIG") == std::string::npos);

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
    auto refused = interactions::encode_request_strict_schema(refused_req, refused_opts);
    CHECK_MSG(refused.ok(), std::string(refused.status().message()));
    CHECK(!refused->value.has_value());
    CHECK(!refused->losses.empty());
    CHECK(refused->losses[0].reason == "unsupported-semantic");
}

}  // namespace

int main() {
    decode_tests();
    stream_tests();
    encode_tests();
    std::printf("test_signature_interactions: all checks passed\n");
    return 0;
}
