#include "oxa/anthropic/messages.hpp"
#include "messages_audit.hpp"
#include "messages_native.hpp"
#include "../json_source.hpp"

namespace oxa::anthropic::messages {
namespace {

ir::Loss make_ant_loss(std::string path, std::string field, std::string_view reason,
                       std::string detail) {
    return ir::make_loss(std::move(path), std::move(field), reason, std::move(detail));
}

void report_part_signature(std::vector<ir::Loss>& losses, const std::optional<std::string>& signature,
                           const std::string& path) {
    if (signature && !signature->empty()) {
        losses.push_back(make_ant_loss(path + ".signature", "signature", ir::LOSS_UNMAPPED_FIELD,
                                       "Anthropic carries no signature field on text or tool_use blocks"));
    }
}

bool is_server_tool_result_type(std::string_view type) {
    return type.ends_with("_tool_result") && type != "tool_result";
}

bool assistant_ends_with_server_tool_result(const json::Value& message) {
    const auto* content = message.find("content");
    if (!content || !content->is_array() || content->as_array().empty()) return false;
    const auto& last = content->as_array().back();
    const auto* type_val = last.find("type");
    return type_val && type_val->is_string() && is_server_tool_result_type(type_val->as_string());
}

bool system_message_is_text_only(const json::Value& message) {
    const auto* content = message.find("content");
    if (content && content->is_string()) return true;
    if (!content || !content->is_array()) return false;
    for (const auto& block : content->as_array()) {
        const auto* type_val = block.find("type");
        if (!type_val || !type_val->is_string() || type_val->as_string() != "text") return false;
    }
    return true;
}

bool is_custom_tool_input_schema(const json::Value& schema) {
    if (!schema.is_object()) return false;
    const auto* type_val = schema.find("type");
    if (!type_val || !type_val->is_string() || type_val->as_string() != "object") return false;
    const auto* props_val = schema.find("properties");
    if (!props_val || !props_val->is_object()) return false;
    const auto& props = props_val->as_object();
    if (props.size() != 1) return false;
    const auto* input_val = props_val->find("input");
    if (!input_val || !input_val->is_object()) return false;
    const auto* itype = input_val->find("type");
    return itype && itype->is_string() && itype->as_string() == "string";
}

std::optional<std::string> extract_custom_input(const json::Value& input) {
    if (!input.is_object()) return std::nullopt;
    const auto& obj = input.as_object();
    if (obj.size() == 1) {
        if (const auto* iv = input.find("input"); iv && iv->is_string()) {
            return iv->as_string();
        }
    }
    return std::nullopt;
}

// Decodes one wire citation object into the canonical IR citation JSON text
// (spec/12 N-AN-18). Returns nullopt when the citation type is unsupported
// (a loss is recorded instead).
StatusOr<std::optional<std::string>> decode_citation_object(
    const json::Value& item, const std::string& item_path, std::vector<ir::Loss>& losses) {
    if (!item.is_object()) {
        return invalid_argument("anthropic: " + item_path + " must be an object");
    }
    const auto* type_val = item.find("type");
    if (!type_val || !type_val->is_string()) {
        return invalid_argument("anthropic: " + item_path + ".type is required");
    }
    const std::string& cite_type = type_val->as_string();

    auto require_str = [&](std::string_view key) -> StatusOr<std::string> {
        const auto* v = item.find(key);
        if (!v || !v->is_string()) {
            return invalid_argument("anthropic: " + item_path + "." + std::string(key) + " must be a string");
        }
        return v->as_string();
    };
    auto require_int_field = [&](std::string_view key) -> StatusOr<std::int64_t> {
        const auto* v = item.find(key);
        if (!v || !v->is_int()) {
            return invalid_argument("anthropic: " + item_path + "." + std::string(key) + " must be an integer");
        }
        return v->as_int();
    };
    auto require_title = [&](std::string_view key) -> StatusOr<json::Value> {
        const auto* v = item.find(key);
        if (!v) {
            return invalid_argument("anthropic: " + item_path + "." + std::string(key) + " is required");
        }
        if (!v->is_null() && !v->is_string()) {
            return invalid_argument("anthropic: " + item_path + "." + std::string(key) + " must be null or a string");
        }
        return *v;
    };

    json::Value clean = json::Value::object();
    clean.set("type", json::Value::string(cite_type));

    if (cite_type == "char_location" || cite_type == "page_location" || cite_type == "content_block_location") {
        OXA_ASSIGN_OR_RETURN(std::string cited_text, require_str("cited_text"));
        clean.set("cited_text", json::Value::string(std::move(cited_text)));
        OXA_ASSIGN_OR_RETURN(std::int64_t doc_index, require_int_field("document_index"));
        if (doc_index < 0) {
            return invalid_argument("anthropic: " + item_path + ".document_index must be a non-negative integer");
        }
        clean.set("document_index", json::Value::integer(doc_index));
        OXA_ASSIGN_OR_RETURN(json::Value title, require_title("document_title"));
        clean.set("document_title", std::move(title));
        if (cite_type == "char_location") {
            OXA_ASSIGN_OR_RETURN(std::int64_t start, require_int_field("start_char_index"));
            if (start < 0) {
                return invalid_argument("anthropic: " + item_path + ".start_char_index must be a non-negative integer");
            }
            OXA_ASSIGN_OR_RETURN(std::int64_t end, require_int_field("end_char_index"));
            if (end <= start) {
                return invalid_argument("anthropic: " + item_path + ".end_char_index must be > start_char_index");
            }
            clean.set("start_char_index", json::Value::integer(start));
            clean.set("end_char_index", json::Value::integer(end));
        } else if (cite_type == "page_location") {
            OXA_ASSIGN_OR_RETURN(std::int64_t start, require_int_field("start_page_number"));
            if (start < 1) {
                return invalid_argument("anthropic: " + item_path + ".start_page_number must be >= 1");
            }
            OXA_ASSIGN_OR_RETURN(std::int64_t end, require_int_field("end_page_number"));
            if (end < start) {
                return invalid_argument("anthropic: " + item_path + ".end_page_number must be >= start_page_number");
            }
            clean.set("start_page_number", json::Value::integer(start));
            clean.set("end_page_number", json::Value::integer(end));
        } else {
            OXA_ASSIGN_OR_RETURN(std::int64_t start, require_int_field("start_block_index"));
            if (start < 0) {
                return invalid_argument("anthropic: " + item_path + ".start_block_index must be a non-negative integer");
            }
            OXA_ASSIGN_OR_RETURN(std::int64_t end, require_int_field("end_block_index"));
            if (end <= start) {
                return invalid_argument("anthropic: " + item_path + ".end_block_index must be > start_block_index");
            }
            clean.set("start_block_index", json::Value::integer(start));
            clean.set("end_block_index", json::Value::integer(end));
        }
        if (const auto* fid = item.find("file_id")) {
            clean.set("file_id", *fid);
        }
    } else if (cite_type == "web_search_result_location") {
        OXA_ASSIGN_OR_RETURN(std::string cited_text, require_str("cited_text"));
        clean.set("cited_text", json::Value::string(std::move(cited_text)));
        OXA_ASSIGN_OR_RETURN(std::string encrypted_index, require_str("encrypted_index"));
        clean.set("encrypted_index", json::Value::string(std::move(encrypted_index)));
        OXA_ASSIGN_OR_RETURN(json::Value title, require_title("title"));
        clean.set("title", std::move(title));
        OXA_ASSIGN_OR_RETURN(std::string url, require_str("url"));
        clean.set("url", json::Value::string(std::move(url)));
    } else if (cite_type == "search_result_location") {
        OXA_ASSIGN_OR_RETURN(std::string cited_text, require_str("cited_text"));
        clean.set("cited_text", json::Value::string(std::move(cited_text)));
        OXA_ASSIGN_OR_RETURN(std::int64_t sr_index, require_int_field("search_result_index"));
        if (sr_index < 0) {
            return invalid_argument("anthropic: " + item_path + ".search_result_index must be a non-negative integer");
        }
        clean.set("search_result_index", json::Value::integer(sr_index));
        OXA_ASSIGN_OR_RETURN(std::string source, require_str("source"));
        clean.set("source", json::Value::string(std::move(source)));
        OXA_ASSIGN_OR_RETURN(json::Value title, require_title("title"));
        clean.set("title", std::move(title));
        OXA_ASSIGN_OR_RETURN(std::int64_t start, require_int_field("start_block_index"));
        if (start < 0) {
            return invalid_argument("anthropic: " + item_path + ".start_block_index must be a non-negative integer");
        }
        OXA_ASSIGN_OR_RETURN(std::int64_t end, require_int_field("end_block_index"));
        if (end <= start) {
            return invalid_argument("anthropic: " + item_path + ".end_block_index must be > start_block_index");
        }
        clean.set("start_block_index", json::Value::integer(start));
        clean.set("end_block_index", json::Value::integer(end));
    } else {
        losses.push_back(make_ant_loss(
            item_path, "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
            "unsupported citation type \"" + cite_type + "\""));
        return std::optional<std::string>(std::nullopt);
    }

    // Extra wire keys are unknown fields.
    for (const auto& [key, value] : item.as_object()) {
        if (!clean.find(key)) {
            losses.push_back(make_ant_loss(
                item_path + "." + key, key, ir::LOSS_UNMAPPED_FIELD, ""));
        }
    }
    return std::optional<std::string>(json::serialize(clean));
}

// Decodes a wire text-block citations array into IR citations.
StatusOr<std::optional<std::vector<ir::TextCitation>>> decode_text_citations(
    const json::Value* raw, const std::string& path, std::vector<ir::Loss>& losses) {
    if (raw == nullptr || raw->is_null()) return std::optional<std::vector<ir::TextCitation>>(std::nullopt);
    if (!raw->is_array()) {
        return invalid_argument("anthropic: " + path + " must be an array");
    }
    if (raw->as_array().empty()) {
        return std::optional<std::vector<ir::TextCitation>>(std::nullopt);
    }
    std::vector<ir::TextCitation> cites;
    const auto& arr = raw->as_array();
    for (std::size_t i = 0; i < arr.size(); ++i) {
        std::string item_path = path + "[" + std::to_string(i) + "]";
        OXA_ASSIGN_OR_RETURN(auto canonical, decode_citation_object(arr[i], item_path, losses));
        if (canonical.has_value()) {
            cites.push_back(ir::TextCitation{"anthropic", *canonical});
        }
    }
    return std::optional<std::vector<ir::TextCitation>>(std::move(cites));
}

StatusOr<ir::ToolChange> decode_tool_change(const json::Value& value, const std::string& path, std::vector<ir::Loss>& losses) {
    if (!value.is_object()) return invalid_argument("anthropic: " + path + " must be an object");
    const auto* type = value.find("type");
    if (!type || !type->is_string() || (type->as_string() != "tool_addition" && type->as_string() != "tool_removal")) return invalid_argument("anthropic: " + path + ".type must be tool_addition or tool_removal");
    const auto* target = value.find("tool");
    if (!target || !target->is_object()) return invalid_argument("anthropic: " + path + ".tool must be an object");
    const auto* target_type = target->find("type");
    if (!target_type || !target_type->is_string()) return invalid_argument("anthropic: " + path + ".tool.type is required");
    ir::ToolChange change;
    change.op = type->as_string() == "tool_addition" ? "add" : "remove";
    if (target_type->as_string() == "tool_definition") {
        if (change.op != "add") return invalid_argument("anthropic: " + path + " removal cannot contain definition");
        const auto* definition = target->find("definition");
        if (!definition || !definition->is_object()) return invalid_argument("anthropic: " + path + ".tool.definition must be an object");
        auto skeleton = json::parse(R"({"model":"m","max_tokens":1,"messages":[{"role":"user","content":"x"}]})");
        json::Value input = *skeleton;
        json::Value tools = json::Value::array();
        tools.push_back(*definition);
        input.set("tools", std::move(tools));
        auto decoded = decode_request(input);
        if (!decoded.ok()) return decoded.status();
        if (!decoded->value.tools || decoded->value.tools->empty()) return invalid_argument("anthropic: " + path + " invalid tool definition");
        change.tool = decoded->value.tools->front();
        for (const auto& [key, field] : target->as_object()) if (key != "type" && key != "definition") change.tool_extra.set(key, field);
        if (change.tool->type != "native") {
            for (const auto& [key, field] : definition->as_object()) {
                if (key != "type" && key != "name" && key != "description" && key != "input_schema" && key != "strict" && key != "cache_control" && key != "defer_loading" && key != "eager_input_streaming") change.definition_extra.set(key, field);
            }
        }
        for (auto item_loss : decoded->losses) {
            if (change.definition_extra.find(item_loss.field) && item_loss.path == "tools[0]." + item_loss.field) continue;
            if (item_loss.path.starts_with("tools[0]")) item_loss.path = path + ".tool.definition" + item_loss.path.substr(8);
            losses.push_back(std::move(item_loss));
        }
    } else {
        ir::ToolChangeRef ref;
        ref.type = target_type->as_string();
        if (const auto* name = target->find("name")) {
            if (!name->is_string()) return invalid_argument("anthropic: " + path + ".tool.name must be a string");
            ref.name = name->as_string();
        }
        if (const auto* server = target->find("server_name")) {
            if (!server->is_string()) return invalid_argument("anthropic: " + path + ".tool.server_name must be a string");
            ref.server_name = server->as_string();
        }
        for (const auto& [key, field] : target->as_object()) if (key != "type" && key != "name" && key != "server_name") ref.extra.set(key, field);
        change.ref = std::move(ref);
    }
    for (const auto& [key, field] : value.as_object()) if (key != "type" && key != "tool" && key != "cache_control") change.extra.set(key, field);
    if (const auto* cc = value.find("cache_control")) {
        auto canon = parse_cache_control(*cc, path + ".cache_control", losses);
        if (canon) change.native.push_back(ir::NativeAnnotation{std::string(ir::NATIVE_SOURCE_ANTHROPIC), std::string(ir::NATIVE_KIND_CACHE_CONTROL), *canon, ir::NativeOmission{"cache_control", std::string(ir::LOSS_UNMAPPED_FIELD), std::string(CACHE_CONTROL_LOSS_DETAIL)}, std::nullopt});
    }
    auto validated = ir::load_tool_change(ir::dump_tool_change(change));
    if (!validated.ok()) return invalid_argument("anthropic: " + path + ": " + std::string(validated.status().message()));
    return change;
}

StatusOr<json::Value> encode_tool_change(const ir::ToolChange& change, const std::string& path, std::vector<ir::Loss>& losses) {
    auto validated = ir::load_tool_change(ir::dump_tool_change(change));
    if (!validated.ok()) return validated.status();
    json::Value out = change.extra;
    out.set("type", json::Value::string(change.op == "add" ? "tool_addition" : "tool_removal"));
    json::Value tool = json::Value::object();
    if (change.ref) {
        tool = change.ref->extra;
        tool.set("type", json::Value::string(change.ref->type));
        if (!change.ref->name.empty()) tool.set("name", json::Value::string(change.ref->name));
        if (!change.ref->server_name.empty()) tool.set("server_name", json::Value::string(change.ref->server_name));
    } else {
        ir::Request request;
        request.model = "m";
        request.params = ir::Params{};
        request.params->max_tokens = 1;
        request.messages.push_back({"user", {ir::TextBlock{"x"}}});
        request.tools = std::vector<ir::Tool>{*change.tool};
        OXA_ASSIGN_OR_RETURN(auto encoded, encode_request(request));
        for (auto item_loss : encoded.losses) {
            if (item_loss.path.starts_with("tools[0]")) item_loss.path = path + ".tool" + item_loss.path.substr(8);
            losses.push_back(std::move(item_loss));
        }
        const auto* definitions = encoded.value.find("tools");
        if (!definitions || definitions->as_array().size() != 1) return invalid_argument("anthropic: tool change definition cannot be represented");
        json::Value definition = definitions->as_array()[0];
        for (const auto& [key, field] : change.definition_extra.as_object()) {
            if (definition.find(key)) return invalid_argument("anthropic: tool definition extra conflicts with a known field");
            definition.set(key, field);
        }
        tool = change.tool_extra;
        tool.set("type", json::Value::string("tool_definition"));
        tool.set("definition", std::move(definition));
    }
    out.set("tool", std::move(tool));
    for (std::size_t i = 0; i < change.native.size(); ++i) {
        const auto& ann = change.native[i];
        if (ann.source == "anthropic" && ann.kind == "cache_control") continue;
        const auto field = ann.source == "anthropic" || ann.source == "openai" ? "kind" : "source";
        losses.push_back(make_ant_loss(path + ".native[" + std::to_string(i) + "]", field, ir::LOSS_UNSUPPORTED_SEMANTIC, ""));
    }
    if (auto cc = get_block_cache_control(change.native)) out.set("cache_control", std::move(*cc));
    return out;
}

struct DecodedDocumentContent {
    ir::DocumentBlock doc;
    std::optional<ir::Loss> loss;
    std::vector<ir::Loss> extra;
};

ir::Loss document_content_item_loss(const std::string& path) {
    return make_ant_loss(path, "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                         "Anthropic document content source item has no IR equivalent");
}

// Content-source documents: a JSON string becomes content_text; an array of
// text and image blocks becomes content. Any item that is not a text or image
// block, or an image source with no IR equivalent, drops the whole document.
StatusOr<DecodedDocumentContent> decode_document_content(const json::Value* content, bool present,
                                                        const std::string& path) {
    if (!present || content == nullptr) {
        return invalid_argument("anthropic: " + path + ".source.content is required");
    }
    if (content->is_null() || (!content->is_string() && !content->is_array())) {
        return invalid_argument("anthropic: " + path + ".source.content must be a string or array");
    }
    if (content->is_string()) {
        if (content->as_string().empty()) {
            return invalid_argument("anthropic: " + path + ".source.content is required");
        }
        DecodedDocumentContent out;
        out.doc.content_text = content->as_string();
        return out;
    }
    if (content->as_array().empty()) {
        return invalid_argument("anthropic: " + path + ".source.content is required");
    }
    DecodedDocumentContent out;
    for (std::size_t i = 0; i < content->as_array().size(); ++i) {
        const auto& item = content->as_array()[i];
        const std::string item_path = path + ".source.content[" + std::to_string(i) + "]";
        if (!item.is_object()) {
            DecodedDocumentContent dropped;
            dropped.loss = document_content_item_loss(path);
            return dropped;
        }
        const auto* type_val = item.find("type");
        const std::string kind = type_val && type_val->is_string() ? type_val->as_string() : "";
        ir::Block block{ir::TextBlock{}};
        if (kind == "text") {
            const auto* txt = item.find("text");
            if (txt && !txt->is_string()) {
                return invalid_argument("anthropic: " + item_path + ".text must be a string");
            }
            ir::TextBlock text_block{txt && txt->is_string() ? txt->as_string() : ""};
            if (const auto* cites_val = item.find("citations")) {
                OXA_ASSIGN_OR_RETURN(auto cites, decode_text_citations(cites_val, item_path + ".citations", out.extra));
                text_block.citations = std::move(cites);
            }
            block = std::move(text_block);
        } else if (kind == "image") {
            const auto* src = item.find("source");
            if (!src || !src->is_object()) {
                return invalid_argument("anthropic: " + item_path + ".source is required");
            }
            const auto* st = src->find("type");
            if (st && !st->is_string()) {
                return invalid_argument("anthropic: " + item_path + ".source.type must be a string");
            }
            const std::string stype = st && st->is_string() ? st->as_string() : "";
            ir::ImageBlock img;
            if (stype == "base64") {
                const auto* mt = src->find("media_type");
                if (!mt || !mt->is_string() || mt->as_string().empty()) {
                    return invalid_argument("anthropic: " + item_path + ".source.media_type is required");
                }
                const auto* dt = src->find("data");
                if (!dt || !dt->is_string() || dt->as_string().empty()) {
                    return invalid_argument("anthropic: " + item_path + ".source.data is required");
                }
                img.media_type = mt->as_string();
                img.data = dt->as_string();
            } else if (stype == "url") {
                const auto* u = src->find("url");
                if (!u || !u->is_string() || u->as_string().empty()) {
                    return invalid_argument("anthropic: " + item_path + ".source.url is required");
                }
                img.url = u->as_string();
            } else {
                DecodedDocumentContent dropped;
                dropped.loss = document_content_item_loss(path);
                return dropped;
            }
            block = std::move(img);
        } else {
            DecodedDocumentContent dropped;
            dropped.loss = document_content_item_loss(path);
            return dropped;
        }
        if (const auto* cc = item.find("cache_control")) {
            auto canon = parse_cache_control(*cc, item_path + ".cache_control", out.extra);
            if (canon.has_value()) {
                ir::NativeAnnotation ann{
                    std::string(ir::NATIVE_SOURCE_ANTHROPIC),
                    std::string(ir::NATIVE_KIND_CACHE_CONTROL),
                    std::move(*canon),
                    ir::NativeOmission{"cache_control", std::string(ir::LOSS_UNMAPPED_FIELD), std::string(CACHE_CONTROL_LOSS_DETAIL)},
                    std::nullopt,
                };
                if (auto* tb = std::get_if<ir::TextBlock>(&block)) tb->native.push_back(std::move(ann));
                else if (auto* img = std::get_if<ir::ImageBlock>(&block)) img->native.push_back(std::move(ann));
            }
        }
        out.doc.content.push_back(ir::BlockHolder{std::move(block)});
    }
    return out;
}

StatusOr<std::pair<std::vector<ir::Block>, std::vector<ir::Loss>>> decode_content_blocks(
    const json::Value* content, const std::string& path, bool keep_raw_input = true,
    const std::set<std::string>& custom_tools = {}, std::set<std::string>* custom_call_ids = nullptr,
    const std::set<std::string>& declared_tools = {}, bool is_request = false,
    bool in_tool_result = false) {
    std::vector<ir::Block> blocks;
    std::vector<ir::Loss> losses;
    if (!content || content->is_null()) {
        return std::make_pair(blocks, losses);
    }
    if (content->is_string()) {
        blocks.push_back(ir::TextBlock{content->as_string()});
        return std::make_pair(std::move(blocks), std::move(losses));
    }
    if (!content->is_array()) {
        return invalid_argument(path + ": content must be a string or array of blocks");
    }

    const auto& arr = content->as_array();
    blocks.reserve(arr.size());
    for (std::size_t i = 0; i < arr.size(); ++i) {
        const auto& item = arr[i];
        if (!item.is_object()) {
            return invalid_argument(path + "[" + std::to_string(i) + "]: block must be an object");
        }
        std::string block_path_cache;
        const auto block_path = [&]() -> const std::string& {
            if (block_path_cache.empty()) {
                block_path_cache = path + "[" + std::to_string(i) + "]";
            }
            return block_path_cache;
        };

        const auto* t = item.find("type");
        std::string kind = t && t->is_string() ? t->as_string() : "";
        if (kind == "compaction" && is_request) {
            if (in_tool_result || block_path() != "messages[0].content[0]") return invalid_argument("anthropic: " + block_path() + ": compaction must be first block of first message");
            ir::CompactionBlock block;
            if (const auto* content = item.find("content")) {
                if ((!content->is_string() && !content->is_null()) || (content->is_string() && content->as_string().empty())) return invalid_argument("anthropic: " + block_path() + ".content must be nonempty string or null");
                block.content = *content;
            }
            if (const auto* encrypted = item.find("encrypted_content")) {
                if (!encrypted->is_string()) return invalid_argument("anthropic: " + block_path() + ".encrypted_content must be a string");
                block.encrypted_content = encrypted->as_string();
            }
            if (const auto* signature = item.find("signature")) {
                if (!signature->is_string()) return invalid_argument("anthropic: " + block_path() + ".signature must be a string");
                block.signature = signature->as_string();
            }
            if (const auto* changes = item.find("tool_changes")) {
                if (!changes->is_array()) return invalid_argument("anthropic: " + block_path() + ".tool_changes must be an array");
                block.tool_changes.emplace();
                for (std::size_t j = 0; j < changes->as_array().size(); ++j) {
                    OXA_ASSIGN_OR_RETURN(auto change, decode_tool_change(changes->as_array()[j], block_path() + ".tool_changes[" + std::to_string(j) + "]", losses));
                    block.tool_changes->push_back(std::move(change));
                }
            }
            for (const auto& [key, field] : item.as_object()) if (key != "type" && key != "content" && key != "encrypted_content" && key != "signature" && key != "tool_changes" && key != "cache_control") block.extra.set(key, field);
            blocks.push_back(std::move(block));
        } else if (kind == BLOCK_TYPE_TEXT) {
            const auto* txt = item.find("text");
            if (!txt || !txt->is_string()) {
                return invalid_argument(block_path() + ".text must be a string");
            }
            ir::TextBlock text_block{txt->as_string()};
            if (const auto* cites_val = item.find("citations")) {
                if (!cites_val->is_null() && is_request && in_tool_result &&
                    cites_val->is_array() && !cites_val->as_array().empty()) {
                    return invalid_argument("anthropic: " + block_path() + ".citations: citations are not permitted in tool_result");
                }
                OXA_ASSIGN_OR_RETURN(auto cites, decode_text_citations(cites_val, block_path() + ".citations", losses));
                text_block.citations = std::move(cites);
            }
            blocks.push_back(std::move(text_block));
        } else if (kind == BLOCK_TYPE_REDACTED_THINKING) {
            if (in_tool_result) {
                return invalid_argument("anthropic: " + block_path() + ": redacted_thinking is not permitted in tool_result");
            }
            const auto* data_val = item.find("data");
            if (!data_val || !data_val->is_string()) {
                return invalid_argument("anthropic: " + block_path() + ".data is required");
            }
            blocks.push_back(ir::RedactedThinkingBlock{data_val->as_string()});
        } else if (kind == BLOCK_TYPE_THINKING) {
            const auto* thinking_value = item.find("thinking");
            std::string thinking = thinking_value && thinking_value->is_string()
                                       ? thinking_value->as_string()
                                       : "";
            ir::ThinkingBlock block{std::move(thinking), std::nullopt};
            if (const auto* signature = item.find("signature")) {
                if (!signature->is_null()) {
                    if (!signature->is_string()) {
                        return invalid_argument("anthropic: " + block_path() + ".signature must be a string");
                    }
                    block.signature = signature->as_string();
                }
            }
            blocks.push_back(std::move(block));
        } else if (kind == "image") {
            const auto* src = item.find("source");
            if (!src || !src->is_object()) {
                return invalid_argument(block_path() + ": image missing source object");
            }
            const auto* st = src->find("type");
            std::string stype = st && st->is_string() ? st->as_string() : "";
            if (stype == "base64") {
                ir::ImageBlock img;
                if (const auto* mt = src->find("media_type"); mt && mt->is_string()) img.media_type = mt->as_string();
                if (const auto* dt = src->find("data"); dt && dt->is_string()) img.data = dt->as_string();
                blocks.push_back(std::move(img));
            } else if (stype == "url") {
                ir::ImageBlock img;
                if (const auto* u = src->find("url"); u && u->is_string()) img.url = u->as_string();
                blocks.push_back(std::move(img));
            } else {
                losses.push_back(make_ant_loss(
                    block_path() + ".source.type", "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                    "Anthropic image source type \"" + stype + "\" has no IR equivalent"));
            }
        } else if (kind == "document") {
            if (!is_request) {
                losses.push_back(make_ant_loss(
                    block_path(), "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                    "Anthropic block type \"document\" has no IR equivalent"));
                continue;
            }
            const auto* src = item.find("source");
            if (!src || !src->is_object()) {
                return invalid_argument("anthropic: " + block_path() + ".source is required");
            }
            const auto* st = src->find("type");
            if (st && !st->is_string()) {
                return invalid_argument("anthropic: " + block_path() + ".source.type must be a string");
            }
            std::string stype = st ? st->as_string() : "";
            if (stype.empty()) {
                return invalid_argument("anthropic: " + block_path() + ".source.type is required");
            }
            ir::DocumentBlock doc;
            if (stype == "base64") {
                const auto* mt = src->find("media_type");
                if (!mt || !mt->is_string() || mt->as_string().empty()) {
                    return invalid_argument("anthropic: " + block_path() + ".source.media_type is required");
                }
                const auto* dt = src->find("data");
                if (!dt || !dt->is_string() || dt->as_string().empty()) {
                    return invalid_argument("anthropic: " + block_path() + ".source.data is required");
                }
                if (src->find("url") || src->find("file_id") || src->find("content")) {
                    return invalid_argument("anthropic: " + block_path() + ".source has conflicting source fields");
                }
                doc.media_type = mt->as_string();
                doc.data = dt->as_string();
            } else if (stype == "url") {
                const auto* u = src->find("url");
                if (!u || !u->is_string() || u->as_string().empty()) {
                    return invalid_argument("anthropic: " + block_path() + ".source.url is required");
                }
                if (src->find("media_type") || src->find("data") || src->find("file_id") || src->find("content")) {
                    return invalid_argument("anthropic: " + block_path() + ".source has conflicting source fields");
                }
                doc.url = u->as_string();
            } else if (stype == "file") {
                const auto* fid = src->find("file_id");
                if (!fid || !fid->is_string() || fid->as_string().empty()) {
                    return invalid_argument("anthropic: " + block_path() + ".source.file_id is required");
                }
                if (src->find("media_type") || src->find("data") || src->find("url") || src->find("content")) {
                    return invalid_argument("anthropic: " + block_path() + ".source has conflicting source fields");
                }
                doc.file_id = fid->as_string();
            } else if (stype == "text") {
                const auto* mt = src->find("media_type");
                if (!mt || !mt->is_string() || mt->as_string().empty()) {
                    return invalid_argument("anthropic: " + block_path() + ".source.media_type is required");
                }
                if (mt->as_string() != "text/plain") {
                    return invalid_argument("anthropic: " + block_path() + ".source.media_type must be text/plain");
                }
                const auto* dt = src->find("data");
                if (!dt || !dt->is_string() || dt->as_string().empty()) {
                    return invalid_argument("anthropic: " + block_path() + ".source.data is required");
                }
                if (src->find("url") || src->find("file_id") || src->find("content")) {
                    return invalid_argument("anthropic: " + block_path() + ".source has conflicting source fields");
                }
                doc.media_type = mt->as_string();
                doc.text = dt->as_string();
            } else if (stype == "content") {
                if (src->find("media_type") || src->find("data") || src->find("url") || src->find("file_id")) {
                    return invalid_argument("anthropic: " + block_path() + ".source has conflicting source fields");
                }
                const auto* body = src->find("content");
                OXA_ASSIGN_OR_RETURN(auto decoded, decode_document_content(body, body != nullptr, block_path()));
                if (decoded.loss.has_value()) {
                    losses.push_back(std::move(*decoded.loss));
                    continue;
                }
                doc = std::move(decoded.doc);
                losses.insert(losses.end(), std::make_move_iterator(decoded.extra.begin()),
                              std::make_move_iterator(decoded.extra.end()));
            } else {
                losses.push_back(make_ant_loss(
                    block_path(), "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                    "Anthropic document source type \"" + stype + "\" has no IR equivalent"));
                continue;
            }
            if (const auto* title = item.find("title")) {
                if (!title->is_string()) {
                    return invalid_argument("anthropic: " + block_path() + ".title must be a string");
                }
                doc.native.push_back(ir::NativeAnnotation{
                    std::string(ir::NATIVE_SOURCE_ANTHROPIC),
                    std::string(ir::NATIVE_KIND_DOCUMENT_TITLE),
                    json::serialize(*title),
                    ir::NativeOmission{"title", std::string(ir::LOSS_UNMAPPED_FIELD), std::string(ir::DOCUMENT_TITLE_LOSS_DETAIL)},
                    std::nullopt,
                });
            }
            if (const auto* context = item.find("context")) {
                if (!context->is_string()) {
                    return invalid_argument("anthropic: " + block_path() + ".context must be a string");
                }
                doc.native.push_back(ir::NativeAnnotation{
                    std::string(ir::NATIVE_SOURCE_ANTHROPIC),
                    std::string(ir::NATIVE_KIND_DOCUMENT_CONTEXT),
                    json::serialize(*context),
                    ir::NativeOmission{"context", std::string(ir::LOSS_UNMAPPED_FIELD), std::string(ir::DOCUMENT_CONTEXT_LOSS_DETAIL)},
                    std::nullopt,
                });
            }
            if (const auto* citations = item.find("citations")) {
                if (!citations->is_object()) {
                    return invalid_argument("anthropic: " + block_path() + ".citations must be a JSON object");
                }
                if (const auto* en = citations->find("enabled")) {
                    if (!en->is_bool()) {
                        return invalid_argument("anthropic: " + block_path() + ".citations.enabled must be a boolean");
                    }
                }
                doc.native.push_back(ir::NativeAnnotation{
                    std::string(ir::NATIVE_SOURCE_ANTHROPIC),
                    std::string(ir::NATIVE_KIND_DOCUMENT_CITATIONS),
                    json::serialize(*citations),
                    ir::NativeOmission{"citations", std::string(ir::LOSS_UNSUPPORTED_SEMANTIC), std::string(ir::DOCUMENT_CITATIONS_LOSS_DETAIL)},
                    std::nullopt,
                });
            }
            blocks.push_back(std::move(doc));
        } else if (kind == "tool_use") {
            const auto* id_val = item.find("id");
            if (!id_val || !id_val->is_string() || id_val->as_string().empty()) {
                return invalid_argument(block_path() + ".id is required");
            }
            const auto* name_val = item.find("name");
            if (!name_val || !name_val->is_string() || name_val->as_string().empty()) {
                return invalid_argument(block_path() + ".name is required");
            }
            const auto* inp = item.find("input");
            if (!inp || !inp->is_object()) {
                return invalid_argument(block_path() + ".input must be an object");
            }
            auto custom_in = extract_custom_input(*inp);
            if (custom_tools.count(name_val->as_string())) {
                if (custom_call_ids) custom_call_ids->insert(id_val->as_string());
                ir::CustomToolUseBlock ctu;
                ctu.id = id_val->as_string();
                ctu.name = name_val->as_string();
                ctu.input = custom_in.value_or("");
                blocks.push_back(std::move(ctu));
            } else if (declared_tools.count(name_val->as_string())) {
                ir::ToolUseBlock tu;
                tu.id = id_val->as_string();
                tu.name = name_val->as_string();
                if (keep_raw_input && !inp->raw_slice().empty()) {
                    tu.input = std::string(inp->raw_slice());
                } else {
                    tu.input = json::serialize(*inp);
                }
                blocks.push_back(std::move(tu));
            } else if (custom_in.has_value()) {
                if (custom_call_ids) custom_call_ids->insert(id_val->as_string());
                ir::CustomToolUseBlock ctu;
                ctu.id = id_val->as_string();
                ctu.name = name_val->as_string();
                ctu.input = *custom_in;
                blocks.push_back(std::move(ctu));
            } else {
                ir::ToolUseBlock tu;
                tu.id = id_val->as_string();
                tu.name = name_val->as_string();
                if (keep_raw_input && !inp->raw_slice().empty()) {
                    tu.input = std::string(inp->raw_slice());
                } else {
                    tu.input = json::serialize(*inp);
                }
                blocks.push_back(std::move(tu));
            }
        } else if (kind == "tool_result") {
            std::string tcid_str;
            if (const auto* tcid = item.find("tool_use_id"); tcid && tcid->is_string()) {
                tcid_str = tcid->as_string();
            }
            std::string tr_status;
            if (const auto* sv = item.find("status"); sv != nullptr && !sv->is_null()) {
                if (!sv->is_string()) {
                    return invalid_argument("anthropic: " + block_path() + ".status must be a string");
                }
                const std::string& s = sv->as_string();
                if (!s.empty()) {
                    if (item.find("is_error") != nullptr) {
                        return invalid_argument("anthropic: " + block_path() + ".status cannot be combined with is_error");
                    }
                    if (s == ir::TOOL_RESULT_STATUS_RUNNING || s == ir::TOOL_RESULT_STATUS_COMPLETED ||
                        s == ir::TOOL_RESULT_STATUS_FAILED) {
                        tr_status = s;
                    } else {
                        losses.push_back(make_ant_loss(
                            block_path() + ".status", "status", ir::LOSS_UNMAPPED_VALUE,
                            "unknown async status treated as a final result (N-AN-24)"));
                    }
                }
            }
            if (custom_call_ids && custom_call_ids->count(tcid_str)) {
                ir::CustomToolResultBlock ctr;
                ctr.tool_use_id = std::move(tcid_str);
                ctr.status = tr_status;
                const auto* c_val = item.find("content");
                if (c_val && c_val->is_string()) {
                    ctr.output = c_val->as_string();
                } else if (c_val) {
                    OXA_ASSIGN_OR_RETURN(auto inner_res, decode_content_blocks(c_val, block_path() + ".content", keep_raw_input, custom_tools, custom_call_ids, declared_tools, is_request, true));
                    losses.insert(losses.end(), inner_res.second.begin(), inner_res.second.end());
                    std::vector<ir::BlockHolder> holders;
                    holders.reserve(inner_res.first.size());
                    for (auto& b : inner_res.first) holders.push_back(ir::BlockHolder{std::move(b)});
                    ctr.output = std::move(holders);
                }
                blocks.push_back(std::move(ctr));
            } else {
                ir::ToolResultBlock tr;
                tr.tool_use_id = std::move(tcid_str);
                if (tr_status == ir::TOOL_RESULT_STATUS_FAILED) {
                    tr.is_error = true;
                } else if (!tr_status.empty()) {
                    tr.is_error = false;
                } else if (const auto* ie = item.find("is_error"); ie && ie->is_bool()) {
                    tr.is_error = ie->as_bool();
                }
                tr.status = tr_status;
                const auto* c_val = item.find("content");
                if (c_val) {
                    OXA_ASSIGN_OR_RETURN(auto inner_res, decode_content_blocks(c_val, block_path() + ".content", keep_raw_input, custom_tools, custom_call_ids, declared_tools, is_request, true));
                    losses.insert(losses.end(), inner_res.second.begin(), inner_res.second.end());
                    tr.content.reserve(inner_res.first.size());
                    for (auto& b : inner_res.first) {
                        tr.content.push_back(ir::BlockHolder{std::move(b)});
                    }
                }
                blocks.push_back(std::move(tr));
            }
        } else if (kind == "tool_reference") {
            // N-AN-21: a present tool_name key must carry a non-empty string
            // (null/empty is a structural error even when name is present);
            // name is an alias only when tool_name is absent.
            std::string tool_name;
            if (const auto* tn = item.find("tool_name"); tn != nullptr) {
                if (!tn->is_string() || tn->as_string().empty()) {
                    return invalid_argument("anthropic: " + block_path() + ".tool_name is required");
                }
                tool_name = tn->as_string();
            } else if (const auto* n = item.find("name"); n && n->is_string() && !n->as_string().empty()) {
                tool_name = n->as_string();
            } else {
                return invalid_argument("anthropic: " + block_path() + ".tool_name is required");
            }
            blocks.push_back(ir::ToolReferenceBlock{std::move(tool_name)});
        } else if (kind == BLOCK_TYPE_SERVER_TOOL_USE) {
            const auto* id_val = item.find("id");
            if (!id_val || !id_val->is_string() || id_val->as_string().empty()) {
                return invalid_argument("anthropic: " + block_path() + ".id is required");
            }
            const auto* name_val = item.find("name");
            if (!name_val || !name_val->is_string() || name_val->as_string().empty()) {
                return invalid_argument("anthropic: " + block_path() + ".name is required");
            }
            if (name_val->as_string() != "web_search") {
                losses.push_back(make_ant_loss(
                    block_path(), "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                    "Anthropic server tool \"" + name_val->as_string() + "\" has no IR equivalent"));
                continue;
            }
            const auto* input_val = item.find("input");
            if (!input_val || !input_val->is_object()) {
                return invalid_argument("anthropic: " + block_path() + ".input must be a JSON object");
            }
            ir::ServerToolUseBlock st;
            st.id = id_val->as_string();
            st.name = "web_search";
            st.input = json::serialize(*input_val);
            if (const auto* caller = item.find("caller")) {
                if (!caller->is_object()) return invalid_argument("anthropic: " + block_path() + ".caller must be a JSON object");
                st.caller = json::serialize(*caller);
            }
            blocks.push_back(std::move(st));
        } else if (kind == BLOCK_TYPE_WEB_SEARCH_TOOL_RESULT) {
            const auto* id_val = item.find("tool_use_id");
            if (!id_val || !id_val->is_string() || id_val->as_string().empty()) {
                return invalid_argument("anthropic: " + block_path() + ".tool_use_id is required");
            }
            const auto* content_val = item.find("content");
            if (!content_val || (!content_val->is_array() && !content_val->is_object())) {
                return invalid_argument("anthropic: " + block_path() + ".content must be a JSON array or object");
            }
            ir::WebSearchToolResultBlock wr;
            wr.tool_use_id = id_val->as_string();
            wr.content = json::serialize(*content_val);
            if (const auto* caller = item.find("caller")) {
                if (!caller->is_object()) return invalid_argument("anthropic: " + block_path() + ".caller must be a JSON object");
                wr.caller = json::serialize(*caller);
            }
            blocks.push_back(std::move(wr));
        } else {
            losses.push_back(make_ant_loss(
                block_path(), "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                "Anthropic block type \"" + kind + "\" has no IR equivalent"));
            continue;
        }

        if (const auto* cc = item.find("cache_control")) {
            auto canon = parse_cache_control(*cc, block_path() + ".cache_control", losses);
            if (is_request) {
                if (canon.has_value() && !blocks.empty()) {
                    std::visit([&](auto& blk) {
                        if constexpr (!std::is_same_v<std::decay_t<decltype(blk)>, ir::WebSearchCallBlock> &&
                                      !std::is_same_v<std::decay_t<decltype(blk)>, ir::CompactionItemBlock>) blk.native.push_back(ir::NativeAnnotation{
                            std::string(ir::NATIVE_SOURCE_ANTHROPIC),
                            std::string(ir::NATIVE_KIND_CACHE_CONTROL),
                            std::move(*canon),
                            ir::NativeOmission{"cache_control", std::string(ir::LOSS_UNMAPPED_FIELD), std::string(CACHE_CONTROL_LOSS_DETAIL)},
                            std::nullopt,
                        });
                    }, blocks.back());
                }
            } else {
                if (canon.has_value()) {
                    losses.push_back(make_ant_loss(
                        block_path() + ".cache_control", "cache_control", ir::LOSS_UNMAPPED_FIELD,
                        "Anthropic response block cache_control has no IR equivalent"));
                }
            }
        }
    }
    return std::make_pair(std::move(blocks), std::move(losses));
}

std::pair<std::string, std::optional<ir::Loss>> decode_stop_reason(std::string_view sr) {
    if (sr == "end_turn") return {std::string(ir::STOP_END_TURN), std::nullopt};
    if (sr == "max_tokens") return {std::string(ir::STOP_MAX_TOKENS), std::nullopt};
    if (sr == "stop_sequence") return {std::string(ir::STOP_STOP_SEQUENCE), std::nullopt};
    if (sr == "tool_use") return {std::string(ir::STOP_TOOL_USE), std::nullopt};
    if (sr == "refusal") return {std::string(ir::STOP_REFUSAL), std::nullopt};
    return {std::string(ir::STOP_OTHER),
            make_ant_loss("stop_reason", "stop_reason", ir::LOSS_UNMAPPED_VALUE,
                          "Anthropic stop_reason \"" + std::string(sr) + "\" has no IR equivalent")};
}

StatusOr<std::string> encode_stop_reason(std::string_view stop_reason) {
    if (stop_reason == ir::STOP_END_TURN) return std::string("end_turn");
    if (stop_reason == ir::STOP_MAX_TOKENS) return std::string("max_tokens");
    if (stop_reason == ir::STOP_STOP_SEQUENCE) return std::string("stop_sequence");
    if (stop_reason == ir::STOP_TOOL_USE) return std::string("tool_use");
    if (stop_reason == ir::STOP_REFUSAL) return std::string("refusal");
    return invalid_argument("anthropic: stop reason \"" + std::string(stop_reason) +
                            "\" has no Anthropic equivalent");
}

// Renders IR citations for a request-side text block: response-citation
// file_id has no request-side representation and is stripped with a loss.
StatusOr<json::Value> encode_request_citations(const std::vector<ir::TextCitation>& cites,
                                               const std::string& path,
                                               std::vector<ir::Loss>& losses) {
    json::Value out = json::Value::array();
    bool has_openai = false;
    for (std::size_t i = 0; i < cites.size(); ++i) {
        if (cites[i].source == "openai") {
            has_openai = true;
            continue;
        }
        if (cites[i].source != "anthropic") {
            return invalid_argument("anthropic: " + path + "[" + std::to_string(i) + "]: unknown citation source \"" + cites[i].source + "\"");
        }
        OXA_RETURN_IF_ERROR(ir::validate_citation_value(cites[i].value));
        auto parsed = json::parse(cites[i].value);
        if (!parsed.ok() || !parsed->is_object()) {
            return invalid_argument("anthropic: " + path + "[" + std::to_string(i) + "] must be a JSON object");
        }
        json::Value obj = std::move(*parsed);
        if (const auto* fid = obj.find("file_id")) {
            if (!fid->is_null()) {
                losses.push_back(make_ant_loss(
                    path + "[" + std::to_string(i) + "].file_id", "file_id",
                    ir::LOSS_UNMAPPED_FIELD,
                    "response citation file_id has no request-side representation"));
            }
            obj.as_object().erase("file_id");
        }
        out.push_back(std::move(obj));
    }
    if (has_openai) {
        losses.push_back(make_ant_loss(
            path, "citations", ir::LOSS_UNSUPPORTED_SEMANTIC,
            "openai text annotations; the target face cannot preserve source locations and replay metadata"));
    }
    return out;
}

// Renders IR citations verbatim for a response-side text block.
StatusOr<json::Value> encode_response_citations(const std::vector<ir::TextCitation>& cites,
                                                const std::string& path,
                                                std::vector<ir::Loss>& losses) {
    json::Value out = json::Value::array();
    bool has_openai = false;
    for (std::size_t i = 0; i < cites.size(); ++i) {
        if (cites[i].source == "openai") {
            has_openai = true;
            continue;
        }
        if (cites[i].source != "anthropic") {
            return invalid_argument("anthropic: citations[" + std::to_string(i) + "]: unknown citation source \"" + cites[i].source + "\"");
        }
        OXA_RETURN_IF_ERROR(ir::validate_citation_value(cites[i].value));
        auto parsed = json::parse(cites[i].value);
        if (!parsed.ok()) {
            return invalid_argument("anthropic: citation value must be a JSON object");
        }
        out.push_back(std::move(*parsed));
    }
    if (has_openai) {
        losses.push_back(make_ant_loss(
            path, "citations", ir::LOSS_UNSUPPORTED_SEMANTIC,
            "openai text annotations; the target face cannot preserve source locations and replay metadata"));
    }
    return out;
}

struct EncodedDocument {
    bool kept = false;
    json::Value block = json::Value::object();
    std::vector<ir::Loss> losses;
};

bool document_field_set(const std::optional<std::string>& value) {
    return value.has_value() && !value->empty();
}

StatusOr<EncodedDocument> encode_document_block(const ir::DocumentBlock& doc, const std::string& path) {
    const bool has_data = document_field_set(doc.data);
    const bool has_url = document_field_set(doc.url);
    const bool has_file = document_field_set(doc.file_id);
    const bool has_text = document_field_set(doc.text);
    const bool has_content_text = document_field_set(doc.content_text);
    const bool has_content = !doc.content.empty();
    const int source_count = (has_data ? 1 : 0) + (has_url ? 1 : 0) + (has_file ? 1 : 0) +
                             (has_text ? 1 : 0) + (has_content_text ? 1 : 0) + (has_content ? 1 : 0);
    EncodedDocument out;
    auto fail = [&](std::string detail) {
        out.losses.clear();
        out.kept = false;
        out.losses.push_back(make_ant_loss(path, "document", ir::LOSS_UNSUPPORTED_SEMANTIC, std::move(detail)));
        return out;
    };
    if (source_count != 1) {
        return fail("document must contain exactly one of data, url, file_id, text, content_text, or content");
    }
    const bool has_media = document_field_set(doc.media_type);
    json::Value src = json::Value::object();
    if (has_data) {
        if (!has_media) return fail("base64 document data requires media_type");
        src.set("type", json::Value::string("base64"));
        src.set("media_type", json::Value::string(*doc.media_type));
        src.set("data", json::Value::string(*doc.data));
    } else if (has_url) {
        if (has_media) return fail("url document must not carry media_type");
        src.set("type", json::Value::string("url"));
        src.set("url", json::Value::string(*doc.url));
    } else if (has_file) {
        if (has_media) return fail("file document must not carry media_type");
        src.set("type", json::Value::string("file"));
        src.set("file_id", json::Value::string(*doc.file_id));
    } else if (has_text) {
        if (!doc.media_type.has_value() || *doc.media_type != "text/plain") {
            return fail("plain-text document requires media_type text/plain");
        }
        src.set("type", json::Value::string("text"));
        src.set("media_type", json::Value::string(*doc.media_type));
        src.set("data", json::Value::string(*doc.text));
    } else if (has_content_text) {
        if (has_media) return fail("content document must not carry media_type");
        src.set("type", json::Value::string("content"));
        src.set("content", json::Value::string(*doc.content_text));
    } else {
        if (has_media) return fail("content document must not carry media_type");
        json::Value items = json::Value::array();
        for (std::size_t i = 0; i < doc.content.size(); ++i) {
            const auto& inner = doc.content[i].block;
            const std::string item_path = path + ".content[" + std::to_string(i) + "]";
            json::Value item = json::Value::object();
            if (const auto* tb = std::get_if<ir::TextBlock>(&inner)) {
                item.set("type", json::Value::string("text"));
                item.set("text", json::Value::string(tb->text));
                report_part_signature(out.losses, tb->signature, item_path);
                for (auto& loss : ir::phase_omissions(item_path + ".phase", tb->phase)) {
                    out.losses.push_back(std::move(loss));
                }
                if (tb->citations.has_value() && !tb->citations->empty()) {
                    OXA_ASSIGN_OR_RETURN(json::Value cites,
                                         encode_request_citations(*tb->citations, item_path + ".citations", out.losses));
                    if (!cites.as_array().empty()) item.set("citations", std::move(cites));
                }
                if (auto cc = get_block_cache_control(tb->native)) item.set("cache_control", std::move(*cc));
            } else if (const auto* img = std::get_if<ir::ImageBlock>(&inner)) {
                const bool idata = document_field_set(img->data);
                const bool iurl = document_field_set(img->url);
                const bool imedia = document_field_set(img->media_type);
                if (idata == iurl || (idata && !imedia) || (iurl && imedia)) {
                    return fail("document content item must be a text or image block");
                }
                item.set("type", json::Value::string("image"));
                json::Value isrc = json::Value::object();
                if (idata) {
                    isrc.set("type", json::Value::string("base64"));
                    isrc.set("media_type", json::Value::string(*img->media_type));
                    isrc.set("data", json::Value::string(*img->data));
                } else {
                    isrc.set("type", json::Value::string("url"));
                    isrc.set("url", json::Value::string(*img->url));
                }
                item.set("source", std::move(isrc));
                if (auto cc = get_block_cache_control(img->native)) item.set("cache_control", std::move(*cc));
            } else {
                return fail("document content item must be a text or image block");
            }
            items.push_back(std::move(item));
        }
        src.set("type", json::Value::string("content"));
        src.set("content", std::move(items));
    }
    json::Value bw = json::Value::object();
    bw.set("type", json::Value::string("document"));
    bw.set("source", std::move(src));
    for (const auto& n : doc.native) {
        if (n.source != ir::NATIVE_SOURCE_ANTHROPIC) continue;
        auto parsed = json::parse(n.value);
        if (!parsed.ok()) continue;
        if (n.kind == ir::NATIVE_KIND_DOCUMENT_TITLE && parsed->is_string()) {
            bw.set("title", std::move(*parsed));
        } else if (n.kind == ir::NATIVE_KIND_DOCUMENT_CONTEXT && parsed->is_string()) {
            bw.set("context", std::move(*parsed));
        } else if (n.kind == ir::NATIVE_KIND_DOCUMENT_CITATIONS && parsed->is_object()) {
            bw.set("citations", std::move(*parsed));
        }
    }
    out.kept = true;
    out.block = std::move(bw);
    return out;
}

}  // namespace

static bool known_resumption_type(const std::string& type) {
    return type == "available" || type == "unavailable" ||
           type == "available_on_other_model";
}

static StatusOr<ir::Resumption> parse_response_resumption(
    const json::Value& res, const std::string& type_loss_path,
    std::vector<ir::Loss>& losses) {
    if (!res.is_object()) {
        return invalid_argument("anthropic: stop_details.resumption must be an object");
    }
    const auto* type_val = res.find("type");
    if (type_val == nullptr || !type_val->is_string() ||
        type_val->as_string().empty()) {
        return invalid_argument(
            "anthropic: stop_details.resumption.type must be a non-empty string");
    }
    const auto* token_val = res.find("token");
    if (token_val != nullptr && !token_val->is_string() && !token_val->is_null()) {
        return invalid_argument(
            "anthropic: stop_details.resumption.token must be a string or null");
    }
    ir::Resumption out;
    out.type = type_val->as_string();
    if (token_val != nullptr && token_val->is_string()) {
        out.token = token_val->as_string();
    }
    if (!known_resumption_type(out.type)) {
        losses.push_back(make_ant_loss(
            type_loss_path, "type", ir::LOSS_UNMAPPED_VALUE,
            std::string(ir::RESUMPTION_UNKNOWN_TYPE_LOSS_DETAIL)));
    }
    return out;
}

static Status validate_ir_resumption(const ir::Resumption& res) {
    if (res.type.empty()) {
        return invalid_argument("anthropic: resumption type cannot be empty");
    }
    return ok_status();
}

static json::Value wire_resumption(const ir::Resumption& res) {
    json::Value out = json::Value::object();
    out.set("type", json::Value::string(res.type));
    if (res.token.has_value()) {
        out.set("token", json::Value::string(*res.token));
    }
    return out;
}

static StatusOr<Conversion<ir::Request>> decode_request_unchecked(const json::Value& wire,
                                                 const Options& opts) {
    if (!wire.is_object()) return invalid_argument("anthropic: request must be an object");
    std::vector<ir::Loss> losses;

    const auto* mt = wire.find("max_tokens");
    if (!mt || !mt->is_int() || mt->as_int() <= 0) {
        return invalid_argument("anthropic: max_tokens is required and must be positive");
    }

    ir::Request req;
    const auto* mv = wire.find("model");
    if (!mv || !mv->is_string()) return invalid_argument("anthropic: request missing model");
    req.model = opts.model_map.map(mv->as_string());
    if (const auto* md = wire.find("metadata"); md && !md->is_null()) {
        if (!md->is_object()) return invalid_argument("anthropic: metadata must be an object");
        std::map<std::string, std::string> parsed;
        for (const auto& [key, value] : md->as_object()) {
            if (key.empty())
                return invalid_argument("anthropic: metadata key cannot be empty");
            if (key == "user_id") {
                if (!value.is_string())
                    return invalid_argument("anthropic: metadata.user_id must be a string");
                parsed.emplace(key, value.as_string());
                continue;
            }
            losses.push_back(make_ant_loss(
                "metadata." + key, key, ir::LOSS_UNMAPPED_FIELD,
                "Anthropic request metadata only preserves user_id; this key is dropped."));
        }
        if (!parsed.empty()) req.metadata = std::move(parsed);
    }

    std::set<std::string> custom_tools;
    std::set<std::string> declared_tools;
    std::set<std::string> native_tools;
    if (const auto* tools_val = wire.find("tools"); tools_val && tools_val->is_array()) {
        std::vector<ir::Tool> tools;
        tools.reserve(tools_val->as_array().size());
        for (std::size_t i = 0; i < tools_val->as_array().size(); ++i) {
            const auto& t = tools_val->as_array()[i];
            std::string tool_path = "tools[" + std::to_string(i) + "]";
            if (!t.is_object()) return invalid_argument(tool_path + ": must be an object");
            const auto* nv = t.find("name");
            if (!nv) return invalid_argument(tool_path + ".name: is required");
            if (!nv->is_string()) return invalid_argument(tool_path + ".name: must be a string");
            if (nv->as_string().empty()) return invalid_argument(tool_path + ".name: cannot be empty");
            std::string name = nv->as_string();
            declared_tools.insert(name);

            const auto* type_val = t.find("type");
            if (type_val != nullptr) {
                if (!type_val->is_string()) return invalid_argument(tool_path + ".type: must be a string");
                std::string t_type = type_val->as_string();
                if (!t_type.empty() && t_type != "function" && t_type != "custom") {
                    native_tools.insert(name);
                    ir::Tool tool;
                    tool.type = "native";
                    tool.name = std::move(name);
                    tool.source = std::string(ir::NATIVE_SOURCE_ANTHROPIC);
                    std::string_view slice = t.raw_slice();
                    tool.definition = !slice.empty() ? std::string(slice) : json::serialize(t);
                    tools.push_back(std::move(tool));
                    continue;
                }
            }

            ir::Tool tool;
            tool.name = std::move(name);
            if (const auto* dv = t.find("description"); dv && dv->is_string() && !dv->as_string().empty()) {
                tool.description = dv->as_string();
                tool.has_description = true;
            }
            if (const auto* is_val = t.find("input_schema"); !is_val || !is_val->is_object()) {
                return invalid_argument(tool_path + ".input_schema: must be a JSON object");
            }
            if (const auto* dl = t.find("defer_loading")) {
                if (!dl->is_bool()) {
                    return invalid_argument("anthropic: " + tool_path + ".defer_loading must be a boolean");
                }
                if (dl->as_bool() && t.find("cache_control")) {
                    return invalid_argument("anthropic: " + tool_path + ": cannot specify both defer_loading and cache_control");
                }
                if (dl->as_bool()) {
                    tool.native.push_back(ir::NativeAnnotation{
                        std::string(ir::NATIVE_SOURCE_ANTHROPIC),
                        std::string(ir::NATIVE_KIND_DEFER_LOADING),
                        "true",
                        ir::NativeOmission{"defer_loading", std::string(ir::LOSS_DEGRADED), std::string(ir::DEFER_LOADING_LOSS_DETAIL)},
                        std::nullopt,
                    });
                }
            }
            if (const auto* cc = t.find("cache_control")) {
                if (const auto* dl = t.find("defer_loading"); dl && dl->is_bool() && dl->as_bool()) {
                    return invalid_argument("anthropic: " + tool_path + ": cannot specify both defer_loading and cache_control");
                }
                auto canon = parse_cache_control(*cc, tool_path + ".cache_control", losses);
                if (canon.has_value()) {
                    tool.native.push_back(ir::NativeAnnotation{
                        std::string(ir::NATIVE_SOURCE_ANTHROPIC),
                        std::string(ir::NATIVE_KIND_CACHE_CONTROL),
                        std::move(*canon),
                        ir::NativeOmission{"cache_control", std::string(ir::LOSS_UNMAPPED_FIELD), std::string(CACHE_CONTROL_LOSS_DETAIL)},
                        std::nullopt,
                    });
                }
            }
            if (const auto* es = t.find("eager_input_streaming")) {
                if (!es->is_bool()) {
                    return invalid_argument("anthropic: " + tool_path + ".eager_input_streaming must be a boolean");
                }
                std::optional<ir::NativeOmission> omission;
                if (es->as_bool()) {
                    omission = ir::NativeOmission{"eager_input_streaming", std::string(ir::LOSS_DEGRADED), std::string(ir::EAGER_INPUT_STREAMING_LOSS_DETAIL)};
                }
                tool.native.push_back(ir::NativeAnnotation{
                    std::string(ir::NATIVE_SOURCE_ANTHROPIC),
                    std::string(ir::NATIVE_KIND_EAGER_INPUT_STREAMING),
                    es->as_bool() ? "true" : "false",
                    std::move(omission),
                    std::nullopt,
                });
            }
            if (!t.find("strict") && is_custom_tool_input_schema(*t.find("input_schema"))) {
                tool.type = "custom";
                custom_tools.insert(tool.name);
            } else {
                tool.input_schema = *t.find("input_schema");
                if (const auto* strict = t.find("strict")) {
                    if (!strict->is_bool()) return invalid_argument(tool_path + ".strict must be a boolean");
                    tool.strict = strict->as_bool();
                }
            }
            tools.push_back(std::move(tool));
        }
        if (!tools.empty()) req.tools = std::move(tools);
    }

    if (const auto* tc_val = wire.find("tool_choice"); tc_val && tc_val->is_object()) {
        const auto* type_val = tc_val->find("type");
        std::string kind = type_val && type_val->is_string() ? type_val->as_string() : "";
        if (kind == "auto") {
            req.tool_choice = ir::ToolChoice{std::string(ir::TOOL_CHOICE_AUTO), std::nullopt};
        } else if (kind == "any") {
            req.tool_choice = ir::ToolChoice{std::string(ir::TOOL_CHOICE_ANY), std::nullopt};
        } else if (kind == "none") {
            req.tool_choice = ir::ToolChoice{std::string(ir::TOOL_CHOICE_NONE), std::nullopt};
        } else if (kind == "tool") {
            const auto* nv = tc_val->find("name");
            if (!nv || !nv->is_string() || nv->as_string().empty()) {
                return invalid_argument("tool_choice.name is required for type tool");
            }
            std::string name = nv->as_string();
            auto tt = native_tools.count(name) ? std::optional<std::string>("native")
                    : custom_tools.count(name) ? std::optional<std::string>("custom")
                    : std::nullopt;
            req.tool_choice = ir::ToolChoice{std::string(ir::TOOL_CHOICE_TOOL), name, tt};
        }
        if (const auto* dpu = tc_val->find("disable_parallel_tool_use"); dpu != nullptr) {
            if (!dpu->is_bool()) {
                return invalid_argument("anthropic: tool_choice.disable_parallel_tool_use must be a boolean");
            }
            if (kind == ir::TOOL_CHOICE_NONE) {
                return invalid_argument("anthropic: cannot specify disable_parallel_tool_use with tool_choice type none");
            }
            if (req.tool_choice.has_value()) {
                req.tool_choice->disable_parallel = dpu->as_bool();
            }
            req.native.push_back(ir::NativeAnnotation{
                std::string(ir::NATIVE_SOURCE_ANTHROPIC),
                std::string(ir::NATIVE_KIND_DISABLE_PARALLEL_TOOL_USE),
                dpu->as_bool() ? "true" : "false",
                ir::NativeOmission{"disable_parallel_tool_use", std::string(ir::LOSS_UNMAPPED_FIELD), std::nullopt},
                std::nullopt,
            });
        }
    }

    if (const auto* sys_val = wire.find("system")) {
        if (sys_val->is_string()) {
            req.system.push_back(ir::TextBlock{sys_val->as_string()});
        } else if (sys_val->is_array()) {
            for (std::size_t i = 0; i < sys_val->as_array().size(); ++i) {
                const auto& item = sys_val->as_array()[i];
                const auto* t = item.find("type");
                std::string kind = t && t->is_string() ? t->as_string() : "";
                if (kind == "text") {
                    const auto* txt = item.find("text");
                    std::string text = txt && txt->is_string() ? txt->as_string() : "";
                    ir::TextBlock sb{std::move(text)};
                    if (const auto* cc = item.find("cache_control")) {
                        auto canon = parse_cache_control(*cc, "system[" + std::to_string(i) + "].cache_control", losses);
                        if (canon.has_value()) {
                            sb.native.push_back(ir::NativeAnnotation{
                                std::string(ir::NATIVE_SOURCE_ANTHROPIC),
                                std::string(ir::NATIVE_KIND_CACHE_CONTROL),
                                std::move(*canon),
                                ir::NativeOmission{"cache_control", std::string(ir::LOSS_UNMAPPED_FIELD), std::string(CACHE_CONTROL_LOSS_DETAIL)},
                                std::nullopt,
                            });
                        }
                    }
                    req.system.push_back(std::move(sb));
                }
            }
        }
    }

    const auto* msgs_val = wire.find("messages");
    if (!msgs_val || !msgs_val->is_array() || msgs_val->as_array().empty()) {
        return invalid_argument("anthropic: request carries no messages");
    }

    const auto& msgs = msgs_val->as_array();
    req.messages.reserve(msgs.size());
    for (std::size_t i = 0; i < msgs.size(); ++i) {
        const auto* role_val = msgs[i].find("role");
        std::string role = role_val && role_val->is_string() ? role_val->as_string() : "";
        if (role == "system") {
            if (i == 0) {
                return invalid_argument("anthropic: messages[0]: system message cannot appear at messages[0]");
            }
            std::size_t last_in_run = i;
            while (last_in_run + 1 < msgs.size()) {
                const auto* next_r = msgs[last_in_run + 1].find("role");
                if (next_r && next_r->is_string() && next_r->as_string() == "system") {
                    last_in_run++;
                } else {
                    break;
                }
            }
            const auto* prev_role_val = msgs[i - 1].find("role");
            std::string prev_role = prev_role_val && prev_role_val->is_string() ? prev_role_val->as_string() : "";
            if (prev_role != "user" && prev_role != "system") {
                bool text_only = true;
                for (std::size_t j = i; j <= last_in_run; ++j) {
                    if (!system_message_is_text_only(msgs[j])) {
                        text_only = false;
                        break;
                    }
                }
                if (prev_role != "assistant" || !assistant_ends_with_server_tool_result(msgs[i - 1]) || !text_only) {
                    return invalid_argument("anthropic: messages[" + std::to_string(i) + "]: system message must follow a user turn");
                }
            }
            if (last_in_run + 1 < msgs.size()) {
                const auto* next_role_val = msgs[last_in_run + 1].find("role");
                std::string next_role = next_role_val && next_role_val->is_string() ? next_role_val->as_string() : "";
                if (next_role != "assistant") {
                    return invalid_argument("anthropic: messages[" + std::to_string(i) + "]: system message must be followed by an assistant turn or be the last message");
                }
            }
        } else if (role != "user" && role != "assistant") {
            return invalid_argument("anthropic: messages[" + std::to_string(i) + "]: unknown role \"" + role + "\"");
        }
    }

    std::set<std::string> custom_call_ids;
    for (std::size_t i = 0; i < msgs.size(); ++i) {
        const auto& m = msgs[i];
        const auto* role_val = m.find("role");
        std::string role = role_val && role_val->is_string() ? role_val->as_string() : "";
        if (role == "system") {
            if (m.find("clear_at") != nullptr) {
                losses.push_back(make_ant_loss("messages[" + std::to_string(i) + "].clear_at", "clear_at", ir::LOSS_UNMAPPED_FIELD, "Anthropic system message clear_at has no IR equivalent"));
            }
            if (m.find("output_config") != nullptr) {
                losses.push_back(make_ant_loss("messages[" + std::to_string(i) + "].output_config", "output_config", ir::LOSS_UNMAPPED_FIELD, "Anthropic per-message output_config has no IR equivalent"));
            }
            const auto* content_val = m.find("content");
            if (!content_val) {
                return invalid_argument("anthropic: messages[" + std::to_string(i) + "]: content is missing");
            }
            if (content_val->is_array()) {
                bool has_change = false;
                for (const auto& item : content_val->as_array()) {
                    const auto* t = item.find("type");
                    if (t && t->is_string() && (t->as_string() == "tool_addition" || t->as_string() == "tool_removal")) has_change = true;
                }
                if (has_change) {
                    ir::ToolChangeGroup group;
                    group.message_index = req.messages.size();
                    for (std::size_t j = 0; j < content_val->as_array().size(); ++j) {
                        const auto& item = content_val->as_array()[j];
                        const std::string path = "messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "]";
                        const auto* t = item.find("type");
                        if (!t || !t->is_string()) return invalid_argument("anthropic: " + path + ".type is required");
                        ir::ToolChangePart part;
                        if (t->as_string() == "text") {
                            const auto* text = item.find("text");
                            if (!text || !text->is_string()) return invalid_argument("anthropic: " + path + ".text must be a string");
                            part.type = "text";
                            part.text = text->as_string();
                            if (const auto* cc = item.find("cache_control")) {
                                auto canon = parse_cache_control(*cc, path + ".cache_control", losses);
                                if (canon) part.native.push_back(ir::NativeAnnotation{std::string(ir::NATIVE_SOURCE_ANTHROPIC), std::string(ir::NATIVE_KIND_CACHE_CONTROL), *canon, ir::NativeOmission{"cache_control", std::string(ir::LOSS_UNMAPPED_FIELD), std::string(CACHE_CONTROL_LOSS_DETAIL)}, std::nullopt});
                            }
                        } else {
                            part.type = "tool_change";
                            OXA_ASSIGN_OR_RETURN(auto change, decode_tool_change(item, path, losses));
                            if (change.tool) {
                                declared_tools.insert(change.tool->name);
                                if (change.tool->type == "custom") custom_tools.insert(change.tool->name);
                                else custom_tools.erase(change.tool->name);
                            }
                            part.change = std::move(change);
                        }
                        group.parts.push_back(std::move(part));
                    }
                    req.tool_change_groups.push_back(std::move(group));
                    continue;
                }
            }
            if (content_val->is_string()) {
                req.system.push_back(ir::TextBlock{content_val->as_string()});
            } else if (content_val->is_array()) {
                for (std::size_t j = 0; j < content_val->as_array().size(); ++j) {
                    const auto& item = content_val->as_array()[j];
                    const auto* t = item.find("type");
                    std::string kind = t && t->is_string() ? t->as_string() : "";
                    if (kind != "text") {
                        return invalid_argument("anthropic: messages[" + std::to_string(i) + "]: system content must be text");
                    }
                    const auto* txt = item.find("text");
                    std::string text = txt && txt->is_string() ? txt->as_string() : "";
                    ir::TextBlock sb{std::move(text)};
                    if (const auto* cc = item.find("cache_control")) {
                        auto canon = parse_cache_control(*cc, "messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "].cache_control", losses);
                        if (canon.has_value()) {
                            sb.native.push_back(ir::NativeAnnotation{
                                std::string(ir::NATIVE_SOURCE_ANTHROPIC),
                                std::string(ir::NATIVE_KIND_CACHE_CONTROL),
                                std::move(*canon),
                                ir::NativeOmission{"cache_control", std::string(ir::LOSS_UNMAPPED_FIELD), std::string(CACHE_CONTROL_LOSS_DETAIL)},
                                std::nullopt,
                            });
                        }
                    }
                    req.system.push_back(std::move(sb));
                }
            } else {
                return invalid_argument("anthropic: messages[" + std::to_string(i) + "]: system content must be text");
            }
            losses.push_back(ir::Loss{
                "messages[" + std::to_string(i) + "].role",
                "role",
                std::string(ir::LOSS_DEGRADED),
                "Anthropic mid-conversation system message is carried as request-level system content; mid-conversation position is not preserved.",
            });
            continue;
        }

        std::string content_path = "messages[" + std::to_string(i) + "].content";
        OXA_ASSIGN_OR_RETURN(auto c_res, decode_content_blocks(m.find("content"), content_path, true, custom_tools, &custom_call_ids, declared_tools, true));
        losses.insert(losses.end(), c_res.second.begin(), c_res.second.end());
        if (role == "user") {
            for (std::size_t j = 0; j < c_res.first.size(); ++j) {
                if (std::holds_alternative<ir::RedactedThinkingBlock>(c_res.first[j])) {
                    return invalid_argument("anthropic: messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "]: redacted_thinking is not permitted in user messages");
                }
                if (std::holds_alternative<ir::EncryptedContentBlock>(c_res.first[j])) {
                    return invalid_argument("anthropic: messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "]: encrypted_content is not permitted in user messages");
                }
                if (const auto* utb = std::get_if<ir::TextBlock>(&c_res.first[j])) {
                    if (utb->citations.has_value() && !utb->citations->empty()) {
                        return invalid_argument("anthropic: messages[" + std::to_string(i) + "].content[" + std::to_string(j) + "].citations: citations are not permitted on user text blocks");
                    }
                }
            }
        }
        req.messages.push_back(ir::Message{role, std::move(c_res.first)});
    }
    if (req.messages.empty()) {
        return invalid_argument("anthropic: request carries no messages");
    }

