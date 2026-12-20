#include "oxa/anthropic/messages.hpp"
#include "oxa/google/gemini.hpp"
#include "oxa/google/interactions.hpp"
#include "oxa/modelmap.hpp"
#include "oxa/openai/chatcompletions.hpp"
#include "oxa/openai/responses.hpp"
#include "oxa/vectest.hpp"

#include <algorithm>
#include <cstdio>
#include <iostream>
#include <optional>
#include <string>
#include <variant>
#include <vector>

namespace {

class InteractionsConverter : public oxa::vectest::Converter {
public:
    std::string_view face() const override { return "interactions"; }
    void set_vector_tags(const std::vector<std::string>& tags) const override {
        input_audio_ = std::find(tags.begin(), tags.end(), "input-audio") != tags.end();
    }
    oxa::google::interactions::Options options() const {
        oxa::google::interactions::Options opts;
        opts.input_audio = input_audio_;
        return opts;
    }
    oxa::StatusOr<oxa::Conversion<oxa::ir::Request>> decode_request(const oxa::json::Value& wire) const override {
        return oxa::google::interactions::decode_request(wire, options());
    }
    oxa::StatusOr<oxa::Conversion<oxa::ir::Response>> decode_response(const oxa::json::Value& wire) const override {
        return oxa::google::interactions::decode_response(wire, options());
    }
    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_request(const oxa::ir::Request& request) const override {
        return oxa::google::interactions::encode_request(request, options());
    }
    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_response(const oxa::ir::Response& response) const override {
        return oxa::google::interactions::encode_response(response, options());
    }

private:
    mutable bool input_audio_ = false;
};

}  // namespace

