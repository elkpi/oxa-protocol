// Chat Completions compatibility signature bindings, stream collection,
// transaction rollback and checked request gate tests (spec/01 §3.10,
// spec/02 §4.3, spec/10 N-CC-18, spec/20 §2.6).

#include "oxa/openai/chatcompletions.hpp"
#include "oxa/vectest.hpp"
#include "test_util.hpp"

#include <cstdint>
#include <cstdio>
#include <optional>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

namespace chatcompletions = oxa::openai::chatcompletions;

using namespace oxa;
using namespace oxa::ir;
using oxa::openai::chatcompletions::Options;
using oxa::openai::chatcompletions::StreamDecoder;

namespace {

json::Value parse_json(std::string_view text) {
    auto parsed = json::parse(text);
    CHECK_MSG(parsed.ok(), std::string(parsed.status().message()));
    return std::move(*parsed);
}

ToolUseBlock make_tool(std::string id, std::string name, std::string input,
                       std::optional<std::string> signature) {
    ToolUseBlock block{std::move(id), std::move(name), std::move(input)};
    block.signature = std::move(signature);
    return block;
}

Request chat_request(std::vector<Block> assistant_content) {
    Request req;
    req.model = "m";
    req.messages.push_back(Message{"user", {Block{TextBlock{"Weather?"}}}});
    req.messages.push_back(Message{"assistant", std::move(assistant_content)});
    req.messages.push_back(Message{
        "user",
        {Block{ToolResultBlock{"call_1", {BlockHolder{Block{TextBlock{"18 C"}}}}}}}});
    return req;
}

Request signed_chat_request() {
    return chat_request(
        {Block{make_tool("call_1", "weather", "{\"city\":\"Paris\"}", std::string("SIG_CALL"))}});
}

const json::Value* first_tool_call(const json::Value& wire) {
    const auto* messages = wire.find("messages");
    if (messages == nullptr || !messages->is_array() || messages->as_array().size() < 2) {
        return nullptr;
    }
    const auto* calls = messages->as_array()[1].find("tool_calls");
    if (calls == nullptr || !calls->is_array() || calls->as_array().empty()) return nullptr;
    return &calls->as_array()[0];
}

void decode_tests() {
    const auto wire = parse_json(
        R"({"id":"c","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok",)"
        R"("tool_calls":[{"id":"call_1","type":"function",)"
        R"("function":{"name":"weather","arguments":"{\"city\":\"Paris\"}"},)"
        R"("extra_content":{"google":{"thought_signature":"SIG_TOOL"}}}]},)"
        R"("finish_reason":"tool_calls"}]})");
    Options undeclared;
    auto plain = chatcompletions::decode_response_with_signature_bindings(wire, undeclared);
    CHECK_MSG(plain.ok(), std::string(plain.status().message()));
    CHECK(plain->bindings.empty());

    Options unknown;
    unknown.signatures.expected_origin = std::string("google");
    auto unknown_res = chatcompletions::decode_response_with_signature_bindings(wire, unknown);
    CHECK(unknown_res.ok());
    CHECK(unknown_res->bindings.empty());

    Options declared;
    declared.signatures.expected_origin = std::string(SIGNATURE_ORIGIN_GENERATE_CONTENT);
    auto explicit_res = chatcompletions::decode_response_with_signature_bindings(wire, declared);
    CHECK_MSG(explicit_res.ok(), std::string(explicit_res.status().message()));
    const auto& conversion = *explicit_res;
    CHECK(conversion.losses.empty());
    CHECK(conversion.bindings.size() == 1);
    CHECK(conversion.bindings[0].origin == SIGNATURE_ORIGIN_GENERATE_CONTENT);
    CHECK(conversion.bindings[0].ref == response_signature_ref(1));
    CHECK(conversion.bindings[0].block_type == "tool_use");
    CHECK(conversion.bindings[0].call_id == "call_1");
    CHECK(conversion.bindings[0].call_fingerprint ==
          call_fingerprint("weather", "{\"city\":\"Paris\"}"));
    CHECK(conversion.bindings[0].signature_fingerprint == signature_fingerprint("SIG_TOOL"));
    CHECK(conversion.bindings[0].matches(response_signature_ref(1), conversion.value.content[1]));
    auto legacy = chatcompletions::decode_response(wire, declared);
    CHECK(legacy.ok());
    auto cmp =
        vectest::compare_json(dump_response(legacy->value), dump_response(conversion.value));
    CHECK_MSG(cmp.ok(), std::string(cmp.message()));
    const std::string ir_json = json::serialize(dump_response(conversion.value));
    CHECK(ir_json.find("signatureFingerprint") == std::string::npos);
    CHECK(ir_json.find("SIG_TOOL") != std::string::npos);  // signature stays on the IR block
}

