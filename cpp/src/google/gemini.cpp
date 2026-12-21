#include "oxa/google/gemini.hpp"
#include "gemini_candidate.hpp"
#include "gemini_citations.hpp"
#include "gemini_json.hpp"
#include "loss_order.hpp"

#include <algorithm>
#include <map>
#include <optional>
#include <set>
#include <string>
#include <utility>
#include <variant>

namespace oxa::google::gemini {
namespace {

using json::Object;
using json::Value;

Status err(std::string message) { return oxa::invalid_argument("gemini: " + std::move(message)); }

ir::Loss make_loss(std::string path, std::string field, std::string reason, std::string detail) {
    return ir::Loss{std::move(path), std::move(field), std::move(reason), std::move(detail)};
}

ir::Loss unmapped(const std::string& path, const std::string& field) {
    return make_loss(path, field, std::string(ir::LOSS_UNMAPPED_FIELD),
                     "Gemini " + field + " has no IR equivalent");
}

ir::Loss audio_loss(const std::string& path) {
    return make_loss(path, "type", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                     "audio input has no representation on the target face");
}

const Value* member(const Value& object, std::string_view key) {
    return object.is_object() ? object.find(key) : nullptr;
}

std::string raw_text(const Value& value) {
    auto slice = value.raw_slice();
    if (!slice.empty()) return std::string(slice);
    return json::serialize(value);
}

using detail::compact_json_text;

Status string_field(const Value& object, std::string_view key, std::string* out,
                    std::string* present = nullptr) {
    const Value* value = member(object, key);
    if (value == nullptr) {
        if (present != nullptr) present->clear();
        return ok_status();
    }
    if (!value->is_string()) return err(std::string(key) + " must be a string");
    *out = value->as_string();
    if (present != nullptr) *present = "1";
    return ok_status();
}

bool is_filter_reason(std::string_view reason) {
    static const std::set<std::string_view> filters = {
        "SAFETY", "RECITATION", "LANGUAGE", "BLOCKLIST", "PROHIBITED_CONTENT",
        "SPII", "ESCALATION", "PUP_LIMITED_DISABLED"};
    return filters.count(reason) != 0 || reason.substr(0, 6) == "IMAGE_";
}

std::string prefix_of(const Options& opts) {
    return opts.tool_id_prefix.empty() ? std::string(DEFAULT_TOOL_ID_PREFIX)
                                       : opts.tool_id_prefix;
}

struct Call {
    std::string id;
    std::string name;
    std::string native_id;
    bool matched = false;
};

struct CallRegistry {
    std::vector<Call> calls;

    void add(std::string id, std::string name, std::string native_id) {
        calls.push_back(Call{std::move(id), std::move(name), std::move(native_id), false});
    }

