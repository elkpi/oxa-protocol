#pragma once

#include <charconv>

#include "oxa/json.hpp"

namespace oxa::json::detail {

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
inline Value preserve_schema_numbers(const Value& value) {
    if (value.is_object()) {
        Value out = Value::object();
        for (const auto& [key, child] : value.as_object()) {
            out.set(key, preserve_schema_numbers(child));
        }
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
        return value;  // std::to_string round-trips every int64 exactly.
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
