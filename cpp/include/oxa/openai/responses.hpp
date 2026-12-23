#pragma once

#include <map>
#include <optional>
#include <set>
#include <string>
#include <string_view>
#include <vector>

#include "oxa/ir.hpp"
#include "oxa/schema_dialect.hpp"
#include "oxa/json.hpp"
#include "oxa/modelmap.hpp"
#include "oxa/status.hpp"

namespace oxa::openai::responses {

// Wire constants (spec/11).
inline constexpr std::string_view ROLE_SYSTEM = "system";
inline constexpr std::string_view ROLE_USER = "user";
inline constexpr std::string_view ROLE_ASSISTANT = "assistant";
inline constexpr std::string_view ROLE_DEVELOPER = "developer";

inline constexpr std::string_view TOOL_TYPE_FUNCTION = "function";
inline constexpr std::string_view TOOL_TYPE_CUSTOM = "custom";
inline constexpr std::string_view TOOL_TYPE_APPLY_PATCH = "apply_patch";

inline constexpr std::string_view TOOL_CHOICE_AUTO = "auto";
inline constexpr std::string_view TOOL_CHOICE_NONE = "none";
inline constexpr std::string_view TOOL_CHOICE_REQUIRED = "required";

inline constexpr std::string_view ITEM_TYPE_MESSAGE = "message";
inline constexpr std::string_view ITEM_TYPE_FUNCTION_CALL = "function_call";
inline constexpr std::string_view ITEM_TYPE_FUNCTION_CALL_OUTPUT = "function_call_output";
inline constexpr std::string_view ITEM_TYPE_CUSTOM_TOOL_CALL = "custom_tool_call";
inline constexpr std::string_view ITEM_TYPE_CUSTOM_TOOL_CALL_OUTPUT = "custom_tool_call_output";
inline constexpr std::string_view ITEM_TYPE_APPLY_PATCH_CALL = "apply_patch_call";
inline constexpr std::string_view ITEM_TYPE_APPLY_PATCH_CALL_OUTPUT = "apply_patch_call_output";
inline constexpr std::string_view ITEM_TYPE_REASONING = "reasoning";
inline constexpr std::string_view ITEM_TYPE_WEB_SEARCH_CALL = "web_search_call";
inline constexpr std::string_view ITEM_TYPE_COMPACTION = "compaction";

inline constexpr std::string_view PART_TYPE_INPUT_TEXT = "input_text";
inline constexpr std::string_view PART_TYPE_OUTPUT_TEXT = "output_text";
inline constexpr std::string_view PART_TYPE_INPUT_IMAGE = "input_image";
inline constexpr std::string_view PART_TYPE_INPUT_FILE = "input_file";
inline constexpr std::string_view PART_TYPE_SUMMARY_TEXT = "summary_text";
inline constexpr std::string_view PART_TYPE_REASONING_TEXT = "reasoning_text";

inline constexpr std::string_view STATUS_IN_PROGRESS = "in_progress";
inline constexpr std::string_view STATUS_COMPLETED = "completed";
inline constexpr std::string_view STATUS_INCOMPLETE = "incomplete";
inline constexpr std::string_view STATUS_FAILED = "failed";

inline constexpr std::string_view INCOMPLETE_REASON_MAX_OUTPUT_TOKENS = "max_output_tokens";

inline constexpr std::string_view ERROR_CODE_REFUSAL = "refusal";

inline constexpr std::string_view OBJECT_RESPONSE = "response";

inline constexpr std::string_view EVENT_TYPE_RESPONSE_CREATED = "response.created";
inline constexpr std::string_view EVENT_TYPE_RESPONSE_OUTPUT_ITEM_ADDED = "response.output_item.added";
inline constexpr std::string_view EVENT_TYPE_RESPONSE_OUTPUT_ITEM_DONE = "response.output_item.done";
inline constexpr std::string_view EVENT_TYPE_RESPONSE_CONTENT_PART_ADDED = "response.content_part.added";
inline constexpr std::string_view EVENT_TYPE_RESPONSE_CONTENT_PART_DONE = "response.content_part.done";
inline constexpr std::string_view EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DELTA = "response.output_text.delta";
inline constexpr std::string_view EVENT_TYPE_RESPONSE_OUTPUT_TEXT_DONE = "response.output_text.done";
inline constexpr std::string_view EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_ADDED = "response.reasoning_summary_part.added";
inline constexpr std::string_view EVENT_TYPE_RESPONSE_REASONING_SUMMARY_PART_DONE = "response.reasoning_summary_part.done";
inline constexpr std::string_view EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DELTA = "response.reasoning_summary_text.delta";
inline constexpr std::string_view EVENT_TYPE_RESPONSE_REASONING_SUMMARY_TEXT_DONE = "response.reasoning_summary_text.done";
inline constexpr std::string_view EVENT_TYPE_RESPONSE_REASONING_TEXT_DELTA = "response.reasoning_text.delta";
inline constexpr std::string_view EVENT_TYPE_RESPONSE_REASONING_TEXT_DONE = "response.reasoning_text.done";
inline constexpr std::string_view EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DELTA =
    "response.function_call_arguments.delta";
inline constexpr std::string_view EVENT_TYPE_RESPONSE_FUNCTION_CALL_ARGS_DONE =
    "response.function_call_arguments.done";
inline constexpr std::string_view EVENT_TYPE_RESPONSE_CUSTOM_TOOL_INPUT_DELTA =
    "response.custom_tool_call_input.delta";
inline constexpr std::string_view EVENT_TYPE_RESPONSE_CUSTOM_TOOL_INPUT_DONE =
    "response.custom_tool_call_input.done";
inline constexpr std::string_view EVENT_TYPE_RESPONSE_COMPLETED = "response.completed";
inline constexpr std::string_view EVENT_TYPE_RESPONSE_INCOMPLETE = "response.incomplete";
inline constexpr std::string_view EVENT_TYPE_RESPONSE_FAILED = "response.failed";

struct Options {
    modelmap::Table model_map;
    // spec/19 N-AUD-2: opts request encoding into rendering plain wav/mp3
    // inline audio as the nested input_audio {data, format} object; default
    // off, so inline audio stays an audio_url data URL.
    bool official_audio_output = false;
    // spec/20 §2.2: opt streaming entries into the non-document terminal
    // companion and refusal-content terminal facts; ignored by non-streaming
    // entries.
    bool terminal_facts = false;
    // spec/11 N-R-25: opt the streaming encoder into reporting the target
    // encoding gap for the non-document WebCitation companion on MessageDelta.
    // Off by default.
    bool citations = false;
    // spec/24 N-SC-18: enables the host keyword-subset check on the strict
    // schema encoder; off by default.
    bool host_schema_validation = false;
};

// Non-streaming converters (spec/11 §4).
StatusOr<Conversion<ir::Request>> decode_request(const json::Value& wire,
                                                 const Options& opts = {});
StatusOr<Conversion<ir::Request>> decode_request(std::string_view wire_json,
                                                 const Options& opts = {});

StatusOr<ir::StrictWire> encode_request_strict_schema(const ir::Request& req,
                                                      const Options& opts = {},
                                                      std::string_view schema_fallback_name = {});
StatusOr<Conversion<json::Value>> encode_request(const ir::Request& req,
                                                 const Options& opts = {});

StatusOr<Conversion<ir::Response>> decode_response(const json::Value& wire,
                                                  const Options& opts = {});
StatusOr<Conversion<ir::Response>> decode_response(std::string_view wire_json,
                                                  const Options& opts = {});

// Explicit entries: the same IR response and losses plus a non-document
// terminal companion (spec/11 Extended terminal entries).
StatusOr<ir::TerminalConversion<ir::Response>> decode_response_with_terminal(
    const json::Value& wire, const Options& opts = {});
StatusOr<ir::TerminalConversion<ir::Response>> decode_response_with_terminal(
    std::string_view wire_json, const Options& opts = {});

StatusOr<Conversion<json::Value>> encode_response(const ir::Response& resp,
                                                  const Options& opts = {});

// Explicit encode entry accepting the non-document WebCitation companion
// (spec/11 N-R-25). Default encode reads no companion.
StatusOr<Conversion<json::Value>> encode_response_with_citations(
    const ir::Response& resp, const std::vector<ir::WebCitation>& citations,
    const Options& opts = {});

// Explicit encode entry with a non-document terminal companion; a category
// Responses cannot represent returns std::nullopt plus one response.status
// loss (spec/11 Extended terminal entries).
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
    const std::vector<ir::Loss>& losses() const noexcept { return losses_; }
    const std::optional<ir::Terminal>& terminal() const noexcept { return terminal_; }

private:
    StatusOr<std::vector<ir::Event>> feed_unchecked(const json::Value& event);
    Options opts_;
    std::vector<ir::Loss> losses_;
    bool started_ = false;
    bool terminated_ = false;
    bool flushed_ = false;
    std::string id_;
    std::string model_;
    std::int64_t next_output_index_ = 0;
    std::int64_t next_block_index_ = 0;
    bool item_open_ = false;
    bool skipped_item_ = false;
    std::string item_type_;
    std::string item_id_;
    std::string skipped_call_id_;
    std::int64_t output_index_ = 0;
    std::int64_t next_content_index_ = 0;
    std::int64_t next_summary_index_ = 0;
    bool reasoning_parts_seen_ = false;
    std::string active_member_;
    std::optional<std::string> item_phase_;
    struct PhaseState {
        std::optional<std::string> phase;
        bool unknown_reported = false;
        bool late_reported = false;
    };
    std::map<std::int64_t, PhaseState> item_phases_;
    using PartKey = std::pair<std::string, std::int64_t>;
    std::map<std::int64_t, std::map<PartKey, std::string>> reasoning_parts_;
    Status inspect_reasoning_snapshot(const json::Value& item, std::int64_t output_index,
                                      const std::string& path, const char* label,
                                      std::vector<ir::Loss>& losses,
                                      std::vector<std::pair<PartKey, std::string>>& pending) const;
    struct PendingSkippedPart {
        std::int64_t output_index = 0;
        PartKey key;
        std::string part_type;
    };
    // Terminal snapshot lookup: streamed indexes grouped by native identity
    // plus snapshot identity counts, so a terminal output entry matches a
    // streamed index only when that identity is unique on both sides
    // (spec/20 N-S-11).
    struct TerminalSnapshotLookup {
        std::map<std::pair<std::string, std::string>, std::vector<std::int64_t>> identities;
        std::map<std::pair<std::string, std::string>, int> snapshot_counts;
        std::optional<std::int64_t> streamed_index(const json::Value& item) const;
    };
    TerminalSnapshotLookup terminal_lookup(const json::Value& response) const;
    Status terminal_message_phase_losses(const json::Value& response, std::vector<ir::Loss>& losses) const;
    Status terminal_reasoning_part_losses(const json::Value& response, std::vector<ir::Loss>& losses,
                                          std::vector<PendingSkippedPart>& pending) const;

