#include "oxa/anthropic/messages.hpp"
#include "oxa/google/gemini.hpp"

#include <algorithm>
#include "oxa/google/interactions.hpp"
#include "oxa/openai/chatcompletions.hpp"
#include "oxa/openai/responses.hpp"
#include "oxa/systemone/jev.hpp"
#include "oxa/vectest.hpp"
#include "test_util.hpp"
#include "vector_count.hpp"

#include <chrono>
#include <filesystem>
#include <fstream>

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
    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_request(const oxa::ir::Request& req) const override {
        return oxa::google::interactions::encode_request(req, options());
    }
    oxa::StatusOr<oxa::ir::StrictWire> encode_request_strict(const oxa::ir::Request& req, std::string_view) const override {
        return oxa::google::interactions::encode_request_strict_schema(req, options());
    }
    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_response(const oxa::ir::Response& resp) const override {
        return oxa::google::interactions::encode_response(resp, options());
    }

private:
    mutable bool input_audio_ = false;
};

class ChatCompletionsConverter : public oxa::vectest::Converter {
public:
    std::string_view face() const override { return "chatcompletions"; }
    void set_vector_tags(const std::vector<std::string>& tags) const override {
        gemini_compat_ = std::find(tags.begin(), tags.end(), "gemini-compat-encode") != tags.end();
        host_schema_ = std::find(tags.begin(), tags.end(), "host-schema-validation") != tags.end();
    }
    oxa::StatusOr<oxa::Conversion<oxa::ir::Request>> decode_request(const oxa::json::Value& wire) const override {
        return oxa::openai::chatcompletions::decode_request(wire);
    }
    oxa::StatusOr<oxa::Conversion<oxa::ir::Response>> decode_response(const oxa::json::Value& wire) const override {
        return oxa::openai::chatcompletions::decode_response(wire);
    }
    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_request(const oxa::ir::Request& req) const override {
        oxa::openai::chatcompletions::Options opts;
        opts.gemini_compat_output = gemini_compat_;
        return oxa::openai::chatcompletions::encode_request(req, opts);
    }
    oxa::StatusOr<oxa::ir::StrictWire> encode_request_strict(const oxa::ir::Request& req, std::string_view fallback) const override {
        oxa::openai::chatcompletions::Options opts;
        opts.gemini_compat_output = gemini_compat_;
        opts.host_schema_validation = host_schema_;
        return oxa::openai::chatcompletions::encode_request_strict_schema(req, opts, fallback);
    }
    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_response(const oxa::ir::Response& resp) const override {
        oxa::openai::chatcompletions::Options opts;
        opts.gemini_compat_output = gemini_compat_;
        return oxa::openai::chatcompletions::encode_response(resp, opts);
    }
    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_response_with_citations(
        const oxa::ir::Response& resp,
        const std::vector<oxa::ir::WebCitation>& citations) const override {
        oxa::openai::chatcompletions::Options opts;
        opts.gemini_compat_output = gemini_compat_;
        return oxa::openai::chatcompletions::encode_response_with_citations(resp, citations, opts);
    }
private:
    mutable bool gemini_compat_ = false;
    mutable bool host_schema_ = false;
};

// A registered Gemini converter must be invoked even before its real C++
// implementation exists. Delegating to CC is sufficient to detect dispatch.
class GeminiConverter : public oxa::vectest::Converter {
public:
    std::string_view face() const override { return "gemini"; }
    oxa::StatusOr<oxa::Conversion<oxa::ir::Request>> decode_request(const oxa::json::Value& wire) const override {
        return oxa::google::gemini::decode_request(wire);
    }
    oxa::StatusOr<oxa::Conversion<oxa::ir::Response>> decode_response(const oxa::json::Value& wire) const override {
        return oxa::google::gemini::decode_response(wire);
    }
    oxa::StatusOr<oxa::ir::CitationConversion<oxa::ir::Response>> decode_response_with_citations(
        const oxa::json::Value& wire) const override {
        return oxa::google::gemini::decode_response_with_citations(wire);
    }
    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_request(const oxa::ir::Request& req) const override {
        return oxa::google::gemini::encode_request(req);
    }
    oxa::StatusOr<oxa::ir::StrictWire> encode_request_strict(const oxa::ir::Request& req, std::string_view) const override {
        return oxa::google::gemini::encode_request_strict_schema(req);
    }
    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_response(const oxa::ir::Response& resp) const override {
        return oxa::google::gemini::encode_response(resp);
    }
};

class ProbeGeminiConverter : public ChatCompletionsConverter {
public:
    mutable std::size_t calls = 0;
    std::string_view face() const override { return "gemini"; }
    oxa::StatusOr<oxa::Conversion<oxa::ir::Request>> decode_request(const oxa::json::Value& wire) const override {
        ++calls;
        return ChatCompletionsConverter::decode_request(wire);
    }
    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_request(const oxa::ir::Request& req) const override {
        ++calls;
        return ChatCompletionsConverter::encode_request(req);
    }
    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_response(const oxa::ir::Response& resp) const override {
        ++calls;
        return ChatCompletionsConverter::encode_response(resp);
    }
};