    ir::Params params;
    params.max_tokens = mt->as_int();
    if (const auto* temp = wire.find("temperature"); temp && temp->is_number()) {
        params.temperature = temp->is_int() ? static_cast<double>(temp->as_int()) : temp->as_double();
    }
    if (const auto* top_p = wire.find("top_p"); top_p && top_p->is_number()) {
        params.top_p = top_p->is_int() ? static_cast<double>(top_p->as_int()) : top_p->as_double();
    }
    if (const auto* ss = wire.find("stop_sequences"); ss && ss->is_array()) {
        std::vector<std::string> stops;
        for (const auto& s : ss->as_array()) {
            if (s.is_string()) stops.push_back(s.as_string());
        }
        if (!stops.empty()) params.stop_sequences = std::move(stops);
    }
    req.params = std::move(params);
    OXA_RETURN_IF_ERROR(decode_request_native(wire, req, losses));
    if (auto st = ir::validate_async_tool_pairing(req); !st.ok()) {
        return invalid_argument("anthropic: " + std::string(st.message()));
    }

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
        wire_json, {{"output_config", "format", "schema"}, {"tools", "input_schema"}}));
    return decode_request(v, opts);
}

static Status validate_face_request(const ir::Request& req) {
    OXA_RETURN_IF_ERROR(ir::validate_tool_availability(req));
    OXA_RETURN_IF_ERROR(ir::validate_tool_strict(req));
    return ir::validate_native_request(req);
}