void stream_tests() {
    Options opts;
    opts.signatures.bindings = std::vector<SignatureBinding>{};
    opts.signatures.expected_origin = std::string(SIGNATURE_ORIGIN_GENERATE_CONTENT);
    StreamDecoder decoder(opts);
    const std::vector<std::string_view> chunks = {
        R"({"id":"r","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"role":"assistant","content":"ok"}}]})",
        R"({"id":"r","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"weather","arguments":"{"}}]}}]})",
        R"({"id":"r","model":"m","choices":[{"index":0,"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"},"extra_content":{"google":{"thought_signature":"SIG_TOOL"}}}]}}]})",
    };
    std::vector<Event> events;
    for (const auto chunk : chunks) {
        auto produced = decoder.feed(chunk);
        CHECK_MSG(produced.ok(), std::string(produced.status().message()));
        for (auto& event : *produced) events.push_back(std::move(event));
        CHECK(decoder.signature_bindings().empty());
    }
    auto flushed = decoder.flush();
    CHECK_MSG(flushed.ok(), std::string(flushed.status().message()));
    for (auto& event : *flushed) events.push_back(std::move(event));
    const auto bindings = decoder.signature_bindings();
    CHECK(bindings.size() == 1);
    CHECK(bindings[0].ref == response_signature_ref(1));
    CHECK(bindings[0].call_id == "call_1");
    CHECK(bindings[0].call_fingerprint == call_fingerprint("weather", "{}"));
    CHECK(bindings[0].signature_fingerprint == signature_fingerprint("SIG_TOOL"));
    const Block* tool_block = nullptr;
    for (const auto& event : events) {
        if (const auto* start = std::get_if<ContentBlockStart>(&event)) {
            if (std::holds_alternative<ToolUseBlock>(start->block)) tool_block = &start->block;
        }
    }
    CHECK(tool_block != nullptr);
    CHECK(std::get_if<ToolUseBlock>(tool_block)->signature.has_value());
    CHECK(bindings[0].matches(response_signature_ref(1), *tool_block));

    // Without a valid declaration the same stream collects nothing.
    Options no_declaration;
    no_declaration.signatures.bindings = std::vector<SignatureBinding>{};
    StreamDecoder no_decl(no_declaration);
    for (const auto chunk : chunks) CHECK(no_decl.feed(chunk).ok());
    CHECK(no_decl.flush().ok());
    CHECK(no_decl.signature_bindings().empty());

    // A failed batch commits nothing; the decoder can finish cleanly afterwards.
    StreamDecoder rollback(opts);
    CHECK(rollback
              .feed(std::string_view(
                  R"({"id":"r","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"weather","arguments":"{}"}}]}}]})"))
              .ok());
    auto failed = rollback.feed(std::string_view(
        R"({"id":"r","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":0,"extra_content":{"google":{"thought_signature":"SIG_TOOL"}}},{"index":0,"id":"other"}]}}]})"));
    CHECK(!failed.ok());
    CHECK(failed.status().message().find("conflicting IDs") != std::string_view::npos);
    CHECK(rollback
              .feed(std::string_view(
                  R"({"id":"r","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]})"))
              .ok());
    auto finished = rollback.flush();
    CHECK_MSG(finished.ok(), std::string(finished.status().message()));
    const Block* rolled_block = nullptr;
    for (const auto& event : *finished) {
        if (const auto* start = std::get_if<ContentBlockStart>(&event)) {
            if (std::holds_alternative<ToolUseBlock>(start->block)) rolled_block = &start->block;
        }
    }
    CHECK(rolled_block != nullptr);
    CHECK(!std::get_if<ToolUseBlock>(rolled_block)->signature.has_value());
    CHECK(rollback.signature_bindings().empty());
    CHECK(rollback.losses().empty());
}

