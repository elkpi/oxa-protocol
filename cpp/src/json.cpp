#include "oxa/json.hpp"

#include "json_source.hpp"

#include <charconv>
#include <cmath>
#include <cstdio>
#include <memory>

namespace oxa::json {
namespace {

class Parser {
public:
    explicit Parser(std::string_view text, bool allow_raw_numbers = false,
                    std::vector<std::vector<std::string_view>> raw_number_paths = {})
        : source_(std::make_shared<std::string>(text)), text_(*source_),
          allow_raw_numbers_(allow_raw_numbers), raw_number_paths_(std::move(raw_number_paths)) {
        track_paths_ = allow_raw_numbers_ && !raw_number_paths_.empty();
    }

    StatusOr<Value> parse_document() {
        skip_ws();
        OXA_ASSIGN_OR_RETURN(Value v, parse_value(0));
        skip_ws();
        if (pos_ != text_.size()) {
            return invalid_argument("json: trailing characters after document");
        }
        return v;
    }

private:
    static constexpr std::size_t kMaxDepth = 512;

    std::shared_ptr<const std::string> source_;
    std::string_view text_;
    bool allow_raw_numbers_ = false;
    bool track_paths_ = false;
    std::vector<std::vector<std::string_view>> raw_number_paths_;
    std::vector<std::string_view> path_;
    std::size_t pos_ = 0;

    bool raw_number_allowed() const noexcept {
        if (!allow_raw_numbers_) return false;
        // No path filter means every number may stay raw (parse_lossless).
        if (raw_number_paths_.empty()) return true;
        const auto matches = [this](const std::vector<std::string_view>& prefix) {
            if (path_.size() < prefix.size()) return false;
            for (std::size_t i = 0; i < prefix.size(); ++i) {
                if (path_[i] != prefix[i]) return false;
            }
            return true;
        };
        for (const auto& prefix : raw_number_paths_) {
            if (matches(prefix)) return true;
        }
        return false;
    }

    char peek() const noexcept { return pos_ < text_.size() ? text_[pos_] : '\0'; }

    void skip_ws() noexcept {
        while (pos_ < text_.size()) {
            char c = text_[pos_];
            if (c == ' ' || c == '\t' || c == '\n' || c == '\r') {
                ++pos_;
            } else {
                break;
            }
        }
    }

    StatusOr<Value> parse_value(std::size_t depth) {
        if (depth > kMaxDepth) {
            return resource_exhausted("json: nesting too deep");
        }
        char c = peek();
        switch (c) {
            case '{': return parse_object(depth);
            case '[': return parse_array(depth);
            case '"': {
                const std::size_t start = pos_;
                OXA_ASSIGN_OR_RETURN(std::string s, parse_string_body());
                return finish(Value::string(std::move(s)), start);
            }
            case 't': return parse_literal("true", Value::boolean(true));
            case 'f': return parse_literal("false", Value::boolean(false));
            case 'n': return parse_literal("null", Value::null());
            default: return parse_number();
        }
    }

    StatusOr<Value> parse_literal(const char* word, Value out) {
        std::string_view w(word);
        if (text_.substr(pos_, w.size()) != w) {
            return invalid_argument("json: invalid literal");
        }
        const std::size_t start = pos_;
        pos_ += w.size();
        return finish(std::move(out), start);
    }

    StatusOr<Value> parse_object(std::size_t depth) {
        const std::size_t start = pos_;
        if (pos_ >= text_.size() || text_[pos_] != '{') {
            return invalid_argument("json: expected '{'");
        }
        ++pos_;
        Object obj;
        skip_ws();
        if (peek() == '}') {
            ++pos_;
            return finish(Value::object(std::move(obj)), start);
        }
        while (true) {
            skip_ws();
            OXA_ASSIGN_OR_RETURN(std::string key, parse_string_body());
            skip_ws();
            if (pos_ >= text_.size() || text_[pos_] != ':') {
                return invalid_argument("json: expected ':'");
            }
            ++pos_;
            skip_ws();
            if (track_paths_) path_.push_back(key);
            OXA_ASSIGN_OR_RETURN(Value v, parse_value(depth + 1));
            if (track_paths_) path_.pop_back();
            auto inserted = obj.try_emplace(std::move(key), std::move(v));
            if (!inserted.second) {
                return invalid_argument("json: duplicate object key: " + key);
            }
            skip_ws();
            char c = peek();
            if (c == ',') {
                ++pos_;
                continue;
            }
            if (c == '}') {
                ++pos_;
                break;
            }
            return invalid_argument("json: expected ',' or '}' in object");
        }
        return finish(Value::object(std::move(obj)), start);
    }

