#include "oxa/openai/responses.hpp"
#include "oxa/vectest.hpp"
#include "test_util.hpp"

class ResponsesConverter : public oxa::vectest::Converter {
public:
    std::string_view face() const override {
        return "responses";
    }

    oxa::StatusOr<oxa::Conversion<oxa::ir::Request>> decode_request(
        const oxa::json::Value& wire) const override {
        return oxa::openai::responses::decode_request(wire);
    }

    oxa::StatusOr<oxa::Conversion<oxa::ir::Response>> decode_response(
        const oxa::json::Value& wire) const override {
        return oxa::openai::responses::decode_response(wire);
    }

    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_request(
        const oxa::ir::Request& req) const override {
        return oxa::openai::responses::encode_request(req);
    }

    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_response(
        const oxa::ir::Response& resp) const override {
        return oxa::openai::responses::encode_response(resp);
    }
};

int main() {
    ResponsesConverter conv;
    auto rep_res = oxa::vectest::run_nonstream(conv);
    CHECK_MSG(rep_res.ok(), rep_res.status().to_string());
    if (!rep_res->failures.empty()) {
        for (const auto& f : rep_res->failures) {
            std::fprintf(stderr, "FAIL: %s: %s\n", f.vector_name.c_str(), f.message.c_str());
        }
    }
    CHECK(rep_res->failures.empty());
    CHECK(rep_res->executed == 221);

    // Audio in assistant history is not a request audio input.
    {
        auto request = oxa::openai::responses::decode_request(std::string_view(
            R"({"model":"m","input":[{"role":"user","content":"go"},{"role":"assistant","content":[{"type":"output_text","text":"keep"},{"type":"input_audio","file_id":"fixture"}]}]})"));
        CHECK_MSG(request.ok(), request.status().to_string());
        CHECK(request->value.messages.back().content.size() == 1);
        CHECK(request->losses.size() == 1);
        CHECK(request->losses[0].path == "input[1].content[1]");
        CHECK(request->losses[0].reason == "unsupported-semantic");
    }

    // A tool-change boundary splits the encoded request but not the source
    // indexes used by signature loss paths.
    {
        oxa::ir::TextBlock signed_text{"second"};
        signed_text.signature = "sig";
        oxa::ir::Request req;
        req.model = "m";
        req.messages.push_back({"user", {oxa::ir::TextBlock{"first"}, signed_text}});
        oxa::ir::ToolChangeGroup group;
        group.message_index = 0;
        group.content_index = 1;
        req.tool_change_groups.push_back(group);
        auto result = oxa::openai::responses::encode_request(req);
        CHECK(result.ok());
        CHECK(result->losses.size() == 1);
        CHECK(result->losses[0].path == "messages[0].content[1].signature");
        CHECK(result->losses[0].field == "signature");
    }

    // Hoisting function results does not change the source block indexes in
    // losses for signed text nested in a tool result.
    {
        oxa::ir::TextBlock signed_text{"result"};
        signed_text.signature = "sig";
        oxa::ir::ToolResultBlock result_block{"call", {{signed_text}}};
        oxa::ir::Request req;
        req.model = "m";
        req.messages.push_back({"user", {oxa::ir::TextBlock{"question"}}});
        req.messages.push_back({"assistant", {oxa::ir::ToolUseBlock{"call", "f", "{}"}}});
        req.messages.push_back({"user", {oxa::ir::TextBlock{"extra"}, result_block}});
        auto result = oxa::openai::responses::encode_request(req);
        CHECK(result.ok());
        bool found = false;
        for (const auto& item : result->losses) {
            if (item.field == "signature") {
                CHECK(item.path == "messages[2].content[1].content[0].signature");
                found = true;
            }
        }
        CHECK(found);
    }

    {
        const char* existing = R"({"type":"function","name":"existing","parameters":{"type":"object"}})";
        const std::string with_empty = std::string(R"({"model":"m","input":[{"type":"additional_tools","role":"developer","tools":[]},{"type":"message","role":"user","content":"hello"}],"tools":[)") + existing + R"(]})";
        const std::string without_empty = std::string(R"({"model":"m","input":[{"type":"message","role":"user","content":"hello"}],"tools":[)") + existing + R"(]})";
        auto with_dec = oxa::openai::responses::decode_request(with_empty);
        auto without_dec = oxa::openai::responses::decode_request(without_empty);
        CHECK(with_dec.ok());
        CHECK(without_dec.ok());
        if (with_dec.ok() && without_dec.ok()) {
            CHECK(with_dec->losses.empty());
            CHECK(with_dec->value.messages.size() == without_dec->value.messages.size());
            CHECK(with_dec->value.tool_change_groups.size() == 1);
            CHECK(with_dec->value.tool_change_groups[0].parts.empty());
        }
    }

    const char* invalid_actions[] = {
        R"(null)", R"({})", R"({"type":"future"})",
        R"({"type":"find_in_page","url":"https://example.com"})",
        R"({"type":"find_in_page","url":null,"pattern":"q"})",
        R"({"type":"search","query":null})",
        R"({"type":"search","sources":[{"type":"url"}]})",
    };
    for (const auto* action : invalid_actions) {
        const auto input = std::string(R"({"model":"m","input":[{"type":"web_search_call","id":"ws","status":"completed","action":)") + action + R"(},{"role":"user","content":"continue"}]})";
        CHECK(!oxa::openai::responses::decode_request(input).ok());
    }

    auto wire = oxa::json::parse(R"({
        "model":"gpt-4o",
        "input":"json",
        "text":{"format":{"type":"json_schema","name":"result",
            "schema":{"type":"object","x-order":[2,1]},"strict":false}}
    })");
    CHECK(wire.ok());
    auto decoded = oxa::openai::responses::decode_request(*wire);
    CHECK(decoded.ok());
    if (decoded.ok()) {
        CHECK(decoded->losses.empty());
        CHECK(decoded->value.params.has_value());
        if (decoded->value.params.has_value()) {
            CHECK(decoded->value.params->response_format.has_value());
            if (decoded->value.params->response_format.has_value()) {
                CHECK(decoded->value.params->response_format->type == "json_schema");
                CHECK(decoded->value.params->response_format->strict.has_value());
                CHECK(!*decoded->value.params->response_format->strict);
            }
        }
        auto encoded = oxa::openai::responses::encode_request(decoded->value);
        CHECK(encoded.ok());
        if (encoded.ok()) CHECK(oxa::json::structurally_equal(*wire, encoded->value));
    }

    // prompt_cache_breakpoint: mode is optional, invalid values rejected,
    // https image parts keep the breakpoint, and system breakpoints render
    // as input items instead of collapsing into instructions.
    {
        auto no_mode = oxa::json::parse(R"({
            "model":"gpt-4o",
            "input":[{"role":"user","content":[{"type":"input_text","text":"hi","prompt_cache_breakpoint":{"ttl":"30m"}}]}]
        })");
        CHECK(no_mode.ok());
        auto no_mode_dec = oxa::openai::responses::decode_request(*no_mode);
        CHECK(no_mode_dec.ok());
        if (no_mode_dec.ok()) CHECK(no_mode_dec->losses.empty());

        for (const char* bad : {R"({"mode":"bad"})", R"({"ttl":"wrong"})", R"({"mode":1})"}) {
            std::string raw = std::string(R"({"model":"m","input":[{"role":"user","content":[{"type":"input_text","text":"hi","prompt_cache_breakpoint":})") + bad + R"(}]}]})";
            CHECK(!oxa::openai::responses::decode_request(raw).ok());
        }
        for (const char* bad : {R"({"mode":"bad"})", R"({"ttl":"1h"})", R"({"mode":123})", R"({"ttl":30})"}) {
            std::string raw = std::string(R"({"model":"m","input":"hi","prompt_cache_options":)") + bad + R"(})";
            auto dec = oxa::openai::responses::decode_request(raw);
            CHECK(!dec.ok());
        }

        auto img = oxa::json::parse(R"({
            "model":"gpt-4o",
            "input":[{"role":"user","content":[{"type":"input_image","image_url":"https://example.com/cat.png","prompt_cache_breakpoint":{"mode":"explicit"}}]}]
        })");
        CHECK(img.ok());
        auto img_dec = oxa::openai::responses::decode_request(*img);
        CHECK(img_dec.ok());
        if (img_dec.ok()) {
            CHECK(img_dec->losses.empty());
            auto img_enc = oxa::openai::responses::encode_request(img_dec->value);
            CHECK(img_enc.ok());
            if (img_enc.ok()) CHECK(oxa::json::structurally_equal(*img, img_enc->value));
        }

        auto sys = oxa::json::parse(R"({
            "model":"gpt-4o",
            "instructions":"policy",
            "input":[{"role":"user","content":"hi"}]
        })");
        CHECK(sys.ok());
        auto sys_dec = oxa::openai::responses::decode_request(*sys);
        CHECK(sys_dec.ok());
        if (sys_dec.ok()) {
            // Attach a breakpoint to the system block, then encode: the
            // breakpoint must survive as an input item.
            auto ann = oxa::ir::NativeAnnotation{
                std::string(oxa::ir::NATIVE_SOURCE_OPENAI),
                std::string(oxa::ir::NATIVE_KIND_PROMPT_CACHE_BREAKPOINT),
                R"({"mode":"explicit"})",
                oxa::ir::NativeOmission{
                    "prompt_cache_breakpoint",
                    std::string(oxa::ir::LOSS_UNMAPPED_FIELD),
                    std::string(oxa::ir::PROMPT_CACHE_BREAKPOINT_LOSS_DETAIL),
                },
                std::nullopt,
            };
            sys_dec->value.system[0].native.push_back(ann);
            auto sys_enc = oxa::openai::responses::encode_request(sys_dec->value);
            CHECK(sys_enc.ok());
            if (sys_enc.ok()) {
                CHECK(!sys_enc->value.find("instructions"));
                auto items = sys_enc->value.find("input");
                CHECK(items && items->is_array() && items->as_array().size() == 2);
                if (items && items->is_array() && items->as_array().size() == 2) {
                    const auto& first = items->as_array()[0];
                    CHECK(first.find("role") && first.find("role")->as_string() == "system");
                    const auto* content = first.find("content");
                    CHECK(content && content->is_array());
                    if (content && content->is_array()) {
                        const auto& part = content->as_array()[0];
                        CHECK(part.find("prompt_cache_breakpoint") != nullptr);
                    }
                }
            }
        }
    }

    // Edge cases: missing/invalid response items
    const char* bad_responses[] = {
        R"({"id":"r","model":"m","status":"completed","output":[{"id":"apc","type":"apply_patch_call","call_id":"c","status":"completed","operation":{"type":"delete_file"}}]})",
        R"({"id":"r","model":"m","status":"completed","output":[{"id":"apc","type":"apply_patch_call","call_id":"c","status":"completed","operation":{"type":"delete_file","path":null}}]})",
        R"({"id":"r","model":"m","status":"completed","output":[{"id":"apc","type":"apply_patch_call","call_id":"c","status":"completed","operation":{"type":"create_file","path":"a"}}]})",
        R"({"id":"r","model":"m","status":"completed","output":[{"id":"apc","type":"apply_patch_call","status":"completed","operation":{"type":"delete_file","path":"a"}}]})",
        R"({"id":"r","model":"m","status":"completed","output":[{"type":"apply_patch_call","call_id":"c","status":"completed","operation":{"type":"delete_file","path":"a"}}]})",
        R"({"id":"r","model":"m","status":"completed","output":[{"id":"apc","type":"apply_patch_call","call_id":"c","status":"completed"}]})",
        R"({"id":"r","model":"m","status":"completed","output":[{"id":"apc","type":"apply_patch_call","call_id":"c","operation":{"type":"delete_file","path":"a"}}]})",
    };
    for (const auto* br : bad_responses) {
        auto r = oxa::openai::responses::decode_response(br);
        CHECK(!r.ok());
    }

    // Edge cases: request association errors
    const char* bad_requests[] = {
        R"({"model":"m","input":[{"role":"user","content":"hi"},{"type":"apply_patch_call","call_id":"same","status":"completed","operation":{"type":"future"}},{"type":"apply_patch_call","call_id":"same","status":"completed","operation":{"type":"future"}},{"type":"apply_patch_call_output","call_id":"same","status":"completed"},{"type":"apply_patch_call_output","call_id":"same","status":"completed"}]})",
        R"({"model":"m","input":[{"role":"user","content":"hi"},{"type":"apply_patch_call","call_id":"a","status":"completed","operation":{"type":"future"}},{"type":"apply_patch_call_output","call_id":"b","status":"future"}]})",
        R"({"model":"m","input":[{"role":"user","content":"hi"},{"type":"apply_patch_call_output","call_id":"c","status":"completed"}]})",
    };
    for (const auto* brq : bad_requests) {
        auto r = oxa::openai::responses::decode_request(brq);
        CHECK(!r.ok());
    }

    // Edge cases: streaming unknown op/status with loss
    {
        const char* scenarios[][2] = {
            {R"({"type":"future","extra":true})", "completed"},
            {R"({"type":"delete_file","path":"a"})", "future"},
            {R"({"type":"delete_file","path":"a","diff":42})", "completed"},
        };
        for (const auto& sc : scenarios) {
            oxa::openai::responses::StreamDecoder d;
            CHECK(d.feed(R"({"type":"response.created","response":{"id":"r","model":"m","status":"in_progress","output":[]}})").ok());
            std::string add_ev = std::string(R"({"type":"response.output_item.added","output_index":0,"item":{"id":"apc","type":"apply_patch_call","call_id":"c","status":"in_progress","operation":)") + sc[0] + "}}";
            CHECK(d.feed(add_ev).ok());
            std::string done_ev = std::string(R"({"type":"response.output_item.done","output_index":0,"item":{"id":"apc","type":"apply_patch_call","call_id":"c","status":")") + sc[1] + std::string(R"(","operation":)") + sc[0] + "}}";
            auto done_res = d.feed(done_ev);
            CHECK(done_res.ok());
            if (std::string(sc[1]) == "future" || std::string(sc[0]).find("future") != std::string::npos) {
                CHECK(done_res->empty());
            }
            std::string comp_ev = std::string(R"({"type":"response.completed","response":{"id":"r","model":"m","status":"completed","output":[{"id":"apc","type":"apply_patch_call","call_id":"c","status":")") + sc[1] + std::string(R"(","operation":)") + sc[0] + "}]}}";
            auto comp_res = d.feed(comp_ev);
            CHECK_MSG(comp_res.ok(), std::string(comp_res.message()));
            CHECK(d.flush().ok());
            CHECK(!d.losses().empty());
        }
    }

    // Edge case: rejecting content/delta event on active apply_patch item
    {
        oxa::openai::responses::StreamDecoder d;
        CHECK(d.feed(R"({"type":"response.created","response":{"id":"r","model":"m","status":"in_progress","output":[]}})").ok());
        CHECK(d.feed(R"({"type":"response.output_item.added","output_index":0,"item":{"id":"apc","type":"apply_patch_call","call_id":"c","status":"in_progress","operation":{"type":"delete_file","path":"a"}}})").ok());
        auto bad_delta = d.feed(R"({"type":"response.output_text.delta","output_index":0,"item_id":"apc","content_index":0,"delta":"unexpected"})");
        CHECK(!bad_delta.ok());
    }

    // Multi-text-block response with citations preserves distinct parts
    {
        oxa::ir::Response r;
        r.id = "r_multi";
        r.model = "m";
        r.stop_reason = oxa::ir::STOP_END_TURN;
        r.content.push_back(oxa::ir::TextBlock{"AAAA"});
        oxa::ir::TextBlock tb{"Docs"};
        tb.citations = std::vector<oxa::ir::TextCitation>{
            oxa::ir::TextCitation{"openai", R"({"end_index":4,"start_index":0,"title":"Docs","type":"url_citation","url":"https://example.test"})"}
        };
        r.content.push_back(std::move(tb));
        auto enc = oxa::openai::responses::encode_response(r);
        CHECK(enc.ok());
        CHECK(enc->losses.empty());
        const auto* out = enc->value.find("output");
        CHECK(out && out->is_array() && out->as_array().size() == 1);
        const auto* c_arr = out->as_array()[0].find("content");
        CHECK(c_arr && c_arr->is_array() && c_arr->as_array().size() == 2);
        CHECK(c_arr->as_array()[0].find("text")->as_string() == "AAAA");
        CHECK(c_arr->as_array()[1].find("text")->as_string() == "Docs");
        CHECK(c_arr->as_array()[1].find("annotations")->as_array().size() == 1);
    }

    // Invalid annotations container rejected
    {
        auto bad = oxa::openai::responses::decode_response(R"({"id":"r","model":"m","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"t","annotations":"bad"}]}]})");
        CHECK(!bad.ok());
    }

    // Invalid typed citation rejected
    {
        oxa::ir::Response r;
        r.id = "r_bad";
        r.model = "m";
        r.stop_reason = oxa::ir::STOP_END_TURN;
        oxa::ir::TextBlock tb{"Docs"};
        tb.citations = std::vector<oxa::ir::TextCitation>{
            oxa::ir::TextCitation{"openai", "not-json"}
        };
        r.content.push_back(std::move(tb));
        auto bad_enc = oxa::openai::responses::encode_response(r);
        CHECK(!bad_enc.ok());
    }

    // Explicit null audio sources are present but structurally invalid.
    for (const char* source : {R"("audio_url":null)", R"("file_id":null)"}) {
        std::string wire = std::string(R"({"model":"m","input":[{"role":"user","content":[{"type":"input_audio",)") + source + "}]}]}";
        CHECK(!oxa::openai::responses::decode_request(std::string_view(wire)).ok());
    }

    std::printf("test_responses: all %zu vectors passed\n", rep_res->executed);
    return 0;
}
