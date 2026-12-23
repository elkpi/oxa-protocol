// Codec alignment tests against the normative spec/01 §8 examples, plus the
// event-stream invariant checker tests (INV-1, INV-5, INV-6).

#include "oxa/ir.hpp"
#include "oxa/schema_dialect.hpp"
#include "test_util.hpp"

using namespace oxa::ir;
using oxa::json::Value;

namespace {

const char* kSpecRequest = R"({
  "specVersion": "0.1.0",
  "model": "claude-sonnet-4-5",
  "system": [{ "type": "text", "text": "You are a concise assistant." }],
  "messages": [
    { "role": "user", "content": [
      { "type": "text", "text": "What is the weather in Paris?" }
    ]},
    { "role": "assistant", "content": [
      { "type": "text", "text": "Let me check." },
      { "type": "tool_use", "id": "toolu_01", "name": "get_weather",
        "input": "{\"city\":\"Paris\"}" }
    ]},
    { "role": "user", "content": [
      { "type": "tool_result", "tool_use_id": "toolu_01", "content": [
        { "type": "text", "text": "18 C, clear" }
      ] }
    ]}
  ],
  "tools": [
    { "name": "get_weather", "description": "Current weather for a city",
      "input_schema": { "type": "object",
        "properties": { "city": { "type": "string" } },
        "required": ["city"] } }
  ],
  "tool_choice": { "mode": "auto" },
  "params": { "temperature": 0.7, "max_tokens": 1024 }
})";

const char* kSpecResponse = R"({
  "specVersion": "0.1.0",
  "id": "msg_017Y2hvcv",
  "model": "claude-sonnet-4-5",
  "content": [
    { "type": "text", "text": "It is 18 C and clear in Paris." }
  ],
  "stop_reason": "end_turn",
  "usage": { "input_tokens": 120, "output_tokens": 12 }
})";

const char* kSpecEventStream = R"({
  "specVersion": "0.1.0",
  "events": [
    { "type": "message_start", "id": "msg_017Y2hvcv", "model": "claude-sonnet-4-5" },
    { "type": "content_block_start", "index": 0,
      "block": { "type": "text", "text": "" } },
    { "type": "content_block_delta", "index": 0,
      "delta": { "type": "text_delta", "text": "It is 18 C" } },
    { "type": "content_block_delta", "index": 0,
      "delta": { "type": "text_delta", "text": " and clear in Paris." } },
    { "type": "content_block_stop", "index": 0 },
    { "type": "message_delta", "stop_reason": "end_turn",
      "usage": { "input_tokens": 120, "output_tokens": 12 } },
    { "type": "message_done" }
  ]
})";

