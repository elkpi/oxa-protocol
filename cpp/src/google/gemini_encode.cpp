#include "../json_source.hpp"
#include "oxa/google/gemini.hpp"
#include "gemini_internal.hpp"
#include "oxa/schema_dialect.hpp"
#include "gemini_json.hpp"

#include <limits>

#include <algorithm>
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

ir::Loss unmapped(const std::string& path, const std::string& field) {
    return make_loss(path, field, std::string(ir::LOSS_UNMAPPED_FIELD),
                     "Gemini " + field + " has no IR equivalent");
}

// Reports non-Google annotations omitted on a retained block host (N-GM-26).
static void foreign_native_losses(const std::vector<ir::NativeAnnotation>& native,
                                  const std::string& loc, std::vector<ir::Loss>& losses) {
    for (const auto& ann : native) {
        if (ann.source != "google") losses.push_back(unmapped(loc + ".native." + ann.kind, ann.kind));
    }
}

const json::Value* member(const json::Value& object, std::string_view key) {
    return object.is_object() ? object.find(key) : nullptr;
}

std::string prefix_of(const Options& opts) {
    return opts.tool_id_prefix.empty() ? std::string(DEFAULT_TOOL_ID_PREFIX) : opts.tool_id_prefix;
}

bool is_synthetic_id(const Options& opts, const std::string& id) {
    const std::string prefix = prefix_of(opts);
    return id.size() > prefix.size() && id.substr(0, prefix.size()) == prefix;
}

bool has_tool_result(const std::vector<ir::Block>& blocks) {
    for (const auto& block : blocks) {
        if (std::holds_alternative<ir::ToolResultBlock>(block)) return true;
    }
    return false;
}

// N-GM-24: whether a named tool choice references a tool Gemini drops.
bool tool_choice_dropped(const ir::Request& req) {
    if (!req.tool_choice.has_value()) return false;
    const ir::ToolChoice& choice = *req.tool_choice;
    const std::string kind = choice.tool_type.value_or("function");
    const std::string name = choice.name.value_or("");
    if (!req.tools.has_value()) return true;
    for (const auto& tool : *req.tools) {
        if (tool.name != name) continue;
        if (kind == "function" && (tool.type.empty() || tool.type == "function")) return false;
        if (kind == "native" && tool.type == "native" &&
            tool.source.value_or("") == "google") {
            return false;
        }
    }
    return true;
}

struct MergedMessage {
    ir::Message message;
    std::vector<std::string> paths;
    std::vector<ir::SignatureRef> refs;
};

std::vector<MergedMessage> merge_same_role(const std::vector<ir::Message>& messages) {
    std::vector<MergedMessage> out;
    for (std::size_t i = 0; i < messages.size(); ++i) {
        const auto& message = messages[i];
        std::vector<std::string> paths;
        std::vector<ir::SignatureRef> refs;
        for (std::size_t j = 0; j < message.content.size(); ++j) {
            paths.push_back("messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "]");
            refs.push_back(ir::request_signature_ref(static_cast<std::int64_t>(i),
                                                     static_cast<std::int64_t>(j)));
        }
        if (!out.empty() && out.back().message.role == message.role &&
            !(out.back().message.role == "user" && has_tool_result(out.back().message.content))) {
            for (const auto& block : message.content) out.back().message.content.push_back(block);
            for (auto& path : paths) out.back().paths.push_back(std::move(path));
            for (auto& ref : refs) out.back().refs.push_back(ref);
        } else {
            out.push_back(MergedMessage{message, std::move(paths), std::move(refs)});
        }
    }
    return out;
}

struct EncodedCall {
    std::string name;
    bool native = false;
};

StatusOr<std::map<std::string, EncodedCall>> index_calls(const ir::Request& request,
                                                         const Options& opts) {
    std::map<std::string, EncodedCall> calls;
    for (const auto& message : request.messages) {
        for (const auto& block : message.content) {
            const auto* call = std::get_if<ir::ToolUseBlock>(&block);
            if (call == nullptr) continue;
            if (calls.count(call->id) != 0) {
                return oxa::invalid_argument("gemini: duplicate tool-use id \"" + call->id + "\"");
            }
            calls[call->id] = EncodedCall{call->name, !is_synthetic_id(opts, call->id)};
        }
    }
    return calls;
}

StatusOr<json::Value> parse_object_text(std::string_view text, std::string_view what) {
    OXA_ASSIGN_OR_RETURN(auto value, json::parse(text));
    if (!value.is_object()) {
        return oxa::invalid_argument("gemini: " + std::string(what) + " must be a JSON object");
    }
    return value;
}

Status validate_audio_source(const ir::AudioSource& source, const std::string& loc) {
    return ir::validate_audio_source_value(source, "gemini: " + loc);
}

StatusOr<std::vector<json::Value>> encode_parts(
    const std::vector<ir::Block>& blocks, const std::string& path,
    const std::map<std::string, EncodedCall>& calls, const Options& opts, bool* saw_call,
    std::vector<ir::Loss>* losses, bool allow_audio = false,
    const std::vector<std::string>* original_paths = nullptr,
    const ir::SignatureGate* signature_gate = nullptr,
    const std::vector<ir::SignatureRef>* signature_refs = nullptr);

std::vector<ir::Block> content_of(const ir::ToolResultBlock& result) {
    std::vector<ir::Block> content;
    for (const auto& holder : result.content) content.push_back(holder.block);
    return content;
}

