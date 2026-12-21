#include "oxa/vectest.hpp"

#include <algorithm>
#include <charconv>
#include <fstream>
#include <map>
#include <optional>
#include <string>
#include <string_view>
#include <system_error>
#include <tuple>
#include <variant>

namespace oxa::vectest {

std::optional<std::filesystem::path> find_repo_root(const std::filesystem::path& start) {
    std::filesystem::path cur = std::filesystem::absolute(start);
    while (true) {
        if (std::filesystem::exists(cur / "vectors") && std::filesystem::exists(cur / ".git")) {
            return cur;
        }
        if (!cur.has_parent_path() || cur == cur.parent_path()) {
            break;
        }
        cur = cur.parent_path();
    }
    return std::nullopt;
}

namespace {

StatusOr<Vector> parse_vector_file(const std::filesystem::path& file_path) {
    std::ifstream ifs(file_path, std::ios::binary);
    if (!ifs.is_open()) {
        return invalid_argument("failed to open vector file: " + file_path.string());
    }
    std::string text((std::istreambuf_iterator<char>(ifs)), std::istreambuf_iterator<char>());
    OXA_ASSIGN_OR_RETURN(json::Value doc, json::parse_lossless(text));
    if (!doc.is_object()) {
        return invalid_argument("vector file is not a JSON object: " + file_path.string());
    }

    Vector vec;
    if (const auto* n = doc.find("name"); n && n->is_string()) vec.name = n->as_string();
    if (const auto* d = doc.find("description"); d && d->is_string()) vec.description = d->as_string();
    if (const auto* sv = doc.find("spec_version"); sv && sv->is_string()) vec.spec_version = sv->as_string();
    if (const auto* m = doc.find("mode"); m && m->is_string()) vec.mode = m->as_string();
    if (const auto* c = doc.find("conversion"); c && c->is_string()) vec.conversion = c->as_string();

    if (const auto* src = doc.find("source"); src && src->is_object()) {
        if (const auto* p = src->find("protocol"); p && p->is_string()) {
            vec.source_protocol = p->as_string();
        }
    }
    if (const auto* tgt = doc.find("target"); tgt && tgt->is_object()) {
        if (const auto* p = tgt->find("protocol"); p && p->is_string()) {
            vec.target_protocol = p->as_string();
        }
    }

    if (const auto* in = doc.find("input")) {
        vec.input = *in;
    } else {
        return invalid_argument("vector missing input: " + file_path.string());
    }

    if (const auto* eir = doc.find("expected_ir")) {
        vec.expected_ir = *eir;
    }
    if (const auto* ec = doc.find("expected_citations")) {
        vec.expected_citations = *ec;
    }
    if (const auto* eout = doc.find("expected_output")) {
        vec.expected_output = *eout;
    }

    if (const auto* el = doc.find("expected_losses"); el && el->is_array()) {
        for (const auto& item : el->as_array()) {
            if (item.is_object()) {
                ir::Loss loss;
                if (const auto* p = item.find("path"); p && p->is_string()) loss.path = p->as_string();
                if (const auto* f = item.find("field"); f && f->is_string()) loss.field = f->as_string();
                if (const auto* r = item.find("reason"); r && r->is_string()) loss.reason = r->as_string();
                if (const auto* d = item.find("detail"); d && d->is_string()) loss.detail = d->as_string();
                vec.expected_losses.push_back(std::move(loss));
            }
        }
    }

    if (const auto* omitted = doc.find("expected_omitted"); omitted && omitted->is_bool()) {
        vec.expected_omitted = omitted->as_bool();
    }
    if (const auto* tags = doc.find("tags"); tags && tags->is_array()) {
        for (const auto& t : tags->as_array()) {
            if (t.is_string()) vec.tags.push_back(t.as_string());
        }
    }

    return vec;
}

StatusOr<std::vector<Vector>> load_vectors_from_dir(const std::filesystem::path& dir) {
    if (!std::filesystem::exists(dir)) {
        return std::vector<Vector>{};
    }
    std::vector<std::filesystem::path> files;
    for (const auto& entry : std::filesystem::recursive_directory_iterator(dir)) {
        if (entry.is_regular_file() && entry.path().extension() == ".json" &&
            entry.path().filename() != "manifest.json") {
            files.push_back(entry.path());
        }
    }
    std::sort(files.begin(), files.end());

    std::vector<Vector> out;
    out.reserve(files.size());
    for (const auto& f : files) {
        OXA_ASSIGN_OR_RETURN(Vector vec, parse_vector_file(f));
        out.push_back(std::move(vec));
    }
    return out;
}

}  // namespace

StatusOr<std::vector<Vector>> load_vectors(
    const std::filesystem::path& repo_root,
    std::string_view face_dir,
    std::string_view mode) {
    return load_vectors_from_dir(repo_root / "vectors" / std::string(face_dir) / std::string(mode));
}

StatusOr<std::vector<Vector>> load_cross_vectors(const std::filesystem::path& repo_root) {
    OXA_ASSIGN_OR_RETURN(std::vector<Vector> vectors,
                         load_vectors_from_dir(repo_root / "vectors" / "cross"));
    // vectors/cross/stream/ belongs to the cross-stream lane (Go vectest
    // RunCrossStream); the nonstream cross runner must not consume it.
    std::vector<Vector> out;
    out.reserve(vectors.size());
    for (auto& v : vectors) {
        if (v.mode == "nonstream") {
            out.push_back(std::move(v));
        }
    }
    return out;
}

namespace {

// Largest exponent magnitude a non-zero token may carry (vectors/README.md
// rule 2), shared with the Rust/TypeScript/Python harnesses. Kept below
// LLONG_MAX so the `scale` arithmetic cannot overflow.
constexpr long long kMaxExponentMagnitude = 999999999999999999LL;

// Normalized decimal identity of a JSON number token: sign, significant digits
// with leading/trailing zeros stripped, and a decimal exponent. Two tokens with
// the same identity denote the same exact value regardless of spelling
// (10.0 == 1e+01 == 1E1; 1.50 == 1.5). std::nullopt signals a malformed token,
// which the caller reports as an error rather than degrading the comparison —
// the same rule the TypeScript harness enforces.
std::optional<std::string> decimal_identity(std::string_view token) {
    std::size_t i = 0;
    bool negative = i < token.size() && token[i] == '-';
    if (negative) ++i;
    const std::size_t int_start = i;
    while (i < token.size() && token[i] >= '0' && token[i] <= '9') ++i;
    if (i == int_start) return std::nullopt;
    const std::string int_part(token.substr(int_start, i - int_start));
    std::string fraction;
    if (i < token.size() && token[i] == '.') {
        ++i;
        const std::size_t frac_start = i;
        while (i < token.size() && token[i] >= '0' && token[i] <= '9') ++i;
        fraction.assign(token.substr(frac_start, i - frac_start));
    }
    // Validate the exponent grammar separately from its value so a zero mantissa
    // is accepted at any exponent and a malformed exponent is never read as zero.
    bool has_exponent = false;
    bool exp_negative = false;
    std::size_t exp_start = 0;
    std::size_t exp_end = 0;
    if (i < token.size() && (token[i] == 'e' || token[i] == 'E')) {
        ++i;
        if (i < token.size() && token[i] == '+') {
            ++i;
        } else if (i < token.size() && token[i] == '-') {
            exp_negative = true;
            ++i;
        }
        exp_start = i;
        while (i < token.size() && token[i] >= '0' && token[i] <= '9') ++i;
        if (i == exp_start) return std::nullopt;
        exp_end = i;
        has_exponent = true;
    }
    if (i != token.size()) return std::nullopt;
    std::string digits = int_part + fraction;
    const std::size_t first_nonzero = digits.find_first_not_of('0');
    digits = first_nonzero == std::string::npos ? std::string() : digits.substr(first_nonzero);
    // Zero equals any spelling of zero, however large the exponent (rule 2),
    // checked after the grammar is validated and before the exponent is parsed.
    if (digits.empty()) return std::string("+0e0");
    long long exponent = 0;
    if (has_exponent) {
        // from_chars keeps the exception-free error-handling contract
        // (cpp/README.md); stoll would throw on absurdly long exponents.
        const char* exp_ptr_begin = token.data() + exp_start;
        const char* exp_ptr_end = token.data() + exp_end;
        const auto [ptr, ec] = std::from_chars(exp_ptr_begin, exp_ptr_end, exponent);
        if (ec != std::errc{} || ptr != exp_ptr_end) return std::nullopt;
        if (exponent > kMaxExponentMagnitude) return std::nullopt;
        if (exp_negative) exponent = -exponent;
    }
    long long scale = static_cast<long long>(fraction.size()) - exponent;
    while (!digits.empty() && digits.back() == '0') {
        digits.pop_back();
        --scale;
    }
    return std::string(negative ? "-" : "+") + digits + "e" + std::to_string(scale);
}

// Raw values reaching this helper have already been validated by parse_lossless
// and are numeric scalars too wide for the JSON value's native number types.
std::string number_token(const json::Value& value) {
    if (value.is_raw()) return value.as_raw_text();
    return value.raw_slice().empty() ? json::serialize(value) : std::string(value.raw_slice());
}

Status compare_numbers(const json::Value& exp, const json::Value& act, const std::string& path) {
    // Native integers already carry exact int64 values; avoid constructing and
    // normalizing decimal strings for this common case.
    if (exp.is_int() && act.is_int()) {
        if (exp.as_int() != act.as_int())
            return invalid_argument(path + ": number differs, expected \"" +
                                    std::to_string(exp.as_int()) + "\", got \"" +
                                    std::to_string(act.as_int()) + "\"");
        return ok_status();
    }
    const auto expected = number_token(exp);
    const auto actual = number_token(act);
    const bool expected_int = expected.find_first_of(".eE") == std::string::npos;
    const bool actual_int = actual.find_first_of(".eE") == std::string::npos;
    if (expected_int != actual_int)
        return invalid_argument(path + ": integer/float type mismatch (INV-7)");
    const auto expected_identity = decimal_identity(expected);
    const auto actual_identity = decimal_identity(actual);
    if (!expected_identity || !actual_identity)
        return invalid_argument(path + ": invalid number token, expected \"" + expected +
                                "\", got \"" + actual + "\"");
    if (*expected_identity != *actual_identity)
        return invalid_argument(path + ": number differs, expected \"" + expected +
                                "\", got \"" + actual + "\"");
    return ok_status();
}

Status compare_json_impl(const json::Value& exp, const json::Value& act, const std::string& path) {
    if (exp.is_raw() || act.is_raw()) {
        auto pe = exp.is_raw() ? json::parse_lossless(exp.as_raw_text()) : StatusOr<json::Value>(exp);
        auto pa = act.is_raw() ? json::parse_lossless(act.as_raw_text()) : StatusOr<json::Value>(act);
        if (!pe.ok() || !pa.ok()) return invalid_argument(path + ": raw JSON failed to parse");
        if (!pe->is_raw() && !pa->is_raw()) return compare_json_impl(*pe, *pa, path);
        // A lossless parse leaves out-of-range numeric scalars as raw tokens.
        // Other values are parsed normally above, including raw containers.
        if ((!pe->is_number() && !pe->is_raw()) || (!pa->is_number() && !pa->is_raw()))
            return invalid_argument(path + ": kind mismatch");
        return compare_numbers(*pe, *pa, path);
    }

    if (exp.is_object() && act.is_object()) {
        const auto& eo = exp.as_object();
        const auto& ao = act.as_object();
        for (const auto& [k, v] : eo) {
            auto it = ao.find(k);
            if (it == ao.end()) {
                return invalid_argument(path + "." + k + ": missing in actual");
            }
            if (k == "specVersion" && v.is_string() && it->second.is_string()) {
                const auto& expected_version = v.as_string();
                const auto& actual_version = it->second.as_string();
                const bool expected_supported = expected_version == "0.1.0" || expected_version == "0.2.0" || expected_version == "0.3.0";
                const bool actual_supported = actual_version == "0.1.0" || actual_version == "0.2.0" || actual_version == "0.3.0";
                if (expected_supported && actual_supported) continue;
            }
            OXA_RETURN_IF_ERROR(compare_json_impl(v, it->second, path + "." + k));
        }
        for (const auto& [k, v] : ao) {
            if (eo.find(k) == eo.end()) {
                return invalid_argument(path + "." + k + ": unexpected in actual");
            }
        }
        return ok_status();
    }

    if (exp.is_array() && act.is_array()) {
        const auto& ea = exp.as_array();
        const auto& aa = act.as_array();
        if (ea.size() != aa.size()) {
            return invalid_argument(path + ": expected " + std::to_string(ea.size()) +
                                    " elements, got " + std::to_string(aa.size()));
        }
        for (std::size_t i = 0; i < ea.size(); ++i) {
            OXA_RETURN_IF_ERROR(compare_json_impl(ea[i], aa[i], path + "[" + std::to_string(i) + "]"));
        }
        return ok_status();
    }

    if (exp.is_number() && act.is_number()) {
        return compare_numbers(exp, act, path);
    }

    if (exp.is_string() && act.is_string()) {
        if (exp.as_string() != act.as_string()) {
            return invalid_argument(path + ": string differs, expected \"" + exp.as_string() +
                                    "\", got \"" + act.as_string() + "\"");
        }
        return ok_status();
    }

    if (exp.is_bool() && act.is_bool()) {
        if (exp.as_bool() != act.as_bool()) {
            return invalid_argument(path + ": bool differs");
        }
        return ok_status();
    }

    if (exp.is_null() && act.is_null()) {
        return ok_status();
    }

    return invalid_argument(path + ": kind mismatch");
}

// Clears per-vector adapter options when the harness leaves its scope, so a
// conversion attempted after a run does not inherit the last vector's tags.
template <typename T>
struct TagReset {
    const T* conv;
    ~TagReset() {
        if (conv) conv->set_vector_tags({});
    }
};

}  // namespace

Status compare_json(const json::Value& expected, const json::Value& actual) {
    return compare_json_impl(expected, actual, "$");
}

Status compare_losses(const std::vector<ir::Loss>& expected,
                      const std::vector<ir::Loss>& actual) {
    using LossKey = std::tuple<std::string, std::string, std::string>;
    std::map<LossKey, std::size_t> exp_counts;
    std::map<LossKey, std::size_t> act_counts;

    for (const auto& l : expected) {
        exp_counts[{l.path, l.field, l.reason}]++;
    }
    for (const auto& l : actual) {
        act_counts[{l.path, l.field, l.reason}]++;
    }

    for (const auto& [key, count] : exp_counts) {
        auto it = act_counts.find(key);
        std::size_t actual_count = (it != act_counts.end()) ? it->second : 0;
        if (actual_count < count) {
            const auto& [p, f, r] = key;
            return invalid_argument("expected loss not reported: path=" + p + " field=" + f +
                                    " reason=" + r);
        }
    }

    for (const auto& [key, count] : act_counts) {
        auto it = exp_counts.find(key);
        std::size_t exp_count = (it != exp_counts.end()) ? it->second : 0;
        if (exp_count < count) {
            const auto& [p, f, r] = key;
            return invalid_argument("unexpected loss reported: path=" + p + " field=" + f +
                                    " reason=" + r);
        }
    }

    return ok_status();
}

// N-CC-18: chatcompletions adapters honor the gemini-compat-encode tag.
static bool vector_wants_gemini_compat(const Vector& vec) {
    return std::find(vec.tags.begin(), vec.tags.end(), "gemini-compat-encode") != vec.tags.end();
}

static bool has_tag(const Vector& vec, std::string_view tag) {
    return std::find(vec.tags.begin(), vec.tags.end(), tag) != vec.tags.end();
}

static std::string schema_fallback_name(const Vector& vec) {
    constexpr std::string_view prefix = "schema-fallback-name:";
    for (const auto& tag : vec.tags) {
        if (tag.starts_with(prefix)) return tag.substr(prefix.size());
    }
    return {};
}

static void run_strict_request(const Converter& conv, const ir::Request& req, const Vector& vec,
                               const std::vector<ir::Loss>& prefix, Report& report) {
    auto enc = conv.encode_request_strict(req, schema_fallback_name(vec));
    if (!enc.ok()) {
        report.failures.push_back(
            {vec.name, "strict encode failed: " + std::string(enc.status().message())});
        return;
    }
    std::vector<ir::Loss> losses = prefix;
    losses.insert(losses.end(), enc->losses.begin(), enc->losses.end());
    if (!enc->value.has_value()) {
        if (!vec.expected_omitted) {
            report.failures.push_back(
                {vec.name, "unexpected refusal: the conversion returned no output document"});
        }
    } else if (vec.expected_omitted) {
        report.failures.push_back({vec.name, "expected no output document"});
    } else if (!vec.expected_output.has_value()) {
        report.failures.push_back({vec.name, "from-ir vector missing expected_output"});
    } else if (auto cmp = compare_json(*vec.expected_output, *enc->value); !cmp.ok()) {
        report.failures.push_back({vec.name, "Output mismatch: " + std::string(cmp.message())});
    }
    if (auto loss_s = compare_losses(vec.expected_losses, losses); !loss_s.ok()) {
        report.failures.push_back({vec.name, "Loss mismatch: " + std::string(loss_s.message())});
    }
}

StatusOr<Report> run_nonstream(const Converter& conv, const std::filesystem::path& start) {
    auto root = find_repo_root(start);
    if (!root) {
        return invalid_argument("failed to find repo root from: " + start.string());
    }
    OXA_ASSIGN_OR_RETURN(std::vector<Vector> vectors, load_vectors(*root, conv.face(), "nonstream"));
    if (vectors.empty()) {
        return invalid_argument("no nonstream vectors found for face: " + std::string(conv.face()));
    }

    Report report;
    report.executed = vectors.size();
    report.skipped = 0;

    for (const auto& vec : vectors) {
        conv.set_vector_tags(vec.tags);
        TagReset<Converter> reset_tags{&conv};
        if (vec.conversion == "to-ir") {
            if (!vec.expected_ir.has_value()) {
                report.failures.push_back({vec.name, "to-ir vector missing expected_ir"});
                continue;
            }
            if (vec.is_request()) {
                auto dec_res = conv.decode_request(vec.input);
                if (!dec_res.ok()) {
                    report.failures.push_back({vec.name, "decode_request error: " + std::string(dec_res.status().message())});
                    continue;
                }
                json::Value actual_json = ir::dump_request(dec_res->value);
                auto cmp_s = compare_json(*vec.expected_ir, actual_json);
                if (!cmp_s.ok()) {
                    report.failures.push_back({vec.name, "IR mismatch: " + std::string(cmp_s.message())});
                    continue;
                }
                auto loss_s = compare_losses(vec.expected_losses, dec_res->losses);
                if (!loss_s.ok()) {
                    report.failures.push_back({vec.name, "Loss mismatch: " + std::string(loss_s.message())});
                    continue;
                }
            } else {
                auto dec_res = conv.decode_response(vec.input);
                if (!dec_res.ok()) {
                    report.failures.push_back({vec.name, "decode_response error: " + std::string(dec_res.status().message())});
                    continue;
                }
                json::Value actual_json = ir::dump_response(dec_res->value);
                auto cmp_s = compare_json(*vec.expected_ir, actual_json);
                if (!cmp_s.ok()) {
                    report.failures.push_back({vec.name, "IR mismatch: " + std::string(cmp_s.message())});
                    continue;
                }
                auto loss_s = compare_losses(vec.expected_losses, dec_res->losses);
                if (!loss_s.ok()) {
                    report.failures.push_back({vec.name, "Loss mismatch: " + std::string(loss_s.message())});
                    continue;
                }
            }
        } else if (vec.conversion == "from-ir") {
            if (vec.is_request() && has_tag(vec, "strict-schema")) {
                auto req_res = ir::load_request(vec.input);
                if (!req_res.ok()) {
                    report.failures.push_back({vec.name, "load_request error: " + std::string(req_res.status().message())});
                    continue;
                }
                run_strict_request(conv, *req_res, vec, {}, report);
                continue;
            }
            if (vec.expected_omitted) {
                report.failures.push_back({vec.name, "expected_omitted needs the \"strict-schema\" tag on a request vector"});
                continue;
            }
            if (!vec.expected_output.has_value()) {
                report.failures.push_back({vec.name, "from-ir vector missing expected_output"});
                continue;
            }
            if (vec.is_request()) {
                auto req_res = ir::load_request(vec.input);
                if (!req_res.ok()) {
                    report.failures.push_back({vec.name, "load_request error: " + std::string(req_res.status().message())});
                    continue;
                }
                auto enc_res = conv.encode_request(*req_res);
                if (!enc_res.ok()) {
                    report.failures.push_back({vec.name, "encode_request error: " + std::string(enc_res.status().message())});
                    continue;
                }
                auto cmp_s = compare_json(*vec.expected_output, enc_res->value);
                if (!cmp_s.ok()) {
                    report.failures.push_back({vec.name, "Output mismatch: " + std::string(cmp_s.message())});
                    continue;
                }
                auto loss_s = compare_losses(vec.expected_losses, enc_res->losses);
                if (!loss_s.ok()) {
                    report.failures.push_back({vec.name, "Loss mismatch: " + std::string(loss_s.message())});
                    continue;
                }
            } else {
                auto resp_res = ir::load_response(vec.input);
                if (!resp_res.ok()) {
                    report.failures.push_back({vec.name, "load_response error: " + std::string(resp_res.status().message())});
                    continue;
                }
                auto enc_res = conv.encode_response(*resp_res);
                if (!enc_res.ok()) {
                    report.failures.push_back({vec.name, "encode_response error: " + std::string(enc_res.status().message())});
                    continue;
                }
                auto cmp_s = compare_json(*vec.expected_output, enc_res->value);
                if (!cmp_s.ok()) {
                    report.failures.push_back({vec.name, "Output mismatch: " + std::string(cmp_s.message())});
                    continue;
                }
                auto loss_s = compare_losses(vec.expected_losses, enc_res->losses);
                if (!loss_s.ok()) {
                    report.failures.push_back({vec.name, "Loss mismatch: " + std::string(loss_s.message())});
                    continue;
                }
            }
        } else {
            report.failures.push_back({vec.name, "unknown conversion: " + vec.conversion});
        }
    }

    return report;
}

StatusOr<Report> run_cross(const std::vector<const Converter*>& converters,
                          const std::filesystem::path& start) {
    auto root = find_repo_root(start);
    if (!root) {
        return invalid_argument("failed to find repo root from: " + start.string());
    }
    OXA_ASSIGN_OR_RETURN(std::vector<Vector> vectors, load_cross_vectors(*root));
    if (vectors.empty()) {
        return invalid_argument("no cross vectors found");
    }

    std::map<std::string, const Converter*> conv_map;
    for (const auto* c : converters) {
        if (c) conv_map[std::string(c->face())] = c;
    }

    Report report;
    report.executed = vectors.size();
    report.skipped = 0;

    auto find_conv = [&](const std::string& proto) -> const Converter* {
        if (proto == "openai/chatcompletions" || proto == "chatcompletions") {
            auto it = conv_map.find("chatcompletions");
            return it != conv_map.end() ? it->second : nullptr;
        }
        if (proto == "openai/responses" || proto == "responses") {
            auto it = conv_map.find("responses");
            return it != conv_map.end() ? it->second : nullptr;
        }
        if (proto == "anthropic/messages" || proto == "anthropic") {
            auto it = conv_map.find("anthropic");
            return it != conv_map.end() ? it->second : nullptr;
        }
        if (proto == "jev" || proto == "gemini" || proto == "interactions") {
            auto it = conv_map.find(proto);
            return it != conv_map.end() ? it->second : nullptr;
        }
        return nullptr;
    };

    for (const auto& vec : vectors) {
        const Converter* src = find_conv(vec.source_protocol);
        const Converter* tgt = find_conv(vec.target_protocol);
        TagReset<Converter> reset_source{src};
        TagReset<Converter> reset_target{tgt};
        // A vector's tags carry its decode and encode options: each adapter
        // turns on the options it recognizes and ignores the rest.
        if (src) src->set_vector_tags(vec.tags);
        if (tgt) tgt->set_vector_tags(vec.tags);
        if (vec.is_request() && has_tag(vec, "strict-schema")) {
            if (!src || !tgt) {
                report.failures.push_back({vec.name, "missing converter for strict-schema vector"});
                continue;
            }
            auto dec = src->decode_request(vec.input);
            if (!dec.ok()) {
                report.failures.push_back({vec.name, "source decode_request failed: " + std::string(dec.status().message())});
                continue;
            }
            run_strict_request(*tgt, dec->value, vec, dec->losses, report);
            continue;
        }
        if (vec.expected_omitted) {
            report.failures.push_back({vec.name, "expected_omitted needs the \"strict-schema\" tag on a request vector"});
            continue;
        }
        if (!vec.expected_output.has_value()) {
            report.failures.push_back({vec.name, "cross vector missing expected_output"});
            continue;
        }
        // Gemini vectors are skipped only while the C++ converter is absent.
        // Once registered, they must be executed like every other face.
        if ((vec.source_protocol == "gemini" && !src) ||
            (vec.target_protocol == "gemini" && !tgt)) {
            report.skipped += 1;
            report.executed -= 1;
            continue;
        }
        if (!src) {
            report.failures.push_back({vec.name, "missing source converter for: " + vec.source_protocol});
            continue;
        }
        if (!tgt) {
            report.failures.push_back({vec.name, "missing target converter for: " + vec.target_protocol});
            continue;
        }

        std::vector<ir::Loss> combined_losses;
        json::Value actual_output;

        if (vec.is_request()) {
            auto dec = src->decode_request(vec.input);
            if (!dec.ok()) {
                report.failures.push_back({vec.name, "source decode_request failed: " + std::string(dec.status().message())});
                continue;
            }
            combined_losses.insert(combined_losses.end(), dec->losses.begin(), dec->losses.end());
            auto enc = tgt->encode_request(dec->value);
            if (!enc.ok()) {
                report.failures.push_back({vec.name, "target encode_request failed: " + std::string(enc.status().message())});
                continue;
            }
            combined_losses.insert(combined_losses.end(), enc->losses.begin(), enc->losses.end());
            actual_output = std::move(enc->value);
        } else if (has_tag(vec, "grounding-citations")) {
            auto dec = src->decode_response_with_citations(vec.input);
            if (!dec.ok()) {
                report.failures.push_back({vec.name, "source decode_response_with_citations failed: " + std::string(dec.status().message())});
                continue;
            }
            combined_losses.insert(combined_losses.end(), dec->losses.begin(), dec->losses.end());
            auto enc = tgt->encode_response_with_citations(dec->value, dec->citations);
            if (!enc.ok()) {
                report.failures.push_back({vec.name, "target encode_response_with_citations failed: " + std::string(enc.status().message())});
                continue;
            }
            combined_losses.insert(combined_losses.end(), enc->losses.begin(), enc->losses.end());
            actual_output = std::move(enc->value);
        } else {
            auto dec = src->decode_response(vec.input);
            if (!dec.ok()) {
                report.failures.push_back({vec.name, "source decode_response failed: " + std::string(dec.status().message())});
                continue;
            }
            combined_losses.insert(combined_losses.end(), dec->losses.begin(), dec->losses.end());
            auto enc = tgt->encode_response(dec->value);
            if (!enc.ok()) {
                report.failures.push_back({vec.name, "target encode_response failed: " + std::string(enc.status().message())});
                continue;
            }
            combined_losses.insert(combined_losses.end(), enc->losses.begin(), enc->losses.end());
            actual_output = std::move(enc->value);
        }

        auto cmp_s = compare_json(*vec.expected_output, actual_output);
        if (!cmp_s.ok()) {
            report.failures.push_back({vec.name, "Output mismatch: " + std::string(cmp_s.message())});
            continue;
        }
        auto loss_s = compare_losses(vec.expected_losses, combined_losses);
        if (!loss_s.ok()) {
            report.failures.push_back({vec.name, "Loss mismatch: " + std::string(loss_s.message())});
            continue;
        }
    }

    return report;
}

// Decodes a stream vector's `events` array through the converter, appends
// the decoder flush output, and validates the INV-5/INV-6 grammar. Returns
// false after recording the failure in the report; shared by the face-local
// and cross-stream runners.
bool decode_and_validate_stream(StreamConverter& conv,
                                const json::Value& input,
                                const std::string& vector_name,
                                Report& report,
                                std::vector<ir::Event>& stream) {
    const auto* evs = input.find("events");
    if (!evs || !evs->is_array()) {
        report.failures.push_back({vector_name, "stream input missing events array"});
        return false;
    }
    for (const auto& chunk : evs->as_array()) {
        auto chunk_evs = conv.decode_native_event(chunk);
        if (!chunk_evs.ok()) {
            report.failures.push_back({vector_name, "decode_native_event error: " + std::string(chunk_evs.status().message())});
            return false;
        }
        stream.insert(stream.end(), chunk_evs->begin(), chunk_evs->end());
    }
    auto flush_evs = conv.flush_decoder();
    if (!flush_evs.ok()) {
        report.failures.push_back({vector_name, "flush_decoder error: " + std::string(flush_evs.status().message())});
        return false;
    }
    stream.insert(stream.end(), flush_evs->begin(), flush_evs->end());

    auto val_s = ir::validate_event_stream(stream);
    if (!val_s.ok()) {
        report.failures.push_back({vector_name, "stream validation error: " + std::string(val_s.message())});
        return false;
    }
    return true;
}

json::Value citations_json(const std::vector<ir::WebCitation>& citations) {
    json::Value array = json::Value::array();
    for (const auto& citation : citations) {
        json::Value item = json::Value::object();
        item.set("block_index", json::Value::integer(citation.block_index));
        item.set("url", json::Value::string(citation.url));
        item.set("title", json::Value::string(citation.title));
        item.set("start_index", json::Value::integer(citation.start_index));
        item.set("end_index", json::Value::integer(citation.end_index));
        array.push_back(std::move(item));
    }
    return array;
}

StatusOr<Report> run_stream(StreamConverter& conv, const std::filesystem::path& start) {
    auto root = find_repo_root(start);
    if (!root) {
        return invalid_argument("failed to find repo root from: " + start.string());
    }
    OXA_ASSIGN_OR_RETURN(std::vector<Vector> vectors, load_vectors(*root, conv.face(), "stream"));
    if (vectors.empty()) {
        return invalid_argument("no stream vectors found for face: " + std::string(conv.face()));
    }

    Report report;
    report.executed = vectors.size();
    report.skipped = 0;

    for (const auto& vec : vectors) {
        conv.set_vector_tags(vec.tags);
        TagReset<StreamConverter> reset_tags{&conv};
        conv.reset_stream_vector();
        if (vec.conversion == "to-ir") {
            if (!vec.expected_ir.has_value()) {
                report.failures.push_back({vec.name, "stream to-ir missing expected_ir"});
                continue;
            }
            std::vector<ir::Event> stream;
            if (!decode_and_validate_stream(conv, vec.input, vec.name, report, stream)) {
                continue;
            }

            json::Value actual_ir = ir::dump_event_stream(stream);
            auto cmp_s = compare_json(*vec.expected_ir, actual_ir);
            if (!cmp_s.ok()) {
                report.failures.push_back({vec.name, "stream IR mismatch: " + std::string(cmp_s.message())});
                continue;
            }
            auto loss_s = compare_losses(vec.expected_losses, conv.decoder_losses());
            if (!loss_s.ok()) {
                report.failures.push_back({vec.name, "stream loss mismatch: " + std::string(loss_s.message())});
                continue;
            }
            if (vec.expected_citations.has_value()) {
                std::vector<ir::WebCitation> actual_citations;
                for (const auto& event : stream) {
                    if (const auto* delta = std::get_if<ir::MessageDelta>(&event)) {
                        actual_citations.insert(actual_citations.end(), delta->citations.begin(),
                                                delta->citations.end());
                    }
                }
                auto citation_s =
                    compare_json(*vec.expected_citations, citations_json(actual_citations));
                if (!citation_s.ok()) {
                    report.failures.push_back(
                        {vec.name, "stream citations mismatch: " + std::string(citation_s.message())});
                    continue;
                }
            }
        } else if (vec.conversion == "from-ir") {
            if (!vec.expected_output.has_value()) {
                report.failures.push_back({vec.name, "stream from-ir missing expected_output"});
                continue;
            }
            auto ir_events_res = ir::load_event_stream(vec.input);
            if (!ir_events_res.ok()) {
                report.failures.push_back({vec.name, "load_event_stream error: " + std::string(ir_events_res.status().message())});
                continue;
            }
            auto val_s = ir::validate_event_stream_for_encoder(*ir_events_res);
            if (!val_s.ok()) {
                report.failures.push_back({vec.name, "stream validation for encoder error: " + std::string(val_s.message())});
                continue;
            }

            std::vector<json::Value> actual_chunks;
            std::vector<ir::Loss> stream_losses;
            bool ok = true;
            for (const auto& ev : *ir_events_res) {
                auto apply_res = conv.apply_ir_event(ev);
                if (!apply_res.ok()) {
                    report.failures.push_back({vec.name, "apply_ir_event error: " + std::string(apply_res.status().message())});
                    ok = false;
                    break;
                }
                actual_chunks.insert(actual_chunks.end(), apply_res->value.begin(), apply_res->value.end());
                stream_losses.insert(stream_losses.end(), apply_res->losses.begin(), apply_res->losses.end());
            }
            if (!ok) continue;

            const auto* expected_chunks = vec.expected_output->find("events");
            json::Value act_events_json = json::Value::array();
            for (const auto& c : actual_chunks) act_events_json.push_back(c);

            if (expected_chunks) {
                auto cmp_s = compare_json(*expected_chunks, act_events_json);
                if (!cmp_s.ok()) {
                    report.failures.push_back({vec.name, "stream output mismatch: " + std::string(cmp_s.message())});
                    continue;
                }
            }
            auto loss_s = compare_losses(vec.expected_losses, stream_losses);
            if (!loss_s.ok()) {
                report.failures.push_back({vec.name, "stream loss mismatch: " + std::string(loss_s.message())});
                continue;
            }
        } else {
            report.failures.push_back({vec.name, "unknown stream conversion: " + vec.conversion});
        }
    }

    return report;
}

StatusOr<Report> run_cross_stream(StreamConverter& source,
                                  StreamConverter& target,
                                  const std::filesystem::path& start) {
    auto root = find_repo_root(start);
    if (!root) {
        return invalid_argument("failed to find repo root from: " + start.string());
    }
    OXA_ASSIGN_OR_RETURN(std::vector<Vector> vectors, load_vectors(*root, "cross", "stream"));

    std::vector<const Vector*> matched;
    for (const auto& vec : vectors) {
        if (vec.conversion == "protocol-to-protocol" &&
            vec.source_protocol == source.face() &&
            vec.target_protocol == target.face()) {
            matched.push_back(&vec);
        }
    }
    if (matched.empty()) {
        return invalid_argument("no cross stream vectors found for pair " +
                                std::string(source.face()) + " -> " +
                                std::string(target.face()));
    }

    Report report;
    for (const auto* vec : matched) {
        TagReset<StreamConverter> reset_tags{target.face() == "chatcompletions" ? &target : nullptr};
        if (target.face() == "chatcompletions") {
            if (vector_wants_gemini_compat(*vec)) {
                target.set_vector_tags({"gemini-compat-encode"});
            } else {
                target.set_vector_tags({});
            }
        }
        source.reset_stream_vector();
        target.reset_stream_vector();
        if (!vec->expected_output.has_value()) {
            report.failures.push_back({vec->name, "cross stream vector missing expected_output"});
            continue;
        }
        std::vector<ir::Event> stream;
        if (!decode_and_validate_stream(source, vec->input, vec->name, report, stream)) {
            continue;
        }

        std::vector<json::Value> actual_events;
        std::vector<ir::Loss> combined_losses = source.decoder_losses();
        bool encoded = true;
        for (const auto& ev : stream) {
            auto apply_res = target.apply_ir_event(ev);
            if (!apply_res.ok()) {
                report.failures.push_back({vec->name, "apply_ir_event error: " + std::string(apply_res.status().message())});
                encoded = false;
                break;
            }
            actual_events.insert(actual_events.end(), apply_res->value.begin(), apply_res->value.end());
            combined_losses.insert(combined_losses.end(), apply_res->losses.begin(), apply_res->losses.end());
        }
        if (!encoded) continue;

        json::Value act_events_json = json::Value::array();
        for (const auto& e : actual_events) act_events_json.push_back(e);

        const auto* expected_chunks = vec->expected_output->find("events");
        if (!expected_chunks) {
            report.failures.push_back({vec->name, "cross stream expected_output missing events array"});
            continue;
        }
        auto cmp_s = compare_json(*expected_chunks, act_events_json);
        if (!cmp_s.ok()) {
            report.failures.push_back({vec->name, "cross stream output mismatch: " + std::string(cmp_s.message())});
            continue;
        }
        auto loss_s = compare_losses(vec->expected_losses, combined_losses);
        if (!loss_s.ok()) {
            report.failures.push_back({vec->name, "cross stream loss mismatch: " + std::string(loss_s.message())});
            continue;
        }
    }

    report.executed = matched.size();
    return report;
}

}  // namespace oxa::vectest
