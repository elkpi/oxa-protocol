// Web citation companion validation (spec/01 §4.3).

#include "oxa/ir.hpp"

#include <cstddef>
#include <string>
#include <string_view>
#include <vector>

namespace oxa::ir {
namespace {

std::size_t code_point_length(std::string_view text) {
    std::size_t count = 0;
    for (const unsigned char byte : text) {
        if ((byte & 0xC0) != 0x80) ++count;
    }
    return count;
}

}  // namespace

Status validate_web_citation(const WebCitation& citation) {
    if (citation.block_index < 0) {
        return invalid_argument("ir: web citation block index must be non-negative");
    }
    if (citation.url.empty()) {
        return invalid_argument("ir: web citation URL cannot be empty");
    }
    if (citation.start_index < 0 || citation.end_index <= citation.start_index) {
        return invalid_argument("ir: web citation range must satisfy 0 <= start < end");
    }
    return ok_status();
}

Status validate_web_citations(const std::vector<Block>& blocks,
                              const std::vector<WebCitation>& citations) {
    for (const auto& citation : citations) {
        OXA_RETURN_IF_ERROR(validate_web_citation(citation));
        if (static_cast<std::size_t>(citation.block_index) >= blocks.size()) {
            return invalid_argument("ir: web citation block index " +
                                    std::to_string(citation.block_index) +
                                    " is out of range");
        }
        const auto* text =
            std::get_if<TextBlock>(&blocks[static_cast<std::size_t>(citation.block_index)]);
        if (text == nullptr) {
            return invalid_argument("ir: web citation block " +
                                    std::to_string(citation.block_index) +
                                    " is not a text block");
        }
        if (static_cast<std::size_t>(citation.end_index) > code_point_length(text->text)) {
            return invalid_argument("ir: web citation range is out of bounds");
        }
    }
    return ok_status();
}

}  // namespace oxa::ir
