#include "oxa/openai/chatcompletions.hpp"

#include <algorithm>
#include "oxa/vectest.hpp"
#include "test_util.hpp"

#include <string_view>

class ChatCompletionsConverter : public oxa::vectest::Converter {
public:
    std::string_view face() const override {
        return "chatcompletions";
    }

    void set_vector_tags(const std::vector<std::string>& tags) const override {
        gemini_compat = std::find(tags.begin(), tags.end(), "gemini-compat-encode") != tags.end();
    }
private:
    mutable bool gemini_compat = false;

    oxa::StatusOr<oxa::Conversion<oxa::ir::Request>> decode_request(
        const oxa::json::Value& wire) const override {
        return oxa::openai::chatcompletions::decode_request(wire);
    }

    oxa::StatusOr<oxa::Conversion<oxa::ir::Response>> decode_response(
        const oxa::json::Value& wire) const override {
        return oxa::openai::chatcompletions::decode_response(wire);
    }

    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_request(
        const oxa::ir::Request& req) const override {
        oxa::openai::chatcompletions::Options opts;
        opts.gemini_compat_output = gemini_compat;
        return oxa::openai::chatcompletions::encode_request(req, opts);
    }

    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_response(
        const oxa::ir::Response& resp) const override {
        oxa::openai::chatcompletions::Options opts;
        opts.gemini_compat_output = gemini_compat;
        return oxa::openai::chatcompletions::encode_response(resp, opts);
    }
};

