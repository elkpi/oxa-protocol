// Focused Gemini face behaviors that the golden vectors do not pin.

#include <algorithm>
#include <string>
#include <variant>
#include <vector>

#include "oxa/google/gemini.hpp"
#include "oxa/openai/chatcompletions.hpp"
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

void function_response_preserves_compact_source() {
    const auto wire = R"({"model":"m","contents":[{"parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"a","name":"f","args":{}},"thoughtSignature":"s"}]},{"role":"user","parts":[{"functionResponse":{"id":"a","name":"f","response":{"output": { "2" : 1.00, "1": [1e400,{"z":"\u0061"}] }}}}]}]})";
    auto decoded = google::gemini::decode_request(wire);
    CHECK_MSG(decoded.ok(), decoded.status().to_string());
    const auto& result = std::get<ir::ToolResultBlock>(decoded->value.messages[2].content[0]);
    CHECK(std::get<ir::TextBlock>(result.content[0].block).text == R"({"2":1.00,"1":[1e400,{"z":"\u0061"}]})");
    auto encoded = google::gemini::encode_request(decoded->value);
    CHECK_MSG(encoded.ok(), encoded.status().to_string());
    CHECK(json::serialize(encoded->value).find(R"({"output": { "2" : 1.00, "1": [1e400,{"z":"\u0061"}] }})") != std::string::npos);
}

void invalid_tool_answer_turns_are_rejected() {
    const std::string prefix = R"({"contents":[{"parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"a","name":"f"}}]})";
    for (const auto suffix : {
             R"(]})",
             R"(,{"role":"user","parts":[{"text":"next"}]}]})",
             R"(,{"role":"model","parts":[{"functionResponse":{"id":"a","name":"f","response":{"output":"ok"}}}]}]})",
         }) {
        CHECK_MSG(!google::gemini::decode_request(std::string_view(prefix + suffix)).ok(), suffix);
    }
}

void cross_turn_response_is_rejected() {
    auto decoded = google::gemini::decode_request(
        R"({"model":"m","contents":[{"parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"c","name":"fn","args":{}}}]},{"role":"user","parts":[{"text":"next"}]},{"role":"model","parts":[{"functionCall":{"id":"a","name":"fn","args":{}}},{"functionCall":{"id":"b","name":"fn","args":{}}}]},{"role":"user","parts":[{"functionResponse":{"id":"a","name":"fn","response":{"output":"A"}}},{"functionResponse":{"id":"c","name":"fn","response":{"output":"C"}}}]}]})");
    CHECK(!decoded.ok());
}

void duplicate_call_ids_are_rejected() {
    auto decoded = google::gemini::decode_request(
        R"({"model":"m","contents":[{"parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"b","name":"f","args":{}}}]},{"role":"user","parts":[{"text":"next"}]},{"role":"model","parts":[{"functionCall":{"id":"a","name":"f","args":{}}},{"functionCall":{"id":"a","name":"f","args":{}}}]},{"role":"user","parts":[{"functionResponse":{"id":"a","name":"f","response":{"output":"A"}}},{"functionResponse":{"id":"b","name":"f","response":{"output":"B"}}}]}]})");
    CHECK(!decoded.ok());
}

void encode_rejects_invalid_audio() {
    ir::Request request;
    ir::Message message;
    message.role = std::string(ir::ROLE_USER);
    ir::AudioBlock audio;
    audio.source.type = "inline";
    audio.source.media_type = "audio/wav";
    message.content.push_back(audio);
    request.messages.push_back(message);
    CHECK(!google::gemini::encode_request(request).ok());

    audio.source.data = "QQ==";
    audio.source.provider = "openai";
    audio.source.reference_type = "file_id";
    audio.source.value = "fixture";
    message.content.clear();
    message.content.push_back(audio);
    request.messages.clear();
    request.messages.push_back(message);
    CHECK(!google::gemini::encode_request(request).ok());

    audio.source.provider.reset();
    audio.source.reference_type.reset();
    audio.source.value.reset();
    ir::NativeAnnotation annotation;
    annotation.source = "openai";
    annotation.kind = "prompt_cache_breakpoint";
    annotation.value = "{}";
    audio.native.push_back(annotation);
    message.content.clear();
    message.content.push_back(audio);
    request.messages.clear();
    request.messages.push_back(message);
    CHECK(!google::gemini::encode_request(request).ok());
}

