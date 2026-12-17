#pragma once

#include <cstddef>
#include <optional>
#include <string>
#include <string_view>
#include <vector>

namespace oxa::openai::codex {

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

}  // namespace oxa::openai::codex
