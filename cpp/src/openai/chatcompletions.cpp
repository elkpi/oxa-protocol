#include "oxa/openai/chatcompletions.hpp"
#include "../json_source.hpp"
#include "chatcompletions_audit.hpp"

#include <algorithm>
#include <iterator>

namespace oxa::openai::chatcompletions {
namespace {

ir::Loss make_cc_loss(std::string path, std::string field, std::string_view reason,
                      std::string detail) {
    return ir::make_loss(std::move(path), std::move(field), reason, std::move(detail));
}

void append_losses(std::vector<ir::Loss>& losses, std::vector<ir::Loss> extra) {
    losses.insert(losses.end(), std::make_move_iterator(extra.begin()),
                  std::make_move_iterator(extra.end()));
}

StatusOr<std::optional<ir::InputTokensDetails>> decode_prompt_details(const json::Value* value) {
    if (value == nullptr || value->is_null()) return std::optional<ir::InputTokensDetails>{};
    if (!value->is_object()) return invalid_argument("chatcompletions: prompt_tokens_details must be an object");
    ir::InputTokensDetails details;
    if (const auto* cached = value->find("cached_tokens"); cached && !cached->is_null()) {
        if (!cached->is_int()) return invalid_argument("chatcompletions: cached_tokens must be an integer");
        details.cached_tokens = cached->as_int();
    }
    if (const auto* write = value->find("cache_write_tokens"); write && !write->is_null()) {
        if (!write->is_int()) return invalid_argument("chatcompletions: cache_write_tokens must be an integer");
        details.cache_write_tokens = write->as_int();
    }
    return std::optional<ir::InputTokensDetails>{std::move(details)};
}

json::Value encode_prompt_details(const ir::InputTokensDetails& input) {
    json::Value details = json::Value::object();
    details.set("cached_tokens", json::Value::integer(input.cached_tokens));
    if (input.cache_write_tokens) {
        details.set("cache_write_tokens", json::Value::integer(*input.cache_write_tokens));
    }
    return details;
}

// Reports a part-level signature on a text or tool_use block (spec/01 §3.4,
// since 3.4.0). Chat Completions has no host field for it.
void push_part_signature_loss(std::vector<ir::Loss>& losses, const std::optional<std::string>& signature,
                              const std::string& path) {
    if (!signature || signature->empty()) return;
    losses.push_back(make_cc_loss(path + ".signature", "signature", ir::LOSS_UNMAPPED_FIELD,
                                  "Chat Completions carries no signature field on content parts or tool_calls"));
}

StatusOr<std::optional<ir::ResponseFormat>> decode_response_format(
    const json::Value& value, std::vector<ir::Loss>& losses) {
    if (!value.is_object()) return invalid_argument("chatcompletions: response_format must be an object");
    const auto* type = value.find("type");
    if (type == nullptr || !type->is_string()) {
        return invalid_argument("chatcompletions: response_format requires string type");
    }
    const auto& kind = type->as_string();
    if (kind == "text") {
        ir::ResponseFormat format;
        format.type = "text";
        return std::optional<ir::ResponseFormat>(std::move(format));
    }
    if (kind == "json_object") {
        ir::ResponseFormat format;
        format.type = "json_object";
        return std::optional<ir::ResponseFormat>(std::move(format));
    }
    if (kind != "json_schema") {
        losses.push_back(make_cc_loss("response_format.type", "type", ir::LOSS_UNMAPPED_VALUE,
                                      "unknown response_format type \"" + kind + "\""));
        return std::optional<ir::ResponseFormat>{};
    }

    const auto* schema_config = value.find("json_schema");
    if (schema_config == nullptr || !schema_config->is_object()) {
        return invalid_argument("chatcompletions: response_format of type json_schema requires json_schema object");
    }
    const auto* name = schema_config->find("name");
    if (name == nullptr || !name->is_string() || name->as_string().empty()) {
        return invalid_argument("chatcompletions: response_format.json_schema requires non-empty name");
    }
    const auto* schema = schema_config->find("schema");
    if (schema == nullptr || !schema->is_object()) {
        return invalid_argument("chatcompletions: response_format.json_schema requires schema object");
    }
    ir::ResponseFormat format;
    format.type = "json_schema";
    format.name = name->as_string();
    format.schema = *schema;
    if (const auto* description = schema_config->find("description"); description != nullptr) {
        if (!description->is_string()) {
            return invalid_argument("chatcompletions: response_format.json_schema description must be a string");
        }
        format.description = description->as_string();
    }
    if (const auto* strict = schema_config->find("strict"); strict != nullptr) {
        if (!strict->is_bool()) {
            return invalid_argument("chatcompletions: response_format.json_schema strict must be a boolean");
        }
        format.strict = strict->as_bool();
    }
    return std::optional<ir::ResponseFormat>(std::move(format));
}

bool is_valid_https_url(std::string_view raw) {
    constexpr std::string_view kPrefix = "https://";
    if (!raw.starts_with(kPrefix)) return false;
    std::string_view rest = raw.substr(kPrefix.size());
    for (char c : rest) {
        if (static_cast<unsigned char>(c) <= 0x20) return false;
    }
    std::size_t end_host = rest.find_first_of("/?#");
    std::string_view host = (end_host == std::string_view::npos) ? rest : rest.substr(0, end_host);
    return !host.empty();
}

StatusOr<std::pair<std::vector<ir::Block>, std::vector<ir::Loss>>> decode_content(
    const json::Value* content, const std::string& path, bool is_user = true) {
    if (!content || content->is_null()) {
        return std::make_pair(std::vector<ir::Block>{ir::TextBlock{""}}, std::vector<ir::Loss>{});
    }
    if (content->is_string()) {
        return std::make_pair(std::vector<ir::Block>{ir::TextBlock{content->as_string()}},
                              std::vector<ir::Loss>{});
    }
    if (content->is_array()) {
        std::vector<ir::Block> blocks;
        std::vector<ir::Loss> losses;
        const auto& arr = content->as_array();
        blocks.reserve(arr.size());
        for (std::size_t i = 0; i < arr.size(); ++i) {
            const auto& part = arr[i];
            std::optional<ir::NativeAnnotation> pcb_ann;
            if (const auto* pcb = part.find("prompt_cache_breakpoint"); pcb) {
                if (!pcb->is_object()) {
                    return invalid_argument("chatcompletions: " + path + "[" + std::to_string(i) + "].prompt_cache_breakpoint must be an object");
                }
                const auto* m = pcb->find("mode");
                if (m) {
                    if (!m->is_string()) {
                        return invalid_argument("chatcompletions: " + path + "[" + std::to_string(i) + "].prompt_cache_breakpoint.mode must be a string");
                    }
                    if (m->as_string() != "explicit") {
                        return invalid_argument("chatcompletions: " + path + "[" + std::to_string(i) + "].prompt_cache_breakpoint.mode must be 'explicit'");
                    }
                }
                if (const auto* t = pcb->find("ttl"); t) {
                    if (!t->is_string()) {
                        return invalid_argument("chatcompletions: " + path + "[" + std::to_string(i) + "].prompt_cache_breakpoint.ttl must be a string");
                    }
                    if (t->as_string() != "30m" && t->as_string() != "12h") {
                        return invalid_argument("chatcompletions: " + path + "[" + std::to_string(i) + "].prompt_cache_breakpoint.ttl must be '30m' or '12h'");
                    }
                }
                ir::NativeAnnotation ann;
                ann.source = std::string(ir::NATIVE_SOURCE_OPENAI);
                ann.kind = std::string(ir::NATIVE_KIND_PROMPT_CACHE_BREAKPOINT);
                ann.value = json::serialize(*pcb);
                ann.omission = ir::NativeOmission{
                    "prompt_cache_breakpoint",
                    std::string(ir::LOSS_UNMAPPED_FIELD),
                    std::string(ir::PROMPT_CACHE_BREAKPOINT_LOSS_DETAIL)
                };
                pcb_ann = std::move(ann);
            }

            const auto* type_val = part.find("type");
            std::string ptype = type_val && type_val->is_string() ? type_val->as_string() : "";
            if (ptype == "text") {
                const auto* txt_val = part.find("text");
                std::string t = txt_val && txt_val->is_string() ? txt_val->as_string() : "";
                ir::TextBlock tb{std::move(t)};
                if (pcb_ann.has_value()) tb.native.push_back(*pcb_ann);
                blocks.push_back(std::move(tb));
            } else if (ptype == "image_url") {
                const auto* iu = part.find("image_url");
                const auto* url_val = iu ? iu->find("url") : nullptr;
                std::string raw_url = url_val && url_val->is_string() ? url_val->as_string() : "";
                std::string part_path = path + "[" + std::to_string(i) + "].image_url";

                if (raw_url.starts_with("https:")) {
                    if (is_valid_https_url(raw_url)) {
                        ir::ImageBlock img;
                        img.url = raw_url;
                        if (pcb_ann.has_value()) img.native.push_back(*pcb_ann);
                        blocks.push_back(std::move(img));
                    } else {
                        losses.push_back(make_cc_loss(part_path, "image_url",
                                                      ir::LOSS_UNSUPPORTED_SEMANTIC,
                                                      "malformed https image URL has no IR equivalent"));
                    }
                } else if (raw_url.starts_with("data:")) {
                    std::string_view data_part = std::string_view(raw_url).substr(5);
                    std::size_t comma = data_part.find(',');
                    if (comma == std::string_view::npos) {
                        losses.push_back(make_cc_loss(part_path, "image_url",
                                                      ir::LOSS_UNSUPPORTED_SEMANTIC,
                                                      "malformed data image URL has no IR equivalent"));
                    } else {
                        std::string_view meta = data_part.substr(0, comma);
                        std::string_view b64 = data_part.substr(comma + 1);
                        constexpr std::string_view kBase64Suffix = ";base64";
                        if (!meta.ends_with(kBase64Suffix)) {
                            losses.push_back(make_cc_loss(part_path, "image_url",
                                                          ir::LOSS_UNSUPPORTED_SEMANTIC,
                                                          "malformed data image URL has no IR equivalent"));
                        } else {
                            std::string media_type(meta.substr(0, meta.size() - kBase64Suffix.size()));
                            std::string lower_mt = media_type;
                            for (char& c : lower_mt) c = static_cast<char>(std::tolower(static_cast<unsigned char>(c)));
                            if (!lower_mt.starts_with("image/") || lower_mt == "image/") {
                                losses.push_back(make_cc_loss(part_path, "image_url",
                                                              ir::LOSS_UNSUPPORTED_SEMANTIC,
                                                              "non-image data URL has no IR equivalent"));
                            } else {
                                ir::ImageBlock img;
                                img.media_type = std::move(media_type);
                                img.data = std::string(b64);
                                if (pcb_ann.has_value()) img.native.push_back(*pcb_ann);
                                blocks.push_back(std::move(img));
                            }
                        }
                    }
                } else {
                    losses.push_back(make_cc_loss(part_path, "image_url",
                                                  ir::LOSS_UNSUPPORTED_SEMANTIC,
                                                  "only https and base64 data image URLs are supported"));
                }
            } else if (ptype == "input_audio") {
                if (!is_user) {
                    losses.push_back(make_cc_loss(
                        path + "[" + std::to_string(i) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "audio input has no representation on the target face"));
                    continue;
                }
                std::string part_path = path + "[" + std::to_string(i) + "]";
                const auto* audio = part.find("input_audio");
                if (!audio || !audio->is_object()) {
                    return invalid_argument("chatcompletions: " + part_path + ".input_audio must be an object");
                }
                const auto* data = audio->find("data");
                const auto* format = audio->find("format");
                if (!data || !data->is_string() || data->as_string().empty() ||
                    !format || !format->is_string() || format->as_string().empty()) {
                    return invalid_argument("chatcompletions: " + part_path + ".input_audio requires data and format");
                }
                std::string media_type;
                if (format->as_string() == "wav") media_type = "audio/wav";
                else if (format->as_string() == "mp3") media_type = "audio/mpeg";
                if (media_type.empty()) {
                    losses.push_back(make_cc_loss(part_path, "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                                  "audio input has no representation on the target face"));
                } else {
                    ir::AudioBlock audio_block;
                    audio_block.source.type = "inline";
                    audio_block.source.media_type = std::move(media_type);
                    audio_block.source.data = data->as_string();
                    blocks.push_back(std::move(audio_block));
                }
            } else if (ptype == "file") {
                if (!is_user) {
                    losses.push_back(make_cc_loss(
                        path + "[" + std::to_string(i) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "Chat Completions content part type \"file\" has no IR equivalent"));
                    continue;
                }
                std::string part_path = path + "[" + std::to_string(i) + "]";
                const auto* f_val = part.find("file");
                if (!f_val || !f_val->is_object()) {
                    return invalid_argument("chatcompletions: " + part_path + ".file is required");
                }
                const auto* fid = f_val->find("file_id");
                const auto* fdata = f_val->find("file_data");
                int count = 0;
                if (fid && !fid->is_null()) count++;
                if (fdata && !fdata->is_null()) count++;
                if (count != 1) {
                    return invalid_argument("chatcompletions: " + part_path + ".file must specify exactly one of file_id or file_data");
                }
                if (const auto* fn = f_val->find("filename"); fn && !fn->is_null()) {
                    if (!fn->is_string()) return invalid_argument(part_path + ".file.filename must be a string");
                    losses.push_back(make_cc_loss(part_path + ".file.filename", "filename", ir::LOSS_UNMAPPED_FIELD, "Chat Completions file filename has no IR equivalent"));
                }
                if (fid && !fid->is_null()) {
                    if (!fid->is_string() || fid->as_string().empty()) return invalid_argument(part_path + ".file.file_id must be a non-empty string");
                    ir::DocumentBlock doc;
                    doc.file_id = fid->as_string();
                    if (pcb_ann.has_value()) doc.native.push_back(*pcb_ann);
                    blocks.push_back(std::move(doc));
                } else {
                    if (!fdata->is_string() || fdata->as_string().empty()) return invalid_argument(part_path + ".file.file_data must be a non-empty string");
                    std::string raw_data = fdata->as_string();
                    std::string data_payload = raw_data;
                    std::string media_type = "application/pdf";
                    if (raw_data.starts_with("data:")) {
                        std::string_view rest = std::string_view(raw_data).substr(5);
                        std::size_t idx = rest.find(";base64,");
                        if (idx == std::string_view::npos) {
                            return invalid_argument("chatcompletions: " + part_path + ".file.file_data: malformed data file URL");
                        }
                        if (idx > 0) {
                            media_type = std::string(rest.substr(0, idx));
                        }
                        data_payload = std::string(rest.substr(idx + 8));
                    }
                    ir::DocumentBlock doc;
                    doc.data = std::move(data_payload);
                    doc.media_type = std::move(media_type);
                    if (pcb_ann.has_value()) doc.native.push_back(*pcb_ann);
                    blocks.push_back(std::move(doc));
                }
            } else {
                losses.push_back(make_cc_loss(
                    path + "[" + std::to_string(i) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                    "Chat Completions content part type \"" + ptype + "\" has no IR equivalent"));
            }
        }
        return std::make_pair(std::move(blocks), std::move(losses));
    }
    return invalid_argument(path + ": content must be a string or parts array");
}

// Classifies an opaque extra_content value. Returns (signature, invalid):
// invalid marks a non-object wrapper, non-object google, or non-string
// thought_signature that must be reported as an unmapped-field loss. Unknown
// sibling keys are left to the raw JSON audit (spec/10 N-CC-18).
static std::pair<std::optional<std::string>, bool> classify_extra_content(const json::Value* ec) {
    if (!ec) return {std::nullopt, false};
    if (!ec->is_object()) return {std::nullopt, true};
    const auto* g = ec->find("google");
    if (!g) return {std::nullopt, false};
    if (!g->is_object()) return {std::nullopt, true};
    const auto* s = g->find("thought_signature");
    if (!s) return {std::nullopt, false};
    if (!s->is_string()) return {std::nullopt, true};
    const std::string& str = s->as_string();
    if (str.empty()) return {std::nullopt, false};
    return {str, false};
}

std::pair<std::vector<ir::Block>, std::vector<ir::Loss>> decode_tool_calls(
    const json::Value* tool_calls, const std::string& path) {
    std::vector<ir::Block> blocks;
    std::vector<ir::Loss> losses;
    if (!tool_calls || !tool_calls->is_array()) return {blocks, losses};

    const auto& arr = tool_calls->as_array();
    blocks.reserve(arr.size());
    for (std::size_t i = 0; i < arr.size(); ++i) {
        const auto& tc = arr[i];
        const auto* type_val = tc.find("type");
        std::string kind = type_val && type_val->is_string() ? type_val->as_string() : "";
        if (kind == "custom") {
            if (tc.find("extra_content") != nullptr) {
                losses.push_back(make_cc_loss(
                    path + "[" + std::to_string(i) + "]", "extra_content", ir::LOSS_UNMAPPED_FIELD,
                    "extra_content is not supported on custom tool calls"));
            }
            std::string id;
            if (const auto* id_val = tc.find("id"); id_val && id_val->is_string()) id = id_val->as_string();
            std::string name;
            std::string input;
            if (const auto* cu = tc.find("custom"); cu && cu->is_object()) {
                if (const auto* nv = cu->find("name"); nv && nv->is_string()) name = nv->as_string();
                if (const auto* iv = cu->find("input"); iv && iv->is_string()) input = iv->as_string();
            }
            blocks.push_back(ir::CustomToolUseBlock{std::move(id), std::move(name), std::move(input)});
            continue;
        }
        if (kind != "function") {
            losses.push_back(make_cc_loss(
                path + "[" + std::to_string(i) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                "Chat Completions tool call type \"" + kind + "\" has no IR equivalent"));
            continue;
        }
        std::string id;
        if (const auto* id_val = tc.find("id"); id_val && id_val->is_string()) id = id_val->as_string();
        std::string name;
        std::string args;
        if (const auto* fn = tc.find("function"); fn && fn->is_object()) {
            if (const auto* nv = fn->find("name"); nv && nv->is_string()) name = nv->as_string();
            if (const auto* av = fn->find("arguments"); av && av->is_string()) args = av->as_string();
        }
        ir::ToolUseBlock block{std::move(id), std::move(name), std::move(args)};
        auto [signature, invalid] = classify_extra_content(tc.find("extra_content"));
        if (invalid) {
            losses.push_back(make_cc_loss(
                path + "[" + std::to_string(i) + "]", "extra_content", ir::LOSS_UNMAPPED_FIELD,
                "unrecognized extra_content shape; only google.thought_signature is modeled"));
        }
        block.signature = signature;
        blocks.push_back(std::move(block));
    }
    return {blocks, losses};
}

std::pair<std::optional<ir::ToolChoice>, std::vector<ir::Loss>> decode_tool_choice(
    const json::Value* tc) {
    if (!tc || tc->is_null()) return {std::nullopt, {}};
    if (tc->is_string()) {
        std::string s = tc->as_string();
        if (s == "auto") {
            return {ir::ToolChoice{std::string(ir::TOOL_CHOICE_AUTO), std::nullopt}, {}};
        }
        if (s == "none") {
            return {ir::ToolChoice{std::string(ir::TOOL_CHOICE_NONE), std::nullopt}, {}};
        }
        if (s == "required") {
            return {ir::ToolChoice{std::string(ir::TOOL_CHOICE_ANY), std::nullopt}, {}};
        }
        return {std::nullopt,
                {make_cc_loss("tool_choice", "tool_choice", ir::LOSS_UNSUPPORTED_SEMANTIC,
                              "Chat Completions tool_choice \"" + s + "\" has no IR equivalent")}};
    }
    if (tc->is_object()) {
        const auto* type_val = tc->find("type");
        std::string kind = type_val && type_val->is_string() ? type_val->as_string() : "";
        std::string name;
        if (const auto* cu = tc->find("custom"); cu && cu->is_object()) {
            if (const auto* nv = cu->find("name"); nv && nv->is_string()) name = nv->as_string();
        }
        if (kind == "custom" && !name.empty()) {
            return {ir::ToolChoice{std::string(ir::TOOL_CHOICE_TOOL), name, std::string("custom")}, {}};
        }
        if (const auto* fn = tc->find("function"); fn && fn->is_object()) {
            if (const auto* nv = fn->find("name"); nv && nv->is_string()) name = nv->as_string();
        }
        if (kind == "function" && !name.empty()) {
            return {ir::ToolChoice{std::string(ir::TOOL_CHOICE_TOOL), name}, {}};
        }
        return {std::nullopt,
                {make_cc_loss("tool_choice", "tool_choice", ir::LOSS_UNSUPPORTED_SEMANTIC,
                              "only named function Chat Completions tool_choice values are supported")}};
    }
    return {std::nullopt,
            {make_cc_loss("tool_choice", "tool_choice", ir::LOSS_UNSUPPORTED_SEMANTIC,
                          "Chat Completions tool_choice has no IR equivalent")}};
}

std::pair<std::string, std::optional<ir::Loss>> decode_finish_reason(std::string_view fr) {
    if (fr == "stop") return {std::string(ir::STOP_END_TURN), std::nullopt};
    if (fr == "length") return {std::string(ir::STOP_MAX_TOKENS), std::nullopt};
    if (fr == "tool_calls") return {std::string(ir::STOP_TOOL_USE), std::nullopt};
    if (fr == "content_filter") return {std::string(ir::STOP_REFUSAL), std::nullopt};
    return {std::string(ir::STOP_OTHER),
            make_cc_loss("choices[0].finish_reason", "finish_reason", ir::LOSS_UNMAPPED_VALUE,
                         "Chat Completions finish_reason \"" + std::string(fr) +
                             "\" has no IR equivalent; mapped to other")};
}

using FinishReasonResult = std::pair<std::string, std::optional<ir::Loss>>;

StatusOr<FinishReasonResult> encode_finish_reason(std::string_view stop_reason) {
    if (stop_reason == ir::STOP_END_TURN) return FinishReasonResult{"stop", std::nullopt};
    if (stop_reason == ir::STOP_MAX_TOKENS) return FinishReasonResult{"length", std::nullopt};
    if (stop_reason == ir::STOP_REFUSAL) return FinishReasonResult{"content_filter", std::nullopt};
    if (stop_reason == ir::STOP_TOOL_USE) return FinishReasonResult{"tool_calls", std::nullopt};
    if (stop_reason == ir::STOP_STOP_SEQUENCE) {
        return FinishReasonResult{
            "stop",
            make_cc_loss("", "stop_sequence", ir::LOSS_UNMAPPED_VALUE,
                         "Chat Completions finish_reason \"stop\" does not identify the matched stop sequence")};
    }
    return invalid_argument("chatcompletions: stop reason \"" + std::string(stop_reason) +
                            "\" has no Chat Completions equivalent");
}

StatusOr<json::Value> encode_usage_wire(const ir::Usage& usage) {
    OXA_ASSIGN_OR_RETURN(
        const std::int64_t total,
        ir::derived_usage_total(usage.input_tokens, usage.output_tokens));
    json::Value out = json::Value::object();
    out.set("prompt_tokens", json::Value::integer(usage.input_tokens));
    out.set("completion_tokens", json::Value::integer(usage.output_tokens));
    out.set("total_tokens", json::Value::integer(total));
    if (usage.input_tokens_details.has_value()) {
        out.set("prompt_tokens_details", encode_prompt_details(*usage.input_tokens_details));
    }
    if (usage.output_tokens_details.has_value()) {
        json::Value details = json::Value::object();
        details.set("reasoning_tokens",
                    json::Value::integer(usage.output_tokens_details->reasoning_tokens));
        out.set("completion_tokens_details", std::move(details));
    }
    return out;
}

}  // namespace

static StatusOr<Conversion<ir::Request>> decode_request_unchecked(const json::Value& wire,
                                                 const Options& opts) {
    if (!wire.is_object()) return invalid_argument("chatcompletions: request must be an object");
    std::vector<ir::Loss> losses;

    const char* dropped_fields[] = {
        "functions", "function_call"};
    for (const char* f : dropped_fields) {
        if (wire.find(f) != nullptr) {
            std::string detail = "Chat Completions " + std::string(f) + " has no IR equivalent in v1.";
            if (std::string_view(f) == "functions") {
                detail = "legacy Chat Completions functions have no IR equivalent in v1.";
            } else if (std::string_view(f) == "function_call") {
                detail = "legacy Chat Completions function_call has no IR equivalent in v1.";
            }
            losses.push_back(make_cc_loss(f, f, ir::LOSS_UNMAPPED_FIELD, detail));
        }
    }

    ir::Request req;
    const auto* mv = wire.find("model");
    if (!mv || !mv->is_string()) return invalid_argument("chatcompletions: request missing model");
    req.model = opts.model_map.map(mv->as_string());
    if (const auto* md = wire.find("metadata"); md && !md->is_null()) {
        if (!md->is_object()) return invalid_argument("chatcompletions: metadata must be an object");
        std::map<std::string, std::string> parsed;
        for (const auto& [key, value] : md->as_object()) {
            if (key.empty())
                return invalid_argument("chatcompletions: metadata key cannot be empty");
            if (!value.is_string())
                return invalid_argument("chatcompletions: metadata." + key + " must be a string");
            parsed.emplace(key, value.as_string());
        }
        if (!parsed.empty()) req.metadata = std::move(parsed);
    }

    if (const auto* tools_val = wire.find("tools"); tools_val && tools_val->is_array()) {
        std::vector<ir::Tool> tools;
        const auto& tarr = tools_val->as_array();
        tools.reserve(tarr.size());
        for (std::size_t i = 0; i < tarr.size(); ++i) {
            const auto& t = tarr[i];
            const auto* type_val = t.find("type");
            std::string kind = type_val && type_val->is_string() ? type_val->as_string() : "";
            if (kind == "custom") {
                ir::Tool tool;
                tool.type = "custom";
                if (const auto* cu = t.find("custom"); cu && cu->is_object()) {
                    if (const auto* nv = cu->find("name"); nv && nv->is_string()) tool.name = nv->as_string();
                    if (const auto* dv = cu->find("description"); dv && dv->is_string() && !dv->as_string().empty()) {
                        tool.description = dv->as_string();
                        tool.has_description = true;
                    }
                    if (const auto* fv = cu->find("format"); fv && fv->is_object()) {
                        const auto* ft = fv->find("type");
                        std::string ftype = ft && ft->is_string() ? ft->as_string() : "";
                        if (ftype == "grammar") {
                            const auto* st = fv->find("syntax");
                            std::string syntax = st && st->is_string() ? st->as_string() : "";
                            if (syntax == "lark" || syntax == "regex") {
                                tool.format = *fv;
                            } else {
                                losses.push_back(make_cc_loss(
                                    "tools[" + std::to_string(i) + "].custom.format", "syntax", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                    "unknown custom grammar syntax " + syntax));
                            }
                        } else if (ftype == "text") {
                            json::Value def_fmt = json::Value::object();
                            def_fmt.set("type", json::Value::string("text"));
                            tool.format = std::move(def_fmt);
                        } else {
                            losses.push_back(make_cc_loss(
                                "tools[" + std::to_string(i) + "].custom.format", "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                "unknown custom format " + ftype));
                        }
                    }
                }
                tools.push_back(std::move(tool));
                continue;
            }
            if (kind != "function") {
                losses.push_back(make_cc_loss(
                    "tools[" + std::to_string(i) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                    "Chat Completions tool type \"" + kind + "\" has no IR equivalent"));
                continue;
            }
            ir::Tool tool;
            if (const auto* fn = t.find("function"); fn && fn->is_object()) {
                if (const auto* nv = fn->find("name"); nv && nv->is_string()) tool.name = nv->as_string();
                if (const auto* dv = fn->find("description"); dv && dv->is_string() && !dv->as_string().empty()) {
                    tool.description = dv->as_string();
                    tool.has_description = true;
                }
                if (const auto* strict = fn->find("strict"); strict && !strict->is_null()) {
                    if (!strict->is_bool()) return invalid_argument("function strict must be a boolean or null");
                    tool.strict = strict->as_bool();
                }
                if (const auto* pv = fn->find("parameters")) {
                    tool.input_schema = *pv;
                } else {
                    tool.input_schema = json::Value::null();
                }
            }
            tools.push_back(std::move(tool));
        }
        if (!tools.empty()) req.tools = std::move(tools);
    }

    auto [tool_choice, tc_losses] = decode_tool_choice(wire.find("tool_choice"));
    req.tool_choice = std::move(tool_choice);
    losses.insert(losses.end(), tc_losses.begin(), tc_losses.end());
    if (const auto* ptc = wire.find("parallel_tool_calls"); ptc) {
        if (!ptc->is_bool()) return invalid_argument("chatcompletions: parallel_tool_calls must be a boolean");
        bool dp = !ptc->as_bool();
        if (!req.tool_choice.has_value()) {
            req.tool_choice = ir::ToolChoice{std::string(ir::TOOL_CHOICE_AUTO), std::nullopt, std::nullopt, dp};
        } else {
            req.tool_choice->disable_parallel = dp;
        }
    }

    const auto* msgs_val = wire.find("messages");
    if (!msgs_val || !msgs_val->is_array()) {
        return invalid_argument("chatcompletions: request missing messages array");
    }
    const auto& marr = msgs_val->as_array();
    req.messages.reserve(marr.size());

    std::set<std::string> custom_call_ids;
    for (const auto& m : marr) {
        const auto* rv = m.find("role");
        if (rv && rv->is_string() && rv->as_string() == "assistant") {
            if (const auto* tcs = m.find("tool_calls"); tcs && tcs->is_array()) {
                for (const auto& tc : tcs->as_array()) {
                    const auto* ty = tc.find("type");
                    if (ty && ty->is_string() && ty->as_string() == "custom") {
                        if (const auto* idv = tc.find("id"); idv && idv->is_string()) {
                            custom_call_ids.insert(idv->as_string());
                        }
                    }
                }
            }
        }
    }

    std::size_t index = 0;
    std::string message_content_path;
    message_content_path.reserve(32);
    while (index < marr.size()) {
        const auto& m = marr[index];
        const auto* role_val = m.find("role");
        std::string role = role_val && role_val->is_string() ? role_val->as_string() : "";

        if (role == "tool") {
            // Consecutive tool messages merged into one user message (N-CC-4).
            std::vector<ir::Block> tr_blocks;
            while (index < marr.size()) {
                const auto& cur = marr[index];
                const auto* cr_val = cur.find("role");
                std::string cr = cr_val && cr_val->is_string() ? cr_val->as_string() : "";
                if (cr != "tool") break;

                message_content_path.assign("messages[");
                message_content_path += std::to_string(index);
                message_content_path += "].content";
                OXA_ASSIGN_OR_RETURN(auto c_res, decode_content(cur.find("content"), message_content_path, false));
                losses.insert(losses.end(), c_res.second.begin(), c_res.second.end());

                std::string cid;
                if (const auto* tcid = cur.find("tool_call_id"); tcid && tcid->is_string()) {
                    cid = tcid->as_string();
                }

                if (custom_call_ids.count(cid)) {
                    ir::CustomToolResultBlock ctr;
                    ctr.tool_use_id = std::move(cid);
                    if (const auto* cv = cur.find("content"); cv && cv->is_string()) {
                        ctr.output = cv->as_string();
                    } else {
                        std::vector<ir::BlockHolder> holders;
                        holders.reserve(c_res.first.size());
                        for (auto& b : c_res.first) holders.push_back(ir::BlockHolder{std::move(b)});
                        ctr.output = std::move(holders);
                    }
                    tr_blocks.push_back(std::move(ctr));
                } else {
                    ir::ToolResultBlock tr;
                    tr.tool_use_id = std::move(cid);
                    tr.content.reserve(c_res.first.size());
                    for (auto& b : c_res.first) {
                        tr.content.push_back(ir::BlockHolder{std::move(b)});
                    }
                    tr_blocks.push_back(std::move(tr));
                }

                if (cur.find("function_call") != nullptr) {
                    losses.push_back(make_cc_loss(
                        "messages[" + std::to_string(index) + "].function_call", "function_call",
                        ir::LOSS_UNMAPPED_FIELD, "legacy Chat Completions function_call has no IR equivalent"));
                }
                ++index;
            }
            req.messages.push_back(ir::Message{std::string(ir::ROLE_USER), std::move(tr_blocks)});
            continue;
        }

        message_content_path.assign("messages[");
        message_content_path += std::to_string(index);
        message_content_path += "].content";
        OXA_ASSIGN_OR_RETURN(auto c_res, decode_content(m.find("content"), message_content_path, role == "user"));
        losses.insert(losses.end(), c_res.second.begin(), c_res.second.end());
        auto content = std::move(c_res.first);

        if (role == "system" || role == "developer") {
            for (auto& b : content) {
                if (auto* tb = std::get_if<ir::TextBlock>(&b)) {
                    if (role == "developer") tb->role = "developer";
                    req.system.push_back(std::move(*tb));
                } else {
                    losses.push_back(make_cc_loss(
                        message_content_path, "content", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "non-text content in Chat Completions system message has no IR equivalent"));
                }
            }
        } else if (role == "user") {
            if (content.empty()) {
                content.push_back(ir::TextBlock{""});
            }
            req.messages.push_back(ir::Message{std::string(ir::ROLE_USER), std::move(content)});
        } else if (role == "assistant") {
            const auto* reasoning = m.find("reasoning_content");
            if (reasoning != nullptr && !reasoning->is_null()) {
                if (!reasoning->is_string()) {
                    return invalid_argument("chatcompletions: reasoning_content must be a string");
                }
                content.insert(content.begin(), ir::ThinkingBlock{reasoning->as_string(), std::nullopt});
            }
            std::vector<ir::Block> tc_blocks;
            std::vector<ir::Loss> tc_losses;
            if (const auto* tcs = m.find("tool_calls"); tcs && tcs->is_array()) {
                auto decoded =
                    decode_tool_calls(tcs, "messages[" + std::to_string(index) + "].tool_calls");
                tc_blocks = std::move(decoded.first);
                tc_losses = std::move(decoded.second);
            }
            const auto* refusal_val = m.find("refusal");
            if (refusal_val && !refusal_val->is_null() && !refusal_val->is_string()) {
                return invalid_argument("chatcompletions: refusal must be a string");
            }
            const bool has_refusal = refusal_val && refusal_val->is_string() && !refusal_val->as_string().empty();
            const auto* c_val = m.find("content");
            if ((!c_val || c_val->is_null()) && (!tc_blocks.empty() || has_refusal)) {
                content.erase(std::remove_if(content.begin(), content.end(), [](const ir::Block& block) {
                                  return !std::holds_alternative<ir::ThinkingBlock>(block);
                              }),
                              content.end());
            }
            content.insert(content.end(), std::make_move_iterator(tc_blocks.begin()),
                           std::make_move_iterator(tc_blocks.end()));
            if (has_refusal) {
                content.push_back(ir::RefusalBlock{refusal_val->as_string()});
            }
            if (content.empty()) {
                content.push_back(ir::TextBlock{""});
            }
            req.messages.push_back(ir::Message{std::string(ir::ROLE_ASSISTANT), std::move(content)});
            losses.insert(losses.end(), tc_losses.begin(), tc_losses.end());
        } else {
            return invalid_argument("chatcompletions: messages[" + std::to_string(index) +
                                    "]: unknown role \"" + role + "\"");
        }

        if (m.find("function_call") != nullptr) {
            losses.push_back(make_cc_loss(
                "messages[" + std::to_string(index) + "].function_call", "function_call",
                ir::LOSS_UNMAPPED_FIELD, "legacy Chat Completions function_call has no IR equivalent"));
        }
        ++index;
    }

    if (req.messages.empty()) {
        return invalid_argument("chatcompletions: request carries no conversation messages");
    }

    ir::Params params;
    bool has_params = false;
    if (const auto* temp = wire.find("temperature"); temp && temp->is_number()) {
        params.temperature = temp->is_int() ? static_cast<double>(temp->as_int()) : temp->as_double();
        has_params = true;
    }
    if (const auto* top_p = wire.find("top_p"); top_p && top_p->is_number()) {
        params.top_p = top_p->is_int() ? static_cast<double>(top_p->as_int()) : top_p->as_double();
        has_params = true;
    }
    const auto* mt = wire.find("max_tokens");
    const auto* mct = wire.find("max_completion_tokens");
    if (mt != nullptr && !mt->is_null() && mct != nullptr && !mct->is_null()) {
        return invalid_argument("chatcompletions: cannot specify both max_tokens and max_completion_tokens");
    }
    if (mct != nullptr && !mct->is_null()) {
        if (!mct->is_int() || mct->as_int() <= 0) {
            return invalid_argument("chatcompletions: max_completion_tokens must be a positive integer");
        }
        params.max_tokens = mct->as_int();
        has_params = true;
        req.native.push_back(ir::NativeAnnotation{
            std::string(ir::NATIVE_SOURCE_OPENAI),
            std::string(ir::NATIVE_KIND_MAX_COMPLETION_TOKENS),
            "true",
            std::nullopt,
            std::nullopt,
        });
    } else if (mt && mt->is_int()) {
        params.max_tokens = mt->as_int();
        has_params = true;
    }

    if (const auto* st = wire.find("store")) {
        if (!st->is_bool() && !st->is_null()) {
            return invalid_argument("chatcompletions: store must be a boolean or null");
        }
        std::string val = st->is_null() ? "null" : (st->as_bool() ? "true" : "false");
        req.native.push_back(ir::NativeAnnotation{
            std::string(ir::NATIVE_SOURCE_OPENAI),
            std::string(ir::NATIVE_KIND_STORE),
            std::move(val),
            std::nullopt,
            std::nullopt,
        });
    }

    if (const auto* stream = wire.find("stream")) {
        if (!stream->is_bool() && !stream->is_null()) {
            return invalid_argument("chatcompletions: stream must be a boolean or null");
        }
        std::string val = stream->is_null() ? "null" : (stream->as_bool() ? "true" : "false");
        req.native.push_back(ir::NativeAnnotation{
            std::string(ir::NATIVE_SOURCE_OPENAI),
            std::string(ir::NATIVE_KIND_STREAM),
            std::move(val),
            std::nullopt,
            std::nullopt,
        });
    }

    if (const auto* so = wire.find("stream_options")) {
        if (!so->is_object() && !so->is_null()) {
            return invalid_argument("chatcompletions: stream_options must be an object or null");
        }
        if (so->is_object()) {
            if (const auto* u = so->find("include_usage"); u && !u->is_bool()) {
                return invalid_argument("chatcompletions: stream_options.include_usage must be a boolean");
            }
            if (const auto* ob = so->find("include_obfuscation"); ob && !ob->is_bool()) {
                return invalid_argument("chatcompletions: stream_options.include_obfuscation must be a boolean");
            }
            json::Value clean_so = json::Value::object();
            bool has_usage_true = false;
            if (const auto* ob = so->find("include_obfuscation")) {
                clean_so.set("include_obfuscation", json::Value::boolean(ob->as_bool()));
            }
            if (const auto* u = so->find("include_usage")) {
                clean_so.set("include_usage", json::Value::boolean(u->as_bool()));
                if (u->as_bool()) has_usage_true = true;
            }
            std::optional<ir::NativeOmission> omission;
            if (has_usage_true) {
                omission = ir::NativeOmission{"stream_options", std::string(ir::LOSS_DEGRADED), std::string(ir::STREAM_OPTIONS_LOSS_DETAIL)};
            }
            req.native.push_back(ir::NativeAnnotation{
                std::string(ir::NATIVE_SOURCE_OPENAI),
                std::string(ir::NATIVE_KIND_STREAM_OPTIONS),
                json::serialize(clean_so),
                std::move(omission),
                std::nullopt,
            });
        } else {
            req.native.push_back(ir::NativeAnnotation{
                std::string(ir::NATIVE_SOURCE_OPENAI),
                std::string(ir::NATIVE_KIND_STREAM_OPTIONS),
                "null",
                std::nullopt,
                std::nullopt,
            });
        }
    }

    if (const auto* pck = wire.find("prompt_cache_key"); pck) {
        if (!pck->is_string()) return invalid_argument("chatcompletions: prompt_cache_key must be a string");
        req.native.push_back(ir::NativeAnnotation{
            std::string(ir::NATIVE_SOURCE_OPENAI),
            std::string(ir::NATIVE_KIND_PROMPT_CACHE_KEY),
            json::serialize(*pck),
            ir::NativeOmission{
                "prompt_cache_key",
                std::string(ir::LOSS_UNMAPPED_FIELD),
                std::string(ir::PROMPT_CACHE_KEY_LOSS_DETAIL),
            },
            std::nullopt,
        });
    }

    if (const auto* pco = wire.find("prompt_cache_options"); pco) {
        if (!pco->is_object() && !pco->is_null()) {
            return invalid_argument("chatcompletions: prompt_cache_options must be an object or null");
        }
        if (pco->is_object()) {
            if (const auto* m = pco->find("mode"); m) {
                if (!m->is_string()) return invalid_argument("chatcompletions: prompt_cache_options.mode must be a string");
                if (m->as_string() != "implicit" && m->as_string() != "explicit") {
                    return invalid_argument("chatcompletions: prompt_cache_options.mode must be 'implicit' or 'explicit'");
                }
            }
            if (const auto* t = pco->find("ttl"); t) {
                if (!t->is_string()) return invalid_argument("chatcompletions: prompt_cache_options.ttl must be a string");
                if (t->as_string() != "30m") {
                    return invalid_argument("chatcompletions: prompt_cache_options.ttl must be '30m'");
                }
            }
        }
        req.native.push_back(ir::NativeAnnotation{
            std::string(ir::NATIVE_SOURCE_OPENAI),
            std::string(ir::NATIVE_KIND_PROMPT_CACHE_OPTIONS),
            pco->is_null() ? "null" : json::serialize(*pco),
            ir::NativeOmission{
                "prompt_cache_options",
                std::string(ir::LOSS_UNMAPPED_FIELD),
                std::string(ir::PROMPT_CACHE_OPTIONS_LOSS_DETAIL),
            },
            std::nullopt,
        });
    }

    if (const auto* stop = wire.find("stop")) {
        std::vector<std::string> stops;
        if (stop->is_string()) {
            stops.push_back(stop->as_string());
        } else if (stop->is_array()) {
            for (const auto& s : stop->as_array()) {
                if (s.is_string()) stops.push_back(s.as_string());
            }
        }
        if (!stops.empty()) {
            params.stop_sequences = std::move(stops);
            has_params = true;
        }
    }
    if (const auto* verb_val = wire.find("verbosity"); verb_val && !verb_val->is_null()) {
        if (!verb_val->is_string()) {
            return invalid_argument("chatcompletions: verbosity must be a string");
        }
        const std::string val = verb_val->as_string();
        if (val == "low" || val == "medium" || val == "high") {
            params.verbosity = val;
            has_params = true;
        } else {
            losses.push_back(make_cc_loss("verbosity", "verbosity", ir::LOSS_UNMAPPED_VALUE, "unknown output verbosity"));
        }
    }
    if (const auto* effort = wire.find("reasoning_effort"); effort && !effort->is_null()) {
        if (!effort->is_string()) {
            return invalid_argument("chatcompletions: reasoning_effort must be a string");
        }
        const std::string value = effort->as_string();
        if (value == ir::REASONING_EFFORT_MINIMAL || value == ir::REASONING_EFFORT_LOW ||
            value == ir::REASONING_EFFORT_MEDIUM || value == ir::REASONING_EFFORT_HIGH ||
            value == ir::REASONING_EFFORT_XHIGH || value == ir::REASONING_EFFORT_MAX) {
            params.reasoning_effort = value;
            has_params = true;
        } else {
            losses.push_back(make_cc_loss(
                "reasoning_effort", "reasoning_effort", ir::LOSS_UNMAPPED_VALUE,
                "Chat Completions reasoning_effort \"" + value + "\" has no IR equivalent"));
        }
    }
    if (const auto* response_format = wire.find("response_format"); response_format != nullptr) {
        OXA_ASSIGN_OR_RETURN(auto decoded_format, decode_response_format(*response_format, losses));
        if (decoded_format.has_value()) {
            params.response_format = std::move(*decoded_format);
            has_params = true;
        }
    }
    if (const auto* lp = wire.find("logprobs"); lp && !lp->is_null()) {
        if (!lp->is_bool()) return invalid_argument("chatcompletions: logprobs must be a boolean");
        params.logprobs = lp->as_bool();
        has_params = true;
    }
    if (const auto* tl = wire.find("top_logprobs"); tl && !tl->is_null()) {
        if (!tl->is_int()) return invalid_argument("chatcompletions: top_logprobs must be an integer");
        if (tl->as_int() < 0) return invalid_argument("chatcompletions: top_logprobs must be non-negative");
        params.top_logprobs = tl->as_int();
        has_params = true;
    }
    if (has_params) req.params = std::move(params);

    return Conversion<ir::Request>{std::move(req), std::move(losses)};
}

StatusOr<Conversion<ir::Request>> decode_request(const json::Value& wire, const Options& opts) {
    auto result = decode_request_unchecked(wire, opts);
    if (!result.ok()) return result;
    result->losses = detail::audit_wire(wire, "request", wire_profile(), std::move(result->losses));
    return result;
}

StatusOr<Conversion<ir::Request>> decode_request(std::string_view wire_json,
                                                 const Options& opts) {
    OXA_ASSIGN_OR_RETURN(json::Value v, json::parse_preserving_number_paths(
        wire_json, {{"response_format", "json_schema", "schema"}, {"tools", "function", "parameters"}}));
    return decode_request(v, opts);
}

static Status validate_face_request(const ir::Request& req) {
    OXA_RETURN_IF_ERROR(ir::validate_tool_availability(req));
    return ir::validate_tool_strict(req);
}

static StatusOr<Conversion<json::Value>> encode_request_with_gate(
    const ir::Request& req, const Options& opts, const ir::SignatureGate* prepared_gate) {
    if (ir::has_running_tool_results(req)) {
        return invalid_argument("chatcompletions: async tool result \"running\" has no equivalent on the target face (spec/12 N-AN-24)");
    }
    OXA_RETURN_IF_ERROR(validate_face_request(req));
    OXA_ASSIGN_OR_RETURN(auto signature_gate,
                         ir::signature_gate_for(req, ir::SIGNATURE_ORIGIN_GENERATE_CONTENT,
                                                "chatcompletions", opts.signatures, prepared_gate));
    std::vector<ir::Loss> losses;
    for (std::size_t ci = 0; ci < req.compaction_items.size(); ++ci) {
        losses.push_back(make_cc_loss("compaction_items[" + std::to_string(ci) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC, std::string(ir::COMPACTION_ITEM_LOSS_DETAIL)));
    }
    for (std::size_t gi = 0; gi < req.tool_change_groups.size(); ++gi) {
        const auto& group = req.tool_change_groups[gi];
        if (group.parts.empty()) losses.push_back(make_cc_loss("tool_change_groups[" + std::to_string(gi) + "]", "tools", ir::LOSS_UNSUPPORTED_SEMANTIC, "empty positional tool group cannot be represented on the target face"));
        for (std::size_t pi = 0; pi < group.parts.size(); ++pi) {
            const bool text = group.parts[pi].type == "text";
            losses.push_back(make_cc_loss("tool_change_groups[" + std::to_string(gi) + "].parts[" + std::to_string(pi) + "]", text ? "type" : "op", ir::LOSS_UNSUPPORTED_SEMANTIC, text ? "positional system text has no equivalent on the target face" : "positional tool availability change cannot be represented on the target face"));
        }
    }
    for (std::size_t mi = 0; mi < req.messages.size(); ++mi) for (std::size_t bi = 0; bi < req.messages[mi].content.size(); ++bi) {
        OXA_RETURN_IF_ERROR(ir::validate_block_standard_fields(
            req.messages[mi].content[bi], "messages[" + std::to_string(mi) + "].content[" + std::to_string(bi) + "]"));
        if (std::holds_alternative<ir::CompactionBlock>(req.messages[mi].content[bi])) losses.push_back(make_cc_loss("messages[" + std::to_string(mi) + "].content[" + std::to_string(bi) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC, "Anthropic compaction block cannot be represented on the target face"));
    }
    json::Value out = json::Value::object();
    out.set("model", json::Value::string(opts.model_map.map(req.model)));
    if (req.metadata.has_value() && !req.metadata->empty()) {
        json::Value md = json::Value::object();
        for (const auto& [key, value] : *req.metadata) {
            if (key.empty()) return invalid_argument("chatcompletions: metadata key cannot be empty");
            md.set(key, json::Value::string(value));
        }
        out.set("metadata", std::move(md));
    }

    if (req.tools.has_value() && !req.tools->empty()) {
        json::Value tools_arr = json::Value::array();
        for (std::size_t ti = 0; ti < req.tools->size(); ++ti) {
            const auto& t = (*req.tools)[ti];
            if (t.type == "custom") {
                json::Value tw = json::Value::object();
                tw.set("type", json::Value::string("custom"));
                json::Value c = json::Value::object();
                c.set("name", json::Value::string(t.name));
                if (t.has_description && !t.description.empty()) {
                    c.set("description", json::Value::string(t.description));
                }
                if (t.format.has_value()) {
                    c.set("format", *t.format);
                }
                tw.set("custom", std::move(c));
                tools_arr.push_back(std::move(tw));
                continue;
            }
            if (t.type == "native") {
                losses.push_back(make_cc_loss(
                    "tools[" + std::to_string(ti) + "]", "type",
                    ir::LOSS_UNSUPPORTED_SEMANTIC,
                    "native tool \"" + t.name + "\" from \"" + t.source.value_or("") + "\" cannot be represented by the target protocol"));
                continue;
            }
            if (t.type == ir::TOOL_TYPE_APPLY_PATCH) {
                losses.push_back(make_cc_loss("tools[" + std::to_string(ti) + "]", "type",
                    ir::LOSS_UNSUPPORTED_SEMANTIC, "apply_patch tool declarations are not implemented by this Chat Completions profile"));
                continue;
            }
            json::Value tw = json::Value::object();
            tw.set("type", json::Value::string("function"));
            json::Value fn = json::Value::object();
            fn.set("name", json::Value::string(t.name));
            if (t.has_description && !t.description.empty()) {
                fn.set("description", json::Value::string(t.description));
            }
            if (!t.input_schema.is_null()) {
                // Keep each schema number's source token for JSON text output.
                fn.set("parameters", t.input_schema.is_object() ? json::detail::preserve_schema_numbers(t.input_schema) : t.input_schema);
            }
            if (t.strict.has_value()) fn.set("strict", json::Value::boolean(*t.strict));
            tw.set("function", std::move(fn));
            tools_arr.push_back(std::move(tw));
        }
        if (!tools_arr.as_array().empty()) {
            out.set("tools", std::move(tools_arr));
        }
    }

    bool all_tools_dropped = req.tools.has_value() && !req.tools->empty() && (!out.find("tools") || out.find("tools")->as_array().empty());
    bool native_named_choice_dropped = false;
    if (req.tool_choice.has_value() && req.tool_choice->mode == "tool" && req.tool_choice->name.has_value()) {
        const auto& cname = *req.tool_choice->name;
        bool is_native = (req.tool_choice->tool_type == "native");
        if (!is_native && req.tools.has_value()) {
            for (const auto& t : *req.tools) {
                if (t.type == "native" && t.name == cname) {
                    is_native = true;
                    break;
                }
            }
        }
        bool name_retained = false;
        if (const auto* tw_arr = out.find("tools"); tw_arr && tw_arr->is_array()) {
            for (const auto& tw : tw_arr->as_array()) {
                if (const auto* fn = tw.find("function"); fn && fn->is_object()) {
                    if (const auto* nv = fn->find("name"); nv && nv->is_string() && nv->as_string() == cname) {
                        name_retained = true;
                        break;
                    }
                }
                if (const auto* cu = tw.find("custom"); cu && cu->is_object()) {
                    if (const auto* nv = cu->find("name"); nv && nv->is_string() && nv->as_string() == cname) {
                        name_retained = true;
                        break;
                    }
                }
            }
        }
        if (is_native && !name_retained) {
            native_named_choice_dropped = true;
        }
    }

    if (native_named_choice_dropped) {
        losses.push_back(make_cc_loss(
            "tool_choice", "tool_choice", ir::LOSS_UNSUPPORTED_SEMANTIC,
            "native tool choice \"" + *req.tool_choice->name + "\" cannot be represented by the target protocol"));
    } else if (req.tool_choice.has_value()) {
        const auto& tc = *req.tool_choice;
        if (tc.mode == ir::TOOL_CHOICE_AUTO) {
            out.set("tool_choice", json::Value::string("auto"));
        } else if (tc.mode == ir::TOOL_CHOICE_NONE) {
            out.set("tool_choice", json::Value::string("none"));
        } else if (tc.mode == ir::TOOL_CHOICE_ANY) {
            if (all_tools_dropped) losses.push_back(make_cc_loss("tool_choice", "tool_choice",
                ir::LOSS_UNSUPPORTED_SEMANTIC, "all tool declarations were dropped"));
            else out.set("tool_choice", json::Value::string("required"));
        } else if (tc.mode == ir::TOOL_CHOICE_TOOL) {
            if (tc.tool_type.has_value() && *tc.tool_type == ir::TOOL_TYPE_APPLY_PATCH) {
                losses.push_back(make_cc_loss("tool_choice", "tool_choice", ir::LOSS_UNSUPPORTED_SEMANTIC,
                    "apply_patch tool choice is not implemented by this Chat Completions profile"));
            } else if (tc.tool_type.has_value() && *tc.tool_type == "custom") {
                if (tc.name.has_value() && !tc.name->empty()) {
                    json::Value tco = json::Value::object();
                    tco.set("type", json::Value::string("custom"));
                    json::Value cu = json::Value::object();
                    cu.set("name", json::Value::string(*tc.name));
                    tco.set("custom", std::move(cu));
                    out.set("tool_choice", std::move(tco));
                }
            } else if (tc.name.has_value() && !tc.name->empty()) {
                json::Value tco = json::Value::object();
                tco.set("type", json::Value::string("function"));
                json::Value fn = json::Value::object();
                fn.set("name", json::Value::string(*tc.name));
                tco.set("function", std::move(fn));
                out.set("tool_choice", std::move(tco));
            } else {
                losses.push_back(make_cc_loss("tool_choice", "tool_choice",
                                              ir::LOSS_UNSUPPORTED_SEMANTIC,
                                              "IR named tool choice has no function name"));
            }
        }
    }

    std::optional<bool> ptc;
    if (req.tool_choice.has_value() && req.tool_choice->disable_parallel.has_value()) {
        ptc = !*req.tool_choice->disable_parallel;
    } else {
        for (const auto& ann : req.native) {
            if (ann.source == "anthropic" && ann.kind == "disable_parallel_tool_use") {
                auto parsed = json::parse(ann.value);
                if (parsed.ok() && parsed->is_bool()) {
                    ptc = !parsed->as_bool();
                    break;
                }
            }
        }
    }
    if (ptc.has_value()) {
        out.set("parallel_tool_calls", json::Value::boolean(*ptc));
    }

    json::Value messages_arr = json::Value::array();
    if (!req.system.empty()) {
        bool has_developer = false;
        for (const auto& s : req.system) if (s.role == "developer") has_developer = true;
        bool has_breakpoint = false;
        for (const auto& s : req.system) {
            if (ir::openai_breakpoint_wire(s.native).has_value()) {
                has_breakpoint = true;
                break;
            }
        }
        auto get_system_content = [](const ir::SystemBlock& s) -> json::Value {
            if (auto pcb = ir::openai_breakpoint_wire(s.native)) {
                json::Value parts = json::Value::array();
                json::Value part = json::Value::object();
                part.set("type", json::Value::string("text"));
                part.set("text", json::Value::string(s.text));
                part.set("prompt_cache_breakpoint", std::move(*pcb));
                parts.push_back(std::move(part));
                return parts;
            }
            return json::Value::string(s.text);
        };
        if (!has_developer && !has_breakpoint) {
            std::string sys_txt;
            for (const auto& s : req.system) sys_txt += s.text;
            json::Value sm = json::Value::object();
            sm.set("role", json::Value::string("system"));
            sm.set("content", json::Value::string(std::move(sys_txt)));
            messages_arr.push_back(std::move(sm));
        } else {
            for (const auto& s : req.system) {
                json::Value sm = json::Value::object();
                sm.set("role", json::Value::string(s.role == "developer" ? "developer" : "system"));
                sm.set("content", get_system_content(s));
                messages_arr.push_back(std::move(sm));
            }
        }
    }

    for (std::size_t i = 0; i < req.messages.size(); ++i) {
        const auto& m = req.messages[i];
        if (m.role == ir::ROLE_ASSISTANT) {
            json::Value am = json::Value::object();
            am.set("role", json::Value::string("assistant"));
            std::string text;
            std::string reasoning;
            bool has_reasoning = false;
            json::Value tc_arr = json::Value::array();
            for (std::size_t bi = 0; bi < m.content.size(); ++bi) {
                const auto& b = m.content[bi];
                if (std::holds_alternative<ir::CompactionBlock>(b)) continue;
                if (const auto* tb = std::get_if<ir::TextBlock>(&b)) {
                    push_part_signature_loss(losses, tb->signature,
                                             "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]");
                    append_losses(losses, ir::phase_omissions(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].phase", tb->phase));
                    text += tb->text;
                    if (tb->citations.has_value() && !tb->citations->empty()) {
                        bool has_anthropic = false;
                        bool has_openai = false;
                        for (const auto& c : *tb->citations) {
                            if (c.source == "openai") has_openai = true;
                            else has_anthropic = true;
                        }
                        if (has_anthropic) {
                            losses.push_back(make_cc_loss(
                                "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].citations",
                                "citations", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                "anthropic text citations; the target face cannot preserve source locations and replay metadata"));
                        }
                        if (has_openai) {
                            losses.push_back(make_cc_loss(
                                "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].citations",
                                "citations", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                "openai text annotations; the target face cannot preserve source locations and replay metadata"));
                        }
                    }
                } else if (std::holds_alternative<ir::WebSearchCallBlock>(b)) {
                    losses.push_back(make_cc_loss("messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC, "Responses web_search_call has no Chat Completions equivalent"));
                } else if (std::holds_alternative<ir::ServerToolUseBlock>(b) || std::holds_alternative<ir::WebSearchToolResultBlock>(b)) {
                    losses.push_back(make_cc_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        std::string(ir::WEB_SEARCH_HISTORY_LOSS_DETAIL)));
                } else if (std::holds_alternative<ir::EncryptedContentBlock>(b)) {
                    losses.push_back(make_cc_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        std::string(ir::ENCRYPTED_CONTENT_LOSS_DETAIL)));
                } else if (std::holds_alternative<ir::RedactedThinkingBlock>(b)) {
                    losses.push_back(make_cc_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "anthropic encrypted thinking replay state; the target face cannot preserve this block"));
                } else if (const auto* ref = std::get_if<ir::RefusalBlock>(&b)) {
                    append_losses(losses, ir::phase_omissions(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].phase", ref->phase));
                    if (!am.find("refusal")) {
                        am.set("refusal", json::Value::string(ref->refusal));
                        if (ref->category.has_value() && !ref->category->empty()) {
                            losses.push_back(make_cc_loss(
                                "messages[" + std::to_string(i) + "].refusal", "category", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                "Anthropic refusal category has no Chat Completions equivalent"));
                        }
                    } else {
                        losses.push_back(make_cc_loss(
                            "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]", "refusal", ir::LOSS_UNSUPPORTED_SEMANTIC,
                            "Chat Completions supports only a single refusal; subsequent refusal block dropped"));
                    }
                } else if (const auto* thinking = std::get_if<ir::ThinkingBlock>(&b)) {
                    has_reasoning = true;
                    reasoning += thinking->thinking;
                    if (thinking->signature.has_value() && !thinking->signature->empty()) {
                        losses.push_back(make_cc_loss(
                            "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].signature",
                            "signature", ir::LOSS_UNMAPPED_FIELD,
                            "Chat Completions reasoning_content has no signature field; the opaque signature is dropped"));
                    }
                    append_losses(losses, ir::thinking_kind_omissions(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].kind", thinking->kind));
                } else if (const auto* tu = std::get_if<ir::ToolUseBlock>(&b)) {
                    json::Value tcw = json::Value::object();
                    tcw.set("id", json::Value::string(tu->id));
                    tcw.set("type", json::Value::string("function"));
                    json::Value fn = json::Value::object();
                    fn.set("name", json::Value::string(tu->name));
                    fn.set("arguments", json::Value::string(tu->input));
                    tcw.set("function", std::move(fn));
                    if (tu->signature && !tu->signature->empty()) {
                        if (opts.gemini_compat_output) {
                            std::string signature = *tu->signature;
                            bool rejected = false;
                            if (signature_gate.active) {
                                const std::string block_path =
                                    "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]";
                                const auto resolved = signature_gate.resolve(
                                    ir::request_signature_ref(static_cast<std::int64_t>(i),
                                                              static_cast<std::int64_t>(bi)),
                                    b, block_path);
                                if (resolved.loss.has_value()) {
                                    losses.push_back(*resolved.loss);
                                    rejected = true;
                                }
                                signature = resolved.signature;
                            }
                            if (!rejected && !signature.empty()) {
                                json::Value g = json::Value::object();
                                g.set("thought_signature", json::Value::string(signature));
                                json::Value ec = json::Value::object();
                                ec.set("google", std::move(g));
                                tcw.set("extra_content", std::move(ec));
                            }
                        } else {
                            losses.push_back(make_cc_loss(
                                "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].signature",
                                "signature", ir::LOSS_UNMAPPED_FIELD,
                                "Chat Completions carries no signature field on text content parts; enable gemini_compat_output to render extra_content (N-CC-18)"));
                        }
                    }
                    tc_arr.push_back(std::move(tcw));
                } else if (const auto* ctu = std::get_if<ir::CustomToolUseBlock>(&b)) {
                    json::Value tcw = json::Value::object();
                    tcw.set("id", json::Value::string(ctu->id));
                    tcw.set("type", json::Value::string("custom"));
                    json::Value cu = json::Value::object();
                    cu.set("name", json::Value::string(ctu->name));
                    cu.set("input", json::Value::string(ctu->input));
                    tcw.set("custom", std::move(cu));
                    tc_arr.push_back(std::move(tcw));
                } else if (std::holds_alternative<ir::ApplyPatchToolUseBlock>(b)) {
                    losses.push_back(make_cc_loss("messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "content", ir::LOSS_UNSUPPORTED_SEMANTIC, "IR apply_patch_tool_use block cannot be rendered in a Chat Completions assistant message"));
                } else if (std::holds_alternative<ir::ApplyPatchToolResultBlock>(b)) {
                    losses.push_back(make_cc_loss("messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "content", ir::LOSS_UNSUPPORTED_SEMANTIC, "IR apply_patch_tool_result block cannot be rendered in a Chat Completions assistant message"));
                } else if (std::holds_alternative<ir::DocumentBlock>(b)) {
                    losses.push_back(make_cc_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "content", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "IR DocumentBlock cannot be rendered in a Chat Completions assistant message"));
                } else if (std::holds_alternative<ir::ToolReferenceBlock>(b)) {
                    losses.push_back(make_cc_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "this IR block cannot be rendered in Chat Completions"));
                } else {
                    losses.push_back(make_cc_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "content", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "IR image block cannot be rendered in a Chat Completions assistant message"));
                }
            }
            if (am.find("refusal") != nullptr && text.empty()) {
                am.set("content", json::Value::null());
            } else {
                am.set("content", json::Value::string(std::move(text)));
            }
            if (has_reasoning) {
                am.set("reasoning_content", json::Value::string(std::move(reasoning)));
            }
            if (!tc_arr.as_array().empty()) {
                am.set("tool_calls", std::move(tc_arr));
            }
            messages_arr.push_back(std::move(am));
        } else {
            // User turn: split tool results and normal blocks (N-CC-9 hoisting)
            std::vector<const ir::Block*> results;
            std::vector<const ir::Block*> normal;
            std::vector<std::size_t> normal_indexes;
            // Original content indexes of `results`, kept so signature losses
            // name the source block rather than the hoisted position.
            std::vector<std::size_t> result_indexes;
            std::optional<std::size_t> first_normal;
            std::optional<std::size_t> last_result;

            for (std::size_t bi = 0; bi < m.content.size(); ++bi) {
                const auto& b = m.content[bi];
                if (std::holds_alternative<ir::CompactionBlock>(b)) continue;
                if (std::holds_alternative<ir::ToolResultBlock>(b) || std::holds_alternative<ir::CustomToolResultBlock>(b)) {
                    results.push_back(&b);
                    result_indexes.push_back(bi);
                    last_result = bi;
                } else if (std::holds_alternative<ir::ApplyPatchToolResultBlock>(b)) {
                    losses.push_back(make_cc_loss("messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC, "apply_patch tool results are not implemented by this profile"));
                } else if (std::holds_alternative<ir::ToolReferenceBlock>(b)) {
                    losses.push_back(make_cc_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "this IR block cannot be rendered in Chat Completions"));
                } else if (const auto* doc = std::get_if<ir::DocumentBlock>(&b)) {
                    int s_count = 0;
                    if (doc->file_id.has_value() && !doc->file_id->empty()) s_count++;
                    if (doc->url.has_value() && !doc->url->empty()) s_count++;
                    if (doc->data.has_value() && !doc->data->empty()) s_count++;
                    const bool alt_source = (doc->text.has_value() && !doc->text->empty()) ||
                        (doc->content_text.has_value() && !doc->content_text->empty()) || !doc->content.empty();
                    if (alt_source) {
                        losses.push_back(make_cc_loss(
                            "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                            "content", ir::LOSS_UNSUPPORTED_SEMANTIC,
                            s_count > 0 ? "IR DocumentBlock carries conflicting file sources"
                                        : "IR DocumentBlock carries no supported file source"));
                    } else if (s_count == 0) {
                        losses.push_back(make_cc_loss(
                            "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                            "content", ir::LOSS_UNSUPPORTED_SEMANTIC,
                            "IR DocumentBlock carries no supported file source"));
                    } else if (s_count > 1) {
                        losses.push_back(make_cc_loss(
                            "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                            "content", ir::LOSS_UNSUPPORTED_SEMANTIC,
                            "IR DocumentBlock carries conflicting file sources"));
                    } else if (doc->url.has_value() && !doc->url->empty()) {
                        losses.push_back(make_cc_loss(
                            "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                            "content", ir::LOSS_UNSUPPORTED_SEMANTIC,
                            "Chat Completions file content parts do not support url sources; file dropped"));
                    } else if (doc->data.has_value() && !doc->data->empty() && doc->media_type.has_value() && *doc->media_type != "application/pdf") {
                        losses.push_back(make_cc_loss(
                            "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                            "content", ir::LOSS_UNSUPPORTED_SEMANTIC,
                            "Chat Completions file content parts do not support non-PDF media types; file dropped"));
                    } else {
                        if (!first_normal.has_value()) first_normal = bi;
                        normal.push_back(&b);
                        normal_indexes.push_back(bi);
                    }
                } else if (std::holds_alternative<ir::WebSearchCallBlock>(b)) {
                    losses.push_back(make_cc_loss("messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC, "Responses web_search_call has no Chat Completions equivalent"));
                } else if (std::holds_alternative<ir::ServerToolUseBlock>(b) || std::holds_alternative<ir::WebSearchToolResultBlock>(b)) {
                    losses.push_back(make_cc_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        std::string(ir::WEB_SEARCH_HISTORY_LOSS_DETAIL)));
                } else if (std::holds_alternative<ir::EncryptedContentBlock>(b)) {
                    losses.push_back(make_cc_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        std::string(ir::ENCRYPTED_CONTENT_LOSS_DETAIL)));
                } else if (std::holds_alternative<ir::RedactedThinkingBlock>(b)) {
                    losses.push_back(make_cc_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "anthropic encrypted thinking replay state; the target face cannot preserve this block"));
                } else {
                    if (const auto* utb = std::get_if<ir::TextBlock>(&b)) {
                        push_part_signature_loss(losses, utb->signature,
                                                 "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]");
                        append_losses(losses, ir::phase_omissions(
                            "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].phase", utb->phase));
                    }
                    if (const auto* utb = std::get_if<ir::TextBlock>(&b);
                        utb && utb->citations.has_value() && !utb->citations->empty()) {
                        bool has_anthropic = false;
                        bool has_openai = false;
                        for (const auto& c : *utb->citations) {
                            if (c.source == "openai") has_openai = true;
                            else has_anthropic = true;
                        }
                        if (has_anthropic) {
                            losses.push_back(make_cc_loss(
                                "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].citations",
                                "citations", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                "anthropic text citations; the target face cannot preserve source locations and replay metadata"));
                        }
                        if (has_openai) {
                            losses.push_back(make_cc_loss(
                                "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].citations",
                                "citations", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                "openai text annotations; the target face cannot preserve source locations and replay metadata"));
                        }
                    }
                    if (!first_normal.has_value()) first_normal = bi;
                    normal.push_back(&b);
                    normal_indexes.push_back(bi);
                }
            }

            if (first_normal.has_value() && last_result.has_value() && *first_normal < *last_result) {
                losses.push_back(make_cc_loss(
                    "messages[" + std::to_string(i) + "]", "ordering", ir::LOSS_DEGRADED,
                    "N-CC-9: tool messages are hoisted ahead of the trailing user content; source order is not preserved"));
            }

            for (std::size_t ri = 0; ri < results.size(); ++ri) {
                const auto* rb = results[ri];
                if (const auto* ctr = std::get_if<ir::CustomToolResultBlock>(rb)) {
                    json::Value tm = json::Value::object();
                    tm.set("role", json::Value::string("tool"));
                    tm.set("tool_call_id", json::Value::string(ctr->tool_use_id));
                    if (const auto* s = std::get_if<std::string>(&ctr->output)) {
                        tm.set("content", json::Value::string(*s));
                    } else if (const auto* vec = std::get_if<std::vector<ir::BlockHolder>>(&ctr->output)) {
                        json::Value parts = json::Value::array();
                        for (std::size_t bi = 0; bi < vec->size(); ++bi) {
                            const auto& inner = (*vec)[bi].block;
                            if (const auto* tb = std::get_if<ir::TextBlock>(&inner)) {
                                push_part_signature_loss(losses, tb->signature,
                                                         "messages[" + std::to_string(i) + "].content[" +
                                                             std::to_string(result_indexes[ri]) + "].output[" +
                                                             std::to_string(bi) + "]");
                                append_losses(losses, ir::phase_omissions(
                                    "messages[" + std::to_string(i) + "].content[" +
                                        std::to_string(result_indexes[ri]) + "].output[" +
                                        std::to_string(bi) + "].phase", tb->phase));
                                json::Value part = json::Value::object();
                                part.set("type", json::Value::string(std::string(CONTENT_PART_TYPE_TEXT)));
                                part.set("text", json::Value::string(tb->text));
                                parts.push_back(std::move(part));
                            } else if (const auto* img = std::get_if<ir::ImageBlock>(&inner)) {
                                json::Value part = json::Value::object();
                                part.set("type", json::Value::string(std::string(CONTENT_PART_TYPE_IMAGE_URL)));
                                json::Value iuo = json::Value::object();
                                if (img->data.has_value() && !img->data->empty()) {
                                    std::string mt = img->media_type.value_or("image/jpeg");
                                    iuo.set("url", json::Value::string("data:" + mt + ";base64," + *img->data));
                                } else if (img->url.has_value()) {
                                    iuo.set("url", json::Value::string(*img->url));
                                }
                                part.set("image_url", std::move(iuo));
                                parts.push_back(std::move(part));
                            } else if (std::holds_alternative<ir::AudioBlock>(inner)) {
                                losses.push_back(make_cc_loss(
                                    "messages[" + std::to_string(i) + "].content[" + std::to_string(result_indexes[ri]) + "].output[" + std::to_string(bi) + "]",
                                    "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                    "audio input has no representation on the target face"));
                            } else {
                                losses.push_back(make_cc_loss(
                                    "messages[" + std::to_string(i) + "].content[" + std::to_string(result_indexes[ri]) + "].output[" + std::to_string(bi) + "]", "content",
                                    ir::LOSS_UNSUPPORTED_SEMANTIC, "this IR block cannot be rendered in a Chat Completions tool result"));
                            }
                        }
                        tm.set("content", std::move(parts));
                    }
                    if (ctr->status == ir::TOOL_RESULT_STATUS_FAILED) {
                        losses.push_back(make_cc_loss(
                            "messages[" + std::to_string(i) + "].content[" + std::to_string(result_indexes[ri]) + "].status",
                            "status", ir::LOSS_UNMAPPED_FIELD,
                            "Chat Completions tool messages have no status field"));
                    }
                    messages_arr.push_back(std::move(tm));
                    continue;
                }
                const auto* tr = std::get_if<ir::ToolResultBlock>(rb);
                json::Value tm = json::Value::object();
                tm.set("role", json::Value::string("tool"));
                tm.set("tool_call_id", json::Value::string(tr->tool_use_id));
                std::string res_txt;
                for (std::size_t ci = 0; ci < tr->content.size(); ++ci) {
                    const auto& inner = tr->content[ci];
                    if (const auto* itb = std::get_if<ir::TextBlock>(&inner.block)) {
                        res_txt += itb->text;
                        push_part_signature_loss(losses, itb->signature,
                                                 "messages[" + std::to_string(i) + "].content[" +
                                                     std::to_string(result_indexes[ri]) + "].content[" +
                                                     std::to_string(ci) + "]");
                        append_losses(losses, ir::phase_omissions(
                            "messages[" + std::to_string(i) + "].content[" +
                                std::to_string(result_indexes[ri]) + "].content[" +
                                std::to_string(ci) + "].phase", itb->phase));
                    } else if (std::holds_alternative<ir::AudioBlock>(inner.block)) {
                        losses.push_back(make_cc_loss(
                            "messages[" + std::to_string(i) + "].content[" + std::to_string(result_indexes[ri]) + "].content[" + std::to_string(ci) + "]",
                            "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                            "audio input has no representation on the target face"));
                    } else {
                        losses.push_back(make_cc_loss(
                            "messages[" + std::to_string(i) + "].content[" + std::to_string(ri) + "].content[" + std::to_string(ci) + "]",
                            "content", ir::LOSS_UNSUPPORTED_SEMANTIC,
                            "this IR block cannot be rendered in a Chat Completions tool result"));
                    }
                }
                if (tr->is_error) {
                    losses.push_back(make_cc_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(ri) + "].is_error",
                        "is_error", ir::LOSS_UNMAPPED_FIELD,
                        "Chat Completions tool messages have no is_error field"));
                }
                tm.set("content", json::Value::string(std::move(res_txt)));
                messages_arr.push_back(std::move(tm));
            }

            if (!normal.empty() || results.empty()) {
                json::Value um = json::Value::object();
                um.set("role", json::Value::string("user"));
                bool has_image = false;
                for (const auto* b : normal) {
                    if (std::holds_alternative<ir::ImageBlock>(*b) || std::holds_alternative<ir::DocumentBlock>(*b)) {
                        has_image = true;
                        break;
                    }
                    if (const auto* audio = std::get_if<ir::AudioBlock>(b)) {
                        std::string media = audio->source.media_type.value_or("");
                        for (auto& ch : media) ch = static_cast<char>(std::tolower(static_cast<unsigned char>(ch)));
                        if (audio->source.type == "inline" &&
                            (media == "audio/wav" || media == "audio/x-wav" || media == "audio/wave" ||
                             media == "audio/vnd.wave" || media == "audio/mpeg" || media == "audio/mp3")) {
                            has_image = true;
                            break;
                        }
                    }
                    if (const auto* tb = std::get_if<ir::TextBlock>(b)) {
                        if (ir::openai_breakpoint_wire(tb->native).has_value()) {
                            has_image = true;
                            break;
                        }
                    }
                }
                if (!has_image) {
                    std::string u_txt;
                    for (std::size_t nbi = 0; nbi < normal.size(); ++nbi) {
                        const auto* b = normal[nbi];
                        const std::size_t normal_index = normal_indexes[nbi];
                        if (const auto* tb = std::get_if<ir::TextBlock>(b)) u_txt += tb->text;
                        else if (std::holds_alternative<ir::AudioBlock>(*b)) {
                            losses.push_back(make_cc_loss(
                                "messages[" + std::to_string(i) + "].content[" + std::to_string(normal_index) + "]",
                                "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                "audio input has no representation on the target face"));
                        }
                    }
                    um.set("content", json::Value::string(std::move(u_txt)));
                } else {
                    json::Value parts = json::Value::array();
                    for (std::size_t ni = 0; ni < normal.size(); ++ni) {
                        const auto* b = normal[ni];
                        const std::size_t normal_index = normal_indexes[ni];
                        if (const auto* tb = std::get_if<ir::TextBlock>(b)) {
                            json::Value part = json::Value::object();
                            part.set("type", json::Value::string("text"));
                            part.set("text", json::Value::string(tb->text));
                            if (auto pcb = ir::openai_breakpoint_wire(tb->native)) {
                                part.set("prompt_cache_breakpoint", std::move(*pcb));
                            }
                            parts.push_back(std::move(part));
                        } else if (const auto* img = std::get_if<ir::ImageBlock>(b)) {
                            json::Value part = json::Value::object();
                            part.set("type", json::Value::string("image_url"));
                            json::Value iuo = json::Value::object();
                            if (img->data.has_value() && !img->data->empty()) {
                                std::string mt = img->media_type.value_or("image/jpeg");
                                iuo.set("url", json::Value::string("data:" + mt + ";base64," + *img->data));
                            } else if (img->url.has_value()) {
                                iuo.set("url", json::Value::string(*img->url));
                            }
                            part.set("image_url", std::move(iuo));
                            if (auto pcb = ir::openai_breakpoint_wire(img->native)) {
                                part.set("prompt_cache_breakpoint", std::move(*pcb));
                            }
                            parts.push_back(std::move(part));
                        } else if (const auto* audio = std::get_if<ir::AudioBlock>(b)) {
                            std::string fmt;
                            std::string media = audio->source.media_type.value_or("");
                            for (auto& ch : media) ch = static_cast<char>(std::tolower(static_cast<unsigned char>(ch)));
                            if (audio->source.type == "inline") {
                                if (media == "audio/wav" || media == "audio/x-wav" || media == "audio/wave" || media == "audio/vnd.wave") fmt = "wav";
                                else if (media == "audio/mpeg" || media == "audio/mp3") fmt = "mp3";
                            }
                            if (fmt.empty()) {
                                losses.push_back(make_cc_loss(
                                    "messages[" + std::to_string(i) + "].content[" + std::to_string(normal_index) + "]",
                                    "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                    "audio input has no representation on the target face"));
                            } else {
                                json::Value part = json::Value::object();
                                part.set("type", json::Value::string("input_audio"));
                                json::Value ia = json::Value::object();
                                ia.set("data", json::Value::string(audio->source.data.value_or("")));
                                ia.set("format", json::Value::string(fmt));
                                part.set("input_audio", std::move(ia));
                                parts.push_back(std::move(part));
                            }
                        } else if (const auto* doc = std::get_if<ir::DocumentBlock>(b)) {
                            const bool alt_source = (doc->text.has_value() && !doc->text->empty()) ||
                                (doc->content_text.has_value() && !doc->content_text->empty()) || !doc->content.empty();
                            const bool file_source = (doc->file_id.has_value() && !doc->file_id->empty()) ||
                                (doc->url.has_value() && !doc->url->empty()) ||
                                (doc->data.has_value() && !doc->data->empty());
                            if (alt_source) {
                                losses.push_back(make_cc_loss(
                                    "messages[" + std::to_string(i) + "].content[" + std::to_string(normal_index) + "]",
                                    "content", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                    file_source ? "IR DocumentBlock carries conflicting file sources"
                                                : "IR DocumentBlock carries no supported file source"));
                            } else {
                                std::optional<json::Value> pcb_val = ir::openai_breakpoint_wire(doc->native);
                                if (doc->file_id.has_value() && !doc->file_id->empty()) {
                                    json::Value part = json::Value::object();
                                    part.set("type", json::Value::string("file"));
                                    json::Value f = json::Value::object();
                                    f.set("file_id", json::Value::string(*doc->file_id));
                                    part.set("file", std::move(f));
                                    if (pcb_val.has_value()) part.set("prompt_cache_breakpoint", std::move(*pcb_val));
                                    parts.push_back(std::move(part));
                                } else if (doc->data.has_value() && !doc->data->empty()) {
                                    json::Value part = json::Value::object();
                                    part.set("type", json::Value::string("file"));
                                    json::Value f = json::Value::object();
                                    f.set("file_data", json::Value::string(*doc->data));
                                    part.set("file", std::move(f));
                                    if (pcb_val.has_value()) part.set("prompt_cache_breakpoint", std::move(*pcb_val));
                                    parts.push_back(std::move(part));
                                } else {
                                    losses.push_back(make_cc_loss(
                                        "messages[" + std::to_string(i) + "].content[" + std::to_string(normal_index) + "]",
                                        "content", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                        "IR DocumentBlock carries no supported file source"));
                                }
                            }
                        }
                    }
                    if (parts.as_array().empty()) um.set("content", json::Value::string(""));
                    else um.set("content", std::move(parts));
                }
                messages_arr.push_back(std::move(um));
            }
        }
    }
    out.set("messages", std::move(messages_arr));

    bool has_max_completion_tokens = false;
    for (const auto& n : req.native) {
        if (n.source == ir::NATIVE_SOURCE_OPENAI && n.kind == ir::NATIVE_KIND_MAX_COMPLETION_TOKENS) {
            has_max_completion_tokens = true;
            break;
        }
    }

    if (req.params.has_value()) {
        const auto& p = *req.params;
        if (p.temperature.has_value()) out.set("temperature", json::Value::real(*p.temperature));
        if (p.top_p.has_value()) out.set("top_p", json::Value::real(*p.top_p));
        if (p.max_tokens.has_value()) {
            if (has_max_completion_tokens) {
                out.set("max_completion_tokens", json::Value::integer(*p.max_tokens));
            } else {
                out.set("max_tokens", json::Value::integer(*p.max_tokens));
            }
        }
        if (p.stop_sequences.has_value() && !p.stop_sequences->empty()) {
            json::Value stops = json::Value::array();
            for (const auto& s : *p.stop_sequences) stops.push_back(json::Value::string(s));
            out.set("stop", std::move(stops));
        }
        if (p.reasoning_effort.has_value()) {
            out.set("reasoning_effort", json::Value::string(*p.reasoning_effort));
        }
        if (p.verbosity.has_value()) {
            out.set("verbosity", json::Value::string(*p.verbosity));
        }
        if (p.logprobs.has_value()) {
            out.set("logprobs", json::Value::boolean(*p.logprobs));
        } else if (p.top_logprobs.has_value()) {
            out.set("logprobs", json::Value::boolean(true));
        }
        if (p.top_logprobs.has_value()) {
            out.set("top_logprobs", json::Value::integer(*p.top_logprobs));
        }
        if (p.response_format.has_value()) {
            const auto& rf = *p.response_format;
            if (rf.type == "json_schema" && rf.name.empty()) {
                losses.push_back(make_cc_loss("params.response_format", "name", ir::LOSS_UNSUPPORTED_SEMANTIC, "Chat Completions requires a non-empty schema name"));
            } else {
                json::Value format = json::Value::object();
                format.set("type", json::Value::string(rf.type));
                if (rf.type == "json_schema") {
                    json::Value schema_config = json::Value::object();
                    schema_config.set("name", json::Value::string(rf.name));
                    if (rf.description.has_value()) {
                        schema_config.set("description", json::Value::string(*rf.description));
                    }
                    if (rf.schema.has_value()) schema_config.set("schema", *rf.schema);
                    if (rf.strict.has_value()) schema_config.set("strict", json::Value::boolean(*rf.strict));
                    format.set("json_schema", std::move(schema_config));
                }
                out.set("response_format", std::move(format));
            }
        }
    }

    for (const auto& n : req.native) {
        if (n.source == ir::NATIVE_SOURCE_OPENAI) {
            if (n.kind == ir::NATIVE_KIND_STORE) {
                if (n.value == "null") {
                    out.set("store", json::Value::null());
                } else {
                    auto parsed = json::parse(n.value);
                    if (parsed.ok() && parsed->is_bool()) {
                        out.set("store", json::Value::boolean(parsed->as_bool()));
                    }
                }
            } else if (n.kind == ir::NATIVE_KIND_STREAM) {
                if (n.value == "null") {
                    out.set("stream", json::Value::null());
                } else {
                    auto parsed = json::parse(n.value);
                    if (parsed.ok() && parsed->is_bool()) {
                        out.set("stream", json::Value::boolean(parsed->as_bool()));
                    }
                }
            } else if (n.kind == ir::NATIVE_KIND_STREAM_OPTIONS) {
                if (n.value == "null") {
                    out.set("stream_options", json::Value::null());
                } else {
                    auto parsed = json::parse(n.value);
                    if (parsed.ok() && parsed->is_object()) {
                        out.set("stream_options", std::move(*parsed));
                    }
                }
            } else if (n.kind == ir::NATIVE_KIND_PROMPT_CACHE_KEY) {
                auto parsed = json::parse(n.value);
                if (parsed.ok() && parsed->is_string()) {
                    out.set("prompt_cache_key", json::Value::string(parsed->as_string()));
                }
            } else if (n.kind == ir::NATIVE_KIND_PROMPT_CACHE_OPTIONS) {
                if (n.value == "null") {
                    out.set("prompt_cache_options", json::Value::null());
                } else {
                    auto parsed = json::parse(n.value);
                    if (parsed.ok()) {
                        out.set("prompt_cache_options", std::move(*parsed));
                    }
                }
            }
        }
    }

    auto omitted = ir::omitted_native_request_losses(req, "chatcompletions");
    if (!omitted.ok()) return omitted.status();
    for (const auto& l : *omitted) {
        if (l.field == "disable_parallel_tool_use" && ptc.has_value()) {
            continue;
        }
        losses.push_back(l);
    }

    return Conversion<json::Value>{std::move(out), std::move(losses)};
}

static StatusOr<Conversion<ir::Response>> decode_response_unchecked(const json::Value& wire,
                                                  const Options& opts) {
    if (!wire.is_object()) return invalid_argument("chatcompletions: response must be an object");
    const auto* choices = wire.find("choices");
    if (!choices || !choices->is_array() || choices->as_array().empty()) {
        return invalid_argument("chatcompletions: response carries no choices");
    }

    std::vector<ir::Loss> losses;
    const auto& choice = choices->as_array()[0];
    const auto* msg = choice.find("message");
    if (!msg || !msg->is_object()) return invalid_argument("chatcompletions: choice missing message");

    OXA_ASSIGN_OR_RETURN(auto c_res, decode_content(msg->find("content"), "choices[0].message.content", false));
    losses.insert(losses.end(), c_res.second.begin(), c_res.second.end());
    auto blocks = std::move(c_res.first);
    if (const auto* reasoning = msg->find("reasoning_content"); reasoning && !reasoning->is_null()) {
        if (!reasoning->is_string()) {
            return invalid_argument("chatcompletions: reasoning_content must be a string");
        }
        blocks.insert(blocks.begin(), ir::ThinkingBlock{reasoning->as_string(), std::nullopt});
    }

    auto [tool_blocks, tool_losses] = decode_tool_calls(msg->find("tool_calls"), "choices[0].message.tool_calls");
    const auto* content_val = msg->find("content");
    const auto* refusal_val = msg->find("refusal");
    if (refusal_val && !refusal_val->is_null() && !refusal_val->is_string()) {
        return invalid_argument("chatcompletions: refusal must be a string");
    }
    const bool has_refusal = refusal_val && refusal_val->is_string() && !refusal_val->as_string().empty();
    if ((!content_val || content_val->is_null()) && (!tool_blocks.empty() || has_refusal)) {
        blocks.erase(std::remove_if(blocks.begin(), blocks.end(), [](const ir::Block& block) {
                         return !std::holds_alternative<ir::ThinkingBlock>(block);
                     }),
                     blocks.end());
    }
    blocks.insert(blocks.end(), std::make_move_iterator(tool_blocks.begin()),
                  std::make_move_iterator(tool_blocks.end()));
    if (has_refusal) {
        blocks.push_back(ir::RefusalBlock{refusal_val->as_string()});
    }
    losses.insert(losses.end(), tool_losses.begin(), tool_losses.end());

    if (msg->find("function_call") != nullptr) {
        losses.push_back(make_cc_loss(
            "choices[0].message.function_call", "function_call", ir::LOSS_UNMAPPED_FIELD,
            "legacy Chat Completions function_call has no IR equivalent"));
    }

    ir::Response resp;
    if (const auto* id_val = wire.find("id"); id_val && id_val->is_string()) resp.id = id_val->as_string();
    if (const auto* m_val = wire.find("model"); m_val && m_val->is_string()) {
        resp.model = opts.model_map.map(m_val->as_string());
    }
    resp.content = std::move(blocks);

    std::string fr;
    if (const auto* fr_val = choice.find("finish_reason"); fr_val && fr_val->is_string()) {
        fr = fr_val->as_string();
    }
    auto [stop_reason, fr_loss] = decode_finish_reason(fr);
    resp.stop_reason = std::move(stop_reason);
    if (fr_loss.has_value()) losses.push_back(std::move(*fr_loss));

    if (const auto* u_val = wire.find("usage"); u_val && u_val->is_object()) {
        if (const auto* pt = u_val->find("prompt_tokens"); pt && pt->is_int()) {
            resp.usage.input_tokens = pt->as_int();
        }
        if (const auto* ct = u_val->find("completion_tokens"); ct && ct->is_int()) {
            resp.usage.output_tokens = ct->as_int();
        }
        OXA_ASSIGN_OR_RETURN(resp.usage.input_tokens_details,
                             decode_prompt_details(u_val->find("prompt_tokens_details")));
        if (const auto* details = u_val->find("completion_tokens_details"); details && details->is_object()) {
            if (const auto* reasoning = details->find("reasoning_tokens"); reasoning && reasoning->is_int()) {
                resp.usage.output_tokens_details = ir::OutputTokensDetails{reasoning->as_int()};
            }
        }
    }

    OXA_RETURN_IF_ERROR(ir::validate_usage(resp.usage));
    return Conversion<ir::Response>{std::move(resp), std::move(losses)};
}

StatusOr<Conversion<json::Value>> encode_request(const ir::Request& req,
                                                 const Options& opts) {
    return encode_request_with_gate(req, opts, nullptr);
}

StatusOr<ir::StrictWire> encode_request_strict_schema(const ir::Request& req, const Options& opts,
                                                     std::string_view schema_fallback_name) {
    ir::StrictOptions strict;
    strict.host_schema = opts.host_schema_validation
                              ? std::string(oxa::ir::kSchemaHostOpenAIStrict)
                              : std::string();
    strict.response_format_name_required = true;
    strict.schema_fallback_name = std::string(schema_fallback_name);
    strict.anonymous_name_loss_detail = "Chat Completions requires a non-empty schema name";
    OXA_RETURN_IF_ERROR(validate_face_request(req));
    OXA_ASSIGN_OR_RETURN(auto signature_gate,
                         ir::request_signature_gate(req, ir::SIGNATURE_ORIGIN_GENERATE_CONTENT,
                                                    "chatcompletions", opts.signatures));
    auto probe = encode_request_with_gate(req, opts, &signature_gate);
    OXA_ASSIGN_OR_RETURN(auto plan, ir::plan_strict_request(req, ir::kSchemaTargetJsonSchema, strict));
    if (!plan.request) {
        if (!probe.ok()) return probe.status();
        return ir::StrictWire{std::nullopt, std::move(plan.losses)};
    }
    OXA_ASSIGN_OR_RETURN(auto encoded,
                         encode_request_with_gate(*plan.request, opts, &signature_gate));
    return ir::StrictWire{std::move(encoded.value), std::move(encoded.losses)};
}

StatusOr<Conversion<ir::Response>> decode_response(const json::Value& wire, const Options& opts) {
    auto result = decode_response_unchecked(wire, opts);
    if (!result.ok()) return result;
    result->losses = detail::audit_wire(wire, "response", wire_profile(), std::move(result->losses));
    return result;
}

StatusOr<Conversion<ir::Response>> decode_response(std::string_view wire_json,
                                                  const Options& opts) {
    OXA_ASSIGN_OR_RETURN(json::Value v, json::parse(wire_json));
    return decode_response(v, opts);
}

StatusOr<ir::SignatureConversion<ir::Response>> decode_response_with_signature_bindings(
    const json::Value& wire, const Options& opts) {
    OXA_ASSIGN_OR_RETURN(auto conversion, decode_response(wire, opts));
    std::vector<ir::SignatureBinding> bindings;
    if (opts.signatures.expected_origin.has_value() &&
        ir::is_signature_origin(*opts.signatures.expected_origin)) {
        bindings = ir::response_signature_bindings(conversion.value,
                                                   *opts.signatures.expected_origin);
    }
    return ir::SignatureConversion<ir::Response>{std::move(conversion.value), std::move(bindings),
                                                 std::move(conversion.losses)};
}

StatusOr<ir::SignatureConversion<ir::Response>> decode_response_with_signature_bindings(
    std::string_view wire_json, const Options& opts) {
    OXA_ASSIGN_OR_RETURN(json::Value v, json::parse(wire_json));
    return decode_response_with_signature_bindings(v, opts);
}

namespace {

struct cc_offset_request {
    std::size_t annotation = 0;
    bool end = false;
    std::int64_t scalar = 0;
};

json::Value cc_web_citation_annotations(
    const std::vector<ir::Block>& blocks,
    const std::vector<ir::WebCitation>& citations) {
    std::vector<std::int64_t> starts(citations.size(), 0);
    std::vector<std::int64_t> ends(citations.size(), 0);
    std::vector<std::vector<cc_offset_request>> groups(blocks.size());
    for (std::size_t annotation = 0; annotation < citations.size(); ++annotation) {
        const auto& citation = citations[annotation];
        const auto block_index = static_cast<std::size_t>(citation.block_index);
        groups[block_index].push_back({annotation, false, citation.start_index});
        groups[block_index].push_back({annotation, true, citation.end_index});
    }
    for (auto& requests : groups) {
        std::sort(requests.begin(), requests.end(),
                  [](const cc_offset_request& a, const cc_offset_request& b) {
                      return a.scalar < b.scalar;
                  });
    }
    std::int64_t base = 0;
    for (std::size_t block_index = 0; block_index < blocks.size(); ++block_index) {
        const auto* text_block = std::get_if<ir::TextBlock>(&blocks[block_index]);
        if (text_block == nullptr) continue;
        const auto& requests = groups[block_index];
        std::size_t next = 0;
        std::int64_t scalar = 0;
        std::int64_t local_units = 0;
        const auto resolve = [&]() {
            while (next < requests.size() && requests[next].scalar == scalar) {
                const auto offset = base + local_units;
                if (requests[next].end) {
                    ends[requests[next].annotation] = offset;
                } else {
                    starts[requests[next].annotation] = offset;
                }
                ++next;
            }
        };
        for (std::size_t i = 0; i < text_block->text.size();) {
            resolve();
            const unsigned char lead = static_cast<unsigned char>(text_block->text[i]);
            std::size_t length = lead < 0x80 ? 1 : (lead & 0xE0) == 0xC0 ? 2
                                              : (lead & 0xF0) == 0xE0 ? 3 : 4;
            if (i + length > text_block->text.size()) {
                length = text_block->text.size() - i;
            }
            local_units += length == 4 ? 2 : 1;
            i += length;
            ++scalar;
        }
        resolve();
        base += local_units;
    }
    json::Value annotations = json::Value::array();
    for (std::size_t annotation = 0; annotation < citations.size(); ++annotation) {
        const auto& citation = citations[annotation];
        json::Value item = json::Value::object();
        item.set("type", json::Value::string("url_citation"));
        json::Value nested = json::Value::object();
        nested.set("start_index", json::Value::integer(starts[annotation]));
        nested.set("end_index", json::Value::integer(ends[annotation]));
        nested.set("title", json::Value::string(citation.title));
        nested.set("url", json::Value::string(citation.url));
        item.set("url_citation", std::move(nested));
        annotations.push_back(std::move(item));
    }
    return annotations;
}

}  // namespace

static StatusOr<Conversion<json::Value>> encode_response_internal(
    const ir::Response& resp, const std::vector<ir::WebCitation>& citations,
    const Options& opts) {
    OXA_RETURN_IF_ERROR(ir::validate_usage(resp.usage));
    std::vector<ir::Loss> losses;
    json::Value out = json::Value::object();
    out.set("id", json::Value::string(resp.id));
    out.set("object", json::Value::string("chat.completion"));
    out.set("created", json::Value::integer(0));
    out.set("model", json::Value::string(opts.model_map.map(resp.model)));

    json::Value msg = json::Value::object();
    msg.set("role", json::Value::string("assistant"));
    std::string text;
    std::string reasoning;
    bool has_reasoning = false;
    std::optional<std::string> refusal_text;
    json::Value tc_arr = json::Value::array();
    for (std::size_t i = 0; i < resp.content.size(); ++i) {
        const auto& b = resp.content[i];
        const auto path = "content[" + std::to_string(i) + "]";
        OXA_RETURN_IF_ERROR(ir::validate_block_standard_fields(b, path));
        if (const auto* ref = std::get_if<ir::RefusalBlock>(&b)) {
            append_losses(losses, ir::phase_omissions(path + ".phase", ref->phase));
            if (!refusal_text.has_value()) {
                refusal_text = ref->refusal;
                if (ref->category.has_value() && !ref->category->empty()) {
                    losses.push_back(make_cc_loss(
                        "content[" + std::to_string(i) + "].category", "category", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "Anthropic refusal category has no Chat Completions equivalent"));
                }
            } else {
                losses.push_back(make_cc_loss(
                    "content[" + std::to_string(i) + "]", "refusal", ir::LOSS_UNSUPPORTED_SEMANTIC,
                    "Chat Completions supports only a single refusal; subsequent refusal block dropped"));
            }
        } else if (const auto* tb = std::get_if<ir::TextBlock>(&b)) {
            push_part_signature_loss(losses, tb->signature, "content[" + std::to_string(i) + "]");
            append_losses(losses, ir::phase_omissions(path + ".phase", tb->phase));
            text += tb->text;
            if (tb->citations.has_value() && !tb->citations->empty()) {
                bool has_anthropic = false;
                bool has_openai = false;
                for (const auto& c : *tb->citations) {
                    if (c.source == "openai") has_openai = true;
                    else has_anthropic = true;
                }
                if (has_anthropic) {
                    losses.push_back(make_cc_loss(
                        "content[" + std::to_string(i) + "].citations", "citations",
                        ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "anthropic text citations; the target face cannot preserve source locations and replay metadata"));
                }
                if (has_openai) {
                    losses.push_back(make_cc_loss(
                        "content[" + std::to_string(i) + "].citations", "citations",
                        ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "openai text annotations; the target face cannot preserve source locations and replay metadata"));
                }
            }
        } else if (std::holds_alternative<ir::WebSearchCallBlock>(b)) {
            losses.push_back(make_cc_loss("content[" + std::to_string(i) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC, "Responses web_search_call has no Chat Completions equivalent"));
        } else if (std::holds_alternative<ir::EncryptedContentBlock>(b)) {
            losses.push_back(make_cc_loss(
                "content[" + std::to_string(i) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                std::string(ir::ENCRYPTED_CONTENT_LOSS_DETAIL)));
        } else if (std::holds_alternative<ir::RedactedThinkingBlock>(b)) {
            losses.push_back(make_cc_loss(
                "content[" + std::to_string(i) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                "anthropic encrypted thinking replay state; the target face cannot preserve this block"));
        } else if (const auto* thinking = std::get_if<ir::ThinkingBlock>(&b)) {
            has_reasoning = true;
            reasoning += thinking->thinking;
            if (thinking->signature.has_value() && !thinking->signature->empty()) {
                losses.push_back(make_cc_loss(
                    "content[" + std::to_string(i) + "].signature", "signature",
                    ir::LOSS_UNMAPPED_FIELD,
                    "Chat Completions reasoning_content has no signature field; the opaque signature is dropped"));
            }
            append_losses(losses, ir::thinking_kind_omissions(path + ".kind", thinking->kind));
        } else if (const auto* tu = std::get_if<ir::ToolUseBlock>(&b)) {
            json::Value tcw = json::Value::object();
            tcw.set("id", json::Value::string(tu->id));
            tcw.set("type", json::Value::string("function"));
            json::Value fn = json::Value::object();
            fn.set("name", json::Value::string(tu->name));
            fn.set("arguments", json::Value::string(tu->input));
            tcw.set("function", std::move(fn));
            if (tu->signature && !tu->signature->empty()) {
                if (opts.gemini_compat_output) {
                    json::Value g = json::Value::object();
                    g.set("thought_signature", json::Value::string(*tu->signature));
                    json::Value ec = json::Value::object();
                    ec.set("google", std::move(g));
                    tcw.set("extra_content", std::move(ec));
                } else {
                    losses.push_back(make_cc_loss(
                        "content[" + std::to_string(i) + "].signature", "signature",
                        ir::LOSS_UNMAPPED_FIELD,
                        "Chat Completions carries no signature field on text content parts; enable gemini_compat_output to render extra_content (N-CC-18)"));
                }
            }
            tc_arr.push_back(std::move(tcw));
        } else if (const auto* ctu = std::get_if<ir::CustomToolUseBlock>(&b)) {
            json::Value tcw = json::Value::object();
            tcw.set("id", json::Value::string(ctu->id));
            tcw.set("type", json::Value::string("custom"));
            json::Value cu = json::Value::object();
            cu.set("name", json::Value::string(ctu->name));
            cu.set("input", json::Value::string(ctu->input));
            tcw.set("custom", std::move(cu));
            tc_arr.push_back(std::move(tcw));
        } else if (std::holds_alternative<ir::ApplyPatchToolUseBlock>(b)) {
            losses.push_back(make_cc_loss("content[" + std::to_string(i) + "]", "content",
                ir::LOSS_UNSUPPORTED_SEMANTIC, "IR apply_patch_tool_use block cannot be rendered in a Chat Completions assistant message"));
        } else if (std::holds_alternative<ir::ApplyPatchToolResultBlock>(b)) {
            losses.push_back(make_cc_loss("content[" + std::to_string(i) + "]", "content",
                ir::LOSS_UNSUPPORTED_SEMANTIC, "IR apply_patch_tool_result block cannot be rendered in a Chat Completions assistant message"));
        } else if (std::holds_alternative<ir::CompactionItemBlock>(b)) {
            losses.push_back(make_cc_loss("content[" + std::to_string(i) + "]", "type",
                ir::LOSS_UNSUPPORTED_SEMANTIC, std::string(ir::COMPACTION_ITEM_LOSS_DETAIL)));
        } else if (std::holds_alternative<ir::ServerToolUseBlock>(b) || std::holds_alternative<ir::WebSearchToolResultBlock>(b)) {
            losses.push_back(make_cc_loss("content[" + std::to_string(i) + "]", "type",
                ir::LOSS_UNSUPPORTED_SEMANTIC, std::string(ir::WEB_SEARCH_HISTORY_LOSS_DETAIL)));
        } else {
            losses.push_back(make_cc_loss(
                "content[" + std::to_string(i) + "]", "content", ir::LOSS_UNSUPPORTED_SEMANTIC,
                "IR block cannot be rendered in a Chat Completions assistant response"));
        }
    }
    if (refusal_text.has_value()) {
        msg.set("refusal", json::Value::string(*refusal_text));
        if (text.empty()) {
            msg.set("content", json::Value::null());
        } else {
            msg.set("content", json::Value::string(std::move(text)));
        }
    } else {
        msg.set("content", json::Value::string(std::move(text)));
    }
    if (has_reasoning) {
        msg.set("reasoning_content", json::Value::string(std::move(reasoning)));
    }
    if (!citations.empty()) {
        msg.set("annotations", cc_web_citation_annotations(resp.content, citations));
    }
    const bool has_tool_calls = !tc_arr.as_array().empty();
    if (has_tool_calls) {
        msg.set("tool_calls", std::move(tc_arr));
    }

    std::string effective_reason = resp.stop_reason;
    if (effective_reason == ir::STOP_TOOL_USE && !has_tool_calls) {
        effective_reason = std::string(ir::STOP_END_TURN);
        losses.push_back(make_cc_loss("stop_reason", "stop_reason", ir::LOSS_DEGRADED,
            "tool_use was downgraded to end_turn because no supported function call remains"));
    }
    OXA_ASSIGN_OR_RETURN(auto fr_res, encode_finish_reason(effective_reason));
    if (fr_res.second.has_value()) losses.push_back(std::move(*fr_res.second));

    json::Value choice = json::Value::object();
    choice.set("index", json::Value::integer(0));
    choice.set("message", std::move(msg));
    choice.set("finish_reason", json::Value::string(fr_res.first));

    json::Value choices = json::Value::array();
    choices.push_back(std::move(choice));
    out.set("choices", std::move(choices));

    OXA_ASSIGN_OR_RETURN(json::Value usage, encode_usage_wire(resp.usage));
    append_losses(losses, ir::cache_write_details_omissions(resp.usage));
    out.set("usage", std::move(usage));
    if (resp.resumption.has_value()) {
        losses.push_back(make_cc_loss(
            "stop_details.resumption", "resumption", ir::LOSS_UNSUPPORTED_SEMANTIC,
            std::string(ir::RESUMPTION_LOSS_DETAIL)));
    }

    return Conversion<json::Value>{std::move(out), std::move(losses)};
}

StatusOr<Conversion<json::Value>> encode_response(const ir::Response& resp,
                                                  const Options& opts) {
    return encode_response_internal(resp, {}, opts);
}

StatusOr<Conversion<json::Value>> encode_response_with_citations(
    const ir::Response& resp, const std::vector<ir::WebCitation>& citations,
    const Options& opts) {
    OXA_RETURN_IF_ERROR(ir::validate_web_citations(resp.content, citations));
    return encode_response_internal(resp, citations, opts);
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
            return invalid_argument(
                "chatcompletions: requires_action terminal has no tool call block");
        }
        if (!calls.function_like) return refuse();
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

// ---- StreamDecoder --------------------------------------------------------

StreamDecoder::StreamDecoder(Options opts) : opts_(std::move(opts)) {
    if (opts_.signatures.bindings.has_value() && opts_.signatures.expected_origin.has_value() &&
        ir::is_signature_origin(*opts_.signatures.expected_origin)) {
        collector_.emplace(*opts_.signatures.expected_origin);
    }
}

std::vector<ir::SignatureBinding> StreamDecoder::signature_bindings() const {
    if (!collector_.has_value()) return {};
    return collector_->bindings();
}

StreamDecoder::FeedSnapshot StreamDecoder::take_feed_snapshot(const json::Value& event) {
    feed_saved_tools_.clear();
    FeedSnapshot snap;
    snap.losses_size = losses_.size();
    snap.started = started_;
    snap.thinking_open = thinking_open_;
    snap.thinking_index = thinking_index_;
    snap.capture_identity = !started_;
    if (snap.capture_identity) {
        snap.role = role_;
        snap.id = id_;
        snap.model = model_;
    }
    snap.text_index = text_index_;
    snap.text_open = text_open_;
    snap.finish_reason = finish_reason_;
    snap.finish_seen = finish_seen_;
    const auto* usage = event.find("usage");
    snap.capture_usage = usage && usage->is_object();
    if (snap.capture_usage) snap.usage = usage_;
    snap.resolution_queue_size = resolution_queue_.size();
    snap.staged_extensions = staged_extensions_;
    snap.dropped_paths = dropped_paths_;
    snap.tools_size = tools_.size();
    snap.next_block_index = next_block_index_;
    return snap;
}

void StreamDecoder::restore_feed(const FeedSnapshot& snap) {
    losses_.resize(snap.losses_size);
    started_ = snap.started;
    if (snap.capture_identity) {
        role_ = snap.role;
        id_ = snap.id;
        model_ = snap.model;
    }
    thinking_open_ = snap.thinking_open;
    thinking_index_ = snap.thinking_index;
    text_index_ = snap.text_index;
    text_open_ = snap.text_open;
    finish_reason_ = snap.finish_reason;
    finish_seen_ = snap.finish_seen;
    if (snap.capture_usage) usage_ = snap.usage;
    resolution_queue_.resize(snap.resolution_queue_size);
    staged_extensions_ = snap.staged_extensions;
    dropped_paths_ = snap.dropped_paths;
    while (tools_.size() > snap.tools_size) {
        tools_.erase(std::prev(tools_.end()));
    }
    for (const auto& [idx, saved] : feed_saved_tools_) {
        auto it = tools_.find(idx);
        if (it != tools_.end()) it->second = saved;
    }
    feed_saved_tools_.clear();
    next_block_index_ = snap.next_block_index;
}

StreamDecoder::ToolAccum& StreamDecoder::touch_tool(std::int64_t idx) {
    auto it = tools_.find(idx);
    if (it == tools_.end()) {
        return tools_[idx];
    }
    if (feed_saved_tools_.find(idx) == feed_saved_tools_.end()) {
        feed_saved_tools_.emplace(idx, it->second);
    }
    return it->second;
}

static ir::Loss tool_extension_loss(std::string_view path) {
    return make_cc_loss(std::string(path), "extra_content", ir::LOSS_UNMAPPED_FIELD,
                        "unrecognized extra_content shape; only google.thought_signature is modeled");
}

void StreamDecoder::rebuild_visible() const {
    std::vector<ir::Loss> next;
    next.reserve(losses_.size());
    for (std::size_t i = 0; i < losses_.size(); ++i) {
        if (i >= hidden_.size() || !hidden_[i]) next.push_back(losses_[i]);
    }
    visible_losses_ = std::move(next);
    visible_valid_ = true;
}

void StreamDecoder::push_fresh(std::size_t index, const ir::Loss& loss) {
    if (fresh_seen_.insert(index).second) fresh_.emplace_back(index, loss);
}

std::vector<ir::Loss> StreamDecoder::losses_since() {
    std::vector<ir::Loss> out;
    if (visible_mutex_) {
        std::lock_guard<std::mutex> lock(*visible_mutex_);
        std::stable_sort(fresh_.begin(), fresh_.end(),
                         [](const auto& a, const auto& b) { return a.first < b.first; });
        out.reserve(fresh_.size());
        for (auto& entry : fresh_) out.push_back(std::move(entry.second));
        fresh_.clear();
    }
    return out;
}

const std::vector<ir::Loss>& StreamDecoder::losses() const noexcept {
    // A moved-from decoder has no mutex; its moved-from vector is still a
    // valid empty view. Copies share the mutex but keep their own vector.
    if (visible_mutex_) {
        std::lock_guard<std::mutex> lock(*visible_mutex_);
        if (!visible_valid_) rebuild_visible();
        fresh_.clear();
    } else if (!visible_valid_) {
        rebuild_visible();
        fresh_.clear();
    }
    return visible_losses_;
}

void StreamDecoder::finish_tool_extensions(std::size_t before) {
    if (hidden_.size() > losses_.size()) hidden_.resize(losses_.size());
    if (hidden_.size() < losses_.size()) hidden_.resize(losses_.size(), false);
    if (!staged_extensions_.empty()) {
        auto staged = std::move(staged_extensions_);
        staged_extensions_.clear();
        std::vector<std::pair<std::int64_t, ToolExtensionOccurrence>> occurrences;
        std::size_t index = before;
        while (index < losses_.size()) {
            auto& item = losses_[index];
            auto marker = item.field.empty() ? staged.find(item.path) : staged.end();
            if (marker == staged.end()) {
                ++index;
                continue;
            }
            std::vector<std::size_t> children;
            const std::string google_path = item.path + ".google";
            for (std::size_t child = index + 1; child < losses_.size(); ++child) {
                const auto suffix = "." + losses_[child].field;
                auto parent = std::string_view(losses_[child].path);
                if (parent.ends_with(suffix)) parent.remove_suffix(suffix.size());
                if (parent != item.path && parent != google_path) break;
                children.push_back(child);
            }
            // Withhold the marker and its children until the slot binds.
            hidden_[index] = true;
            for (const auto child : children) hidden_[child] = true;
            auto path = std::string_view(item.path);
            path.remove_suffix(std::string_view(".extra_content").size());
            occurrences.emplace_back(marker->second, ToolExtensionOccurrence{
                index, children, tool_extension_loss(path)});
            index += 1 + children.size();
        }
        for (auto& [slot, occurrence] : occurrences) {
            tools_.at(slot).extensions.push_back(std::move(occurrence));
        }
    }

    // Native extension losses for an earlier entry of a slot dropped later in
    // this chunk are absorbed with the unit (spec/20 N-S-10).
    if (!dropped_paths_.empty()) {
        for (std::size_t index = before; index < losses_.size(); ++index) {
            const auto& item = losses_[index];
            if (item.field == "extra_content" &&
                std::find(dropped_paths_.begin(), dropped_paths_.end(), item.path) != dropped_paths_.end()) {
                hidden_[index] = true;
            }
        }
        dropped_paths_.clear();
    }

    bool cross_visible = false;
    for (const auto slot_index : resolution_queue_) {
        auto& slot = tools_.at(slot_index);
        slot.dirty = false;
        auto extensions = std::move(slot.extensions);
        slot.extensions.clear();
        if (slot.skipped) {
            for (const auto& occurrence : extensions) {
                hidden_[occurrence.marker] = true;
                for (const auto child : occurrence.children) hidden_[child] = true;
            }
            continue;
        }
        const bool custom = slot.tool_type == "custom";
        for (auto& occurrence : extensions) {
            if (custom) {
                const ir::Loss parent = occurrence.parent;
                losses_[occurrence.marker] = std::move(occurrence.parent);
                hidden_[occurrence.marker] = false;
                push_fresh(occurrence.marker, parent);
                if (occurrence.marker < before) cross_visible = true;
                for (const auto child : occurrence.children) hidden_[child] = true;
            } else {
                for (const auto child : occurrence.children) {
                    hidden_[child] = false;
                    push_fresh(child, losses_[child]);
                    if (child < before) cross_visible = true;
                }
            }
        }
    }
    resolution_queue_.clear();
    for (std::size_t i = before; i < losses_.size(); ++i) {
        if (i >= hidden_.size() || !hidden_[i]) push_fresh(i, losses_[i]);
    }
    if (cross_visible) {
        // Invalidate; the next read rebuilds once, so binding n deferred units
        // stays linear even if losses were read early.
        visible_valid_ = false;
        return;
    }
    if (!visible_valid_) return;
    for (std::size_t i = before; i < losses_.size(); ++i) {
        if (i >= hidden_.size() || !hidden_[i]) visible_losses_.push_back(losses_[i]);
    }
}

StatusOr<std::vector<ir::Event>> StreamDecoder::feed(const json::Value& event) {
    const auto before = losses_.size();
    const FeedSnapshot snap = take_feed_snapshot(event);
    auto result = feed_unchecked(event);
    if (!result.ok()) {
        restore_feed(snap);
        return result;
    }
    std::vector<ir::Loss> produced(losses_.begin() + before, losses_.end());
    // Tool-call slots reported as unsupported are absorbed for the rest of
    // this chunk (spec/20 N-S-10).
    std::vector<std::string> absorbed;
    std::map<std::string, std::string_view> shape_overrides;
    if (const auto* choices = event.find("choices"); choices && choices->is_array() && !choices->as_array().empty()) {
        const auto* delta = choices->as_array().front().find("delta");
        if (const auto* tc_arr = delta ? delta->find("tool_calls") : nullptr;
            tc_arr && tc_arr->is_array()) {
            std::int64_t position = 0;
            for (const auto& tc : tc_arr->as_array()) {
                const std::int64_t slot = position++;
                const auto* iv = tc.find("index");
                if (!iv || !iv->is_int()) continue;
                auto it = tools_.find(iv->as_int());
                if (it == tools_.end()) continue;
                const auto path = "choices[0].delta.tool_calls[" + std::to_string(slot) + "]";
                const auto& record = it->second;
                if (record.skipped) {
                    absorbed.push_back(path);
                } else if (!record.tool_type.empty()) {
                    shape_overrides.emplace(path, record.tool_type == "custom" ? "custom_tool_delta" : "function_tool_delta");
                }
            }
        }
    }
    produced = detail::audit_wire(event, "event", wire_profile(), std::move(produced), absorbed, shape_overrides);
    losses_.resize(before);
    losses_.insert(losses_.end(), produced.begin(), produced.end());
    finish_tool_extensions(before);
    feed_saved_tools_.clear();
    if (collector_.has_value()) collector_->observe(*result);
    return result;
}

StatusOr<std::vector<ir::Event>> StreamDecoder::feed(std::string_view wire_json) {
    OXA_ASSIGN_OR_RETURN(json::Value event, json::parse(wire_json));
    return feed(event);
}

StatusOr<std::vector<ir::Event>> StreamDecoder::feed_unchecked(const json::Value& chunk) {
    if (flushed_) return invalid_argument("chatcompletions: chunk fed after stream flush");
    if (!chunk.is_object()) return invalid_argument("chatcompletions: chunk must be an object");

    if (const auto* u = chunk.find("usage"); u && u->is_object()) {
        ir::Usage us;
        if (const auto* pt = u->find("prompt_tokens"); pt && pt->is_int()) us.input_tokens = pt->as_int();
        if (const auto* ct = u->find("completion_tokens"); ct && ct->is_int()) us.output_tokens = ct->as_int();
        OXA_ASSIGN_OR_RETURN(us.input_tokens_details,
                             decode_prompt_details(u->find("prompt_tokens_details")));
        if (const auto* details = u->find("completion_tokens_details"); details && details->is_object()) {
            if (const auto* reasoning = details->find("reasoning_tokens"); reasoning && reasoning->is_int()) {
                us.output_tokens_details = ir::OutputTokensDetails{reasoning->as_int()};
            }
        }
        OXA_RETURN_IF_ERROR(ir::validate_usage(us));
        usage_ = std::move(us);
    }

    const auto* choices = chunk.find("choices");
    if (!choices || !choices->is_array() || choices->as_array().empty()) {
        return std::vector<ir::Event>{};
    }

    const auto& choice = choices->as_array()[0];
    const auto* delta = choice.find("delta");
    if (!delta || !delta->is_object()) return std::vector<ir::Event>{};

    const auto* role_val = delta->find("role");
    // delta.role is envelope metadata (spec/20 §3): the opening chunk
    // establishes the stream role; a later identical role is tolerated, while
    // any other non-empty role after start is a genuine conflict.
    if (!started_) {
        role_ = (role_val && role_val->is_string()) ? std::string(role_val->as_string()) : std::string();
    } else if (role_val && role_val->is_string() && !role_val->as_string().empty() &&
               std::string(role_val->as_string()) != role_) {
        if (finish_seen_) {
            return invalid_argument("chatcompletions: chunk stream restarted after finish_reason");
        }
        return invalid_argument("chatcompletions: chunk stream already started");
    }

    std::vector<ir::Event> events;
    if (!started_) {
        started_ = true;
        if (const auto* id_val = chunk.find("id"); id_val && id_val->is_string()) id_ = id_val->as_string();
        if (const auto* m_val = chunk.find("model"); m_val && m_val->is_string()) {
            model_ = opts_.model_map.map(m_val->as_string());
        }
        events.push_back(ir::MessageStart{id_, model_});
    }

    // Process tool calls in delta
    if (const auto* tc_arr = delta->find("tool_calls"); tc_arr && tc_arr->is_array()) {
        std::int64_t position = 0;
        for (const auto& tc : tc_arr->as_array()) {
            const std::int64_t slot = position++;
            const auto* iv = tc.find("index");
            if (!iv || !iv->is_int() || iv->as_int() < 0) {
                return invalid_argument("chatcompletions: tool_calls index must be a non-negative integer");
            }
            const auto idx = iv->as_int();
            if (idx > static_cast<std::int64_t>(tools_.size())) {
                return invalid_argument("chatcompletions: tool_calls index is not the next consecutive native index");
            }
            auto& record = touch_tool(idx);
            const bool wasBound = !record.tool_type.empty();
            const bool wasSkipped = record.skipped;
            record.index = idx;
            // An empty id never establishes an identity (spec/20 N-S-10).
            if (const auto* idv = tc.find("id"); idv && !idv->is_string() && !idv->is_null()) {
                return invalid_argument("chatcompletions: tool_calls[" + std::to_string(idx) + "] id must be a string");
            }
            if (const auto* idv = tc.find("id"); idv && idv->is_string() && !idv->as_string().empty()) {
                if (record.id_seen && record.id != idv->as_string()) {
                    return invalid_argument("chatcompletions: tool_calls[" + std::to_string(idx) + "] has conflicting IDs \"" + record.id + "\" and \"" + idv->as_string() + "\"");
                }
                record.id = idv->as_string();
                record.id_seen = true;
            }
            const auto* tv = tc.find("type");
            std::string t_type;
            if (tv && tv->is_string()) t_type = tv->as_string();
            if (tv && !tv->is_string()) {
                // A non-string type binds no variant and is one unsupported
                // unit (spec/20 N-S-10).
                if (!record.skipped) {
                    losses_.push_back(make_cc_loss(
                        "choices[0].delta.tool_calls[" + std::to_string(slot) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "Chat Completions streamed tool type must be a string"));
                    record.skipped = true;
                }
            } else if (tv && t_type != "function" && t_type != "custom" && !record.skipped) {
                losses_.push_back(make_cc_loss(
                    "choices[0].delta.tool_calls[" + std::to_string(slot) + "]",
                    "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                    "Chat Completions streamed tool type \"" + t_type + "\" has no IR equivalent"));
                record.skipped = true;
            }
            if ((record.skipped && !wasSkipped) || (!wasBound && !record.tool_type.empty())) {
                if (!record.dirty) {
                    record.dirty = true;
                    resolution_queue_.push_back(idx);
                }
            }
            if (record.skipped) continue;
            const auto* cu = tc.find("custom");
            const bool custom_object = cu && cu->is_object();
            // A string type binds the variant; an omitted type leaves a bound
            // slot alone and infers the variant only for an unbound slot
            // (spec/20 N-S-10).
            if (!t_type.empty()) {
                if (!record.tool_type.empty() && record.tool_type != t_type) {
                    return invalid_argument("chatcompletions: tool_calls[" + std::to_string(idx) + "] has conflicting tool types");
                }
                record.tool_type = t_type;
            } else if (record.tool_type.empty()) {
                if (custom_object) {
                    record.tool_type = "custom";
                } else if (const auto* fn = tc.find("function"); fn && fn->is_object()) {
                    record.tool_type = "function";
                }
            }
            if (!wasBound && !record.tool_type.empty() && !record.dirty) {
                record.dirty = true;
                resolution_queue_.push_back(idx);
            }
            auto append_fragment = [&](const json::Value& value) {
                const std::string& fragment = value.as_string();
                const std::size_t offset = record.arguments.size();
                record.arguments.append(fragment);
                record.fragment_ranges.emplace_back(offset, fragment.size());
            };
            if (record.tool_type == "custom" && custom_object) {
                if (const auto* nv = cu->find("name"); nv && nv->is_string()) record.name += nv->as_string();
                if (const auto* iv = cu->find("input"); iv && iv->is_string()) append_fragment(*iv);
            }
            if (record.tool_type != "custom") {
                if (const auto* fn = tc.find("function"); fn && fn->is_object()) {
                    if (const auto* nv = fn->find("name"); nv && nv->is_string()) record.name += nv->as_string();
                    if (const auto* av = fn->find("arguments"); av && av->is_string()) append_fragment(*av);
                }
            }
            if (const auto* ec = tc.find("extra_content"); ec != nullptr) {
                auto [signature, invalid] = classify_extra_content(ec);
                const auto path = "choices[0].delta.tool_calls[" + std::to_string(slot) + "]";
                if (invalid || record.tool_type == "custom") {
                    losses_.push_back(tool_extension_loss(path));
                } else {
                    if (record.tool_type.empty()) {
                        // Keep the wire position while the audit visits the extension.
                        const auto marker = path + ".extra_content";
                        staged_extensions_.emplace(marker, idx);
                        losses_.push_back(make_cc_loss(marker, "", ir::LOSS_UNMAPPED_FIELD, ""));
                    }
                    if (signature) record.signature = *signature;
                }
            }
        }
        // A slot dropped later in the same chunk absorbs losses recorded for
        // its earlier entries (spec/20 N-S-10).
        dropped_paths_.clear();
        position = 0;
        for (const auto& tc : tc_arr->as_array()) {
            const std::int64_t path_slot = position++;
            const auto* index_value = tc.find("index");
            if (!index_value || !index_value->is_int()) continue;
            auto record_it = tools_.find(index_value->as_int());
            if (record_it != tools_.end() && record_it->second.skipped) {
                dropped_paths_.push_back(
                    "choices[0].delta.tool_calls[" + std::to_string(path_slot) + "]");
            }
        }
    }

    if (const auto* reasoning = delta->find("reasoning_content"); reasoning && reasoning->is_string()) {
        if (text_open_) {
            events.push_back(ir::ContentBlockStop{text_index_});
            text_open_ = false;
        }
        if (!thinking_open_) {
            thinking_open_ = true;
            thinking_index_ = next_block_index_++;
            events.push_back(ir::ContentBlockStart{
                thinking_index_, ir::ThinkingBlock{"", std::nullopt}});
        }
        events.push_back(ir::ContentBlockDelta{
            thinking_index_, ir::ThinkingDelta{reasoning->as_string()}});
    }

    if (const auto* cv = delta->find("content"); cv && cv->is_string()) {
        std::string txt = cv->as_string();
        if (thinking_open_) {
            events.push_back(ir::ContentBlockStop{thinking_index_});
            thinking_open_ = false;
        }
        if (!text_open_) {
            text_open_ = true;
            text_index_ = next_block_index_++;
            events.push_back(ir::ContentBlockStart{text_index_, ir::TextBlock{""}});
        }
        events.push_back(ir::ContentBlockDelta{text_index_, ir::TextDelta{std::move(txt)}});
    }

    if (const auto* frv = choice.find("finish_reason"); frv && frv->is_string()) {
        if (finish_seen_) {
            return invalid_argument("chatcompletions: duplicate finish_reason");
        }
        finish_seen_ = true;
        finish_reason_ = frv->as_string();
        // Record the unknown-stop loss with this chunk so the audit can order
        // it against the chunk's other members (spec/02 §4). The terminal IR
        // events are still emitted by flush.
        auto [vendor_stop, fr_loss] = decode_finish_reason(finish_reason_);
        (void)vendor_stop;
        if (fr_loss.has_value()) losses_.push_back(std::move(*fr_loss));
    }

    return events;
}

StatusOr<std::vector<ir::Event>> StreamDecoder::flush() {
    if (flushed_) return invalid_argument("chatcompletions: stream flushed twice");
    if (!finish_seen_) return invalid_argument("chatcompletions: stream ended without finish_reason");
    flushed_ = true;

    std::vector<ir::Event> events;
    if (thinking_open_) {
        events.push_back(ir::ContentBlockStop{thinking_index_});
        thinking_open_ = false;
    }
    if (text_open_) {
        events.push_back(ir::ContentBlockStop{text_index_});
        text_open_ = false;
    }

    for (auto& [_, call] : tools_) {
        if (call.skipped) continue;
        if (call.id.empty() || call.name.empty()) {
            return invalid_argument("chatcompletions: tool_calls[" + std::to_string(call.index) + "] is missing final id or name");
        }
        std::int64_t idx = next_block_index_++;
        if (call.tool_type == "custom") {
            events.push_back(ir::ContentBlockStart{
                idx, ir::CustomToolUseBlock{call.id, call.name, call.arguments}});
            for (const auto& [offset, length] : call.fragment_ranges) {
                events.push_back(ir::ContentBlockDelta{
                    idx, ir::CustomToolInputDelta{call.arguments.substr(offset, length)}});
            }
            events.push_back(ir::ContentBlockStop{idx});
        } else {
            ir::ToolUseBlock tub{call.id, call.name, call.arguments};
            tub.signature = call.signature;
            events.push_back(ir::ContentBlockStart{idx, std::move(tub)});
            for (const auto& [offset, length] : call.fragment_ranges) {
                events.push_back(ir::ContentBlockDelta{
                    idx, ir::InputJsonDelta{call.arguments.substr(offset, length)}});
            }
            events.push_back(ir::ContentBlockStop{idx});
        }
    }

    auto [stop_reason, fr_loss] = decode_finish_reason(finish_reason_);
    // The loss was recorded when finish_reason arrived (see feed_unchecked);
    // flush only turns the stored reason into IR events.
    (void)fr_loss;

    ir::Usage us = usage_.value_or(ir::Usage{0, 0});
    events.push_back(ir::MessageDelta{stop_reason, std::nullopt, us});
    events.push_back(ir::MessageDone{});
    if (collector_.has_value()) collector_->observe(events);

    return events;
}

// ---- StreamEncoder --------------------------------------------------------

StreamEncoder::StreamEncoder(Options opts) : opts_(std::move(opts)) {}

StatusOr<Conversion<std::vector<json::Value>>> StreamEncoder::apply(const ir::Event& event) {
    if (done_ || (finished_ && !std::holds_alternative<ir::MessageDone>(event))) {
        return invalid_argument("chatcompletions: event applied after stream termination");
    }

    std::vector<json::Value> chunks;
    std::vector<ir::Loss> losses;

    auto make_base_chunk = [&](json::Value delta, const std::string& finish_reason = "",
                               std::optional<json::Value> usage = std::nullopt) -> json::Value {
        json::Value chunk = json::Value::object();
        chunk.set("id", json::Value::string(id_));
        chunk.set("object", json::Value::string("chat.completion.chunk"));
        chunk.set("created", json::Value::integer(0));
        chunk.set("model", json::Value::string(model_));
        json::Value choices = json::Value::array();
        json::Value ch = json::Value::object();
        ch.set("index", json::Value::integer(0));
        ch.set("delta", std::move(delta));
        if (!finish_reason.empty()) {
            ch.set("finish_reason", json::Value::string(finish_reason));
        } else {
            ch.set("finish_reason", json::Value::null());
        }
        choices.push_back(std::move(ch));
        chunk.set("choices", std::move(choices));
        if (usage.has_value()) {
            chunk.set("usage", std::move(*usage));
        }
        return chunk;
    };

    std::size_t ordinal = event_ordinal_++;

    if (const auto* ms = std::get_if<ir::MessageStart>(&event)) {
        if (started_) return invalid_argument("chatcompletions: duplicate MessageStart");
        id_ = ms->id;
        model_ = opts_.model_map.map(ms->model);
        started_ = true;
        json::Value delta = json::Value::object();
        delta.set("role", json::Value::string("assistant"));
        chunks.push_back(make_base_chunk(std::move(delta)));
        return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
    }

    if (const auto* cbs = std::get_if<ir::ContentBlockStart>(&event)) {
        if (!started_ || active_.has_value() || finished_) {
            return invalid_argument("chatcompletions: ContentBlockStart out of grammar order");
        }
        if (cbs->index != next_ir_index_) {
            return invalid_argument("chatcompletions: ContentBlockStart index " + std::to_string(cbs->index) +
                                    ", want " + std::to_string(next_ir_index_));
        }
        // Validate standard fields (spec 4.2.0) before committing the IR index,
        // so a rejected start leaves the stream position unchanged.
        OXA_RETURN_IF_ERROR(ir::validate_block_standard_fields(
            cbs->block, "events[" + std::to_string(ordinal) + "].block"));
        // Commit the IR index only after the block is accepted, so a rejected
        // structural start leaves the stream position unchanged.
        const auto accept = [this]() { ++next_ir_index_; };
        if (const auto* tb = std::get_if<ir::TextBlock>(&cbs->block)) {
            if (tool_seen_) {
                ordering_degrade_ = true;
            }
            ActiveBlock act;
            act.kind = ActiveBlock::Kind::Text;
            act.index = cbs->index;
            if (tb->signature && !tb->signature->empty()) {
                act.part_signature_reported = true;
                losses.push_back(make_cc_loss("events[" + std::to_string(ordinal) + "].block", "signature",
                                              ir::LOSS_UNMAPPED_FIELD,
                                              "Chat Completions carries no signature field on content parts or tool_calls"));
            }
            append_losses(losses, ir::phase_omissions(
                "events[" + std::to_string(ordinal) + "].block.phase", tb->phase));
            if (tb->citations.has_value() && !tb->citations->empty()) {
                act.citation_loss_seen = true;
                losses.push_back(make_cc_loss(
                    "events[" + std::to_string(ordinal) + "].block.citations",
                    "citations", ir::LOSS_UNSUPPORTED_SEMANTIC,
                    "anthropic text citations; the target face cannot preserve source locations and replay metadata"));
            }
            active_ = std::move(act);
            if (!tb->text.empty()) {
                json::Value delta = json::Value::object();
                delta.set("content", json::Value::string(tb->text));
                chunks.push_back(make_base_chunk(std::move(delta)));
            }
            accept();
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }
        if (std::holds_alternative<ir::RedactedThinkingBlock>(cbs->block) || std::holds_alternative<ir::EncryptedContentBlock>(cbs->block) || std::holds_alternative<ir::WebSearchCallBlock>(cbs->block)) {
            ActiveBlock act;
            act.kind = ActiveBlock::Kind::Redacted;
            act.index = cbs->index;
            active_ = std::move(act);
            std::string detail = "anthropic encrypted thinking replay state; the target face cannot preserve this block";
            if (std::holds_alternative<ir::WebSearchCallBlock>(cbs->block)) {
                detail = "Responses web_search_call has no Chat Completions equivalent";
            } else if (std::holds_alternative<ir::EncryptedContentBlock>(cbs->block)) {
                detail = std::string(ir::ENCRYPTED_CONTENT_LOSS_DETAIL);
            }
            losses.push_back(make_cc_loss("events[" + std::to_string(ordinal) + "].block", "type",
                ir::LOSS_UNSUPPORTED_SEMANTIC, std::string(detail)));
            accept();
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }
        if (const auto* thinking = std::get_if<ir::ThinkingBlock>(&cbs->block)) {
            ActiveBlock act;
            act.kind = ActiveBlock::Kind::Thinking;
            act.index = cbs->index;
            if (thinking->signature && !thinking->signature->empty()) {
                act.part_signature_reported = true;
                losses.push_back(make_cc_loss("events[" + std::to_string(ordinal) + "].block",
                                              "signature", ir::LOSS_UNMAPPED_FIELD,
                                              "Chat Completions carries no signature field on content parts or tool_calls"));
            }
            append_losses(losses, ir::thinking_kind_omissions(
                "events[" + std::to_string(ordinal) + "].block.kind", thinking->kind));
            active_ = std::move(act);
            if (!thinking->thinking.empty()) {
                json::Value delta = json::Value::object();
                delta.set("reasoning_content", json::Value::string(thinking->thinking));
                chunks.push_back(make_base_chunk(std::move(delta)));
            }
            accept();
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }
        if (const auto* tu = std::get_if<ir::ToolUseBlock>(&cbs->block)) {
            if (tu->id.empty() || tu->name.empty()) {
                return invalid_argument("chatcompletions: ToolUseBlock requires nonempty ID and name");
            }
            tool_seen_ = true;
            call_blocks_seen_ = true;
            ActiveBlock act;
            act.kind = ActiveBlock::Kind::Tool;
            act.index = cbs->index;
            act.tool_id = tu->id;
            act.tool_name = tu->name;
            act.tool_input = tu->input;
            act.native_index = next_native_tool_++;
            if (tu->signature && !tu->signature->empty()) {
                act.signature = tu->signature;
                if (!opts_.gemini_compat_output) {
                    act.signature_loss_emitted = true;
                    losses.push_back(make_cc_loss("events[" + std::to_string(ordinal) + "].block", "signature",
                                                  ir::LOSS_UNMAPPED_FIELD,
                                                  "Chat Completions carries no signature field on text content parts; enable gemini_compat_output to render extra_content (N-CC-18)"));
                }
            }
            active_ = std::move(act);
            accept();
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }
        if (const auto* custom = std::get_if<ir::CustomToolUseBlock>(&cbs->block)) {
            if (custom->id.empty() || custom->name.empty()) {
                return invalid_argument("chatcompletions: CustomToolUseBlock requires nonempty ID and name");
            }
            tool_seen_ = true;
            call_blocks_seen_ = true;
            ActiveBlock act;
            act.kind = ActiveBlock::Kind::CustomTool;
            act.index = cbs->index;
            act.tool_id = custom->id;
            act.tool_name = custom->name;
            act.tool_input = custom->input;
            act.native_index = next_native_tool_++;
            active_ = std::move(act);
            accept();
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }
        if (const auto* ap = std::get_if<ir::ApplyPatchToolUseBlock>(&cbs->block)) {
            (void)ap;
            call_blocks_seen_ = true;
            losses.push_back(make_cc_loss("events[" + std::to_string(ordinal) + "].block", "type",
                ir::LOSS_UNSUPPORTED_SEMANTIC, "apply_patch tools are not implemented by this profile"));
            ActiveBlock act; act.kind = ActiveBlock::Kind::SkippedAtomic; act.index = cbs->index;
            active_ = std::move(act);
            accept();
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }
        if (const auto* apr = std::get_if<ir::ApplyPatchToolResultBlock>(&cbs->block)) {
            (void)apr;
            losses.push_back(make_cc_loss("events[" + std::to_string(ordinal) + "].block", "type",
                ir::LOSS_UNSUPPORTED_SEMANTIC, "apply_patch tool results are not implemented by this profile"));
            ActiveBlock act; act.kind = ActiveBlock::Kind::SkippedAtomic; act.index = cbs->index;
            active_ = std::move(act);
            accept();
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }
        if (std::holds_alternative<ir::CompactionItemBlock>(cbs->block) ||
            std::holds_alternative<ir::ServerToolUseBlock>(cbs->block) ||
            std::holds_alternative<ir::WebSearchToolResultBlock>(cbs->block)) {
            std::string_view detail = std::holds_alternative<ir::CompactionItemBlock>(cbs->block)
                ? ir::COMPACTION_ITEM_LOSS_DETAIL
                : ir::WEB_SEARCH_HISTORY_LOSS_DETAIL;
            losses.push_back(make_cc_loss("events[" + std::to_string(ordinal) + "].block", "type",
                ir::LOSS_UNSUPPORTED_SEMANTIC, std::string(detail)));
            ActiveBlock act; act.kind = ActiveBlock::Kind::SkippedAtomic; act.index = cbs->index;
            active_ = std::move(act);
            accept();
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }
        return invalid_argument("chatcompletions: ContentBlockStart carries unsupported block");
    }

    if (const auto* cbd = std::get_if<ir::ContentBlockDelta>(&event)) {
        if (!active_.has_value() || cbd->index != active_->index) {
            return invalid_argument("chatcompletions: ContentBlockDelta out of grammar order");
        }
        if (active_->kind == ActiveBlock::Kind::Text || active_->kind == ActiveBlock::Kind::Tool ||
            active_->kind == ActiveBlock::Kind::Thinking) {
            if (std::holds_alternative<ir::SignatureDelta>(cbd->delta)) {
                if (active_->part_signature_delta_seen) {
                    return invalid_argument("chatcompletions: duplicate signature_delta");
                }
                active_->part_signature_delta_seen = true;
                if (active_->kind == ActiveBlock::Kind::Tool) {
                    const auto& sd = std::get<ir::SignatureDelta>(cbd->delta);
                    // A block-start signature is authoritative; a later delta is
                    // absorbed so the rendered signature never depends on chunking.
                    const bool has_start_signature = active_->signature && !active_->signature->empty();
                    if (!opts_.gemini_compat_output) {
                        if (!active_->signature_emitted && !has_start_signature && !sd.signature.empty()) {
                            active_->signature_emitted = true;
                            losses.push_back(make_cc_loss("events[" + std::to_string(ordinal) + "].delta", "signature",
                                                          ir::LOSS_UNMAPPED_FIELD,
                                                          "Chat Completions carries no signature field on text content parts; enable gemini_compat_output to render extra_content (N-CC-18)"));
                        }
                        return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
                    }
                    if (!has_start_signature && !sd.signature.empty()) {
                        if (!active_->tool_started) {
                            // No declaration emitted yet: attach to the first
                            // synthesized delta so extra_content never precedes it.
                            active_->signature = sd.signature;
                        } else if (!active_->signature_emitted) {
                            active_->signature_emitted = true;
                            json::Value delta = json::Value::object();
                            json::Value tcs = json::Value::array();
                            json::Value tc = json::Value::object();
                            tc.set("index", json::Value::integer(active_->native_index));
                            json::Value g = json::Value::object();
                            g.set("thought_signature", json::Value::string(sd.signature));
                            json::Value ec = json::Value::object();
                            ec.set("google", std::move(g));
                            tc.set("extra_content", std::move(ec));
                            tcs.push_back(std::move(tc));
                            delta.set("tool_calls", std::move(tcs));
                            pending_tools_.push_back(make_base_chunk(std::move(delta)));
                        }
                    }
                    return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
                }
                if (!active_->part_signature_reported) {
                    active_->part_signature_reported = true;
                    losses.push_back(make_cc_loss("events[" + std::to_string(ordinal) + "].delta", "signature",
                                                  ir::LOSS_UNMAPPED_FIELD,
                                                  "Chat Completions carries no signature field on content parts or tool_calls"));
                }
                return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
            }
            if (active_->part_signature_delta_seen) {
                return invalid_argument("chatcompletions: content delta after signature_delta");
            }
        }
        if (active_->kind == ActiveBlock::Kind::SkippedAtomic) {
            return invalid_argument("chatcompletions: atomic block does not accept deltas");
        }
        if (active_->kind == ActiveBlock::Kind::CustomTool) {
            const auto* ctd = std::get_if<ir::CustomToolInputDelta>(&cbd->delta);
            if (!ctd) return invalid_argument("chatcompletions: CustomToolUseBlock received non-custom delta");
            active_->fragments.push_back(ctd->text);

            json::Value tc_delta = json::Value::object();
            tc_delta.set("index", json::Value::integer(static_cast<std::int64_t>(active_->native_index)));
            json::Value cobj = json::Value::object();
            cobj.set("input", json::Value::string(ctd->text));
            if (!active_->tool_started) {
                active_->tool_started = true;
                tc_delta.set("id", json::Value::string(active_->tool_id));
                tc_delta.set("type", json::Value::string("custom"));
                cobj.set("name", json::Value::string(active_->tool_name));
            }
            tc_delta.set("custom", std::move(cobj));
            json::Value tcs = json::Value::array();
            tcs.push_back(std::move(tc_delta));
            json::Value delta = json::Value::object();
            delta.set("tool_calls", std::move(tcs));
            pending_tools_.push_back(make_base_chunk(std::move(delta)));
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }
        if (active_->kind == ActiveBlock::Kind::Redacted) {
            return invalid_argument("chatcompletions: RedactedThinkingBlock received unexpected delta");
        }
        if (active_->kind == ActiveBlock::Kind::Text) {
            if (const auto* td = std::get_if<ir::TextDelta>(&cbd->delta)) {
                json::Value delta = json::Value::object();
                delta.set("content", json::Value::string(td->text));
                chunks.push_back(make_base_chunk(std::move(delta)));
                return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
            }
            if (std::holds_alternative<ir::CitationDelta>(cbd->delta)) {
                if (!active_->citation_loss_seen) {
                    active_->citation_loss_seen = true;
                    losses.push_back(make_cc_loss(
                        "events[" + std::to_string(ordinal) + "].delta.citation",
                        "citations", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "anthropic text citations; the target face cannot preserve source locations and replay metadata"));
                }
                return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
            }
            return invalid_argument("chatcompletions: TextBlock received non-text delta");
        }
        if (active_->kind == ActiveBlock::Kind::Thinking) {
            if (const auto* td = std::get_if<ir::ThinkingDelta>(&cbd->delta)) {
                json::Value delta = json::Value::object();
                delta.set("reasoning_content", json::Value::string(td->text));
                chunks.push_back(make_base_chunk(std::move(delta)));
                return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
            }
            return invalid_argument("chatcompletions: ThinkingBlock received non-thinking delta");
        }
        if (active_->kind == ActiveBlock::Kind::Tool) {
            const auto* ij = std::get_if<ir::InputJsonDelta>(&cbd->delta);
            if (!ij) return invalid_argument("chatcompletions: ToolUseBlock received non-input-json delta");
            active_->fragments.push_back(ij->partial_json);
            json::Value delta = json::Value::object();
            json::Value tcs = json::Value::array();
            json::Value tc = json::Value::object();
            tc.set("index", json::Value::integer(active_->native_index));
            if (!active_->tool_started) {
                active_->tool_started = true;
                tc.set("id", json::Value::string(active_->tool_id));
                tc.set("type", json::Value::string("function"));
                json::Value fn = json::Value::object();
                fn.set("name", json::Value::string(active_->tool_name));
                fn.set("arguments", json::Value::string(ij->partial_json));
                tc.set("function", std::move(fn));
                if (opts_.gemini_compat_output && active_->signature && !active_->signature->empty() && !active_->signature_emitted) {
                    active_->signature_emitted = true;
                    json::Value g = json::Value::object();
                    g.set("thought_signature", json::Value::string(*active_->signature));
                    json::Value ec = json::Value::object();
                    ec.set("google", std::move(g));
                    tc.set("extra_content", std::move(ec));
                }
            } else {
                json::Value fn = json::Value::object();
                fn.set("arguments", json::Value::string(ij->partial_json));
                tc.set("function", std::move(fn));
            }
            tcs.push_back(std::move(tc));
            delta.set("tool_calls", std::move(tcs));
            pending_tools_.push_back(make_base_chunk(std::move(delta)));
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }
        return invalid_argument("chatcompletions: unknown active block kind");
    }

    if (const auto* cst = std::get_if<ir::ContentBlockStop>(&event)) {
        if (!active_.has_value() || cst->index != active_->index) {
            return invalid_argument("chatcompletions: ContentBlockStop out of grammar order");
        }
        if (active_->kind == ActiveBlock::Kind::SkippedCustom || active_->kind == ActiveBlock::Kind::SkippedAtomic ||
            active_->kind == ActiveBlock::Kind::Redacted) {
            active_.reset();
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }
        if (active_->kind == ActiveBlock::Kind::CustomTool) {
            if (active_->fragments.empty()) {
                active_->fragments.push_back(active_->tool_input);
                json::Value delta = json::Value::object();
                json::Value tcs = json::Value::array();
                json::Value tc = json::Value::object();
                tc.set("index", json::Value::integer(static_cast<std::int64_t>(active_->native_index)));
                tc.set("id", json::Value::string(active_->tool_id));
                tc.set("type", json::Value::string("custom"));
                json::Value cobj = json::Value::object();
                cobj.set("name", json::Value::string(active_->tool_name));
                cobj.set("input", json::Value::string(active_->tool_input));
                tc.set("custom", std::move(cobj));
                tcs.push_back(std::move(tc));
                delta.set("tool_calls", std::move(tcs));
                pending_tools_.push_back(make_base_chunk(std::move(delta)));
            } else {
                std::string joined;
                for (const auto& f : active_->fragments) joined += f;
                if (joined != active_->tool_input) {
                    return invalid_argument("chatcompletions: CustomToolUseBlock input does not equal concatenated fragments");
                }
            }
            active_.reset();
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }
        if (active_->kind == ActiveBlock::Kind::Tool) {
            if (active_->fragments.empty()) {
                active_->fragments.push_back(active_->tool_input);
                json::Value delta = json::Value::object();
                json::Value tcs = json::Value::array();
                json::Value tc = json::Value::object();
                tc.set("index", json::Value::integer(active_->native_index));
                tc.set("id", json::Value::string(active_->tool_id));
                tc.set("type", json::Value::string("function"));
                json::Value fn = json::Value::object();
                fn.set("name", json::Value::string(active_->tool_name));
                fn.set("arguments", json::Value::string(active_->tool_input));
                tc.set("function", std::move(fn));
                if (opts_.gemini_compat_output && active_->signature && !active_->signature->empty() && !active_->signature_emitted) {
                    active_->signature_emitted = true;
                    json::Value g = json::Value::object();
                    g.set("thought_signature", json::Value::string(*active_->signature));
                    json::Value ec = json::Value::object();
                    ec.set("google", std::move(g));
                    tc.set("extra_content", std::move(ec));
                }
                tcs.push_back(std::move(tc));
                delta.set("tool_calls", std::move(tcs));
                pending_tools_.push_back(make_base_chunk(std::move(delta)));
            } else {
                std::string joined;
                for (const auto& f : active_->fragments) joined += f;
                if (joined != active_->tool_input) {
                    return invalid_argument("chatcompletions: ToolUseBlock input does not equal concatenated InputJSONDelta fragments");
                }
            }
        }
        active_.reset();
        return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
    }

    if (const auto* md = std::get_if<ir::MessageDelta>(&event)) {
        auto result = [&]() -> StatusOr<Conversion<std::vector<json::Value>>> {
            if (!started_ || active_.has_value() || finished_) {
                return invalid_argument("chatcompletions: MessageDelta out of grammar order");
            }
            const ir::Terminal* companion = nullptr;
            if (opts_.terminal_facts && md->terminal.has_value()) {
                OXA_RETURN_IF_ERROR(ir::validate_usage(md->usage));
                OXA_RETURN_IF_ERROR(ir::validate_terminal(*md->terminal, md->stop_reason));
                companion = &*md->terminal;
                if (companion->category == ir::TERMINAL_REQUIRES_ACTION) {
                    if (!call_blocks_seen_) {
                        return invalid_argument(
                            "chatcompletions: requires_action terminal has no call block");
                    }
                    if (!tool_seen_) {
                        finished_ = true;
                        return Conversion<std::vector<json::Value>>{
                            {}, {ir::terminal_not_encodable_loss(*companion)}};
                    }
                } else if (companion->category != ir::TERMINAL_COMPLETED &&
                           companion->category != ir::TERMINAL_REFUSAL) {
                    finished_ = true;
                    return Conversion<std::vector<json::Value>>{
                        {}, {ir::terminal_not_encodable_loss(*companion)}};
                }
            }
            OXA_ASSIGN_OR_RETURN(json::Value usage_wire, encode_usage_wire(md->usage));
            std::string effective_reason = md->stop_reason;
            if (effective_reason == ir::STOP_TOOL_USE && !tool_seen_) {
                effective_reason = std::string(ir::STOP_END_TURN);
                losses.push_back(make_cc_loss("stop_reason", "stop_reason", ir::LOSS_DEGRADED,
                    "tool_use was downgraded to end_turn because no supported function call remains"));
            }
            OXA_ASSIGN_OR_RETURN(auto fr_res, encode_finish_reason(effective_reason));
            if (fr_res.second.has_value()) losses.push_back(std::move(*fr_res.second));
            if (md->resumption.has_value()) {
                losses.push_back(make_cc_loss(
                    "stop_details.resumption", "resumption", ir::LOSS_UNSUPPORTED_SEMANTIC,
                    std::string(ir::RESUMPTION_LOSS_DETAIL)));
            }
            OXA_RETURN_IF_ERROR(ir::validate_usage(md->usage));
            append_losses(losses, ir::cache_write_details_omissions(md->usage));
            if (ordering_degrade_) {
                losses.push_back(make_cc_loss(
                    "events", "ordering", ir::LOSS_DEGRADED,
                    "N-S-10: the text block after a tool block is normalized ahead of the tool calls; IR source order is not preserved"));
            }
            finished_ = true;
            chunks = std::move(pending_tools_);
            json::Value delta = json::Value::object();
            chunks.push_back(make_base_chunk(std::move(delta), fr_res.first,
                                             std::move(usage_wire)));
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }();
        if (!result.ok()) {
            event_ordinal_--;
            return result.status();
        }
        return result;
    }

    if (std::holds_alternative<ir::MessageDone>(event)) {
        if (!finished_) return invalid_argument("chatcompletions: MessageDone out of grammar order");
        done_ = true;
        return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
    }

    return invalid_argument("chatcompletions: unknown event");
}

}  // namespace oxa::openai::chatcompletions