    struct StreamFunctionCall {
        std::string item_id;
        std::int64_t output_index = 0;
        std::string call_id;
        std::string name;
        std::vector<std::string> fragments;
        bool arguments_done = false;
    };
    std::optional<StreamFunctionCall> function_call_;
    bool tool_use_seen_ = false;

    bool block_open_ = false;
    bool skipped_part_ = false;
    // "content" or "summary" while a skipped part is open, so only the
    // matching done event can close it (spec/20 N-S-3).
    std::string open_skipped_member_;
    // Streamed item identities let a terminal snapshot be matched by id and
    // type rather than array position. Skipped items and parts are keyed by
    // output index; a skipped part also remembers its native type so a reused
    // snapshot position is not absorbed (spec/20 N-S-3).
    struct OutputItemIdentity {
        std::string id;
        std::string kind;
    };
    std::map<std::int64_t, OutputItemIdentity> item_identities_;
    std::set<std::int64_t> skipped_items_;
    std::map<std::int64_t, std::map<PartKey, std::string>> skipped_parts_;
    std::int64_t block_index_ = 0;
    std::int64_t content_index_ = 0;
    bool text_done_ = false;
    bool refusal_seen_ = false;
    std::optional<ir::Terminal> terminal_;

    Status require_started(std::string_view event_type);
    Status require_active_item(const json::Value& ev, std::string_view event_type);
    Status require_function_call(const json::Value& ev, std::string_view event_type);
    std::vector<std::string> absorbed_event_paths(const json::Value& event) const;
    ir::Loss unsupported_item_loss(std::int64_t output_index, std::string_view item_type);
    StatusOr<std::vector<ir::Event>> replay_function_call(const StreamFunctionCall& call);
    struct StreamCustomToolCall {
        std::string item_id; std::int64_t output_index = 0; std::string call_id; std::string name;
        std::string initial_input; std::vector<std::string> fragments; std::optional<std::string> snapshot;
    };
    std::optional<StreamCustomToolCall> custom_tool_call_;
    Status require_custom_tool_call(const json::Value& ev, std::string_view event_type);
    StatusOr<std::vector<ir::Event>> replay_custom_tool_call(const StreamCustomToolCall& call);