    StatusOr<Value> parse_array(std::size_t depth) {
        const std::size_t start = pos_;
        if (pos_ >= text_.size() || text_[pos_] != '[') {
            return invalid_argument("json: expected '['");
        }
        ++pos_;
        Array arr;
        skip_ws();
        if (peek() == ']') {
            ++pos_;
            return finish(Value::array(std::move(arr)), start);
        }
        while (true) {
            skip_ws();
            OXA_ASSIGN_OR_RETURN(Value val, parse_value(depth + 1));
            arr.push_back(std::move(val));
            skip_ws();
            char c = peek();
            if (c == ',') {
                ++pos_;
                continue;
            }
            if (c == ']') {
                ++pos_;
                break;
            }
            return invalid_argument("json: expected ',' or ']' in array");
        }
        return finish(Value::array(std::move(arr)), start);
    }

    StatusOr<std::string> parse_string_body() {
        if (pos_ >= text_.size() || text_[pos_] != '"') {
            return invalid_argument("json: expected '\"'");
        }
        ++pos_;
        // Most strings have no escapes; scan to the closing quote and copy
        // the whole run in one allocation.
        const std::size_t run_start = pos_;
        while (pos_ < text_.size()) {
            const unsigned char c = static_cast<unsigned char>(text_[pos_]);
            if (c == '"') {
                std::string out(text_.substr(run_start, pos_ - run_start));
                ++pos_;
                return out;
            }
            if (c == '\\' || c < 0x20) break;
            ++pos_;
        }
        std::string out(text_.substr(run_start, pos_ - run_start));
        while (true) {
            if (pos_ >= text_.size()) {
                return invalid_argument("json: unterminated string");
            }
            char c = text_[pos_];
            if (c == '"') {
                ++pos_;
                return out;
            }
            if (c == '\\') {
                ++pos_;
                if (pos_ >= text_.size()) {
                    return invalid_argument("json: unterminated escape");
                }
                char esc = text_[pos_++];
                switch (esc) {
                    case '"': out += '"'; break;
                    case '\\': out += '\\'; break;
                    case '/': out += '/'; break;
                    case 'b': out += '\b'; break;
                    case 'f': out += '\f'; break;
                    case 'n': out += '\n'; break;
                    case 'r': out += '\r'; break;
                    case 't': out += '\t'; break;
                    case 'u': {
                        OXA_ASSIGN_OR_RETURN(std::string uesc, parse_unicode_escape());
                        out += uesc;
                        break;
                    }
                    default: return invalid_argument("json: invalid escape character");
                }
            } else if (static_cast<unsigned char>(c) < 0x20) {
                return invalid_argument("json: control character in string");
            } else {
                out += c;
                ++pos_;
            }
        }
    }

    StatusOr<std::uint32_t> parse_hex4() {
        if (pos_ + 4 > text_.size()) {
            return invalid_argument("json: truncated \\u escape");
        }
        std::uint32_t cp = 0;
        for (int i = 0; i < 4; ++i) {
            char c = text_[pos_++];
            cp <<= 4;
            if (c >= '0' && c <= '9') {
                cp |= static_cast<std::uint32_t>(c - '0');
            } else if (c >= 'a' && c <= 'f') {
                cp |= static_cast<std::uint32_t>(c - 'a' + 10);
            } else if (c >= 'A' && c <= 'F') {
                cp |= static_cast<std::uint32_t>(c - 'A' + 10);
            } else {
                return invalid_argument("json: invalid \\u escape");
            }
        }
        return cp;
    }

