#include "oxa/openai/codex.hpp"
#include "oxa/json.hpp"
#include "utf8.hpp"

#include "codex_fields.hpp"

#include <algorithm>
#include <array>
#include <cstdint>
#include <iterator>
#include <limits>
#include <string>
#include <string_view>
#include <unordered_set>
#include <utility>
#include <vector>

namespace oxa::openai::codex {

const std::string_view CARRIER = fields::kCarrier;

namespace {

constexpr std::string_view kDeclared = "declared";
constexpr std::string_view kObserved = "observed";
constexpr std::string_view kUnknown = "unknown";
constexpr std::string_view kInvalid = "invalid_json";
constexpr std::string_view kDuplicate = "duplicate_key";
constexpr std::string_view kType = "type_mismatch";
constexpr std::string_view kDepth = "depth_limit";
constexpr std::string_view kKeys = "key_limit";
constexpr std::string_view kFields = "field_limit";
constexpr std::string_view kBytes = "byte_limit";

bool flat_known(std::string_view key) {
    return std::find(std::begin(fields::kFlat), std::end(fields::kFlat), key) != std::end(fields::kFlat);
}

template <std::size_t N>
constexpr std::array<TurnField, N> make_turn_fields(
    const std::array<std::pair<std::string_view, std::string_view>, N>& source) {
    std::array<TurnField, N> result{};
    for (std::size_t i = 0; i < N; ++i) {
        result[i] = TurnField{source[i].first, source[i].second};
    }
    return result;
}

constexpr auto kTurnFields = make_turn_fields(fields::kTurn);

std::string_view turn_type(std::string_view key) {
    for (const auto& [name, kind] : fields::kTurn) {
        if (name == key) return kind;
    }
    return {};
}

bool observed_turn(std::string_view key) {
    return std::find(std::begin(fields::kObservedTurn), std::end(fields::kObservedTurn), key) !=
           std::end(fields::kObservedTurn);
}

std::size_t limit(std::size_t value, std::size_t maximum) {
    return value == 0 ? maximum : std::min(value, maximum);
}

// 报告字段数预算：默认 1,024，可调高到硬上限 1,048,576（spec/23）。
std::size_t field_limit(std::size_t value) {
    if (value == 0) return 1024;
    return std::min(value, static_cast<std::size_t>(1 << 20));
}

struct Member {
    std::string key;
    std::string_view kind;
    std::size_t start = 0;
    std::size_t end = 0;
    std::size_t size = 0;  // 值为字符串时，解码后的 UTF-8 字节数
};

// 语法无关的预算扫描：深度、键数按首个超限返回，先于语法与重复键（spec/23）。
std::string_view preflight(std::string_view text, std::size_t max_depth, std::size_t max_keys) {
    std::size_t depth = 0, keys = 0;
    bool quoted = false, escaped = false;
    for (const char c : text) {
        if (escaped) escaped = false;
        else if (quoted && c == '\\') escaped = true;
        else if (c == '"') quoted = !quoted;
        else if (!quoted) {
            if (c == '{' || c == '[') {
                if (++depth > max_depth) return kDepth;
            } else if ((c == '}' || c == ']') && depth > 0) --depth;
            else if (c == ':' && ++keys > max_keys) return kKeys;
        }
    }
    return {};
}

// 只读结构扫描：校验语法和各层重复键，暴露直接成员区间，不构建值树。
// 与 go/openai/codex/inspect.go、ts/src/openai/codex/index.ts 的 Scanner 同构，修改时同步（共享语料校验行为）。
class Scanner {
public:
    // want_key 非空时只收集该键的成员，其余成员只校验、不留存。
    explicit Scanner(std::string_view s,
                     std::size_t collect_cap = std::numeric_limits<std::size_t>::max(),
                     std::string_view want_key = {})
        : s_(s), collect_cap_(collect_cap), want_key_(want_key) {}

    bool truncated() const noexcept { return truncated_; }

    void skip_ws() {
        while (pos_ < s_.size()) {
            const char c = s_[pos_];
            if (c == ' ' || c == '\t' || c == '\n' || c == '\r') ++pos_;
            else break;
        }
    }

    std::string_view value(std::size_t open, std::string_view* kind) {
        skip_ws();
        if (pos_ >= s_.size()) return kInvalid;
        const char c = s_[pos_];
        if (c == '{') { *kind = "object"; return object(open, nullptr); }
        if (c == '[') { *kind = "array"; return array(open); }
        if (c == '"') { *kind = "string"; return string(false, nullptr); }
        if (c == 't') { *kind = "boolean"; return literal("true"); }
        if (c == 'f') { *kind = "boolean"; return literal("false"); }
        if (c == 'n') { *kind = "null"; return literal("null"); }
        if (c == '-' || (c >= '0' && c <= '9')) { *kind = "number"; return number(); }
        return kInvalid;
    }

