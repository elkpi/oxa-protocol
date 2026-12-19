#include <algorithm>
#include <fstream>
#include <iterator>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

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

static std::string_view probe_kind(std::string_view kind) {
    if (kind == "string" || kind == "any") return "\"probe\"";
    if (kind == "number") return "1";
    if (kind == "boolean") return "true";
    if (kind == "object") return "{}";
    if (kind == "array") return "[]";
    if (kind == "null") return "null";
    oxatest::fail("probe_kind", __FILE__, __LINE__, std::string(kind));
    return {};
}

static std::string quote_json(std::string_view text) {
    std::string out = "\"";
    for (const char c : text) {
        if (c == '"' || c == '\\') out.push_back('\\');
        out.push_back(c);
    }
    out.push_back('"');
    return out;
}

static codex::Field inspect_turn_field(std::string_view key, std::string_view value) {
    const std::string raw = "{" + quote_json(key) + ":" + std::string(value) + "}";
    const auto report = codex::inspect_turn(raw);
    CHECK_MSG(report.code.empty(), std::string(key));
    CHECK_MSG(report.fields.size() == 1, std::string(key));
    return report.fields[0];
}

static codex::Field inspect_flat_field(std::string_view key, std::string_view value) {
    const std::string raw = "{\"client_metadata\":{" + quote_json(key) + ":" +
                            std::string(value) + "}}";
    const auto report = codex::inspect_request(raw);
    CHECK_MSG(report.code.empty(), std::string(key));
    CHECK_MSG(!report.fields.empty(), std::string(key));
    return report.fields[0];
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

    // 公开清单必须等于清单文件的推导结果；期望值不经过生成表。
    {
        std::ifstream manifest_input("../docs/codex-metadata-fields.json");
        CHECK(manifest_input.good());
        std::string manifest_raw((std::istreambuf_iterator<char>(manifest_input)), {});
        auto manifest = oxa::json::parse(manifest_raw);
        CHECK(manifest.ok() && manifest->is_object());
        const auto* groups = manifest->get("groups");
        CHECK(groups != nullptr && groups->is_array());
        std::vector<std::string> flat;
        std::vector<std::pair<std::string, std::string>> turn;
        std::vector<std::string> observed;
        for (const auto& group : groups->as_array()) {
            const auto* path = group.get("path");
            const auto* classification = group.get("classification");
            CHECK(path != nullptr && path->is_array());
            CHECK(classification != nullptr && classification->is_string());
            for (const auto& [kind, bucket] : group.as_object()) {
                if (kind == "path" || kind == "classification" || kind == "source") continue;
                CHECK(bucket.is_array());
                for (const auto& name : bucket.as_array()) {
                    CHECK(name.is_string());
                    if (classification->as_string() == "observed") {
                        observed.push_back(name.as_string());
                    } else if (path->as_array().size() == 1) {
                        flat.push_back(name.as_string());
                    } else {
                        turn.emplace_back(name.as_string(), kind);
                    }
                }
            }
        }
        std::sort(flat.begin(), flat.end());
        std::sort(turn.begin(), turn.end());
        std::sort(observed.begin(), observed.end());
        const auto fields = codex::catalog();
        CHECK(fields.declared_flat.size() == flat.size());
        for (std::size_t i = 0; i < flat.size(); ++i) CHECK(fields.declared_flat[i] == flat[i]);
        CHECK(fields.declared_turn.size() == turn.size());
        for (std::size_t i = 0; i < turn.size(); ++i) {
            CHECK(fields.declared_turn[i].key == turn[i].first);
            CHECK(fields.declared_turn[i].kind == turn[i].second);
        }
        CHECK(fields.observed_turn.size() == observed.size());
        for (std::size_t i = 0; i < observed.size(); ++i)
            CHECK(fields.observed_turn[i] == observed[i]);
    }

    // 三个集合按键名升序且无重复，声明类型取自固定词表。
    {
        const auto fields = codex::catalog();
        for (std::size_t i = 1; i < fields.declared_flat.size(); ++i)
            CHECK(fields.declared_flat[i - 1] < fields.declared_flat[i]);
        for (std::size_t i = 1; i < fields.declared_turn.size(); ++i)
            CHECK(fields.declared_turn[i - 1].key < fields.declared_turn[i].key);
        for (std::size_t i = 1; i < fields.observed_turn.size(); ++i)
            CHECK(fields.observed_turn[i - 1] < fields.observed_turn[i]);
        auto valid_kind = [](std::string_view kind) {
            return kind == "string" || kind == "number" || kind == "boolean" || kind == "object" ||
                   kind == "array" || kind == "null" || kind == "any";
        };
        for (const auto& field : fields.declared_turn) CHECK(valid_kind(field.kind));
    }

    // 分类入口与检查器逐键一致。
    {
        const auto fields = codex::catalog();
        for (const auto& f : fields.declared_turn) {
            const auto result = codex::classify_turn_key(f.key);
            CHECK(result.classification == "declared");
            CHECK(result.kind.has_value() && *result.kind == f.kind);
            CHECK(result.listed);
            const auto inspected = inspect_turn_field(f.key, probe_kind(f.kind));
            CHECK(inspected.classification == "declared");
            if (f.kind != "any") CHECK(std::string_view(inspected.type) == f.kind);
        }
        for (const auto key : fields.observed_turn) {
            const auto result = codex::classify_turn_key(key);
            CHECK(result.classification == "observed" && !result.kind.has_value() && result.listed);
            CHECK(inspect_turn_field(key, "\"probe\"").classification == "observed");
        }
        for (const auto key : fields.declared_flat) {
            const auto result = codex::classify_flat_key(key);
            CHECK(result.classification == "declared" && result.listed);
            const auto value = key == codex::CARRIER ? "\"{}\"" : "\"probe\"";
            CHECK(inspect_flat_field(key, value).classification == "declared");
        }
        for (const auto key : {std::string_view("parent_response_id"), codex::CARRIER,
                               std::string_view("UI_locale"), std::string_view("ui_locale."),
                               std::string_view("a.b"), std::string_view("")}) {
            const auto result = codex::classify_turn_key(key);
            CHECK(result.classification == "unknown" && !result.kind.has_value() && !result.listed);
            CHECK(inspect_turn_field(key, "\"probe\"").classification == "unknown");
        }
        for (const auto key : {std::string_view("ui_locale"), std::string_view("request_kind"),
                               std::string_view("workspaces"), std::string_view("UI_locale"),
                               std::string_view("a.b"), std::string_view("")}) {
            const auto result = codex::classify_flat_key(key);
            CHECK(result.classification == "unknown" && !result.listed);
            CHECK(inspect_flat_field(key, "\"probe\"").classification == "unknown");
        }
    }

    // 分类入口不读取载荷，不做类型匹配。
    {
        const auto result = codex::classify_turn_key("workspaces");
        CHECK(result.classification == "declared" && result.kind && *result.kind == "object" &&
              result.listed);
        CHECK(codex::inspect_turn("{\"workspaces\":\"wrong\"}").code == "type_mismatch");
        const auto flat = codex::classify_flat_key(codex::CARRIER);
        CHECK(flat.classification == "declared" && flat.listed);
        CHECK(codex::inspect_request("{\"client_metadata\":{\"x-codex-turn-metadata\":42}}").code ==
              "type_mismatch");
    }

    // 载体键常量与分层分类。
    {
        CHECK(codex::CARRIER == "x-codex-turn-metadata");
        const auto report = codex::inspect_request(
            R"({"client_metadata":{"x-codex-turn-metadata":"{\"request_kind\":\"turn\"}"}})");
        CHECK(report.code.empty() && report.fields.size() == 2);
        CHECK((report.fields[1].path ==
               std::vector<std::string>{"client_metadata", std::string(codex::CARRIER),
                                        "request_kind"}));
        const auto flat = codex::classify_flat_key(codex::CARRIER);
        CHECK(flat.classification == "declared" && flat.listed);
        const auto turn = codex::classify_turn_key(codex::CARRIER);
        CHECK(turn.classification == "unknown" && !turn.kind && !turn.listed);
    }
}
