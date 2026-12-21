#pragma once

#include <cstdint>
#include <string_view>
#include <vector>

#include "oxa/ir.hpp"
#include "oxa/json.hpp"
#include "oxa/status.hpp"

namespace oxa::google::gemini::detail {

// One document's retained-candidate metadata; a null pointer means absent.
struct CitationMetadataView {
    const json::Value* grounding = nullptr;
    const json::Value* citation = nullptr;
};

struct CitationPart {
    std::int64_t block_index = -1;
    std::string_view text;
    bool is_text = false;
};

struct WebCitationExtraction {
    std::vector<ir::WebCitation> citations;
    std::vector<ir::Loss> losses;
};

// Applies spec/18 N-GM-63–N-GM-65 to the accumulated metadata documents.
StatusOr<WebCitationExtraction> extract_web_citations(
    const std::vector<CitationMetadataView>& docs,
    const std::vector<CitationPart>& parts);

}  // namespace oxa::google::gemini::detail
