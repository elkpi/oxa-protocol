#pragma once

#include "oxa/json.hpp"

namespace oxa::json::detail {

// Prepare an opaque schema for JSON text output while keeping objects usable in
// memory. Each number retains its own verified token, including after edits to
// neighbouring values; stale container spans are never replayed here.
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
    if (value.is_number() || value.is_raw()) {
        auto preserved = preserve_source(value);
        if (preserved.ok()) return std::move(*preserved);
    }
    return value;
}

}  // namespace oxa::json::detail
