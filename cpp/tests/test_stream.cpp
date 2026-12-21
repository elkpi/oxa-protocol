#include "oxa/anthropic/messages.hpp"
#include "oxa/google/gemini.hpp"
#include "oxa/google/interactions.hpp"
#include "oxa/openai/chatcompletions.hpp"

#include <algorithm>
#include <cstdio>
#include <cstdlib>
#include <filesystem>
#include <fstream>
#include <iterator>
#include <limits>
#include <string>
#include <vector>
#include "oxa/openai/responses.hpp"
#include "oxa/vectest.hpp"
#include "test_util.hpp"
#include "vector_count.hpp"

// Reads the input events of a shared stream vector so the ordered-loss
// regression tests exercise the same source document as the golden set.
static std::vector<oxa::json::Value> load_stream_vector_events(const std::string& name) {
    const auto root = oxa::vectest::find_repo_root();
    if (!root) {
        std::fprintf(stderr, "repository root not found\n");
        std::exit(1);
    }
    std::ifstream input(*root / "vectors" / "responses" / "stream" / (name + ".json"));
    if (!input) {
        std::fprintf(stderr, "cannot read stream vector %s\n", name.c_str());
        std::exit(1);
    }
    const std::string text((std::istreambuf_iterator<char>(input)),
                           std::istreambuf_iterator<char>());
    auto parsed = oxa::json::parse(text);
    if (!parsed.ok()) {
        std::fprintf(stderr, "cannot parse stream vector %s\n", name.c_str());
        std::exit(1);
    }
    const auto* events = parsed->find("input") != nullptr
                             ? parsed->find("input")->find("events")
                             : nullptr;
    if (events == nullptr || !events->is_array()) {
        std::fprintf(stderr, "stream vector %s has no input events\n", name.c_str());
        std::exit(1);
    }
    return events->as_array();
}

class ChatCompletionsStreamConverter : public oxa::vectest::StreamConverter {
public:
    std::string_view face() const override { return "chatcompletions"; }
    void set_vector_tags(const std::vector<std::string>& tags) const override {
        gemini_compat_ = std::find(tags.begin(), tags.end(), "gemini-compat-encode") != tags.end();
    }
    void reset_stream_vector() override {
        oxa::openai::chatcompletions::Options opts;
        opts.gemini_compat_output = gemini_compat_;
        decoder_ = oxa::openai::chatcompletions::StreamDecoder();
        encoder_ = oxa::openai::chatcompletions::StreamEncoder(opts);
    }
    oxa::StatusOr<std::vector<oxa::ir::Event>> decode_native_event(const oxa::json::Value& event) override {
        return decoder_.feed(event);
    }
    oxa::StatusOr<std::vector<oxa::ir::Event>> flush_decoder() override {
        return decoder_.flush();
    }
    std::vector<oxa::ir::Loss> decoder_losses() const override {
        return decoder_.losses();
    }
    oxa::StatusOr<oxa::Conversion<std::vector<oxa::json::Value>>> apply_ir_event(const oxa::ir::Event& event) override {
        return encoder_.apply(event);
    }

private:
    mutable bool gemini_compat_ = false;
    oxa::openai::chatcompletions::StreamDecoder decoder_;
    oxa::openai::chatcompletions::StreamEncoder encoder_;
};

class AnthropicStreamConverter : public oxa::vectest::StreamConverter {
public:
    std::string_view face() const override { return "anthropic"; }
    void reset_stream_vector() override {
        decoder_ = oxa::anthropic::messages::StreamDecoder();
        encoder_ = oxa::anthropic::messages::StreamEncoder();
    }
    oxa::StatusOr<std::vector<oxa::ir::Event>> decode_native_event(const oxa::json::Value& event) override {
        return decoder_.feed(event);
    }
    oxa::StatusOr<std::vector<oxa::ir::Event>> flush_decoder() override {
        return decoder_.flush();
    }
    std::vector<oxa::ir::Loss> decoder_losses() const override {
        return decoder_.losses();
    }
    oxa::StatusOr<oxa::Conversion<std::vector<oxa::json::Value>>> apply_ir_event(const oxa::ir::Event& event) override {
        return encoder_.apply(event);
    }

private:
    oxa::anthropic::messages::StreamDecoder decoder_;
    oxa::anthropic::messages::StreamEncoder encoder_;
};

class InteractionsStreamConverter : public oxa::vectest::StreamConverter {
public:
    std::string_view face() const override { return "interactions"; }
    void reset_stream_vector() override {
        decoder_ = oxa::google::interactions::StreamDecoder();
        encoder_ = oxa::google::interactions::StreamEncoder();
    }
    oxa::StatusOr<std::vector<oxa::ir::Event>> decode_native_event(const oxa::json::Value& event) override {
        return decoder_.feed(event);
    }
    oxa::StatusOr<std::vector<oxa::ir::Event>> flush_decoder() override { return decoder_.flush(); }
    std::vector<oxa::ir::Loss> decoder_losses() const override { return decoder_.losses(); }
    oxa::StatusOr<oxa::Conversion<std::vector<oxa::json::Value>>> apply_ir_event(const oxa::ir::Event& event) override {
        return encoder_.apply(event);
    }

private:
    oxa::google::interactions::StreamDecoder decoder_;
    oxa::google::interactions::StreamEncoder encoder_;
};

class GeminiStreamConverter : public oxa::vectest::StreamConverter {
public:
    std::string_view face() const override { return "gemini"; }
    void set_vector_tags(const std::vector<std::string>& tags) const override {
        citations_ = std::find(tags.begin(), tags.end(), "grounding-citations") != tags.end();
    }
    void reset_stream_vector() override {
        oxa::google::gemini::Options opts;
        opts.citations = citations_;
        decoder_ = oxa::google::gemini::StreamDecoder(opts);
        encoder_ = oxa::google::gemini::StreamEncoder();
    }
    oxa::StatusOr<std::vector<oxa::ir::Event>> decode_native_event(const oxa::json::Value& event) override {
        return decoder_.feed(event);
    }
    oxa::StatusOr<std::vector<oxa::ir::Event>> flush_decoder() override {
        return decoder_.flush();
    }
    std::vector<oxa::ir::Loss> decoder_losses() const override {
        return decoder_.losses();
    }
    oxa::StatusOr<oxa::Conversion<std::vector<oxa::json::Value>>> apply_ir_event(const oxa::ir::Event& event) override {
        return encoder_.apply(event);
    }

private:
    mutable bool citations_ = false;
    oxa::google::gemini::StreamDecoder decoder_;
    oxa::google::gemini::StreamEncoder encoder_;
};

