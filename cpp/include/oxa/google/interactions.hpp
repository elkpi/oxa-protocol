#pragma once

#include "oxa/ir.hpp"
#include "oxa/json.hpp"
#include "oxa/status.hpp"

namespace oxa::google::interactions {

StatusOr<Conversion<ir::Request>> decode_request(const json::Value& wire);
StatusOr<Conversion<ir::Response>> decode_response(const json::Value& wire);
StatusOr<Conversion<json::Value>> encode_request(const ir::Request& request);
StatusOr<Conversion<json::Value>> encode_response(const ir::Response& response);

}  // namespace oxa::google::interactions