class AnthropicConverter : public oxa::vectest::Converter {
public:
    std::string_view face() const override { return "anthropic"; }
    void set_vector_tags(const std::vector<std::string>& tags) const override {
        host_schema_ = std::find(tags.begin(), tags.end(), "host-schema-validation") != tags.end();
    }
    oxa::StatusOr<oxa::Conversion<oxa::ir::Request>> decode_request(const oxa::json::Value& wire) const override {
        return oxa::anthropic::messages::decode_request(wire);
    }
    oxa::StatusOr<oxa::Conversion<oxa::ir::Response>> decode_response(const oxa::json::Value& wire) const override {
        return oxa::anthropic::messages::decode_response(wire);
    }
    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_request(const oxa::ir::Request& req) const override {
        return oxa::anthropic::messages::encode_request(req);
    }
    oxa::StatusOr<oxa::ir::StrictWire> encode_request_strict(const oxa::ir::Request& req, std::string_view) const override {
        oxa::anthropic::messages::Options opts;
        opts.host_schema_validation = host_schema_;
        return oxa::anthropic::messages::encode_request_strict_schema(req, opts);
    }
    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_response(const oxa::ir::Response& resp) const override {
        return oxa::anthropic::messages::encode_response(resp);
    }

private:
    mutable bool host_schema_ = false;
};

class ResponsesConverter : public oxa::vectest::Converter {
public:
    std::string_view face() const override { return "responses"; }
    // spec/19 N-AUD-2: the "official-audio-encode" tag opts a vector into the
    // nested input_audio shape.
    void set_vector_tags(const std::vector<std::string>& tags) const override {
        official_audio_ = std::find(tags.begin(), tags.end(), "official-audio-encode") != tags.end();
        host_schema_ = std::find(tags.begin(), tags.end(), "host-schema-validation") != tags.end();
    }
    oxa::StatusOr<oxa::Conversion<oxa::ir::Request>> decode_request(const oxa::json::Value& wire) const override {
        return oxa::openai::responses::decode_request(wire);
    }
    oxa::StatusOr<oxa::Conversion<oxa::ir::Response>> decode_response(const oxa::json::Value& wire) const override {
        return oxa::openai::responses::decode_response(wire);
    }
    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_request(const oxa::ir::Request& req) const override {
        oxa::openai::responses::Options opts;
        opts.official_audio_output = official_audio_;
        return oxa::openai::responses::encode_request(req, opts);
    }
    oxa::StatusOr<oxa::ir::StrictWire> encode_request_strict(const oxa::ir::Request& req, std::string_view fallback) const override {
        oxa::openai::responses::Options opts;
        opts.official_audio_output = official_audio_;
        opts.host_schema_validation = host_schema_;
        return oxa::openai::responses::encode_request_strict_schema(req, opts, fallback);
    }
    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_response(const oxa::ir::Response& resp) const override {
        return oxa::openai::responses::encode_response(resp);
    }
    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_response_with_citations(
        const oxa::ir::Response& resp,
        const std::vector<oxa::ir::WebCitation>& citations) const override {
        return oxa::openai::responses::encode_response_with_citations(resp, citations);
    }

private:
    mutable bool official_audio_ = false;
    mutable bool host_schema_ = false;
};

class JevConverter : public oxa::vectest::Converter {
public:
    std::string_view face() const override { return "jev"; }
    oxa::StatusOr<oxa::Conversion<oxa::ir::Request>> decode_request(const oxa::json::Value& wire) const override {
        return oxa::systemone::jev::decode_request(wire);
    }
    oxa::StatusOr<oxa::Conversion<oxa::ir::Response>> decode_response(const oxa::json::Value& wire) const override {
        return oxa::systemone::jev::decode_response(wire);
    }
    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_request(const oxa::ir::Request& req) const override {
        return oxa::systemone::jev::encode_request(req);
    }
    oxa::StatusOr<oxa::Conversion<oxa::json::Value>> encode_response(const oxa::ir::Response& resp) const override {
        return oxa::systemone::jev::encode_response(resp);
    }
};