StatusOr<std::vector<json::Value>> encode_parts(
    const std::vector<ir::Block>& blocks, const std::string& path,
    const std::map<std::string, EncodedCall>& calls, const Options& opts, bool* saw_call,
    std::vector<ir::Loss>* losses, bool allow_audio,
    const std::vector<std::string>* original_paths,
    const ir::SignatureGate* signature_gate,
    const std::vector<ir::SignatureRef>* signature_refs) {
    std::vector<json::Value> parts;
    for (std::size_t i = 0; i < blocks.size(); ++i) {
        const std::string loc = original_paths ? (*original_paths)[i] : path + "[" + std::to_string(i) + "]";
        const ir::Block& block = blocks[i];
        OXA_RETURN_IF_ERROR(ir::validate_block_standard_fields(block, loc));
        const auto gated_signature =
            [&](const std::optional<std::string>& original)
            -> StatusOr<std::optional<std::string>> {
            if (signature_gate == nullptr || !signature_gate->active) {
                return std::optional<std::string>(original);
            }
            if (signature_refs == nullptr || i >= signature_refs->size()) {
                return oxa::invalid_argument("gemini: missing original signature position");
            }
            const auto resolved = signature_gate->resolve((*signature_refs)[i], block, loc);
            if (resolved.loss.has_value()) losses->push_back(*resolved.loss);
            if (resolved.signature.empty()) return std::optional<std::string>{};
            return std::optional<std::string>(resolved.signature);
        };
        if (const auto* text = std::get_if<ir::TextBlock>(&block)) {
            OXA_ASSIGN_OR_RETURN(const auto signature, gated_signature(text->signature));
            if (blocks.size() > 1 && text->text.empty() && !signature.has_value() &&
                (!text->citations.has_value() || text->citations->empty()) && text->native.empty()) continue;
            if (text->citations.has_value() && !text->citations->empty()) {
                losses->push_back(make_loss(loc + ".citations", "citations",
                                            std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                            "Gemini has no text citations field"));
            }
            for (auto& loss : ir::phase_omissions(loc + ".phase", text->phase)) {
                losses->push_back(std::move(loss));
            }
            for (const auto& ann : text->native) {
                losses->push_back(unmapped(loc + ".native." + ann.kind, ann.kind));
            }
            json::Value part = json::Value::object();
            part.set("text", json::Value::string(text->text));
            if (signature.has_value()) {
                part.set("thoughtSignature", json::Value::string(*signature));
            }
            parts.push_back(std::move(part));
        } else if (const auto* thinking = std::get_if<ir::ThinkingBlock>(&block)) {
            foreign_native_losses(thinking->native, loc, *losses);
            OXA_ASSIGN_OR_RETURN(const auto signature, gated_signature(thinking->signature));
            for (auto& loss : ir::thinking_kind_omissions(loc + ".kind", thinking->kind)) {
                losses->push_back(std::move(loss));
            }
            json::Value part = json::Value::object();
            part.set("text", json::Value::string(thinking->thinking));
            part.set("thought", json::Value::boolean(true));
            if (signature.has_value()) {
                part.set("thoughtSignature", json::Value::string(*signature));
            }
            parts.push_back(std::move(part));
        } else if (const auto* audio = std::get_if<ir::AudioBlock>(&block)) {
            auto source_status = validate_audio_source(audio->source, loc);
            if (!source_status.ok()) return source_status;
            auto native_status = ir::validate_audio_native(*audio, loc);
            if (!native_status.ok()) return native_status;
            json::Value part = json::Value::object();
            if (!allow_audio) {
                losses->push_back(make_loss(loc, "type", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                            "audio input has no representation on the target face"));
                continue;
            }
            if (audio->source.type == "inline") {
                json::Value blob = json::Value::object();
                blob.set("mimeType", json::Value::string(audio->source.media_type.value_or("")));
                blob.set("data", json::Value::string(audio->source.data.value_or("")));
                part.set("inlineData", std::move(blob));
            } else if (audio->source.provider.value_or("") == "google" &&
                       audio->source.reference_type.value_or("") == "file_uri") {
                json::Value blob = json::Value::object();
                blob.set("mimeType", json::Value::string(audio->source.media_type.value_or("")));
                blob.set("fileUri", json::Value::string(audio->source.value.value_or("")));
                part.set("fileData", std::move(blob));
            } else {
                losses->push_back(make_loss(loc, "type", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                            "audio input has no representation on the target face"));
                continue;
            }
            parts.push_back(std::move(part));
            auto native_losses = ir::audio_native_omission_losses(*audio, loc, "gemini");
            losses->insert(losses->end(), native_losses.begin(), native_losses.end());
        } else if (const auto* image = std::get_if<ir::ImageBlock>(&block)) {
            json::Value part = json::Value::object();
            const std::string mime = image->media_type.value_or("");
            if (image->data.has_value()) {
                json::Value blob = json::Value::object();
                blob.set("mimeType", json::Value::string(mime));
                blob.set("data", json::Value::string(*image->data));
                part.set("inlineData", std::move(blob));
            } else if (image->url.has_value()) {
                if (mime.empty()) {
                    losses->push_back(make_loss(loc, "media_type",
                                                std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                                "Gemini image URLs require a media type"));
                    continue;
                }
                json::Value blob = json::Value::object();
                blob.set("mimeType", json::Value::string(mime));
                blob.set("fileUri", json::Value::string(*image->url));
                part.set("fileData", std::move(blob));
            } else {
                return oxa::invalid_argument("gemini: " + loc +
                                             " image carries neither data nor url");
            }
            parts.push_back(std::move(part));
            foreign_native_losses(image->native, loc, *losses);
        } else if (const auto* document = std::get_if<ir::DocumentBlock>(&block)) {
            if (document->file_id.has_value() ||
                (document->media_type.has_value() && *document->media_type != "application/pdf")) {
                return oxa::invalid_argument("gemini: " + loc +
                                             " document must be an inline or URL PDF");
            }
            json::Value part = json::Value::object();
            if (document->data.has_value()) {
                json::Value blob = json::Value::object();
                blob.set("mimeType", json::Value::string("application/pdf"));
                blob.set("data", json::Value::string(*document->data));
                part.set("inlineData", std::move(blob));
            } else if (document->url.has_value()) {
                json::Value blob = json::Value::object();
                blob.set("mimeType", json::Value::string("application/pdf"));
                blob.set("fileUri", json::Value::string(*document->url));
                part.set("fileData", std::move(blob));
            } else {
                return oxa::invalid_argument("gemini: " + loc +
                                             " document carries neither data nor url");
            }
            parts.push_back(std::move(part));
            foreign_native_losses(document->native, loc, *losses);
        } else if (const auto* call = std::get_if<ir::ToolUseBlock>(&block)) {
            if (call->id.empty() || call->name.empty()) {
                return oxa::invalid_argument("gemini: " + loc +
                                             " functionCall requires non-empty id and name");
            }
            foreign_native_losses(call->native, loc, *losses);
            if (!*saw_call && (!call->signature.has_value() || call->signature->empty())) {
                losses->push_back(make_loss(loc, "signature", std::string(ir::LOSS_DEGRADED),
                                            "function call history carries no thought signature"));
            }
            *saw_call = true;
            OXA_ASSIGN_OR_RETURN(const auto signature, gated_signature(call->signature));
            OXA_ASSIGN_OR_RETURN(auto args, parse_object_text(call->input, "functionCall args"));
            (void)args;
            json::Value function_call = json::Value::object();
            if (!is_synthetic_id(opts, call->id)) {
                function_call.set("id", json::Value::string(call->id));
            }
            function_call.set("name", json::Value::string(call->name));
            // INV-1: the argument text is carried verbatim, never re-marshaled.
            function_call.set("args", json::Value::raw(std::string(call->input)));
            json::Value part = json::Value::object();
            part.set("functionCall", std::move(function_call));
            if (signature.has_value()) {
                part.set("thoughtSignature", json::Value::string(*signature));
            }
            parts.push_back(std::move(part));
        } else if (const auto* result = std::get_if<ir::ToolResultBlock>(&block)) {
            const auto call_it = calls.find(result->tool_use_id);
            if (call_it == calls.end()) {
                return oxa::invalid_argument("gemini: " + loc + " tool result id \"" +
                                             result->tool_use_id + "\" has no matching call");
            }
            const std::string key = result->is_error ? "error" : "output";
            json::Value function_response = json::Value::object();
            if (call_it->second.native) {
                function_response.set("id", json::Value::string(result->tool_use_id));
            }
            function_response.set("name", json::Value::string(call_it->second.name));
            const auto content = content_of(*result);
            if (content.size() == 1) {
                const auto* text = std::get_if<ir::TextBlock>(&content[0]);
                if (text != nullptr && !text->signature.has_value()) {
                    foreign_native_losses(text->native, loc + ".content[0]", *losses);
                    bool restored = false;
                    for (const auto& ann : result->native) {
                        if (ann.source != "google" || ann.kind != "function_response") continue;
                        auto parsed = json::parse_lossless(ann.value);
                        if (!parsed.ok() || !parsed->is_object()) break;
                        const json::Value* projected = member(*parsed, "output");
                        bool projected_error = false;
                        if (projected == nullptr) {
                            projected = member(*parsed, "error");
                            projected_error = projected != nullptr;
                        }
                        const json::Value& projected_value = projected != nullptr ? *projected : *parsed;
                        const auto raw = projected_value.raw_slice();
                        const std::string projected_text = projected_value.is_string()
                            ? projected_value.as_string()
                            : detail::compact_json_text(raw.empty() ? json::serialize(projected_value)
                                                                    : std::string(raw));
                        if (projected_text == text->text && projected_error == result->is_error) {
                            // INV-1: restore the original response text verbatim.
                            function_response.set("response", json::Value::raw(ann.value));
                            for (auto& loss : ir::phase_omissions(loc + ".content[0].phase", text->phase)) {
                                losses->push_back(std::move(loss));
                            }
                            restored = true;
                        }
                        break;
                    }
                    if (!restored) {
                        json::Value response = json::Value::object();
                        response.set(key, json::Value::string(text->text));
                        function_response.set("response", std::move(response));
                    }
                } else {
                    json::Value response = json::Value::object();
                    response.set(key, json::Value::string(""));
                    function_response.set("response", std::move(response));
                    bool local_saw = *saw_call;
                    OXA_ASSIGN_OR_RETURN(auto children,
                                         encode_parts(content, loc + ".content", calls, opts,
                                                      &local_saw, losses, true));
                    json::Value array = json::Value::array();
                    for (auto& child : children) array.push_back(std::move(child));
                    function_response.set("parts", std::move(array));
                }
            } else {
                json::Value response = json::Value::object();
                response.set(key, json::Value::string(""));
                function_response.set("response", std::move(response));
                bool local_saw = *saw_call;
                OXA_ASSIGN_OR_RETURN(auto children,
                                     encode_parts(content, loc + ".content", calls, opts,
                                                  &local_saw, losses, true));
                json::Value array = json::Value::array();
                for (auto& child : children) array.push_back(std::move(child));
                function_response.set("parts", std::move(array));
            }
            foreign_native_losses(result->native, loc, *losses);
            json::Value part = json::Value::object();
            part.set("functionResponse", std::move(function_response));
            parts.push_back(std::move(part));
        } else if (const auto* refusal = std::get_if<ir::RefusalBlock>(&block)) {
            losses->push_back(make_loss(loc, "type", std::string(ir::LOSS_DEGRADED),
                                        "refusal content is rendered as text"));
            for (auto& loss : ir::phase_omissions(loc + ".phase", refusal->phase)) {
                losses->push_back(std::move(loss));
            }
            json::Value part = json::Value::object();
            part.set("text", json::Value::string(refusal->refusal));
            parts.push_back(std::move(part));
        } else if (std::holds_alternative<ir::CompactionBlock>(block)) {
            losses->push_back(make_loss(loc, "type", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                        "Anthropic compaction block cannot be represented on the target face"));
        } else if (std::holds_alternative<ir::CompactionItemBlock>(block)) {
            losses->push_back(make_loss(loc, "type", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                        std::string(ir::COMPACTION_ITEM_LOSS_DETAIL)));
        } else {
            losses->push_back(make_loss(loc, "type", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                        "Gemini has no equivalent for this block"));
        }
    }
    return parts;
}

