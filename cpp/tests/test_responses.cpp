#include "oxa/openai/responses.hpp"

#include <algorithm>
#include "oxa/vectest.hpp"
#include "test_util.hpp"
#include "vector_count.hpp"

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

    // spec/19 N-AUD-2: the "official-audio-encode" tag opts a vector into the
    // nested input_audio shape.
    void set_vector_tags(const std::vector<std::string>& tags) const override {
        official_audio = std::find(tags.begin(), tags.end(), "official-audio-encode") != tags.end();
    }

    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_request(
        const oxa::ir::Request& req) const override {
        oxa::openai::responses::Options opts;
        opts.official_audio_output = official_audio;
        return oxa::openai::responses::encode_request(req, opts);
    }

    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_response(
        const oxa::ir::Response& resp) const override {
        return oxa::openai::responses::encode_response(resp);
    }

private:
    mutable bool official_audio = false;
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
    CHECK(rep_res->executed == vector_file_count("responses", "nonstream"));

    // Encoding is unchanged by default: inline audio stays a data URL
    // (spec/19 N-AUD-2); official_audio_output opts plain wav into the nested
    // object, while other inline MIME keeps the data URL.
    {
        oxa::ir::AudioBlock wav;
        wav.source.type = "inline";
        wav.source.media_type = "audio/wav";
        wav.source.data = "QQ==";
        oxa::ir::Request req;
        req.model = "m";
        req.messages.push_back({"user", {wav}});
        auto by_default = oxa::openai::responses::encode_request(req);
        CHECK(by_default.ok());
        const auto* part = by_default->value.find("input")->as_array()[0].find("content")->as_array()[0].find("audio_url");
        CHECK(part != nullptr);
        CHECK(part->as_string() == "data:audio/wav;base64,QQ==");
        CHECK(by_default->value.find("input")->as_array()[0].find("content")->as_array()[0].find("input_audio") == nullptr);

        oxa::openai::responses::Options opts;
        opts.official_audio_output = true;
        auto nested = oxa::openai::responses::encode_request(req, opts);
        CHECK(nested.ok());
        const auto& encoded = nested->value.find("input")->as_array()[0].find("content")->as_array()[0];
        CHECK(encoded.find("audio_url") == nullptr);
        CHECK(encoded.find("input_audio") != nullptr);
        CHECK(encoded.find("input_audio")->find("format")->as_string() == "wav");
        CHECK(encoded.find("input_audio")->find("data")->as_string() == "QQ==");

        wav.source.media_type = "audio/ogg";
        req.messages.clear();
        req.messages.push_back({"user", {wav}});
        auto other_mime = oxa::openai::responses::encode_request(req, opts);
        CHECK(other_mime.ok());
        const auto& kept = other_mime->value.find("input")->as_array()[0].find("content")->as_array()[0];
        CHECK(kept.find("input_audio") == nullptr);
        CHECK(kept.find("audio_url") != nullptr);
    }

    // Usage detail members: a null legacy spelling is absent; a malformed
    // member, a non-integer count, and two spellings are structural errors
    // (spec/11 §4).
    {
        const std::string base = R"({"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2,)";
        auto decode = [&](const std::string& usage) {
            return oxa::openai::responses::decode_response(std::string(base) + usage + "}}");
        };
        CHECK(!decode(R"("input_token_details":"bad")").ok());
        auto absent = decode(R"("input_token_details":null)");
        CHECK(absent.ok());
        CHECK(!absent->value.usage.input_tokens_details.has_value());
        CHECK(!decode(R"("input_tokens_details":{"cached_tokens":1},"input_token_details":{"cached_tokens":2})").ok());
        CHECK(!decode(R"("input_tokens_details":{"cached_tokens":null})").ok());
        CHECK(!decode(R"("input_tokens_details":{"cached_tokens":1.5})").ok());
        CHECK(!decode(R"("input_tokens_details":{})").ok());
        CHECK(!decode(R"("input_token_details":{})").ok());
        CHECK(!decode(R"("input_tokens_details":{"cached_tokens":-1})").ok());
        CHECK(!decode(R"("output_tokens_details":{"reasoning_tokens":-1})").ok());
        // An explicit zero is a real detail and maps to zero.
        auto zero = decode(R"("input_tokens_details":{"cached_tokens":0})");
        CHECK(zero.ok());
        CHECK(zero->value.usage.input_tokens_details.has_value());
        CHECK(zero->value.usage.input_tokens_details->cached_tokens == 0);
        // A non-object usage member is a structural error on both paths.
        CHECK(!oxa::openai::responses::decode_response(std::string_view(R"json({"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":[]})json")).ok());
        {
            oxa::openai::responses::StreamDecoder stream;
            CHECK(stream.feed(R"({"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}})").ok());
            CHECK(!stream.feed(R"json({"type":"response.completed","sequence_number":1,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":[]}})json").ok());
        }
        // A negative usage total is a structural error.
        CHECK(!decode(R"("input_tokens":-1,"output_tokens":0,"total_tokens":-1)").ok());
    }

    // An unknown member on a text part inside a function output is audited,
    // exactly as it is on a custom output part.
    {
        const std::string wire = R"({"model":"m","input":[{"role":"user","content":"go"},{"type":"function_call","call_id":"f","name":"rec","arguments":"{}"},{"type":"function_call_output","call_id":"f","output":[{"type":"input_text","text":"keep","input_audio":{"data":"QQ==","format":"wav"}}]}]})";
        auto result = oxa::openai::responses::decode_request(wire);
        CHECK(result.ok());
        CHECK(result->losses.size() == 1);
        if (!result->losses.empty()) {
            CHECK(result->losses[0].reason == oxa::ir::LOSS_UNMAPPED_FIELD);
            CHECK(result->losses[0].path == "input[2].output[0].input_audio");
        }
    }

    // A reasoning encrypted_content is string | null: null is absent, any
    // other non-string is a structural error; a non-reasoning item records
    // its own unmapped-field loss (spec/11 N-R-13).
    {
        auto result = oxa::openai::responses::decode_response(std::string_view(
            R"json({"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"reasoning","id":"rs","summary":[],"encrypted_content":null},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Answer."}]}]})json"));
        CHECK_MSG(result.ok(), result.status().to_string());
        CHECK(result->losses.size() == 1);
        if (result->losses.size() == 1) {
            CHECK(result->losses[0].path == "output[0]");
            CHECK(result->losses[0].reason == oxa::ir::LOSS_UNSUPPORTED_SEMANTIC);
        }
        CHECK(!oxa::openai::responses::decode_response(std::string_view(
            R"json({"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"reasoning","id":"rs","summary":[],"encrypted_content":5}]})json")).ok());
        auto message = oxa::openai::responses::decode_response(std::string_view(
            R"json({"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"a"}],"encrypted_content":5}]})json"));
        CHECK_MSG(message.ok(), message.status().to_string());
        CHECK(message->losses.size() == 1);
        if (message->losses.size() == 1) {
            CHECK(message->losses[0].path == "output[0].encrypted_content");
            CHECK(message->losses[0].reason == oxa::ir::LOSS_UNMAPPED_FIELD);
        }
        // The request entrypoint rejects a non-string reasoning ciphertext too.
        CHECK(!oxa::openai::responses::decode_request(std::string_view(
            R"json({"model":"m","input":[{"type":"message","role":"user","content":"go"},{"type":"reasoning","id":"rs","summary":[{"type":"summary_text","text":"t"}],"encrypted_content":5}]})json")).ok());
    }

    // The stream snapshot entrypoint rejects a non-string reasoning ciphertext.
    {
        oxa::openai::responses::StreamDecoder decoder;
        CHECK(decoder.feed(std::string_view(R"json({"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}})json")).ok());
        CHECK(decoder.feed(std::string_view(R"json({"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs","summary":[]}})json")).ok());
        CHECK(!decoder.feed(std::string_view(R"json({"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs","summary":[],"encrypted_content":5}})json")).ok());
    }

    // A tool output content list element that is not an object is a structural
    // error; an object element that cannot be expressed is a per-item loss
    // (spec/13 N-C-2, spec/11 N-R-6).
    {
        CHECK(!oxa::openai::responses::decode_request(std::string_view(
            R"json({"model":"m","input":[{"type":"message","role":"user","content":"go"},{"type":"custom_tool_call","call_id":"c","name":"f","input":"x"},{"type":"custom_tool_call_output","call_id":"c","output":[{"type":"input_text","text":"a"},5]}]})json")).ok());
        CHECK(!oxa::openai::responses::decode_request(std::string_view(
            R"json({"model":"m","input":[{"type":"message","role":"user","content":"go"},{"type":"function_call","call_id":"c","name":"f","arguments":"{}"},{"type":"function_call_output","call_id":"c","output":[{"type":"input_text","text":"a"},5]}]})json")).ok());
        CHECK(!oxa::openai::responses::decode_response(std::string_view(
            R"json({"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"custom_tool_call_output","id":"o","status":"completed","call_id":"c","output":[{"type":"input_text","text":"a"},5]}]})json")).ok());
        // An object element with an unknown type stays a per-item loss.
        auto custom = oxa::openai::responses::decode_request(std::string_view(
            R"json({"model":"m","input":[{"type":"message","role":"user","content":"go"},{"type":"custom_tool_call","call_id":"c","name":"f","input":"x"},{"type":"custom_tool_call_output","call_id":"c","output":[{"type":"input_text","text":"a"},{"type":"input_file","file_id":"f"}]}]})json"));
        CHECK_MSG(custom.ok(), custom.status().to_string());
        CHECK(custom->losses.size() == 1);
        if (custom->losses.size() == 1) {
            CHECK(custom->losses[0].path == "input[2].output[1]");
            CHECK(custom->losses[0].reason == oxa::ir::LOSS_UNSUPPORTED_SEMANTIC);
        }
    }

    // A literal key spelling a dropped block's path must not move its loss.
    {
        auto result = oxa::openai::responses::decode_request(std::string_view(
            R"json({"model":"m","input":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"QQ==","format":"ogg"}}]}],"vendor_extra":1,"input[0].content[0]":2})json"));
        CHECK_MSG(result.ok(), result.status().to_string());
        CHECK(result->losses.size() == 3);
        if (result->losses.size() == 3) {
            CHECK(result->losses[0].path == "input[0].content[0]");
            CHECK(result->losses[0].reason == oxa::ir::LOSS_UNSUPPORTED_SEMANTIC);
            CHECK(result->losses[1].path == "vendor_extra");
            CHECK(result->losses[2].path == "input[0].content[0]");
            CHECK(result->losses[2].reason == oxa::ir::LOSS_UNMAPPED_FIELD);
        }
    }

    // In a response document the raw path is authoritative: a literal root key
    // that spells the "response." event alias must not reorder the semantic
    // error loss (spec/02 §4.1 rule 6).
    {
        auto result = oxa::openai::responses::decode_response(std::string_view(
            R"json({"id":"r","object":"response","status":"failed","model":"m","error":{"code":"server_error","message":"boom"},"vendor_extra":null,"response.error":null,"output":[]})json"));
        CHECK_MSG(result.ok(), result.status().to_string());
        CHECK(result->losses.size() == 3);
        if (result->losses.size() == 3) {
            CHECK(result->losses[0].path == "error");
            CHECK(result->losses[0].reason == oxa::ir::LOSS_UNSUPPORTED_SEMANTIC);
            CHECK(result->losses[1].path == "vendor_extra");
            CHECK(result->losses[2].path == "response.error");
            CHECK(result->losses[2].reason == oxa::ir::LOSS_UNMAPPED_FIELD);
        }
    }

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

    // A nested input_audio object combined with an extension source is ambiguous.
    for (const char* extra : {R"("audio_url":"data:audio/wav;base64,QQ==")", R"("file_id":"f")"}) {
        std::string wire = std::string(R"({"model":"m","input":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"QQ==","format":"wav"},)") + extra + "}]}]}";
        CHECK(!oxa::openai::responses::decode_request(std::string_view(wire)).ok());
    }

    // A rejected terminal usage event can be retried: the terminal state
    // commits only after the usage payload validates (spec/20 N-S-1).
    {
        oxa::openai::responses::StreamDecoder decoder;
        CHECK(decoder.feed(R"({"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}})").ok());
        CHECK(!decoder.feed(R"({"type":"response.completed","sequence_number":1,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12,"input_tokens_details":{"cached_tokens":2},"input_token_details":{"cached_tokens":3}}}})").ok());
        auto events = decoder.feed(R"({"type":"response.completed","sequence_number":2,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}})");
        CHECK(events.ok());
        CHECK(events->size() == 2);
        CHECK(decoder.flush().ok());
    }

    // Container grouping compares whole path entries, preserves mixed direct
    // and nested children, keeps sibling containers that differ only by
    // description separate, and regroups additional_tools (N-R-15).
    {
        auto json_escape = [](std::string_view value) {
            return oxa::json::serialize(oxa::json::Value::string(std::string(value)));
        };
        auto tool_leaf = [&](const std::string& name) {
            return std::string(R"({"type":"function","name":)") + json_escape(name) +
                   R"(,"description":)" + json_escape("desc-" + name) +
                   R"(,"parameters":{"type":"object","properties":{}}})";
        };
        std::string deep;
        for (int level = 7; level >= 0; --level) {
            std::string children;
            if (level == 7) {
                for (int leaf = 0; leaf < 56; ++leaf) {
                    if (!children.empty()) children += ",";
                    children += tool_leaf("leaf" + std::to_string(leaf));
                }
            } else {
                children = deep;
            }
            const std::string direct = tool_leaf("direct" + std::to_string(level));
            deep = std::string(R"({"type":")") + (level % 2 == 0 ? "namespace" : "toolbox") +
                   R"(","name":)" + json_escape("lvl" + std::to_string(level)) +
                   R"(,"description":)" + json_escape("layer-" + std::to_string(level)) +
                   R"(,"tools":[)" + direct + "," + children + "]}";
        }
        auto sibling_container = [&](const std::string& description, const std::string& leaf) {
            return std::string(R"({"type":"namespace","name":"same","description":)") +
                   json_escape(description) + R"(,"tools":[)" + tool_leaf(leaf) + "]}";
        };
        const std::string group_tool =
            std::string(R"({"type":"toolbox","name":"late","description":"late group","tools":[)") +
            tool_leaf("late_leaf") + "]}";
        const std::string wire =
            R"({"model":"m","input":[{"role":"user","content":"hi"},{"type":"additional_tools","role":"developer","tools":[)" +
            group_tool + R"(]}],"tools":[)" + deep + "," +
            sibling_container("first", "a") + "," + sibling_container("second \"quoted\"\\path", "b") + "]}";

        auto decoded = oxa::openai::responses::decode_request(std::string_view(wire));
        CHECK_MSG(decoded.ok(), decoded.status().to_string());
        CHECK(decoded->losses.empty());
        CHECK(decoded->value.tools.has_value());
        CHECK(decoded->value.tools->size() == std::size_t{66});
        auto encoded = oxa::openai::responses::encode_request(decoded->value);
        CHECK_MSG(encoded.ok(), encoded.status().to_string());
        CHECK(encoded->losses.empty());

        const auto* tools = encoded->value.find("tools");
        CHECK(tools && tools->is_array() && tools->as_array().size() == 3);
        const auto& root = tools->as_array()[0];
        CHECK(root.find("type")->as_string() == "namespace");
        CHECK(root.find("name")->as_string() == "lvl0");
        CHECK(root.find("description")->as_string() == "layer-0");
        const oxa::json::Value* current = &root;
        for (int level = 0; level < 8; ++level) {
            if (level > 0) {
                CHECK(current->find("type")->as_string() == (level % 2 == 0 ? "namespace" : "toolbox"));
                CHECK(current->find("name")->as_string() == "lvl" + std::to_string(level));
                CHECK(current->find("description")->as_string() == "layer-" + std::to_string(level));
            }
            const auto& items = current->find("tools")->as_array();
            const std::size_t expected = level == 7 ? std::size_t{57} : std::size_t{2};
            CHECK(items.size() == expected);
            CHECK(items[0].find("type")->as_string() == "function");
            CHECK(items[0].find("name")->as_string() == "direct" + std::to_string(level));
            CHECK(items[0].find("description")->as_string() == "desc-direct" + std::to_string(level));
            if (level == 7) {
                for (std::size_t leaf = 0; leaf < 56; ++leaf) {
                    CHECK(items[leaf + 1].find("name")->as_string() ==
                          "leaf" + std::to_string(leaf));
                }
            } else {
                current = &items[1];
            }
        }

        const auto& first = tools->as_array()[1];
        const auto& second = tools->as_array()[2];
        CHECK(first.find("type")->as_string() == "namespace");
        CHECK(first.find("name")->as_string() == "same");
        CHECK(first.find("description")->as_string() == "first");
        CHECK(first.find("tools")->as_array().size() == 1);
        CHECK(first.find("tools")->as_array()[0].find("name")->as_string() == "a");
        CHECK(second.find("type")->as_string() == "namespace");
        CHECK(second.find("name")->as_string() == "same");
        CHECK(second.find("description")->as_string() == "second \"quoted\"\\path");
        CHECK(second.find("tools")->as_array().size() == 1);
        CHECK(second.find("tools")->as_array()[0].find("name")->as_string() == "b");

        const auto& input = encoded->value.find("input")->as_array();
        CHECK(input.size() == 2);
        CHECK(input[0].find("role")->as_string() == "user");
        CHECK(input[1].find("type")->as_string() == "additional_tools");
        CHECK(input[1].find("role")->as_string() == "developer");
        const auto& regrouped = input[1].find("tools")->as_array();
        CHECK(regrouped.size() == 1);
        CHECK(regrouped[0].find("type")->as_string() == "toolbox");
        CHECK(regrouped[0].find("name")->as_string() == "late");
        CHECK(regrouped[0].find("description")->as_string() == "late group");
        CHECK(regrouped[0].find("tools")->as_array().size() == 1);
        CHECK(regrouped[0].find("tools")->as_array()[0].find("name")->as_string() == "late_leaf");
    }

    std::printf("test_responses: all %zu vectors passed\n", rep_res->executed);
    return 0;
}
