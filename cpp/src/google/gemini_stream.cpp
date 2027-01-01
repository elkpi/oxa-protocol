#include "oxa/google/gemini.hpp"
#include "gemini_candidate.hpp"
#include "gemini_citations.hpp"
#include "gemini_internal.hpp"

#include <map>
#include <optional>
#include <set>
#include <string>
#include <utility>
#include <variant>
#include <vector>

namespace oxa::google::gemini {
namespace {

ir::Loss make_loss(std::string path, std::string field, std::string reason, std::string detail) {
    return ir::Loss{std::move(path), std::move(field), std::move(reason), std::move(detail)};
}

const json::Value* member(const json::Value& object, std::string_view key) {
    return object.is_object() ? object.find(key) : nullptr;
}

std::string prefix_of(const Options& opts) {
    return opts.tool_id_prefix.empty() ? std::string(DEFAULT_TOOL_ID_PREFIX) : opts.tool_id_prefix;
}

bool is_filter_reason(std::string_view reason) {
    static const std::set<std::string_view> filters = {
        "SAFETY", "RECITATION", "LANGUAGE", "BLOCKLIST", "PROHIBITED_CONTENT",
        "SPII", "ESCALATION", "PUP_LIMITED_DISABLED"};
    return filters.count(reason) != 0 || reason.substr(0, 6) == "IMAGE_";
}

std::string dedupe_path(std::string_view path) {
    std::string out;
    for (std::size_t i = 0; i < path.size(); ++i) {
        if (path[i] == '[') {
            std::size_t end = path.find(']', i);
            if (end != std::string_view::npos) {
                bool digits = end > i + 1;
                for (std::size_t k = i + 1; k < end; ++k) {
                    if (path[k] < '0' || path[k] > '9') digits = false;
                }
                if (digits) {
                    out += "[]";
                    i = end;
                    continue;
                }
            }
        }
        out.push_back(path[i]);
    }
    return out;
}

bool is_synthetic_id(const Options& opts, const std::string& id) {
    const std::string prefix = prefix_of(opts);
    return id.size() > prefix.size() && id.substr(0, prefix.size()) == prefix;
}

std::string raw_text(const json::Value& value) {
    auto slice = value.raw_slice();
    if (!slice.empty()) return std::string(slice);
    return json::serialize(value);
}

}  // namespace

StreamDecoder::StreamDecoder(Options opts) : opts_(std::move(opts)) {
    if (opts_.signatures.bindings.has_value()) {
        collector_.emplace(std::string(ir::SIGNATURE_ORIGIN_GENERATE_CONTENT));
    }
}

std::vector<ir::SignatureBinding> StreamDecoder::signature_bindings() const {
    if (!collector_.has_value()) return {};
    return collector_->bindings();
}

StreamDecoder::Snapshot StreamDecoder::take_snapshot() const {
    Snapshot snap;
    snap.started = started_;
    snap.done = done_;
    snap.next_index = next_index_;
    snap.open_index = open_index_;
    snap.open_kind = open_kind_;
    snap.buffered_len = buffered_.size();
    snap.usage = usage_;
    snap.losses_len = losses_.size();
    snap.loss_seen_len = loss_seen_.size();
    snap.pending_metadata_len = pending_metadata_.size();
    snap.text_block_seen = text_block_seen_;
    snap.stream_text_len = stream_text_.size();
    return snap;
}

void StreamDecoder::restore(const Snapshot& snap) {
    started_ = snap.started;
    done_ = snap.done;
    next_index_ = snap.next_index;
    open_index_ = snap.open_index;
    open_kind_ = snap.open_kind;
    buffered_.resize(snap.buffered_len);
    usage_ = snap.usage;
    losses_.resize(snap.losses_len);
    loss_seen_.resize(snap.loss_seen_len);
    pending_metadata_.resize(snap.pending_metadata_len);
    text_block_seen_ = snap.text_block_seen;
    stream_text_.resize(snap.stream_text_len);
    // Only the first chunk assigns the identity; later chunks cannot change
    // it because an identity change is rejected before processing.
    if (!snap.started) {
        id_.clear();
        model_.clear();
    }
    for (const auto& key : feed_added_skipped_) skipped_calls_.erase(key);
    for (const auto& key : feed_added_used_ids_) used_call_ids_.erase(key);
    feed_added_skipped_.clear();
    feed_added_used_ids_.clear();
}

void StreamDecoder::add(const ir::Loss& loss) {
    // spec/20 §5, N-GM-60: repeated-field absorption keys on the
    // index-free path, field name, and reason together.
    const std::string key = dedupe_path(loss.path) + "|" + loss.field + "|" + loss.reason;
    for (const auto& seen : loss_seen_) {
        if (seen == key) return;
    }
    loss_seen_.push_back(key);
    losses_.push_back(loss);
}

std::vector<ir::Event> StreamDecoder::close_open() {
    if (open_kind_.empty()) return {};
    open_kind_.clear();
    return {ir::Event{ir::ContentBlockStop{open_index_}}};
}

std::vector<ir::Event> StreamDecoder::replay_calls() {
    std::vector<ir::Event> events;
    for (auto& call : buffered_) {
        ir::ToolUseBlock block;
        block.id = call.id;
        block.name = call.name;
        block.input = call.input;
        if (!call.signature.empty()) block.signature = call.signature;
        events.push_back(ir::Event{ir::ContentBlockStart{next_index_, ir::Block{block}}});
        if (!call.input.empty() && call.input != "{}") {
            events.push_back(ir::Event{ir::ContentBlockDelta{
                next_index_, ir::Delta{ir::InputJsonDelta{call.input}}}});
        }
        events.push_back(ir::Event{ir::ContentBlockStop{next_index_}});
        ++next_index_;
    }
    buffered_.clear();
    return events;
}

StreamDecoder::PendingMetadata StreamDecoder::copy_citation_metadata(const json::Value& chunk) const {
    PendingMetadata metadata;
    if (!opts_.citations) return metadata;
    const json::Value* candidates = member(chunk, "candidates");
    if (candidates == nullptr || !candidates->is_array() || candidates->as_array().empty()) {
        return metadata;
    }
    const json::Value& candidate = candidates->as_array()[0];
    if (!candidate.is_object()) return metadata;
    if (const json::Value* value = candidate.find("groundingMetadata")) metadata.first = *value;
    if (const json::Value* value = candidate.find("citationMetadata")) metadata.second = *value;
    return metadata;
}

StreamDecoder::PendingMetadata StreamDecoder::take_citation_metadata(json::Value& chunk) {
    PendingMetadata metadata;
    if (!opts_.citations) return metadata;
    json::Value* candidates = chunk.find("candidates");
    if (candidates == nullptr || !candidates->is_array() || candidates->as_array().empty()) {
        return metadata;
    }
    json::Value& candidate = candidates->as_array().front();
    if (!candidate.is_object()) return metadata;
    // Moving a member out leaves its key behind with a null value on the
    // local chunk. The stream profile audits no candidate extra fields, so
    // the kept key is never observed; the chunk itself is discarded after
    // this feed.
    if (json::Value* value = candidate.find("groundingMetadata")) {
        metadata.first = std::move(*value);
        *value = json::Value();
    }
    if (json::Value* value = candidate.find("citationMetadata")) {
        metadata.second = std::move(*value);
        *value = json::Value();
    }
    return metadata;
}

StatusOr<std::vector<ir::Event>> StreamDecoder::feed(const json::Value& chunk) {
    // The chunk is borrowed, so the retained metadata is copied; the owned
    // feed(std::string_view) path moves it instead.
    return feed_with_metadata(chunk, copy_citation_metadata(chunk));
}

StatusOr<std::vector<ir::Event>> StreamDecoder::feed(std::string_view wire_json) {
    OXA_ASSIGN_OR_RETURN(auto chunk, json::parse(wire_json));
    PendingMetadata metadata = take_citation_metadata(chunk);
    return feed_with_metadata(chunk, std::move(metadata));
}

StatusOr<std::vector<ir::Event>> StreamDecoder::feed_with_metadata(const json::Value& chunk,
                                                                   PendingMetadata metadata) {
    const Snapshot snap = take_snapshot();
    feed_added_skipped_.clear();
    feed_added_used_ids_.clear();
    auto result = feed_unchecked(chunk, std::move(metadata));
    if (!result.ok()) {
        restore(snap);
        return result;
    }
    feed_added_skipped_.clear();
    feed_added_used_ids_.clear();
    if (collector_.has_value()) collector_->observe(*result);
    return result;
}

StatusOr<std::vector<ir::Event>> StreamDecoder::feed_unchecked(const json::Value& chunk,
                                                               PendingMetadata metadata) {
    if (done_) return oxa::invalid_argument("gemini: chunk after message_done");
    if (flushed_) return oxa::invalid_argument("gemini: chunk after flush");
    if (!chunk.is_object()) return oxa::invalid_argument("gemini: chunk must be an object");
    std::string_view response_id;
    std::string_view model_version;
    if (const json::Value* value = member(chunk, "responseId")) {
        if (!value->is_string()) return oxa::invalid_argument("gemini: responseId must be a string");
        response_id = value->as_string();
    }
    if (const json::Value* value = member(chunk, "modelVersion")) {
        if (!value->is_string()) return oxa::invalid_argument("gemini: modelVersion must be a string");
        model_version = value->as_string();
    }
    if (!started_) {
        started_ = true;
        id_ = std::string(response_id);
        model_ = opts_.model_map.map(model_version);
        OXA_ASSIGN_OR_RETURN(auto produced, process(chunk, std::move(metadata)));
        std::vector<ir::Event> events;
        events.reserve(produced.size() + 1);
        events.push_back(ir::Event{ir::MessageStart{std::string(response_id), model_}});
        for (auto& event : produced) events.push_back(std::move(event));
        return events;
    }
    if (response_id != id_ || opts_.model_map.map(model_version) != model_) {
        return oxa::invalid_argument("gemini: chunk identity changed");
    }
    return process(chunk, std::move(metadata));
}

StatusOr<std::vector<ir::Event>> StreamDecoder::process(const json::Value& chunk,
                                                        PendingMetadata metadata) {
    std::vector<ir::Event> events;
    if (const json::Value* meta = member(chunk, "usageMetadata")) {
        if (!meta->is_object()) return oxa::invalid_argument("gemini: usageMetadata must be an object");
        auto count = [&](std::string_view key) -> std::int64_t {
            const json::Value* value = member(*meta, key);
            return value != nullptr && value->is_int() ? value->as_int() : 0;
        };
        usage_ = ir::Usage{};
        usage_.input_tokens = count("promptTokenCount");
        usage_.output_tokens = count("candidatesTokenCount") + count("thoughtsTokenCount");
        if (member(*meta, "cachedContentTokenCount") != nullptr) {
            usage_.input_tokens_details = ir::InputTokensDetails{count("cachedContentTokenCount")};
        }
        if (member(*meta, "thoughtsTokenCount") != nullptr) {
            usage_.output_tokens_details = ir::OutputTokensDetails{count("thoughtsTokenCount")};
        }
        static const std::set<std::string_view> known = {"promptTokenCount",
                                                         "candidatesTokenCount",
                                                         "totalTokenCount",
                                                         "thoughtsTokenCount",
                                                         "cachedContentTokenCount"};
        for (const auto& [key, value] : meta->as_object()) {
            if (known.count(key) == 0) {
                add(make_loss("usageMetadata." + key, key, std::string(ir::LOSS_UNMAPPED_FIELD),
                              "Gemini usage field " + key + " has no IR equivalent"));
            }
        }
    }
    const json::Value* candidates = member(chunk, "candidates");
    if (candidates == nullptr || !candidates->is_array() || candidates->as_array().empty()) {
        const json::Value* feedback = member(chunk, "promptFeedback");
        if (feedback != nullptr && feedback->is_object()) {
            const json::Value* reason = member(*feedback, "blockReason");
            if (reason != nullptr && reason->is_string() && !reason->as_string().empty()) {
                add(make_loss("promptFeedback.blockReason", "blockReason",
                              std::string(ir::LOSS_DEGRADED),
                              "promptFeedback block reason degrades to refusal"));
                auto closed = close_open();
                for (auto& event : closed) events.push_back(std::move(event));
                events.push_back(ir::Event{ir::MessageDelta{std::string(ir::STOP_REFUSAL),
                                                            std::nullopt, usage_}});
                events.push_back(ir::Event{ir::MessageDone{}});
                done_ = true;
            }
        }
        return events;
    }
    for (std::size_t i = 1; i < candidates->as_array().size(); ++i) {
        add(make_loss("candidates[" + std::to_string(i) + "]", "type",
                      std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                      "additional candidates are not represented"));
    }
    const json::Value& candidate = candidates->as_array()[0];
    if (!candidate.is_object()) return oxa::invalid_argument("gemini: candidates[0] must be an object");
    OXA_RETURN_IF_ERROR(detail::validate_candidate_fields(candidate));
    if (metadata.first.has_value() || metadata.second.has_value()) {
        pending_metadata_.push_back(std::move(metadata));
    }
    if (const json::Value* content = member(candidate, "content")) {
        if (!content->is_object()) return oxa::invalid_argument("gemini: candidate content must be an object");
        const json::Value* parts = member(*content, "parts");
        if (parts == nullptr || !parts->is_array()) {
            return oxa::invalid_argument("gemini: candidate parts must be an array");
        }
        for (std::size_t j = 0; j < parts->as_array().size(); ++j) {
            const json::Value& part = parts->as_array()[j];
            std::string path_cache;
            const auto path_text = [&]() -> const std::string& {
                if (path_cache.empty()) {
                    path_cache = "candidates[0].content.parts[" + std::to_string(j) + "]";
                }
                return path_cache;
            };
            if (!part.is_object()) return oxa::invalid_argument("gemini: " + path_text() + " must be an object");
            if (const json::Value* call = member(part, "functionCall")) {
                if (!call->is_object()) return oxa::invalid_argument("gemini: " + path_text() + " functionCall must be an object");
                std::string name;
                if (const json::Value* value = member(*call, "name"); value != nullptr && value->is_string()) name = value->as_string();
                std::string native_id;
                if (const json::Value* value = member(*call, "id"); value != nullptr && value->is_string()) native_id = value->as_string();
                const std::string key = native_id.empty() ? "name:" + name : "id:" + native_id;
                if (skipped_calls_.count(key) != 0 || member(*call, "partialArgs") != nullptr || member(*call, "willContinue") != nullptr) {
                    if (skipped_calls_.insert(key).second) {
                        feed_added_skipped_.push_back(key);
                        losses_.push_back(make_loss(path_text(), "functionCall", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                                   "streamed function call arguments are not supported"));
                    }
                    continue;
                }
                if (name.empty()) return oxa::invalid_argument("gemini: " + path_text() + " functionCall requires a name");
                std::string input = "{}";
                if (const json::Value* args = member(*call, "args")) {
                    if (!args->is_object()) return oxa::invalid_argument("gemini: " + path_text() + " functionCall args must be a JSON object");
                    input = raw_text(*args);
                }
                std::string call_id = native_id.empty()
                                          ? prefix_of(opts_) + "0_" + std::to_string(j)
                                          : native_id;
                if (native_id.empty()) {
                    for (std::size_t suffix = 1; used_call_ids_.count(call_id) != 0; ++suffix)
                        call_id = prefix_of(opts_) + std::to_string(suffix) + "_" + std::to_string(j);
                } else if (used_call_ids_.count(call_id) != 0) {
                    return oxa::invalid_argument("gemini: duplicate function call id");
                }
                used_call_ids_.insert(call_id);
                feed_added_used_ids_.push_back(call_id);
                std::string signature;
                if (const json::Value* value = member(part, "thoughtSignature")) {
                    if (!value->is_null()) {
                        if (!value->is_string()) return oxa::invalid_argument("gemini: " + path_text() + " thoughtSignature must be a string");
                        signature = value->as_string();
                    }
                }
                buffered_.push_back(BufferedCall{call_id, name, input, signature});
                continue;
            }
            if (member(part, "inlineData") != nullptr || member(part, "fileData") != nullptr) {
                add(make_loss(path_text(), "type", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                              "Gemini part has no supported IR representation"));
                continue;
            }
            if (member(part, "toolCall") != nullptr || member(part, "toolResponse") != nullptr ||
                member(part, "executableCode") != nullptr ||
                member(part, "codeExecutionResult") != nullptr) {
                add(make_loss(path_text(), "type", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                              "Gemini server tool history has no IR equivalent"));
                continue;
            }
            const json::Value* text_value = member(part, "text");
            if (text_value == nullptr) return oxa::invalid_argument("gemini: " + path_text() + " carries no content");
            if (!text_value->is_string()) return oxa::invalid_argument("gemini: " + path_text() + " text must be a string");
            std::string text = text_value->as_string();
            bool thought = false;
            if (const json::Value* flag = member(part, "thought")) {
                if (!flag->is_bool()) return oxa::invalid_argument("gemini: " + path_text() + " thought must be boolean");
                thought = flag->as_bool();
            }
            std::string signature;
            if (const json::Value* value = member(part, "thoughtSignature")) {
                if (!value->is_null()) {
                    if (!value->is_string()) return oxa::invalid_argument("gemini: " + path_text() + " thoughtSignature must be a string");
                    signature = value->as_string();
                }
            }
            if (text.empty() && signature.empty()) continue;
            const std::string kind = thought ? "thinking" : "text";
            if (text.empty() && !signature.empty() && open_kind_ != kind) {
                add(make_loss(path_text(), "thoughtSignature", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                              "stream part signature has no open block"));
                continue;
            }
            if (thought && open_kind_ != "thinking") {
                auto closed = close_open();
                for (auto& event : closed) events.push_back(std::move(event));
                events.push_back(ir::Event{ir::ContentBlockStart{next_index_, ir::Block{ir::ThinkingBlock{}}}});
                open_kind_ = "thinking";
                open_index_ = next_index_;
                ++next_index_;
            }
            if (!thought && open_kind_ == "thinking") {
                auto closed = close_open();
                for (auto& event : closed) events.push_back(std::move(event));
            }
            if (!thought && open_kind_ != "text" && (!text.empty() || !signature.empty())) {
                events.push_back(ir::Event{ir::ContentBlockStart{next_index_, ir::Block{ir::TextBlock{}}}});
                open_kind_ = "text";
                open_index_ = next_index_;
                ++next_index_;
                text_block_seen_ = true;
            }
            if (!text.empty()) {
                if (thought) {
                    events.push_back(ir::Event{ir::ContentBlockDelta{
                        open_index_, ir::Delta{ir::ThinkingDelta{std::move(text)}}}});
                } else {
                    if (opts_.citations) stream_text_ += text;
                    events.push_back(ir::Event{ir::ContentBlockDelta{
                        open_index_, ir::Delta{ir::TextDelta{std::move(text)}}}});
                }
            }
            if (!signature.empty()) {
                if (open_kind_.empty()) {
                    add(make_loss(path_text(), "thoughtSignature",
                                  std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                  "stream part signature has no open block"));
                    continue;
                }
                events.push_back(ir::Event{ir::ContentBlockDelta{
                    open_index_, ir::Delta{ir::SignatureDelta{std::move(signature)}}}});
                auto closed = close_open();
                for (auto& event : closed) events.push_back(std::move(event));
            }
        }
    }
    std::string finish;
    if (const json::Value* value = member(candidate, "finishReason");
        value != nullptr && value->is_string()) {
        finish = value->as_string();
    }
    if (!finish.empty()) {
        std::string stop;
        if (finish == "STOP") {
            stop = buffered_.empty() ? std::string(ir::STOP_END_TURN)
                                     : std::string(ir::STOP_TOOL_USE);
        } else if (finish == "MAX_TOKENS") {
            stop = std::string(ir::STOP_MAX_TOKENS);
        } else if (is_filter_reason(finish)) {
            stop = std::string(ir::STOP_REFUSAL);
            add(make_loss("candidates[0].finishReason", "finishReason",
                          std::string(ir::LOSS_DEGRADED),
                          "filtered finish reason " + finish + " has no IR equivalent"));
        } else {
            stop = std::string(ir::STOP_OTHER);
            add(make_loss("candidates[0].finishReason", "finishReason",
                          std::string(ir::LOSS_UNMAPPED_VALUE),
                          "unmapped finish reason " + finish));
        }
        std::vector<ir::WebCitation> citations;
        if (opts_.citations) {
            std::vector<detail::CitationPart> parts;
            if (text_block_seen_ && next_index_ == 1 && buffered_.empty()) {
                parts.push_back(detail::CitationPart{0, std::string_view(stream_text_), true});
            }
            std::vector<detail::CitationMetadataView> docs;
            docs.reserve(pending_metadata_.size());
            for (const auto& [grounding, citation] : pending_metadata_) {
                docs.push_back(detail::CitationMetadataView{
                    grounding.has_value() ? &*grounding : nullptr,
                    citation.has_value() ? &*citation : nullptr});
            }
            OXA_ASSIGN_OR_RETURN(auto extracted,
                                 detail::extract_web_citations(docs, parts));
            for (const auto& loss : extracted.losses) add(loss);
            citations = std::move(extracted.citations);
        }
        auto closed = close_open();
        for (auto& event : closed) events.push_back(std::move(event));
        auto calls = replay_calls();
        for (auto& event : calls) events.push_back(std::move(event));
        events.push_back(ir::Event{ir::MessageDelta{std::move(stop), std::nullopt, usage_,
                                                    std::nullopt, std::move(citations)}});
        events.push_back(ir::Event{ir::MessageDone{}});
        done_ = true;
    }
    return events;
}

StatusOr<std::vector<ir::Event>> StreamDecoder::flush() {
    if (flushed_) return oxa::invalid_argument("gemini: flush called twice");
    flushed_ = true;
    if (!done_) return oxa::invalid_argument("gemini: stream ended without a terminal finishReason");
    return std::vector<ir::Event>{};
}

StreamEncoder::StreamEncoder(Options opts) : opts_(std::move(opts)) {}

StatusOr<Conversion<std::vector<json::Value>>> StreamEncoder::apply(const ir::Event& event) {
    const bool is_start = std::holds_alternative<ir::MessageStart>(event);
    const bool is_done = std::holds_alternative<ir::MessageDone>(event);
    if (!started_ && !is_start && !is_done) {
        return oxa::invalid_argument("gemini: stream must start with message_start");
    }
    const std::size_t ordinal = ordinal_++;
    std::vector<json::Value> chunks;
    std::vector<ir::Loss> losses;
    if (done_ || (finished_ && !std::holds_alternative<ir::MessageDone>(event))) {
        return oxa::invalid_argument("gemini: event applied after stream termination");
    }
    if (const auto* start = std::get_if<ir::MessageStart>(&event)) {
        if (started_) return oxa::invalid_argument("gemini: duplicate message_start");
        started_ = true;
        id_ = start->id;
        model_ = opts_.model_map.map(start->model);
        return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
    }
    auto base_chunk = [&](json::Value part) {
        json::Value content = json::Value::object();
        content.set("role", json::Value::string("model"));
        json::Value parts = json::Value::array();
        parts.push_back(std::move(part));
        content.set("parts", std::move(parts));
        json::Value candidate = json::Value::object();
        candidate.set("index", json::Value::integer(0));
        candidate.set("content", std::move(content));
        json::Value candidates = json::Value::array();
        candidates.push_back(std::move(candidate));
        json::Value chunk = json::Value::object();
        chunk.set("responseId", json::Value::string(id_));
        chunk.set("modelVersion", json::Value::string(model_));
        chunk.set("candidates", std::move(candidates));
        return chunk;
    };
    if (const auto* start = std::get_if<ir::ContentBlockStart>(&event)) {
        if (!started_ || !kind_.empty() || start->index != next_index_) {
            return oxa::invalid_argument("gemini: content_block_start out of grammar order");
        }
        OXA_RETURN_IF_ERROR(
            ir::validate_block_standard_fields(start->block, "events[" + std::to_string(ordinal) + "].block"));
        if (const auto* text = std::get_if<ir::TextBlock>(&start->block)) {
            kind_ = "text";
            signature_ = text->signature.value_or("");
            block_ = start->block;
            for (auto& loss : ir::phase_omissions("events[" + std::to_string(ordinal) + "].block.phase", text->phase)) {
                losses.push_back(std::move(loss));
            }
            if (!text->text.empty()) {
                json::Value part = json::Value::object();
                part.set("text", json::Value::string(text->text));
                chunks.push_back(base_chunk(std::move(part)));
            }
        } else if (const auto* thinking = std::get_if<ir::ThinkingBlock>(&start->block)) {
            kind_ = "thinking";
            signature_ = thinking->signature.value_or("");
            block_ = start->block;
            for (auto& loss :
                 ir::thinking_kind_omissions("events[" + std::to_string(ordinal) + "].block.kind", thinking->kind)) {
                losses.push_back(std::move(loss));
            }
            if (!thinking->thinking.empty()) {
                json::Value part = json::Value::object();
                part.set("text", json::Value::string(thinking->thinking));
                part.set("thought", json::Value::boolean(true));
                chunks.push_back(base_chunk(std::move(part)));
            }
        } else if (const auto* call = std::get_if<ir::ToolUseBlock>(&start->block)) {
            if (call->id.empty() || call->name.empty()) {
                return oxa::invalid_argument(
                    "gemini: functionCall requires non-empty id and name");
            }
            kind_ = "tool";
            tool_seen_ = true;
            signature_ = call->signature.value_or("");
            block_ = start->block;
        } else if (const auto* compaction = std::get_if<ir::CompactionItemBlock>(&start->block)) {
            if (compaction->encrypted_content.empty()) {
                return oxa::invalid_argument("gemini: compaction item encrypted_content is required");
            }
            kind_ = "drop";
            signature_.clear();
            block_ = start->block;
            index_ = start->index;
            signature_delta_seen_ = false;
            fragments_.clear();
            fragment_seen_ = false;
            citation_loss_seen_ = false;
            losses.push_back(make_loss("events[" + std::to_string(ordinal) + "].block", "type",
                                       std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                       std::string(ir::COMPACTION_ITEM_LOSS_DETAIL)));
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        } else {
            return oxa::invalid_argument("gemini: unsupported stream block");
        }
        index_ = start->index;
        signature_delta_seen_ = false;
        fragments_.clear();
        fragment_seen_ = false;
        citation_loss_seen_ = false;
        return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
    }
    if (const auto* delta = std::get_if<ir::ContentBlockDelta>(&event)) {
        if (kind_.empty() || delta->index != index_) {
            return oxa::invalid_argument("gemini: delta does not match open block");
        }
        if (signature_delta_seen_) return oxa::invalid_argument("gemini: delta after signature_delta");
        if (const auto* sig = std::get_if<ir::SignatureDelta>(&delta->delta)) {
            signature_delta_seen_ = true;
            signature_ = sig->signature;
        } else if (const auto* text = std::get_if<ir::TextDelta>(&delta->delta)) {
            if (kind_ != "text") return oxa::invalid_argument("gemini: text delta on non-text block");
            json::Value part = json::Value::object();
            part.set("text", json::Value::string(text->text));
            chunks.push_back(base_chunk(std::move(part)));
        } else if (const auto* thinking = std::get_if<ir::ThinkingDelta>(&delta->delta)) {
            if (kind_ != "thinking") return oxa::invalid_argument("gemini: thinking delta on non-thinking block");
            json::Value part = json::Value::object();
            part.set("text", json::Value::string(thinking->text));
            part.set("thought", json::Value::boolean(true));
            chunks.push_back(base_chunk(std::move(part)));
        } else if (const auto* input = std::get_if<ir::InputJsonDelta>(&delta->delta)) {
            if (kind_ != "tool") return oxa::invalid_argument("gemini: input delta on non-tool block");
            fragments_ += input->partial_json;
            fragment_seen_ = true;
        } else if (std::holds_alternative<ir::CitationDelta>(delta->delta)) {
            if (kind_ != "text") return oxa::invalid_argument("gemini: citation delta on non-text block");
            if (!citation_loss_seen_) {
                citation_loss_seen_ = true;
                losses.push_back(make_loss("events[" + std::to_string(ordinal) + "].delta.citation",
                                           "citations", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                           "Gemini has no text citations field"));
            }
        } else {
            return oxa::invalid_argument("gemini: unsupported delta");
        }
        return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
    }
    if (const auto* stop = std::get_if<ir::ContentBlockStop>(&event)) {
        if (kind_.empty() || stop->index != index_) {
            return oxa::invalid_argument("gemini: stop does not match open block");
        }
        json::Value part = json::Value::object();
        bool has_part = false;
        if (kind_ == "tool") {
            const auto* call = std::get_if<ir::ToolUseBlock>(&block_);
            OXA_ASSIGN_OR_RETURN(auto args, json::parse(call->input));
            if (!args.is_object()) return oxa::invalid_argument("gemini: tool args must be a JSON object");
            if (fragment_seen_ && fragments_ != call->input) {
                return oxa::invalid_argument("gemini: tool input does not match delta fragments");
            }
            json::Value function_call = json::Value::object();
            if (!is_synthetic_id(opts_, call->id)) {
                function_call.set("id", json::Value::string(call->id));
            }
            function_call.set("name", json::Value::string(call->name));
            function_call.set("args", json::Value::raw(call->input));
            part.set("functionCall", std::move(function_call));
            has_part = true;
        } else if (!signature_.empty()) {
            part.set("text", json::Value::string(""));
            if (kind_ == "thinking") part.set("thought", json::Value::boolean(true));
            has_part = true;
        }
        if (!signature_.empty()) part.set("thoughtSignature", json::Value::string(signature_));
        kind_.clear();
        ++next_index_;
        signature_.clear();
        if (has_part) chunks.push_back(base_chunk(std::move(part)));
        return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
    }
    if (const auto* terminal = std::get_if<ir::MessageDelta>(&event)) {
        auto result = [&]() -> StatusOr<Conversion<std::vector<json::Value>>> {
            if (!kind_.empty()) {
                return oxa::invalid_argument("gemini: message_delta with an open block");
            }
            const ir::Terminal* companion = nullptr;
            if (opts_.terminal_facts && terminal->terminal.has_value()) {
                OXA_RETURN_IF_ERROR(ir::validate_usage(terminal->usage));
                OXA_RETURN_IF_ERROR(
                    ir::validate_terminal(*terminal->terminal, terminal->stop_reason));
                companion = &*terminal->terminal;
                if (companion->category == ir::TERMINAL_REQUIRES_ACTION) {
                    if (!tool_seen_) {
                        return oxa::invalid_argument(
                            "gemini: requires_action terminal has no retained call");
                    }
                } else if (companion->category != ir::TERMINAL_COMPLETED &&
                           companion->category != ir::TERMINAL_REFUSAL) {
                    finished_ = true;
                    return Conversion<std::vector<json::Value>>{
                        {}, {ir::terminal_not_encodable_loss(*companion)}};
                }
            }
            std::string finish;
            if (terminal->stop_reason == ir::STOP_END_TURN || terminal->stop_reason == ir::STOP_TOOL_USE) {
                finish = "STOP";
            } else if (terminal->stop_reason == ir::STOP_MAX_TOKENS) {
                finish = "MAX_TOKENS";
            } else if (terminal->stop_reason == ir::STOP_REFUSAL) {
                finish = "SAFETY";
            } else if (terminal->stop_reason == ir::STOP_STOP_SEQUENCE) {
                finish = "STOP";
                losses.push_back(make_loss("stop_reason", "stop_reason",
                                           std::string(ir::LOSS_UNMAPPED_VALUE),
                                           "Gemini has no stop sequence name"));
            } else {
                return oxa::invalid_argument("gemini: unsupported stop reason");
            }
            const ir::Usage& usage = terminal->usage;
            OXA_ASSIGN_OR_RETURN(json::Value usage_metadata, encode_usage_metadata(usage, losses));
            if (terminal->resumption.has_value()) {
                losses.push_back(make_loss("stop_details.resumption", "resumption",
                                           std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                           std::string(ir::RESUMPTION_LOSS_DETAIL)));
            }
            json::Value candidate = json::Value::object();
            candidate.set("index", json::Value::integer(0));
            candidate.set("finishReason", json::Value::string(finish));
            json::Value candidates = json::Value::array();
            candidates.push_back(std::move(candidate));
            json::Value chunk = json::Value::object();
            chunk.set("responseId", json::Value::string(id_));
            chunk.set("modelVersion", json::Value::string(model_));
            chunk.set("candidates", std::move(candidates));
            chunk.set("usageMetadata", std::move(usage_metadata));
            chunks.push_back(std::move(chunk));
            finished_ = true;
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }();
        if (!result.ok()) {
            ordinal_--;
            return result.status();
        }
        return result;
    }
    if (std::holds_alternative<ir::MessageDone>(event)) {
        if (!finished_) return oxa::invalid_argument("gemini: message_done without message_delta");
        done_ = true;
        return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
    }
    return oxa::invalid_argument("gemini: unsupported event");
}

}  // namespace oxa::google::gemini