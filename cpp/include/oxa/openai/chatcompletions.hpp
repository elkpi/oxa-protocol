#pragma once

#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <string_view>
#include <unordered_set>
#include <vector>

#include "oxa/ir.hpp"
#include "oxa/schema_dialect.hpp"
#include "oxa/json.hpp"
#include "oxa/modelmap.hpp"
#include "oxa/status.hpp"

namespace oxa::openai::chatcompletions {

// Wire constants (spec/10).
inline constexpr std::string_view ROLE_SYSTEM = "system";
inline constexpr std::string_view ROLE_USER = "user";
inline constexpr std::string_view ROLE_ASSISTANT = "assistant";
inline constexpr std::string_view ROLE_TOOL = "tool";

inline constexpr std::string_view TOOL_TYPE_FUNCTION = "function";

inline constexpr std::string_view CONTENT_PART_TYPE_TEXT = "text";
inline constexpr std::string_view CONTENT_PART_TYPE_IMAGE_URL = "image_url";
inline constexpr std::string_view CONTENT_PART_TYPE_FILE = "file";

inline constexpr std::string_view TOOL_CHOICE_AUTO = "auto";
inline constexpr std::string_view TOOL_CHOICE_NONE = "none";
inline constexpr std::string_view TOOL_CHOICE_REQUIRED = "required";

inline constexpr std::string_view FINISH_REASON_STOP = "stop";
inline constexpr std::string_view FINISH_REASON_LENGTH = "length";
inline constexpr std::string_view FINISH_REASON_CONTENT_FILTER = "content_filter";
inline constexpr std::string_view FINISH_REASON_TOOL_CALLS = "tool_calls";

inline constexpr std::string_view OBJECT_CHAT_COMPLETION = "chat.completion";
inline constexpr std::string_view OBJECT_CHAT_COMPLETION_CHUNK = "chat.completion.chunk";

struct Options {
    modelmap::Table model_map;
    // N-CC-18: opts encode into rendering tool signatures as
    // extra_content.google.thought_signature; default off so standard Chat
    // targets never receive the non-standard field.
    bool gemini_compat_output = false;
    // spec/20 §2.2: opt streaming entries into the non-document terminal
    // companion; ignored by non-streaming entries.
    bool terminal_facts = false;
    // spec/01 §3.10, spec/20 §2.6: explicit signature bindings and source
    // declaration. Off by default; legacy entries are unchanged.
    ir::SignatureOptions signatures;
    // spec/24 N-SC-18: enables the host keyword-subset check on the strict
    // schema encoder; off by default.
    bool host_schema_validation = false;
};

// Non-streaming converters (spec/10 §4).
StatusOr<Conversion<ir::Request>> decode_request(const json::Value& wire,
                                                 const Options& opts = {});
StatusOr<Conversion<ir::Request>> decode_request(std::string_view wire_json,
                                                 const Options& opts = {});

StatusOr<Conversion<json::Value>> encode_request(const ir::Request& req,
                                                 const Options& opts = {});
StatusOr<ir::StrictWire> encode_request_strict_schema(const ir::Request& req,
                                                      const Options& opts = {},
                                                      std::string_view schema_fallback_name = {});

StatusOr<Conversion<ir::Response>> decode_response(const json::Value& wire,
                                                  const Options& opts = {});
StatusOr<Conversion<ir::Response>> decode_response(std::string_view wire_json,
                                                  const Options& opts = {});
// Explicit decode entry that also returns bindings when the compatibility
// channel's origin is declared in opts.signatures.expected_origin
// (spec/10 N-CC-18, spec/01 §3.10).
StatusOr<ir::SignatureConversion<ir::Response>> decode_response_with_signature_bindings(
    const json::Value& wire, const Options& opts = {});
StatusOr<ir::SignatureConversion<ir::Response>> decode_response_with_signature_bindings(
    std::string_view wire_json, const Options& opts = {});

StatusOr<Conversion<json::Value>> encode_response(const ir::Response& resp,
                                                  const Options& opts = {});
// Explicit encode entry accepting the non-document WebCitation companion
// (spec/10 N-CC-19). Default encode reads no companion.
StatusOr<Conversion<json::Value>> encode_response_with_citations(
    const ir::Response& resp, const std::vector<ir::WebCitation>& citations,
    const Options& opts = {});

// Explicit encode entry with a non-document terminal companion; a category
// Chat Completions cannot represent returns std::nullopt plus one
// response.status loss (spec/21).
StatusOr<Conversion<std::optional<json::Value>>> encode_response_with_terminal(
    const ir::Response& resp, const ir::Terminal& terminal,
    const Options& opts = {});

// Streaming converters (spec/20).
class StreamDecoder {
public:
    explicit StreamDecoder(Options opts = {});

