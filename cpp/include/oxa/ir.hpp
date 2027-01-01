// oxa intermediate representation (spec/01).
//
// The IR is the hub of the conversion architecture: every converter either
// produces IR (face -> IR) or consumes it (IR -> face); no converter between
// two faces exists. The JSON shape of every type here is defined normatively
// by spec/schema/ir.schema.json (INV-9); the canonical codec lives in ir.cpp.

#pragma once

#include <cstdint>
#include <map>
#include <optional>
#include <stdexcept>
#include <string>
#include <string_view>
#include <variant>
#include <type_traits>
#include <vector>

#include "oxa/json.hpp"

namespace oxa::ir {

// ---- constants (spec/01, spec/02) ----------------------------------------

inline constexpr std::string_view SPEC_VERSION = "0.3.0";
inline constexpr std::string_view LEGACY_SPEC_VERSION = "0.1.0";

inline constexpr std::string_view REASONING_EFFORT_MINIMAL = "minimal";
inline constexpr std::string_view REASONING_EFFORT_LOW = "low";
inline constexpr std::string_view REASONING_EFFORT_MEDIUM = "medium";
inline constexpr std::string_view REASONING_EFFORT_HIGH = "high";
inline constexpr std::string_view REASONING_EFFORT_XHIGH = "xhigh";
inline constexpr std::string_view REASONING_EFFORT_MAX = "max";

inline constexpr std::string_view NATIVE_SOURCE_ANTHROPIC = "anthropic";
inline constexpr std::string_view NATIVE_SOURCE_OPENAI = "openai";
inline constexpr std::string_view NATIVE_KIND_THINKING_MODE = "thinking_mode";
inline constexpr std::string_view NATIVE_KIND_THINKING_BUDGET = "thinking_budget";
inline constexpr std::string_view NATIVE_KIND_THINKING_DISPLAY = "thinking_display";
inline constexpr std::string_view NATIVE_KIND_OUTPUT_EFFORT = "output_effort";
inline constexpr std::string_view NATIVE_KIND_CACHE_CONTROL = "cache_control";
inline constexpr std::string_view NATIVE_KIND_CONTEXT_MANAGEMENT = "context_management";
inline constexpr std::string_view NATIVE_KIND_DEFER_LOADING = "defer_loading";
inline constexpr std::string_view NATIVE_KIND_DOCUMENT_TITLE = "document_title";
inline constexpr std::string_view NATIVE_KIND_DOCUMENT_CONTEXT = "document_context";
inline constexpr std::string_view NATIVE_KIND_DOCUMENT_CITATIONS = "document_citations";
inline constexpr std::string_view NATIVE_KIND_CONTAINER = "container";
inline constexpr std::string_view NATIVE_KIND_EAGER_INPUT_STREAMING = "eager_input_streaming";
inline constexpr std::string_view NATIVE_KIND_STORE = "store";
inline constexpr std::string_view NATIVE_KIND_STREAM = "stream";
inline constexpr std::string_view NATIVE_KIND_STREAM_OPTIONS = "stream_options";
inline constexpr std::string_view NATIVE_KIND_MAX_COMPLETION_TOKENS = "max_completion_tokens";
inline constexpr std::string_view NATIVE_KIND_TOP_K = "top_k";
inline constexpr std::string_view NATIVE_KIND_DISABLE_PARALLEL_TOOL_USE = "disable_parallel_tool_use";
inline constexpr std::string_view NATIVE_KIND_PROMPT_CACHE_KEY = "prompt_cache_key";
inline constexpr std::string_view NATIVE_KIND_PROMPT_CACHE_OPTIONS = "prompt_cache_options";
inline constexpr std::string_view NATIVE_KIND_PROMPT_CACHE_BREAKPOINT = "prompt_cache_breakpoint";
inline constexpr std::string_view NATIVE_KIND_RESUMPTION = "resumption";

inline constexpr std::string_view RESUMPTION_LOSS_DETAIL =
    "Anthropic resumption token has no equivalent on the target face";
inline constexpr std::string_view RESUMPTION_DECODE_LOSS_DETAIL =
    "Anthropic resumption has no IR equivalent";
inline constexpr std::string_view RESUMPTION_UNKNOWN_TYPE_LOSS_DETAIL =
    "unknown Anthropic resumption type preserved as written";
inline constexpr std::string_view INCOMPLETE_CONTENT_LOSS_DETAIL =
    "Anthropic incomplete_content is view-only and has no IR equivalent";

inline constexpr std::string_view CACHE_CONTROL_LOSS_DETAIL =
    "anthropic-native cache breakpoint; the target face has no cache_control representation";

inline constexpr std::string_view RESPONSES_CONTEXT_MANAGEMENT_LOSS_DETAIL =
    "Responses context_management has no equivalent on the target face";

inline constexpr std::string_view PROMPT_CACHE_KEY_LOSS_DETAIL =
    "Anthropic Messages has no prompt_cache_key parameter; prompt cache key is dropped";

inline constexpr std::string_view PROMPT_CACHE_OPTIONS_LOSS_DETAIL =
    "Anthropic Messages has no prompt_cache_options parameter; prompt cache options are dropped";

inline constexpr std::string_view PROMPT_CACHE_BREAKPOINT_LOSS_DETAIL =
    "Anthropic Messages has no prompt_cache_breakpoint parameter; prompt cache breakpoint is dropped";

// Cross-face omission text for a Responses compaction checkpoint (spec/11
// N-R-22). It MUST NOT contain the ciphertext.
inline constexpr std::string_view WEB_SEARCH_HISTORY_LOSS_DETAIL =
    "Anthropic web_search history cannot be represented on the target face";

inline constexpr std::string_view COMPACTION_ITEM_LOSS_DETAIL =
    "Responses compaction item cannot be represented on the target face";

inline constexpr std::string_view DEFER_LOADING_LOSS_DETAIL =
    "deferred tool loading is a provider-side context-assembly instruction; the tool definition is unchanged and loads up front when the target has no tool search";

inline constexpr std::string_view EAGER_INPUT_STREAMING_LOSS_DETAIL =
    "target does not preserve eager tool input streaming semantics";

inline constexpr std::string_view STREAM_OPTIONS_LOSS_DETAIL =
    "target does not emit the requested final usage chunk";

inline constexpr std::string_view DOCUMENT_TITLE_LOSS_DETAIL =
    "anthropic-native document title; the target face has no document representation";
inline constexpr std::string_view DOCUMENT_CONTEXT_LOSS_DETAIL =
    "anthropic-native document context; the target face has no document representation";
inline constexpr std::string_view DOCUMENT_CITATIONS_LOSS_DETAIL =
    "anthropic-native document citations; citations alter response semantics and the target face has no document representation";
inline constexpr std::string_view ENCRYPTED_CONTENT_LOSS_DETAIL =
    "responses encrypted reasoning replay state; the target face cannot preserve this block";

inline constexpr std::string_view ROLE_USER = "user";
inline constexpr std::string_view ROLE_ASSISTANT = "assistant";

inline constexpr std::string_view BLOCK_TYPE_TEXT = "text";
inline constexpr std::string_view BLOCK_TYPE_THINKING = "thinking";
inline constexpr std::string_view BLOCK_TYPE_REDACTED_THINKING = "redacted_thinking";
inline constexpr std::string_view BLOCK_TYPE_ENCRYPTED_CONTENT = "encrypted_content";
inline constexpr std::string_view BLOCK_TYPE_IMAGE = "image";
inline constexpr std::string_view BLOCK_TYPE_DOCUMENT = "document";
inline constexpr std::string_view BLOCK_TYPE_AUDIO = "audio";
inline constexpr std::string_view BLOCK_TYPE_WEB_SEARCH_CALL = "web_search_call";
inline constexpr std::string_view BLOCK_TYPE_COMPACTION_ITEM = "compaction_item";
inline constexpr std::string_view BLOCK_TYPE_SERVER_TOOL_USE = "server_tool_use";
inline constexpr std::string_view BLOCK_TYPE_WEB_SEARCH_TOOL_RESULT = "web_search_tool_result";
inline constexpr std::string_view BLOCK_TYPE_TOOL_USE = "tool_use";
inline constexpr std::string_view BLOCK_TYPE_TOOL_RESULT = "tool_result";
inline constexpr std::string_view BLOCK_TYPE_CUSTOM_TOOL_USE = "custom_tool_use";
inline constexpr std::string_view BLOCK_TYPE_CUSTOM_TOOL_RESULT = "custom_tool_result";
inline constexpr std::string_view BLOCK_TYPE_REFUSAL = "refusal";
inline constexpr std::string_view BLOCK_TYPE_TOOL_REFERENCE = "tool_reference";

inline constexpr std::string_view TOOL_CHOICE_AUTO = "auto";
inline constexpr std::string_view TOOL_CHOICE_ANY = "any";
inline constexpr std::string_view TOOL_CHOICE_TOOL = "tool";
inline constexpr std::string_view TOOL_CHOICE_NONE = "none";

inline constexpr std::string_view STOP_END_TURN = "end_turn";
inline constexpr std::string_view STOP_MAX_TOKENS = "max_tokens";
inline constexpr std::string_view STOP_STOP_SEQUENCE = "stop_sequence";
inline constexpr std::string_view STOP_TOOL_USE = "tool_use";
inline constexpr std::string_view STOP_REFUSAL = "refusal";
inline constexpr std::string_view STOP_OTHER = "other";

inline constexpr std::string_view EVENT_TYPE_MESSAGE_START = "message_start";
inline constexpr std::string_view EVENT_TYPE_CONTENT_BLOCK_START = "content_block_start";
inline constexpr std::string_view EVENT_TYPE_CONTENT_BLOCK_DELTA = "content_block_delta";
inline constexpr std::string_view EVENT_TYPE_CONTENT_BLOCK_STOP = "content_block_stop";
inline constexpr std::string_view EVENT_TYPE_MESSAGE_DELTA = "message_delta";
inline constexpr std::string_view EVENT_TYPE_MESSAGE_DONE = "message_done";

inline constexpr std::string_view DELTA_TYPE_TEXT_DELTA = "text_delta";
inline constexpr std::string_view DELTA_TYPE_INPUT_JSON_DELTA = "input_json_delta";
inline constexpr std::string_view DELTA_TYPE_THINKING_DELTA = "thinking_delta";
inline constexpr std::string_view DELTA_TYPE_SIGNATURE_DELTA = "signature_delta";
inline constexpr std::string_view DELTA_TYPE_CUSTOM_TOOL_INPUT_DELTA = "custom_tool_input_delta";
inline constexpr std::string_view DELTA_TYPE_CITATION_DELTA = "citation_delta";

inline constexpr std::string_view LOSS_UNMAPPED_FIELD = "unmapped-field";
inline constexpr std::string_view LOSS_UNMAPPED_STANDARD_FIELD = "unmapped-standard-field";
inline constexpr std::string_view LOSS_UNMAPPED_VALUE = "unmapped-value";
inline constexpr std::string_view LOSS_UNSUPPORTED_SEMANTIC = "unsupported-semantic";
inline constexpr std::string_view LOSS_DEGRADED = "degraded";

inline constexpr std::string_view TOOL_TYPE_APPLY_PATCH = "apply_patch";
inline constexpr std::string_view BLOCK_TYPE_APPLY_PATCH_TOOL_USE = "apply_patch_tool_use";
inline constexpr std::string_view BLOCK_TYPE_APPLY_PATCH_TOOL_RESULT = "apply_patch_tool_result";

inline constexpr std::string_view APPLY_PATCH_CALL_STATUS_IN_PROGRESS = "in_progress";
inline constexpr std::string_view APPLY_PATCH_CALL_STATUS_COMPLETED = "completed";

inline constexpr std::string_view APPLY_PATCH_RESULT_STATUS_COMPLETED = "completed";
inline constexpr std::string_view APPLY_PATCH_RESULT_STATUS_FAILED = "failed";
inline constexpr std::string_view TOOL_RESULT_STATUS_RUNNING = "running";
inline constexpr std::string_view TOOL_RESULT_STATUS_COMPLETED = "completed";
inline constexpr std::string_view TOOL_RESULT_STATUS_FAILED = "failed";

inline constexpr std::string_view APPLY_PATCH_OP_CREATE_FILE = "create_file";
inline constexpr std::string_view APPLY_PATCH_OP_DELETE_FILE = "delete_file";
inline constexpr std::string_view APPLY_PATCH_OP_UPDATE_FILE = "update_file";

// ---- native request options (spec/15) -------------------------------------

struct NativeOmission {
    std::string field;
    std::string reason;
    std::optional<std::string> detail;
};

struct NativeProjection {
    std::string origin;  // "budget" | "explicit"
    std::string effort;  // "minimal", "low", "medium", "high", "xhigh", "max"
};

struct NativeAnnotation {
    std::string source;
    std::string kind;
    std::string value;  // opaque JSON text
    std::optional<NativeOmission> omission;
    std::optional<NativeProjection> projection;
};

struct Tool {
    std::string name;
    std::string description;  // empty means absent
    bool has_description = false;
    json::Value input_schema;
    std::string type = "function";
    std::optional<json::Value> format;
    std::vector<NativeAnnotation> native;
    std::optional<std::string> source;
    std::optional<std::string> definition;
    std::optional<bool> strict;
};


// Ordered changes in the tool inventory (spec/01 §3.9).
struct ToolChangeRef {
    std::string type;
    std::string name;
    std::string server_name;
    json::Value extra = json::Value::object();
};
struct ToolChange {
    std::string op;
    std::optional<Tool> tool;
    std::optional<ToolChangeRef> ref;
    std::vector<NativeAnnotation> native;
    json::Value extra = json::Value::object();
    json::Value tool_extra = json::Value::object();
    json::Value definition_extra = json::Value::object();
};
struct ToolChangePart {
    std::string type;
    std::string text;
    std::optional<ToolChange> change;
    std::vector<NativeAnnotation> native;
};
struct ToolChangeGroup {
    std::size_t message_index = 0;
    std::int64_t content_index = -1;
    std::vector<ToolChangePart> parts;
    std::optional<std::string> id;
    json::Value extra = json::Value::object();
};
struct CompactionBlock {
    // nullopt = missing; Value::null() = explicit failed compaction.
    std::optional<json::Value> content;
    std::optional<std::string> encrypted_content;
    std::optional<std::string> signature;
    std::optional<std::vector<ToolChange>> tool_changes;
    std::vector<NativeAnnotation> native;
    json::Value extra = json::Value::object();
};

// ---- blocks (spec/01 §3.4) ------------------------------------------------

// A citation reference attached to a TextBlock (since 2.4.11). `value` is the
// canonical citation JSON object (char_location, page_location,
// content_block_location, web_search_result_location, or
// search_result_location) serialized as opaque text.
struct TextCitation {
    std::string source;
    std::string value;  // canonical citation JSON object text
};

struct TextBlock {
    std::string text;
    std::optional<std::vector<TextCitation>> citations;
    std::optional<std::string> logprobs;  // raw JSON text (INV-1); output-side only
    // Opaque provider signature (spec/01 §3.4; since 3.4.0). Carried verbatim.
    std::optional<std::string> signature;
    std::vector<NativeAnnotation> native;
    std::string role;
    std::optional<std::string> phase;

