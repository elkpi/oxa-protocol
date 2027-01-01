#include "oxa/ir.hpp"
#include "oxa/google/gemini.hpp"
#include "oxa/google/interactions.hpp"
#include "oxa/systemone/jev.hpp"
#include "oxa/json.hpp"
#include "test_util.hpp"

#include <string>

namespace {

void assert_detail(const oxa::StatusOr<oxa::Conversion<oxa::json::Value>>& result,
                   const std::string& path, const std::string& expected) {
    CHECK_MSG(result.ok(), result.status().to_string());
    std::string seen;
    for (const auto& loss : result->losses) {
        seen += "\n  " + loss.path + " = " + loss.detail;
        if (loss.path == path) {
            CHECK_MSG(loss.detail == expected,
                      path + ": got \"" + loss.detail + "\"");
            return;
        }
    }
    oxatest::fail("missing loss", __FILE__, __LINE__, path + std::string("; losses:")
                                                             + (seen.empty() ? " none" : seen));
}

}  // namespace

int main() {
    const auto interactions_wire = oxa::json::parse(R"({
        "specVersion":"0.3.0","model":"m",
        "system":[{"type":"text","text":"sys","native":[{"source":"anthropic","kind":"cache_control","value":"{\"type\":\"ephemeral\"}"}]}],
        "messages":[{"role":"user","content":[{"type":"compaction","content":null},{"type":"text","text":"hi"}]}],
        "metadata":{"user_id":"opaque"},
        "compaction_items":[{"encrypted_content":"cipher","after_message":-1}],
        "tool_change_groups":[{"message_index":1,"content_index":-1,"parts":[{"type":"tool_change","change":{"op":"add","tool":{"name":"f","input_schema":{"type":"object"},"native":[{"source":"anthropic","kind":"cache_control","value":"{\"type\":\"ephemeral\"}"}]},"extra":{"future":true}}}]}]
    })");
    CHECK(interactions_wire.ok());
    const auto interactions_request = oxa::ir::load_request(*interactions_wire);
    CHECK_MSG(interactions_request.ok(), interactions_request.status().to_string());
    const auto interactions = oxa::google::interactions::encode_request(*interactions_request);
    assert_detail(interactions, "system[0].native[0]",
                  "Interactions has no native annotation representation");
    assert_detail(interactions, "messages[0].content[0]",
                  "Anthropic compaction block cannot be represented on the target face");
    assert_detail(interactions, "metadata", "Interactions has no metadata field");
    assert_detail(interactions, "compaction_items[0]",
                  std::string(oxa::ir::COMPACTION_ITEM_LOSS_DETAIL));
    assert_detail(interactions, "tool_change_groups[0].parts[0].change.tool.native[0]",
                  "Interactions has no native annotation representation");
    assert_detail(interactions, "tool_change_groups[0].parts[0].change.extra",
                  "source-native tool change extension cannot be represented on the target face");

    const auto gemini_wire = oxa::json::parse(R"({
        "specVersion":"0.3.0","model":"m",
        "system":[{"type":"text","text":"sys","native":[{"source":"anthropic","kind":"cache_control","value":"{\"type\":\"ephemeral\"}"}]}],
        "messages":[{"role":"user","content":[{"type":"compaction","content":null},{"type":"text","text":"hi"}]}],
        "compaction_items":[{"encrypted_content":"cipher","after_message":-1}]
    })");
    CHECK(gemini_wire.ok());
    const auto gemini_request = oxa::ir::load_request(*gemini_wire);
    CHECK_MSG(gemini_request.ok(), gemini_request.status().to_string());
    const auto gemini = oxa::google::gemini::encode_request(*gemini_request);
    assert_detail(gemini, "system[0].native.cache_control",
                  "Gemini cache_control has no IR equivalent");
    assert_detail(gemini, "messages[0].content[0]",
                  "Anthropic compaction block cannot be represented on the target face");
    assert_detail(gemini, "compaction_items[0]",
                  std::string(oxa::ir::COMPACTION_ITEM_LOSS_DETAIL));

    const auto jev_decoded = oxa::systemone::jev::decode_request(std::string_view(
        R"({"model":"m","state":"s","questions":{"q":{"type":"noul","instructions":"q?"}}})"));
    CHECK_MSG(jev_decoded.ok(), jev_decoded.status().to_string());
    auto jev_request = jev_decoded->value;
    oxa::ir::NativeAnnotation annotation;
    annotation.source = "anthropic";
    annotation.kind = "cache_control";
    annotation.value = R"({"type":"ephemeral"})";
    oxa::ir::SystemBlock system;
    system.text = "sys";
    system.native.push_back(annotation);
    jev_request.system.clear();
    jev_request.system.push_back(std::move(system));
    jev_request.compaction_items.push_back(oxa::ir::CompactionItem{"cipher", std::string{}, std::string{}, 0});
    const auto jev = oxa::systemone::jev::encode_request(jev_request);
    assert_detail(jev, "system[0].native[0]",
                  "Jev has no native annotation representation");
    assert_detail(jev, "compaction_items[0]",
                  std::string(oxa::ir::COMPACTION_ITEM_LOSS_DETAIL));
    return 0;
}