    std::string_view object(std::size_t open, std::vector<Member>* out) {
        ++pos_;  // {
        skip_ws();
        if (pos_ < s_.size() && s_[pos_] == '}') { ++pos_; return {}; }
        // 重复键用哈希集合检测：向量 + std::find 对大对象是平方复杂度。
        // 必须持有 std::string 拷贝——string_view 指向的 key 在迭代内销毁。
        std::unordered_set<std::string> seen;
        seen.reserve(64);
        for (;;) {
            skip_ws();
            if (pos_ >= s_.size() || s_[pos_] != '"') return kInvalid;
            std::string key;
            const auto err = string(true, &key);
            if (!err.empty()) return err;
            if (!seen.insert(key).second) return kDuplicate;
            skip_ws();
            if (pos_ >= s_.size() || s_[pos_] != ':') return kInvalid;
            ++pos_;
            skip_ws();
            const std::size_t start = pos_;
            std::string_view kind;
            const auto verr = value(open + 1, &kind);
            if (!verr.empty()) return verr;
            const std::size_t end = pos_;
            if (out && (want_key_.empty() || key == want_key_)) {
                if (out->size() < collect_cap_) out->push_back({std::move(key), kind, start, end, decoded_bytes_});
                else truncated_ = true;
            }
            skip_ws();
            if (pos_ >= s_.size()) return kInvalid;
            if (s_[pos_] == ',') { ++pos_; continue; }
            if (s_[pos_] == '}') { ++pos_; return {}; }
            return kInvalid;
        }
    }

    // 整份文档：要求根为对象且无尾随内容；返回根的直接成员。
    std::string_view document(std::vector<Member>* out) {
        skip_ws();
        if (pos_ >= s_.size()) return kInvalid;
        if (s_[pos_] != '{') {
            std::string_view kind;
            const auto err = value(0, &kind);
            if (!err.empty()) return err;
            skip_ws();
            if (pos_ != s_.size()) return kInvalid;
            return kType;
        }
        const auto err = object(0, out);
        if (!err.empty()) return err;
        skip_ws();
        if (pos_ != s_.size()) return kInvalid;
        return {};
    }

private:
    std::string_view array(std::size_t open) {
        ++pos_;  // [
        skip_ws();
        if (pos_ < s_.size() && s_[pos_] == ']') { ++pos_; return {}; }
        for (;;) {
            std::string_view kind;
            const auto err = value(open + 1, &kind);
            if (!err.empty()) return err;
            skip_ws();
            if (pos_ >= s_.size()) return kInvalid;
            if (s_[pos_] == ',') { ++pos_; continue; }
            if (s_[pos_] == ']') { ++pos_; return {}; }
            return kInvalid;
        }
    }

    static int hex_digit(char c) {
        if (c >= '0' && c <= '9') return c - '0';
        if (c >= 'a' && c <= 'f') return c - 'a' + 10;
        if (c >= 'A' && c <= 'F') return c - 'A' + 10;
        return -1;
    }

    std::string_view hex4(std::uint32_t* cp) {
        std::uint32_t value = 0;
        for (int k = 0; k < 4; ++k) {
            if (pos_ >= s_.size()) return kInvalid;
            const int d = hex_digit(s_[pos_++]);
            if (d < 0) return kInvalid;
            value = value * 16 + static_cast<std::uint32_t>(d);
        }
        *cp = value;
        return {};
    }

    static void append_utf8(std::string& out, std::uint32_t cp) {
        if (cp < 0x80) {
            out.push_back(static_cast<char>(cp));
        } else if (cp < 0x800) {
            out.push_back(static_cast<char>(0xC0 | (cp >> 6)));
            out.push_back(static_cast<char>(0x80 | (cp & 0x3F)));
        } else if (cp < 0x10000) {
            out.push_back(static_cast<char>(0xE0 | (cp >> 12)));
            out.push_back(static_cast<char>(0x80 | ((cp >> 6) & 0x3F)));
            out.push_back(static_cast<char>(0x80 | (cp & 0x3F)));
        } else {
            out.push_back(static_cast<char>(0xF0 | (cp >> 18)));
            out.push_back(static_cast<char>(0x80 | ((cp >> 12) & 0x3F)));
            out.push_back(static_cast<char>(0x80 | ((cp >> 6) & 0x3F)));
            out.push_back(static_cast<char>(0x80 | (cp & 0x3F)));
        }
    }

