// Counts the shared vectors on disk so a new vector does not need a handwritten
// expected total in every test binary.
#pragma once

#include "oxa/vectest.hpp"

#include <filesystem>

inline std::size_t vector_file_count(const char* face, const char* mode) {
    const auto root = oxa::vectest::find_repo_root();
    if (!root) return 0;
    const auto dir = *root / "vectors" / face / mode;
    if (!std::filesystem::exists(dir)) return 0;
    std::size_t count = 0;
    for (const auto& entry : std::filesystem::directory_iterator(dir)) {
        if (entry.is_regular_file() && entry.path().extension() == ".json") ++count;
    }
    return count;
}
