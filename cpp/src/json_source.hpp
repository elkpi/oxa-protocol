#pragma once

#include <cctype>
#include <charconv>
#include <optional>
#include <string>
#include <vector>

#include "oxa/json.hpp"

namespace oxa::json::detail {

inline bool skip_json_value(std::string_view text, std::size_t& index) {
    while (index < text.size() && std::isspace(static_cast<unsigned char>(text[index]))) ++index;
    if (index >= text.size()) return false;
    const char start = text[index];
    if (start == '"') {
        ++index;
        while (index < text.size()) {
            if (text[index] == '\\') {
                index += 2;
                continue;
            }
            if (text[index] == '"') {
                ++index;
                return true;
            }
            ++index;
        }
        return false;
    }
    if (start == '{' || start == '[') {
        int depth = 0;
        bool in_string = false;
        for (; index < text.size(); ++index) {
            const char ch = text[index];
            if (in_string) {
                if (ch == '\\') {
                    ++index;
                    continue;
                }
                if (ch == '"') in_string = false;
                continue;
            }
            if (ch == '"') {
                in_string = true;
                continue;
            }
            if (ch == '{' || ch == '[') ++depth;
            else if (ch == '}' || ch == ']') {
                --depth;
                if (depth == 0) {
                    ++index;
                    return true;
                }
            }
        }
        return false;
    }
    while (index < text.size() && !std::isspace(static_cast<unsigned char>(text[index])) &&
           text[index] != ',' && text[index] != '}' && text[index] != ']') {
        ++index;
    }
    return true;
}

inline std::optional<std::vector<std::string>> source_object_keys(std::string_view text) {
    std::size_t index = 0;
    auto skip = [&]() {
        while (index < text.size() && std::isspace(static_cast<unsigned char>(text[index]))) ++index;
    };
    skip();
    if (index >= text.size() || text[index] != '{') return std::nullopt;
    ++index;
    skip();
    std::vector<std::string> keys;
    if (index < text.size() && text[index] == '}') return keys;
    while (index < text.size()) {
        skip();
        if (index >= text.size() || text[index] != '"') return std::nullopt;
        ++index;
        std::string key;
        while (index < text.size() && text[index] != '"') {
            if (text[index] == '\\' && index + 1 < text.size()) {
                const char escaped = text[++index];
                key.push_back(escaped == 'n' ? '\n' : escaped == 't' ? '\t' : escaped == 'r' ? '\r' : escaped);
                ++index;
                continue;
            }
            key.push_back(text[index++]);
        }
        if (index >= text.size() || text[index] != '"') return std::nullopt;
        ++index;
        skip();
        if (index >= text.size() || text[index] != ':') return std::nullopt;
        ++index;
        if (!skip_json_value(text, index)) return std::nullopt;
        keys.push_back(std::move(key));
        skip();
        if (index < text.size() && text[index] == ',') {
            ++index;
            continue;
        }
        if (index < text.size() && text[index] == '}') return keys;
        return std::nullopt;
    }
    return std::nullopt;
}

inline std::vector<std::string> ordered_keys(const Value& node) {
    std::vector<std::string> keys;
    if (auto source = source_object_keys(node.raw_slice())) keys = std::move(*source);
    if (!node.is_object()) return keys;
    for (const auto& [key, _] : node.as_object()) {
        bool seen = false;
        for (const std::string& have : keys) {
            if (have == key) {
                seen = true;
                break;
            }
        }
        if (!seen) keys.push_back(key);
    }
    return keys;
}

inline void write_schema_text(std::string& out, const Value& value) {
    const auto token = value.raw_slice();
    if ((value.is_number() || value.is_raw()) && !token.empty()) {
        std::size_t index = 0;
        const bool number = skip_json_value(token, index) && index == token.size() &&
                            (token.front() == '-' || (token.front() >= '0' && token.front() <= '9'));
        if (number) {
            out.append(token);
            return;
        }
    }
    if (value.is_raw()) {
        out += value.as_raw_text();
        return;
    }
    if (value.is_null()) {
        out += "null";
        return;
    }
    if (value.is_bool()) {
        out += value.as_bool() ? "true" : "false";
        return;
    }
    if (value.is_string() || value.is_number()) {
        out += serialize(value);
        return;
    }
    if (value.is_array()) {
        out += '[';
        bool first = true;
        for (const Value& item : value.as_array()) {
            if (!first) out += ',';
            first = false;
            write_schema_text(out, item);
        }
        out += ']';
        return;
    }
    if (value.is_object()) {
        out += '{';
        bool first = true;
        for (const std::string& key : ordered_keys(value)) {
            const Value* child = value.find(key);
            if (child == nullptr) continue;
            if (!first) out += ',';
            first = false;
            out += serialize(Value::string(key));
            out += ':';
            write_schema_text(out, *child);
        }
        out += '}';
    }
}

inline std::string schema_text(const Value& value) {
    std::string out;
    write_schema_text(out, value);
    return out;
}

// Shortest round-trip spelling of a double, matching the serializer's output
// (which appends ".0" to whole-valued doubles such as 7.0).
inline std::string canonical_double(double d) {
    char buffer[64];
    auto result = std::to_chars(buffer, buffer + sizeof(buffer), d);
    std::string text(buffer, static_cast<std::size_t>(result.ptr - buffer));
    if (text.find('.') == std::string::npos && text.find('e') == std::string::npos &&
        text.find('E') == std::string::npos) {
        text += ".0";
    }
    return text;
}

// Prepare an opaque schema for JSON text output while keeping objects usable in
// memory. Integers and doubles whose canonical spelling matches their source
// stay numeric, so in-memory consumers keep typed access; only numbers whose
// source token would be lost by serialization (long decimals, or raw spans)
// retain their verified token. Stale container spans are never replayed here.
inline void copy_span(Value& out, const Value& from) {
    if (!from.raw_slice().empty()) out.set_span(from.span_begin(), from.span_end(), from.source());
}

inline Value preserve_schema_numbers(const Value& value) {
    // A strict plan marks a schema whose verified source should be written
    // back verbatim (N-SC-13). Return the value itself: it stays an object in
    // memory, and serialize replays the slice because the replay flag rides
    // along on the copy. A schema without source text is never marked.
    if (value.replays_source() && !value.raw_slice().empty()) return value;
    if (value.is_object()) {
        Value out = Value::object();
        for (const auto& [key, child] : value.as_object()) {
            out.set(key, preserve_schema_numbers(child));
        }
        copy_span(out, value);
        return out;
    }
    if (value.is_array()) {
        Value out = Value::array();
        for (const auto& child : value.as_array()) {
            out.push_back(preserve_schema_numbers(child));
        }
        return out;
    }
    if (value.is_int()) {
        // -0 is an integer zero whose source token is not "0".
        const auto token = value.raw_slice();
        if (!token.empty() && token != std::to_string(value.as_int())) {
            return Value::raw(std::string(token));
        }
        return value;
    }
    if (value.is_double()) {
        const auto token = value.raw_slice();
        if (token.empty() || canonical_double(value.as_double()) == token) {
            return value;
        }
        return Value::raw(std::string(token));
    }
    if (value.is_raw()) {
        auto preserved = preserve_source(value);
        if (preserved.ok()) return std::move(*preserved);
    }
    return value;
}

}  // namespace oxa::json::detail