StatusOr<std::vector<json::Value>> encode_tools(const std::vector<ir::Tool>& tools,
                                                std::vector<ir::Loss>* losses,
                                                const ir::StrictRequestPlan* schema_plan) {
    std::vector<json::Value> out;
    for (std::size_t i = 0; i < tools.size(); ++i) {
        const ir::Tool& tool = tools[i];
        const std::string path = "tools[" + std::to_string(i) + "]";
        if (tool.type == "native") {
            if (tool.source.value_or("") != "google") {
                losses->push_back(make_loss(
                    path, "type", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                    "native tool \"" + tool.name + "\" from \"" + tool.source.value_or("") +
                        "\" cannot be represented by the target protocol"));
                continue;
            }
            const std::string definition = tool.definition.value_or("");
            OXA_ASSIGN_OR_RETURN(auto parsed, parse_object_text(definition, path + " google definition"));
            if (parsed.as_object().size() != 1 || parsed.find(tool.name) == nullptr) {
                return oxa::invalid_argument("gemini: " + path +
                                             " google definition is not a one-member object");
            }
            json::Value item = json::Value::object();
            item.set(tool.name, parsed.as_object().begin()->second);
            out.push_back(std::move(item));
        } else if (tool.type.empty() || tool.type == "function") {
            std::string schema_key = "parameters";
            for (const auto& ann : tool.native) {
                if (ann.source != "google" || ann.kind != "function_parameters") continue;
                OXA_ASSIGN_OR_RETURN(auto parsed, json::parse(ann.value));
                if (!parsed.is_string() ||
                    (parsed.as_string() != "parameters" &&
                     parsed.as_string() != "parametersJsonSchema")) {
                    return oxa::invalid_argument("gemini: " + path +
                                                 " invalid function parameters annotation");
                }
                schema_key = parsed.as_string();
                break;
            }
            if (schema_plan != nullptr) {
                const std::string host = schema_plan->tool_host(i);
                if (host == ir::kSchemaDialectGeminiSchema) schema_key = "parameters";
                else if (host == ir::kSchemaDialectGeminiJsonSchema) schema_key = "parametersJsonSchema";
            }
            json::Value declaration = json::Value::object();
            declaration.set("name", json::Value::string(tool.name));
            if (tool.has_description) {
                declaration.set("description", json::Value::string(tool.description));
            }
            // Keep each schema number's source token so JSON text output
            // preserves its spelling (spec/01 §3.5 INV-1).
            declaration.set(schema_key, tool.input_schema.is_object() ? json::detail::preserve_schema_numbers(tool.input_schema) : tool.input_schema);
            bool has_response = false;
            bool has_response_json = false;
            for (const auto& ann : tool.native) {
                if (ann.source != "google") continue;
                if (ann.kind == "response_schema") {
                    has_response = true;
                    declaration.set("response", json::Value::raw(ann.value));
                } else if (ann.kind == "response_json_schema") {
                    has_response_json = true;
                    declaration.set("responseJsonSchema", json::Value::raw(ann.value));
                }
            }
            if (has_response && has_response_json) {
                return oxa::invalid_argument(
                    "gemini: " + path +
                    " has both response_schema and response_json_schema annotations");
            }
            if (tool.strict.has_value()) {
                losses->push_back(make_loss(path + ".strict", "strict",
                                            std::string(ir::LOSS_UNMAPPED_FIELD),
                                            "Gemini has no strict field"));
            }
            for (const auto& ann : tool.native) {
                if (ann.source == "google") continue;
                losses->push_back(make_loss(path + ".native." + ann.kind, ann.kind,
                                            std::string(ir::LOSS_UNMAPPED_FIELD),
                                            "Gemini " + ann.kind + " has no IR equivalent"));
            }
            json::Value declarations = json::Value::array();
            declarations.push_back(std::move(declaration));
            json::Value item = json::Value::object();
            item.set("functionDeclarations", std::move(declarations));
            out.push_back(std::move(item));
        } else {
            losses->push_back(make_loss(path, "type", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                        "Gemini has no custom tool representation"));
        }
    }
    return out;
}