void codec_tests() {
    // The standard fields must survive an IR document round trip, including
    // an explicit zero in the cache-write retention breakdown.
    {
        auto wire = oxa::json::parse(R"({
          "specVersion":"0.3.0","id":"r","model":"m",
          "content":[
            {"type":"thinking","thinking":"step","kind":"reasoning_text"},
            {"type":"text","text":"answer","phase":"final_answer"},
            {"type":"refusal","refusal":"no","phase":"commentary"}
          ],
          "stop_reason":"end_turn",
          "usage":{"input_tokens":4,"output_tokens":2,
            "input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0,
              "cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":3}}}
        })");
        CHECK(wire.ok());
        auto response = load_response(*wire);
        CHECK(response.ok());
        CHECK(oxa::json::structurally_equal(*wire, dump_response(*response)));
    }
    {
        for (const auto* text : {
                 R"({"type":"text","text":"x","phase":"draft"})",
                 R"({"type":"refusal","refusal":"x","phase":3})",
                 R"({"type":"thinking","thinking":"x","kind":"unknown"})"}) {
            auto block = oxa::json::parse(text);
            CHECK(block.ok());
            CHECK(!load_block(*block).ok());
        }
    }
    {
        for (const auto* details : {
                 R"({"cached_tokens":0,"cache_write_tokens":-1})",
                 R"({"cached_tokens":0,"cache_write_tokens_details":{"ttl_30m_tokens":true}})",
                 R"({"cached_tokens":0,"cache_write_tokens_details":[]})",
                 R"({"cache_write_tokens":1})"}) {
            const std::string text = std::string(R"({"specVersion":"0.3.0","id":"r","model":"m","content":[],"stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0,"input_tokens_details":)") + details + "}}";
            auto wire = oxa::json::parse(text);
            CHECK(wire.ok());
            CHECK(!load_response(*wire).ok());
        }
    }
    {
        TextBlock invalid{"x"};
        invalid.phase = "draft";
        ToolResultBlock result{"call", {BlockHolder{invalid}}};
        CHECK(!validate_block_standard_fields(result, "content[0]").ok());
        invalid.phase = "commentary";
        result.content[0].block = invalid;
        CHECK(validate_block_standard_fields(result, "content[0]").ok());
        CHECK(phase_omissions("content[0].phase", invalid.phase).size() == 1);
        Usage usage;
        usage.input_tokens_details = InputTokensDetails{0};
        usage.input_tokens_details->cache_write_tokens = 0;
        usage.input_tokens_details->cache_write_tokens_details = CacheWriteTokensDetails{};
        CHECK(validate_usage(usage).ok());
        CHECK(cache_write_usage_omissions(usage).size() == 2);
        usage.input_tokens_details->cache_write_tokens_details->ttl_12h_tokens = -1;
        CHECK(!validate_usage(usage).ok());
    }
    auto req_parsed = oxa::json::parse(kSpecRequest);
    CHECK(req_parsed.ok());
    auto req_res = load_request(*req_parsed);
    CHECK(req_res.ok());
    auto req_expected = *req_parsed;
    req_expected.set("specVersion", Value::string("0.3.0"));
    CHECK(oxa::json::structurally_equal(req_expected, dump_request(*req_res)));

    auto resp_parsed = oxa::json::parse(kSpecResponse);
    CHECK(resp_parsed.ok());
    auto resp_res = load_response(*resp_parsed);
    CHECK(resp_res.ok());
    auto response_expected = *resp_parsed;
    response_expected.set("specVersion", Value::string("0.3.0"));
    CHECK(oxa::json::structurally_equal(response_expected, dump_response(*resp_res)));

    auto events_parsed = oxa::json::parse(kSpecEventStream);
    CHECK(events_parsed.ok());
    auto events_res = load_event_stream(*events_parsed);
    CHECK(events_res.ok());
    CHECK(events_res->size() == 7);
    CHECK(std::holds_alternative<MessageStart>((*events_res)[0]));
    auto events_expected = *events_parsed;
    events_expected.set("specVersion", Value::string("0.3.0"));
    CHECK(oxa::json::structurally_equal(events_expected, dump_event_stream(*events_res)));

    std::string bad = std::string(kSpecResponse);
    bad.replace(bad.find("0.1.0"), 5, "9.9.9");
    auto bad_parsed = oxa::json::parse(bad);
    CHECK(bad_parsed.ok());
    auto bad_res = load_response(*bad_parsed);
    CHECK(!bad_res.ok());
    CHECK(bad_res.code() == oxa::StatusCode::kInvalidArgument);

    // Spec 2.0 documents dual-read the 0.1.0 contract and emit 0.2.0.
    {
        auto request_v2 = oxa::json::parse(R"({
            "specVersion":"0.2.0",
            "model":"m",
            "messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"reason","signature":"opaque"}]}],
            "params":{"reasoning_effort":"high"}
        })");
        CHECK(request_v2.ok());
        auto request = load_request(*request_v2);
        CHECK_MSG(request.ok(), std::string(request.status().message()));
        if (request.ok()) {
            auto encoded = dump_request(*request);
            CHECK(encoded.find("specVersion")->as_string() == "0.3.0");
            auto expected = *request_v2; expected.set("specVersion", Value::string("0.3.0"));
            CHECK(oxa::json::structurally_equal(expected, encoded));
        }

        auto response_v2 = oxa::json::parse(R"({
            "specVersion":"0.2.0",
            "id":"r",
            "model":"m",
            "content":[],
            "stop_reason":"end_turn",
            "usage":{"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":0,
                "input_tokens_details":{"cached_tokens":0},
                "output_tokens_details":{"reasoning_tokens":1}}
        })");
        CHECK(response_v2.ok());
        auto response = load_response(*response_v2);
        CHECK_MSG(response.ok(), std::string(response.status().message()));
        if (response.ok()) {
            auto encoded = dump_response(*response);
            auto expected = *response_v2; expected.set("specVersion", Value::string("0.3.0"));
            CHECK(oxa::json::structurally_equal(expected, encoded));
        }

        auto stream_v2 = oxa::json::parse(R"({
            "specVersion":"0.2.0",
            "events":[
                {"type":"message_start","id":"m","model":"model"},
                {"type":"content_block_start","index":0,"block":{"type":"thinking","thinking":""}},
                {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","text":"reason"}},
                {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"opaque"}},
                {"type":"content_block_stop","index":0},
                {"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":2}},
                {"type":"message_done"}
            ]
        })");
        CHECK(stream_v2.ok());
        auto events = load_event_stream(*stream_v2);
        CHECK_MSG(events.ok(), std::string(events.status().message()));
        if (events.ok()) {
            auto expected = *stream_v2; expected.set("specVersion", Value::string("0.3.0"));
            CHECK(oxa::json::structurally_equal(expected, dump_event_stream(*events)));
        }
    }

    // ResponseFormat round-trips in request params without rewriting schema values.
    {
        auto request_with_format = oxa::json::parse(R"({
            "specVersion":"0.2.0",
            "model":"m",
            "messages":[{"role":"user","content":[{"type":"text","text":"json please"}]}],
            "params":{"response_format":{"type":"json_schema","name":"result",
                "description":"result schema","schema":{"type":"object","x-order":[2,1]},"strict":false}}
        })");
        CHECK(request_with_format.ok());
        auto request = load_request(*request_with_format);
        CHECK(request.ok());
        if (request.ok()) {
            auto encoded = dump_request(*request);
            auto expected = *request_with_format;
            expected.set("specVersion", Value::string("0.3.0"));
            CHECK(oxa::json::structurally_equal(expected, encoded));
        }
    }

    // Block discriminant shapes are pinned.
    {
        auto bp = oxa::json::parse(R"({"type":"text","text":"hi"})");
        CHECK(bp.ok());
        auto b = load_block(*bp);
        CHECK(b.ok());
        CHECK(std::holds_alternative<TextBlock>(*b));
        CHECK(oxa::json::structurally_equal(*bp, dump_block(*b)));
    }
    {
        auto bp = oxa::json::parse(R"({"type":"image","url":"https://e.com/c.png"})");
        CHECK(bp.ok());
        auto b = load_block(*bp);
        CHECK(b.ok());
        CHECK(std::holds_alternative<ImageBlock>(*b));
    }
    {
        auto bp = oxa::json::parse(R"({"type":"tool_use","id":"c1","name":"f","input":"{}"})");
        CHECK(bp.ok());
        auto b = load_block(*bp);
        CHECK(b.ok());
        CHECK(std::holds_alternative<ToolUseBlock>(*b));
        CHECK(std::get<ToolUseBlock>(*b).input == "{}");
    }

    // Custom tools preserve their distinct string/list shapes and opaque input text.
    {
        const std::string custom_raw = "print(\"你好\")\r\nnot JSON\t";
        Value call = Value::object();
        call.set("type", Value::string("custom_tool_use"));
        call.set("id", Value::string("call_custom"));
        call.set("name", Value::string("code_exec"));
        call.set("input", Value::string(custom_raw));
        auto parsed_call = load_block(call);
        CHECK(parsed_call.ok());
        CHECK(std::holds_alternative<CustomToolUseBlock>(*parsed_call));
        CHECK(oxa::json::structurally_equal(call, dump_block(*parsed_call)));
        Value missing_input = call; missing_input.as_object().erase("input");
        CHECK(!load_block(missing_input).ok());

        auto output_string = oxa::json::parse(R"({"type":"custom_tool_result","tool_use_id":"call_custom","output":""})");
        auto output_list = oxa::json::parse(R"({"type":"custom_tool_result","tool_use_id":"call_custom","output":[]})");
        CHECK(output_string.ok() && output_list.ok());
        auto loaded_string = load_block(*output_string); auto loaded_list = load_block(*output_list);
        CHECK(loaded_string.ok() && loaded_list.ok());
        CHECK(oxa::json::structurally_equal(*output_string, dump_block(*loaded_string)));
        CHECK(oxa::json::structurally_equal(*output_list, dump_block(*loaded_list)));
        auto nested = oxa::json::parse(R"({"type":"custom_tool_result","tool_use_id":"c","output":[{"type":"thinking","thinking":"x"}]})");
        CHECK(nested.ok() && !load_block(*nested).ok());

        auto custom_request = oxa::json::parse(R"({"specVersion":"0.2.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"go"}]}],"tools":[{"type":"custom","name":"code_exec","format":{"type":"grammar","syntax":"lark","definition":"start: \"hi\""}}],"tool_choice":{"mode":"tool","name":"code_exec","tool_type":"custom"}})");
        CHECK(custom_request.ok());
        auto request = load_request(*custom_request);
        CHECK(request.ok());
        if (request.ok()) {
            custom_request->set("specVersion", Value::string("0.3.0"));
            CHECK(oxa::json::structurally_equal(*custom_request, dump_request(*request)));
        }
        auto invalid_tool = oxa::json::parse(R"({"specVersion":"0.2.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"x"}]}],"tools":[{"type":"custom","name":"x","input_schema":{}}]})");
        CHECK(invalid_tool.ok() && !load_request(*invalid_tool).ok());

        auto delta = oxa::json::parse(R"({"type":"content_block_delta","index":0,"delta":{"type":"custom_tool_input_delta","text":""}})");
        CHECK(delta.ok()); auto parsed_delta = load_event(*delta);
        CHECK(parsed_delta.ok());
        CHECK(oxa::json::structurally_equal(*delta, dump_event(*parsed_delta)));
        auto missing_delta = oxa::json::parse(R"({"type":"content_block_delta","index":0,"delta":{"type":"custom_tool_input_delta"}})");
        auto null_delta = oxa::json::parse(R"({"type":"content_block_delta","index":0,"delta":{"type":"custom_tool_input_delta","text":null}})");
        CHECK(missing_delta.ok() && null_delta.ok());
        CHECK(!load_event(*missing_delta).ok() && !load_event(*null_delta).ok());
    }

    // Absent and zero are distinct in params.
    {
        auto rp = oxa::json::parse(R"({
            "specVersion": "0.1.0",
            "model": "m",
            "messages": [{ "role": "user", "content": [{ "type": "text", "text": "hi" }] }],
            "params": { "max_tokens": 0 }
        })");
        CHECK(rp.ok());
        auto r_res = load_request(*rp);
        CHECK(r_res.ok());
        const Request& r = *r_res;
        CHECK(r.params.has_value());
        CHECK(r.params->max_tokens.has_value());
        CHECK(*r.params->max_tokens == 0);
        CHECK(!r.params->temperature.has_value());
        Value out = dump_request(r);
        const Value* p = out.find("params");
        CHECK(p != nullptr);
        const Value* mt = p->find("max_tokens");
        CHECK(mt != nullptr && mt->is_int() && mt->as_int() == 0);
        CHECK(p->find("temperature") == nullptr);
    }

    // Strict type error checking (no silent defaults)
    {
        // message_start with numeric id/model must be rejected
        auto ep1 = oxa::json::parse(R"({"type":"message_start","id":7,"model":"m"})");
        CHECK(ep1.ok());
        CHECK(!load_event(*ep1).ok());

        // content_block_start with string index must be rejected
        auto ep2 = oxa::json::parse(R"({"type":"content_block_start","index":"0","block":{"type":"text","text":""}})");
        CHECK(ep2.ok());
        CHECK(!load_event(*ep2).ok());

        // message_delta with string usage tokens must be rejected
        auto ep3 = oxa::json::parse(R"({"type":"message_delta","stop_reason":"end_turn","usage":{"input_tokens":"4","output_tokens":2}})");
        CHECK(ep3.ok());
        CHECK(!load_event(*ep3).ok());

        // unknown delta discriminant must be rejected
        auto ep4 = oxa::json::parse(R"({"type":"content_block_delta","index":0,"delta":{"type":"unknown_delta","text":"hi"}})");
        CHECK(ep4.ok());
        CHECK(!load_event(*ep4).ok());

        // unknown block discriminant must be rejected
        auto bp = oxa::json::parse(R"({"type":"unknown_block"})");
        CHECK(bp.ok());
        CHECK(!load_block(*bp).ok());

        // text block with non-string text must be rejected
        auto bp2 = oxa::json::parse(R"({"type":"text","text":123})");
        CHECK(bp2.ok());
        CHECK(!load_block(*bp2).ok());

        // tool_result with non-array content must be rejected
        auto bp3 = oxa::json::parse(R"({"type":"tool_result","tool_use_id":"t1","content":"not an array"})");
        CHECK(bp3.ok());
        CHECK(!load_block(*bp3).ok());

        // request with non-array messages must be rejected
        auto rp_bad = oxa::json::parse(R"({"specVersion":"0.1.0","model":"m","messages":"not array"})");
        CHECK(rp_bad.ok());
        CHECK(!load_request(*rp_bad).ok());
    }
}

