#pragma once

#include <vector>

#include "oxa/google/gemini.hpp"

namespace oxa::google::gemini {

// Renders IR usage as Gemini usageMetadata: shared validation (including the
// reasoning-vs-output bound and the int64 total bound), one wire shape, and
// the cache-write omissions. Shared by the non-streaming and streaming
// encoders; not part of the public API.
StatusOr<json::Value> encode_usage_metadata(const ir::Usage& usage, std::vector<ir::Loss>& losses);

}  // namespace oxa::google::gemini