void audio_validation_tests() {
    for (const char* part : {
             R"({"inlineData":{"mimeType":"audio/wav","data":""}})",
             R"({"fileData":{"mimeType":"audio/wav","fileUri":""}})",
             R"({"inlineData":{"mimeType":"audio/","data":"QQ=="}})",
             R"({"fileData":{"mimeType":"audio/","fileUri":"https://example.test/f"}})",
         }) {
        std::string wire = std::string(R"({"model":"m","contents":[{"role":"user","parts":[)") + part + "]}]}";
        CHECK_MSG(!google::gemini::decode_request(wire).ok(), part);
    }
    const std::string conflict = R"({"inlineData":{"mimeType":"audio/wav","data":"QQ=="},"fileData":{"mimeType":"audio/wav","fileUri":"fixture"}})";
    const std::string direct = R"({"model":"m","contents":[{"role":"user","parts":[)" + conflict + "]}]}";
    const std::string nested = R"({"model":"m","contents":[{"role":"user","parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"name":"f","id":"c"}}]},{"role":"user","parts":[{"functionResponse":{"name":"f","id":"c","response":{"output":""},"parts":[)" + conflict + "]}}]}]}";
    CHECK(!google::gemini::decode_request(direct).ok());
    CHECK(!google::gemini::decode_request(nested).ok());
    auto ordered = google::gemini::decode_request(R"({"model":"m","contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ==","nested":true},"sibling":false}]}]})");
    CHECK(ordered.ok());
    CHECK(ordered->losses.size() == 2);
    CHECK(ordered->losses[0].path == "contents[0].parts[0].inlineData.nested");
    CHECK(ordered->losses[1].path == "contents[0].parts[0].sibling");
    auto dotted = google::gemini::decode_request(R"({"model":"m","contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ==","nested":true},"sibling":false}]}],"contents[0].parts[0].inlineData.nested":false})");
    CHECK(dotted.ok());
    CHECK(dotted->losses.size() == 3);
    CHECK(dotted->losses[0].field == "nested");
    CHECK(dotted->losses[1].field == "sibling");
    CHECK(dotted->losses[2].field == "contents[0].parts[0].inlineData.nested");
    auto dropped = google::gemini::decode_request(R"({"model":"m","contents":[{"role":"user","parts":[{"text":"go"}]},{"role":"model","parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ=="},"sibling":false}]}]})");
    CHECK(dropped.ok());
    CHECK(dropped->losses.size() == 1);
    CHECK(dropped->losses[0].path == "contents[1].parts[0]");
    auto response = google::gemini::decode_response(R"({"responseId":"r","modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"c","name":"f"}},{"functionResponse":{"id":"c","name":"f","response":{"output":""},"parts":[{"inlineData":{"mimeType":"audio/wav","data":"QQ=="},"sibling":false}]}}]},"finishReason":"STOP"}]})");
    CHECK(response.ok());
    CHECK(std::holds_alternative<ir::ToolResultBlock>(response->value.content.at(1)));
    CHECK(std::get<ir::ToolResultBlock>(response->value.content.at(1)).content.empty());
    CHECK(response->losses.size() == 1);
    auto media = google::gemini::decode_request(R"({"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"image/png","data":"AAA","displayName":"cat.png","mediaExtra":1}},{"fileData":{"mimeType":"application/pdf","fileUri":"https://example.test/a.pdf","fileExtra":2}}]}],"model":"gemini-2.5-flash"})");
    CHECK(media.ok());
    CHECK(media->losses.size() == 3);
    CHECK(media->losses[0].path == "contents[0].parts[0].inlineData.displayName");
    CHECK(media->losses[1].path == "contents[0].parts[0].inlineData.mediaExtra");
    CHECK(media->losses[2].path == "contents[0].parts[1].fileData.fileExtra");
    CHECK(!google::gemini::decode_request(R"({"model":"m","contents":[{"parts":[{"inlineData":{"data":"QQ=="}}]}]})").ok());
    CHECK(!google::gemini::decode_request(R"({"model":"m","contents":[{"parts":[{"inlineData":{"mimeType":"","data":"QQ=="}}]}]})").ok());
    auto decoy_order = google::gemini::decode_response(R"({"candidates[0].content.parts[1]":false,"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"text":"go","extra":false},{"inlineData":{"mimeType":"audio/wav","data":"QQ=="}}]},"finishReason":"STOP"}]})");
    CHECK(decoy_order.ok());
    CHECK(decoy_order->losses.size() == 3);
    CHECK(decoy_order->losses[0].path == "candidates[0].content.parts[1]");
    CHECK(decoy_order->losses[0].field == "candidates[0].content.parts[1]");
    CHECK(decoy_order->losses[1].path == "candidates[0].content.parts[0].extra");
    CHECK(decoy_order->losses[2].path == "candidates[0].content.parts[1]");
    CHECK(decoy_order->losses[2].field == "type");
    auto image_request = json::parse(R"({"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"look"},{"type":"image","url":"https://example.test/picture"}]}]})");
    CHECK(image_request.ok());
    auto image_ir = ir::load_request(*image_request);
    CHECK(image_ir.ok());
    auto image_wire = google::gemini::encode_request(*image_ir);
    CHECK_MSG(image_wire.ok(), image_wire.status().to_string());
    CHECK(image_wire->losses.size() == 1);
    CHECK(image_wire->losses[0].path == "messages[0].content[1]");
    CHECK(image_wire->losses[0].field == "media_type");
    CHECK(json::serialize(image_wire->value).find("\"look\"") != std::string::npos);
    auto ordered_response = google::gemini::decode_response(R"({"responseId":"r","modelVersion":"m","candidates":[{"content":{"parts":[{"functionCall":{"id":"c","name":"f","args":{},"callExtra":null},"partExtra":false},{"functionResponse":{"id":"c","name":"f","response":{"output":"ok"},"parts":[{"text":"detail","nestedExtra":1}],"afterParts":0}}]},"finishReason":"STOP"}]})");
    CHECK(ordered_response.ok());
    CHECK(ordered_response->losses.size() == 4);
    const std::vector<std::string> ordered_fields{"callExtra", "partExtra", "nestedExtra", "afterParts"};
    for (std::size_t index = 0; index < ordered_fields.size(); ++index) {
        CHECK(ordered_response->losses[index].field == ordered_fields[index]);
    }
    auto function_fields = google::gemini::decode_request(R"({"model":"m","contents":[{"role":"user","parts":[{"text":"go"}]},{"role":"model","parts":[{"functionCall":{"id":"c1","name":"f","args":{},"callInner":1}}]},{"role":"user","parts":[{"functionResponse":{"id":"c1","name":"f","response":{"output":"ok"},"respInner":1}}]}]})");
    CHECK(function_fields.ok());
    CHECK(function_fields->losses.size() == 2);
    CHECK(function_fields->losses[0].path == "contents[1].parts[0].functionCall.callInner");
    CHECK(function_fields->losses[1].path == "contents[2].parts[0].functionResponse.respInner");
    auto response_function = google::gemini::decode_response(R"({"responseId":"resp_fr","modelVersion":"gemini-3-pro","candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"id":"c1","name":"f","args":{}}},{"functionResponse":{"id":"c1","name":"f","response":{"output":"ok"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":2}})");
    CHECK(response_function.ok());
    CHECK(response_function->losses.empty());
    CHECK(std::holds_alternative<ir::ToolResultBlock>(response_function->value.content.at(1)));
    CHECK(std::get<ir::ToolResultBlock>(response_function->value.content.at(1)).native.empty());
    auto candidate_audio = google::gemini::decode_response(R"({"responseId":"resp_audio","modelVersion":"gemini-3-pro","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hello"},{"inlineData":{"mimeType":"audio/wav","data":"QQ=="}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1}})");
    CHECK(candidate_audio.ok());
    CHECK(candidate_audio->losses.size() == 1);
    CHECK(candidate_audio->losses[0].path == "candidates[0].content.parts[1]");
    auto decoded = google::gemini::decode_request(
        R"({"model":"m","contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"audio/wav","extension":true,"displayName":"clip","data":"QQ=="}},{"fileData":{"mimeType":"audio/wav","fileUri":"fixture","extension":false}}]}]})");
    CHECK_MSG(decoded.ok(), decoded.status().to_string());
    CHECK(decoded->losses.size() == 3);
    const std::vector<std::string> expected_paths{
        "contents[0].parts[0].inlineData.extension",
        "contents[0].parts[0].inlineData.displayName",
        "contents[0].parts[1].fileData.extension",
    };
    for (std::size_t index = 0; index < expected_paths.size(); ++index) {
        CHECK(decoded->losses[index].path == expected_paths[index]);
    }
}