// ---- checker helpers -------------------------------------------------------

Event start() { return MessageStart{"m", "model"}; }
Event done() { return MessageDone{}; }
Event text_start(std::int64_t i) { return ContentBlockStart{i, TextBlock{""}}; }
Event text_delta(std::int64_t i, std::string t) {
    return ContentBlockDelta{i, TextDelta{std::move(t)}};
}
Event tool_start(std::int64_t i, std::string input) {
    return ContentBlockStart{i, ToolUseBlock{"call_1", "get_weather", std::move(input)}};
}
Event input_delta(std::int64_t i, std::string frag) {
    return ContentBlockDelta{i, InputJsonDelta{std::move(frag)}};
}
Event block_stop(std::int64_t i) { return ContentBlockStop{i}; }
Event msg_delta(std::string stop, std::optional<std::string> seq = std::nullopt) {
    return MessageDelta{std::move(stop), std::move(seq), Usage{}};
}

void assert_rejects(std::vector<Event> events, std::size_t event_index, const char* fragment) {
    oxa::Status s = validate_event_stream(events);
    CHECK(!s.ok());
    std::string prefix = "event " + std::to_string(event_index) + ":";
    CHECK_MSG(s.message().find(prefix) != std::string_view::npos, std::string(s.message()));
    CHECK_MSG(s.message().find(fragment) != std::string_view::npos, std::string(s.message()));
}

// ---- part-level signature (spec/01 §3.4, §5.2; since 3.4.0) -----------------

Event signature_delta(std::int64_t i) {
    return ContentBlockDelta{i, SignatureDelta{"sig"}};
}

