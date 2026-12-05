#pragma once

#include "oxa/ir.hpp"
#include "oxa/json.hpp"

#include <algorithm>
#include <limits>
#include <map>

namespace oxa::google::detail {

// Places losses at their source locations (spec/02 §4). Losses without a
// source span keep their collection order.
inline void order_losses_by_source(const json::Value& wire, std::vector<ir::Loss>& losses) {
    if (!wire.source() || losses.size() < 2) return;
    std::map<std::pair<std::string, std::string>, std::size_t> positions;
    const auto visit = [&](const auto& self, const json::Value& node, const std::string& path) -> void {
        positions.emplace(std::make_pair(path, std::string{}), node.span_begin());
        if (node.is_object()) {
            for (const auto& [key, child] : node.as_object()) {
                const std::string child_path = path.empty() ? key : path + "." + key;
                positions.emplace(std::make_pair(child_path, key), child.span_begin());
                self(self, child, child_path);
            }
        } else if (node.is_array()) {
            for (std::size_t i = 0; i < node.as_array().size(); ++i)
                self(self, node.as_array()[i], path + "[" + std::to_string(i) + "]");
        }
    };
    visit(visit, wire, "");
    std::stable_sort(losses.begin(), losses.end(), [&](const ir::Loss& left, const ir::Loss& right) {
        const auto position = [&](const ir::Loss& loss) {
            if (loss.reason != ir::LOSS_UNSUPPORTED_SEMANTIC) {
                auto field = positions.find({loss.path, loss.field});
                if (field != positions.end()) return field->second;
            }
            auto node = positions.find({loss.path, ""});
            return node == positions.end() ? std::numeric_limits<std::size_t>::max() : node->second;
        };
        return position(left) < position(right);
    });
}

}  // namespace oxa::google::detail
