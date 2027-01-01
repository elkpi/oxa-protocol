#pragma once

#include <string>
#include <utility>
#include <vector>

#include "oxa/ir.hpp"
#include "oxa/schema_dialect.hpp"
#include "oxa/json.hpp"
#include "oxa/modelmap.hpp"
#include "oxa/status.hpp"

namespace oxa::google::interactions {

// Face configuration. The caller-supplied model table (spec/03 §2) applies on
// both directions; the remaining options select explicit behavior.
struct Options {
    modelmap::Table model_map;
    // spec/20 §2.2: opt streaming entries into the non-document terminal
    // companion; ignored by non-streaming entries.
    bool terminal_facts = false;
    // spec/01 §3.10, spec/20 §2.6: explicit signature bindings and source
    // declaration. Off by default; legacy entries are unchanged.
    ir::SignatureOptions signatures;
    // spec/19 N-AUD-5: opt request decode and encode into Interactions input
    // audio. Off by default.
    bool input_audio = false;
};

StatusOr<Conversion<ir::Request>> decode_request(const json::Value& wire, const Options& opts = {});
StatusOr<Conversion<ir::Response>> decode_response(const json::Value& wire, const Options& opts = {});
// Explicit decode entry that also returns the native Interactions thought
// signature bindings (spec/01 §3.10).
StatusOr<ir::SignatureConversion<ir::Response>> decode_response_with_signature_bindings(
    const json::Value& wire, const Options& opts = {});
// Explicit decode entry with the native Interaction status as a non-document
// terminal companion (spec/22 N-IX-13 Extended terminal entries).
StatusOr<ir::TerminalConversion<ir::Response>> decode_response_with_terminal(
    const json::Value& wire, const Options& opts = {});
StatusOr<Conversion<json::Value>> encode_request(const ir::Request& request, const Options& opts = {});
StatusOr<ir::StrictWire> encode_request_strict_schema(const ir::Request& request,
                                                      const Options& opts = {},
                                                      std::string_view schema_fallback_name = {});
StatusOr<Conversion<json::Value>> encode_response(const ir::Response& response, const Options& opts = {});
// Explicit encode entry with a non-document terminal companion; refusal has
// no Interactions equivalent and is refused with one response.status loss
// (spec/22 N-IX-13 Extended terminal entries).
StatusOr<Conversion<std::optional<json::Value>>> encode_response_with_terminal(
    const ir::Response& response, const ir::Terminal& terminal,
    const Options& opts = {});

// Streaming converters (spec/22 §6).
class StreamDecoder {
public:
    explicit StreamDecoder(Options opts = {});

    StatusOr<std::vector<ir::Event>> feed(const json::Value& event);
    StatusOr<std::vector<ir::Event>> flush();
    const std::vector<ir::Loss>& losses() const noexcept { return losses_; }
    const std::optional<ir::Terminal>& terminal() const noexcept { return terminal_; }
    // A caller-owned snapshot of closed-block bindings collected so far
    // (spec/20 §2.6). Empty unless signatures.bindings is set.
    std::vector<ir::SignatureBinding> signature_bindings() const;

private:
    StatusOr<std::vector<ir::Event>> feed_event(const json::Value& event, const std::string& kind);
    void audit_event(const json::Value& event, const std::string& kind, bool was_dropped, std::vector<ir::Loss>& losses) const;
    StatusOr<std::vector<ir::Event>> created(const json::Value& raw);
    StatusOr<std::vector<ir::Event>> start(const json::Value& event);
    StatusOr<std::vector<ir::Event>> delta(const json::Value& event);
    StatusOr<std::vector<ir::Event>> stop();
    StatusOr<std::vector<ir::Event>> complete(const json::Value& raw);

    std::string id_;
    std::string model_;
    bool started_ = false;
    bool completed_ = false;
    bool flushed_ = false;
    std::int64_t next_ = 0;
    std::int64_t native_index_ = 0;
    std::string open_;
    std::string tool_id_;
    std::string tool_name_;
    std::vector<std::string> args_;
    std::vector<ir::Event> pending_;
    int calls_ = 0;
    bool signature_seen_ = false;
    std::vector<ir::Loss> losses_;
    std::optional<ir::Terminal> terminal_;
    std::optional<ir::SignatureCollector> collector_;
    Options opts_;
};

class StreamEncoder {
public:
    explicit StreamEncoder(Options opts = {}) : opts_(std::move(opts)) {}

    StatusOr<Conversion<std::vector<json::Value>>> apply(const ir::Event& event);

private:
    std::string id_;
    std::string model_;
    std::int64_t next_ = 0;
    std::int64_t wire_next_ = 0;
    std::string open_;
    std::string block_kind_;
    bool citation_lossed_ = false;
    std::string signature_;
    std::string signature_pending_;
    std::string tool_input_;
    std::string custom_input_;
    std::vector<std::string> fragments_;
    int calls_ = 0;
    std::size_t ordinal_ = 0;
    bool signature_seen_ = false;
    bool started_ = false;
    bool finished_ = false;
    bool done_ = false;
    bool call_blocks_seen_ = false;
    Options opts_;
};

}  // namespace oxa::google::interactions