    TextBlock() = default;
    explicit TextBlock(std::string t, std::vector<NativeAnnotation> nat = {})
        : text(std::move(t)), native(std::move(nat)) {}
};

struct ThinkingBlock {
    std::string thinking;
    std::optional<std::string> signature;
    std::vector<NativeAnnotation> native;
    std::optional<std::string> kind;

    ThinkingBlock() = default;
    ThinkingBlock(std::string th, std::optional<std::string> sig = std::nullopt, std::vector<NativeAnnotation> nat = {})
        : thinking(std::move(th)), signature(std::move(sig)), native(std::move(nat)) {}
};

// Encrypted thinking replay state (spec/01 §3.4). `data` is opaque: oxa never
// inspects or transforms it.
struct RedactedThinkingBlock {
    std::string data;
    std::vector<NativeAnnotation> native;

    RedactedThinkingBlock() = default;
    explicit RedactedThinkingBlock(std::string d, std::vector<NativeAnnotation> nat = {})
        : data(std::move(d)), native(std::move(nat)) {}
};

struct EncryptedContentBlock {
    std::string data;
    std::vector<NativeAnnotation> native;

    EncryptedContentBlock() = default;
    explicit EncryptedContentBlock(std::string d, std::vector<NativeAnnotation> nat = {})
        : data(std::move(d)), native(std::move(nat)) {}
};

struct ImageBlock {
    std::optional<std::string> media_type;
    std::optional<std::string> data;
    std::optional<std::string> url;
    std::vector<NativeAnnotation> native;

