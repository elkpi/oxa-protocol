#pragma once

#include <string>

#include "oxa/json.hpp"
#include "oxa/status.hpp"

namespace oxa::google::gemini::detail {

// N-GM-17 type rules for the retained candidate, shared by response decode
// and streaming chunk decode.
inline Status validate_candidate_fields(const json::Value& candidate) {
    if (const json::Value* value = candidate.find("index");
        value != nullptr && !value->is_null() && !value->is_int()) {
        return oxa::invalid_argument("gemini: candidates[0].index must be an integer");
    }
    static const char* const string_fields[] = {"finishMessage", "continuationToken"};
    for (const char* key : string_fields) {
        if (const json::Value* value = candidate.find(key);
            value != nullptr && !value->is_null() && !value->is_string()) {
            return oxa::invalid_argument(std::string("gemini: candidates[0].") + key +
                                         " must be a string");
        }
    }
    if (const json::Value* value = candidate.find("avgLogprobs");
        value != nullptr && !value->is_null() && !value->is_number()) {
        return oxa::invalid_argument("gemini: candidates[0].avgLogprobs must be a number");
    }
    if (const json::Value* value = candidate.find("tokenCount");
        value != nullptr && !value->is_null() && !value->is_int()) {
        return oxa::invalid_argument("gemini: candidates[0].tokenCount must be an integer");
    }
    return ok_status();
}

}  // namespace oxa::google::gemini::detail
