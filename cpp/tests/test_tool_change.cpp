#include "oxa/ir.hpp"
#include "oxa/anthropic/messages.hpp"
#include "oxa/openai/responses.hpp"
#include "oxa/openai/chatcompletions.hpp"
#include "oxa/google/gemini.hpp"
#include "oxa/google/interactions.hpp"
#include "oxa/systemone/jev.hpp"
#include "oxa/json.hpp"
#include "test_util.hpp"

#include <string>
#include <string_view>

int main() {
    const auto source = oxa::json::parse(R"({"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"compaction","content":null,"tool_changes":[]},{"type":"text","text":"go"}]}],"tool_change_groups":[{"message_index":1,"content_index":-1,"parts":[{"type":"tool_change","change":{"op":"remove","ref":{"type":"mcp_toolset_reference","server_name":"svc"}}}]}]})");
    CHECK(source.ok());
    const auto request = oxa::ir::load_request(*source);
    CHECK_MSG(request.ok(), request.status().to_string());
    CHECK(oxa::json::structurally_equal(*source, oxa::ir::dump_request(*request)));
    const auto anthropic = oxa::json::parse(R"({"model":"m","max_tokens":32,"messages":[{"role":"user","content":[{"type":"compaction","content":null,"tool_changes":[]},{"type":"text","text":"go"}]},{"role":"system","content":[{"type":"tool_removal","tool":{"type":"mcp_toolset_reference","server_name":"svc"}}]},{"role":"assistant","content":"ok"}]})");
    CHECK(anthropic.ok());
    auto decoded = oxa::anthropic::messages::decode_request(*anthropic);
    CHECK_MSG(decoded.ok(), decoded.status().to_string());
    CHECK(decoded->losses.empty());
    auto encoded = oxa::anthropic::messages::encode_request(decoded->value);
    CHECK_MSG(encoded.ok(), encoded.status().to_string());
    CHECK(encoded->losses.empty());
    const auto* messages = encoded->value.find("messages");
    CHECK(messages && messages->as_array().size() == 3);
    CHECK(oxa::json::structurally_equal(messages->as_array()[0].find("content")->as_array()[0], anthropic->find("messages")->as_array()[0].find("content")->as_array()[0]));
    CHECK(oxa::json::structurally_equal(*messages->as_array()[1].find("content"), *anthropic->find("messages")->as_array()[1].find("content")));
    const auto responses = oxa::json::parse(R"({"model":"m","input":[{"role":"user","content":"go"},{"type":"function_call","name":"a","call_id":"a","arguments":"{}"},{"type":"additional_tools","role":"developer","id":"later","status":"completed","future":{"keep":true},"tools":[]},{"type":"function_call","name":"b","call_id":"b","arguments":"{}"}]})");
    CHECK(responses.ok());
    auto decoded_responses = oxa::openai::responses::decode_request(*responses);
    CHECK_MSG(decoded_responses.ok(), decoded_responses.status().to_string());
    CHECK(decoded_responses->losses.empty());
    CHECK(decoded_responses->value.tool_change_groups.size() == 1);
    CHECK(decoded_responses->value.tool_change_groups[0].message_index == 1);
    CHECK(decoded_responses->value.tool_change_groups[0].content_index == 1);
    auto encoded_responses = oxa::openai::responses::encode_request(decoded_responses->value);
    CHECK_MSG(encoded_responses.ok(), encoded_responses.status().to_string());
    CHECK(encoded_responses->losses.empty());
    CHECK(oxa::json::structurally_equal(encoded_responses->value.find("input")->as_array()[2], responses->find("input")->as_array()[2]));
    auto chat = oxa::openai::chatcompletions::encode_request(decoded->value);
    CHECK_MSG(chat.ok(), chat.status().to_string());
    CHECK(chat->losses.size() == 2);
    CHECK(chat->losses[0].reason == "unsupported-semantic");
    CHECK(chat->losses[1].reason == "unsupported-semantic");
    auto cross_responses = oxa::openai::responses::encode_request(decoded->value);
    CHECK_MSG(cross_responses.ok(), cross_responses.status().to_string());
    CHECK(cross_responses->losses.size() == 2);
    auto invalid = decoded->value;
    invalid.tool_change_groups[0].message_index = 9;
    CHECK(!oxa::anthropic::messages::encode_request(invalid).ok());
    CHECK(!oxa::openai::responses::encode_request(invalid).ok());
    CHECK(!oxa::openai::chatcompletions::encode_request(invalid).ok());
    CHECK(!oxa::google::gemini::encode_request(invalid).ok());
    CHECK(!oxa::google::interactions::encode_request(invalid).ok());

    // Dual-target changes are invalid on Gemini, Interactions and Jev.
    auto dual = decoded->value;
    auto& change = *dual.tool_change_groups[0].parts[0].change;
    change.op = "add";
    oxa::ir::Tool added;
    added.name = "extra";
    added.input_schema = *oxa::json::parse(R"({"type":"object"})");
    change.tool = added;
    CHECK(change.ref.has_value());
    CHECK(!oxa::anthropic::messages::encode_request(dual).ok());
    CHECK(!oxa::openai::responses::encode_request(dual).ok());
    CHECK(!oxa::openai::chatcompletions::encode_request(dual).ok());
    CHECK(!oxa::google::gemini::encode_request(dual).ok());
    CHECK(!oxa::google::interactions::encode_request(dual).ok());
    oxa::ir::Request jev_dual;
    jev_dual.model = "m";
    jev_dual.messages = dual.messages;
    jev_dual.tool_change_groups = dual.tool_change_groups;
    CHECK(!oxa::systemone::jev::encode_request(jev_dual).ok());

    // Compaction checkpoint placement is validated by every request encoder.
    const auto checkpoint_base = oxa::systemone::jev::decode_request(std::string_view(
        R"({"model":"m","state":"s","questions":{"q":{"type":"noul","instructions":"q?"}}})"));
    CHECK_MSG(checkpoint_base.ok(), checkpoint_base.status().to_string());
    auto check_compaction = [&](std::int64_t after, const std::string& cipher, bool expect_ok) {
        auto req = checkpoint_base->value;
        req.compaction_items.push_back(oxa::ir::CompactionItem{
            cipher, std::string{}, std::string{}, after});
        auto check = [&](const auto& result) {
            CHECK(result.ok() == expect_ok);
        };
        check(oxa::anthropic::messages::encode_request(req));
        check(oxa::openai::responses::encode_request(req));
        check(oxa::openai::chatcompletions::encode_request(req));
        check(oxa::google::gemini::encode_request(req));
        check(oxa::google::interactions::encode_request(req));
        check(oxa::systemone::jev::encode_request(req));
    };
    check_compaction(-1, "cipher", true);
    check_compaction(-2, "cipher", false);
    check_compaction(1, "cipher", false);
    check_compaction(-1, "", false);

    // Compaction checkpoints in responses use the N-R-22 loss detail on every target.
    oxa::ir::Response cresp;
    cresp.id = "r";
    cresp.model = "m";
    cresp.stop_reason = oxa::ir::STOP_END_TURN;
    cresp.usage.input_tokens = 1;
    cresp.usage.output_tokens = 1;
    cresp.content.push_back(oxa::ir::CompactionItemBlock{"cipher", std::string{}, std::string{}});
    cresp.content.push_back(oxa::ir::TextBlock{std::string(R"({"q":1})")});
    auto check_loss = [](const oxa::StatusOr<oxa::Conversion<oxa::json::Value>>& r) {
        CHECK(r.ok());
        for (const auto& item : r->losses) {
            if (item.path == "content[0]") {
                CHECK(item.field == "type");
                CHECK(item.reason == std::string(oxa::ir::LOSS_UNSUPPORTED_SEMANTIC));
                CHECK(item.detail == std::string(oxa::ir::COMPACTION_ITEM_LOSS_DETAIL));
                return;
            }
        }
        CHECK(false && "missing compaction loss");
    };
    check_loss(oxa::google::gemini::encode_response(cresp));
    check_loss(oxa::google::interactions::encode_response(cresp));
    check_loss(oxa::systemone::jev::encode_response(cresp));
    return 0;
}