    ImageBlock() = default;
    ImageBlock(std::optional<std::string> mt, std::optional<std::string> dt, std::optional<std::string> u, std::vector<NativeAnnotation> nat = {})
        : media_type(std::move(mt)), data(std::move(dt)), url(std::move(u)), native(std::move(nat)) {}
};

struct DocumentBlock {
    std::optional<std::string> media_type;
    std::optional<std::string> data;
    std::optional<std::string> url;
    std::optional<std::string> file_id;
    // Plain text is not base64 and must not be stored in data (N-AN-16).
    std::optional<std::string> text;
    std::optional<std::string> content_text;
    std::vector<struct BlockHolder> content;
    std::vector<NativeAnnotation> native;

    // Defined after BlockHolder. An in-class constructor would instantiate
    // vector<BlockHolder> while BlockHolder is still incomplete, which libc++
    // rejects.
    DocumentBlock();
    DocumentBlock(std::optional<std::string> mt, std::optional<std::string> dt, std::optional<std::string> u, std::optional<std::string> fid = std::nullopt, std::vector<NativeAnnotation> nat = {});
};

struct AudioSource {
    std::string type;
    std::optional<std::string> media_type;
    std::optional<std::string> data;
    std::optional<std::string> provider;
    std::optional<std::string> reference_type;
    std::optional<std::string> value;
};

struct AudioBlock {
    AudioSource source;
    std::vector<NativeAnnotation> native;