    static std::string encode_utf8(std::uint32_t cp) {
        std::string out;
        if (cp < 0x80) {
            out += static_cast<char>(cp);
        } else if (cp < 0x800) {
            out += static_cast<char>(0xC0 | (cp >> 6));
            out += static_cast<char>(0x80 | (cp & 0x3F));
        } else if (cp < 0x10000) {
            out += static_cast<char>(0xE0 | (cp >> 12));
            out += static_cast<char>(0x80 | ((cp >> 6) & 0x3F));
            out += static_cast<char>(0x80 | (cp & 0x3F));
        } else {
            out += static_cast<char>(0xF0 | (cp >> 18));
            out += static_cast<char>(0x80 | ((cp >> 12) & 0x3F));
            out += static_cast<char>(0x80 | ((cp >> 6) & 0x3F));
            out += static_cast<char>(0x80 | (cp & 0x3F));
        }
        return out;
    }

    StatusOr<std::string> parse_unicode_escape() {
        OXA_ASSIGN_OR_RETURN(std::uint32_t cp, parse_hex4());
        if (cp >= 0xD800 && cp <= 0xDBFF) {
            if (pos_ + 1 < text_.size() && text_[pos_] == '\\' && text_[pos_ + 1] == 'u') {
                pos_ += 2;
                OXA_ASSIGN_OR_RETURN(std::uint32_t lo, parse_hex4());
                if (lo >= 0xDC00 && lo <= 0xDFFF) {
                    cp = 0x10000 + ((cp - 0xD800) << 10) + (lo - 0xDC00);
                    return encode_utf8(cp);
                }
            }
            return invalid_argument("json: invalid surrogate pair");
        }
        if (cp >= 0xDC00 && cp <= 0xDFFF) {
            return invalid_argument("json: lone low surrogate");
        }
        return encode_utf8(cp);
    }

    // Classifies a double token that std::from_chars rejected as out of
    // range. A JSON number whose correctly rounded value is zero (true
    // underflow, below ~4.9e-324) parses as signed zero like the other
    // language parsers; anything else (overflow to infinity) stays a
    // structural error. Returns false when the token is not underflow.
    static bool token_underflows_to_zero(std::string_view tok, double* out) {
        std::size_t pos = 0;
        bool negative = false;
        if (!tok.empty() && (tok[0] == '+' || tok[0] == '-')) {
            negative = tok[0] == '-';
            pos = 1;
        }
        const std::size_t int_begin = pos;
        while (pos < tok.size() && tok[pos] >= '0' && tok[pos] <= '9') ++pos;
        const std::size_t int_end = pos;
        std::size_t frac_count = 0;
        if (pos < tok.size() && tok[pos] == '.') {
            ++pos;
            const std::size_t frac_begin = pos;
            while (pos < tok.size() && tok[pos] >= '0' && tok[pos] <= '9') ++pos;
            frac_count = pos - frac_begin;
        }
        long long exponent = 0;
        if (pos < tok.size() && (tok[pos] == 'e' || tok[pos] == 'E')) {
            ++pos;
            bool exp_negative = false;
            if (pos < tok.size() && (tok[pos] == '+' || tok[pos] == '-')) {
                exp_negative = tok[pos] == '-';
                ++pos;
            }
            long long parsed_exp = 0;
            std::size_t exp_digits = 0;
            while (pos < tok.size() && tok[pos] >= '0' && tok[pos] <= '9') {
                if (parsed_exp < 1000000) parsed_exp = parsed_exp * 10 + (tok[pos] - '0');
                ++pos;
                ++exp_digits;
            }
            if (exp_digits == 0) return false;
            exponent = exp_negative ? -parsed_exp : parsed_exp;
        }
        if (pos != tok.size()) return false;
        const long long int_len = static_cast<long long>(int_end - int_begin);
        // Find the first significant digit within the mantissa.
        bool found = false;
        long long sig = 0;
        for (long long i = 0; i < int_len && !found; ++i) {
            if (tok[static_cast<std::size_t>(int_begin + i)] != '0') {
                sig = i;
                found = true;
            }
        }
        if (!found) {
            for (long long i = 0; i < static_cast<long long>(frac_count) && !found; ++i) {
                if (tok[static_cast<std::size_t>(int_end + i)] != '0') {
                    sig = int_len + i;
                    found = true;
                }
            }
        }
        if (!found) return false;  // Exact zero; from_chars never rejects it.
        // The value is d.ddd x 10^effective with the first significant digit
        // as the leading digit of the mantissa.
        const long long effective = int_len - 1 - sig + exponent;
        if (effective <= -325) {
            *out = negative ? -0.0 : 0.0;
            return true;
        }
        if (effective == -324) {
            const std::size_t first_index = sig < int_len
                                                ? static_cast<std::size_t>(int_begin + sig)
                                                : static_cast<std::size_t>(int_end + (sig - int_len));
            const char digit = tok[first_index];
            if (digit >= '1' && digit <= '4') {
                // Below the ~4.94e-324 round-to-subnormal boundary.
                *out = negative ? -0.0 : 0.0;
                return true;
            }
        }
        return false;
    }

