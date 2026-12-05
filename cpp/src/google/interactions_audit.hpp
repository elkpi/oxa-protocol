#pragma once

#include "oxa/ir.hpp"
#include "oxa/json.hpp"

#include <initializer_list>

namespace oxa::google::interactions::detail {

inline void audit_unknown(const json::Value& obj, std::initializer_list<const char*> known, const std::string& path, std::vector<ir::Loss>& losses) {
    if (!obj.is_object()) return;
    for (const auto& [key, _] : obj.as_object()) {
        bool allowed = false;
        for (const char* candidate : known) if (key == candidate) { allowed = true; break; }
        if (!allowed) losses.push_back({path.empty() ? key : path + "." + key, key, "unmapped-field", "Interactions " + key + " has no IR equivalent"});
    }
}

}  // namespace oxa::google::interactions::detail
