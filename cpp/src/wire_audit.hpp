#pragma once

#include <algorithm>
#include <limits>
#include <map>
#include <optional>
#include <set>
#include <string>
#include <string_view>
#include <tuple>
#include <unordered_map>
#include <vector>
#include "oxa/json.hpp"
#include "oxa/ir.hpp"

namespace oxa::detail {
using AuditFields = std::unordered_map<std::string_view, std::string_view>;
struct AuditVariant {
    std::string_view tag;
    std::unordered_map<std::string_view, std::string_view> cases;
    std::string_view default_shape;
};
struct AuditProfile {
    std::unordered_map<std::string_view, AuditFields> fields;
    std::unordered_map<std::string_view, AuditVariant> variants;
    // Members that are standard for a shape but that the IR does not model;
    // they report unmapped-standard-field (spec/02 §4.1).
    std::map<std::string_view, std::set<std::string_view>> standard = {};
};

inline std::string audit_join(std::string_view path, std::string_view key) {
    return path.empty() ? std::string(key) : std::string(path) + "." + std::string(key);
}

// audit_part_source_path maps a logical `output[i].content[j]` or
// `output[i].summary[j]` path to the `part` member that carries that part on a
// streaming event (spec/20 N-S-3).
inline std::optional<std::string> audit_part_source_path(std::string_view path) {
    if (path.rfind("output[", 0) != 0) return std::nullopt;
    const auto close = path.find(']');
    if (close == std::string_view::npos) return std::nullopt;
    const auto tail = path.substr(close + 1);
    if (tail.rfind(".content[", 0) != 0 && tail.rfind(".summary[", 0) != 0)
        return std::nullopt;
    const auto part_close = tail.find(']');
    if (part_close == std::string_view::npos) return std::nullopt;
    return "part" + std::string(tail.substr(part_close + 1));
}

inline std::vector<ir::Loss> audit_wire(
    const json::Value& root, std::string_view kind, const AuditProfile& profile,
    std::vector<ir::Loss> existing,
    const std::vector<std::string>& absorbed_paths = {},
    const std::map<std::string, std::string_view>& shape_overrides = {}) {
    std::map<std::string, std::size_t> positions;
    // Object-member and array-element positions keyed by parent and member
    // name, so a literal key that spells a nested path cannot collide with the
    // real member (spec/02 §4.1 rule 6).
    std::map<std::pair<std::string, std::string>, std::size_t> members;
    std::set<std::string> dropped;
    for (const auto& loss : existing) {
        if (loss.reason == ir::LOSS_UNSUPPORTED_SEMANTIC) {
            dropped.insert(loss.path);
            // A skipped part is carried as the event's `part` member; absorb
            // its children so an unmodeled field inside the dropped unit does
            // not produce a second loss (spec/02 §4, spec/20 N-S-3).
            if (auto source = audit_part_source_path(loss.path)) dropped.insert(std::move(*source));
        }
        // A parent-level extra_content loss covers the whole extension unit; do
        // not additionally audit its child keys (spec/10 N-CC-18).
        if (loss.field == "extra_content") dropped.insert(loss.path + ".extra_content");
    }
    // Chunk array positions of native units already reported unsupported are
    // absorbed too (spec/20 N-S-10).
    for (const auto& path : absorbed_paths) {
        dropped.insert(path);
        dropped.insert(path + ".extra_content");
    }
    // Audit losses carry the source offset of the member they report; a
    // reconstructed path can collide with a literal key that spells it.
    std::vector<std::pair<ir::Loss, std::size_t>> extra;
    std::size_t fallback = 0;
    const auto position = [&](const json::Value& node) {
        return node.source() ? std::size_t(node.span_begin()) : fallback++;
    };
    if (existing.empty() && absorbed_paths.empty()) {
        // No earlier losses need source positions, so a lightweight walk finds
        // unknown-field losses without building the position/member tables.
        // Each audit loss already carries its own member offset.
        std::string path;
        path.reserve(64);
        const auto walk_extra = [&](const auto& self, const json::Value& node,
                                    std::string_view name) -> void {
            if (name.empty()) return;
            if (name.ends_with("[]")) {
                if (!node.is_array()) return;
                for (std::size_t index = 0; index < node.as_array().size(); ++index) {
                    const std::size_t saved = path.size();
                    path += '[';
                    path += std::to_string(index);
                    path += ']';
                    self(self, node.as_array()[index], name.substr(0, name.size() - 2));
                    path.resize(saved);
                }
                return;
            }
            if (!node.is_object()) return;
            if (!shape_overrides.empty()) {
                if (auto override = shape_overrides.find(path); override != shape_overrides.end()) {
                    name = override->second;
                }
            }
            if (auto variant = profile.variants.find(name); variant != profile.variants.end()) {
                const auto* tag = node.find(variant->second.tag);
                std::string_view next = variant->second.default_shape;
                if (tag != nullptr) {
                    if (!tag->is_string()) return;
                    auto entry = variant->second.cases.find(tag->as_string());
                    if (entry == variant->second.cases.end()) return;
                    next = entry->second;
                }
                if (!next.empty()) self(self, node, next);
                return;
            }
            if (name == "tool") {
                const auto* type_val = node.find("type");
                if (type_val != nullptr && type_val->is_string() && !type_val->as_string().empty() &&
                    type_val->as_string() != "function" && type_val->as_string() != "custom" &&
                    type_val->as_string() != "apply_patch" && type_val->as_string() != "namespace" &&
                    type_val->as_string() != "toolbox") {
                    return;
                }
            }
            auto fields = profile.fields.find(name);
            if (fields == profile.fields.end()) return;
            for (const auto& [key, value] : node.as_object()) {
                const std::size_t saved = path.size();
                if (!path.empty()) path += '.';
                path += key;
                auto found = fields->second.find(key);
                if (found == fields->second.end()) {
                    if (name != "additional_tools_item") {
                        auto std_row = profile.standard.find(name);
                        const bool standard =
                            std_row != profile.standard.end() && std_row->second.contains(key);
                        extra.emplace_back(
                            ir::make_loss(path, key,
                                          standard ? ir::LOSS_UNMAPPED_STANDARD_FIELD
                                                   : ir::LOSS_UNMAPPED_FIELD,
                                          ""),
                            position(value));
                    }
                } else {
                    self(self, value, found->second);
                }
                path.resize(saved);
            }
        };
        walk_extra(walk_extra, root, kind);
        std::map<std::tuple<std::string, std::string, std::string>, std::size_t> audit_order;
        for (auto& [loss, offset] : extra) {
            audit_order.emplace(std::make_tuple(loss.path, loss.field, loss.reason), offset);
            existing.push_back(std::move(loss));
        }
        if (existing.size() > 1) {
            std::stable_sort(existing.begin(), existing.end(),
                             [&](const ir::Loss& left, const ir::Loss& right) {
                                 return audit_order.at(std::make_tuple(
                                            left.path, left.field, left.reason)) <
                                        audit_order.at(std::make_tuple(
                                            right.path, right.field, right.reason));
                             });
        }
        return existing;
    }
    const auto walk = [&](const auto& self, const json::Value& node, std::string_view name,
                          const std::string& path) -> void {
        positions[path] = position(node);
        if (!path.empty() && dropped.contains(path)) return;
        if (name.empty()) return;
        if (name.ends_with("[]")) {
            if (!node.is_array()) return;
            for (std::size_t index = 0; index < node.as_array().size(); ++index) {
                members[{path, "[" + std::to_string(index) + "]"}] =
                    position(node.as_array()[index]);
                self(self, node.as_array()[index], name.substr(0, name.size() - 2),
                     path + "[" + std::to_string(index) + "]");
            }
            return;
        }
        if (!node.is_object()) return;
        if (auto override = shape_overrides.find(path); override != shape_overrides.end()) {
            name = override->second;
        }
        if (auto variant = profile.variants.find(name); variant != profile.variants.end()) {
            const auto* tag = node.find(variant->second.tag);
            std::string_view next = variant->second.default_shape;
            if (tag != nullptr) {
                if (!tag->is_string()) return;
                auto entry = variant->second.cases.find(tag->as_string());
                if (entry == variant->second.cases.end()) return;
                next = entry->second;
            }
            if (!next.empty()) self(self, node, next, path);
            return;
        }
        if (name == "tool") {
            const auto* type_val = node.find("type");
            if (type_val != nullptr && type_val->is_string() && !type_val->as_string().empty() &&
                type_val->as_string() != "function" && type_val->as_string() != "custom" &&
                type_val->as_string() != "apply_patch" && type_val->as_string() != "namespace" &&
                type_val->as_string() != "toolbox") {
                for (const auto& [key, value] : node.as_object()) {
                    positions[audit_join(path, key)] = position(value);
                }
                return;
            }
        }
        auto fields = profile.fields.find(name);
        if (fields == profile.fields.end()) return;
        std::vector<std::pair<const std::string*, const json::Value*>> children;
        for (const auto& [key, value] : node.as_object()) children.emplace_back(&key, &value);
        if (node.source() && std::all_of(children.begin(), children.end(), [&](const auto& child) {
            return child.second->source() == node.source();
        })) {
            std::stable_sort(children.begin(), children.end(), [](const auto& left, const auto& right) {
                return left.second->span_begin() < right.second->span_begin();
            });
        }
        for (const auto& [key, value] : children) {
            const auto child_path = audit_join(path, *key);
            members[{path, *key}] = position(*value);
            auto found = fields->second.find(*key);
            // A literal unknown key may spell a known nested path. Preserve
            // known positions for semantic losses; audit losses carry offsets.
            if (found == fields->second.end()) {
                positions.try_emplace(child_path, position(*value));
                if (name == "additional_tools_item") continue;
                auto std_row = profile.standard.find(name);
                const bool standard =
                    std_row != profile.standard.end() && std_row->second.contains(*key);
                extra.emplace_back(
                    ir::make_loss(child_path, *key,
                                  standard ? ir::LOSS_UNMAPPED_STANDARD_FIELD
                                           : ir::LOSS_UNMAPPED_FIELD,
                                  ""),
                    position(*value));
            } else {
                self(self, *value, found->second, child_path);
            }
        }
    };
    walk(walk, root, kind, "");
    // Lists the source-document paths a logical loss path may anchor at: the
    // path itself, its nested response/delta spellings, and the item/part
    // remappings streaming events use (spec/02 §7).
    const auto source_path_candidates = [&](const std::string& path) {
        std::vector<std::string> candidates{path, audit_join("response", path),
                                            audit_join("delta", path)};
        if (path.starts_with("output[")) {
            auto close = path.find(']');
            if (close != std::string::npos) {
                auto tail = path.substr(close + 1);
                candidates.push_back("item" + tail);
                if (tail.starts_with(".content[") || tail.starts_with(".summary[")) {
                    auto part_close = tail.find(']');
                    if (part_close != std::string::npos)
                        candidates.push_back("part" + tail.substr(part_close + 1));
                }
            }
        }
        auto block = path.find(".content_block");
        if (block != std::string::npos) candidates.push_back(path.substr(block + 1));
        return candidates;
    };
    std::set<std::tuple<std::string, std::string, std::string>> seen;
    for (const auto& loss : existing) seen.emplace(loss.path, loss.field, loss.reason);
    // Audit losses keep the source offset of the member they report; a
    // reconstructed path can collide with a literal key that spells it.
    std::map<std::tuple<std::string, std::string, std::string>, std::size_t> audit_order;
    for (auto& [loss, offset] : extra) {
        if (seen.contains({loss.path, loss.field, loss.reason})) continue;
        audit_order.emplace(std::make_tuple(loss.path, loss.field, loss.reason), offset);
        existing.push_back(std::move(loss));
    }
    const auto order = [&](const ir::Loss& loss) {
        auto audited = audit_order.find(std::make_tuple(loss.path, loss.field, loss.reason));
        if (audited != audit_order.end()) return audited->second;
        const auto candidates = source_path_candidates(loss.path);
        // Only a streaming event nests its payload behind response/delta/
        // item/part aliases. In a request or response document the raw path is
        // the authoritative source position; preferring an alias there lets a
        // literal root key that spells it steal the position (spec/02 §4.1
        // rule 6).
        std::vector<std::size_t> probe;
        if (kind == "event") {
            for (std::size_t index = 1; index < candidates.size(); ++index) probe.push_back(index);
            probe.push_back(0);
        } else {
            for (std::size_t index = 0; index < candidates.size(); ++index) probe.push_back(index);
        }
        const auto node_member = [](const std::string& candidate) {
            if (!candidate.empty() && candidate.back() == ']') {
                auto open = candidate.rfind('[');
                if (open != std::string::npos)
                    return std::make_pair(candidate.substr(0, open), candidate.substr(open));
            }
            auto dot = candidate.rfind('.');
            if (dot != std::string::npos)
                return std::make_pair(candidate.substr(0, dot), candidate.substr(dot + 1));
            return std::make_pair(std::string(), candidate);
        };
        // Structured (parent, member) lookups are collision-free: a literal
        // root key registers under its own tuple, never the real member's, so
        // try them before the string-position fallback (spec/02 §4.1 rule 6).
        for (const auto& candidate : candidates) {
            std::optional<std::pair<std::string, std::string>> field_key;
            if (candidate == loss.field) {
                field_key = std::make_pair(std::string(), loss.field);
            } else {
                const auto suffix = "." + loss.field;
                if (candidate.size() > suffix.size() &&
                    candidate.compare(candidate.size() - suffix.size(), suffix.size(), suffix) == 0) {
                    field_key = std::make_pair(candidate.substr(0, candidate.size() - suffix.size()),
                                               loss.field);
                }
            }
            if (field_key) {
                auto it = members.find(*field_key);
                if (it != members.end()) return it->second;
            }
            if (loss.reason != ir::LOSS_UNSUPPORTED_SEMANTIC) {
                auto field = positions.find(audit_join(candidate, loss.field));
                if (field != positions.end()) return field->second;
            }
            auto node_it = members.find(node_member(candidate));
            if (node_it != members.end()) return node_it->second;
        }
        if (loss.reason != ir::LOSS_UNSUPPORTED_SEMANTIC) {
            for (const auto index : probe) {
                auto field = positions.find(audit_join(candidates[index], loss.field));
                if (field != positions.end()) return field->second;
            }
        }
        for (const auto index : probe) {
            auto found = positions.find(candidates[index]);
            if (found != positions.end()) return found->second;
        }
        return std::numeric_limits<std::size_t>::max();
    };
    std::stable_sort(existing.begin(), existing.end(), [&](const auto& left, const auto& right) {
        return order(left) < order(right);
    });
    return existing;
}
}
