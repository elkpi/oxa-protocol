#include <stdexcept>

#include "oxa/anthropic/messages.hpp"
#include "oxa/google/gemini.hpp"
#include "oxa/google/interactions.hpp"
#include "oxa/openai/chatcompletions.hpp"
#include "oxa/openai/responses.hpp"
#include "oxa/systemone/jev.hpp"
#include "oxa/vectest.hpp"
#include "test_util.hpp"

class AnthropicConverter : public oxa::vectest::Converter {
public:
    std::string_view face() const override {
        return "anthropic";
    }

    oxa::StatusOr<oxa::Conversion<oxa::ir::Request>> decode_request(
        const oxa::json::Value& wire) const override {
        return oxa::anthropic::messages::decode_request(wire);
    }

    oxa::StatusOr<oxa::Conversion<oxa::ir::Response>> decode_response(
        const oxa::json::Value& wire) const override {
        return oxa::anthropic::messages::decode_response(wire);
    }

    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_request(
        const oxa::ir::Request& req) const override {
        return oxa::anthropic::messages::encode_request(req);
    }

    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_response(
        const oxa::ir::Response& resp) const override {
        return oxa::anthropic::messages::encode_response(resp);
    }
};

int main() {
    {
        const std::string schema = R"({ "type" : "object", "properties" : { "n" : {"type":"string"} } })";
        const std::string raw = R"({"model":"claude","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"output_config":{"format":{"type":"json_schema","schema":)" + schema + "}}}";
        auto decoded = oxa::anthropic::messages::decode_request(std::string_view(raw));
        CHECK(decoded.ok());
        CHECK(decoded->losses.empty());
        auto canonical = oxa::ir::dump_request_json(decoded->value);
        CHECK(canonical.ok());
        CHECK(canonical->find(schema) != std::string::npos);
        auto canonical_value = oxa::json::parse(*canonical);
        CHECK(canonical_value.ok());
        auto restored = oxa::ir::load_request(*canonical_value);
        CHECK(restored.ok());
        auto encoded = oxa::anthropic::messages::encode_request_json(*restored);
        CHECK(encoded.ok());
        CHECK(encoded->losses.empty());
        CHECK(encoded->value.find(schema) != std::string::npos);
        restored->params->response_format->schema->set("title", oxa::json::Value::string("changed"));
        CHECK(!oxa::anthropic::messages::encode_request_json(*restored).ok());
        auto invalid_schema = oxa::json::Value::object();
        invalid_schema.set("default", oxa::json::Value::raw("invalid JSON"));
        restored->params->response_format->schema = std::move(invalid_schema);
        CHECK(!oxa::anthropic::messages::encode_request_json(*restored).ok());
    }
    {
        const std::string raw = R"({"model":"claude","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"output_config":{"format":{"type":"json_schema","schema":{"type":"object","maximum":123456789012345678901234567890,"default":1e400}}}})";
        auto decoded = oxa::anthropic::messages::decode_request(std::string_view(raw));
        CHECK(decoded.ok());
        auto canonical = oxa::ir::dump_request_json(decoded->value);
        CHECK(canonical.ok());
        auto canonical_value = oxa::json::parse_lossless(*canonical);
        CHECK(canonical_value.ok());
        auto restored = oxa::ir::load_request(*canonical_value);
        CHECK(restored.ok());
        auto encoded = oxa::anthropic::messages::encode_request_json(*restored);
        CHECK(encoded.ok());
        CHECK(encoded->value.find("123456789012345678901234567890") != std::string::npos);
        CHECK(encoded->value.find("1e400") != std::string::npos);
    }
    {
        const std::string schema = R"({ "type" : "object", "maximum" : 1e400 })";
        const std::string chat = R"({"model":"m","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"response_format":{"type":"json_schema","json_schema":{"name":"result","schema":)" + schema + "}}}";
        const std::string responses = R"({"model":"m","max_output_tokens":64,"input":"hi","text":{"format":{"type":"json_schema","name":"result","schema":)" + schema + "}}}";
        auto chat_req = oxa::openai::chatcompletions::decode_request(std::string_view(chat));
        auto responses_req = oxa::openai::responses::decode_request(std::string_view(responses));
        CHECK(chat_req.ok());
        CHECK(responses_req.ok());
        for (const auto* req : {&chat_req->value, &responses_req->value}) {
            auto canonical = oxa::ir::dump_request_json(*req);
            CHECK(canonical.ok());
            CHECK(canonical->find(schema) != std::string::npos);
            auto out = oxa::anthropic::messages::encode_request_json(*req);
            CHECK(out.ok());
            CHECK(out->losses.size() == 1);
            CHECK(out->value.find(schema) != std::string::npos);
        }
    }
    {
        const std::string prefix = R"({"model":"m","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"output_config":)";
        auto null_config = oxa::anthropic::messages::decode_request(std::string_view(prefix + "null}"));
        CHECK(null_config.ok());
        CHECK(null_config->losses.empty());
        for (const std::string value : {"[]", "42", R"("invalid")", "false"}) {
            CHECK(!oxa::anthropic::messages::decode_request(std::string_view(prefix + value + "}")).ok());
        }
    }
    {
        for (const std::string format : {"null", "{}", R"({"type":"json_schema"})", R"({"type":"json_schema","schema":null})", R"({"type":"json_schema","schema":[]})", R"({"type":false})", R"({"type":[]})"}) {
            const std::string raw = R"({"model":"m","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"output_config":{"format":)" + format + "}}";
            CHECK(!oxa::anthropic::messages::decode_request(std::string_view(raw)).ok());
        }
    }
    {
        const std::string raw = R"({"model":"claude","max_tokens":64,"temperature":1e400,"messages":[{"role":"user","content":"hi"}]})";
        CHECK(!oxa::anthropic::messages::decode_request(std::string_view(raw)).ok());
    }
    auto conflicting_document = oxa::anthropic::messages::decode_request(
        R"({"model":"m","max_tokens":1,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"base64","media_type":"application/pdf","data":"YQ==","url":""}}]}]})");
    CHECK(!conflicting_document.ok());
    {
        const std::pair<const char*, const char*> cases[] = {
            {R"({"model":"m","max_tokens":1,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"text","media_type":"text/plain"}}]}]})", "source.data is required"},
            {R"({"model":"m","max_tokens":1,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"text","media_type":"text/plain","data":""}}]}]})", "source.data is required"},
            {R"({"model":"m","max_tokens":1,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"text","media_type":"text/html","data":"x"}}]}]})", "source.media_type must be text/plain"},
            {R"({"model":"m","max_tokens":1,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"text","media_type":"text/plain","data":"x","file_id":"f"}}]}]})", "conflicting source fields"},
            {R"({"model":"m","max_tokens":1,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"content"}}]}]})", "source.content is required"},
            {R"({"model":"m","max_tokens":1,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"content","content":""}}]}]})", "source.content is required"},
            {R"({"model":"m","max_tokens":1,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"content","content":[]}}]}]})", "source.content is required"},
            {R"({"model":"m","max_tokens":1,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"content","content":null}}]}]})", "source.content must be a string or array"},
            {R"({"model":"m","max_tokens":1,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"content","content":"x","url":"https://example.com/a"}}]}]})", "conflicting source fields"},
        };
        for (const auto& [raw, want] : cases) {
            auto decoded = oxa::anthropic::messages::decode_request(std::string_view(raw));
            CHECK(!decoded.ok());
            if (!decoded.ok()) CHECK(decoded.status().to_string().find(want) != std::string::npos);
        }
    }

    {
        // An IR document with an empty url alongside file_id renders the file source.
        auto wire_res = oxa::json::parse(
            R"({"specVersion":"0.2.0","model":"m","params":{"max_tokens":1},"messages":[{"role":"user","content":[{"type":"text","text":"keep"},{"type":"document","file_id":"f","url":""}]}]})");
        CHECK(wire_res.ok());
        auto doc_req_res = oxa::ir::load_request(*wire_res);
        CHECK(doc_req_res.ok());
        auto encoded = oxa::anthropic::messages::encode_request(*doc_req_res);
        CHECK(encoded.ok());
        CHECK(encoded->losses.empty());
        const auto* content = encoded->value.find("messages");
        CHECK(content != nullptr && content->as_array().size() == 1);
        const auto& blocks = content->as_array()[0].find("content")->as_array();
        const auto* source = blocks[1].find("source");
        CHECK(source != nullptr);
        CHECK(source->find("type")->as_string() == "file");
        CHECK(source->find("file_id")->as_string() == "f");
    }
    {
        // A document block in a response position is dropped with exactly one loss.
        oxa::ir::Response resp;
        resp.id = "r";
        resp.model = "m";
        resp.stop_reason = std::string(oxa::ir::STOP_END_TURN);
        oxa::ir::DocumentBlock doc;
        doc.file_id = "f";
        resp.content.push_back(doc);
        auto encoded = oxa::anthropic::messages::encode_response(resp);
        CHECK(encoded.ok());
        CHECK(encoded->losses.size() == 1);
        CHECK(encoded->losses[0].reason == oxa::ir::LOSS_UNSUPPORTED_SEMANTIC);
        CHECK(encoded->value.find("content")->as_array().empty());
    }
#if defined(__EXCEPTIONS) || defined(__cpp_exceptions)
    {
        // dump_block (response side) refuses document blocks.
        oxa::ir::DocumentBlock doc;
        doc.file_id = "f";
        bool threw = false;
        try {
            static_cast<void>(oxa::ir::dump_block(oxa::ir::Block(doc)));
        } catch (const std::invalid_argument&) {
            threw = true;
        }
        CHECK(threw);
    }
#endif

    AnthropicConverter conv;
    auto rep_res = oxa::vectest::run_nonstream(conv);
    CHECK_MSG(rep_res.ok(), rep_res.status().to_string());
    if (!rep_res->failures.empty()) {
        for (const auto& f : rep_res->failures) {
            std::fprintf(stderr, "FAIL: %s: %s\n", f.vector_name.c_str(), f.message.c_str());
        }
    }
    CHECK(rep_res->failures.empty());
    CHECK(rep_res->executed == 191);

    // Test non-positive budget rejection in enabled thinking
    {
        for (const char* budget_str : {"0", "-1", "-100"}) {
            std::string raw = std::string(R"({"model":"claude-opus-5-5","max_tokens":1024,"messages":[{"role":"user","content":"Hi"}],"thinking":{"type":"enabled","budget_tokens":)") + budget_str + "}}";
            auto wire = oxa::json::parse(raw);
            CHECK(wire.ok());
            auto dec = oxa::anthropic::messages::decode_request(*wire);
            CHECK(!dec.ok());
        }
        auto wire_missing = oxa::json::parse(R"({"model":"claude-opus-5-5","max_tokens":1024,"messages":[{"role":"user","content":"Hi"}],"thinking":{"type":"enabled"}})");
        CHECK(wire_missing.ok());
        auto dec_missing = oxa::anthropic::messages::decode_request(*wire_missing);
        CHECK(!dec_missing.ok());
    }

    // Test mid-conversation system messages
    {
        auto wire_res = oxa::json::parse(R"({
            "model": "claude-opus-5-5",
            "max_tokens": 1024,
            "system": [{"type": "text", "text": "Base prompt."}],
            "messages": [
                {"role": "user", "content": "Hi"},
                {"role": "assistant", "content": "Hello"},
                {"role": "user", "content": "Summarize"},
                {"role": "system", "content": "Terse mode."},
                {
                    "role": "system",
                    "content": [
                        {
                            "type": "text",
                            "text": "Under 20 words.",
                            "cache_control": {"type": "ephemeral"}
                        }
                    ]
                }
            ]
        })");
        CHECK(wire_res.ok());
        auto decoded = oxa::anthropic::messages::decode_request(*wire_res);
        CHECK(decoded.ok());
        if (decoded.ok()) {
            CHECK(decoded->value.messages.size() == 3);
            CHECK(decoded->value.system.size() == 3);
            CHECK(decoded->value.system[0].text == "Base prompt.");
            CHECK(decoded->value.system[1].text == "Terse mode.");
            CHECK(decoded->value.system[2].text == "Under 20 words.");
            CHECK(decoded->value.system[2].native.size() == 1);
            CHECK(decoded->value.system[2].native[0].kind == "cache_control");
            CHECK(decoded->losses.size() == 2);
            CHECK(decoded->losses[0].path == "messages[3].role");
            CHECK(decoded->losses[0].field == "role");
            CHECK(decoded->losses[0].reason == oxa::ir::LOSS_DEGRADED);
            CHECK(decoded->losses[1].path == "messages[4].role");
            CHECK(decoded->losses[1].field == "role");
            CHECK(decoded->losses[1].reason == oxa::ir::LOSS_DEGRADED);
        }

        // Loss order: role loss precedes content-derived losses
        {
            auto order_wire = oxa::json::parse(R"({
                "model": "claude-opus-5-5", "max_tokens": 1024,
                "messages": [
                    {"role": "user", "content": "Hi"},
                    {"role": "system", "content": [
                        {"type": "text", "text": "x", "cache_control": {"type": "ephemeral", "ttl": "10m"}}
                    ]}
                ]
            })");
            CHECK(order_wire.ok());
            auto dec_order = oxa::anthropic::messages::decode_request(*order_wire);
            CHECK(dec_order.ok());
            if (dec_order.ok()) {
                CHECK(dec_order->losses.size() == 2);
                CHECK(dec_order->losses[0].path == "messages[1].role");
                CHECK(dec_order->losses[0].reason == oxa::ir::LOSS_DEGRADED);
                CHECK(dec_order->losses[1].path == "messages[1].content[0].cache_control.ttl");
                CHECK(dec_order->losses[1].reason == oxa::ir::LOSS_UNMAPPED_VALUE);
            }
        }

        // Placement error: index 0
        auto err0 = oxa::json::parse(R"({
            "model": "claude-opus-5-5", "max_tokens": 1024,
            "messages": [{"role": "system", "content": "Init"}, {"role": "user", "content": "Hi"}]
        })");
        CHECK(err0.ok());
        auto dec0 = oxa::anthropic::messages::decode_request(*err0);
        CHECK(!dec0.ok());
        CHECK(dec0.status().to_string().find("messages[0]: system message cannot appear at messages[0]") != std::string::npos);

        // Placement error: followed by user
        auto err_user = oxa::json::parse(R"({
            "model": "claude-opus-5-5", "max_tokens": 1024,
            "messages": [{"role": "user", "content": "Hi"}, {"role": "system", "content": "Mid"}, {"role": "user", "content": "Another"}]
        })");
        CHECK(err_user.ok());
        auto dec_user = oxa::anthropic::messages::decode_request(*err_user);
        CHECK(!dec_user.ok());
        CHECK(dec_user.status().to_string().find("system message must be followed by an assistant turn or be the last message") != std::string::npos);

        // Placement error: preceded by assistant
        auto err_asst = oxa::json::parse(R"({
            "model": "claude-opus-5-5", "max_tokens": 1024,
            "messages": [{"role": "user", "content": "Hi"}, {"role": "assistant", "content": "Answer"}, {"role": "system", "content": "Mid"}]
        })");
        CHECK(err_asst.ok());
        auto dec_asst = oxa::anthropic::messages::decode_request(*err_asst);
        CHECK(!dec_asst.ok());
        CHECK(dec_asst.status().to_string().find("system message must follow a user turn") != std::string::npos);

        auto ok_pause = oxa::json::parse(R"({
            "model": "claude-opus-5-5", "max_tokens": 16,
            "messages": [
                {"role": "user", "content": "search"},
                {"role": "assistant", "content": [{"type": "web_search_tool_result", "tool_use_id": "srvtoolu_1", "content": []}]},
                {"role": "system", "content": "Be brief."}
            ]
        })");
        CHECK(ok_pause.ok());
        auto dec_pause = oxa::anthropic::messages::decode_request(*ok_pause);
        CHECK(dec_pause.ok());
        if (dec_pause.ok()) {
            CHECK(dec_pause->value.system.size() == 1);
            CHECK(dec_pause->value.system[0].text == "Be brief.");
            CHECK(dec_pause->losses[0].path == "messages[2].role");
        }

        auto err_change = oxa::json::parse(R"({
            "model": "claude-opus-5-5", "max_tokens": 16,
            "messages": [
                {"role": "user", "content": "search"},
                {"role": "assistant", "content": [{"type": "web_search_tool_result", "tool_use_id": "srvtoolu_1", "content": []}]},
                {"role": "system", "content": [{"type": "tool_addition", "tool": {"type": "tool_reference", "name": "get_weather"}}]}
            ]
        })");
        CHECK(err_change.ok());
        auto dec_change = oxa::anthropic::messages::decode_request(*err_change);
        CHECK(!dec_change.ok());
        CHECK(dec_change.status().to_string().find("system message must follow a user turn") != std::string::npos);

        const char* rejected_predecessors[] = {
            R"({"model":"claude-opus-5-5","max_tokens":16,"messages":[{"role":"user","content":"Hi"},{"role":"assistant","content":[{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"query":"q"}}]},{"role":"system","content":"Be brief."}]})",
            R"({"model":"claude-opus-5-5","max_tokens":16,"messages":[{"role":"user","content":"Hi"},{"role":"assistant","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok"}]},{"role":"system","content":"Be brief."}]})",
        };
        for (const char* raw : rejected_predecessors) {
            auto err_pred = oxa::json::parse(raw);
            CHECK(err_pred.ok());
            auto dec_pred = oxa::anthropic::messages::decode_request(*err_pred);
            CHECK(!dec_pred.ok());
            CHECK(dec_pred.status().to_string().find("system message must follow a user turn") != std::string::npos);
        }

        // Content error: non-text block
        auto err_content = oxa::json::parse(R"({
            "model": "claude-opus-5-5", "max_tokens": 1024,
            "messages": [{"role": "user", "content": "Hi"}, {"role": "system", "content": [{"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": "abc"}}]}]
        })");
        CHECK(err_content.ok());
        auto dec_content = oxa::anthropic::messages::decode_request(*err_content);
        CHECK(!dec_content.ok());
        CHECK(dec_content.status().to_string().find("system content must be text") != std::string::npos);
    }

    // Test defer_loading tool native option
    {
        // 1. defer_loading: true round-trip
        auto raw1 = oxa::json::parse(R"({
            "model": "claude-opus-5-5", "max_tokens": 16000,
            "messages": [{"role": "user", "content": "hi"}],
            "tools": [{"name": "t1", "input_schema": {"type": "object"}, "defer_loading": true}]
        })");
        CHECK(raw1.ok());
        auto dec1 = oxa::anthropic::messages::decode_request(*raw1);
        CHECK(dec1.ok());
        if (dec1.ok()) {
            CHECK(dec1->losses.empty());
            CHECK(dec1->value.tools.has_value());
            CHECK(dec1->value.tools->size() == 1);
            CHECK((*dec1->value.tools)[0].native.size() == 1);
            CHECK((*dec1->value.tools)[0].native[0].kind == oxa::ir::NATIVE_KIND_DEFER_LOADING);
            CHECK((*dec1->value.tools)[0].native[0].value == "true");
            CHECK((*dec1->value.tools)[0].native[0].omission.has_value());
            CHECK((*dec1->value.tools)[0].native[0].omission->reason == oxa::ir::LOSS_DEGRADED);

            auto enc1 = oxa::anthropic::messages::encode_request(dec1->value);
            CHECK(enc1.ok());
            if (enc1.ok()) {
                CHECK(enc1->losses.empty());
                const auto* tools_arr = enc1->value.find("tools");
                CHECK(tools_arr != nullptr && tools_arr->is_array());
                const auto* t0 = tools_arr->as_array()[0].find("defer_loading");
                CHECK(t0 != nullptr && t0->is_bool() && t0->as_bool());
            }
        }

        // 2. defer_loading: false
        auto raw_false = oxa::json::parse(R"({
            "model": "claude-opus-5-5", "max_tokens": 16000,
            "messages": [{"role": "user", "content": "hi"}],
            "tools": [{"name": "t1", "input_schema": {"type": "object"}, "defer_loading": false}]
        })");
        CHECK(raw_false.ok());
        auto dec_false = oxa::anthropic::messages::decode_request(*raw_false);
        CHECK(dec_false.ok());
        if (dec_false.ok()) {
            CHECK(dec_false->losses.empty());
            CHECK((*dec_false->value.tools)[0].native.empty());
        }

        // 3. conflict: defer_loading: true AND cache_control
        auto raw_conflict = oxa::json::parse(R"({
            "model": "claude-opus-5-5", "max_tokens": 16000,
            "messages": [{"role": "user", "content": "hi"}],
            "tools": [{"name": "t1", "input_schema": {"type": "object"}, "defer_loading": true, "cache_control": {"type": "ephemeral"}}]
        })");
        CHECK(raw_conflict.ok());
        auto dec_conflict = oxa::anthropic::messages::decode_request(*raw_conflict);
        CHECK(!dec_conflict.ok());
        CHECK(dec_conflict.status().to_string().find("cannot specify both defer_loading and cache_control") != std::string::npos);

        // 4. non-boolean defer_loading
        auto raw_non_bool = oxa::json::parse(R"({
            "model": "claude-opus-5-5", "max_tokens": 16000,
            "messages": [{"role": "user", "content": "hi"}],
            "tools": [{"name": "t1", "input_schema": {"type": "object"}, "defer_loading": "true"}]
        })");
        CHECK(raw_non_bool.ok());
        auto dec_non_bool = oxa::anthropic::messages::decode_request(*raw_non_bool);
        CHECK(!dec_non_bool.ok());
        CHECK(dec_non_bool.status().to_string().find("defer_loading must be a boolean") != std::string::npos);

        // 5. whitespace boolean annotation round-trips
        oxa::ir::Request req_whitespace;
        req_whitespace.model = "claude-opus-5-5";
        req_whitespace.params = oxa::ir::Params{};
        req_whitespace.params->max_tokens = 16000;
        req_whitespace.messages.push_back(oxa::ir::Message{std::string(oxa::ir::ROLE_USER), {oxa::ir::TextBlock{"hi"}}});
        oxa::ir::Tool t_ws;
        t_ws.name = "t1";
        t_ws.input_schema = *oxa::json::parse(R"({"type":"object"})");
        t_ws.native.push_back(oxa::ir::NativeAnnotation{
            std::string(oxa::ir::NATIVE_SOURCE_ANTHROPIC),
            std::string(oxa::ir::NATIVE_KIND_DEFER_LOADING),
            " true \n",
            std::nullopt,
            std::nullopt,
        });
        req_whitespace.tools = std::vector<oxa::ir::Tool>{t_ws};
        auto val_ws = oxa::ir::validate_native_request(req_whitespace);
        CHECK(val_ws.ok());
        auto enc_ws = oxa::anthropic::messages::encode_request(req_whitespace);
        CHECK(enc_ws.ok());
        if (enc_ws.ok()) {
            CHECK(enc_ws->losses.empty());
            const auto* tools_arr = enc_ws->value.find("tools");
            CHECK(tools_arr != nullptr && tools_arr->is_array());
            const auto* t0 = tools_arr->as_array()[0].find("defer_loading");
            CHECK(t0 != nullptr && t0->is_bool() && t0->as_bool());
        }

        // 6. direct IR conflict: Tool with both cache_control and defer_loading
        oxa::ir::Request req_conflict;
        req_conflict.model = "claude-opus-5-5";
        req_conflict.params = oxa::ir::Params{};
        req_conflict.params->max_tokens = 16000;
        req_conflict.messages.push_back(oxa::ir::Message{std::string(oxa::ir::ROLE_USER), {oxa::ir::TextBlock{"hi"}}});
        oxa::ir::Tool t_conf;
        t_conf.name = "t1";
        t_conf.input_schema = *oxa::json::parse(R"({"type":"object"})");
        t_conf.native.push_back(oxa::ir::NativeAnnotation{
            std::string(oxa::ir::NATIVE_SOURCE_ANTHROPIC),
            std::string(oxa::ir::NATIVE_KIND_DEFER_LOADING),
            "true",
            std::nullopt,
            std::nullopt,
        });
        t_conf.native.push_back(oxa::ir::NativeAnnotation{
            std::string(oxa::ir::NATIVE_SOURCE_ANTHROPIC),
            std::string(oxa::ir::NATIVE_KIND_CACHE_CONTROL),
            R"({"type":"ephemeral"})",
            std::nullopt,
            std::nullopt,
        });
        req_conflict.tools = std::vector<oxa::ir::Tool>{t_conf};
        auto val_conf = oxa::ir::validate_native_request(req_conflict);
        CHECK(!val_conf.ok());
        CHECK(val_conf.to_string().find("cannot specify both defer_loading and cache_control") != std::string::npos);
        auto enc_conf = oxa::anthropic::messages::encode_request(req_conflict);
        CHECK(!enc_conf.ok());
        CHECK(enc_conf.status().to_string().find("cannot specify both defer_loading and cache_control") != std::string::npos);

        // 7. native tool declaration with non-boolean defer_loading is preserved opaquely
        auto raw_native = oxa::json::parse(R"({
            "model": "claude-opus-5-5", "max_tokens": 16000,
            "messages": [{"role": "user", "content": "hi"}],
            "tools": [{"type": "future_20990101", "name": "future", "defer_loading": {"future": true}}]
        })");
        CHECK(raw_native.ok());
        auto dec_native = oxa::anthropic::messages::decode_request(*raw_native);
        CHECK(dec_native.ok());
        if (dec_native.ok()) {
            CHECK(dec_native->losses.empty());
            CHECK(dec_native->value.tools.has_value());
            CHECK((*dec_native->value.tools)[0].type == "native");
        }

        // 8. cache_control: null + defer_loading: true returns conflict error
        auto raw_null_cache = oxa::json::parse(R"({
            "model": "claude-opus-5-5", "max_tokens": 16000,
            "messages": [{"role": "user", "content": "hi"}],
            "tools": [{"name": "t1", "input_schema": {"type": "object"}, "defer_loading": true, "cache_control": null}]
        })");
        CHECK(raw_null_cache.ok());
        auto dec_null_cache = oxa::anthropic::messages::decode_request(*raw_null_cache);
        CHECK(!dec_null_cache.ok());
        CHECK(dec_null_cache.status().to_string().find("cannot specify both defer_loading and cache_control") != std::string::npos);
    }

    oxa::ir::Request request;
    request.model = "claude-3-5-sonnet-20241022";
    request.messages.push_back(oxa::ir::Message{
        std::string(oxa::ir::ROLE_USER), {oxa::ir::TextBlock{"json"}}});
    request.params = oxa::ir::Params{};
    request.params->max_tokens = 1024;
    request.params->response_format = oxa::ir::ResponseFormat{};
    request.params->response_format->type = "json_object";
    auto encoded = oxa::anthropic::messages::encode_request(request);
    CHECK(encoded.ok());
    if (encoded.ok()) {
        CHECK(encoded->losses.size() == 1);
        CHECK(encoded->losses[0].path == "params.response_format");
        CHECK(encoded->losses[0].field == "response_format");
        CHECK(encoded->losses[0].reason == oxa::ir::LOSS_UNMAPPED_FIELD);
    }
    // N-AN-24 async tool result unit checks
    {
        using oxa::json::parse;
        const auto wrap = [](const std::string& extra) {
            return parse(R"({"model":"claude-sonnet-4-5","max_tokens":1024,"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"f","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok",)" +
                          extra + R"(}]}]})");
        };
        for (const char* is_err : {"false", "true", "null"}) {
            auto w = wrap(std::string(R"("status":"completed","is_error":)") + is_err);
            CHECK(w.ok());
            auto d = oxa::anthropic::messages::decode_request(*w);
            CHECK(!d.ok());
            CHECK(d.status().to_string().find("cannot be combined with is_error") != std::string::npos);
        }
        {
            // Orphan / never-open result fails INV-3a
            auto bad_orphan = parse(R"({"model":"claude-sonnet-4-5","max_tokens":1024,"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"nope","content":"ok","status":"completed"}]}]})");
            CHECK(bad_orphan.ok());
            CHECK(!oxa::anthropic::messages::decode_request(*bad_orphan).ok());

            auto closed_twice = parse(R"({"model":"claude-sonnet-4-5","max_tokens":1024,"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"f","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"a","status":"running"}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"b","status":"completed"}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"c","status":"completed"}]}]})");
            CHECK(closed_twice.ok());
            auto d = oxa::anthropic::messages::decode_request(*closed_twice);
            CHECK(!d.ok());
            CHECK(d.status().to_string().find("INV-3") != std::string::npos);

            // Failed derives is_error, and re-encodes with status only.
            auto failed_w = wrap(R"("status":"failed")");
            CHECK(failed_w.ok());
            auto fd = oxa::anthropic::messages::decode_request(*failed_w);
            CHECK(fd.ok());
            CHECK(fd->losses.empty());
            const auto* tr = std::get_if<oxa::ir::ToolResultBlock>(&fd->value.messages[2].content[0]);
            CHECK(tr != nullptr && tr->is_error && tr->status == "failed");
            auto fe = oxa::anthropic::messages::encode_request(fd->value);
            CHECK(fe.ok());
            const auto& out_b = fe->value.find("messages")->as_array()[2].find("content")->as_array()[0];
            CHECK(out_b.find("is_error") == nullptr);
            CHECK(out_b.find("status") != nullptr && out_b.find("status")->as_string() == "failed");

            // Running refused on all five non-Anthropic encoders.
            // Use a valid pair so only the running refusal triggers.
            auto run_pair = parse(R"({"model":"claude-sonnet-4-5","max_tokens":1024,"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"f","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok","status":"running"}]}]})");
            CHECK(run_pair.ok());
            auto rd = oxa::anthropic::messages::decode_request(*run_pair);
            CHECK(rd.ok());
            CHECK(!oxa::openai::chatcompletions::encode_request(rd->value).ok());
            CHECK(oxa::openai::chatcompletions::encode_request(rd->value).status().to_string().find("chatcompletions: async tool result") != std::string::npos);
            CHECK(!oxa::openai::chatcompletions::encode_request(rd->value).ok());
            CHECK(!oxa::openai::responses::encode_request(rd->value).ok());
            CHECK(!oxa::google::gemini::encode_request(rd->value).ok());
            CHECK(!oxa::google::interactions::encode_request(rd->value).ok());
            CHECK(!oxa::systemone::jev::encode_request(rd->value).ok());
            CHECK(oxa::systemone::jev::encode_request(rd->value).status().to_string().find("jev: async tool result") != std::string::npos);
        }
        {
            auto null_w = wrap(R"("status":null)");
            CHECK(null_w.ok());
            auto d = oxa::anthropic::messages::decode_request(*null_w);
            CHECK(d.ok() && d->losses.empty());
            auto unknown_w = wrap(R"("status":"weird")");
            CHECK(unknown_w.ok());
            auto ud = oxa::anthropic::messages::decode_request(*unknown_w);
            CHECK(ud.ok());
            CHECK(ud->losses.size() == 1 && ud->losses[0].reason == oxa::ir::LOSS_UNMAPPED_VALUE);
            CHECK(std::get_if<oxa::ir::ToolResultBlock>(&ud->value.messages[2].content[0])->status.empty());

            // Wrap a proper pair for completed so INV-3a passes.
            auto comp_pair = parse(R"({"model":"claude-sonnet-4-5","max_tokens":1024,"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"f","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok","status":"completed"}]}]})");
            CHECK(comp_pair.ok());
            auto cd = oxa::anthropic::messages::decode_request(*comp_pair);
            CHECK(cd.ok() && cd->losses.empty());

            // IR JSON consistency validation
            auto bad_ir = parse(R"({"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":[],"status":"failed"}]}]})");
            CHECK(bad_ir.ok());
            CHECK(!oxa::ir::load_request(*bad_ir).ok());

            // An explicit null stop_details.resumption is a structural error.
            auto null_res = parse(R"({"id":"m","type":"message","role":"assistant","model":"x","content":[],"stop_reason":"end_turn","stop_details":{"type":"end_turn","resumption":null},"usage":{"input_tokens":1,"output_tokens":2}})");
            CHECK(null_res.ok());
            CHECK(!oxa::anthropic::messages::decode_response(*null_res).ok());
        }
    }
    std::printf("test_anthropic: all %zu vectors passed\n", rep_res->executed);
    return 0;
}
