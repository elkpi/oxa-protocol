#pragma once

#include <filesystem>
#include <functional>
#include <optional>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

#include "oxa/ir.hpp"
#include "oxa/schema_dialect.hpp"
#include "oxa/json.hpp"
#include "oxa/status.hpp"

namespace oxa::vectest {

// Finds repository root by looking for both "vectors" and ".git".
std::optional<std::filesystem::path> find_repo_root(
    const std::filesystem::path& start = std::filesystem::current_path());

struct Vector {
    std::string name;
    std::string description;
    std::string spec_version;
    std::string mode;
    std::string conversion;
    std::string source_protocol;
    std::string target_protocol;
    json::Value input;
    std::optional<json::Value> expected_ir;
    std::optional<json::Value> expected_citations;
    std::optional<json::Value> expected_output;
    std::vector<ir::Loss> expected_losses;
    bool expected_omitted = false;
    std::vector<std::string> tags;

    bool is_request() const noexcept {
        for (const auto& tag : tags) {
            if (tag == "response") return false;
        }
        return true;
    }
};

StatusOr<std::vector<Vector>> load_vectors(
    const std::filesystem::path& repo_root,
    std::string_view face_dir,
    std::string_view mode);

StatusOr<std::vector<Vector>> load_cross_vectors(
    const std::filesystem::path& repo_root);

Status compare_json(const json::Value& expected, const json::Value& actual);

Status compare_losses(const std::vector<ir::Loss>& expected,
                      const std::vector<ir::Loss>& actual);

class Converter {
public:
    virtual ~Converter() = default;
    virtual std::string_view face() const = 0;
    virtual StatusOr<Conversion<ir::Request>> decode_request(const json::Value& wire) const = 0;
    virtual StatusOr<Conversion<ir::Response>> decode_response(const json::Value& wire) const = 0;
    virtual StatusOr<Conversion<json::Value>> encode_request(const ir::Request& req) const = 0;
    // Strict-schema request encode (spec/24). The default reports that this
    // adapter has no strict encoder; the harness must not fall back.
    virtual StatusOr<ir::StrictWire> encode_request_strict(
        const ir::Request& req, std::string_view schema_fallback_name) const {
        (void)req;
        (void)schema_fallback_name;
        return oxa::invalid_argument(std::string(face()) + " adapter has no strict-schema encoder");
    }
    virtual StatusOr<Conversion<json::Value>> encode_response(const ir::Response& resp) const = 0;
    // Explicit response entries carrying the non-document WebCitation
    // companion (spec/18 N-GM-63–65, spec/11 N-R-25, spec/10 N-CC-19);
    // defaults add/drop none.
    virtual StatusOr<ir::CitationConversion<ir::Response>> decode_response_with_citations(
        const json::Value& wire) const {
        OXA_ASSIGN_OR_RETURN(auto conversion, decode_response(wire));
        return ir::CitationConversion<ir::Response>{
            std::move(conversion.value), {}, std::move(conversion.losses)};
    }
    virtual StatusOr<Conversion<json::Value>> encode_response_with_citations(
        const ir::Response& resp, const std::vector<ir::WebCitation>&) const {
        return encode_response(resp);
    }
    // Optional per-vector tags so adapters can toggle per-vector options
    // (e.g. the N-CC-18 "gemini-compat-encode" tag). Const so the runners keep
    // their source-compatible const signatures; adapters hold the selected tag
    // in mutable state.
    virtual void set_vector_tags(const std::vector<std::string>& tags) const {
        (void)tags;
    }
};

class StreamConverter {
public:
    virtual ~StreamConverter() = default;
    virtual std::string_view face() const = 0;
    virtual StatusOr<std::vector<ir::Event>> decode_native_event(const json::Value& event) = 0;
    virtual StatusOr<std::vector<ir::Event>> flush_decoder() = 0;
    virtual std::vector<ir::Loss> decoder_losses() const = 0;
    virtual StatusOr<Conversion<std::vector<json::Value>>> apply_ir_event(const ir::Event& event) = 0;
    virtual void reset_stream_vector() {}
    virtual void set_vector_tags(const std::vector<std::string>& tags) const {
        (void)tags;
    }
};

struct Failure {
    std::string vector_name;
    std::string message;
};

struct Report {
    // executed counts vectors this runner actually attempted; skipped counts
    // vectors whose face is not registered here (for example Gemini before
    // its C++ wave, spec/18). Skipped vectors neither pass nor fail a run.
    std::size_t executed = 0;
    std::size_t skipped = 0;
    std::vector<Failure> failures;

    bool ok() const noexcept { return failures.empty() && executed > 0; }
};

StatusOr<Report> run_nonstream(const Converter& conv,
                               const std::filesystem::path& start = std::filesystem::current_path());

StatusOr<Report> run_cross(const std::vector<const Converter*>& converters,
                           const std::filesystem::path& start = std::filesystem::current_path());

StatusOr<Report> run_stream(StreamConverter& conv,
                            const std::filesystem::path& start = std::filesystem::current_path());

StatusOr<Report> run_cross_stream(StreamConverter& source,
                                  StreamConverter& target,
                                  const std::filesystem::path& start = std::filesystem::current_path());

}  // namespace oxa::vectest