class ResponsesStreamConverter : public oxa::vectest::StreamConverter {
public:
    std::string_view face() const override { return "responses"; }
    void reset_stream_vector() override {
        decoder_ = oxa::openai::responses::StreamDecoder();
        encoder_ = oxa::openai::responses::StreamEncoder();
    }
    oxa::StatusOr<std::vector<oxa::ir::Event>> decode_native_event(const oxa::json::Value& event) override {
        return decoder_.feed(event);
    }
    oxa::StatusOr<std::vector<oxa::ir::Event>> flush_decoder() override {
        return decoder_.flush();
    }
    std::vector<oxa::ir::Loss> decoder_losses() const override {
        return decoder_.losses();
    }
    oxa::StatusOr<oxa::Conversion<std::vector<oxa::json::Value>>> apply_ir_event(const oxa::ir::Event& event) override {
        return encoder_.apply(event);
    }

private:
    oxa::openai::responses::StreamDecoder decoder_;
    oxa::openai::responses::StreamEncoder encoder_;
};

static void test_part_signature_stream_lifecycle() {
    ChatCompletionsStreamConverter cc;
    AnthropicStreamConverter ant;
    ResponsesStreamConverter responses;
    for (oxa::vectest::StreamConverter* converter :
         std::vector<oxa::vectest::StreamConverter*>{&cc, &ant, &responses}) {
        converter->reset_stream_vector();
        CHECK(converter->apply_ir_event(oxa::ir::MessageStart{"m", "model"}).ok());
        CHECK(!converter->apply_ir_event(oxa::ir::ContentBlockDelta{0, oxa::ir::SignatureDelta{"sig"}}).ok());
        converter->reset_stream_vector();
        CHECK(converter->apply_ir_event(oxa::ir::MessageStart{"m", "model"}).ok());
        oxa::ir::TextBlock block{"text"};
        block.signature = "start-sig";
        auto opened = converter->apply_ir_event(oxa::ir::ContentBlockStart{0, block});
        CHECK(opened.ok());
        CHECK(opened->losses.size() == 1);
        CHECK(opened->losses[0].path == "events[1].block");
        CHECK(!converter->apply_ir_event(oxa::ir::ContentBlockDelta{1, oxa::ir::SignatureDelta{"sig"}}).ok());
        auto signed_delta = converter->apply_ir_event(oxa::ir::ContentBlockDelta{0, oxa::ir::SignatureDelta{"sig"}});
        CHECK(signed_delta.ok());
        CHECK(signed_delta->losses.empty());
        CHECK(!converter->apply_ir_event(oxa::ir::ContentBlockDelta{0, oxa::ir::SignatureDelta{"again"}}).ok());
        CHECK(!converter->apply_ir_event(oxa::ir::ContentBlockDelta{0, oxa::ir::TextDelta{"late"}}).ok());
    }
}

