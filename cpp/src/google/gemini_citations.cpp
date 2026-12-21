// Gemini grounding/citation metadata parsing for the explicit WebCitation
// companion (spec/18 N-GM-63–N-GM-65).

#include "gemini_citations.hpp"

#include <algorithm>
#include <cstddef>
#include <cstdint>
#include <map>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

namespace oxa::google::gemini::detail {
namespace {

using json::Value;

constexpr std::string_view kGroundingSupportRangeDetail =
    "Gemini grounding support segment has no verifiable text range";
constexpr std::string_view kGroundingChunkIndexDetail =
    "Gemini grounding chunk index is out of range";
constexpr std::string_view kGroundingChunkDetail =
    "Gemini grounding chunk is not a verifiable web citation";
constexpr std::string_view kCitationSourceURIDetail =
    "Gemini citation source has no verifiable web URI";
constexpr std::string_view kCitationSourceRangeDetail =
    "Gemini citation source has no verifiable text range";

Status err(std::string message) {
    return oxa::invalid_argument("gemini: " + std::move(message));
}

StatusOr<const Value*> object_value(const Value* value, const std::string& what) {
    if (value == nullptr || !value->is_object()) return err(what + " must be an object");
    return value;
}

StatusOr<const Value*> array_value(const Value* value, const std::string& what) {
    if (value == nullptr || !value->is_array()) return err(what + " must be an array");
    return value;
}

StatusOr<std::string> string_value(const Value* value, const std::string& what) {
    if (value == nullptr || !value->is_string()) return err(what + " must be a string");
    return value->as_string();
}

StatusOr<std::int64_t> int_value(const Value* value, const std::string& what) {
    if (value == nullptr || !value->is_int()) return err(what + " must be an integer");
    return value->as_int();
}

ir::Loss unmapped_field(const std::string& path, const std::string& field) {
    return ir::Loss{path, field, std::string(ir::LOSS_UNMAPPED_FIELD),
                    "Gemini candidate field " + field + " has no IR equivalent"};
}

struct CitationChunk {
    bool usable = false;
    std::string url;
    std::string title;
};

struct CitationSupport {
    std::string path;
    bool has_segment = false;
    std::int64_t part_index = 0;
    bool has_start = false;
    bool has_end = false;
    std::int64_t start = 0;
    std::int64_t end = 0;
    bool has_text = false;
    std::string text;
    std::vector<std::int64_t> indices;
};

struct CitationSource {
    std::string path;
    std::string uri;
    bool has_uri = false;
    std::string title;
    bool has_title = false;
    bool has_start = false;
    bool has_end = false;
    std::int64_t start = 0;
    std::int64_t end = 0;
};

// Where a pending citation takes its native url/title from: a grounding
// chunk (shared by many citations) or a citation source (moved out once the
// citation is built).
struct PendingCitation {
    std::size_t part_index = 0;
    std::int64_t block_index = 0;
    bool from_chunk = true;
    std::size_t origin_index = 0;
    std::int64_t start_byte = 0;
    std::int64_t end_byte = 0;
};

Status parse_chunk(const Value& fields, const std::string& path, CitationChunk* chunk,
                   std::vector<ir::Loss>* losses) {
    for (const auto& [key, value] : fields.as_object()) {
        if (key != "web") {
            losses->push_back(unmapped_field(path + "." + key, key));
            continue;
        }
        OXA_ASSIGN_OR_RETURN(const Value* web, object_value(&value, path + ".web"));
        bool has_uri = false;
        std::string uri;
        std::string title;
        for (const auto& [web_key, web_value] : web->as_object()) {
            if (web_key == "uri") {
                OXA_ASSIGN_OR_RETURN(uri, string_value(&web_value, path + ".web.uri"));
                has_uri = true;
            } else if (web_key == "title") {
                OXA_ASSIGN_OR_RETURN(title, string_value(&web_value, path + ".web.title"));
            } else {
                losses->push_back(unmapped_field(path + ".web." + web_key, web_key));
            }
        }
        if (has_uri && !uri.empty()) {
            chunk->usable = true;
            chunk->url = std::move(uri);
            chunk->title = std::move(title);
        }
    }
    return ok_status();
}

Status parse_support(const Value& fields, const std::string& path, CitationSupport* support,
                     std::vector<ir::Loss>* losses) {
    support->path = path;
    for (const auto& [key, value] : fields.as_object()) {
        if (key == "segment") {
            OXA_ASSIGN_OR_RETURN(const Value* segment,
                                 object_value(&value, path + ".segment"));
            support->has_segment = true;
            for (const auto& [segment_key, segment_value] : segment->as_object()) {
                if (segment_key == "partIndex") {
                    OXA_ASSIGN_OR_RETURN(support->part_index,
                                         int_value(&segment_value,
                                                   path + ".segment.partIndex"));
                } else if (segment_key == "startIndex") {
                    OXA_ASSIGN_OR_RETURN(support->start,
                                         int_value(&segment_value,
                                                   path + ".segment.startIndex"));
                    support->has_start = true;
                } else if (segment_key == "endIndex") {
                    OXA_ASSIGN_OR_RETURN(support->end,
                                         int_value(&segment_value,
                                                   path + ".segment.endIndex"));
                    support->has_end = true;
                } else if (segment_key == "text") {
                    OXA_ASSIGN_OR_RETURN(support->text,
                                         string_value(&segment_value,
                                                      path + ".segment.text"));
                    support->has_text = true;
                } else {
                    losses->push_back(unmapped_field(path + ".segment." + segment_key,
                                                     segment_key));
                }
            }
        } else if (key == "groundingChunkIndices") {
            OXA_ASSIGN_OR_RETURN(const Value* array,
                                 array_value(&value, path + ".groundingChunkIndices"));
            for (const auto& item : array->as_array()) {
                OXA_ASSIGN_OR_RETURN(auto index,
                                     int_value(&item, path + ".groundingChunkIndices"));
                support->indices.push_back(index);
            }
        } else {
            losses->push_back(unmapped_field(path + "." + key, key));
        }
    }
    return ok_status();
}

Status parse_source(const Value& fields, const std::string& path, CitationSource* source,
                    std::vector<ir::Loss>* losses) {
    source->path = path;
    for (const auto& [key, value] : fields.as_object()) {
        if (key == "uri") {
            OXA_ASSIGN_OR_RETURN(source->uri, string_value(&value, path + ".uri"));
            source->has_uri = true;
        } else if (key == "title") {
            OXA_ASSIGN_OR_RETURN(source->title, string_value(&value, path + ".title"));
            source->has_title = true;
        } else if (key == "startIndex") {
            OXA_ASSIGN_OR_RETURN(source->start, int_value(&value, path + ".startIndex"));
            source->has_start = true;
        } else if (key == "endIndex") {
            OXA_ASSIGN_OR_RETURN(source->end, int_value(&value, path + ".endIndex"));
            source->has_end = true;
        } else {
            losses->push_back(unmapped_field(path + "." + key, key));
        }
    }
    return ok_status();
}

bool valid_utf8_range(std::string_view text, std::int64_t start, std::int64_t end) {
    if (start < 0 || end <= start || static_cast<std::size_t>(end) > text.size()) return false;
    const auto s = static_cast<std::size_t>(start);
    const auto e = static_cast<std::size_t>(end);
    if (s > 0 && (static_cast<unsigned char>(text[s]) & 0xC0) == 0x80) return false;
    if (e < text.size() && (static_cast<unsigned char>(text[e]) & 0xC0) == 0x80) return false;
    return true;
}

}  // namespace

StatusOr<WebCitationExtraction> extract_web_citations(
    const std::vector<CitationMetadataView>& docs,
    const std::vector<CitationPart>& parts) {
    std::vector<CitationChunk> chunks;
    std::vector<CitationSupport> supports;
    std::vector<CitationSource> sources;
    std::vector<ir::Loss> losses;

    for (const auto& doc : docs) {
        if (doc.grounding != nullptr) {
            OXA_ASSIGN_OR_RETURN(
                const Value* fields,
                object_value(doc.grounding, "candidates[0].groundingMetadata"));
            for (const auto& [key, value] : fields->as_object()) {
                if (key == "groundingChunks") {
                    OXA_ASSIGN_OR_RETURN(
                        const Value* array,
                        array_value(&value,
                                    "candidates[0].groundingMetadata.groundingChunks"));
                    for (const auto& item : array->as_array()) {
                        const std::string path =
                            "candidates[0].groundingMetadata.groundingChunks[" +
                            std::to_string(chunks.size()) + "]";
                        OXA_ASSIGN_OR_RETURN(const Value* item_fields,
                                             object_value(&item, path));
                        CitationChunk chunk;
                        OXA_RETURN_IF_ERROR(
                            parse_chunk(*item_fields, path, &chunk, &losses));
                        chunks.push_back(std::move(chunk));
                    }
                } else if (key == "groundingSupports") {
                    OXA_ASSIGN_OR_RETURN(
                        const Value* array,
                        array_value(&value,
                                    "candidates[0].groundingMetadata.groundingSupports"));
                    for (const auto& item : array->as_array()) {
                        const std::string path =
                            "candidates[0].groundingMetadata.groundingSupports[" +
                            std::to_string(supports.size()) + "]";
                        OXA_ASSIGN_OR_RETURN(const Value* item_fields,
                                             object_value(&item, path));
                        CitationSupport support;
                        OXA_RETURN_IF_ERROR(
                            parse_support(*item_fields, path, &support, &losses));
                        supports.push_back(std::move(support));
                    }
                } else {
                    losses.push_back(unmapped_field(
                        "candidates[0].groundingMetadata." + key, key));
                }
            }
        }
        if (doc.citation != nullptr) {
            OXA_ASSIGN_OR_RETURN(
                const Value* fields,
                object_value(doc.citation, "candidates[0].citationMetadata"));
            for (const auto& [key, value] : fields->as_object()) {
                if (key != "citationSources") {
                    losses.push_back(unmapped_field(
                        "candidates[0].citationMetadata." + key, key));
                    continue;
                }
                OXA_ASSIGN_OR_RETURN(
                    const Value* array,
                    array_value(&value,
                                "candidates[0].citationMetadata.citationSources"));
                for (const auto& item : array->as_array()) {
                    const std::string path =
                        "candidates[0].citationMetadata.citationSources[" +
                        std::to_string(sources.size()) + "]";
                    OXA_ASSIGN_OR_RETURN(const Value* item_fields,
                                         object_value(&item, path));
                    CitationSource source;
                    OXA_RETURN_IF_ERROR(
                        parse_source(*item_fields, path, &source, &losses));
                    sources.push_back(std::move(source));
                }
            }
        }
    }

    std::vector<std::size_t> text_part_indexes;
    std::vector<std::int64_t> seen_text_blocks;
    for (std::size_t i = 0; i < parts.size(); ++i) {
        if (!parts[i].is_text) continue;
        const std::int64_t block_index = parts[i].block_index;
        if (std::find(seen_text_blocks.begin(), seen_text_blocks.end(), block_index) !=
            seen_text_blocks.end()) {
            continue;
        }
        seen_text_blocks.push_back(block_index);
        text_part_indexes.push_back(i);
    }
    std::vector<PendingCitation> pending;
    for (const auto& support : supports) {
        if (support.indices.empty()) continue;
        bool valid = support.has_segment && support.has_start && support.has_end &&
                     support.part_index >= 0 &&
                     static_cast<std::size_t>(support.part_index) < parts.size() &&
                     parts[static_cast<std::size_t>(support.part_index)].is_text;
        if (valid) {
            const auto& part = parts[static_cast<std::size_t>(support.part_index)];
            const std::string_view text = part.text;
            valid = valid_utf8_range(text, support.start, support.end);
            if (valid && support.has_text) {
                valid = text.compare(static_cast<std::size_t>(support.start),
                                     static_cast<std::size_t>(support.end - support.start),
                                     std::string_view(support.text)) == 0;
            }
            if (valid) {
                const std::int64_t block_index = part.block_index;
                for (std::size_t k = 0; k < support.indices.size(); ++k) {
                    const std::int64_t chunk_index = support.indices[k];
                    const std::string path = support.path + ".groundingChunkIndices[" +
                                             std::to_string(k) + "]";
                    if (chunk_index < 0 ||
                        static_cast<std::size_t>(chunk_index) >= chunks.size()) {
                        losses.push_back(ir::Loss{
                            path, "groundingChunkIndices",
                            std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                            std::string(kGroundingChunkIndexDetail)});
                        continue;
                    }
                    const auto& chunk = chunks[static_cast<std::size_t>(chunk_index)];
                    if (!chunk.usable) {
                        losses.push_back(ir::Loss{
                            path, "groundingChunkIndices",
                            std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                            std::string(kGroundingChunkDetail)});
                        continue;
                    }
                    pending.push_back(PendingCitation{
                        static_cast<std::size_t>(support.part_index), block_index, true,
                        static_cast<std::size_t>(chunk_index), support.start, support.end});
                }
                continue;
            }
        }
        losses.push_back(ir::Loss{support.path, "segment",
                                  std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                  std::string(kGroundingSupportRangeDetail)});
    }

    for (std::size_t source_index = 0; source_index < sources.size(); ++source_index) {
        const auto& source = sources[source_index];
        if (!source.has_uri || source.uri.empty()) {
            losses.push_back(ir::Loss{source.path, "uri",
                                      std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                      std::string(kCitationSourceURIDetail)});
            continue;
        }
        if (text_part_indexes.size() != 1) {
            losses.push_back(ir::Loss{source.path, "startIndex",
                                      std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                      std::string(kCitationSourceRangeDetail)});
            continue;
        }
        const std::size_t part_index = text_part_indexes[0];
        const auto& part = parts[part_index];
        const std::string_view text = part.text;
        if (!source.has_start || !source.has_end ||
            !valid_utf8_range(text, source.start, source.end)) {
            losses.push_back(ir::Loss{source.path, "startIndex",
                                      std::string(ir::LOSS_UNSUPPORTED_SEMANTIC),
                                      std::string(kCitationSourceRangeDetail)});
            continue;
        }
        pending.push_back(PendingCitation{
            part_index, part.block_index, false, source_index, source.start, source.end});
    }

    std::map<std::size_t, std::vector<std::int64_t>> offsets_by_part;
    for (const auto& citation : pending) {
        auto& offsets = offsets_by_part[citation.part_index];
        offsets.push_back(citation.start_byte);
        offsets.push_back(citation.end_byte);
    }
    std::map<std::size_t, std::map<std::int64_t, std::int64_t>> scalars_by_part;
    for (auto& [part_index, offsets] : offsets_by_part) {
        std::sort(offsets.begin(), offsets.end());
        offsets.erase(std::unique(offsets.begin(), offsets.end()), offsets.end());
        const std::string_view text = parts[part_index].text;
        std::map<std::int64_t, std::int64_t> scalars;
        std::int64_t scalar = 0;
        std::size_t pos = 0;
        for (const std::int64_t offset : offsets) {
            const auto target = static_cast<std::size_t>(offset);
            for (std::size_t i = pos; i < target; ++i) {
                if ((static_cast<unsigned char>(text[i]) & 0xC0) != 0x80) ++scalar;
            }
            scalars.emplace(offset, scalar);
            pos = target;
        }
        scalars_by_part.emplace(part_index, std::move(scalars));
    }
    std::vector<ir::WebCitation> citations;
    citations.reserve(pending.size());
    for (const auto& citation : pending) {
        const auto& scalars = scalars_by_part.at(citation.part_index);
        std::string url;
        std::string title;
        if (citation.from_chunk) {
            const auto& chunk = chunks[citation.origin_index];
            url = chunk.url;
            title = chunk.title;
        } else {
            auto& source = sources[citation.origin_index];
            url = std::move(source.uri);
            title = std::move(source.title);
        }
        citations.push_back(ir::WebCitation{citation.block_index, std::move(url), std::move(title),
                                            scalars.at(citation.start_byte),
                                            scalars.at(citation.end_byte)});
    }

    std::stable_sort(losses.begin(), losses.end(), [](const ir::Loss& left, const ir::Loss& right) {
        if (left.path != right.path) return left.path < right.path;
        if (left.field != right.field) return left.field < right.field;
        return left.reason < right.reason;
    });
    return WebCitationExtraction{std::move(citations), std::move(losses)};
}

}  // namespace oxa::google::gemini::detail
