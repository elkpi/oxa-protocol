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
    if (!report->failures.empty() || report->executed != 16) return 7;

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