    // 同时累计解码后的 UTF-8 字节数：内层预算可以在解码之前判定。
    std::string_view string(bool decode, std::string* out) {
        ++pos_;  // opening quote
        decoded_bytes_ = 0;
        for (;;) {
            if (pos_ >= s_.size()) return kInvalid;
            const unsigned char c = static_cast<unsigned char>(s_[pos_]);
            if (c == '"') { ++pos_; return {}; }
            if (c < 0x20) return kInvalid;
            if (c != '\\') {
                ++decoded_bytes_;
                if (decode) out->push_back(static_cast<char>(c));
                ++pos_;
                continue;
            }
            ++pos_;
            if (pos_ >= s_.size()) return kInvalid;
            const char e = s_[pos_++];
            if (e == 'u') {
                std::uint32_t cp = 0;
                const auto err = hex4(&cp);
                if (!err.empty()) return err;
                if (cp >= 0xD800 && cp <= 0xDBFF) {
                    if (pos_ + 1 >= s_.size() || s_[pos_] != '\\' || s_[pos_ + 1] != 'u') return kInvalid;
                    pos_ += 2;
                    std::uint32_t lo = 0;
                    const auto lerr = hex4(&lo);
                    if (!lerr.empty()) return lerr;
                    if (lo < 0xDC00 || lo > 0xDFFF) return kInvalid;
                    decoded_bytes_ += 4;
                    if (decode) {
                        const std::uint32_t scalar = 0x10000 + ((cp - 0xD800) << 10) + (lo - 0xDC00);
                        append_utf8(*out, scalar);
                    }
                } else if (cp >= 0xDC00 && cp <= 0xDFFF) {
                    return kInvalid;
                } else {
                    decoded_bytes_ += cp < 0x80 ? 1 : cp < 0x800 ? 2 : 3;
                    if (decode) append_utf8(*out, cp);
                }
                continue;
            }
            ++decoded_bytes_;
            char mapped = 0;
            switch (e) {
                case '"': mapped = '"'; break;
                case '\\': mapped = '\\'; break;
                case '/': mapped = '/'; break;
                case 'b': mapped = '\b'; break;
                case 'f': mapped = '\f'; break;
                case 'n': mapped = '\n'; break;
                case 'r': mapped = '\r'; break;
                case 't': mapped = '\t'; break;
                default: return kInvalid;
            }
            if (decode) out->push_back(mapped);
        }
    }

    std::string_view literal(std::string_view word) {
        if (s_.substr(pos_, word.size()) != word) return kInvalid;
        pos_ += word.size();
        return {};
    }

    std::string_view number() {
        if (pos_ < s_.size() && s_[pos_] == '-') ++pos_;
        if (pos_ >= s_.size()) return kInvalid;
        if (s_[pos_] == '0') {
            ++pos_;
        } else if (s_[pos_] >= '1' && s_[pos_] <= '9') {
            while (pos_ < s_.size() && s_[pos_] >= '0' && s_[pos_] <= '9') ++pos_;
        } else {
            return kInvalid;
        }
        if (pos_ < s_.size() && s_[pos_] == '.') {
            ++pos_;
            if (pos_ >= s_.size() || s_[pos_] < '0' || s_[pos_] > '9') return kInvalid;
            while (pos_ < s_.size() && s_[pos_] >= '0' && s_[pos_] <= '9') ++pos_;
        }
        if (pos_ < s_.size() && (s_[pos_] == 'e' || s_[pos_] == 'E')) {
            ++pos_;
            if (pos_ < s_.size() && (s_[pos_] == '+' || s_[pos_] == '-')) ++pos_;
            if (pos_ >= s_.size() || s_[pos_] < '0' || s_[pos_] > '9') return kInvalid;
            while (pos_ < s_.size() && s_[pos_] >= '0' && s_[pos_] <= '9') ++pos_;
        }
        return {};
    }

