#include "oxa/google/interactions.hpp"

#include "interactions_audit.hpp"
#include "interactions_internal.hpp"
#include "../json_source.hpp"
#include "loss_order.hpp"
#include <algorithm>
#include <optional>
#include <set>
#include <string>
#include <utility>
#include <variant>

namespace oxa::google::interactions {
namespace {

Status invalid(std::string message) { return Status(StatusCode::kInvalidArgument, std::move(message)); }

ir::Loss make_loss(std::string path, std::string field, std::string reason, std::string detail) {
    return ir::Loss{std::move(path), std::move(field), std::move(reason), std::move(detail)};
}

ir::Loss citation_loss_at(std::string path) {
    return make_loss(std::move(path), "citations", "unsupported-semantic", "Interactions has no text citation representation");
}

constexpr std::string_view AUDIO_UNSUPPORTED_DETAIL =
    "audio input has no representation on the target face";

bool audio_mime(std::string_view value) {
    static constexpr std::string_view prefix = "audio/";
    if (value.size() <= prefix.size()) return false;
    for (std::size_t i = 0; i < prefix.size(); ++i) {
        char c = value[i];
        if (c >= 'A' && c <= 'Z') c = static_cast<char>(c - 'A' + 'a');
        if (c != prefix[i]) return false;
    }
    return true;
}

using detail::audit_unknown;

bool server_step(std::string_view kind) {
    static const std::set<std::string_view> kinds{
        "google_search_call", "google_search_result", "code_execution_call", "code_execution_result",
        "file_search_call", "file_search_result", "url_context_call", "url_context_result",
        "google_maps_call", "google_maps_result", "mcp_server_tool_call", "mcp_server_tool_result",
        "retrieval_call", "retrieval_result", "processing_call", "processing_result"};
    return kinds.contains(kind);
}

bool step_kind(std::string_view kind) {
    return server_step(kind) || kind == "user_input" || kind == "model_output" || kind == "thought" || kind == "function_call" || kind == "function_result" || kind == "system_input";
}

bool content_kind(std::string_view kind) {
    return kind == "text" || kind == "image" || kind == "document" || kind == "audio" || kind == "video";
}

// Whether an object's `type` should project as a step rather than content.
// Known steps and any non-empty string type that is not a content kind project
// as steps, so an unknown step reports one loss instead of rejecting the whole
// input as an unknown content type.
bool step_like(const json::Value& value) {
    if (!value.is_object()) return false;
    const json::Value* type = value.get("type");
    if (type == nullptr || !type->is_string()) return false;
    const std::string& kind = type->as_string();
    return !kind.empty() && (step_kind(kind) || !content_kind(kind));
}

std::string raw_object(const json::Value& value) {
    const auto slice = value.raw_slice();
    return slice.empty() ? json::serialize(value) : std::string(slice);
}

// A value that is a JSON object, or a raw source span that parses to one. The
// encoder emits raw spans to preserve source bytes, so the decoder must accept
// them without a serialization round trip.
bool object_like(const json::Value& value) {
    if (value.is_object()) return true;
    if (value.is_raw()) {
        auto parsed = json::parse_lossless(value.as_raw_text());
        return parsed.ok() && parsed->is_object();
    }
    return false;
}

StatusOr<std::optional<ir::Block>> audio_content(const json::Value& item, const std::string& path, std::vector<ir::Loss>& losses) {
    const json::Value* data = item.get("data");
    const json::Value* uri = item.get("uri");
    if (data != nullptr && uri != nullptr) return invalid("interactions: " + path + " audio requires exactly one of data or uri");
    if (data == nullptr && uri == nullptr) return invalid("interactions: " + path + " audio requires data or uri");
    if (data != nullptr) {
        if (!data->is_string() || data->as_string().empty()) return invalid("interactions: " + path + " audio data must be a non-empty string");
        const json::Value* mime = item.get("mime_type");
        if (mime == nullptr || !mime->is_string() || !audio_mime(mime->as_string())) {
            return invalid("interactions: " + path + " audio mime_type must be a non-empty audio/* string");
        }
        audit_unknown(item, {"type", "data", "mime_type", "uri"}, path, losses);
        ir::AudioSource source;
        source.type = "inline";
        source.media_type = mime->as_string();
        source.data = data->as_string();
        return std::optional<ir::Block>{ir::Block{ir::AudioBlock{std::move(source)}}};
    }
    if (!uri->is_string() || uri->as_string().empty()) return invalid("interactions: " + path + " audio uri must be a non-empty string");
    if (const json::Value* mime = item.get("mime_type")) {
        if (!mime->is_string() || !audio_mime(mime->as_string())) {
            return invalid("interactions: " + path + " audio mime_type must be a non-empty audio/* string");
        }
    }
    losses.push_back(make_loss(path, "type", "unsupported-semantic", std::string(AUDIO_UNSUPPORTED_DETAIL)));
    return std::optional<ir::Block>{};
}

StatusOr<std::optional<ir::Block>> content_block(const json::Value& item, const std::string& path, std::vector<ir::Loss>& losses, bool response = false, bool input_audio = false, bool user = true) {
    if (!item.is_object() || item.get("type") == nullptr || !item.get("type")->is_string()) return invalid("interactions: " + path + " content type is required");
    const std::string& kind = item.get("type")->as_string();
    if (response && (kind == "image" || kind == "document" || kind == "audio" || kind == "video")) {
        // Interactions media is request-side only in this face.
        losses.push_back(make_loss(path, "type", "unsupported-semantic", "Interactions media is request-side only and has no response representation"));
        return std::optional<ir::Block>{};
    }
    if (kind == "audio" && input_audio) {
        if (!user) {
            losses.push_back(make_loss(path, "type", "unsupported-semantic", std::string(AUDIO_UNSUPPORTED_DETAIL)));
            return std::optional<ir::Block>{};
        }
        return audio_content(item, path, losses);
    }
    if (kind == "text") {
        if (item.get("text") == nullptr || !item.get("text")->is_string()) return invalid("interactions: " + path + " text is required");
        if (item.get("annotations") != nullptr) losses.push_back(make_loss(path + ".annotations", "annotations", "unmapped-field", "Interactions text annotations have no IR equivalent"));
        audit_unknown(item, {"type", "text", "annotations"}, path, losses);
        return std::optional<ir::Block>{ir::TextBlock{item.get("text")->as_string()}};
    }
    if (kind == "image") {
        if (item.get("uri") != nullptr) {
            losses.push_back(make_loss(path, "type", "unsupported-semantic", "Interactions image URI has no supported IR representation"));
            return std::optional<ir::Block>{};
        }
        const auto* image_data = item.get("data");
        const auto* image_mime = item.get("mime_type");
        if (image_data == nullptr || !image_data->is_string() || image_data->as_string().empty() ||
            image_mime == nullptr || !image_mime->is_string() || image_mime->as_string().empty()) {
            return invalid("interactions: " + path + " image requires data and mime_type");
        }
        audit_unknown(item, {"type", "data", "mime_type", "uri"}, path, losses);
        return std::optional<ir::Block>{ir::ImageBlock{image_mime->as_string(), image_data->as_string(), std::nullopt}};
    }
    if (kind == "document") {
        if (item.get("uri") != nullptr || item.get("mime_type") == nullptr || !item.get("mime_type")->is_string() || item.get("mime_type")->as_string() != "application/pdf" || item.get("data") == nullptr || !item.get("data")->is_string() || item.get("data")->as_string().empty()) {
            losses.push_back(make_loss(path, "type", "unsupported-semantic", "Interactions document has no supported IR representation"));
            return std::optional<ir::Block>{};
        }
        audit_unknown(item, {"type", "data", "mime_type", "uri"}, path, losses);
        return std::optional<ir::Block>{ir::DocumentBlock{std::string("application/pdf"), item.get("data")->as_string(), std::nullopt, std::nullopt}};
    }
    losses.push_back(make_loss(path, "type", "unsupported-semantic", kind == "audio" || kind == "video" ? "Interactions media has no supported IR representation" : "Interactions content has no supported IR representation"));
    return std::optional<ir::Block>{};
}

StatusOr<std::vector<ir::Block>> content_list(const json::Value* value, const std::string& path, std::vector<ir::Loss>& losses, bool response = false, bool input_audio = false, bool user = true) {
    std::vector<ir::Block> blocks;
    if (value == nullptr) return blocks;
    if (!value->is_array()) return invalid("interactions: " + path + " must be an array");
    for (std::size_t i = 0; i < value->as_array().size(); ++i) {
        auto block = content_block(value->as_array()[i], path + "[" + std::to_string(i) + "]", losses, response, input_audio, user);
        if (!block.ok()) return block.status();
        if (block->has_value()) blocks.push_back(std::move(**block));
    }
    return blocks;
}

StatusOr<ir::Block> thought_block(const json::Value& step, const std::string& path, std::vector<ir::Loss>& losses) {
    std::string thinking;
    if (const json::Value* summary = step.get("summary")) {
        if (!summary->is_array()) return invalid("interactions: " + path + " summary must be an array");
        for (std::size_t i = 0; i < summary->as_array().size(); ++i) {
            const json::Value& item = summary->as_array()[i];
            if (item.get("type") == nullptr || !item.get("type")->is_string() || item.get("type")->as_string() != "text") {
                losses.push_back(make_loss(path + ".summary[" + std::to_string(i) + "]", "type", "unsupported-semantic", "Interactions thought summary has no supported IR representation"));
                continue;
            }
            if (item.get("text") == nullptr || !item.get("text")->is_string()) return invalid("interactions: " + path + ".summary[" + std::to_string(i) + "] text is required");
            audit_unknown(item, {"type", "text"}, path + ".summary[" + std::to_string(i) + "]", losses);
            thinking += item.get("text")->as_string();
        }
    }
    std::optional<std::string> signature;
    if (const json::Value* raw = step.get("signature")) {
        if (!raw->is_null()) {
            if (!raw->is_string()) return invalid("interactions: " + path + " signature must be a string");
            signature = raw->as_string();
        }
    }
    if (thinking.empty() && !signature.has_value()) return invalid("interactions: " + path + " thought requires summary text or a signature");
    audit_unknown(step, {"type", "summary", "signature"}, path, losses);
    ir::ThinkingBlock block;
    block.thinking = std::move(thinking);
    block.signature = std::move(signature);
    return ir::Block{std::move(block)};
}

StatusOr<ir::ToolUseBlock> function_call(const json::Value& step, const std::string& path, std::vector<ir::Loss>& losses) {
    const json::Value* id = step.get("id");
    const json::Value* name = step.get("name");
    const json::Value* args = step.get("arguments");
    if (id == nullptr || !id->is_string() || id->as_string().empty() || name == nullptr || !name->is_string() || name->as_string().empty() || args == nullptr || !object_like(*args)) {
        return invalid("interactions: " + path + " function_call requires id, name, and object arguments");
    }
    if (args->raw_slice().empty()) {
        losses.push_back(make_loss(path, "arguments", "degraded", "Interactions function_call arguments have no source JSON text"));
    }
    audit_unknown(step, {"type", "id", "name", "arguments"}, path, losses);
    return ir::ToolUseBlock{id->as_string(), name->as_string(), raw_object(*args)};
}

void append_block(std::vector<ir::Message>& messages, std::string role, ir::Block block) {
    if (!messages.empty() && messages.back().role == role) {
        messages.back().content.push_back(std::move(block));
        return;
    }
    ir::Message message;
    message.role = std::move(role);
    message.content.push_back(std::move(block));
    messages.push_back(std::move(message));
}

void append_blocks(std::vector<ir::Message>& messages, const std::string& role, std::vector<ir::Block> blocks) {
    if (!messages.empty() && messages.back().role == role) {
        for (auto& block : blocks) messages.back().content.push_back(std::move(block));
        return;
    }
    ir::Message message;
    message.role = role;
    message.content = std::move(blocks);
    messages.push_back(std::move(message));
}

StatusOr<ir::ToolChangeGroup> decode_system_input(
    const json::Value& step, const std::string& path, std::size_t message_index,
    std::vector<ir::Loss>& losses, bool input_audio) {
    ir::ToolChangeGroup group;
    group.message_index = message_index;
    group.content_index = -1;
    if (const json::Value* content = step.get("content")) {
        if (!content->is_array()) return invalid("interactions: " + path + ".content must be an array");
        for (std::size_t i = 0; i < content->as_array().size(); ++i) {
            const std::string item_path = path + ".content[" + std::to_string(i) + "]";
            // A system_input is not user content, so an audio item always takes
            // the N-IX-4 drop detail regardless of the input-audio option.
            const json::Value& entry = content->as_array()[i];
            const json::Value* entry_type = entry.is_object() ? entry.get("type") : nullptr;
            if (entry_type != nullptr && entry_type->is_string() && entry_type->as_string() == "audio") {
                losses.push_back(make_loss(item_path, "type", "unsupported-semantic",
                                           "Interactions media has no supported IR representation"));
                continue;
            }
            auto block = content_block(entry, item_path, losses, false, input_audio, false);
            if (!block.ok()) return block.status();
            if (!block->has_value()) continue;
            if (const auto* text = std::get_if<ir::TextBlock>(&**block)) {
                ir::ToolChangePart part;
                part.type = "text";
                part.text = text->text;
                group.parts.push_back(std::move(part));
            } else {
                losses.push_back(make_loss(item_path, "type", "unsupported-semantic", "Interactions system_input content has no supported IR representation"));
            }
        }
    }
    if (const json::Value* removed = step.get("removed_tools")) {
        if (!removed->is_array()) return invalid("interactions: " + path + ".removed_tools must be an array");
        for (std::size_t i = 0; i < removed->as_array().size(); ++i) {
            const std::string item_path = path + ".removed_tools[" + std::to_string(i) + "]";
            const json::Value& entry = removed->as_array()[i];
            if (!entry.is_object()) return invalid("interactions: " + item_path + " must be an object");
            const json::Value* type = entry.get("type");
            if (type == nullptr || !type->is_string() || type->as_string() != "function") {
                return invalid("interactions: " + item_path + " requires type function");
            }
            const json::Value* name = entry.get("name");
            if (name == nullptr || !name->is_string() || name->as_string().empty()) {
                return invalid("interactions: " + item_path + " requires a non-empty name");
            }
            audit_unknown(entry, {"type", "name"}, item_path, losses);
            ir::ToolChangePart part;
            part.type = "tool_change";
            ir::ToolChange change;
            change.op = "remove";
            ir::ToolChangeRef ref;
            ref.type = "tool_reference";
            ref.name = name->as_string();
            change.ref = std::move(ref);
            part.change = std::move(change);
            group.parts.push_back(std::move(part));
        }
    }
    if (const json::Value* added = step.get("added_tools")) {
        if (!added->is_array()) return invalid("interactions: " + path + ".added_tools must be an array");
        for (std::size_t i = 0; i < added->as_array().size(); ++i) {
            const std::string item_path = path + ".added_tools[" + std::to_string(i) + "]";
            const json::Value& entry = added->as_array()[i];
            if (!entry.is_object()) return invalid("interactions: " + item_path + " must be an object");
            const json::Value* type = entry.get("type");
            if (type == nullptr || !type->is_string() || type->as_string() != "function") {
                losses.push_back(make_loss(item_path, "type", "unsupported-semantic", "Interactions tool has no supported IR representation"));
                continue;
            }
            const json::Value* name = entry.get("name");
            if (name == nullptr || !name->is_string() || name->as_string().empty()) {
                return invalid("interactions: " + item_path + " function requires a name");
            }
            const json::Value* parameters = entry.get("parameters");
            if (parameters == nullptr || !object_like(*parameters)) {
                return invalid("interactions: " + item_path + " parameters must be an object");
            }
            ir::Tool tool;
            tool.name = name->as_string();
            if (const json::Value* description = entry.get("description")) {
                if (!description->is_string()) return invalid("interactions: " + item_path + " description must be a string");
                tool.description = description->as_string();
                tool.has_description = true;
            }
            if (parameters->is_raw()) {
                auto parsed = json::parse_lossless(parameters->as_raw_text());
                if (!parsed.ok()) return parsed.status();
                tool.input_schema = std::move(*parsed);
            } else {
                tool.input_schema = *parameters;
            }
            audit_unknown(entry, {"type", "name", "description", "parameters"}, item_path, losses);
            ir::ToolChangePart part;
            part.type = "tool_change";
            ir::ToolChange change;
            change.op = "add";
            change.tool = std::move(tool);
            part.change = std::move(change);
            group.parts.push_back(std::move(part));
        }
    }
    audit_unknown(step, {"type", "content", "added_tools", "removed_tools"}, path, losses);
    return group;
}

Status apply_step(const json::Value& step, const std::string& path, std::vector<ir::Message>& messages,
                  std::vector<ir::ToolChangeGroup>& groups, std::vector<ir::Loss>& losses,
                  bool& projected, bool input_audio = false, std::string_view prev_kind = "") {
    projected = false;
    if (!step.is_object() || step.get("type") == nullptr || !step.get("type")->is_string()) return invalid("interactions: " + path + " step type is required");
    const std::string& kind = step.get("type")->as_string();
    if (kind == "user_input" || kind == "model_output") {
        auto blocks = content_list(step.get("content"), path + ".content", losses, false, input_audio, kind == "user_input");
        if (!blocks.ok()) return blocks.status();
        if (!blocks->empty()) {
            projected = true;
            audit_unknown(step, {"type", "content"}, path, losses);
            if (kind == "model_output") {
                append_blocks(messages, "assistant", std::move(*blocks));
            } else if (prev_kind == "function_result" && !messages.empty() && messages.back().role == "user") {
                // Join the open user message only inside a tool turn; two plain
                // user messages stay separate.
                append_blocks(messages, "user", std::move(*blocks));
            } else {
                ir::Message message;
                message.role = "user";
                message.content = std::move(*blocks);
                messages.push_back(std::move(message));
            }
        }
        return Status();
    }
    if (kind == "thought") {
        auto block = thought_block(step, path, losses);
        if (!block.ok()) return block.status();
        append_block(messages, "assistant", std::move(*block));
        projected = true;
        return Status();
    }
    if (kind == "function_call") {
        auto block = function_call(step, path, losses);
        if (!block.ok()) return block.status();
        append_block(messages, "assistant", std::move(*block));
        projected = true;
        return Status();
    }
    if (kind == "function_result") {
        const json::Value* call_id = step.get("call_id");
        const json::Value* result = step.get("result");
        if (call_id == nullptr || !call_id->is_string() || call_id->as_string().empty()) return invalid("interactions: " + path + " function_result requires call_id");
        if (result == nullptr || !result->is_string()) {
            losses.push_back(make_loss(path + ".result", "result", "unsupported-semantic", "Interactions function result value has no supported IR representation"));
            return Status();
        }
        bool is_error = false;
        if (const json::Value* flag = step.get("is_error")) {
            if (!flag->is_bool()) return invalid("interactions: " + path + " is_error must be a boolean");
            is_error = flag->as_bool();
        }
        audit_unknown(step, {"type", "call_id", "result", "is_error"}, path, losses);
        ir::ToolResultBlock tool_result{call_id->as_string(), {ir::BlockHolder{ir::TextBlock{result->as_string()}}}, is_error};
        append_block(messages, "user", std::move(tool_result));
        projected = true;
        return Status();
    }
    if (kind == "system_input") {
        auto group = decode_system_input(step, path, messages.size(), losses, input_audio);
        if (!group.ok()) return group.status();
        groups.push_back(std::move(*group));
        return Status();
    }
    losses.push_back(make_loss(path, "type", "unsupported-semantic", server_step(kind) ? "Interactions server tool step has no IR equivalent" : "Interactions step has no supported IR representation"));
    return Status();
}

Status validate_pairs(const std::vector<ir::Message>& messages) {
    std::size_t i = 0;
    while (i < messages.size()) {
        std::vector<std::string> calls;
        for (const ir::Block& block : messages[i].content) if (const auto* call = std::get_if<ir::ToolUseBlock>(&block)) calls.push_back(call->id);
        if (calls.empty()) {
            for (const ir::Block& block : messages[i].content) {
                if (std::get_if<ir::ToolResultBlock>(&block) != nullptr) return invalid("interactions: tool result does not answer the immediately preceding assistant message");
            }
            ++i;
            continue;
        }
        {
            std::set<std::string> seen;
            for (const auto& id : calls) if (id.empty() || !seen.insert(id).second) return invalid("interactions: duplicate or empty function call id");
        }
        std::vector<std::string> results;
        if (i + 1 < messages.size() && messages[i + 1].role == "user") {
            for (const ir::Block& block : messages[i + 1].content) if (const auto* result = std::get_if<ir::ToolResultBlock>(&block)) results.push_back(result->tool_use_id);
        }
        if (results != calls) return invalid("interactions: function results do not match the preceding calls");
        i += 2;
    }
    return Status();
}
StatusOr<std::vector<ir::Message>> decode_input(const json::Value& input, std::vector<ir::Loss>& losses,
                                                 std::vector<ir::ToolChangeGroup>& groups,
                                                 bool input_audio = false) {
    if (input.is_string()) {
        ir::Message message;
        message.role = "user";
        message.content.push_back(ir::TextBlock{input.as_string()});
        return std::vector<ir::Message>{std::move(message)};
    }
    if (input.is_object()) {
        if (step_like(input)) {
            if (input.get("type") != nullptr && input.get("type")->is_string() && input.get("type")->as_string() == "system_input") {
                return invalid("interactions: input cannot begin with a system_input step");
            }
            std::vector<ir::Message> messages;
            bool projected = false;
            if (Status status = apply_step(input, "input", messages, groups, losses, projected, input_audio); !status.ok()) return status;
            if (messages.empty()) return invalid("interactions: input has no representable content");
            return messages;
        }
        auto block = content_block(input, "input", losses, false, input_audio, true);
        if (!block.ok()) return block.status();
        if (!block->has_value()) return invalid("interactions: input has no representable content");
        ir::Message message;
        message.role = "user";
        message.content.push_back(std::move(**block));
        return std::vector<ir::Message>{std::move(message)};
    }
    if (!input.is_array() || input.as_array().empty()) return invalid("interactions: input is empty");
    if (step_like(input.as_array()[0])) {
        std::vector<ir::Message> messages;
        std::string prev_kind;
        for (std::size_t i = 0; i < input.as_array().size(); ++i) {
            const json::Value& item = input.as_array()[i];
            if (i == 0 && item.get("type") != nullptr && item.get("type")->is_string() && item.get("type")->as_string() == "system_input") {
                return invalid("interactions: input[0] cannot be a system_input step");
            }
            bool projected = false;
            if (Status status = apply_step(item, "input[" + std::to_string(i) + "]", messages, groups, losses, projected, input_audio, prev_kind); !status.ok()) return status;
            const json::Value* type = item.get("type");
            // Only a step that projected IR content advances the joining
            // history; dropped steps stay transparent to the same-side run.
            if (projected && type != nullptr && type->is_string()) prev_kind = type->as_string();
        }
        if (messages.empty()) return invalid("interactions: input has no representable content");
        return messages;
    }
    auto blocks = content_list(&input, "input", losses, false, input_audio, true);
    if (!blocks.ok()) return blocks.status();
    if (blocks->empty()) return invalid("interactions: input has no representable content");
    ir::Message message;
    message.role = "user";
    message.content = std::move(*blocks);
    return std::vector<ir::Message>{std::move(message)};
}

double as_number(const json::Value& value) { return value.is_int() ? static_cast<double>(value.as_int()) : value.as_double(); }

json::Value text_item(const std::string& text) {
    json::Value item = json::Value::object();
    item.set("type", json::Value::string("text"));
    item.set("text", json::Value::string(text));
    return item;
}

}  // namespace

StatusOr<Conversion<ir::Request>> decode_request(const json::Value& wire, const Options& opts) {
    if (!wire.is_object()) return invalid("interactions: request must be an object");
    const json::Value* model = wire.get("model");
    const json::Value* input = wire.get("input");
    if (model == nullptr || !model->is_string() || model->as_string().empty()) return invalid("interactions: request model is required");
    if (input == nullptr) return invalid("interactions: input is required");
    std::vector<ir::Loss> losses;
    std::vector<ir::ToolChangeGroup> groups;
    auto messages = decode_input(*input, losses, groups, opts.input_audio);
    if (!messages.ok()) return messages.status();
    // INV-2: the projection must start with a user message. Interactions has
    // no web-search history exception, so an assistant-first projection is invalid.
    if (messages->empty() || (*messages)[0].role != "user") return invalid("interactions: input must begin with a user message (INV-2)");
    if (Status status = validate_pairs(*messages); !status.ok()) return status;
    ir::Request request;
    request.model = opts.model_map.map(model->as_string());
    request.messages = std::move(*messages);
    request.tool_change_groups = std::move(groups);
    if (const json::Value* system = wire.get("system_instruction")) {
        if (!system->is_string()) return invalid("interactions: system_instruction must be a string");
        request.system.push_back(ir::TextBlock{system->as_string()});
    }
    if (const json::Value* tools = wire.get("tools")) {
        if (!tools->is_array()) return invalid("interactions: tools must be an array");
        std::vector<ir::Tool> decoded;
        for (std::size_t i = 0; i < tools->as_array().size(); ++i) {
            const json::Value& tool = tools->as_array()[i];
            if (!tool.is_object()) {
                return invalid("interactions: tools[" + std::to_string(i) + "] must be an object");
            }
            if (tool.get("type") == nullptr || !tool.get("type")->is_string() || tool.get("type")->as_string() != "function") {
                losses.push_back(make_loss("tools[" + std::to_string(i) + "]", "type", "unsupported-semantic", "Interactions tool has no supported IR representation"));
                continue;
            }
            const json::Value* name = tool.get("name");
            if (name == nullptr || !name->is_string() || name->as_string().empty()) return invalid("interactions: tools[" + std::to_string(i) + "] function requires a name");
            const json::Value* parameters = tool.get("parameters");
            if (parameters == nullptr || !object_like(*parameters)) return invalid("interactions: tools[" + std::to_string(i) + "] parameters must be an object");
            // Parse raw parameters back to a real object so the IR value passes
            // every object-typed consumer; the source span survives the copy, so
            // encoding still re-emits the original spelling (spec/22 N-IX-8).
            ir::Tool out;
            out.name = name->as_string();
            if (const json::Value* description = tool.get("description")) {
                if (!description->is_string()) return invalid("interactions: tools[" + std::to_string(i) + "] description must be a string");
                out.description = description->as_string();
                out.has_description = true;
            }
            if (parameters->is_raw()) {
                auto parsed = json::parse_lossless(parameters->as_raw_text());
                if (!parsed.ok()) return parsed.status();
                out.input_schema = std::move(*parsed);
            } else {
                out.input_schema = *parameters;
            }
            audit_unknown(tool, {"type", "name", "description", "parameters"}, "tools[" + std::to_string(i) + "]", losses);
            decoded.push_back(std::move(out));
        }
        request.tools = std::move(decoded);
    }
    ir::Params params;
    bool has_params = false;
    if (const json::Value* generation = wire.get("generation_config")) {
        if (!generation->is_object()) return invalid("interactions: generation_config must be an object");
        if (const json::Value* temperature = generation->get("temperature")) {
            if (!temperature->is_number()) return invalid("interactions: temperature must be a number");
            params.temperature = as_number(*temperature);
            has_params = true;
        }
        if (const json::Value* top_p = generation->get("top_p")) {
            if (!top_p->is_number()) return invalid("interactions: top_p must be a number");
            params.top_p = as_number(*top_p);
            has_params = true;
        }
        if (const json::Value* max_tokens = generation->get("max_output_tokens")) {
            if (!max_tokens->is_int()) return invalid("interactions: max_output_tokens must be an integer");
            params.max_tokens = max_tokens->as_int();
            has_params = true;
        }
        if (const json::Value* stops = generation->get("stop_sequences")) {
            if (!stops->is_array()) return invalid("interactions: stop_sequences must be an array of strings");
            std::vector<std::string> values;
            for (const json::Value& stop : stops->as_array()) {
                if (!stop.is_string()) return invalid("interactions: stop_sequences must be an array of strings");
                values.push_back(stop.as_string());
            }
            params.stop_sequences = std::move(values);
            has_params = true;
        }
        if (const json::Value* choice = generation->get("tool_choice")) {
            if (!choice->is_string() && !choice->is_object()) return invalid("interactions: tool_choice must be a string or an object");
            if (choice->is_string()) {
                const std::string& mode = choice->as_string();
                if (mode == "auto" || mode == "any" || mode == "none") request.tool_choice = ir::ToolChoice{mode};
                else if (mode == "validated") {
                    losses.push_back(make_loss("generation_config.tool_choice", "tool_choice", "degraded", "validated tool choice degrades to auto"));
                    request.tool_choice = ir::ToolChoice{"auto"};
                } else return invalid("interactions: tool_choice " + mode + " is not supported");
            } else {
                if (choice->get("allowed_tools") == nullptr) return invalid("interactions: tool_choice object requires allowed_tools");
                for (const auto& [key, _] : choice->as_object()) {
                    if (key != "allowed_tools") losses.push_back(make_loss("generation_config.tool_choice." + key, key, "unmapped-field", "Interactions " + key + " has no IR equivalent"));
                }
                losses.push_back(make_loss("generation_config.tool_choice", "tool_choice", "degraded", "allowed tools degrade to auto"));
                request.tool_choice = ir::ToolChoice{"auto"};
            }
        }
        for (const auto& [key, _] : generation->as_object()) {
            if (key != "temperature" && key != "top_p" && key != "max_output_tokens" && key != "stop_sequences" && key != "tool_choice") {
                losses.push_back(make_loss("generation_config." + key, key, "unmapped-field", "Interactions " + key + " has no IR equivalent"));
            }
        }
    }
    if (const json::Value* format = wire.get("response_format")) {
        if (format->is_array()) {
            losses.push_back(make_loss("response_format", "type", "unsupported-semantic", "Interactions response format has no supported IR representation"));
        } else if (!format->is_object()) {
            return invalid("interactions: response_format must be an object or an array");
        } else if (format->get("type") == nullptr || !format->get("type")->is_string() || format->get("type")->as_string() != "text") {
            losses.push_back(make_loss("response_format", "type", "unsupported-semantic", "Interactions response format has no supported IR representation"));
        } else if (format->get("mime_type") != nullptr && format->get("mime_type")->is_string() && format->get("mime_type")->as_string() == "application/json") {
            audit_unknown(*format, {"type", "mime_type", "schema"}, "response_format", losses);
            ir::ResponseFormat response_format;
            if (const json::Value* schema = format->get("schema")) {
                // Accept a raw JSON span (our own encoder emits one to preserve
                // the source text) as long as it parses to an object; store a
                // plain object that still carries the source span for re-encode.
                if (schema->is_raw()) {
                    auto parsed = json::parse_lossless(schema->as_raw_text());
                    if (!parsed.ok() || !parsed->is_object()) return invalid("interactions: response_format schema must be an object");
                    response_format.type = "json_schema";
                    response_format.schema = *parsed;
                } else if (schema->is_object()) {
                    response_format.type = "json_schema";
                    response_format.schema = *schema;
                } else {
                    return invalid("interactions: response_format schema must be an object");
                }
            } else response_format.type = "json_object";
            params.response_format = std::move(response_format);
            has_params = true;
        } else if (format->get("mime_type") == nullptr || (format->get("mime_type")->is_string() && format->get("mime_type")->as_string() == "text/plain")) {
            audit_unknown(*format, {"type", "mime_type", "schema"}, "response_format", losses);
            ir::ResponseFormat text_format;
            text_format.type = "text";
            params.response_format = std::move(text_format);
            has_params = true;
        } else losses.push_back(make_loss("response_format.mime_type", "mime_type", "unmapped-value", "Interactions response MIME type has no IR equivalent"));
    }
    if (has_params) request.params = std::move(params);
    if (const json::Value* previous = wire.get("previous_interaction_id")) {
        if (!previous->is_string() || previous->as_string().empty()) return invalid("interactions: previous_interaction_id must be a non-empty string");
        ir::NativeAnnotation annotation;
        annotation.source = "google";
        annotation.kind = "previous_interaction_id";
        annotation.value = json::serialize(*previous);
        annotation.omission = ir::NativeOmission{"previous_interaction_id", "unsupported-semantic", std::string("Interactions previous_interaction_id has no target equivalent")};
        request.native.push_back(std::move(annotation));
        losses.push_back(make_loss("previous_interaction_id", "previous_interaction_id", "unsupported-semantic", "Interactions previous_interaction_id does not include conversation history"));
    }
    if (wire.get("store") != nullptr) losses.push_back(make_loss("store", "store", "unmapped-field", "Interactions store has no IR equivalent"));
    if (wire.get("response_mime_type") != nullptr) losses.push_back(make_loss("response_mime_type", "response_mime_type", "unmapped-field", "Interactions response_mime_type is deprecated and has no IR equivalent"));
    if (wire.get("response_modalities") != nullptr) losses.push_back(make_loss("response_modalities", "response_modalities", "unmapped-field", "Interactions response_modalities is deprecated and has no IR equivalent"));
    for (const auto& [key, _] : wire.as_object()) {
        if (key != "model" && key != "system_instruction" && key != "input" && key != "tools" && key != "generation_config" && key != "response_format" && key != "previous_interaction_id" && key != "store" && key != "response_mime_type" && key != "response_modalities") {
            losses.push_back(make_loss(key, key, "unmapped-field", "Interactions " + key + " has no IR equivalent"));
        }
    }
    oxa::google::detail::order_losses_by_source(wire, losses);
    return Conversion<ir::Request>{std::move(request), std::move(losses)};
}

StatusOr<Conversion<ir::Response>> decode_response(const json::Value& wire, const Options& opts) {
    if (!wire.is_object()) return invalid("interactions: response must be an object");
    const json::Value* id = wire.get("id");
    const json::Value* model = wire.get("model");
    const json::Value* status_value = wire.get("status");
    if (id == nullptr || !id->is_string() || id->as_string().empty() || model == nullptr || !model->is_string() || model->as_string().empty() || status_value == nullptr || !status_value->is_string() || status_value->as_string().empty()) {
        return invalid("interactions: response id, model, and status are required");
    }
    std::vector<ir::Loss> losses;
    std::vector<ir::Block> content;
    int calls = 0;
    if (const json::Value* steps = wire.get("steps")) {
        if (!steps->is_array()) return invalid("interactions: steps must be an array");
        for (std::size_t i = 0; i < steps->as_array().size(); ++i) {
            const json::Value& step = steps->as_array()[i];
            if (!step.is_object() || step.get("type") == nullptr || !step.get("type")->is_string()) return invalid("interactions: steps[" + std::to_string(i) + "] step type is required");
            const std::string kind = step.get("type")->as_string();
            const std::string path = "steps[" + std::to_string(i) + "]";
            if (kind == "user_input" || kind == "function_result") return invalid("interactions: " + path + " " + kind + " is not response content");
            if (kind == "model_output") {
                auto blocks = content_list(step.get("content"), path + ".content", losses, true);
                if (!blocks.ok()) return blocks.status();
                audit_unknown(step, {"type", "content"}, path, losses);
                content.insert(content.end(), std::make_move_iterator(blocks->begin()), std::make_move_iterator(blocks->end()));
            } else if (kind == "thought") {
                auto block = thought_block(step, path, losses);
                if (!block.ok()) return block.status();
                content.push_back(std::move(*block));
            } else if (kind == "function_call") {
                auto block = function_call(step, path, losses);
                if (!block.ok()) return block.status();
                content.push_back(std::move(*block));
                ++calls;
            } else losses.push_back(make_loss(path, "type", "unsupported-semantic", server_step(kind) ? "Interactions server tool step has no IR equivalent" : "Interactions step has no supported IR representation"));
        }
    }
    const std::string& status = status_value->as_string();
    std::string stop;
    if (status == "completed") { if (calls != 0) return invalid("interactions: completed response contains a function call"); stop = "end_turn"; }
    else if (status == "requires_action") { if (calls == 0) return invalid("interactions: requires_action response has no function call"); stop = "tool_use"; }
    else if (status == "in_progress" || status == "queued") return invalid("interactions: status " + status + " is not a completed response");
    else { losses.push_back(make_loss("status", "status", "unmapped-value", "unmapped interaction status " + status)); stop = "other"; }
    ir::Response response;
    response.id = id->as_string();
    response.model = opts.model_map.map(model->as_string());
    response.content = std::move(content);
    response.stop_reason = std::move(stop);
    if (const json::Value* usage = wire.get("usage")) {
        if (!usage->is_object()) return invalid("interactions: usage must be an object");
        if (usage->get("total_input_tokens") != nullptr) {
            if (!usage->get("total_input_tokens")->is_int()) return invalid("interactions: usage total_input_tokens must be an integer");
            response.usage.input_tokens = usage->get("total_input_tokens")->as_int();
        }
        if (usage->get("total_output_tokens") != nullptr) {
            if (!usage->get("total_output_tokens")->is_int()) return invalid("interactions: usage total_output_tokens must be an integer");
            response.usage.output_tokens = usage->get("total_output_tokens")->as_int();
        }
        for (const auto& [key, _] : usage->as_object()) {
            if (key == "total_thought_tokens") losses.push_back(make_loss("usage.total_thought_tokens", key, "unmapped-field", "Interactions total_thought_tokens has no confirmed IR equivalent"));
            else if (key != "total_input_tokens" && key != "total_output_tokens") losses.push_back(make_loss("usage." + key, key, "unmapped-field", "Interactions usage field " + key + " has no IR equivalent"));
        }
    }
    for (const auto& [key, _] : wire.as_object()) {
        if (key == "id" || key == "model" || key == "status" || key == "steps" ||
            key == "usage" || key == "output_text") {
            continue;
        }
        losses.push_back(make_loss(key, key, "unmapped-field",
                                   "Interactions " + key + " has no IR equivalent"));
    }
    oxa::google::detail::order_losses_by_source(wire, losses);
    return Conversion<ir::Response>{std::move(response), std::move(losses)};
}

StatusOr<ir::SignatureConversion<ir::Response>> decode_response_with_signature_bindings(
    const json::Value& wire, const Options& opts) {
    OXA_ASSIGN_OR_RETURN(auto conversion, decode_response(wire, opts));
    auto bindings = ir::response_signature_bindings(conversion.value,
                                                    ir::SIGNATURE_ORIGIN_INTERACTIONS);
    return ir::SignatureConversion<ir::Response>{std::move(conversion.value), std::move(bindings),
                                                 std::move(conversion.losses)};
}

StatusOr<ir::TerminalConversion<ir::Response>> decode_response_with_terminal(
    const json::Value& wire, const Options& opts) {
    OXA_ASSIGN_OR_RETURN(auto conversion, decode_response(wire, opts));
    const Status usage_status = ir::validate_usage(conversion.value.usage);
    if (!usage_status.ok()) {
        return invalid("interactions: " + std::string(usage_status.message()));
    }
    std::optional<ir::Terminal> terminal;
    if (const json::Value* status_value = wire.get("status");
        status_value != nullptr && status_value->is_string()) {
        const std::string status = status_value->as_string();
        const bool known =
            status == "completed" || status == "requires_action" ||
            status == "failed" || status == "cancelled" ||
            status == "incomplete" || status == "budget_exceeded";
        if (known) {
            terminal = ir::Terminal{status, status};
        }
    }
    return ir::TerminalConversion<ir::Response>{
        std::move(conversion.value), std::move(terminal),
        std::move(conversion.losses)};
}

// Reports each annotation the Interactions face cannot carry (N-IX-23).
static void native_annotation_losses(const std::vector<ir::NativeAnnotation>& native,
                                     const std::string& base_path,
                                     std::vector<ir::Loss>& losses) {
    for (std::size_t k = 0; k < native.size(); ++k) {
        losses.push_back(make_loss(base_path + "[" + std::to_string(k) + "]", native[k].kind,
                                   "unmapped-field",
                                   "Interactions has no native annotation representation"));
    }
}

// Returns the native annotations of a block host that carries them, else nullptr.
static const std::vector<ir::NativeAnnotation>* block_native_annotations(const ir::Block& block) {
    if (const auto* b = std::get_if<ir::TextBlock>(&block)) return &b->native;
    if (const auto* b = std::get_if<ir::ThinkingBlock>(&block)) return &b->native;
    if (const auto* b = std::get_if<ir::ImageBlock>(&block)) return &b->native;
    if (const auto* b = std::get_if<ir::DocumentBlock>(&block)) return &b->native;
    if (const auto* b = std::get_if<ir::ToolUseBlock>(&block)) return &b->native;
    return nullptr;
}

static void report_block_native(const ir::Block& block, const std::string& native_path,
                                std::vector<ir::Loss>& losses) {
    if (const auto* native = block_native_annotations(block))
        native_annotation_losses(*native, native_path, losses);
}

static void report_tool_result_native(const ir::ToolResultBlock& result, const std::string& native_path,
                                      std::vector<ir::Loss>& losses) {
    for (std::size_t k = 0; k < result.native.size(); ++k) {
        const auto& ann = result.native[k];
        if (ann.source == "google" && ann.kind == "function_response") continue;
        losses.push_back(make_loss(native_path + "[" + std::to_string(k) + "]", ann.kind, "unmapped-field",
                                   "Interactions has no native annotation representation"));
    }
}

// Reports the native annotations and non-empty extension members a
// representable tool change carries (N-IX-23). An unrepresentable part is one
// unsupported-semantic unit and never reaches this helper.
static void change_member_losses(const ir::ToolChange& change, const std::string& part_path,
                                 std::vector<ir::Loss>& losses) {
    if (change.tool.has_value())
        native_annotation_losses(change.tool->native, part_path + ".change.tool.native", losses);
    if (change.ref.has_value() && !change.ref->extra.as_object().empty())
        losses.push_back(make_loss(part_path + ".change.ref.extra", "extra", "unmapped-field",
                                   "source-native tool change extension cannot be represented on the target face"));
    native_annotation_losses(change.native, part_path + ".change.native", losses);
    const std::pair<const char*, const json::Value*> extensions[] = {
        {"extra", &change.extra}, {"tool_extra", &change.tool_extra}, {"definition_extra", &change.definition_extra}};
    for (const auto& [field, value] : extensions) {
        if (!value->as_object().empty())
            losses.push_back(make_loss(part_path + ".change." + field, field, "unmapped-field",
                                       "source-native tool change extension cannot be represented on the target face"));
    }
}


static StatusOr<std::vector<std::vector<json::Value>>> tool_change_steps(
    const std::vector<ir::Message>& messages,
    const std::vector<ir::ToolChangeGroup>& groups,
    std::vector<ir::Loss>& losses) {
    // messages.size() is the trailing bucket emitted after the last message.
    std::vector<std::vector<json::Value>> by_index(messages.size() + 1);
    for (std::size_t i = 0; i < groups.size(); ++i) {
        const ir::ToolChangeGroup& group = groups[i];
        const std::string group_path = "tool_change_groups[" + std::to_string(i) + "]";
        const bool valid = group.content_index == -1 && group.message_index > 0 &&
                           group.message_index <= messages.size() &&
                           (group.message_index == messages.size() ||
                            messages[group.message_index].role == "user");
        if (group.parts.empty()) {
            losses.push_back(make_loss(group_path, "tools", "unsupported-semantic", "empty positional tool group cannot be represented on the target face"));
            continue;
        }
        if (!valid) {
            for (std::size_t j = 0; j < group.parts.size(); ++j) {
                const bool is_text = group.parts[j].type == "text";
                losses.push_back(make_loss(
                    group_path + ".parts[" + std::to_string(j) + "]",
                    is_text ? "type" : "op",
                    "unsupported-semantic",
                    is_text ? "positional system text has no equivalent on the target face"
                            : "positional tool availability change cannot be represented on the target face"));
            }
            continue;
        }
        json::Value content = json::Value::array();
        json::Value removed_tools = json::Value::array();
        json::Value added_tools = json::Value::array();
        for (std::size_t j = 0; j < group.parts.size(); ++j) {
            const ir::ToolChangePart& part = group.parts[j];
            const std::string part_path = group_path + ".parts[" + std::to_string(j) + "]";
            if (part.type == "text") {
                native_annotation_losses(part.native, part_path + ".native", losses);
                content.push_back(text_item(part.text));
                continue;
            }
            if (part.type != "tool_change" || !part.change.has_value()) {
                return invalid("interactions: " + part_path + " is invalid");
            }
            const ir::ToolChange& change = *part.change;
            if (change.op == "add") {
                if (change.tool.has_value() && (change.tool->type.empty() || change.tool->type == "function")) {
                    const ir::Tool& tool = *change.tool;
                    if (tool.name.empty()) return invalid("interactions: " + part_path + ".change.tool requires a name");
                    if (!object_like(tool.input_schema)) return invalid("interactions: " + part_path + ".change.tool parameters must be an object");
                    if (tool.strict.has_value()) {
                        losses.push_back(make_loss(part_path + ".change.tool.strict", "strict", "unmapped-field", "Interactions has no strict field"));
                    }
                    change_member_losses(change, part_path, losses);
                    json::Value item = json::Value::object();
                    item.set("type", json::Value::string("function"));
                    item.set("name", json::Value::string(tool.name));
                    if (tool.has_description) item.set("description", json::Value::string(tool.description));
                    item.set("parameters", json::detail::preserve_schema_numbers(tool.input_schema));
                    added_tools.push_back(std::move(item));
                } else {
                    losses.push_back(make_loss(part_path, "op", "unsupported-semantic", "positional tool availability change cannot be represented on the target face"));
                }
            } else if (change.op == "remove") {
                if (change.ref.has_value() && change.ref->type == "tool_reference") {
                    if (change.ref->name.empty()) return invalid("interactions: " + part_path + ".change.ref requires a name");
                    change_member_losses(change, part_path, losses);
                    json::Value item = json::Value::object();
                    item.set("type", json::Value::string("function"));
                    item.set("name", json::Value::string(change.ref->name));
                    removed_tools.push_back(std::move(item));
                } else {
                    losses.push_back(make_loss(part_path, "op", "unsupported-semantic", "positional tool availability change cannot be represented on the target face"));
                }
            } else {
                return invalid("interactions: " + part_path + ".change op is invalid");
            }
        }
        if (content.as_array().empty() && removed_tools.as_array().empty() && added_tools.as_array().empty()) continue;
        json::Value step = group.extra;
        step.set("type", json::Value::string("system_input"));
        if (!content.as_array().empty()) step.set("content", std::move(content));
        if (!removed_tools.as_array().empty()) step.set("removed_tools", std::move(removed_tools));
        if (!added_tools.as_array().empty()) step.set("added_tools", std::move(added_tools));
        if (group.id.has_value() && !group.id->empty()) step.set("id", json::Value::string(*group.id));
        by_index[group.message_index].push_back(std::move(step));
    }
    return by_index;
}
static StatusOr<Conversion<json::Value>> encode_request_with_gate(
    const ir::Request& request, const Options& opts, const ir::SignatureGate* prepared_gate) {
    if (ir::has_running_tool_results(request)) {
        return invalid_argument("interactions: async tool result \"running\" has no equivalent on the target face (spec/12 N-AN-24)");
    }
    OXA_RETURN_IF_ERROR(ir::validate_tool_availability(request));
    OXA_ASSIGN_OR_RETURN(auto signature_gate,
                         ir::signature_gate_for(request, ir::SIGNATURE_ORIGIN_INTERACTIONS,
                                                "interactions", opts.signatures, prepared_gate));
    json::Value input = json::Value::array();
    std::vector<ir::Loss> losses;
    OXA_ASSIGN_OR_RETURN(auto group_steps,
                         tool_change_steps(request.messages, request.tool_change_groups, losses));
    if (request.metadata.has_value() && !request.metadata->empty()) {
        losses.push_back(make_loss("metadata", "metadata", "unmapped-field", "Interactions has no metadata field"));
    }
    for (std::size_t index = 0; index < request.compaction_items.size(); ++index) {
        losses.push_back(make_loss("compaction_items[" + std::to_string(index) + "]", "type",
                                   "unsupported-semantic",
                                   std::string(ir::COMPACTION_ITEM_LOSS_DETAIL)));
    }
    for (std::size_t i = 0; i < request.messages.size(); ++i) {
        const ir::Message& message = request.messages[i];
        if (message.role == "user") {
            for (auto& step : group_steps[i]) input.push_back(std::move(step));
        }
        json::Value content = json::Value::array();
        auto flush = [&]() { if (!content.as_array().empty()) { json::Value step = json::Value::object(); step.set("type", json::Value::string("user_input")); step.set("content", content); input.push_back(std::move(step)); content = json::Value::array(); } };
        for (std::size_t j = 0; j < message.content.size(); ++j) {
            const ir::Block& block = message.content[j];
            OXA_RETURN_IF_ERROR(ir::validate_block_standard_fields(
                block, "messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "]"));
            if (message.role == "user") {
                if (const auto* result = std::get_if<ir::ToolResultBlock>(&block)) {
                    flush();
                    json::Value step = json::Value::object();
                    step.set("type", json::Value::string("function_result"));
                    step.set("call_id", json::Value::string(result->tool_use_id));
                    if (result->content.empty()) return invalid("interactions: function result requires one text block");
                    std::string result_text;
                    std::size_t kept = 0;
                    report_tool_result_native(*result, "messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "].native", losses);
                    for (std::size_t k = 0; k < result->content.size(); ++k) {
                        const auto& part = result->content[k];
                        if (const auto* text_result = std::get_if<ir::TextBlock>(&part.block)) {
                            native_annotation_losses(text_result->native, "messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "].content[" + std::to_string(k) + "].native", losses);
                            if (text_result->citations.has_value() && !text_result->citations->empty()) {
                                losses.push_back(citation_loss_at("messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "].content[" + std::to_string(k) + "]"));
                            }
                            for (auto& loss : ir::phase_omissions(
                                     "messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "].content[" +
                                         std::to_string(k) + "].phase", text_result->phase)) {
                                losses.push_back(std::move(loss));
                            }
                            result_text += text_result->text;
                            ++kept;
                        } else if (std::holds_alternative<ir::AudioBlock>(part.block) && opts.input_audio) {
                            losses.push_back(make_loss("messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "].content[" + std::to_string(k) + "]", "type", "unsupported-semantic", std::string(AUDIO_UNSUPPORTED_DETAIL)));
                        } else {
                            return invalid("interactions: function result content must be text");
                        }
                    }
                    if (kept == 0) return invalid("interactions: function result requires one text block");
                    step.set("result", json::Value::string(std::move(result_text)));
                    if (result->is_error) step.set("is_error", json::Value::boolean(true));
                    input.push_back(std::move(step));
                } else if (const auto* text = std::get_if<ir::TextBlock>(&block)) {
                    report_block_native(block, "messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "].native", losses);
                    if (text->signature.has_value() && !text->signature->empty()) losses.push_back(make_loss("messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "]", "signature", "unmapped-field", "Interactions text content has no signature field"));
                    for (auto& loss : ir::phase_omissions(
                             "messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "].phase", text->phase)) {
                        losses.push_back(std::move(loss));
                    }
                    if (text->citations.has_value() && !text->citations->empty()) losses.push_back(citation_loss_at("messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "]"));
                    content.push_back(text_item(text->text));
                } else if (const auto* image = std::get_if<ir::ImageBlock>(&block)) {
                    if (image->url.has_value() || !image->data.has_value() || !image->media_type.has_value()) {
                        losses.push_back(make_loss("messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "]", "type", "unsupported-semantic", "Interactions image has no supported representation"));
                    } else {
                        json::Value item = json::Value::object(); item.set("type", json::Value::string("image")); item.set("mime_type", json::Value::string(*image->media_type)); item.set("data", json::Value::string(*image->data)); content.push_back(std::move(item));
                        report_block_native(block, "messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "].native", losses);
                    }
                } else if (const auto* document = std::get_if<ir::DocumentBlock>(&block)) {
                    if (document->url.has_value() || document->file_id.has_value() || !document->media_type.has_value() || *document->media_type != "application/pdf" || !document->data.has_value()) {
                        losses.push_back(make_loss("messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "]", "type", "unsupported-semantic", "Interactions document has no supported representation"));
                    } else {
                        json::Value item = json::Value::object(); item.set("type", json::Value::string("document")); item.set("mime_type", json::Value::string(*document->media_type)); item.set("data", json::Value::string(*document->data)); content.push_back(std::move(item));
                        report_block_native(block, "messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "].native", losses);
                    }
                } else if (const auto* audio = std::get_if<ir::AudioBlock>(&block)) {
                    const std::string block_path = "messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "]";
                    if (!opts.input_audio) {
                        losses.push_back(make_loss(block_path, "type", "unsupported-semantic", "Interactions has no representation for this block"));
                    } else {
                        const auto& source = audio->source;
                        const bool inline_valid = source.type == "inline" && source.data.has_value() &&
                                                  !source.data->empty() && source.media_type.has_value() &&
                                                  audio_mime(*source.media_type);
                        if (inline_valid) {
                            auto native_losses = ir::audio_native_omission_losses(*audio, block_path, "interactions");
                            losses.insert(losses.end(), std::make_move_iterator(native_losses.begin()), std::make_move_iterator(native_losses.end()));
                            json::Value item = json::Value::object(); item.set("type", json::Value::string("audio")); item.set("mime_type", json::Value::string(*source.media_type)); item.set("data", json::Value::string(*source.data)); content.push_back(std::move(item));
                        } else {
                            losses.push_back(make_loss(block_path, "type", "unsupported-semantic", std::string(AUDIO_UNSUPPORTED_DETAIL)));
                        }
                    }
                } else if (std::holds_alternative<ir::CompactionBlock>(block)) {
                losses.push_back(make_loss("messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "]", "type", "unsupported-semantic", "Anthropic compaction block cannot be represented on the target face"));
            } else losses.push_back(make_loss("messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "]", "type", "unsupported-semantic", "Interactions has no representation for this block"));
            } else if (const auto* text = std::get_if<ir::TextBlock>(&block)) {
                report_block_native(block, "messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "].native", losses);
                if (text->signature.has_value() && !text->signature->empty()) losses.push_back(make_loss("messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "]", "signature", "unmapped-field", "Interactions model_output steps have no signature field"));
                for (auto& loss : ir::phase_omissions(
                         "messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "].phase", text->phase)) {
                    losses.push_back(std::move(loss));
                }
                if (text->citations.has_value() && !text->citations->empty()) losses.push_back(citation_loss_at("messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "]"));
                json::Value step = json::Value::object(); step.set("type", json::Value::string("model_output")); json::Value parts = json::Value::array(); parts.push_back(text_item(text->text)); step.set("content", std::move(parts)); input.push_back(std::move(step));
            } else if (const auto* thought = std::get_if<ir::ThinkingBlock>(&block)) {
                for (auto& loss : ir::thinking_kind_omissions(
                         "messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "].kind", thought->kind)) {
                    losses.push_back(std::move(loss));
                }
                const std::string block_path = "messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "]";
                std::optional<std::string> signature = thought->signature;
                bool rejected = false;
                if (signature_gate.active) {
                    const auto resolved = signature_gate.resolve(
                        ir::request_signature_ref(static_cast<std::int64_t>(i), static_cast<std::int64_t>(j)),
                        block, block_path);
                    if (resolved.loss.has_value()) { losses.push_back(*resolved.loss); rejected = true; }
                    signature = resolved.signature.empty() ? std::nullopt : std::optional<std::string>(resolved.signature);
                }
                if (thought->thinking.empty() && !signature.has_value()) {
                    if (rejected) continue;
                    return invalid("interactions: thought is empty");
                }
                json::Value step = json::Value::object(); step.set("type", json::Value::string("thought"));
                report_block_native(block, block_path + ".native", losses);
                if (!thought->thinking.empty()) { json::Value summary = json::Value::array(); summary.push_back(text_item(thought->thinking)); step.set("summary", std::move(summary)); }
                if (signature.has_value()) step.set("signature", json::Value::string(*signature));
                input.push_back(std::move(step));
            } else if (const auto* call = std::get_if<ir::ToolUseBlock>(&block)) {
                if (call->id.empty() || call->name.empty()) return invalid("interactions: messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "] tool_use requires id and name");
                report_block_native(block, "messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "].native", losses);
                if (call->signature.has_value() && !call->signature->empty()) losses.push_back(make_loss("messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "]", "signature", "unmapped-field", "Interactions function_call steps have no signature field"));
                auto arguments = json::parse_lossless(call->input); if (!arguments.ok()) return arguments.status();
                if (!arguments->is_object()) return invalid("interactions: function_call arguments must be an object");
                json::Value step = json::Value::object(); step.set("type", json::Value::string("function_call")); step.set("id", json::Value::string(call->id)); step.set("name", json::Value::string(call->name)); step.set("arguments", json::Value::raw(call->input)); input.push_back(std::move(step));
            } else if (std::holds_alternative<ir::AudioBlock>(block)) {
                losses.push_back(make_loss(
                    "messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "]",
                    "type", "unsupported-semantic",
                    opts.input_audio ? std::string(AUDIO_UNSUPPORTED_DETAIL)
                                     : std::string("Interactions has no representation for this block")));
            } else losses.push_back(make_loss("messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "]", "type", "unsupported-semantic", "Interactions has no representation for this block"));
        }
        flush();
    }
    for (auto& step : group_steps[request.messages.size()]) input.push_back(std::move(step));
    json::Value out = json::Value::object();
    out.set("model", json::Value::string(opts.model_map.map(request.model)));
    if (!request.system.empty()) {
        std::string instruction;
        for (std::size_t i = 0; i < request.system.size(); ++i) {
            if (request.system[i].role == "developer") losses.push_back(make_loss("system[" + std::to_string(i) + "]", "role", "degraded", "Interactions has no developer system tier"));
            if (i != 0) instruction += "\n\n";
            instruction += request.system[i].text;
            native_annotation_losses(request.system[i].native, "system[" + std::to_string(i) + "].native", losses);
        }
        out.set("system_instruction", json::Value::string(std::move(instruction)));
    }
    if (input.as_array().empty()) return invalid("interactions: request has no encodable input");
    {
        const json::Value& first = input.as_array()[0];
        const json::Value* type = first.get("type");
        if (type == nullptr || !type->is_string() || type->as_string() != "user_input") {
            return invalid("interactions: request must begin with a user message (INV-2)");
        }
    }
    out.set("input", std::move(input));
    if (request.tools.has_value()) {
        json::Value tools = json::Value::array();
        const std::vector<ir::Tool>& tool_list = *request.tools;
        for (std::size_t ti = 0; ti < tool_list.size(); ++ti) {
            const ir::Tool& tool = tool_list[ti];
            if (!tool.type.empty() && tool.type != "function") {
                losses.push_back(make_loss("tools[" + std::to_string(ti) + "]", "type", "unsupported-semantic", "Interactions has no representation for this tool"));
                continue;
            }
            if (tool.name.empty()) return invalid("interactions: tool requires a name");
            if (!object_like(tool.input_schema)) return invalid("interactions: tool requires an object input_schema");
            json::Value item = json::Value::object(); item.set("type", json::Value::string("function")); item.set("name", json::Value::string(tool.name));
            if (tool.has_description) item.set("description", json::Value::string(tool.description));
            if (tool.strict.has_value()) losses.push_back(make_loss("tools[" + std::to_string(ti) + "].strict", "strict", "unmapped-field", "Interactions has no strict field"));
            for (std::size_t k = 0; k < tool.native.size(); ++k) {
                if (tool.native[k].source == "google") continue;
                losses.push_back(make_loss("tools[" + std::to_string(ti) + "].native[" + std::to_string(k) + "]", tool.native[k].kind, "unmapped-field", "Interactions has no native annotation representation"));
            }
            // Keep the schema a real object for in-memory consumers while each
            // number retains its verified source token (spec/22 N-IX-8).
            item.set("parameters", json::detail::preserve_schema_numbers(tool.input_schema));
            tools.push_back(std::move(item));
        }
        if (!tools.as_array().empty()) out.set("tools", std::move(tools));
    }
    if (request.params.has_value() || request.tool_choice.has_value()) {
        json::Value generation = json::Value::object();
        if (request.params.has_value()) {
            if (request.params->temperature.has_value()) generation.set("temperature", json::Value::real(*request.params->temperature));
            if (request.params->top_p.has_value()) generation.set("top_p", json::Value::real(*request.params->top_p));
            if (request.params->max_tokens.has_value()) generation.set("max_output_tokens", json::Value::integer(*request.params->max_tokens));
            if (request.params->stop_sequences.has_value()) { json::Value stops = json::Value::array(); for (const std::string& stop : *request.params->stop_sequences) stops.push_back(json::Value::string(stop)); generation.set("stop_sequences", std::move(stops)); }
            if (request.params->response_format.has_value()) {
                const auto& rf = *request.params->response_format;
                if (!rf.name.empty()) losses.push_back(make_loss("params.response_format.name", "name", "unmapped-field", "Interactions response format has no name field"));
                if (rf.description.has_value() && !rf.description->empty()) losses.push_back(make_loss("params.response_format.description", "description", "unmapped-field", "Interactions response format has no description field"));
                if (rf.strict.has_value()) losses.push_back(make_loss("params.response_format.strict", "strict", "unmapped-field", "Interactions has no strict field"));
                json::Value format = json::Value::object(); format.set("type", json::Value::string("text"));
                if (rf.type == "json_schema") {
                    format.set("mime_type", json::Value::string("application/json"));
                    if (!rf.schema.has_value() || !rf.schema->is_object()) return invalid("interactions: json_schema response format requires an object schema");
                    // A schema whose retained source no longer matches is a structural
                    // error (spec/01 §3.7). The strict planner installs a new source
                    // when it rewrites, so this stays exact for both outcomes.
                    auto preserved = json::preserve_source(*rf.schema);
                    if (!preserved.ok()) return preserved.status();
                    format.set("schema", std::move(*preserved));
                }
                else if (rf.type == "json_object") format.set("mime_type", json::Value::string("application/json"));
                else format.set("mime_type", json::Value::string("text/plain"));
                out.set("response_format", std::move(format));
            }
            auto add_param_loss = [&](bool present, const char* path, const char* field, const char* detail) {
                if (present) losses.push_back(make_loss(path, field, "unmapped-field", detail));
            };
            add_param_loss(request.params->reasoning_effort.has_value(), "params.reasoning_effort", "reasoning_effort", "Interactions has no reasoning_effort field");
            add_param_loss(request.params->verbosity.has_value(), "params.verbosity", "verbosity", "Interactions has no verbosity field");
            add_param_loss(request.params->logprobs.has_value(), "params.logprobs", "logprobs", "Interactions has no logprobs field");
            add_param_loss(request.params->top_logprobs.has_value(), "params.top_logprobs", "top_logprobs", "Interactions has no top_logprobs field");
        }
        if (request.tool_choice.has_value()) {
            if (request.tool_choice->mode == "auto" || request.tool_choice->mode == "any" || request.tool_choice->mode == "none") generation.set("tool_choice", json::Value::string(request.tool_choice->mode));
            else losses.push_back(make_loss("tool_choice", "tool_choice", "unmapped-field", "Interactions has no equivalent tool choice"));
            if (request.tool_choice->disable_parallel.has_value()) losses.push_back(make_loss("tool_choice", "disable_parallel", "unmapped-field", "Interactions has no parallel tool control"));
        }
        if (!generation.as_object().empty()) out.set("generation_config", std::move(generation));
    }
    for (std::size_t native_index = 0; native_index < request.native.size(); ++native_index) {
        const ir::NativeAnnotation& annotation = request.native[native_index];
        if (annotation.source == "google" && annotation.kind == "previous_interaction_id") {
            auto previous = json::parse(annotation.value);
            if (!previous.ok() || !previous->is_string()) return invalid("interactions: previous_interaction_id annotation is invalid");
            out.set("previous_interaction_id", json::Value::string(previous->as_string()));
        } else if (request.tool_choice.has_value() && request.tool_choice->disable_parallel.has_value() &&
                   annotation.source == "anthropic" &&
                   annotation.kind == "disable_parallel_tool_use") {
            continue;
        } else if (annotation.omission.has_value()) losses.push_back(make_loss("native[" + std::to_string(native_index) + "]", annotation.omission->field, annotation.omission->reason, annotation.omission->detail.value_or("")));
        else losses.push_back(make_loss("native[" + std::to_string(native_index) + "]", annotation.kind, "unsupported-semantic", "Interactions has no destination for native annotation " + annotation.kind));
    }
    return Conversion<json::Value>{std::move(out), std::move(losses)};
}

StatusOr<Conversion<json::Value>> encode_request(const ir::Request& request, const Options& opts) {
    return encode_request_with_gate(request, opts, nullptr);
}

StatusOr<ir::StrictWire> encode_request_strict_schema(const ir::Request& request, const Options& opts,
                                                     std::string_view) {
    OXA_ASSIGN_OR_RETURN(auto signature_gate,
                         ir::request_signature_gate(request, ir::SIGNATURE_ORIGIN_INTERACTIONS,
                                                    "interactions", opts.signatures));
    auto probe = encode_request_with_gate(request, opts, &signature_gate);
    OXA_ASSIGN_OR_RETURN(auto plan, ir::plan_strict_request(request, ir::kSchemaTargetJsonSchema, {}));
    if (!plan.request) {
        if (!probe.ok()) return probe.status();
        return ir::StrictWire{std::nullopt, std::move(plan.losses)};
    }
    OXA_ASSIGN_OR_RETURN(auto encoded,
                         encode_request_with_gate(*plan.request, opts, &signature_gate));
    return ir::StrictWire{std::move(encoded.value), std::move(encoded.losses)};
}

static StatusOr<Conversion<json::Value>> encode_response_with_status(
    const ir::Response& response, const std::optional<std::string>& status_override,
    const Options& opts) {
    if (response.stop_reason != "end_turn" && response.stop_reason != "tool_use") return invalid("interactions: stop reason " + response.stop_reason + " cannot be encoded");
    OXA_RETURN_IF_ERROR(ir::validate_usage(response.usage));
    json::Value steps = json::Value::array();
    json::Value content = json::Value::array();
    std::vector<ir::Loss> losses;
    auto flush = [&]() { if (!content.as_array().empty()) { json::Value step = json::Value::object(); step.set("type", json::Value::string("model_output")); step.set("content", content); steps.push_back(std::move(step)); content = json::Value::array(); } };
    for (std::size_t index = 0; index < response.content.size(); ++index) {
        const ir::Block& block = response.content[index];
        OXA_RETURN_IF_ERROR(ir::validate_block_standard_fields(block, "content[" + std::to_string(index) + "]"));
        if (const auto* text = std::get_if<ir::TextBlock>(&block)) {
            if (text->signature.has_value() && !text->signature->empty()) losses.push_back(make_loss("content[" + std::to_string(index) + "]", "signature", "unmapped-field", "Interactions model_output steps have no signature field"));
            for (auto& loss : ir::phase_omissions("content[" + std::to_string(index) + "].phase", text->phase)) {
                losses.push_back(std::move(loss));
            }
            if (text->citations.has_value() && !text->citations->empty()) losses.push_back(citation_loss_at("content[" + std::to_string(index) + "]"));
            if (text->logprobs.has_value() && !text->logprobs->empty()) losses.push_back(make_loss("content[" + std::to_string(index) + "]", "logprobs", "unmapped-field", "Interactions has no logprobs field"));
            content.push_back(text_item(text->text));
        }
        else if (const auto* thought = std::get_if<ir::ThinkingBlock>(&block)) {
            for (auto& loss : ir::thinking_kind_omissions("content[" + std::to_string(index) + "].kind", thought->kind)) {
                losses.push_back(std::move(loss));
            }
            if (thought->thinking.empty() && !thought->signature.has_value()) return invalid("interactions: thought is empty");
            flush();
            json::Value step = json::Value::object(); step.set("type", json::Value::string("thought")); if (!thought->thinking.empty()) { json::Value summary = json::Value::array(); summary.push_back(text_item(thought->thinking)); step.set("summary", std::move(summary)); } if (thought->signature) step.set("signature", json::Value::string(*thought->signature)); steps.push_back(std::move(step)); }
        else if (const auto* call = std::get_if<ir::ToolUseBlock>(&block)) { flush(); if (call->id.empty() || call->name.empty()) return invalid("interactions: content[" + std::to_string(index) + "] tool_use requires id and name"); if (call->signature.has_value() && !call->signature->empty()) losses.push_back(make_loss("content[" + std::to_string(index) + "]", "signature", "unmapped-field", "Interactions function_call steps have no signature field")); auto arguments = json::parse_lossless(call->input); if (!arguments.ok()) return arguments.status(); if (!arguments->is_object()) return invalid("interactions: function_call arguments must be an object"); json::Value step = json::Value::object(); step.set("type", json::Value::string("function_call")); step.set("id", json::Value::string(call->id)); step.set("name", json::Value::string(call->name)); step.set("arguments", json::Value::raw(call->input)); steps.push_back(std::move(step)); }
        else if (std::holds_alternative<ir::CompactionItemBlock>(block)) losses.push_back(make_loss("content[" + std::to_string(index) + "]", "type", "unsupported-semantic", std::string(ir::COMPACTION_ITEM_LOSS_DETAIL)));
        else losses.push_back(make_loss("content[" + std::to_string(index) + "]", "type", "unsupported-semantic", "Interactions has no representation for this block"));
    }
    flush();
    int calls = 0;
    for (const auto& step : steps.as_array()) if (step.get("type") != nullptr && step.get("type")->is_string() && step.get("type")->as_string() == "function_call") ++calls;
    if (response.stop_reason == "tool_use" && calls == 0) return invalid("interactions: tool_use response has no retained function call");
    if (response.stop_reason == "end_turn" && calls > 0) return invalid("interactions: end_turn response contains a function call");
    json::Value usage = json::Value::object();
    usage.set("total_input_tokens", json::Value::integer(response.usage.input_tokens));
    usage.set("total_output_tokens", json::Value::integer(response.usage.output_tokens));
    json::Value out = json::Value::object();
    out.set("id", json::Value::string(response.id));
    out.set("model", json::Value::string(opts.model_map.map(response.model)));
    out.set("status", json::Value::string(
        status_override.has_value()
            ? *status_override
            : (response.stop_reason == "tool_use" ? "requires_action" : "completed")));
    out.set("steps", std::move(steps));
    out.set("usage", std::move(usage));
    auto usage_loss_list = usage_losses(response.usage);
    losses.insert(losses.end(), std::make_move_iterator(usage_loss_list.begin()), std::make_move_iterator(usage_loss_list.end()));
    if (response.resumption.has_value()) {
        losses.push_back(make_loss("stop_details.resumption", "resumption",
                                   std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                   std::string(ir::RESUMPTION_LOSS_DETAIL)));
    }
    return Conversion<json::Value>{std::move(out), std::move(losses)};
}

StatusOr<Conversion<json::Value>> encode_response(const ir::Response& response, const Options& opts) {
    return encode_response_with_status(response, std::nullopt, opts);
}

StatusOr<Conversion<std::optional<json::Value>>> encode_response_with_terminal(
    const ir::Response& response, const ir::Terminal& terminal, const Options& opts) {
    OXA_RETURN_IF_ERROR(ir::validate_terminal(terminal, response.stop_reason));
    const Status usage_status = ir::validate_usage(response.usage);
    if (!usage_status.ok()) {
        return invalid("interactions: " + std::string(usage_status.message()));
    }
    const auto wrap = [](Conversion<json::Value>&& encoded) {
        return Conversion<std::optional<json::Value>>{
            std::move(encoded.value), std::move(encoded.losses)};
    };
    const auto refuse = [&terminal]() {
        return Conversion<std::optional<json::Value>>{
            std::nullopt, {ir::terminal_not_encodable_loss(terminal)}};
    };
    if (terminal.category == ir::TERMINAL_COMPLETED) {
        OXA_ASSIGN_OR_RETURN(auto encoded, encode_response(response, opts));
        return wrap(std::move(encoded));
    }
    if (terminal.category == ir::TERMINAL_REQUIRES_ACTION) {
        const auto calls = ir::classify_tool_calls(response.content);
        if (!calls.any) {
            return invalid("interactions: requires_action terminal has no tool call block");
        }
        if (!calls.function) return refuse();
        OXA_ASSIGN_OR_RETURN(auto encoded, encode_response(response, opts));
        return wrap(std::move(encoded));
    }
    if (terminal.category == ir::TERMINAL_FAILED ||
        terminal.category == ir::TERMINAL_CANCELLED ||
        terminal.category == ir::TERMINAL_INCOMPLETE ||
        terminal.category == ir::TERMINAL_BUDGET_EXCEEDED) {
        const bool has_call =
            std::any_of(response.content.begin(), response.content.end(),
                        [](const ir::Block& block) {
                            return std::holds_alternative<ir::ToolUseBlock>(block);
                        });
        ir::Response planned = response;
        planned.stop_reason = has_call ? "tool_use" : "end_turn";
        const std::string status = terminal.category == ir::TERMINAL_BUDGET_EXCEEDED
                                       ? "incomplete"
                                       : terminal.category;
        OXA_ASSIGN_OR_RETURN(auto encoded,
                             encode_response_with_status(planned, status, opts));
        return wrap(std::move(encoded));
    }
    // refusal has no Interactions equivalent.
    return refuse();
}

std::vector<ir::Loss> usage_losses(const ir::Usage& usage) {
    std::vector<ir::Loss> losses;
    if (usage.output_tokens_details.has_value())
        losses.push_back(make_loss("usage.reasoning_tokens", "reasoning_tokens", "unmapped-field", "Interactions reasoning token detail has no confirmed wire field"));
    if (usage.cache_read_input_tokens.has_value())
        losses.push_back(make_loss("usage.cache_read_input_tokens", "cache_read_input_tokens", "unmapped-field", "Interactions has no cache read token field"));
    if (usage.cache_creation_input_tokens.has_value())
        losses.push_back(make_loss("usage.cache_creation_input_tokens", "cache_creation_input_tokens", "unmapped-field", "Interactions has no cache creation token field"));
    if (usage.input_tokens_details.has_value())
        losses.push_back(make_loss("usage.cached_tokens", "cached_tokens", "unmapped-field", "Interactions has no cached token detail field"));
    for (auto& loss : ir::cache_write_usage_omissions(usage)) {
        losses.push_back(std::move(loss));
    }
    return losses;
}

}  // namespace oxa::google::interactions