    StatusOr<std::vector<ir::Event>> feed(const json::Value& chunk);
    StatusOr<std::vector<ir::Event>> feed(std::string_view wire_json);
    StatusOr<std::vector<ir::Event>> flush();
    // The returned reference reflects the history as of this call; read it
    // again after feeding more chunks (spec/20 §2.1).
    const std::vector<ir::Loss>& losses() const noexcept;
    // Losses that became visible since the previous losses() / losses_since()
    // call, in cumulative source order.
    std::vector<ir::Loss> losses_since();
    // A caller-owned snapshot of closed-block bindings collected so far
    // (spec/20 §2.6). Empty unless signatures.bindings and a valid declared
    // expected_origin are set.
    std::vector<ir::SignatureBinding> signature_bindings() const;

private:
    StatusOr<std::vector<ir::Event>> feed_unchecked(const json::Value& event);
    void finish_tool_extensions(std::size_t before);
    void rebuild_visible() const;
    void push_fresh(std::size_t index, const ir::Loss& loss);
    Options opts_;
    std::vector<ir::Loss> losses_;
    bool started_ = false;
    std::string role_;
    bool thinking_open_ = false;
    std::int64_t thinking_index_ = 0;
    std::string id_;
    std::string model_;
    std::int64_t text_index_ = -1;
    bool text_open_ = false;
    std::string finish_reason_;
    bool finish_seen_ = false;
    bool flushed_ = false;
    std::optional<ir::Usage> usage_;

    struct ToolExtensionOccurrence {
        std::size_t marker = 0;
        std::vector<std::size_t> children;
        ir::Loss parent;
    };
    struct ToolAccum {
        std::int64_t index = -1;
        std::string id;
        bool id_seen = false;
        std::string name;
        std::string arguments;
        // Fragment spans [offset, length) inside `arguments`, in arrival order.
        std::vector<std::pair<std::size_t, std::size_t>> fragment_ranges;
        // Empty means the slot has not bound a tool variant yet (spec/20
        // N-S-10).
        std::string tool_type;
        bool skipped = false;
        std::optional<std::string> signature;
        std::vector<ToolExtensionOccurrence> extensions;
        bool dirty = false;
    };
    struct FeedSnapshot {
        std::size_t losses_size = 0;
        bool started = false;
        std::string role;
        bool thinking_open = false;
        std::int64_t thinking_index = 0;
        std::string id;
        std::string model;
        std::int64_t text_index = -1;
        bool text_open = false;
        std::string finish_reason;
        bool finish_seen = false;
        std::optional<ir::Usage> usage;
        std::size_t resolution_queue_size = 0;
        std::map<std::string, std::int64_t> staged_extensions;
        std::vector<std::string> dropped_paths;
        std::size_t tools_size = 0;
        std::int64_t next_block_index = 0;
        bool capture_identity = false;
        bool capture_usage = false;
    };
    ToolAccum& touch_tool(std::int64_t idx);
    FeedSnapshot take_feed_snapshot(const json::Value& event);
    void restore_feed(const FeedSnapshot& snapshot);

    std::map<std::string, std::int64_t> staged_extensions_;
    std::vector<std::int64_t> resolution_queue_;
    std::vector<bool> hidden_;
    std::vector<std::string> dropped_paths_;
    mutable std::vector<ir::Loss> visible_losses_;
    mutable bool visible_valid_ = true;
    mutable std::shared_ptr<std::mutex> visible_mutex_ = std::make_shared<std::mutex>();
    mutable std::vector<std::pair<std::size_t, ir::Loss>> fresh_;
    mutable std::unordered_set<std::size_t> fresh_seen_;
    std::map<std::int64_t, ToolAccum> tools_;
    std::int64_t next_block_index_ = 0;
    std::optional<ir::SignatureCollector> collector_;
    std::map<std::int64_t, ToolAccum> feed_saved_tools_;
};

class StreamEncoder {
public:
    explicit StreamEncoder(Options opts = {});

    StatusOr<Conversion<std::vector<json::Value>>> apply(const ir::Event& event);

private:
    Options opts_;
    std::string id_;
    std::string model_;
    bool started_ = false;
    bool tool_seen_ = false;
    bool call_blocks_seen_ = false;
    bool ordering_degrade_ = false;
    std::int64_t next_ir_index_ = 0;
    std::size_t next_native_tool_ = 0;

    struct ActiveBlock {
        enum class Kind { Text, Thinking, Redacted, Tool, CustomTool, SkippedCustom, SkippedAtomic } kind;
        std::int64_t index = 0;
        std::string tool_id;
        std::string tool_name;
        std::string tool_input;
        std::vector<std::string> fragments;
        std::size_t native_index = 0;
        bool tool_started = false;
        bool citation_loss_seen = false;
        bool part_signature_reported = false;
        bool part_signature_delta_seen = false;
        std::optional<std::string> signature;
        bool signature_emitted = false;
        bool signature_loss_emitted = false;
    };
    std::optional<ActiveBlock> active_;
    std::vector<json::Value> pending_tools_;
    bool finished_ = false;
    bool done_ = false;
    std::size_t event_ordinal_ = 0;
};

}  // namespace oxa::openai::chatcompletions