    struct StreamApplyPatchCall {
        std::string item_id;
        std::int64_t output_index = 0;
        std::string call_id;
        std::string status;
        json::Value operation;
    };
    std::optional<StreamApplyPatchCall> apply_patch_call_;

    struct StreamApplyPatchResult {
        std::string item_id;
        std::int64_t output_index = 0;
        std::string call_id;
        std::string status;
        std::optional<std::string> output;
    };
    std::optional<StreamApplyPatchResult> apply_patch_result_;

    struct CompletedApplyPatchCall {
        std::string id;
        std::string call_id;
        std::string status;
        json::Value operation;
    };
    std::vector<CompletedApplyPatchCall> completed_apply_patch_calls_;

    struct CompletedApplyPatchResult {
        std::string id;
        std::string call_id;
        std::string status;
        std::optional<std::string> output;
    };
    std::vector<CompletedApplyPatchResult> completed_apply_patch_results_;
};

class StreamEncoder {
public:
    explicit StreamEncoder(Options opts = {});

    StatusOr<Conversion<std::vector<json::Value>>> apply(const ir::Event& event);

private:
    enum class OutputItemKind { Message, Reasoning, Redacted, FunctionCall, CustomToolCall, ApplyPatchCall, ApplyPatchResult, EncryptedContent, WebSearchCall, Compaction };

