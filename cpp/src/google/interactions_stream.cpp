#include "oxa/google/interactions.hpp"
#include "interactions_audit.hpp"
#include "interactions_internal.hpp"
#include "loss_order.hpp"

#include <iterator>
#include <set>
#include <string>
#include <utility>
#include <variant>
#include <vector>

namespace oxa::google::interactions {
namespace {

Status invalid(std::string message) { return Status(StatusCode::kInvalidArgument, std::move(message)); }

ir::Loss make_loss(std::string path, std::string field, std::string reason, std::string detail) {
    return ir::Loss{std::move(path), std::move(field), std::move(reason), std::move(detail)};
}

bool server_step(std::string_view kind) {
    static const std::set<std::string_view> kinds{
        "google_search_call", "google_search_result", "code_execution_call", "code_execution_result",
        "file_search_call", "file_search_result", "url_context_call", "url_context_result",
        "google_maps_call", "google_maps_result", "mcp_server_tool_call", "mcp_server_tool_result",
        "retrieval_call", "retrieval_result", "processing_call", "processing_result"};
    return kinds.contains(kind);
}

const json::Value* field(const json::Value& object, std::string_view key) {
    return object.is_object() ? object.find(key) : nullptr;
}

StatusOr<std::string> required_string(const json::Value* value, std::string path) {
    if (value == nullptr || !value->is_string() || value->as_string().empty()) {
        return invalid("interactions: " + path + " is required");
    }
    return value->as_string();
}

StatusOr<ir::Usage> usage_of(const json::Value* value, std::vector<ir::Loss>& losses) {
    ir::Usage usage;
    if (value == nullptr) return usage;
    if (!value->is_object()) return invalid("interactions: usage must be an object");
    for (const auto& [key, raw] : value->as_object()) {
        if (key == "total_input_tokens" || key == "total_output_tokens") {
            if (!raw.is_int()) return invalid("interactions: usage " + key + " must be an integer");
            if (key == "total_input_tokens") usage.input_tokens = raw.as_int();
            else usage.output_tokens = raw.as_int();
        } else if (key == "total_thought_tokens") {
            losses.push_back(make_loss("interaction.usage.total_thought_tokens", "total_thought_tokens", "unmapped-field", "Interactions total_thought_tokens has no confirmed IR equivalent"));
        } else {
            losses.push_back(make_loss("interaction.usage." + key, key, "unmapped-field", "Interactions " + key + " has no IR equivalent"));
        }
    }
    OXA_RETURN_IF_ERROR(ir::validate_usage(usage));
    return usage;
}

json::Value event_object(std::string type) {
    json::Value event = json::Value::object();
    event.set("event_type", json::Value::string(std::move(type)));
    return event;
}

std::string stream_block_kind(const ir::Block& block) {
    if (std::holds_alternative<ir::TextBlock>(block)) return "text";
    if (std::holds_alternative<ir::ThinkingBlock>(block)) return "thinking";
    if (std::holds_alternative<ir::ToolUseBlock>(block)) return "tool";
    if (std::holds_alternative<ir::CustomToolUseBlock>(block)) return "custom";
    if (std::holds_alternative<ir::ApplyPatchToolUseBlock>(block)) return "apply_patch";
    if (std::holds_alternative<ir::ImageBlock>(block)) return "image";
    if (std::holds_alternative<ir::DocumentBlock>(block)) return "document";
    if (std::holds_alternative<ir::RedactedThinkingBlock>(block)) return "redacted";
    return "other";
}

// Delta/block correspondence of spec/01 §5.2; any other combination is a
// structural error even when the block is dropped.
bool delta_fits_block(const std::string& kind, const ir::Delta& delta) {
    if (kind == "text") return std::holds_alternative<ir::TextDelta>(delta) || std::holds_alternative<ir::CitationDelta>(delta) || std::holds_alternative<ir::SignatureDelta>(delta);
    if (kind == "thinking") return std::holds_alternative<ir::ThinkingDelta>(delta) || std::holds_alternative<ir::SignatureDelta>(delta);
    if (kind == "tool") return std::holds_alternative<ir::InputJsonDelta>(delta) || std::holds_alternative<ir::SignatureDelta>(delta);
    if (kind == "custom") return std::holds_alternative<ir::CustomToolInputDelta>(delta);
    return false;
}

ir::Loss citation_loss() {
    return make_loss("block", "citations", "unsupported-semantic", "Interactions has no text citation representation");
}

}  // namespace

StreamDecoder::StreamDecoder(Options opts) : opts_(std::move(opts)) {
    if (opts_.signatures.bindings.has_value()) {
        collector_.emplace(std::string(ir::SIGNATURE_ORIGIN_INTERACTIONS));
    }
}

std::vector<ir::SignatureBinding> StreamDecoder::signature_bindings() const {
    if (!collector_.has_value()) return {};
    return collector_->bindings();
}

StatusOr<std::vector<ir::Event>> StreamDecoder::feed(const json::Value& event) {
    const auto before = losses_.size();
    const bool was_dropped = open_ == "drop";
    if (!event.is_object()) return invalid("interactions: stream event must be an object");
    std::string kind;
    if (const json::Value* event_type = field(event, "event_type")) {
        if (!event_type->is_string() || event_type->as_string().empty()) return invalid("interactions: stream event event_type must be a non-empty string");
        kind = event_type->as_string();
    } else {
        const json::Value* type = field(event, "type");
        if (type == nullptr || !type->is_string() || type->as_string().empty()) return invalid("interactions: stream event type is required");
        kind = type->as_string();
    }
    auto result = feed_event(event, kind);
    if (!result.ok()) {
        losses_.resize(before);
        return result;
    }
    std::vector<ir::Loss> current(losses_.begin() + before, losses_.end());
    losses_.resize(before);
    audit_event(event, kind, was_dropped, current);
    oxa::google::detail::order_losses_by_source(event, current);
    losses_.insert(losses_.end(), std::make_move_iterator(current.begin()), std::make_move_iterator(current.end()));
    if (collector_.has_value()) collector_->observe(*result);
    return result;
}

void StreamDecoder::audit_event(const json::Value& event, const std::string& kind, bool was_dropped, std::vector<ir::Loss>& losses) const {
    using detail::audit_unknown;
    if (kind == "interaction.created" || kind == "interaction.completed") {
        audit_unknown(event, {"event_type", "type", "interaction"}, "", losses);
        audit_unknown(*field(event, "interaction"), {"id", "model", "status", "object", "usage"}, "interaction", losses);
    } else if (kind == "step.start") {
        audit_unknown(event, {"event_type", "type", "index", "step"}, "", losses);
        if (open_ == "drop") return;
        const auto& step = *field(event, "step");
        if (open_ == "tool") audit_unknown(step, {"type", "id", "name", "arguments"}, "step", losses);
        else if (open_ == "thinking") audit_unknown(step, {"type", "summary", "signature"}, "step", losses);
        else audit_unknown(step, {"type", "content"}, "step", losses);
    } else if (kind == "step.delta" && !was_dropped) {
        audit_unknown(event, {"event_type", "type", "index", "delta"}, "", losses);
        const auto& delta = *field(event, "delta");
        const auto& type = field(delta, "type")->as_string();
        if (type == "text") audit_unknown(delta, {"type", "text"}, "delta", losses);
        else if (type == "thought_summary") {
            audit_unknown(delta, {"type", "content"}, "delta", losses);
            audit_unknown(*field(delta, "content"), {"type", "text"}, "delta.content", losses);
        } else if (type == "thought_signature") audit_unknown(delta, {"type", "signature"}, "delta", losses);
        else if (type == "arguments_delta") audit_unknown(delta, {"type", "arguments"}, "delta", losses);
    } else if (kind == "step.stop" && !was_dropped) {
        audit_unknown(event, {"event_type", "type", "index"}, "", losses);
    }
}

StatusOr<std::vector<ir::Event>> StreamDecoder::feed_event(const json::Value& event, const std::string& kind) {
    if (flushed_) return invalid("interactions: event after Flush");
    if (completed_) return invalid("interactions: event after completion");
    if (!event.is_object()) return invalid("interactions: stream event must be an object");
    if (kind == "interaction.created") return created(field(event, "interaction") == nullptr ? json::Value::null() : *field(event, "interaction"));
    if (kind == "interaction.status_update") return std::vector<ir::Event>{};
    if (kind == "step.start") return start(event);
    if (kind == "step.delta") return delta(event);
    if (kind == "step.stop") {
        const auto* index = field(event, "index");
        if (open_.empty() || index == nullptr || !index->is_int() || index->as_int() != native_index_) return invalid("interactions: step index does not match open step");
        return stop();
    }
    if (kind == "interaction.completed") return complete(field(event, "interaction") == nullptr ? json::Value::null() : *field(event, "interaction"));
    losses_.push_back(make_loss("event_type", "event_type", "unsupported-semantic", "Interactions stream event " + kind + " has no IR equivalent"));
    return std::vector<ir::Event>{};
}

StatusOr<std::vector<ir::Event>> StreamDecoder::flush() {
    if (flushed_) return invalid("interactions: Flush called twice");
    flushed_ = true;
    if (!completed_) return invalid("interactions: stream ended before interaction.completed");
    return std::vector<ir::Event>{};
}

StatusOr<std::vector<ir::Event>> StreamDecoder::created(const json::Value& raw) {
    if (!raw.is_object()) return invalid("interactions: interaction must be an object");
    OXA_ASSIGN_OR_RETURN(std::string id, required_string(field(raw, "id"), "interaction.id"));
    OXA_ASSIGN_OR_RETURN(std::string model, required_string(field(raw, "model"), "interaction.model"));
    if (started_ && (id != id_ || model != model_)) return invalid("interactions: stream identity changed");
    if (started_) return std::vector<ir::Event>{};
    started_ = true;
    id_ = id;
    model_ = model;
    return std::vector<ir::Event>{ir::Event{ir::MessageStart{id_, opts_.model_map.map(model_)}}};
}

StatusOr<std::vector<ir::Event>> StreamDecoder::start(const json::Value& event) {
    if (!started_) return invalid("interactions: step before interaction.created");
    if (!open_.empty()) return invalid("interactions: step.start before step.stop");
    const json::Value* index = field(event, "index");
    if (index == nullptr || !index->is_int() || index->as_int() < 0) return invalid("interactions: step.start requires a non-negative index");
    const json::Value* step = field(event, "step");
    if (step == nullptr || !step->is_object()) return invalid("interactions: step must be an object");
    OXA_ASSIGN_OR_RETURN(std::string kind, required_string(field(*step, "type"), "step.type"));
    std::string tool_id;
    std::string tool_name;
    if (kind == "function_call") {
        OXA_ASSIGN_OR_RETURN(tool_id, required_string(field(*step, "id"), "function_call.id"));
        OXA_ASSIGN_OR_RETURN(tool_name, required_string(field(*step, "name"), "function_call.name"));
    }
    // Commit state only after the event fully validates: a failed step.start
    // leaves the decoder untouched for the caller to retry.
    native_index_ = index->as_int();
    signature_seen_ = false;
    ir::Block block;
    if (kind == "model_output") {
        open_ = "text";
        block = ir::TextBlock{};
    } else if (kind == "thought") {
        open_ = "thinking";
        block = ir::ThinkingBlock{};
    } else if (kind == "function_call") {
        tool_id_ = std::move(tool_id);
        tool_name_ = std::move(tool_name);
        open_ = "tool";
        args_.clear();
        pending_.clear();
        return std::vector<ir::Event>{};
    } else {
        const std::string detail = server_step(kind) ? "Interactions server tool step has no IR equivalent" : "Interactions stream step " + kind + " has no IR equivalent";
        losses_.push_back(make_loss("step", "type", "unsupported-semantic", detail));
        open_ = "drop";
        return std::vector<ir::Event>{};
    }
    return std::vector<ir::Event>{ir::Event{ir::ContentBlockStart{next_, std::move(block)}}};
}

StatusOr<std::vector<ir::Event>> StreamDecoder::delta(const json::Value& event) {
    if (open_.empty()) return invalid("interactions: step.delta without an open step");
    const auto* index = field(event, "index");
    if (index == nullptr || !index->is_int() || index->as_int() != native_index_) return invalid("interactions: step index does not match open step");
    if (open_ == "drop") return std::vector<ir::Event>{};
    const json::Value* delta = field(event, "delta");
    if (delta == nullptr || !delta->is_object()) return invalid("interactions: delta must be an object");
    OXA_ASSIGN_OR_RETURN(std::string kind, required_string(field(*delta, "type"), "delta.type"));
    ir::Delta body = ir::TextDelta{};
    if (kind == "text") {
        if (open_ != "text") return invalid("interactions: text delta outside model_output");
        if (signature_seen_) return invalid("interactions: text delta after signature");
        const json::Value* text = field(*delta, "text");
        if (text == nullptr || !text->is_string()) return invalid("interactions: text delta must be a string");
        body = ir::TextDelta{text->as_string()};
    } else if (kind == "thought_summary") {
        if (open_ != "thinking") return invalid("interactions: thought summary outside thought");
        if (signature_seen_) return invalid("interactions: thought summary after signature");
        const json::Value* content = field(*delta, "content");
        if (content == nullptr || !content->is_object()) return invalid("interactions: thought summary requires content.text");
        const json::Value* summary = field(*content, "text");
        if (summary == nullptr || !summary->is_string()) return invalid("interactions: thought summary requires content.text");
        body = ir::ThinkingDelta{summary->as_string()};
    } else if (kind == "thought_signature") {
        if (open_ != "thinking" && open_ != "text" && open_ != "tool") return invalid("interactions: signature has no open block");
        const json::Value* signature = field(*delta, "signature");
        if (signature == nullptr || !signature->is_string() || signature->as_string().empty()) return invalid("interactions: signature must be a non-empty string");
        if (signature_seen_) return invalid("interactions: second signature on one block");
        signature_seen_ = true;
        ir::Event pending{ir::ContentBlockDelta{next_, ir::Delta{ir::SignatureDelta{signature->as_string()}}}};
        if (open_ == "tool") {
            pending_.push_back(std::move(pending));
            return std::vector<ir::Event>{};
        }
        return std::vector<ir::Event>{std::move(pending)};
    } else if (kind == "arguments_delta") {
        if (open_ != "tool") return invalid("interactions: arguments delta outside function_call");
        if (signature_seen_) return invalid("interactions: arguments delta after signature");
        const json::Value* arguments = field(*delta, "arguments");
        if (arguments == nullptr || !arguments->is_string()) return invalid("interactions: arguments delta must be a string");
        args_.push_back(arguments->as_string());
        return std::vector<ir::Event>{};
    } else {
        losses_.push_back(make_loss("delta.type", "type", "unsupported-semantic", "Interactions stream delta " + kind + " has no IR equivalent"));
        return std::vector<ir::Event>{};
    }
    return std::vector<ir::Event>{ir::Event{ir::ContentBlockDelta{next_, std::move(body)}}};
}

StatusOr<std::vector<ir::Event>> StreamDecoder::stop() {
    if (open_.empty()) return invalid("interactions: step.stop without an open step");
    if (open_ == "drop") {
        open_.clear();
        return std::vector<ir::Event>{};
    }
    std::vector<ir::Event> events;
    if (open_ == "tool") {
        const std::vector<std::string> frags = args_.empty() ? std::vector<std::string>{"{}"} : args_;
        std::string joined;
        for (const auto& frag : frags) joined += frag;
        events.push_back(ir::Event{ir::ContentBlockStart{next_, ir::Block{ir::ToolUseBlock{tool_id_, tool_name_, joined}}}});
        for (const auto& frag : frags) {
            events.push_back(ir::Event{ir::ContentBlockDelta{next_, ir::Delta{ir::InputJsonDelta{frag}}}});
        }
        events.insert(events.end(), pending_.begin(), pending_.end());
        pending_.clear();
        ++calls_;
    }
    events.push_back(ir::Event{ir::ContentBlockStop{next_}});
    next_ += 1;
    open_.clear();
    signature_seen_ = false;
    return events;
}

StatusOr<std::vector<ir::Event>> StreamDecoder::complete(const json::Value& raw) {
    if (!started_) return invalid("interactions: completion before interaction.created");
    if (!raw.is_object()) return invalid("interactions: interaction must be an object");
    OXA_ASSIGN_OR_RETURN(std::string status, required_string(field(raw, "status"), "status"));
    if (const json::Value* id = field(raw, "id"); id != nullptr && !id->is_null()) {
        if (!id->is_string()) return invalid("interactions: interaction.completed id must be a string");
        if (!id_.empty() && id->as_string() != id_) return invalid("interactions: interaction.completed id does not match the stream identity");
    }
    if (const json::Value* model = field(raw, "model"); model != nullptr && !model->is_null()) {
        if (!model->is_string()) return invalid("interactions: interaction.completed model must be a string");
        if (!model_.empty() && model->as_string() != model_) return invalid("interactions: interaction.completed model does not match the stream identity");
    }
    const int retained_calls = calls_ + (open_ == "tool" ? 1 : 0);
    std::string stop_reason = std::string(ir::STOP_END_TURN);
    if (status == "completed") {
        if (retained_calls > 0) return invalid("interactions: completed stream contains a function call");
    } else if (status == "requires_action") {
        if (retained_calls == 0) return invalid("interactions: requires_action stream has no function call");
        stop_reason = std::string(ir::STOP_TOOL_USE);
    } else {
        stop_reason = std::string(ir::STOP_OTHER);
        losses_.push_back(make_loss("interaction.status", "status", "unmapped-value", "unmapped interaction status " + status));
    }
    OXA_ASSIGN_OR_RETURN(ir::Usage usage, usage_of(field(raw, "usage"), losses_));
    const Status usage_status = ir::validate_usage(usage);
    if (!usage_status.ok()) {
        return invalid("interactions: " + std::string(usage_status.message()));
    }
    std::vector<ir::Event> events;
    if (!open_.empty()) {
        OXA_ASSIGN_OR_RETURN(auto stopped, stop());
        events.insert(events.end(), stopped.begin(), stopped.end());
    }
    completed_ = true;
    std::optional<ir::Terminal> terminal;
    if (opts_.terminal_facts) {
        const bool known =
            status == "completed" || status == "requires_action" ||
            status == "failed" || status == "cancelled" ||
            status == "incomplete" || status == "budget_exceeded";
        if (known) terminal = ir::Terminal{status, status};
    }
    terminal_ = terminal;
    events.push_back(ir::Event{
        ir::MessageDelta{stop_reason, std::nullopt, usage, std::move(terminal)}});
    events.push_back(ir::Event{ir::MessageDone{}});
    return events;
}

StatusOr<Conversion<std::vector<json::Value>>> StreamEncoder::apply(const ir::Event& event) {
    const bool is_start = std::holds_alternative<ir::MessageStart>(event);
    const bool is_done = std::holds_alternative<ir::MessageDone>(event);
    const std::size_t ordinal = ordinal_++;
    if (done_ || (finished_ && !is_done)) return invalid("interactions: event after stream termination");
    if (!started_ && !is_start) return invalid("interactions: stream must start with message_start");
    std::vector<json::Value> events;
    std::vector<ir::Loss> losses;
    if (const auto* start = std::get_if<ir::MessageStart>(&event)) {
        if (started_) return invalid("interactions: duplicate message_start");
        if (start->id.empty() || start->model.empty()) return invalid("interactions: message_start requires id and model");
        started_ = true;
        id_ = start->id;
        model_ = start->model;
        json::Value interaction = json::Value::object();
        interaction.set("id", json::Value::string(id_));
        interaction.set("model", json::Value::string(opts_.model_map.map(model_)));
        interaction.set("status", json::Value::string("in_progress"));
        interaction.set("object", json::Value::string("interaction"));
        json::Value raw = event_object("interaction.created");
        raw.set("interaction", std::move(interaction));
        events.push_back(std::move(raw));
    } else if (const auto* block_start = std::get_if<ir::ContentBlockStart>(&event)) {
        if (!open_.empty()) return invalid("interactions: content block started before the previous block stopped");
        if (block_start->index != next_) return invalid("interactions: content block index " + std::to_string(block_start->index) + ", want " + std::to_string(next_));
        OXA_RETURN_IF_ERROR(
            ir::validate_block_standard_fields(block_start->block, "events[" + std::to_string(ordinal) + "].block"));
        signature_seen_ = false;
        block_kind_ = stream_block_kind(block_start->block);
        citation_lossed_ = false;
        json::Value step = json::Value::object();
        std::optional<json::Value> initial_delta;
        if (const auto* text = std::get_if<ir::TextBlock>(&block_start->block)) {
            open_ = "model_output";
            signature_ = text->signature.value_or("");
            for (auto& loss : ir::phase_omissions(
                     "events[" + std::to_string(ordinal) + "].block.phase", text->phase)) {
                losses.push_back(std::move(loss));
            }
            if (text->citations.has_value() && !text->citations->empty()) {
                losses.push_back(citation_loss());
                citation_lossed_ = true;
            }
            step.set("type", json::Value::string(open_));
            if (!text->text.empty()) {
                json::Value delta = json::Value::object();
                delta.set("type", json::Value::string("text"));
                delta.set("text", json::Value::string(text->text));
                json::Value ev = event_object("step.delta");
                ev.set("index", json::Value::integer(wire_next_));
                ev.set("delta", std::move(delta));
                initial_delta = std::move(ev);
            }
        } else if (const auto* thought = std::get_if<ir::ThinkingBlock>(&block_start->block)) {
            open_ = "thought";
            signature_ = thought->signature.value_or("");
            for (auto& loss : ir::thinking_kind_omissions(
                     "events[" + std::to_string(ordinal) + "].block.kind", thought->kind)) {
                losses.push_back(std::move(loss));
            }
            step.set("type", json::Value::string(open_));
            if (!thought->thinking.empty()) {
                json::Value content = json::Value::object();
                content.set("type", json::Value::string("text"));
                content.set("text", json::Value::string(thought->thinking));
                json::Value delta = json::Value::object();
                delta.set("type", json::Value::string("thought_summary"));
                delta.set("content", std::move(content));
                json::Value ev = event_object("step.delta");
                ev.set("index", json::Value::integer(wire_next_));
                ev.set("delta", std::move(delta));
                initial_delta = std::move(ev);
            }
        } else if (const auto* call = std::get_if<ir::ToolUseBlock>(&block_start->block)) {
            if (call->id.empty() || call->name.empty()) return invalid("interactions: tool block requires id and name");
            auto parsed_input = json::parse_lossless(call->input);
            if (!parsed_input.ok() || !parsed_input->is_object()) return invalid("interactions: tool input must be a JSON object");
            call_blocks_seen_ = true;
            tool_input_ = call->input;
            fragments_.clear();
            open_ = "function_call";
            signature_ = call->signature.value_or("");
            step.set("type", json::Value::string("function_call"));
            step.set("id", json::Value::string(call->id));
            step.set("name", json::Value::string(call->name));
            step.set("arguments", json::Value::object());
        } else if (const auto* custom = std::get_if<ir::CustomToolUseBlock>(&block_start->block)) {
            custom_input_ = custom->input;
            fragments_.clear();
            open_ = "drop";
            call_blocks_seen_ = true;
            losses.push_back(make_loss("block", "type", "unsupported-semantic", "Interactions has no representation for this block"));
            return Conversion<std::vector<json::Value>>{std::move(events), std::move(losses)};
        } else if (const auto* compaction = std::get_if<ir::CompactionItemBlock>(&block_start->block)) {
            if (compaction->encrypted_content.empty()) return invalid("interactions: compaction item encrypted_content is required");
            open_ = "drop";
            block_kind_ = "other";
            losses.push_back(make_loss("events[" + std::to_string(ordinal) + "].block", "type", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC), std::string(ir::COMPACTION_ITEM_LOSS_DETAIL)));
            return Conversion<std::vector<json::Value>>{std::move(events), std::move(losses)};
        } else {
            open_ = "drop";
            if (block_kind_ == "apply_patch") call_blocks_seen_ = true;
            losses.push_back(make_loss("block", "type", "unsupported-semantic", "Interactions has no representation for this block"));
            return Conversion<std::vector<json::Value>>{std::move(events), std::move(losses)};
        }
        json::Value raw = event_object("step.start");
        raw.set("index", json::Value::integer(wire_next_));
        raw.set("step", std::move(step));
        events.push_back(std::move(raw));
        if (initial_delta.has_value()) events.push_back(std::move(*initial_delta));
    } else if (const auto* block_delta = std::get_if<ir::ContentBlockDelta>(&event)) {
        if (open_.empty() || block_delta->index != next_) return invalid("interactions: delta does not match open block");
        if (!delta_fits_block(block_kind_, block_delta->delta)) return invalid("interactions: delta type does not match the open block");
        if (open_ == "drop") {
            if (block_kind_ == "custom") {
                if (const auto* custom = std::get_if<ir::CustomToolInputDelta>(&block_delta->delta)) {
                    fragments_.push_back(custom->text);
                } else {
                    return invalid("interactions: delta type does not match the open block");
                }
            }
            return Conversion<std::vector<json::Value>>{std::move(events), std::move(losses)};
        }
        if (signature_seen_) return invalid("interactions: delta after signature");
        json::Value payload = json::Value::object();
        if (const auto* text = std::get_if<ir::TextDelta>(&block_delta->delta)) {
            payload.set("type", json::Value::string("text"));
            payload.set("text", json::Value::string(text->text));
        } else if (const auto* thought = std::get_if<ir::ThinkingDelta>(&block_delta->delta)) {
            payload.set("type", json::Value::string("thought_summary"));
            json::Value content = json::Value::object();
            content.set("type", json::Value::string("text"));
            content.set("text", json::Value::string(thought->text));
            payload.set("content", std::move(content));
        } else if (const auto* signature = std::get_if<ir::SignatureDelta>(&block_delta->delta)) {
            if (signature->signature.empty()) return invalid("interactions: signature delta requires a non-empty signature");
            signature_.clear();
            signature_seen_ = true;
            if (open_ == "function_call") {
                signature_pending_ = signature->signature;
                return Conversion<std::vector<json::Value>>{std::move(events), std::move(losses)};
            }
            payload.set("type", json::Value::string("thought_signature"));
            payload.set("signature", json::Value::string(signature->signature));
        } else if (const auto* arguments = std::get_if<ir::InputJsonDelta>(&block_delta->delta)) {
            fragments_.push_back(arguments->partial_json);
            payload.set("type", json::Value::string("arguments_delta"));
            payload.set("arguments", json::Value::string(arguments->partial_json));
        } else if (std::holds_alternative<ir::CitationDelta>(block_delta->delta)) {
            if (citation_lossed_) return Conversion<std::vector<json::Value>>{std::move(events), std::move(losses)};
            citation_lossed_ = true;
            losses.push_back(citation_loss());
            return Conversion<std::vector<json::Value>>{std::move(events), std::move(losses)};
        } else {
            return invalid("interactions: unsupported delta for the open block");
        }
        json::Value raw = event_object("step.delta");
        raw.set("index", json::Value::integer(wire_next_));
        raw.set("delta", std::move(payload));
        events.push_back(std::move(raw));
    } else if (const auto* block_stop = std::get_if<ir::ContentBlockStop>(&event)) {
        if (open_.empty() || block_stop->index != next_) return invalid("interactions: stop does not match open block");
        if (open_ == "drop") {
            if (block_kind_ == "custom" && !fragments_.empty()) {
                std::string joined;
                for (const auto& fragment : fragments_) joined += fragment;
                if (joined != custom_input_) return invalid("interactions: custom tool input does not match delta fragments");
            }
            next_ += 1;
            open_.clear();
            block_kind_.clear();
            citation_lossed_ = false;
            signature_.clear();
            signature_seen_ = false;
            custom_input_.clear();
            fragments_.clear();
            return Conversion<std::vector<json::Value>>{std::move(events), std::move(losses)};
        }
        if (open_ == "function_call") {
            ++calls_;
            std::string joined;
            for (const auto& fragment : fragments_) joined += fragment;
            if (!fragments_.empty() && joined != tool_input_) return invalid("interactions: tool input does not match delta fragments");
            if (fragments_.empty()) {
                json::Value delta = json::Value::object();
                delta.set("type", json::Value::string("arguments_delta"));
                delta.set("arguments", json::Value::string(tool_input_));
                json::Value fragment_event = event_object("step.delta");
                fragment_event.set("index", json::Value::integer(wire_next_));
                fragment_event.set("delta", std::move(delta));
                events.push_back(std::move(fragment_event));
            }
        }
        if (!signature_.empty()) {
            json::Value delta = json::Value::object();
            delta.set("type", json::Value::string("thought_signature"));
            delta.set("signature", json::Value::string(signature_));
            json::Value signed_event = event_object("step.delta");
            signed_event.set("index", json::Value::integer(wire_next_));
            signed_event.set("delta", std::move(delta));
            events.push_back(std::move(signed_event));
            signature_.clear();
        }
        if (!signature_pending_.empty()) {
            json::Value delta = json::Value::object();
            delta.set("type", json::Value::string("thought_signature"));
            delta.set("signature", json::Value::string(signature_pending_));
            json::Value signed_event = event_object("step.delta");
            signed_event.set("index", json::Value::integer(wire_next_));
            signed_event.set("delta", std::move(delta));
            events.push_back(std::move(signed_event));
            signature_pending_.clear();
        }
        json::Value raw = event_object("step.stop");
        raw.set("index", json::Value::integer(wire_next_));
        next_ += 1;
        wire_next_ += 1;
        open_.clear();
        block_kind_.clear();
        citation_lossed_ = false;
        signature_seen_ = false;
        events.push_back(std::move(raw));
    } else if (const auto* message = std::get_if<ir::MessageDelta>(&event)) {
        if (!open_.empty()) return invalid("interactions: message_delta with an open block");
        if (finished_) return invalid("interactions: duplicate message_delta");
        const ir::Terminal* companion = nullptr;
        if (opts_.terminal_facts && message->terminal.has_value()) {
            OXA_RETURN_IF_ERROR(ir::validate_usage(message->usage));
            OXA_RETURN_IF_ERROR(ir::validate_terminal(*message->terminal, message->stop_reason));
            companion = &*message->terminal;
            if (companion->category == ir::TERMINAL_REFUSAL) {
                finished_ = true;
                std::vector<ir::Loss> refusal_losses{ir::terminal_not_encodable_loss(*companion)};
                if (message->resumption.has_value()) {
                    refusal_losses.push_back(make_loss(
                        "stop_details.resumption", "resumption",
                        std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                        std::string(ir::RESUMPTION_LOSS_DETAIL)));
                }
                return Conversion<std::vector<json::Value>>{{}, std::move(refusal_losses)};
            }
            if (companion->category == ir::TERMINAL_REQUIRES_ACTION) {
                if (!call_blocks_seen_) {
                    return invalid(
                        "interactions: requires_action terminal has no call block");
                }
                if (calls_ == 0) {
                    finished_ = true;
                    std::vector<ir::Loss> action_losses{ir::terminal_not_encodable_loss(*companion)};
                    if (message->resumption.has_value()) {
                        action_losses.push_back(make_loss(
                            "stop_details.resumption", "resumption",
                            std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                            std::string(ir::RESUMPTION_LOSS_DETAIL)));
                    }
                    return Conversion<std::vector<json::Value>>{{}, std::move(action_losses)};
                }
            }
        }
        std::string status;
        if (companion != nullptr &&
            (companion->category == ir::TERMINAL_FAILED ||
             companion->category == ir::TERMINAL_CANCELLED ||
             companion->category == ir::TERMINAL_INCOMPLETE ||
             companion->category == ir::TERMINAL_BUDGET_EXCEEDED)) {
            status = companion->category == ir::TERMINAL_BUDGET_EXCEEDED
                         ? "incomplete"
                         : companion->category;
        } else if (message->stop_reason == ir::STOP_TOOL_USE) {
            if (calls_ == 0) return invalid("interactions: tool_use stream has no function call");
            status = "requires_action";
        } else if (message->stop_reason == ir::STOP_END_TURN) {
            if (calls_ > 0) return invalid("interactions: end_turn stream contains a function call");
            status = "completed";
        } else {
            return invalid("interactions: stop reason " + message->stop_reason + " cannot be encoded");
        }
        OXA_RETURN_IF_ERROR(ir::validate_usage(message->usage));
        json::Value usage = json::Value::object();
        usage.set("total_input_tokens", json::Value::integer(message->usage.input_tokens));
        usage.set("total_output_tokens", json::Value::integer(message->usage.output_tokens));
        json::Value interaction = json::Value::object();
        interaction.set("id", json::Value::string(id_));
        interaction.set("status", json::Value::string(status));
        interaction.set("usage", std::move(usage));
        json::Value raw = event_object("interaction.completed");
        raw.set("interaction", std::move(interaction));
        events.push_back(std::move(raw));
        auto usage_losses_ = usage_losses(message->usage);
        losses.insert(losses.end(), std::make_move_iterator(usage_losses_.begin()), std::make_move_iterator(usage_losses_.end()));
        if (message->resumption.has_value()) {
            losses.push_back(make_loss("stop_details.resumption", "resumption",
                                       std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                       std::string(ir::RESUMPTION_LOSS_DETAIL)));
        }
        finished_ = true;
    } else if (std::holds_alternative<ir::MessageDone>(event)) {
        if (!finished_) return invalid("interactions: message_done before message_delta");
        done_ = true;
    } else {
        return invalid("interactions: unsupported IR stream event");
    }
    return Conversion<std::vector<json::Value>>{std::move(events), std::move(losses)};
}

}  // namespace oxa::google::interactions
