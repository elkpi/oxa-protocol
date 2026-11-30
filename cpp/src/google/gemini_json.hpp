#pragma once

#include <string>
#include <string_view>

namespace oxa::google::gemini::detail {

inline std::string compact_json_text(std::string_view raw) {
    std::string out;
    out.reserve(raw.size());
    bool in_string = false;
    bool escaped = false;
    for (char ch : raw) {
        if (in_string) {
            out.push_back(ch);
            if (escaped) escaped = false;
            else if (ch == '\\') escaped = true;
            else if (ch == '"') in_string = false;
        } else if (ch == '"') {
            in_string = true;
            out.push_back(ch);
        } else if (ch != ' ' && ch != '\t' && ch != '\n' && ch != '\r') {
            out.push_back(ch);
        }
    }
    return out;
}

}  // namespace oxa::google::gemini::detail