    StatusOr<std::string> resolve(const std::string& id, const std::string& name) {
        if (!id.empty()) {
            for (auto& call : calls) {
                if (call.native_id != id || call.matched) continue;
                if (call.name != name) {
                    return err("functionResponse name \"" + name +
                               "\" conflicts with call \"" + id + "\"");
                }
                call.matched = true;
                return call.id;
            }
            for (auto& call : calls) {
                if (call.native_id.empty() && call.name == name && !call.matched) {
                    call.matched = true;
                    return call.id;
                }
            }
            return err("functionResponse id \"" + id + "\" has no matching call");
        }
        for (auto& call : calls) {
            if (call.name == name && !call.matched) {
                call.matched = true;
                return call.id;
            }
        }
        return err("functionResponse name \"" + name + "\" has no matching call");
    }
};

StatusOr<std::vector<ir::Block>> decode_tool_result_parts(const Value& parts,
                                                          const std::string& path,
                                                          std::vector<ir::Loss>* losses,
                                                          bool allow_audio,
                                                          bool in_response);

bool part_is_audio(const Value& part) {
    const Value* media = member(part, "inlineData");
    if (media == nullptr) media = member(part, "fileData");
    if (media == nullptr || !media->is_object()) return false;
    const Value* mime = media->find("mimeType");
    if (mime == nullptr || !mime->is_string()) return false;
    std::string lower = mime->as_string();
    for (auto& ch : lower) ch = static_cast<char>(std::tolower(static_cast<unsigned char>(ch)));
    return lower.rfind("audio/", 0) == 0;
}

StatusOr<std::optional<ir::Block>> decode_media_part(const Value& part,
                                                     const std::string& loc,
                                                     std::string_view role,
                                                     std::vector<ir::Loss>* losses) {
    const Value* inline_data = member(part, "inlineData");
    const Value* file_data = member(part, "fileData");
    if (inline_data != nullptr && file_data != nullptr)
        return err(loc + " carries multiple media sources");
    const Value& media = inline_data != nullptr ? *inline_data : *file_data;
    if (!media.is_object()) return err(loc + " media must be an object");
    const char* key = inline_data != nullptr ? "inlineData" : "fileData";
    const char* source_key = inline_data != nullptr ? "data" : "fileUri";
    std::string mime;
    OXA_RETURN_IF_ERROR(string_field(media, "mimeType", &mime));
    if (mime.empty()) return err(loc + " " + key + " requires mimeType");
    std::string lower_mime = mime;
    for (auto& ch : lower_mime) ch = static_cast<char>(std::tolower(static_cast<unsigned char>(ch)));
    if (lower_mime.rfind("audio/", 0) == 0 && lower_mime.size() <= 6)
        return err(loc + " audio MIME subtype must not be empty");
    std::vector<std::pair<std::string, const Value*>> fields;
    fields.reserve(media.as_object().size());
    for (const auto& [field, value] : media.as_object()) fields.emplace_back(field, &value);
    std::stable_sort(fields.begin(), fields.end(), [](const auto& left, const auto& right) {
        return left.second->span_begin() < right.second->span_begin();
    });
    // A dropped media part reports one whole-part loss and absorbs its own
    // unmapped members, so audit them only when the block is kept.
    const bool retained = ((role == "user" || role == "tool") && lower_mime.rfind("audio/", 0) == 0) ||
                          lower_mime.rfind("image/", 0) == 0 || lower_mime == "application/pdf";
    if (retained) {
        for (const auto& [field, value] : fields) {
            (void)value;
            if (field != "mimeType" && field != source_key) {
                losses->push_back(unmapped(loc + "." + key + "." + field, field));
            }
        }
    }
    if ((role == "user" || role == "tool") && lower_mime.rfind("audio/", 0) == 0) {
        std::string value;
        OXA_RETURN_IF_ERROR(string_field(media, source_key, &value));
        if (value.empty()) return err(loc + "." + key + "." + source_key + " must not be empty");
        ir::AudioSource source;
        source.media_type = mime;
        if (inline_data != nullptr) {
            source.type = "inline";
            source.data = std::move(value);
        } else {
            source.type = "reference";
            source.provider = "google";
            source.reference_type = "file_uri";
            source.value = std::move(value);
        }
        return std::optional<ir::Block>{ir::Block{ir::AudioBlock{std::move(source)}}};
    }
    if (mime.rfind("image/", 0) == 0 || mime == "application/pdf") {
        if (inline_data != nullptr) {
            std::string data;
            OXA_RETURN_IF_ERROR(string_field(media, "data", &data));
            if (mime == "application/pdf") {
                ir::DocumentBlock block;
                block.media_type = mime;
                block.data = data;
                return std::optional<ir::Block>{ir::Block{std::move(block)}};
            }
            ir::ImageBlock block;
            block.media_type = mime;
            block.data = data;
            return std::optional<ir::Block>{ir::Block{std::move(block)}};
        }
        std::string url;
        OXA_RETURN_IF_ERROR(string_field(media, "fileUri", &url));
        if (mime == "application/pdf") {
            ir::DocumentBlock block;
            block.url = url;
            return std::optional<ir::Block>{ir::Block{std::move(block)}};
        }
        ir::ImageBlock block;
        block.media_type = mime;
        block.url = url;
        return std::optional<ir::Block>{ir::Block{std::move(block)}};
    }
    return std::optional<ir::Block>{};
}

StatusOr<std::optional<ir::Block>> decode_part(const Value& part,
                                               std::int64_t content_index,
                                               std::int64_t part_index,
                                               CallRegistry* calls,
                                               std::vector<ir::Loss>* losses,
                                               const std::string& base_path,
                                               const Options& opts,
                                               std::string_view role = "model",
                                               bool in_response = false) {
    const std::string loc = base_path;
    const std::size_t loss_start = losses->size();
    if (role != "user" && part_is_audio(part) &&
        !(member(part, "inlineData") != nullptr && member(part, "fileData") != nullptr)) {
        losses->push_back(in_response
                              ? audio_loss(loc)
                              : make_loss(loc, "type", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                          "Gemini part has no supported IR representation"));
        return std::optional<ir::Block>{};
    }
    static const std::set<std::string_view> known = {
        "text", "thought", "thoughtSignature", "inlineData", "fileData", "functionCall",
        "functionResponse", "executableCode", "codeExecutionResult", "toolCall", "toolResponse"};
    for (const auto& [key, value] : part.as_object()) {
        if (known.count(key) == 0) losses->push_back(unmapped(loc + "." + key, key));
    }
    if (member(part, "toolCall") || member(part, "toolResponse") ||
        member(part, "executableCode") || member(part, "codeExecutionResult")) {
        losses->resize(loss_start);
        losses->push_back(make_loss(loc, "type", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                    "Gemini server tool history has no IR equivalent"));
        return std::optional<ir::Block>{};
    }
    std::string signature;
    if (const Value* sig = member(part, "thoughtSignature")) {
        if (!sig->is_null()) {
            if (!sig->is_string()) return err(loc + " thoughtSignature must be a string");
            signature = sig->as_string();
        }
    }
    if (const Value* call_value = member(part, "functionCall")) {
        if (!call_value->is_object()) return err(loc + " functionCall must be an object");
        std::string name;
        OXA_RETURN_IF_ERROR(string_field(*call_value, "name", &name));
        if (name.empty()) return err(loc + " functionCall requires a name");
        std::string input = "{}";
        if (const Value* args = member(*call_value, "args")) {
            if (!args->is_object()) return err(loc + " functionCall args must be a JSON object");
            input = raw_text(*args);
        }
        std::string native_id;
        OXA_RETURN_IF_ERROR(string_field(*call_value, "id", &native_id));
        std::string id = native_id.empty()
                             ? prefix_of(opts) + std::to_string(content_index) + "_" +
                                   std::to_string(part_index)
                             : native_id;
        calls->add(id, name, native_id);
        for (const auto& [key, value] : call_value->as_object()) {
            if (key != "id" && key != "name" && key != "args")
                losses->push_back(unmapped(loc + ".functionCall." + key, key));
        }
        ir::ToolUseBlock block;
        block.id = id;
        block.name = name;
        block.input = input;
        if (!signature.empty()) block.signature = signature;
        return std::optional<ir::Block>{ir::Block{std::move(block)}};
    }
    if (const Value* response_value = member(part, "functionResponse")) {
        if (!response_value->is_object()) return err(loc + " functionResponse must be an object");
        std::string name;
        OXA_RETURN_IF_ERROR(string_field(*response_value, "name", &name));
        if (name.empty()) return err(loc + " functionResponse requires a name");
        const Value* body = member(*response_value, "response");
        if (body == nullptr) return err(loc + " functionResponse requires response");
        if (!body->is_object()) return err(loc + " functionResponse.response must be a JSON object");
        std::string text;
        bool is_error = false;
        if (const Value* output = member(*body, "output")) {
            text = output->is_string() ? output->as_string() : compact_json_text(raw_text(*output));
        } else if (const Value* error = member(*body, "error")) {
            is_error = true;
            text = error->is_string() ? error->as_string() : compact_json_text(raw_text(*error));
        } else {
            text = compact_json_text(raw_text(*body));
        }
        std::string id;
        OXA_RETURN_IF_ERROR(string_field(*response_value, "id", &id));
        for (const auto& [key, value] : response_value->as_object()) {
            if (key != "id" && key != "name" && key != "response" && key != "parts")
                losses->push_back(unmapped(loc + ".functionResponse." + key, key));
        }
        OXA_ASSIGN_OR_RETURN(std::string call_id, calls->resolve(id, name));
        ir::ToolResultBlock result;
        result.tool_use_id = std::move(call_id);
        result.is_error = is_error;
        const Value* parts = member(*response_value, "parts");
        if (parts != nullptr && !parts->is_array())
            return err(loc + " functionResponse.parts must be an array");
        std::vector<ir::Block> content;
        if (!text.empty() || parts == nullptr || parts->as_array().empty()) {
            content.push_back(ir::Block{ir::TextBlock{text}});
        }
        if (parts != nullptr) {
            OXA_ASSIGN_OR_RETURN(auto nested,
                                 decode_tool_result_parts(*parts, loc + ".functionResponse.parts", losses,
                                                          role == "user", in_response));
            for (auto& block : nested) content.push_back(std::move(block));
        }
        for (auto& block : content) result.content.push_back(ir::BlockHolder{std::move(block)});
        // Response content cannot carry native annotations (spec/15 §2), so
        // the original response text is remembered only on request decode.
        if (role == "user") {
            result.native.push_back(ir::NativeAnnotation{
                "google", "function_response", raw_text(*body), std::nullopt, std::nullopt});
        }
        return std::optional<ir::Block>{ir::Block{std::move(result)}};
    }
    const Value* inline_data = member(part, "inlineData");
    const Value* file_data = member(part, "fileData");
    if (inline_data != nullptr || file_data != nullptr) {
        if (!signature.empty()) return err(loc + " media part must not carry a signature");
        OXA_ASSIGN_OR_RETURN(auto decoded, decode_media_part(part, loc, role, losses));
        if (!decoded.has_value()) {
            losses->resize(loss_start);
            losses->push_back(make_loss(loc, "type", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                        "Gemini part has no supported IR representation"));
        }
        return decoded;
    }
    if (const Value* text = member(part, "text")) {
        if (!text->is_string()) return err(loc + " text must be a string");
        bool thought = false;
        if (const Value* flag = member(part, "thought")) {
            if (!flag->is_bool()) return err(loc + " thought must be a boolean");
            thought = flag->as_bool();
        }
        if (thought) {
            ir::ThinkingBlock block{text->as_string(),
                                    signature.empty() ? std::nullopt
                                                      : std::optional<std::string>(signature)};
            return std::optional<ir::Block>{ir::Block{std::move(block)}};
        }
        ir::TextBlock block{text->as_string()};
        if (!signature.empty()) block.signature = signature;
        return std::optional<ir::Block>{ir::Block{std::move(block)}};
    }
    return err(loc + " carries no content");
}

StatusOr<std::vector<ir::Block>> decode_tool_result_parts(const Value& parts,
                                                          const std::string& path,
                                                          std::vector<ir::Loss>* losses,
                                                          bool allow_audio,
                                                          bool in_response) {
    std::vector<ir::Block> out;
    for (std::size_t i = 0; i < parts.as_array().size(); ++i) {
        const Value& part = parts.as_array()[i];
        const std::string loc = path + "[" + std::to_string(i) + "]";
        const std::size_t loss_start = losses->size();
        if (!part.is_object()) return err(loc + " must be an object");
        if (!allow_audio && part_is_audio(part) &&
            !(member(part, "inlineData") != nullptr && member(part, "fileData") != nullptr)) {
            losses->push_back(in_response
                                  ? audio_loss(loc)
                                  : make_loss(loc, "type", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                              "Gemini part has no supported IR representation"));
            continue;
        }
        for (const auto& [key, value] : part.as_object()) {
            if (key != "text" && key != "inlineData" && key != "fileData") {
                losses->push_back(unmapped(loc + "." + key, key));
            }
        }
        if (const Value* text = member(part, "text")) {
            if (!text->is_string()) return err(loc + " text must be a string");
            out.push_back(ir::Block{ir::TextBlock{text->as_string()}});
            continue;
        }
        const Value* inline_data = member(part, "inlineData");
        const Value* file_data = member(part, "fileData");
        if (inline_data != nullptr || file_data != nullptr) {
            OXA_ASSIGN_OR_RETURN(auto decoded, decode_media_part(part, loc, allow_audio ? "tool" : "model", losses));
            if (decoded.has_value()) out.push_back(std::move(*decoded));
            else {
                losses->resize(loss_start);
                losses->push_back(make_loss(loc, "type", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                            "Gemini part has no supported IR representation"));
            }
            continue;
        }
        losses->resize(loss_start);
        losses->push_back(make_loss(loc, "type", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                    "Gemini part has no supported IR representation"));
    }
    return out;
}

StatusOr<std::optional<ir::Tool>> decode_function_declaration(const Value& decl,
                                                             const std::string& path,
                                                             std::vector<ir::Loss>* losses) {
    if (!decl.is_object()) return err(path + " must be an object");
    std::string name;
    OXA_RETURN_IF_ERROR(string_field(decl, "name", &name));
    if (name.empty()) return err(path + " requires a name");
    const Value* parameters = member(decl, "parameters");
    const Value* parameters_json = member(decl, "parametersJsonSchema");
    const Value* response = member(decl, "response");
    const Value* response_json = member(decl, "responseJsonSchema");
    if (parameters != nullptr && parameters_json != nullptr) {
        return err(path + " carries both parameters and parametersJsonSchema");
    }
    if (response != nullptr && response_json != nullptr) {
        return err(path + " carries both response and responseJsonSchema");
    }
    ir::Tool tool;
    tool.name = name;
    tool.type = "function";
    std::string description;
    if (member(decl, "description") != nullptr) {
        OXA_RETURN_IF_ERROR(string_field(decl, "description", &description));
        tool.description = description;
        tool.has_description = true;
    }
    std::string schema_key;
    const Value* schema = nullptr;
    if (parameters != nullptr) {
        schema = parameters;
        schema_key = "parameters";
    } else if (parameters_json != nullptr) {
        schema = parameters_json;
        schema_key = "parametersJsonSchema";
    }
    if (schema != nullptr) {
        if (!schema->is_object()) return err(path + " schema must be an object");
        tool.input_schema = *schema;
        tool.native.push_back(ir::NativeAnnotation{
            "google", "function_parameters", "\"" + schema_key + "\"", std::nullopt, std::nullopt});
    }
    if (response != nullptr) {
        tool.native.push_back(ir::NativeAnnotation{
            "google", "response_schema", raw_text(*response), std::nullopt, std::nullopt});
    }
    if (response_json != nullptr) {
        tool.native.push_back(ir::NativeAnnotation{
            "google", "response_json_schema", raw_text(*response_json), std::nullopt, std::nullopt});
    }
    static const std::set<std::string_view> known = {
        "name", "description", "parameters", "parametersJsonSchema", "response",
        "responseJsonSchema"};
    for (const auto& [key, value] : decl.as_object()) {
        if (known.count(key) == 0) losses->push_back(unmapped(path + "." + key, key));
    }
    return std::optional<ir::Tool>{std::move(tool)};
}

StatusOr<std::vector<ir::Tool>> decode_tools(const Value& tools,
                                             std::vector<ir::Loss>* losses) {
    std::vector<ir::Tool> out;
    for (std::size_t i = 0; i < tools.as_array().size(); ++i) {
        const Value& item = tools.as_array()[i];
        const std::string path = "tools[" + std::to_string(i) + "]";
        if (!item.is_object()) return err(path + " must be an object");
        if (item.as_object().empty()) return err(path + " carries no member");
        if (const Value* declarations = member(item, "functionDeclarations")) {
            if (!declarations->is_array()) return err(path + ".functionDeclarations must be an array");
            for (std::size_t j = 0; j < declarations->as_array().size(); ++j) {
                OXA_ASSIGN_OR_RETURN(auto tool,
                                     decode_function_declaration(
                                         declarations->as_array()[j],
                                         path + ".functionDeclarations[" + std::to_string(j) + "]",
                                         losses));
                if (tool.has_value()) out.push_back(std::move(*tool));
            }
        }
        static const std::set<std::string_view> forbidden = {"function", "custom", "namespace",
                                                             "toolbox", "type"};
        for (const auto& [key, value] : item.as_object()) {
            if (key == "functionDeclarations") continue;
            if (key.empty() || forbidden.count(key) != 0) {
                return err("invalid native tool key \"" + key + "\"");
            }
            std::string definition = "{" + json::serialize(Value::string(key)) + ":" + raw_text(value) + "}";
            ir::Tool tool;
            tool.name = key;
            tool.type = "native";
            tool.source = std::string("google");
            tool.definition = definition;
            out.push_back(std::move(tool));
        }
    }
    return out;
}

StatusOr<std::optional<ir::ToolChoice>> decode_tool_choice(const Value& config,
                                                           std::vector<ir::Loss>* losses) {
    if (!config.is_object()) return err("toolConfig must be an object");
    for (const auto& [key, value] : config.as_object()) {
        if (key != "functionCallingConfig") losses->push_back(unmapped("toolConfig." + key, key));
    }
    const Value* fc = member(config, "functionCallingConfig");
    if (fc == nullptr) return std::optional<ir::ToolChoice>{};
    if (!fc->is_object()) return err("toolConfig.functionCallingConfig must be an object");
    for (const auto& [key, value] : fc->as_object()) {
        if (key != "mode" && key != "allowedFunctionNames") {
            losses->push_back(unmapped("toolConfig.functionCallingConfig." + key, key));
        }
    }
    std::string mode = "AUTO";
    OXA_RETURN_IF_ERROR(string_field(*fc, "mode", &mode));
    std::vector<std::string> names;
    if (const Value* allowed = member(*fc, "allowedFunctionNames")) {
        if (!allowed->is_array()) return err("toolConfig.functionCallingConfig.allowedFunctionNames must be an array");
        for (const auto& name : allowed->as_array()) {
            if (!name.is_string()) return err("allowedFunctionNames must contain strings");
            names.push_back(name.as_string());
        }
    }
    if (mode.empty() || mode == "AUTO" || mode == "MODE_UNSPECIFIED") {
        return std::optional<ir::ToolChoice>{ir::ToolChoice{std::string(ir::TOOL_CHOICE_AUTO)}};
    }
    if (mode == "NONE") {
        return std::optional<ir::ToolChoice>{ir::ToolChoice{std::string(ir::TOOL_CHOICE_NONE)}};
    }
    if (mode == "ANY") {
        if (names.size() == 1) {
            return std::optional<ir::ToolChoice>{
                ir::ToolChoice{std::string(ir::TOOL_CHOICE_TOOL), names[0], std::string("function")}};
        }
        if (names.size() > 1) {
            losses->push_back(make_loss("toolConfig.functionCallingConfig.allowedFunctionNames",
                                        "allowedFunctionNames",
                                        std::string(ir::LOSS_DEGRADED),
                                        "multiple allowed function names degrade to any"));
        }
        return std::optional<ir::ToolChoice>{ir::ToolChoice{std::string(ir::TOOL_CHOICE_ANY)}};
    }
    if (mode == "VALIDATED") {
        losses->push_back(make_loss("toolConfig.functionCallingConfig.mode", "mode",
                                    std::string(ir::LOSS_DEGRADED),
                                    "VALIDATED tool mode degrades to auto"));
        return std::optional<ir::ToolChoice>{ir::ToolChoice{std::string(ir::TOOL_CHOICE_AUTO)}};
    }
    return err("unknown toolConfig mode \"" + mode + "\"");
}

StatusOr<ir::Usage> decode_usage(const Value* meta, std::vector<ir::Loss>* losses) {
    ir::Usage usage;
    if (meta == nullptr) return usage;
    if (!meta->is_object()) return err("usageMetadata must be an object");
    auto count = [&](std::string_view key) -> std::int64_t {
        if (const Value* value = member(*meta, key); value != nullptr && value->is_int()) {
            return value->as_int();
        }
        return 0;
    };
    usage.input_tokens = count("promptTokenCount");
    usage.output_tokens = count("candidatesTokenCount") + count("thoughtsTokenCount");
    if (member(*meta, "cachedContentTokenCount") != nullptr) {
        usage.input_tokens_details = ir::InputTokensDetails{count("cachedContentTokenCount")};
    }
    if (member(*meta, "thoughtsTokenCount") != nullptr) {
        usage.output_tokens_details = ir::OutputTokensDetails{count("thoughtsTokenCount")};
    }
    static const std::set<std::string_view> known = {"promptTokenCount",
                                                     "candidatesTokenCount",
                                                     "totalTokenCount",
                                                     "thoughtsTokenCount",
                                                     "cachedContentTokenCount"};
    for (const auto& [key, value] : meta->as_object()) {
        if (known.count(key) == 0) losses->push_back(unmapped("usageMetadata." + key, key));
    }
    return usage;
}

void merge_scattered_tool_results(std::vector<ir::Message>& messages) {
    std::vector<ir::Message> out;
    out.reserve(messages.size());
    for (std::size_t start = 0; start < messages.size();) {
        if (messages[start].role != "user") {
            out.push_back(std::move(messages[start++]));
            continue;
        }
        std::size_t end = start;
        std::optional<std::size_t> first, last;
        while (end < messages.size() && messages[end].role == "user") {
            if (std::any_of(messages[end].content.begin(), messages[end].content.end(),
                            [](const auto& b) { return std::holds_alternative<ir::ToolResultBlock>(b); })) {
                if (!first) first = end;
                last = end;
            }
            ++end;
        }
        if (!first) {
            for (auto i = start; i < end; ++i) out.push_back(std::move(messages[i]));
        } else {
            const auto merge_start = *first > start ? *first - 1 : start;
            for (auto i = start; i < merge_start; ++i) out.push_back(std::move(messages[i]));
            ir::Message merged = std::move(messages[merge_start]);
            for (auto i = merge_start + 1; i <= *last; ++i) {
                for (auto& block : messages[i].content) merged.content.push_back(std::move(block));
            }
            out.push_back(std::move(merged));
            for (auto i = *last + 1; i < end; ++i) out.push_back(std::move(messages[i]));
        }
        start = end;
    }
    messages = std::move(out);
}

// Restores call order inside an answering user message (INV-3): wire
// responses may arrive in any order, but IR tool results must follow the
// preceding assistant's tool_use order.
Status order_tool_results(std::vector<ir::Message>& messages) {
    constexpr auto mismatch = "function responses do not match the preceding assistant calls";
    std::vector<std::string> order;
    for (auto& message : messages) {
        if (message.role == "assistant") {
            if (!order.empty()) return err(mismatch);
            for (const auto& block : message.content) {
                if (std::holds_alternative<ir::ToolResultBlock>(block)) return err(mismatch);
                if (const auto* call = std::get_if<ir::ToolUseBlock>(&block)) {
                    order.push_back(call->id);
                }
            }
            continue;
        }
        std::map<std::string, std::size_t> by_id;
        std::vector<std::size_t> slots;
        for (std::size_t j = 0; j < message.content.size(); ++j) {
            if (const auto* result = std::get_if<ir::ToolResultBlock>(&message.content[j])) {
                by_id[result->tool_use_id] = j;
                slots.push_back(j);
            }
        }
        if (slots.size() != order.size() || by_id.size() != order.size()) return err(mismatch);
        if (order.empty()) continue;
        std::vector<std::size_t> source_slots;
        std::set<std::size_t> seen_slots;
        for (const auto& id : order) {
            auto it = by_id.find(id);
            if (it == by_id.end()) return err("function response belongs to another turn");
            if (!seen_slots.insert(it->second).second) return err("duplicate function call IDs");
            source_slots.push_back(it->second);
        }
        auto& content = message.content;
        std::vector<ir::Block> ordered;
        ordered.reserve(order.size());
        for (auto slot : source_slots) ordered.push_back(std::move(content[slot]));
        for (std::size_t k = 0; k < slots.size(); ++k) {
            content[slots[k]] = std::move(ordered[k]);
        }
        order.clear();
    }
    if (!order.empty()) return err(mismatch);
    return ok_status();
}

}  // namespace

StatusOr<Conversion<ir::Request>> decode_request(const Value& wire, const Options& opts) {
    if (!wire.is_object()) return err("request must be an object");
    std::vector<ir::Loss> losses;
    ir::Request request;
    std::string model;
    if (const Value* value = member(wire, "model")) {
        if (!value->is_string()) return err("model must be a string");
        model = value->as_string();
    } else {
        model = opts.request_model;
    }
    request.model = opts.model_map.map(model);

    if (const Value* instruction = member(wire, "systemInstruction")) {
        if (!instruction->is_object()) return err("systemInstruction must be an object");
        std::string role;
        OXA_RETURN_IF_ERROR(string_field(*instruction, "role", &role));
        if (!role.empty() && role != "user") return err("systemInstruction role must be user");
        const Value* parts = member(*instruction, "parts");
        if (parts == nullptr || !parts->is_array()) return err("systemInstruction.parts must be an array");
        for (std::size_t i = 0; i < parts->as_array().size(); ++i) {
            const Value& part = parts->as_array()[i];
            if (!part.is_object()) return err("systemInstruction.parts must contain objects");
            std::string text;
            OXA_RETURN_IF_ERROR(string_field(part, "text", &text));
            request.system.push_back(ir::TextBlock{text});
            for (const auto& [key, value] : part.as_object()) {
                if (key != "text") {
                    losses.push_back(unmapped("systemInstruction.parts[" + std::to_string(i) +
                                                  "]." + key,
                                              key));
                }
            }
        }
        for (const auto& [key, value] : instruction->as_object()) {
            if (key != "parts" && key != "role") {
                losses.push_back(unmapped("systemInstruction." + key, key));
            }
        }
    }

    CallRegistry calls;
    if (const Value* contents = member(wire, "contents")) {
        if (!contents->is_array()) return err("contents must be an array");
        for (std::size_t i = 0; i < contents->as_array().size(); ++i) {
            const Value& content = contents->as_array()[i];
            if (!content.is_object()) return err("contents must contain objects");
            std::string role;
            OXA_RETURN_IF_ERROR(string_field(content, "role", &role));
            if (role.empty()) {
                if (i != 0) return err("contents[" + std::to_string(i) + "] has no role");
                role = "user";
            }
            if (role != "user" && role != "model") {
                return err("contents[" + std::to_string(i) + "] has an invalid role");
            }
            const Value* parts = member(content, "parts");
            if (parts == nullptr || !parts->is_array()) {
                return err("contents[" + std::to_string(i) + "].parts must be an array");
            }
            ir::Message message;
            message.role = role == "model" ? "assistant" : "user";
            for (std::size_t j = 0; j < parts->as_array().size(); ++j) {
                OXA_ASSIGN_OR_RETURN(
                    auto block,
                    decode_part(parts->as_array()[j], static_cast<std::int64_t>(i),
                                static_cast<std::int64_t>(j), &calls, &losses,
                                "contents[" + std::to_string(i) + "].parts[" + std::to_string(j) + "]",
                                opts, role));
                if (block.has_value()) message.content.push_back(std::move(*block));
            }
            for (const auto& [key, value] : content.as_object()) {
                if (key != "role" && key != "parts") {
                    losses.push_back(unmapped("contents[" + std::to_string(i) + "]." + key, key));
                }
            }
            request.messages.push_back(std::move(message));
        }
    }
    merge_scattered_tool_results(request.messages);
    for (auto& message : request.messages) {
        if (message.content.empty()) message.content.push_back(ir::TextBlock{""});
    }
    OXA_RETURN_IF_ERROR(order_tool_results(request.messages));

    if (const Value* tools = member(wire, "tools")) {
        if (!tools->is_array()) return err("tools must be an array");
        OXA_ASSIGN_OR_RETURN(auto decoded, decode_tools(*tools, &losses));
        if (!decoded.empty()) request.tools = std::move(decoded);
    }
    if (const Value* config = member(wire, "toolConfig")) {
        OXA_ASSIGN_OR_RETURN(auto choice, decode_tool_choice(*config, &losses));
        request.tool_choice = std::move(choice);
    }

    ir::Params params;
    bool has_params = false;
    std::vector<ir::NativeAnnotation> native;
    if (const Value* config = member(wire, "generationConfig")) {
        if (!config->is_object()) return err("generationConfig must be an object");
        if (const Value* value = member(*config, "temperature")) {
            if (!value->is_number()) return err("temperature must be a number");
            params.temperature = value->is_int() ? static_cast<double>(value->as_int())
                                                 : value->as_double();
            has_params = true;
        }
        if (const Value* value = member(*config, "topP")) {
            if (!value->is_number()) return err("topP must be a number");
            params.top_p = value->is_int() ? static_cast<double>(value->as_int())
                                           : value->as_double();
            has_params = true;
        }
        if (const Value* value = member(*config, "maxOutputTokens")) {
            if (!value->is_int()) return err("maxOutputTokens must be an integer");
            params.max_tokens = value->as_int();
            has_params = true;
        }
        if (const Value* value = member(*config, "stopSequences")) {
            if (!value->is_array()) return err("stopSequences must be an array");
            std::vector<std::string> stops;
            for (const auto& item : value->as_array()) {
                if (!item.is_string()) return err("stopSequences must contain strings");
                stops.push_back(item.as_string());
            }
            params.stop_sequences = std::move(stops);
            has_params = true;
        }
        if (const Value* value = member(*config, "responseLogprobs")) {
            if (!value->is_bool()) return err("responseLogprobs must be a boolean");
            params.logprobs = value->as_bool();
            has_params = true;
        }
        if (const Value* value = member(*config, "logprobs")) {
            if (!value->is_int()) return err("logprobs must be an integer");
            params.top_logprobs = value->as_int();
            has_params = true;
        }
        if (const Value* value = member(*config, "topK")) {
            native.push_back(ir::NativeAnnotation{"google", "top_k", raw_text(*value),
                                                  std::nullopt, std::nullopt});
        }
        if (const Value* thinking = member(*config, "thinkingConfig")) {
            if (!thinking->is_object()) return err("thinkingConfig must be an object");
            std::string level;
            OXA_RETURN_IF_ERROR(string_field(*thinking, "thinkingLevel", &level));
            if (!level.empty()) {
                std::string lowered = level;
                std::transform(lowered.begin(), lowered.end(), lowered.begin(),
                               [](unsigned char c) { return static_cast<char>(std::tolower(c)); });
                static const std::set<std::string> efforts = {"minimal", "low", "medium", "high",
                                                              "xhigh"};
                if (efforts.count(lowered) == 0) return err("unknown thinkingLevel \"" + level + "\"");
                params.reasoning_effort = lowered;
                has_params = true;
                native.push_back(ir::NativeAnnotation{
                    "google", "thinking_level", json::serialize(Value::string(level)),
                    std::nullopt, std::nullopt});
            }
            if (const Value* budget = member(*thinking, "thinkingBudget")) {
                if (!budget->is_int() || budget->as_int() < 0) {
                    return err("thinkingBudget must be a non-negative integer");
                }
                ir::NativeAnnotation annotation{"google", "thinking_budget", raw_text(*budget),
                                                std::nullopt, std::nullopt};
                // N-NAT-3 §3.1: a budget without an explicit level approximates
                // the IR effort and records the projection for exact restore.
                if (level.empty()) {
                    const std::int64_t value = budget->as_int();
                    const std::string mapped = value <= 1024   ? "minimal"
                                               : value <= 2048 ? "low"
                                               : value <= 8192 ? "medium"
                                                               : "high";
                    params.reasoning_effort = mapped;
                    has_params = true;
                    annotation.projection = ir::NativeProjection{"budget", mapped};
                }
                native.push_back(std::move(annotation));
            }
            if (const Value* include = member(*thinking, "includeThoughts")) {
                if (!include->is_bool()) return err("includeThoughts must be boolean");
                native.push_back(ir::NativeAnnotation{
                    "google", "thinking_include_thoughts", raw_text(*include), std::nullopt,
                    std::nullopt});
            }
            for (const auto& [key, value] : thinking->as_object()) {
                if (key != "thinkingLevel" && key != "thinkingBudget" &&
                    key != "includeThoughts") {
                    losses.push_back(unmapped("generationConfig.thinkingConfig." + key, key));
                }
            }
        }
        const Value* schema = member(*config, "responseSchema");
        const Value* schema_json = member(*config, "responseJsonSchema");
        if (schema != nullptr && schema_json != nullptr) {
            return err("generationConfig carries both responseSchema and responseJsonSchema");
        }
        const Value* chosen = schema != nullptr ? schema : schema_json;
        if (chosen != nullptr) {
            if (!chosen->is_object()) return err("response schema must be a JSON object");
            ir::ResponseFormat format;
            format.type = "json_schema";
            format.schema = *chosen;
            params.response_format = std::move(format);
            has_params = true;
            native.push_back(ir::NativeAnnotation{
                "google", schema != nullptr ? "response_schema" : "response_json_schema",
                raw_text(*chosen), std::nullopt, std::nullopt});
        }
        std::string mime;
        OXA_RETURN_IF_ERROR(string_field(*config, "responseMimeType", &mime));
        if (mime == "application/json") {
            if (!params.response_format.has_value()) {
                ir::ResponseFormat format;
                format.type = "json_object";
                params.response_format = std::move(format);
                has_params = true;
            }
        } else if (mime == "text/plain") {
            ir::ResponseFormat format;
            format.type = "text";
            params.response_format = std::move(format);
            has_params = true;
        } else if (mime == "text/x.enum") {
            native.push_back(ir::NativeAnnotation{"google", "text_enum_mime",
                                                  json::serialize(Value::string(mime)),
                                                  std::nullopt, std::nullopt});
        } else if (!mime.empty()) {
            losses.push_back(unmapped("generationConfig.responseMimeType", "responseMimeType"));
        }
        static const std::set<std::string_view> known = {
            "temperature", "topP", "maxOutputTokens", "stopSequences", "topK", "thinkingConfig",
            "responseSchema", "responseJsonSchema", "responseMimeType", "responseLogprobs",
            "logprobs"};
        static const std::set<std::string_view> audited = {"candidateCount", "seed",
                                                           "presencePenalty", "frequencyPenalty"};
        for (const auto& [key, value] : config->as_object()) {
            if (audited.count(key) != 0) {
                losses.push_back(unmapped("generationConfig." + key, key));
            } else if (known.count(key) == 0) {
                losses.push_back(unmapped("generationConfig." + key, key));
            }
        }
    }
    if (const Value* settings = member(wire, "safetySettings")) {
        native.push_back(ir::NativeAnnotation{"google", "safety_settings", raw_text(*settings),
                                              std::nullopt, std::nullopt});
    }
    if (has_params) request.params = std::move(params);
    request.native = std::move(native);

    static const std::set<std::string_view> known = {"model", "contents", "systemInstruction",
                                                     "tools", "toolConfig", "generationConfig",
                                                     "safetySettings"};
    for (const auto& [key, value] : wire.as_object()) {
        if (known.count(key) == 0) losses.push_back(unmapped(key, key));
    }
    oxa::google::detail::order_losses_by_source(wire, losses);
    return Conversion<ir::Request>{std::move(request), std::move(losses)};
}


static StatusOr<ir::CitationConversion<ir::Response>> decode_response_internal(
    const Value& wire, const Options& opts, bool with_citations) {
    if (!wire.is_object()) return err("response must be an object");
    std::vector<ir::Loss> losses;
    ir::Response response;
    std::string response_id;
    std::string model_version;
    OXA_RETURN_IF_ERROR(string_field(wire, "responseId", &response_id));
    OXA_RETURN_IF_ERROR(string_field(wire, "modelVersion", &model_version));
    response.id = response_id;
    response.model = opts.model_map.map(model_version);
    OXA_ASSIGN_OR_RETURN(response.usage, decode_usage(member(wire, "usageMetadata"), &losses));

    const Value* candidates = member(wire, "candidates");
    if (candidates == nullptr || !candidates->is_array() || candidates->as_array().empty()) {
        const Value* feedback = member(wire, "promptFeedback");
        if (feedback != nullptr) {
            if (!feedback->is_object()) return err("promptFeedback must be an object");
            std::string block_reason;
            OXA_RETURN_IF_ERROR(string_field(*feedback, "blockReason", &block_reason));
            if (!block_reason.empty()) {
                losses.push_back(make_loss("promptFeedback.blockReason", "blockReason",
                                           std::string(ir::LOSS_DEGRADED),
                                           "promptFeedback block reason degrades to refusal"));
                if (const Value* ratings = member(*feedback, "safetyRatings")) {
                    if (!ratings->is_array()) return err("safetyRatings must be an array");
                    for (std::size_t i = 0; i < ratings->as_array().size(); ++i) {
                        const Value& rating = ratings->as_array()[i];
                        if (!rating.is_object()) return err("safetyRatings must contain objects");
                        for (const auto& [key, value] : rating.as_object()) {
                            losses.push_back(make_loss(
                                "promptFeedback.safetyRatings[" + std::to_string(i) + "]." + key,
                                key, std::string(ir::LOSS_UNMAPPED_FIELD),
                                "Gemini safety rating field " + key + " has no IR equivalent"));
                        }
                    }
                }
                for (const auto& [key, value] : feedback->as_object()) {
                    if (key != "blockReason" && key != "safetyRatings") {
                        losses.push_back(unmapped("promptFeedback." + key, key));
                    }
                }
                for (const auto& [key, value] : wire.as_object()) {
                    if (key != "responseId" && key != "modelVersion" && key != "candidates" &&
                        key != "promptFeedback" && key != "usageMetadata") {
                        losses.push_back(unmapped(key, key));
                    }
                }
                response.stop_reason = std::string(ir::STOP_REFUSAL);
                oxa::google::detail::order_losses_by_source(wire, losses);
                return ir::CitationConversion<ir::Response>{std::move(response), {},
                                                            std::move(losses)};
            }
        }
        return err("response carries no candidates");
    }
    for (std::size_t i = 1; i < candidates->as_array().size(); ++i) {
        losses.push_back(make_loss("candidates[" + std::to_string(i) + "]", "type",
                                   std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                   "additional candidates are not represented"));
    }
    const Value& candidate = candidates->as_array()[0];
    if (!candidate.is_object()) return err("candidates[0] must be an object");
    OXA_RETURN_IF_ERROR(detail::validate_candidate_fields(candidate));
    const bool citations_with_metadata =
        with_citations &&
        (member(candidate, "groundingMetadata") != nullptr ||
         member(candidate, "citationMetadata") != nullptr);
    std::vector<std::optional<ir::Block>> part_blocks;
    std::vector<std::int64_t> part_block_indexes;
    std::vector<bool> part_own_text_empty;
    std::vector<bool> part_is_text;
    if (const Value* content = member(candidate, "content")) {
        if (!content->is_object()) return err("candidates[0].content must be an object");
        const Value* parts = member(*content, "parts");
        if (parts == nullptr || !parts->is_array()) {
            return err("candidates[0].content.parts must be an array");
        }
        CallRegistry calls;
        part_blocks.reserve(parts->as_array().size());
        if (citations_with_metadata) {
            part_own_text_empty.assign(parts->as_array().size(), false);
            part_is_text.assign(parts->as_array().size(), false);
        }
        for (std::size_t j = 0; j < parts->as_array().size(); ++j) {
            OXA_ASSIGN_OR_RETURN(
                auto block,
                decode_part(parts->as_array()[j], 0, static_cast<std::int64_t>(j), &calls, &losses,
                            "candidates[0].content.parts[" + std::to_string(j) + "]", opts, "model", true));
            part_blocks.push_back(std::move(block));
        }
        // Record each part's own text emptiness before blocks are moved into
        // the response: a signed empty part merged by N-GM-26 must still
        // validate its range against its own empty text.
        if (citations_with_metadata) {
            for (std::size_t j = 0; j < part_blocks.size(); ++j) {
                if (!part_blocks[j].has_value()) continue;
                if (const auto* text = std::get_if<ir::TextBlock>(&*part_blocks[j])) {
                    part_own_text_empty[j] = text->text.empty();
                    part_is_text[j] = true;
                }
            }
        }
        for (auto& block : part_blocks) {
            if (!block.has_value()) {
                part_block_indexes.push_back(-1);
                continue;
            }
            if (auto* text = std::get_if<ir::TextBlock>(&*block);
                text != nullptr && text->text.empty() && text->signature.has_value() &&
                !response.content.empty()) {
                if (auto* last = std::get_if<ir::TextBlock>(&response.content.back());
                    last != nullptr && !last->signature.has_value()) {
                    last->signature = text->signature;
                    part_block_indexes.push_back(
                        static_cast<std::int64_t>(response.content.size()) - 1);
                    continue;
                }
            }
            part_block_indexes.push_back(static_cast<std::int64_t>(response.content.size()));
            response.content.push_back(std::move(*block));
        }
        for (const auto& [key, value] : content->as_object()) {
            if (key != "role" && key != "parts") {
                losses.push_back(unmapped("candidates[0].content." + key, key));
            }
        }
    }
    std::string finish;
    if (member(candidate, "finishReason") == nullptr) {
        return err("response candidate has no finishReason");
    }
    OXA_RETURN_IF_ERROR(string_field(candidate, "finishReason", &finish));
    if (finish.empty()) return err("response candidate has no finishReason");
    bool has_call = false;
    for (const auto& block : response.content) {
        if (std::holds_alternative<ir::ToolUseBlock>(block)) has_call = true;
    }
    if (finish == "STOP") {
        response.stop_reason = has_call ? std::string(ir::STOP_TOOL_USE) : std::string(ir::STOP_END_TURN);
    } else if (finish == "MAX_TOKENS") {
        response.stop_reason = std::string(ir::STOP_MAX_TOKENS);
    } else if (is_filter_reason(finish)) {
        response.stop_reason = std::string(ir::STOP_REFUSAL);
        losses.push_back(make_loss("candidates[0].finishReason", "finishReason",
                                   std::string(ir::LOSS_DEGRADED),
                                   "filtered finish reason " + finish + " has no IR equivalent"));
    } else {
        response.stop_reason = std::string(ir::STOP_OTHER);
        losses.push_back(make_loss("candidates[0].finishReason", "finishReason",
                                   std::string(ir::LOSS_UNMAPPED_VALUE),
                                   "unmapped finish reason " + finish));
    }
    static const std::set<std::string_view> known_candidate = {"index", "content", "finishReason"};
    for (const auto& [key, value] : candidate.as_object()) {
        if (known_candidate.count(key) != 0) continue;
        if (with_citations && (key == "citationMetadata" || key == "groundingMetadata")) {
            continue;
        }
        if (key == "finishMessage" || key == "continuationToken") {
            if (value.is_null() || (value.is_string() && value.as_string().empty())) continue;
        } else if (key == "avgLogprobs" || key == "tokenCount") {
            if (value.is_null()) continue;
        }
        losses.push_back(make_loss("candidates[0]." + key, key,
                                   std::string(ir::LOSS_UNMAPPED_FIELD),
                                   "Gemini candidate field " + key + " has no IR equivalent"));
    }
    std::vector<ir::WebCitation> citations;
    if (citations_with_metadata) {
        const detail::CitationMetadataView doc{
            member(candidate, "groundingMetadata"), member(candidate, "citationMetadata")};
        std::vector<detail::CitationPart> parts;
        parts.reserve(part_block_indexes.size());
        for (std::size_t j = 0; j < part_block_indexes.size(); ++j) {
            detail::CitationPart part;
            const std::int64_t block_index = part_block_indexes[j];
            // N-GM-64 verifies the segment against the part's own text: a
            // signed empty part merged by N-GM-26 keeps its empty text, so a
            // range inside it reports L31; BlockIndex is the final IR position.
            if (block_index >= 0 && j < part_is_text.size() && part_is_text[j]) {
                part.block_index = block_index;
                part.is_text = true;
                if (!part_own_text_empty[j]) {
                    if (const auto* block = std::get_if<ir::TextBlock>(
                            &response.content[static_cast<std::size_t>(block_index)])) {
                        part.text = block->text;
                    }
                }
            }
            parts.push_back(part);
        }
        const std::vector<detail::CitationMetadataView> docs{doc};
        OXA_ASSIGN_OR_RETURN(auto extracted, detail::extract_web_citations(docs, parts));
        citations = std::move(extracted.citations);
        losses.insert(losses.end(), extracted.losses.begin(), extracted.losses.end());
    }
    for (const auto& [key, value] : wire.as_object()) {
        if (key != "responseId" && key != "modelVersion" && key != "candidates" &&
            key != "promptFeedback" && key != "usageMetadata") {
            losses.push_back(unmapped(key, key));
        }
    }
    oxa::google::detail::order_losses_by_source(wire, losses);
    return ir::CitationConversion<ir::Response>{std::move(response), std::move(citations),
                                                std::move(losses)};
}

StatusOr<Conversion<ir::Response>> decode_response(const Value& wire, const Options& opts) {
    OXA_ASSIGN_OR_RETURN(auto conversion, decode_response_internal(wire, opts, false));
    return Conversion<ir::Response>{std::move(conversion.value), std::move(conversion.losses)};
}

StatusOr<ir::CitationConversion<ir::Response>> decode_response_with_citations(
    const Value& wire, const Options& opts) {
    return decode_response_internal(wire, opts, true);
}

StatusOr<Conversion<ir::Request>> decode_request(std::string_view wire_json, const Options& opts) {
    OXA_ASSIGN_OR_RETURN(auto wire, json::parse_lossless(wire_json));
    return decode_request(wire, opts);
}

StatusOr<Conversion<ir::Response>> decode_response(std::string_view wire_json, const Options& opts) {
    OXA_ASSIGN_OR_RETURN(auto wire, json::parse(wire_json));
    return decode_response(wire, opts);
}

StatusOr<ir::CitationConversion<ir::Response>> decode_response_with_citations(
    std::string_view wire_json, const Options& opts) {
    OXA_ASSIGN_OR_RETURN(auto wire, json::parse(wire_json));
    return decode_response_with_citations(wire, opts);
}

StatusOr<ir::SignatureConversion<ir::Response>> decode_response_with_signature_bindings(
    const json::Value& wire, const Options& opts) {
    OXA_ASSIGN_OR_RETURN(auto conversion, decode_response(wire, opts));
    auto bindings = ir::response_signature_bindings(conversion.value,
                                                    ir::SIGNATURE_ORIGIN_GENERATE_CONTENT);
    return ir::SignatureConversion<ir::Response>{std::move(conversion.value), std::move(bindings),
                                                 std::move(conversion.losses)};
}

StatusOr<ir::SignatureConversion<ir::Response>> decode_response_with_signature_bindings(
    std::string_view wire_json, const Options& opts) {
    OXA_ASSIGN_OR_RETURN(auto wire, json::parse(wire_json));
    return decode_response_with_signature_bindings(wire, opts);
}

}  // namespace oxa::google::gemini