int main() {
    auto parsed = oxa::json::parse(
        R"({"model":"m","system_instruction":"Be brief.","input":"Hello"})");
    if (!parsed.ok()) return 1;
    auto decoded = oxa::google::interactions::decode_request(*parsed);
    if (!decoded.ok()) return 2;
    const auto& request = decoded->value;
    if (request.model != "m" || request.system.size() != 1 || request.system[0].text != "Be brief.") return 3;
    if (request.messages.size() != 1 || request.messages[0].role != "user") return 4;
    const auto* text = std::get_if<oxa::ir::TextBlock>(&request.messages[0].content[0]);
    if (text == nullptr || text->text != "Hello" || !decoded->losses.empty()) return 5;
    InteractionsConverter interactions_conv;
    auto report = oxa::vectest::run_nonstream(interactions_conv);
    if (!report.ok()) {
        std::cerr << report.status().to_string() << '\n';
        return 6;
    }
    for (const auto& failure : report->failures) {
        std::fprintf(stderr, "%s: %s\n", failure.vector_name.c_str(), failure.message.c_str());
    }
    if (!report->failures.empty() || report->executed != 63) return 7;

    const std::string arguments = R"({ "city": "P\u0061ris", "n": 1e+01 })";
    const std::string call = R"({"type":"function_call","id":"c1","name":"weather","arguments":)" + arguments + "}";
    auto request_wire = oxa::json::parse(R"({"model":"m","input":[{"type":"user_input","content":[{"type":"text","text":"hi"}]},)" + call + R"(,{"type":"function_result","call_id":"c1","result":"ok"}]})");
    auto response_wire = oxa::json::parse(R"({"id":"r","model":"m","status":"requires_action","steps":[)" + call + "]}");
    if (!request_wire.ok() || !response_wire.ok()) return 8;
    auto request_decoded = oxa::google::interactions::decode_request(*request_wire);
    auto response_decoded = oxa::google::interactions::decode_response(*response_wire);
    if (!request_decoded.ok() || !response_decoded.ok()) return 9;
    auto request_encoded = oxa::google::interactions::encode_request(request_decoded->value);
    auto response_encoded = oxa::google::interactions::encode_response(response_decoded->value);
    if (!request_encoded.ok() || !response_encoded.ok()) return 10;
    if (oxa::json::serialize(request_encoded->value).find(arguments) == std::string::npos) {
        std::cerr << "request did not preserve function arguments\n";
        return 11;
    }
    if (oxa::json::serialize(response_encoded->value).find(arguments) == std::string::npos) {
        std::cerr << "response did not preserve function arguments\n";
        return 12;
    }
    auto tool_without_name = oxa::json::parse(
        R"({"model":"m","input":"hi","tools":[{"type":"function","parameters":{}}]})");
    auto tool_without_parameters = oxa::json::parse(
        R"({"model":"m","input":"hi","tools":[{"type":"function","name":"f"}]})");
    auto bad_generation = oxa::json::parse(
        R"({"model":"m","input":"hi","generation_config":"x"})");
    auto response_without_id = oxa::json::parse(
        R"({"status":"completed","steps":[]})");
    if (!tool_without_name.ok() || oxa::google::interactions::decode_request(*tool_without_name).ok()) return 14;
    if (!tool_without_parameters.ok() || oxa::google::interactions::decode_request(*tool_without_parameters).ok()) return 15;
    if (!bad_generation.ok() || oxa::google::interactions::decode_request(*bad_generation).ok()) return 16;
    if (!response_without_id.ok() || oxa::google::interactions::decode_response(*response_without_id).ok()) return 17;
    auto thought_without_text = oxa::json::parse(
        R"({"model":"m","input":[{"type":"thought","summary":[{"type":"text"}]}]})");
    auto response_step_without_type = oxa::json::parse(
        R"({"id":"r","model":"m","status":"completed","steps":[{"content":"x"}]})");
    if (!thought_without_text.ok() || oxa::google::interactions::decode_request(*thought_without_text).ok()) return 18;
    if (!response_step_without_type.ok() || oxa::google::interactions::decode_response(*response_step_without_type).ok()) return 19;

    {
        oxa::ir::Request tool_request;
        tool_request.model = "m";
        tool_request.messages = {{"user", {oxa::ir::TextBlock{"hi"}}},
                                 {"assistant", {oxa::ir::ToolUseBlock{"c", "f", "{}"}}},
                                 {"user", {oxa::ir::ToolResultBlock{"c", {oxa::ir::BlockHolder{oxa::ir::ImageBlock{"image/png", "QQ==", std::nullopt}}}, false}}}};
        if (oxa::google::interactions::encode_request(tool_request).ok()) return 32;
        auto& result = std::get<oxa::ir::ToolResultBlock>(tool_request.messages[2].content[0]);
        result.content = {oxa::ir::BlockHolder{oxa::ir::TextBlock{"a"}}, oxa::ir::BlockHolder{oxa::ir::TextBlock{"b"}}};
        auto concatenated = oxa::google::interactions::encode_request(tool_request);
        if (!concatenated.ok() || oxa::json::serialize(concatenated->value).find(R"("result":"ab")") == std::string::npos) return 33;
        result.content.clear();
        if (oxa::google::interactions::encode_request(tool_request).ok()) return 34;
    }

    {
        oxa::ir::Request named = request;
        named.tool_choice = oxa::ir::ToolChoice{"tool", "f", "function"};
        auto encoded = oxa::google::interactions::encode_request(named);
        if (!encoded.ok() || encoded->losses.size() != 1 || encoded->losses[0].path != "tool_choice") return 20;

        oxa::ir::Request empty_thought = request;
        empty_thought.messages.push_back({"assistant", {oxa::ir::Block{oxa::ir::ThinkingBlock{}}}});
        if (oxa::google::interactions::encode_request(empty_thought).ok()) return 21;
    }

    {
        const oxa::ir::Event start{oxa::ir::MessageStart{"s", "m"}};
        const auto text = [](std::int64_t index) {
            return oxa::ir::Event{oxa::ir::ContentBlockStart{index, oxa::ir::Block{oxa::ir::TextBlock{}}}};
        };
        const auto tool = [](std::int64_t index) {
            return oxa::ir::Event{oxa::ir::ContentBlockStart{index, oxa::ir::Block{oxa::ir::ToolUseBlock{"c", "f", "{}"}}}};
        };
        const auto delta = [](std::int64_t index, oxa::ir::Delta value) {
            return oxa::ir::Event{oxa::ir::ContentBlockDelta{index, std::move(value)}};
        };
        const auto stop = [](std::int64_t index) { return oxa::ir::Event{oxa::ir::ContentBlockStop{index}}; };
        const oxa::ir::Event message_delta{oxa::ir::MessageDelta{"end_turn", std::nullopt, oxa::ir::Usage{}}};
        const oxa::ir::Event done{oxa::ir::MessageDone{}};
        auto rejected = [](std::vector<oxa::ir::Event> events) {
            oxa::google::interactions::StreamEncoder encoder;
            for (const auto& event : events) {
                if (!encoder.apply(event).ok()) return true;
            }
            return false;
        };
        if (!rejected({delta(0, oxa::ir::TextDelta{"a"}), message_delta, done})) return 22;
        if (!rejected({start, start, message_delta, done})) return 23;
        if (!rejected({start, text(1), message_delta, done})) return 24;
        if (!rejected({start, text(0), delta(0, oxa::ir::InputJsonDelta{"{}"}), stop(0), message_delta, done})) return 25;
        if (!rejected({start, tool(0), delta(0, oxa::ir::TextDelta{"a"}), stop(0), message_delta, done})) return 26;
        if (!rejected({start, text(0), delta(1, oxa::ir::TextDelta{"a"}), stop(0), message_delta, done})) return 27;
        if (!rejected({start, text(0), stop(1), message_delta, done})) return 28;
        if (!rejected({start, text(0), message_delta})) return 29;
        if (!rejected({start, done})) return 30;
        if (!rejected({start, message_delta, message_delta, done})) return 31;
        const oxa::ir::Event image_start{oxa::ir::ContentBlockStart{0, oxa::ir::Block{oxa::ir::ImageBlock{"image/png", "QQ==", std::nullopt}}}};
        if (!rejected({start, image_start, delta(0, oxa::ir::TextDelta{"a"}), stop(0), message_delta, done})) return 45;
    }

    // A streamed tool block must preserve wide integers in its input, exactly
    // like the non-streaming encoder (spec/22 N-IX-20, INV-1).
    {
        oxa::google::interactions::StreamEncoder encoder;
        const std::string wide_arguments = R"({"n":9223372036854775808})";
        const std::vector<oxa::ir::Event> events{
            oxa::ir::Event{oxa::ir::MessageStart{"r", "m"}},
            oxa::ir::Event{oxa::ir::ContentBlockStart{0, oxa::ir::Block{oxa::ir::ToolUseBlock{"c", "f", wide_arguments}}}},
            oxa::ir::Event{oxa::ir::ContentBlockStop{0}},
            oxa::ir::Event{oxa::ir::MessageDelta{"tool_use", std::nullopt, oxa::ir::Usage{}}},
            oxa::ir::Event{oxa::ir::MessageDone{}}};
        std::string serialized;
        for (const auto& event : events) {
            auto result = encoder.apply(event);
            if (!result.ok()) {
                std::cerr << "wide stream arguments rejected: " << result.status().to_string() << '\n';
                return 46;
            }
            for (const auto& chunk : result->value) serialized += oxa::json::serialize(chunk);
        }
        if (serialized.find("9223372036854775808") == std::string::npos) {
            std::cerr << "wide stream arguments were not preserved\n";
            return 47;
        }
    }

    oxa::ir::Response refused;
    refused.id = "r";
    refused.model = "m";
    refused.stop_reason = "end_turn";
    refused.content.push_back(oxa::ir::RefusalBlock{"cannot help"});
    auto unsupported = oxa::google::interactions::encode_response(refused);
    if (!unsupported.ok() || unsupported->losses.size() != 1 ||
        unsupported->losses[0].path != "content[0]" ||
        unsupported->losses[0].reason != "unsupported-semantic") {
        std::cerr << "unsupported response block was not reported\n";
        return 13;
    }
    const std::vector<std::string> malformed_requests = {
        R"({"model":"m","input":"hi","system_instruction":null})",
        R"({"model":"m","input":"hi","tools":null})",
        R"({"model":"m","input":"hi","tools":{}})",
        R"({"model":"m","input":"hi","tools":[5]})",
        R"({"model":"m","input":"hi","generation_config":null})",
        R"({"model":"m","input":"hi","generation_config":{"temperature":"0.5"}})",
        R"({"model":"m","input":"hi","generation_config":{"temperature":null}})",
        R"({"model":"m","input":"hi","generation_config":{"top_p":true}})",
        R"({"model":"m","input":"hi","generation_config":{"max_output_tokens":1.7}})",
        R"({"model":"m","input":"hi","generation_config":{"max_output_tokens":"64"}})",
        R"({"model":"m","input":"hi","generation_config":{"stop_sequences":"END"}})",
        R"({"model":"m","input":"hi","generation_config":{"stop_sequences":[5]}})",
        R"({"model":"m","input":"hi","generation_config":{"tool_choice":null}})",
        R"({"model":"m","input":"hi","generation_config":{"tool_choice":5}})",
        R"({"model":"m","input":"hi","response_format":null})",
        R"({"model":"m","input":"hi","response_format":{"type":"text","mime_type":"application/json","schema":null}})",
        R"({"model":"m","input":[{"type":"text"}]})",
        R"({"model":"m","input":[5]})",
        R"({"model":"m","input":[{"type":"thought","summary":[5]}]})",
        R"({"model":"m","input":[{"type":"thought","summary":[{"type":"text","text":"t"}],"signature":5}]})",
        R"({"model":"m","input":[{"type":"function_call","id":"c","name":"f","arguments":{}},{"type":"function_result","call_id":"c","result":"ok","is_error":"false"}]})",
        R"({"model":"m","input":[{"type":"image","mime_type":"image/png"}]})",
        R"({"model":"m","input":[{"type":"image","mime_type":"image/png","data":""}]})",
        R"({"model":"m","input":[{"type":"image","mime_type":"","data":"QQ=="}]})",
    };
    for (const auto& wire : malformed_requests) {
        auto parsed_case = oxa::json::parse(wire);
        if (!parsed_case.ok() || oxa::google::interactions::decode_request(*parsed_case).ok()) {
            std::cerr << "expected structural error: " << wire << '\n';
            return 40;
        }
    }
    const std::vector<std::string> malformed_responses = {
        R"({"id":"r","model":"m","status":"completed","usage":[1,2]})",
        R"({"id":"r","model":"m","status":"completed","usage":{"total_input_tokens":"3"}})",
        R"({"id":"r","model":"m","status":"completed","usage":{"total_output_tokens":1.7}})",
        R"({"id":"r","model":"m","status":"completed","steps":[5]})",
    };
    for (const auto& wire : malformed_responses) {
        auto parsed_case = oxa::json::parse(wire);
        if (!parsed_case.ok() || oxa::google::interactions::decode_response(*parsed_case).ok()) {
            std::cerr << "expected structural error: " << wire << '\n';
            return 41;
        }
    }
    oxa::ir::Request invalid_tool_request;
    invalid_tool_request.model = "m";
    oxa::ir::Message invalid_tool_message;
    invalid_tool_message.role = "user";
    invalid_tool_message.content.push_back(oxa::ir::TextBlock{"hi"});
    invalid_tool_request.messages.push_back(invalid_tool_message);
    oxa::ir::Tool invalid_tool;
    invalid_tool.name = "f";
    invalid_tool_request.tools = std::vector<oxa::ir::Tool>{invalid_tool};
    if (oxa::google::interactions::encode_request(invalid_tool_request).ok()) {
        std::cerr << "tool without input_schema was encoded\n";
        return 42;
    }
    oxa::ir::Request invalid_call_request;
    invalid_call_request.model = "m";
    oxa::ir::Message invalid_call_message;
    invalid_call_message.role = "assistant";
    invalid_call_message.content.push_back(oxa::ir::ToolUseBlock{"", "", "{}"});
    invalid_call_request.messages.push_back(invalid_call_message);
    if (oxa::google::interactions::encode_request(invalid_call_request).ok()) {
        std::cerr << "tool_use with empty id was encoded\n";
        return 43;
    }
    oxa::ir::Request unmapped_params_request;
    unmapped_params_request.model = "m";
    unmapped_params_request.messages.push_back(invalid_tool_message);
    oxa::ir::Params unmapped_params;
    unmapped_params.verbosity = "low";
    unmapped_params.logprobs = true;
    unmapped_params.top_logprobs = 3;
    unmapped_params_request.params = unmapped_params;
    auto unmapped = oxa::google::interactions::encode_request(unmapped_params_request);
    if (!unmapped.ok()) return 44;
    {
        bool verbosity = false, logprobs = false, top_logprobs = false;
        for (const auto& loss : unmapped->losses) {
            verbosity = verbosity || loss.path == "params.verbosity";
            logprobs = logprobs || loss.path == "params.logprobs";
            top_logprobs = top_logprobs || loss.path == "params.top_logprobs";
        }
        if (!verbosity || !logprobs || !top_logprobs) return 45;
    }
    oxa::ir::Response usage_response;
    usage_response.id = "r";
    usage_response.model = "m";
    usage_response.stop_reason = "end_turn";
    usage_response.usage.cache_read_input_tokens = 3;
    usage_response.usage.cache_creation_input_tokens = 4;
    auto usage_encoded = oxa::google::interactions::encode_response(usage_response);
    if (!usage_encoded.ok()) return 46;
    {
        bool cache_read = false, cache_creation = false;
        for (const auto& loss : usage_encoded->losses) {
            cache_read = cache_read || loss.path == "usage.cache_read_input_tokens";
            cache_creation = cache_creation || loss.path == "usage.cache_creation_input_tokens";
        }
        if (!cache_read || !cache_creation) return 47;
    }
    const std::vector<std::string> extra_malformed_requests = {
        R"({"model":"m","input":"hi","generation_config":{"stop_sequences":[null]}})",
        R"({"model":"m","input":[{"type":"text","text":null}]})",
    };
    for (const auto& wire : extra_malformed_requests) {
        auto parsed_case = oxa::json::parse(wire);
        if (!parsed_case.ok() || oxa::google::interactions::decode_request(*parsed_case).ok()) {
            std::cerr << "expected structural error: " << wire << '\n';
            return 50;
        }
    }
    const std::vector<std::string> extra_malformed_responses = {
        R"({"id":"r","model":"m","status":"completed","usage":null})",
    };
    for (const auto& wire : extra_malformed_responses) {
        auto parsed_case = oxa::json::parse(wire);
        if (!parsed_case.ok() || oxa::google::interactions::decode_response(*parsed_case).ok()) {
            std::cerr << "expected structural error: " << wire << '\n';
            return 51;
        }
    }
    auto run_stream = [](const std::vector<std::string>& events) {
        oxa::google::interactions::StreamDecoder decoder;
        for (const auto& text : events) {
            auto parsed = oxa::json::parse(text);
            if (!parsed.ok()) return false;
            if (!decoder.feed(*parsed).ok()) return false;
        }
        return decoder.flush().ok();
    };
    const std::string stream_created = R"({"event_type":"interaction.created","interaction":{"id":"r","model":"m"}})";
    const std::string stream_completed = R"({"event_type":"interaction.completed","interaction":{"status":"completed"}})";
    const std::string stream_start = R"({"event_type":"step.start","index":0,"step":{"type":"model_output"}})";
    const std::string stream_stop = R"({"event_type":"step.stop","index":0})";
    const std::string stream_tool_start = R"({"event_type":"step.start","index":0,"step":{"type":"function_call","id":"c","name":"f"}})";
    const std::vector<std::vector<std::string>> rejected_streams = {
        {stream_created, stream_start, R"({"event_type":"step.delta","index":0,"delta":{"type":"text"}})", stream_stop, stream_completed},
        {stream_created, stream_start, R"({"event_type":"step.delta","index":0,"delta":{"type":"text","text":null}})", stream_stop, stream_completed},
        {stream_created, R"({"event_type":"step.start","index":0,"step":{"type":"thought"}})", R"({"event_type":"step.delta","index":0,"delta":{"type":"thought_summary"}})", stream_stop, stream_completed},
        {stream_created, stream_tool_start, R"({"event_type":"step.delta","index":0,"delta":{"type":"arguments_delta","arguments":null}})", stream_stop, R"({"event_type":"interaction.completed","interaction":{"status":"requires_action"}})"},
        {stream_created, stream_start, R"({"event_type":"step.delta","index":0,"delta":{"type":"thought_signature"}})", stream_stop, stream_completed},
        {stream_created, R"({"event_type":"interaction.completed","interaction":{"status":"completed","usage":null}})"},
        {stream_created, stream_start, R"({"event_type":"step.delta","index":0,"delta":{"type":"text","text":"a"}})", stream_stop, R"({"event_type":"interaction.completed","interaction":{"status":"requires_action"}})"},
    };
    for (const auto& events : rejected_streams) {
        if (run_stream(events)) {
            std::cerr << "expected a stream structural error\n";
            return 52;
        }
    }
    if (!run_stream({stream_created, stream_start, R"({"event_type":"step.delta","index":0,"delta":{"type":"text","text":"a"}})", stream_stop, stream_completed})) {
        std::cerr << "well-formed text stream was rejected\n";
        return 53;
    }
    if (!run_stream({stream_created, stream_tool_start, stream_stop, R"({"event_type":"interaction.completed","interaction":{"status":"requires_action"}})"})) {
        std::cerr << "well-formed tool stream was rejected\n";
        return 54;
    }
    {
        auto encodes = [](const std::vector<oxa::ir::Event>& events) {
            oxa::google::interactions::StreamEncoder encoder;
            for (const auto& event : events) {
                if (!encoder.apply(event).ok()) return false;
            }
            return true;
        };
        struct TextDeltaCase {
            std::vector<oxa::ir::Event> events;
        };
        const oxa::ir::MessageStart start{"i", "m"};
        const oxa::ir::MessageStart empty_id{"", "m"};
        const oxa::ir::MessageStart empty_model{"i", ""};
        auto tool_start = [](const std::string& id, const std::string& name, const std::string& input) {
            oxa::ir::ContentBlockStart block{0, oxa::ir::Block{oxa::ir::ToolUseBlock{id, name, input}}};
            return block;
        };
        const std::vector<std::vector<oxa::ir::Event>> invalid_encodes = {
            {empty_id},
            {empty_model},
            {start, tool_start("", "f", "{}")},
            {start, tool_start("c", "", "{}")},
            {start, tool_start("c", "f", "null")},
            {start, tool_start("c", "f", "[]")},
            {start, tool_start("c", "f", "{a:}")},
        };
        for (const auto& events : invalid_encodes) {
            if (encodes(events)) {
                std::cerr << "expected an encoder structural error\n";
                return 55;
            }
        }
    }
    {
        oxa::ir::Message msg;
        msg.role = "user";
        msg.content.push_back(oxa::ir::TextBlock{"hi"});
        msg.content.push_back(oxa::ir::ImageBlock{std::nullopt, std::nullopt, std::string("https://example.invalid/p.png")});
        oxa::ir::Request req;
        req.model = "m";
        req.messages.push_back(msg);
        auto encoded = oxa::google::interactions::encode_request(req);
        if (!encoded.ok()) { std::cerr << "url image rejected: " << std::string(encoded.status().message()) << '\n'; return 56; }
        if (encoded->losses.size() != 1 || encoded->losses[0].path != "messages[0].content[1]" || encoded->losses[0].reason != "unsupported-semantic") { std::cerr << "url image loss wrong\n"; return 57; }
    }
    {
        oxa::ir::TextBlock tb; tb.text = "hi"; tb.signature = std::string("SIG");
        oxa::ir::Response resp; resp.id = "r"; resp.model = "m"; resp.stop_reason = "end_turn"; resp.content.push_back(tb);
        auto encoded = oxa::google::interactions::encode_response(resp);
        if (!encoded.ok()) { std::cerr << "signed text rejected\n"; return 58; }
        if (encoded->losses.size() != 1 || encoded->losses[0].field != "signature" || encoded->losses[0].path != "content[0]") { std::cerr << "signature loss wrong\n"; return 59; }
    }
    {
        oxa::ir::Response resp; resp.id = "r"; resp.model = "m"; resp.stop_reason = "tool_use"; resp.content.push_back(oxa::ir::RefusalBlock{"x"});
        if (oxa::google::interactions::encode_response(resp).ok()) { std::cerr << "tool_use without call accepted\n"; return 60; }
        oxa::ir::Response resp2; resp2.id = "r"; resp2.model = "m"; resp2.stop_reason = "end_turn"; resp2.content.push_back(oxa::ir::ToolUseBlock{"c", "f", "{}"});
        if (oxa::google::interactions::encode_response(resp2).ok()) { std::cerr << "end_turn with call accepted\n"; return 61; }
    }
    {
        auto feed_all = [](const std::vector<std::string>& events) {
            oxa::google::interactions::StreamDecoder d;
            for (const auto& e : events) {
                auto parsed = oxa::json::parse(e);
                if (!parsed.ok()) return false;
                if (!d.feed(*parsed).ok()) return false;
            }
            return true;
        };
        const std::vector<std::vector<std::string>> cases = {
            {R"({"event_type":"interaction.created","interaction":{"id":"r","model":"m"}})", R"({"event_type":"step.start","index":0,"step":{"type":"model_output"}})", R"({"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"S"}})", R"({"event_type":"step.delta","index":0,"delta":{"type":"text","text":"late"}})"},
            {R"({"event_type":"interaction.created","interaction":{"id":"r","model":"m"}})", R"({"event_type":"step.start","index":0,"step":{"type":"model_output"}})", R"({"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"S1"}})", R"({"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"S2"}})"},
        };
        for (const auto& events : cases) if (feed_all(events)) { std::cerr << "signature order accepted\n"; return 62; }
    }
    {
        oxa::google::interactions::StreamEncoder enc;
        if (!enc.apply(oxa::ir::Event{oxa::ir::MessageStart{"r", "m"}}).ok()) return 63;
        if (!enc.apply(oxa::ir::Event{oxa::ir::ContentBlockStart{0, oxa::ir::Block{oxa::ir::ToolUseBlock{"c", "f", "{}"}}}}).ok()) return 64;
        if (!enc.apply(oxa::ir::Event{oxa::ir::ContentBlockStop{0}}).ok()) return 65;
        if (enc.apply(oxa::ir::Event{oxa::ir::MessageDelta{"end_turn", std::nullopt, oxa::ir::Usage{}}}).ok()) { std::cerr << "end_turn with tool accepted\n"; return 66; }
    }
    {
        auto wire = oxa::json::parse(R"({"z":1,"model":"m","input":[{"type":"text","text":"hi","future":null}],"a":3})");
        if (!wire.ok()) return 67;
        auto result = oxa::google::interactions::decode_request(*wire);
        const std::vector<std::string> expected{"z", "input[0].future", "a"};
        std::vector<std::string> paths;
        if (result.ok()) {
            for (const auto& loss : result->losses) paths.push_back(loss.path);
        }
        if (paths != expected) {
            std::cerr << "request losses did not follow raw member order\n";
            return 68;
        }
    }
    {
        oxa::google::interactions::StreamDecoder decoder;
        const auto feed = [&](std::string_view raw) { return decoder.feed(oxa::json::parse(raw).value()); };
        if (!feed(R"({"event_type":"interaction.created","interaction":{"id":"r","model":"m"}})").ok() ||
            !feed(R"({"event_type":"step.start","index":0,"step":{"type":"model_output"}})").ok()) return 69;
        if (feed(R"({"event_type":"interaction.completed","interaction":{"status":"failed","usage":{"extra":1,"total_input_tokens":"bad"}}})").ok() ||
            !decoder.losses().empty()) {
            std::cerr << "failed completion committed losses\n";
            return 70;
        }
        auto events = feed(R"({"event_type":"interaction.completed","interaction":{"usage":{"extra":1,"total_input_tokens":1},"status":"failed"}})");
        if (!events.ok() || events->empty() ||
            !std::holds_alternative<oxa::ir::ContentBlockStop>(events->front())) return 71;
        const auto& losses = decoder.losses();
        if (losses.size() != 2 || losses[0].path != "interaction.usage.extra" ||
            losses[1].path != "interaction.status") {
            std::cerr << "retried completion lost source order or duplicated a loss\n";
            return 72;
        }
    }
    {
        auto bad = oxa::json::parse(R"({"model":"m","input":"hi","generation_config":{"tool_choice":{"disable":true}}})");
        if (!bad.ok() || oxa::google::interactions::decode_request(*bad).ok()) {
            std::cerr << "tool_choice without allowed_tools accepted\n";
            return 73;
        }
        auto good = oxa::json::parse(R"({"model":"m","input":"hi","generation_config":{"tool_choice":{"allowed_tools":[{"name":"f"}]}}})");
        auto decoded = oxa::google::interactions::decode_request(*good);
        if (!decoded.ok() || !decoded->value.tool_choice.has_value() || decoded->value.tool_choice->mode != "auto" || decoded->losses.size() != 1) {
            std::cerr << "tool_choice allowed_tools did not degrade to auto\n";
            return 74;
        }
    }
    {
        oxa::google::interactions::StreamDecoder decoder;
        if (decoder.feed(*oxa::json::parse(R"({"event_type":null,"type":"interaction.created","interaction":{"id":"r","model":"m"}})")).ok()) {
            std::cerr << "null event_type fell back to type\n";
            return 75;
        }
    }
    {
        oxa::google::interactions::StreamDecoder decoder;
        const auto feed = [&](std::string_view raw) { return decoder.feed(*oxa::json::parse(raw)); };
        if (!feed(R"({"event_type":"interaction.created","interaction":{"id":"r","model":"m"}})").ok() ||
            !feed(R"({"event_type":"step.start","index":0,"step":{"type":"model_output"}})").ok()) return 76;
        if (feed(R"({"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":""}})").ok()) {
            std::cerr << "empty signature accepted\n";
            return 77;
        }
        if (!feed(R"({"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"S"}})").ok()) {
            std::cerr << "empty signature poisoned the block\n";
            return 78;
        }
    }
    {
        oxa::google::interactions::StreamDecoder decoder;
        const auto feed = [&](std::string_view raw) { return decoder.feed(*oxa::json::parse(raw)); };
        if (!feed(R"({"event_type":"interaction.created","interaction":{"id":"r","model":"m"}})").ok() ||
            !feed(R"({"event_type":"step.start","index":0,"step":{"type":"model_output"}})").ok()) return 79;
        if (feed(R"({"event_type":"interaction.completed","interaction":{"id":"other","status":"completed"}})").ok()) {
            std::cerr << "foreign completion id accepted\n";
            return 80;
        }
        if (!feed(R"({"event_type":"interaction.completed","interaction":{"id":"r","status":"completed"}})").ok()) {
            std::cerr << "matching completion id rejected\n";
            return 81;
        }
    }
    {
        oxa::google::interactions::StreamDecoder decoder;
        const auto feed = [&](std::string_view raw) { return decoder.feed(*oxa::json::parse(raw)); };
        if (!feed(R"({"event_type":"interaction.created","interaction":{"id":"r","model":"m"}})").ok()) return 82;
        if (feed(R"({"event_type":"interaction.completed","interaction":{"id":"","status":"completed"}})").ok()) {
            std::cerr << "empty completion id accepted\n";
            return 83;
        }
        if (!feed(R"({"event_type":"interaction.completed","interaction":{"id":null,"status":"completed"}})").ok()) {
            std::cerr << "null completion id rejected\n";
            return 84;
        }
    }
    {
        auto wire = oxa::json::parse(R"({"id":"r","model":"m","status":"completed","steps":[{"type":"model_output","content":[{"type":"text","text":"chart"},{"type":"image","mime_type":"image/png","data":"AA=="},{"type":"document","mime_type":"application/pdf","data":"AA=="}]}]})");
        if (!wire.ok()) return 404;
        auto result = oxa::google::interactions::decode_response(*wire);
        if (!result.ok() || result->value.content.size() != 1 || result->losses.size() != 2) {
            std::cerr << "response media was not dropped with one loss each\n";
            return 405;
        }
    }
    {
        auto wire = oxa::json::parse(R"({"model":"m","input":[{"type":"user_input","content":[{"type":"text","text":"Weather?"}]},{"type":"function_call","id":"fc_1","name":"weather","arguments":{}},{"type":"model_output","content":[{"type":"text","text":"one"}]},{"type":"model_output","content":[{"type":"text","text":"two"}]},{"type":"thought","summary":[{"type":"text","text":"Hmm"}]},{"type":"function_result","call_id":"fc_1","result":"18 C"}]})");
        if (!wire.ok()) return 406;
        auto decoded = oxa::google::interactions::decode_request(*wire);
        if (!decoded.ok() || decoded->value.messages.size() != 3 || decoded->value.messages[1].content.size() != 4) {
            std::cerr << "same-side step run did not merge into one message\n";
            return 407;
        }
    }
    {
        const auto raw = R"({"model":"m","input":"hi","response_format":{"type":"text","mime_type":"application/json","schema":{ "type" : "object", "title" : "Test" }}})";
        auto wire = oxa::json::parse(raw);
        if (!wire.ok()) return 408;
        auto decoded = oxa::google::interactions::decode_request(*wire);
        if (!decoded.ok()) return 409;
        auto encoded = oxa::google::interactions::encode_request(decoded->value);
        if (!encoded.ok()) return 410;
        if (oxa::json::serialize(encoded->value).find(R"({ "type" : "object", "title" : "Test" })") == std::string::npos) {
            std::cerr << "response_format schema source was not preserved\n";
            return 411;
        }
    }
    {
        for (const auto* text : {R"({"model":"m","input":[{"type":"model_output","content":[{"type":"text","text":"hi"}]}]})", R"({"model":"m","input":{"type":"future_step"}})"}) {
            auto wire = oxa::json::parse(text);
            if (!wire.ok() || oxa::google::interactions::decode_request(*wire).ok()) {
                std::cerr << "assistant-first or dropped-only input was accepted\n";
                return 412;
            }
        }
    }
    {
        auto wire = oxa::json::parse(R"({"model":"m","input":[{"type":"user_input","content":[{"type":"text","text":"q"}]},{"type":"function_call","id":"c","name":"f","arguments":{}},{"type":"future_step"},{"type":"model_output","content":[{"type":"text","text":"check"}]},{"type":"function_result","call_id":"c","result":"ok"}]})");
        if (!wire.ok()) return 413;
        auto decoded = oxa::google::interactions::decode_request(*wire);
        if (!decoded.ok() || decoded->value.messages.size() != 3 || decoded->value.messages[1].content.size() != 2) {
            std::cerr << "dropped step broke same-side joining\n";
            return 414;
        }
    }
    {
        auto wire = oxa::json::parse(R"({"model":"m","input":"hi","response_format":{"type":"text","mime_type":"application/json","schema":{ "type" : "object" }}})");
        if (!wire.ok()) return 415;
        auto first = oxa::google::interactions::decode_request(*wire);
        if (!first.ok()) return 416;
        auto encoded = oxa::google::interactions::encode_request(first->value);
        if (!encoded.ok()) return 417;
        // In-process round trip: the encoder emits a raw schema span that the
        // decoder must accept without serialization.
        if (!oxa::google::interactions::decode_request(encoded->value).ok()) {
            std::cerr << "in-process structured-output round trip failed\n";
            return 418;
        }
        auto array_schema = oxa::json::parse(R"({"model":"m","input":"hi","response_format":{"type":"text","mime_type":"application/json","schema":[]}})");
        if (!array_schema.ok() || oxa::google::interactions::decode_request(*array_schema).ok()) {
            std::cerr << "array schema was accepted\n";
            return 419;
        }
    }
    {
        auto assistant_first = oxa::json::parse(R"({"model":"m","input":[{"type":"model_output","content":[{"type":"text","text":"x"}]}]})");
        if (!assistant_first.ok() || oxa::google::interactions::decode_request(*assistant_first).ok()) return 420;
    }
    {
        auto req = oxa::json::parse(R"({"model":"m","input":[{"type":"user_input","content":[{"type":"text","text":"Q"}]},{"type":"function_call","id":"c","name":"f","arguments":{ "n" : 3 }},{"type":"function_result","call_id":"c","result":"ok"}]})");
        if (!req.ok()) return 421;
        auto decoded = oxa::google::interactions::decode_request(*req);
        if (!decoded.ok()) return 422;
        auto encoded = oxa::google::interactions::encode_request(decoded->value);
        if (!encoded.ok() || !oxa::google::interactions::decode_request(encoded->value).ok()) {
            std::cerr << "in-process tool request round trip failed\n";
            return 423;
        }
        auto res = oxa::json::parse(R"({"id":"r","model":"m","status":"requires_action","steps":[{"type":"function_call","id":"c","name":"f","arguments":{ "n" : 3 }}]})");
        if (!res.ok()) return 424;
        auto rdec = oxa::google::interactions::decode_response(*res);
        if (!rdec.ok()) return 425;
        auto renc = oxa::google::interactions::encode_response(rdec->value);
        if (!renc.ok() || !oxa::google::interactions::decode_response(renc->value).ok()) {
            std::cerr << "in-process tool response round trip failed\n";
            return 426;
        }
        auto wide = oxa::json::parse_lossless(R"({"model":"m","input":"hi","response_format":{"type":"text","mime_type":"application/json","schema":{"maximum":9223372036854775808}}})");
        if (!wide.ok()) return 427;
        auto wdec = oxa::google::interactions::decode_request(*wide);
        if (!wdec.ok()) return 428;
        auto wenc = oxa::google::interactions::encode_request(wdec->value);
        if (!wenc.ok() || !oxa::google::interactions::decode_request(wenc->value).ok()) {
            std::cerr << "in-process wide schema round trip failed\n";
            return 429;
        }
    }

    // Dropped custom tool blocks still validate fragment/input equality.
    {
        oxa::google::interactions::StreamEncoder encoder;
        std::vector<oxa::ir::Event> events{
            oxa::ir::Event{oxa::ir::MessageStart{"r", "m"}},
            oxa::ir::Event{oxa::ir::ContentBlockStart{0, oxa::ir::Block{oxa::ir::CustomToolUseBlock{"c", "f", "abc"}}}},
            oxa::ir::Event{oxa::ir::ContentBlockDelta{0, oxa::ir::CustomToolInputDelta{"xyz"}}}};
        for (const auto& event : events) {
            if (!encoder.apply(event).ok()) return 48;
        }
        if (encoder.apply(oxa::ir::Event{oxa::ir::ContentBlockStop{0}}).ok()) {
            std::cerr << "mismatched dropped custom tool block was accepted\n";
            return 49;
        }
    }

    // The model table applies on both directions and to streaming converters.
    {
        oxa::google::interactions::Options opts;
        opts.model_map.insert("in", "ir");
        auto wire = oxa::json::parse(R"({"model":"in","input":"hi"})");
        auto decoded = oxa::google::interactions::decode_request(*wire, opts);
        if (!decoded.ok() || decoded->value.model != "ir") return 50;
        oxa::google::interactions::Options out_opts;
        out_opts.model_map.insert("ir", "out");
        auto encoded = oxa::google::interactions::encode_request(decoded->value, out_opts);
        if (!encoded.ok() || oxa::json::serialize(encoded->value).find("\"model\":\"out\"") == std::string::npos) return 51;
        oxa::google::interactions::StreamDecoder decoder(opts);
        auto created = oxa::json::parse(R"({"event_type":"interaction.created","interaction":{"id":"r","model":"in"}})");
        auto events = decoder.feed(*created);
        if (!events.ok() || events->empty()) return 52;
        if (!std::holds_alternative<oxa::ir::MessageStart>((*events)[0]) || std::get<oxa::ir::MessageStart>((*events)[0]).model != "ir") return 53;
    }


    // Response text logprobs have no Interactions representation.
    {
        oxa::ir::Response response;
        response.id = "r";
        response.model = "m";
        response.stop_reason = "end_turn";
        oxa::ir::TextBlock text_block;
        text_block.text = "x";
        text_block.logprobs = std::string("[{\"token\":\"x\",\"logprob\":-1}]");
        response.content.push_back(std::move(text_block));
        auto encoded = oxa::google::interactions::encode_response(response);
        if (!encoded.ok()) return 54;
        bool found = false;
        for (const auto& loss : encoded->losses) {
            if (loss.path == "content[0]" && loss.field == "logprobs") found = true;
        }
        if (!found) {
            std::cerr << "missing logprobs loss\n";
            return 55;
        }
    }


    // Tool declaration parameters preserve their source spelling, including a
    // long decimal that a double round trip would round (spec/22 N-IX-8).
    {
        const std::string input = R"({"model":"m","input":"hi","tools":[{"type":"function","name":"f","parameters":{"type":"object","properties":{"x":{"maximum":0.12345678901234567890123456789}}}}]})";
        auto wire = oxa::json::parse_lossless(input);
        if (!wire.ok()) return 56;
        auto decoded = oxa::google::interactions::decode_request(*wire);
        if (!decoded.ok()) return 57;
        auto encoded = oxa::google::interactions::encode_request(decoded->value);
        if (!encoded.ok()) return 58;
        const std::string text = oxa::json::serialize(encoded->value);
        if (text.find("0.12345678901234567890123456789") == std::string::npos) {
            std::cerr << "tool parameters lost their source spelling: " << text << '\n';
            return 59;
        }
        auto round_trip = oxa::json::parse_lossless(text);
        if (!round_trip.ok() || !oxa::google::interactions::decode_request(*round_trip).ok()) return 60;
        // Replacing a whole subtree with a raw span must invalidate the stale
        // source so the edited token is emitted instead.
        auto schema = oxa::json::parse_lossless(R"({"type":"object","properties":{"x":{"maximum":0.12345678901234567890123456788}}})");
        if (!schema.ok()) return 65;
        *decoded->value.tools->front().input_schema.find("properties")->find("x") = std::move(*schema);
        auto edited_result = oxa::google::interactions::encode_request(decoded->value);
        if (!edited_result.ok() || oxa::json::serialize(edited_result->value).find("0.12345678901234567890123456788") == std::string::npos) return 66;
        // The other JSON-text faces keep the number's source spelling too.
        auto gemini = oxa::google::gemini::encode_request(decoded->value);
        auto chat = oxa::openai::chatcompletions::encode_request(decoded->value);
        auto responses = oxa::openai::responses::encode_request(decoded->value);
        if (!gemini.ok() || !chat.ok() || !responses.ok()) return 67;
        for (const auto& wire : {oxa::json::serialize(gemini->value), oxa::json::serialize(chat->value), oxa::json::serialize(responses->value)}) {
            if (wire.find("0.12345678901234567890123456788") == std::string::npos ||
                wire.find("0.12345678901234567890123456789") != std::string::npos) return 68;
        }
        // Ordinary integers keep their numeric type for in-memory consumers.
        {
            auto typed_wire = oxa::json::parse_lossless(R"({"model":"m","input":"hi","tools":[{"type":"function","name":"f","parameters":{"type":"object","maximum":7}}]})");
            if (!typed_wire.ok()) return 74;
            auto typed_request = oxa::google::interactions::decode_request(*typed_wire);
            if (!typed_request.ok()) return 75;
            auto typed_chat = oxa::openai::chatcompletions::encode_request(typed_request->value);
            auto typed_responses = oxa::openai::responses::encode_request(typed_request->value);
            auto typed_gemini = oxa::google::gemini::encode_request(typed_request->value);
            if (!typed_chat.ok() || !typed_responses.ok() || !typed_gemini.ok()) return 76;
            bool typed = typed_chat->value.find("tools")->as_array()[0].find("function")->find("parameters")->find("maximum")->is_int()
                && typed_responses->value.find("tools")->as_array()[0].find("parameters")->find("maximum")->is_int()
                && typed_gemini->value.find("tools")->as_array()[0].find("functionDeclarations")->as_array()[0].find("parameters")->find("maximum")->is_int();
            if (!typed) {
                std::cerr << "ordinary schema integer lost its numeric type\n";
                return 77;
            }
        }
        // Whole-valued doubles (7.0) keep their double type on every face,
        // including the Interactions object encoder.
        {
            auto double_wire = oxa::json::parse_lossless(R"({"model":"m","input":"hi","tools":[{"type":"function","name":"f","parameters":{"type":"object","maximum":7.0}}]})");
            if (!double_wire.ok()) return 80;
            auto double_request = oxa::google::interactions::decode_request(*double_wire);
            if (!double_request.ok()) return 81;
            auto double_ix = oxa::google::interactions::encode_request(double_request->value);
            auto double_chat = oxa::openai::chatcompletions::encode_request(double_request->value);
            auto double_responses = oxa::openai::responses::encode_request(double_request->value);
            auto double_gemini = oxa::google::gemini::encode_request(double_request->value);
            if (!double_ix.ok() || !double_chat.ok() || !double_responses.ok() || !double_gemini.ok()) return 82;
            auto* ix_params = double_ix->value.find("tools")->as_array()[0].find("parameters");
            bool ix_object = ix_params->is_object();
            bool typed_double = ix_params->find("maximum")->is_double()
                && double_chat->value.find("tools")->as_array()[0].find("function")->find("parameters")->find("maximum")->is_double()
                && double_responses->value.find("tools")->as_array()[0].find("parameters")->find("maximum")->is_double()
                && double_gemini->value.find("tools")->as_array()[0].find("functionDeclarations")->as_array()[0].find("parameters")->find("maximum")->is_double();
            if (!ix_object || !typed_double) {
                std::cerr << "whole-valued double lost its numeric type or object form\n";
                return 83;
            }
            if (oxa::json::serialize(double_ix->value).find("\"maximum\":7.0") == std::string::npos) return 84;
        }
        // The IR JSON document follows the current value (the subtree above was
        // edited to the ...88 token), and the second generation stays a real
        // object so IR and target reloads succeed.
        auto ir_text = oxa::ir::dump_request_json(decoded->value);
        if (!ir_text.ok()) return 61;
        if (ir_text->find("0.12345678901234567890123456788") == std::string::npos ||
            ir_text->find("0.12345678901234567890123456789") != std::string::npos) return 62;
        auto ir_round_trip = oxa::json::parse_lossless(*ir_text);
        if (!ir_round_trip.ok()) return 63;
        auto reloaded = oxa::ir::load_request(*ir_round_trip);
        if (!reloaded.ok()) return 64;
        auto direct = oxa::google::interactions::decode_request(encoded->value);
        if (!direct.ok() || !direct->value.tools->front().input_schema.is_object() ||
            !oxa::ir::load_request(oxa::ir::dump_request(direct->value)).ok()) return 65;
        auto target = oxa::anthropic::messages::encode_request_json(direct->value);
        if (!target.ok() || target->value.find("0.12345678901234567890123456789") == std::string::npos) {
            std::cerr << "Anthropic output lost tool schema precision\n";
            return 66;
        }
        auto edited = oxa::json::parse_lossless("0.12345678901234567890123456788");
        if (!edited.ok()) return 67;
        auto* maximum = direct->value.tools->front().input_schema.find("properties")->find("x")->find("maximum");
        if (!maximum) return 68;
        *maximum = *edited;
        auto changed = oxa::google::interactions::encode_request(direct->value);
        if (!changed.ok() || oxa::json::serialize(changed->value).find("0.12345678901234567890123456788") == std::string::npos) {
            std::cerr << "edited schema number was replaced by stale source\n";
            return 69;
        }
        auto changed_ir = oxa::ir::dump_request_json(direct->value);
        auto changed_target = oxa::anthropic::messages::encode_request_json(direct->value);
        if (!changed_ir.ok() || !changed_target.ok() ||
            changed_ir->find("0.12345678901234567890123456788") == std::string::npos ||
            changed_target->value.find("0.12345678901234567890123456788") == std::string::npos) return 73;
        // Wide numbers survive a self round trip on both JSON-text faces.
        const std::string wide = R"({"model":"m","max_tokens":8,"messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","name":"f","input_schema":{"maximum":1e400}}]})";
        auto wide_request = oxa::anthropic::messages::decode_request(std::string_view(wide));
        if (!wide_request.ok()) return 78;
        auto wide_target = oxa::anthropic::messages::encode_request_json(wide_request->value);
        if (!wide_target.ok() || wide_target->value.find("1e400") == std::string::npos ||
            !oxa::anthropic::messages::decode_request(std::string_view(wide_target->value)).ok()) return 79;
        const std::string huge = R"({"model":"m","input":"hi","tools":[{"type":"function","name":"f","parameters":{"maximum":1e400}}]})";
        auto huge_wire = oxa::json::parse_lossless(huge);
        if (!huge_wire.ok()) return 70;
        auto huge_req = oxa::google::interactions::decode_request(*huge_wire);
        if (!huge_req.ok()) return 71;
        auto huge_target = oxa::anthropic::messages::encode_request_json(huge_req->value);
        if (!huge_target.ok() || huge_target->value.find("1e400") == std::string::npos ||
            !oxa::anthropic::messages::decode_request(std::string_view(huge_target->value)).ok()) return 72;
    }

    {
        const auto wire = oxa::json::parse(
            R"({"model":"m","input":[{"type":"text","text":"Listen"},{"type":"audio","data":"QUJD","mime_type":"audio/OGG","channels":2,"sample_rate":16000},{"type":"text","text":"after"}]})");
        if (!wire.ok()) return 100;
        auto legacy = oxa::google::interactions::decode_request(*wire);
        if (!legacy.ok() || legacy->value.messages[0].content.size() != 2 ||
            legacy->losses.size() != 1 || legacy->losses[0].path != "input[1]") return 101;
        oxa::google::interactions::Options enabled;
        enabled.input_audio = true;
        auto decoded = oxa::google::interactions::decode_request(*wire, enabled);
        if (!decoded.ok() || decoded->value.messages[0].content.size() != 3 ||
            decoded->losses.size() != 2) return 102;
        const auto* audio = std::get_if<oxa::ir::AudioBlock>(&decoded->value.messages[0].content[1]);
        if (audio == nullptr || audio->source.type != "inline" ||
            !audio->source.media_type.has_value() || *audio->source.media_type != "audio/OGG" ||
            !audio->source.data.has_value() || *audio->source.data != "QUJD") return 103;
        if (!std::holds_alternative<oxa::ir::TextBlock>(decoded->value.messages[0].content[2])) return 104;
        bool saw_channels = false;
        bool saw_sample_rate = false;
        for (const auto& loss : decoded->losses) {
            if (loss.reason != "unmapped-field") return 105;
            if (loss.path == "input[1].channels") saw_channels = true;
            else if (loss.path == "input[1].sample_rate") saw_sample_rate = true;
            else return 105;
        }
        if (!saw_channels || !saw_sample_rate) return 105;

        const auto uri_wire = oxa::json::parse(
            R"({"model":"m","input":[{"type":"text","text":"Listen"},{"type":"audio","uri":"https://example.test/a.wav","mime_type":"audio/wav","channels":2}]})");
        if (!uri_wire.ok()) return 106;
        auto uri = oxa::google::interactions::decode_request(*uri_wire, enabled);
        if (!uri.ok() || uri->value.messages[0].content.size() != 1 || uri->losses.size() != 1 ||
            uri->losses[0].path != "input[1]" ||
            uri->losses[0].detail != "audio input has no representation on the target face") return 106;

        for (const char* item : {
                 R"({"type":"audio"})",
                 R"({"type":"audio","data":"QQ==","mime_type":"audio/wav","uri":"https://x"})",
                 R"({"type":"audio","data":"QQ==","mime_type":"audio/wav","uri":null})",
                 R"({"type":"audio","data":null,"mime_type":"audio/wav"})",
                 R"({"type":"audio","data":"","mime_type":"audio/wav"})",
                 R"({"type":"audio","data":5,"mime_type":"audio/wav"})",
                 R"({"type":"audio","data":"QQ=="})",
                 R"({"type":"audio","data":"QQ==","mime_type":""})",
                 R"({"type":"audio","data":"QQ==","mime_type":5})",
                 R"({"type":"audio","data":"QQ==","mime_type":"audio/"})",
                 R"({"type":"audio","data":"QQ==","mime_type":"image/png"})",
                 R"({"type":"audio","uri":5})",
                 R"({"type":"audio","uri":""})",
                 R"({"type":"audio","uri":"https://x","mime_type":"image/png"})"}) {
            const std::string raw = std::string(R"({"model":"m","input":[{"type":"text","text":"hi"},)") + item + "]}";
            auto bad = oxa::json::parse(raw);
            if (!bad.ok() || oxa::google::interactions::decode_request(*bad, enabled).ok()) return 107;
        }

        const auto step_wire = oxa::json::parse(
            R"({"model":"m","input":[{"type":"user_input","content":[{"type":"audio","data":"QUJD","mime_type":"audio/ogg","channels":2,"sample_rate":16000}]}]})");
        if (!step_wire.ok()) return 126;
        auto step = oxa::google::interactions::decode_request(*step_wire, enabled);
        if (!step.ok() || step->value.messages.size() != 1 ||
            step->value.messages[0].content.size() != 1 || step->losses.size() != 2) return 126;
        const auto* step_audio = std::get_if<oxa::ir::AudioBlock>(&step->value.messages[0].content[0]);
        if (step_audio == nullptr || !step_audio->source.media_type.has_value() ||
            *step_audio->source.media_type != "audio/ogg") return 126;
        for (const auto& loss : step->losses) {
            if (loss.reason != "unmapped-field") return 126;
            if (loss.path != "input[0].content[0].channels" &&
                loss.path != "input[0].content[0].sample_rate") return 126;
        }

        const auto assistant_wire = oxa::json::parse(
            R"({"model":"m","input":[{"type":"user_input","content":[{"type":"text","text":"q"}]},{"type":"model_output","content":[{"type":"audio","data":5,"uri":null}]}]})");
        if (!assistant_wire.ok()) return 108;
        auto assistant = oxa::google::interactions::decode_request(*assistant_wire, enabled);
        if (!assistant.ok() || assistant->value.messages.size() != 1 || assistant->losses.size() != 1 ||
            assistant->losses[0].path != "input[1].content[0]") return 108;

        const auto response_wire = oxa::json::parse(
            R"({"id":"r","model":"m","status":"completed","steps":[{"type":"model_output","content":[{"type":"audio","data":5}]}]})");
        if (!response_wire.ok()) return 109;
        auto response = oxa::google::interactions::decode_response(*response_wire, enabled);
        if (!response.ok() || !response->value.content.empty() || response->losses.size() != 1 ||
            response->losses[0].path != "steps[0].content[0]") return 109;

        oxa::ir::Request audio_request;
        audio_request.model = "m";
        oxa::ir::AudioSource source;
        source.type = "inline";
        source.media_type = "audio/ogg";
        source.data = "QUJD";
        oxa::ir::AudioBlock audio_block{std::move(source)};
        audio_request.messages = {{"user",
                                   {oxa::ir::Block{oxa::ir::TextBlock{"Listen"}},
                                    oxa::ir::Block{audio_block},
                                    oxa::ir::Block{oxa::ir::TextBlock{"after"}}}}};
        auto legacy_encode = oxa::google::interactions::encode_request(audio_request);
        if (!legacy_encode.ok() || legacy_encode->losses.size() != 1 ||
            legacy_encode->losses[0].path != "messages[0].content[1]" ||
            oxa::json::serialize(legacy_encode->value).find("\"audio\"") != std::string::npos) return 110;
        auto encoded = oxa::google::interactions::encode_request(audio_request, enabled);
        if (!encoded.ok() || !encoded->losses.empty()) return 111;
        const std::string encoded_text = oxa::json::serialize(encoded->value);
        if (encoded_text.find(R"("type":"audio")") == std::string::npos ||
            encoded_text.find(R"("mime_type":"audio/ogg")") == std::string::npos ||
            encoded_text.find(R"("data":"QUJD")") == std::string::npos) return 112;

        auto& typed_audio = std::get<oxa::ir::AudioBlock>(audio_request.messages[0].content[1]);
        oxa::ir::NativeAnnotation marker;
        marker.source = "future_provider";
        marker.kind = "marker";
        marker.value = "true";
        typed_audio.native.push_back(marker);
        auto annotated = oxa::google::interactions::encode_request(audio_request, enabled);
        if (!annotated.ok() || annotated->losses.size() != 1 ||
            annotated->losses[0].path != "messages[0].content[1].native[0]" ||
            annotated->losses[0].field != "source") return 113;

        oxa::ir::Request unsupported;
        unsupported.model = "m";
        oxa::ir::AudioSource reference_source;
        reference_source.type = "reference";
        reference_source.provider = "google";
        reference_source.reference_type = "file_uri";
        reference_source.value = "https://x";
        reference_source.media_type = "audio/ogg";
        oxa::ir::AudioSource bad_mime_source;
        bad_mime_source.type = "inline";
        bad_mime_source.media_type = "image/png";
        bad_mime_source.data = "QQ==";
        oxa::ir::AudioSource empty_data_source;
        empty_data_source.type = "inline";
        empty_data_source.media_type = "audio/wav";
        empty_data_source.data = "";
        unsupported.messages = {{"user",
                                 {oxa::ir::Block{oxa::ir::TextBlock{"Keep"}},
                                  oxa::ir::Block{oxa::ir::AudioBlock{std::move(reference_source)}},
                                  oxa::ir::Block{oxa::ir::AudioBlock{std::move(bad_mime_source)}},
                                  oxa::ir::Block{oxa::ir::AudioBlock{std::move(empty_data_source)}}}}};
        auto omitted = oxa::google::interactions::encode_request(unsupported, enabled);
        if (!omitted.ok() || omitted->losses.size() != 3 ||
            oxa::json::serialize(omitted->value).find("\"audio\"") != std::string::npos) return 114;
        for (std::size_t index = 0; index < 3; ++index) {
            const auto& loss = omitted->losses[index];
            if (loss.path != "messages[0].content[" + std::to_string(index + 1) + "]" ||
                loss.field != "type" || loss.reason != "unsupported-semantic" ||
                loss.detail != "audio input has no representation on the target face") return 115;
        }

        oxa::ir::AudioSource inline_source;
        inline_source.type = "inline";
        inline_source.media_type = "audio/wav";
        inline_source.data = "QQ==";
        oxa::ir::AudioBlock tool_audio{inline_source};
        oxa::ir::Request tool_turn;
        tool_turn.model = "m";
        tool_turn.messages = {
            {"user", {oxa::ir::Block{oxa::ir::TextBlock{"go"}}}},
            {"assistant",
             {oxa::ir::Block{oxa::ir::ToolUseBlock{"c", "f", "{}"}},
              oxa::ir::Block{tool_audio}}},
            {"user",
             {oxa::ir::Block{oxa::ir::ToolResultBlock{
                 "c",
                 {oxa::ir::BlockHolder{oxa::ir::Block{oxa::ir::TextBlock{"a"}}},
                  oxa::ir::BlockHolder{oxa::ir::Block{tool_audio}},
                  oxa::ir::BlockHolder{oxa::ir::Block{oxa::ir::TextBlock{"b"}}}}}}}}};
        auto tool_encoded = oxa::google::interactions::encode_request(tool_turn, enabled);
        if (!tool_encoded.ok() || tool_encoded->losses.size() != 2 ||
            oxa::json::serialize(tool_encoded->value).find(R"("result":"ab")") == std::string::npos ||
            tool_encoded->losses[0].path != "messages[1].content[1]" ||
            tool_encoded->losses[1].path != "messages[2].content[0].content[1]") return 116;
        if (oxa::google::interactions::encode_request(tool_turn).ok()) return 117;

        // A tool result left with no text after the audio drop is a structural
        // error even with the option enabled.
        oxa::ir::Request audio_only_result;
        audio_only_result.model = "m";
        audio_only_result.messages = {
            {"user", {oxa::ir::Block{oxa::ir::TextBlock{"go"}}}},
            {"user",
             {oxa::ir::Block{oxa::ir::ToolResultBlock{
                 "c",
                 {oxa::ir::BlockHolder{oxa::ir::Block{tool_audio}}}}}}}};
        if (oxa::google::interactions::encode_request(audio_only_result, enabled).ok()) return 127;

        auto strict = oxa::google::interactions::encode_request_strict_schema(audio_request, enabled);
        if (!strict.ok() || !strict->value.has_value() ||
            oxa::json::serialize(*strict->value).find("\"audio\"") == std::string::npos) return 118;
    }

    std::cout << "ok\n";
    return 0;
}