    struct StreamOutputItem {
        OutputItemKind kind;
        std::string id;
        std::int64_t output_index = 0;
        std::vector<json::Value> summary;
        std::vector<json::Value> content;
        std::int64_t next_summary_index = 0;
        std::int64_t next_content_index = 0;
        std::string phase;
        std::string call_id;
        std::string name;
        std::string namespace_val;
        std::string encrypted_content;
        std::optional<json::Value> web_search_item;
        std::optional<json::Value> compaction_item;
    };

    struct StreamEncodeBlock {
        std::int64_t index = 0;
        OutputItemKind kind;
        std::int64_t content_index = 0;
        std::string text;
        std::string tool_input;
        std::vector<std::string> fragments;
        std::string signature;
        bool reasoning_content = false;
        bool signature_seen = false;
        bool citation_loss_seen = false;
        bool part_signature_reported = false;
        bool part_signature_delta_seen = false;
        std::size_t ordinal = 0;
    };

    Options opts_;
    std::string id_;
    std::string model_;
    bool started_ = false;
    bool delta_ = false;
    bool done_ = false;

    std::int64_t next_block_index_ = 0;
    std::int64_t next_output_index_ = 0;
    std::int64_t next_message_item_ = 0;
    std::int64_t next_function_item_ = 0;
    std::int64_t next_custom_item_ = 0;
    std::int64_t next_reasoning_item_ = 0;
    std::int64_t next_apply_patch_call_item_ = 0;
    std::int64_t next_apply_patch_result_item_ = 0;
    std::optional<ir::Block> active_apply_patch_block_;
    std::optional<StreamOutputItem> active_item_;
    std::optional<StreamEncodeBlock> active_block_;
    std::vector<json::Value> completed_;
    std::size_t event_ordinal_ = 0;
    std::size_t tool_calls_ = 0;

    std::pair<StreamOutputItem, json::Value> open_message_item(std::string_view phase);
    std::pair<StreamOutputItem, json::Value> open_reasoning_item();
    std::pair<StreamOutputItem, json::Value> open_function_call_item(std::string_view call_id, std::string_view name);
    std::pair<StreamOutputItem, json::Value> open_custom_tool_call_item(std::string_view call_id, std::string_view name);
    json::Value close_message_item();
    json::Value close_reasoning_item();
    StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> start_text_block(std::int64_t index, const ir::TextBlock& block, std::size_t ordinal);
    StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> start_redacted_block(std::int64_t index, std::size_t ordinal);
    StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> start_encrypted_content_block(std::int64_t index, const ir::EncryptedContentBlock& block);
    StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> start_web_search_block(std::int64_t index, const ir::WebSearchCallBlock& block);
    StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> stop_web_search_block();
    StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> start_compaction_block(std::int64_t index, const ir::CompactionItemBlock& block);
    StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> stop_compaction_block();
    StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> start_thinking_block(std::int64_t index, const ir::ThinkingBlock& block, std::size_t ordinal);
    StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> start_function_call_block(std::int64_t index, const ir::ToolUseBlock& block);
    StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> start_custom_tool_call_block(std::int64_t index, const ir::CustomToolUseBlock& block);
    StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> start_apply_patch_call_block(std::int64_t index, const ir::ApplyPatchToolUseBlock& block);
    StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> start_apply_patch_result_block(std::int64_t index, const ir::ApplyPatchToolResultBlock& block);
    StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> stop_text_block();
    StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> stop_thinking_block();
    StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> stop_function_call_block();
    StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> stop_custom_tool_call_block();
    StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> stop_apply_patch_call_block();
    StatusOr<std::pair<std::vector<json::Value>, std::vector<ir::Loss>>> stop_apply_patch_result_block();
    StatusOr<std::pair<std::optional<json::Value>, std::vector<ir::Loss>>> terminal(
        const ir::MessageDelta& delta);
};

}  // namespace oxa::openai::responses