void encode_tests() {
    const Request req = signed_chat_request();

    // Legacy behavior: gemini_compat_output alone writes the signature.
    Options compat;
    compat.gemini_compat_output = true;
    auto legacy_compat = chatcompletions::encode_request(req, compat);
    CHECK_MSG(legacy_compat.ok(), std::string(legacy_compat.status().message()));
    CHECK(legacy_compat->losses.empty());
    const auto* legacy_call = first_tool_call(legacy_compat->value);
    CHECK(legacy_call != nullptr);
    CHECK(legacy_call->find("extra_content") != nullptr);

    // Without compat the existing loss is kept and the gate is not applied
    // per block.
    auto legacy_standard = chatcompletions::encode_request(req);
    CHECK(legacy_standard.ok());
    CHECK(legacy_standard->losses.size() == 1);
    CHECK(legacy_standard->losses[0].detail.find("gemini_compat_output") != std::string::npos);
    const auto* standard_call = first_tool_call(legacy_standard->value);
    CHECK(standard_call != nullptr);
    CHECK(standard_call->find("extra_content") == nullptr);

    Options declared;
    declared.gemini_compat_output = true;
    declared.signatures.expected_origin = std::string(SIGNATURE_ORIGIN_GENERATE_CONTENT);
    auto declared_res = chatcompletions::encode_request(req, declared);
    CHECK(declared_res.ok());
    CHECK(declared_res->losses.empty());
    auto cmp = vectest::compare_json(legacy_compat->value, declared_res->value);
    CHECK_MSG(cmp.ok(), std::string(cmp.message()));

    Options foreign;
    foreign.gemini_compat_output = true;
    foreign.signatures.expected_origin = std::string(SIGNATURE_ORIGIN_ANTHROPIC);
    auto rejected = chatcompletions::encode_request(req, foreign);
    CHECK(rejected.ok());
    CHECK(rejected->losses.size() == 1);
    CHECK(rejected->losses[0].path == "messages[1].content[0].signature");
    CHECK(rejected->losses[0].field == "signature");
    CHECK(rejected->losses[0].reason == "unmapped-field");
    CHECK(rejected->losses[0].detail ==
          "signature origin \"anthropic\" is not accepted by target \"chatcompletions\"");
    const auto* rejected_call = first_tool_call(rejected->value);
    CHECK(rejected_call != nullptr);
    CHECK(rejected_call->find("extra_content") == nullptr);
    CHECK(json::serialize(rejected->value).find("SIG_CALL") == std::string::npos);

    Options unknown;
    unknown.gemini_compat_output = true;
    unknown.signatures.expected_origin = std::string("google");
    auto unknown_res = chatcompletions::encode_request(req, unknown);
    CHECK(unknown_res.ok());
    CHECK(unknown_res->losses.size() == 1);
    CHECK(unknown_res->losses[0].detail ==
          "signature origin \"unknown\" is not accepted by target \"chatcompletions\"");

    Options empty;
    empty.gemini_compat_output = true;
    empty.signatures.bindings = std::vector<SignatureBinding>{};
    auto unverified = chatcompletions::encode_request(req, empty);
    CHECK(unverified.ok());
    CHECK(unverified->losses.size() == 1);
    CHECK(unverified->losses[0].detail ==
          "signature origin is not verified for target \"chatcompletions\"");
    const auto* unverified_call = first_tool_call(unverified->value);
    CHECK(unverified_call != nullptr);
    CHECK(unverified_call->find("extra_content") == nullptr);

    const auto block = req.messages[1].content[0];
    auto binding = bind_signature(SIGNATURE_ORIGIN_GENERATE_CONTENT, request_signature_ref(1, 0),
                                  block);
    CHECK(binding.has_value());
    Options exact;
    exact.gemini_compat_output = true;
    exact.signatures.bindings = std::vector<SignatureBinding>{*binding};
    auto replay = chatcompletions::encode_request(req, exact);
    CHECK(replay.ok());
    CHECK(replay->losses.empty());
    const auto* replay_call = first_tool_call(replay->value);
    CHECK(replay_call != nullptr);
    CHECK(replay_call->find("extra_content") != nullptr);

    Options moved;
    moved.gemini_compat_output = true;
    moved.signatures.bindings =
        std::vector<SignatureBinding>{binding->at(request_signature_ref(1, 1))};
    auto moved_res = chatcompletions::encode_request(req, moved);
    CHECK(moved_res.ok());
    CHECK(moved_res->losses.size() == 1);
    CHECK(moved_res->losses[0].detail ==
          "signature origin is not verified for target \"chatcompletions\"");

    // A stale binding never falls back to the declaration.
    const Request changed = chat_request(
        {Block{make_tool("call_1", "weather", "{}", std::string("SIG_CALL"))}});
    Options stale;
    stale.gemini_compat_output = true;
    stale.signatures.bindings = std::vector<SignatureBinding>{*binding};
    stale.signatures.expected_origin = std::string(SIGNATURE_ORIGIN_GENERATE_CONTENT);
    auto stale_res = chatcompletions::encode_request(changed, stale);
    CHECK(stale_res.ok());
    CHECK(stale_res->losses.size() == 1);
    CHECK(stale_res->losses[0].detail == "signature binding does not match this block");
    const auto* stale_call = first_tool_call(stale_res->value);
    CHECK(stale_call != nullptr);
    CHECK(stale_call->find("extra_content") == nullptr);

    Options duplicate;
    duplicate.gemini_compat_output = true;
    duplicate.signatures.bindings = std::vector<SignatureBinding>{*binding, *binding};
    auto duplicate_res = chatcompletions::encode_request(req, duplicate);
    CHECK(!duplicate_res.ok());
    CHECK(duplicate_res.status().message().find("duplicate signature binding") !=
          std::string_view::npos);

    // Text signatures keep the existing legacy loss under a gate.
    TextBlock signed_text{"Checking"};
    signed_text.signature = std::string("SIG_TEXT");
    const Request mixed = chat_request(
        {Block{signed_text},
         Block{make_tool("call_1", "weather", "{\"city\":\"Paris\"}", std::string("SIG_CALL"))}});
    auto mixed_res = chatcompletions::encode_request(mixed, declared);
    CHECK(mixed_res.ok());
    CHECK(mixed_res->losses.size() == 1);
    CHECK(mixed_res->losses[0].path == "messages[1].content[0].signature");
    CHECK(mixed_res->losses[0].reason == "unmapped-field");
    CHECK(mixed_res->losses[0].detail.find("no signature field") != std::string::npos);
    const auto* mixed_call = first_tool_call(mixed_res->value);
    CHECK(mixed_call != nullptr);
    CHECK(mixed_call->find("extra_content") != nullptr);

    // Strict-schema composition.
    Request strict_req = req;
    ResponseFormat format;
    format.type = "json_schema";
    format.name = "n";
    format.schema = parse_json(R"({"type":"object","properties":{"x":{"type":"string"}}})");
    Params params;
    params.response_format = format;
    strict_req.params = params;
    auto strict_ok = chatcompletions::encode_request_strict_schema(strict_req, declared);
    CHECK_MSG(strict_ok.ok(), std::string(strict_ok.status().message()));
    CHECK(strict_ok->value.has_value());
    CHECK(strict_ok->losses.empty());
    CHECK(json::serialize(*strict_ok->value).find("SIG_CALL") != std::string::npos);
    auto strict_rejected = chatcompletions::encode_request_strict_schema(strict_req, empty);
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
    bad_tool.input_schema = parse_json(R"({"type":"banana"})");
    refused_req.tools = std::vector<Tool>{bad_tool};
    Options refused_opts;
    refused_opts.gemini_compat_output = true;
    refused_opts.signatures.bindings = std::vector<SignatureBinding>{};
    auto refused = chatcompletions::encode_request_strict_schema(refused_req, refused_opts);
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
        chatcompletions::encode_request_strict_schema(precedence_req, refused_opts);
    CHECK(!precedence.ok());
    CHECK(precedence.status().message().find("invalid compaction content") !=
          std::string_view::npos);
}