void part_signature_tests() {
    // A signature on a text or tool_use block survives the canonical IR JSON.
    for (const char* doc : {
        R"({"type":"text","text":"hi","signature":"text-sig"})",
        R"({"type":"tool_use","id":"c","name":"f","input":"{}","signature":"call-sig"})"}) {
        auto value = oxa::json::parse(doc);
        CHECK(value.ok());
        auto response_block = load_block(*value);
        CHECK(response_block.ok());
        CHECK(oxa::json::structurally_equal(dump_block(*response_block), *value));
        auto request_block = load_request_block(*value);
        CHECK(request_block.ok());
        CHECK(oxa::json::structurally_equal(dump_request_block(*request_block), *value));
    }
    // An absent signature emits no key.
    auto unsigned_doc = oxa::json::parse(R"({"type":"text","text":"hi"})");
    CHECK(unsigned_doc.ok());
    auto unsigned_block = load_block(*unsigned_doc);
    CHECK(unsigned_block.ok());
    CHECK(dump_block(*unsigned_block).find("signature") == nullptr);

    // A start-block signature and one later delta are separately permitted.
    TextBlock signed_text{""};
    signed_text.signature = "start";
    CHECK(validate_event_stream({start(), ContentBlockStart{0, signed_text}, signature_delta(0),
                                 block_stop(0), msg_delta(std::string(STOP_END_TURN)), done()}).ok());
    const Event citation = ContentBlockDelta{0, CitationDelta{TextCitation{"openai", R"({"type":"url_citation"})"}}};
    CHECK(validate_event_stream({start(), text_start(0), citation, signature_delta(0), block_stop(0),
                                 msg_delta(std::string(STOP_END_TURN)), done()}).ok());
    assert_rejects({start(), text_start(0), signature_delta(0), citation, block_stop(0),
                    msg_delta(std::string(STOP_END_TURN)), done()}, 3, "after signature_delta");

    // One trailing signature_delta closes a text or tool_use block.
    CHECK(validate_event_stream_for_encoder({start(), text_start(0), signature_delta(0), block_stop(0),
                                             msg_delta(std::string(STOP_END_TURN)), done()})
              .ok());
    CHECK(validate_event_stream_for_encoder({start(), tool_start(0, "{}"), input_delta(0, "{}"),
                                             signature_delta(0), block_stop(0),
                                             msg_delta(std::string(STOP_TOOL_USE)), done()})
              .ok());
    // Nothing may follow it, nor may a second one arrive.
    assert_rejects({start(), text_start(0), signature_delta(0), text_delta(0, "late"), block_stop(0),
                    msg_delta(std::string(STOP_END_TURN)), done()},
                   3, "after signature_delta");
    assert_rejects({start(), tool_start(0, "{}"), input_delta(0, "{}"), signature_delta(0),
                    input_delta(0, "{}"), block_stop(0), msg_delta(std::string(STOP_TOOL_USE)), done()},
                   4, "after signature_delta");
    assert_rejects({start(), text_start(0), signature_delta(0), signature_delta(0), block_stop(0),
                    msg_delta(std::string(STOP_END_TURN)), done()},
                   3, "multiple signatures");
    assert_rejects({start(), tool_start(0, "{}"), signature_delta(0), signature_delta(0),
                    block_stop(0), msg_delta(std::string(STOP_TOOL_USE)), done()},
                   3, "multiple signatures");
}

void checker_tests() {
    CHECK(validate_event_stream({start(), text_start(0), text_delta(0, "hello"), block_stop(0),
                                 msg_delta(std::string(STOP_END_TURN)), done()}).ok());

    CHECK(validate_event_stream({
              start(),
              ContentBlockStart{0, ThinkingBlock{"", std::nullopt}},
              ContentBlockDelta{0, ThinkingDelta{"reason"}},
              ContentBlockDelta{0, SignatureDelta{"opaque"}},
              block_stop(0),
              msg_delta(std::string(STOP_END_TURN)),
              done(),
          })
              .ok());
    assert_rejects({start(), ContentBlockStart{0, ThinkingBlock{"", std::nullopt}},
                    ContentBlockDelta{0, SignatureDelta{"opaque"}},
                    ContentBlockDelta{0, ThinkingDelta{"late"}}, block_stop(0),
                    msg_delta(std::string(STOP_END_TURN)), done()},
                   3, "thinking delta after signature_delta");
    assert_rejects({start(), ContentBlockStart{0, ThinkingBlock{"", std::nullopt}},
                    ContentBlockDelta{0, SignatureDelta{"one"}},
                    ContentBlockDelta{0, SignatureDelta{"two"}}, block_stop(0),
                    msg_delta(std::string(STOP_END_TURN)), done()},
                   3, "multiple signatures");

    CHECK(validate_event_stream({start(), text_start(0), text_delta(0, "hello"), block_stop(0),
                                 tool_start(1, "{\"x\":1"), input_delta(1, ""),
                                 input_delta(1, "{\"x\":1"), block_stop(1),
                                 msg_delta(std::string(STOP_TOOL_USE)), done()}).ok());

    CHECK(validate_event_stream({start(), tool_start(0, ""), block_stop(0),
                                 msg_delta(std::string(STOP_TOOL_USE)), done()}).ok());
    CHECK(validate_event_stream({start(),
        ContentBlockStart{0, CustomToolUseBlock{"c", "code_exec", "arbitrary"}},
        ContentBlockDelta{0, CustomToolInputDelta{"arbitrary"}}, block_stop(0),
        msg_delta(std::string(STOP_TOOL_USE)), done()}).ok());
    assert_rejects({start(), ContentBlockStart{0, CustomToolUseBlock{"c", "code_exec", "x"}},
                    ContentBlockDelta{0, InputJsonDelta{"x"}}, block_stop(0),
                    msg_delta(std::string(STOP_TOOL_USE)), done()}, 2, "delta type");

    CHECK(validate_event_stream({start(), msg_delta(std::string(STOP_STOP_SEQUENCE), "END"), done()}).ok());

    // Strict check rejects synthesized tool input; encoder validation accepts.
    {
        std::vector<Event> events = {start(), tool_start(0, "{\"x\":1}"), block_stop(0),
                                     msg_delta(std::string(STOP_TOOL_USE)), done()};
        assert_rejects(events, 2, "without input_json_delta fragments");
        CHECK(validate_event_stream_for_encoder(events).ok());
    }

    assert_rejects({msg_delta(std::string(STOP_END_TURN)), done()}, 0, "message_start");
    assert_rejects({start(), text_start(0), text_start(1), block_stop(0),
                    msg_delta(std::string(STOP_END_TURN)), done()},
                   2, "open block");
    assert_rejects({start(), text_start(1), block_stop(1), msg_delta(std::string(STOP_END_TURN)),
                    done()},
                   1, "index");
    assert_rejects({start(), tool_start(0, "{}"), text_delta(0, "hello"), block_stop(0),
                    msg_delta(std::string(STOP_TOOL_USE)), done()},
                   2, "delta type");
    assert_rejects({start(), text_start(0), input_delta(0, "{}"), block_stop(0),
                    msg_delta(std::string(STOP_END_TURN)), done()},
                   2, "delta type");
    assert_rejects({start(), tool_start(0, "{\"x\":1}"), input_delta(0, "{\"x\":1"),
                    input_delta(0, "\"}"), block_stop(0), msg_delta(std::string(STOP_TOOL_USE)),
                    done()},
                   4, "concatenation");
    assert_rejects({start(), text_start(0), text_delta(1, "hi"), block_stop(0),
                    msg_delta(std::string(STOP_END_TURN)), done()},
                   2, "index");
    assert_rejects({start(), text_start(0), block_stop(1), msg_delta(std::string(STOP_END_TURN)),
                    done()},
                   2, "index");
    assert_rejects({start(), done()}, 1, "message_delta");
    assert_rejects({start(), msg_delta(std::string(STOP_END_TURN)), done(), done()}, 3,
                   "after message_done");
    assert_rejects({start()}, 1, "message_delta");
    assert_rejects({start(), msg_delta(std::string(STOP_END_TURN))}, 2, "message_done");
    assert_rejects({start(), text_start(0)}, 2, "not stopped");
    assert_rejects({start(), msg_delta(std::string(STOP_END_TURN), "END"), done()}, 1,
                   "stop_sequence");
}