StatusOr<std::optional<std::string>> gemini_response_member(const ir::Request& req) {
    std::optional<std::string> dialect;
    for (const auto& ann : req.native) {
        if (ann.source != "google" ||
            (ann.kind != "response_schema" && ann.kind != "response_json_schema")) {
            continue;
        }
        if (dialect.has_value()) {
            return oxa::invalid_argument(
                "gemini: responseSchema and responseJsonSchema are mutually exclusive");
        }
        dialect = ann.kind;
    }
    return dialect;
}

StatusOr<json::Value> encode_params(const ir::Request& req,
                                    const std::vector<ir::NativeAnnotation>& native,
                                    std::vector<ir::Loss>* losses,
                                    const ir::StrictRequestPlan* schema_plan) {
    json::Value generation = json::Value::object();
    json::Value thinking = json::Value::object();
    bool has_thinking = false;
    OXA_ASSIGN_OR_RETURN(auto dialect, gemini_response_member(req));
    if (schema_plan != nullptr) {
        const std::string host = schema_plan->response_format_host();
        if (host == ir::kSchemaDialectGeminiSchema) dialect = "response_schema";
        else if (host == ir::kSchemaDialectGeminiJsonSchema) dialect = "response_json_schema";
    }
    if (req.params.has_value()) {
        const ir::Params& params = *req.params;
        if (params.stop_sequences.has_value() && params.stop_sequences->size() > 5) {
            return oxa::invalid_argument("gemini: at most five stop sequences are supported");
        }
        if (params.temperature.has_value()) generation.set("temperature", json::Value::real(*params.temperature));
        if (params.top_p.has_value()) generation.set("topP", json::Value::real(*params.top_p));
        if (params.max_tokens.has_value()) generation.set("maxOutputTokens", json::Value::integer(*params.max_tokens));
        if (params.stop_sequences.has_value()) {
            json::Value stops = json::Value::array();
            for (const auto& stop : *params.stop_sequences) stops.push_back(json::Value::string(stop));
            generation.set("stopSequences", std::move(stops));
        }
        if (params.logprobs.has_value()) generation.set("responseLogprobs", json::Value::boolean(*params.logprobs));
        if (params.top_logprobs.has_value()) generation.set("logprobs", json::Value::integer(*params.top_logprobs));
        if (params.verbosity.has_value()) {
            losses->push_back(make_loss("params.verbosity", "verbosity",
                                        std::string(ir::LOSS_UNMAPPED_FIELD),
                                        "Gemini has no verbosity field"));
        }
        // A reasoning effort a thinking budget projected is restored as that budget
        // below, not as a thinkingLevel (N-NAT-3 §3.1).
        bool effort_from_budget = false;
        if (params.reasoning_effort.has_value()) {
            for (const auto& ann : native) {
                if (ann.source == "google" && ann.kind == "thinking_budget" &&
                    ann.projection.has_value() && ann.projection->origin == "budget" &&
                    ann.projection->effort == *params.reasoning_effort) {
                    effort_from_budget = true;
                    break;
                }
            }
        }
        if (params.reasoning_effort.has_value() && !effort_from_budget) {
            std::string effort = *params.reasoning_effort;
            if (effort == "max") {
                effort = "XHIGH";
                losses->push_back(make_loss("params.reasoning_effort", "reasoning_effort",
                                            std::string(ir::LOSS_DEGRADED),
                                            "IR max reasoning effort degrades to XHIGH"));
            } else {
                std::transform(effort.begin(), effort.end(), effort.begin(),
                               [](unsigned char c) { return static_cast<char>(std::toupper(c)); });
            }
            thinking.set("thinkingLevel", json::Value::string(effort));
            has_thinking = true;
        }
        if (params.response_format.has_value()) {
            const ir::ResponseFormat& format = *params.response_format;
            if (format.type == "text") {
                generation.set("responseMimeType", json::Value::string("text/plain"));
            } else if (format.type == "json_object") {
                generation.set("responseMimeType", json::Value::string("application/json"));
            } else if (format.type == "json_schema") {
                generation.set("responseMimeType", json::Value::string("application/json"));
                json::Value schema = format.schema.value_or(json::Value::object());
                // N-GM-29: the dialect annotation selects the wire member; the
                // value always comes from the IR.
                if (dialect.has_value() && *dialect == "response_schema") {
                    generation.set("responseSchema", std::move(schema));
                } else {
                    generation.set("responseJsonSchema", std::move(schema));
                }
                if (!format.name.empty()) {
                    losses->push_back(make_loss("params.response_format.name", "name",
                                                std::string(ir::LOSS_UNMAPPED_FIELD),
                                                "Gemini has no response format name field"));
                }
                if (format.description.has_value()) {
                    losses->push_back(make_loss("params.response_format.description",
                                                "description",
                                                std::string(ir::LOSS_UNMAPPED_FIELD),
                                                "Gemini has no response format description field"));
                }
                if (format.strict.has_value()) {
                    losses->push_back(make_loss("params.response_format.strict", "strict",
                                                std::string(ir::LOSS_UNMAPPED_FIELD),
                                                "Gemini has no strict field"));
                }
            }
        }
    }
    if (req.metadata.has_value() && !req.metadata->empty()) {
        losses->push_back(make_loss("metadata", "metadata",
                                    std::string(ir::LOSS_UNMAPPED_FIELD),
                                    "Gemini has no metadata field"));
    }
    for (const auto& ann : native) {
        if (ann.source != "google") continue;
        if (ann.kind == "top_k") {
            OXA_ASSIGN_OR_RETURN(auto value, json::parse(ann.value));
            generation.set("topK", std::move(value));
        } else if (ann.kind == "thinking_include_thoughts") {
            OXA_ASSIGN_OR_RETURN(auto value, json::parse(ann.value));
            thinking.set("includeThoughts", std::move(value));
            has_thinking = true;
        } else if (ann.kind == "thinking_budget") {
            const bool level_set = thinking.find("thinkingLevel") != nullptr;
            if (level_set) {
                losses->push_back(make_loss("params.reasoning_effort", "thinking_budget",
                                            std::string(ir::LOSS_UNMAPPED_FIELD),
                                            "thinking budget has no field when a thinking level is set"));
            } else {
                OXA_ASSIGN_OR_RETURN(auto value, json::parse(ann.value));
                thinking.set("thinkingBudget", std::move(value));
                has_thinking = true;
            }
        } else if (ann.kind == "response_schema" || ann.kind == "response_json_schema") {
            // The dialect selected the member when the schema was written.
            continue;
        } else if (ann.kind == "text_enum_mime") {
            // The MIME only restores a json_schema projection; orphan otherwise.
            const bool projected = req.params.has_value() &&
                req.params->response_format.has_value() &&
                req.params->response_format->type == "json_schema";
            if (!projected) continue;
            OXA_ASSIGN_OR_RETURN(auto value, json::parse(ann.value));
            generation.set("responseMimeType", std::move(value));
        } else if (ann.kind == "safety_settings" || ann.kind == "thinking_level" ||
                   ann.kind == "response_mime_type") {
            continue;
        } else {
            losses->push_back(unmapped("native." + ann.kind, ann.kind));
        }
    }
    if (has_thinking) generation.set("thinkingConfig", std::move(thinking));
    return generation;
}

}  // namespace

