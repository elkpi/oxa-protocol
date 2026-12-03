#include "oxa/google/interactions.hpp"
#include "oxa/vectest.hpp"

#include <cstdio>
#include <iostream>
#include <variant>

namespace {

class InteractionsConverter : public oxa::vectest::Converter {
public:
    std::string_view face() const override { return "interactions"; }
    oxa::StatusOr<oxa::Conversion<oxa::ir::Request>> decode_request(const oxa::json::Value& wire) const override {
        return oxa::google::interactions::decode_request(wire);
    }
    oxa::StatusOr<oxa::Conversion<oxa::ir::Response>> decode_response(const oxa::json::Value& wire) const override {
        return oxa::google::interactions::decode_response(wire);
    }
    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_request(const oxa::ir::Request& request) const override {
        return oxa::google::interactions::encode_request(request);
    }
    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_response(const oxa::ir::Response& response) const override {
        return oxa::google::interactions::encode_response(response);
    }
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
    auto report = oxa::vectest::run_nonstream(InteractionsConverter{});
    if (!report.ok()) {
        std::cerr << report.status().to_string() << '\n';
        return 6;
    }
    for (const auto& failure : report->failures) {
        std::fprintf(stderr, "%s: %s\n", failure.vector_name.c_str(), failure.message.c_str());
    }
    if (!report->failures.empty() || report->executed != 22) return 7;

    const std::string arguments = R"({ "city": "P\u0061ris", "n": 1e+01 })";
    const std::string call = R"({"type":"function_call","id":"c1","name":"weather","arguments":)" + arguments + "}";
    auto request_wire = oxa::json::parse(R"({"model":"m","input":[)" + call + R"(,{"type":"function_result","call_id":"c1","result":"ok"}]})");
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
        if (oxa::google::interactions::encode_request(tool_request).ok()) return 33;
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
    std::cout << "ok\n";
    return 0;
}