    std::string_view s_;
    std::size_t collect_cap_;
    std::string_view want_key_;
    std::size_t decoded_bytes_ = 0;
    bool truncated_ = false;
    std::size_t pos_ = 0;
};

std::string_view decode_string(std::string_view literal_text, std::string* out) {
    auto parsed = json::parse_lossless(literal_text);
    if (!parsed.ok() || !parsed->is_string()) return kInvalid;
    *out = parsed->as_string();
    return {};
}

Report failure(std::string_view source, std::string_view code) {
    const bool over = code.ends_with("_limit");
    return {std::string(source), over ? "limit_exceeded" : "malformed", {}, std::string(code), std::nullopt};
}

// 追加字段并执行跨层累计的字段数预算（spec/23）；超限返回 field_limit。
std::string_view push_field(Report& report, const Options& o, Field field) {
    if (report.fields.size() + 1 > field_limit(o.max_fields)) return kFields;
    report.fields.push_back(std::move(field));
    return {};
}

std::size_t remaining_fields(const Options& o, const Report& report) {
    const auto cap = field_limit(o.max_fields);
    return report.fields.size() < cap ? cap - report.fields.size() : 0;
}

// 依据 direct 成员填充字段；meta_path 为内层键的路径前缀。
std::string_view collect_turn(std::string_view text, const Options& o, Report* report) {
    if (text.size() > limit(o.max_turn_bytes, 1 << 20)) return kBytes;
    std::vector<Member> members;
    if (const auto pf = preflight(text, limit(o.max_depth, 128), limit(o.max_keys, 1 << 20));
        !pf.empty()) return pf;
    Scanner scanner(text, remaining_fields(o, *report));
    const auto err = scanner.document(&members);
    if (!err.empty()) return err;
    if (scanner.truncated()) return kFields;
    for (const auto& m : members) {
        const auto expected = turn_type(m.key);
        if (!expected.empty() && expected != "any" && expected != m.kind) return kType;
        const char* classification = !expected.empty() ? "declared" : observed_turn(m.key) ? "observed" : "unknown";
        if (const auto perr = push_field(*report, o,
                                         {{"client_metadata", std::string(fields::kCarrier), m.key}, classification,
                                          std::string(m.kind)});
            !perr.empty()) return perr;
        if (m.key == "ui_locale" && o.include_ui_locale && m.kind == "string") {
            std::string value;
            const auto derr = decode_string(text.substr(m.start, m.end - m.start), &value);
            if (!derr.empty()) return derr;
            report->ui_locale = std::move(value);
        }
    }
    return {};
}

Report inspect(std::string_view raw, bool turn, const Options& o) {
    const std::string_view source = turn ? "turn" : "request";
    const std::size_t bytes = turn ? limit(o.max_turn_bytes, 1 << 20) : limit(o.max_request_bytes, 32 << 20);
    if (raw.size() > bytes) return failure(source, kBytes);
    if (!is_valid_utf8(raw)) return failure(source, kInvalid);
    Report report{std::string(source), "parsed", {}, {}, std::nullopt};
    if (turn) {
        const auto err = collect_turn(raw, o, &report);
        if (!err.empty()) return failure(source, err);
        return report;
    }
    // 根对象只保留 client_metadata 成员，其余顶层成员只校验、不留存。
    std::vector<Member> root;
    if (const auto pf = preflight(raw, limit(o.max_depth, 128), limit(o.max_keys, 1 << 20));
        !pf.empty()) return failure(source, pf);
    Scanner scanner(raw, std::numeric_limits<std::size_t>::max(), "client_metadata");
    const auto err = scanner.document(&root);
    if (!err.empty()) return failure(source, err);
    if (root.empty()) return {std::string(source), "absent", {}, {}, std::nullopt};
    const auto it = root.begin();
    if (it->kind != "object") return failure(source, kType);
    const std::string_view meta = raw.substr(it->start, it->end - it->start);
    std::vector<Member> members;
    if (const auto pf = preflight(meta, limit(o.max_depth, 128), limit(o.max_keys, 1 << 20));
        !pf.empty()) return failure(source, pf);
    Scanner meta_scanner(meta, remaining_fields(o, report));
    const auto merr = meta_scanner.document(&members);
    if (!merr.empty()) return failure(source, merr);
    if (meta_scanner.truncated()) return failure(source, kFields);
    for (const auto& m : members) {
        if (m.kind != "string") return failure(source, kType);
        if (const auto perr = push_field(report, o,
                                         {{"client_metadata", m.key},
                                          flat_known(m.key) ? "declared" : "unknown", "string"});
            !perr.empty()) return failure(source, perr);
        if (m.key == fields::kCarrier) {
            // 内层字节预算先于载体解码（spec/23）：超限时不构造解码副本。
            if (m.size > limit(o.max_turn_bytes, 1 << 20)) return failure(source, kBytes);
            std::string turn_text;
            const auto derr = decode_string(meta.substr(m.start, m.end - m.start), &turn_text);
            if (!derr.empty()) return failure(source, derr);
            const auto terr = collect_turn(turn_text, o, &report);
            if (!terr.empty()) return failure(source, terr);
        }
    }
    return report;
}

}  // namespace

Report inspect_request(std::string_view raw, const Options& options) {
    return inspect(raw, false, options);
}

Report inspect_turn(std::string_view raw, const Options& options) {
    return inspect(raw, true, options);
}

FieldCatalog catalog() {
    return FieldCatalog{
        std::span<const std::string_view>(fields::kFlat),
        std::span<const TurnField>(kTurnFields),
        std::span<const std::string_view>(fields::kObservedTurn),
    };
}

TurnClassification classify_turn_key(std::string_view key) {
    const auto kind = turn_type(key);
    if (!kind.empty()) return {kDeclared, kind, true};
    if (observed_turn(key)) return {kObserved, std::nullopt, true};
    return {kUnknown, std::nullopt, false};
}

FlatClassification classify_flat_key(std::string_view key) {
    if (flat_known(key)) return {kDeclared, true};
    return {kUnknown, false};
}

}  // namespace oxa::openai::codex