void strict_rewrite_keeps_source_order_and_negative_zero() {
    const auto wire =
        R"({"model":"m","contents":[{"parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"f","parameters":{"type":"OBJECT","properties":{"z":{"type":"STRING"},"a":{"type":"NUMBER","minimum":-0,"maximum":1.500}}}}]}]})";
    auto decoded = google::gemini::decode_request(wire);
    CHECK_MSG(decoded.ok(), decoded.status().to_string());
    auto encoded = openai::chatcompletions::encode_request_strict_schema(decoded->value, {}, "");
    CHECK_MSG(encoded.ok(), encoded.status().to_string());
    CHECK(encoded->value.has_value());
    const std::string text = json::serialize(*encoded->value);
    const auto schema = text.find("\"parameters\":");
    CHECK(schema != std::string::npos);
    const auto z = text.find("\"z\"", schema);
    const auto a = text.find("\"a\"", schema);
    CHECK(z != std::string::npos && a != std::string::npos && z < a);
    CHECK(text.find("\"minimum\":-0") != std::string::npos);
    CHECK(text.find("\"maximum\":1.500") != std::string::npos);
    CHECK(encoded->losses.empty());
}

void strict_same_face_keeps_unchanged_schema_text() {
    const auto wire =
        R"({"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"f","parameters":{ "type":"NUMBER", "title":"Z", "minimum":-0, "maximum":1.500 }}]}]})";
    auto decoded = google::gemini::decode_request(wire);
    CHECK_MSG(decoded.ok(), decoded.status().to_string());
    auto encoded = google::gemini::encode_request_strict_schema(decoded->value);
    CHECK_MSG(encoded.ok(), encoded.status().to_string());
    CHECK(encoded->value.has_value());
    const std::string text = json::serialize(*encoded->value);
    CHECK(text.find(R"({ "type":"NUMBER", "title":"Z", "minimum":-0, "maximum":1.500 })") !=
          std::string::npos);
    CHECK(encoded->losses.empty());
}