StatusOr<Conversion<json::Value>> encode_request_with_plan(const ir::Request& req, const Options& opts,
                                                           const ir::StrictRequestPlan* schema_plan,
                                                           const ir::SignatureGate* prepared_gate) {
    if (ir::has_running_tool_results(req)) {
        return invalid_argument("gemini: async tool result \"running\" has no equivalent on the target face (spec/12 N-AN-24)");
    }
    OXA_RETURN_IF_ERROR(ir::validate_tool_availability(req));
    std::vector<ir::Loss> losses;
    for (std::size_t index = 0; index < req.compaction_items.size(); ++index) {
        losses.push_back(make_loss("compaction_items[" + std::to_string(index) + "]", "type",
                                   std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                   std::string(ir::COMPACTION_ITEM_LOSS_DETAIL)));
    }
    for (std::size_t index = 0; index < req.tool_change_groups.size(); ++index) {
        const ir::ToolChangeGroup& group = req.tool_change_groups[index];
        const std::string group_path = "tool_change_groups[" + std::to_string(index) + "]";
        if (group.parts.empty()) {
            losses.push_back(make_loss(group_path, "tools", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                       "empty positional tool group cannot be represented on the target face"));
        }
        for (std::size_t part_index = 0; part_index < group.parts.size(); ++part_index) {
            const bool is_text = group.parts[part_index].type == "text";
            losses.push_back(make_loss(
                group_path + ".parts[" + std::to_string(part_index) + "]",
                is_text ? "type" : "op",
                std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                is_text ? "positional system text has no equivalent on the target face"
                        : "positional tool availability change cannot be represented on the target face"));
        }
    }
    OXA_ASSIGN_OR_RETURN(auto signature_gate,
                         ir::signature_gate_for(req, ir::SIGNATURE_ORIGIN_GENERATE_CONTENT,
                                                "gemini", opts.signatures, prepared_gate));
    OXA_ASSIGN_OR_RETURN(auto calls, index_calls(req, opts));
    json::Value contents = json::Value::array();
    const auto merged = merge_same_role(req.messages);
    for (std::size_t i = 0; i < merged.size(); ++i) {
        const std::string role = merged[i].message.role == "assistant" ? "model" : "user";
        bool saw_call = false;
        OXA_ASSIGN_OR_RETURN(auto parts,
                             encode_parts(merged[i].message.content, "", calls,
                                          opts, &saw_call, &losses, role == "user", &merged[i].paths,
                                          &signature_gate, &merged[i].refs));
        json::Value content = json::Value::object();
        content.set("role", json::Value::string(role));
        json::Value array = json::Value::array();
        for (auto& part : parts) array.push_back(std::move(part));
        content.set("parts", std::move(array));
        contents.push_back(std::move(content));
    }
    json::Value out = json::Value::object();
    if (!req.system.empty()) {
        json::Value parts = json::Value::array();
        for (std::size_t i = 0; i < req.system.size(); ++i) {
            const ir::TextBlock& block = req.system[i];
            json::Value part = json::Value::object();
            part.set("text", json::Value::string(block.text));
            parts.push_back(std::move(part));
            if (!block.role.empty() && block.role != "user") {
                losses.push_back(make_loss("system[" + std::to_string(i) + "]", "role",
                                           std::string(ir::LOSS_DEGRADED),
                                           "Gemini has no developer system tier"));
            }
            for (const auto& ann : block.native) {
                if (ann.source != "google") {
                    losses.push_back(unmapped("system[" + std::to_string(i) + "].native." +
                                                  ann.kind,
                                              ann.kind));
                }
            }
        }
        json::Value instruction = json::Value::object();
        instruction.set("parts", std::move(parts));
        out.set("systemInstruction", std::move(instruction));
    }
    out.set("contents", std::move(contents));
    if (req.tools.has_value() && !req.tools->empty()) {
        OXA_ASSIGN_OR_RETURN(auto tools, encode_tools(*req.tools, &losses, schema_plan));
        json::Value array = json::Value::array();
        for (auto& tool : tools) array.push_back(std::move(tool));
        if (!array.as_array().empty()) out.set("tools", std::move(array));
    }
    if (req.tool_choice.has_value()) {
        const ir::ToolChoice& choice = *req.tool_choice;
        if (choice.disable_parallel.has_value()) {
            losses.push_back(make_loss("tool_choice.disable_parallel", "disable_parallel",
                                       std::string(ir::LOSS_UNMAPPED_FIELD),
                                       "Gemini has no parallel tool switch"));
        }
        if (choice.mode == "tool" && !choice.name.has_value()) {
            return oxa::invalid_argument("gemini: tool choice requires a function name");
        }
        if (choice.mode == "tool" && tool_choice_dropped(req)) {
            // N-GM-24: the whole choice is omitted rather than widened.
            losses.push_back(make_loss("tool_choice", "tool_choice",
                                       std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                       "Gemini tool choice names a dropped tool"));
        } else {
            std::string mode;
            if (choice.mode == "auto") {
                mode = "AUTO";
            } else if (choice.mode == "none") {
                mode = "NONE";
            } else if (choice.mode == "any" || choice.mode == "tool") {
                mode = "ANY";
            } else {
                return oxa::invalid_argument("gemini: unsupported tool choice mode \"" + choice.mode +
                                             "\"");
            }
            json::Value config = json::Value::object();
            config.set("mode", json::Value::string(mode));
            if (choice.mode == "tool") {
                json::Value names = json::Value::array();
                names.push_back(json::Value::string(*choice.name));
                config.set("allowedFunctionNames", std::move(names));
            }
            json::Value tool_config = json::Value::object();
            tool_config.set("functionCallingConfig", std::move(config));
            out.set("toolConfig", std::move(tool_config));
        }
    }
    OXA_ASSIGN_OR_RETURN(auto generation, encode_params(req, req.native, &losses, schema_plan));
    if (!generation.as_object().empty()) {
        out.set("generationConfig", std::move(generation));
    }
    for (std::size_t i = 0; i < req.native.size(); ++i) {
        const auto& ann = req.native[i];
        if (ann.source == "anthropic" && ann.kind == ir::NATIVE_KIND_RESUMPTION) {
            std::string field = (ann.omission.has_value() && !ann.omission->field.empty()) ? ann.omission->field : "resumption";
            std::string reason = (ann.omission.has_value() && !ann.omission->reason.empty()) ? ann.omission->reason : std::string(ir::LOSS_UNSUPPORTED_SEMANTIC);
            std::string detail = (ann.omission.has_value() && ann.omission->detail.has_value() && !ann.omission->detail->empty())
                                     ? *ann.omission->detail
                                     : std::string(ir::RESUMPTION_LOSS_DETAIL);
            losses.push_back(make_loss("native[" + std::to_string(i) + "]", field, reason, detail));
            continue;
        }
        if (ann.source != "google" || ann.kind != "safety_settings") continue;
        OXA_ASSIGN_OR_RETURN(auto settings, json::parse(ann.value));
        out.set("safetySettings", std::move(settings));
    }
    return Conversion<json::Value>{std::move(out), std::move(losses)};
}