    AudioBlock() = default;
    explicit AudioBlock(AudioSource src, std::vector<NativeAnnotation> nat = {})
        : source(std::move(src)), native(std::move(nat)) {}
};

// ToolUseBlock input is raw JSON text carried opaquely: converters MUST NOT
// parse or re-serialize it on any conversion path (INV-1).
struct ToolUseBlock {
    std::string id;
    std::string name;
    std::string input;
    // Opaque provider signature (spec/01 §3.4; since 3.4.0). Carried verbatim.
    std::optional<std::string> signature;
    std::vector<NativeAnnotation> native;

    ToolUseBlock() = default;
    ToolUseBlock(std::string i, std::string n, std::string inp, std::vector<NativeAnnotation> nat = {})
        : id(std::move(i)), name(std::move(n)), input(std::move(inp)), native(std::move(nat)) {}
};

struct ToolResultBlock {
    std::string tool_use_id;
    std::vector<struct BlockHolder> content;  // filled below via Block alias
    bool is_error = false;
    std::vector<NativeAnnotation> native;
    std::string status;

    ToolResultBlock();
    ToolResultBlock(std::string tid, std::vector<struct BlockHolder> c, bool err = false, std::vector<NativeAnnotation> nat = {});
};

struct CustomToolUseBlock {
    std::string id;
    std::string name;
    std::string input;
    std::vector<NativeAnnotation> native;

    CustomToolUseBlock() = default;
    CustomToolUseBlock(std::string i, std::string n, std::string inp, std::vector<NativeAnnotation> nat = {})
        : id(std::move(i)), name(std::move(n)), input(std::move(inp)), native(std::move(nat)) {}
};

struct CustomToolResultBlock {
    std::string tool_use_id;
    std::variant<std::string, std::vector<struct BlockHolder>> output;
    std::vector<NativeAnnotation> native;
    std::string status;

    CustomToolResultBlock();
    CustomToolResultBlock(std::string tid, std::variant<std::string, std::vector<struct BlockHolder>> out, std::vector<NativeAnnotation> nat = {});
};

struct CreateFileOperation {
    std::string path;
    std::string diff;
};

struct DeleteFileOperation {
    std::string path;
};

struct UpdateFileOperation {
    std::string path;
    std::string diff;
};

using ApplyPatchOperation = std::variant<CreateFileOperation, DeleteFileOperation, UpdateFileOperation>;

struct ApplyPatchToolUseBlock {
    std::string id;
    std::string status;
    ApplyPatchOperation operation;
    std::vector<NativeAnnotation> native;

    ApplyPatchToolUseBlock() = default;
    ApplyPatchToolUseBlock(std::string i, std::string st, ApplyPatchOperation op, std::vector<NativeAnnotation> nat = {})
        : id(std::move(i)), status(std::move(st)), operation(std::move(op)), native(std::move(nat)) {}
};

struct ApplyPatchToolResultBlock {
    std::string tool_use_id;
    std::string status;
    std::optional<std::string> output;
    std::vector<NativeAnnotation> native;