void strict_replayed_schema_stays_an_object() {
    // A schema decoded with source text keeps its slice on replay (N-SC-13),
    // and the strict plan arms it. The wire value must stay an object so a
    // caller can still read members, and its text keeps source order.
    auto decoded = google::gemini::decode_request(
        R"({"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"f","parametersJsonSchema":{ "type":"number", "title":"Z", "minimum":-0, "maximum":1.500 }}]}]})");
    CHECK_MSG(decoded.ok(), decoded.status().to_string());
    auto chat = openai::chatcompletions::encode_request_strict_schema(decoded->value, {}, "");
    CHECK_MSG(chat.ok(), chat.status().to_string());
    CHECK(chat->value.has_value());
    const auto* function = chat->value->find("tools")->as_array()[0].find("function");
    CHECK(function != nullptr);
    const auto* parameters = function->find("parameters");
    CHECK(parameters != nullptr);
    CHECK_MSG(parameters->is_object(), "a replayed schema stays addressable in memory");
    const std::string text = json::serialize(*parameters);
    CHECK(text == R"({ "type":"number", "title":"Z", "minimum":-0, "maximum":1.500 })");
}

void strict_accepts_a_schema_built_in_memory() {
    // A caller-built schema has no source slice. Arming it for replay must not
    // send serialize and preserve_source after each other, and the strict
    // encoders keep working on the current value.
    auto decoded = google::gemini::decode_request(
        R"({"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"f","parametersJsonSchema":{"type":"number"}}]}]})");
    CHECK_MSG(decoded.ok(), decoded.status().to_string());
    json::Value schema = json::Value::object();
    schema.set("type", json::Value::string("number"));
    decoded->value.tools->front().input_schema = schema;
    auto gemini = google::gemini::encode_request_strict_schema(decoded->value);
    CHECK_MSG(gemini.ok(), gemini.status().to_string());
    CHECK(gemini->value.has_value());
    const std::string gemini_text = json::serialize(*gemini->value);
    CHECK(gemini_text.find(R"("parametersJsonSchema":{"type":"number"})") != std::string::npos);
    auto chat = openai::chatcompletions::encode_request_strict_schema(decoded->value, {}, "");
    CHECK_MSG(chat.ok(), chat.status().to_string());
    CHECK(chat->value.has_value());
    const std::string chat_text = json::serialize(*chat->value);
    CHECK(chat_text.find(R"("parameters":{"type":"number"})") != std::string::npos);
    CHECK(chat->losses.empty());
}