StatusOr<json::Value> encode_usage_metadata(const ir::Usage& usage, std::vector<ir::Loss>& losses) {
    OXA_RETURN_IF_ERROR(ir::validate_usage(usage));
    const std::int64_t reasoning = usage.output_tokens_details.has_value()
                                       ? usage.output_tokens_details->reasoning_tokens
                                       : 0;
    if (usage.output_tokens - reasoning < 0) {
        return oxa::invalid_argument("gemini: reasoning tokens exceed output tokens");
    }
    if (usage.input_tokens > std::numeric_limits<std::int64_t>::max() - usage.output_tokens) {
        return oxa::invalid_argument("gemini: usage total exceeds int64");
    }
    json::Value metadata = json::Value::object();
    metadata.set("promptTokenCount", json::Value::integer(usage.input_tokens));
    metadata.set("candidatesTokenCount", json::Value::integer(usage.output_tokens - reasoning));
    metadata.set("totalTokenCount", json::Value::integer(usage.input_tokens + usage.output_tokens));
    if (usage.input_tokens_details.has_value()) {
        metadata.set("cachedContentTokenCount",
                     json::Value::integer(usage.input_tokens_details->cached_tokens));
    }
    if (reasoning != 0) {
        metadata.set("thoughtsTokenCount", json::Value::integer(reasoning));
    }
    for (auto& loss : ir::cache_write_usage_omissions(usage)) {
        losses.push_back(std::move(loss));
    }
    return metadata;
}

