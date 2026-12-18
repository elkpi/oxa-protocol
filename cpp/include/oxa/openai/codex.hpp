#pragma once

#include <cstddef>
#include <optional>
#include <span>
#include <string>
#include <string_view>
#include <vector>

namespace oxa::openai::codex {

// 内层 turn 元数据的载体键，值为 "x-codex-turn-metadata"（spec/23）。
// 与生成表的 kCarrier 一致性由 codex.cpp 的 static_assert 锁定。
inline constexpr std::string_view CARRIER = "x-codex-turn-metadata";

// spec/23：max_fields 可调高到硬上限，其余非零值只能收紧本地资源预算。
struct Options {
    bool include_ui_locale = false;
    std::size_t max_request_bytes = 0;
    std::size_t max_turn_bytes = 0;
    std::size_t max_depth = 0;
    std::size_t max_keys = 0;
    std::size_t max_fields = 0;
};

struct Field {
    std::vector<std::string> path;
    std::string classification;
    std::string type;
};

// 内层已声明键及其声明类型。
struct TurnField {
    std::string_view key;
    std::string_view kind;
};

// 本次发布内置的 Codex 字段清单（spec/23）；三个集合按键名升序。
struct FieldCatalog {
    std::span<const std::string_view> declared_flat;
    std::span<const TurnField> declared_turn;
    std::span<const std::string_view> observed_turn;
};

// 内层键的分类结果；kind 只在 declared 时存在。
struct TurnClassification {
    std::string_view classification;
    std::optional<std::string_view> kind;
    bool listed = false;
};

// 外层键的分类结果；外层没有 observed 分类。
struct FlatClassification {
    std::string_view classification;
    bool listed = false;
};

// 路径包含不可信键名。失败时 fields 为空且不返回任何原值。
struct Report {
    std::string source;
    std::string status;
    std::vector<Field> fields;
    std::string code;
    std::optional<std::string> ui_locale;
};

// 两个入口独立于协议转换。inspect_turn 接收解出的对象文本，例如兼容头值。
Report inspect_request(std::string_view raw, const Options& options = {});
Report inspect_turn(std::string_view raw, const Options& options = {});

// 返回本次发布内置的字段清单；视图指向静态只读数据。
FieldCatalog catalog();
// 按清单对内层 turn 键分类；不读取载荷，不做类型匹配，键名区分大小写。
TurnClassification classify_turn_key(std::string_view key);
// 按清单对外层 client_metadata 键分类；外层没有观测分类。
FlatClassification classify_flat_key(std::string_view key);

}  // namespace oxa::openai::codex