    ApplyPatchToolResultBlock() = default;
    ApplyPatchToolResultBlock(std::string tid, std::string st, std::optional<std::string> out = std::nullopt, std::vector<NativeAnnotation> nat = {})
        : tool_use_id(std::move(tid)), status(std::move(st)), output(std::move(out)), native(std::move(nat)) {}
};

struct WebSearchCallBlock {
    std::string id;
    std::string status;
    json::Value action;
    json::Value extra = json::Value::object();
};

// Responses compaction checkpoint (spec/11 N-R-22). The ciphertext stays
// opaque and MUST NOT appear in a loss detail. Not an Anthropic CompactionBlock.
struct CompactionItemBlock {
    std::string encrypted_content;
    std::string id;
    std::string created_by;
};

// Anthropic provider-hosted web_search history (spec/12 N-AN-23). `input`,
// `content`, and `caller` are canonical compact JSON text and stay opaque.
struct ServerToolUseBlock {
    std::string id;
    std::string name = "web_search";
    std::string input;
    std::optional<std::string> caller;
    std::vector<NativeAnnotation> native;
};

struct WebSearchToolResultBlock {
    std::string tool_use_id;
    std::string content;
    std::optional<std::string> caller;
    std::vector<NativeAnnotation> native;
};

struct RefusalBlock {
    std::string refusal;
    std::optional<std::string> category;
    std::vector<NativeAnnotation> native;
    std::optional<std::string> phase;

    RefusalBlock() = default;
    RefusalBlock(std::string ref, std::optional<std::string> cat = std::nullopt, std::vector<NativeAnnotation> nat = {})
        : refusal(std::move(ref)), category(std::move(cat)), native(std::move(nat)) {}
};

struct ToolReferenceBlock {
    std::string tool_name;
    std::vector<NativeAnnotation> native;

    ToolReferenceBlock() = default;
    explicit ToolReferenceBlock(std::string tname, std::vector<NativeAnnotation> nat = {})
        : tool_name(std::move(tname)), native(std::move(nat)) {}
};

using Block = std::variant<TextBlock, ThinkingBlock, RedactedThinkingBlock, EncryptedContentBlock, ImageBlock, DocumentBlock, AudioBlock,
                           ToolUseBlock, ToolResultBlock,
                           CustomToolUseBlock, CustomToolResultBlock,
                           ApplyPatchToolUseBlock, ApplyPatchToolResultBlock, WebSearchCallBlock, RefusalBlock, ToolReferenceBlock, CompactionBlock,
                           CompactionItemBlock, ServerToolUseBlock, WebSearchToolResultBlock>;

struct BlockHolder {
    Block block;
};

inline DocumentBlock::DocumentBlock() = default;
inline DocumentBlock::DocumentBlock(std::optional<std::string> mt, std::optional<std::string> dt, std::optional<std::string> u, std::optional<std::string> fid, std::vector<NativeAnnotation> nat)
    : media_type(std::move(mt)), data(std::move(dt)), url(std::move(u)), file_id(std::move(fid)), native(std::move(nat)) {}

inline ToolResultBlock::ToolResultBlock() = default;
inline ToolResultBlock::ToolResultBlock(std::string tid, std::vector<struct BlockHolder> c, bool err, std::vector<NativeAnnotation> nat)
    : tool_use_id(std::move(tid)), content(std::move(c)), is_error(err), native(std::move(nat)) {}

inline CustomToolResultBlock::CustomToolResultBlock() = default;
inline CustomToolResultBlock::CustomToolResultBlock(std::string tid, std::variant<std::string, std::vector<struct BlockHolder>> out, std::vector<NativeAnnotation> nat)
    : tool_use_id(std::move(tid)), output(std::move(out)), native(std::move(nat)) {}

using SystemBlock = TextBlock;

// ---- request components (spec/01 §3) ---------------------------------------

struct Message {
    std::string role;
    std::vector<Block> content;
};


struct ToolChoice {
    std::string mode;
    std::optional<std::string> name;
    std::optional<std::string> tool_type;
    std::optional<bool> disable_parallel;

    ToolChoice() = default;
    ToolChoice(std::string m, std::optional<std::string> n = std::nullopt, std::optional<std::string> tt = std::nullopt, std::optional<bool> dp = std::nullopt)
        : mode(std::move(m)), name(std::move(n)), tool_type(std::move(tt)), disable_parallel(dp) {}
};

struct ResponseFormat {
    std::string type;
    std::string name;
    std::optional<std::string> description;
    std::optional<json::Value> schema;
    std::optional<bool> strict;
};

// None means absent; absent and zero/empty are distinct states (spec/01 §3.7).
struct Params {
    std::optional<double> temperature;
    std::optional<double> top_p;
    std::optional<std::int64_t> max_tokens;
    std::optional<std::vector<std::string>> stop_sequences;
    std::optional<std::string> reasoning_effort;
    std::optional<std::string> verbosity;
    std::optional<ResponseFormat> response_format;
    std::optional<bool> logprobs;
    std::optional<std::int64_t> top_logprobs;
};

// One Responses compaction checkpoint placed relative to request messages
// (spec/11 N-R-22). `after_message` -1 emits the item before every message.
struct CompactionItem {
    std::string encrypted_content;
    std::string id;
    std::string created_by;
    std::int64_t after_message = -1;
};

struct Request {
    std::string model;
    std::vector<Message> messages;
    std::vector<SystemBlock> system;
    std::optional<std::vector<Tool>> tools;
    std::optional<ToolChoice> tool_choice;
    std::optional<Params> params;
    std::optional<std::map<std::string, std::string>> metadata;
    std::vector<NativeAnnotation> native;
    std::vector<ToolChangeGroup> tool_change_groups;
    std::vector<CompactionItem> compaction_items;
};

// ---- response (spec/01 §4) -------------------------------------------------

struct CacheWriteTokensDetails {
    std::optional<std::int64_t> ttl_30m_tokens;
    std::optional<std::int64_t> ttl_12h_tokens;
};

struct InputTokensDetails {
    std::int64_t cached_tokens = 0;
    std::optional<std::int64_t> cache_write_tokens;
    std::optional<CacheWriteTokensDetails> cache_write_tokens_details;