static StatusOr<Conversion<json::Value>> encode_request_with_gate(
    const ir::Request& req, const Options& opts, const ir::SignatureGate* prepared_gate) {
    OXA_RETURN_IF_ERROR(validate_face_request(req));
    OXA_ASSIGN_OR_RETURN(auto signature_gate,
                         ir::signature_gate_for(req, ir::SIGNATURE_ORIGIN_ANTHROPIC,
                                                "anthropic", opts.signatures, prepared_gate));
    std::vector<ir::Loss> losses;
    for (std::size_t ci = 0; ci < req.compaction_items.size(); ++ci) {
        losses.push_back(make_ant_loss("compaction_items[" + std::to_string(ci) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC, std::string(ir::COMPACTION_ITEM_LOSS_DETAIL)));
    }
    json::Value out = json::Value::object();
    out.set("model", json::Value::string(opts.model_map.map(req.model)));
    if (req.metadata.has_value() && !req.metadata->empty()) {
        json::Value md = json::Value::object();
        for (const auto& [key, value] : *req.metadata) {
            if (key.empty()) return invalid_argument("anthropic: metadata key cannot be empty");
            if (key == "user_id") {
                md.set(key, json::Value::string(value));
                continue;
            }
            losses.push_back(make_ant_loss(
                "metadata." + key, key, ir::LOSS_UNMAPPED_FIELD,
                "Anthropic request metadata only preserves user_id; this IR metadata key is dropped."));
        }
        if (!md.as_object().empty()) out.set("metadata", std::move(md));
    }

    if (!req.system.empty()) {
        json::Value sys_arr = json::Value::array();
        for (std::size_t i = 0; i < req.system.size(); ++i) {
            const auto& s = req.system[i];
            if (s.role == "developer") {
                losses.push_back(make_ant_loss(
                    "system[" + std::to_string(i) + "].role", "role", ir::LOSS_DEGRADED,
                    "developer instruction is carried as Anthropic system content; Anthropic has no developer role"));
            }
            json::Value sb = json::Value::object();
            sb.set("type", json::Value::string("text"));
            sb.set("text", json::Value::string(s.text));
            if (auto cc = get_block_cache_control(s.native)) {
                sb.set("cache_control", std::move(*cc));
            }
            sys_arr.push_back(std::move(sb));
            for (std::size_t ai = 0; ai < s.native.size(); ++ai) {
                const auto& ann = s.native[ai];
                if (ann.source == ir::NATIVE_SOURCE_OPENAI && ann.kind == ir::NATIVE_KIND_PROMPT_CACHE_BREAKPOINT) {
                    auto parsed = json::parse(ann.value);
                    if (parsed.ok() && parsed->is_object()) {
                        const std::string path = "system[" + std::to_string(i) + "].native[" + std::to_string(ai) + "]";
                        if (parsed->find("mode")) {
                            losses.push_back(ir::Loss{path, "mode", std::string(ir::LOSS_UNMAPPED_FIELD), "prompt_cache_breakpoint.mode is not represented by cache_control"});
                        }
                        if (parsed->find("ttl")) {
                            losses.push_back(ir::Loss{path, "ttl", std::string(ir::LOSS_UNMAPPED_FIELD), "prompt_cache_breakpoint.ttl has no equivalent cache_control ttl"});
                        }
                    }
                }
            }
        }
        out.set("system", std::move(sys_arr));
    }

    std::set<std::string> retained_tool_names;
    if (req.tools.has_value() && !req.tools->empty()) {
        json::Value tools_arr = json::Value::array();
        for (std::size_t ti = 0; ti < req.tools->size(); ++ti) {
            const auto& t = (*req.tools)[ti];
            for (std::size_t ai = 0; ai < t.native.size(); ++ai) {
                const auto& ann = t.native[ai];
                if (ann.source != ir::NATIVE_SOURCE_ANTHROPIC && ann.kind != ir::NATIVE_KIND_DEFER_LOADING) {
                    if (ann.omission.has_value()) {
                        losses.push_back(ir::Loss{
                            "tools[" + std::to_string(ti) + "].native[" + std::to_string(ai) + "]",
                            ann.omission->field,
                            ann.omission->reason,
                            ann.omission->detail.value_or(""),
                        });
                    } else {
                        losses.push_back(ir::Loss{
                            "tools[" + std::to_string(ti) + "].native[" + std::to_string(ai) + "]",
                            "source",
                            std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                            "unsupported native option source \"" + ann.source + "\"",
                        });
                    }
                }
            }
            if (t.type == "custom") {
                if (t.format.has_value() && t.format->find("type") && t.format->find("type")->is_string() && t.format->find("type")->as_string() == "grammar") {
                    losses.push_back(make_ant_loss(
                        "tools[" + std::to_string(ti) + "].format", "format", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "Anthropic Messages structured tool wrapper cannot represent custom tool format constraints"));
                }
                json::Value tw = json::Value::object();
                tw.set("name", json::Value::string(t.name));
                if (t.has_description && !t.description.empty()) {
                    tw.set("description", json::Value::string(t.description));
                }
                json::Value schema = json::Value::object();
                schema.set("type", json::Value::string("object"));
                json::Value props = json::Value::object();
                json::Value in_prop = json::Value::object();
                in_prop.set("type", json::Value::string("string"));
                props.set("input", std::move(in_prop));
                schema.set("properties", std::move(props));
                json::Value req_arr = json::Value::array();
                req_arr.push_back(json::Value::string("input"));
                schema.set("required", std::move(req_arr));
                tw.set("input_schema", std::move(schema));
                if (auto cc = get_block_cache_control(t.native)) {
                    tw.set("cache_control", std::move(*cc));
                }
                if (get_tool_defer_loading(t.native)) {
                    tw.set("defer_loading", json::Value::boolean(true));
                }
                if (auto es = get_tool_eager_input_streaming(t.native)) {
                    tw.set("eager_input_streaming", json::Value::boolean(*es));
                }
                if (tw.find("cache_control") && tw.find("defer_loading")) {
                    return invalid_argument("anthropic: tools[" + std::to_string(ti) + "]: cannot specify both defer_loading and cache_control");
                }
                retained_tool_names.insert(t.name);
                tools_arr.push_back(std::move(tw));
                continue;
            }
            if (t.type == "native") {
                if (t.source.value_or("") != ir::NATIVE_SOURCE_ANTHROPIC) {
                    losses.push_back(make_ant_loss("tools[" + std::to_string(ti) + "]", "type",
                        ir::LOSS_UNSUPPORTED_SEMANTIC, "native tool \"" + t.name + "\" from \"" + t.source.value_or("") + "\" cannot be represented by the target protocol"));
                    continue;
                }
                auto parsed = json::parse(t.definition.value_or("{}"));
                if (!parsed.ok() || !parsed.value().is_object()) {
                    return invalid_argument("anthropic: native tool definition must be a JSON object");
                }
                const auto* def_type = parsed.value().find("type");
                if (def_type == nullptr || !def_type->is_string() || def_type->as_string().empty() ||
                    def_type->as_string() == "function" || def_type->as_string() == "custom") {
                    return invalid_argument("anthropic: native tool definition requires a native type");
                }
                const auto* def_name = parsed.value().find("name");
                if (def_name == nullptr || !def_name->is_string() || def_name->as_string() != t.name) {
                    return invalid_argument("anthropic: native tool definition name must match tool name");
                }
                retained_tool_names.insert(t.name);
                tools_arr.push_back(json::Value::raw(t.definition.value_or("{}")));
                continue;
            }
            if (t.type == ir::TOOL_TYPE_APPLY_PATCH) {
                losses.push_back(make_ant_loss("tools[" + std::to_string(ti) + "]", "type",
                    ir::LOSS_UNSUPPORTED_SEMANTIC, "apply_patch tools have no equivalent in Anthropic Messages"));
                continue;
            }
            json::Value tw = json::Value::object();
            tw.set("name", json::Value::string(t.name));
            if (t.has_description && !t.description.empty()) {
                tw.set("description", json::Value::string(t.description));
            }
            tw.set("input_schema", t.input_schema.is_null() ? json::Value::object() : t.input_schema);
            if (t.strict.has_value()) tw.set("strict", json::Value::boolean(*t.strict));
            if (auto cc = get_block_cache_control(t.native)) {
                tw.set("cache_control", std::move(*cc));
            }
            if (get_tool_defer_loading(t.native)) {
                tw.set("defer_loading", json::Value::boolean(true));
            }
            if (auto es = get_tool_eager_input_streaming(t.native)) {
                tw.set("eager_input_streaming", json::Value::boolean(*es));
            }
            if (tw.find("cache_control") && tw.find("defer_loading")) {
                return invalid_argument("anthropic: tools[" + std::to_string(ti) + "]: cannot specify both defer_loading and cache_control");
            }
            retained_tool_names.insert(t.name);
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
        bool name_retained = retained_tool_names.contains(cname);
        if (is_native && !name_retained) {
            native_named_choice_dropped = true;
        }
    }

    std::optional<json::Value> tool_choice_val;
    if (req.tool_choice.has_value() && req.tool_choice->mode == "any" && all_tools_dropped) {
        losses.push_back(make_ant_loss("tool_choice", "tool_choice",
            ir::LOSS_UNSUPPORTED_SEMANTIC, "all tool declarations were dropped"));
    } else if (native_named_choice_dropped) {
        losses.push_back(make_ant_loss("tool_choice", "tool_choice",
            ir::LOSS_UNSUPPORTED_SEMANTIC, "native tool choice \"" + *req.tool_choice->name + "\" cannot be represented by the target protocol"));
    } else if (req.tool_choice.has_value()) {
        const auto& tc = *req.tool_choice;
        if (tc.mode == ir::TOOL_CHOICE_AUTO) {
            json::Value tco = json::Value::object();
            tco.set("type", json::Value::string("auto"));
            tool_choice_val = std::move(tco);
        } else if (tc.mode == ir::TOOL_CHOICE_ANY) {
            json::Value tco = json::Value::object();
            tco.set("type", json::Value::string("any"));
            tool_choice_val = std::move(tco);
        } else if (tc.mode == ir::TOOL_CHOICE_NONE) {
            json::Value tco = json::Value::object();
            tco.set("type", json::Value::string("none"));
            tool_choice_val = std::move(tco);
        } else if (tc.mode == ir::TOOL_CHOICE_TOOL) {
            if (tc.tool_type.has_value() && *tc.tool_type == ir::TOOL_TYPE_APPLY_PATCH) {
                losses.push_back(make_ant_loss("tool_choice", "tool_choice", ir::LOSS_UNSUPPORTED_SEMANTIC,
                    "tool choice has no equivalent"));
            } else {
                json::Value tco = json::Value::object();
                tco.set("type", json::Value::string("tool"));
                if (tc.name.has_value()) tco.set("name", json::Value::string(*tc.name));
                tool_choice_val = std::move(tco);
            }
        }
        if (tc.disable_parallel.has_value()) {
            if (tc.mode == ir::TOOL_CHOICE_NONE) {
                losses.push_back(make_ant_loss("tool_choice", "disable_parallel_tool_use", ir::LOSS_UNSUPPORTED_SEMANTIC,
                    "Anthropic does not support disable_parallel_tool_use with tool_choice type none"));
            } else if (tool_choice_val.has_value()) {
                tool_choice_val->set("disable_parallel_tool_use", json::Value::boolean(*tc.disable_parallel));
            }
        }
    }
    if (retained_tool_names.empty()) {
        if (req.tool_choice.has_value() && req.tool_choice->disable_parallel.has_value()) {
            losses.push_back(make_ant_loss("tool_choice", "disable_parallel_tool_use", ir::LOSS_UNSUPPORTED_SEMANTIC,
                "Anthropic does not support disable_parallel_tool_use without tools"));
        }
    } else if (tool_choice_val.has_value()) {
        out.set("tool_choice", std::move(*tool_choice_val));
    }

    auto get_block_native = [](const ir::Block& block) -> const std::vector<ir::NativeAnnotation>* {
        return std::visit([](const auto& blk) -> const std::vector<ir::NativeAnnotation>* {
            if constexpr (requires { blk.native; }) {
                return &blk.native;
            } else {
                return nullptr;
            }
        }, block);
    };

    bool shorthand = req.system.empty() && req.messages.size() == 1 &&
                     req.messages[0].content.size() == 1 &&
                     std::holds_alternative<ir::TextBlock>(req.messages[0].content[0]) &&
                     std::get<ir::TextBlock>(req.messages[0].content[0]).native.empty() &&
                     !(std::get<ir::TextBlock>(req.messages[0].content[0]).citations.has_value());

    json::Value messages_arr = json::Value::array();
    auto emit_groups = [&](std::size_t position) -> Status {
        for (std::size_t gi = 0; gi < req.tool_change_groups.size(); ++gi) {
            const auto& group = req.tool_change_groups[gi];
            if (group.message_index != position) continue;
            bool valid = group.content_index == -1 && position > 0 && position <= req.messages.size() && req.messages[position - 1].role == "user" && (position == req.messages.size() || req.messages[position].role == "assistant");
            if (!valid || group.parts.empty()) {
                if (group.parts.empty()) losses.push_back(make_ant_loss("tool_change_groups[" + std::to_string(gi) + "]", "tools", ir::LOSS_UNSUPPORTED_SEMANTIC, "empty positional tool group cannot be represented on the target face"));
                for (std::size_t pi = 0; pi < group.parts.size(); ++pi) {
                    const bool text = group.parts[pi].type == "text";
                    losses.push_back(make_ant_loss("tool_change_groups[" + std::to_string(gi) + "].parts[" + std::to_string(pi) + "]", text ? "type" : "op", ir::LOSS_UNSUPPORTED_SEMANTIC, text ? "positional system text has no equivalent on the target face" : "positional tool availability change cannot be represented on the target face"));
                }
                continue;
            }
            json::Value content = json::Value::array();
            for (std::size_t pi = 0; pi < group.parts.size(); ++pi) {
                const auto& part = group.parts[pi];
                if (part.type == "tool_change" && part.change && part.change->tool && part.change->tool->type == "native" && part.change->tool->source != "anthropic") {
                    losses.push_back(make_ant_loss("tool_change_groups[" + std::to_string(gi) + "].parts[" + std::to_string(pi) + "]", "op", ir::LOSS_UNSUPPORTED_SEMANTIC, "positional tool availability change cannot be represented on the target face"));
                    continue;
                }
                if (part.type == "text") {
                    json::Value block = json::Value::object();
                    block.set("type", json::Value::string("text"));
                    block.set("text", json::Value::string(part.text));
                    if (auto cc = get_block_cache_control(part.native)) block.set("cache_control", std::move(*cc));
                    content.push_back(std::move(block));
                } else if (part.type == "tool_change" && part.change) {
                    OXA_ASSIGN_OR_RETURN(auto block, encode_tool_change(*part.change, "tool_change_groups[" + std::to_string(gi) + "].parts[" + std::to_string(pi) + "].change", losses));
                    content.push_back(std::move(block));
                } else return invalid_argument("anthropic: invalid tool change part");
            }
            if (content.as_array().empty()) continue;
            if (!group.extra.as_object().empty()) losses.push_back(make_ant_loss("tool_change_groups[" + std::to_string(gi) + "].extra", "extra", ir::LOSS_UNMAPPED_FIELD, "additional_tools item extensions have no equivalent on the target face"));
            if (group.id) losses.push_back(make_ant_loss("tool_change_groups[" + std::to_string(gi) + "].id", "id", ir::LOSS_UNMAPPED_FIELD, "additional_tools item id has no equivalent on the target face"));
            json::Value message = json::Value::object();
            message.set("role", json::Value::string("system"));
            message.set("content", std::move(content));
            messages_arr.push_back(std::move(message));
        }
        return ok_status();
    };
    for (std::size_t i = 0; i < req.messages.size(); ++i) {
        OXA_RETURN_IF_ERROR(emit_groups(i));
        const auto& m = req.messages[i];
        json::Value mw = json::Value::object();
        mw.set("role", json::Value::string(m.role));

        if (shorthand) {
            const auto& tb = std::get<ir::TextBlock>(m.content[0]);
            report_part_signature(losses, tb.signature, "messages[" + std::to_string(i) + "].content[0]");
            mw.set("content", json::Value::string(tb.text));
        } else {
            json::Value content_arr = json::Value::array();
            for (std::size_t bi = 0; bi < m.content.size(); ++bi) {
                const auto& b = m.content[bi];
                if (const auto* nats = get_block_native(b)) {
                    for (std::size_t ai = 0; ai < nats->size(); ++ai) {
                        const auto& ann = (*nats)[ai];
                        if (ann.source == ir::NATIVE_SOURCE_OPENAI && ann.kind == ir::NATIVE_KIND_PROMPT_CACHE_BREAKPOINT) {
                            auto parsed = json::parse(ann.value);
                            if (parsed.ok() && parsed->is_object()) {
                                const std::string path = "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].native[" + std::to_string(ai) + "]";
                                if (parsed->find("mode")) {
                                    losses.push_back(ir::Loss{path, "mode", std::string(ir::LOSS_UNMAPPED_FIELD), "prompt_cache_breakpoint.mode is not represented by cache_control"});
                                }
                                if (parsed->find("ttl")) {
                                    losses.push_back(ir::Loss{path, "ttl", std::string(ir::LOSS_UNMAPPED_FIELD), "prompt_cache_breakpoint.ttl has no equivalent cache_control ttl"});
                                }
                            }
                        }
                    }
                }
                if (const auto* compaction = std::get_if<ir::CompactionBlock>(&b)) {
                    if (i != 0 || bi != 0) return invalid_argument("anthropic: compaction must be first block of first message");
                    json::Value bw = compaction->extra;
                    bw.set("type", json::Value::string("compaction"));
                    if (compaction->content) bw.set("content", *compaction->content);
                    if (compaction->encrypted_content) bw.set("encrypted_content", json::Value::string(*compaction->encrypted_content));
                    if (compaction->signature) bw.set("signature", json::Value::string(*compaction->signature));
                    if (compaction->tool_changes) {
                        json::Value changes = json::Value::array();
                        for (std::size_t ci = 0; ci < compaction->tool_changes->size(); ++ci) {
                            OXA_ASSIGN_OR_RETURN(auto item, encode_tool_change((*compaction->tool_changes)[ci], "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].tool_changes[" + std::to_string(ci) + "]", losses));
                            changes.push_back(std::move(item));
                        }
                        bw.set("tool_changes", std::move(changes));
                    }
                    if (auto cc = get_block_cache_control(compaction->native)) bw.set("cache_control", std::move(*cc));
                    content_arr.push_back(std::move(bw));
                } else if (const auto* tb = std::get_if<ir::TextBlock>(&b)) {
                    report_part_signature(losses, tb->signature, "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]");
                    for (auto& loss : ir::phase_omissions(
                             "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].phase", tb->phase)) {
                        losses.push_back(std::move(loss));
                    }
                    json::Value bw = json::Value::object();
                    bw.set("type", json::Value::string("text"));
                    bw.set("text", json::Value::string(tb->text));
                    if (tb->citations.has_value()) {
                        OXA_ASSIGN_OR_RETURN(json::Value cites, encode_request_citations(*tb->citations, "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].citations", losses));
                        if (cites.is_array() && !cites.as_array().empty()) {
                            bw.set("citations", std::move(cites));
                        }
                    }
                    if (auto cc = get_block_cache_control(tb->native)) {
                        bw.set("cache_control", std::move(*cc));
                    }
                    content_arr.push_back(std::move(bw));
                } else if (std::holds_alternative<ir::WebSearchCallBlock>(b)) {
                    losses.push_back(make_ant_loss("messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC, "Responses web_search_call has no Anthropic equivalent"));
                } else if (std::holds_alternative<ir::EncryptedContentBlock>(b)) {
                    losses.push_back(make_ant_loss("messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC, std::string(ir::ENCRYPTED_CONTENT_LOSS_DETAIL)));
                } else if (const auto* rtb = std::get_if<ir::RedactedThinkingBlock>(&b)) {
                    json::Value bw = json::Value::object();
                    bw.set("type", json::Value::string("redacted_thinking"));
                    bw.set("data", json::Value::string(rtb->data));
                    if (auto cc = get_block_cache_control(rtb->native)) {
                        bw.set("cache_control", std::move(*cc));
                    }
                    content_arr.push_back(std::move(bw));
                } else if (const auto* thinking = std::get_if<ir::ThinkingBlock>(&b)) {
                    const std::string block_path =
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]";
                    std::optional<std::string> signature = thinking->signature;
                    bool rejected = false;
                    if (signature_gate.active) {
                        const auto resolved = signature_gate.resolve(
                            ir::request_signature_ref(static_cast<std::int64_t>(i),
                                                      static_cast<std::int64_t>(bi)),
                            b, block_path);
                        if (resolved.loss.has_value()) {
                            losses.push_back(*resolved.loss);
                            rejected = true;
                        }
                        signature = resolved.signature.empty()
                                        ? std::nullopt
                                        : std::optional<std::string>(resolved.signature);
                    }
                    json::Value bw = json::Value::object();
                    bw.set("type", json::Value::string("thinking"));
                    bw.set("thinking", json::Value::string(thinking->thinking));
                    if (signature.has_value() && !signature->empty()) {
                        bw.set("signature", json::Value::string(*signature));
                    } else if (!rejected) {
                        losses.push_back(make_ant_loss(
                            block_path, "signature", ir::LOSS_DEGRADED,
                            "unsigned thinking block; Anthropic may reject on replay"));
                    }
                    for (auto& loss : ir::thinking_kind_omissions(
                             "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].kind",
                             thinking->kind)) {
                        losses.push_back(std::move(loss));
                    }
                    if (auto cc = get_block_cache_control(thinking->native)) {
                        bw.set("cache_control", std::move(*cc));
                    }
                    content_arr.push_back(std::move(bw));
                } else if (const auto* img = std::get_if<ir::ImageBlock>(&b)) {
                    json::Value bw = json::Value::object();
                    bw.set("type", json::Value::string("image"));
                    json::Value src = json::Value::object();
                    if (img->data.has_value() && !img->data->empty()) {
                        src.set("type", json::Value::string("base64"));
                        src.set("media_type", json::Value::string(img->media_type.value_or("image/jpeg")));
                        src.set("data", json::Value::string(*img->data));
                    } else if (img->url.has_value()) {
                        src.set("type", json::Value::string("url"));
                        src.set("url", json::Value::string(*img->url));
                    }
                    bw.set("source", std::move(src));
                    if (auto cc = get_block_cache_control(img->native)) {
                        bw.set("cache_control", std::move(*cc));
                    }
                    content_arr.push_back(std::move(bw));
                } else if (std::holds_alternative<ir::AudioBlock>(b)) {
                    losses.push_back(make_ant_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "audio input has no representation on the target face"));
                } else if (const auto* doc = std::get_if<ir::DocumentBlock>(&b)) {
                    const std::string doc_path = "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]";
                    OXA_ASSIGN_OR_RETURN(auto encoded, encode_document_block(*doc, doc_path));
                    losses.insert(losses.end(), std::make_move_iterator(encoded.losses.begin()),
                                  std::make_move_iterator(encoded.losses.end()));
                    if (!encoded.kept) continue;
                    json::Value bw = std::move(encoded.block);
                    if (auto cc = get_block_cache_control(doc->native)) {
                        bw.set("cache_control", std::move(*cc));
                    }
                    content_arr.push_back(std::move(bw));
                } else if (const auto* tu = std::get_if<ir::ToolUseBlock>(&b)) {
                    report_part_signature(losses, tu->signature, "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]");
                    json::Value bw = json::Value::object();
                    bw.set("type", json::Value::string("tool_use"));
                    bw.set("id", json::Value::string(tu->id));
                    bw.set("name", json::Value::string(tu->name));
                    auto inp_res = json::parse(tu->input);
                    if (!inp_res.ok() || !inp_res->is_object()) {
                        return invalid_argument(
                            "anthropic: messages[" + std::to_string(i) + "].content[" +
                            std::to_string(bi) + "].input must be a JSON object");
                    }
                    // INV-1: preserve the raw object text verbatim.
                    bw.set("input", json::Value::raw(tu->input));
                    if (auto cc = get_block_cache_control(tu->native)) {
                        bw.set("cache_control", std::move(*cc));
                    }
                    content_arr.push_back(std::move(bw));
                } else if (const auto* ctu = std::get_if<ir::CustomToolUseBlock>(&b)) {
                    json::Value bw = json::Value::object();
                    bw.set("type", json::Value::string("tool_use"));
                    bw.set("id", json::Value::string(ctu->id));
                    bw.set("name", json::Value::string(ctu->name));
                    json::Value inp = json::Value::object();
                    inp.set("input", json::Value::string(ctu->input));
                    bw.set("input", std::move(inp));
                    if (auto cc = get_block_cache_control(ctu->native)) {
                        bw.set("cache_control", std::move(*cc));
                    }
                    content_arr.push_back(std::move(bw));
                } else if (const auto* ctr = std::get_if<ir::CustomToolResultBlock>(&b)) {
                    json::Value bw = json::Value::object();
                    bw.set("type", json::Value::string("tool_result"));
                    bw.set("tool_use_id", json::Value::string(ctr->tool_use_id));
                    if (const auto* str = std::get_if<std::string>(&ctr->output)) {
                        bw.set("content", json::Value::string(*str));
                    } else if (const auto* vec = std::get_if<std::vector<ir::BlockHolder>>(&ctr->output)) {
                        json::Value c_arr = json::Value::array();
                        for (std::size_t ci = 0; ci < vec->size(); ++ci) {
                            const auto& inner = (*vec)[ci].block;
                            if (const auto* itb = std::get_if<ir::TextBlock>(&inner)) {
                                report_part_signature(losses, itb->signature, "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].output[" + std::to_string(ci) + "]");
                                for (auto& loss : ir::phase_omissions(
                                         "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) +
                                             "].output[" + std::to_string(ci) + "].phase", itb->phase)) {
                                    losses.push_back(std::move(loss));
                                }
                                json::Value ib = json::Value::object();
                                ib.set("type", json::Value::string("text"));
                                ib.set("text", json::Value::string(itb->text));
                                if (auto cc = get_block_cache_control(itb->native)) {
                                    ib.set("cache_control", std::move(*cc));
                                }
                                c_arr.push_back(std::move(ib));
                            } else if (const auto* img = std::get_if<ir::ImageBlock>(&inner)) {
                                json::Value ib = json::Value::object();
                                ib.set("type", json::Value::string("image"));
                                json::Value src = json::Value::object();
                                if (img->data.has_value() && !img->data->empty()) {
                                    src.set("type", json::Value::string("base64"));
                                    src.set("media_type", json::Value::string(img->media_type.value_or("image/jpeg")));
                                    src.set("data", json::Value::string(*img->data));
                                } else if (img->url.has_value()) {
                                    src.set("type", json::Value::string("url"));
                                    src.set("url", json::Value::string(*img->url));
                                }
                                ib.set("source", std::move(src));
                                if (auto cc = get_block_cache_control(img->native)) {
                                    ib.set("cache_control", std::move(*cc));
                                }
                                c_arr.push_back(std::move(ib));
                            } else if (std::holds_alternative<ir::AudioBlock>(inner)) {
                                losses.push_back(make_ant_loss(
                                    "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].output[" + std::to_string(ci) + "]",
                                    "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                    "audio input has no representation on the target face"));
                            } else {
                                losses.push_back(make_ant_loss("messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].output[" + std::to_string(ci) + "]",
                                    "type", ir::LOSS_UNSUPPORTED_SEMANTIC, "this IR block cannot be rendered in an Anthropic tool result"));
                            }
                        }
                        bw.set("content", std::move(c_arr));
                    }
                    if (!ctr->status.empty()) {
                        bw.set("status", json::Value::string(ctr->status));
                    }
                    if (auto cc = get_block_cache_control(ctr->native)) {
                        bw.set("cache_control", std::move(*cc));
                    }
                    content_arr.push_back(std::move(bw));
                } else if (std::holds_alternative<ir::ApplyPatchToolUseBlock>(b) || std::holds_alternative<ir::ApplyPatchToolResultBlock>(b)) {
                    losses.push_back(make_ant_loss("messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC, "apply_patch tools have no equivalent in Anthropic Messages"));
                } else if (const auto* tr = std::get_if<ir::ToolResultBlock>(&b)) {
                    json::Value bw = json::Value::object();
                    bw.set("type", json::Value::string("tool_result"));
                    bw.set("tool_use_id", json::Value::string(tr->tool_use_id));
                    if (!tr->status.empty()) {
                        bw.set("status", json::Value::string(tr->status));
                    } else if (tr->is_error) {
                        bw.set("is_error", json::Value::boolean(true));
                    }
                    json::Value inner_arr = json::Value::array();
                    for (std::size_t ci = 0; ci < tr->content.size(); ++ci) {
                        const auto& inner = tr->content[ci];
                        if (std::holds_alternative<ir::RedactedThinkingBlock>(inner.block)) {
                            return invalid_argument("anthropic: messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].content[" + std::to_string(ci) + "]: redacted_thinking is not permitted in tool_result");
                        }
                        if (std::holds_alternative<ir::EncryptedContentBlock>(inner.block)) {
                            return invalid_argument("anthropic: messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].content[" + std::to_string(ci) + "]: encrypted_content is not permitted in tool_result");
                        }
                        if (const auto* itb = std::get_if<ir::TextBlock>(&inner.block)) {
                            report_part_signature(losses, itb->signature, "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].content[" + std::to_string(ci) + "]");
                            for (auto& loss : ir::phase_omissions(
                                     "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) +
                                         "].content[" + std::to_string(ci) + "].phase", itb->phase)) {
                                losses.push_back(std::move(loss));
                            }
                            if (itb->citations.has_value() && !itb->citations->empty()) {
                                return invalid_argument("anthropic: messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].content[" + std::to_string(ci) + "].citations: citations are not permitted in tool_result");
                            }
                            json::Value ibw = json::Value::object();
                            ibw.set("type", json::Value::string("text"));
                            ibw.set("text", json::Value::string(itb->text));
                            if (auto cc = get_block_cache_control(itb->native)) {
                                ibw.set("cache_control", std::move(*cc));
                            }
                            inner_arr.push_back(std::move(ibw));
                        } else if (const auto* img = std::get_if<ir::ImageBlock>(&inner.block)) {
                            json::Value ibw = json::Value::object();
                            ibw.set("type", json::Value::string("image"));
                            json::Value src = json::Value::object();
                            if (img->data.has_value() && !img->data->empty()) {
                                src.set("type", json::Value::string("base64"));
                                src.set("media_type", json::Value::string(img->media_type.value_or("image/jpeg")));
                                src.set("data", json::Value::string(*img->data));
                            } else if (img->url.has_value()) {
                                src.set("type", json::Value::string("url"));
                                src.set("url", json::Value::string(*img->url));
                            }
                            ibw.set("source", std::move(src));
                            if (auto cc = get_block_cache_control(img->native)) {
                                ibw.set("cache_control", std::move(*cc));
                            }
                            inner_arr.push_back(std::move(ibw));
                        } else if (std::holds_alternative<ir::AudioBlock>(inner.block)) {
                            losses.push_back(make_ant_loss(
                                "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].content[" + std::to_string(ci) + "]",
                                "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                                "audio input has no representation on the target face"));
                        } else if (const auto* doc = std::get_if<ir::DocumentBlock>(&inner.block)) {
                            const std::string doc_path = "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].content[" + std::to_string(ci) + "]";
                            OXA_ASSIGN_OR_RETURN(auto encoded, encode_document_block(*doc, doc_path));
                            losses.insert(losses.end(), std::make_move_iterator(encoded.losses.begin()),
                                          std::make_move_iterator(encoded.losses.end()));
                            if (!encoded.kept) continue;
                            json::Value ibw = std::move(encoded.block);
                            if (auto cc = get_block_cache_control(doc->native)) {
                                ibw.set("cache_control", std::move(*cc));
                            }
                            inner_arr.push_back(std::move(ibw));
                        } else if (const auto* tr_ref = std::get_if<ir::ToolReferenceBlock>(&inner.block)) {
                            if (tr_ref->tool_name.empty()) {
                                return invalid_argument("anthropic: messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].content[" + std::to_string(ci) + "].tool_name is required");
                            }
                            json::Value ibw = json::Value::object();
                            ibw.set("type", json::Value::string("tool_reference"));
                            ibw.set("tool_name", json::Value::string(tr_ref->tool_name));
                            if (auto cc = get_block_cache_control(tr_ref->native)) {
                                ibw.set("cache_control", std::move(*cc));
                            }
                            inner_arr.push_back(std::move(ibw));
                        }
                    }
                    bw.set("content", std::move(inner_arr));
                    if (auto cc = get_block_cache_control(tr->native)) {
                        bw.set("cache_control", std::move(*cc));
                    }
                    content_arr.push_back(std::move(bw));
                } else if (const auto* tr_ref = std::get_if<ir::ToolReferenceBlock>(&b)) {
                    if (tr_ref->tool_name.empty()) {
                        return invalid_argument("anthropic: messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].tool_name is required");
                    }
                    json::Value bw = json::Value::object();
                    bw.set("type", json::Value::string("tool_reference"));
                    bw.set("tool_name", json::Value::string(tr_ref->tool_name));
                    if (auto cc = get_block_cache_control(tr_ref->native)) {
                        bw.set("cache_control", std::move(*cc));
                    }
                    content_arr.push_back(std::move(bw));
                } else if (const auto* st = std::get_if<ir::ServerToolUseBlock>(&b)) {
                    if (st->id.empty()) return invalid_argument("anthropic: messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].id is required");
                    if (st->name != "web_search") return invalid_argument("anthropic: messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].name must be \"web_search\"");
                    auto input = json::parse(ir::ir_text_value(st->input));
                    if (!input.ok()) return invalid_argument("anthropic: messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].input must be valid JSON");
                    json::Value sw = json::Value::object();
                    sw.set("type", json::Value::string(std::string(BLOCK_TYPE_SERVER_TOOL_USE)));
                    sw.set("id", json::Value::string(st->id));
                    sw.set("name", json::Value::string("web_search"));
                    sw.set("input", std::move(*input));
                    if (st->caller.has_value()) {
                        auto caller = json::parse(ir::ir_text_value(*st->caller));
                        if (!caller.ok()) return invalid_argument("anthropic: messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].caller must be valid JSON");
                        sw.set("caller", std::move(*caller));
                    }
                    if (auto cc = get_block_cache_control(st->native)) {
                        sw.set("cache_control", std::move(*cc));
                    }
                    content_arr.push_back(std::move(sw));
                } else if (const auto* wr = std::get_if<ir::WebSearchToolResultBlock>(&b)) {
                    if (wr->tool_use_id.empty()) return invalid_argument("anthropic: messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].tool_use_id is required");
                    auto content = json::parse(ir::ir_text_value(wr->content));
                    if (!content.ok()) return invalid_argument("anthropic: messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].content must be valid JSON");
                    json::Value ww = json::Value::object();
                    ww.set("type", json::Value::string(std::string(BLOCK_TYPE_WEB_SEARCH_TOOL_RESULT)));
                    ww.set("tool_use_id", json::Value::string(wr->tool_use_id));
                    ww.set("content", std::move(*content));
                    if (wr->caller.has_value()) {
                        auto caller = json::parse(ir::ir_text_value(*wr->caller));
                        if (!caller.ok()) return invalid_argument("anthropic: messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "].caller must be valid JSON");
                        ww.set("caller", std::move(*caller));
                    }
                    if (auto cc = get_block_cache_control(wr->native)) {
                        ww.set("cache_control", std::move(*cc));
                    }
                    content_arr.push_back(std::move(ww));
                } else if (std::holds_alternative<ir::RefusalBlock>(b)) {
                    losses.push_back(make_ant_loss(
                        "messages[" + std::to_string(i) + "].content[" + std::to_string(bi) + "]",
                        "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                        "Anthropic does not support refusal content blocks in request history"));
                }
            }
            if (content_arr.as_array().empty()) {
                json::Value empty_text = json::Value::object();
                empty_text.set("type", json::Value::string("text"));
                empty_text.set("text", json::Value::string(""));
                content_arr.push_back(std::move(empty_text));
            }
            mw.set("content", std::move(content_arr));
        }
        messages_arr.push_back(std::move(mw));
    }
    OXA_RETURN_IF_ERROR(emit_groups(req.messages.size()));
    out.set("messages", std::move(messages_arr));

    std::int64_t max_tokens = 4096;
    if (req.params.has_value() && req.params->max_tokens.has_value()) {
        max_tokens = *req.params->max_tokens;
    } else {
        losses.push_back(make_ant_loss(
            "params", "max_tokens", ir::LOSS_DEGRADED,
            "Anthropic Messages requires max_tokens; defaulting to 4096"));
    }
    out.set("max_tokens", json::Value::integer(max_tokens));

    if (req.params.has_value()) {
        const auto& p = *req.params;
        if (p.temperature.has_value()) out.set("temperature", json::Value::real(*p.temperature));
        if (p.top_p.has_value()) out.set("top_p", json::Value::real(*p.top_p));
        if (p.stop_sequences.has_value() && !p.stop_sequences->empty()) {
            json::Value stops = json::Value::array();
            for (const auto& s : *p.stop_sequences) stops.push_back(json::Value::string(s));
            out.set("stop_sequences", std::move(stops));
        }
    }

    OXA_RETURN_IF_ERROR(encode_request_native(req, out, losses));
    if (req.params.has_value() && req.params->verbosity.has_value()) {
        losses.push_back(make_ant_loss("params.verbosity", "verbosity", ir::LOSS_UNMAPPED_FIELD, ""));
    }
    if (req.params.has_value() && req.params->logprobs.has_value()) {
        losses.push_back(make_ant_loss("params.logprobs", "logprobs", ir::LOSS_UNMAPPED_FIELD,
            "Anthropic Messages has no log-probability sampling parameter"));
    }
    if (req.params.has_value() && req.params->top_logprobs.has_value()) {
        losses.push_back(make_ant_loss("params.top_logprobs", "top_logprobs", ir::LOSS_UNMAPPED_FIELD,
            "Anthropic Messages has no log-probability sampling parameter"));
    }
    if (req.params && req.params->response_format) {
        const auto& rf = *req.params->response_format;
        if (rf.type == "json_schema") {
            if (!rf.schema || !rf.schema->is_object()) return invalid_argument("anthropic: response format schema must be an object");
            json::Value config = out.find("output_config") ? *out.find("output_config") : json::Value::object();
            json::Value format = json::Value::object();
            format.set("type", json::Value::string("json_schema"));
            format.set("schema", *rf.schema);
            config.set("format", std::move(format));
            out.set("output_config", std::move(config));
            if (!rf.name.empty()) losses.push_back(make_ant_loss("params.response_format.name", "name", ir::LOSS_UNMAPPED_FIELD, ""));
            if (rf.description && !rf.description->empty()) losses.push_back(make_ant_loss("params.response_format.description", "description", ir::LOSS_UNMAPPED_FIELD, ""));
            if (rf.strict) losses.push_back(make_ant_loss("params.response_format.strict", "strict", ir::LOSS_UNMAPPED_FIELD, ""));
        } else {
            losses.push_back(make_ant_loss("params.response_format", "response_format", ir::LOSS_UNMAPPED_FIELD, ""));
        }
    }

    return Conversion<json::Value>{std::move(out), std::move(losses)};
}

StatusOr<Conversion<json::Value>> encode_request(const ir::Request& req,
                                                 const Options& opts) {
    return encode_request_with_gate(req, opts, nullptr);
}

StatusOr<ir::StrictWire> encode_request_strict_schema(const ir::Request& req, const Options& opts,
                                                     std::string_view) {
    OXA_RETURN_IF_ERROR(validate_face_request(req));
    OXA_ASSIGN_OR_RETURN(auto signature_gate,
                         ir::request_signature_gate(req, ir::SIGNATURE_ORIGIN_ANTHROPIC,
                                                    "anthropic", opts.signatures));
    ir::StrictOptions strict;
    strict.host_schema = opts.host_schema_validation
                              ? std::string(oxa::ir::kSchemaHostAnthropic)
                              : std::string();
    OXA_ASSIGN_OR_RETURN(auto plan, ir::plan_strict_request(req, ir::kSchemaTargetJsonSchema, strict));
    if (!plan.request) {
        auto probe = encode_request_with_gate(req, opts, &signature_gate);
        if (!probe.ok()) return probe.status();
        return ir::StrictWire{std::nullopt, std::move(plan.losses)};
    }
    OXA_ASSIGN_OR_RETURN(auto encoded,
                         encode_request_with_gate(*plan.request, opts, &signature_gate));
    return ir::StrictWire{std::move(encoded.value), std::move(encoded.losses)};
}

StatusOr<Conversion<std::string>> encode_request_json(const ir::Request& req, const Options& opts) {
    OXA_ASSIGN_OR_RETURN(auto encoded, encode_request(req, opts));
    // Only alter the temporary JSON text representation. The object-returning
    // encoder continues to expose ordinary objects to in-process consumers.
    if (req.tools) {
        auto* tools = encoded.value.find("tools");
        std::size_t emitted = 0;
        for (const auto& tool : *req.tools) {
            if (tool.type == ir::TOOL_TYPE_APPLY_PATCH ||
                (tool.type == "native" && tool.source.value_or("") != ir::NATIVE_SOURCE_ANTHROPIC)) continue;
            if (!tools || !tools->is_array() || emitted >= tools->as_array().size()) break;
            auto& target = tools->as_array()[emitted++];
            if ((tool.type.empty() || tool.type == "function") && tool.input_schema.is_object()) {
                if (auto* schema = target.find("input_schema")) {
                    auto preserved = json::preserve_source(tool.input_schema);
                    *schema = preserved.ok() && preserved->is_raw()
                                  ? std::move(*preserved)
                                  : json::detail::preserve_schema_numbers(tool.input_schema);
                }
            }
        }
    }
    if (req.params && req.params->response_format && req.params->response_format->type == "json_schema" && req.params->response_format->schema) {
        OXA_ASSIGN_OR_RETURN(json::Value schema, json::preserve_source(*req.params->response_format->schema));
        auto* config = encoded.value.find("output_config");
        auto* format = config ? config->find("format") : nullptr;
        auto* target = format ? format->find("schema") : nullptr;
        if (!target) return invalid_argument("anthropic: response schema missing from encoded request");
        *target = std::move(schema);
    }
    return Conversion<std::string>{json::serialize(encoded.value), std::move(encoded.losses)};
}

static StatusOr<Conversion<ir::Response>> decode_response_unchecked(const json::Value& wire,
                                                  const Options& opts) {
    if (!wire.is_object()) return invalid_argument("anthropic: response must be an object");
    std::vector<ir::Loss> losses;

    ir::Response resp;
    if (const auto* id_val = wire.find("id"); id_val && id_val->is_string()) resp.id = id_val->as_string();
    if (const auto* m_val = wire.find("model"); m_val && m_val->is_string()) {
        resp.model = opts.model_map.map(m_val->as_string());
    }

    OXA_ASSIGN_OR_RETURN(auto c_res, decode_content_blocks(wire.find("content"), "content", true));
    losses.insert(losses.end(), c_res.second.begin(), c_res.second.end());
    resp.content = std::move(c_res.first);

    std::string sr;
    if (const auto* sr_val = wire.find("stop_reason"); sr_val && sr_val->is_string()) {
        sr = sr_val->as_string();
    }
    auto [stop_reason, sr_loss] = decode_stop_reason(sr);
    resp.stop_reason = std::move(stop_reason);
    if (sr_loss.has_value()) losses.push_back(std::move(*sr_loss));

    if (const auto* sd = wire.find("stop_details"); sd != nullptr && !sd->is_null()) {
        if (!sd->is_object()) return invalid_argument("anthropic: stop_details must be an object");
        if (const auto* res = sd->find("resumption"); res != nullptr) {
            OXA_ASSIGN_OR_RETURN(resp.resumption, parse_response_resumption(
                *res, "stop_details.resumption.type", losses));
        }
        if (resp.stop_reason == ir::STOP_REFUSAL) {
            const auto* tv = sd->find("type");
            if (tv && tv->is_string() && tv->as_string() == "refusal") {
                std::string expl;
                std::optional<std::string> cat;
                if (const auto* ev = sd->find("explanation"); ev && ev->is_string() && !ev->as_string().empty()) expl = ev->as_string();
                if (const auto* cv = sd->find("category"); cv && cv->is_string() && !cv->as_string().empty()) cat = cv->as_string();
                if (!expl.empty() || cat.has_value()) {
                    resp.content.push_back(ir::RefusalBlock{std::move(expl), std::move(cat)});
                }
            }
        }
    }
    if (wire.find("incomplete_content") != nullptr) {
        losses.push_back(make_ant_loss(
            "incomplete_content", "incomplete_content", ir::LOSS_UNMAPPED_FIELD,
            std::string(ir::INCOMPLETE_CONTENT_LOSS_DETAIL)));
    }

    if (const auto* seq = wire.find("stop_sequence"); seq && seq->is_string() && !seq->as_string().empty()) {
        resp.stop_sequence = seq->as_string();
    }

    if (const auto* u = wire.find("usage"); u && u->is_object()) {
        if (const auto* in = u->find("input_tokens"); in && in->is_int()) resp.usage.input_tokens = in->as_int();
        if (const auto* out = u->find("output_tokens"); out && out->is_int()) resp.usage.output_tokens = out->as_int();
        if (const auto* cache = u->find("cache_read_input_tokens"); cache && cache->is_int()) {
            resp.usage.cache_read_input_tokens = cache->as_int();
        }
        if (const auto* cache = u->find("cache_creation_input_tokens"); cache && cache->is_int()) {
            resp.usage.cache_creation_input_tokens = cache->as_int();
        }
    }

    return Conversion<ir::Response>{std::move(resp), std::move(losses)};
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
    auto bindings = ir::response_signature_bindings(conversion.value,
                                                    ir::SIGNATURE_ORIGIN_ANTHROPIC);
    return ir::SignatureConversion<ir::Response>{std::move(conversion.value), std::move(bindings),
                                                 std::move(conversion.losses)};
}

StatusOr<ir::SignatureConversion<ir::Response>> decode_response_with_signature_bindings(
    std::string_view wire_json, const Options& opts) {
    OXA_ASSIGN_OR_RETURN(json::Value v, json::parse(wire_json));
    return decode_response_with_signature_bindings(v, opts);
}

StatusOr<Conversion<json::Value>> encode_response(const ir::Response& resp,
                                                  const Options& opts) {
    OXA_RETURN_IF_ERROR(ir::validate_usage(resp.usage));
    std::vector<ir::Loss> losses;
    json::Value out = json::Value::object();
    out.set("id", json::Value::string(resp.id));
    out.set("type", json::Value::string("message"));
    out.set("role", json::Value::string("assistant"));
    out.set("model", json::Value::string(opts.model_map.map(resp.model)));

    json::Value content_arr = json::Value::array();
    bool retained_tool_use = false;
    for (std::size_t i = 0; i < resp.content.size(); ++i) {
        const auto& b = resp.content[i];
        OXA_RETURN_IF_ERROR(ir::validate_block_standard_fields(b, "content[" + std::to_string(i) + "]"));
        if (const auto* tb = std::get_if<ir::TextBlock>(&b)) {
            report_part_signature(losses, tb->signature, "content[" + std::to_string(i) + "]");
            for (auto& loss : ir::phase_omissions("content[" + std::to_string(i) + "].phase", tb->phase)) {
                losses.push_back(std::move(loss));
            }
            json::Value bw = json::Value::object();
            bw.set("type", json::Value::string("text"));
            bw.set("text", json::Value::string(tb->text));
            if (tb->citations.has_value() && !tb->citations->empty()) {
                OXA_ASSIGN_OR_RETURN(json::Value cites, encode_response_citations(*tb->citations, "content[" + std::to_string(i) + "].citations", losses));
                if (!cites.as_array().empty()) {
                    bw.set("citations", std::move(cites));
                }
            }
            content_arr.push_back(std::move(bw));
        } else if (std::holds_alternative<ir::EncryptedContentBlock>(b)) {
            losses.push_back(make_ant_loss("content[" + std::to_string(i) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC, std::string(ir::ENCRYPTED_CONTENT_LOSS_DETAIL)));
        } else if (const auto* rtb = std::get_if<ir::RedactedThinkingBlock>(&b)) {
            json::Value bw = json::Value::object();
            bw.set("type", json::Value::string("redacted_thinking"));
            bw.set("data", json::Value::string(rtb->data));
            content_arr.push_back(std::move(bw));
        } else if (const auto* thinking = std::get_if<ir::ThinkingBlock>(&b)) {
            json::Value bw = json::Value::object();
            bw.set("type", json::Value::string("thinking"));
            bw.set("thinking", json::Value::string(thinking->thinking));
            if (thinking->signature.has_value() && !thinking->signature->empty()) {
                bw.set("signature", json::Value::string(*thinking->signature));
            } else {
                losses.push_back(make_ant_loss(
                    "content[" + std::to_string(i) + "]", "signature", ir::LOSS_DEGRADED,
                    "unsigned thinking block; Anthropic may reject on replay"));
            }
            for (auto& loss : ir::thinking_kind_omissions("content[" + std::to_string(i) + "].kind", thinking->kind)) {
                losses.push_back(std::move(loss));
            }
            content_arr.push_back(std::move(bw));
        } else if (const auto* tu = std::get_if<ir::ToolUseBlock>(&b)) {
            report_part_signature(losses, tu->signature, "content[" + std::to_string(i) + "]");
            json::Value bw = json::Value::object();
            bw.set("type", json::Value::string("tool_use"));
            bw.set("id", json::Value::string(tu->id));
            bw.set("name", json::Value::string(tu->name));
            auto inp_res = json::parse(tu->input);
            if (!inp_res.ok() || !inp_res->is_object()) {
                return invalid_argument(
                    "anthropic: content[" + std::to_string(i) +
                    "].input must be a JSON object");
            }
            // INV-1: preserve the raw object text verbatim.
            bw.set("input", json::Value::raw(tu->input));
            content_arr.push_back(std::move(bw));
            retained_tool_use = true;
        } else if (const auto* ctu = std::get_if<ir::CustomToolUseBlock>(&b)) {
            json::Value bw = json::Value::object();
            bw.set("type", json::Value::string("tool_use"));
            bw.set("id", json::Value::string(ctu->id));
            bw.set("name", json::Value::string(ctu->name));
            json::Value inp = json::Value::object();
            inp.set("input", json::Value::string(ctu->input));
            bw.set("input", std::move(inp));
            content_arr.push_back(std::move(bw));
            retained_tool_use = true;
        } else if (std::holds_alternative<ir::WebSearchCallBlock>(b)) {
            losses.push_back(make_ant_loss("content[" + std::to_string(i) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC, "Responses web_search_call has no Anthropic equivalent"));
        } else if (const auto* st = std::get_if<ir::ServerToolUseBlock>(&b)) {
            if (st->id.empty()) return invalid_argument("anthropic: content[" + std::to_string(i) + "].id is required");
            if (st->name != "web_search") return invalid_argument("anthropic: content[" + std::to_string(i) + "].name must be \"web_search\"");
            auto input = json::parse(ir::ir_text_value(st->input));
            if (!input.ok()) return invalid_argument("anthropic: content[" + std::to_string(i) + "].input must be valid JSON");
            json::Value sw = json::Value::object();
            sw.set("type", json::Value::string(std::string(BLOCK_TYPE_SERVER_TOOL_USE)));
            sw.set("id", json::Value::string(st->id));
            sw.set("name", json::Value::string("web_search"));
            sw.set("input", std::move(*input));
            if (st->caller.has_value()) {
                auto caller = json::parse(ir::ir_text_value(*st->caller));
                if (!caller.ok()) return invalid_argument("anthropic: content[" + std::to_string(i) + "].caller must be valid JSON");
                sw.set("caller", std::move(*caller));
            }
            content_arr.push_back(std::move(sw));
        } else if (const auto* wr = std::get_if<ir::WebSearchToolResultBlock>(&b)) {
            if (wr->tool_use_id.empty()) return invalid_argument("anthropic: content[" + std::to_string(i) + "].tool_use_id is required");
            auto content = json::parse(ir::ir_text_value(wr->content));
            if (!content.ok()) return invalid_argument("anthropic: content[" + std::to_string(i) + "].content must be valid JSON");
            json::Value ww = json::Value::object();
            ww.set("type", json::Value::string(std::string(BLOCK_TYPE_WEB_SEARCH_TOOL_RESULT)));
            ww.set("tool_use_id", json::Value::string(wr->tool_use_id));
            ww.set("content", std::move(*content));
            if (wr->caller.has_value()) {
                auto caller = json::parse(ir::ir_text_value(*wr->caller));
                if (!caller.ok()) return invalid_argument("anthropic: content[" + std::to_string(i) + "].caller must be valid JSON");
                ww.set("caller", std::move(*caller));
            }
            content_arr.push_back(std::move(ww));
        } else if (std::holds_alternative<ir::CompactionItemBlock>(b)) {
            losses.push_back(make_ant_loss("content[" + std::to_string(i) + "]", "type", ir::LOSS_UNSUPPORTED_SEMANTIC, std::string(ir::COMPACTION_ITEM_LOSS_DETAIL)));
        } else if (std::holds_alternative<ir::ApplyPatchToolUseBlock>(b) || std::holds_alternative<ir::ApplyPatchToolResultBlock>(b)) {
            losses.push_back(make_ant_loss("content[" + std::to_string(i) + "]", "type",
                ir::LOSS_UNSUPPORTED_SEMANTIC, "apply_patch tools have no equivalent in Anthropic Messages"));
        } else if (std::holds_alternative<ir::AudioBlock>(b)) {
            losses.push_back(make_ant_loss("content[" + std::to_string(i) + "]", "type",
                ir::LOSS_UNSUPPORTED_SEMANTIC,
                "audio input has no representation on the target face"));
        } else if (std::holds_alternative<ir::DocumentBlock>(b)) {
            losses.push_back(make_ant_loss("content[" + std::to_string(i) + "]", "type",
                ir::LOSS_UNSUPPORTED_SEMANTIC,
                "Anthropic block type \"document\" has no IR equivalent"));
        } else if (const auto* refusal = std::get_if<ir::RefusalBlock>(&b)) {
            // omitted from content array per N-AN-20; the phase has no carrier
            for (auto& loss : ir::phase_omissions("content[" + std::to_string(i) + "].phase", refusal->phase)) {
                losses.push_back(std::move(loss));
            }
        }
    }
    out.set("content", std::move(content_arr));

    for (auto& loss : ir::cache_write_usage_omissions(resp.usage)) {
        losses.push_back(std::move(loss));
    }
    const ir::RefusalBlock* refusal_block = nullptr;
    for (std::size_t i = 0; i < resp.content.size(); ++i) {
        if (const auto* r = std::get_if<ir::RefusalBlock>(&resp.content[i])) {
            if (refusal_block == nullptr) {
                refusal_block = r;
            } else {
                losses.push_back(make_ant_loss(
                    "content[" + std::to_string(i) + "]", "refusal", ir::LOSS_UNSUPPORTED_SEMANTIC,
                    "Anthropic stop_details supports only a single refusal; subsequent refusal block dropped"));
            }
        }
    }

    std::string effective_reason = resp.stop_reason;
    if (refusal_block != nullptr) {
        effective_reason = std::string(ir::STOP_REFUSAL);
    } else if (effective_reason == ir::STOP_TOOL_USE && !retained_tool_use) {
        effective_reason = std::string(ir::STOP_END_TURN);
        losses.push_back(make_ant_loss("stop_reason", "stop_reason", ir::LOSS_DEGRADED,
            "tool_use was downgraded to end_turn because no supported tool call remains"));
    }
    OXA_ASSIGN_OR_RETURN(std::string ant_sr, encode_stop_reason(effective_reason));
    out.set("stop_reason", json::Value::string(ant_sr));
    if (effective_reason == ir::STOP_REFUSAL) {
        json::Value sd = json::Value::object();
        sd.set("type", json::Value::string("refusal"));
        if (refusal_block && refusal_block->category.has_value()) {
            sd.set("category", json::Value::string(*refusal_block->category));
        } else {
            sd.set("category", json::Value::null());
        }
        if (refusal_block && !refusal_block->refusal.empty()) {
            sd.set("explanation", json::Value::string(refusal_block->refusal));
        } else {
            sd.set("explanation", json::Value::null());
        }
        out.set("stop_details", std::move(sd));
    }
    if (resp.resumption.has_value()) {
        OXA_RETURN_IF_ERROR(validate_ir_resumption(*resp.resumption));
        json::Value* sd = out.find("stop_details");
        if (sd == nullptr) {
            json::Value made = json::Value::object();
            made.set("type", json::Value::string(ant_sr));
            made.set("category", json::Value::null());
            made.set("explanation", json::Value::null());
            out.set("stop_details", std::move(made));
            sd = out.find("stop_details");
        }
        sd->set("resumption", wire_resumption(*resp.resumption));
    }
    if (resp.stop_sequence.has_value() && !resp.stop_sequence->empty()) {
        out.set("stop_sequence", json::Value::string(*resp.stop_sequence));
    }

    json::Value usage = json::Value::object();
    usage.set("input_tokens", json::Value::integer(resp.usage.input_tokens));
    usage.set("output_tokens", json::Value::integer(resp.usage.output_tokens));
    if (resp.usage.cache_read_input_tokens.has_value()) {
        usage.set("cache_read_input_tokens", json::Value::integer(*resp.usage.cache_read_input_tokens));
    }
    if (resp.usage.cache_creation_input_tokens.has_value()) {
        usage.set("cache_creation_input_tokens", json::Value::integer(*resp.usage.cache_creation_input_tokens));
    }
    out.set("usage", std::move(usage));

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
            return invalid_argument(
                "anthropic: requires_action terminal has no tool call block");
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
    if (opts_.signatures.bindings.has_value()) {
        collector_.emplace(std::string(ir::SIGNATURE_ORIGIN_ANTHROPIC));
    }
}

std::vector<ir::SignatureBinding> StreamDecoder::signature_bindings() const {
    if (!collector_.has_value()) return {};
    return collector_->bindings();
}

StatusOr<std::vector<ir::Event>> StreamDecoder::feed(const json::Value& event) {
    const auto before = losses_.size();
    auto result = feed_unchecked(event);
    if (!result.ok()) return result;
    std::vector<ir::Loss> produced(losses_.begin() + before, losses_.end());
    produced = detail::audit_wire(event, "event", wire_profile(), std::move(produced));
    losses_.resize(before);
    losses_.insert(losses_.end(), produced.begin(), produced.end());
    if (collector_.has_value()) collector_->observe(*result);
    return result;
}

StatusOr<std::vector<ir::Event>> StreamDecoder::feed(std::string_view wire_json) {
    OXA_ASSIGN_OR_RETURN(json::Value event, json::parse(wire_json));
    return feed(event);
}

StatusOr<std::vector<ir::Event>> StreamDecoder::feed_unchecked(const json::Value& chunk) {
    if (flushed_) return invalid_argument("anthropic: event fed after stream flush");
    if (stopped_) return invalid_argument("anthropic: event fed after message_stop");
    if (!chunk.is_object()) return invalid_argument("anthropic: event must be an object");
    const auto* t = chunk.find("type");
    std::string type = t && t->is_string() ? t->as_string() : "";

    std::vector<ir::Event> events;

    if (type == "message_start") {
        if (started_) return invalid_argument("anthropic: duplicate message_start");
        const auto* msg = chunk.find("message");
        if (!msg || !msg->is_object()) return invalid_argument("anthropic: message_start without message");
        started_ = true;
        if (const auto* idv = msg->find("id"); idv && idv->is_string()) id_ = idv->as_string();
        if (const auto* mv = msg->find("model"); mv && mv->is_string()) model_ = opts_.model_map.map(mv->as_string());
        if (const auto* uv = msg->find("usage"); uv && uv->is_object()) {
            if (const auto* it = uv->find("input_tokens"); it && it->is_int()) usage_.input_tokens = it->as_int();
            if (const auto* ot = uv->find("output_tokens"); ot && ot->is_int()) usage_.output_tokens = ot->as_int();
            if (const auto* cache = uv->find("cache_read_input_tokens"); cache && cache->is_int()) {
                usage_.cache_read_input_tokens = cache->as_int();
            }
            if (const auto* cache = uv->find("cache_creation_input_tokens"); cache && cache->is_int()) {
                usage_.cache_creation_input_tokens = cache->as_int();
            }
        }
        events.push_back(ir::MessageStart{id_, model_});
        return events;
    }

    if (type == "content_block_start") {
        if (!started_) return invalid_argument("anthropic: content_block_start before message_start");
        if (block_open_ || skipped_open_) return invalid_argument("anthropic: content_block_start with a block still open");
        std::int64_t idx = -1;
        if (const auto* iv = chunk.find("index"); iv && iv->is_int()) idx = iv->as_int();
        if (idx != next_index_) {
            return invalid_argument("anthropic: content_block_start index " + std::to_string(idx) +
                                    ", want " + std::to_string(next_index_));
        }

        const auto* cb = chunk.find("content_block");
        if (!cb || !cb->is_object()) {
            next_index_++;
            skipped_.insert(idx);
            skipped_open_ = true;
            losses_.push_back(make_ant_loss(
                "content_block_start[" + std::to_string(idx) + "].content_block.type",
                "content_block.type", ir::LOSS_UNSUPPORTED_SEMANTIC,
                "Anthropic streaming block has no content_block payload; the index is skipped"));
            return events;
        }

        const auto* bt = cb->find("type");
        std::string btype = bt && bt->is_string() ? bt->as_string() : "";

        if (btype == "tool_use") {
            std::string id, name;
            if (const auto* idv = cb->find("id"); idv && idv->is_string()) id = idv->as_string();
            if (const auto* nv = cb->find("name"); nv && nv->is_string()) name = nv->as_string();
            if (id.empty()) return invalid_argument("anthropic: content_block_start tool_use id is required");
            if (name.empty()) return invalid_argument("anthropic: content_block_start tool_use name is required");

            next_index_++;
            block_open_ = true;
            open_tool_ = true;
            open_thinking_ = false;
            open_redacted_ = false;
            open_index_ = idx;
            open_ir_index_ = next_ir_index_++;
            tool_id_ = std::move(id);
            tool_name_ = std::move(name);
            tool_input_.clear();
            tool_parts_.clear();
            if (const auto* inp = cb->find("input")) {
                std::string_view raw = inp->raw_slice();
                if (!raw.empty()) {
                    tool_input_ = std::string(raw);
                } else {
                    tool_input_ = json::serialize(*inp);
                }
            }
            return events;
        }

        if (btype == BLOCK_TYPE_THINKING) {
            std::optional<std::string> signature;
            if (const auto* sig = cb->find("signature")) {
                if (!sig->is_null()) {
                    if (!sig->is_string()) {
                        return invalid_argument(
                            "anthropic: content_block_start[" + std::to_string(idx) +
                            "].content_block.signature must be a string");
                    }
                    signature = sig->as_string();
                }
            }
            next_index_++;
            block_open_ = true;
            open_tool_ = false;
            open_thinking_ = true;
            open_redacted_ = false;
            thinking_signature_seen_ = false;
            open_index_ = idx;
            open_ir_index_ = next_ir_index_++;
            std::string thinking;
            if (const auto* text = cb->find("thinking"); text && text->is_string()) {
                thinking = text->as_string();
            }
            events.push_back(ir::ContentBlockStart{
                open_ir_index_, ir::ThinkingBlock{std::move(thinking), std::move(signature)}});
            return events;
        }

        if (btype == BLOCK_TYPE_REDACTED_THINKING) {
            const auto* dv = cb->find("data");
            if (!dv || !dv->is_string()) {
                return invalid_argument("anthropic: content_block_start[" + std::to_string(idx) + "].content_block.data is required");
            }
            std::string data = dv->as_string();
            next_index_++;
            block_open_ = true;
            open_tool_ = false;
            open_thinking_ = false;
            open_redacted_ = true;
            open_index_ = idx;
            open_ir_index_ = next_ir_index_++;
            events.push_back(ir::ContentBlockStart{open_ir_index_, ir::RedactedThinkingBlock{std::move(data)}});
            return events;
        }

        if (btype == "text") {
            std::string text;
            if (const auto* tv = cb->find("text"); tv && tv->is_string()) text = tv->as_string();
            std::optional<std::vector<ir::TextCitation>> cites;
            if (const auto* cv = cb->find("citations")) {
                std::vector<ir::Loss> cite_losses;
                OXA_ASSIGN_OR_RETURN(cites, decode_text_citations(cv, "content_block_start[" + std::to_string(idx) + "].content_block.citations", cite_losses));
                for (auto& l : cite_losses) losses_.push_back(std::move(l));
            }
            next_index_++;
            block_open_ = true;
            open_tool_ = false;
            open_thinking_ = false;
            open_redacted_ = false;
            open_index_ = idx;
            open_ir_index_ = next_ir_index_++;
            ir::TextBlock tb{std::move(text)};
            tb.citations = std::move(cites);
            events.push_back(ir::ContentBlockStart{open_ir_index_, std::move(tb)});
            return events;
        }

        // Unknown block type
        next_index_++;
        skipped_.insert(idx);
        skipped_open_ = true;
        losses_.push_back(make_ant_loss(
            "content_block_start[" + std::to_string(idx) + "].content_block.type",
            "content_block.type", ir::LOSS_UNSUPPORTED_SEMANTIC,
            "Anthropic streaming block type \"" + btype + "\" is not decodable in M7; the index is skipped"));
        return events;
    }

    if (type == "content_block_delta") {
        if (!started_) return invalid_argument("anthropic: content_block_delta before message_start");
        const auto* d = chunk.find("delta");
        if (!d || !d->is_object()) return invalid_argument("anthropic: content_block_delta without delta");
        std::int64_t idx = -1;
        if (const auto* iv = chunk.find("index"); iv && iv->is_int()) idx = iv->as_int();
        if (skipped_.count(idx)) {
            return events;
        }
        if (!block_open_ || idx != open_index_) {
            return invalid_argument("anthropic: content_block_delta index " + std::to_string(idx) +
                                    " does not match the open block");
        }
        if (open_redacted_) {
            return invalid_argument("anthropic: content_block_delta on redacted_thinking block");
        }

        const auto* dt = d->find("type");
        std::string dtype = dt && dt->is_string() ? dt->as_string() : "";

        if (open_tool_) {
            if (dtype == "text_delta") return invalid_argument("anthropic: text_delta on tool_use block");
            if (dtype == "input_json_delta") {
                const auto* pj = d->find("partial_json");
                std::string part = pj && pj->is_string() ? pj->as_string() : "";
                tool_parts_.push_back(std::move(part));
                return events;
            }
        } else if (open_thinking_) {
            if (dtype == DELTA_TYPE_THINKING_DELTA) {
                if (thinking_signature_seen_) {
                    return invalid_argument("anthropic: thinking_delta after signature_delta");
                }
                const auto* text = d->find("thinking");
                std::string fragment = text && text->is_string() ? text->as_string() : "";
                events.push_back(ir::ContentBlockDelta{
                    open_ir_index_, ir::ThinkingDelta{std::move(fragment)}});
                return events;
            }
            if (dtype == DELTA_TYPE_SIGNATURE_DELTA) {
                if (thinking_signature_seen_) {
                    return invalid_argument("anthropic: duplicate signature_delta");
                }
                const auto* sig = d->find("signature");
                if (!sig || !sig->is_string()) {
                    return invalid_argument("anthropic: signature_delta without signature");
                }
                thinking_signature_seen_ = true;
                events.push_back(ir::ContentBlockDelta{
                    open_ir_index_, ir::SignatureDelta{sig->as_string()}});
                return events;
            }
            return invalid_argument("anthropic: unsupported delta on thinking block");
        } else {
            if (dtype == "text_delta") {
                const auto* txt = d->find("text");
                std::string t = txt && txt->is_string() ? txt->as_string() : "";
                events.push_back(ir::ContentBlockDelta{open_ir_index_, ir::TextDelta{std::move(t)}});
                return events;
            }
            if (dtype == DELTA_TYPE_CITATIONS) {
                const auto* cite = d->find("citation");
                if (!cite || !cite->is_object()) {
                    return invalid_argument("anthropic: citations_delta without citation");
                }
                std::vector<ir::Loss> cite_losses;
                OXA_ASSIGN_OR_RETURN(auto canonical, decode_citation_object(*cite, "content_block_delta[" + std::to_string(idx) + "].delta.citation", cite_losses));
                for (auto& l : cite_losses) losses_.push_back(std::move(l));
                if (canonical.has_value()) {
                    events.push_back(ir::ContentBlockDelta{
                        open_ir_index_, ir::CitationDelta{ir::TextCitation{"anthropic", *canonical}}});
                }
                return events;
            }
            if (dtype == "input_json_delta") {
                return invalid_argument("anthropic: input_json_delta on non-tool block");
            }
            if (dtype == DELTA_TYPE_THINKING_DELTA || dtype == DELTA_TYPE_SIGNATURE_DELTA) {
                return invalid_argument("anthropic: thinking delta on non-thinking block");
            }
        }

        losses_.push_back(make_ant_loss(
            "content_block_delta[" + std::to_string(idx) + "].delta.type",
            "delta.type", ir::LOSS_UNSUPPORTED_SEMANTIC,
            "Anthropic delta type \"" + dtype + "\" has no IR equivalent"));
        return events;
    }

    if (type == "content_block_stop") {
        if (!started_) return invalid_argument("anthropic: content_block_stop before message_start");
        std::int64_t idx = -1;
        if (const auto* iv = chunk.find("index"); iv && iv->is_int()) idx = iv->as_int();
        if (skipped_.count(idx)) {
            skipped_.erase(idx);
            skipped_open_ = false;
            return events;
        }
        if (!block_open_ || idx != open_index_) {
            return invalid_argument("anthropic: content_block_stop index " + std::to_string(idx) +
                                    " does not match the open block");
        }

        if (open_redacted_) {
            open_redacted_ = false;
            block_open_ = false;
            events.push_back(ir::ContentBlockStop{open_ir_index_});
            return events;
        }

        if (open_tool_) {
            std::string full_input;
            std::vector<std::string> parts;
            if (!tool_parts_.empty()) {
                for (const auto& p : tool_parts_) full_input += p;
                parts = tool_parts_;
            } else if (!tool_input_.empty()) {
                full_input = tool_input_;
                parts.push_back(tool_input_);
            } else {
                return invalid_argument("anthropic: tool_use input is required");
            }

            auto parsed_json = json::parse(full_input);
            std::optional<std::string> custom_in;
            if (parsed_json.ok()) {
                custom_in = extract_custom_input(*parsed_json);
            }

            if (custom_in.has_value()) {
                events.push_back(ir::ContentBlockStart{
                    open_ir_index_, ir::CustomToolUseBlock{tool_id_, tool_name_, *custom_in}});
                events.push_back(ir::ContentBlockDelta{
                    open_ir_index_, ir::CustomToolInputDelta{*custom_in}});
                events.push_back(ir::ContentBlockStop{open_ir_index_});
            } else {
                events.push_back(ir::ContentBlockStart{
                    open_ir_index_, ir::ToolUseBlock{tool_id_, tool_name_, full_input}});
                for (const auto& p : parts) {
                    events.push_back(ir::ContentBlockDelta{
                        open_ir_index_, ir::InputJsonDelta{p}});
                }
                events.push_back(ir::ContentBlockStop{open_ir_index_});
            }
            open_tool_ = false;
            tool_id_.clear();
            tool_name_.clear();
            tool_input_.clear();
            tool_parts_.clear();
        } else {
            events.push_back(ir::ContentBlockStop{open_ir_index_});
        }
        open_thinking_ = false;
        thinking_signature_seen_ = false;
        block_open_ = false;
        return events;
    }

    if (type == "message_delta") {
        if (!started_) return invalid_argument("anthropic: message_delta before message_start");
        if (block_open_ || skipped_open_) return invalid_argument("anthropic: message_delta with a block still open");
        const auto* d = chunk.find("delta");
        if (!d || !d->is_object()) return invalid_argument("anthropic: message_delta without delta");

        if (const auto* srv = d->find("stop_reason"); srv && srv->is_string()) {
            stop_reason_ = srv->as_string();
            auto [sr, loss] = decode_stop_reason(stop_reason_);
            decoded_stop_reason_ = std::move(sr);
            if (loss.has_value()) losses_.push_back(std::move(*loss));
        }
        if (const auto* ssv = d->find("stop_sequence"); ssv && ssv->is_string()) stop_seq_ = ssv->as_string();
        if (const auto* sd = d->find("stop_details"); sd != nullptr && !sd->is_null()) {
            if (!sd->is_object()) {
                return invalid_argument("anthropic: delta.stop_details must be an object");
            }
            if (const auto* res = sd->find("resumption"); res != nullptr) {
                OXA_ASSIGN_OR_RETURN(
                    resumption_, parse_response_resumption(
                                     *res, "delta.stop_details.resumption.type",
                                     losses_));
            } else {
                losses_.push_back(make_ant_loss(
                    "delta.stop_details", "stop_details", ir::LOSS_UNMAPPED_FIELD,
                    "stop_details is not mapped on the streaming path without a resumption object"));
            }
        }

        if (const auto* uv = chunk.find("usage"); uv && uv->is_object()) {
            if (const auto* it = uv->find("input_tokens"); it && it->is_int()) usage_.input_tokens = it->as_int();
            if (const auto* ot = uv->find("output_tokens"); ot && ot->is_int()) usage_.output_tokens = ot->as_int();
            if (const auto* cache = uv->find("cache_read_input_tokens"); cache && cache->is_int()) {
                usage_.cache_read_input_tokens = cache->as_int();
            }
            if (const auto* cache = uv->find("cache_creation_input_tokens"); cache && cache->is_int()) {
                usage_.cache_creation_input_tokens = cache->as_int();
            }
        }
        delta_seen_ = true;
        return events;
    }

    if (type == "message_stop") {
        if (!started_) return invalid_argument("anthropic: message_stop before message_start");
        if (block_open_ || skipped_open_) return invalid_argument("anthropic: message_stop with a block still open");
        if (!delta_seen_) return invalid_argument("anthropic: message_stop without preceding message_delta");
        stopped_ = true;
        std::string sr = decoded_stop_reason_;
        std::optional<std::string> seq;
        if (sr == ir::STOP_STOP_SEQUENCE) seq = stop_seq_;
        events.push_back(ir::MessageDelta{sr, seq, usage_, std::nullopt, {}, resumption_});
        events.push_back(ir::MessageDone{});
        return events;
    }

    losses_.push_back(make_ant_loss(
        "type", "type", ir::LOSS_UNSUPPORTED_SEMANTIC,
        "Anthropic stream event type \"" + type + "\" is not decoded in this milestone"));
    return events;
}

StatusOr<std::vector<ir::Event>> StreamDecoder::flush() {
    if (flushed_) return invalid_argument("anthropic: stream flushed twice");
    if (!stopped_) return invalid_argument("anthropic: stream ended without message_stop");
    flushed_ = true;
    return std::vector<ir::Event>{};
}

// ---- StreamEncoder --------------------------------------------------------

StreamEncoder::StreamEncoder(Options opts) : opts_(std::move(opts)) {}

StatusOr<Conversion<std::vector<json::Value>>> StreamEncoder::apply(const ir::Event& event) {
    if (done_) return invalid_argument("anthropic: event applied after MessageDone");
    if (terminal_refused_ && !std::holds_alternative<ir::MessageDone>(event)) {
        return invalid_argument("anthropic: event after a refused terminal");
    }
    const std::size_t ordinal = event_ordinal_++;

    std::vector<json::Value> chunks;
    std::vector<ir::Loss> losses;

    if (const auto* ms = std::get_if<ir::MessageStart>(&event)) {
        if (started_) return invalid_argument("anthropic: duplicate MessageStart");
        started_ = true;
        id_ = ms->id;
        model_ = opts_.model_map.map(ms->model);

        json::Value chunk = json::Value::object();
        chunk.set("type", json::Value::string("message_start"));
        json::Value msg = json::Value::object();
        msg.set("id", json::Value::string(id_));
        msg.set("type", json::Value::string("message"));
        msg.set("role", json::Value::string("assistant"));
        msg.set("model", json::Value::string(model_));
        msg.set("content", json::Value::array());
        msg.set("stop_reason", json::Value::null());
        json::Value usage = json::Value::object();
        usage.set("input_tokens", json::Value::integer(0));
        usage.set("output_tokens", json::Value::integer(0));
        msg.set("usage", std::move(usage));
        chunk.set("message", std::move(msg));
        chunks.push_back(std::move(chunk));
        return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
    }

    if (const auto* cbs = std::get_if<ir::ContentBlockStart>(&event)) {
        if (!started_ || block_open_ || delta_seen_) {
            return invalid_argument("anthropic: ContentBlockStart out of grammar order");
        }
        if (cbs->index != next_ir_index_) {
            return invalid_argument("anthropic: ContentBlockStart index " + std::to_string(cbs->index) +
                                    ", want " + std::to_string(next_ir_index_));
        }
        // Validate the block's required fields before committing the IR index
        // or native block lifecycle, so a rejected start can be retried.
        OXA_RETURN_IF_ERROR(ir::validate_block_standard_fields(
            cbs->block, "events[" + std::to_string(ordinal) + "].block"));
        if (const auto* custom_check = std::get_if<ir::CustomToolUseBlock>(&cbs->block);
            custom_check != nullptr &&
            (custom_check->id.empty() || custom_check->name.empty())) {
            return invalid_argument(
                "anthropic: ContentBlockStart custom_tool_use id and name are required");
        }
        if (const auto* tool_check = std::get_if<ir::ToolUseBlock>(&cbs->block);
            tool_check != nullptr) {
            if (tool_check->id.empty()) {
                return invalid_argument(
                    "anthropic: ContentBlockStart tool_use id is required");
            }
            if (tool_check->name.empty()) {
                return invalid_argument(
                    "anthropic: ContentBlockStart tool_use name is required");
            }
            auto input_check = json::parse(tool_check->input);
            if (!input_check.ok() || !input_check->is_object()) {
                return invalid_argument(
                    "anthropic: ContentBlockStart tool_use input must be a JSON object");
            }
        }
        next_ir_index_++;
        block_open_ = true;
        open_ir_index_ = cbs->index;
        part_signature_reported_ = false;
        part_signature_delta_seen_ = false;
        if (const auto* custom = std::get_if<ir::CustomToolUseBlock>(&cbs->block)) {
            if (custom->id.empty() || custom->name.empty()) {
                return invalid_argument("anthropic: ContentBlockStart custom_tool_use id and name are required");
            }
            open_tool_ = false;
            open_thinking_ = false;
            open_redacted_ = false;
            open_custom_ = true;
            tool_seen_ = true;
            call_blocks_seen_ = true;
            tool_input_ = custom->input;
            tool_parts_.clear();
            open_index_ = next_index_++;
            json::Value chunk = json::Value::object();
            chunk.set("type", json::Value::string("content_block_start"));
            chunk.set("index", json::Value::integer(open_index_));
            json::Value cb = json::Value::object();
            cb.set("type", json::Value::string("tool_use"));
            cb.set("id", json::Value::string(custom->id));
            cb.set("name", json::Value::string(custom->name));
            cb.set("input", json::Value::object());
            chunk.set("content_block", std::move(cb));
            chunks.push_back(std::move(chunk));
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }
        if (std::holds_alternative<ir::WebSearchCallBlock>(cbs->block)) {
            skipped_atomic_ = true;
            skipped_custom_ = false;
            open_tool_ = false;
            open_thinking_ = false;
            losses.push_back(make_ant_loss("events[" + std::to_string(cbs->index) + "].block", "type", ir::LOSS_UNSUPPORTED_SEMANTIC, "Responses web_search_call has no Anthropic equivalent"));
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }
        if (const auto* ec = std::get_if<ir::EncryptedContentBlock>(&cbs->block)) {
            (void)ec;
            skipped_atomic_ = true;
            skipped_custom_ = false;
            open_tool_ = false;
            open_thinking_ = false;
            losses.push_back(make_ant_loss("events[" + std::to_string(cbs->index) + "].block", "type",
                ir::LOSS_UNSUPPORTED_SEMANTIC, std::string(ir::ENCRYPTED_CONTENT_LOSS_DETAIL)));
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }
        if (const auto* ap = std::get_if<ir::ApplyPatchToolUseBlock>(&cbs->block)) {
            (void)ap;
            call_blocks_seen_ = true;
            skipped_atomic_ = true; skipped_custom_ = false; open_tool_ = false; open_thinking_ = false;
            losses.push_back(make_ant_loss("events[" + std::to_string(cbs->index) + "].block", "type",
                ir::LOSS_UNSUPPORTED_SEMANTIC, "Anthropic Messages streaming does not support apply_patch tools"));
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }        if (const auto* apr = std::get_if<ir::ApplyPatchToolResultBlock>(&cbs->block)) {
            (void)apr;
            skipped_atomic_ = true; skipped_custom_ = false; open_tool_ = false; open_thinking_ = false;
            losses.push_back(make_ant_loss("events[" + std::to_string(cbs->index) + "].block", "type",
                ir::LOSS_UNSUPPORTED_SEMANTIC, "apply_patch tools have no equivalent in Anthropic Messages"));
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }
        if (std::holds_alternative<ir::CompactionItemBlock>(cbs->block) ||
            std::holds_alternative<ir::ServerToolUseBlock>(cbs->block) ||
            std::holds_alternative<ir::WebSearchToolResultBlock>(cbs->block)) {
            skipped_atomic_ = true;
            skipped_custom_ = false;
            open_tool_ = false;
            open_thinking_ = false;
            std::string_view detail = std::holds_alternative<ir::CompactionItemBlock>(cbs->block)
                ? ir::COMPACTION_ITEM_LOSS_DETAIL
                : ir::WEB_SEARCH_HISTORY_LOSS_DETAIL;
            losses.push_back(make_ant_loss("events[" + std::to_string(cbs->index) + "].block", "type",
                ir::LOSS_UNSUPPORTED_SEMANTIC, std::string(detail)));
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }
        skipped_custom_ = false;
        skipped_atomic_ = false;
        open_index_ = next_index_++;
        json::Value chunk = json::Value::object();
        chunk.set("type", json::Value::string("content_block_start"));
        chunk.set("index", json::Value::integer(open_index_));
        json::Value cb = json::Value::object();
        if (const auto* tu = std::get_if<ir::ToolUseBlock>(&cbs->block)) {
            if (tu->id.empty()) return invalid_argument("anthropic: ContentBlockStart tool_use id is required");
            if (tu->name.empty()) return invalid_argument("anthropic: ContentBlockStart tool_use name is required");
            auto inp_res = json::parse(tu->input);
            if (!inp_res.ok() || !inp_res->is_object()) {
                return invalid_argument(
                    "anthropic: ContentBlockStart tool_use input must be a JSON object");
            }
            open_tool_ = true;
            open_thinking_ = false;
            open_redacted_ = false;
            tool_seen_ = true;
            call_blocks_seen_ = true;
            tool_input_ = tu->input;
            tool_parts_.clear();
            if (tu->signature && !tu->signature->empty()) {
                part_signature_reported_ = true;
                losses.push_back(make_ant_loss("events[" + std::to_string(ordinal) + "].block", "signature",
                                               ir::LOSS_UNMAPPED_FIELD,
                                               "Anthropic carries no signature field on text or tool_use blocks"));
            }
            cb.set("type", json::Value::string("tool_use"));
            cb.set("id", json::Value::string(tu->id));
            cb.set("name", json::Value::string(tu->name));
            cb.set("input", json::Value::object());
        } else if (const auto* thinking = std::get_if<ir::ThinkingBlock>(&cbs->block)) {
            open_tool_ = false;
            open_thinking_ = true;
            open_redacted_ = false;
            thinking_input_ = thinking->thinking;
            auto kind_losses = ir::thinking_kind_omissions(
                "events[" + std::to_string(ordinal) + "].block.kind", thinking->kind);
            losses.insert(losses.end(), kind_losses.begin(), kind_losses.end());
            thinking_signature_ = thinking->signature;
            thinking_parts_.clear();
            signature_seen_ = false;
            cb.set("type", json::Value::string(std::string(BLOCK_TYPE_THINKING)));
        } else if (const auto* rtb = std::get_if<ir::RedactedThinkingBlock>(&cbs->block)) {
            open_tool_ = false;
            open_thinking_ = false;
            open_custom_ = false;
            open_redacted_ = true;
            cb.set("type", json::Value::string(std::string(BLOCK_TYPE_REDACTED_THINKING)));
            cb.set("data", json::Value::string(rtb->data));
        } else if (const auto* tb = std::get_if<ir::TextBlock>(&cbs->block)) {
            open_tool_ = false;
            open_thinking_ = false;
            open_redacted_ = false;
            citation_loss_seen_ = false;
            if (tb->signature && !tb->signature->empty()) {
                part_signature_reported_ = true;
                losses.push_back(make_ant_loss("events[" + std::to_string(ordinal) + "].block", "signature",
                                               ir::LOSS_UNMAPPED_FIELD,
                                               "Anthropic carries no signature field on text or tool_use blocks"));
            }
            auto phase_losses = ir::phase_omissions(
                "events[" + std::to_string(ordinal) + "].block.phase", tb->phase);
            losses.insert(losses.end(), phase_losses.begin(), phase_losses.end());
            cb.set("type", json::Value::string("text"));
            if (!tb->text.empty()) cb.set("text", json::Value::string(tb->text));
            if (tb->citations.has_value() && !tb->citations->empty()) {
                OXA_ASSIGN_OR_RETURN(json::Value cites, encode_response_citations(*tb->citations, "content[" + std::to_string(open_ir_index_) + "].citations", losses));
                if (!cites.as_array().empty()) {
                    cb.set("citations", std::move(cites));
                }
                for (const auto& l : losses) {
                    if (l.field == "citations") {
                        citation_loss_seen_ = true;
                        break;
                    }
                }
            }
        } else {
            return invalid_argument("anthropic: ContentBlockStart carries an unsupported block");
        }
        chunk.set("content_block", std::move(cb));
        chunks.push_back(std::move(chunk));
        if (open_thinking_ && !thinking_input_.empty()) {
            json::Value delta = json::Value::object();
            delta.set("type", json::Value::string("thinking_delta"));
            delta.set("thinking", json::Value::string(thinking_input_));
            json::Value initial = json::Value::object();
            initial.set("type", json::Value::string("content_block_delta"));
            initial.set("index", json::Value::integer(open_index_));
            initial.set("delta", std::move(delta));
            chunks.push_back(std::move(initial));
            thinking_input_.clear();
        }
        return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
    }

    if (const auto* cbd = std::get_if<ir::ContentBlockDelta>(&event)) {
        if (!block_open_ || cbd->index != open_ir_index_) {
            return invalid_argument("anthropic: ContentBlockDelta out of grammar order");
        }
        if (open_redacted_) {
            return invalid_argument("anthropic: ContentBlockDelta on redacted_thinking block");
        }
        if (skipped_atomic_) {
            return invalid_argument("anthropic: atomic block does not accept deltas");
        }
        if (!open_thinking_ && !open_custom_) {
            if (std::holds_alternative<ir::SignatureDelta>(cbd->delta)) {
                if (part_signature_delta_seen_) return invalid_argument("anthropic: duplicate signature_delta");
                part_signature_delta_seen_ = true;
                if (!part_signature_reported_) {
                    part_signature_reported_ = true;
                    losses.push_back(make_ant_loss("events[" + std::to_string(ordinal) + "].delta", "signature",
                                                   ir::LOSS_UNMAPPED_FIELD,
                                                   "Anthropic carries no signature field on text or tool_use blocks"));
                }
                return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
            }
            if (part_signature_delta_seen_) return invalid_argument("anthropic: content delta after signature_delta");
        }
        if (open_custom_) {
            const auto* ctd = std::get_if<ir::CustomToolInputDelta>(&cbd->delta);
            if (!ctd) return invalid_argument("anthropic: custom tool block received wrong delta type");
            tool_parts_.push_back(ctd->text);
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }
        json::Value chunk = json::Value::object();
        chunk.set("type", json::Value::string("content_block_delta"));
        chunk.set("index", json::Value::integer(open_index_));
        json::Value delta = json::Value::object();
        if (open_tool_) {
            const auto* ij = std::get_if<ir::InputJsonDelta>(&cbd->delta);
            if (!ij) return invalid_argument("anthropic: ToolUseBlock received non-input-json delta");
            tool_parts_.push_back(ij->partial_json);
            delta.set("type", json::Value::string("input_json_delta"));
            delta.set("partial_json", json::Value::string(ij->partial_json));
        } else if (open_thinking_) {
            if (const auto* thinking = std::get_if<ir::ThinkingDelta>(&cbd->delta)) {
                if (signature_seen_) {
                    return invalid_argument("anthropic: thinking_delta after signature_delta");
                }
                thinking_parts_.push_back(thinking->text);
                delta.set("type", json::Value::string(std::string(DELTA_TYPE_THINKING_DELTA)));
                delta.set("thinking", json::Value::string(thinking->text));
            } else if (const auto* signature = std::get_if<ir::SignatureDelta>(&cbd->delta)) {
                if (signature_seen_) return invalid_argument("anthropic: duplicate signature_delta");
                signature_seen_ = true;
                delta.set("type", json::Value::string(std::string(DELTA_TYPE_SIGNATURE_DELTA)));
                delta.set("signature", json::Value::string(signature->signature));
            } else {
                return invalid_argument("anthropic: ThinkingBlock received non-thinking delta");
            }
        } else {
            if (const auto* td = std::get_if<ir::TextDelta>(&cbd->delta)) {
                delta.set("type", json::Value::string("text_delta"));
                delta.set("text", json::Value::string(td->text));
            } else if (const auto* cite = std::get_if<ir::CitationDelta>(&cbd->delta)) {
                if (cite->citation.source == "openai") {
                    if (!citation_loss_seen_) {
                        citation_loss_seen_ = true;
                        losses.push_back(make_ant_loss(
                            "content[" + std::to_string(open_ir_index_) + "].citations", "citations",
                            ir::LOSS_UNSUPPORTED_SEMANTIC,
                            "openai text annotations; the target face cannot preserve source locations and replay metadata"));
                    }
                    return Conversion<std::vector<json::Value>>{{}, std::move(losses)};
                }
                if (cite->citation.source != "anthropic") {
                    return invalid_argument("anthropic: unknown citation source \"" + cite->citation.source + "\"");
                }
                auto parsed = json::parse(cite->citation.value);
                if (!parsed.ok() || !parsed->is_object()) {
                    return invalid_argument("anthropic: citation value must be a JSON object");
                }
                delta.set("type", json::Value::string(std::string(DELTA_TYPE_CITATIONS)));
                delta.set("citation", std::move(*parsed));
            } else {
                return invalid_argument("anthropic: TextBlock received non-text delta");
            }
        }
        chunk.set("delta", std::move(delta));
        chunks.push_back(std::move(chunk));
        return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
    }

    if (const auto* cst = std::get_if<ir::ContentBlockStop>(&event)) {
        if (!block_open_ || cst->index != open_ir_index_) {
            return invalid_argument("anthropic: ContentBlockStop out of grammar order");
        }
        if (open_redacted_) {
            open_redacted_ = false;
            block_open_ = false;
            json::Value chunk = json::Value::object();
            chunk.set("type", json::Value::string("content_block_stop"));
            chunk.set("index", json::Value::integer(open_index_));
            chunks.push_back(std::move(chunk));
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }
        if (skipped_atomic_) {
            block_open_ = false; skipped_atomic_ = false;
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }
        if (open_custom_) {
            std::string full_input = tool_input_;
            if (!tool_parts_.empty()) {
                std::string joined;
                for (const auto& p : tool_parts_) joined += p;
                if (joined != tool_input_) {
                    return invalid_argument("anthropic: custom tool input fragments do not match CustomToolUseBlock input");
                }
                full_input = joined;
            }
            json::Value d_chunk = json::Value::object();
            d_chunk.set("type", json::Value::string("content_block_delta"));
            d_chunk.set("index", json::Value::integer(open_index_));
            json::Value delta = json::Value::object();
            delta.set("type", json::Value::string("input_json_delta"));
            json::Value wrapped_obj = json::Value::object();
            wrapped_obj.set("input", json::Value::string(full_input));
            delta.set("partial_json", json::Value::string(json::serialize(wrapped_obj)));
            d_chunk.set("delta", std::move(delta));
            chunks.push_back(std::move(d_chunk));
            open_custom_ = false;
            tool_input_.clear();
            tool_parts_.clear();
        }
        if (open_thinking_) {
            if (thinking_parts_.empty() && !thinking_input_.empty()) {
                json::Value d_chunk = json::Value::object();
                d_chunk.set("type", json::Value::string("content_block_delta"));
                d_chunk.set("index", json::Value::integer(open_index_));
                json::Value delta = json::Value::object();
                delta.set("type", json::Value::string(std::string(DELTA_TYPE_THINKING_DELTA)));
                delta.set("thinking", json::Value::string(thinking_input_));
                d_chunk.set("delta", std::move(delta));
                chunks.push_back(std::move(d_chunk));
            }
            if (!signature_seen_ && thinking_signature_.has_value() && !thinking_signature_->empty()) {
                json::Value d_chunk = json::Value::object();
                d_chunk.set("type", json::Value::string("content_block_delta"));
                d_chunk.set("index", json::Value::integer(cst->index));
                json::Value delta = json::Value::object();
                delta.set("type", json::Value::string(std::string(DELTA_TYPE_SIGNATURE_DELTA)));
                delta.set("signature", json::Value::string(*thinking_signature_));
                d_chunk.set("delta", std::move(delta));
                chunks.push_back(std::move(d_chunk));
            }
            open_thinking_ = false;
            thinking_input_.clear();
            thinking_signature_.reset();
            thinking_parts_.clear();
            signature_seen_ = false;
        }
        if (open_tool_) {
            if (tool_parts_.empty()) {
                json::Value d_chunk = json::Value::object();
                d_chunk.set("type", json::Value::string("content_block_delta"));
                d_chunk.set("index", json::Value::integer(cst->index));
                json::Value delta = json::Value::object();
                delta.set("type", json::Value::string("input_json_delta"));
                delta.set("partial_json", json::Value::string(tool_input_));
                d_chunk.set("delta", std::move(delta));
                chunks.push_back(std::move(d_chunk));
            } else {
                std::string joined;
                for (const auto& p : tool_parts_) joined += p;
                if (joined != tool_input_) {
                    return invalid_argument("anthropic: ToolUseBlock input does not equal concatenated InputJSONDelta fragments");
                }
            }
            open_tool_ = false;
            tool_input_.clear();
            tool_parts_.clear();
        }
        block_open_ = false;
        json::Value chunk = json::Value::object();
        chunk.set("type", json::Value::string("content_block_stop"));
        chunk.set("index", json::Value::integer(open_index_));
        chunks.push_back(std::move(chunk));
        return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
    }

    if (const auto* md = std::get_if<ir::MessageDelta>(&event)) {
        auto result = [&]() -> StatusOr<Conversion<std::vector<json::Value>>> {
            if (!started_ || block_open_ || delta_seen_) {
                return invalid_argument("anthropic: MessageDelta out of grammar order");
            }
            const ir::Terminal* companion = nullptr;
            if (opts_.terminal_facts && md->terminal.has_value()) {
                OXA_RETURN_IF_ERROR(ir::validate_usage(md->usage));
                OXA_RETURN_IF_ERROR(
                    ir::validate_terminal(*md->terminal, md->stop_reason));
                companion = &*md->terminal;
                if (companion->category == ir::TERMINAL_REQUIRES_ACTION) {
                    if (!call_blocks_seen_) {
                        return invalid_argument(
                            "anthropic: requires_action terminal has no call block");
                    }
                    if (!tool_seen_) {
                        terminal_refused_ = true;
                        return Conversion<std::vector<json::Value>>{
                            {}, {ir::terminal_not_encodable_loss(*companion)}};
                    }
                } else if (companion->category != ir::TERMINAL_COMPLETED &&
                           companion->category != ir::TERMINAL_REFUSAL) {
                    terminal_refused_ = true;
                        return Conversion<std::vector<json::Value>>{
                            {}, {ir::terminal_not_encodable_loss(*companion)}};
                }
            }
            OXA_RETURN_IF_ERROR(ir::validate_usage(md->usage));
            std::string effective_reason = md->stop_reason;
            if (effective_reason == ir::STOP_TOOL_USE && !tool_seen_) {
                effective_reason = std::string(ir::STOP_END_TURN);
                losses.push_back(make_ant_loss("stop_reason", "stop_reason", ir::LOSS_DEGRADED,
                    "tool_use was downgraded to end_turn because no supported tool call remains"));
            }
            OXA_ASSIGN_OR_RETURN(std::string asr, encode_stop_reason(effective_reason));
            auto usage_losses = ir::cache_write_usage_omissions(md->usage);
            losses.insert(losses.end(), usage_losses.begin(), usage_losses.end());
            delta_seen_ = true;
            json::Value chunk = json::Value::object();
            chunk.set("type", json::Value::string("message_delta"));
            json::Value delta = json::Value::object();
            delta.set("stop_reason", json::Value::string(asr));
            if (md->stop_sequence.has_value() && !md->stop_sequence->empty()) {
                delta.set("stop_sequence", json::Value::string(*md->stop_sequence));
            }
            if (md->resumption.has_value()) {
                OXA_RETURN_IF_ERROR(validate_ir_resumption(*md->resumption));
                json::Value sdet = json::Value::object();
                sdet.set("type", json::Value::string(asr));
                sdet.set("category", json::Value::null());
                sdet.set("explanation", json::Value::null());
                sdet.set("resumption", wire_resumption(*md->resumption));
                delta.set("stop_details", std::move(sdet));
            }
            chunk.set("delta", std::move(delta));
            json::Value usage = json::Value::object();
            usage.set("input_tokens", json::Value::integer(md->usage.input_tokens));
            usage.set("output_tokens", json::Value::integer(md->usage.output_tokens));
            if (md->usage.cache_read_input_tokens.has_value()) {
                usage.set("cache_read_input_tokens", json::Value::integer(*md->usage.cache_read_input_tokens));
            }
            if (md->usage.cache_creation_input_tokens.has_value()) {
                usage.set("cache_creation_input_tokens", json::Value::integer(*md->usage.cache_creation_input_tokens));
            }
            chunk.set("usage", std::move(usage));
            chunks.push_back(std::move(chunk));
            return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
        }();
        if (!result.ok()) {
            event_ordinal_--;
            return result.status();
        }
        return result;
    }

    if (std::holds_alternative<ir::MessageDone>(event)) {
        if (terminal_refused_) {
            done_ = true;
            return Conversion<std::vector<json::Value>>{{}, {}};
        }
        if (!delta_seen_) return invalid_argument("anthropic: MessageDone out of grammar order");
        done_ = true;
        json::Value chunk = json::Value::object();
        chunk.set("type", json::Value::string("message_stop"));
        chunks.push_back(std::move(chunk));
        return Conversion<std::vector<json::Value>>{std::move(chunks), std::move(losses)};
    }

    return invalid_argument("anthropic: unknown event");
}

}  // namespace oxa::anthropic::messages