int main() {
    {
        oxa::google::gemini::StreamDecoder decoder;
        auto events = decoder.feed(std::string_view(R"json({"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"text":"","thoughtSignature":"sig"}]},"finishReason":"STOP"}]})json"));
        CHECK(events.ok());
        for (const auto& event : *events) CHECK(!std::holds_alternative<oxa::ir::ContentBlockStart>(event));
        CHECK(decoder.losses().size() == 1);
        CHECK(decoder.losses()[0].field == "thoughtSignature");
    }
    {
        oxa::google::gemini::StreamDecoder decoder;
        auto events = decoder.feed(std::string_view(R"json({"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"a","name":"f","partialArgs":[]}},{"functionCall":{"id":"b","name":"g","partialArgs":[]}}]},"finishReason":"STOP"}]})json"));
        CHECK(events.ok());
        CHECK(decoder.losses().size() == 2);
    }
    {
        oxa::google::gemini::StreamDecoder decoder;
        auto events = decoder.feed(std::string_view(R"json({"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"name":"f","args":{ "z" : 1e+02 }}}]},"finishReason":"STOP"}]})json"));
        CHECK(events.ok());
        oxa::google::gemini::StreamEncoder encoder;
        bool found = false;
        for (const auto& event : *events) {
            auto result = encoder.apply(event);
            CHECK(result.ok());
            for (const auto& chunk : result->value) {
                if (oxa::json::serialize(chunk).find(R"json("args":{ "z" : 1e+02 })json") != std::string::npos) found = true;
            }
        }
        CHECK(found);
    }
    {
        oxa::google::gemini::StreamDecoder d;
        auto first = d.feed(std::string_view(R"({"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"c","name":"f","partialArgs":[],"willContinue":true}}]}}]})"));
        CHECK(first.ok());
        auto second = d.feed(std::string_view(R"({"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"c","name":"f","args":{"x":1}}}]},"finishReason":"STOP"}]})"));
        CHECK(second.ok());
        for (const auto& e : *second) if (const auto* start = std::get_if<oxa::ir::ContentBlockStart>(&e)) CHECK(!std::holds_alternative<oxa::ir::ToolUseBlock>(start->block));
        CHECK(d.losses().size() == 1);
    }
    {
        oxa::google::gemini::StreamDecoder d;
        auto first = d.feed(std::string_view(R"({"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"name":"a","args":{}}}]}}]})"));
        CHECK(first.ok());
        auto second = d.feed(std::string_view(R"({"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"name":"b","args":{}}}]},"finishReason":"STOP"}]})"));
        CHECK(second.ok());
        std::vector<std::string> ids;
        for (const auto& e : *second) if (const auto* start = std::get_if<oxa::ir::ContentBlockStart>(&e)) if (const auto* call = std::get_if<oxa::ir::ToolUseBlock>(&start->block)) ids.push_back(call->id);
        CHECK(ids.size() == 2);
        CHECK(ids[0] != ids[1]);
    }
    {
        oxa::google::gemini::StreamDecoder d;
        CHECK(d.feed(std::string_view(R"({"responseId":"r","modelVersion":"first"})")).ok());
        CHECK(!d.feed(std::string_view(R"({"responseId":"r","modelVersion":"second"})")).ok());
    }
    test_part_signature_stream_lifecycle();
    // 1. Chat Completions stream
    {
        ChatCompletionsStreamConverter cc;
        auto r = oxa::vectest::run_stream(cc);
        CHECK_MSG(r.ok(), r.status().to_string());
        if (!r->failures.empty()) {
            for (const auto& f : r->failures) {
                std::fprintf(stderr, "STREAM FAIL (CC): %s: %s\n", f.vector_name.c_str(), f.message.c_str());
            }
        }
        CHECK(r->failures.empty());
        CHECK(r->executed == vector_file_count("chatcompletions", "stream"));
        std::printf("test_stream (chatcompletions): all %zu vectors passed\n", r->executed);
    }

    // 2. Anthropic stream
    {
        AnthropicStreamConverter ant;
        auto r = oxa::vectest::run_stream(ant);
        CHECK_MSG(r.ok(), r.status().to_string());
        if (!r->failures.empty()) {
            for (const auto& f : r->failures) {
                std::fprintf(stderr, "STREAM FAIL (Ant): %s: %s\n", f.vector_name.c_str(), f.message.c_str());
            }
        }
        CHECK(r->failures.empty());
        CHECK(r->executed == vector_file_count("anthropic", "stream"));
        std::printf("test_stream (anthropic): all %zu vectors passed\n", r->executed);
    }

    // 3. Responses stream
    {
        ResponsesStreamConverter resp;
        auto r = oxa::vectest::run_stream(resp);
        CHECK_MSG(r.ok(), r.status().to_string());
        if (!r->failures.empty()) {
            for (const auto& f : r->failures) {
                std::fprintf(stderr, "STREAM FAIL (Resp): %s: %s\n", f.vector_name.c_str(), f.message.c_str());
            }
        }
        CHECK(r->failures.empty());
        CHECK(r->executed == vector_file_count("responses", "stream"));
        std::printf("test_stream (responses): all %zu vectors passed\n", r->executed);
    }

    // 3b. Google Gemini stream
    {
        GeminiStreamConverter gemini;
        auto r = oxa::vectest::run_stream(gemini);
        CHECK_MSG(r.ok(), r.status().to_string());
        if (!r->failures.empty()) {
            for (const auto& f : r->failures) {
                std::fprintf(stderr, "STREAM FAIL (Gemini): %s: %s\n", f.vector_name.c_str(), f.message.c_str());
            }
        }
        CHECK(r->failures.empty());
        CHECK(r->executed == vector_file_count("gemini", "stream"));
    }

    {
        InteractionsStreamConverter interactions;
        auto r = oxa::vectest::run_stream(interactions);
        CHECK_MSG(r.ok(), r.status().to_string());
        if (!r->failures.empty()) {
            for (const auto& f : r->failures) {
                std::fprintf(stderr, "STREAM FAIL (Interactions): %s: %s\n", f.vector_name.c_str(), f.message.c_str());
            }
        }
        CHECK(r->failures.empty());
        CHECK(r->executed == vector_file_count("interactions", "stream"));
    }

    // 4. Cross stream lane: source native events -> IR -> target native events
    {
        auto run_pair = [&](oxa::vectest::StreamConverter& s,
                            oxa::vectest::StreamConverter& t,
                            std::size_t expected) {
            auto r = oxa::vectest::run_cross_stream(s, t);
            CHECK_MSG(r.ok(), r.status().to_string());
            if (!r->failures.empty()) {
                for (const auto& f : r->failures) {
                    std::fprintf(stderr, "CROSS STREAM FAIL: %s: %s\n", f.vector_name.c_str(), f.message.c_str());
                }
            }
            CHECK(r->failures.empty());
            CHECK(r->executed == expected);
        };

        // Pair counts across the twelve vectors: one multi-delta-text vector per
        // ordered pair, plus two focused Chat Completions -> Anthropic vectors
        // (interleaved tool-argument fragments, usage-only terminal).
        ChatCompletionsStreamConverter cc;
        AnthropicStreamConverter ant;
        ResponsesStreamConverter resp;
        run_pair(cc, ant, 2);
        run_pair(cc, cc, 1);
        run_pair(cc, resp, 1);
        run_pair(ant, cc, 1);
        run_pair(ant, ant, 1);
        run_pair(ant, resp, 1);
        run_pair(resp, cc, 4);
        run_pair(resp, ant, 4);
        run_pair(resp, resp, 1);
        {
            GeminiStreamConverter gemini_a;
            GeminiStreamConverter gemini_b;
            run_pair(cc, gemini_a, 3);
            run_pair(gemini_a, cc, 3);
            run_pair(resp, gemini_a, 5);
            run_pair(gemini_b, resp, 3);
            run_pair(ant, gemini_a, 3);
            run_pair(gemini_b, ant, 3);
        }
        {
            GeminiStreamConverter gemini;
            InteractionsStreamConverter interactions;
            run_pair(cc, interactions, 1);
            run_pair(interactions, cc, 1);
            run_pair(ant, interactions, 3);
            run_pair(interactions, ant, 1);
            run_pair(resp, interactions, 3);
            run_pair(interactions, resp, 1);
            run_pair(gemini, interactions, 2);
            run_pair(interactions, gemini, 4);
        }
        std::printf("test_stream (cross): all cross stream vectors passed\n");
    }

    // 5. Unit tests for stream decoder/encoder edge cases & grammar checks
    {
        // Anthropic StreamDecoder maps the M9 thinking/signature lifecycle.
        {
            oxa::anthropic::messages::StreamDecoder decoder;
            const char* chunks[] = {
                R"({"type":"message_start","message":{"id":"m","model":"claude","usage":{"input_tokens":1,"output_tokens":0}}})",
                R"({"type":"content_block_start","index":0,"content_block":{"type":"thinking"}})",
                R"({"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hmm"}})",
                R"({"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig"}})",
                R"({"type":"content_block_stop","index":0})",
                R"({"type":"content_block_start","index":1,"content_block":{"type":"text","text":"hello"}})",
                R"({"type":"content_block_stop","index":1})",
                R"({"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":1,"output_tokens":1}})",
                R"({"type":"message_stop"})"
            };
            std::vector<oxa::ir::Event> all_events;
            for (const char* text : chunks) {
                auto parsed = oxa::json::parse(text);
                CHECK(parsed.ok());
                auto evs = decoder.feed(*parsed);
                CHECK(evs.ok());
                all_events.insert(all_events.end(), evs->begin(), evs->end());
            }
            CHECK(decoder.losses().empty());
            CHECK(all_events.size() == 9);
            CHECK(std::holds_alternative<oxa::ir::ContentBlockStart>(all_events[1]));
            CHECK(std::holds_alternative<oxa::ir::ThinkingBlock>(
                std::get<oxa::ir::ContentBlockStart>(all_events[1]).block));
            CHECK(std::holds_alternative<oxa::ir::ThinkingDelta>(
                std::get<oxa::ir::ContentBlockDelta>(all_events[2]).delta));
            CHECK(std::holds_alternative<oxa::ir::SignatureDelta>(
                std::get<oxa::ir::ContentBlockDelta>(all_events[3]).delta));
            CHECK(std::get<oxa::ir::ContentBlockStart>(all_events[5]).index == 1);
        }

        // Anthropic StreamDecoder empty {} tool input fallback without fragments
        {
            oxa::anthropic::messages::StreamDecoder decoder;
            const char* chunks[] = {
                R"({"type":"message_start","message":{"id":"m","model":"claude","usage":{"input_tokens":1,"output_tokens":0}}})",
                R"({"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t1","name":"get_time","input":{}}})",
                R"({"type":"content_block_stop","index":0})",
                R"({"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"input_tokens":1,"output_tokens":1}})",
                R"({"type":"message_stop"})"
            };
            std::vector<oxa::ir::Event> all_events;
            for (const char* text : chunks) {
                auto parsed = oxa::json::parse(text);
                CHECK(parsed.ok());
                auto evs = decoder.feed(*parsed);
                CHECK(evs.ok());
                all_events.insert(all_events.end(), evs->begin(), evs->end());
            }
            bool found_tool = false;
            for (const auto& ev : all_events) {
                if (const auto* cbs = std::get_if<oxa::ir::ContentBlockStart>(&ev)) {
                    if (const auto* tu = std::get_if<oxa::ir::ToolUseBlock>(&cbs->block)) {
                        CHECK(tu->input == "{}");
                        found_tool = true;
                    }
                }
            }
            CHECK(found_tool);
        }

        // StreamEncoder grammar error rejection: delta before start
        {
            oxa::ir::ContentBlockDelta delta{0, oxa::ir::TextDelta{"x"}};
            oxa::openai::chatcompletions::StreamEncoder cc_enc;
            CHECK(!cc_enc.apply(delta).ok());

            oxa::anthropic::messages::StreamEncoder ant_enc;
            CHECK(!ant_enc.apply(delta).ok());

            oxa::openai::responses::StreamEncoder resp_enc;
            CHECK(!resp_enc.apply(delta).ok());
        }
    }

    // Responses custom input snapshots are opaque, optional, and never re-appended.
    {
        oxa::openai::responses::StreamDecoder decoder;
        CHECK(decoder.feed(R"({"type":"response.created","response":{"id":"r","model":"m"}})").ok());
        CHECK(decoder.feed(R"({"type":"response.output_item.added","output_index":0,"item":{"type":"custom_tool_call","id":"ctc_0","call_id":"c","name":"code_exec","input":""}})").ok());
        CHECK(!decoder.feed(R"({"type":"response.custom_tool_call_input.delta","item_id":"ctc_0","output_index":0})").ok());
        CHECK(!decoder.feed(R"({"type":"response.custom_tool_call_input.delta","item_id":"ctc_0","output_index":0,"delta":null})").ok());
        CHECK(decoder.feed(R"({"type":"response.custom_tool_call_input.delta","item_id":"ctc_0","output_index":0,"delta":"raw"})").ok());
        CHECK(decoder.feed(R"({"type":"response.custom_tool_call_input.done","item_id":"ctc_0","output_index":0,"input":"raw"})").ok());
        CHECK(decoder.feed(R"({"type":"response.custom_tool_call_input.done","item_id":"ctc_0","output_index":0,"input":"raw"})").ok());
        CHECK(decoder.feed(R"({"type":"response.output_item.done","output_index":0,"item":{"type":"custom_tool_call","id":"ctc_0","call_id":"c","name":"code_exec","input":"raw"}})").ok());
        CHECK(!decoder.feed(R"({"type":"response.output_item.done","output_index":0,"item":{"type":"custom_tool_call","id":"ctc_0","call_id":"c","name":"code_exec","input":"raw"}})").ok());
        auto terminal = decoder.feed(R"({"type":"response.completed","response":{"id":"r","model":"m","status":"completed","output":[]}})");
        CHECK(terminal.ok());
        CHECK(decoder.flush().ok());

        oxa::openai::responses::StreamDecoder mismatch;
        CHECK(mismatch.feed(R"({"type":"response.created","response":{"id":"r","model":"m"}})").ok());
        CHECK(mismatch.feed(R"({"type":"response.output_item.added","output_index":0,"item":{"type":"custom_tool_call","id":"ctc_0","call_id":"c","name":"x","input":""}})").ok());
        CHECK(mismatch.feed(R"({"type":"response.custom_tool_call_input.delta","item_id":"ctc_0","output_index":0,"delta":"a"})").ok());
        CHECK(mismatch.feed(R"({"type":"response.custom_tool_call_input.done","item_id":"ctc_0","output_index":0,"input":"b"})").ok());
        CHECK(!mismatch.feed(R"({"type":"response.output_item.done","output_index":0,"item":{"type":"custom_tool_call","id":"ctc_0","call_id":"c","name":"x","input":"b"}})").ok());

        oxa::openai::responses::StreamDecoder conflict;
        CHECK(conflict.feed(R"({"type":"response.created","response":{"id":"r","model":"m"}})").ok());
        CHECK(conflict.feed(R"({"type":"response.output_item.added","output_index":0,"item":{"type":"custom_tool_call","id":"ctc_0","call_id":"c","name":"x","input":""}})").ok());
        CHECK(conflict.feed(R"({"type":"response.custom_tool_call_input.done","item_id":"ctc_0","output_index":0,"input":"a"})").ok());
        CHECK(!conflict.feed(R"({"type":"response.custom_tool_call_input.done","item_id":"ctc_0","output_index":0,"input":"b"})").ok());

        oxa::openai::responses::StreamDecoder missing;
        CHECK(missing.feed(R"({"type":"response.created","response":{"id":"r","model":"m"}})").ok());
        CHECK(!missing.feed(R"({"type":"response.output_item.added","output_index":0,"item":{"type":"custom_tool_call","id":"ctc_0","call_id":"c","name":"x"}})").ok());
    }

    // Unsupported target stream encoders absorb apply_patch blocks and degrade stop only when needed.
    {
        const oxa::ir::MessageStart start{"r", "m"};
        const oxa::ir::ContentBlockStart patch_start{0, oxa::ir::ApplyPatchToolUseBlock{"p", "in_progress", oxa::ir::CreateFileOperation{"a.txt", ""}}};
        const oxa::ir::ContentBlockStop patch_stop{0};
        const oxa::ir::MessageDelta stop{std::string(oxa::ir::STOP_TOOL_USE), std::nullopt, {1, 1}};
        oxa::openai::chatcompletions::StreamEncoder cc;
        CHECK(cc.apply(start).ok());
        auto cc_start = cc.apply(patch_start);
        CHECK(cc_start.ok() && cc_start->losses.size() == 1 && cc_start->value.empty());
        CHECK(cc.apply(patch_stop).ok());
        auto cc_terminal = cc.apply(stop);
        CHECK(cc_terminal.ok() && cc_terminal->losses.size() == 1);
        if (cc_terminal.ok()) CHECK(cc_terminal->value.back().find("choices")->as_array()[0].find("finish_reason")->as_string() == "stop");
        CHECK(cc.apply(oxa::ir::MessageDone{}).ok());

        oxa::anthropic::messages::StreamEncoder ant;
        CHECK(ant.apply(start).ok());
        auto ant_start = ant.apply(patch_start);
        CHECK(ant_start.ok() && ant_start->losses.size() == 1 && ant_start->value.empty());
        CHECK(ant.apply(patch_stop).ok());
        auto ant_terminal = ant.apply(stop);
        CHECK(ant_terminal.ok() && ant_terminal->losses.size() == 1);
        if (ant_terminal.ok()) CHECK(ant_terminal->value[0].find("delta")->find("stop_reason")->as_string() == "end_turn");
        CHECK(ant.apply(oxa::ir::MessageDone{}).ok());

        // Dropped apply_patch blocks do not consume target-native call/block indexes.
        oxa::openai::chatcompletions::StreamEncoder compact_cc;
        CHECK(compact_cc.apply(start).ok());
        CHECK(compact_cc.apply(patch_start).ok()); CHECK(compact_cc.apply(patch_stop).ok());
        CHECK(compact_cc.apply(oxa::ir::ContentBlockStart{1, oxa::ir::ToolUseBlock{"f", "clock", "{}"}}).ok());
        CHECK(compact_cc.apply(oxa::ir::ContentBlockDelta{1, oxa::ir::InputJsonDelta{"{}"}}).ok());
        CHECK(compact_cc.apply(oxa::ir::ContentBlockStop{1}).ok());
        auto compact_cc_stop = compact_cc.apply(stop);
        CHECK(compact_cc_stop.ok());
        if (compact_cc_stop.ok()) {
            const auto* choices = compact_cc_stop->value[0].find("choices");
            const auto* calls = choices->as_array()[0].find("delta")->find("tool_calls");
            CHECK(calls && calls->as_array()[0].find("index")->as_int() == 0);
        }

        oxa::anthropic::messages::StreamEncoder compact_ant;
        CHECK(compact_ant.apply(start).ok());
        CHECK(compact_ant.apply(patch_start).ok()); CHECK(compact_ant.apply(patch_stop).ok());
        auto native_start = compact_ant.apply(oxa::ir::ContentBlockStart{1, oxa::ir::ToolUseBlock{"f", "clock", "{}"}});
        CHECK(native_start.ok());
        if (native_start.ok()) CHECK(native_start->value[0].find("index")->as_int() == 0);
        CHECK(compact_ant.apply(oxa::ir::ContentBlockDelta{1, oxa::ir::InputJsonDelta{"{}"}}).ok());
        CHECK(compact_ant.apply(oxa::ir::ContentBlockStop{1}).ok());
    }

    // Supported target stream encoders emit custom tool calls without loss.
    {
        const oxa::ir::MessageStart start{"r", "m"};
        const oxa::ir::ContentBlockStart custom_start{0, oxa::ir::CustomToolUseBlock{"c", "code_exec", "raw"}};
        const oxa::ir::ContentBlockDelta custom_delta{0, oxa::ir::CustomToolInputDelta{"raw"}};
        const oxa::ir::ContentBlockStop custom_stop{0};
        const oxa::ir::MessageDelta stop{std::string(oxa::ir::STOP_TOOL_USE), std::nullopt, {1, 1}};

        oxa::openai::chatcompletions::StreamEncoder cc;
        CHECK(cc.apply(start).ok());
        auto cc_start = cc.apply(custom_start);
        CHECK(cc_start.ok() && cc_start->losses.empty());
        auto cc_delta = cc.apply(custom_delta);
        CHECK(cc_delta.ok() && cc_delta->losses.empty());
        CHECK(cc.apply(custom_stop).ok());
        auto cc_stop = cc.apply(stop);
        CHECK(cc_stop.ok() && cc_stop->losses.empty());
        if (cc_stop.ok()) {
            CHECK(cc_stop->value.back().find("choices")->as_array()[0].find("finish_reason")->as_string() == "tool_calls");
        }

        oxa::anthropic::messages::StreamEncoder ant;
        CHECK(ant.apply(start).ok());
        auto ant_start = ant.apply(custom_start);
        CHECK(ant_start.ok() && ant_start->losses.empty());
        auto ant_delta = ant.apply(custom_delta);
        CHECK(ant_delta.ok() && ant_delta->losses.empty());
        CHECK(ant.apply(custom_stop).ok());
        auto ant_stop = ant.apply(stop);
        CHECK(ant_stop.ok() && ant_stop->losses.empty());
        if (ant_stop.ok()) {
            CHECK(ant_stop->value[0].find("delta")->find("stop_reason")->as_string() == "tool_use");
        }
    }

    // Anthropic multi-fragment streaming produces valid concatenated JSON object
    {
        oxa::anthropic::messages::StreamEncoder encoder;
        std::vector<oxa::ir::Event> evs{
            oxa::ir::MessageStart{"r", "m"},
            oxa::ir::ContentBlockStart{0, oxa::ir::CustomToolUseBlock{"c", "exec", "ab"}},
            oxa::ir::ContentBlockDelta{0, oxa::ir::CustomToolInputDelta{"a"}},
            oxa::ir::ContentBlockDelta{0, oxa::ir::CustomToolInputDelta{"b"}},
            oxa::ir::ContentBlockStop{0},
            oxa::ir::MessageDelta{"tool_use", std::nullopt, {1, 1}},
            oxa::ir::MessageDone{}
        };
        std::string joined;
        for (const auto& ev : evs) {
            auto chunks = encoder.apply(ev);
            CHECK(chunks.ok());
            for (const auto& ch : chunks->value) {
                if (const auto* delta = ch.find("delta")) {
                    if (const auto* pj = delta->find("partial_json")) {
                        joined += pj->as_string();
                    }
                }
            }
        }
        auto parsed = oxa::json::parse(joined);
        CHECK(parsed.ok());
        CHECK(parsed->find("input")->as_string() == "ab");
    }

    // Dropped block followed by custom block with no delta uses compact index
    {
        oxa::anthropic::messages::StreamEncoder encoder;
        oxa::anthropic::messages::StreamDecoder decoder;
        std::vector<oxa::ir::Event> evs{
            oxa::ir::MessageStart{"r", "m"},
            oxa::ir::ContentBlockStart{0, oxa::ir::ApplyPatchToolUseBlock{"p", "in_progress", oxa::ir::CreateFileOperation{"a", ""}}},
            oxa::ir::ContentBlockStop{0},
            oxa::ir::ContentBlockStart{1, oxa::ir::CustomToolUseBlock{"c", "exec", "hello"}},
            oxa::ir::ContentBlockStop{1},
            oxa::ir::MessageDelta{"tool_use", std::nullopt, {1, 1}},
            oxa::ir::MessageDone{}
        };
        for (const auto& ev : evs) {
            auto chunks = encoder.apply(ev);
            CHECK(chunks.ok());
            for (const auto& chunk : chunks->value) {
                auto decoded = decoder.feed(chunk);
                CHECK_MSG(decoded.ok(), decoded.status().to_string());
            }
        }
    }

    // Terminal status losses are rooted at the event's response member.
    {
        oxa::openai::responses::StreamDecoder decoder;
        CHECK(decoder.feed(std::string_view(R"json({"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}})json")).ok());
        CHECK(decoder.feed(std::string_view(R"json({"type":"response.failed","sequence_number":1,"response":{"id":"r","object":"response","status":"failed","model":"m","error":{"code":"server_error","message":"boom"},"service_tier":"default","output":[]},"vendor_extra":null})json")).ok());
        const auto& losses = decoder.losses();
        CHECK(losses.size() == 3);
        if (losses.size() == 3) {
            CHECK(losses[0].path == "response.error");
            CHECK(losses[0].reason == oxa::ir::LOSS_UNSUPPORTED_SEMANTIC);
            CHECK(losses[1].path == "response.service_tier");
            CHECK(losses[2].path == "vendor_extra");
        }
    }

    // A derived total outside int64 is a structural error on both entrypoints.
    {
        oxa::ir::Response resp;
        resp.model = "m";
        resp.stop_reason = oxa::ir::STOP_END_TURN;
        resp.usage.input_tokens = std::numeric_limits<std::int64_t>::max();
        resp.usage.output_tokens = 1;
        CHECK(!oxa::openai::responses::encode_response(resp).ok());

        oxa::openai::responses::StreamEncoder encoder;
        oxa::openai::responses::StreamDecoder decoder;
        const auto apply = [&](const oxa::ir::Event& event) {
            auto chunks = encoder.apply(event);
            CHECK_MSG(chunks.ok(), chunks.status().to_string());
            for (const auto& chunk : chunks->value) {
                CHECK_MSG(decoder.feed(chunk).ok(), "downstream decode");
            }
            return chunks->value;
        };
        apply(oxa::ir::MessageStart{"r", "m"});
        apply(oxa::ir::ContentBlockStart{0, oxa::ir::TextBlock{"ok"}});
        // A terminal event submitted while a block is still open is a grammar
        // rejection; it must roll the loss ordinal back as well (spec/20 §2.2).
        CHECK(!encoder.apply(oxa::ir::MessageDelta{"end_turn", std::nullopt, {1, 1}}).ok());
        apply(oxa::ir::ContentBlockStop{0});
        CHECK(!encoder.apply(oxa::ir::MessageDelta{"end_turn", std::nullopt,
                                                   {std::numeric_limits<std::int64_t>::max(), 1}}).ok());
        CHECK(!encoder.apply(oxa::ir::MessageDelta{"other", std::nullopt, {1, 1}}).ok());
        {
            oxa::ir::Usage negative{1, 1};
            negative.input_tokens_details = oxa::ir::InputTokensDetails{-1};
            CHECK(!encoder.apply(oxa::ir::MessageDelta{"end_turn", std::nullopt, negative}).ok());
        }
        // A rejected event must not advance the loss ordinal (spec/20 §2.2).
        oxa::ir::TextBlock signed_block{"more"};
        signed_block.signature = "sig";
        auto signed_start = encoder.apply(oxa::ir::ContentBlockStart{1, signed_block});
        CHECK(signed_start.ok());
        CHECK(signed_start->losses.size() == 1);
        if (signed_start->losses.size() == 1) {
            CHECK(signed_start->losses[0].path == "events[3].block");
        }
        for (const auto& chunk : signed_start->value) {
            CHECK_MSG(decoder.feed(chunk).ok(), "downstream decode");
        }
        auto signed_stop = encoder.apply(oxa::ir::ContentBlockStop{1});
        CHECK(signed_stop.ok());
        for (const auto& chunk : signed_stop->value) {
            CHECK_MSG(decoder.feed(chunk).ok(), "downstream decode");
        }
        // The rejected event leaves the active item open, so the retry closes
        // it instead of dropping response.output_item.done (spec/20 §2.2).
        auto chunks = apply(oxa::ir::MessageDelta{"end_turn", std::nullopt, {1, 1}});
        CHECK(chunks.size() == 2);
        if (chunks.size() == 2) {
            CHECK(chunks[0].find("type")->as_string() == "response.output_item.done");
            CHECK(chunks[1].find("type")->as_string() == "response.completed");
            const auto* response = chunks[1].find("response");
            CHECK(response != nullptr && response->is_object());
            if (response != nullptr && response->is_object()) {
                const auto* output = response->find("output");
                CHECK(output != nullptr && output->is_array());
                if (output != nullptr && output->is_array()) {
                    CHECK(output->as_array().size() == 1);
                }
            }
        }
        CHECK(decoder.flush().ok());
    }

    // A streamed unsupported part anchors its semantic loss at the part's
    // source position; a literal root key that spells the logical path cannot
    // steal it (spec/02 §4.1 rule 6).
    {
        oxa::openai::responses::StreamDecoder decoder;
        CHECK(decoder.feed(std::string_view(R"json({"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}})json")).ok());
        CHECK(decoder.feed(std::string_view(R"json({"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[]}})json")).ok());
        CHECK(decoder.feed(std::string_view(R"json({"type":"response.content_part.added","sequence_number":2,"output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"output_image"},"vendor_extra":null,"output[0].content[0]":null})json")).ok());
        const auto& losses = decoder.losses();
        CHECK(losses.size() == 3);
        if (losses.size() == 3) {
            CHECK(losses[0].path == "output[0].content[0]");
            CHECK(losses[0].reason == oxa::ir::LOSS_UNSUPPORTED_SEMANTIC);
            CHECK(losses[1].path == "vendor_extra");
            CHECK(losses[2].path == "output[0].content[0]");
            CHECK(losses[2].reason == oxa::ir::LOSS_UNMAPPED_FIELD);
        }
    }

    // A skipped part's whole-block loss absorbs unmodeled fields inside that
    // part across its added/done and item snapshot events; a root extension
    // keeps its own loss (spec/02 §4, spec/20 N-S-3).
    {
        oxa::openai::responses::StreamDecoder decoder;
        CHECK(decoder.feed(std::string_view(R"json({"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}})json")).ok());
        CHECK(decoder.feed(std::string_view(R"json({"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[]}})json")).ok());
        CHECK(decoder.feed(std::string_view(R"json({"type":"response.content_part.added","sequence_number":2,"output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"refusal","refusal":"no","vendor_detail":null},"vendor_added":null})json")).ok());
        CHECK(decoder.feed(std::string_view(R"json({"type":"response.content_part.done","sequence_number":3,"output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"refusal","refusal":"no","vendor_done":null}})json")).ok());
        CHECK(decoder.feed(std::string_view(R"json({"type":"response.output_item.done","sequence_number":4,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"refusal","refusal":"no","vendor_detail":null}]}})json")).ok());
        const auto& losses = decoder.losses();
        CHECK(losses.size() == 2);
        if (losses.size() == 2) {
            CHECK(losses[0].path == "output[0].content[0]");
            CHECK(losses[0].reason == oxa::ir::LOSS_UNSUPPORTED_SEMANTIC);
            CHECK(losses[1].path == "vendor_added");
            CHECK(losses[1].reason == oxa::ir::LOSS_UNMAPPED_FIELD);
        }
    }

    // A skipped unit absorbs only its own payload: two skipped parts do not
    // hide each other's snapshot members, a later supported part is audited
    // again, an event-level extension keeps its loss, and the terminal
    // snapshot does not repeat a skipped unit's members (spec/02 §4,
    // spec/20 N-S-3).
    {
        oxa::openai::responses::StreamDecoder decoder;
        for (const auto& event : load_stream_vector_events("skipped-unit-absorption-to-ir")) {
            CHECK(decoder.feed(event).ok());
        }
        const auto& losses = decoder.losses();
        CHECK(losses.size() == 7);
        if (losses.size() == 7) {
            CHECK(losses[0].path == "output[0].content[0]");
            CHECK(losses[0].reason == oxa::ir::LOSS_UNSUPPORTED_SEMANTIC);
            CHECK(losses[1].path == "vendor_event");
            CHECK(losses[1].reason == oxa::ir::LOSS_UNMAPPED_FIELD);
            CHECK(losses[2].path == "output[0].content[1]");
            CHECK(losses[2].reason == oxa::ir::LOSS_UNSUPPORTED_SEMANTIC);
            CHECK(losses[3].path == "part.vendor_added");
            CHECK(losses[4].path == "part.vendor_done");
            CHECK(losses[5].path == "item.content[2].vendor_out");
            CHECK(losses[6].path == "response.output[0].content[2].vendor_term_out");
        }
    }

    // A skipped item keeps its snapshot absorbed but not an extension on the
    // event root.
    {
        oxa::openai::responses::StreamDecoder decoder;
        CHECK(decoder.feed(std::string_view(R"json({"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}})json")).ok());
        CHECK(decoder.feed(std::string_view(R"json({"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"function_call_output","id":"out_1","call_id":"c","output":"done","vendor_item":null}})json")).ok());
        CHECK(decoder.feed(std::string_view(R"json({"type":"response.output_item.done","sequence_number":2,"output_index":0,"item":{"type":"function_call_output","id":"out_1","call_id":"c","output":"done","vendor_snap":null},"vendor_event":null})json")).ok());
        const auto& losses = decoder.losses();
        CHECK(losses.size() == 2);
        if (losses.size() == 2) {
            CHECK(losses[0].path == "output[0]");
            CHECK(losses[0].reason == oxa::ir::LOSS_UNSUPPORTED_SEMANTIC);
            CHECK(losses[1].path == "vendor_event");
            CHECK(losses[1].reason == oxa::ir::LOSS_UNMAPPED_FIELD);
        }
    }


    // The terminal snapshot is matched by item id and type, not array
    // position: omitting the skipped first item must not absorb the message
    // that shifts into its place.
    {
        oxa::openai::responses::StreamDecoder decoder;
        for (const std::string_view raw : {
            R"json({"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}})json",
            R"json({"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"function_call_output","id":"out_1","call_id":"c","output":"done"}})json",
            R"json({"type":"response.output_item.done","sequence_number":2,"output_index":0,"item":{"type":"function_call_output","id":"out_1","call_id":"c","output":"done"}})json",
            R"json({"type":"response.output_item.added","sequence_number":3,"output_index":1,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[]}})json",
            R"json({"type":"response.content_part.added","sequence_number":4,"output_index":1,"item_id":"msg_1","content_index":0,"part":{"type":"output_text","text":""}})json",
            R"json({"type":"response.output_text.delta","sequence_number":5,"output_index":1,"item_id":"msg_1","content_index":0,"delta":"ok"})json",
            R"json({"type":"response.output_text.done","sequence_number":6,"output_index":1,"item_id":"msg_1","content_index":0,"text":"ok"})json",
            R"json({"type":"response.content_part.done","sequence_number":7,"output_index":1,"item_id":"msg_1","content_index":0,"part":{"type":"output_text","text":"ok"}})json",
            R"json({"type":"response.output_item.done","sequence_number":8,"output_index":1,"item":{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}})json",
            R"json({"type":"response.completed","sequence_number":9,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok","vendor_term":null}]}],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}})json",
        }) {
            CHECK(decoder.feed(raw).ok());
        }
        const auto& losses = decoder.losses();
        CHECK(losses.size() == 2);
        if (losses.size() == 2) {
            CHECK(losses[0].path == "output[0]");
            CHECK(losses[0].reason == oxa::ir::LOSS_UNSUPPORTED_SEMANTIC);
            CHECK(losses[1].path == "response.output[0].content[0].vendor_term");
            CHECK(losses[1].reason == oxa::ir::LOSS_UNMAPPED_FIELD);
        }
    }

    // A snapshot part that no longer matches the dropped part's native type
    // is not inside the dropped unit.
    {
        oxa::openai::responses::StreamDecoder decoder;
        for (const std::string_view raw : {
            R"json({"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}})json",
            R"json({"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[]}})json",
            R"json({"type":"response.content_part.added","sequence_number":2,"output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"refusal","refusal":"a","vendor_a":null}})json",
            R"json({"type":"response.content_part.done","sequence_number":3,"output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"refusal","refusal":"a"}})json",
            R"json({"type":"response.content_part.added","sequence_number":4,"output_index":0,"item_id":"msg_1","content_index":1,"part":{"type":"output_text","text":""}})json",
            R"json({"type":"response.output_text.delta","sequence_number":5,"output_index":0,"item_id":"msg_1","content_index":1,"delta":"ok"})json",
            R"json({"type":"response.output_text.done","sequence_number":6,"output_index":0,"item_id":"msg_1","content_index":1,"text":"ok"})json",
            R"json({"type":"response.content_part.done","sequence_number":7,"output_index":0,"item_id":"msg_1","content_index":1,"part":{"type":"output_text","text":"ok"}})json",
            R"json({"type":"response.output_item.done","sequence_number":8,"output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"replaced","vendor_snap":null},{"type":"output_text","text":"ok"}]}})json",
            R"json({"type":"response.completed","sequence_number":9,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}})json",
        }) {
            CHECK(decoder.feed(raw).ok());
        }
        const auto& losses = decoder.losses();
        CHECK(losses.size() == 2);
        if (losses.size() == 2) {
            CHECK(losses[0].path == "output[0].content[0]");
            CHECK(losses[0].reason == oxa::ir::LOSS_UNSUPPORTED_SEMANTIC);
            CHECK(losses[1].path == "item.content[0].vendor_snap");
            CHECK(losses[1].reason == oxa::ir::LOSS_UNMAPPED_FIELD);
        }
    }

    // A skipped reasoning summary part keeps its `summary[i]` path and is
    // anchored at the event's `part` member; it does not add an empty-summary
    // item loss on top.
    {
        oxa::openai::responses::StreamDecoder decoder;
        for (const std::string_view raw : {
            R"json({"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}})json",
            R"json({"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"reasoning","id":"reason","summary":[]}})json",
            R"json({"type":"response.reasoning_summary_part.added","sequence_number":2,"output_index":0,"item_id":"reason","content_index":0,"part":{"type":"vendor_summary","text":"x"},"vendor_after_part":null})json",
            R"json({"type":"response.reasoning_summary_part.done","sequence_number":3,"output_index":0,"item_id":"reason","content_index":0,"part":{"type":"vendor_summary","text":"x"}})json",
            R"json({"type":"response.output_item.done","sequence_number":4,"output_index":0,"item":{"type":"reasoning","id":"reason","status":"completed","summary":[{"type":"vendor_summary","text":"x","vendor_snap":null}]}})json",
            R"json({"type":"response.completed","sequence_number":5,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}})json",
        }) {
            CHECK(decoder.feed(raw).ok());
        }
        const auto& losses = decoder.losses();
        CHECK(losses.size() == 2);
        if (losses.size() == 2) {
            CHECK(losses[0].path == "output[0].summary[0]");
            CHECK(losses[0].reason == oxa::ir::LOSS_UNSUPPORTED_SEMANTIC);
            CHECK(losses[1].path == "vendor_after_part");
            CHECK(losses[1].reason == oxa::ir::LOSS_UNMAPPED_FIELD);
        }
    }

    // An empty item id cannot identify a snapshot entry when another streamed
    // item has the same empty id and type: the message keeps its loss.
    {
        oxa::openai::responses::StreamDecoder decoder;
        for (const std::string_view raw : {
            R"json({"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}})json",
            R"json({"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"","role":"user","status":"in_progress","content":[]}})json",
            R"json({"type":"response.output_item.done","sequence_number":2,"output_index":0,"item":{"type":"message","id":"","role":"user","status":"completed","content":[]}})json",
            R"json({"type":"response.output_item.added","sequence_number":3,"output_index":1,"item":{"type":"message","id":"","role":"assistant","status":"in_progress","content":[]}})json",
            R"json({"type":"response.content_part.added","sequence_number":4,"output_index":1,"item_id":"","content_index":0,"part":{"type":"output_text","text":""}})json",
            R"json({"type":"response.output_text.delta","sequence_number":5,"output_index":1,"item_id":"","content_index":0,"delta":"ok"})json",
            R"json({"type":"response.output_text.done","sequence_number":6,"output_index":1,"item_id":"","content_index":0,"text":"ok"})json",
            R"json({"type":"response.content_part.done","sequence_number":7,"output_index":1,"item_id":"","content_index":0,"part":{"type":"output_text","text":"ok"}})json",
            R"json({"type":"response.output_item.done","sequence_number":8,"output_index":1,"item":{"type":"message","id":"","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}})json",
            R"json({"type":"response.completed","sequence_number":9,"response":{"id":"r","object":"response","status":"completed","model":"m","output":[{"type":"message","id":"","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok","vendor_term":null}]}],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}})json",
        }) {
            CHECK(decoder.feed(raw).ok());
        }
        const auto& losses = decoder.losses();
        CHECK(losses.size() == 2);
        if (losses.size() == 2) {
            CHECK(losses[0].path == "output[0]");
            CHECK(losses[0].reason == oxa::ir::LOSS_UNSUPPORTED_SEMANTIC);
            CHECK(losses[1].path == "response.output[0].content[0].vendor_term");
            CHECK(losses[1].reason == oxa::ir::LOSS_UNMAPPED_FIELD);
        }
    }

    // A literal key spelling the double-prefixed alias cannot steal the
    // terminal error loss position (spec/02 §4.1 rule 6).
    {
        oxa::openai::responses::StreamDecoder decoder;
        CHECK(decoder.feed(std::string_view(R"json({"type":"response.created","sequence_number":0,"response":{"id":"r","object":"response","status":"in_progress","model":"m","output":[]}})json")).ok());
        CHECK(decoder.feed(std::string_view(R"json({"type":"response.failed","sequence_number":1,"response":{"id":"r","object":"response","status":"failed","model":"m","error":{"code":"server_error","message":"boom"},"output":[]},"vendor_extra":null,"response.response.error":null})json")).ok());
        const auto& losses = decoder.losses();
        CHECK(losses.size() == 3);
        if (losses.size() == 3) {
            CHECK(losses[0].path == "response.error");
            CHECK(losses[0].reason == oxa::ir::LOSS_UNSUPPORTED_SEMANTIC);
            CHECK(losses[1].path == "vendor_extra");
            CHECK(losses[2].path == "response.response.error");
            CHECK(losses[2].reason == oxa::ir::LOSS_UNMAPPED_FIELD);
        }
    }

    std::puts("test_stream: all 55 stream vectors and 12 cross stream vectors passed");
    return 0;
}
