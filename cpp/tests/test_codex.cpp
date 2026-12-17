#include <fstream>
#include <iterator>
#include <string>

#include "oxa/openai/codex.hpp"
#include "oxa/openai/chatcompletions.hpp"
#include "oxa/openai/responses.hpp"
#include "oxa/json.hpp"
#include "test_util.hpp"

namespace codex = oxa::openai::codex;
using oxa::json::Value;

static Value to_json(const codex::Report& report) {
    auto fields = Value::array();
    for (const auto& f : report.fields) {
        auto path = Value::array();
        for (const auto& key : f.path) path.push_back(Value::string(key));
        fields.push_back(Value::object({{"path", std::move(path)},
                                        {"classification", Value::string(f.classification)},
                                        {"type", Value::string(f.type)}}));
    }
    auto out = Value::object({{"status", Value::string(report.status)},
                              {"source", Value::string(report.source)},
                              {"fields", std::move(fields)}});
    if (!report.code.empty()) out.set("code", Value::string(report.code));
    if (report.ui_locale) out.set("ui_locale", Value::string(*report.ui_locale));
    return out;
}

int main() {
    std::ifstream input("../testdata/codex-metadata.json");
    CHECK(input.good());
    std::string raw((std::istreambuf_iterator<char>(input)), {});
    auto cases = oxa::json::parse(raw);
    CHECK(cases.ok() && cases->is_array() && !cases->as_array().empty());
    for (const auto& c : cases->as_array()) {
        codex::Options opts;
        const auto& o = *c.get("options");
        if (auto v = o.get("include_ui_locale")) opts.include_ui_locale = v->as_bool();
        if (auto v = o.get("max_request_bytes")) opts.max_request_bytes = v->as_int();
        if (auto v = o.get("max_turn_bytes")) opts.max_turn_bytes = v->as_int();
        if (auto v = o.get("max_depth")) opts.max_depth = v->as_int();
        if (auto v = o.get("max_keys")) opts.max_keys = v->as_int();
        if (auto v = o.get("max_fields")) opts.max_fields = v->as_int();
        auto inspect = c.get("source")->as_string() == "turn" ? codex::inspect_turn : codex::inspect_request;
        auto actual = to_json(inspect(c.get("raw")->as_string(), opts));
        CHECK_MSG(oxa::json::structurally_equal(actual, *c.get("expected")), c.get("name")->as_string());
    }
    CHECK(codex::inspect_turn("{\"ui_locale\":\"\xff\"}").code == "invalid_json");

    // 大请求不含 client_metadata 时应为 absent，不应随业务字段数量放大内存。
    {
        auto report = codex::inspect_request("{\"input\":\"" + std::string(4 * 1024 * 1024, 'x') + "\"}");
        CHECK_MSG(report.status == "absent" && report.code.empty(), "large unrelated request");
    }

    // 检查与转换互不影响：检查失败不改变转换，客户端元数据不泄露，工具参数原文保留。
    {
        const std::string raw = R"JSON({"model":"m","input":[{"role":"user","content":"Weather?"},{"type":"function_call","call_id":"c","name":"weather","arguments":"{ \"n\" : 1.00 }"},{"type":"function_call_output","call_id":"c","output":"ok"}],"metadata":{"visible":"yes"},"client_metadata":{"session_id":"PRIVATE","x-codex-turn-metadata":"{\"ui_locale\":\"PRIVATE\",\"ui_locale\":\"PRIVATE\"}"}})JSON";
        CHECK(codex::inspect_request(raw, {.include_ui_locale = true}).code == "duplicate_key");
        auto decoded = oxa::openai::responses::decode_request(raw);
        CHECK_MSG(decoded.ok(), decoded.status().to_string());
        bool saw_client_metadata = false;
        for (const auto& loss : decoded->losses) saw_client_metadata |= loss.path == "client_metadata";
        CHECK(saw_client_metadata);
        auto encoded = oxa::openai::responses::encode_request(decoded->value);
        CHECK_MSG(encoded.ok(), encoded.status().to_string());
        const auto text = oxa::json::serialize(encoded->value);
        CHECK(text.find("PRIVATE") == std::string::npos && text.find("session_id") == std::string::npos);
        CHECK(text.find("1.00") != std::string::npos);
        auto cross = oxa::openai::chatcompletions::encode_request(decoded->value);
        CHECK_MSG(cross.ok(), cross.status().to_string());
        CHECK(oxa::json::serialize(cross->value).find("PRIVATE") == std::string::npos);
    }

    // 通用向量比较器按无序集合核对 Loss；这里直接锁定 client_metadata 向量的源顺序（spec/02 §3）。
    // oxa::json 的对象按键排序，所以请求文本内联，并先核对它与向量文件一致。
    {
        struct Sample {
            const char* name;
            const char* raw;
        };
        const Sample samples[] = {
            {"desktop", R"({"model":"example-model","stream":true,"input":"hello","client_metadata":{"x-codex-turn-metadata":"{\"request_kind\":\"turn\",\"turn_id\":\"turn-1\",\"ui_locale\":\"zh-CN\"}"}})"},
            {"turn", R"({"model":"example-model","stream":true,"input":"hello","client_metadata":{"x-codex-turn-metadata":"{\"request_kind\":\"turn\",\"turn_id\":\"turn-1\"}"}})"},
            {"unknown", R"({"model":"example-model","input":"hello","client_metadata":42,"future":false})"},
        };
        for (const auto& sample : samples) {
            std::ifstream input(std::string("../vectors/responses/nonstream/codex-") + sample.name +
                                "-request-to-ir.json");
            CHECK(input.good());
            std::string text((std::istreambuf_iterator<char>(input)), {});
            auto vector = oxa::json::parse(text);
            auto inline_request = oxa::json::parse(sample.raw);
            CHECK(vector.ok() && inline_request.ok());
            CHECK_MSG(oxa::json::structurally_equal(*inline_request, *vector->get("input")), sample.name);
            auto decoded = oxa::openai::responses::decode_request(sample.raw);
            CHECK_MSG(decoded.ok(), decoded.status().to_string());
            const auto& expected = vector->get("expected_losses")->as_array();
            CHECK_MSG(decoded->losses.size() == expected.size(), sample.name);
            for (std::size_t i = 0; i < expected.size(); ++i) {
                CHECK_MSG(decoded->losses[i].path == expected[i].get("path")->as_string(), sample.name);
            }
        }
    }

    // 默认预算下，大字节输入可接受；max_fields 默认 1,024，可调高到硬上限，
    // 超过默认值的元数据不应被 1,024 硬截断（spec/23）。
    {
        auto build = [](int n) {
            std::string keys = "{";
            for (int i = 0; i < n; ++i) {
                if (i) keys += ',';
                keys += "\"k" + std::to_string(i) + "\":0";
            }
            return keys + '}';
        };
        auto at_default = codex::inspect_turn(build(1024));
        CHECK_MSG(at_default.code.empty() && at_default.fields.size() == 1024, "default field limit");
        auto over_default = codex::inspect_turn(build(1025));
        CHECK_MSG(over_default.status == "limit_exceeded" && over_default.code == "field_limit",
                  "keys beyond default field limit");
        codex::Options raised;
        raised.max_fields = 1025;
        auto raised_report = codex::inspect_turn(build(1025), raised);
        CHECK_MSG(raised_report.code.empty() && raised_report.fields.size() == 1025, "raised field limit");
        auto large = build(20000);
        codex::Options raised_large;
        raised_large.max_fields = 20000;
        CHECK_MSG(codex::inspect_turn(large, raised_large).fields.size() == 20000, "20000 raised");
        codex::Options hard_cap;
        hard_cap.max_fields = 2000000;
        CHECK_MSG(codex::inspect_turn(large, hard_cap).fields.size() == 20000, "hard cap clamp");
        CHECK_MSG(codex::inspect_turn("{\"x\":\"" + std::string(70000, 'a') + "\"}").code.empty(),
                  "turn bytes");
        CHECK_MSG(codex::inspect_request("{\"client_metadata\":{\"x\":\"" + std::string(8500000, 'a') +
                                         "\"}}").code.empty(),
                  "request bytes");
    }
}
