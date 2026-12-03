#pragma once

#include <vector>

#include "oxa/ir.hpp"

namespace oxa::google::interactions {

// Reports IR usage details the Interactions wire envelope cannot carry. Shared
// by the non-streaming and streaming encoders; not part of the public API.
std::vector<ir::Loss> usage_losses(const ir::Usage& usage);

}  // namespace oxa::google::interactions