int main() {
    ChatCompletionsConverter conv;
    auto rep_res = oxa::vectest::run_nonstream(conv);
    CHECK_MSG(rep_res.ok(), rep_res.status().to_string());
    if (!rep_res->failures.empty()) {
        for (const auto& f : rep_res->failures) {
            std::fprintf(stderr, "FAIL: %s: %s\n", f.vector_name.c_str(), f.message.c_str());
        }
    }
    CHECK(rep_res->failures.empty());
    CHECK(rep_res->executed == 100);

    // The result is hoisted on output; its signature loss still refers to
    // its original position in the IR message.
    {
        oxa::ir::TextBlock signed_text{"result"};
        signed_text.signature = "sig";
        oxa::ir::ToolResultBlock result_block{"call", {{signed_text}}};
        oxa::ir::Request req;
        req.model = "m";
        req.messages.push_back({"user", {oxa::ir::TextBlock{"question"}}});
        req.messages.push_back({"assistant", {oxa::ir::ToolUseBlock{"call", "f", "{}"}}});
        req.messages.push_back({"user", {oxa::ir::TextBlock{"extra"}, result_block}});
        auto result = oxa::openai::chatcompletions::encode_request(req);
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

    auto wire = oxa::json::parse(R"({
        "model":"gpt-4o",
        "messages":[{"role":"user","content":"json"}],
        "response_format":{"type":"json_schema","json_schema":{"name":"result",
            "schema":{"type":"object","x-order":[2,1]},"strict":false}}
    })");
    CHECK(wire.ok());
    auto decoded = oxa::openai::chatcompletions::decode_request(*wire);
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
        auto encoded = oxa::openai::chatcompletions::encode_request(decoded->value);
        CHECK(encoded.ok());
        if (encoded.ok()) CHECK(oxa::json::structurally_equal(*wire, encoded->value));
    }
    {
        auto wire = oxa::json::parse(R"({
            "model":"gpt-4o",
            "messages":[{"role":"user","content":"hi"}],
            "store":true,
            "prompt_cache_key":"tenant-42"
        })");
        CHECK(wire.ok());
        auto decoded = oxa::openai::chatcompletions::decode_request(*wire);
        CHECK(decoded.ok());
        CHECK(decoded->value.native.size() == 2);
        CHECK(decoded->value.native[0].kind == "store");
        CHECK(decoded->value.native[1].kind == "prompt_cache_key");
    }

    // prompt_cache_breakpoint: mode optional, invalid values rejected,
    // image restores breakpoint.
    {
        auto no_mode = oxa::json::parse(R"({
            "model":"gpt-4o",
            "messages":[{"role":"user","content":[{"type":"text","text":"hi","prompt_cache_breakpoint":{"ttl":"30m"}}]}]
        })");
        CHECK(no_mode.ok());
        auto no_mode_dec = oxa::openai::chatcompletions::decode_request(*no_mode);
        CHECK(no_mode_dec.ok());
        if (no_mode_dec.ok()) CHECK(no_mode_dec->losses.empty());

        for (const char* bad : {R"({"mode":"bad"})", R"({"ttl":"wrong"})", R"({"mode":1})"}) {
            std::string raw = std::string(R"({"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi","prompt_cache_breakpoint":})") + bad + R"(}]}]})";
            CHECK(!oxa::openai::chatcompletions::decode_request(raw).ok());
        }
        for (const char* bad : {R"({"mode":"bad"})", R"({"ttl":"1h"})", R"({"mode":123})", R"({"ttl":30})"}) {
            std::string raw = std::string(R"({"model":"m","messages":[{"role":"user","content":"hi"}],"prompt_cache_options":)") + bad + R"(})";
            auto dec = oxa::openai::chatcompletions::decode_request(raw);
            CHECK(!dec.ok());
        }

        auto img = oxa::json::parse(R"({
            "model":"gpt-4o",
            "messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.com/cat.png"},"prompt_cache_breakpoint":{"mode":"explicit"}}]}]
        })");
        CHECK(img.ok());
        auto img_dec = oxa::openai::chatcompletions::decode_request(*img);
        CHECK(img_dec.ok());
        if (img_dec.ok()) {
            CHECK(img_dec->losses.empty());
            auto img_enc = oxa::openai::chatcompletions::encode_request(img_dec->value);
            CHECK(img_enc.ok());
            if (img_enc.ok()) CHECK(oxa::json::structurally_equal(*img, img_enc->value));
        }
    }
    // A conflicting explicit type must not reinterpret accumulated arguments.
    {
        oxa::openai::chatcompletions::StreamDecoder decoder;
        CHECK(decoder.feed(std::string_view(R"json({"id":"m","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"f","arguments":"{}"}}]},"finish_reason":null}]})json")).ok());
        const auto conflict = decoder.feed(std::string_view(R"json({"id":"m","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"type":"custom","custom":{"name":"other","input":"raw"}}]},"finish_reason":null}]})json"));
        CHECK(!conflict.ok());
        CHECK(conflict.status().message().find("conflicting tool types") != std::string_view::npos);
    }

    // Malformed native indexes must not select an existing tool slot.
    {
        oxa::openai::chatcompletions::StreamDecoder decoder;
        CHECK(decoder.feed(std::string_view(R"json({"id":"m","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"f","arguments":"{}"}}]},"finish_reason":null}]})json")).ok());
        for (const std::string_view index : {"\"0\"", "-1", "false", "2"}) {
            const auto raw = std::string(R"json({"choices":[{"delta":{"tool_calls":[{"index":)json") +
                std::string(index) + R"json(,"type":"vendor_tool"}]}}]})json";
            const auto result = decoder.feed(std::string_view(raw));
            CHECK(!result.ok());
            CHECK(result.status().message().find("tool_calls index") != std::string_view::npos);
        }
        CHECK(decoder.losses().empty());
    }

    // A conflicting delta.role after stream start is a structural error.
    {
        oxa::openai::chatcompletions::StreamDecoder decoder;
        CHECK(decoder.feed(std::string_view(R"json({"id":"c1","model":"m","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]})json")).ok());
        CHECK(!decoder.feed(std::string_view(R"json({"id":"c1","model":"m","choices":[{"index":0,"delta":{"role":"user"},"finish_reason":"stop"}]})json")).ok());
    }

    // A late first role after a content-only start is a conflict, not a repeat.
    {
        oxa::openai::chatcompletions::StreamDecoder decoder;
        CHECK(decoder.feed(std::string_view(R"json({"id":"c1","model":"m","choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":null}]})json")).ok());
        CHECK(!decoder.feed(std::string_view(R"json({"id":"c1","model":"m","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":"stop"}]})json")).ok());
    }

    // Field-level losses anchor at the member's own source position, so an
    // unknown sibling declared before an invalid extra_content sorts first
    // (spec/02 §4.1 rule 6).
    {
        auto wire = oxa::json::parse(R"({
            "id":"c","object":"chat.completion","model":"m",
            "choices":[{"index":0,"finish_reason":"tool_calls","message":{
                "role":"assistant","content":null,
                "tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"},
                                "vendor_detail":null,"extra_content":5}]}}]
        })");
        CHECK(wire.ok());
        auto decoded = oxa::openai::chatcompletions::decode_response(*wire);
        CHECK(decoded.ok());
        if (decoded.ok()) {
            const auto& losses = decoded->losses;
            CHECK(losses.size() == 2);
            if (losses.size() == 2) {
                CHECK(losses[0].path == "choices[0].message.tool_calls[0].vendor_detail");
                CHECK(losses[0].field == "vendor_detail");
                CHECK(losses[0].reason == oxa::ir::LOSS_UNMAPPED_FIELD);
                CHECK(losses[1].path == "choices[0].message.tool_calls[0]");
                CHECK(losses[1].field == "extra_content");
                CHECK(losses[1].reason == oxa::ir::LOSS_UNMAPPED_FIELD);
            }
        }
    }

    // Explicit web citation encoding (spec/10 N-CC-19).
    {
        oxa::ir::Response response{"resp_cite", "m",
                                   {oxa::ir::TextBlock{"A🌍"}, oxa::ir::ThinkingBlock{"plan"},
                                    oxa::ir::TextBlock{"B"}},
                                   "end_turn", std::nullopt, {1, 1}};
        std::vector<oxa::ir::WebCitation> citations{
            {2, "https://example.test/b", "", 0, 1},
            {0, "https://example.test/a", "A", 1, 2},
        };
        auto encoded = oxa::openai::chatcompletions::encode_response_with_citations(response, citations);
        CHECK_MSG(encoded.ok(), encoded.status().to_string());
        if (encoded.ok()) {
            CHECK(encoded->losses.empty());
            const auto* message = encoded->value.find("choices")->as_array()[0].find("message");
            CHECK(message != nullptr);
            const auto* annotations = message->find("annotations");
            CHECK(annotations != nullptr && annotations->is_array());
            if (annotations != nullptr && annotations->is_array()) {
                const auto& items = annotations->as_array();
                CHECK(items.size() == 2);
                if (items.size() == 2) {
                    const auto* first = items[0].find("url_citation");
                    const auto* second = items[1].find("url_citation");
                    CHECK(first != nullptr && second != nullptr);
                    CHECK(items[0].find("type")->as_string() == "url_citation");
                    CHECK(items[1].find("type")->as_string() == "url_citation");
                    if (first != nullptr && second != nullptr) {
                        CHECK(first->find("start_index")->as_int() == 3);
                        CHECK(first->find("end_index")->as_int() == 4);
                        CHECK(first->find("title")->as_string().empty());
                        CHECK(first->find("url")->as_string() == "https://example.test/b");
                        CHECK(second->find("start_index")->as_int() == 1);
                        CHECK(second->find("end_index")->as_int() == 3);
                        CHECK(second->find("title")->as_string() == "A");
                        CHECK(second->find("url")->as_string() == "https://example.test/a");
                    }
                }
            }
        }
        auto default_encoded = oxa::openai::chatcompletions::encode_response(response);
        CHECK_MSG(default_encoded.ok(), default_encoded.status().to_string());
        if (default_encoded.ok()) {
            const auto* message = default_encoded->value.find("choices")->as_array()[0].find("message");
            CHECK(message != nullptr && message->find("annotations") == nullptr);
        }
        auto empty_encoded = oxa::openai::chatcompletions::encode_response_with_citations(response, {});
        CHECK(empty_encoded.ok());
        if (empty_encoded.ok()) {
            const auto* message = empty_encoded->value.find("choices")->as_array()[0].find("message");
            CHECK(message != nullptr && message->find("annotations") == nullptr);
        }
        const std::vector<oxa::ir::WebCitation> malformed{
            {0, "", "A", 0, 1},
        };
        CHECK(!oxa::openai::chatcompletions::encode_response_with_citations(response, malformed).ok());
        const std::vector<oxa::ir::WebCitation> out_of_bounds{
            {0, "https://example.test/a", "A", 0, 3},
        };
        CHECK(!oxa::openai::chatcompletions::encode_response_with_citations(response, out_of_bounds).ok());
        const std::vector<oxa::ir::WebCitation> block_out_of_range{
            {3, "https://example.test/a", "A", 0, 1},
        };
        CHECK(!oxa::openai::chatcompletions::encode_response_with_citations(response, block_out_of_range).ok());
        const std::vector<oxa::ir::WebCitation> negative_block{
            {-1, "https://example.test/a", "A", 0, 1},
        };
        CHECK(!oxa::openai::chatcompletions::encode_response_with_citations(response, negative_block).ok());
        const std::vector<oxa::ir::WebCitation> negative_start{
            {0, "https://example.test/a", "A", -1, 1},
        };
        CHECK(!oxa::openai::chatcompletions::encode_response_with_citations(response, negative_start).ok());
        const std::vector<oxa::ir::WebCitation> inverted{
            {0, "https://example.test/a", "A", 2, 1},
        };
        CHECK(!oxa::openai::chatcompletions::encode_response_with_citations(response, inverted).ok());
        const std::vector<oxa::ir::WebCitation> empty_range{
            {0, "https://example.test/a", "A", 1, 1},
        };
        CHECK(!oxa::openai::chatcompletions::encode_response_with_citations(response, empty_range).ok());
        oxa::ir::Response thinking{"resp_thinking", "m",
                                   {oxa::ir::ThinkingBlock{"x"}}, "end_turn",
                                   std::nullopt, {1, 1}};
        const std::vector<oxa::ir::WebCitation> non_text{
            {0, "https://example.test/a", "A", 0, 1},
        };
        CHECK(!oxa::openai::chatcompletions::encode_response_with_citations(thinking, non_text).ok());
        const auto raw_wire = oxa::json::parse(
            R"({"id":"resp_cite","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"A","annotations":[{"type":"url_citation","url_citation":{"start_index":0,"end_index":1,"title":"A","url":"https://example.test/a"}}]},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}})");
        CHECK_MSG(raw_wire.ok(), raw_wire.status().to_string());
        auto decoded = oxa::openai::chatcompletions::decode_response(*raw_wire);
        CHECK_MSG(decoded.ok(), decoded.status().to_string());
        if (decoded.ok()) {
            CHECK(decoded->losses.size() == 1);
            if (decoded->losses.size() == 1) {
                CHECK(decoded->losses[0].path == "choices[0].message.annotations");
                CHECK(decoded->losses[0].field == "annotations");
                CHECK(decoded->losses[0].reason == oxa::ir::LOSS_UNMAPPED_FIELD);
            }
        }
        oxa::ir::TextBlock cited{"A🌍"};
        cited.citations = std::vector<oxa::ir::TextCitation>{
            {"openai", R"({"type":"url_citation"})"},
        };
        oxa::ir::Response cited_response{"resp_cite_loss", "m", {cited}, "end_turn",
                                         std::nullopt, {1, 1}};
        auto cited_encoded = oxa::openai::chatcompletions::encode_response_with_citations(
            cited_response,
            std::vector<oxa::ir::WebCitation>{{0, "https://example.test/a", "A", 0, 1}});
        CHECK_MSG(cited_encoded.ok(), cited_encoded.status().to_string());
        if (cited_encoded.ok()) {
            CHECK(cited_encoded->losses.size() == 1);
            if (cited_encoded->losses.size() == 1) {
                CHECK(cited_encoded->losses[0].path == "content[0].citations");
                CHECK(cited_encoded->losses[0].field == "citations");
                CHECK(cited_encoded->losses[0].reason == oxa::ir::LOSS_UNSUPPORTED_SEMANTIC);
            }
        }
    }

    std::printf("test_chatcompletions: all %zu vectors passed\n", rep_res->executed);
    return 0;
}