    InputTokensDetails() = default;
    explicit InputTokensDetails(std::int64_t cached) : cached_tokens(cached) {}
};

struct OutputTokensDetails {
    std::int64_t reasoning_tokens = 0;
};

struct Usage {
    std::int64_t input_tokens = 0;
    std::int64_t output_tokens = 0;
    std::optional<std::int64_t> cache_read_input_tokens;
    std::optional<std::int64_t> cache_creation_input_tokens;
    std::optional<InputTokensDetails> input_tokens_details;
    std::optional<OutputTokensDetails> output_tokens_details;

    Usage() = default;
    Usage(std::int64_t input, std::int64_t output,
          std::optional<std::int64_t> cache_read = std::nullopt,
          std::optional<std::int64_t> cache_creation = std::nullopt,
          std::optional<InputTokensDetails> input_details = std::nullopt,
          std::optional<OutputTokensDetails> output_details = std::nullopt)
        : input_tokens(input),
          output_tokens(output),
          cache_read_input_tokens(cache_read),
          cache_creation_input_tokens(cache_creation),
          input_tokens_details(input_details),
          output_tokens_details(output_details) {}
};

// Shared structural validation and omission reporting for standard fields.
Status validate_block_standard_fields(const Block& block, std::string_view path);
Status validate_usage(const Usage& usage);
std::vector<Loss> phase_omissions(std::string path, const std::optional<std::string>& phase);
std::vector<Loss> thinking_kind_omissions(std::string path, const std::optional<std::string>& kind);
std::vector<Loss> cache_write_details_omissions(const Usage& usage);
std::vector<Loss> cache_write_usage_omissions(const Usage& usage);

struct Resumption {
    std::string type;
    std::optional<std::string> token;  // empty string is present; nullopt is absent
};

struct Response {
    std::string id;
    std::string model;
    std::vector<Block> content;
    std::string stop_reason;
    std::optional<std::string> stop_sequence;  // only when stop_reason is stop_sequence
    Usage usage;
    std::optional<Resumption> resumption = std::nullopt;
};

// ---- terminal companion (spec/01 §4.1) --------------------------------------
//
// Non-document companion data returned only by explicit response entries. It
// is never an IR document field and never appears in IR JSON.

inline constexpr std::string_view TERMINAL_COMPLETED = "completed";
inline constexpr std::string_view TERMINAL_REQUIRES_ACTION = "requires_action";
inline constexpr std::string_view TERMINAL_INCOMPLETE = "incomplete";
inline constexpr std::string_view TERMINAL_FAILED = "failed";
inline constexpr std::string_view TERMINAL_CANCELLED = "cancelled";
inline constexpr std::string_view TERMINAL_BUDGET_EXCEEDED = "budget_exceeded";
inline constexpr std::string_view TERMINAL_REFUSAL = "refusal";

struct Terminal {
    std::string category;               // closed set of TERMINAL_* values
    std::optional<std::string> native;  // recognized source token; empty when none
};

// Explicit decode result: the same value and losses as the default entry plus
// a non-document terminal companion.
template <typename T>
struct TerminalConversion {
    T value;
    std::optional<Terminal> terminal;
    std::vector<Loss> losses;
};

// ---- web citation companion (spec/01 §4.3) ----------------------------------
//
// Non-document companion data returned only by explicit response entries. It
// is never an IR document field and never appears in IR JSON.

struct WebCitation {
    std::int64_t block_index = 0;  // bound TextBlock index in Response.content
    std::string url;               // native-provided, never synthesized
    std::string title;             // empty when the native source has no title
    std::int64_t start_index = 0;  // inclusive Unicode scalar offset
    std::int64_t end_index = 0;    // exclusive Unicode scalar offset
};

// Explicit decode result: the same value and losses as the default entry plus
// the non-document web citation companion.
template <typename T>
struct CitationConversion {
    T value;
    std::vector<WebCitation> citations;
    std::vector<Loss> losses;
};

Status validate_web_citation(const WebCitation& citation);
Status validate_web_citations(const std::vector<Block>& blocks,
                              const std::vector<WebCitation>& citations);

// Tool-call block forms present in content. `any` covers all three forms;
// `function_like` covers ordinary and custom calls; `function` only ordinary
// calls.
struct ToolCallPresence {
    bool any = false;
    bool function_like = false;
    bool function = false;
};

ToolCallPresence classify_tool_calls(const std::vector<Block>& blocks);
Status validate_terminal(const Terminal& terminal, std::string_view stop_reason);
Loss terminal_not_encodable_loss(const Terminal& terminal);
// validate_usage is shared across the standard-fields and terminal sections;
// its single declaration lives with the standard-field helpers above.
StatusOr<std::int64_t> derived_usage_total(std::int64_t input_tokens,
                                           std::int64_t output_tokens);

// ---- streaming events (spec/01 §5) ------------------------------------------

struct TextDelta {
    std::string text;
};

// InputJsonDelta partial_json is raw JSON text (INV-1): never parsed or
// re-serialized; concatenation of all fragments of a block is the block input.
struct InputJsonDelta {
    std::string partial_json;
};

struct CustomToolInputDelta { std::string text; };

struct ThinkingDelta {
    std::string text;
};

struct SignatureDelta {
    std::string signature;
};

struct CitationDelta {
    TextCitation citation;
};

using Delta = std::variant<TextDelta, InputJsonDelta, ThinkingDelta, SignatureDelta, CustomToolInputDelta, CitationDelta>;

struct MessageStart {
    std::string id;
    std::string model;
};

struct ContentBlockStart {
    std::int64_t index = 0;
    Block block;
};

struct ContentBlockDelta {
    std::int64_t index = 0;
    Delta delta;
};

struct ContentBlockStop {
    std::int64_t index = 0;
};

struct MessageDelta {
    std::string stop_reason;
    std::optional<std::string> stop_sequence;
    Usage usage;
    // Non-document terminal companion (spec/01 §4.1, spec/20 §2.2). Never
    // serialized by dump_event and never read by a default encoder.
    std::optional<Terminal> terminal = std::nullopt;
    // Non-document web citation companion (spec/01 §4.3). Never serialized by
    // dump_event and never read by a default encoder.
    std::vector<WebCitation> citations = {};
    // Optional opaque Anthropic resumption token (spec/12 N-AN-25).
    std::optional<Resumption> resumption = std::nullopt;
};

struct MessageDone {};

using Event = std::variant<MessageStart, ContentBlockStart, ContentBlockDelta, ContentBlockStop,
                           MessageDelta, MessageDone>;

// ---- signature origin bindings (spec/01 §3.10, spec/02 §4.3, spec/20 §2.6) --
//
// Bindings are caller-held companion data: they never serialize into IR
// documents or events and carry fingerprints rather than signature bytes.

inline constexpr std::string_view SIGNATURE_ORIGIN_ANTHROPIC = "anthropic";
inline constexpr std::string_view SIGNATURE_ORIGIN_GENERATE_CONTENT = "generate_content";
inline constexpr std::string_view SIGNATURE_ORIGIN_INTERACTIONS = "interactions";

bool is_signature_origin(std::string_view origin);

// The original IR position of a signed block. Response positions use
// message_index == -1; request positions use >= 0.
struct SignatureRef {
    std::int64_t message_index = 0;
    std::int64_t block_index = 0;