    StatusOr<Value> parse_number() {
        const std::size_t start = pos_;
        if (peek() == '-') ++pos_;
        if (pos_ >= text_.size()) {
            return invalid_argument("json: invalid number");
        }
        if (text_[pos_] == '0') {
            ++pos_;
            if (pos_ < text_.size() && text_[pos_] >= '0' && text_[pos_] <= '9') {
                return invalid_argument("json: leading zeros are not allowed in numbers");
            }
        } else if (text_[pos_] >= '1' && text_[pos_] <= '9') {
            ++pos_;
            while (pos_ < text_.size() && text_[pos_] >= '0' && text_[pos_] <= '9') {
                ++pos_;
            }
        } else {
            return invalid_argument("json: invalid number");
        }

        bool is_double = false;
        if (pos_ < text_.size() && text_[pos_] == '.') {
            is_double = true;
            ++pos_;
            if (pos_ >= text_.size() || text_[pos_] < '0' || text_[pos_] > '9') {
                return invalid_argument("json: invalid number fraction");
            }
            while (pos_ < text_.size() && text_[pos_] >= '0' && text_[pos_] <= '9') {
                ++pos_;
            }
        }
        if (pos_ < text_.size() && (text_[pos_] == 'e' || text_[pos_] == 'E')) {
            is_double = true;
            ++pos_;
            if (pos_ < text_.size() && (text_[pos_] == '+' || text_[pos_] == '-')) ++pos_;
            if (pos_ >= text_.size() || text_[pos_] < '0' || text_[pos_] > '9') {
                return invalid_argument("json: invalid number exponent");
            }
            while (pos_ < text_.size() && text_[pos_] >= '0' && text_[pos_] <= '9') {
                ++pos_;
            }
        }
        std::string_view tok = text_.substr(start, pos_ - start);
        if (!is_double) {
            std::int64_t out = 0;
            auto [ptr, ec] = std::from_chars(tok.data(), tok.data() + tok.size(), out);
            if (ec == std::errc()) {
                return finish(Value::integer(out), start);
            }
            if (ec == std::errc::result_out_of_range) {
                if (raw_number_allowed()) return finish(Value::raw(std::string(tok)), start);
                return resource_exhausted("json: integer out of range");
            }
            return invalid_argument("json: invalid integer");
        }
        double d = 0;
        auto [ptr2, ec2] = std::from_chars(tok.data(), tok.data() + tok.size(), d);
        if (ec2 != std::errc()) {
            if (ec2 == std::errc::result_out_of_range) {
                if (raw_number_allowed()) return finish(Value::raw(std::string(tok)), start);
                if (token_underflows_to_zero(tok, &d)) return finish(Value::real(d), start);
            }
            return invalid_argument("json: invalid number");
        }
        return finish(Value::real(d), start);
    }