void strict_edited_schema_keeps_untouched_numbers() {
    // Editing one member must not normalize the numbers the rule did not touch
    // (N-SC-13). The replay slice is stale, so the lossless writer takes over.
    auto decoded = google::gemini::decode_request(
        R"({"model":"m","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"f","parametersJsonSchema":{ "type":"number", "title":"old", "minimum":-0, "maximum":1.500 }}]}]})");
    CHECK_MSG(decoded.ok(), decoded.status().to_string());
    decoded->value.tools->front().input_schema.set("title", json::Value::string("new"));
    auto chat = openai::chatcompletions::encode_request_strict_schema(decoded->value, {}, "");
    CHECK_MSG(chat.ok(), chat.status().to_string());
    CHECK(chat->value.has_value());
    const std::string text = json::serialize(*chat->value);
    CHECK(text.find("\"title\":\"new\"") != std::string::npos);
    CHECK(text.find("\"minimum\":-0") != std::string::npos);
    CHECK(text.find("\"maximum\":1.500") != std::string::npos);
}

void duplicate_synthetic_call_ids_across_turns_are_rejected() {
    auto parsed = json::parse(
        R"({"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"Q"}]},{"role":"assistant","content":[{"type":"tool_use","id":"gemini_call_0_0","name":"weather","input":"{}"}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"gemini_call_0_0","content":[{"type":"text","text":"A"}]}]},{"role":"assistant","content":[{"type":"tool_use","id":"gemini_call_0_0","name":"clock","input":"{}"}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"gemini_call_0_0","content":[{"type":"text","text":"B"}]}]}]})");
    CHECK_MSG(parsed.ok(), parsed.status().to_string());
    auto request = ir::load_request(*parsed);
    CHECK_MSG(request.ok(), request.status().to_string());
    auto encoded = google::gemini::encode_request(*request);
    CHECK(!encoded.ok());
    CHECK(encoded.status().message().find("duplicate tool-use id") != std::string_view::npos);
}

}  // namespace

int main() {
    tool_with_both_response_schema_dialects_is_rejected();
    invalid_tool_answer_turns_are_rejected();
    cross_turn_response_is_rejected();
    duplicate_call_ids_are_rejected();
    duplicate_synthetic_call_ids_across_turns_are_rejected();
    function_response_preserves_compact_source();
    encode_rejects_invalid_audio();
    audio_validation_tests();
    strict_rewrite_keeps_source_order_and_negative_zero();
    strict_same_face_keeps_unchanged_schema_text();
    strict_replayed_schema_stays_an_object();
    strict_accepts_a_schema_built_in_memory();
    strict_edited_schema_keeps_untouched_numbers();
    std::printf("test_gemini: all checks passed\n");
    return 0;
}