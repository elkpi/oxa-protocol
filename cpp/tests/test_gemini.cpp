// Focused Gemini face behaviors that the golden vectors do not pin.

#include <string>
#include <vector>

#include "oxa/google/gemini.hpp"
#include "test_util.hpp"

using namespace oxa;

namespace {

void tool_with_both_response_schema_dialects_is_rejected() {
    auto decoded = google::gemini::decode_request(
        R"({"model":"m","contents":[{"parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"f","response":{"type":"STRING"}}]}]})");
    CHECK_MSG(decoded.ok(), decoded.status().to_string());
    auto& request = decoded->value;
    CHECK(request.tools.has_value());
    CHECK(request.tools->size() == 1);
    auto& tool = (*request.tools)[0];
    CHECK(tool.native.size() == 1);
    const ir::NativeAnnotation original = tool.native[0];
    const ir::NativeAnnotation other{"google", "response_json_schema", R"({"type":"STRING"})",
                                     std::nullopt, std::nullopt};
    for (const auto& native : std::vector<std::vector<ir::NativeAnnotation>>{
             {original, other},
             {other, original},
         }) {
        tool.native = native;
        CHECK(!google::gemini::encode_request(request).ok());
    }
}

}  // namespace

int main() {
    tool_with_both_response_schema_dialects_is_rejected();
    std::printf("test_gemini: all checks passed\n");
    return 0;
}