    Value finish(Value v, std::size_t start) {
        v.set_span(static_cast<std::uint32_t>(start), static_cast<std::uint32_t>(pos_), source_);
        return v;
    }
};

void append_escaped(std::string& out, std::string_view s) {
    out += '"';
    for (char c : s) {
        switch (c) {
            case '"': out += "\\\""; break;
            case '\\': out += "\\\\"; break;
            case '\b': out += "\\b"; break;
            case '\f': out += "\\f"; break;
            case '\n': out += "\\n"; break;
            case '\r': out += "\\r"; break;
            case '\t': out += "\\t"; break;
            default:
                if (static_cast<unsigned char>(c) < 0x20) {
                    char buf[8];
                    std::snprintf(buf, sizeof(buf), "\\u%04x", static_cast<unsigned char>(c));
                    out += buf;
                } else {
                    out += c;
                }
        }
    }
    out += '"';
}

void append_double(std::string& out, double d) {
    if (!std::isfinite(d)) {
        out += "null";
        return;
    }
    char buf[64];
    auto res = std::to_chars(buf, buf + sizeof(buf), d);
    std::string_view s(buf, static_cast<std::size_t>(res.ptr - buf));
    out.append(s);
    if (s.find('.') == std::string_view::npos && s.find('e') == std::string_view::npos &&
        s.find('E') == std::string_view::npos) {
        out.append(".0");
    }
}

void serialize_to(std::string& out, const Value& v) {
    switch (v.kind()) {
        case Value::Kind::Null: out += "null"; break;
        case Value::Kind::Bool: out += v.as_bool() ? "true" : "false"; break;
        case Value::Kind::Int: out += std::to_string(v.as_int()); break;
        case Value::Kind::Double: append_double(out, v.as_double()); break;
        case Value::Kind::String: append_escaped(out, v.as_string()); break;
        case Value::Kind::Raw: out += v.as_raw_text(); break;
        case Value::Kind::Array: {
            out += '[';
            bool first = true;
            for (const Value& item : v.as_array()) {
                if (!first) out += ',';
                first = false;
                serialize_to(out, item);
            }
            out += ']';
            break;
        }
        case Value::Kind::Object: {
            // Replay is explicit and needs a slice: preserve_source falls back
            // to serialize for a value without one, which would recurse here.
            // A root object from ordinary parse also spans its whole buffer,
            // and that must stay on the sorted-key path.
            if (v.replays_source() && !v.raw_slice().empty()) {
                auto preserved = preserve_source(v);
                if (preserved.ok() && preserved->is_raw()) {
                    out += preserved->as_raw_text();
                    break;
                }
                // The plan text is stale. Fall back to the lossless writer so
                // numbers whose source token is not canonical (for example
                // -0 or 1.500) keep their spelling (N-SC-13).
                out += json::detail::schema_text(v);
                break;
            }
            out += '{';
            bool first = true;
            for (const auto& [k, item] : v.as_object()) {
                if (!first) out += ',';
                first = false;
                append_escaped(out, k);
                out += ':';
                serialize_to(out, item);
            }
            out += '}';
            break;
        }
    }
}

bool equal_values(const Value& a, const Value& b);

// A rounded double may compare equal after a caller replaces it with a
// different source number. Keep the source-token check separate from ordinary
// structural equality: this check decides whether source text is safe to replay.
bool source_numbers_match(const Value& original, const Value& current) {
    // A caller may swap a whole subtree for a raw span (for example a new tool
    // schema). Two raw tokens guard the replay by their text; a raw side that
    // parses to a value is compared against the other side. A token that stays
    // raw after parsing (outside the native numeric range) cannot be checked
    // against a plain number and does not block the replay.
    if (original.is_raw() && current.is_raw()) return original.as_raw_text() == current.as_raw_text();
    if (original.is_raw() || current.is_raw()) {
        const Value& raw_side = original.is_raw() ? original : current;
        const Value& other_side = original.is_raw() ? current : original;
        auto parsed = parse_lossless(raw_side.as_raw_text());
        if (!parsed.ok() || parsed->is_raw()) return true;
        return source_numbers_match(other_side, *parsed);
    }
    if (original.is_object() && current.is_object()) {
        for (const auto& [key, child] : original.as_object()) {
            const auto* other = current.find(key);
            if (!other || !source_numbers_match(child, *other)) return false;
        }
    } else if (original.is_array() && current.is_array()) {
        if (original.as_array().size() != current.as_array().size()) return false;
        for (std::size_t i = 0; i < original.as_array().size(); ++i) {
            if (!source_numbers_match(original.as_array()[i], current.as_array()[i])) return false;
        }
    } else if (original.is_number() && (current.is_number() || current.is_raw())) {
        const auto left = original.raw_slice();
        const auto right = current.raw_slice();
        if (!left.empty() && (right.empty() || left != right)) return false;
    }
    return true;
}

bool equal_numbers(const Value& a, const Value& b) {
    if (a.is_int() && b.is_int()) return a.as_int() == b.as_int();
    if (a.is_double() && b.is_double()) return a.as_double() == b.as_double();
    return false;  // Int vs Double are distinct (INV-7).
}

bool equal_values(const Value& a, const Value& b) {
    if (a.is_raw() || b.is_raw()) {
        auto pa_res = a.is_raw() ? parse_lossless(a.as_raw_text()) : StatusOr<Value>(a);
        auto pb_res = b.is_raw() ? parse_lossless(b.as_raw_text()) : StatusOr<Value>(b);
        if (!pa_res.ok() || !pb_res.ok()) return false;
        if (pa_res->is_raw() || pb_res->is_raw()) {
            return pa_res->is_raw() && pb_res->is_raw() && pa_res->as_raw_text() == pb_res->as_raw_text();
        }
        return equal_values(*pa_res, *pb_res);
    }
    if (a.is_object() && b.is_object()) {
        const Object& oa = a.as_object();
        const Object& ob = b.as_object();
        if (oa.size() != ob.size()) return false;
        for (const auto& [k, va] : oa) {
            auto it = ob.find(k);
            if (it == ob.end() || !equal_values(va, it->second)) return false;
        }
        return true;
    }
    if (a.is_array() && b.is_array()) {
        const Array& aa = a.as_array();
        const Array& ab = b.as_array();
        if (aa.size() != ab.size()) return false;
        for (std::size_t i = 0; i < aa.size(); ++i) {
            if (!equal_values(aa[i], ab[i])) return false;
        }
        return true;
    }
    if (a.is_number() && b.is_number()) return equal_numbers(a, b);
    if (a.kind() != b.kind()) return false;
    switch (a.kind()) {
        case Value::Kind::Null: return true;
        case Value::Kind::Bool: return a.as_bool() == b.as_bool();
        case Value::Kind::String: return a.as_string() == b.as_string();
        default: return false;
    }
}

}  // namespace

StatusOr<Value> parse(std::string_view text) {
    return Parser(text).parse_document();
}

StatusOr<Value> parse_lossless(std::string_view text) {
    return Parser(text, true).parse_document();
}

StatusOr<Value> parse_preserving_schema(std::string_view text, std::vector<std::string_view> path) {
    // Single-path convenience wrapper over the multi-path entry.
    return Parser(text, true, {std::move(path)}).parse_document();
}

StatusOr<Value> parse_preserving_number_paths(
    std::string_view text, std::vector<std::vector<std::string_view>> paths) {
    return Parser(text, true, std::move(paths)).parse_document();
}

std::string serialize(const Value& v) {
    std::string out;
    serialize_to(out, v);
    return out;
}

StatusOr<Value> preserve_source(const Value& v) {
    const auto raw = v.raw_slice();
    if (raw.empty() || v.is_raw()) {
        if (!parse_lossless(serialize(v)).ok()) return invalid_argument("JSON value contains invalid raw text");
        return v;
    }
    auto parsed = parse_lossless(raw);
    if (!parsed.ok() || !equal_values(*parsed, v) || !source_numbers_match(*parsed, v)) {
        return invalid_argument("JSON source no longer matches value");
    }
    return Value::raw(std::string(raw));
}

bool structurally_equal(const Value& a, const Value& b) {
    return equal_values(a, b);
}

}  // namespace oxa::json