void tool_strict_tests() {
    auto parsed = oxa::json::parse(R"({"specVersion":"0.2.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}],"tools":[{"name":"omitted","input_schema":{}},{"name":"non_strict","input_schema":{},"strict":false},{"name":"strict","input_schema":{},"strict":true}]})");
    CHECK(parsed.ok());
    auto request = load_request(*parsed);
    CHECK(request.ok());
    parsed->set("specVersion", Value::string("0.3.0"));
    CHECK(oxa::json::structurally_equal(*parsed, dump_request(*request)));
    auto checked = dump_request_checked(*request);
    CHECK(checked.ok());
    CHECK(oxa::json::structurally_equal(*parsed, *checked));
    for (const char* kind : {"custom", "apply_patch", "native"}) {
        auto invalid_request = *request;
        Tool invalid_tool;
        invalid_tool.type = kind;
        invalid_tool.name = kind == std::string("apply_patch") ? "" : "x";
        invalid_tool.strict = false;
        if (invalid_tool.type == "native") {
            invalid_tool.source = "anthropic";
            invalid_tool.definition = R"({"type":"provider_tool","name":"x"})";
        }
        invalid_request.tools = std::vector<Tool>{invalid_tool};
        CHECK(!dump_request_checked(invalid_request).ok());
    }
    auto invalid_conversation = *request;
    invalid_conversation.messages.clear();
    CHECK(!dump_request_checked(invalid_conversation).ok());
    auto invalid_native = *request;
    invalid_native.native.push_back({"anthropic", "disable_parallel_tool_use", "true", std::nullopt, std::nullopt});
    CHECK(!dump_request_checked(invalid_native).ok());
    for (const char* declaration : {
        R"({"type":"custom","name":"x","strict":false})",
        R"({"type":"apply_patch","strict":true})",
        R"({"type":"native","name":"x","source":"s","definition":"{\"type\":\"provider_tool\",\"name\":\"x\"}","strict":false})"}) {
        std::string doc = std::string(R"({"specVersion":"0.2.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}],"tools":[)") + declaration + "]}";
        auto invalid = oxa::json::parse(doc);
        CHECK(invalid.ok());
        CHECK(!load_request(*invalid).ok());
    }
}

void audio_request_role_tests() {
    for (const char* source : {
             R"({"type":"reference","provider":"google","reference_type":"file_uri","value":"u","media_type":"audio/"})",
             R"({"type":"reference","provider":"openai","reference_type":"file_id","value":"f","media_type":"audio/"})",
         }) {
        std::string raw = std::string(R"({"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"audio","source":)") + source + "}]}]}";
        auto parsed = oxa::json::parse(raw);
        CHECK(parsed.ok());
        CHECK(!load_request(*parsed).ok());
    }
    for (const char* document : {
             R"({"specVersion":"0.3.0","model":"m","messages":[{"role":"assistant","content":[{"type":"audio","source":{"type":"inline","media_type":"audio/wav","data":"QQ=="}}]}]})",
             R"({"specVersion":"0.3.0","model":"m","system":[{"type":"audio"}],"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]})",
         }) {
        auto parsed = oxa::json::parse(document);
        CHECK(parsed.ok());
        CHECK(!load_request(*parsed).ok());
    }
    auto mixed = oxa::json::parse(R"({"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"audio","source":{"type":"inline","media_type":"audio/wav","data":"QQ==","provider":"openai","reference_type":"file_id","value":"fixture"}}]}]})");
    CHECK(mixed.ok());
    CHECK(!load_request(*mixed).ok());
    Request request;
    request.model = "m";
    Message message;
    message.role = ROLE_ASSISTANT;
    AudioBlock audio;
    audio.source.type = "inline";
    audio.source.media_type = "audio/wav";
    audio.source.data = "QQ==";
    message.content.push_back(Block{std::move(audio)});
    request.messages.push_back(std::move(message));
    CHECK(!dump_request_checked(request).ok());
}

// N-SC-11: refusal losses follow a pre-order walk in document order. The
// shared vector suite compares losses as unordered sets, so the planners pin
// the order here instead — first on the cross-language case the other four
// planners share, then on the schemas members whose sorted map order differs
// from the order the schema arrived in.
void schema_loss_order_tests() {
    {
        auto parsed = oxa::json::parse(
            R"({"type":"OBJECT","properties":{"due":{"type":"STRING","propertyOrdering":["due"]},"note":{"type":"STRING","example":"x"},"size":{"type":"INTEGER","format":"int32"},"flag":{"type":"TYPE_UNSPECIFIED"},"odd":{"type":"STRING","x-vendor":1}},"example":{"a":1},"propertyOrdering":["due","note","size","flag","odd"]})");
        CHECK_MSG(parsed.ok(), "cross-language order case must parse");
        SchemaSite site;
        site.path = "tools[1].input_schema";
        site.schema = std::move(parsed).value();
        site.source = "gemini-schema";
        auto planned = plan_schema(site, "json-schema");
        CHECK_MSG(planned.ok(), "planner must not raise");
        const std::vector<std::pair<const char*, const char*>> want{
            {"/example", "example"},
            {"/propertyOrdering", "propertyOrdering"},
            {"/properties/due/propertyOrdering", "propertyOrdering"},
            {"/properties/note/example", "example"},
            {"/properties/size/format", "format"},
            {"/properties/flag/type", "type"},
            {"/properties/odd/x-vendor", "x-vendor"},
        };
        const auto& plan = planned.value();
        CHECK_MSG(plan.issues.size() == want.size(), "one issue per violation");
        for (std::size_t i = 0; i < want.size(); ++i) {
            CHECK_MSG(plan.issues[i].pointer == want[i].first,
                      std::string("issue ") + std::to_string(i) + " got " + plan.issues[i].pointer);
            CHECK_MSG(plan.issues[i].keyword == want[i].second,
                      std::string("issue ") + std::to_string(i) + " got " + plan.issues[i].keyword);
        }
    }
    struct Case {
        const char* schema;
        std::vector<const char*> want;
    };
    const Case cases[] = {
        {R"({"properties":{"z":{"q1":1},"m":{"q2":2},"a":{"q3":3}}})",
         {"/properties/z/q1", "/properties/m/q2", "/properties/a/q3"}},
        {R"({"$defs":{"z":{"q1":1},"a":{"q2":2}}})", {"/$defs/z/q1", "/$defs/a/q2"}},
        {R"({"patternProperties":{"z":{"q1":1},"a":{"q2":2}}})",
         {"/patternProperties/z/q1", "/patternProperties/a/q2"}},
        {R"({"dependentSchemas":{"z":{"q1":1},"a":{"q2":2}}})",
         {"/dependentSchemas/z/q1", "/dependentSchemas/a/q2"}},
    };
    for (const Case& test : cases) {
        auto parsed = oxa::json::parse(test.schema);
        CHECK_MSG(parsed.ok(), test.schema);
        SchemaSite site;
        site.path = "tools[0].input_schema";
        site.schema = std::move(parsed).value();
        site.source = "json-schema";
        auto planned = plan_schema(site, "json-schema");
        CHECK_MSG(planned.ok(), test.schema);
        const auto& plan = planned.value();
        CHECK_MSG(plan.issues.size() == test.want.size(), test.schema);
        for (std::size_t i = 0; i < test.want.size(); ++i)
            CHECK_MSG(plan.issues[i].pointer == test.want[i],
                      std::string(test.schema) + " got " + plan.issues[i].pointer);
    }
}