StatusOr<Conversion<json::Value>> encode_request(const ir::Request& req, const Options& opts) {
    return encode_request_with_plan(req, opts, nullptr, nullptr);
}

StatusOr<ir::StrictWire> encode_request_strict_schema(const ir::Request& req, const Options& opts,
                                                     std::string_view) {
    OXA_ASSIGN_OR_RETURN(auto signature_gate,
                         ir::request_signature_gate(req, ir::SIGNATURE_ORIGIN_GENERATE_CONTENT,
                                                    "gemini", opts.signatures));
    auto probe = encode_request_with_plan(req, opts, nullptr, &signature_gate);
    OXA_ASSIGN_OR_RETURN(auto plan, ir::plan_strict_request(req, ir::kSchemaTargetGemini, {}));
    if (!plan.request) {
        if (!probe.ok()) return probe.status();
        return ir::StrictWire{std::nullopt, std::move(plan.losses)};
    }
    OXA_ASSIGN_OR_RETURN(auto encoded,
                         encode_request_with_plan(*plan.request, opts, &plan, &signature_gate));
    return ir::StrictWire{std::move(encoded.value), std::move(encoded.losses)};
}

StatusOr<Conversion<json::Value>> encode_response(const ir::Response& resp, const Options& opts) {
    std::vector<ir::Loss> losses;
    const std::map<std::string, EncodedCall> no_calls;
    bool saw_call = false;
    OXA_ASSIGN_OR_RETURN(auto parts,
                         encode_parts(resp.content, "content", no_calls, opts, &saw_call,
                                      &losses));
    std::string finish;
    if (resp.stop_reason == ir::STOP_END_TURN || resp.stop_reason == ir::STOP_TOOL_USE) {
        finish = "STOP";
    } else if (resp.stop_reason == ir::STOP_MAX_TOKENS) {
        finish = "MAX_TOKENS";
    } else if (resp.stop_reason == ir::STOP_REFUSAL) {
        finish = "SAFETY";
    } else if (resp.stop_reason == ir::STOP_STOP_SEQUENCE) {
        finish = "STOP";
        losses.push_back(make_loss("stop_reason", "stop_reason",
                                   std::string(ir::LOSS_UNMAPPED_VALUE),
                                   "Gemini has no stop sequence name"));
    } else {
        return oxa::invalid_argument("gemini: unsupported stop reason \"" + resp.stop_reason +
                                     "\"");
    }
    const ir::Usage& usage = resp.usage;
    OXA_ASSIGN_OR_RETURN(json::Value usage_metadata, encode_usage_metadata(usage, losses));
    if (resp.resumption.has_value()) {
        losses.push_back(make_loss("stop_details.resumption", "resumption",
                                   std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                   std::string(ir::RESUMPTION_LOSS_DETAIL)));
    }
    json::Value content = json::Value::object();
    content.set("role", json::Value::string("model"));
    json::Value array = json::Value::array();
    for (auto& part : parts) array.push_back(std::move(part));
    content.set("parts", std::move(array));
    json::Value candidate = json::Value::object();
    candidate.set("index", json::Value::integer(0));
    candidate.set("content", std::move(content));
    candidate.set("finishReason", json::Value::string(finish));
    json::Value candidates = json::Value::array();
    candidates.push_back(std::move(candidate));
    json::Value out = json::Value::object();
    out.set("responseId", json::Value::string(resp.id));
    out.set("modelVersion", json::Value::string(opts.model_map.map(resp.model)));
    out.set("candidates", std::move(candidates));
    out.set("usageMetadata", std::move(usage_metadata));
    return Conversion<json::Value>{std::move(out), std::move(losses)};
}