    bool operator==(const SignatureRef& other) const noexcept {
        return message_index == other.message_index && block_index == other.block_index;
    }
    bool operator!=(const SignatureRef& other) const noexcept { return !(*this == other); }

    // The original IR path used by per-block loss reports.
    std::string block_path() const;
};

inline SignatureRef response_signature_ref(std::int64_t block_index) {
    return SignatureRef{-1, block_index};
}
inline SignatureRef request_signature_ref(std::int64_t message_index,
                                          std::int64_t block_index) {
    return SignatureRef{message_index, block_index};
}

// Caller-held companion data for one signed block (spec/01 §3.10). The
// fingerprints are change checks within a trusted caller context; they do not
// authenticate anything.
struct SignatureBinding {
    std::string origin;
    SignatureRef ref;
    std::string block_type;
    std::string call_id;
    std::string call_fingerprint;
    std::string signature_fingerprint;

    // Moves a copy of this binding without refreshing any fingerprint.
    SignatureBinding at(SignatureRef position) const;
    // Checks exact position, block type, signature and the complete call.
    bool matches(SignatureRef position, const Block& block) const;

    bool operator==(const SignatureBinding& other) const {
        return origin == other.origin && ref == other.ref &&
               block_type == other.block_type && call_id == other.call_id &&
               call_fingerprint == other.call_fingerprint &&
               signature_fingerprint == other.signature_fingerprint;
    }
    bool operator!=(const SignatureBinding& other) const { return !(*this == other); }
};

// FNV-1a 64 over the exact UTF-8 bytes, as 16 lower-case hex digits.
std::string signature_fingerprint(std::string_view signature);
// Hashes the tool name, one NUL byte, and the exact input text.
std::string call_fingerprint(std::string_view name, std::string_view input);
// Records the caller-asserted protocol for a signed host block; nullopt for
// invalid positions, unknown origins, unknown hosts and unsigned blocks.
std::optional<SignatureBinding> bind_signature(std::string_view origin, SignatureRef ref,
                                               const Block& block);
std::vector<SignatureBinding> response_signature_bindings(const Response& response,
                                                          std::string_view origin);
// Validates INV-3/4 tool pairing before checked replay (spec/01 §3.10).
Status validate_tool_pairs(const Request& request);
// INV-3a: whether any tool result carries status "running".
bool has_running_tool_results(const Request& request);
// INV-3a: pair-check only when at least one result carries a status.
Status validate_async_tool_pairing(const Request& request);
// Custom/apply-patch or any tool-result status triggers INV-3 pairing.
Status validate_custom_conversation(const Request& request);

// Explicit signature options shared by the faces. Setting bindings (even an
// empty vector) selects checked request encoding and opts a stream decoder
// into closed-block binding collection. expected_origin declares the protocol
// of unbound request signatures; on a Chat Completions compatibility stream it
// also supplies the origin of collected bindings.
struct SignatureOptions {
    std::optional<std::vector<SignatureBinding>> bindings;
    std::optional<std::string> expected_origin;

    bool enabled() const noexcept { return bindings.has_value() || expected_origin.has_value(); }
};

// Resolves exact request positions only. An inactive gate leaves default
// conversion untouched.
struct SignatureGate {
    struct Resolution {
        std::string signature;
        std::optional<Loss> loss;
    };

