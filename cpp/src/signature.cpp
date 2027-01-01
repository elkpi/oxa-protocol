// Signature origin bindings and the checked request gate (spec/01 §3.10,
// spec/02 §4.3, spec/20 §2.6).

#include "oxa/ir.hpp"

#include <algorithm>
#include <cstdint>
#include <map>
#include <set>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

namespace oxa::ir {
namespace {

const std::optional<std::string>* host_signature(const Block& block) {
    if (const auto* text = std::get_if<TextBlock>(&block)) return &text->signature;
    if (const auto* thinking = std::get_if<ThinkingBlock>(&block)) return &thinking->signature;
    if (const auto* call = std::get_if<ToolUseBlock>(&block)) return &call->signature;
    return nullptr;
}

// Builds a record for any supported host, including unsigned starts that may
// later receive a signature delta (spec/20 §2.6).
std::optional<SignatureBinding> signature_record(std::string_view origin, SignatureRef ref,
                                                 const Block& block) {
    SignatureBinding binding;
    binding.origin = std::string(origin);
    binding.ref = ref;
    if (std::holds_alternative<TextBlock>(block)) {
        binding.block_type = std::string(BLOCK_TYPE_TEXT);
    } else if (std::holds_alternative<ThinkingBlock>(block)) {
        binding.block_type = std::string(BLOCK_TYPE_THINKING);
    } else if (const auto* call = std::get_if<ToolUseBlock>(&block)) {
        if (call->id.empty() || call->name.empty()) return std::nullopt;
        binding.block_type = std::string(BLOCK_TYPE_TOOL_USE);
        binding.call_id = call->id;
        binding.call_fingerprint = call_fingerprint(call->name, call->input);
    } else {
        return std::nullopt;
    }
    const auto* signature = host_signature(block);
    if (signature != nullptr && signature->has_value() && !(*signature)->empty()) {
        binding.signature_fingerprint = signature_fingerprint(**signature);
    }
    return binding;
}

struct PairKind {
    std::string kind;
    std::string id;
    bool running = false;
    bool operator==(const PairKind& other) const {
        return kind == other.kind && id == other.id;
    }
};

}  // namespace

bool is_signature_origin(std::string_view origin) {
    return origin == SIGNATURE_ORIGIN_ANTHROPIC ||
           origin == SIGNATURE_ORIGIN_GENERATE_CONTENT ||
           origin == SIGNATURE_ORIGIN_INTERACTIONS;
}

std::string SignatureRef::block_path() const {
    if (message_index == -1) {
        return "content[" + std::to_string(block_index) + "]";
    }
    return "messages[" + std::to_string(message_index) + "].content[" +
           std::to_string(block_index) + "]";
}

SignatureBinding SignatureBinding::at(SignatureRef position) const {
    SignatureBinding moved = *this;
    moved.ref = position;
    return moved;
}

bool SignatureBinding::matches(SignatureRef position, const Block& block) const {
    const auto current = bind_signature(origin, position, block);
    return current.has_value() && *current == *this;
}

std::string signature_fingerprint(std::string_view signature) {
    std::uint64_t hash = 0xcbf29ce484222325ULL;
    for (const unsigned char byte : signature) {
        hash ^= byte;
        hash *= 0x100000001b3ULL;
    }
    static constexpr char kHex[] = "0123456789abcdef";
    std::string out(16, '0');
    for (int i = 15; i >= 0; --i) {
        out[static_cast<std::size_t>(i)] = kHex[hash & 0xF];
        hash >>= 4;
    }
    return out;
}

std::string call_fingerprint(std::string_view name, std::string_view input) {
    std::string buffer;
    buffer.reserve(name.size() + 1 + input.size());
    buffer.append(name);
    buffer.push_back('\0');
    buffer.append(input);
    return signature_fingerprint(buffer);
}

std::optional<SignatureBinding> bind_signature(std::string_view origin, SignatureRef ref,
                                               const Block& block) {
    if (!is_signature_origin(origin) || ref.message_index < -1 || ref.block_index < 0) {
        return std::nullopt;
    }
    const auto* signature = host_signature(block);
    if (signature == nullptr || !signature->has_value() || (*signature)->empty()) {
        return std::nullopt;
    }
    auto binding = signature_record(origin, ref, block);
    if (!binding.has_value() || binding->signature_fingerprint.empty()) {
        return std::nullopt;
    }
    return binding;
}

std::vector<SignatureBinding> response_signature_bindings(const Response& response,
                                                          std::string_view origin) {
    std::vector<SignatureBinding> bindings;
    if (!is_signature_origin(origin)) return bindings;
    for (std::size_t index = 0; index < response.content.size(); ++index) {
        auto binding = bind_signature(origin, response_signature_ref(static_cast<std::int64_t>(index)),
                                      response.content[index]);
        if (binding.has_value()) bindings.push_back(std::move(*binding));
    }
    return bindings;
}

Status validate_tool_pairs(const Request& request) {
    std::vector<PairKind> pending;
    std::map<std::string, std::string> open;
    for (std::size_t index = 0; index < request.messages.size(); ++index) {
        const auto& message = request.messages[index];
        std::vector<PairKind> calls;
        std::vector<PairKind> results;
        for (const auto& block : message.content) {
            if (const auto* call = std::get_if<ToolUseBlock>(&block)) {
                calls.push_back(PairKind{"function", call->id});
            } else if (const auto* call = std::get_if<CustomToolUseBlock>(&block)) {
                calls.push_back(PairKind{"custom", call->id});
            } else if (const auto* call = std::get_if<ApplyPatchToolUseBlock>(&block)) {
                calls.push_back(PairKind{"apply_patch", call->id});
            } else if (const auto* result = std::get_if<ToolResultBlock>(&block)) {
                results.push_back(PairKind{"function", result->tool_use_id,
                                          result->status == TOOL_RESULT_STATUS_RUNNING});
            } else if (const auto* result = std::get_if<CustomToolResultBlock>(&block)) {
                results.push_back(PairKind{"custom", result->tool_use_id,
                                          result->status == TOOL_RESULT_STATUS_RUNNING});
            } else if (const auto* result = std::get_if<ApplyPatchToolResultBlock>(&block)) {
                results.push_back(PairKind{"apply_patch", result->tool_use_id});
            }
        }
        if (!calls.empty() && message.role != ROLE_ASSISTANT) {
            return invalid_argument("ir: tool calls require assistant role (INV-3)");
        }
        std::vector<std::string> seen;
        for (const auto& call : calls) {
            if (call.id.empty() ||
                std::find(seen.begin(), seen.end(), call.id) != seen.end()) {
                return invalid_argument("ir: duplicate or empty call id (INV-3)");
            }
            seen.push_back(call.id);
        }
        if (!results.empty() || !pending.empty()) {
            const std::string prefix = "ir: messages[" + std::to_string(index) + "] ";
            if (message.role != ROLE_USER) {
                return invalid_argument(prefix + "tool results do not match preceding calls (INV-3)");
            }
            std::vector<bool> answered(pending.size(), false);
            std::size_t answer_order = 0;
            std::set<std::string> seen_late;
            for (const auto& r : results) {
                std::size_t match = pending.size();
                for (std::size_t pi = 0; pi < pending.size(); ++pi) {
                    if (pending[pi].id == r.id) {
                        match = pi;
                        break;
                    }
                }
                if (match < pending.size()) {
                    if (answered[match]) {
                        return invalid_argument(prefix + "duplicate tool result for call \"" + r.id + "\" (INV-3)");
                    }
                    if (pending[match].kind != r.kind || match < answer_order) {
                        return invalid_argument(prefix + "tool result identity/type/order mismatch (INV-3)");
                    }
                    answered[match] = true;
                    answer_order = match + 1;
                    if (r.running) open[r.id] = r.kind;
                    continue;
                }
                auto it = open.find(r.id);
                if (it == open.end() || seen_late.count(r.id) != 0) {
                    return invalid_argument(prefix + "orphan tool result for call \"" + r.id + "\" (INV-3)");
                }
                if (it->second != r.kind) {
                    return invalid_argument(prefix + "tool result identity/type/order mismatch (INV-3)");
                }
                seen_late.insert(r.id);
                if (!r.running) open.erase(it);
            }
            for (bool a : answered) {
                if (!a) {
                    return invalid_argument(prefix + "tool results do not match preceding calls (INV-3)");
                }
            }
        }
        pending = std::move(calls);
    }
    if (!pending.empty()) {
        return invalid_argument("ir: tool calls require following results (INV-3)");
    }
    return ok_status();
}

bool has_running_tool_results(const Request& request) {
    for (const auto& message : request.messages) {
        for (const auto& block : message.content) {
            if (const auto* tr = std::get_if<ToolResultBlock>(&block)) {
                if (tr->status == TOOL_RESULT_STATUS_RUNNING) return true;
            } else if (const auto* ctr = std::get_if<CustomToolResultBlock>(&block)) {
                if (ctr->status == TOOL_RESULT_STATUS_RUNNING) return true;
            }
        }
    }
    return false;
}

Status validate_async_tool_pairing(const Request& request) {
    for (const auto& message : request.messages) {
        for (const auto& block : message.content) {
            if (const auto* tr = std::get_if<ToolResultBlock>(&block)) {
                if (!tr->status.empty()) return validate_tool_pairs(request);
            } else if (const auto* ctr = std::get_if<CustomToolResultBlock>(&block)) {
                if (!ctr->status.empty()) return validate_tool_pairs(request);
            }
        }
    }
    return ok_status();
}

Status validate_custom_conversation(const Request& request) {
    bool has_custom = false;
    bool has_status = false;
    for (const auto& message : request.messages) {
        for (const auto& block : message.content) {
            if (std::holds_alternative<CustomToolUseBlock>(block) ||
                std::holds_alternative<CustomToolResultBlock>(block) ||
                std::holds_alternative<ApplyPatchToolUseBlock>(block) ||
                std::holds_alternative<ApplyPatchToolResultBlock>(block)) {
                has_custom = true;
            } else if (const auto* tr = std::get_if<ToolResultBlock>(&block)) {
                if (!tr->status.empty()) has_status = true;
            }
        }
    }
    if (!has_custom && !has_status) return ok_status();
    bool valid_first = !request.messages.empty() && request.messages[0].role == ROLE_USER;
    if (!request.messages.empty() && request.messages[0].role == ROLE_ASSISTANT) {
        for (const auto& block : request.messages[0].content) {
            if (std::holds_alternative<WebSearchCallBlock>(block)) valid_first = true;
        }
    }
    if (!valid_first) {
        return invalid_argument("ir: first message must be user or assistant web search history (INV-2)");
    }
    return validate_tool_pairs(request);
}

SignatureGate::Resolution SignatureGate::resolve(const SignatureRef& ref, const Block& block,
                                                const std::string& block_path) const {
    const auto* signature_opt = host_signature(block);
    const std::string signature =
        signature_opt != nullptr && signature_opt->has_value() ? **signature_opt : std::string();
    if (signature.empty() || !active) {
        return Resolution{signature, std::nullopt};
    }
    const auto it = bindings.find(std::make_pair(ref.message_index, ref.block_index));
    const SignatureBinding* binding = it == bindings.end() ? nullptr : &it->second;
    const bool bound = binding != nullptr;
    const std::string origin =
        bound ? binding->origin : (declared ? expected : std::string());
    std::string detail;
    if (!bound && !declared) {
        detail = "signature origin is not verified for target \"" + target_name + "\"";
    } else if (origin != target) {
        const std::string rendered = is_signature_origin(origin) ? origin : "unknown";
        detail = "signature origin \"" + rendered + "\" is not accepted by target \"" +
                 target_name + "\"";
    } else if (bound && !binding->matches(ref, block)) {
        detail = "signature binding does not match this block";
    } else {
        return Resolution{signature, std::nullopt};
    }
    return Resolution{
        "", Loss{block_path + ".signature", "signature", std::string(LOSS_UNMAPPED_FIELD),
                 std::move(detail)}};
}

StatusOr<SignatureGate> make_signature_gate(std::string_view target,
                                            std::string_view target_name,
                                            const std::vector<SignatureBinding>& bindings,
                                            const std::optional<std::string>& declaration) {
    std::string required;
    if (target_name == "gemini" || target_name == "chatcompletions") {
        required = std::string(SIGNATURE_ORIGIN_GENERATE_CONTENT);
    } else if (target_name == "anthropic") {
        required = std::string(SIGNATURE_ORIGIN_ANTHROPIC);
    } else if (target_name == "interactions") {
        required = std::string(SIGNATURE_ORIGIN_INTERACTIONS);
    }
    if (required.empty() || std::string(target) != required) {
        return invalid_argument("ir: invalid signature target");
    }
    SignatureGate gate;
    gate.active = true;
    gate.target = std::string(target);
    gate.target_name = std::string(target_name);
    gate.declared = declaration.has_value();
    gate.expected = declaration.value_or("");
    for (const auto& binding : bindings) {
        if (binding.ref.message_index < 0 || binding.ref.block_index < 0) {
            return invalid_argument("ir: invalid request signature position");
        }
        const auto key = std::make_pair(binding.ref.message_index, binding.ref.block_index);
        if (gate.bindings.find(key) != gate.bindings.end()) {
            return invalid_argument(
                "ir: duplicate signature binding at messages[" +
                std::to_string(binding.ref.message_index) + "].content[" +
                std::to_string(binding.ref.block_index) + "]");
        }
        gate.bindings.emplace(key, binding);
    }
    return gate;
}

StatusOr<SignatureGate> request_signature_gate(const Request& request, std::string_view target,
                                               std::string_view target_name,
                                               const SignatureOptions& options) {
    if (!options.enabled()) return SignatureGate{};
    OXA_RETURN_IF_ERROR(validate_tool_pairs(request));
    const std::vector<SignatureBinding> empty;
    const auto& bindings = options.bindings.has_value() ? *options.bindings : empty;
    return make_signature_gate(target, target_name, bindings, options.expected_origin);
}

StatusOr<SignatureGate> signature_gate_for(const Request& request, std::string_view target,
                                           std::string_view target_name,
                                           const SignatureOptions& options,
                                           const SignatureGate* prepared_gate) {
    if (prepared_gate != nullptr) return *prepared_gate;
    return request_signature_gate(request, target, target_name, options);
}

SignatureCollector::SignatureCollector(std::string origin) : origin_(std::move(origin)) {}

StatusOr<SignatureCollector> make_signature_collector(std::string origin) {
    if (!is_signature_origin(origin)) {
        return invalid_argument("ir: invalid signature origin");
    }
    return SignatureCollector(std::move(origin));
}

std::vector<SignatureBinding> SignatureCollector::bindings() const { return closed_; }

void SignatureCollector::observe(const std::vector<Event>& events) {
    if (!is_signature_origin(origin_)) return;
    for (const auto& event : events) {
        if (const auto* start = std::get_if<ContentBlockStart>(&event)) {
            pending_ = signature_record(origin_, response_signature_ref(start->index), start->block);
        } else if (const auto* delta = std::get_if<ContentBlockDelta>(&event)) {
            const auto* sig = std::get_if<SignatureDelta>(&delta->delta);
            if (sig != nullptr && !sig->signature.empty() && pending_.has_value() &&
                pending_->ref == response_signature_ref(delta->index) &&
                pending_->signature_fingerprint.empty()) {
                pending_->signature_fingerprint = signature_fingerprint(sig->signature);
            }
        } else if (const auto* stop = std::get_if<ContentBlockStop>(&event)) {
            if (pending_.has_value() && pending_->ref == response_signature_ref(stop->index) &&
                !pending_->signature_fingerprint.empty()) {
                closed_.push_back(*pending_);
            }
            pending_.reset();
        }
    }
}

}  // namespace oxa::ir
