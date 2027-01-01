#include "oxa/openai/responses.hpp"
#include "../json_source.hpp"
#include "responses_audit.hpp"
#include "utf8.hpp"

#include <algorithm>
#include <charconv>
#include <cstdio>
#include <deque>
#include <limits>
#include <map>
#include <unordered_set>

namespace oxa::openai::responses {
namespace {

ir::Loss make_resp_loss(std::string path, std::string field, std::string_view reason,
                        std::string detail) {
    return ir::make_loss(std::move(path), std::move(field), reason, std::move(detail));
}

// One usage detail member under the protocol's spelling or the earlier one.
// A null member is absent; two non-null spellings are ambiguous; a non-object
// value is a structural error (spec/11 §4).
StatusOr<const json::Value*> usage_detail_member(const json::Value& usage,
                                                 std::string_view primary,
                                                 std::string_view legacy) {
    const auto* primary_value = usage.find(primary);
    const auto* legacy_value = usage.find(legacy);
    const bool primary_present = primary_value != nullptr && !primary_value->is_null();
    const bool legacy_present = legacy_value != nullptr && !legacy_value->is_null();
    if (primary_present && legacy_present) {
        return invalid_argument("responses: usage has both " + std::string(primary) + " and " +
                                std::string(legacy));
    }
    const auto* chosen = primary_present ? primary_value : legacy_value;
    if (chosen == nullptr || chosen->is_null()) return static_cast<const json::Value*>(nullptr);
    if (!chosen->is_object()) {
        return invalid_argument("responses: usage." + std::string(primary) + " must be an object");
    }
    return chosen;
}

// A token count inside a usage detail object. Missing is absent; any present
// value, null included, must be an integer (spec/11 §4).
// The usage member is absent, null, or an object; any other shape is a
// structural error (spec/11 §4).
Status validate_usage_object(const json::Value* usage, std::string_view path) {
    if (usage == nullptr || usage->is_null()) return ok_status();
    if (!usage->is_object()) {
        return invalid_argument(std::string(path) + " must be an object");
    }
    return ok_status();
}

// A required usage total: absent is the zero envelope default, present must be
// a non-negative integer (spec/01 §4.2).
StatusOr<std::int64_t> usage_total(const json::Value& usage, std::string_view name,
                                   std::string_view path) {
    const auto* value = usage.find(name);
    if (value == nullptr) return static_cast<std::int64_t>(0);
    if (!value->is_int() || value->as_int() < 0) {
        return invalid_argument(std::string(path) + " must be a non-negative integer");
    }
    return value->as_int();
}

// Opens the next phase run on a phase change and appends the item to the open
// run (spec/11 N-R-13; the Go port's appendPhaseRun).
template <typename T>
void append_phase_run(std::vector<std::pair<std::string, std::vector<T>>>& runs,
                      const std::string& phase, T item) {
    if (runs.empty() || runs.back().first != phase) {
        runs.emplace_back(phase, std::vector<T>{});
    }
    runs.back().second.push_back(std::move(item));
}

// Recomputes usage.total_tokens after ir::validate_usage accepted the usage; a
// total outside int64 is structural (spec/11 §5).
StatusOr<std::int64_t> derived_total_tokens(std::int64_t input_tokens,
                                            std::int64_t output_tokens) {
    if (input_tokens > std::numeric_limits<std::int64_t>::max() - output_tokens) {
        return invalid_argument("responses: derived total_tokens exceeds int64");
    }
    return input_tokens + output_tokens;
}

// A reasoning encrypted_content is string | null (spec/11 N-R-13): null is
// absent, and any other non-string is a structural error.
Status require_string_ciphertext(const json::Value* enc, const std::string& path) {
    if (enc == nullptr || enc->is_null()) return ok_status();
    if (!enc->is_string()) {
        return invalid_argument("responses: " + path + ".encrypted_content must be a string");
    }
    return ok_status();
}

StatusOr<std::int64_t> usage_count(const json::Value& details, std::string_view name,
                                   std::string_view path) {
    const auto* value = details.find(name);
    if (value == nullptr || !value->is_int()) {
        return invalid_argument(std::string(path) + " must be a non-negative integer");
    }
    if (value->as_int() < 0) {
        return invalid_argument(std::string(path) + " must be a non-negative integer");
    }
    return value->as_int();
}

StatusOr<std::optional<std::string>> decode_message_phase(
    const json::Value& item, const std::string& path, std::vector<ir::Loss>& losses) {
    const auto* phase = item.find("phase");
    if (phase == nullptr || phase->is_null()) return std::optional<std::string>{};
    if (!phase->is_string()) return invalid_argument("responses: " + path + ".phase must be a string");
    if (phase->as_string() == "commentary" || phase->as_string() == "final_answer") {
        return std::optional<std::string>{phase->as_string()};
    }
    losses.push_back(make_resp_loss(path + ".phase", "phase", ir::LOSS_UNMAPPED_VALUE,
                                   "unknown Responses message phase"));
    return std::optional<std::string>{};
}

void apply_message_phase(std::vector<ir::Block>& blocks, const std::optional<std::string>& phase,
                         const std::string& path, std::vector<ir::Loss>& losses) {
    if (!phase) return;
    bool applied = false;
    for (auto& block : blocks) {
        if (auto* text = std::get_if<ir::TextBlock>(&block)) {
            text->phase = phase;
            applied = true;
        } else if (auto* refusal = std::get_if<ir::RefusalBlock>(&block)) {
            refusal->phase = phase;
            applied = true;
        }
    }
    if (!applied) losses.push_back(make_resp_loss(path + ".phase", "phase", ir::LOSS_UNMAPPED_FIELD,
                                                   "Responses message phase has no text or refusal block carrier"));
}

StatusOr<std::vector<ir::Block>> decode_reasoning_content(
    const json::Value& item, const std::string& path, std::vector<ir::Loss>& losses) {
    std::vector<ir::Block> blocks;
    const auto* content = item.find("content");
    if (content == nullptr || content->is_null()) return blocks;
    if (!content->is_array()) return invalid_argument("responses: " + path + ".content must be an array");
    blocks.reserve(content->as_array().size());
    for (std::size_t i = 0; i < content->as_array().size(); ++i) {
        const auto& part = content->as_array()[i];
        if (!part.is_object()) return invalid_argument("responses: reasoning content part must be an object");
        const auto* type = part.find("type");
        const std::string kind = type && type->is_string() ? type->as_string() : "";
        if (kind != "reasoning_text") {
            losses.push_back(make_resp_loss(path + ".content[" + std::to_string(i) + "]", "type",
                                           ir::LOSS_UNSUPPORTED_SEMANTIC,
                                           "Responses reasoning content type has no IR equivalent"));
            continue;
        }
        const auto* text = part.find("text");
        if (text && !text->is_string()) return invalid_argument("responses: reasoning text must be a string");
        ir::ThinkingBlock block{text ? text->as_string() : ""};
        block.kind = "reasoning_text";
        blocks.push_back(std::move(block));
    }
    return blocks;
}

StatusOr<ir::InputTokensDetails> decode_input_details(const json::Value& wire) {
    OXA_ASSIGN_OR_RETURN(auto cached, usage_count(wire, "cached_tokens",
                                                  "responses: usage.input_tokens_details.cached_tokens"));
    ir::InputTokensDetails result{cached};
    if (const auto* write = wire.find("cache_write_tokens"); write && !write->is_null()) {
        OXA_ASSIGN_OR_RETURN(auto value, usage_count(wire, "cache_write_tokens",
                                                    "responses: usage.input_tokens_details.cache_write_tokens"));
        result.cache_write_tokens = value;
    }
    if (const auto* nested = wire.find("cache_write_tokens_details"); nested && !nested->is_null()) {
        if (!nested->is_object()) return invalid_argument("responses: cache_write_tokens_details must be an object");
        ir::CacheWriteTokensDetails breakdown;
        for (const auto& [key, target] : {
                 std::pair<std::string_view, std::optional<std::int64_t>*>("ttl_30m_tokens", &breakdown.ttl_30m_tokens),
                 {"ttl_12h_tokens", &breakdown.ttl_12h_tokens},
             }) {
            if (const auto* value = nested->find(key); value && !value->is_null()) {
                OXA_ASSIGN_OR_RETURN(auto count, usage_count(*nested, key, std::string("responses: usage.") + std::string(key)));
                *target = count;
            }
        }
        result.cache_write_tokens_details = std::move(breakdown);
    }
    return result;
}

json::Value encode_input_details(const ir::InputTokensDetails& input) {
    json::Value details = json::Value::object();
    details.set("cached_tokens", json::Value::integer(input.cached_tokens));
    if (input.cache_write_tokens) details.set("cache_write_tokens", json::Value::integer(*input.cache_write_tokens));
    if (input.cache_write_tokens_details) {
        const auto& breakdown = *input.cache_write_tokens_details;
        json::Value nested = json::Value::object();
        if (breakdown.ttl_30m_tokens) nested.set("ttl_30m_tokens", json::Value::integer(*breakdown.ttl_30m_tokens));
        if (breakdown.ttl_12h_tokens) nested.set("ttl_12h_tokens", json::Value::integer(*breakdown.ttl_12h_tokens));
        details.set("cache_write_tokens_details", std::move(nested));
    }
    return details;
}

void report_part_signature(std::vector<ir::Loss>& losses, const std::optional<std::string>& signature,
                           const std::string& path) {
    if (signature && !signature->empty()) {
        losses.push_back(make_resp_loss(path + ".signature", "signature", ir::LOSS_UNMAPPED_FIELD,
                                       "Responses carries no signature on message content parts or function_call items"));
    }
}

std::int64_t utf8_scalar_count(std::string_view text) {
    std::int64_t count = 0;
    for (const unsigned char byte : text) {
        if ((byte & 0xC0) != 0x80) ++count;
    }
    return count;
}

std::int64_t utf16_offset(std::string_view text, std::int64_t code_point_offset) {
    std::int64_t index = 0;
    std::int64_t units = 0;
    for (std::size_t i = 0; i < text.size();) {
        if (index == code_point_offset) return units;
        const unsigned char lead = static_cast<unsigned char>(text[i]);
        std::size_t length = lead < 0x80 ? 1 : (lead & 0xE0) == 0xC0 ? 2
                                          : (lead & 0xF0) == 0xE0 ? 3 : 4;
        if (i + length > text.size()) length = text.size() - i;
        units += length == 4 ? 2 : 1;
        i += length;
        ++index;
    }
    return units;
}

StatusOr<json::Value> web_citation_annotation(std::string_view text,
                                              const ir::WebCitation& citation) {
    OXA_RETURN_IF_ERROR(ir::validate_web_citation(citation));
    if (citation.end_index > utf8_scalar_count(text)) {
        return invalid_argument("responses: web citation range is out of bounds for block " +
                                std::to_string(citation.block_index));
    }
    json::Value annotation = json::Value::object();
    annotation.set("type", json::Value::string("url_citation"));
    annotation.set("url", json::Value::string(citation.url));
    annotation.set("title", json::Value::string(citation.title));
    annotation.set("start_index",
                   json::Value::integer(utf16_offset(text, citation.start_index)));
    annotation.set("end_index", json::Value::integer(utf16_offset(text, citation.end_index)));
    return annotation;
}

StatusOr<ir::Block> decode_web_search_item(const json::Value& item, const std::string& path, std::vector<ir::Loss>& losses) {
    const auto* id = item.find("id");
    const auto* status = item.find("status");
    const auto* action = item.find("action");
    if (!id || !id->is_string() || !status || !status->is_string() || !action)
        return invalid_argument(path + ": web_search_call requires id, status and action");
    ir::WebSearchCallBlock block{id->as_string(), status->as_string(), *action};
    for (const auto& [key, value] : item.as_object()) {
        if (key != "type" && key != "id" && key != "status" && key != "action") block.extra.set(key, value);
    }
    OXA_ASSIGN_OR_RETURN(auto extra, ir::inspect_web_search_call(block, path));
    losses.insert(losses.end(), extra.begin(), extra.end());
    return ir::Block(std::move(block));
}

StatusOr<json::Value> encode_web_search_item(const ir::WebSearchCallBlock& block, std::string_view path) {
    OXA_ASSIGN_OR_RETURN(auto ignored, ir::inspect_web_search_call(block, path));
    json::Value item = block.extra;
    item.set("type", json::Value::string("web_search_call"));
    item.set("id", json::Value::string(block.id));
    item.set("status", json::Value::string(block.status));
    item.set("action", block.action);
    return item;
}

StatusOr<std::optional<ir::ResponseFormat>> decode_text_format(
    const json::Value& value, std::vector<ir::Loss>& losses) {
    if (!value.is_object()) return invalid_argument("responses: text.format must be an object");
    const auto* type = value.find("type");
    if (type == nullptr || !type->is_string()) {
        return invalid_argument("responses: text.format requires string type");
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
        losses.push_back(make_resp_loss("text.format.type", "type", ir::LOSS_UNMAPPED_VALUE,
                                        "unknown text.format type \"" + kind + "\""));
        return std::optional<ir::ResponseFormat>{};
    }
    const auto* name = value.find("name");
    if (name == nullptr || !name->is_string() || name->as_string().empty()) {
        return invalid_argument("responses: text.format json_schema requires non-empty name");
    }
    const auto* schema = value.find("schema");
    if (schema == nullptr || !schema->is_object()) {
        return invalid_argument("responses: text.format json_schema requires schema object");
    }
    ir::ResponseFormat format;
    format.type = "json_schema";
    format.name = name->as_string();
    format.schema = *schema;
    if (const auto* description = value.find("description"); description != nullptr) {
        if (!description->is_string()) return invalid_argument("responses: text.format description must be a string");
        format.description = description->as_string();
    }
    if (const auto* strict = value.find("strict"); strict != nullptr) {
        if (!strict->is_bool()) return invalid_argument("responses: text.format strict must be a boolean");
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

std::optional<std::string> unescape_audio_mime(std::string_view media) {
    std::string decoded;
    decoded.reserve(media.size());
    for (std::size_t i = 0; i < media.size(); ++i) {
        if (media[i] != '%') {
            decoded.push_back(media[i]);
            continue;
        }
        if (media.size() - i < 3) return std::nullopt;
        unsigned int byte = 0;
        const auto end = media.data() + i + 3;
        const auto result = std::from_chars(media.data() + i + 1, end, byte, 16);
        if (result.ec != std::errc{} || result.ptr != end) return std::nullopt;
        decoded.push_back(static_cast<char>(byte));
        i += 2;
    }
    if (!is_valid_utf8(decoded)) return std::nullopt;
    return decoded;
}

std::string escape_mime_token(std::string_view value, std::string_view extra) {
    constexpr std::string_view hex = "0123456789ABCDEF";
    constexpr std::string_view unreserved = "-_.!~*'()";
    std::string encoded;
    encoded.reserve(value.size());
    for (const unsigned char byte : value) {
        if ((byte >= 'a' && byte <= 'z') || (byte >= 'A' && byte <= 'Z') ||
            (byte >= '0' && byte <= '9') ||
            unreserved.find(static_cast<char>(byte)) != unreserved.npos ||
            extra.find(static_cast<char>(byte)) != extra.npos) {
            encoded.push_back(static_cast<char>(byte));
        } else {
            encoded.push_back('%');
            encoded.push_back(hex[byte >> 4]);
            encoded.push_back(hex[byte & 15]);
        }
    }
    return encoded;
}

// Splits on semicolons outside quoted strings, so a semicolon inside a
// parameter value stays part of that value.
std::vector<std::string_view> split_mime_parameters(std::string_view mime) {
    std::vector<std::string_view> segments;
    std::size_t start = 0;
    bool in_quotes = false;
    bool escaped = false;
    for (std::size_t i = 0; i < mime.size(); ++i) {
        const char c = mime[i];
        if (in_quotes) {
            if (escaped) {
                escaped = false;
            } else if (c == '\\') {
                escaped = true;
            } else if (c == '"') {
                in_quotes = false;
            }
            continue;
        }
        if (c == '"') {
            in_quotes = true;
        } else if (c == ';') {
            segments.push_back(mime.substr(start, i - start));
            start = i + 1;
        }
    }
    segments.push_back(mime.substr(start));
    return segments;
}

// Remove ASCII padding around MIME separators (spec/19).
std::string_view trim_mime_space(std::string_view value) {
    constexpr std::string_view whitespace = " \t\r\n";
    const auto first = value.find_first_not_of(whitespace);
    if (first == std::string_view::npos) return {};
    const auto last = value.find_last_not_of(whitespace);
    return value.substr(first, last - first + 1);
}

std::string escape_audio_mime(std::string_view media) {
    const auto segments = split_mime_parameters(media);
    std::string encoded = escape_mime_token(trim_mime_space(segments.front()), "/");
    for (std::size_t i = 1; i < segments.size(); ++i) {
        const auto segment = trim_mime_space(segments[i]);
        encoded.push_back(';');
        const auto separator = segment.find('=');
        if (separator == std::string_view::npos) {
            encoded += escape_mime_token(segment, "");
        } else {
            encoded += escape_mime_token(trim_mime_space(segment.substr(0, separator)), "");
            encoded.push_back('=');
            encoded += escape_mime_token(trim_mime_space(segment.substr(separator + 1)), "/=");
        }
    }
    return encoded;
}

StatusOr<std::optional<ir::AudioBlock>> decode_resp_audio(
    const json::Value& part, const std::string& path, std::vector<ir::Loss>& losses) {
    const auto* audio_url = part.find("audio_url");
    const auto* file_id = part.find("file_id");
    const auto* input_audio = part.find("input_audio");
    const bool has_nested = input_audio != nullptr;
    const bool has_url = audio_url != nullptr;
    const bool has_file = file_id != nullptr;
    if (static_cast<int>(has_nested) + static_cast<int>(has_url) + static_cast<int>(has_file) != 1) {
        return invalid_argument("responses: " + path + ": input_audio requires exactly one source");
    }
    if (has_nested) {
        if (!input_audio->is_object()) return invalid_argument(path + ".input_audio must be an object");
        const auto* data_value = input_audio->find("data");
        const auto* format_value = input_audio->find("format");
        if (data_value == nullptr || !data_value->is_string() || format_value == nullptr ||
            !format_value->is_string()) {
            return invalid_argument(path + ".input_audio requires data and format");
        }
        const std::string data = data_value->as_string();
        const std::string format = format_value->as_string();
        if (data.empty() || format.empty()) {
            return invalid_argument(path + ".input_audio requires data and format");
        }
        std::string media;
        if (format == "wav") {
            media = "audio/wav";
        } else if (format == "mp3") {
            media = "audio/mpeg";
        } else {
            losses.push_back(make_resp_loss(path, "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                            "audio input has no representation on the target face"));
            return std::optional<ir::AudioBlock>{};
        }
        ir::AudioBlock audio;
        audio.source.type = "inline";
        audio.source.media_type = std::move(media);
        audio.source.data = data;
        return std::optional<ir::AudioBlock>{std::move(audio)};
    }
    if (has_file) {
        if (!file_id->is_string() || file_id->as_string().empty()) {
            return invalid_argument(path + ".file_id must be a non-empty string");
        }
        ir::AudioBlock audio;
        audio.source.type = "reference";
        audio.source.provider = "openai";
        audio.source.reference_type = "file_id";
        audio.source.value = file_id->as_string();
        return std::optional<ir::AudioBlock>{std::move(audio)};
    }
    if (!audio_url->is_string()) return invalid_argument(path + ".audio_url must be a string");
    const std::string raw = audio_url->as_string();
    constexpr std::string_view prefix = "data:";
    constexpr std::string_view marker = ";base64";
    const std::size_t comma = raw.find(',');
    bool valid = raw.size() >= prefix.size() && comma != std::string::npos &&
                 comma > prefix.size() + marker.size();
    if (valid) {
        std::string head = raw.substr(0, prefix.size());
        for (char& c : head) c = static_cast<char>(std::tolower(static_cast<unsigned char>(c)));
        valid = head == prefix;
    }
    if (valid) {
        const std::string header = raw.substr(prefix.size(), comma - prefix.size());
        std::string tail = header.substr(header.size() >= marker.size() ? header.size() - marker.size() : 0);
        for (char& c : tail) c = static_cast<char>(std::tolower(static_cast<unsigned char>(c)));
        valid = header.size() > marker.size() && tail == marker;
    }
    std::string media;
    std::string data;
    if (valid) {
        auto decoded = unescape_audio_mime(
            std::string_view(raw).substr(prefix.size(), comma - prefix.size() - marker.size()));
        media = decoded.value_or("");
        data = raw.substr(comma + 1);
        std::string lower_media = media;
        for (char& c : lower_media) c = static_cast<char>(std::tolower(static_cast<unsigned char>(c)));
        valid = lower_media.starts_with("audio/") && lower_media.size() > 6 && !data.empty();
    }
    if (!valid) {
        losses.push_back(make_resp_loss(path, "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                        "audio input has no representation on the target face"));
        return std::optional<ir::AudioBlock>{};
    }
    ir::AudioBlock audio;
    audio.source.type = "inline";
    audio.source.media_type = std::move(media);
    audio.source.data = std::move(data);
    return std::optional<ir::AudioBlock>{std::move(audio)};
}

StatusOr<std::optional<json::Value>> encode_resp_audio(
    const ir::AudioBlock& audio, const std::string& path, std::vector<ir::Loss>& losses,
    bool official_audio_output) {
    json::Value part = json::Value::object();
    part.set("type", json::Value::string("input_audio"));
    if (audio.source.type == "inline") {
        std::string media = audio.source.media_type.value_or("");
        std::string lower = media;
        for (char& c : lower) c = static_cast<char>(std::tolower(static_cast<unsigned char>(c)));
        // Only a caller that opted in gets the nested object; plain wav/mp3
        // then maps to its format token and every other MIME stays a data URL.
        std::optional<std::string> nested_format;
        if (official_audio_output && (lower == "audio/wav" || lower == "audio/x-wav" ||
                                      lower == "audio/wave" || lower == "audio/vnd.wave")) {
            nested_format = "wav";
        } else if (official_audio_output && (lower == "audio/mpeg" || lower == "audio/mp3")) {
            nested_format = "mp3";
        }
        if (nested_format.has_value()) {
            json::Value nested = json::Value::object();
            nested.set("data", json::Value::string(audio.source.data.value_or("")));
            nested.set("format", json::Value::string(*nested_format));
            part.set("input_audio", std::move(nested));
            return std::optional<json::Value>{std::move(part)};
        }
        part.set("audio_url", json::Value::string("data:" + escape_audio_mime(media) +
                                                  ";base64," + audio.source.data.value_or("")));
        return std::optional<json::Value>{std::move(part)};
    }
    if (audio.source.provider.value_or("") == "openai" &&
        audio.source.reference_type.value_or("") == "file_id") {
        if (audio.source.media_type.has_value()) {
            losses.push_back(make_resp_loss(path, "media_type", ir::LOSS_UNMAPPED_FIELD,
                                            "OpenAI audio file references carry no media_type"));
        }
        part.set("file_id", json::Value::string(audio.source.value.value_or("")));
        return std::optional<json::Value>{std::move(part)};
    }
    losses.push_back(make_resp_loss(path, "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                    "audio input has no representation on the target face"));
    return std::optional<json::Value>{};
}

StatusOr<std::pair<std::vector<ir::Block>, std::vector<ir::Loss>>> decode_content(
    const json::Value* content, const std::string& path, bool is_user = true) {
    std::vector<ir::Block> blocks;
    std::vector<ir::Loss> losses;
    if (!content || content->is_null()) {
        blocks.push_back(ir::TextBlock{""});
        return std::make_pair(std::move(blocks), std::move(losses));
    }
    if (content->is_string()) {
        blocks.push_back(ir::TextBlock{content->as_string()});
        return std::make_pair(std::move(blocks), std::move(losses));
    }
    if (content->is_array()) {
        const auto& arr = content->as_array();
        blocks.reserve(arr.size());
        for (std::size_t i = 0; i < arr.size(); ++i) {
            const auto& part = arr[i];
            std::optional<ir::NativeAnnotation> pcb_ann;
            if (const auto* pcb = part.find("prompt_cache_breakpoint"); pcb) {
                if (!pcb->is_object()) {
                    return invalid_argument("responses: " + path + "[" + std::to_string(i) + "].prompt_cache_breakpoint must be an object");
                }
                const auto* m = pcb->find("mode");
                if (m) {
                    if (!m->is_string()) {
                        return invalid_argument("responses: " + path + "[" + std::to_string(i) + "].prompt_cache_breakpoint.mode must be a string");
                    }
                    if (m->as_string() != "explicit") {
                        return invalid_argument("responses: " + path + "[" + std::to_string(i) + "].prompt_cache_breakpoint.mode must be 'explicit'");
                    }
                }
                if (const auto* t = pcb->find("ttl"); t) {
                    if (!t->is_string()) {
                        return invalid_argument("responses: " + path + "[" + std::to_string(i) + "].prompt_cache_breakpoint.ttl must be a string");
                    }
                    if (t->as_string() != "30m" && t->as_string() != "12h") {
                        return invalid_argument("responses: " + path + "[" + std::to_string(i) + "].prompt_cache_breakpoint.ttl must be '30m' or '12h'");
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

            const auto* t = part.find("type");
            std::string kind = t && t->is_string() ? t->as_string() : "";
            std::string part_path = path + "[" + std::to_string(i) + "]";
            if (kind == "input_text" || kind == "output_text") {
                const auto* txt = part.find("text");
                std::string text = txt && txt->is_string() ? txt->as_string() : "";
                ir::TextBlock tb{std::move(text)};
                if (pcb_ann.has_value()) tb.native.push_back(*pcb_ann);
                blocks.push_back(std::move(tb));
            } else if (kind == "refusal") {
                if (is_user) {
                    losses.push_back(make_resp_loss(
                        part_path, "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "Responses content part type \"refusal\" has no IR equivalent in user messages"));
                    continue;
                }
                const auto* ref = part.find("refusal");
                if (!ref || !ref->is_string()) {
                    return invalid_argument("responses: " + part_path + ".refusal must be a string");
                }
                ir::RefusalBlock rb;
                rb.refusal = ref->as_string();
                blocks.push_back(std::move(rb));
            } else if (kind == "input_image") {
                const auto* iu = part.find("image_url");
                std::string raw_url = iu && iu->is_string() ? iu->as_string() : "";
                std::string iu_path = part_path + ".image_url";
                if (raw_url.starts_with("https:")) {
                    if (is_valid_https_url(raw_url)) {
                        ir::ImageBlock img;
                        img.url = raw_url;
                        if (pcb_ann.has_value()) img.native.push_back(*pcb_ann);
                        blocks.push_back(std::move(img));
                    } else {
                        losses.push_back(make_resp_loss(iu_path, "image_url",
                                                        ir::LOSS_UNSUPPORTED_SEMANTIC,
                                                        "malformed https image URL has no IR equivalent"));
                    }
                } else if (raw_url.starts_with("data:")) {
                    std::string_view data_part = std::string_view(raw_url).substr(5);
                    std::size_t comma = data_part.find(',');
                    if (comma == std::string_view::npos) {
                        losses.push_back(make_resp_loss(iu_path, "image_url",
                                                        ir::LOSS_UNSUPPORTED_SEMANTIC,
                                                        "malformed data image URL has no IR equivalent"));
                    } else {
                        std::string_view meta = data_part.substr(0, comma);
                        std::string_view b64 = data_part.substr(comma + 1);
                        constexpr std::string_view kBase64Suffix = ";base64";
                        if (!meta.ends_with(kBase64Suffix)) {
                            losses.push_back(make_resp_loss(iu_path, "image_url",
                                                          ir::LOSS_UNSUPPORTED_SEMANTIC,
                                                          "malformed data image URL has no IR equivalent"));
                        } else {
                            std::string media_type(meta.substr(0, meta.size() - kBase64Suffix.size()));
                            std::string lower_mt = media_type;
                            for (char& c : lower_mt) c = static_cast<char>(std::tolower(static_cast<unsigned char>(c)));
                            if (!lower_mt.starts_with("image/") || lower_mt == "image/") {
                                losses.push_back(make_resp_loss(iu_path, "image_url",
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
                    losses.push_back(make_resp_loss(iu_path, "image_url",
                                                    ir::LOSS_UNSUPPORTED_SEMANTIC,
                                                    "only https and base64 data image URLs are supported"));
                }
            } else if (kind == "input_audio") {
                if (!is_user) {
                    losses.push_back(make_resp_loss(
                        part_path, "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "audio input has no representation on the target face"));
                    continue;
                }
                OXA_ASSIGN_OR_RETURN(auto audio, decode_resp_audio(part, part_path, losses));
                if (audio.has_value()) blocks.push_back(std::move(*audio));
            } else if (kind == "input_file") {
                if (!is_user) {
                    losses.push_back(make_resp_loss(
                        part_path, "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "Responses content part type \"input_file\" has no IR equivalent"));
                    continue;
                }
                const auto* fid = part.find("file_id");
                const auto* furl = part.find("file_url");
                const auto* fdata = part.find("file_data");
                int count = 0;
                if (fid && !fid->is_null()) count++;
                if (furl && !furl->is_null()) count++;
                if (fdata && !fdata->is_null()) count++;
                if (count != 1) {
                    return invalid_argument("responses: " + part_path + ": input_file must specify exactly one of file_id, file_url, or file_data");
                }
                if (const auto* fn = part.find("filename"); fn && !fn->is_null()) {
                    if (!fn->is_string()) return invalid_argument(part_path + ".filename must be a string");
                    losses.push_back(make_resp_loss(part_path + ".filename", "filename", ir::LOSS_UNMAPPED_FIELD, "Responses input_file filename has no IR equivalent"));
                }
                if (const auto* dt = part.find("detail"); dt && !dt->is_null()) {
                    if (!dt->is_string()) return invalid_argument(part_path + ".detail must be a string");
                    losses.push_back(make_resp_loss(part_path + ".detail", "detail", ir::LOSS_UNMAPPED_FIELD, "Responses input_file detail has no IR equivalent"));
                }
                if (fid && !fid->is_null()) {
                    if (!fid->is_string() || fid->as_string().empty()) return invalid_argument(part_path + ".file_id must be a non-empty string");
                    ir::DocumentBlock doc;
                    doc.file_id = fid->as_string();
                    if (pcb_ann.has_value()) doc.native.push_back(*pcb_ann);
                    blocks.push_back(std::move(doc));
                } else if (furl && !furl->is_null()) {
                    if (!furl->is_string() || furl->as_string().empty()) return invalid_argument(part_path + ".file_url must be a non-empty string");
                    ir::DocumentBlock doc;
                    doc.url = furl->as_string();
                    if (pcb_ann.has_value()) doc.native.push_back(*pcb_ann);
                    blocks.push_back(std::move(doc));
                } else {
                    if (!fdata->is_string() || fdata->as_string().empty()) return invalid_argument(part_path + ".file_data must be a non-empty string");
                    std::string raw_data = fdata->as_string();
                    std::string data_payload = raw_data;
                    std::string media_type = "application/pdf";
                    if (raw_data.starts_with("data:")) {
                        std::string_view rest = std::string_view(raw_data).substr(5);
                        std::size_t idx = rest.find(";base64,");
                        if (idx == std::string_view::npos) {
                            return invalid_argument("responses: " + part_path + ".file_data: malformed data file URL");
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
                losses.push_back(make_resp_loss(
                    part_path, "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                    "Responses input content part type \"" + kind + "\" has no IR equivalent"));
            }
        }
        return std::make_pair(std::move(blocks), std::move(losses));
    }
    return std::make_pair(std::move(blocks), std::move(losses));
}

StatusOr<ir::Block> decode_tool_call_item(const json::Value& item, bool custom) {
    std::string call_id, name;
    if (const auto* v = item.find("call_id"); v && v->is_string()) call_id = v->as_string();
    if (const auto* v = item.find("name"); v && v->is_string()) name = v->as_string();
    if (const auto* v = item.find("namespace"); v && v->is_string() && !v->as_string().empty()) {
        const std::string ns = v->as_string();
        if (!name.starts_with(ns + ".")) {
            name = ns + "." + name;
        }
    }
    if (call_id.empty() || name.empty()) return invalid_argument("responses: tool call requires non-empty call_id and name");
    if (custom) {
        const auto* input = item.find("input");
        if (!input || !input->is_string()) return invalid_argument("responses: custom_tool_call requires string input");
        return ir::Block(ir::CustomToolUseBlock{std::move(call_id), std::move(name), input->as_string()});
    }
    std::string arguments;
    if (const auto* v = item.find("arguments"); v && v->is_string()) arguments = v->as_string();
    return ir::Block(ir::ToolUseBlock{std::move(call_id), std::move(name), std::move(arguments)});
}

StatusOr<std::variant<std::string, std::vector<ir::BlockHolder>>> decode_custom_output(
    const json::Value& value, const std::string& path, std::vector<ir::Loss>& losses,
    bool allow_audio = true) {
    if (value.is_string()) return std::variant<std::string, std::vector<ir::BlockHolder>>(value.as_string());
    if (!value.is_array()) return invalid_argument("responses: custom tool output must be a string or array");
    std::vector<ir::BlockHolder> parts;
    parts.reserve(value.as_array().size());
    for (std::size_t i = 0; i < value.as_array().size(); ++i) {
        const auto& part = value.as_array()[i];
        const std::string part_path = path + "[" + std::to_string(i) + "]";
        if (!part.is_object()) return invalid_argument("responses: " + part_path + " must be an object");
        const auto* t = part.find("type");
        const std::string kind = t && t->is_string() ? t->as_string() : "";
        if (kind == "input_text") {
            const auto* text = part.find("text");
            parts.push_back(ir::BlockHolder{ir::TextBlock{text && text->is_string() ? text->as_string() : ""}});
        } else if (kind == "input_image") {
            json::Value one = json::Value::array(); one.push_back(part);
            OXA_ASSIGN_OR_RETURN(auto decoded, decode_content(&one, path));
            losses.insert(losses.end(), decoded.second.begin(), decoded.second.end());
            for (auto& block : decoded.first) if (std::holds_alternative<ir::ImageBlock>(block))
                parts.push_back(ir::BlockHolder{std::move(block)});
        } else if (kind == "input_audio" && allow_audio) {
            OXA_ASSIGN_OR_RETURN(auto audio, decode_resp_audio(part, part_path, losses));
            if (audio.has_value()) parts.push_back(ir::BlockHolder{std::move(*audio)});
        } else if (kind == "input_audio") {
            losses.push_back(make_resp_loss(part_path, "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                            "custom tool output content is not supported"));
        } else {
            losses.push_back(make_resp_loss(part_path, "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                "custom tool output content is not supported"));
        }
    }
    return std::variant<std::string, std::vector<ir::BlockHolder>>(std::move(parts));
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
                {make_resp_loss("tool_choice", "tool_choice", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                "Responses tool_choice \"" + s + "\" has no IR equivalent")}};
    }
    if (tc->is_object()) {
        const auto* type_val = tc->find("type");
        std::string kind = type_val && type_val->is_string() ? type_val->as_string() : "";
        if (kind == "apply_patch") {
            ir::ToolChoice choice{std::string(ir::TOOL_CHOICE_TOOL), std::nullopt, "apply_patch"};
            return {std::move(choice), {}};
        }
        std::string name;
        if (const auto* nv = tc->find("name"); nv && nv->is_string()) name = nv->as_string();
        if (const auto* nsv = tc->find("namespace"); nsv && nsv->is_string() && !nsv->as_string().empty()) {
            const std::string ns = nsv->as_string();
            if (!name.starts_with(ns + ".")) {
                name = ns + "." + name;
            }
        }
        if ((kind == "function" || kind == "custom") && !name.empty()) {
            ir::ToolChoice choice{std::string(ir::TOOL_CHOICE_TOOL), name};
            if (kind == "custom") choice.tool_type = "custom";
            return {std::move(choice), {}};
        }
        return {std::nullopt,
                {make_resp_loss("tool_choice", "tool_choice", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                "only named function Responses tool_choice values are supported")}};
    }
    return {std::nullopt,
            {make_resp_loss("tool_choice", "tool_choice", ir::LOSS_UNSUPPORTED_SEMANTIC,
                            "Responses tool_choice has no IR equivalent")}};
}

// Terminal-related members are typed by the protocol: a known member with
// the wrong shape is a structural error, not an unrecognized value (spec/02
// §4). A null member remains absent.
Status validate_response_terminal_types(const json::Value& wire,
                                        std::string_view prefix) {
    const std::string root(prefix);
    if (const auto* status = wire.find("status");
        status != nullptr && !status->is_null() && !status->is_string()) {
        return invalid_argument("responses: " + root + "status must be a string");
    }
    if (const auto* error = wire.find("error"); error != nullptr && !error->is_null()) {
        if (!error->is_object()) {
            return invalid_argument("responses: " + root + "error must be an object");
        }
        if (const auto* code = error->find("code");
            code != nullptr && !code->is_null() && !code->is_string()) {
            return invalid_argument("responses: " + root +
                                    "error.code must be a string");
        }
        if (const auto* message = error->find("message");
            message != nullptr && !message->is_null() && !message->is_string()) {
            return invalid_argument("responses: " + root +
                                    "error.message must be a string");
        }
    }
    if (const auto* details = wire.find("incomplete_details");
        details != nullptr && !details->is_null()) {
        if (!details->is_object()) {
            return invalid_argument("responses: " + root +
                                    "incomplete_details must be an object");
        }
        if (const auto* reason = details->find("reason");
            reason != nullptr && !reason->is_null() && !reason->is_string()) {
            return invalid_argument("responses: " + root +
                                    "incomplete_details.reason must be a string");
        }
    }
    return ok_status();
}

std::pair<std::string, std::vector<ir::Loss>> decode_status(
    const json::Value& wire, bool has_tool_use, std::string_view prefix = "") {
    const std::string root(prefix);
    std::vector<ir::Loss> losses;
    if (const auto* err = wire.find("error"); err && err->is_object()) {
        std::string code;
        std::string msg;
        if (const auto* cv = err->find("code"); cv && cv->is_string()) code = cv->as_string();
        if (const auto* mv = err->find("message"); mv && mv->is_string()) msg = mv->as_string();
        if (code == "refusal") {
            return {std::string(ir::STOP_REFUSAL), losses};
        }
        losses.push_back(make_resp_loss(
            root + "error", "error", ir::LOSS_UNSUPPORTED_SEMANTIC,
            "failed Responses response carries error \"" + code + "\": " + msg));
        return {std::string(ir::STOP_OTHER), losses};
    }

    const auto* sv = wire.find("status");
    std::string st = sv && sv->is_string() ? sv->as_string() : "";
    if (st == "completed") {
        return {has_tool_use ? std::string(ir::STOP_TOOL_USE) : std::string(ir::STOP_END_TURN), losses};
    }
    if (st == "incomplete") {
        std::string reason;
        if (const auto* id_val = wire.find("incomplete_details"); id_val && id_val->is_object()) {
            if (const auto* rv = id_val->find("reason"); rv && rv->is_string()) reason = rv->as_string();
        }
        if (reason == "max_output_tokens") {
            return {std::string(ir::STOP_MAX_TOKENS), losses};
        }
        losses.push_back(make_resp_loss(
            root + "incomplete_details.reason", "reason", ir::LOSS_UNMAPPED_VALUE,
            "Responses incomplete_details reason \"" + reason + "\" has no IR equivalent"));
        return {std::string(ir::STOP_OTHER), losses};
    }
    if (st == "failed") {
        losses.push_back(make_resp_loss(
            root + "error", "error", ir::LOSS_UNSUPPORTED_SEMANTIC,
            "failed Responses response carries no error object"));
        return {std::string(ir::STOP_OTHER), losses};
    }
    losses.push_back(make_resp_loss(
        root + "status", "status", ir::LOSS_UNMAPPED_VALUE,
        "Responses status \"" + st + "\" has no IR equivalent"));
    return {std::string(ir::STOP_OTHER), losses};
}

// The companion is derived from the same validated response as the IR
// projection (spec/11 Extended terminal entries).
std::optional<ir::Terminal> derive_terminal(const json::Value& wire,
                                            std::string_view stop) {
    std::optional<std::string> status;
    if (const auto* sv = wire.find("status"); sv != nullptr && sv->is_string()) {
        status = sv->as_string();
    }
    if (stop == ir::STOP_REFUSAL) {
        return ir::Terminal{std::string(ir::TERMINAL_REFUSAL), std::string("refusal")};
    }
    if (stop == ir::STOP_TOOL_USE) {
        return ir::Terminal{std::string(ir::TERMINAL_REQUIRES_ACTION), status};
    }
    if (stop == ir::STOP_MAX_TOKENS) {
        return ir::Terminal{std::string(ir::TERMINAL_INCOMPLETE),
                            std::string("max_output_tokens")};
    }
    if (stop == ir::STOP_END_TURN || stop == ir::STOP_STOP_SEQUENCE) {
        return ir::Terminal{std::string(ir::TERMINAL_COMPLETED), status};
    }
    if (stop != ir::STOP_OTHER) return std::nullopt;

    if (const auto* err = wire.find("error"); err != nullptr && err->is_object()) {
        return ir::Terminal{std::string(ir::TERMINAL_FAILED), std::string("failed")};
    }
    if (status.has_value() && *status == "failed") {
        return ir::Terminal{std::string(ir::TERMINAL_FAILED), std::string("failed")};
    }
    if (status.has_value() && *status == "incomplete") {
        std::optional<std::string> native;
        if (const auto* details = wire.find("incomplete_details");
            details != nullptr && details->is_object()) {
            if (const auto* reason = details->find("reason");
                reason != nullptr && reason->is_string()) {
                if (reason->as_string() == "max_output_tokens" ||
                    reason->as_string() == "content_filter") {
                    native = reason->as_string();
                }
            }
        }
        return ir::Terminal{std::string(ir::TERMINAL_INCOMPLETE), std::move(native)};
    }
    return std::nullopt;
}

std::vector<ir::Block> decode_reasoning_summary(
    const json::Value& item, std::size_t input_index, std::vector<ir::Loss>& losses) {
    std::vector<ir::Block> blocks;
    const auto* summary = item.find("summary");
    if (!summary || !summary->is_array()) return blocks;
    blocks.reserve(summary->as_array().size());
    for (std::size_t i = 0; i < summary->as_array().size(); ++i) {
        const auto& part = summary->as_array()[i];
        const auto* type = part.find("type");
        const std::string kind = type && type->is_string() ? type->as_string() : "";
        if (kind == "output_text" || kind == "summary_text") {
            if (const auto* annotations = part.find("annotations");
                annotations && annotations->is_array() && !annotations->as_array().empty()) {
                losses.push_back(make_resp_loss(
                    "input[" + std::to_string(input_index) + "].summary[" + std::to_string(i) + "].annotations",
                    "annotations", ir::LOSS_UNMAPPED_FIELD,
                    "Responses reasoning summary annotations have no IR equivalent"));
            }
            const auto* text = part.find("text");
            blocks.push_back(ir::ThinkingBlock{
                text && text->is_string() ? text->as_string() : "", std::nullopt});
        } else {
            losses.push_back(make_resp_loss(
                "input[" + std::to_string(input_index) + "].summary[" + std::to_string(i) + "]",
                "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                "Responses reasoning summary type \"" + kind + "\" has no IR equivalent"));
        }
    }
    return blocks;
}

StatusOr<std::optional<ir::ApplyPatchOperation>> decode_apply_patch_operation(
    const json::Value* op, const std::string& path, std::vector<ir::Loss>& losses) {
    if (!op || !op->is_object()) {
        return invalid_argument("responses: " + path + ".operation is required");
    }
    const auto* type_val = op->find("type");
    if (!type_val || !type_val->is_string() || type_val->as_string().empty()) {
        return invalid_argument("responses: " + path + ".operation.type is required");
    }
    std::string op_type = type_val->as_string();
    if (op_type == "create_file") {
        const auto* path_val = op->find("path");
        const auto* diff_val = op->find("diff");
        if (!path_val || !path_val->is_string()) {
            return invalid_argument("responses: " + path + ".operation.path must be a string");
        }
        if (!diff_val || !diff_val->is_string()) {
            return invalid_argument("responses: " + path + ".operation.diff is required for create_file");
        }
        return std::optional<ir::ApplyPatchOperation>{ir::CreateFileOperation{path_val->as_string(), diff_val->as_string()}};
    }
    if (op_type == "delete_file") {
        const auto* path_val = op->find("path");
        if (!path_val || !path_val->is_string()) {
            return invalid_argument("responses: " + path + ".operation.path must be a string");
        }
        return std::optional<ir::ApplyPatchOperation>{ir::DeleteFileOperation{path_val->as_string()}};
    }
    if (op_type == "update_file") {
        const auto* path_val = op->find("path");
        const auto* diff_val = op->find("diff");
        if (!path_val || !path_val->is_string()) {
            return invalid_argument("responses: " + path + ".operation.path must be a string");
        }
        if (!diff_val || !diff_val->is_string()) {
            return invalid_argument("responses: " + path + ".operation.diff is required for update_file");
        }
        return std::optional<ir::ApplyPatchOperation>{ir::UpdateFileOperation{path_val->as_string(), diff_val->as_string()}};
    }
    losses.push_back(make_resp_loss(path, "operation", ir::LOSS_UNSUPPORTED_SEMANTIC,
        "unknown apply_patch operation type: " + op_type));
    return std::optional<ir::ApplyPatchOperation>{};
}

StatusOr<std::optional<std::string>> decode_apply_patch_call_status(
    const json::Value* status_val, const std::string& path, std::vector<ir::Loss>& losses) {
    if (!status_val || !status_val->is_string() || status_val->as_string().empty()) {
        return invalid_argument("responses: " + path + ".status is required");
    }
    std::string_view status = status_val->as_string();
    if (status == "in_progress") return std::optional<std::string>("in_progress");
    if (status == "completed") return std::optional<std::string>("completed");
    losses.push_back(make_resp_loss(path + ".status", "status", ir::LOSS_UNMAPPED_VALUE,
        "unknown apply_patch_call status: " + std::string(status)));
    return std::optional<std::string>{};
}

StatusOr<std::optional<std::string>> decode_apply_patch_result_status(
    const json::Value* status_val, const std::string& path, std::vector<ir::Loss>& losses) {
    if (!status_val || !status_val->is_string() || status_val->as_string().empty()) {
        return invalid_argument("responses: " + path + ".status is required");
    }
    std::string_view status = status_val->as_string();
    if (status == "completed") return std::optional<std::string>("completed");
    if (status == "failed") return std::optional<std::string>("failed");
    losses.push_back(make_resp_loss(path + ".status", "status", ir::LOSS_UNMAPPED_VALUE,
        "unknown apply_patch_call_output status: " + std::string(status)));
    return std::optional<std::string>{};
}

json::Value encode_apply_patch_operation(const ir::ApplyPatchOperation& op) {
    json::Value out = json::Value::object();
    if (const auto* cf = std::get_if<ir::CreateFileOperation>(&op)) {
        out.set("type", json::Value::string("create_file"));
        out.set("path", json::Value::string(cf->path));
        out.set("diff", json::Value::string(cf->diff));
    } else if (const auto* df = std::get_if<ir::DeleteFileOperation>(&op)) {
        out.set("type", json::Value::string("delete_file"));
        out.set("path", json::Value::string(df->path));
    } else if (const auto* uf = std::get_if<ir::UpdateFileOperation>(&op)) {
        out.set("type", json::Value::string("update_file"));
        out.set("path", json::Value::string(uf->path));
        out.set("diff", json::Value::string(uf->diff));
    }
    return out;
}

struct PrecheckApplyPatchResult {
    std::map<std::size_t, ir::Block> decoded_calls;
    std::map<std::size_t, ir::Block> decoded_results;
    std::set<std::size_t> dropped;
    std::vector<ir::Loss> losses;
};

inline bool is_additional_tools(const json::Value& item);

StatusOr<PrecheckApplyPatchResult> precheck_apply_patch_pairs(const std::vector<json::Value>& items) {
    PrecheckApplyPatchResult res;
    std::size_t i = 0;
    while (i < items.size()) {
        const auto& item = items[i];
        const auto* type_val = item.find("type");
        std::string kind = type_val && type_val->is_string() ? type_val->as_string() : "";
        if (kind == "apply_patch_call_output") {
            return invalid_argument("responses: input[" + std::to_string(i) + "]: apply_patch tool result without preceding tool calls (INV-3)");
        }
        const auto* role_val = item.find("role");
        std::string role = role_val && role_val->is_string() ? role_val->as_string() : "";

        bool is_assistant = ((kind.empty() || kind == "message") && role == "assistant") ||
                            kind == "function_call" || kind == "custom_tool_call" ||
                            kind == "apply_patch_call" || kind == "reasoning" || kind == "web_search_call";

        if (!is_assistant) {
            ++i;
            continue;
        }

        struct CallInfo {
            std::string call_id;
            std::string cat;
            std::size_t index = 0;
        };
        std::vector<CallInfo> calls;
        std::set<std::string> seen_call_ids;
        std::size_t a_start = i;
        while (a_start < items.size()) {
            const auto& it = items[a_start];
            if (is_additional_tools(it)) {
                ++a_start;
                continue;
            }
            const auto* it_type = it.find("type");
            std::string it_kind = it_type && it_type->is_string() ? it_type->as_string() : "";
            const auto* it_role = it.find("role");
            std::string it_role_str = it_role && it_role->is_string() ? it_role->as_string() : "";

            std::string cur_kind;
            if (it_kind == "function_call") {
                cur_kind = "function";
            } else if (it_kind == "custom_tool_call") {
                cur_kind = "custom";
            } else if (it_kind == "apply_patch_call") {
                cur_kind = "apply_patch";
            } else if (it_kind == "reasoning" || it_kind == "web_search_call" || ((it_kind.empty() || it_kind == "message") && it_role_str == "assistant")) {
                // continues assistant turn
            } else {
                break;
            }
            if (!cur_kind.empty()) {
                const auto* cid = it.find("call_id");
                std::string id = cid && cid->is_string() ? cid->as_string() : "";
                if (cur_kind == "apply_patch" && id.empty()) {
                    return invalid_argument("responses: input[" + std::to_string(a_start) + "]: apply_patch tool call requires nonempty call_id (INV-3)");
                }
                if (seen_call_ids.count(id)) {
                    return invalid_argument("responses: input[" + std::to_string(a_start) + "]: duplicate call_id \"" + id + "\" in turn (INV-3)");
                }
                seen_call_ids.insert(id);
                calls.push_back({id, cur_kind, a_start});
            }
            ++a_start;
        }

        std::vector<CallInfo> results;
        std::size_t o_start = a_start;
        while (o_start < items.size()) {
            const auto& it = items[o_start];
            if (is_additional_tools(it)) {
                ++o_start;
                continue;
            }
            const auto* it_type = it.find("type");
            std::string it_kind = it_type && it_type->is_string() ? it_type->as_string() : "";
            std::string matched_kind;
            if (it_kind == "function_call_output") {
                matched_kind = "function";
            } else if (it_kind == "custom_tool_call_output") {
                matched_kind = "custom";
            } else if (it_kind == "apply_patch_call_output") {
                matched_kind = "apply_patch";
            } else {
                break;
            }
            const auto* cid = it.find("call_id");
            std::string id = cid && cid->is_string() ? cid->as_string() : "";
            if (matched_kind == "apply_patch" && id.empty()) {
                return invalid_argument("responses: input[" + std::to_string(o_start) + "]: apply_patch tool result requires nonempty call_id (INV-3)");
            }
            results.push_back({id, matched_kind, o_start});
            ++o_start;
        }

        const bool has_apply_patch = std::any_of(calls.begin(), calls.end(), [](const CallInfo& c) { return c.cat == "apply_patch"; }) ||
                                     std::any_of(results.begin(), results.end(), [](const CallInfo& r) { return r.cat == "apply_patch"; });

        if (has_apply_patch) {
            if (calls.size() != results.size()) {
                return invalid_argument("responses: tool calls count (" + std::to_string(calls.size()) + ") and results count (" + std::to_string(results.size()) + ") mismatch (INV-3)");
            }
            for (std::size_t k = 0; k < calls.size(); ++k) {
                if (calls[k].call_id != results[k].call_id || calls[k].cat != results[k].cat) {
                    return invalid_argument("responses: tool result identity/type/order mismatch (INV-3)");
                }
            }
            for (std::size_t k = 0; k < calls.size(); ++k) {
                if (calls[k].cat != "apply_patch") continue;
                std::size_t c_idx = calls[k].index;
                std::size_t o_idx = results[k].index;
                const auto& c_item = items[c_idx];
                const auto& o_item = items[o_idx];

                std::vector<ir::Loss> call_losses;
                OXA_ASSIGN_OR_RETURN(auto op, decode_apply_patch_operation(c_item.find("operation"), "input[" + std::to_string(c_idx) + "]", call_losses));
                OXA_ASSIGN_OR_RETURN(auto call_status, decode_apply_patch_call_status(c_item.find("status"), "input[" + std::to_string(c_idx) + "]", call_losses));

                std::vector<ir::Loss> res_losses;
                OXA_ASSIGN_OR_RETURN(auto res_status, decode_apply_patch_result_status(o_item.find("status"), "input[" + std::to_string(o_idx) + "]", res_losses));

                std::optional<std::string> output_str;
                if (const auto* ov = o_item.find("output"); ov != nullptr && !ov->is_null()) {
                    if (!ov->is_string()) return invalid_argument("responses: input[" + std::to_string(o_idx) + "].output must be a string");
                    output_str = ov->as_string();
                }

                const bool has_call_loss = !call_losses.empty();
                const bool has_res_loss = !res_losses.empty();

                if (has_call_loss || has_res_loss) {
                    res.dropped.insert(c_idx);
                    res.dropped.insert(o_idx);
                    if (has_call_loss) {
                        res.losses.insert(res.losses.end(), call_losses.begin(), call_losses.end());
                    } else {
                        res.losses.push_back(make_resp_loss("input[" + std::to_string(c_idx) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC, "paired apply_patch result has unsupported semantic"));
                    }
                    if (has_res_loss) {
                        res.losses.insert(res.losses.end(), res_losses.begin(), res_losses.end());
                    } else {
                        res.losses.push_back(make_resp_loss("input[" + std::to_string(o_idx) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC, "paired apply_patch call has unsupported semantic"));
                    }
                } else if (op.has_value() && call_status.has_value() && res_status.has_value()) {
                    res.decoded_calls.emplace(c_idx, ir::ApplyPatchToolUseBlock{calls[k].call_id, *call_status, *op});
                    res.decoded_results.emplace(o_idx, ir::ApplyPatchToolResultBlock{results[k].call_id, *res_status, output_str});
                }
            }
        }
        i = o_start;
    }
    return res;
}

struct ContainerEntry {
    std::string type;
    std::string name;
    std::optional<std::string> description;
};

inline std::string compact_json(std::string_view raw) {
    std::string out;
    out.reserve(raw.size());
    bool in_string = false;
    bool escape = false;
    for (char ch : raw) {
        if (in_string) {
            out.push_back(ch);
            if (escape) {
                escape = false;
            } else if (ch == '\\') {
                escape = true;
            } else if (ch == '"') {
                in_string = false;
            }
        } else {
            if (ch == '"') {
                in_string = true;
                out.push_back(ch);
            } else if (ch != ' ' && ch != '\t' && ch != '\n' && ch != '\r') {
                out.push_back(ch);
            }
        }
    }
    return out;
}

inline std::string serialize_container_path(const std::vector<ContainerEntry>& path_stack) {
    std::string payload = "{\"path\":[";
    for (std::size_t i = 0; i < path_stack.size(); ++i) {
        if (i > 0) payload += ",";
        payload += "{\"type\":";
        payload += json::serialize(json::Value::string(path_stack[i].type));
        payload += ",\"name\":";
        payload += json::serialize(json::Value::string(path_stack[i].name));
        if (path_stack[i].description.has_value()) {
            payload += ",\"description\":";
            payload += json::serialize(json::Value::string(*path_stack[i].description));
        }
        payload += "}";
    }
    payload += "]}";
    return payload;
}

inline bool is_additional_tools(const json::Value& item) {
    const auto* type_val = item.find("type");
    if (!type_val || !type_val->is_string() || type_val->as_string() != "additional_tools") return false;
    return true;
}

static bool has_dotted_prefix(std::string_view raw_name, std::string_view prefix) {
    return !prefix.empty() && raw_name.size() > prefix.size() && raw_name.starts_with(prefix) &&
           raw_name[prefix.size()] == '.';
}

static std::string qualify_tool_name(std::string_view raw_name, std::string_view prefix) {
    if (prefix.empty() || has_dotted_prefix(raw_name, prefix)) return std::string(raw_name);
    std::string out;
    out.reserve(prefix.size() + 1 + raw_name.size());
    out.append(prefix);
    out.push_back('.');
    out.append(raw_name);
    return out;
}

Status decode_responses_tool_item(
    const json::Value& t,
    const std::vector<ContainerEntry>& path_stack,
    std::string_view prefix,
    std::string_view serialized_path,
    const std::string& path,
    std::unordered_set<std::string>& seen_names,
    std::vector<ir::Tool>& tools,
    std::vector<ir::Loss>& losses) {
    if (!t.is_object()) return invalid_argument("responses: " + path + " must be an object");
    const auto* type_val = t.find("type");
    std::string kind = type_val && type_val->is_string() ? type_val->as_string() : "function";

    if (kind == "namespace" || kind == "toolbox") {
        const auto* nv = t.find("name");
        std::string name = nv && nv->is_string() ? nv->as_string() : "";
        if (name.empty() || name.starts_with('.') || name.ends_with('.') || name.find("..") != std::string::npos) {
            return invalid_argument("responses: " + path + ": invalid " + kind + " name \"" + name + "\"");
        }
        const auto* tools_arr = t.find("tools");
        if (!tools_arr || !tools_arr->is_array() || tools_arr->as_array().empty()) {
            return invalid_argument("responses: " + path + ": " + kind + " requires non-empty tools array");
        }
        std::optional<std::string> desc;
        if (const auto* dv = t.find("description"); dv && dv->is_string()) {
            desc = dv->as_string();
        }
        std::string next_prefix;
        next_prefix.reserve(prefix.empty() ? name.size() : prefix.size() + 1 + name.size());
        if (!prefix.empty()) {
            next_prefix.append(prefix);
            next_prefix.push_back('.');
        }
        next_prefix += name;
        std::vector<ContainerEntry> next_stack = path_stack;
        next_stack.push_back(ContainerEntry{std::move(kind), std::move(name), std::move(desc)});
        const std::string next_serialized = serialize_container_path(next_stack);
        for (std::size_t idx = 0; idx < tools_arr->as_array().size(); ++idx) {
            OXA_RETURN_IF_ERROR(decode_responses_tool_item(
                tools_arr->as_array()[idx],
                next_stack,
                next_prefix,
                next_serialized,
                path + ".tools[" + std::to_string(idx) + "]",
                seen_names,
                tools,
                losses));
        }
        return ok_status();
    }

    if (kind == "apply_patch") {
        ir::Tool tool;
        tool.type = "apply_patch";
        tools.push_back(std::move(tool));
        return ok_status();
    }

    if (kind == "custom") {
        const auto* nv = t.find("name");
        std::string raw_name = nv && nv->is_string() ? nv->as_string() : "";
        if (raw_name.empty()) return invalid_argument("responses: " + path + ".name is required for custom tool");
        std::string final_name = qualify_tool_name(raw_name, prefix);
        if (seen_names.count(final_name)) {
            return invalid_argument("responses: duplicate tool name \"" + final_name + "\"");
        }
        seen_names.insert(final_name);

        ir::Tool tool;
        tool.type = "custom";
        tool.name = final_name;
        if (const auto* dv = t.find("description"); dv && dv->is_string() && !dv->as_string().empty()) {
            tool.description = dv->as_string();
            tool.has_description = true;
        }
        if (const auto* format = t.find("format")) {
            if (!format->is_object()) return invalid_argument("responses: custom tool format must be an object");
            tool.format = *format;
            const auto* ft = format->find("type");
            const std::string ftype = ft && ft->is_string() ? ft->as_string() : "";
            if (ftype != "text" && ftype != "grammar") losses.push_back(make_resp_loss(
                path + ".format.type", "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                "unknown custom tool format type has no IR equivalent"));
            else if (ftype == "grammar") {
                const auto* syntax = format->find("syntax");
                if (!syntax || !syntax->is_string() || (syntax->as_string() != "lark" && syntax->as_string() != "regex"))
                    losses.push_back(make_resp_loss(path + ".format.syntax",
                        "syntax", ir::LOSS_UNSUPPORTED_SEMANTIC, "unknown custom tool grammar syntax has no IR equivalent"));
            }
        }
        if (!path_stack.empty()) {
            tool.native.push_back(ir::NativeAnnotation{
                std::string(ir::NATIVE_SOURCE_OPENAI),
                std::string(ir::NATIVE_KIND_CONTAINER),
                std::string(serialized_path),
                ir::NativeOmission{"type", std::string(ir::LOSS_DEGRADED), "tool container grouping was flattened into dotted tool names"},
                std::nullopt,
            });
        }
        if (const auto* dl = t.find("defer_loading")) {
            if (!dl->is_bool()) {
                return invalid_argument("responses: " + path + ".defer_loading must be a boolean");
            }
            if (dl->as_bool()) {
                tool.native.push_back(ir::NativeAnnotation{
                    std::string(ir::NATIVE_SOURCE_OPENAI),
                    std::string(ir::NATIVE_KIND_DEFER_LOADING),
                    "true",
                    ir::NativeOmission{"defer_loading", std::string(ir::LOSS_DEGRADED), std::string(ir::DEFER_LOADING_LOSS_DETAIL)},
                    std::nullopt,
                });
            }
        }
        tools.push_back(std::move(tool));
        return ok_status();
    }

    if (kind == "function" || kind.empty()) {
        const auto* nv = t.find("name");
        std::string raw_name = nv && nv->is_string() ? nv->as_string() : "";
        if (raw_name.empty()) return invalid_argument("responses: " + path + ".name is required for function tool");
        std::string final_name = qualify_tool_name(raw_name, prefix);
        if (seen_names.count(final_name)) {
            return invalid_argument("responses: duplicate tool name \"" + final_name + "\"");
        }
        seen_names.insert(final_name);

        ir::Tool tool;
        tool.type = "function";
        tool.name = final_name;
        if (const auto* dv = t.find("description"); dv && dv->is_string() && !dv->as_string().empty()) {
            tool.description = dv->as_string();
            tool.has_description = true;
        }
        if (const auto* pv = t.find("parameters")) tool.input_schema = *pv;
        else tool.input_schema = json::Value::null();

        if (const auto* strict = t.find("strict"); strict && !strict->is_null()) {
            if (!strict->is_bool()) return invalid_argument("responses: " + path + ".strict must be a boolean or null");
            tool.strict = strict->as_bool();
        }

        if (!path_stack.empty()) {
            tool.native.push_back(ir::NativeAnnotation{
                std::string(ir::NATIVE_SOURCE_OPENAI),
                std::string(ir::NATIVE_KIND_CONTAINER),
                std::string(serialized_path),
                ir::NativeOmission{"type", std::string(ir::LOSS_DEGRADED), "tool container grouping was flattened into dotted tool names"},
                std::nullopt,
            });
        }
        if (const auto* dl = t.find("defer_loading")) {
            if (!dl->is_bool()) {
                return invalid_argument("responses: " + path + ".defer_loading must be a boolean");
            }
            if (dl->as_bool()) {
                tool.native.push_back(ir::NativeAnnotation{
                    std::string(ir::NATIVE_SOURCE_OPENAI),
                    std::string(ir::NATIVE_KIND_DEFER_LOADING),
                    "true",
                    ir::NativeOmission{"defer_loading", std::string(ir::LOSS_DEGRADED), std::string(ir::DEFER_LOADING_LOSS_DETAIL)},
                    std::nullopt,
                });
            }
        }
        tools.push_back(std::move(tool));
        return ok_status();
    }

    // Native tool vs unsupported tool
    bool has_name = t.find("name") && t.find("name")->is_string() && !t.find("name")->as_string().empty();
    bool has_server_label = t.find("server_label") && t.find("server_label")->is_string() && !t.find("server_label")->as_string().empty();
    bool is_known_native = (kind == "web_search" || kind == "file_search" || kind == "code_interpreter" ||
                            kind == "computer" || kind == "computer_use_preview" || kind == "mcp" ||
                            kind == "tool_search" || kind == "image_generation" || kind == "local_shell" ||
                            kind == "shell" || kind == "programmatic_tool_calling" ||
                            kind.rfind("web_search_", 0) == 0 || kind.rfind("file_search_", 0) == 0 ||
                            kind.rfind("computer_", 0) == 0);

    if (has_name || has_server_label || is_known_native) {
        std::string tool_name = has_name ? t.find("name")->as_string() : (has_server_label ? t.find("server_label")->as_string() : kind);
        if (seen_names.count(tool_name)) {
            return invalid_argument("responses: duplicate tool name \"" + tool_name + "\"");
        }
        seen_names.insert(tool_name);

        ir::Tool tool;
        tool.type = "native";
        tool.name = tool_name;
        tool.source = "openai";
        std::string_view slice = t.raw_slice();
        tool.definition = !slice.empty() ? compact_json(slice) : json::serialize(t);
        tools.push_back(std::move(tool));
        return ok_status();
    }

    losses.push_back(make_resp_loss(path, "type",
        ir::LOSS_UNSUPPORTED_SEMANTIC, "Responses tool type \"" + kind + "\" has no IR equivalent"));
    return ok_status();
}

}  // namespace

static StatusOr<Conversion<ir::Request>> decode_request_unchecked(const json::Value& wire,
                                                 const Options& opts) {
    if (!wire.is_object()) return invalid_argument("responses: request must be an object");
    std::vector<ir::Loss> losses;

    ir::Request req;
    const auto* mv = wire.find("model");
    if (!mv || !mv->is_string()) return invalid_argument("responses: request missing model");
    req.model = opts.model_map.map(mv->as_string());
    if (const auto* md = wire.find("metadata"); md && !md->is_null()) {
        if (!md->is_object()) return invalid_argument("responses: metadata must be an object");
        std::map<std::string, std::string> parsed;
        for (const auto& [key, value] : md->as_object()) {
            if (key.empty())
                return invalid_argument("responses: metadata key cannot be empty");
            if (!value.is_string())
                return invalid_argument("responses: metadata." + key + " must be a string");
            parsed.emplace(key, value.as_string());
        }
        if (!parsed.empty()) req.metadata = std::move(parsed);
    }

    if (const auto* inst = wire.find("instructions"); inst && inst->is_string()) {
        req.system.push_back(ir::TextBlock{inst->as_string()});
    }

    std::unordered_set<std::string> seen_names;
    std::vector<ir::Tool> tools;
    if (const auto* tools_val = wire.find("tools"); tools_val && tools_val->is_array()) {
        tools.reserve(tools_val->as_array().size());
        for (std::size_t i = 0; i < tools_val->as_array().size(); ++i) {
            OXA_RETURN_IF_ERROR(decode_responses_tool_item(
                tools_val->as_array()[i],
                {},
                "",
                "",
                "tools[" + std::to_string(i) + "]",
                seen_names,
                tools,
                losses));
        }
    }

    auto [tool_choice, tc_losses] = decode_tool_choice(wire.find("tool_choice"));
    req.tool_choice = std::move(tool_choice);
    losses.insert(losses.end(), tc_losses.begin(), tc_losses.end());
    if (const auto* ptc = wire.find("parallel_tool_calls"); ptc) {
        if (!ptc->is_bool()) return invalid_argument("responses: parallel_tool_calls must be a boolean");
        bool dp = !ptc->as_bool();
        if (!req.tool_choice.has_value()) {
            req.tool_choice = ir::ToolChoice{std::string(ir::TOOL_CHOICE_AUTO), std::nullopt, std::nullopt, dp};
        } else {
            req.tool_choice->disable_parallel = dp;
        }
    }
    if (const auto* pck = wire.find("prompt_cache_key"); pck) {
        if (!pck->is_string()) return invalid_argument("responses: prompt_cache_key must be a string");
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
            return invalid_argument("responses: prompt_cache_options must be an object or null");
        }
        if (pco->is_object()) {
            if (const auto* m = pco->find("mode"); m) {
                if (!m->is_string()) return invalid_argument("responses: prompt_cache_options.mode must be a string");
                if (m->as_string() != "implicit" && m->as_string() != "explicit") {
                    return invalid_argument("responses: prompt_cache_options.mode must be 'implicit' or 'explicit'");
                }
            }
            if (const auto* t = pco->find("ttl"); t) {
                if (!t->is_string()) return invalid_argument("responses: prompt_cache_options.ttl must be a string");
                if (t->as_string() != "30m") {
                    return invalid_argument("responses: prompt_cache_options.ttl must be '30m'");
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

    if (const auto* cm = wire.find("context_management"); cm) {
        if (!cm->is_array()) return invalid_argument("responses: context_management must be an array");
        json::Value kept = json::Value::array();
        std::size_t cm_index = 0;
        for (const auto& entry : cm->as_array()) {
            const std::string path = "context_management[" + std::to_string(cm_index) + "]";
            if (!entry.is_object()) return invalid_argument("responses: " + path + " must be an object");
            const auto* kind = entry.find("type");
            if (!kind || !kind->is_string() || kind->as_string().empty()) {
                return invalid_argument("responses: " + path + ".type is required");
            }
            if (kind->as_string() != "compaction") {
                losses.push_back(make_resp_loss(
                    path + ".type", "type", ir::LOSS_UNMAPPED_VALUE,
                    "unknown context_management type \"" + kind->as_string() + "\""));
                ++cm_index;
                continue;
            }
            json::Value canonical = json::Value::object();
            canonical.set("type", json::Value::string("compaction"));
            if (const auto* threshold = entry.find("compact_threshold")) {
                if (!threshold->is_int()) return invalid_argument("responses: " + path + ".compact_threshold must be an integer");
                if (threshold->as_int() < 1000) return invalid_argument("responses: " + path + ".compact_threshold must be at least 1000");
                canonical.set("compact_threshold", json::Value::integer(threshold->as_int()));
            }
            kept.push_back(std::move(canonical));
            ++cm_index;
        }
        if (!kept.as_array().empty()) {
            req.native.push_back(ir::NativeAnnotation{
                std::string(ir::NATIVE_SOURCE_OPENAI),
                std::string(ir::NATIVE_KIND_CONTEXT_MANAGEMENT),
                json::serialize(kept),
                ir::NativeOmission{
                    "context_management",
                    std::string(ir::LOSS_UNMAPPED_FIELD),
                    std::string(ir::RESPONSES_CONTEXT_MANAGEMENT_LOSS_DETAIL),
                },
                std::nullopt,
            });
        }
    }

    const auto* inp = wire.find("input");
    if (!inp) return invalid_argument("responses: request missing input");

    if (inp->is_string()) {
        req.messages.push_back(ir::Message{std::string(ir::ROLE_USER), {ir::TextBlock{inp->as_string()}}});
    } else if (inp->is_array()) {
        const auto& items = inp->as_array();
        OXA_ASSIGN_OR_RETURN(auto precheck, precheck_apply_patch_pairs(items));
        losses.insert(losses.end(), precheck.losses.begin(), precheck.losses.end());
        auto decode_group = [&](std::size_t source, std::size_t message, std::int64_t content) -> Status {
            const auto& entry = items[source];
            const auto* role = entry.find("role");
            if (!role || !role->is_string() || role->as_string() != "developer") return invalid_argument("responses: input[" + std::to_string(source) + "].role must be developer");
            const auto* item_tools = entry.find("tools");
            if (!item_tools || !item_tools->is_array()) return invalid_argument("responses: input[" + std::to_string(source) + "]: additional_tools requires tools array");
            ir::ToolChangeGroup group;
            group.message_index = message;
            group.content_index = content;
            if (const auto* id = entry.find("id")) {
                if (!id->is_string()) return invalid_argument("responses: additional_tools id must be a string");
                group.id = id->as_string();
            }
            for (const auto& [key, field] : entry.as_object()) if (key != "type" && key != "role" && key != "tools" && key != "id") group.extra.set(key, field);
            std::unordered_set<std::string> names;
            std::vector<ir::Tool> added;
            for (std::size_t j = 0; j < item_tools->as_array().size(); ++j) {
                OXA_RETURN_IF_ERROR(decode_responses_tool_item(item_tools->as_array()[j], {}, "", "", "input[" + std::to_string(source) + "].tools[" + std::to_string(j) + "]", names, added, losses));
            }
            for (auto& tool : added) {
                ir::ToolChange change; change.op = "add"; change.tool = std::move(tool);
                ir::ToolChangePart part; part.type = "tool_change"; part.change = std::move(change);
                group.parts.push_back(std::move(part));
            }
            req.tool_change_groups.push_back(std::move(group));
            return ok_status();
        };
        auto append_markers = [&](const std::vector<std::size_t>& markers, const std::vector<std::size_t>& origins) -> Status {
            for (auto source : markers) {
                std::size_t first = items.size(), position = 0;
                bool found = false;
                for (std::size_t k = 0; k < origins.size(); ++k) if (origins[k] > source && origins[k] < first) { first = origins[k]; position = k; found = true; }
                OXA_RETURN_IF_ERROR(decode_group(source, req.messages.size() + (!found && !origins.empty() ? 1 : 0), found ? static_cast<std::int64_t>(position) : -1));
            }
            return ok_status();
        };
        std::size_t index = 0;
        while (index < items.size()) {
            const auto& item = items[index];
            const auto* type_val = item.find("type");
            std::string kind = type_val && type_val->is_string() ? type_val->as_string() : "";

            if (kind.empty() || kind == "message") {
                const auto* role_val = item.find("role");
                std::string role = role_val && role_val->is_string() ? role_val->as_string() : "";
                if (role == ROLE_SYSTEM || role == ROLE_DEVELOPER) {
                    const std::string item_path = "input[" + std::to_string(index) + "]";
                    OXA_ASSIGN_OR_RETURN(auto phase, decode_message_phase(item, item_path, losses));
                    if (phase) losses.push_back(make_resp_loss(item_path + ".phase", "phase", ir::LOSS_UNMAPPED_FIELD,
                                                               "Responses message phase cannot be carried on system content"));
                    std::string path = item_path + ".content";
                    OXA_ASSIGN_OR_RETURN(auto c_res, decode_content(item.find("content"), path, false));
                    auto [blocks, bl_losses] = std::move(c_res);
                    losses.insert(losses.end(), bl_losses.begin(), bl_losses.end());
                    for (std::size_t child = 0; child < blocks.size(); ++child) {
                        if (auto* tb = std::get_if<ir::TextBlock>(&blocks[child])) {
                            if (role == ROLE_DEVELOPER) tb->role = "developer";
                            req.system.push_back(std::move(*tb));
                        } else {
                            losses.push_back(make_resp_loss(
                                path + "[" + std::to_string(child) + "]", "content", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                "Non-text content cannot be carried in the IR system field."));
                        }
                    }
                    ++index;
                } else if (role == "user") {
                    std::string path = "input[" + std::to_string(index) + "].content";
                    OXA_ASSIGN_OR_RETURN(auto c_res, decode_content(item.find("content"), path));
                    auto [blocks, bl_losses] = std::move(c_res);
                    losses.insert(losses.end(), bl_losses.begin(), bl_losses.end());
                    if (blocks.empty()) blocks.push_back(ir::TextBlock{""});
                    const std::string item_path = "input[" + std::to_string(index) + "]";
                    OXA_ASSIGN_OR_RETURN(auto phase, decode_message_phase(item, item_path, losses));
                    apply_message_phase(blocks, phase, item_path, losses);
                    req.messages.push_back(ir::Message{std::string(ir::ROLE_USER), std::move(blocks)});
                    ++index;
                } else if (role == "assistant") {
                    // Assistant run: collect assistant messages and function_call items
                    std::vector<ir::Block> text_blocks;
                    std::vector<ir::Block> call_blocks;
                    std::vector<std::size_t> text_origins, call_origins, markers;
                    std::size_t previous = index;
                    while (index < items.size()) {
                        text_origins.resize(text_blocks.size(), previous);
                        call_origins.resize(call_blocks.size(), previous);
                        const auto& cur = items[index];
                        const auto* ct = cur.find("type");
                        std::string ckind = ct && ct->is_string() ? ct->as_string() : "";
                        if (is_additional_tools(cur)) {
                            markers.push_back(index);
                            ++index;
                            continue;
                        }
                        previous = index;
                        if (ckind == "reasoning") {
                            auto blocks = decode_reasoning_summary(cur, index, losses);
                            OXA_ASSIGN_OR_RETURN(auto content_blocks,
                                                 decode_reasoning_content(cur, "input[" + std::to_string(index) + "]", losses));
                            blocks.insert(blocks.end(), std::make_move_iterator(content_blocks.begin()),
                                          std::make_move_iterator(content_blocks.end()));
                            text_blocks.insert(text_blocks.end(), std::make_move_iterator(blocks.begin()),
                                               std::make_move_iterator(blocks.end()));
                            OXA_RETURN_IF_ERROR(require_string_ciphertext(
                                cur.find("encrypted_content"), "input[" + std::to_string(index) + "]"));
                            if (const auto* enc = cur.find("encrypted_content"); enc && enc->is_string() && !enc->as_string().empty()) {
                                text_blocks.push_back(ir::EncryptedContentBlock{enc->as_string()});
                            }
                            ++index;
                            continue;
                        }
                        if (ckind == "web_search_call") {
                            OXA_ASSIGN_OR_RETURN(auto block, decode_web_search_item(cur, "input[" + std::to_string(index) + "]", losses));
                            call_blocks.push_back(std::move(block));
                            ++index;
                            continue;
                        }
                        if (ckind == "apply_patch_call") {
                            if (precheck.dropped.count(index)) {
                                ++index;
                                continue;
                            }
                            if (precheck.decoded_calls.count(index)) {
                                call_blocks.push_back(precheck.decoded_calls.at(index));
                            }
                            ++index;
                            continue;
                        }
                        if (ckind == "function_call" || ckind == "custom_tool_call") {
                            OXA_ASSIGN_OR_RETURN(ir::Block call, decode_tool_call_item(cur, ckind == "custom_tool_call"));
                            call_blocks.push_back(std::move(call));
                            ++index;
                            continue;
                        }
                        if ((ckind.empty() || ckind == "message")) {
                            const auto* cr = cur.find("role");
                            std::string crole = cr && cr->is_string() ? cr->as_string() : "";
                            if (crole == "assistant") {
                                std::string path = "input[" + std::to_string(index) + "].content";
                                OXA_ASSIGN_OR_RETURN(auto c_res, decode_content(cur.find("content"), path, false));
                                auto [blocks, bl_losses] = std::move(c_res);
                                losses.insert(losses.end(), bl_losses.begin(), bl_losses.end());
                                const std::string item_path = "input[" + std::to_string(index) + "]";
                                OXA_ASSIGN_OR_RETURN(auto phase, decode_message_phase(cur, item_path, losses));
                                apply_message_phase(blocks, phase, item_path, losses);
                                text_blocks.insert(text_blocks.end(), std::make_move_iterator(blocks.begin()),
                                                   std::make_move_iterator(blocks.end()));
                                ++index;
                                continue;
                            }
                        }
                        break;
                    }
                    text_origins.resize(text_blocks.size(), previous);
                    call_origins.resize(call_blocks.size(), previous);
                    text_origins.insert(text_origins.end(), call_origins.begin(), call_origins.end());
                    OXA_RETURN_IF_ERROR(append_markers(markers, text_origins));
                    text_blocks.insert(text_blocks.end(), std::make_move_iterator(call_blocks.begin()),
                                       std::make_move_iterator(call_blocks.end()));
                    if (!text_blocks.empty()) {
                        req.messages.push_back(ir::Message{std::string(ir::ROLE_ASSISTANT), std::move(text_blocks)});
                    }
                } else {
                    return invalid_argument("responses: input[" + std::to_string(index) + "]: unknown role \"" + role + "\"");
                }
            } else if (kind == "function_call" || kind == "custom_tool_call" || kind == "reasoning" || kind == "apply_patch_call" || kind == "web_search_call") {
                // Standalone reasoning/function_call items start an assistant run
                std::vector<ir::Block> text_blocks;
                std::vector<ir::Block> call_blocks;
                std::vector<std::size_t> text_origins, call_origins, markers;
                std::size_t previous = index;
                while (index < items.size()) {
                    text_origins.resize(text_blocks.size(), previous);
                    call_origins.resize(call_blocks.size(), previous);
                    const auto& cur = items[index];
                    const auto* ct = cur.find("type");
                    std::string ckind = ct && ct->is_string() ? ct->as_string() : "";
                    if (is_additional_tools(cur)) {
                        markers.push_back(index);
                        ++index;
                        continue;
                    }
                    previous = index;
                    if (ckind == "reasoning") {
                        auto blocks = decode_reasoning_summary(cur, index, losses);
                        OXA_ASSIGN_OR_RETURN(auto content_blocks,
                                             decode_reasoning_content(cur, "input[" + std::to_string(index) + "]", losses));
                        blocks.insert(blocks.end(), std::make_move_iterator(content_blocks.begin()),
                                      std::make_move_iterator(content_blocks.end()));
                        text_blocks.insert(text_blocks.end(), std::make_move_iterator(blocks.begin()),
                                           std::make_move_iterator(blocks.end()));
                        OXA_RETURN_IF_ERROR(require_string_ciphertext(
                            cur.find("encrypted_content"), "input[" + std::to_string(index) + "]"));
                        if (const auto* enc = cur.find("encrypted_content"); enc && enc->is_string() && !enc->as_string().empty()) {
                            text_blocks.push_back(ir::EncryptedContentBlock{enc->as_string()});
                        }
                        ++index;
                        continue;
                    }
                    if (ckind == "web_search_call") {
                        OXA_ASSIGN_OR_RETURN(auto block, decode_web_search_item(cur, "input[" + std::to_string(index) + "]", losses));
                        call_blocks.push_back(std::move(block));
                        ++index;
                        continue;
                    }
                    if (ckind == "apply_patch_call") {
                        if (precheck.dropped.count(index)) {
                            ++index;
                            continue;
                        }
                        if (precheck.decoded_calls.count(index)) {
                            call_blocks.push_back(precheck.decoded_calls.at(index));
                        }
                        ++index;
                        continue;
                    }
                    if (ckind == "function_call" || ckind == "custom_tool_call") {
                        OXA_ASSIGN_OR_RETURN(ir::Block call, decode_tool_call_item(cur, ckind == "custom_tool_call"));
                        call_blocks.push_back(std::move(call));
                        ++index;
                        continue;
                    }
                    if (ckind.empty() || ckind == "message") {
                        const auto* cr = cur.find("role");
                        std::string crole = cr && cr->is_string() ? cr->as_string() : "";
                        if (crole == "assistant") {
                            std::string path = "input[" + std::to_string(index) + "].content";
                            OXA_ASSIGN_OR_RETURN(auto c_res, decode_content(cur.find("content"), path, false));
                            auto [blocks, bl_losses] = std::move(c_res);
                            losses.insert(losses.end(), bl_losses.begin(), bl_losses.end());
                            const std::string item_path = "input[" + std::to_string(index) + "]";
                            OXA_ASSIGN_OR_RETURN(auto phase, decode_message_phase(cur, item_path, losses));
                            apply_message_phase(blocks, phase, item_path, losses);
                            text_blocks.insert(text_blocks.end(), std::make_move_iterator(blocks.begin()),
                                               std::make_move_iterator(blocks.end()));
                            ++index;
                            continue;
                        }
                    }
                    break;
                }
                text_origins.resize(text_blocks.size(), previous);
                call_origins.resize(call_blocks.size(), previous);
                text_origins.insert(text_origins.end(), call_origins.begin(), call_origins.end());
                OXA_RETURN_IF_ERROR(append_markers(markers, text_origins));
                text_blocks.insert(text_blocks.end(), std::make_move_iterator(call_blocks.begin()),
                                   std::make_move_iterator(call_blocks.end()));
                if (!text_blocks.empty()) {
                    req.messages.push_back(ir::Message{std::string(ir::ROLE_ASSISTANT), std::move(text_blocks)});
                }
            } else if (kind == "function_call_output" || kind == "custom_tool_call_output" || kind == "apply_patch_call_output") {
                // Mixed result runs retain the source order and the call category.
                std::vector<ir::Block> tr_blocks;
                std::vector<std::size_t> result_origins, markers;
                std::size_t previous = index;
                while (index < items.size()) {
                    result_origins.resize(tr_blocks.size(), previous);
                    const auto& cur = items[index];
                    const auto* ct = cur.find("type");
                    std::string ckind = ct && ct->is_string() ? ct->as_string() : "";
                    if (is_additional_tools(cur)) {
                        markers.push_back(index);
                        ++index;
                        continue;
                    }
                    previous = index;
                    if (ckind != "function_call_output" && ckind != "custom_tool_call_output" && ckind != "apply_patch_call_output") break;
                    if (ckind == "apply_patch_call_output") {
                        if (precheck.dropped.count(index)) {
                            ++index;
                            continue;
                        }
                        if (precheck.decoded_results.count(index)) {
                            tr_blocks.push_back(precheck.decoded_results.at(index));
                        }
                        ++index;
                        continue;
                    }
                    const auto* cid = cur.find("call_id");
                    if (!cid || !cid->is_string() || cid->as_string().empty())
                        return invalid_argument("responses: call output requires non-empty call_id");
                    const auto* ov = cur.find("output");
                    if (ckind == "custom_tool_call_output") {
                        if (!ov) return invalid_argument("responses: custom_tool_call_output requires output");
                        OXA_ASSIGN_OR_RETURN(auto output, decode_custom_output(*ov,
                            "input[" + std::to_string(index) + "].output", losses));
                        tr_blocks.push_back(ir::CustomToolResultBlock{cid->as_string(), std::move(output)});
                    } else {
                        ir::ToolResultBlock tr; tr.tool_use_id = cid->as_string();
                        if (!ov || ov->is_string()) {
                            std::string text = ov && ov->is_string() ? ov->as_string() : "";
                            tr.content.push_back(ir::BlockHolder{ir::TextBlock{std::move(text)}});
                        } else if (ov->is_array()) {
                            const auto& arr = ov->as_array();
                            for (std::size_t pidx = 0; pidx < arr.size(); ++pidx) {
                                const auto& part = arr[pidx];
                                const std::string ppath = "input[" + std::to_string(index) + "].output[" + std::to_string(pidx) + "]";
                                if (!part.is_object()) return invalid_argument("responses: " + ppath + " must be an object");
                                const auto* pt = part.find("type");
                                const std::string pkind = pt && pt->is_string() ? pt->as_string() : "";
                                if (pkind == "input_text") {
                                    const auto* txt = part.find("text");
                                    tr.content.push_back(ir::BlockHolder{ir::TextBlock{txt && txt->is_string() ? txt->as_string() : ""}});
                                } else if (pkind == "input_audio") {
                                    OXA_ASSIGN_OR_RETURN(auto audio, decode_resp_audio(part, ppath, losses));
                                    if (audio.has_value()) tr.content.push_back(ir::BlockHolder{std::move(*audio)});
                                } else {
                                    losses.push_back(make_resp_loss(ppath, "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                                                    "function tool output content is not supported"));
                                }
                            }
                        } else {
                            return invalid_argument("responses: function_call_output must be a string or array");
                        }
                        tr_blocks.push_back(std::move(tr));
                    }
                    ++index;
                }
                result_origins.resize(tr_blocks.size(), previous);
                OXA_RETURN_IF_ERROR(append_markers(markers, result_origins));
                if (!tr_blocks.empty()) {
                    req.messages.push_back(ir::Message{std::string(ir::ROLE_USER), std::move(tr_blocks)});
                }
            } else if (kind == "compaction") {
                const std::string path = "input[" + std::to_string(index) + "]";
                const auto* cipher = item.find("encrypted_content");
                if (!cipher || !cipher->is_string() || cipher->as_string().empty()) {
                    return invalid_argument("responses: " + path + ".encrypted_content is required");
                }
                ir::CompactionItem checkpoint;
                checkpoint.encrypted_content = cipher->as_string();
                checkpoint.after_message = static_cast<std::int64_t>(req.messages.size()) - 1;
                if (const auto* id = item.find("id")) {
                    if (!id->is_string()) return invalid_argument("responses: " + path + ".id must be a string");
                    checkpoint.id = id->as_string();
                }
                if (const auto* created = item.find("created_by")) {
                    if (!created->is_string()) return invalid_argument("responses: " + path + ".created_by must be a string");
                    checkpoint.created_by = created->as_string();
                }
                req.compaction_items.push_back(std::move(checkpoint));
                ++index;
            } else if (kind == "additional_tools") {
                OXA_RETURN_IF_ERROR(decode_group(index, req.messages.size(), -1));
                ++index;
            } else {
                losses.push_back(make_resp_loss(
                    "input[" + std::to_string(index) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                    "Responses input item type \"" + kind + "\" has no IR equivalent"));
                ++index;
            }
        }
    }

    if (req.messages.empty()) {
        if (req.system.empty()) {
            return invalid_argument("responses: request carries no conversation input");
        }
        req.messages.push_back(ir::Message{std::string(ir::ROLE_USER), {ir::TextBlock{""}}});
        losses.push_back(make_resp_loss(
            "input", "input", ir::LOSS_DEGRADED,
            "An empty user message was added because the IR requires at least one conversation message."));
    }

    if (!tools.empty()) req.tools = std::move(tools);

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
    if (const auto* mo = wire.find("max_output_tokens"); mo && mo->is_int()) {
        params.max_tokens = mo->as_int();
        has_params = true;
    }
    if (const auto* reasoning = wire.find("reasoning"); reasoning && !reasoning->is_null()) {
        std::string effort;
        if (reasoning->is_string()) {
            effort = reasoning->as_string();
        } else if (reasoning->is_object()) {
            if (reasoning->find("summary") != nullptr) {
                losses.push_back(make_resp_loss(
                    "reasoning.summary", "summary", ir::LOSS_UNMAPPED_FIELD,
                    "Responses reasoning summary preference has no IR equivalent"));
            }
            for (const auto& [key, value] : reasoning->as_object()) {
                if (key == "effort" || key == "summary") continue;
                (void)value;
                losses.push_back(make_resp_loss(
                    "reasoning." + key, key, ir::LOSS_UNMAPPED_FIELD,
                    "Responses reasoning property has no IR equivalent"));
            }
            if (const auto* effort_value = reasoning->find("effort"); effort_value && !effort_value->is_null()) {
                if (!effort_value->is_string()) {
                    return invalid_argument("responses: reasoning.effort must be a string");
                }
                effort = effort_value->as_string();
            }
        } else {
            return invalid_argument("responses: reasoning must be an object or string");
        }
        if (!effort.empty()) {
            if (effort == ir::REASONING_EFFORT_MINIMAL || effort == ir::REASONING_EFFORT_LOW ||
                effort == ir::REASONING_EFFORT_MEDIUM || effort == ir::REASONING_EFFORT_HIGH ||
                effort == ir::REASONING_EFFORT_XHIGH || effort == ir::REASONING_EFFORT_MAX) {
                params.reasoning_effort = effort;
                has_params = true;
            } else {
                losses.push_back(make_resp_loss(
                    "reasoning.effort", "effort", ir::LOSS_UNMAPPED_VALUE,
                    "unknown reasoning effort value \"" + effort + "\""));
            }
        }
    }
    if (const auto* text = wire.find("text"); text != nullptr && text->is_object()) {
        if (const auto* verb_val = text->find("verbosity"); verb_val && !verb_val->is_null()) {
            if (!verb_val->is_string()) {
                return invalid_argument("responses: text.verbosity must be a string");
            }
            const std::string val = verb_val->as_string();
            if (val == "low" || val == "medium" || val == "high") {
                params.verbosity = val;
                has_params = true;
            } else {
                losses.push_back(make_resp_loss("text.verbosity", "verbosity", ir::LOSS_UNMAPPED_VALUE, "unknown output verbosity"));
            }
        }
        if (const auto* format = text->find("format"); format != nullptr) {
            OXA_ASSIGN_OR_RETURN(auto decoded_format, decode_text_format(*format, losses));
            if (decoded_format.has_value()) {
                params.response_format = std::move(*decoded_format);
                has_params = true;
            }
        }
    }
    if (const auto* tl = wire.find("top_logprobs"); tl && !tl->is_null()) {
        if (!tl->is_int()) return invalid_argument("responses: top_logprobs must be an integer");
        if (tl->as_int() < 0) return invalid_argument("responses: top_logprobs must be a non-negative integer");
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
        wire_json, {{"text", "format", "schema"}, {"tools", "parameters"}, {"tools", "tools", "parameters"}}));
    return decode_request(v, opts);
}

inline bool parse_container_json_string(std::string_view text, std::size_t& pos, std::string& out) {
    if (pos >= text.size() || text[pos] != '"') return false;
    ++pos;
    const std::size_t start = pos;
    while (pos < text.size()) {
        const unsigned char c = static_cast<unsigned char>(text[pos]);
        if (c == '"') {
            out.assign(text.substr(start, pos - start));
            ++pos;
            return true;
        }
        if (c == '\\' || c < 0x20) return false;
        ++pos;
    }
    return false;
}

// Fast path for the canonical annotation text produced by
// serialize_container_path; any other shape or escaping falls back to the
// general JSON parser.
inline std::optional<std::vector<ContainerEntry>> parse_container_path_fast(std::string_view value) {
    constexpr std::string_view kPrefix = "{\"path\":[";
    constexpr std::string_view kTypeKey = "{\"type\":";
    constexpr std::string_view kNameKey = ",\"name\":";
    constexpr std::string_view kDescKey = ",\"description\":";
    if (!value.starts_with(kPrefix) || !value.ends_with("]}")) return std::nullopt;
    std::size_t pos = kPrefix.size();
    const std::size_t limit = value.size() - 2;
    std::vector<ContainerEntry> res;
    while (pos < limit) {
        if (value.substr(pos, kTypeKey.size()) != kTypeKey) return std::nullopt;
        pos += kTypeKey.size();
        std::string typ;
        std::string nm;
        if (!parse_container_json_string(value, pos, typ)) return std::nullopt;
        if (value.substr(pos, kNameKey.size()) != kNameKey) return std::nullopt;
        pos += kNameKey.size();
        if (!parse_container_json_string(value, pos, nm)) return std::nullopt;
        std::optional<std::string> desc;
        if (value.substr(pos, kDescKey.size()) == kDescKey) {
            pos += kDescKey.size();
            std::string text;
            if (!parse_container_json_string(value, pos, text)) return std::nullopt;
            desc = std::move(text);
        }
        if (pos >= limit || value[pos] != '}') return std::nullopt;
        ++pos;
        res.push_back(ContainerEntry{std::move(typ), std::move(nm), std::move(desc)});
        if (pos == limit) break;
        if (value[pos] != ',') return std::nullopt;
        ++pos;
    }
    if (res.empty()) return std::nullopt;
    return res;
}

inline std::optional<std::vector<ContainerEntry>> parse_container_path(const ir::Tool& tool) {
    for (const auto& ann : tool.native) {
        if (ann.source == "openai" && ann.kind == "container") {
            if (auto fast = parse_container_path_fast(ann.value); fast.has_value()) return fast;
            auto parsed = json::parse(ann.value);
            if (parsed.ok() && parsed->is_object() && parsed->find("path") && parsed->find("path")->is_array()) {
                std::vector<ContainerEntry> res;
                for (const auto& item : parsed->find("path")->as_array()) {
                    if (item.is_object()) {
                        std::string typ = item.find("type") && item.find("type")->is_string() ? item.find("type")->as_string() : "";
                        std::string nm = item.find("name") && item.find("name")->is_string() ? item.find("name")->as_string() : "";
                        std::optional<std::string> desc;
                        if (const auto* dv = item.find("description"); dv && dv->is_string()) {
                            desc = dv->as_string();
                        }
                        res.push_back(ContainerEntry{std::move(typ), std::move(nm), std::move(desc)});
                    }
                }
                if (!res.empty()) return res;
            }
            std::string single = ann.value;
            if (single.size() >= 2 && single.front() == '"' && single.back() == '"') {
                single = single.substr(1, single.size() - 2);
            }
            if (!single.empty()) {
                auto dot_idx = tool.name.find('.');
                std::string nm = dot_idx != std::string::npos ? tool.name.substr(0, dot_idx) : tool.name;
                return std::vector<ContainerEntry>{ContainerEntry{std::move(single), std::move(nm), std::nullopt}};
            }
        }
    }
    return std::nullopt;
}

static bool same_container_entry(const ContainerEntry& a, const ContainerEntry& b) {
    return a.type == b.type && a.name == b.name && a.description == b.description;
}

static json::Value container_child(const ir::Tool& sub, const std::string& prefix) {
    std::string stripped_name;
    if (sub.name.starts_with(prefix)) {
        stripped_name = sub.name.substr(prefix.size());
    } else {
        auto last_dot = sub.name.rfind('.');
        stripped_name = last_dot != std::string::npos ? sub.name.substr(last_dot + 1) : sub.name;
    }
    bool has_defer = false;
    for (const auto& ann : sub.native) {
        if (ann.kind == "defer_loading" && ann.value == "true") has_defer = true;
    }
    if (sub.type == "custom") {
        json::Value ct = json::Value::object();
        ct.set("type", json::Value::string("custom"));
        ct.set("name", json::Value::string(stripped_name));
        if (sub.has_description && !sub.description.empty()) ct.set("description", json::Value::string(sub.description));
        if (sub.format.has_value()) ct.set("format", *sub.format);
        if (has_defer) ct.set("defer_loading", json::Value::boolean(true));
        return ct;
    }
    json::Value ft = json::Value::object();
    ft.set("type", json::Value::string("function"));
    ft.set("name", json::Value::string(stripped_name));
    if (sub.has_description && !sub.description.empty()) ft.set("description", json::Value::string(sub.description));
    ft.set("parameters", sub.input_schema.is_null() ? json::Value::object() : sub.input_schema);
    if (sub.strict.has_value()) ft.set("strict", json::Value::boolean(*sub.strict));
    if (has_defer) ft.set("defer_loading", json::Value::boolean(true));
    return ft;
}

// Grouping compares whole path entries, never the name alone: a tool whose
// path ends at `depth` renders as a direct child of that container, and tools
// sharing the next entry recurse into a nested container built from their
// full path. Every tool renders exactly once, in encounter order (N-R-15).
// Container paths are parsed once per tool at the entry point and looked up
// by index here, so nesting depth never re-parses annotations.
static json::Value build_nested_container(
    const ContainerEntry& curr,
    const std::string& prefix,
    std::size_t depth,
    const std::vector<ir::Tool>& tools,
    const std::vector<const std::vector<ContainerEntry>*>& paths,
    std::size_t start,
    std::size_t count) {
    json::Value child_tools = json::Value::array();
    std::size_t k = 0;
    while (k < count) {
        const auto* sub_path = paths[start + k];
        if (sub_path == nullptr || sub_path->size() <= depth + 1) {
            child_tools.push_back(container_child(tools[start + k], prefix));
            k++;
            continue;
        }
        const ContainerEntry& next_entry = (*sub_path)[depth + 1];
        std::size_t m = k;
        while (m < count) {
            const auto* p = paths[start + m];
            if (p == nullptr || p->size() <= depth + 1 || !same_container_entry((*p)[depth + 1], next_entry)) break;
            m++;
        }
        const std::string next_prefix = prefix + next_entry.name + ".";
        child_tools.push_back(build_nested_container(
            next_entry, next_prefix, depth + 1, tools, paths, start + k, m - k));
        k = m;
    }
    json::Value obj = json::Value::object();
    obj.set("type", json::Value::string(curr.type));
    obj.set("name", json::Value::string(curr.name));
    if (curr.description.has_value()) {
        obj.set("description", json::Value::string(*curr.description));
    }
    obj.set("tools", std::move(child_tools));
    return obj;
}

static json::Value encode_responses_grouped_tools(
    const std::vector<ir::Tool>& tools,
    std::vector<ir::Loss>& losses) {
    // Tools nested in the same container share one identical annotation
    // payload; parse each distinct payload once and point at the cached path.
    std::deque<std::vector<ContainerEntry>> cached_paths;
    std::map<std::string_view, const std::vector<ContainerEntry>*> path_cache;
    std::vector<const std::vector<ContainerEntry>*> paths(tools.size(), nullptr);
    for (std::size_t idx = 0; idx < tools.size(); ++idx) {
        const auto& candidate = tools[idx];
        if (candidate.type == "native" || candidate.type == ir::TOOL_TYPE_APPLY_PATCH) continue;
        for (const auto& ann : candidate.native) {
            if (ann.source == "openai" && ann.kind == "container") {
                if (!ann.value.empty()) {
                    if (auto it = path_cache.find(ann.value); it != path_cache.end()) {
                        paths[idx] = it->second;
                        break;
                    }
                    if (auto fast = parse_container_path_fast(ann.value); fast.has_value()) {
                        cached_paths.push_back(std::move(*fast));
                        const auto* stored = &cached_paths.back();
                        path_cache.emplace(ann.value, stored);
                        paths[idx] = stored;
                        break;
                    }
                }
                break;
            }
        }
        if (paths[idx] == nullptr) {
            auto parsed = parse_container_path(candidate);
            if (parsed.has_value() && !parsed->empty()) {
                cached_paths.push_back(std::move(*parsed));
                paths[idx] = &cached_paths.back();
            }
        }
    }
    json::Value out = json::Value::array();
    std::size_t i = 0;
    while (i < tools.size()) {
        const auto& tool = tools[i];
        if (tool.type == "native") {
            if (tool.source.has_value() && *tool.source == "openai") {
                auto val = json::parse(tool.definition.value_or("{}"));
                if (val.ok()) {
                    out.push_back(val.value());
                } else {
                    out.push_back(json::Value::raw(tool.definition.value_or("{}")));
                }
            } else {
                losses.push_back(make_resp_loss(
                    "tools[" + std::to_string(i) + "]", "type",
                    ir::LOSS_UNSUPPORTED_SEMANTIC,
                    "native tool \"" + tool.name + "\" from \"" + tool.source.value_or("") + "\" cannot be represented by the target protocol"));
            }
            ++i;
            continue;
        }

        if (tool.type == ir::TOOL_TYPE_APPLY_PATCH) {
            json::Value tw = json::Value::object();
            tw.set("type", json::Value::string("apply_patch"));
            out.push_back(std::move(tw));
            ++i;
            continue;
        }

        const auto* container_path = paths[i];
        auto dot_idx = tool.name.find('.');
        if (container_path != nullptr && !container_path->empty()) {
            const ContainerEntry& root = (*container_path)[0];
            std::size_t j = i;
            while (j < tools.size()) {
                const auto& next_tool = tools[j];
                if (next_tool.type == "native" || next_tool.type == "apply_patch") break;
                const auto* next_path = paths[j];
                if (next_path == nullptr || next_path->empty() || !same_container_entry((*next_path)[0], root)) break;
                j++;
            }
            const std::string root_prefix = root.name + ".";
            out.push_back(build_nested_container(root, root_prefix, 0, tools, paths, i, j - i));
            i = j;
            continue;
        } else if (dot_idx != std::string::npos) {
            std::string prefix = tool.name.substr(0, dot_idx);
            std::size_t j = i;
            while (j < tools.size()) {
                const auto& next_tool = tools[j];
                if (next_tool.type == "native" || next_tool.type == "apply_patch") break;
                if (!next_tool.name.starts_with(prefix + ".")) break;
                j++;
            }
            const ContainerEntry synth{"namespace", prefix, std::nullopt};
            const std::string root_prefix = prefix + ".";
            out.push_back(build_nested_container(synth, root_prefix, 0, tools, paths, i, j - i));
            i = j;
            continue;
        }

        bool has_defer = false;
        for (const auto& ann : tool.native) {
            if (ann.kind == "defer_loading" && ann.value == "true") {
                has_defer = true;
                break;
            }
        }
        json::Value tw = json::Value::object();
        if (tool.type == "custom") {
            tw.set("type", json::Value::string("custom"));
            tw.set("name", json::Value::string(tool.name));
            if (tool.has_description) tw.set("description", json::Value::string(tool.description));
            if (tool.format.has_value()) tw.set("format", *tool.format);
            if (has_defer) tw.set("defer_loading", json::Value::boolean(true));
        } else {
            tw.set("type", json::Value::string("function"));
            tw.set("name", json::Value::string(tool.name));
            if (tool.has_description && !tool.description.empty()) {
                tw.set("description", json::Value::string(tool.description));
            }
            // Keep each schema number's source token for JSON text output.
            tw.set("parameters", !tool.input_schema.is_null() && tool.input_schema.is_object() ? json::detail::preserve_schema_numbers(tool.input_schema) : (tool.input_schema.is_null() ? json::Value::object() : tool.input_schema));
            if (tool.strict.has_value()) tw.set("strict", json::Value::boolean(*tool.strict));
            if (has_defer) tw.set("defer_loading", json::Value::boolean(true));
        }
        out.push_back(std::move(tw));
        ++i;
    }
    return out;
}

struct ReasoningWire {
    json::Value summary = json::Value::array();
    json::Value content = json::Value::array();
    std::string cipher;
};

struct ReasoningBuilder {
    std::vector<ReasoningWire> items;
    bool cur_closed = true;

    void add_thinking(json::Value part, bool content = false) {
        if (cur_closed || items.empty()) {
            items.push_back(ReasoningWire{});
            cur_closed = false;
        }
        if (content) items.back().content.push_back(std::move(part));
        else items.back().summary.push_back(std::move(part));
    }

    void add_cipher(std::string cipher) {
        if (cur_closed || items.empty()) {
            items.push_back(ReasoningWire{});
        }
        items.back().cipher = std::move(cipher);
        cur_closed = true;
    }
};

StatusOr<Conversion<json::Value>> encode_request(const ir::Request& req,
                                                 const Options& opts) {
    if (ir::has_running_tool_results(req)) {
        return invalid_argument("responses: async tool result \"running\" has no equivalent on the target face (spec/12 N-AN-24)");
    }
    OXA_RETURN_IF_ERROR(ir::validate_tool_availability(req));
    OXA_RETURN_IF_ERROR(ir::validate_tool_strict(req));
    for (std::size_t i = 0; i < req.messages.size(); ++i) {
        for (std::size_t j = 0; j < req.messages[i].content.size(); ++j) {
            OXA_RETURN_IF_ERROR(ir::validate_block_standard_fields(
                req.messages[i].content[j], "messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "]"));
        }
    }
    std::vector<ir::Loss> losses;
    json::Value out = json::Value::object();
    out.set("model", json::Value::string(opts.model_map.map(req.model)));
    if (req.metadata.has_value() && !req.metadata->empty()) {
        json::Value md = json::Value::object();
        for (const auto& [key, value] : *req.metadata) {
            if (key.empty()) return invalid_argument("responses: metadata key cannot be empty");
            md.set(key, json::Value::string(value));
        }
        out.set("metadata", std::move(md));
    }

    std::vector<json::Value> leading_system_items;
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
        auto system_item_content = [](const ir::SystemBlock& s) -> json::Value {
            if (auto pcb = ir::openai_breakpoint_wire(s.native)) {
                json::Value parts = json::Value::array();
                json::Value part = json::Value::object();
                part.set("type", json::Value::string("input_text"));
                part.set("text", json::Value::string(s.text));
                part.set("prompt_cache_breakpoint", std::move(*pcb));
                parts.push_back(std::move(part));
                return parts;
            }
            return json::Value::string(s.text);
        };
        if (has_breakpoint) {
            // Breakpoints cannot survive the instructions string; render every
            // block as its own input item (spec/15 §3.7 shorthand protection).
            for (const auto& s : req.system) {
                json::Value item = json::Value::object();
                item.set("role", json::Value::string(s.role == "developer" ? "developer" : "system"));
                item.set("content", system_item_content(s));
                leading_system_items.push_back(std::move(item));
            }
        } else if (!has_developer) {
            std::string inst;
            for (const auto& s : req.system) inst += s.text;
            out.set("instructions", json::Value::string(std::move(inst)));
        } else {
            std::size_t index = 0;
            if (req.system[0].role != "developer") {
                std::string inst;
                while (index < req.system.size() && req.system[index].role != "developer") {
                    inst += req.system[index].text;
                    ++index;
                }
                out.set("instructions", json::Value::string(std::move(inst)));
            }
            while (index < req.system.size()) {
                json::Value item = json::Value::object();
                item.set("role", json::Value::string(req.system[index].role == "developer" ? "developer" : "system"));
                item.set("content", json::Value::string(req.system[index].text));
                leading_system_items.push_back(std::move(item));
                ++index;
            }
        }
    }

    bool all_tools_dropped = false;
    if (req.tools.has_value() && !req.tools->empty()) {
        json::Value tools_arr = encode_responses_grouped_tools(*req.tools, losses);
        all_tools_dropped = tools_arr.as_array().empty();
        if (!tools_arr.as_array().empty()) {
            out.set("tools", std::move(tools_arr));
        }
    }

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
        bool is_openai_native = false;
        if (req.tools.has_value()) {
            for (const auto& t : *req.tools) {
                if (t.type == "native" && t.name == cname && t.source.has_value() && *t.source == "openai") {
                    is_openai_native = true;
                    break;
                }
            }
        }
        if (is_native && !is_openai_native) {
            native_named_choice_dropped = true;
        }
    }

    if (req.tool_choice.has_value() && req.tool_choice->mode == "any" && all_tools_dropped) {
        losses.push_back(make_resp_loss(
            "tool_choice", "tool_choice", ir::LOSS_UNSUPPORTED_SEMANTIC,
            "all tool declarations were dropped"));
    } else if (native_named_choice_dropped) {
        losses.push_back(make_resp_loss(
            "tool_choice", "tool_choice", ir::LOSS_UNSUPPORTED_SEMANTIC,
            "native tool choice \"" + *req.tool_choice->name + "\" cannot be represented by the target protocol"));
    } else if (req.tool_choice.has_value()) {
        const auto& tc = *req.tool_choice;
        if (tc.mode == ir::TOOL_CHOICE_AUTO) {
            out.set("tool_choice", json::Value::string("auto"));
        } else if (tc.mode == ir::TOOL_CHOICE_NONE) {
            out.set("tool_choice", json::Value::string("none"));
        } else if (tc.mode == ir::TOOL_CHOICE_ANY) {
            out.set("tool_choice", json::Value::string("required"));
        } else if (tc.mode == ir::TOOL_CHOICE_TOOL) {
            if (tc.tool_type.has_value() && *tc.tool_type == ir::TOOL_TYPE_APPLY_PATCH) {
                json::Value tco = json::Value::object();
                tco.set("type", json::Value::string("apply_patch"));
                out.set("tool_choice", std::move(tco));
            } else if (tc.name.has_value() && !tc.name->empty()) {
                json::Value tco = json::Value::object();
                const bool custom = tc.tool_type.has_value() && *tc.tool_type == "custom";
                tco.set("type", json::Value::string(custom ? "custom" : "function"));
                auto dot_idx = tc.name->find('.');
                if (dot_idx != std::string::npos) {
                    tco.set("namespace", json::Value::string(tc.name->substr(0, dot_idx)));
                    tco.set("name", json::Value::string(tc.name->substr(dot_idx + 1)));
                } else {
                    tco.set("name", json::Value::string(*tc.name));
                }
                out.set("tool_choice", std::move(tco));
            } else {
                losses.push_back(make_resp_loss("tool_choice", "tool_choice",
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

    for (std::size_t mi = 0; mi < req.messages.size(); ++mi) for (std::size_t bi = 0; bi < req.messages[mi].content.size(); ++bi) {
        if (std::holds_alternative<ir::CompactionBlock>(req.messages[mi].content[bi])) losses.push_back(make_resp_loss("messages[" + std::to_string(mi) + "].content[" + std::to_string(bi) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC, "Anthropic compaction block cannot be represented on the target face"));
    }
    for (const auto& checkpoint : req.compaction_items) {
        if (checkpoint.encrypted_content.empty()) {
            return invalid_argument("responses: compaction item encrypted_content is required");
        }
        if (checkpoint.after_message < -1 || checkpoint.after_message >= static_cast<std::int64_t>(req.messages.size())) {
            return invalid_argument("responses: compaction_items after_message is out of range");
        }
    }
    std::vector<json::Value> items = std::move(leading_system_items);
    auto append_compaction = [&](std::int64_t after) {
        for (const auto& checkpoint : req.compaction_items) {
            if (checkpoint.after_message != after) continue;
            json::Value item = json::Value::object();
            item.set("type", json::Value::string(std::string(ITEM_TYPE_COMPACTION)));
            item.set("encrypted_content", json::Value::string(checkpoint.encrypted_content));
            if (!checkpoint.id.empty()) item.set("id", json::Value::string(checkpoint.id));
            if (!checkpoint.created_by.empty()) item.set("created_by", json::Value::string(checkpoint.created_by));
            items.push_back(std::move(item));
        }
    };
    append_compaction(-1);
    for (const auto& group : req.tool_change_groups) {
        if (group.message_index > req.messages.size() || group.content_index < -1 ||
            (group.content_index >= 0 && (group.message_index >= req.messages.size() || static_cast<std::size_t>(group.content_index) > req.messages[group.message_index].content.size()))) return invalid_argument("responses: invalid tool change group position");
    }
    auto emit_groups = [&](std::size_t message_index, std::int64_t content_index) -> Status {
        for (std::size_t gi = 0; gi < req.tool_change_groups.size(); ++gi) {
            const auto& group = req.tool_change_groups[gi];
            if (group.message_index != message_index || group.content_index != content_index) continue;
            std::vector<ir::Tool> tools;
            for (std::size_t pi = 0; pi < group.parts.size(); ++pi) {
                const auto& part = group.parts[pi];
                if (part.type == "tool_change" && part.change && part.change->op == "add" && part.change->tool &&
                    (part.change->tool->type != "native" || part.change->tool->source == "openai")) {
                    const auto base = "tool_change_groups[" + std::to_string(gi) + "].parts[" + std::to_string(pi) + "].change";
                    for (std::size_t k = 0; k < part.change->native.size(); ++k) {
                        const auto& annotation = part.change->native[k];
                        if (annotation.source != "anthropic" && annotation.source != "openai") losses.push_back(make_resp_loss(base + ".native[" + std::to_string(k) + "]", "source", ir::LOSS_UNSUPPORTED_SEMANTIC, ""));
                        if (annotation.source == "anthropic" && annotation.kind == "cache_control") losses.push_back(make_resp_loss(base + ".native[" + std::to_string(k) + "]", "cache_control", ir::LOSS_UNMAPPED_FIELD, "anthropic-native cache breakpoint; the target face has no cache_control representation"));
                    }
                    for (std::size_t k = 0; k < part.change->tool->native.size(); ++k) {
                        const auto& annotation = part.change->tool->native[k];
                        if (annotation.source != "anthropic" && annotation.source != "openai") losses.push_back(make_resp_loss(base + ".tool.native[" + std::to_string(k) + "]", "source", ir::LOSS_UNSUPPORTED_SEMANTIC, ""));
                        if (annotation.source == "anthropic" && annotation.kind == "cache_control") losses.push_back(make_resp_loss(base + ".tool.native[" + std::to_string(k) + "]", "cache_control", ir::LOSS_UNMAPPED_FIELD, "anthropic-native cache breakpoint; the target face has no cache_control representation"));
                    }
                    for (const auto& [name, fields] : std::vector<std::pair<std::string, const json::Value*>>{{"extra", &part.change->extra}, {"tool_extra", &part.change->tool_extra}, {"definition_extra", &part.change->definition_extra}}) {
                        if (!fields->as_object().empty()) losses.push_back(make_resp_loss(base + "." + name, name, ir::LOSS_UNMAPPED_FIELD, "source-native tool change extension cannot be represented on the target face"));
                    }
                    tools.push_back(*part.change->tool);
                } else {
                    const bool text = part.type == "text";
                    losses.push_back(make_resp_loss("tool_change_groups[" + std::to_string(gi) + "].parts[" + std::to_string(pi) + "]", text ? "type" : "op", ir::LOSS_UNSUPPORTED_SEMANTIC, text ? "positional system text has no equivalent on the target face" : "positional tool availability change cannot be represented on the target face"));
                }
            }
            if (!group.parts.empty() && tools.empty()) continue;
            json::Value item = group.extra;
            item.set("type", json::Value::string("additional_tools"));
            item.set("role", json::Value::string("developer"));
            if (group.id) item.set("id", json::Value::string(*group.id));
            item.set("tools", encode_responses_grouped_tools(tools, losses));
            items.push_back(std::move(item));
        }
        return ok_status();
    };
    for (std::size_t i = 0; i < req.messages.size(); ++i) {
        OXA_RETURN_IF_ERROR(emit_groups(i, -1));
        const auto& original = req.messages[i];
        std::set<std::size_t> boundaries{0, original.content.size()};
        for (const auto& group : req.tool_change_groups) if (group.message_index == i && group.content_index >= 0) boundaries.insert(static_cast<std::size_t>(group.content_index));
        std::vector<std::size_t> positions(boundaries.begin(), boundaries.end());
        for (std::size_t si = 0; si < positions.size(); ++si) {
            const std::size_t start = positions[si];
            OXA_RETURN_IF_ERROR(emit_groups(i, static_cast<std::int64_t>(start)));
            if (si + 1 == positions.size()) break;
            const std::size_t end = positions[si + 1];
            ir::Message m{original.role, std::vector<ir::Block>(original.content.begin() + static_cast<std::ptrdiff_t>(start), original.content.begin() + static_cast<std::ptrdiff_t>(end))};
        if (m.role == ir::ROLE_USER) {
            std::vector<const ir::Block*> results;
            std::vector<std::size_t> result_indexes;
            std::vector<const ir::Block*> normal;
            std::optional<std::size_t> first_normal;
            std::optional<std::size_t> last_result;
            // A dropped document still counts as other content, so a sibling
            // text block stays a parts array instead of a string (N-R-19).
            bool dropped_document = false;

            for (std::size_t bi = 0; bi < m.content.size(); ++bi) {
                const auto& b = m.content[bi];
                if (std::holds_alternative<ir::CompactionBlock>(b)) continue;
                if (std::holds_alternative<ir::ToolResultBlock>(b) ||
                    std::holds_alternative<ir::CustomToolResultBlock>(b) ||
                    std::holds_alternative<ir::ApplyPatchToolResultBlock>(b)) {
                    results.push_back(&b);
                    result_indexes.push_back(start + bi);
                    last_result = bi;
                } else if (const auto* doc = std::get_if<ir::DocumentBlock>(&b)) {
                    int s_count = 0;
                    if (doc->file_id.has_value() && !doc->file_id->empty()) s_count++;
                    if (doc->url.has_value() && !doc->url->empty()) s_count++;
                    if (doc->data.has_value() && !doc->data->empty()) s_count++;
                    const bool alt_source = (doc->text.has_value() && !doc->text->empty()) ||
                        (doc->content_text.has_value() && !doc->content_text->empty()) || !doc->content.empty();
                    if (alt_source) {
                        dropped_document = true;
                        losses.push_back(make_resp_loss(
                            "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                            "content", ir::LOSS_UNSUPPORTED_SEMANTIC,
                            s_count > 0 ? "IR DocumentBlock carries conflicting file sources"
                                        : "IR DocumentBlock carries no supported file source"));
                    } else if (s_count == 0) {
                        dropped_document = true;
                        losses.push_back(make_resp_loss(
                            "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                            "content", ir::LOSS_UNSUPPORTED_SEMANTIC,
                            "IR DocumentBlock carries no supported file source"));
                    } else if (s_count > 1) {
                        dropped_document = true;
                        losses.push_back(make_resp_loss(
                            "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                            "content", ir::LOSS_UNSUPPORTED_SEMANTIC,
                            "IR DocumentBlock carries conflicting file sources"));
                    } else {
                        if (!first_normal.has_value()) first_normal = bi;
                        normal.push_back(&b);
                    }
                } else if (std::holds_alternative<ir::EncryptedContentBlock>(b)) {
                    losses.push_back(make_resp_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        std::string(ir::ENCRYPTED_CONTENT_LOSS_DETAIL)));
                    normal.push_back(&b);
                } else if (std::holds_alternative<ir::RedactedThinkingBlock>(b)) {
                    losses.push_back(make_resp_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "anthropic encrypted thinking replay state; the target face cannot preserve this block"));
                    normal.push_back(&b);
                } else if (std::holds_alternative<ir::ToolReferenceBlock>(b)) {
                    losses.push_back(make_resp_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "this IR block cannot be rendered in a Responses item"));
                    normal.push_back(&b);
                } else if (std::holds_alternative<ir::ServerToolUseBlock>(b) || std::holds_alternative<ir::WebSearchToolResultBlock>(b)) {
                    losses.push_back(make_resp_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        std::string(ir::WEB_SEARCH_HISTORY_LOSS_DETAIL)));
                } else {
                    if (const auto* utb = std::get_if<ir::TextBlock>(&b)) {
                        report_part_signature(losses, utb->signature, "messages[" + std::to_string(i) + "].content[" + std::to_string(start + bi) + "]");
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
                            losses.push_back(make_resp_loss(
                                "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].citations",
                                "citations", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                "anthropic text citations; the target face cannot preserve source locations and replay metadata"));
                        }
                        if (has_openai) {
                            losses.push_back(make_resp_loss(
                                "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].citations",
                                "citations", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                "openai text annotations; the target face cannot preserve source locations and replay metadata"));
                        }
                    }
                    if (!first_normal.has_value()) first_normal = bi;
                    normal.push_back(&b);
                }
            }

            if (first_normal.has_value() && last_result.has_value() && *first_normal < *last_result) {
                losses.push_back(make_resp_loss(
                    "messages[" + std::to_string(i) + "]", "ordering", ir::LOSS_DEGRADED,
                    "N-R-10: function_call_output items are hoisted ahead of the trailing user content; source order is not preserved"));
            }

            for (std::size_t ri = 0; ri < results.size(); ++ri) {
                const auto& result = *results[ri];
                json::Value item = json::Value::object();
                if (const auto* ap = std::get_if<ir::ApplyPatchToolResultBlock>(&result)) {
                    item.set("type", json::Value::string("apply_patch_call_output"));
                    item.set("call_id", json::Value::string(ap->tool_use_id));
                    item.set("status", json::Value::string(ap->status));
                    if (ap->output.has_value()) {
                        item.set("output", json::Value::string(*ap->output));
                    }
                } else if (const auto* custom = std::get_if<ir::CustomToolResultBlock>(&result)) {
                    item.set("type", json::Value::string("custom_tool_call_output"));
                    item.set("call_id", json::Value::string(custom->tool_use_id));
                    if (const auto* text = std::get_if<std::string>(&custom->output)) item.set("output", json::Value::string(*text));
                    else {
                        json::Value parts = json::Value::array();
                        const auto& output = std::get<std::vector<ir::BlockHolder>>(custom->output);
                        for (std::size_t ci = 0; ci < output.size(); ++ci) {
                            const auto& inner = output[ci];
                            json::Value part = json::Value::object();
                            if (const auto* text = std::get_if<ir::TextBlock>(&inner.block)) {
                                report_part_signature(losses, text->signature, "messages[" + std::to_string(i) + "].content[" + std::to_string(result_indexes[ri]) + "].output[" + std::to_string(ci) + "]");
                                for (auto& loss : ir::phase_omissions(
                                         "messages[" + std::to_string(i) + "].content[" + std::to_string(result_indexes[ri]) +
                                             "].output[" + std::to_string(ci) + "].phase", text->phase)) {
                                    losses.push_back(std::move(loss));
                                }
                                part.set("type", json::Value::string("input_text"));
                                part.set("text", json::Value::string(text->text));
                            } else if (const auto* image = std::get_if<ir::ImageBlock>(&inner.block)) {
                                part.set("type", json::Value::string("input_image"));
                                if (image->data.has_value() && !image->data->empty())
                                    part.set("image_url", json::Value::string("data:" + image->media_type.value_or("image/jpeg") + ";base64," + *image->data));
                                else if (image->url.has_value()) part.set("image_url", json::Value::string(*image->url));
                            } else if (const auto* audio = std::get_if<ir::AudioBlock>(&inner.block)) {
                                OXA_ASSIGN_OR_RETURN(auto encoded, encode_resp_audio(
                                    *audio,
                                    "messages[" + std::to_string(i) + "].content[" + std::to_string(result_indexes[ri]) + "].output[" + std::to_string(ci) + "]",
                                    losses, opts.official_audio_output));
                                if (!encoded.has_value()) continue;
                                part = std::move(*encoded);
                            }
                            parts.push_back(std::move(part));
                        }
                        item.set("output", std::move(parts));
                    }
                    if (custom->status == ir::TOOL_RESULT_STATUS_FAILED) {
                        losses.push_back(make_resp_loss(
                            "messages[" + std::to_string(i) + "].content[" + std::to_string(result_indexes[ri]) + "].status",
                            "status", ir::LOSS_UNMAPPED_FIELD,
                            "Responses custom_tool_call_output items have no status field"));
                    }
                } else {
                    const auto* tr = std::get_if<ir::ToolResultBlock>(&result);
                    item.set("type", json::Value::string("function_call_output"));
                    item.set("call_id", json::Value::string(tr->tool_use_id));
                    std::string text;
                    json::Value output_parts = json::Value::array();
                    bool has_non_text = false;
                    for (std::size_t ci = 0; ci < tr->content.size(); ++ci) {
                        const auto& inner = tr->content[ci];
                        if (const auto* part = std::get_if<ir::TextBlock>(&inner.block)) {
                            text += part->text;
                            json::Value p = json::Value::object();
                            p.set("type", json::Value::string("input_text"));
                            p.set("text", json::Value::string(part->text));
                            output_parts.push_back(std::move(p));
                            report_part_signature(losses, part->signature, "messages[" + std::to_string(i) + "].content[" + std::to_string(result_indexes[ri]) + "].content[" + std::to_string(ci) + "]");
                            for (auto& loss : ir::phase_omissions(
                                     "messages[" + std::to_string(i) + "].content[" + std::to_string(result_indexes[ri]) +
                                         "].content[" + std::to_string(ci) + "].phase", part->phase)) {
                                losses.push_back(std::move(loss));
                            }
                        } else if (const auto* audio = std::get_if<ir::AudioBlock>(&inner.block)) {
                            OXA_ASSIGN_OR_RETURN(auto encoded, encode_resp_audio(
                                *audio,
                                "messages[" + std::to_string(i) + "].content[" + std::to_string(result_indexes[ri]) + "].content[" + std::to_string(ci) + "]",
                                losses, opts.official_audio_output));
                            if (!encoded.has_value()) continue;
                            has_non_text = true;
                            output_parts.push_back(std::move(*encoded));
                        } else {
                            losses.push_back(make_resp_loss(
                                "messages[" + std::to_string(i) + "].content[" + std::to_string(ri) + "].content[" + std::to_string(ci) + "]",
                                "content", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                "this IR block cannot be rendered in a Responses function_call_output item"));
                        }
                    }
                    item.set("output", has_non_text ? std::move(output_parts) : json::Value::string(std::move(text)));
                    if (tr->is_error) losses.push_back(make_resp_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(ri) + "].is_error",
                        "is_error", ir::LOSS_UNMAPPED_FIELD,
                        "Responses function_call_output items have no is_error field"));
                }
                items.push_back(std::move(item));
            }

            if (!normal.empty() || results.empty()) {
                std::vector<std::pair<std::string, std::vector<const ir::Block*>>> phase_runs;
                for (const auto* block : normal) {
                    std::string phase;
                    if (const auto* text = std::get_if<ir::TextBlock>(block)) phase = text->phase.value_or("");
                    if (const auto* refusal = std::get_if<ir::RefusalBlock>(block)) phase = refusal->phase.value_or("");
                    append_phase_run(phase_runs, phase, block);
                }
                if (phase_runs.empty()) phase_runs.emplace_back("", std::vector<const ir::Block*>{});
                for (const auto& run : phase_runs) {
                const auto& normal = run.second;
                json::Value mi = json::Value::object();
                mi.set("role", json::Value::string("user"));
                if (!run.first.empty()) mi.set("phase", json::Value::string(run.first));
                bool has_pcb = false;
                for (const auto* b : normal) {
                    const std::vector<ir::NativeAnnotation>* native = nullptr;
                    if (const auto* tb = std::get_if<ir::TextBlock>(b)) native = &tb->native;
                    else if (const auto* img = std::get_if<ir::ImageBlock>(b)) native = &img->native;
                    else if (const auto* doc = std::get_if<ir::DocumentBlock>(b)) native = &doc->native;
                    if (native && ir::openai_breakpoint_wire(*native).has_value()) {
                        has_pcb = true;
                        break;
                    }
                }
                if (!dropped_document && !has_pcb && normal.size() == 1 && std::holds_alternative<ir::TextBlock>(*normal[0])) {
                    const auto& tb = std::get<ir::TextBlock>(*normal[0]);
                    mi.set("content", json::Value::string(tb.text));
                } else {
                    json::Value parts = json::Value::array();
                    for (std::size_t nbi = 0; nbi < normal.size(); ++nbi) {
                        const auto* b = normal[nbi];
                        if (const auto* tb = std::get_if<ir::TextBlock>(b)) {
                            json::Value part = json::Value::object();
                            part.set("type", json::Value::string("input_text"));
                            part.set("text", json::Value::string(tb->text));
                            if (auto pcb = ir::openai_breakpoint_wire(tb->native)) {
                                part.set("prompt_cache_breakpoint", std::move(*pcb));
                            }
                            parts.push_back(std::move(part));
                        } else if (const auto* img = std::get_if<ir::ImageBlock>(b)) {
                            json::Value part = json::Value::object();
                            part.set("type", json::Value::string("input_image"));
                            if (img->data.has_value() && !img->data->empty()) {
                                std::string mt = img->media_type.value_or("image/jpeg");
                                part.set("image_url", json::Value::string("data:" + mt + ";base64," + *img->data));
                            } else if (img->url.has_value()) {
                                part.set("image_url", json::Value::string(*img->url));
                            }
                            if (auto pcb = ir::openai_breakpoint_wire(img->native)) {
                                part.set("prompt_cache_breakpoint", std::move(*pcb));
                            }
                            parts.push_back(std::move(part));
                        } else if (const auto* audio = std::get_if<ir::AudioBlock>(b)) {
                            OXA_ASSIGN_OR_RETURN(auto encoded, encode_resp_audio(
                                *audio,
                                "messages[" + std::to_string(i) + "].content[" + std::to_string(start + static_cast<std::size_t>(b - m.content.data())) + "]",
                                losses, opts.official_audio_output));
                            if (encoded.has_value()) parts.push_back(std::move(*encoded));
                        } else if (const auto* doc = std::get_if<ir::DocumentBlock>(b)) {
                            json::Value part = json::Value::object();
                            part.set("type", json::Value::string("input_file"));
                            if (doc->file_id.has_value() && !doc->file_id->empty()) {
                                part.set("file_id", json::Value::string(*doc->file_id));
                            } else if (doc->url.has_value() && !doc->url->empty()) {
                                part.set("file_url", json::Value::string(*doc->url));
                            } else if (doc->data.has_value() && !doc->data->empty()) {
                                part.set("file_data", json::Value::string(*doc->data));
                            }
                            if (auto pcb = ir::openai_breakpoint_wire(doc->native)) {
                                part.set("prompt_cache_breakpoint", std::move(*pcb));
                            }
                            parts.push_back(std::move(part));
                        }
                    }
                    if (!dropped_document && parts.as_array().size() == 1) {
                        const auto* only = parts.as_array()[0].find("type");
                        if (only != nullptr && only->is_string() && only->as_string() == "input_text" &&
                            parts.as_array()[0].find("prompt_cache_breakpoint") == nullptr) {
                            const auto* txt = parts.as_array()[0].find("text");
                            mi.set("content", json::Value::string(txt && txt->is_string() ? txt->as_string() : ""));
                        } else {
                            mi.set("content", std::move(parts));
                        }
                    } else {
                        mi.set("content", std::move(parts));
                    }
                }
                items.push_back(std::move(mi));
                }
            }
        } else {
            // Assistant turn: reasoning summary, text message, then function_call items
            struct AssistantRun {
                std::string phase;
                std::string text;
                bool has_text = false;
                bool has_refusal = false;
                json::Value parts = json::Value::array();
            };
            std::vector<AssistantRun> message_runs;
            auto append_assistant_part = [&](const std::optional<std::string>& phase,
                                             const std::string& text, bool refusal, json::Value part) {
                const auto value = phase.value_or("");
                if (message_runs.empty() || message_runs.back().phase != value) {
                    message_runs.push_back(AssistantRun{});
                    message_runs.back().phase = value;
                }
                auto& run = message_runs.back();
                if (refusal) run.has_refusal = true;
                else { run.has_text = true; run.text += text; }
                run.parts.push_back(std::move(part));
            };
            ReasoningBuilder reasoning;
            std::vector<json::Value> fc_items;

            for (std::size_t bi = 0; bi < m.content.size(); ++bi) {
                const auto& b = m.content[bi];
                if (std::holds_alternative<ir::CompactionBlock>(b)) continue;
                if (const auto* thinking = std::get_if<ir::ThinkingBlock>(&b)) {
                    json::Value part = json::Value::object();
                    const bool is_content = thinking->kind && *thinking->kind == "reasoning_text";
                    part.set("type", json::Value::string(is_content ? "reasoning_text" : "output_text"));
                    part.set("text", json::Value::string(thinking->thinking));
                    if (!is_content) part.set("annotations", json::Value::array());
                    reasoning.add_thinking(std::move(part), is_content);
                    if (thinking->signature.has_value() && !thinking->signature->empty()) {
                        losses.push_back(make_resp_loss(
                            "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].signature",
                            "signature", ir::LOSS_UNMAPPED_FIELD,
                            "Responses request reasoning items carry no provider signature"));
                    }
                } else if (const auto* tb = std::get_if<ir::TextBlock>(&b)) {
                    report_part_signature(losses, tb->signature, "messages[" + std::to_string(i) + "].content[" + std::to_string(start + bi) + "]");
                    json::Value p = json::Value::object();
                    p.set("type", json::Value::string("output_text"));
                    p.set("text", json::Value::string(tb->text));
                    p.set("annotations", json::Value::array());
                    append_assistant_part(tb->phase, tb->text, false, std::move(p));
                    if (tb->citations.has_value() && !tb->citations->empty()) {
                        bool has_anthropic = false;
                        bool has_openai = false;
                        for (const auto& c : *tb->citations) {
                            if (c.source == "openai") has_openai = true;
                            else has_anthropic = true;
                        }
                        if (has_anthropic) {
                            losses.push_back(make_resp_loss(
                                "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].citations",
                                "citations", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                "anthropic text citations; the target face cannot preserve source locations and replay metadata"));
                        }
                        if (has_openai) {
                            losses.push_back(make_resp_loss(
                                "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].citations",
                                "citations", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                "openai text annotations; the target face cannot preserve source locations and replay metadata"));
                        }
                    }
                } else if (const auto* ref = std::get_if<ir::RefusalBlock>(&b)) {
                    if (ref->category.has_value() && !ref->category->empty()) {
                        losses.push_back(make_resp_loss(
                            "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].category",
                            "category", ir::LOSS_UNSUPPORTED_SEMANTIC,
                            "Anthropic refusal category has no Responses equivalent"));
                    }
                    json::Value p = json::Value::object();
                    p.set("type", json::Value::string("refusal"));
                    p.set("refusal", json::Value::string(ref->refusal));
                    append_assistant_part(ref->phase, "", true, std::move(p));
                } else if (const auto* ec = std::get_if<ir::EncryptedContentBlock>(&b)) {
                    if (ec->data.empty()) {
                        return invalid_argument("responses: messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].data: encrypted_content data is required");
                    }
                    reasoning.add_cipher(ec->data);
                } else if (std::holds_alternative<ir::RedactedThinkingBlock>(b)) {
                    losses.push_back(make_resp_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "anthropic encrypted thinking replay state; the target face cannot preserve this block"));
                } else if (std::holds_alternative<ir::CompactionItemBlock>(b)) {
                    losses.push_back(make_resp_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        std::string(ir::COMPACTION_ITEM_LOSS_DETAIL)));
                } else if (std::holds_alternative<ir::ServerToolUseBlock>(b) || std::holds_alternative<ir::WebSearchToolResultBlock>(b)) {
                    losses.push_back(make_resp_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        std::string(ir::WEB_SEARCH_HISTORY_LOSS_DETAIL)));
                } else if (const auto* ws = std::get_if<ir::WebSearchCallBlock>(&b)) {
                    OXA_ASSIGN_OR_RETURN(auto item, encode_web_search_item(*ws, "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]"));
                    fc_items.push_back(std::move(item));
                } else if (const auto* ap = std::get_if<ir::ApplyPatchToolUseBlock>(&b)) {
                    json::Value item = json::Value::object();
                    item.set("type", json::Value::string("apply_patch_call"));
                    item.set("call_id", json::Value::string(ap->id));
                    item.set("status", json::Value::string(ap->status));
                    item.set("operation", encode_apply_patch_operation(ap->operation));
                    fc_items.push_back(std::move(item));
                } else if (const auto* tu = std::get_if<ir::ToolUseBlock>(&b)) {
                    report_part_signature(losses, tu->signature, "messages[" + std::to_string(i) + "].content[" + std::to_string(start + bi) + "]");
                    json::Value fc = json::Value::object();
                    fc.set("type", json::Value::string("function_call"));
                    fc.set("call_id", json::Value::string(tu->id));
                    auto dot_idx = tu->name.find('.');
                    if (dot_idx != std::string::npos) {
                        fc.set("namespace", json::Value::string(tu->name.substr(0, dot_idx)));
                        fc.set("name", json::Value::string(tu->name.substr(dot_idx + 1)));
                    } else {
                        fc.set("name", json::Value::string(tu->name));
                    }
                    fc.set("arguments", json::Value::string(tu->input));
                    fc_items.push_back(std::move(fc));
                } else if (const auto* custom = std::get_if<ir::CustomToolUseBlock>(&b)) {
                    json::Value call = json::Value::object();
                    call.set("type", json::Value::string("custom_tool_call"));
                    call.set("call_id", json::Value::string(custom->id));
                    auto dot_idx = custom->name.find('.');
                    if (dot_idx != std::string::npos) {
                        call.set("namespace", json::Value::string(custom->name.substr(0, dot_idx)));
                        call.set("name", json::Value::string(custom->name.substr(dot_idx + 1)));
                    } else {
                        call.set("name", json::Value::string(custom->name));
                    }
                    call.set("input", json::Value::string(custom->input));
                    fc_items.push_back(std::move(call));
                } else if (std::holds_alternative<ir::ToolReferenceBlock>(b)) {
                    losses.push_back(make_resp_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "this IR block cannot be rendered in a Responses item"));
                } else if (std::holds_alternative<ir::DocumentBlock>(b) || std::holds_alternative<ir::ImageBlock>(b) || std::holds_alternative<ir::ToolResultBlock>(b)) {
                    losses.push_back(make_resp_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "content", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "this IR block cannot be rendered in a Responses assistant input item"));
                }
            }
            const bool has_reasoning = !reasoning.items.empty();
            for (auto& item : reasoning.items) {
                json::Value r = json::Value::object();
                r.set("type", json::Value::string("reasoning"));
                if (!item.summary.as_array().empty()) r.set("summary", std::move(item.summary));
                if (!item.content.as_array().empty()) r.set("content", std::move(item.content));
                if (!item.cipher.empty()) {
                    r.set("encrypted_content", json::Value::string(std::move(item.cipher)));
                }
                items.push_back(std::move(r));
            }
            if (message_runs.empty() && m.content.empty() && !has_reasoning && fc_items.empty()) {
                message_runs.push_back(AssistantRun{});
                message_runs.back().has_text = true;
            }
            for (auto& run : message_runs) {
                json::Value mi = json::Value::object();
                mi.set("role", json::Value::string("assistant"));
                if (!run.phase.empty()) mi.set("phase", json::Value::string(run.phase));
                if (run.has_refusal) mi.set("content", std::move(run.parts));
                else if (run.has_text) mi.set("content", json::Value::string(std::move(run.text)));
                items.push_back(std::move(mi));
            }
            for (auto& fc : fc_items) {
                items.push_back(std::move(fc));
            }
        }
        }
        append_compaction(static_cast<std::int64_t>(i));
    }
    OXA_RETURN_IF_ERROR(emit_groups(req.messages.size(), -1));

    if (req.system.empty() && items.size() == 1 &&
        items[0].find("role") && items[0].find("role")->is_string() &&
        items[0].find("role")->as_string() == "user" &&
        items[0].find("phase") == nullptr &&
        items[0].find("content") && items[0].find("content")->is_string()) {
        out.set("input", json::Value::string(items[0].find("content")->as_string()));
    } else {
        json::Value items_arr = json::Value::array();
        for (auto& item : items) items_arr.push_back(std::move(item));
        out.set("input", std::move(items_arr));
    }

    if (req.params.has_value()) {
        const auto& p = *req.params;
        if (p.temperature.has_value()) out.set("temperature", json::Value::real(*p.temperature));
        if (p.top_p.has_value()) out.set("top_p", json::Value::real(*p.top_p));
        if (p.max_tokens.has_value()) out.set("max_output_tokens", json::Value::integer(*p.max_tokens));
        if (p.reasoning_effort.has_value()) {
            json::Value reasoning = json::Value::object();
            reasoning.set("effort", json::Value::string(*p.reasoning_effort));
            out.set("reasoning", std::move(reasoning));
        }
        json::Value text_val = json::Value::object();
        bool has_text_val = false;
        if (p.verbosity.has_value()) {
            text_val.set("verbosity", json::Value::string(*p.verbosity));
            has_text_val = true;
        }
        if (p.response_format.has_value()) {
            const auto& rf = *p.response_format;
            if (rf.type == "json_schema" && rf.name.empty()) {
                losses.push_back(make_resp_loss("params.response_format", "name", ir::LOSS_UNSUPPORTED_SEMANTIC, "Responses requires a non-empty schema name"));
            } else {
                json::Value format = json::Value::object();
                format.set("type", json::Value::string(rf.type));
                if (rf.type == "json_schema") {
                    format.set("name", json::Value::string(rf.name));
                    if (rf.description.has_value()) {
                        format.set("description", json::Value::string(*rf.description));
                    }
                    if (rf.schema.has_value()) format.set("schema", *rf.schema);
                    if (rf.strict.has_value()) format.set("strict", json::Value::boolean(*rf.strict));
                }
                text_val.set("format", std::move(format));
                has_text_val = true;
            }
        }
        if (has_text_val) {
            out.set("text", std::move(text_val));
        }
        bool send_top = p.top_logprobs.has_value();
        if (p.logprobs.has_value()) {
            if (*p.logprobs) {
                if (!p.top_logprobs.has_value()) {
                    losses.push_back(make_resp_loss(
                        "params.logprobs", "logprobs", ir::LOSS_UNMAPPED_FIELD,
                        "Responses has no logprobs boolean; top_logprobs is the sampling switch"));
                }
            } else {
                send_top = false;
                losses.push_back(make_resp_loss(
                    "params.logprobs", "logprobs", ir::LOSS_UNMAPPED_FIELD,
                    "Responses has no logprobs boolean; explicit false is dropped"));
            }
        }
        if (send_top) {
            out.set("top_logprobs", json::Value::integer(*p.top_logprobs));
        }
        if (p.stop_sequences.has_value() && !p.stop_sequences->empty()) {
            losses.push_back(make_resp_loss(
                "params.stop_sequences", "stop_sequences", ir::LOSS_UNMAPPED_FIELD,
                "Responses requests have no stop-sequences parameter; the IR stop sequences are dropped."));
        }
    }

    for (const auto& n : req.native) {
        if (n.source == ir::NATIVE_SOURCE_OPENAI) {
            if (n.kind == ir::NATIVE_KIND_STORE) {
                auto parsed = json::parse(n.value);
                if (parsed.ok() && parsed->is_bool()) {
                    out.set("store", json::Value::boolean(parsed->as_bool()));
                }
            } else if (n.kind == ir::NATIVE_KIND_PROMPT_CACHE_KEY) {
                auto parsed = json::parse(n.value);
                if (parsed.ok() && parsed->is_string()) {
                    out.set("prompt_cache_key", json::Value::string(parsed->as_string()));
                }
            } else if (n.kind == ir::NATIVE_KIND_CONTEXT_MANAGEMENT) {
                auto parsed = json::parse(n.value);
                if (parsed.ok() && parsed->is_array()) {
                    out.set("context_management", std::move(*parsed));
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

    auto omitted = ir::omitted_native_request_losses(req, "responses");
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
    if (!wire.is_object()) return invalid_argument("responses: response must be an object");
    OXA_RETURN_IF_ERROR(validate_response_terminal_types(wire, ""));
    std::vector<ir::Loss> losses;
    ir::Response resp;

    if (const auto* id_val = wire.find("id"); id_val && id_val->is_string()) resp.id = id_val->as_string();
    if (const auto* m_val = wire.find("model"); m_val && m_val->is_string()) {
        resp.model = opts.model_map.map(m_val->as_string());
    }

    bool has_tool_use = false;
    if (const auto* out_val = wire.find("output"); out_val && out_val->is_array()) {
        for (std::size_t i = 0; i < out_val->as_array().size(); ++i) {
            const auto& item = out_val->as_array()[i];
            const auto* t = item.find("type");
            std::string kind = t && t->is_string() ? t->as_string() : "";
            std::string item_path = "output[" + std::to_string(i) + "]";
            if (kind == "message") {
                OXA_ASSIGN_OR_RETURN(auto phase, decode_message_phase(item, item_path, losses));
                std::vector<ir::Block> message_blocks;
                if (const auto* c_arr = item.find("content"); c_arr && c_arr->is_array()) {
                    for (std::size_t ci = 0; ci < c_arr->as_array().size(); ++ci) {
                        const auto& part = c_arr->as_array()[ci];
                        const auto* pt = part.find("type");
                        std::string pkind = pt && pt->is_string() ? pt->as_string() : "";
                        if (pkind == "refusal") {
                            const auto* rf = part.find("refusal");
                            if (!rf || !rf->is_string()) {
                                return invalid_argument("responses: " + item_path + ".content[" + std::to_string(ci) + "].refusal must be a string");
                            }
                            message_blocks.push_back(ir::RefusalBlock{rf->as_string()});
                            continue;
                        }
                        if (pkind != "output_text") {
                            losses.push_back(make_resp_loss(
                                item_path + ".content[" + std::to_string(ci) + "]", "type",
                                ir::LOSS_UNSUPPORTED_SEMANTIC,
                                "Responses output content type \"" + pkind + "\" has no IR equivalent"));
                            continue;
                        }
                        std::optional<std::vector<ir::TextCitation>> citations;
                        const auto* ann = part.find("annotations");
                        if (ann != nullptr && !ann->is_null()) {
                            if (!ann->is_array()) {
                                return invalid_argument("responses: " + item_path + ".content[" + std::to_string(ci) + "].annotations must be an array");
                            }
                            std::vector<ir::TextCitation> cites;
                            for (std::size_t k = 0; k < ann->as_array().size(); ++k) {
                                const auto& item_ann = ann->as_array()[k];
                                if (!item_ann.is_object()) {
                                    return invalid_argument("responses: " + item_path + ".content[" + std::to_string(ci) + "].annotations[" + std::to_string(k) + "] must be an object");
                                }
                                const auto* tval = item_ann.find("type");
                                if (!tval || !tval->is_string() || tval->as_string().empty()) {
                                    return invalid_argument("responses: " + item_path + ".content[" + std::to_string(ci) + "].annotations[" + std::to_string(k) + "].type must be a non-empty string");
                                }
                                cites.push_back(ir::TextCitation{"openai", json::serialize(item_ann)});
                            }
                            if (!cites.empty()) {
                                citations = std::move(cites);
                            }
                        }
                        if (const auto* txt = part.find("text"); txt && txt->is_string()) {
                            ir::TextBlock tb{txt->as_string()};
                            tb.citations = std::move(citations);
                            if (const auto* lp = part.find("logprobs"); lp != nullptr && !lp->is_null()) {
                                tb.logprobs = json::serialize(*lp);
                            }
                            message_blocks.push_back(std::move(tb));
                        }
                    }
                }
                apply_message_phase(message_blocks, phase, item_path, losses);
                resp.content.insert(resp.content.end(), std::make_move_iterator(message_blocks.begin()),
                                    std::make_move_iterator(message_blocks.end()));
            } else if (kind == ITEM_TYPE_REASONING) {
                const auto* summary = item.find("summary");
                const auto* encrypted = item.find("encrypted_content");
                OXA_RETURN_IF_ERROR(require_string_ciphertext(encrypted, item_path));
                const bool has_encrypted = encrypted && encrypted->is_string() && !encrypted->as_string().empty();
                const bool has_summary = summary && summary->is_array() && !summary->as_array().empty();
                const auto* content = item.find("content");
                const bool has_content = content && content->is_array() && !content->as_array().empty();
                if (!has_summary && !has_content && !has_encrypted) {
                    losses.push_back(make_resp_loss(
                        item_path, "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "Responses reasoning output item with empty summary carries no convertible content"));
                } else if (has_summary) {
                    for (std::size_t si = 0; si < summary->as_array().size(); ++si) {
                        const auto& part = summary->as_array()[si];
                        const auto* pt = part.find("type");
                        const std::string pkind = pt && pt->is_string() ? pt->as_string() : "";
                        if (pkind == "output_text" || pkind == "summary_text") {
                            if (const auto* annotations = part.find("annotations");
                                annotations && annotations->is_array() && !annotations->as_array().empty()) {
                                losses.push_back(make_resp_loss(
                                    item_path + ".summary[" + std::to_string(si) + "].annotations",
                                    "annotations", ir::LOSS_UNMAPPED_FIELD,
                                    "Responses reasoning summary annotations have no IR equivalent"));
                            }
                            const auto* text = part.find("text");
                            resp.content.push_back(ir::ThinkingBlock{
                                text && text->is_string() ? text->as_string() : "", std::nullopt});
                        } else {
                            losses.push_back(make_resp_loss(
                                item_path + ".summary[" + std::to_string(si) + "]", "type",
                                ir::LOSS_UNSUPPORTED_SEMANTIC,
                                "Responses reasoning summary type \"" + pkind + "\" has no IR equivalent"));
                        }
                    }
                }
                OXA_ASSIGN_OR_RETURN(auto content_blocks, decode_reasoning_content(item, item_path, losses));
                resp.content.insert(resp.content.end(), std::make_move_iterator(content_blocks.begin()),
                                    std::make_move_iterator(content_blocks.end()));
                if (has_encrypted) {
                    resp.content.push_back(ir::EncryptedContentBlock{encrypted->as_string()});
                }
            } else if (kind == "compaction") {
                const auto* cipher = item.find("encrypted_content");
                if (!cipher || !cipher->is_string() || cipher->as_string().empty()) {
                    return invalid_argument("responses: " + item_path + ".encrypted_content is required");
                }
                ir::CompactionItemBlock block{cipher->as_string(), {}, {}};
                if (const auto* id = item.find("id")) {
                    if (!id->is_string()) return invalid_argument("responses: " + item_path + ".id must be a string");
                    block.id = id->as_string();
                }
                if (const auto* created = item.find("created_by")) {
                    if (!created->is_string()) return invalid_argument("responses: " + item_path + ".created_by must be a string");
                    block.created_by = created->as_string();
                }
                resp.content.push_back(std::move(block));
            } else if (kind == "web_search_call") {
                OXA_ASSIGN_OR_RETURN(auto block, decode_web_search_item(item, item_path, losses));
                resp.content.push_back(std::move(block));
            } else if (kind == "function_call") {
                OXA_ASSIGN_OR_RETURN(ir::Block call, decode_tool_call_item(item, false));
                resp.content.push_back(std::move(call));
                has_tool_use = true;
            } else if (kind == "custom_tool_call") {
                OXA_ASSIGN_OR_RETURN(ir::Block call, decode_tool_call_item(item, true));
                resp.content.push_back(std::move(call));
                has_tool_use = true;
            } else if (kind == "custom_tool_call_output") {
                const auto* cid = item.find("call_id"); const auto* output = item.find("output");
                if (!cid || !cid->is_string() || cid->as_string().empty() || !output)
                    return invalid_argument("responses: custom_tool_call_output requires non-empty call_id and output");
                OXA_ASSIGN_OR_RETURN(auto decoded, decode_custom_output(*output, item_path + ".output", losses, false));
                resp.content.push_back(ir::CustomToolResultBlock{cid->as_string(), std::move(decoded)});
            } else if (kind == "apply_patch_call") {
                const auto* id_val = item.find("id");
                if (!id_val || !id_val->is_string() || id_val->as_string().empty())
                    return invalid_argument("responses: " + item_path + ".id is required");
                const auto* cid = item.find("call_id");
                if (!cid || !cid->is_string() || cid->as_string().empty())
                    return invalid_argument("responses: " + item_path + ".call_id is required");
                std::vector<ir::Loss> item_losses;
                OXA_ASSIGN_OR_RETURN(auto call_status, decode_apply_patch_call_status(item.find("status"), item_path, item_losses));
                OXA_ASSIGN_OR_RETURN(auto op, decode_apply_patch_operation(item.find("operation"), item_path + ".operation", item_losses));
                if (!item_losses.empty()) {
                    losses.insert(losses.end(), item_losses.begin(), item_losses.end());
                } else if (call_status.has_value() && op.has_value()) {
                    resp.content.push_back(ir::ApplyPatchToolUseBlock{cid->as_string(), *call_status, *op});
                    has_tool_use = true;
                }
            } else if (kind == "apply_patch_call_output") {
                const auto* id_val = item.find("id");
                if (!id_val || !id_val->is_string() || id_val->as_string().empty())
                    return invalid_argument("responses: " + item_path + ".id is required");
                const auto* cid = item.find("call_id");
                if (!cid || !cid->is_string() || cid->as_string().empty())
                    return invalid_argument("responses: " + item_path + ".call_id is required");
                std::vector<ir::Loss> item_losses;
                OXA_ASSIGN_OR_RETURN(auto res_status, decode_apply_patch_result_status(item.find("status"), item_path, item_losses));
                std::optional<std::string> output;
                if (const auto* ov = item.find("output"); ov != nullptr && !ov->is_null()) {
                    if (!ov->is_string()) return invalid_argument("responses: " + item_path + ".output must be a string");
                    output = ov->as_string();
                }
                if (!item_losses.empty()) {
                    losses.insert(losses.end(), item_losses.begin(), item_losses.end());
                } else if (res_status.has_value()) {
                    resp.content.push_back(ir::ApplyPatchToolResultBlock{cid->as_string(), *res_status, std::move(output)});
                }
            } else {
                losses.push_back(make_resp_loss(
                    item_path, "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                    "Responses output item type \"" + kind + "\" has no IR equivalent"));
            }
        }
    }

    const auto rank = [](const ir::Block& block) {
        if (std::holds_alternative<ir::CompactionItemBlock>(block)) return 0;
        if (std::holds_alternative<ir::ThinkingBlock>(block) || std::holds_alternative<ir::EncryptedContentBlock>(block)) return 1;
        if (std::holds_alternative<ir::TextBlock>(block) || std::holds_alternative<ir::RefusalBlock>(block)) return 2;
        return 3;
    };
    std::stable_sort(resp.content.begin(), resp.content.end(), [&](const ir::Block& a, const ir::Block& b) { return rank(a) < rank(b); });
    auto [stop_reason, status_losses] = decode_status(wire, has_tool_use);
    resp.stop_reason = std::move(stop_reason);
    bool has_refusal = std::any_of(resp.content.begin(), resp.content.end(), [](const ir::Block& b) {
            return std::holds_alternative<ir::RefusalBlock>(b);
        });
    if (has_refusal && resp.stop_reason == ir::STOP_END_TURN) {
        resp.stop_reason = std::string(ir::STOP_REFUSAL);
    }
    if (!has_refusal && resp.stop_reason == ir::STOP_REFUSAL) {
        if (const auto* err_val = wire.find("error"); err_val && err_val->is_object()) {
            const auto* code = err_val->find("code");
            const auto* msg = err_val->find("message");
            if (code && code->is_string() && code->as_string() == "refusal" && msg && msg->is_string() && !msg->as_string().empty()) {
                resp.content.push_back(ir::RefusalBlock{msg->as_string()});
            }
        }
    }
    losses.insert(losses.end(), status_losses.begin(), status_losses.end());

    if (const auto* u = wire.find("usage"); u && !u->is_null()) {
        OXA_RETURN_IF_ERROR(validate_usage_object(u, "responses: usage"));
        OXA_ASSIGN_OR_RETURN(resp.usage.input_tokens,
                             usage_total(*u, "input_tokens", "responses: usage.input_tokens"));
        OXA_ASSIGN_OR_RETURN(resp.usage.output_tokens,
                             usage_total(*u, "output_tokens", "responses: usage.output_tokens"));
        OXA_ASSIGN_OR_RETURN(const json::Value* input_details,
                             usage_detail_member(*u, "input_tokens_details", "input_token_details"));
        if (input_details != nullptr) {
            OXA_ASSIGN_OR_RETURN(auto input, decode_input_details(*input_details));
            resp.usage.input_tokens_details = std::move(input);
        }
        OXA_ASSIGN_OR_RETURN(const json::Value* output_details,
                             usage_detail_member(*u, "output_tokens_details", "output_token_details"));
        if (output_details != nullptr) {
            OXA_ASSIGN_OR_RETURN(auto reasoning, usage_count(*output_details, "reasoning_tokens",
                                                             "responses: usage.output_tokens_details.reasoning_tokens"));
            resp.usage.output_tokens_details = ir::OutputTokensDetails{reasoning};
        }
    }

    return Conversion<ir::Response>{std::move(resp), std::move(losses)};
}

StatusOr<ir::StrictWire> encode_request_strict_schema(const ir::Request& req, const Options& opts,
                                                     std::string_view schema_fallback_name) {
    ir::StrictOptions strict;
    strict.host_schema = opts.host_schema_validation
                              ? std::string(oxa::ir::kSchemaHostOpenAIStrict)
                              : std::string();
    strict.response_format_name_required = true;
    strict.schema_fallback_name = std::string(schema_fallback_name);
    strict.anonymous_name_loss_detail = "Responses requires a non-empty schema name";
    auto probe = encode_request(req, opts);
    OXA_ASSIGN_OR_RETURN(auto plan, ir::plan_strict_request(req, ir::kSchemaTargetJsonSchema, strict));
    if (!plan.request) {
        if (!probe.ok()) return probe.status();
        return ir::StrictWire{std::nullopt, std::move(plan.losses)};
    }
    OXA_ASSIGN_OR_RETURN(auto encoded, encode_request(*plan.request, opts));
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

StatusOr<ir::TerminalConversion<ir::Response>> decode_response_with_terminal(
    const json::Value& wire, const Options& opts) {
    OXA_ASSIGN_OR_RETURN(auto conversion, decode_response(wire, opts));
    // A refusal signal takes priority over the envelope status when choosing
    // both the companion and the returned stop reason (spec/11). A default
    // entry keeps its old projection; the explicit entry must return a
    // companion whose category agrees with the response stop reason.
    std::string terminal_stop = conversion.value.stop_reason;
    const auto* err = wire.find("error");
    const bool has_error_object = err != nullptr && err->is_object();
    const bool has_refusal =
        std::any_of(conversion.value.content.begin(), conversion.value.content.end(),
                    [](const ir::Block& block) {
                        return std::holds_alternative<ir::RefusalBlock>(block);
                    });
    const std::string status =
        [&wire]() {
            const auto* status_value = wire.find("status");
            return status_value != nullptr && status_value->is_string()
                       ? status_value->as_string()
                       : std::string();
        }();
    const bool recognized_status =
        status == "completed" || status == "incomplete" || status == "failed";
    if (!has_error_object && has_refusal && recognized_status) {
        conversion.value.stop_reason = std::string(ir::STOP_REFUSAL);
        terminal_stop = conversion.value.stop_reason;
    }
    return ir::TerminalConversion<ir::Response>{
        std::move(conversion.value), derive_terminal(wire, terminal_stop),
        std::move(conversion.losses)};
}

StatusOr<ir::TerminalConversion<ir::Response>> decode_response_with_terminal(
    std::string_view wire_json, const Options& opts) {
    OXA_ASSIGN_OR_RETURN(json::Value v, json::parse(wire_json));
    return decode_response_with_terminal(v, opts);
}

static StatusOr<Conversion<json::Value>> encode_response_internal(
    const ir::Response& resp, const std::vector<ir::WebCitation>& citations,
    const Options& opts) {
    OXA_RETURN_IF_ERROR(ir::validate_usage(resp.usage));
    std::vector<ir::Loss> losses;
    std::map<std::int64_t, std::vector<ir::WebCitation>> citations_by_block;
    for (const auto& citation : citations) {
        citations_by_block[citation.block_index].push_back(citation);
    }
    json::Value out = json::Value::object();
    out.set("id", json::Value::string(resp.id));
    out.set("object", json::Value::string("response"));
    out.set("model", json::Value::string(opts.model_map.map(resp.model)));

    std::size_t next_apc = 0;
    std::size_t next_apco = 0;
    std::optional<std::string> refusal_msg;
    ReasoningBuilder reasoning;
    std::vector<std::pair<std::string, std::vector<json::Value>>> message_runs;
    auto append_part = [&](const std::optional<std::string>& phase, json::Value part) {
        append_phase_run(message_runs, phase.value_or(""), std::move(part));
    };
    std::vector<json::Value> calls;
    std::vector<json::Value> compaction_items;

    for (std::size_t i = 0; i < resp.content.size(); ++i) {
        const auto& b = resp.content[i];
        OXA_RETURN_IF_ERROR(ir::validate_block_standard_fields(b, "content[" + std::to_string(i) + "]"));
        if (const auto* ref = std::get_if<ir::RefusalBlock>(&b)) {
            if (ref->category.has_value() && !ref->category->empty()) {
                losses.push_back(make_resp_loss(
                    "content[" + std::to_string(i) + "].category", "category", ir::LOSS_UNSUPPORTED_SEMANTIC,
                    "Anthropic refusal category has no Responses equivalent"));
            }
            json::Value op = json::Value::object();
            op.set("type", json::Value::string("refusal"));
            op.set("refusal", json::Value::string(ref->refusal));
            append_part(ref->phase, std::move(op));
            if (!refusal_msg.has_value()) refusal_msg = ref->refusal;
        } else if (const auto* tb = std::get_if<ir::TextBlock>(&b)) {
            report_part_signature(losses, tb->signature, "content[" + std::to_string(i) + "]");
            json::Value part_annotations = json::Value::array();
            if (tb->citations.has_value() && !tb->citations->empty()) {
                bool has_anthropic = false;
                for (const auto& c : *tb->citations) {
                    OXA_RETURN_IF_ERROR(ir::validate_citation(c.source, c.value));
                    if (c.source == "openai") {
                        auto parsed = json::parse(c.value);
                        if (!parsed.ok() || !parsed->is_object()) {
                            return invalid_argument("openai citation must be a JSON object");
                        }
                        part_annotations.push_back(std::move(*parsed));
                    } else if (c.source == "anthropic") {
                        has_anthropic = true;
                    } else {
                        return invalid_argument("unknown citation source \"" + c.source + "\"");
                    }
                }
                if (has_anthropic) {
                    losses.push_back(make_resp_loss(
                        "content[" + std::to_string(i) + "].citations", "citations",
                        ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "anthropic text citations; the target face cannot preserve source locations and replay metadata"));
                }
            }
            if (auto it = citations_by_block.find(static_cast<std::int64_t>(i));
                it != citations_by_block.end()) {
                for (const auto& citation : it->second) {
                    OXA_ASSIGN_OR_RETURN(auto annotation,
                                         web_citation_annotation(tb->text, citation));
                    part_annotations.push_back(std::move(annotation));
                }
            }
            json::Value op = json::Value::object();
            op.set("type", json::Value::string("output_text"));
            op.set("text", json::Value::string(tb->text));
            op.set("annotations", std::move(part_annotations));
            if (tb->logprobs.has_value()) {
                OXA_ASSIGN_OR_RETURN(json::Value lp, json::parse(*tb->logprobs));
                op.set("logprobs", std::move(lp));
            }
            append_part(tb->phase, std::move(op));
        } else if (const auto* ec = std::get_if<ir::EncryptedContentBlock>(&b)) {
            if (ec->data.empty()) {
                return invalid_argument("responses: content[" + std::to_string(i) + "].data: encrypted_content data is required");
            }
            reasoning.add_cipher(ec->data);
        } else if (std::holds_alternative<ir::RedactedThinkingBlock>(b)) {
            losses.push_back(make_resp_loss(
                "content[" + std::to_string(i) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                "anthropic encrypted thinking replay state; the target face cannot preserve this block"));
        } else if (const auto* thinking = std::get_if<ir::ThinkingBlock>(&b)) {
            json::Value part = json::Value::object();
            const bool is_content = thinking->kind && *thinking->kind == "reasoning_text";
            part.set("type", json::Value::string(is_content ? "reasoning_text" : "output_text"));
            part.set("text", json::Value::string(thinking->thinking));
            if (!is_content) part.set("annotations", json::Value::array());
            reasoning.add_thinking(std::move(part), is_content);
            if (thinking->signature.has_value() && !thinking->signature->empty()) {
                losses.push_back(make_resp_loss(
                    "content[" + std::to_string(i) + "].signature", "signature",
                    ir::LOSS_UNMAPPED_FIELD,
                    "Responses reasoning items carry no provider signature"));
            }
        } else if (const auto* tu = std::get_if<ir::ToolUseBlock>(&b)) {
            report_part_signature(losses, tu->signature, "content[" + std::to_string(i) + "]");
            json::Value fc = json::Value::object();
            fc.set("type", json::Value::string("function_call"));
            fc.set("id", json::Value::string("fc_abc123"));
            fc.set("status", json::Value::string("completed"));
            fc.set("call_id", json::Value::string(tu->id));
            auto dot_idx = tu->name.find('.');
            if (dot_idx != std::string::npos) {
                fc.set("namespace", json::Value::string(tu->name.substr(0, dot_idx)));
                fc.set("name", json::Value::string(tu->name.substr(dot_idx + 1)));
            } else {
                fc.set("name", json::Value::string(tu->name));
            }
            fc.set("arguments", json::Value::string(tu->input));
            calls.push_back(std::move(fc));
        } else if (const auto* custom = std::get_if<ir::CustomToolUseBlock>(&b)) {
            json::Value call = json::Value::object();
            call.set("type", json::Value::string("custom_tool_call"));
            call.set("id", json::Value::string("ctc_abc123"));
            call.set("call_id", json::Value::string(custom->id));
            auto dot_idx = custom->name.find('.');
            if (dot_idx != std::string::npos) {
                call.set("namespace", json::Value::string(custom->name.substr(0, dot_idx)));
                call.set("name", json::Value::string(custom->name.substr(dot_idx + 1)));
            } else {
                call.set("name", json::Value::string(custom->name));
            }
            call.set("input", json::Value::string(custom->input));
            calls.push_back(std::move(call));
        } else if (const auto* custom_result = std::get_if<ir::CustomToolResultBlock>(&b)) {
            json::Value result = json::Value::object();
            result.set("type", json::Value::string("custom_tool_call_output"));
            result.set("call_id", json::Value::string(custom_result->tool_use_id));
            if (const auto* output = std::get_if<std::string>(&custom_result->output))
                result.set("output", json::Value::string(*output));
            else {
                json::Value parts = json::Value::array();
                const auto& output_blocks = std::get<std::vector<ir::BlockHolder>>(custom_result->output);
                for (std::size_t ci = 0; ci < output_blocks.size(); ++ci) {
                    const auto& inner = output_blocks[ci];
                    json::Value part = json::Value::object();
                    if (const auto* text = std::get_if<ir::TextBlock>(&inner.block)) {
                        report_part_signature(losses, text->signature, "content[" + std::to_string(i) + "].output[" + std::to_string(ci) + "]");
                        part.set("type", json::Value::string("input_text"));
                        part.set("text", json::Value::string(text->text));
                    } else if (const auto* image = std::get_if<ir::ImageBlock>(&inner.block)) {
                        part.set("type", json::Value::string("input_image"));
                        if (image->data.has_value() && !image->data->empty())
                            part.set("image_url", json::Value::string("data:" + image->media_type.value_or("image/jpeg") + ";base64," + *image->data));
                        else if (image->url.has_value()) part.set("image_url", json::Value::string(*image->url));
                    }
                    parts.push_back(std::move(part));
                }
                result.set("output", std::move(parts));
            }
            calls.push_back(std::move(result));
        } else if (const auto* ci = std::get_if<ir::CompactionItemBlock>(&b)) {
            if (ci->encrypted_content.empty()) {
                return invalid_argument("responses: content encrypted_content is required");
            }
            json::Value item = json::Value::object();
            item.set("type", json::Value::string(std::string(ITEM_TYPE_COMPACTION)));
            item.set("encrypted_content", json::Value::string(ci->encrypted_content));
            if (!ci->id.empty()) item.set("id", json::Value::string(ci->id));
            if (!ci->created_by.empty()) item.set("created_by", json::Value::string(ci->created_by));
            compaction_items.push_back(std::move(item));
        } else if (std::holds_alternative<ir::ServerToolUseBlock>(b) || std::holds_alternative<ir::WebSearchToolResultBlock>(b)) {
            losses.push_back(make_resp_loss(
                "content[" + std::to_string(i) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                std::string(ir::WEB_SEARCH_HISTORY_LOSS_DETAIL)));
        } else if (const auto* ws = std::get_if<ir::WebSearchCallBlock>(&b)) {
            OXA_ASSIGN_OR_RETURN(auto item, encode_web_search_item(*ws, "content[" + std::to_string(i) + "]"));
            calls.push_back(std::move(item));
        } else if (const auto* ap = std::get_if<ir::ApplyPatchToolUseBlock>(&b)) {
            json::Value call = json::Value::object();
            call.set("type", json::Value::string("apply_patch_call"));
            call.set("id", json::Value::string("apc_" + std::to_string(next_apc++)));
            call.set("call_id", json::Value::string(ap->id));
            call.set("status", json::Value::string(ap->status));
            call.set("operation", encode_apply_patch_operation(ap->operation));
            calls.push_back(std::move(call));
        } else if (const auto* apr = std::get_if<ir::ApplyPatchToolResultBlock>(&b)) {
            json::Value result = json::Value::object();
            result.set("type", json::Value::string("apply_patch_call_output"));
            result.set("id", json::Value::string("apco_" + std::to_string(next_apco++)));
            result.set("call_id", json::Value::string(apr->tool_use_id));
            result.set("status", json::Value::string(apr->status));
            if (apr->output.has_value()) {
                result.set("output", json::Value::string(*apr->output));
            }
            calls.push_back(std::move(result));
        } else if (std::holds_alternative<ir::ToolReferenceBlock>(b)) {
            losses.push_back(make_resp_loss(
                "content[" + std::to_string(i) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                "this IR block cannot be rendered in a Responses item"));
        } else {
            losses.push_back(make_resp_loss(
                "content[" + std::to_string(i) + "]", "content", ir::LOSS_UNSUPPORTED_SEMANTIC,
                "this IR block cannot be rendered in a Responses output item"));
        }
    }

    json::Value output_arr = json::Value::array();
    for (auto& item : compaction_items) {
        output_arr.push_back(std::move(item));
    }
    for (std::size_t n = 0; n < reasoning.items.size(); ++n) {
        auto& item = reasoning.items[n];
        json::Value r = json::Value::object();
        r.set("type", json::Value::string(std::string(ITEM_TYPE_REASONING)));
        r.set("id", json::Value::string("rs_abc" + std::to_string(123 + n)));
        if (!item.summary.as_array().empty()) r.set("summary", std::move(item.summary));
        if (!item.content.as_array().empty()) r.set("content", std::move(item.content));
        if (!item.cipher.empty()) {
            r.set("encrypted_content", json::Value::string(std::move(item.cipher)));
        }
        output_arr.push_back(std::move(r));
    }
    if (message_runs.empty() && resp.content.empty() && reasoning.items.empty()) {
        json::Value part = json::Value::object();
        part.set("type", json::Value::string("output_text"));
        part.set("text", json::Value::string(""));
        part.set("annotations", json::Value::array());
        append_part(std::nullopt, std::move(part));
    }
    for (std::size_t i = 0; i < message_runs.size(); ++i) {
        auto& [phase, parts] = message_runs[i];
        json::Value msg = json::Value::object();
        msg.set("type", json::Value::string("message"));
        msg.set("id", json::Value::string("msg_abc" + std::to_string(123 + 333 * i)));
        msg.set("status", json::Value::string("completed"));
        msg.set("role", json::Value::string("assistant"));
        if (!phase.empty()) msg.set("phase", json::Value::string(phase));
        msg.set("content", json::Value::array(std::move(parts)));
        output_arr.push_back(std::move(msg));
    }
    for (auto& fc : calls) output_arr.push_back(std::move(fc));
    out.set("output", std::move(output_arr));

    if (resp.stop_reason == ir::STOP_END_TURN || resp.stop_reason == ir::STOP_TOOL_USE) {
        out.set("status", json::Value::string("completed"));
    } else if (resp.stop_reason == ir::STOP_MAX_TOKENS) {
        out.set("status", json::Value::string("incomplete"));
        json::Value inc = json::Value::object();
        inc.set("reason", json::Value::string("max_output_tokens"));
        out.set("incomplete_details", std::move(inc));
    } else if (resp.stop_reason == ir::STOP_STOP_SEQUENCE) {
        losses.push_back(make_resp_loss(
            "", "stop_sequence", ir::LOSS_UNMAPPED_VALUE,
            "Responses status carries no stop-sequence identity; the matched IR stop sequence is lost"));
        out.set("status", json::Value::string("completed"));
    } else if (resp.stop_reason == ir::STOP_REFUSAL) {
        out.set("status", json::Value::string("failed"));
        json::Value err = json::Value::object();
        err.set("code", json::Value::string("refusal"));
        err.set("message", json::Value::string(refusal_msg.value_or("")));
        out.set("error", std::move(err));
    } else {
        return invalid_argument("responses: stop reason \"" + std::string(resp.stop_reason) +
                                "\" has no Responses equivalent");
    }

    json::Value usage = json::Value::object();
    usage.set("input_tokens", json::Value::integer(resp.usage.input_tokens));
    usage.set("output_tokens", json::Value::integer(resp.usage.output_tokens));
    OXA_ASSIGN_OR_RETURN(const std::int64_t total_tokens,
                         derived_total_tokens(resp.usage.input_tokens, resp.usage.output_tokens));
    usage.set("total_tokens", json::Value::integer(total_tokens));
    if (resp.usage.input_tokens_details.has_value()) {
        usage.set("input_tokens_details", encode_input_details(*resp.usage.input_tokens_details));
    }
    if (resp.usage.output_tokens_details.has_value()) {
        json::Value details = json::Value::object();
        details.set("reasoning_tokens", json::Value::integer(resp.usage.output_tokens_details->reasoning_tokens));
        usage.set("output_tokens_details", std::move(details));
    }
    out.set("usage", std::move(usage));
    if (resp.resumption.has_value()) {
        losses.push_back(make_resp_loss(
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

    const auto finish = [](Conversion<json::Value>&& encoded) {
        return Conversion<std::optional<json::Value>>{
            std::move(encoded.value), std::move(encoded.losses)};
    };
    const auto refuse = [&terminal]() {
        return Conversion<std::optional<json::Value>>{
            std::nullopt, {ir::terminal_not_encodable_loss(terminal)}};
    };

    if (terminal.category == ir::TERMINAL_REQUIRES_ACTION) {
        if (!ir::classify_tool_calls(resp.content).any) {
            return invalid_argument(
                "responses: requires_action terminal has no tool call block");
        }
        OXA_ASSIGN_OR_RETURN(auto encoded, encode_response(resp, opts));
        return finish(std::move(encoded));
    }
    if (terminal.category == ir::TERMINAL_COMPLETED ||
        terminal.category == ir::TERMINAL_REFUSAL) {
        OXA_ASSIGN_OR_RETURN(auto encoded, encode_response(resp, opts));
        return finish(std::move(encoded));
    }
    if (terminal.category == ir::TERMINAL_INCOMPLETE) {
        const bool recognized =
            terminal.native.has_value() &&
            (*terminal.native == "max_output_tokens" ||
             *terminal.native == "content_filter");
        if (!recognized) return refuse();
        ir::Response planned = resp;
        planned.stop_reason = std::string(ir::STOP_END_TURN);
        OXA_ASSIGN_OR_RETURN(auto encoded, encode_response(planned, opts));
        encoded.value.set("status", json::Value::string("incomplete"));
        json::Value details = json::Value::object();
        details.set("reason", json::Value::string(*terminal.native));
        encoded.value.set("incomplete_details", std::move(details));
        return finish(std::move(encoded));
    }
    if (terminal.category == ir::TERMINAL_FAILED) {
        ir::Response planned = resp;
        planned.stop_reason = std::string(ir::STOP_END_TURN);
        OXA_ASSIGN_OR_RETURN(auto encoded, encode_response(planned, opts));
        encoded.value.set("status", json::Value::string("failed"));
        // A refusal part would otherwise decode back as refusal (the decoder
        // gives refusal content priority when no error object is present); the
        // error object keeps the failed terminal stable across a round-trip.
        const bool has_refusal =
            std::any_of(resp.content.begin(), resp.content.end(),
                        [](const ir::Block& block) {
                            return std::holds_alternative<ir::RefusalBlock>(block);
                        });
        if (has_refusal) {
            json::Value error = json::Value::object();
            error.set("code", json::Value::string("server_error"));
            error.set("message", json::Value::string(""));
            encoded.value.set("error", std::move(error));
        }
        return finish(std::move(encoded));
    }
    // cancelled and budget_exceeded have no Responses equivalent.
    return refuse();
}

// ---- StreamDecoder --------------------------------------------------------

StreamDecoder::StreamDecoder(Options opts) : opts_(std::move(opts)) {}

Status StreamDecoder::require_started(std::string_view event_type) {
    if (!started_) {
        return invalid_argument("responses: " + std::string(event_type) + " before response.created");
    }
    return ok_status();
}

Status StreamDecoder::require_active_item(const json::Value& ev, std::string_view event_type) {
    OXA_RETURN_IF_ERROR(require_started(event_type));
    std::int64_t out_idx = -1;
    if (const auto* oi = ev.find("output_index"); oi && oi->is_int()) out_idx = oi->as_int();
    std::string item_id;
    if (const auto* idv = ev.find("item_id"); idv && idv->is_string()) item_id = idv->as_string();
    if (!item_open_ || out_idx != output_index_ || item_id != item_id_) {
        return invalid_argument("responses: " + std::string(event_type) + " does not match the open output item");
    }
    return ok_status();
}

Status StreamDecoder::require_function_call(const json::Value& ev, std::string_view event_type) {
    OXA_RETURN_IF_ERROR(require_active_item(ev, event_type));
    if (!function_call_.has_value()) {
        return invalid_argument("responses: " + std::string(event_type) + " without an active function_call item");
    }
    return ok_status();
}

Status StreamDecoder::require_custom_tool_call(const json::Value& ev, std::string_view event_type) {
    OXA_RETURN_IF_ERROR(require_active_item(ev, event_type));
    if (!custom_tool_call_.has_value())
        return invalid_argument("responses: " + std::string(event_type) + " without an active custom_tool_call item");
    return ok_status();
}

ir::Loss StreamDecoder::unsupported_item_loss(std::int64_t output_index, std::string_view item_type) {
    std::string detail;
    if (item_type == "function_call_output") {
        detail = "N-S-10: Responses function_call_output has no supported IR block mapping; "
                 "response.output_item.done completes and is absorbed for this item-only lifecycle vector";
    } else {
        detail = "Responses streaming output item type \"" + std::string(item_type) + "\" is not decoded";
    }
    return make_resp_loss("output[" + std::to_string(output_index) + "]", "type",
                          ir::LOSS_UNSUPPORTED_SEMANTIC, std::move(detail));
}

StatusOr<std::vector<ir::Event>> StreamDecoder::replay_function_call(const StreamFunctionCall& call) {
    std::string joined;
    for (const auto& f : call.fragments) {
        joined += f;
    }
    std::int64_t index = next_block_index_++;
    std::vector<ir::Event> events;
    events.reserve(call.fragments.size() + 2);
    events.push_back(ir::ContentBlockStart{index, ir::ToolUseBlock{call.call_id, call.name, joined}});
    for (const auto& f : call.fragments) {
        events.push_back(ir::ContentBlockDelta{index, ir::InputJsonDelta{f}});
    }
    events.push_back(ir::ContentBlockStop{index});
    return events;
}

StatusOr<std::vector<ir::Event>> StreamDecoder::replay_custom_tool_call(const StreamCustomToolCall& call) {
    std::string joined;
    for (const auto& fragment : call.fragments) joined += fragment;
    const std::string final_input = call.snapshot.value_or(joined);
    if (call.snapshot.has_value() && joined != final_input && !call.fragments.empty())
        return invalid_argument("responses: custom tool input snapshot does not match delta fragments");
    std::int64_t index = next_block_index_++;
    std::vector<ir::Event> events;
    events.reserve(call.fragments.size() + 2);
    events.push_back(ir::ContentBlockStart{index, ir::CustomToolUseBlock{call.call_id, call.name, final_input}});
    if (call.fragments.empty()) events.push_back(ir::ContentBlockDelta{index, ir::CustomToolInputDelta{final_input}});
    else for (const auto& fragment : call.fragments)
        events.push_back(ir::ContentBlockDelta{index, ir::CustomToolInputDelta{fragment}});
    events.push_back(ir::ContentBlockStop{index});
    return events;
}

// Reads the native type of a snapshot part at index.
static std::optional<std::string> snapshot_part_type(const json::Value& item,
                                                     std::string_view member,
                                                     std::int64_t index) {
    if (index < 0) return std::nullopt;
    const auto* parts = item.find(std::string(member));
    if (parts == nullptr || !parts->is_array()) return std::nullopt;
    const auto& array = parts->as_array();
    if (static_cast<std::size_t>(index) >= array.size()) return std::nullopt;
    const auto* kind = array[static_cast<std::size_t>(index)].find("type");
    if (kind == nullptr) return std::string{};
    if (!kind->is_string()) return std::nullopt;
    return kind->as_string();
}

// Source members of already-dropped units that this event carries, so the
// raw audit does not report their unmodeled members again (spec/20 N-S-3).
// Absorption is scoped to the unit's own payload and verified against the
// snapshot identity and part type: a reused position, a later supported part,
// or an event-level extension still reports its own losses.
std::vector<std::string> StreamDecoder::absorbed_event_paths(const json::Value& event) const {
    std::vector<std::string> paths;
    const auto* t = event.find("type");
    const std::string_view type = t && t->is_string() ? std::string_view(t->as_string()) : std::string_view();
    std::int64_t output_index = -1;
    if (const auto* oi = event.find("output_index"); oi && oi->is_int())
        output_index = oi->as_int();
    const bool skipped_item = skipped_items_.count(output_index) != 0;
    if (type == "response.output_item.added" || type == "response.output_item.done") {
        if (skipped_item) {
            paths.emplace_back("item");
            return paths;
        }
        const auto* item = event.find("item");
        auto parts = skipped_parts_.find(output_index);
        if (item != nullptr && parts != skipped_parts_.end()) {
            for (const auto& [key, part_type] : parts->second) {
                const auto& [member, index] = key;
                if (snapshot_part_type(*item, member, index) == part_type)
                    paths.push_back("item." + member + "[" + std::to_string(index) + "]");
            }
        }
        return paths;
    }
    if (type == "response.content_part.added" || type == "response.content_part.done" ||
        type == "response.reasoning_summary_part.added" ||
        type == "response.reasoning_summary_part.done") {
        if (skipped_item) {
            paths.emplace_back("part");
            return paths;
        }
        std::int64_t content_index = -1;
        if (const auto* ci = event.find("content_index"); ci && ci->is_int())
            content_index = ci->as_int();
        auto parts = skipped_parts_.find(output_index);
        const auto* part = event.find("part");
        if (parts != skipped_parts_.end() && part != nullptr && part->is_object()) {
            const std::string member = type.find("reasoning_summary") != std::string::npos ? "summary" : "content";
            auto record = parts->second.find({member, content_index});
            const auto* kind = part->find("type");
            const auto part_type = kind && kind->is_string() ? kind->as_string() : "";
            if (record != parts->second.end() && part_type == record->second) {
                paths.emplace_back("part");
            }
        }
        return paths;
    }
    if (type == "response.completed" || type == "response.incomplete" ||
        type == "response.failed") {
        const auto* response = event.find("response");
        const auto* output = response != nullptr && response->is_object()
                                 ? response->find("output")
                                 : nullptr;
        if (output == nullptr || !output->is_array()) return paths;
        if (skipped_items_.empty() && skipped_parts_.empty()) return paths;
        const auto lookup = terminal_lookup(*response);
        const auto& items = output->as_array();
        for (std::size_t position = 0; position < items.size(); ++position) {
            const auto& item = items[position];
            auto streamed = lookup.streamed_index(item);
            if (!streamed) continue;
            if (skipped_items_.count(*streamed) != 0) {
                paths.push_back("response.output[" + std::to_string(position) + "]");
                continue;
            }
            auto parts = skipped_parts_.find(*streamed);
            if (parts == skipped_parts_.end()) continue;
            for (const auto& [key, part_type] : parts->second) {
                const auto& [member, index] = key;
                if (snapshot_part_type(item, member, index) == part_type) {
                    paths.push_back("response.output[" + std::to_string(position) + "]." +
                                    member + "[" + std::to_string(index) + "]");
                }
            }
        }
    }
    return paths;
}

Status StreamDecoder::inspect_reasoning_snapshot(
    const json::Value& item, std::int64_t output_index, const std::string& path,
    const char* label, std::vector<ir::Loss>& losses,
    std::vector<std::pair<PartKey, std::string>>& pending) const {
    auto delivered = reasoning_parts_.find(output_index);
    auto skipped = skipped_parts_.find(output_index);
    for (const std::string member : {"summary", "content"}) {
        const auto* parts = item.find(member);
        if (!parts || parts->is_null()) continue;
        if (!parts->is_array()) return invalid_argument("responses: " + path + "." + member + " must be an array");
        for (std::size_t i = 0; i < parts->as_array().size(); ++i) {
            const auto& part = parts->as_array()[i];
            if (!part.is_object()) return invalid_argument("responses: reasoning snapshot part must be an object");
            PartKey key{member, static_cast<std::int64_t>(i)};
            if (skipped != skipped_parts_.end() && skipped->second.count(key)) continue;
            const auto* kind = part.find("type");
            const std::string part_type = kind && kind->is_string() ? kind->as_string() : "";
            const auto* text = part.find("text");
            const std::string value = text && text->is_string() ? text->as_string() : "";
            if (delivered != reasoning_parts_.end()) {
                const auto found = delivered->second.find(key);
                if (found != delivered->second.end()) {
                    const bool valid_type = member == "summary"
                        ? part_type == "summary_text" || part_type == "output_text"
                        : part_type == "reasoning_text";
                    if (!valid_type || value != found->second) {
                        return invalid_argument("responses: " + path + "." + member + "[" + std::to_string(i) +
                                                "] does not match streamed reasoning");
                    }
                    continue;
                }
            }
            losses.push_back(make_resp_loss(path + "." + member + "[" + std::to_string(i) + "]", "type",
                                           ir::LOSS_UNSUPPORTED_SEMANTIC,
                                           "Responses reasoning part appears only in the " + std::string(label)));
            pending.emplace_back(std::move(key), part_type);
        }
    }
    return ok_status();
}

StreamDecoder::TerminalSnapshotLookup StreamDecoder::terminal_lookup(const json::Value& response) const {
    TerminalSnapshotLookup lookup;
    for (std::int64_t index = 0; index < next_output_index_; ++index) {
        auto found = item_identities_.find(index);
        if (found == item_identities_.end() || found->second.id.empty()) continue;
        lookup.identities[{found->second.kind, found->second.id}].push_back(index);
    }
    if (const auto* output = response.find("output"); output && output->is_array()) {
        for (const auto& item : output->as_array()) {
            if (!item.is_object()) continue;
            const auto* id = item.find("id");
            const auto* kind = item.find("type");
            if (id == nullptr || !id->is_string() || id->as_string().empty()) continue;
            if (kind == nullptr || !kind->is_string()) continue;
            lookup.snapshot_counts[{kind->as_string(), id->as_string()}]++;
        }
    }
    return lookup;
}

std::optional<std::int64_t> StreamDecoder::TerminalSnapshotLookup::streamed_index(const json::Value& item) const {
    const auto* id = item.find("id");
    if (id != nullptr && !id->is_string()) return std::nullopt;
    const auto* kind = item.find("type");
    if (kind != nullptr && !kind->is_string()) return std::nullopt;
    const std::string item_id = id != nullptr ? id->as_string() : "";
    const std::string item_kind = kind != nullptr ? kind->as_string() : "";
    if (item_id.empty()) return std::nullopt;
    const auto key = std::pair<std::string, std::string>{item_kind, item_id};
    auto matches = identities.find(key);
    auto counted = snapshot_counts.find(key);
    if (matches == identities.end() || matches->second.size() != 1 ||
        counted == snapshot_counts.end() || counted->second != 1) {
        return std::nullopt;
    }
    return matches->second[0];
}

Status StreamDecoder::terminal_message_phase_losses(const json::Value& response,
                                                    std::vector<ir::Loss>& losses) const {
    const auto* output = response.find("output");
    if (output == nullptr || !output->is_array() || output->as_array().empty()) return ok_status();
    const auto lookup = terminal_lookup(response);
    for (std::size_t position = 0; position < output->as_array().size(); ++position) {
        const auto& item = output->as_array()[position];
        if (!item.is_object()) continue;
        const auto* kind = item.find("type");
        if (kind == nullptr || !kind->is_string() || kind->as_string() != "message") continue;
        const std::string path = "response.output[" + std::to_string(position) + "]";
        auto streamed = lookup.streamed_index(item);
        const PhaseState* state = nullptr;
        if (streamed) {
            auto found = item_phases_.find(*streamed);
            if (found != item_phases_.end()) state = &found->second;
        }
        const auto* raw_phase = item.find("phase");
        if (raw_phase == nullptr || raw_phase->is_null()) {
            if (state != nullptr && state->phase) {
                return invalid_argument("responses: terminal message phase is absent but streamed item had \"" +
                                        *state->phase + "\"");
            }
            continue;
        }
        std::vector<ir::Loss> phase_losses;
        OXA_ASSIGN_OR_RETURN(auto phase, decode_message_phase(item, path, phase_losses));
        if (!phase_losses.empty() && (state == nullptr || !state->unknown_reported)) {
            losses.insert(losses.end(), phase_losses.begin(), phase_losses.end());
        }
        if (!phase || !streamed) continue;
        if (state != nullptr && state->phase) {
            if (*state->phase != *phase) {
                return invalid_argument("responses: terminal message phase \"" + *phase + "\" does not match \"" +
                                        *state->phase + "\"");
            }
            continue;
        }
        if (state == nullptr || !state->late_reported) {
            losses.push_back(make_resp_loss(path + ".phase", "phase", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                            "Responses message phase arrived after content blocks were emitted"));
        }
    }
    return ok_status();
}

Status StreamDecoder::terminal_reasoning_part_losses(const json::Value& response, std::vector<ir::Loss>& losses,
                                                     std::vector<PendingSkippedPart>& pending) const {
    const auto* output = response.find("output");
    if (output == nullptr || !output->is_array() || output->as_array().empty()) return ok_status();
    const auto lookup = terminal_lookup(response);
    for (std::size_t position = 0; position < output->as_array().size(); ++position) {
        const auto& item = output->as_array()[position];
        if (!item.is_object()) continue;
        const auto* kind = item.find("type");
        if (kind == nullptr || !kind->is_string() || kind->as_string() != std::string(ITEM_TYPE_REASONING)) continue;
        auto streamed = lookup.streamed_index(item);
        if (!streamed) continue;
        std::vector<ir::Loss> snapshot_losses;
        std::vector<std::pair<PartKey, std::string>> snapshot_pending;
        OXA_RETURN_IF_ERROR(inspect_reasoning_snapshot(item, *streamed,
            "response.output[" + std::to_string(position) + "]", "terminal response snapshot",
            snapshot_losses, snapshot_pending));
        losses.insert(losses.end(), snapshot_losses.begin(), snapshot_losses.end());
        for (auto& [key, part_type] : snapshot_pending) {
            pending.push_back(PendingSkippedPart{*streamed, std::move(key), std::move(part_type)});
        }
    }
    return ok_status();
}

StatusOr<std::vector<ir::Event>> StreamDecoder::feed(const json::Value& event) {
    const auto before = losses_.size();
    auto result = feed_unchecked(event);
    if (!result.ok()) return result;
    std::vector<ir::Loss> produced(losses_.begin() + before, losses_.end());
    produced = detail::audit_wire(event, "event", wire_profile(), std::move(produced),
                                  absorbed_event_paths(event));
    losses_.resize(before);
    losses_.insert(losses_.end(), produced.begin(), produced.end());
    return result;
}

StatusOr<std::vector<ir::Event>> StreamDecoder::feed(std::string_view wire_json) {
    OXA_ASSIGN_OR_RETURN(json::Value event, json::parse(wire_json));
    return feed(event);
}

StatusOr<std::vector<ir::Event>> StreamDecoder::feed_unchecked(const json::Value& chunk) {
    if (flushed_) return invalid_argument("responses: event fed after stream flush");
    if (terminated_) return invalid_argument("responses: event fed after terminal response");
    if (!chunk.is_object()) return invalid_argument("responses: event must be an object");

    const auto* t = chunk.find("type");
    std::string_view type = t && t->is_string() ? std::string_view(t->as_string()) : std::string_view();

    if ((apply_patch_call_.has_value() || apply_patch_result_.has_value()) &&
        (type.rfind("response.content_part.", 0) == 0 ||
         type.rfind("response.output_text.", 0) == 0 ||
         type.rfind("response.reasoning_summary_", 0) == 0 ||
         type.rfind("response.function_call_arguments.", 0) == 0 ||
         type.rfind("response.custom_tool_call_input.", 0) == 0)) {
        return invalid_argument("responses: content or delta event on apply patch item");
    }

    std::vector<ir::Event> events;

    if (type == "response.created") {
        if (started_) return invalid_argument("responses: duplicate response.created");
        const auto* resp = chunk.find("response");
        if (!resp || !resp->is_object()) return invalid_argument("responses: response.created without response");
        started_ = true;
        std::string raw_model;
        if (const auto* idv = resp->find("id"); idv && idv->is_string()) id_ = idv->as_string();
        if (const auto* mv = resp->find("model"); mv && mv->is_string()) raw_model = mv->as_string();
        model_ = opts_.model_map.map(raw_model);
        events.push_back(ir::MessageStart{id_, model_});
        return events;
    }

    if (type == "response.output_item.added") {
        OXA_RETURN_IF_ERROR(require_started("response.output_item.added"));
        if (item_open_) return invalid_argument("responses: response.output_item.added with an item still open");
        std::int64_t out_idx = -1;
        if (const auto* oi = chunk.find("output_index"); oi && oi->is_int()) out_idx = oi->as_int();
        if (out_idx != next_output_index_) {
            return invalid_argument("responses: output_item.added output_index " + std::to_string(out_idx) +
                                    ", want " + std::to_string(next_output_index_));
        }
        const auto* item = chunk.find("item");
        if (!item || !item->is_object()) return invalid_argument("responses: response.output_item.added without item");

        next_output_index_++;
        item_open_ = true;
        std::string ikind;
        if (const auto* it = item->find("type"); it && it->is_string()) ikind = it->as_string();
        item_type_ = ikind;
        output_index_ = out_idx;
        if (const auto* idv = item->find("id"); idv && idv->is_string()) item_id_ = idv->as_string();
        item_identities_[out_idx] = OutputItemIdentity{item_id_, ikind};
        skipped_call_id_.clear();
        next_content_index_ = 0;
        next_summary_index_ = 0;
        reasoning_parts_seen_ = false;
        active_member_.clear();
        item_phase_.reset();
        function_call_ = std::nullopt;
        custom_tool_call_ = std::nullopt;
        apply_patch_call_ = std::nullopt;
        apply_patch_result_ = std::nullopt;

        std::string role;
        if (const auto* rv = item->find("role"); rv && rv->is_string()) role = rv->as_string();

        if (ikind == "message" && role == "assistant") {
            const auto before = losses_.size();
            OXA_ASSIGN_OR_RETURN(item_phase_, decode_message_phase(*item, "output[" + std::to_string(out_idx) + "]", losses_));
            item_phases_[out_idx] = PhaseState{item_phase_, losses_.size() > before, false};
            return events;
        }
        if (ikind == ITEM_TYPE_REASONING || ikind == "web_search_call" || ikind == ITEM_TYPE_COMPACTION) {
            return events;
        }
        if (ikind == "function_call") {
            std::string call_id, name;
            if (const auto* cid = item->find("call_id"); cid && cid->is_string()) call_id = cid->as_string();
            if (const auto* nv = item->find("name"); nv && nv->is_string()) name = nv->as_string();
            if (item_id_.empty() || call_id.empty() || name.empty()) {
                return invalid_argument("responses: function_call item requires id, call_id, and name");
            }
            if (const auto* nsv = item->find("namespace"); nsv && nsv->is_string() && !nsv->as_string().empty()) {
                std::string ns = nsv->as_string();
                if (!name.starts_with(ns + ".")) name = ns + "." + name;
            }
            StreamFunctionCall fc;
            fc.item_id = item_id_;
            fc.output_index = out_idx;
            fc.call_id = call_id;
            fc.name = name;
            if (const auto* av = item->find("arguments"); av && av->is_string()) {
                fc.fragments.push_back(av->as_string());
            }
            function_call_ = std::move(fc);
            return events;
        }
        if (ikind == "custom_tool_call") {
            std::string call_id, name;
            if (const auto* v = item->find("call_id"); v && v->is_string()) call_id = v->as_string();
            if (const auto* v = item->find("name"); v && v->is_string()) name = v->as_string();
            const auto* input = item->find("input");
            if (item_id_.empty() || call_id.empty() || name.empty() || !input || !input->is_string() || !input->as_string().empty())
                return invalid_argument("responses: custom_tool_call added item requires id, call_id, name, and input empty string");
            if (const auto* nsv = item->find("namespace"); nsv && nsv->is_string() && !nsv->as_string().empty()) {
                std::string ns = nsv->as_string();
                if (!name.starts_with(ns + ".")) name = ns + "." + name;
            }
            custom_tool_call_ = StreamCustomToolCall{item_id_, out_idx, call_id, name, "", {}, std::nullopt};
            return events;
        }
        if (ikind == "apply_patch_call") {
            std::string call_id, status;
            if (const auto* cid = item->find("call_id"); cid && cid->is_string()) call_id = cid->as_string();
            if (const auto* st = item->find("status"); st && st->is_string()) status = st->as_string();
            const auto* op = item->find("operation");
            if (item_id_.empty() || call_id.empty() || status.empty() || !op || !op->is_object()) {
                return invalid_argument("responses: apply_patch_call requires id, call_id, status, and operation");
            }
            apply_patch_call_ = StreamApplyPatchCall{item_id_, out_idx, call_id, status, *op};
            return events;
        }
        if (ikind == "apply_patch_call_output") {
            std::string call_id, status;
            if (const auto* cid = item->find("call_id"); cid && cid->is_string()) call_id = cid->as_string();
            if (const auto* st = item->find("status"); st && st->is_string()) status = st->as_string();
            if (item_id_.empty() || call_id.empty() || status.empty()) {
                return invalid_argument("responses: apply_patch_call_output requires id, call_id, and status");
            }
            std::optional<std::string> output;
            if (const auto* ov = item->find("output"); ov != nullptr && !ov->is_null()) {
                if (!ov->is_string()) return invalid_argument("responses: apply_patch_call_output output must be a string");
                output = ov->as_string();
            }
            apply_patch_result_ = StreamApplyPatchResult{item_id_, out_idx, call_id, status, output};
            return events;
        }

        skipped_item_ = true;
        // The skipped item is carried as the event's `item` member; its
        // snapshot stays absorbed for the whole lifecycle (spec/20 N-S-3).
        skipped_items_.insert(out_idx);
        if (ikind == "function_call_output") {
            if (const auto* cid = item->find("call_id"); cid && cid->is_string()) skipped_call_id_ = cid->as_string();
        }
        losses_.push_back(unsupported_item_loss(out_idx, ikind));
        return events;
    }

    if (type == "response.content_part.added") {
        OXA_RETURN_IF_ERROR(require_active_item(chunk, "response.content_part.added"));
        if (function_call_.has_value()) {
            return invalid_argument("responses: response.content_part.added on function_call item");
        }
        if (block_open_ || skipped_part_) {
            return invalid_argument("responses: response.content_part.added with a part still open");
        }
        std::int64_t content_index = -1;
        if (const auto* ci = chunk.find("content_index"); ci && ci->is_int()) content_index = ci->as_int();
        if (content_index != next_content_index_) {
            return invalid_argument("responses: content_part.added content_index " + std::to_string(content_index) +
                                    ", want " + std::to_string(next_content_index_));
        }
        next_content_index_++;
        content_index_ = content_index;
        active_member_ = "content";

        const auto* part = chunk.find("part");
        if (!part || !part->is_object()) return invalid_argument("responses: response.content_part.added without part");
        if (skipped_item_) {
            skipped_part_ = true;
            open_skipped_member_ = "content";
            return events;
        }
        std::string ptype;
        if (const auto* pt = part->find("type"); pt && pt->is_string()) ptype = pt->as_string();
        const bool reasoning = item_type_ == ITEM_TYPE_REASONING;
        if (reasoning) reasoning_parts_seen_ = true;
        if (ptype != (reasoning ? "reasoning_text" : "output_text")) {
            if (opts_.terminal_facts && ptype == "refusal") refusal_seen_ = true;
            skipped_part_ = true;
            open_skipped_member_ = "content";
            skipped_parts_[output_index_][{"content", content_index}] = ptype;
            losses_.push_back(make_resp_loss(
                "output[" + std::to_string(output_index_) + "].content[" + std::to_string(content_index) + "]",
                "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                "Responses streaming content type \"" + ptype + "\" is not decoded in the Responses stream profile"));
            return events;
        }

        block_open_ = true;
        block_index_ = next_block_index_++;
        text_done_ = false;
        std::string txt;
        if (const auto* tv = part->find("text"); tv && tv->is_string()) txt = tv->as_string();
        if (reasoning) {
            reasoning_parts_[output_index_][{"content", content_index}] = txt;
            ir::ThinkingBlock block{txt};
            block.kind = "reasoning_text";
            events.push_back(ir::ContentBlockStart{block_index_, std::move(block)});
        } else {
            ir::TextBlock block{std::move(txt)};
            block.phase = item_phase_;
            events.push_back(ir::ContentBlockStart{block_index_, std::move(block)});
        }
        return events;
    }

    if (type == EVENT_TYPE_RESPONSE_CUSTOM_TOOL_INPUT_DELTA) {
        OXA_RETURN_IF_ERROR(require_custom_tool_call(chunk, type));
        if (custom_tool_call_->snapshot.has_value()) return invalid_argument("responses: custom tool input delta after input.done");
        const auto* delta = chunk.find("delta");
        if (!delta || !delta->is_string()) return invalid_argument("responses: custom tool input delta requires string delta");
        custom_tool_call_->fragments.push_back(delta->as_string());
        return events;
    }

    if (type == EVENT_TYPE_RESPONSE_CUSTOM_TOOL_INPUT_DONE) {
        OXA_RETURN_IF_ERROR(require_custom_tool_call(chunk, type));
        const auto* input = chunk.find("input");
        if (!input || !input->is_string()) return invalid_argument("responses: custom tool input.done requires string input");
        if (custom_tool_call_->snapshot.has_value() && *custom_tool_call_->snapshot != input->as_string())
            return invalid_argument("responses: conflicting custom tool input snapshots");
        custom_tool_call_->snapshot = input->as_string();
        return events;
    }

    if (type == "response.function_call_arguments.delta") {
        if (skipped_item_) {
            OXA_RETURN_IF_ERROR(require_active_item(chunk, "response.function_call_arguments.delta"));
            return events;
        }
        OXA_RETURN_IF_ERROR(require_function_call(chunk, "response.function_call_arguments.delta"));
        if (function_call_->arguments_done) {
            return invalid_argument("responses: response.function_call_arguments.delta after arguments.done");
        }
        std::string d;
        if (const auto* dv = chunk.find("delta"); dv && dv->is_string()) d = dv->as_string();
        function_call_->fragments.push_back(std::move(d));
        return events;
    }

    if (type == "response.function_call_arguments.done") {
        if (skipped_item_) {
            OXA_RETURN_IF_ERROR(require_active_item(chunk, "response.function_call_arguments.done"));
            return events;
        }
        OXA_RETURN_IF_ERROR(require_function_call(chunk, "response.function_call_arguments.done"));
        if (function_call_->arguments_done) {
            return invalid_argument("responses: duplicate response.function_call_arguments.done");
        }
        std::string call_id, name, args;
        if (const auto* cid = chunk.find("call_id"); cid && cid->is_string()) call_id = cid->as_string();
        if (const auto* nv = chunk.find("name"); nv && nv->is_string()) name = nv->as_string();
        if (const auto* av = chunk.find("arguments"); av && av->is_string()) args = av->as_string();
        std::string joined;
        for (const auto& f : function_call_->fragments) joined += f;
        std::string raw_name = name;
        std::string full_name = raw_name;
        if (const auto* nsv = chunk.find("namespace"); nsv && nsv->is_string() && !nsv->as_string().empty()) {
            if (!full_name.starts_with(nsv->as_string() + ".")) full_name = nsv->as_string() + "." + full_name;
        }
        bool name_matches = (name == function_call_->name || full_name == function_call_->name || function_call_->name.ends_with("." + raw_name));
        if (call_id != function_call_->call_id || !name_matches || args != joined) {
            return invalid_argument("responses: response.function_call_arguments.done does not match the active function call");
        }
        function_call_->arguments_done = true;
        return events;
    }

    if (type == "response.output_text.delta") {
        OXA_RETURN_IF_ERROR(require_active_item(chunk, "response.output_text.delta"));
        if (function_call_.has_value()) {
            return invalid_argument("responses: response.output_text.delta on function_call item");
        }
        std::int64_t content_index = -1;
        if (const auto* ci = chunk.find("content_index"); ci && ci->is_int()) content_index = ci->as_int();
        if (skipped_item_ || skipped_part_) {
            if (content_index != content_index_) {
                return invalid_argument("responses: output_text.delta content_index does not match the skipped part");
            }
            return events;
        }
        if (item_type_ == ITEM_TYPE_REASONING || !block_open_ || active_member_ != "content" || content_index != content_index_) {
            return invalid_argument("responses: output_text.delta does not match the open content part");
        }
        if (text_done_) {
            return invalid_argument("responses: output_text.delta after output_text.done");
        }
        std::string d;
        if (const auto* dv = chunk.find("delta"); dv && dv->is_string()) d = dv->as_string();
        events.push_back(ir::ContentBlockDelta{block_index_, ir::TextDelta{std::move(d)}});
        return events;
    }

    if (type == "response.output_text.done") {
        OXA_RETURN_IF_ERROR(require_active_item(chunk, "response.output_text.done"));
        if (function_call_.has_value()) {
            return invalid_argument("responses: response.output_text.done on function_call item");
        }
        std::int64_t content_index = -1;
        if (const auto* ci = chunk.find("content_index"); ci && ci->is_int()) content_index = ci->as_int();
        if (skipped_item_ || skipped_part_) {
            if (content_index != content_index_) {
                return invalid_argument("responses: output_text.done content_index does not match the skipped part");
            }
            return events;
        }
        if (item_type_ == ITEM_TYPE_REASONING || !block_open_ || active_member_ != "content" || content_index != content_index_) {
            return invalid_argument("responses: output_text.done does not match the open content part");
        }
        if (text_done_) {
            return invalid_argument("responses: duplicate output_text.done");
        }
        text_done_ = true;
        return events;
    }

    if (type == EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_ADDED) {
        OXA_RETURN_IF_ERROR(require_active_item(chunk, type));
        if (block_open_ || skipped_part_) {
            return invalid_argument("responses: reasoning_summary_part.added with a part still open");
        }
        std::int64_t content_index = -1;
        if (const auto* ci = chunk.find("content_index"); ci && ci->is_int()) content_index = ci->as_int();
        if (item_type_ != ITEM_TYPE_REASONING) return invalid_argument("responses: summary part on non-reasoning item");
        if (content_index != next_summary_index_) {
            return invalid_argument("responses: reasoning_summary_part.added content_index " +
                                    std::to_string(content_index) + ", want " +
                                    std::to_string(next_summary_index_));
        }
        next_summary_index_++;
        content_index_ = content_index;
        active_member_ = "summary";
        reasoning_parts_seen_ = true;
        const auto* part = chunk.find("part");
        if (!part || !part->is_object()) {
            return invalid_argument("responses: reasoning_summary_part.added without part");
        }
        if (skipped_item_) {
            skipped_part_ = true;
            open_skipped_member_ = "summary";
            return events;
        }
        std::string part_type;
        if (const auto* pt = part->find("type"); pt && pt->is_string()) part_type = pt->as_string();
        if (part_type != "output_text" && part_type != "summary_text") {
            skipped_part_ = true;
            open_skipped_member_ = "summary";
            skipped_parts_[output_index_][{"summary", content_index}] = part_type;
            losses_.push_back(make_resp_loss(
                "output[" + std::to_string(output_index_) + "].summary[" +
                    std::to_string(content_index) + "]",
                "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                "Responses reasoning summary type \"" + part_type + "\" is not decoded in the stream profile"));
            return events;
        }
        block_open_ = true;
        block_index_ = next_block_index_++;
        text_done_ = false;
        const auto* text = part->find("text");
        const std::string initial = text && text->is_string() ? text->as_string() : "";
        reasoning_parts_[output_index_][{"summary", content_index}] = initial;
        events.push_back(ir::ContentBlockStart{block_index_, ir::ThinkingBlock{initial, std::nullopt}});
        return events;
    }

    if (type == EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DELTA) {
        OXA_RETURN_IF_ERROR(require_active_item(chunk, type));
        std::int64_t content_index = -1;
        if (const auto* ci = chunk.find("content_index"); ci && ci->is_int()) content_index = ci->as_int();
        if (skipped_item_ || skipped_part_) {
            if (content_index != content_index_) {
                return invalid_argument("responses: reasoning_summary_text.delta content_index does not match skipped part");
            }
            return events;
        }
        if (!block_open_ || active_member_ != "summary" || content_index != content_index_) {
            return invalid_argument("responses: reasoning_summary_text.delta does not match open content part");
        }
        if (text_done_) return invalid_argument("responses: reasoning_summary_text.delta after text.done");
        std::string delta;
        if (const auto* d = chunk.find("delta"); d && d->is_string()) delta = d->as_string();
        reasoning_parts_[output_index_][{"summary", content_index}] += delta;
        events.push_back(ir::ContentBlockDelta{block_index_, ir::ThinkingDelta{std::move(delta)}});
        return events;
    }

    if (type == EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DONE) {
        OXA_RETURN_IF_ERROR(require_active_item(chunk, type));
        std::int64_t content_index = -1;
        if (const auto* ci = chunk.find("content_index"); ci && ci->is_int()) content_index = ci->as_int();
        if (skipped_item_ || skipped_part_) {
            if (content_index != content_index_) {
                return invalid_argument("responses: reasoning_summary_text.done content_index does not match skipped part");
            }
            return events;
        }
        if (!block_open_ || active_member_ != "summary" || content_index != content_index_) {
            return invalid_argument("responses: reasoning_summary_text.done does not match open content part");
        }
        if (text_done_) return invalid_argument("responses: duplicate reasoning_summary_text.done");
        const auto* text = chunk.find("text");
        if ((text && text->is_string() ? text->as_string() : "") !=
            reasoning_parts_[output_index_][{"summary", content_index}]) {
            return invalid_argument("responses: reasoning_summary_text.done text mismatch");
        }
        text_done_ = true;
        return events;
    }

    if (type == EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_DONE) {
        OXA_RETURN_IF_ERROR(require_active_item(chunk, type));
        if (!chunk.find("part")) {
            return invalid_argument("responses: reasoning_summary_part.done without part");
        }
        std::int64_t content_index = -1;
        if (const auto* ci = chunk.find("content_index"); ci && ci->is_int()) content_index = ci->as_int();
        if (skipped_part_) {
            if (open_skipped_member_ != "summary") {
                return invalid_argument("responses: reasoning_summary_part.done does not match the open content part");
            }
            if (content_index != content_index_) {
                return invalid_argument("responses: reasoning_summary_part.done content_index does not match skipped part");
            }
            skipped_part_ = false;
            open_skipped_member_.clear();
            return events;
        }
        if (!block_open_ || active_member_ != "summary" || content_index != content_index_) {
            return invalid_argument("responses: reasoning_summary_part.done does not match open content part");
        }
        const auto* part = chunk.find("part");
        const auto* text = part && part->is_object() ? part->find("text") : nullptr;
        if ((text && text->is_string() ? text->as_string() : "") !=
            reasoning_parts_[output_index_][{"summary", content_index}]) {
            return invalid_argument("responses: reasoning_summary_part.done text mismatch");
        }
        block_open_ = false;
        events.push_back(ir::ContentBlockStop{block_index_});
        return events;
    }

    if (type == EVENT_TYPE_RESPONSE_REASONING_TEXT_DELTA || type == EVENT_TYPE_RESPONSE_REASONING_TEXT_DONE) {
        OXA_RETURN_IF_ERROR(require_active_item(chunk, type));
        if (item_type_ != ITEM_TYPE_REASONING) return invalid_argument("responses: reasoning_text on non-reasoning item");
        const auto* ci = chunk.find("content_index");
        const auto index = ci && ci->is_int() ? ci->as_int() : -1;
        if (skipped_item_ || skipped_part_) {
            if (open_skipped_member_ != "content" || index != content_index_)
                return invalid_argument("responses: reasoning_text does not match skipped content part");
            return events;
        }
        if (!block_open_ || active_member_ != "content" || index != content_index_)
            return invalid_argument("responses: reasoning_text does not match open content part");
        if (text_done_) return invalid_argument("responses: reasoning_text after done");
        auto& text = reasoning_parts_[output_index_][{"content", index}];
        if (type == EVENT_TYPE_RESPONSE_REASONING_TEXT_DELTA) {
            const auto* delta = chunk.find("delta");
            const std::string fragment = delta && delta->is_string() ? delta->as_string() : "";
            text += fragment;
            events.push_back(ir::ContentBlockDelta{block_index_, ir::ThinkingDelta{fragment}});
        } else {
            const auto* snapshot = chunk.find("text");
            if ((snapshot && snapshot->is_string() ? snapshot->as_string() : "") != text)
                return invalid_argument("responses: reasoning_text.done text mismatch");
            text_done_ = true;
        }
        return events;
    }

    if (type == "response.content_part.done") {
        OXA_RETURN_IF_ERROR(require_active_item(chunk, "response.content_part.done"));
        if (function_call_.has_value()) {
            return invalid_argument("responses: response.content_part.done on function_call item");
        }
        if (!chunk.find("part")) {
            return invalid_argument("responses: response.content_part.done without part");
        }
        std::int64_t content_index = -1;
        if (const auto* ci = chunk.find("content_index"); ci && ci->is_int()) content_index = ci->as_int();
        if (skipped_part_) {
            if (open_skipped_member_ != "content") {
                return invalid_argument("responses: content_part.done does not match the open content part");
            }
            if (content_index != content_index_) {
                return invalid_argument("responses: content_part.done content_index does not match the skipped part");
            }
            skipped_part_ = false;
            open_skipped_member_.clear();
            return events;
        }
        if (!block_open_ || active_member_ != "content" || content_index != content_index_) {
            return invalid_argument("responses: content_part.done does not match the open content part");
        }
        if (!text_done_) {
            return invalid_argument("responses: content_part.done before text.done");
        }
        if (item_type_ == ITEM_TYPE_REASONING) {
            const auto* part = chunk.find("part");
            const auto* text = part && part->is_object() ? part->find("text") : nullptr;
            if ((text && text->is_string() ? text->as_string() : "") !=
                reasoning_parts_[output_index_][{"content", content_index}]) {
                return invalid_argument("responses: reasoning content_part.done text mismatch");
            }
        }
        block_open_ = false;
        events.push_back(ir::ContentBlockStop{block_index_});
        return events;
    }

    if (type == "response.output_item.done") {
        OXA_RETURN_IF_ERROR(require_started("response.output_item.done"));
        std::int64_t out_idx = -1;
        if (const auto* oi = chunk.find("output_index"); oi && oi->is_int()) out_idx = oi->as_int();
        if (!item_open_ || out_idx != output_index_) {
            return invalid_argument("responses: response.output_item.done does not match the open item");
        }
        const auto* item = chunk.find("item");
        if (!item || !item->is_object()) {
            return invalid_argument("responses: response.output_item.done does not match the open item");
        }
        std::string i_id, i_type;
        if (const auto* idv = item->find("id"); idv && idv->is_string()) i_id = idv->as_string();
        if (const auto* tv = item->find("type"); tv && tv->is_string()) i_type = tv->as_string();
        if (i_id != item_id_ || i_type != item_type_) {
            return invalid_argument("responses: response.output_item.done does not match the open item");
        }
        if (skipped_item_ && item_type_ == "function_call_output") {
            std::string cid;
            if (const auto* cv = item->find("call_id"); cv && cv->is_string()) cid = cv->as_string();
            if (cid != skipped_call_id_) {
                return invalid_argument("responses: response.output_item.done does not match the active function_call_output");
            }
        }
        if (block_open_ || skipped_part_) {
            return invalid_argument("responses: response.output_item.done with a content part still open");
        }

        if (function_call_.has_value()) {
            std::string joined;
            for (const auto& f : function_call_->fragments) joined += f;
            std::string cid, name, args;
            if (const auto* cv = item->find("call_id"); cv && cv->is_string()) cid = cv->as_string();
            if (const auto* nv = item->find("name"); nv && nv->is_string()) name = nv->as_string();
            if (const auto* av = item->find("arguments"); av && av->is_string()) args = av->as_string();
            std::string raw_name = name;
            std::string full_name = raw_name;
            if (const auto* nsv = item->find("namespace"); nsv && nsv->is_string() && !nsv->as_string().empty()) {
                if (!full_name.starts_with(nsv->as_string() + ".")) full_name = nsv->as_string() + "." + full_name;
            }
            bool name_matches = (name == function_call_->name || full_name == function_call_->name || function_call_->name.ends_with("." + raw_name));
            if (cid != function_call_->call_id || !name_matches || args != joined) {
                return invalid_argument("responses: response.output_item.done does not match the active function call");
            }
            OXA_ASSIGN_OR_RETURN(events, replay_function_call(*function_call_));
            tool_use_seen_ = true;
            function_call_ = std::nullopt;
        }
        if (custom_tool_call_.has_value()) {
            const auto* cid = item->find("call_id"); const auto* name = item->find("name"); const auto* input = item->find("input");
            std::string raw_name = name && name->is_string() ? name->as_string() : "";
            std::string full_name = raw_name;
            if (const auto* nsv = item->find("namespace"); nsv && nsv->is_string() && !nsv->as_string().empty()) {
                if (!full_name.starts_with(nsv->as_string() + ".")) full_name = nsv->as_string() + "." + full_name;
            }
            bool name_matches = (raw_name == custom_tool_call_->name || full_name == custom_tool_call_->name || custom_tool_call_->name.ends_with("." + raw_name));
            if (!cid || !cid->is_string() || !name || !name->is_string() || !input || !input->is_string() ||
                cid->as_string() != custom_tool_call_->call_id || !name_matches)
                return invalid_argument("responses: custom_tool_call.done identity does not match added item");
            if (custom_tool_call_->snapshot.has_value() && *custom_tool_call_->snapshot != input->as_string())
                return invalid_argument("responses: custom tool input snapshots conflict");
            std::string joined;
            for (const auto& fragment : custom_tool_call_->fragments) joined += fragment;
            if (!custom_tool_call_->fragments.empty() && joined != input->as_string())
                return invalid_argument("responses: custom tool input does not match delta fragments");
            custom_tool_call_->snapshot = input->as_string();
            OXA_ASSIGN_OR_RETURN(events, replay_custom_tool_call(*custom_tool_call_));
            tool_use_seen_ = true;
            custom_tool_call_ = std::nullopt;
        }
        if (apply_patch_call_.has_value()) {
            std::string cid;
            if (const auto* cv = item->find("call_id"); cv && cv->is_string()) cid = cv->as_string();
            if (cid != apply_patch_call_->call_id) {
                return invalid_argument("responses: response.output_item.done does not match the active apply patch call");
            }
            std::vector<ir::Loss> item_losses;
            OXA_ASSIGN_OR_RETURN(auto call_status, decode_apply_patch_call_status(item->find("status"), "output[" + std::to_string(output_index_) + "]", item_losses));
            OXA_ASSIGN_OR_RETURN(auto op, decode_apply_patch_operation(item->find("operation"), "output[" + std::to_string(output_index_) + "].operation", item_losses));
            if (!item_losses.empty()) {
                losses_.insert(losses_.end(), item_losses.begin(), item_losses.end());
            } else if (call_status.has_value() && op.has_value()) {
                std::int64_t b_idx = next_block_index_++;
                events.push_back(ir::ContentBlockStart{b_idx, ir::ApplyPatchToolUseBlock{cid, *call_status, *op}});
                events.push_back(ir::ContentBlockStop{b_idx});
                tool_use_seen_ = true;
            }
            const auto* st_v = item->find("status");
            const auto* op_v = item->find("operation");
            completed_apply_patch_calls_.push_back(CompletedApplyPatchCall{
                item_id_, cid, st_v && st_v->is_string() ? st_v->as_string() : "",
                op_v ? *op_v : json::Value::null()
            });
            apply_patch_call_ = std::nullopt;
        }
        if (apply_patch_result_.has_value()) {
            std::string cid;
            if (const auto* cv = item->find("call_id"); cv && cv->is_string()) cid = cv->as_string();
            if (cid != apply_patch_result_->call_id) {
                return invalid_argument("responses: response.output_item.done does not match the active apply patch result");
            }
            std::vector<ir::Loss> item_losses;
            OXA_ASSIGN_OR_RETURN(auto res_status, decode_apply_patch_result_status(item->find("status"), "output[" + std::to_string(output_index_) + "]", item_losses));
            std::optional<std::string> output;
            if (const auto* ov = item->find("output"); ov != nullptr && !ov->is_null()) {
                if (!ov->is_string()) return invalid_argument("responses: apply_patch_call_output output must be a string");
                output = ov->as_string();
            }
            if (!item_losses.empty()) {
                losses_.insert(losses_.end(), item_losses.begin(), item_losses.end());
            } else if (res_status.has_value()) {
                std::int64_t b_idx = next_block_index_++;
                events.push_back(ir::ContentBlockStart{b_idx, ir::ApplyPatchToolResultBlock{cid, *res_status, output}});
                events.push_back(ir::ContentBlockStop{b_idx});
            }
            const auto* st_v = item->find("status");
            completed_apply_patch_results_.push_back(CompletedApplyPatchResult{
                item_id_, cid, st_v && st_v->is_string() ? st_v->as_string() : "", output
            });
            apply_patch_result_ = std::nullopt;
        }

        if (item_type_ == ITEM_TYPE_MESSAGE) {
            auto& state = item_phases_[output_index_];
            const auto* raw_phase = item->find("phase");
            if ((!raw_phase || raw_phase->is_null()) && state.phase) {
                return invalid_argument("responses: output_item.done omits established phase");
            }
            std::vector<ir::Loss> phase_losses;
            OXA_ASSIGN_OR_RETURN(auto phase, decode_message_phase(*item, "output[" + std::to_string(output_index_) + "]", phase_losses));
            if (!state.unknown_reported && !phase_losses.empty()) {
                losses_.insert(losses_.end(), phase_losses.begin(), phase_losses.end());
                state.unknown_reported = true;
            }
            if (phase) {
                if (state.phase && *state.phase != *phase) return invalid_argument("responses: message phase mismatch");
                if (!state.phase) {
                    if (!state.late_reported) {
                        losses_.push_back(make_resp_loss("output[" + std::to_string(output_index_) + "].phase", "phase",
                                                         ir::LOSS_UNSUPPORTED_SEMANTIC,
                                                         "Responses message phase arrived after content blocks were emitted"));
                        state.late_reported = true;
                    }
                    state.phase = phase;
                }
            }
        }
        if (item_type_ == ITEM_TYPE_REASONING) {
            std::vector<ir::Loss> snapshot_losses;
            std::vector<std::pair<PartKey, std::string>> pending;
            OXA_RETURN_IF_ERROR(inspect_reasoning_snapshot(*item, output_index_,
                "output[" + std::to_string(output_index_) + "]", "output item snapshot", snapshot_losses, pending));
            losses_.insert(losses_.end(), snapshot_losses.begin(), snapshot_losses.end());
            for (auto& [key, part_type] : pending) skipped_parts_[output_index_][key] = std::move(part_type);
            for (const auto* name : {"summary", "content"}) {
                const auto* parts = item->find(name);
                if (parts && parts->is_array() && !parts->as_array().empty()) reasoning_parts_seen_ = true;
            }
            const auto* enc = item->find("encrypted_content");
            OXA_RETURN_IF_ERROR(require_string_ciphertext(
                enc, "output[" + std::to_string(output_index_) + "]"));
            if (enc && enc->is_string() && !enc->as_string().empty()) {
                std::int64_t b_idx = next_block_index_++;
                events.push_back(ir::ContentBlockStart{b_idx, ir::EncryptedContentBlock{enc->as_string()}});
                events.push_back(ir::ContentBlockStop{b_idx});
            } else if (!reasoning_parts_seen_) {
                // No summary/content part and no ciphertext: the same loss as
                // the non-streaming response (spec/11 N-R-13, spec/20 N-S-11).
                losses_.push_back(ir::make_loss(
                    "output[" + std::to_string(output_index_) + "]", "type",
                    ir::LOSS_UNSUPPORTED_SEMANTIC,
                    "Responses reasoning output item with empty summary carries no convertible content"));
            }
        }
        if (item_type_ == "web_search_call") {
            OXA_ASSIGN_OR_RETURN(auto block, decode_web_search_item(*item, "output[" + std::to_string(output_index_) + "]", losses_));
            std::int64_t b_idx = next_block_index_++;
            events.push_back(ir::ContentBlockStart{b_idx, std::move(block)});
            events.push_back(ir::ContentBlockStop{b_idx});
        }
        if (item_type_ == ITEM_TYPE_COMPACTION) {
            const auto* cipher = item->find("encrypted_content");
            if (!cipher || !cipher->is_string() || cipher->as_string().empty()) {
                return invalid_argument("responses: compaction item encrypted_content is required");
            }
            ir::CompactionItemBlock block{cipher->as_string(), {}, {}};
            if (const auto* id = item->find("id")) {
                if (!id->is_string()) return invalid_argument("responses: compaction id must be a string");
                block.id = id->as_string();
            }
            if (const auto* created = item->find("created_by")) {
                if (!created->is_string()) return invalid_argument("responses: compaction created_by must be a string");
                block.created_by = created->as_string();
            }
            std::int64_t b_idx = next_block_index_++;
            events.push_back(ir::ContentBlockStart{b_idx, std::move(block)});
            events.push_back(ir::ContentBlockStop{b_idx});
        }
        item_open_ = false;
        item_type_.clear();
        item_id_.clear();
        skipped_call_id_.clear();
        skipped_item_ = false;
        return events;
    }

    if (type == "response.completed" || type == "response.incomplete" || type == "response.failed") {
        OXA_RETURN_IF_ERROR(require_started(type));
        if (item_open_ || block_open_ || skipped_part_) {
            return invalid_argument("responses: " + std::string(type) + " before output lifecycle completed");
        }
        const auto* resp = chunk.find("response");
        if (!resp || !resp->is_object()) return invalid_argument("responses: " + std::string(type) + " without response");
        OXA_RETURN_IF_ERROR(validate_response_terminal_types(*resp, "response."));

        if (opts_.terminal_facts) {
            const auto* status_value = resp->find("status");
            if (status_value != nullptr && status_value->is_string() &&
                !status_value->as_string().empty()) {
                const std::string& status = status_value->as_string();
                const bool valid =
                    (type == "response.completed" && status == "completed") ||
                    (type == "response.incomplete" && status == "incomplete") ||
                    (type == "response.failed" && status == "failed");
                if (!valid) {
                    return invalid_argument("responses: " + std::string(type) + " with status \"" +
                                            status + "\"");
                }
            }
        }

        if (const auto* out_arr = resp->find("output"); out_arr && out_arr->is_array()) {
            for (const auto& it : out_arr->as_array()) {
                const auto* it_type = it.find("type");
                std::string it_kind = it_type && it_type->is_string() ? it_type->as_string() : "";
                if (it_kind == "apply_patch_call") {
                    std::string it_id = it.find("id") && it.find("id")->is_string() ? it.find("id")->as_string() : "";
                    auto prior = std::find_if(completed_apply_patch_calls_.begin(), completed_apply_patch_calls_.end(),
                        [&](const CompletedApplyPatchCall& p) { return p.id == it_id; });
                    if (prior == completed_apply_patch_calls_.end())
                        return invalid_argument("responses: terminal apply patch snapshot mismatch");
                    std::string cid = it.find("call_id") && it.find("call_id")->is_string() ? it.find("call_id")->as_string() : "";
                    std::string st = it.find("status") && it.find("status")->is_string() ? it.find("status")->as_string() : "";
                    if (cid != prior->call_id || st != prior->status)
                        return invalid_argument("responses: terminal apply patch snapshot mismatch");
                    const auto* op = it.find("operation");
                    if (!op || !op->is_object())
                        return invalid_argument("responses: terminal apply patch operation mismatch");
                    const auto* opt1 = op->find("type");
                    const auto* opt2 = prior->operation.find("type");
                    if (!opt1 || !opt2 || opt1->as_string() != opt2->as_string())
                        return invalid_argument("responses: terminal apply patch operation mismatch");
                    if (opt1->as_string() != "create_file" && opt1->as_string() != "update_file" && opt1->as_string() != "delete_file") {
                        if (!json::structurally_equal(*op, prior->operation))
                            return invalid_argument("responses: terminal apply patch operation mismatch");
                    } else {
                        const auto* opp1 = op->find("path");
                        const auto* opp2 = prior->operation.find("path");
                        if ((opp1 == nullptr) != (opp2 == nullptr))
                            return invalid_argument("responses: terminal apply patch operation mismatch");
                        if (opp1 && opp1->as_string() != opp2->as_string())
                            return invalid_argument("responses: terminal apply patch operation mismatch");
                        if (opt1->as_string() != "delete_file") {
                            const auto* opd1 = op->find("diff");
                            const auto* opd2 = prior->operation.find("diff");
                            if ((opd1 == nullptr) != (opd2 == nullptr))
                                return invalid_argument("responses: terminal apply patch diff mismatch");
                            if (opd1 && opd1->as_string() != opd2->as_string())
                                return invalid_argument("responses: terminal apply patch diff mismatch");
                        }
                    }
                } else if (it_kind == "apply_patch_call_output") {
                    std::string it_id = it.find("id") && it.find("id")->is_string() ? it.find("id")->as_string() : "";
                    auto prior = std::find_if(completed_apply_patch_results_.begin(), completed_apply_patch_results_.end(),
                        [&](const CompletedApplyPatchResult& p) { return p.id == it_id; });
                    if (prior == completed_apply_patch_results_.end())
                        return invalid_argument("responses: terminal apply patch snapshot mismatch");
                    std::string cid = it.find("call_id") && it.find("call_id")->is_string() ? it.find("call_id")->as_string() : "";
                    std::string st = it.find("status") && it.find("status")->is_string() ? it.find("status")->as_string() : "";
                    if (cid != prior->call_id || st != prior->status)
                        return invalid_argument("responses: terminal apply patch snapshot mismatch");
                    std::optional<std::string> output;
                    if (const auto* ov = it.find("output"); ov && ov->is_string()) output = ov->as_string();
                    if (output != prior->output)
                        return invalid_argument("responses: terminal apply patch output mismatch");
                }
            }
        }

        std::vector<ir::Loss> terminal_losses;
        std::vector<PendingSkippedPart> pending_parts;
        OXA_RETURN_IF_ERROR(terminal_message_phase_losses(*resp, terminal_losses));
        OXA_RETURN_IF_ERROR(terminal_reasoning_part_losses(*resp, terminal_losses, pending_parts));

        bool snapshot_refusal = false;
        if (opts_.terminal_facts) {
            if (const auto* out_arr = resp->find("output"); out_arr && out_arr->is_array()) {
                for (const auto& it : out_arr->as_array()) {
                    const auto* it_type = it.find("type");
                    if (!it_type || !it_type->is_string() ||
                        it_type->as_string() != "message") {
                        continue;
                    }
                    const auto* content = it.find("content");
                    if (!content || !content->is_array()) continue;
                    for (const auto& part : content->as_array()) {
                        const auto* pt = part.find("type");
                        if (pt && pt->is_string() && pt->as_string() == "refusal") {
                            snapshot_refusal = true;
                        }
                    }
                }
            }
        }
        auto [stop_reason, s_losses] = decode_status(*resp, tool_use_seen_, "response.");
        if (opts_.terminal_facts && (refusal_seen_ || snapshot_refusal)) {
            const auto* err = resp->find("error");
            if (!(err != nullptr && err->is_object())) {
                stop_reason = std::string(ir::STOP_REFUSAL);
            }
        }

        ir::Usage usage;
        if (const auto* uv = resp->find("usage"); uv && !uv->is_null()) {
            OXA_RETURN_IF_ERROR(validate_usage_object(uv, "responses: usage"));
            OXA_ASSIGN_OR_RETURN(usage.input_tokens,
                                 usage_total(*uv, "input_tokens", "responses: usage.input_tokens"));
            OXA_ASSIGN_OR_RETURN(usage.output_tokens,
                                 usage_total(*uv, "output_tokens", "responses: usage.output_tokens"));
            OXA_ASSIGN_OR_RETURN(const json::Value* input_details,
                                 usage_detail_member(*uv, "input_tokens_details", "input_token_details"));
            if (input_details != nullptr) {
                OXA_ASSIGN_OR_RETURN(auto input, decode_input_details(*input_details));
                usage.input_tokens_details = std::move(input);
            }
            OXA_ASSIGN_OR_RETURN(const json::Value* output_details,
                                 usage_detail_member(*uv, "output_tokens_details", "output_token_details"));
            if (output_details != nullptr) {
                OXA_ASSIGN_OR_RETURN(auto reasoning, usage_count(*output_details, "reasoning_tokens",
                                                                 "responses: usage.output_tokens_details.reasoning_tokens"));
                usage.output_tokens_details = ir::OutputTokensDetails{reasoning};
            }
        }

        // The terminal losses and their skipped-part records commit only after
        // usage validates, so a rejected terminal event can be retried
        // (spec/20 §2.2).
        losses_.insert(losses_.end(), terminal_losses.begin(), terminal_losses.end());
        for (auto& part : pending_parts) {
            skipped_parts_[part.output_index][std::move(part.key)] = std::move(part.part_type);
        }
        std::optional<ir::Terminal> terminal;
        if (opts_.terminal_facts) {
            terminal = derive_terminal(*resp, stop_reason);
        }
        losses_.insert(losses_.end(), s_losses.begin(), s_losses.end());
        terminated_ = true;
        terminal_ = terminal;
        events.push_back(ir::MessageDelta{stop_reason, std::nullopt, usage, std::move(terminal)});
        events.push_back(ir::MessageDone{});
        return events;
    }

    // Unknown event types: absorb identity-matching descendants of an active
    // skipped unit (N-S-3); validate identity against the open supported unit
    // otherwise; keep at most one loss per event.
    const bool has_identity = chunk.find("output_index") != nullptr ||
                              chunk.find("item_id") != nullptr ||
                              chunk.find("content_index") != nullptr;
    auto content_index_of = [&chunk]() -> std::int64_t {
        if (const auto* ci = chunk.find("content_index"); ci && ci->is_int()) return ci->as_int();
        return -1;
    };
    if (skipped_item_ || skipped_part_) {
        if (has_identity) {
            if (auto st = require_active_item(chunk, type); !st.ok()) return st;
            if (skipped_part_ && !skipped_item_) {
                const std::int64_t content_index = content_index_of();
                if (content_index != content_index_)
                    return invalid_argument("responses: " + std::string(type) +
                                            " does not match the skipped content part");
            }
            return events;  // absorbed
        }
    } else if (has_identity) {
        if (auto st = require_active_item(chunk, type); !st.ok()) return st;
        if (block_open_) {
            if (content_index_of() != content_index_)
                return invalid_argument("responses: " + std::string(type) +
                                        " does not match the open content part");
        } else if (chunk.find("content_index") != nullptr) {
            return invalid_argument("responses: " + std::string(type) + " has no open content part");
        }
    }

    losses_.push_back(make_resp_loss(
        "type", "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
        "Responses stream event type \"" + std::string(type) + "\" is not decoded in the Responses stream profile"));
    return events;
}

StatusOr<std::vector<ir::Event>> StreamDecoder::flush() {
    if (flushed_) return invalid_argument("responses: stream flushed twice");
    if (!terminated_) return invalid_argument("responses: stream ended without a terminal response event");
    flushed_ = true;
    return std::vector<ir::Event>{};
}

// ---- StreamEncoder --------------------------------------------------------

static std::string stream_generated_item_id(std::string_view prefix, std::int64_t ordinal) {
    char buf[64];
    std::snprintf(buf, sizeof(buf), "%.*s_abc%03lld", static_cast<int>(prefix.size()), prefix.data(),
                  static_cast<long long>(123 + 333 * ordinal));
    return std::string(buf);
}

StreamEncoder::StreamEncoder(Options opts) : opts_(std::move(opts)) {}

std::pair<StreamEncoder::StreamOutputItem, json::Value> StreamEncoder::open_message_item(std::string_view phase) {
    std::string item_id = stream_generated_item_id("msg", next_message_item_++);
    std::int64_t output_index = next_output_index_++;
    StreamOutputItem item;
    item.kind = OutputItemKind::Message;
    item.id = item_id;
    item.output_index = output_index;
    item.phase = std::string(phase);

    json::Value event = json::Value::object();
    event.set("type", json::Value::string("response.output_item.added"));
    event.set("output_index", json::Value::integer(output_index));
    json::Value i = json::Value::object();
    i.set("id", json::Value::string(item_id));
    i.set("type", json::Value::string("message"));
    i.set("status", json::Value::string("in_progress"));
    i.set("role", json::Value::string("assistant"));
    if (!phase.empty()) {
        i.set("phase", json::Value::string(std::string(phase)));
    }
    event.set("item", std::move(i));

    return {std::move(item), std::move(event)};
}

std::pair<StreamEncoder::StreamOutputItem, json::Value> StreamEncoder::open_reasoning_item() {
    std::string item_id = stream_generated_item_id("rs", next_reasoning_item_++);
    std::int64_t output_index = next_output_index_++;
    StreamOutputItem item;
    item.kind = OutputItemKind::Reasoning;
    item.id = item_id;
    item.output_index = output_index;

    json::Value event = json::Value::object();
    event.set("type", json::Value::string("response.output_item.added"));
    event.set("output_index", json::Value::integer(output_index));
    json::Value reasoning = json::Value::object();
    reasoning.set("id", json::Value::string(item_id));
    reasoning.set("type", json::Value::string(std::string(ITEM_TYPE_REASONING)));
    reasoning.set("status", json::Value::string("in_progress"));
    event.set("item", std::move(reasoning));
    return {std::move(item), std::move(event)};
}

std::pair<StreamEncoder::StreamOutputItem, json::Value> StreamEncoder::open_function_call_item(
    std::string_view call_id, std::string_view name) {
    std::string item_id = stream_generated_item_id("fc", next_function_item_++);
    std::int64_t output_index = next_output_index_++;
    auto dot_idx = name.find('.');
    std::string raw_name = dot_idx != std::string_view::npos ? std::string(name.substr(dot_idx + 1)) : std::string(name);
    std::string ns = dot_idx != std::string_view::npos ? std::string(name.substr(0, dot_idx)) : "";
    StreamOutputItem item;
    item.kind = OutputItemKind::FunctionCall;
    item.id = item_id;
    item.output_index = output_index;
    item.call_id = std::string(call_id);
    item.name = raw_name;
    item.namespace_val = ns;

    json::Value event = json::Value::object();
    event.set("type", json::Value::string("response.output_item.added"));
    event.set("output_index", json::Value::integer(output_index));
    json::Value i = json::Value::object();
    i.set("id", json::Value::string(item_id));
    i.set("type", json::Value::string("function_call"));
    i.set("status", json::Value::string("in_progress"));
    i.set("call_id", json::Value::string(std::string(call_id)));
    i.set("name", json::Value::string(raw_name));
    if (!ns.empty()) i.set("namespace", json::Value::string(ns));
    event.set("item", std::move(i));

    return {std::move(item), std::move(event)};
}

std::pair<StreamEncoder::StreamOutputItem, json::Value> StreamEncoder::open_custom_tool_call_item(
    std::string_view call_id, std::string_view name) {
    std::string item_id = "ctc_" + std::to_string(next_custom_item_++);
    std::int64_t output_index = next_output_index_++;
    auto dot_idx = name.find('.');
    std::string raw_name = dot_idx != std::string_view::npos ? std::string(name.substr(dot_idx + 1)) : std::string(name);
    std::string ns = dot_idx != std::string_view::npos ? std::string(name.substr(0, dot_idx)) : "";
    StreamOutputItem item; item.kind = OutputItemKind::CustomToolCall; item.id = item_id;
    item.output_index = output_index; item.call_id = std::string(call_id); item.name = raw_name; item.namespace_val = ns;
    json::Value event = json::Value::object();
    event.set("type", json::Value::string("response.output_item.added"));
    event.set("output_index", json::Value::integer(output_index));
    json::Value wire_item = json::Value::object();
    wire_item.set("id", json::Value::string(item_id));
    wire_item.set("type", json::Value::string("custom_tool_call"));
    wire_item.set("call_id", json::Value::string(std::string(call_id)));
    wire_item.set("name", json::Value::string(raw_name));
    if (!ns.empty()) wire_item.set("namespace", json::Value::string(ns));
    wire_item.set("input", json::Value::string(""));
    event.set("item", std::move(wire_item));
    return {std::move(item), std::move(event)};
}

json::Value StreamEncoder::close_reasoning_item() {
    auto item = std::move(*active_item_);
    active_item_ = std::nullopt;
    json::Value completed = json::Value::object();
    completed.set("id", json::Value::string(item.id));
    completed.set("type", json::Value::string(std::string(ITEM_TYPE_REASONING)));
    completed.set("status", json::Value::string("completed"));
    if (!item.summary.empty()) {
        json::Value summary = json::Value::array();
        for (auto& part : item.summary) summary.push_back(std::move(part));
        completed.set("summary", std::move(summary));
    }
    if (!item.content.empty()) {
        json::Value content = json::Value::array();
        for (auto& part : item.content) content.push_back(std::move(part));
        completed.set("content", std::move(content));
    }
    if (!item.encrypted_content.empty()) {
        completed.set("encrypted_content", json::Value::string(item.encrypted_content));
    }

    json::Value event = json::Value::object();
    event.set("type", json::Value::string("response.output_item.done"));
    event.set("output_index", json::Value::integer(item.output_index));
    event.set("item", completed);
    completed_.push_back(std::move(completed));
    return event;
}

json::Value StreamEncoder::close_message_item() {
    auto item = std::move(*active_item_);
    active_item_ = std::nullopt;

    json::Value completed = json::Value::object();
    completed.set("id", json::Value::string(item.id));
    completed.set("type", json::Value::string("message"));
    completed.set("status", json::Value::string("completed"));
    completed.set("role", json::Value::string("assistant"));
    if (!item.phase.empty()) {
        completed.set("phase", json::Value::string(item.phase));
    }
    json::Value content_arr = json::Value::array();
    for (auto& c : item.content) {
        content_arr.push_back(std::move(c));
    }
    completed.set("content", std::move(content_arr));

    json::Value event = json::Value::object();
    event.set("type", json::Value::string("response.output_item.done"));
    event.set("output_index", json::Value::integer(item.output_index));
    event.set("item", completed);

    completed_.push_back(std::move(completed));
    return event;
}

StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> StreamEncoder::start_text_block(
    std::int64_t index, const ir::TextBlock& block, std::size_t ordinal) {
    std::vector<json::Value> out;
    std::vector<ir::Loss> losses;
    bool citation_loss_seen = false;
    if (block.citations.has_value() && !block.citations->empty()) {
        citation_loss_seen = true;
        losses.push_back(make_resp_loss(
            "events[" + std::to_string(ordinal) + "].block.citations", "citations",
            ir::LOSS_UNSUPPORTED_SEMANTIC,
            "anthropic text citations; the target face cannot preserve source locations and replay metadata"));
    }
    const std::string phase = block.phase.value_or("");
    if (active_item_.has_value()) {
        if (active_item_->kind == OutputItemKind::Reasoning) {
            out.push_back(close_reasoning_item());
        } else if (active_item_->kind == OutputItemKind::Message) {
            if (active_item_->phase != phase) {
                out.push_back(close_message_item());
            }
        } else {
            return invalid_argument("responses: TextBlock cannot open before the active function_call item completes");
        }
    }
    if (!active_item_.has_value()) {
        auto [item, added] = open_message_item(phase);
        active_item_ = std::move(item);
        out.push_back(std::move(added));
    }

    std::int64_t content_index = active_item_->next_content_index++;
    json::Value part = json::Value::object();
    part.set("type", json::Value::string("output_text"));
    part.set("text", json::Value::string(block.text));
    part.set("annotations", json::Value::array());
    active_item_->content.push_back(part);

    StreamEncodeBlock eb;
    eb.index = index;
    eb.kind = OutputItemKind::Message;
    eb.content_index = content_index;
    eb.text = block.text;
    eb.citation_loss_seen = citation_loss_seen;
    eb.ordinal = ordinal;
    active_block_ = std::move(eb);

    json::Value added_part = json::Value::object();
    added_part.set("type", json::Value::string("response.content_part.added"));
    added_part.set("item_id", json::Value::string(active_item_->id));
    added_part.set("output_index", json::Value::integer(active_item_->output_index));
    added_part.set("content_index", json::Value::integer(content_index));
    added_part.set("part", std::move(part));
    out.push_back(std::move(added_part));

    return std::make_pair(std::move(out), std::move(losses));
}

StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> StreamEncoder::start_thinking_block(
    std::int64_t index, const ir::ThinkingBlock& block, std::size_t ordinal) {
    std::vector<json::Value> out;
    if (active_item_.has_value()) {
        if (active_item_->kind == OutputItemKind::Message) {
            out.push_back(close_message_item());
        } else if (active_item_->kind != OutputItemKind::Reasoning) {
            return invalid_argument("responses: ThinkingBlock cannot open before the active function_call item completes");
        }
    }
    if (!active_item_.has_value()) {
        auto [item, added] = open_reasoning_item();
        active_item_ = std::move(item);
        out.push_back(std::move(added));
    }
    const bool reasoning_content = block.kind.has_value() && *block.kind == "reasoning_text";
    std::int64_t content_index;
    json::Value part = json::Value::object();
    json::Value part_added = json::Value::object();
    if (reasoning_content) {
        content_index = active_item_->next_content_index++;
        part.set("type", json::Value::string(std::string(PART_TYPE_REASONING_TEXT)));
        part.set("text", json::Value::string(block.thinking));
        active_item_->content.push_back(part);
        part_added.set("type", json::Value::string(std::string(EVENT_TYPE_RESPONSE_CONTENT_PART_ADDED)));
    } else {
        content_index = active_item_->next_summary_index++;
        part.set("type", json::Value::string(std::string(PART_TYPE_OUTPUT_TEXT)));
        part.set("text", json::Value::string(block.thinking));
        part.set("annotations", json::Value::array());
        active_item_->summary.push_back(part);
        part_added.set("type", json::Value::string(std::string(EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_ADDED)));
    }

    StreamEncodeBlock encoded;
    encoded.index = index;
    encoded.kind = OutputItemKind::Reasoning;
    encoded.content_index = content_index;
    encoded.text = block.thinking;
    encoded.signature = block.signature.value_or("");
    encoded.reasoning_content = reasoning_content;
    encoded.ordinal = ordinal;
    active_block_ = std::move(encoded);

    part_added.set("item_id", json::Value::string(active_item_->id));
    part_added.set("output_index", json::Value::integer(active_item_->output_index));
    part_added.set("content_index", json::Value::integer(content_index));
    part_added.set("part", std::move(part));
    out.push_back(std::move(part_added));
    std::vector<ir::Loss> losses;
    if (block.signature && !block.signature->empty()) {
        active_block_->part_signature_reported = true;
        losses.push_back(make_resp_loss(
            "events[" + std::to_string(ordinal) + "].block", "signature",
            ir::LOSS_UNMAPPED_FIELD,
            "Responses carries no signature on message content parts or function_call items"));
    }
    return std::make_pair(std::move(out), std::move(losses));
}

// Encrypted thinking replay state has no Responses output item: the block is
// tracked only to keep the event grammar, and the whole block is dropped with
// a single unsupported-semantic loss.
StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> StreamEncoder::start_redacted_block(
    std::int64_t index, std::size_t ordinal) {
    StreamEncodeBlock eb;
    eb.index = index;
    eb.kind = OutputItemKind::Redacted;
    eb.ordinal = ordinal;
    active_block_ = std::move(eb);
    return std::make_pair(
        std::vector<json::Value>{},
        std::vector<ir::Loss>{make_resp_loss(
            "events[" + std::to_string(ordinal) + "].block", "type",
            ir::LOSS_UNSUPPORTED_SEMANTIC,
            "anthropic encrypted thinking replay state; the target face cannot preserve this block")});
}

StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> StreamEncoder::start_function_call_block(
    std::int64_t index, const ir::ToolUseBlock& block) {
    if (block.id.empty() || block.name.empty()) {
        return invalid_argument("responses: ToolUseBlock requires nonempty ID and name");
    }
    std::vector<json::Value> out;
    if (active_item_.has_value()) {
        if (active_item_->kind == OutputItemKind::Message) {
            out.push_back(close_message_item());
        } else if (active_item_->kind == OutputItemKind::Reasoning) {
            out.push_back(close_reasoning_item());
        } else {
            return invalid_argument("responses: ToolUseBlock cannot open before the active function_call item completes");
        }
    }
    auto [item, added] = open_function_call_item(block.id, block.name);
    active_item_ = std::move(item);

    StreamEncodeBlock eb;
    eb.index = index;
    eb.kind = OutputItemKind::FunctionCall;
    eb.tool_input = block.input;
    active_block_ = std::move(eb);

    out.push_back(std::move(added));
    return std::make_pair(std::move(out), std::vector<ir::Loss>{});
}

StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> StreamEncoder::start_custom_tool_call_block(
    std::int64_t index, const ir::CustomToolUseBlock& block) {
    if (block.id.empty() || block.name.empty()) return invalid_argument("responses: CustomToolUseBlock requires nonempty ID and name");
    std::vector<json::Value> out;
    if (active_item_.has_value()) {
        if (active_item_->kind == OutputItemKind::Message) out.push_back(close_message_item());
        else if (active_item_->kind == OutputItemKind::Reasoning) out.push_back(close_reasoning_item());
        else return invalid_argument("responses: custom tool call cannot open before the active call completes");
    }
    auto [item, added] = open_custom_tool_call_item(block.id, block.name);
    active_item_ = std::move(item);
    StreamEncodeBlock eb; eb.index = index; eb.kind = OutputItemKind::CustomToolCall; eb.tool_input = block.input;
    active_block_ = std::move(eb); out.push_back(std::move(added));
    return std::make_pair(std::move(out), std::vector<ir::Loss>{});
}

StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> StreamEncoder::stop_text_block() {
    if (!active_item_.has_value() || active_item_->kind != OutputItemKind::Message) {
        return invalid_argument("responses: text block without an active message item");
    }
    auto block = std::move(*active_block_);
    active_block_ = std::nullopt;

    json::Value part = json::Value::object();
    part.set("type", json::Value::string("output_text"));
    part.set("text", json::Value::string(block.text));
    part.set("annotations", json::Value::array());
    active_item_->content[block.content_index] = part;

    std::string item_id = active_item_->id;
    std::int64_t output_index = active_item_->output_index;

    std::vector<json::Value> out;
    json::Value text_done = json::Value::object();
    text_done.set("type", json::Value::string("response.output_text.done"));
    text_done.set("item_id", json::Value::string(item_id));
    text_done.set("output_index", json::Value::integer(output_index));
    text_done.set("content_index", json::Value::integer(block.content_index));
    text_done.set("text", json::Value::string(block.text));
    out.push_back(std::move(text_done));

    json::Value part_done = json::Value::object();
    part_done.set("type", json::Value::string("response.content_part.done"));
    part_done.set("item_id", json::Value::string(item_id));
    part_done.set("output_index", json::Value::integer(output_index));
    part_done.set("content_index", json::Value::integer(block.content_index));
    part_done.set("part", std::move(part));
    out.push_back(std::move(part_done));

    return std::make_pair(std::move(out), std::vector<ir::Loss>{});
}

StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> StreamEncoder::stop_thinking_block() {
    if (!active_item_.has_value() || active_item_->kind != OutputItemKind::Reasoning) {
        return invalid_argument("responses: thinking block without an active reasoning item");
    }
    auto block = std::move(*active_block_);
    active_block_ = std::nullopt;
    const std::size_t content_index = static_cast<std::size_t>(block.content_index);
    std::vector<json::Value>& parts = block.reasoning_content ? active_item_->content : active_item_->summary;
    parts[content_index].set("text", json::Value::string(block.text));

    std::vector<json::Value> out;
    if (block.reasoning_content) {
        json::Value text_done = json::Value::object();
        text_done.set("type", json::Value::string(std::string(EVENT_TYPE_RESPONSE_REASONING_TEXT_DONE)));
        text_done.set("item_id", json::Value::string(active_item_->id));
        text_done.set("output_index", json::Value::integer(active_item_->output_index));
        text_done.set("content_index", json::Value::integer(block.content_index));
        text_done.set("text", json::Value::string(block.text));
        out.push_back(std::move(text_done));

        json::Value part_done = json::Value::object();
        part_done.set("type", json::Value::string(std::string(EVENT_TYPE_RESPONSE_CONTENT_PART_DONE)));
        part_done.set("item_id", json::Value::string(active_item_->id));
        part_done.set("output_index", json::Value::integer(active_item_->output_index));
        part_done.set("content_index", json::Value::integer(block.content_index));
        part_done.set("part", parts[content_index]);
        out.push_back(std::move(part_done));
    } else {
        json::Value part_done = json::Value::object();
        part_done.set("type", json::Value::string(std::string(EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_DONE)));
        part_done.set("item_id", json::Value::string(active_item_->id));
        part_done.set("output_index", json::Value::integer(active_item_->output_index));
        part_done.set("content_index", json::Value::integer(block.content_index));
        part_done.set("part", parts[content_index]);
        out.push_back(std::move(part_done));
    }

    std::vector<ir::Loss> losses;
    return std::make_pair(std::move(out), std::move(losses));
}

StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> StreamEncoder::stop_function_call_block() {
    if (!active_item_.has_value() || active_item_->kind != OutputItemKind::FunctionCall) {
        return invalid_argument("responses: tool block without an active function_call item");
    }
    auto block = std::move(*active_block_);
    active_block_ = std::nullopt;

    std::vector<json::Value> out;
    if (block.fragments.empty()) {
        block.fragments.push_back(block.tool_input);
        json::Value delta = json::Value::object();
        delta.set("type", json::Value::string("response.function_call_arguments.delta"));
        delta.set("item_id", json::Value::string(active_item_->id));
        delta.set("output_index", json::Value::integer(active_item_->output_index));
        delta.set("delta", json::Value::string(block.tool_input));
        out.push_back(std::move(delta));
    }
    std::string arguments;
    for (const auto& f : block.fragments) {
        arguments += f;
    }
    if (arguments != block.tool_input) {
        return invalid_argument("responses: ToolUseBlock input does not equal concatenated InputJSONDelta fragments");
    }

    json::Value completed = json::Value::object();
    completed.set("id", json::Value::string(active_item_->id));
    completed.set("type", json::Value::string("function_call"));
    completed.set("status", json::Value::string("completed"));
    completed.set("call_id", json::Value::string(active_item_->call_id));
    completed.set("name", json::Value::string(active_item_->name));
    if (!active_item_->namespace_val.empty()) {
        completed.set("namespace", json::Value::string(active_item_->namespace_val));
    }
    completed.set("arguments", json::Value::string(arguments));

    json::Value args_done = json::Value::object();
    args_done.set("type", json::Value::string("response.function_call_arguments.done"));
    args_done.set("item_id", json::Value::string(active_item_->id));
    args_done.set("output_index", json::Value::integer(active_item_->output_index));
    args_done.set("call_id", json::Value::string(active_item_->call_id));
    args_done.set("name", json::Value::string(active_item_->name));
    args_done.set("arguments", json::Value::string(arguments));
    out.push_back(std::move(args_done));

    json::Value item_done = json::Value::object();
    item_done.set("type", json::Value::string("response.output_item.done"));
    item_done.set("output_index", json::Value::integer(active_item_->output_index));
    item_done.set("item", completed);
    out.push_back(std::move(item_done));

    completed_.push_back(std::move(completed));
    active_item_ = std::nullopt;
    return std::make_pair(std::move(out), std::vector<ir::Loss>{});
}

StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> StreamEncoder::stop_custom_tool_call_block() {
    if (!active_item_.has_value() || active_item_->kind != OutputItemKind::CustomToolCall)
        return invalid_argument("responses: custom tool block without an active custom_tool_call item");
    auto block = std::move(*active_block_); active_block_ = std::nullopt;
    std::vector<json::Value> out;
    if (block.fragments.empty()) {
        block.fragments.push_back(block.tool_input);
        json::Value delta = json::Value::object();
        delta.set("type", json::Value::string(std::string(EVENT_TYPE_RESPONSE_CUSTOM_TOOL_INPUT_DELTA)));
        delta.set("item_id", json::Value::string(active_item_->id));
        delta.set("output_index", json::Value::integer(active_item_->output_index));
        delta.set("delta", json::Value::string(block.tool_input));
        out.push_back(std::move(delta));
    }
    std::string input;
    for (const auto& fragment : block.fragments) input += fragment;
    if (input != block.tool_input) return invalid_argument("responses: CustomToolUseBlock input does not equal custom input delta fragments");
    json::Value snapshot = json::Value::object();
    snapshot.set("type", json::Value::string(std::string(EVENT_TYPE_RESPONSE_CUSTOM_TOOL_INPUT_DONE)));
    snapshot.set("item_id", json::Value::string(active_item_->id));
    snapshot.set("output_index", json::Value::integer(active_item_->output_index));
    snapshot.set("input", json::Value::string(input)); out.push_back(std::move(snapshot));
    json::Value completed = json::Value::object();
    completed.set("id", json::Value::string(active_item_->id));
    completed.set("type", json::Value::string("custom_tool_call"));
    completed.set("call_id", json::Value::string(active_item_->call_id));
    completed.set("name", json::Value::string(active_item_->name));
    if (!active_item_->namespace_val.empty()) {
        completed.set("namespace", json::Value::string(active_item_->namespace_val));
    }
    completed.set("input", json::Value::string(input));
    json::Value done = json::Value::object();
    done.set("type", json::Value::string("response.output_item.done"));
    done.set("output_index", json::Value::integer(active_item_->output_index));
    done.set("item", completed); out.push_back(std::move(done));
    completed_.push_back(std::move(completed)); active_item_ = std::nullopt;
    return std::make_pair(std::move(out), std::vector<ir::Loss>{});
}

StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> StreamEncoder::start_apply_patch_call_block(
    std::int64_t index, const ir::ApplyPatchToolUseBlock& block) {
    if (block.id.empty()) {
        return invalid_argument("responses: ApplyPatchToolUseBlock requires nonempty ID");
    }
    std::vector<json::Value> out;
    if (active_item_.has_value()) {
        if (active_item_->kind == OutputItemKind::Message) {
            out.push_back(close_message_item());
        } else if (active_item_->kind == OutputItemKind::Reasoning) {
            out.push_back(close_reasoning_item());
        } else {
            return invalid_argument("responses: ApplyPatchToolUseBlock cannot open before active item completes");
        }
    }
    std::string item_id = "apc_" + std::to_string(next_apply_patch_call_item_++);
    std::int64_t output_index = next_output_index_++;
    StreamOutputItem item;
    item.kind = OutputItemKind::ApplyPatchCall;
    item.id = item_id;
    item.output_index = output_index;
    item.call_id = block.id;
    active_item_ = std::move(item);

    StreamEncodeBlock eb;
    eb.index = index;
    eb.kind = OutputItemKind::ApplyPatchCall;
    active_block_ = std::move(eb);
    active_apply_patch_block_ = block;

    json::Value event = json::Value::object();
    event.set("type", json::Value::string("response.output_item.added"));
    event.set("output_index", json::Value::integer(output_index));
    json::Value wire = json::Value::object();
    wire.set("id", json::Value::string(item_id));
    wire.set("type", json::Value::string("apply_patch_call"));
    wire.set("call_id", json::Value::string(block.id));
    wire.set("status", json::Value::string("in_progress"));
    wire.set("operation", encode_apply_patch_operation(block.operation));
    event.set("item", std::move(wire));
    out.push_back(std::move(event));
    return std::make_pair(std::move(out), std::vector<ir::Loss>{});
}

StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> StreamEncoder::stop_apply_patch_call_block() {
    if (!active_item_.has_value() || active_item_->kind != OutputItemKind::ApplyPatchCall) {
        return invalid_argument("responses: apply_patch_call stop without active item");
    }
    const auto* ap = std::get_if<ir::ApplyPatchToolUseBlock>(&*active_apply_patch_block_);
    if (!ap) return invalid_argument("responses: missing active apply_patch_call block");

    active_block_ = std::nullopt;
    json::Value completed = json::Value::object();
    completed.set("id", json::Value::string(active_item_->id));
    completed.set("type", json::Value::string("apply_patch_call"));
    completed.set("call_id", json::Value::string(ap->id));
    completed.set("status", json::Value::string(ap->status));
    completed.set("operation", encode_apply_patch_operation(ap->operation));

    json::Value event = json::Value::object();
    event.set("type", json::Value::string("response.output_item.done"));
    event.set("output_index", json::Value::integer(active_item_->output_index));
    event.set("item", completed);

    completed_.push_back(std::move(completed));
    active_item_ = std::nullopt;
    active_apply_patch_block_ = std::nullopt;
    return std::make_pair(std::vector<json::Value>{std::move(event)}, std::vector<ir::Loss>{});
}

StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> StreamEncoder::start_apply_patch_result_block(
    std::int64_t index, const ir::ApplyPatchToolResultBlock& block) {
    if (block.tool_use_id.empty()) {
        return invalid_argument("responses: ApplyPatchToolResultBlock requires nonempty tool_use_id");
    }
    std::vector<json::Value> out;
    if (active_item_.has_value()) {
        if (active_item_->kind == OutputItemKind::Message) {
            out.push_back(close_message_item());
        } else if (active_item_->kind == OutputItemKind::Reasoning) {
            out.push_back(close_reasoning_item());
        } else {
            return invalid_argument("responses: ApplyPatchToolResultBlock cannot open before active item completes");
        }
    }
    std::string item_id = "apco_" + std::to_string(next_apply_patch_result_item_++);
    std::int64_t output_index = next_output_index_++;
    StreamOutputItem item;
    item.kind = OutputItemKind::ApplyPatchResult;
    item.id = item_id;
    item.output_index = output_index;
    item.call_id = block.tool_use_id;
    active_item_ = std::move(item);

    StreamEncodeBlock eb;
    eb.index = index;
    eb.kind = OutputItemKind::ApplyPatchResult;
    active_block_ = std::move(eb);
    active_apply_patch_block_ = block;

    json::Value event = json::Value::object();
    event.set("type", json::Value::string("response.output_item.added"));
    event.set("output_index", json::Value::integer(output_index));
    json::Value wire = json::Value::object();
    wire.set("id", json::Value::string(item_id));
    wire.set("type", json::Value::string("apply_patch_call_output"));
    wire.set("call_id", json::Value::string(block.tool_use_id));
    wire.set("status", json::Value::string(block.status));
    if (block.output.has_value()) {
        wire.set("output", json::Value::string(*block.output));
    }
    event.set("item", std::move(wire));
    out.push_back(std::move(event));
    return std::make_pair(std::move(out), std::vector<ir::Loss>{});
}

StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> StreamEncoder::stop_apply_patch_result_block() {
    if (!active_item_.has_value() || active_item_->kind != OutputItemKind::ApplyPatchResult) {
        return invalid_argument("responses: apply_patch_call_output stop without active item");
    }
    const auto* apr = std::get_if<ir::ApplyPatchToolResultBlock>(&*active_apply_patch_block_);
    if (!apr) return invalid_argument("responses: missing active apply_patch_call_output block");

    active_block_ = std::nullopt;
    json::Value completed = json::Value::object();
    completed.set("id", json::Value::string(active_item_->id));
    completed.set("type", json::Value::string("apply_patch_call_output"));
    completed.set("call_id", json::Value::string(apr->tool_use_id));
    completed.set("status", json::Value::string(apr->status));
    if (apr->output.has_value()) {
        completed.set("output", json::Value::string(*apr->output));
    }

    json::Value event = json::Value::object();
    event.set("type", json::Value::string("response.output_item.done"));
    event.set("output_index", json::Value::integer(active_item_->output_index));
    event.set("item", completed);

    completed_.push_back(std::move(completed));
    active_item_ = std::nullopt;
    active_apply_patch_block_ = std::nullopt;
    return std::make_pair(std::vector<json::Value>{std::move(event)}, std::vector<ir::Loss>{});
}

StatusOr<std::pair<std::optional<json::Value>, std::vector<ir::Loss>>> StreamEncoder::terminal(const ir::MessageDelta& delta) {
    const ir::Terminal* companion = nullptr;
    if (opts_.terminal_facts && delta.terminal.has_value()) {
        OXA_RETURN_IF_ERROR(ir::validate_usage(delta.usage));
        OXA_RETURN_IF_ERROR(ir::validate_terminal(*delta.terminal, delta.stop_reason));
        companion = &*delta.terminal;
        if (companion->category == ir::TERMINAL_REQUIRES_ACTION) {
            if (tool_calls_ == 0) {
                return invalid_argument(
                    "responses: requires_action terminal has no retained call");
            }
        } else if (companion->category == ir::TERMINAL_CANCELLED ||
                   companion->category == ir::TERMINAL_BUDGET_EXCEEDED) {
            return std::make_pair(
                std::optional<json::Value>{std::nullopt},
                std::vector<ir::Loss>{ir::terminal_not_encodable_loss(*companion)});
        } else if (companion->category == ir::TERMINAL_INCOMPLETE) {
            const bool recognized =
                companion->native.has_value() &&
                (*companion->native == "max_output_tokens" ||
                 *companion->native == "content_filter");
            if (!recognized) {
                return std::make_pair(
                    std::optional<json::Value>{std::nullopt},
                    std::vector<ir::Loss>{ir::terminal_not_encodable_loss(*companion)});
            }
        }
    }

    json::Value resp = json::Value::object();
    resp.set("id", json::Value::string(id_));
    resp.set("object", json::Value::string("response"));
    resp.set("model", json::Value::string(model_));

    // output is filled by the caller after the open item closes, so the
    // completed list is copied exactly once (spec/20 §2.2).

    json::Value usage = json::Value::object();
    usage.set("input_tokens", json::Value::integer(delta.usage.input_tokens));
    usage.set("output_tokens", json::Value::integer(delta.usage.output_tokens));
    OXA_RETURN_IF_ERROR(ir::validate_usage(delta.usage));
    OXA_ASSIGN_OR_RETURN(const std::int64_t total_tokens,
                         derived_total_tokens(delta.usage.input_tokens, delta.usage.output_tokens));
    usage.set("total_tokens", json::Value::integer(total_tokens));
    if (delta.usage.input_tokens_details.has_value()) {
        usage.set("input_tokens_details", encode_input_details(*delta.usage.input_tokens_details));
    }
    if (delta.usage.output_tokens_details.has_value()) {
        json::Value details = json::Value::object();
        details.set("reasoning_tokens", json::Value::integer(delta.usage.output_tokens_details->reasoning_tokens));
        usage.set("output_tokens_details", std::move(details));
    }
    resp.set("usage", std::move(usage));

    std::vector<ir::Loss> losses;
    json::Value event = json::Value::object();

    if (companion != nullptr && companion->category == ir::TERMINAL_INCOMPLETE) {
        resp.set("status", json::Value::string("incomplete"));
        json::Value inc = json::Value::object();
        inc.set("reason", json::Value::string(*companion->native));
        resp.set("incomplete_details", std::move(inc));
        event.set("type", json::Value::string("response.incomplete"));
        event.set("response", std::move(resp));
        return std::make_pair(std::optional<json::Value>{std::move(event)},
                              std::move(losses));
    }
    if (companion != nullptr && companion->category == ir::TERMINAL_FAILED) {
        resp.set("status", json::Value::string("failed"));
        event.set("type", json::Value::string("response.failed"));
        event.set("response", std::move(resp));
        return std::make_pair(std::optional<json::Value>{std::move(event)},
                              std::move(losses));
    }

    if (delta.stop_reason == ir::STOP_END_TURN || delta.stop_reason == ir::STOP_TOOL_USE) {
        resp.set("status", json::Value::string("completed"));
        event.set("type", json::Value::string("response.completed"));
        event.set("response", std::move(resp));
    } else if (delta.stop_reason == ir::STOP_MAX_TOKENS) {
        resp.set("status", json::Value::string("incomplete"));
        json::Value inc = json::Value::object();
        inc.set("reason", json::Value::string("max_output_tokens"));
        resp.set("incomplete_details", std::move(inc));
        event.set("type", json::Value::string("response.incomplete"));
        event.set("response", std::move(resp));
    } else if (delta.stop_reason == ir::STOP_REFUSAL) {
        resp.set("status", json::Value::string("failed"));
        json::Value err = json::Value::object();
        err.set("code", json::Value::string("refusal"));
        err.set("message", json::Value::string(""));
        resp.set("error", std::move(err));
        event.set("type", json::Value::string("response.failed"));
        event.set("response", std::move(resp));
    } else if (delta.stop_reason == ir::STOP_STOP_SEQUENCE) {
        resp.set("status", json::Value::string("completed"));
        event.set("type", json::Value::string("response.completed"));
        event.set("response", std::move(resp));
        losses.push_back(make_resp_loss(
            "status", "stop_sequence", ir::LOSS_UNMAPPED_VALUE,
            "Responses status carries no stop-sequence identity; the matched IR stop sequence is lost"));
    } else {
        return invalid_argument("responses: stop reason \"" + std::string(delta.stop_reason) + "\" has no Responses equivalent");
    }

    return std::make_pair(std::optional<json::Value>{std::move(event)},
                          std::move(losses));
}

StatusOr<Conversion<std::vector<json::Value>>> StreamEncoder::apply(const ir::Event& event) {
    if (done_ || (delta_ && !std::holds_alternative<ir::MessageDone>(event))) {
        return invalid_argument("responses: event applied after stream termination");
    }

    std::size_t ordinal = event_ordinal_++;

    if (const auto* ms = std::get_if<ir::MessageStart>(&event)) {
        if (started_) return invalid_argument("responses: duplicate MessageStart");
        started_ = true;
        id_ = ms->id;
        model_ = opts_.model_map.map(ms->model);

        json::Value chunk = json::Value::object();
        chunk.set("type", json::Value::string("response.created"));
        json::Value resp = json::Value::object();
        resp.set("id", json::Value::string(id_));
        resp.set("object", json::Value::string("response"));
        resp.set("status", json::Value::string("in_progress"));
        resp.set("model", json::Value::string(model_));
        resp.set("output", json::Value::array());
        chunk.set("response", std::move(resp));
        return Conversion<std::vector<json::Value>>{{std::move(chunk)}, {}};
    }

    if (const auto* cbs = std::get_if<ir::ContentBlockStart>(&event)) {
        if (!started_ || active_block_.has_value() || delta_) {
            return invalid_argument("responses: ContentBlockStart out of grammar order");
        }
        if (cbs->index != next_block_index_) {
            return invalid_argument("responses: ContentBlockStart index " + std::to_string(cbs->index) +
                                    ", want " + std::to_string(next_block_index_));
        }
        // Validate standard fields (spec 4.2.0) before committing the block
        // index, so a rejected start leaves the stream position unchanged.
        OXA_RETURN_IF_ERROR(
            ir::validate_block_standard_fields(cbs->block, "events[" + std::to_string(ordinal) + "].block"));
        // Commit the block index only after the block is accepted, so a
        // rejected structural start leaves the stream position unchanged.
        const auto accept = [this]() { ++next_block_index_; };
        if (const auto* tb = std::get_if<ir::TextBlock>(&cbs->block)) {
            OXA_ASSIGN_OR_RETURN(auto res, start_text_block(cbs->index, *tb, ordinal));
            accept();
            if (tb->signature && !tb->signature->empty()) {
                active_block_->part_signature_reported = true;
                res.second.push_back(make_resp_loss("events[" + std::to_string(ordinal) + "].block", "signature", ir::LOSS_UNMAPPED_FIELD, "Responses carries no signature on message content parts or function_call items"));
            }
            return Conversion<std::vector<json::Value>>{std::move(res.first), std::move(res.second)};
        }
        if (const auto* ws = std::get_if<ir::WebSearchCallBlock>(&cbs->block)) {
            OXA_ASSIGN_OR_RETURN(auto res, start_web_search_block(cbs->index, *ws));
            accept();
            return Conversion<std::vector<json::Value>>{std::move(res.first), std::move(res.second)};
        }
        if (const auto* ci = std::get_if<ir::CompactionItemBlock>(&cbs->block)) {
            OXA_ASSIGN_OR_RETURN(auto res, start_compaction_block(cbs->index, *ci));
            accept();
            return Conversion<std::vector<json::Value>>{std::move(res.first), std::move(res.second)};
        }
        if (const auto* ec = std::get_if<ir::EncryptedContentBlock>(&cbs->block)) {
            OXA_ASSIGN_OR_RETURN(auto res, start_encrypted_content_block(cbs->index, *ec));
            accept();
            return Conversion<std::vector<json::Value>>{std::move(res.first), std::move(res.second)};
        }
        if (std::holds_alternative<ir::RedactedThinkingBlock>(cbs->block)) {
            OXA_ASSIGN_OR_RETURN(auto res, start_redacted_block(cbs->index, ordinal));
            accept();
            return Conversion<std::vector<json::Value>>{std::move(res.first), std::move(res.second)};
        }
        if (const auto* thinking = std::get_if<ir::ThinkingBlock>(&cbs->block)) {
            OXA_ASSIGN_OR_RETURN(auto res, start_thinking_block(cbs->index, *thinking, ordinal));
            accept();
            return Conversion<std::vector<json::Value>>{std::move(res.first), std::move(res.second)};
        }
        if (const auto* tu = std::get_if<ir::ToolUseBlock>(&cbs->block)) {
            OXA_ASSIGN_OR_RETURN(auto res, start_function_call_block(cbs->index, *tu));
            accept();
            ++tool_calls_;
            if (tu->signature && !tu->signature->empty()) {
                active_block_->part_signature_reported = true;
                res.second.push_back(make_resp_loss("events[" + std::to_string(ordinal) + "].block", "signature", ir::LOSS_UNMAPPED_FIELD, "Responses carries no signature on message content parts or function_call items"));
            }
            return Conversion<std::vector<json::Value>>{std::move(res.first), std::move(res.second)};
        }
        if (const auto* custom = std::get_if<ir::CustomToolUseBlock>(&cbs->block)) {
            OXA_ASSIGN_OR_RETURN(auto res, start_custom_tool_call_block(cbs->index, *custom));
            accept();
            ++tool_calls_;
            return Conversion<std::vector<json::Value>>{std::move(res.first), std::move(res.second)};
        }
        if (const auto* ap = std::get_if<ir::ApplyPatchToolUseBlock>(&cbs->block)) {
            OXA_ASSIGN_OR_RETURN(auto res, start_apply_patch_call_block(cbs->index, *ap));
            accept();
            ++tool_calls_;
            return Conversion<std::vector<json::Value>>{std::move(res.first), std::move(res.second)};
        }
        if (const auto* apr = std::get_if<ir::ApplyPatchToolResultBlock>(&cbs->block)) {
            OXA_ASSIGN_OR_RETURN(auto res, start_apply_patch_result_block(cbs->index, *apr));
            accept();
            return Conversion<std::vector<json::Value>>{std::move(res.first), std::move(res.second)};
        }
        return invalid_argument("responses: ContentBlockStart carries unsupported block");
    }

    if (const auto* cbd = std::get_if<ir::ContentBlockDelta>(&event)) {
        if (!active_block_.has_value() || cbd->index != active_block_->index) {
            return invalid_argument("responses: ContentBlockDelta out of grammar order");
        }
        if (active_block_->kind == OutputItemKind::Message || active_block_->kind == OutputItemKind::FunctionCall) {
            if (std::holds_alternative<ir::SignatureDelta>(cbd->delta)) {
                if (active_block_->part_signature_delta_seen) return invalid_argument("responses: duplicate signature_delta");
                active_block_->part_signature_delta_seen = true;
                if (active_block_->part_signature_reported) return Conversion<std::vector<json::Value>>{{}, {}};
                active_block_->part_signature_reported = true;
                return Conversion<std::vector<json::Value>>{{}, {make_resp_loss("events[" + std::to_string(ordinal) + "].delta", "signature", ir::LOSS_UNMAPPED_FIELD, "Responses carries no signature on message content parts or function_call items")}};
            }
            if (active_block_->part_signature_delta_seen) return invalid_argument("responses: content delta after signature_delta");
        }
        if (active_block_->kind == OutputItemKind::ApplyPatchCall || active_block_->kind == OutputItemKind::ApplyPatchResult) {
            return invalid_argument("responses: apply patch item does not accept deltas");
        }
        if (active_block_->kind == OutputItemKind::Redacted || active_block_->kind == OutputItemKind::EncryptedContent || active_block_->kind == OutputItemKind::WebSearchCall || active_block_->kind == OutputItemKind::Compaction) {
            return invalid_argument("responses: block received unexpected delta");
        }
        if (active_block_->kind == OutputItemKind::Message) {
            if (const auto* td = std::get_if<ir::TextDelta>(&cbd->delta)) {
                active_block_->text += td->text;

                json::Value chunk = json::Value::object();
                chunk.set("type", json::Value::string("response.output_text.delta"));
                chunk.set("item_id", json::Value::string(active_item_->id));
                chunk.set("output_index", json::Value::integer(active_item_->output_index));
                chunk.set("content_index", json::Value::integer(active_block_->content_index));
                chunk.set("delta", json::Value::string(td->text));
                return Conversion<std::vector<json::Value>>{{std::move(chunk)}, {}};
            }
            if (std::holds_alternative<ir::CitationDelta>(cbd->delta)) {
                if (!active_block_->citation_loss_seen) {
                    active_block_->citation_loss_seen = true;
                    return Conversion<std::vector<json::Value>>{{}, {make_resp_loss(
                        "events[" + std::to_string(ordinal) + "].delta.citation", "citations",
                        ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "anthropic text citations; the target face cannot preserve source locations and replay metadata")}};
                }
                return Conversion<std::vector<json::Value>>{{}, {}};
            }
            return invalid_argument("responses: TextBlock received non-text delta");
        }
        if (active_block_->kind == OutputItemKind::Reasoning) {
            if (const auto* thinking = std::get_if<ir::ThinkingDelta>(&cbd->delta)) {
                active_block_->text += thinking->text;
                json::Value chunk = json::Value::object();
                chunk.set("type", json::Value::string(std::string(active_block_->reasoning_content
                                                                          ? EVENT_TYPE_RESPONSE_REASONING_TEXT_DELTA
                                                                          : EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DELTA)));
                chunk.set("item_id", json::Value::string(active_item_->id));
                chunk.set("output_index", json::Value::integer(active_item_->output_index));
                chunk.set("content_index", json::Value::integer(active_block_->content_index));
                chunk.set("delta", json::Value::string(thinking->text));
                return Conversion<std::vector<json::Value>>{{std::move(chunk)}, {}};
            }
            if (std::holds_alternative<ir::SignatureDelta>(cbd->delta)) {
                if (active_block_->part_signature_delta_seen) {
                    return invalid_argument("responses: duplicate signature_delta");
                }
                active_block_->part_signature_delta_seen = true;
                active_block_->signature_seen = true;
                if (active_block_->part_signature_reported) {
                    return Conversion<std::vector<json::Value>>{{}, {}};
                }
                active_block_->part_signature_reported = true;
                return Conversion<std::vector<json::Value>>{{}, {make_resp_loss(
                    "events[" + std::to_string(ordinal) + "].delta", "signature",
                    ir::LOSS_UNMAPPED_FIELD,
                    "Responses carries no signature delta in streaming reasoning")}};
            }
            return invalid_argument("responses: ThinkingBlock received non-thinking delta");
        }
        if (active_block_->kind == OutputItemKind::CustomToolCall) {
            const auto* custom = std::get_if<ir::CustomToolInputDelta>(&cbd->delta);
            if (!custom) return invalid_argument("responses: CustomToolUseBlock received non-custom delta");
            active_block_->fragments.push_back(custom->text);
            json::Value chunk = json::Value::object();
            chunk.set("type", json::Value::string(std::string(EVENT_TYPE_RESPONSE_CUSTOM_TOOL_INPUT_DELTA)));
            chunk.set("item_id", json::Value::string(active_item_->id));
            chunk.set("output_index", json::Value::integer(active_item_->output_index));
            chunk.set("delta", json::Value::string(custom->text));
            return Conversion<std::vector<json::Value>>{{std::move(chunk)}, {}};
        }
        if (active_block_->kind == OutputItemKind::FunctionCall) {
            const auto* ij = std::get_if<ir::InputJsonDelta>(&cbd->delta);
            if (!ij) return invalid_argument("responses: ToolUseBlock received non-input-json delta");
            active_block_->fragments.push_back(ij->partial_json);

            json::Value chunk = json::Value::object();
            chunk.set("type", json::Value::string("response.function_call_arguments.delta"));
            chunk.set("item_id", json::Value::string(active_item_->id));
            chunk.set("output_index", json::Value::integer(active_item_->output_index));
            chunk.set("delta", json::Value::string(ij->partial_json));
            return Conversion<std::vector<json::Value>>{{std::move(chunk)}, {}};
        }
        return invalid_argument("responses: unknown active block kind");
    }

    if (const auto* cbs = std::get_if<ir::ContentBlockStop>(&event)) {
        if (!active_block_.has_value() || cbs->index != active_block_->index) {
            return invalid_argument("responses: ContentBlockStop out of grammar order");
        }
        if (active_block_->kind == OutputItemKind::Redacted || active_block_->kind == OutputItemKind::EncryptedContent) {
            active_block_ = std::nullopt;
            return Conversion<std::vector<json::Value>>{{}, {}};
        }
        if (active_block_->kind == OutputItemKind::WebSearchCall) {
            OXA_ASSIGN_OR_RETURN(auto res, stop_web_search_block());
            return Conversion<std::vector<json::Value>>{std::move(res.first), std::move(res.second)};
        }
        if (active_block_->kind == OutputItemKind::Compaction) {
            OXA_ASSIGN_OR_RETURN(auto res, stop_compaction_block());
            return Conversion<std::vector<json::Value>>{std::move(res.first), std::move(res.second)};
        }
        if (active_block_->kind == OutputItemKind::Message) {
            OXA_ASSIGN_OR_RETURN(auto res, stop_text_block());
            return Conversion<std::vector<json::Value>>{std::move(res.first), std::move(res.second)};
        }
        if (active_block_->kind == OutputItemKind::Reasoning) {
            OXA_ASSIGN_OR_RETURN(auto res, stop_thinking_block());
            return Conversion<std::vector<json::Value>>{std::move(res.first), std::move(res.second)};
        }
        if (active_block_->kind == OutputItemKind::CustomToolCall) {
            OXA_ASSIGN_OR_RETURN(auto res, stop_custom_tool_call_block());
            return Conversion<std::vector<json::Value>>{std::move(res.first), std::move(res.second)};
        }
        if (active_block_->kind == OutputItemKind::ApplyPatchCall) {
            OXA_ASSIGN_OR_RETURN(auto res, stop_apply_patch_call_block());
            return Conversion<std::vector<json::Value>>{std::move(res.first), std::move(res.second)};
        }
        if (active_block_->kind == OutputItemKind::ApplyPatchResult) {
            OXA_ASSIGN_OR_RETURN(auto res, stop_apply_patch_result_block());
            return Conversion<std::vector<json::Value>>{std::move(res.first), std::move(res.second)};
        }
        OXA_ASSIGN_OR_RETURN(auto res, stop_function_call_block());
        return Conversion<std::vector<json::Value>>{std::move(res.first), std::move(res.second)};
    }

    if (const auto* md = std::get_if<ir::MessageDelta>(&event)) {
        // Build and fully validate the terminal event before mutating any
        // state, so a rejected event — grammar order, usage shape, counts,
        // derived total, or stop reason — leaves no partial output, rolls the
        // loss ordinal back, and can be retried (spec/20 §2.2).
        auto result = [&]() -> StatusOr<Conversion<std::vector<json::Value>>> {
            if (!started_ || active_block_.has_value() || delta_) {
                return invalid_argument("responses: MessageDelta out of grammar order");
            }
            OXA_ASSIGN_OR_RETURN(auto terminal_result, terminal(*md));
            if (opts_.citations && !md->citations.empty()) {
                for (std::size_t k = 0; k < md->citations.size(); ++k) {
                    OXA_RETURN_IF_ERROR(ir::validate_web_citation(md->citations[k]));
                    terminal_result.second.push_back(make_resp_loss(
                        "events[" + std::to_string(ordinal) + "].delta.citations[" +
                            std::to_string(k) + "]",
                        "citations", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "Responses streaming cannot attach citations after the text block closed"));
                }
            }
            if (md->resumption.has_value()) {
                terminal_result.second.push_back(make_resp_loss(
                    "stop_details.resumption", "resumption", ir::LOSS_UNSUPPORTED_SEMANTIC,
                    std::string(ir::RESUMPTION_LOSS_DETAIL)));
            }
            if (!terminal_result.first.has_value()) {
                delta_ = true;
                return Conversion<std::vector<json::Value>>{
                    {}, std::move(terminal_result.second)};
            }
            std::vector<json::Value> out;
            if (active_item_.has_value()) {
                if (active_item_->kind == OutputItemKind::Message) {
                    out.push_back(close_message_item());
                } else if (active_item_->kind == OutputItemKind::Reasoning) {
                    out.push_back(close_reasoning_item());
                } else {
                    return invalid_argument("responses: MessageDelta with an uncompleted item");
                }
            }
            auto res = std::move(terminal_result);
            json::Value terminal_event = std::move(*res.first);
            // The terminal response was built before the items closed; fill its
            // output snapshot from the completed list exactly once.
            if (auto* resp = terminal_event.find("response"); resp != nullptr && resp->is_object()) {
                json::Value output_arr = json::Value::array();
                for (const auto& item : completed_) {
                    output_arr.push_back(item);
                }
                resp->set("output", std::move(output_arr));
            }
            delta_ = true;
            out.push_back(std::move(terminal_event));
            return Conversion<std::vector<json::Value>>{std::move(out), std::move(res.second)};
        }();
        if (!result.ok()) {
            event_ordinal_--;
            return result.status();
        }
        return result;
    }

    if (std::holds_alternative<ir::MessageDone>(event)) {
        if (!delta_) return invalid_argument("responses: MessageDone out of grammar order");
        done_ = true;
        return Conversion<std::vector<json::Value>>{{}, {}};
    }

    return invalid_argument("responses: unknown event type");
}


StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> StreamEncoder::start_encrypted_content_block(std::int64_t index, const ir::EncryptedContentBlock& block) {
    if (block.data.empty()) return invalid_argument("responses: encrypted_content data is required");
    std::vector<json::Value> out;
    if (active_item_.has_value()) {
        if (active_item_->kind == OutputItemKind::Message) {
            out.push_back(close_message_item());
        } else if (active_item_->kind == OutputItemKind::Reasoning) {
            if (!active_item_->encrypted_content.empty()) {
                out.push_back(close_reasoning_item());
            }
        } else {
            return invalid_argument("responses: encrypted_content cannot open before active item completes");
        }
    }
    if (!active_item_.has_value()) {
        auto [item, added] = open_reasoning_item();
        active_item_ = std::move(item);
        out.push_back(std::move(added));
    }
    active_item_->encrypted_content = block.data;
    StreamEncodeBlock eb;
    eb.index = index;
    eb.kind = OutputItemKind::EncryptedContent;
    active_block_ = std::move(eb);
    return std::make_pair(std::move(out), std::vector<ir::Loss>{});
}

StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> StreamEncoder::start_web_search_block(std::int64_t index, const ir::WebSearchCallBlock& block) {
    OXA_ASSIGN_OR_RETURN(auto losses, ir::inspect_web_search_call(block, "events[" + std::to_string(index) + "].block"));
    std::vector<json::Value> out;
    if (active_item_.has_value()) {
        if (active_item_->kind == OutputItemKind::Message) out.push_back(close_message_item());
        else if (active_item_->kind == OutputItemKind::Reasoning) out.push_back(close_reasoning_item());
        else return invalid_argument("responses: web_search_call cannot open before active item completes");
    }
    const auto output_index = next_output_index_++;
    OXA_ASSIGN_OR_RETURN(auto item_wire, encode_web_search_item(block, "events[" + std::to_string(index) + "].block"));
    StreamOutputItem item;
    item.kind = OutputItemKind::WebSearchCall;
    item.id = block.id;
    item.output_index = output_index;
    item.web_search_item = item_wire;
    active_item_ = std::move(item);

    StreamEncodeBlock eb;
    eb.index = index;
    eb.kind = OutputItemKind::WebSearchCall;
    active_block_ = std::move(eb);

    json::Value added = json::Value::object();
    added.set("type", json::Value::string("response.output_item.added"));
    added.set("output_index", json::Value::integer(output_index));
    added.set("item", item_wire);
    out.push_back(std::move(added));
    return std::make_pair(std::move(out), std::move(losses));
}

StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> StreamEncoder::stop_web_search_block() {
    if (!active_item_.has_value() || active_item_->kind != OutputItemKind::WebSearchCall || !active_item_->web_search_item.has_value()) {
        return invalid_argument("responses: web_search_call stop without active item");
    }
    auto item = std::move(*active_item_);
    active_item_ = std::nullopt;
    active_block_ = std::nullopt;

    json::Value completed = std::move(*item.web_search_item);
    json::Value event = json::Value::object();
    event.set("type", json::Value::string("response.output_item.done"));
    event.set("output_index", json::Value::integer(item.output_index));
    event.set("item", completed);
    completed_.push_back(std::move(completed));

    std::vector<json::Value> out;
    out.push_back(std::move(event));
    return std::make_pair(std::move(out), std::vector<ir::Loss>{});
}

StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> StreamEncoder::start_compaction_block(std::int64_t index, const ir::CompactionItemBlock& block) {
    if (block.encrypted_content.empty()) return invalid_argument("responses: compaction item encrypted_content is required");
    std::vector<json::Value> out;
    if (active_item_.has_value()) {
        if (active_item_->kind == OutputItemKind::Message) out.push_back(close_message_item());
        else if (active_item_->kind == OutputItemKind::Reasoning) out.push_back(close_reasoning_item());
        else return invalid_argument("responses: compaction cannot open before the active item completes");
    }
    const auto output_index = next_output_index_++;
    json::Value item_wire = json::Value::object();
    item_wire.set("type", json::Value::string(std::string(ITEM_TYPE_COMPACTION)));
    item_wire.set("id", json::Value::string(block.id.empty() ? "cmp_abc123" : block.id));
    item_wire.set("encrypted_content", json::Value::string(block.encrypted_content));
    if (!block.created_by.empty()) item_wire.set("created_by", json::Value::string(block.created_by));

    StreamOutputItem item;
    item.kind = OutputItemKind::Compaction;
    item.id = block.id.empty() ? "cmp_abc123" : block.id;
    item.output_index = output_index;
    item.compaction_item = item_wire;
    active_item_ = std::move(item);

    StreamEncodeBlock eb;
    eb.index = index;
    eb.kind = OutputItemKind::Compaction;
    active_block_ = std::move(eb);

    json::Value added = json::Value::object();
    added.set("type", json::Value::string("response.output_item.added"));
    added.set("output_index", json::Value::integer(output_index));
    added.set("item", item_wire);
    out.push_back(std::move(added));
    return std::make_pair(std::move(out), std::vector<ir::Loss>{});
}

StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> StreamEncoder::stop_compaction_block() {
    if (!active_item_.has_value() || active_item_->kind != OutputItemKind::Compaction || !active_item_->compaction_item.has_value()) {
        return invalid_argument("responses: compaction stop without active item");
    }
    auto item = std::move(*active_item_);
    active_item_ = std::nullopt;
    active_block_ = std::nullopt;

    json::Value completed = std::move(*item.compaction_item);
    json::Value event = json::Value::object();
    event.set("type", json::Value::string("response.output_item.done"));
    event.set("output_index", json::Value::integer(item.output_index));
    event.set("item", completed);
    completed_.push_back(std::move(completed));

    std::vector<json::Value> out;
    out.push_back(std::move(event));
    return std::make_pair(std::move(out), std::vector<ir::Loss>{});
}

}  // namespace oxa::openai::responses
