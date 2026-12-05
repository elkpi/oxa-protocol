#pragma once

#include <optional>
#include <string>
#include <string_view>
#include <vector>

#include "oxa/ir.hpp"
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
};

// Non-streaming converters (spec/10 §4).
StatusOr<Conversion<ir::Request>> decode_request(const json::Value& wire,
                                                 const Options& opts = {});
StatusOr<Conversion<ir::Request>> decode_request(std::string_view wire_json,
                                                 const Options& opts = {});

StatusOr<Conversion<json::Value>> encode_request(const ir::Request& req,
                                                 const Options& opts = {});

StatusOr<Conversion<ir::Response>> decode_response(const json::Value& wire,
                                                  const Options& opts = {});
StatusOr<Conversion<ir::Response>> decode_response(std::string_view wire_json,
                                                  const Options& opts = {});

StatusOr<Conversion<json::Value>> encode_response(const ir::Response& resp,
                                                  const Options& opts = {});

// Streaming converters (spec/20).
class StreamDecoder {
public:
    explicit StreamDecoder(Options opts = {});

    StatusOr<std::vector<ir::Event>> feed(const json::Value& chunk);
    StatusOr<std::vector<ir::Event>> feed(std::string_view wire_json);
    StatusOr<std::vector<ir::Event>> flush();
    const std::vector<ir::Loss>& losses() const noexcept { return losses_; }

private:
    StatusOr<std::vector<ir::Event>> feed_unchecked(const json::Value& event);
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

    struct ToolAccum {
        std::int64_t index = -1;
        std::string id;
        std::string name;
        std::string arguments;
        std::vector<std::string> fragments;
        std::string tool_type = "function";
        std::optional<std::string> signature;
        bool ec_loss_seen = false;
    };
    std::map<std::int64_t, ToolAccum> tools_;
    std::int64_t next_block_index_ = 0;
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
