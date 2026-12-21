#pragma once

#include <cstdint>
#include <optional>
#include <set>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

#include "oxa/ir.hpp"
#include "oxa/schema_dialect.hpp"
#include "oxa/json.hpp"
#include "oxa/modelmap.hpp"
#include "oxa/status.hpp"

namespace oxa::google::gemini {

// Synthetic tool-call id prefix (spec/18 N-GM-8).
inline constexpr std::string_view DEFAULT_TOOL_ID_PREFIX = "gemini_call_";

struct Options {
    modelmap::Table model_map;
    std::string request_model;
    std::string tool_id_prefix = std::string(DEFAULT_TOOL_ID_PREFIX);
    // spec/20 §2.2: opt streaming entries into the non-document terminal
    // companion; ignored by non-streaming entries.
    bool terminal_facts = false;
    // spec/01 §3.10, spec/20 §2.6: explicit signature bindings and source
    // declaration. Off by default; legacy entries are unchanged.
    ir::SignatureOptions signatures;
    // spec/18 N-GM-66: opt the streaming decoder into the non-document
    // WebCitation companion. Off by default; legacy entries are unchanged.
    bool citations = false;
};

// Non-streaming converters (spec/18 §3–§6).
StatusOr<Conversion<ir::Request>> decode_request(const json::Value& wire,
                                                 const Options& opts = {});
StatusOr<Conversion<ir::Request>> decode_request(std::string_view wire_json,
                                                 const Options& opts = {});
StatusOr<Conversion<ir::Response>> decode_response(const json::Value& wire,
                                                  const Options& opts = {});
StatusOr<Conversion<ir::Response>> decode_response(std::string_view wire_json,
                                                  const Options& opts = {});
// Explicit decode entries that also return the native GenerateContent
// signature bindings (spec/01 §3.10).
StatusOr<ir::SignatureConversion<ir::Response>> decode_response_with_signature_bindings(
    const json::Value& wire, const Options& opts = {});
StatusOr<ir::SignatureConversion<ir::Response>> decode_response_with_signature_bindings(
    std::string_view wire_json, const Options& opts = {});
// Explicit decode entries that also return the non-document WebCitation
// companion extracted from groundingMetadata/citationMetadata (spec/18 §5.1).
StatusOr<ir::CitationConversion<ir::Response>> decode_response_with_citations(
    const json::Value& wire, const Options& opts = {});
StatusOr<ir::CitationConversion<ir::Response>> decode_response_with_citations(
    std::string_view wire_json, const Options& opts = {});
StatusOr<Conversion<json::Value>> encode_request(const ir::Request& req,
                                                 const Options& opts = {});
StatusOr<ir::StrictWire> encode_request_strict_schema(const ir::Request& req,
                                                      const Options& opts = {},
                                                      std::string_view schema_fallback_name = {});
StatusOr<Conversion<json::Value>> encode_response(const ir::Response& resp,
                                                  const Options& opts = {});

// Explicit encode entry with a non-document terminal companion; a category
// Gemini GenerateContent cannot represent returns std::nullopt plus one
// response.status loss (spec/21).
StatusOr<Conversion<std::optional<json::Value>>> encode_response_with_terminal(
    const ir::Response& resp, const ir::Terminal& terminal,
    const Options& opts = {});

// Streaming converters (spec/20 N-S-12).
class StreamDecoder {
public:
    explicit StreamDecoder(Options opts = {});

    StatusOr<std::vector<ir::Event>> feed(const json::Value& chunk);
    StatusOr<std::vector<ir::Event>> feed(std::string_view wire_json);
    StatusOr<std::vector<ir::Event>> flush();
    const std::vector<ir::Loss>& losses() const noexcept { return losses_; }
    // A caller-owned snapshot of closed-block bindings collected so far
    // (spec/20 §2.6). Empty unless signatures.bindings is set.
    std::vector<ir::SignatureBinding> signature_bindings() const;

private:
    struct Snapshot {
        bool started = false;
        bool done = false;
        std::int64_t next_index = 0;
        std::int64_t open_index = -1;
        std::string open_kind;
        std::size_t buffered_len = 0;
        ir::Usage usage;
        std::size_t losses_len = 0;
        std::size_t loss_seen_len = 0;
        std::size_t pending_metadata_len = 0;
        bool text_block_seen = false;
        std::size_t stream_text_len = 0;
    };

    // One chunk's retained-candidate metadata, moved or copied out of the
    // chunk before processing so the owned feed path avoids a deep copy.
    using PendingMetadata = std::pair<std::optional<json::Value>, std::optional<json::Value>>;
    StatusOr<std::vector<ir::Event>> feed_unchecked(const json::Value& chunk,
                                                    PendingMetadata metadata);
    StatusOr<std::vector<ir::Event>> process(const json::Value& chunk, PendingMetadata metadata);
    StatusOr<std::vector<ir::Event>> feed_with_metadata(const json::Value& chunk,
                                                        PendingMetadata metadata);
    PendingMetadata copy_citation_metadata(const json::Value& chunk) const;
    PendingMetadata take_citation_metadata(json::Value& chunk);
    Snapshot take_snapshot() const;
    void restore(const Snapshot& snap);
    void add(const ir::Loss& loss);
    std::vector<ir::Event> close_open();
    std::vector<ir::Event> replay_calls();

    Options opts_;
    std::string id_;
    std::string model_;
    bool started_ = false;
    bool done_ = false;
    bool flushed_ = false;
    std::int64_t next_index_ = 0;
    std::int64_t open_index_ = -1;
    std::string open_kind_;
    struct BufferedCall {
        std::string id;
        std::string name;
        std::string input;
        std::string signature;
    };
    std::vector<BufferedCall> buffered_;
    std::set<std::string> skipped_calls_;
    std::set<std::string> used_call_ids_;
    ir::Usage usage_;
    std::vector<ir::Loss> losses_;
    std::vector<std::string> loss_seen_;
    // N-GM-66 accumulated retained-candidate metadata per chunk in arrival
    // order: (groundingMetadata, citationMetadata), nullopt when absent.
    std::vector<std::pair<std::optional<json::Value>, std::optional<json::Value>>>
        pending_metadata_;
    bool text_block_seen_ = false;
    std::string stream_text_;
    std::optional<ir::SignatureCollector> collector_;
    std::vector<std::string> feed_added_skipped_;
    std::vector<std::string> feed_added_used_ids_;
};

class StreamEncoder {
public:
    explicit StreamEncoder(Options opts = {});

    StatusOr<Conversion<std::vector<json::Value>>> apply(const ir::Event& event);

private:
    Options opts_;
    bool started_ = false;
    bool finished_ = false;
    bool done_ = false;
    bool tool_seen_ = false;
    std::string id_;
    std::string model_;
    std::int64_t next_index_ = 0;
    std::int64_t index_ = -1;
    std::string kind_;
    ir::Block block_;
    std::string signature_;
    bool signature_delta_seen_ = false;
    std::string fragments_;
    bool fragment_seen_ = false;
    bool citation_loss_seen_ = false;
    std::size_t ordinal_ = 0;
};

}  // namespace oxa::google::gemini