void staged_rollback_tests() {
    Options opts;
    opts.signatures.bindings = std::vector<SignatureBinding>{};
    opts.signatures.expected_origin = std::string(SIGNATURE_ORIGIN_GENERATE_CONTENT);
    StreamDecoder decoder(opts);
    CHECK(decoder
              .feed(std::string_view(
                  R"({"id":"r","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":0,"id":"c","extra_content":{"google":{"thought_signature":"T"}}}]}}]})"))
              .ok());
    auto failed = decoder.feed(std::string_view(
        R"({"id":"r","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":0,"type":"function","function":{"name":"f","arguments":"{}"}},{"index":5,"id":"x"}]}}]})"));
    CHECK(!failed.ok());
    CHECK(failed.status().message().find("consecutive") != std::string_view::npos);
    CHECK(decoder
              .feed(std::string_view(
                  R"({"id":"r","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":0,"type":"function","function":{"name":"f","arguments":"{}"}}]}}]})"))
              .ok());
    CHECK(decoder
              .feed(std::string_view(
                  R"({"id":"r","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]})"))
              .ok());
    auto flushed = decoder.flush();
    CHECK_MSG(flushed.ok(), std::string(flushed.status().message()));
    const Block* tool_block = nullptr;
    for (const auto& event : *flushed) {
        if (const auto* start = std::get_if<ContentBlockStart>(&event)) {
            if (std::holds_alternative<ToolUseBlock>(start->block)) tool_block = &start->block;
        }
    }
    CHECK(tool_block != nullptr);
    const auto* call = std::get_if<ToolUseBlock>(tool_block);
    CHECK(call != nullptr);
    CHECK(call->signature.has_value());
    CHECK(*call->signature == "T");
    const auto bindings = decoder.signature_bindings();
    CHECK(bindings.size() == 1);
    CHECK(bindings[0].signature_fingerprint == signature_fingerprint("T"));
    CHECK(bindings[0].call_fingerprint == call_fingerprint("f", "{}"));
    CHECK(decoder.losses().empty());
}