    bool active = false;
    std::string target;
    std::string target_name;
    bool declared = false;
    std::string expected;
    std::map<std::pair<std::int64_t, std::int64_t>, SignatureBinding> bindings;

    Resolution resolve(const SignatureRef& ref, const Block& block,
                       const std::string& block_path) const;
};

// Validates the target, binding positions and duplicates (structural errors).
StatusOr<SignatureGate> make_signature_gate(std::string_view target,
                                            std::string_view target_name,
                                            const std::vector<SignatureBinding>& bindings,
                                            const std::optional<std::string>& declaration);
// Builds the request gate when the options are present, validating tool
// pairing first (spec/01 §3.10). The returned gate is inactive otherwise.
StatusOr<SignatureGate> request_signature_gate(const Request& request, std::string_view target,
                                               std::string_view target_name,
                                               const SignatureOptions& options);
// Reuses a prepared gate when present; otherwise builds the request gate.
StatusOr<SignatureGate> signature_gate_for(const Request& request, std::string_view target,
                                           std::string_view target_name,
                                           const SignatureOptions& options,
                                           const SignatureGate* prepared_gate);

// Observes successful decoder batches and publishes bindings at
// content_block_stop only (spec/20 §2.6).
class SignatureCollector {
public:
    // An unrecognized origin collects nothing.
    explicit SignatureCollector(std::string origin);

    void observe(const std::vector<Event>& events);
    // A caller-owned snapshot of the bindings closed so far (spec/20 §2.6).
    std::vector<SignatureBinding> bindings() const;

private:
    std::string origin_;
    std::optional<SignatureBinding> pending_;
    std::vector<SignatureBinding> closed_;
};

// Checked constructor for caller-supplied origins.
StatusOr<SignatureCollector> make_signature_collector(std::string origin);

// Explicit decode result: the same value and losses as the default entry plus
// the non-document signature bindings.
template <typename T>
struct SignatureConversion {
    T value;
    std::vector<SignatureBinding> bindings;
    std::vector<Loss> losses;
};

// ---- canonical codec (spec/01, INV-9) ----------------------------------------

json::Value dump_block(const Block& b);
StatusOr<Block> load_block(const json::Value& v);

json::Value dump_request_block(const Block& b);
StatusOr<Block> load_request_block(const json::Value& v);

// Validates compaction item fields and placement, positional tool-change bounds, and change shapes.
Status validate_tool_availability(const Request& request);
json::Value dump_tool_change(const ToolChange& change);
StatusOr<ToolChange> load_tool_change(const json::Value& value);

json::Value dump_native_annotation(const NativeAnnotation& ann);
StatusOr<NativeAnnotation> load_native_annotation(const json::Value& v);

Status validate_native_request(const Request& req);
Status validate_audio_source_value(const AudioSource& source, std::string_view path);
Status validate_audio_native(const AudioBlock& block, std::string_view path);
Status validate_tool_strict(const Request& req);
std::optional<json::Value> openai_breakpoint_wire(const std::vector<NativeAnnotation>& native);

// ir_text_value decodes an IR string token (a JSON string literal) into the
// text it carries. Used for INV-1 opaque JSON text fields.
inline std::string ir_text_value(const std::string& token) {
    if (token.size() >= 2 && token.front() == '"' && token.back() == '"') {
        auto parsed = json::parse(token);
        if (parsed.ok() && parsed->is_string()) return parsed->as_string();
    }
    return token;
}

StatusOr<std::vector<Loss>> omitted_native_request_losses(const Request& req, std::string_view target);
std::vector<Loss> audio_native_omission_losses(const AudioBlock& block, std::string_view path, std::string_view target);
// Appends the cross-face losses for one `source: "google"` native annotation
// (spec/15 §5). `target: "anthropic"` keeps top_k silent because the Anthropic
// encoder writes it back 1:1; every other Gemini kind reports its shared loss.
void append_google_native_loss(std::vector<Loss>& losses, const NativeAnnotation& ann,
                               const std::string& path, std::string_view target);
Status validate_citation_value(std::string_view val);
Status validate_citation(std::string_view source, std::string_view val);
StatusOr<std::vector<Loss>> inspect_web_search_call(const WebSearchCallBlock& block, std::string_view path);

json::Value dump_request(const Request& r);
// Checks typed strict/native constraints and validates the serialized request with load_request.
StatusOr<json::Value> dump_request_checked(const Request& r);
StatusOr<std::string> dump_request_json(const Request& r);
StatusOr<Request> load_request(const json::Value& v);

json::Value dump_response(const Response& r);
StatusOr<Response> load_response(const json::Value& v);

json::Value dump_event(const Event& e);
StatusOr<Event> load_event(const json::Value& v);

json::Value dump_event_stream(const std::vector<Event>& events);
StatusOr<std::vector<Event>> load_event_stream(const json::Value& v);

json::Value dump_loss(const Loss& l);

// ---- event-stream invariant checking (spec/01 §7) -----------------------------

// Validates a decoder-produced stream (strict): a tool block with a non-empty
// input must carry explicit input fragments.
Status validate_event_stream(const std::vector<Event>& events);

// Validates an encoder-input stream (lenient): accepts the documented encoder
// shorthand where a tool block carries its full input and no fragments.
Status validate_event_stream_for_encoder(const std::vector<Event>& events);

}  // namespace oxa::ir