// --- spec/24 §5a: host keyword-subset checks (N-SC-18..22) ---

void schema_host_tests() {
    auto hosted = [](const char* schema, const char* target, const char* host) {
        SchemaSite site;
        site.path = "tools[0].input_schema";
        site.schema = *oxa::json::parse(schema);
        site.source = "json-schema";
        auto planned = plan_schema_hosted(site, target, host);
        CHECK_MSG(planned.ok(), "planner must not raise");
        return planned.value().issues;
    };
    auto issue = [](const char* pointer, const char* keyword, const char* detail) {
        return SchemaIssue{pointer, keyword, detail};
    };

    {
        auto issues = hosted(
            R"({"type":"object","properties":{"x":{"oneOf":[{"type":"string"}]}},"required":["x"],"additionalProperties":false})",
            "json-schema", "openai-strict");
        CHECK_MSG(issues.size() == 1 && issues[0] == issue("/properties/x/oneOf", "oneOf",
                                                          "schema keyword \"oneOf\" is not supported by the target host"),
                  "oneOf refused on the OpenAI host table");
        auto off = hosted(
            R"({"type":"object","properties":{"x":{"oneOf":[{"type":"string"}]}},"required":["x"],"additionalProperties":false})",
            "json-schema", "");
        CHECK_MSG(off.empty(), "check off stays clean");
    }
    {
        struct Case {
            const char* name;
            const char* schema;
            SchemaIssue want;
        };
        const Case cases[] = {
            {"root array", R"({"type":"array","items":{"type":"string"}})",
             issue("", "type", "the schema root must declare type \"object\"")},
            {"missing additionalProperties",
             R"({"type":"object","properties":{"a":{"type":"string"}},"required":["a"]})",
             issue("", "additionalProperties",
                   "schema keyword \"additionalProperties\" must be set to false on objects")},
            {"property not in required",
             R"({"type":"object","properties":{"a":{"type":"string"},"b":{"type":"number"}},"required":["a"],"additionalProperties":false})",
             issue("/properties/b", "required", "every property of an object must be listed in \"required\"")},
            {"format outside the domain",
             R"({"type":"object","properties":{"w":{"type":"string","format":"int64"}},"required":["w"],"additionalProperties":false})",
             issue("/properties/w/format", "format", "schema keyword \"format\" has an invalid value")},
            {"annotation outside the table",
             R"({"type":"object","properties":{"a":{"type":"string","title":"A"}},"required":["a"],"additionalProperties":false})",
             issue("/properties/a/title", "title", "schema keyword \"title\" is not supported by the target host")},
            {"vendor keyword outside both tables",
             R"({"type":"object","properties":{"a":{"type":"string","x-vendor":1}},"required":["a"],"additionalProperties":false})",
             issue("/properties/a/x-vendor", "x-vendor", "schema keyword \"x-vendor\" has no verified equivalent on the target schema dialect")},
            {"non-scalar enum",
             R"({"type":"object","properties":{"e":{"enum":["a",{}]}},"required":["e"],"additionalProperties":false})",
             issue("/properties/e/enum", "enum", "schema keyword \"enum\" has an invalid value")},
            {"non-scalar const",
             R"({"type":"object","properties":{"e":{"const":{}}},"required":["e"],"additionalProperties":false})",
             issue("/properties/e/const", "const", "schema keyword \"const\" has an invalid value")},
            {"external ref",
             R"({"type":"object","properties":{"x":{"$ref":"https://example.invalid/schema.json"}},"required":["x"],"additionalProperties":false})",
             issue("/properties/x/$ref", "$ref", "schema keyword \"$ref\" must be an internal reference")},
            {"root type array",
             R"({"type":["object"],"properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false})",
             issue("", "type", "the schema root must declare type \"object\"")},
            {"additionalProperties true",
             R"({"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":true})",
             issue("/additionalProperties", "additionalProperties", "schema keyword \"additionalProperties\" has an invalid value")},
        };
        for (const Case& test : cases) {
            auto issues = hosted(test.schema, "json-schema", "openai-strict");
            CHECK_MSG(issues.size() == 1 && issues[0] == test.want,
                      std::string(test.name) + ": issues != the single expected violation");
        }
        auto pass = hosted(
            R"({"$defs":{"node":{"type":"object","properties":{"value":{"type":"string"},"next":{"anyOf":[{"$ref":"#/$defs/node"},{"type":"null"}]}},"required":["value","next"],"additionalProperties":false}},"type":"object","properties":{"root":{"$ref":"#/$defs/node","description":"root"},"tags":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":5},"id":{"type":"string","format":"uuid","pattern":"^[a-f0-9-]+$"},"kind":{"const":"pii"}},"required":["root","tags","id","kind"],"additionalProperties":false})",
            "json-schema", "openai-strict");
        CHECK_MSG(pass.empty(), "Table O pass stays clean");
    }
    {
        struct Case {
            const char* name;
            const char* schema;
            SchemaIssue want;
        };
        const Case cases[] = {
            {"anyOf beside type",
             R"({"type":"object","anyOf":[{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false}],"additionalProperties":false})",
             issue("/anyOf", "anyOf", "schema keyword \"anyOf\" cannot be combined with constraint keywords")},
            {"anyOf beside ref",
             R"({"type":"object","properties":{"x":{"anyOf":[{"type":"string"}],"$ref":"#/$defs/a"}},"required":["x"],"additionalProperties":false,"$defs":{"a":{"type":"string"}}})",
             issue("/properties/x/anyOf", "anyOf", "schema keyword \"anyOf\" cannot be combined with constraint keywords")},
            {"allOf conflicting types",
             R"({"type":"object","properties":{"u":{"allOf":[{"type":"string"},{"type":"number"}]}},"required":["u"],"additionalProperties":false})",
             issue("/properties/u/allOf/1", "allOf", "schema keyword \"allOf\" cannot combine schemas with conflicting types")},
            {"allOf member holding a ref",
             R"({"type":"object","properties":{"u":{"allOf":[{"$ref":"#/definitions/x"},{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false}]}},"required":["u"],"additionalProperties":false})",
             issue("/properties/u/allOf/0/$ref", "$ref", "schema keyword \"allOf\" cannot contain a member that directly holds \"$ref\"")},
            {"minItems beyond one",
             R"({"type":"object","properties":{"i":{"type":"array","items":{"type":"string"},"minItems":2}},"required":["i"],"additionalProperties":false})",
             issue("/properties/i/minItems", "minItems", "schema keyword \"minItems\" has an invalid value")},
            {"numeric constraint",
             R"({"type":"object","properties":{"n":{"type":"number","minimum":0}},"required":["n"],"additionalProperties":false})",
             issue("/properties/n/minimum", "minimum", "schema keyword \"minimum\" is not supported by the target host")},
            {"external ref",
             R"({"type":"object","properties":{"x":{"$ref":"https://example.invalid/schema.json"}},"required":["x"],"additionalProperties":false})",
             issue("/properties/x/$ref", "$ref", "schema keyword \"$ref\" must be an internal reference")},
        };
        for (const Case& test : cases) {
            auto issues = hosted(test.schema, "json-schema", "anthropic");
            CHECK_MSG(issues.size() == 1 && issues[0] == test.want,
                      std::string(test.name) + ": issues != the single expected violation");
        }
        auto pass = hosted(
            R"({"type":"object","properties":{"c":{"const":"pii","description":"marker"},"n":{"type":"string","default":"n/a","title":"N"},"r":{"type":"string","pattern":"^re:","format":"uri"},"i":{"type":"array","items":{"type":"string"},"minItems":0.0},"j":{"type":"array","items":{"type":"string"},"minItems":1.0},"k":{"type":"array","items":{"type":"string"},"minItems":-0}},"required":["c","n","r","i","j","k"],"additionalProperties":false})",
            "json-schema", "anthropic");
        CHECK_MSG(pass.empty(), "Table A pass stays clean");
        auto raw_parsed = oxa::json::parse_lossless(
            R"({"type":"object","properties":{"e":{"enum":[1e500],"const":1e500}},"required":["e"],"additionalProperties":false})");
        CHECK_MSG(raw_parsed.ok(), "raw numeric schema must parse");
        SchemaSite raw_site;
        raw_site.path = "tools[0].input_schema";
        raw_site.schema = std::move(raw_parsed).value();
        raw_site.source = "json-schema";
        auto raw_numbers = plan_schema_hosted(raw_site, "json-schema", "anthropic");
        CHECK_MSG(raw_numbers.ok(), "planner must not raise");
        CHECK_MSG(raw_numbers.value().issues.empty(), "raw numeric enum/const values are accepted");
        auto raw_openai = plan_schema_hosted(raw_site, "json-schema", "openai-strict");
        CHECK_MSG(raw_openai.ok(), "planner must not raise");
        CHECK_MSG(raw_openai.value().issues.empty(), "raw numeric enum/const values are accepted on Table O");
        auto raw_issues = [](const std::string& schema, const char* host) {
            auto parsed = oxa::json::parse_lossless(schema);
            CHECK_MSG(parsed.ok(), "raw schema must parse");
            SchemaSite site;
            site.path = "tools[0].input_schema";
            site.schema = std::move(parsed).value();
            site.source = "json-schema";
            auto planned = plan_schema_hosted(site, "json-schema", host);
            CHECK_MSG(planned.ok(), "planner must not raise");
            return planned.value().issues;
        };
        for (const char* token : {"0", "0.0", "1", "1.0", "-0", "-0.0", "1.00"}) {
            auto issues = raw_issues(
                std::string(R"({"type":"object","properties":{"i":{"type":"array","items":{"type":"string"},"minItems":)") +
                    token + R"(}},"required":["i"],"additionalProperties":false})",
                "anthropic");
            CHECK_MSG(issues.empty(), std::string("minItems token accepted: ") + token);
        }
        for (const char* token : {"2", "2.0", "1.5", "1e0", "0e0"}) {
            auto issues = raw_issues(
                std::string(R"({"type":"object","properties":{"i":{"type":"array","items":{"type":"string"},"minItems":)") +
                    token + R"(}},"required":["i"],"additionalProperties":false})",
                "anthropic");
            CHECK_MSG(
                issues == std::vector<SchemaIssue>{issue(
                              "/properties/i/minItems", "minItems", "schema keyword \"minItems\" has an invalid value")},
                std::string("minItems token rejected: ") + token);
        }
    }
    {
        auto issues = hosted(
            R"({"$defs":{"node":{"type":"object","properties":{"next":{"$ref":"#/$defs/node"}},"required":["next"],"additionalProperties":false}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"}},"required":["start"],"additionalProperties":false})",
            "json-schema", "anthropic");
        const std::vector<SchemaIssue> want{
            issue("/$defs/node", "$ref", "recursive schemas are not supported by the target host"),
            issue("/$defs/node/properties/next", "$ref", "recursive schemas are not supported by the target host"),
        };
        CHECK_MSG(issues == want, "every cycle member is reported, in document order");
        auto off = hosted(
            R"({"$defs":{"node":{"type":"object","properties":{"next":{"$ref":"#/$defs/node"}},"required":["next"],"additionalProperties":false}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"}},"required":["start"],"additionalProperties":false})",
            "json-schema", "");
        CHECK_MSG(off.empty(), "check off stays clean");
    }
    {
        auto required = hosted(
            R"({"$defs":{"node":{"type":"object","properties":{"next":{"$ref":"#/$defs/node"}},"required":["next"]}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"}},"required":["start"]})",
            "gemini", "");
        const std::vector<SchemaIssue> want{
            issue("/$defs/node", "$ref", "cyclic references are only supported in non-required properties"),
            issue("/$defs/node/properties/next", "$ref", "cyclic references are only supported in non-required properties"),
        };
        CHECK_MSG(required == want, "GJ refuses a required closure");
        auto optional_plan = plan_schema_hosted(
            SchemaSite{"tools[0].input_schema",
                       *oxa::json::parse(
                           R"({"$defs":{"node":{"type":"object","properties":{"value":{"type":"string"},"next":{"$ref":"#/$defs/node"}},"required":["value"]}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"}},"required":["start"]})"),
                       "json-schema"},
            "gemini", "");
        CHECK_MSG(optional_plan.ok(), "planner must not raise");
        CHECK_MSG(optional_plan.value().host == "gemini-json-schema", "optional cycle stays on the GJ host");
        CHECK_MSG(optional_plan.value().issues.empty(), "optional cycle is accepted");
    }
    {
        // The gate: an OpenAI profile checks strict sites only; the Anthropic
        // profile checks the format site unconditionally.
        auto parsed = oxa::json::parse(
            R"({"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}],"tools":[{"name":"gated","strict":true,"input_schema":{"type":"object","properties":{"x":{"oneOf":[{"type":"string"}]}},"required":["x"],"additionalProperties":false}}],"params":{"response_format":{"type":"json_schema","name":"answer","strict":true,"schema":{"type":"object","properties":{"y":{"oneOf":[{"type":"string"}]}},"required":["y"],"additionalProperties":false}}}})");
        CHECK_MSG(parsed.ok(), "gate request must parse");
        auto request = load_request(*parsed);
        CHECK_MSG(request.ok(), "gate request must decode");
        StrictOptions options;
        options.host_schema = std::string(kSchemaHostOpenAIStrict);
        auto plan = plan_strict_request(*request, kSchemaTargetJsonSchema, options);
        CHECK_MSG(plan.ok(), "planner must not raise");
        CHECK_MSG(!plan->request.has_value(), "both strict sites refuse");
        CHECK_MSG(plan->losses.size() == 2, "one loss per refusing site");
    }
    {
        auto mixed = hosted(
            R"({"type":"object","properties":{"a":{"type":"string","title":"A"}},"required":["a"],"additionalProperties":false,"x-vendor":1})",
            "json-schema", "openai-strict");
        CHECK_MSG(
            mixed == std::vector<SchemaIssue>{issue(
                          "/x-vendor", "x-vendor",
                          "schema keyword \"x-vendor\" has no verified equivalent on the target schema dialect")},
            "planning failure suppresses host checking");
        auto shape = hosted(
            R"({"type":"object","properties":{"w":{"type":"string","format":5}},"required":["w"],"additionalProperties":false})",
            "json-schema", "openai-strict");
        CHECK_MSG(
            shape == std::vector<SchemaIssue>{issue(
                         "/properties/w/format", "format",
                         "schema keyword \"format\" has an invalid value")},
            "diagnostics are not duplicated across planning and host checks");
    }
    {
        auto gemini_issues = [](const char* schema, const char* host) {
            SchemaSite site;
            site.path = "tools[0].input_schema";
            site.schema = *oxa::json::parse(schema);
            site.source = "gemini-schema";
            auto planned = plan_schema_hosted(site, "json-schema", host);
            CHECK_MSG(planned.ok(), "planner must not raise");
            return planned.value().issues;
        };
        auto rewritten = gemini_issues(
            R"({"type":"OBJECT","properties":{"x":{"type":"ARRAY","items":{"type":"STRING"},"minItems":"2"}},"additionalProperties":false})",
            "anthropic");
        CHECK_MSG(
            rewritten == std::vector<SchemaIssue>{issue(
                             "/properties/x/minItems", "minItems",
                             "schema keyword \"minItems\" has an invalid value")},
            "host check sees the rewritten minItems");
        auto nullable = gemini_issues(
            R"({"type":"OBJECT","nullable":true,"properties":{"a":{"type":"STRING"}},"required":["a"],"additionalProperties":false})",
            "openai-strict");
        CHECK_MSG(
            nullable == std::vector<SchemaIssue>{issue(
                            "", "type", "the schema root must declare type \"object\"")},
            "host check sees the nullable-widened root");
        auto all_of = gemini_issues(
            R"({"type":"OBJECT","properties":{"u":{"allOf":[{"type":"STRING","nullable":true},{"type":"NULL"}]}},"required":["u"],"additionalProperties":false})",
            "anthropic");
        CHECK_MSG(all_of.empty(), "allOf conflict uses the rewritten types");
        auto format_enum = gemini_issues(
            R"({"type":"OBJECT","properties":{"x":{"type":"STRING","format":"enum","enum":["a"]}},"required":["x"],"additionalProperties":false})",
            "anthropic");
        CHECK_MSG(format_enum.empty(), "R3 drops format enum before the host check");
        for (const char* min_items : {"\"0\"", "\"1\""}) {
            auto accepted = gemini_issues(
                (std::string(R"({"type":"OBJECT","properties":{"x":{"type":"ARRAY","items":{"type":"STRING"},"minItems":)") +
                 min_items + R"(}},"required":["x"],"additionalProperties":false})").c_str(),
                "anthropic");
            CHECK_MSG(accepted.empty(), std::string("R4 rewritten minItems passes: ") + min_items);
        }
    }
    {
        auto cycle = hosted(
            R"({"$defs":{"node":{"type":"object","properties":{"next":{"$ref":"#/$defs/node"}},"required":["next"],"additionalProperties":false}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"},"z":{"type":"string","minLength":1}},"required":["start","z"],"additionalProperties":false})",
            "json-schema", "anthropic");
        const std::vector<SchemaIssue> want{
            issue("/$defs/node", "$ref", "recursive schemas are not supported by the target host"),
            issue("/$defs/node/properties/next", "$ref", "recursive schemas are not supported by the target host"),
            issue("/properties/z/minLength", "minLength",
                  "schema keyword \"minLength\" is not supported by the target host"),
        };
        CHECK_MSG(cycle == want, "cycle losses keep pre-order document order");
        auto nested = hosted(
            R"({"type":"object","properties":{"u":{"allOf":[{"allOf":[{"type":"string"}],"$ref":"#/$defs/a"},{"type":"string"}]}},"required":["u"],"additionalProperties":false,"$defs":{"a":{"type":"string"}}})",
            "json-schema", "anthropic");
        const std::vector<SchemaIssue> nested_want{
            issue("/properties/u/allOf/0/allOf", "allOf",
                  "schema keyword \"allOf\" cannot contain a member that directly holds \"allOf\""),
            issue("/properties/u/allOf/0/$ref", "$ref",
                  "schema keyword \"allOf\" cannot contain a member that directly holds \"$ref\""),
        };
        CHECK_MSG(nested == nested_want, "rule 5 nested keywords follow document order");
        auto cycle_node = hosted(
            R"({"$defs":{"node":{"type":"object","properties":{"next":{"$ref":"#/$defs/node"}},"required":["next"],"minLength":1}},"type":"object","properties":{"start":{"$ref":"#/$defs/node"}},"required":["start"],"additionalProperties":false})",
            "json-schema", "anthropic");
        const std::vector<SchemaIssue> cycle_node_want{
            issue("/$defs/node/minLength", "minLength",
                  "schema keyword \"minLength\" is not supported by the target host"),
            issue("/$defs/node", "additionalProperties",
                  "schema keyword \"additionalProperties\" must be set to false on objects"),
            issue("/$defs/node", "$ref", "recursive schemas are not supported by the target host"),
            issue("/$defs/node/properties/next", "$ref",
                  "recursive schemas are not supported by the target host"),
        };
        CHECK_MSG(cycle_node == cycle_node_want,
                  "cycle node member, structural, cycle, and child losses keep order");
    }
}

}  // namespace

int main() {
    codec_tests();
    tool_strict_tests();
    part_signature_tests();
    checker_tests();
    audio_request_role_tests();
    schema_loss_order_tests();
    schema_host_tests();
    std::puts("test_ir: all checks passed");
    return 0;
}