StatusOr<Conversion<std::optional<json::Value>>> encode_response_with_terminal(
    const ir::Response& resp, const ir::Terminal& terminal, const Options& opts) {
    OXA_RETURN_IF_ERROR(ir::validate_terminal(terminal, resp.stop_reason));
    OXA_RETURN_IF_ERROR(ir::validate_usage(resp.usage));
    const auto wrap = [](Conversion<json::Value>&& encoded) {
        return Conversion<std::optional<json::Value>>{
            std::move(encoded.value), std::move(encoded.losses)};
    };
    const auto refuse = [&terminal]() {
        return Conversion<std::optional<json::Value>>{
            std::nullopt, {ir::terminal_not_encodable_loss(terminal)}};
    };
    if (terminal.category == ir::TERMINAL_REQUIRES_ACTION) {
        const auto calls = ir::classify_tool_calls(resp.content);
        if (!calls.any) {
            return oxa::invalid_argument(
                "gemini: requires_action terminal has no tool call block");
        }
        if (!calls.function) return refuse();
        OXA_ASSIGN_OR_RETURN(auto encoded, encode_response(resp, opts));
        return wrap(std::move(encoded));
    }
    if (terminal.category == ir::TERMINAL_COMPLETED ||
        terminal.category == ir::TERMINAL_REFUSAL) {
        OXA_ASSIGN_OR_RETURN(auto encoded, encode_response(resp, opts));
        return wrap(std::move(encoded));
    }
    return refuse();
}

}  // namespace oxa::google::gemini