void duplicate_finish_rollback_tests() {
    Options opts;
    opts.signatures.bindings = std::vector<SignatureBinding>{};
    opts.signatures.expected_origin = std::string(SIGNATURE_ORIGIN_GENERATE_CONTENT);
    StreamDecoder decoder(opts);
    CHECK(decoder
              .feed(std::string_view(
                  R"({"id":"r","model":"m","choices":[{"index":0,"finish_reason":null,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"weather","arguments":"{}"}}]}}]})"))
              .ok());
    CHECK(decoder
              .feed(std::string_view(
                  R"({"id":"r","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]})"))
              .ok());
    auto failed = decoder.feed(std::string_view(
        R"({"id":"r","model":"m","choices":[{"index":0,"finish_reason":"tool_calls","delta":{"tool_calls":[{"index":0,"extra_content":{"google":{"thought_signature":"SIG_TOOL"}}}]}}]})"));
    CHECK(!failed.ok());
    CHECK(failed.status().message().find("duplicate finish_reason") != std::string_view::npos);
    auto flushed = decoder.flush();
    CHECK_MSG(flushed.ok(), std::string(flushed.status().message()));
    const Block* tool_block = nullptr;
    for (const auto& event : *flushed) {
        if (const auto* start = std::get_if<ContentBlockStart>(&event)) {
            if (std::holds_alternative<ToolUseBlock>(start->block)) tool_block = &start->block;
        }
    }
    CHECK(tool_block != nullptr);
    CHECK(!std::get_if<ToolUseBlock>(tool_block)->signature.has_value());
    CHECK(decoder.signature_bindings().empty());
    CHECK(decoder.losses().empty());
}

}  // namespace

int main() {
    decode_tests();
    stream_tests();
    encode_tests();
    staged_rollback_tests();
    duplicate_finish_rollback_tests();
    std::printf("test_signature_chatcompletions: all checks passed\n");
    return 0;
}
