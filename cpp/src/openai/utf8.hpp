#pragma once

#include <cstddef>
#include <string_view>

namespace oxa::openai {

inline bool is_valid_utf8(std::string_view text) {
    for (std::size_t i = 0; i < text.size();) {
        const auto lead = static_cast<unsigned char>(text[i++]);
        if (lead < 0x80) continue;
        if (lead < 0xC2 || lead > 0xF4) return false;
        const std::size_t count = lead < 0xE0 ? 1 : lead < 0xF0 ? 2 : 3;
        if (count > text.size() - i) return false;
        const auto first = static_cast<unsigned char>(text[i]);
        // Reject overlong encodings, surrogates, and values above U+10FFFF.
        if ((lead == 0xE0 && first < 0xA0) || (lead == 0xED && first > 0x9F) ||
            (lead == 0xF0 && first < 0x90) || (lead == 0xF4 && first > 0x8F)) {
            return false;
        }
        const auto end = i + count;
        while (i < end) {
            const auto byte = static_cast<unsigned char>(text[i++]);
            if (byte < 0x80 || byte > 0xBF) return false;
        }
    }
    return true;
}

}  // namespace oxa::openai
