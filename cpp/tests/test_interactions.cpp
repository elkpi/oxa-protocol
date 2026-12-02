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
    if (!report->failures.empty() || report->executed != 15) return 7;
    std::cout << "ok\n";
    return 0;
}