int main() {
    // Baseline 0.1.0 vectors compare against converters that emit 0.2.0.
    {
        auto expected = oxa::json::parse(R"({"specVersion":"0.1.0"})");
        auto actual = oxa::json::parse(R"({"specVersion":"0.2.0"})");
        CHECK(expected.ok() && actual.ok());
        CHECK(oxa::vectest::compare_json(*expected, *actual).ok());
        auto unsupported = oxa::json::parse(R"({"specVersion":"0.4.0"})");
        CHECK(unsupported.ok());
        CHECK(!oxa::vectest::compare_json(*actual, *unsupported).ok());
    }

    ChatCompletionsConverter cc;
    AnthropicConverter ant;
    ResponsesConverter resp;
    JevConverter jev;

    {
        ProbeGeminiConverter gemini;
        auto result = oxa::vectest::run_cross({&cc, &ant, &resp, &jev, &gemini});
        CHECK(result.ok());
        CHECK(result->skipped == 0);
        CHECK(gemini.calls > 0);
    }

    {
        oxa::ir::Request req;
        req.model = "m";
        req.messages.push_back({"user", {oxa::ir::TextBlock{"hi"}}});
        oxa::ir::Tool tool;
        tool.type = "custom";
        tool.name = "x";
        tool.strict = false;
        req.tools = std::vector<oxa::ir::Tool>{tool};
        CHECK(!cc.encode_request(req).ok());
        CHECK(!ant.encode_request(req).ok());
        CHECK(!resp.encode_request(req).ok());
        CHECK(!oxa::ir::load_request(oxa::ir::dump_request(req)).ok());
    }

    // A retained text block in a custom tool result must not silently lose
    // its part signature on any of the three conversation faces.
    {
        oxa::ir::TextBlock signed_text{"result"};
        signed_text.signature = "sig";
        oxa::ir::CustomToolResultBlock result_block{
            "call", std::vector<oxa::ir::BlockHolder>{{signed_text}}};
        oxa::ir::Request req;
        req.model = "m";
        req.messages.push_back({"user", {oxa::ir::TextBlock{"question"}}});
        req.messages.push_back({"assistant", {oxa::ir::CustomToolUseBlock{"call", "f", "input"}}});
        req.messages.push_back({"user", {oxa::ir::TextBlock{"extra"}, result_block}});
        for (const oxa::vectest::Converter* converter :
             std::vector<const oxa::vectest::Converter*>{&cc, &ant, &resp}) {
            auto encoded = converter->encode_request(req);
            CHECK(encoded.ok());
            bool found = false;
            for (const auto& item : encoded->losses) {
                if (item.field == "signature") {
                    CHECK(item.path == "messages[2].content[1].output[0].signature");
                    found = true;
                }
            }
            CHECK(found);
        }
    }

    // A Gemini PDF fileData URL must decode to the IR document shape that
    // spec/schema/ir.schema.json allows: url only, no media_type.
    {
        auto wire = oxa::json::parse(
            R"json({"model":"m","contents":[{"role":"user","parts":[{"fileData":{"mimeType":"application/pdf","fileUri":"https://example.com/a.pdf"}}]}]})json");
        CHECK(wire.ok());
        auto decoded = oxa::google::gemini::decode_request(*wire);
        CHECK_MSG(decoded.ok(), decoded.status().to_string());
        CHECK(decoded->value.messages.size() == 1);
        CHECK(decoded->value.messages[0].content.size() == 1);
        const auto* doc = std::get_if<oxa::ir::DocumentBlock>(&decoded->value.messages[0].content[0]);
        CHECK(doc != nullptr);
        CHECK(doc->url.has_value() && *doc->url == "https://example.com/a.pdf");
        CHECK(!doc->media_type.has_value());
    }

    // INV-1: function-call argument text reaches the wire byte-for-byte.
    {
        auto wire = oxa::json::parse(
            R"json({"model":"m","contents":[{"role":"user","parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"call","name":"f","args":{ "x" : 1e+02 }},"thoughtSignature":"SIG"}]},{"role":"user","parts":[{"functionResponse":{"id":"call","name":"f","response":{"output":"ok"}}}]}]})json");
        CHECK(wire.ok());
        auto decoded = oxa::google::gemini::decode_request(*wire);
        CHECK_MSG(decoded.ok(), decoded.status().to_string());
        auto encoded = oxa::google::gemini::encode_request(decoded->value);
        CHECK_MSG(encoded.ok(), encoded.status().to_string());
        const std::string text = oxa::json::serialize(encoded->value);
        CHECK(text.find(R"("args":{ "x" : 1e+02 })") != std::string::npos);
    }

    // Empty text remains a block in non-stream documents.
    {
        auto decoded = oxa::google::gemini::decode_request(std::string_view(
            R"json({"contents":[{"parts":[{"text":""}]}]})json"));
        CHECK(decoded.ok());
        CHECK(decoded->value.messages[0].content.size() == 1);
        auto encoded = oxa::google::gemini::encode_request(decoded->value);
        CHECK(encoded.ok());
        CHECK(oxa::json::serialize(encoded->value).find("\"text\":\"\"") != std::string::npos);
    }

    // A changed IR schema is emitted; stale native annotation text never wins.
    {
        auto decoded = oxa::google::gemini::decode_request(std::string_view(
            R"json({"model":"m","contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"responseSchema":{"enum":["A"],"type":"STRING"}}})json"));
        CHECK(decoded.ok());
        auto replacement = oxa::json::parse(R"json({"enum":["B"],"type":"STRING"})json");
        CHECK(replacement.ok());
        decoded->value.params->response_format->schema = *replacement;
        auto encoded = oxa::google::gemini::encode_request(decoded->value);
        CHECK(encoded.ok());
        const std::string text = oxa::json::serialize(encoded->value);
        CHECK(text.find(R"("enum":["A"])") == std::string::npos);
        CHECK(text.find(R"("enum":["B"])") != std::string::npos);
    }

    // Both response schema dialects are mutually exclusive regardless of order.
    {
        auto wire = oxa::json::parse(
            R"json({"model":"m","contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"responseSchema":{"type":"STRING"}}})json");
        CHECK(wire.ok());
        auto decoded = oxa::google::gemini::decode_request(*wire);
        CHECK(decoded.ok());
        const oxa::ir::NativeAnnotation other{"google", "response_json_schema",
                                               R"json({"type":"STRING"})json",
                                               std::nullopt, std::nullopt};
        for (const auto& native : std::vector<std::vector<oxa::ir::NativeAnnotation>>{
                 {decoded->value.native[0], other}, {other, decoded->value.native[0]}}) {
            auto request = decoded->value;
            request.native = native;
            CHECK(!oxa::google::gemini::encode_request(request).ok());
        }
        // The rule does not depend on params being present.
        auto request = decoded->value;
        request.native = {decoded->value.native[0], other};
        request.params.reset();
        CHECK(!oxa::google::gemini::encode_request(request).ok());
    }

    // An orphan response schema annotation is not synthesized onto the wire.
    {
        auto decoded = oxa::google::gemini::decode_request(std::string_view(
            R"json({"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"responseSchema":{"type":"STRING"}}})json"));
        CHECK(decoded.ok());
        decoded->value.params->response_format.reset();
        auto encoded = oxa::google::gemini::encode_request(decoded->value);
        CHECK(encoded.ok());
        CHECK(encoded->losses.empty());
        const std::string text = oxa::json::serialize(encoded->value);
        CHECK(text.find("responseSchema") == std::string::npos);
        CHECK(text.find("generationConfig") == std::string::npos);
    }

    // Gemini topK crosses to the Anthropic face with a 1:1 write-back and no
    // loss (spec/15 §5).
    {
        auto wire = oxa::json::parse(
            R"json({"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"topK":40,"maxOutputTokens":64}})json");
        CHECK(wire.ok());
        auto decoded = oxa::google::gemini::decode_request(*wire);
        CHECK_MSG(decoded.ok(), decoded.status().to_string());
        auto encoded = oxa::anthropic::messages::encode_request(decoded->value);
        CHECK_MSG(encoded.ok(), encoded.status().to_string());
        CHECK(encoded->losses.empty());
        const auto* tk = encoded->value.find("top_k");
        CHECK(tk != nullptr && tk->is_int() && tk->as_int() == 40);
    }

    // includeThoughts does not suppress a budget regardless of native annotation order.
    {
        auto wire = oxa::json::parse(
            R"json({"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"thinkingConfig":{"thinkingBudget":8192,"includeThoughts":true}}})json");
        CHECK(wire.ok());
        auto decoded = oxa::google::gemini::decode_request(*wire);
        CHECK(decoded.ok());
        CHECK(decoded->value.native.size() == 2);
        std::swap(decoded->value.native[0], decoded->value.native[1]);
        auto encoded = oxa::google::gemini::encode_request(decoded->value);
        CHECK(encoded.ok());
        CHECK(encoded->losses.empty());
        const auto* gen = encoded->value.find("generationConfig");
        CHECK(gen != nullptr);
        const auto* thinking = gen->find("thinkingConfig");
        CHECK(thinking != nullptr);
        const auto* budget = thinking->find("thinkingBudget");
        CHECK(budget != nullptr && budget->is_int() && budget->as_int() == 8192);
        CHECK(thinking->find("includeThoughts") != nullptr);
    }

    // A thinking budget without a thinkingLevel projects an effort and the same
    // face restores the exact budget (N-NAT-3 §3.1).
    {
        auto wire = oxa::json::parse(
            R"json({"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"thinkingConfig":{"thinkingBudget":8192}}})json");
        CHECK(wire.ok());
        auto decoded = oxa::google::gemini::decode_request(*wire);
        CHECK_MSG(decoded.ok(), decoded.status().to_string());
        CHECK(decoded->value.params.has_value());
        CHECK(decoded->value.params->reasoning_effort == std::optional<std::string>("medium"));
        CHECK(decoded->value.native.size() == 1);
        const auto& ann = decoded->value.native[0];
        CHECK(ann.kind == "thinking_budget");
        CHECK(ann.value == "8192");
        CHECK(ann.projection.has_value() && ann.projection->origin == "budget" &&
              ann.projection->effort == "medium");
        auto encoded = oxa::google::gemini::encode_request(decoded->value);
        CHECK_MSG(encoded.ok(), encoded.status().to_string());
        CHECK(encoded->losses.empty());
        const auto* gen = encoded->value.find("generationConfig");
        CHECK(gen != nullptr);
        const auto* thinking = gen->find("thinkingConfig");
        CHECK(thinking != nullptr);
        const auto* budget = thinking->find("thinkingBudget");
        CHECK(budget != nullptr && budget->is_int() && budget->as_int() == 8192);
        CHECK(thinking->find("thinkingLevel") == nullptr);
    }

    // 1. Chat Completions nonstream
    {
        auto r = oxa::vectest::run_nonstream(cc);
        CHECK_MSG(r.ok(), r.status().to_string());
        if (!r->failures.empty()) {
            for (const auto& f : r->failures) {
                std::fprintf(stderr, "CC FAIL: %s: %s\n", f.vector_name.c_str(), f.message.c_str());
            }
        }
        CHECK(r->failures.empty());
        CHECK(r->executed == vector_file_count("chatcompletions", "nonstream"));
    }

    // 2. Anthropic nonstream
    {
        auto r = oxa::vectest::run_nonstream(ant);
        CHECK_MSG(r.ok(), r.status().to_string());
        if (!r->failures.empty()) {
            for (const auto& f : r->failures) {
                std::fprintf(stderr, "ANT FAIL: %s: %s\n", f.vector_name.c_str(), f.message.c_str());
            }
        }
        CHECK(r->failures.empty());
        CHECK(r->executed == vector_file_count("anthropic", "nonstream"));
    }

    // 3. Responses nonstream
    {
        auto r = oxa::vectest::run_nonstream(resp);
        CHECK_MSG(r.ok(), r.status().to_string());
        if (!r->failures.empty()) {
            for (const auto& f : r->failures) {
                std::fprintf(stderr, "RESP FAIL: %s: %s\n", f.vector_name.c_str(), f.message.c_str());
            }
        }
        CHECK(r->failures.empty());
        CHECK(r->executed == vector_file_count("responses", "nonstream"));
    }

    // 4. SystemOne Jev nonstream
    {
        auto r = oxa::vectest::run_nonstream(jev);
        CHECK_MSG(r.ok(), r.status().to_string());
        if (!r->failures.empty()) {
            for (const auto& f : r->failures) {
                std::fprintf(stderr, "JEV FAIL: %s: %s\n", f.vector_name.c_str(), f.message.c_str());
            }
        }
        CHECK(r->failures.empty());
        CHECK(r->executed == vector_file_count("jev", "nonstream"));
    }

    // 4b. Google Gemini nonstream
    {
        GeminiConverter gemini;
        auto r = oxa::vectest::run_nonstream(gemini);
        CHECK_MSG(r.ok(), r.status().to_string());
        if (!r->failures.empty()) {
            for (const auto& f : r->failures) {
                std::fprintf(stderr, "GEMINI FAIL: %s: %s\n", f.vector_name.c_str(), f.message.c_str());
            }
        }
        CHECK(r->failures.empty());
        CHECK(r->executed == vector_file_count("gemini", "nonstream"));
    }

    // 5. Cross-protocol nonstream
    {
        GeminiConverter gemini;
        InteractionsConverter interactions;
        std::vector<const oxa::vectest::Converter*> convs{&cc, &ant, &resp, &jev, &gemini, &interactions};
        auto r = oxa::vectest::run_cross(convs);
        CHECK_MSG(r.ok(), r.status().to_string());
        if (!r->failures.empty()) {
            for (const auto& f : r->failures) {
                std::fprintf(stderr, "CROSS FAIL: %s: %s\n", f.vector_name.c_str(), f.message.c_str());
            }
        }
        CHECK(r->failures.empty());
        CHECK(r->executed == vector_file_count("cross", "nonstream"));
        std::printf("test_cross: all %zu vectors passed\n", r->executed);
    }

    // A cross vector with a wide schema number must load without float overflow.
    {
        const auto id = std::chrono::steady_clock::now().time_since_epoch().count();
        const auto root = std::filesystem::temp_directory_path() /
                          ("oxa-vectest-wide-" + std::to_string(id));
        const auto dir = root / "vectors" / "cross" / "nonstream";
        std::filesystem::create_directories(dir);
        std::filesystem::create_directory(root / ".git");
        {
            std::ofstream file(dir / "wide.json");
            file << R"({"name":"cross.nonstream.wide","mode":"nonstream","conversion":"protocol-to-protocol","source":{"protocol":"interactions"},"target":{"protocol":"anthropic"},"input":{"model":"m","input":"hi","generation_config":{"max_output_tokens":32},"tools":[{"type":"function","name":"f","parameters":{"type":"object","maximum":1e400}}]},"expected_output":{"model":"m","max_tokens":32,"messages":[{"role":"user","content":"hi"}],"tools":[{"name":"f","input_schema":{"type":"object","maximum":10e399}}]},"expected_losses":[],"tags":["cross","request","tools"]})";
        }
        auto loaded = oxa::vectest::load_cross_vectors(root);
        InteractionsConverter source;
        AnthropicConverter target;
        auto report = oxa::vectest::run_cross({&source, &target}, root);
        std::filesystem::remove_all(root);
        CHECK_MSG(loaded.ok(), loaded.status().to_string());
        CHECK(loaded->size() == 1);
        CHECK_MSG(report.ok(), report.status().to_string());
        if (!report->failures.empty()) {
            std::fprintf(stderr, "wide vector: %s\n", report->failures.front().message.c_str());
        }
        CHECK(report->executed == 1 && report->failures.empty());
    }

    // The shared comparator compares decimal tokens exactly: within-range
    // precision loss fails while equivalent spellings of the same exact value
    // (10.0 vs 1e+01) pass, for every float literal — not just ones spelling
    // more digits than a double can round-trip.
    {
        auto expected = oxa::json::parse("0.12345678901234567890123456789");
        auto rounded = oxa::json::parse("0.12345678901234568");
        auto ten_a = oxa::json::parse("10.0");
        auto ten_b = oxa::json::parse("1e+01");
        auto tenths = oxa::json::parse("0.1");
        auto tenths_expanded = oxa::json::parse("0.1000000000000000055511151231257827");
        CHECK(expected.ok() && rounded.ok() && ten_a.ok() && ten_b.ok() && tenths.ok() &&
              tenths_expanded.ok());
        CHECK(!oxa::vectest::compare_json(*expected, *rounded).ok());
        CHECK(!oxa::vectest::compare_json(*tenths, *tenths_expanded).ok());
        CHECK(oxa::vectest::compare_json(*expected, *expected).ok());
        CHECK(oxa::vectest::compare_json(*ten_a, *ten_b).ok());
        // Synthesized values compare using their serialized value, without
        // hiding a difference that rounded to the same double.
        CHECK(oxa::vectest::compare_json(*tenths, oxa::json::Value::real(0.1)).ok());
        CHECK(!oxa::vectest::compare_json(*expected, oxa::json::Value::real(0.12345678901234568)).ok());
        auto wide_a = oxa::json::parse_lossless("1e400");
        auto wide_b = oxa::json::parse_lossless("10e399");
        auto wide_c = oxa::json::parse_lossless("11e399");
        CHECK(wide_a.ok() && wide_b.ok() && wide_c.ok());
        CHECK(oxa::vectest::compare_json(*wide_a, *wide_b).ok());
        auto wide_diff = oxa::vectest::compare_json(*wide_a, *wide_c);
        CHECK(!wide_diff.ok());
        CHECK(wide_diff.message().find("1e400") != std::string::npos);
        CHECK(wide_diff.message().find("11e399") != std::string::npos);
    }

    // Native integers keep exact int64 comparison and remain distinct from
    // floating-point numbers and out-of-range raw integers.
    {
        auto max = oxa::json::parse("9223372036854775807");
        auto min = oxa::json::parse("-9223372036854775808");
        auto wide = oxa::json::parse_lossless("9223372036854775808");
        auto floating = oxa::json::parse("1.0");
        CHECK(max.ok() && min.ok() && wide.ok() && floating.ok());
        CHECK(oxa::vectest::compare_json(*max, *max).ok());
        CHECK(oxa::vectest::compare_json(*min, *min).ok());
        CHECK(!oxa::vectest::compare_json(*max, *min).ok());
        CHECK(!oxa::vectest::compare_json(*max, *wide).ok());
        CHECK(!oxa::vectest::compare_json(oxa::json::Value::integer(1), *floating).ok());
    }

    // An exponent a double cannot hold arrives as a raw token and must be
    // reported as an error, never crash — the same rejection Rust and
    // TypeScript make explicit for the same inputs.
    {
        for (const char* token : {"1.5e-9223372036854775807", "1e1000000000000000000"}) {
            auto raw = oxa::json::parse_lossless(token);
            CHECK(raw.ok());
            if (raw.ok()) {
                CHECK(!oxa::vectest::compare_json(*raw, *raw).ok());
            }
        }
    }

    // Zero equals any spelling of zero, however large the exponent (rule 2):
    // the exponent bound must not reject a zero mantissa, and an integer zero
    // is still a different spelling from a float zero (INV-7).
    {
        auto zero_a = oxa::json::parse("0.0e-99999999999999999999");
        auto zero_b = oxa::json::parse("0e-99999999999999999999");
        auto zero_c = oxa::json::parse("0.0e9999999999999999999999");
        auto int_zero = oxa::json::parse("0");
        CHECK(zero_a.ok() && zero_b.ok() && zero_c.ok() && int_zero.ok());
        if (zero_a.ok() && zero_b.ok() && zero_c.ok()) {
            CHECK(oxa::vectest::compare_json(*zero_a, *zero_b).ok());
            CHECK(oxa::vectest::compare_json(*zero_c, *zero_a).ok());
        }
        if (int_zero.ok() && zero_a.ok()) {
            CHECK(!oxa::vectest::compare_json(*int_zero, *zero_a).ok());
        }
    }

    // Custom tools are supported in Chat Completions and Anthropic without loss.
    {
        oxa::ir::Request req;
        req.model = "m";
        req.tools = std::vector<oxa::ir::Tool>{};
        oxa::ir::Tool tool; tool.type = "custom"; tool.name = "code_exec";
        req.tools->push_back(tool);
        req.tool_choice = oxa::ir::ToolChoice{std::string(oxa::ir::TOOL_CHOICE_TOOL), "code_exec", "custom"};
        req.params = oxa::ir::Params{}; req.params->max_tokens = 32;
        req.messages.push_back({"assistant", {oxa::ir::CustomToolUseBlock{"c", "code_exec", "arbitrary"}}});
        req.messages.push_back({"user", {oxa::ir::CustomToolResultBlock{"c", std::string("result")}}});
        auto cc_req = oxa::openai::chatcompletions::encode_request(req);
        auto ant_req = oxa::anthropic::messages::encode_request(req);
        CHECK(cc_req.ok() && ant_req.ok());
        if (cc_req.ok()) CHECK(cc_req->losses.empty());
        if (ant_req.ok()) CHECK(ant_req->losses.empty());

        oxa::ir::Response response;
        response.id = "r"; response.model = "m"; response.stop_reason = std::string(oxa::ir::STOP_TOOL_USE);
        response.content.push_back(oxa::ir::CustomToolUseBlock{"c", "code_exec", "arbitrary"});
        auto cc_resp = oxa::openai::chatcompletions::encode_response(response);
        auto ant_resp = oxa::anthropic::messages::encode_response(response);
        CHECK(cc_resp.ok() && ant_resp.ok());
        if (cc_resp.ok()) {
            CHECK(cc_resp->losses.empty());
            CHECK(cc_resp->value.find("choices")->as_array()[0].find("finish_reason")->as_string() == "tool_calls");
        }
        if (ant_resp.ok()) {
            CHECK(ant_resp->losses.empty());
            CHECK(ant_resp->value.find("stop_reason")->as_string() == "tool_use");
        }
    }

    // Apply patch tools remain unsupported in Chat Completions and Anthropic.
    {
        oxa::ir::Request req;
        req.model = "m";
        req.tools = std::vector<oxa::ir::Tool>{};
        oxa::ir::Tool tool; tool.type = "apply_patch"; tool.name = "apply_patch";
        req.tools->push_back(tool);
        req.tool_choice = oxa::ir::ToolChoice{std::string(oxa::ir::TOOL_CHOICE_TOOL), "apply_patch", "apply_patch"};
        req.params = oxa::ir::Params{}; req.params->max_tokens = 32;
        req.messages.push_back({"user", {oxa::ir::TextBlock{"hello"}}});
        auto cc_req = oxa::openai::chatcompletions::encode_request(req);
        auto ant_req = oxa::anthropic::messages::encode_request(req);
        CHECK(cc_req.ok() && ant_req.ok());
        if (cc_req.ok()) CHECK(cc_req->losses.size() == 2);
        if (ant_req.ok()) CHECK(ant_req->losses.size() == 2);

        oxa::ir::Response response;
        response.id = "r"; response.model = "m"; response.stop_reason = std::string(oxa::ir::STOP_TOOL_USE);
        response.content.push_back(oxa::ir::ApplyPatchToolUseBlock{"p", "in_progress", oxa::ir::CreateFileOperation{"a.txt", ""}});
        auto cc_resp = oxa::openai::chatcompletions::encode_response(response);
        auto ant_resp = oxa::anthropic::messages::encode_response(response);
        CHECK(cc_resp.ok() && ant_resp.ok());
        if (cc_resp.ok()) {
            CHECK(cc_resp->losses.size() == 2);
            CHECK(cc_resp->value.find("choices")->as_array()[0].find("finish_reason")->as_string() == "stop");
        }
        if (ant_resp.ok()) {
            CHECK(ant_resp->losses.size() == 2);
            CHECK(ant_resp->value.find("stop_reason")->as_string() == "end_turn");
        }
    }

    // Declared function tool not promoted to custom tool in Anthropic decode
    {
        auto wire = oxa::json::parse(R"({
            "model": "claude-3-5-sonnet-20241022",
            "max_tokens": 1024,
            "tools": [
                {
                    "name": "echo",
                    "input_schema": {
                        "type": "object",
                        "properties": {"input": {"type": "string"}, "extra": {"type": "string"}},
                        "required": ["input"]
                    }
                }
            ],
            "messages": [
                {"role": "user", "content": "hi"},
                {
                    "role": "assistant",
                    "content": [
                        {"type": "tool_use", "id": "call_1", "name": "echo", "input": {"input": "hello"}}
                    ]
                },
                {
                    "role": "user",
                    "content": [{"type": "tool_result", "tool_use_id": "call_1", "content": "ok"}]
                }
            ]
        })");
        CHECK(wire.ok());
        auto decoded = oxa::anthropic::messages::decode_request(*wire);
        CHECK(decoded.ok());
        CHECK(decoded->losses.empty());
        CHECK(decoded->value.tools.has_value() && (*decoded->value.tools)[0].type == "function");
        CHECK(std::holds_alternative<oxa::ir::ToolUseBlock>(decoded->value.messages[1].content[0]));
        CHECK(std::holds_alternative<oxa::ir::ToolResultBlock>(decoded->value.messages[2].content[0]));
    }

    // Custom tool with grammar format produces unsupported-semantic loss on Anthropic encode
    {
        oxa::ir::Request req;
        req.model = "claude-3-5-sonnet-20241022";
        req.messages.push_back({"user", {oxa::ir::TextBlock{"hi"}}});
        oxa::ir::Tool tool;
        tool.type = "custom";
        tool.name = "calc";
        auto fmt = oxa::json::parse(R"({"type":"grammar","syntax":"regex","definition":"[0-9]+"})");
        CHECK(fmt.ok());
        tool.format = *fmt;
        req.tools = std::vector<oxa::ir::Tool>{tool};
        req.params = oxa::ir::Params{};
        req.params->max_tokens = 1024;
        auto encoded = oxa::anthropic::messages::encode_request(req);
        CHECK(encoded.ok());
        bool found = false;
        for (const auto& l : encoded->losses) {
            if (l.path == "tools[0].format" && l.reason == oxa::ir::LOSS_UNSUPPORTED_SEMANTIC) {
                found = true;
                break;
            }
        }
        CHECK(found);
    }

    // CustomToolResultBlock content array encodes as array and round-trips with ImageBlock
    {
        oxa::ir::Request req;
        req.model = "m";
        req.params = oxa::ir::Params{};
        req.params->max_tokens = 1024;
        req.messages.push_back({"user", {oxa::ir::TextBlock{"hi"}}});
        req.messages.push_back({"assistant", {oxa::ir::CustomToolUseBlock{"c", "exec", "cmd"}}});
        std::vector<oxa::ir::BlockHolder> output{
            {oxa::ir::TextBlock{"line 1"}},
            {oxa::ir::ImageBlock{std::nullopt, std::nullopt, std::string("https://example.com/img.png")}}
        };
        req.messages.push_back({"user", {oxa::ir::CustomToolResultBlock{"c", output}}});
        auto cc_enc = oxa::openai::chatcompletions::encode_request(req);
        CHECK(cc_enc.ok() && cc_enc->losses.empty());
        const auto* tool_msg = &cc_enc->value.find("messages")->as_array()[2];
        CHECK(tool_msg->find("content")->is_array());
        CHECK(tool_msg->find("content")->as_array().size() == 2);
        auto cc_dec = oxa::openai::chatcompletions::decode_request(cc_enc->value);
        CHECK(cc_dec.ok() && cc_dec->losses.empty());
        const auto& dec_block = cc_dec->value.messages[2].content[0];
        const auto* ctr = std::get_if<oxa::ir::CustomToolResultBlock>(&dec_block);
        CHECK(ctr != nullptr);
        CHECK(std::holds_alternative<std::vector<oxa::ir::BlockHolder>>(ctr->output));
        CHECK(std::get<std::vector<oxa::ir::BlockHolder>>(ctr->output).size() == 2);

        auto ant_enc = oxa::anthropic::messages::encode_request(req);
        CHECK(ant_enc.ok() && ant_enc->losses.empty());
        const auto* ant_content = ant_enc->value.find("messages")->as_array()[2].find("content")->as_array()[0].find("content");
        CHECK(ant_content && ant_content->is_array());
        CHECK(ant_content->as_array().size() == 2);
    }

    // Chat Completions preserves missing format and reports unknown format
    {
        auto wire_missing = oxa::json::parse(R"({
            "model": "m",
            "messages": [{"role": "user", "content": "hi"}],
            "tools": [{"type": "custom", "custom": {"name": "c"}}]
        })");
        CHECK(wire_missing.ok());
        auto dec_missing = oxa::openai::chatcompletions::decode_request(*wire_missing);
        CHECK(dec_missing.ok() && dec_missing->losses.empty());
        CHECK(!(*dec_missing->value.tools)[0].format.has_value());

        auto wire_unknown = oxa::json::parse(R"({
            "model": "m",
            "messages": [{"role": "user", "content": "hi"}],
            "tools": [{"type": "custom", "custom": {"name": "c", "format": {"type": "unknown_fmt"}}}]
        })");
        CHECK(wire_unknown.ok());
        auto dec_unknown = oxa::openai::chatcompletions::decode_request(*wire_unknown);
        CHECK(dec_unknown.ok());
        CHECK(dec_unknown->losses.size() == 1);
        CHECK(dec_unknown->losses[0].reason == oxa::ir::LOSS_UNSUPPORTED_SEMANTIC);
        CHECK(!(*dec_unknown->value.tools)[0].format.has_value());
    }

    std::puts("test_vectors: all nonstream vectors passed");
    return 0;
}
