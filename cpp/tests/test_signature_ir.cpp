// Signature origin bindings, fingerprints, request gate and stream collector
// tests (spec/01 §3.10, spec/02 §4.3, spec/20 §2.6).

#include "oxa/ir.hpp"
#include "test_util.hpp"

#include <cstdio>
#include <optional>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

using namespace oxa::ir;
using namespace std::string_view_literals;
using oxa::StatusOr;

namespace {

void origin_tests() {
    CHECK(is_signature_origin(SIGNATURE_ORIGIN_ANTHROPIC));
    CHECK(is_signature_origin(SIGNATURE_ORIGIN_GENERATE_CONTENT));
    CHECK(is_signature_origin(SIGNATURE_ORIGIN_INTERACTIONS));
    CHECK(!is_signature_origin(""));
    CHECK(!is_signature_origin("google"));
    CHECK(!is_signature_origin("Anthropic"));
    CHECK(!is_signature_origin("generate-content"));
}

void fingerprint_tests() {
    CHECK(signature_fingerprint("SIG") == "97e4d819fa492642");
    CHECK(call_fingerprint("weather", "{\"city\":\"Paris\"}") == "7719e565d15636ef");
    CHECK(signature_fingerprint("").size() == 16);
    CHECK(signature_fingerprint("SIG") != signature_fingerprint("SIG "));
    // Every character is a lower-case hex digit, zero padded.
    const std::string fp = signature_fingerprint("x");
    CHECK(fp.size() == 16);
    for (const char c : fp) CHECK((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'));
}

ToolUseBlock tool_use(std::string id, std::string name, std::string input,
                      std::optional<std::string> signature) {
    ToolUseBlock block{std::move(id), std::move(name), std::move(input)};
    block.signature = std::move(signature);
    return block;
}

void ref_and_bind_tests() {
    CHECK(response_signature_ref(3).message_index == -1);
    CHECK(response_signature_ref(3).block_index == 3);
    CHECK(response_signature_ref(3).block_path() == "content[3]");
    CHECK(request_signature_ref(1, 2).block_path() == "messages[1].content[2]");

    const Block signed_call =
        Block{tool_use("call_1", "weather", "{\"city\":\"Paris\"}", "SIG_TOOL")};
    auto binding = bind_signature(SIGNATURE_ORIGIN_GENERATE_CONTENT, request_signature_ref(1, 0),
                                  signed_call);
    CHECK(binding.has_value());
    CHECK(binding->origin == "generate_content");
    CHECK(binding->block_type == "tool_use");
    CHECK(binding->call_id == "call_1");
    CHECK(binding->call_fingerprint == "7719e565d15636ef");
    CHECK(binding->signature_fingerprint == signature_fingerprint("SIG_TOOL"));
    CHECK(binding->matches(request_signature_ref(1, 0), signed_call));

    // Moving changes only the position.
    const SignatureBinding moved = binding->at(request_signature_ref(4, 1));
    CHECK(moved.ref == request_signature_ref(4, 1));
    CHECK(moved.signature_fingerprint == binding->signature_fingerprint);
    CHECK(moved.call_fingerprint == binding->call_fingerprint);
    CHECK(!moved.matches(request_signature_ref(1, 0), signed_call));
    CHECK(moved.matches(request_signature_ref(4, 1), signed_call));

    // Any change invalidates the binding.
    CHECK(!binding->matches(request_signature_ref(1, 1), signed_call));
    CHECK(!binding->matches(request_signature_ref(1, 0),
                            Block{tool_use("other", "weather", "{\"city\":\"Paris\"}", "SIG_TOOL")}));
    CHECK(!binding->matches(request_signature_ref(1, 0),
                            Block{tool_use("call_1", "clock", "{\"city\":\"Paris\"}", "SIG_TOOL")}));
    CHECK(!binding->matches(request_signature_ref(1, 0),
                            Block{tool_use("call_1", "weather", "{}", "SIG_TOOL")}));
    CHECK(!binding->matches(request_signature_ref(1, 0),
                            Block{tool_use("call_1", "weather", "{\"city\":\"Paris\"}", "SIG_OTHER")}));

    // Unknown origins, invalid positions and unsigned blocks grant nothing.
    CHECK(!bind_signature("google", request_signature_ref(1, 0), signed_call).has_value());
    CHECK(!bind_signature(SIGNATURE_ORIGIN_GENERATE_CONTENT, request_signature_ref(-2, 0), signed_call)
               .has_value());
    CHECK(!bind_signature(SIGNATURE_ORIGIN_GENERATE_CONTENT, request_signature_ref(1, -1), signed_call)
               .has_value());
    CHECK(!bind_signature(SIGNATURE_ORIGIN_GENERATE_CONTENT, request_signature_ref(1, 0),
                          Block{tool_use("call_1", "weather", "{}", std::nullopt)})
               .has_value());
    CHECK(!bind_signature(SIGNATURE_ORIGIN_GENERATE_CONTENT, request_signature_ref(1, 0),
                          Block{tool_use("call_1", "weather", "{}", "")})
               .has_value());
    CHECK(!bind_signature(SIGNATURE_ORIGIN_GENERATE_CONTENT, request_signature_ref(1, 0),
                          Block{TextBlock{"hi"}})
               .has_value());
    // A tool call without id or name is not a bindable host.
    CHECK(!bind_signature(SIGNATURE_ORIGIN_GENERATE_CONTENT, request_signature_ref(1, 0),
                          Block{tool_use("", "weather", "{}", "SIG")})
               .has_value());

    ThinkingBlock thinking{"Check"};
    thinking.signature = "SIG_THINK";
    auto thinking_binding = bind_signature(SIGNATURE_ORIGIN_ANTHROPIC,
                                           request_signature_ref(2, 0), Block{thinking});
    CHECK(thinking_binding.has_value());
    CHECK(thinking_binding->block_type == "thinking");
    CHECK(thinking_binding->call_id.empty());
    CHECK(thinking_binding->call_fingerprint.empty());

    TextBlock text{"answer"};
    text.signature = "SIG_TEXT";
    auto text_binding =
        bind_signature(SIGNATURE_ORIGIN_GENERATE_CONTENT, response_signature_ref(1), Block{text});
    CHECK(text_binding.has_value());
    CHECK(text_binding->block_type == "text");

    // Diagnostics and bindings never carry signature text.
    CHECK(binding->signature_fingerprint.find("SIG_TOOL") == std::string::npos);
}

void response_bindings_tests() {
    Response response;
    response.id = "r";
    response.model = "m";
    ThinkingBlock thinking{"t"};
    thinking.signature = "SIG_A";
    TextBlock plain{"answer"};
    ToolUseBlock call = tool_use("call_1", "f", "{}", "SIG_B");
    response.content.push_back(Block{thinking});
    response.content.push_back(Block{plain});
    response.content.push_back(Block{call});

    const auto bindings =
        response_signature_bindings(response, SIGNATURE_ORIGIN_GENERATE_CONTENT);
    CHECK(bindings.size() == 2);
    CHECK(bindings[0].ref == response_signature_ref(0));
    CHECK(bindings[0].block_type == "thinking");
    CHECK(bindings[1].ref == response_signature_ref(2));
    CHECK(bindings[1].block_type == "tool_use");
    CHECK(response_signature_bindings(response, "bogus").empty());
}

void gate_tests() {
    // Accepted exact position.
    ToolUseBlock call = tool_use("call_1", "weather", "{\"city\":\"Paris\"}", "SIG_CALL");
    const Block signed_call = Block{call};
    auto binding = bind_signature(SIGNATURE_ORIGIN_GENERATE_CONTENT,
                                  request_signature_ref(1, 0), signed_call);
    CHECK(binding.has_value());

    StatusOr<SignatureGate> gate =
        make_signature_gate(SIGNATURE_ORIGIN_GENERATE_CONTENT, "gemini",
                            std::vector<SignatureBinding>{*binding}, std::nullopt);
    CHECK(gate.ok());
    CHECK(gate->active);
    auto accepted = gate->resolve(request_signature_ref(1, 0), signed_call,
                                  "messages[1].content[0]");
    CHECK(accepted.signature == "SIG_CALL");
    CHECK(!accepted.loss.has_value());

    // Other positions grant nothing and never match by call id.
    auto other = gate->resolve(request_signature_ref(1, 1), signed_call,
                               "messages[1].content[1]");
    CHECK(other.signature.empty());
    CHECK(other.loss.has_value());
    CHECK(other.loss->path == "messages[1].content[1].signature");
    CHECK(other.loss->field == "signature");
    CHECK(other.loss->reason == "unmapped-field");
    CHECK(other.loss->detail == "signature origin is not verified for target \"gemini\"");

    // Unsigned blocks resolve to nothing without a loss.
    auto unsigned_block = gate->resolve(request_signature_ref(1, 0),
                                        Block{tool_use("call_1", "weather", "{}", std::nullopt)},
                                        "messages[1].content[0]");
    CHECK(unsigned_block.signature.empty());
    CHECK(!unsigned_block.loss.has_value());

    // Foreign origin.
    auto foreign_binding = bind_signature(SIGNATURE_ORIGIN_INTERACTIONS,
                                          request_signature_ref(1, 0), signed_call);
    CHECK(foreign_binding.has_value());
    auto foreign = make_signature_gate(
        SIGNATURE_ORIGIN_GENERATE_CONTENT, "gemini",
        std::vector<SignatureBinding>{*foreign_binding}, std::nullopt);
    CHECK(foreign.ok());
    auto rejected =
        foreign->resolve(request_signature_ref(1, 0), signed_call, "messages[1].content[0]");
    CHECK(rejected.signature.empty());
    CHECK(rejected.loss.has_value());
    CHECK(rejected.loss->detail ==
          "signature origin \"interactions\" is not accepted by target \"gemini\"");

    // An unknown origin token renders as "unknown".
    auto invalid = make_signature_gate(SIGNATURE_ORIGIN_GENERATE_CONTENT, "gemini", {},
                                       std::string("google"));
    CHECK(invalid.ok());
    auto invalid_res =
        invalid->resolve(request_signature_ref(1, 0), signed_call, "messages[1].content[0]");
    CHECK(invalid_res.loss.has_value());
    CHECK(invalid_res.loss->detail ==
          "signature origin \"unknown\" is not accepted by target \"gemini\"");

    // Stale binding: same origin but changed call metadata never falls back.
    ToolUseBlock edited = tool_use("call_1", "weather", "{}", "SIG_CALL");
    auto stale = gate->resolve(request_signature_ref(1, 0), Block{edited},
                               "messages[1].content[0]");
    CHECK(stale.signature.empty());
    CHECK(stale.loss.has_value());
    CHECK(stale.loss->detail == "signature binding does not match this block");

    // Declaration applies to unbound positions only.
    auto declared = make_signature_gate(
        SIGNATURE_ORIGIN_GENERATE_CONTENT, "gemini", {},
        std::optional<std::string>(std::string(SIGNATURE_ORIGIN_GENERATE_CONTENT)));
    CHECK(declared.ok());
    auto declared_res =
        declared->resolve(request_signature_ref(1, 0), signed_call, "messages[1].content[0]");
    CHECK(declared_res.signature == "SIG_CALL");
    CHECK(!declared_res.loss.has_value());

    // A stale binding cannot fall back to the declaration.
    auto mixed = make_signature_gate(
        SIGNATURE_ORIGIN_GENERATE_CONTENT, "gemini", std::vector<SignatureBinding>{*binding},
        std::optional<std::string>(std::string(SIGNATURE_ORIGIN_GENERATE_CONTENT)));
    CHECK(mixed.ok());
    auto mixed_res = mixed->resolve(request_signature_ref(1, 0), Block{edited},
                                    "messages[1].content[0]");
    CHECK(mixed_res.signature.empty());
    CHECK(mixed_res.loss.has_value());
    CHECK(mixed_res.loss->detail == "signature binding does not match this block");

    // Structural errors: invalid targets, duplicate and negative positions.
    CHECK(!make_signature_gate(SIGNATURE_ORIGIN_GENERATE_CONTENT, "nope", {}, std::nullopt).ok());
    CHECK(!make_signature_gate(SIGNATURE_ORIGIN_ANTHROPIC, "gemini", {}, std::nullopt).ok());
    CHECK(make_signature_gate(SIGNATURE_ORIGIN_GENERATE_CONTENT, "chatcompletions", {},
                              std::nullopt)
              .ok());
    CHECK(make_signature_gate(SIGNATURE_ORIGIN_ANTHROPIC, "anthropic", {}, std::nullopt).ok());
    CHECK(make_signature_gate(SIGNATURE_ORIGIN_INTERACTIONS, "interactions", {}, std::nullopt).ok());
    auto duplicate = make_signature_gate(SIGNATURE_ORIGIN_GENERATE_CONTENT, "gemini",
                                         std::vector<SignatureBinding>{*binding, *binding},
                                         std::nullopt);
    CHECK(!duplicate.ok());
    CHECK(duplicate.message().find("duplicate signature binding at messages[1].content[0]") !=
          std::string_view::npos);
    auto negative = binding->at(request_signature_ref(-1, 0));
    auto negative_gate = make_signature_gate(SIGNATURE_ORIGIN_GENERATE_CONTENT, "gemini",
                                             std::vector<SignatureBinding>{negative}, std::nullopt);
    CHECK(!negative_gate.ok());
    CHECK(negative_gate.message().find("invalid request signature position") !=
          std::string_view::npos);

    // An inactive gate leaves signatures untouched.
    SignatureGate inactive;
    CHECK(!inactive.active);
    auto passthrough = inactive.resolve(request_signature_ref(1, 0), signed_call,
                                        "messages[1].content[0]");
    CHECK(passthrough.signature == "SIG_CALL");
    CHECK(!passthrough.loss.has_value());
}

void request_gate_tests() {
    Request request;
    request.model = "m";
    request.messages.push_back(Message{"user", {Block{TextBlock{"q"}}}});
    request.messages.push_back(Message{"assistant",
                                       {Block{tool_use("call_1", "weather", "{}", "SIG")}}});
    request.messages.push_back(Message{
        "user", {Block{ToolResultBlock{"call_1", {BlockHolder{Block{TextBlock{"r"}}}}}}}});

    SignatureOptions options;
    CHECK(!options.enabled());
    CHECK(options.bindings.has_value() == false);
    auto inactive = request_signature_gate(request, SIGNATURE_ORIGIN_GENERATE_CONTENT, "gemini",
                                           options);
    CHECK(inactive.ok());
    CHECK(!inactive->active);

    options.bindings = std::vector<SignatureBinding>{};
    CHECK(options.enabled());
    auto empty_gate = request_signature_gate(request, SIGNATURE_ORIGIN_GENERATE_CONTENT,
                                             "gemini", options);
    CHECK(empty_gate.ok());
    CHECK(empty_gate->active);

    // Tool pairing is validated before checked replay.
    Request broken;
    broken.model = "m";
    broken.messages.push_back(Message{
        "user", {Block{ToolResultBlock{"call_1", {BlockHolder{Block{TextBlock{"r"}}}}}}}});
    options.bindings = std::vector<SignatureBinding>{};
    auto broken_gate = request_signature_gate(broken, SIGNATURE_ORIGIN_GENERATE_CONTENT,
                                              "gemini", options);
    CHECK(!broken_gate.ok());
    CHECK(broken_gate.message().find("INV-3") != std::string_view::npos);

    // A declaration alone selects checked encoding.
    SignatureOptions declared;
    declared.expected_origin = std::string(SIGNATURE_ORIGIN_ANTHROPIC);
    CHECK(declared.enabled());
    auto decl_gate =
        request_signature_gate(request, SIGNATURE_ORIGIN_ANTHROPIC, "anthropic", declared);
    CHECK(decl_gate.ok());
    CHECK(decl_gate->declared);

    // A prepared gate is reused without consulting the options.
    SignatureOptions other_options;
    other_options.expected_origin = std::string(SIGNATURE_ORIGIN_INTERACTIONS);
    auto reused = signature_gate_for(request, SIGNATURE_ORIGIN_GENERATE_CONTENT, "gemini",
                                     other_options, &*empty_gate);
    CHECK(reused.ok());
    CHECK(reused->active);
    CHECK(reused->target == SIGNATURE_ORIGIN_GENERATE_CONTENT);
    CHECK(!reused->declared);
    auto built = signature_gate_for(request, SIGNATURE_ORIGIN_GENERATE_CONTENT, "gemini",
                                    other_options, nullptr);
    CHECK(built.ok());
    CHECK(built->declared);
    CHECK(built->expected == SIGNATURE_ORIGIN_INTERACTIONS);
}

void tool_pair_tests() {
    auto request_with = [](std::vector<std::vector<Block>> messages, std::string first_role) {
        Request request;
        request.model = "m";
        for (std::size_t i = 0; i < messages.size(); ++i) {
            const std::string role = i == 0 ? first_role : std::string(i % 2 == 1 ? "assistant" : "user");
            request.messages.push_back(Message{role, messages[i]});
        }
        return request;
    };

    Request calls_in_user = request_with({{Block{tool_use("call_1", "w", "{}", std::nullopt)}},
                                          {Block{tool_use("call_1", "w", "{}", std::nullopt)}},
                                          {Block{ToolResultBlock{"call_1", {}}}}},
                                         "user");
    calls_in_user.messages[1].role = "user";
    auto st = validate_tool_pairs(calls_in_user);
    CHECK(!st.ok());
    CHECK(st.message().find("assistant role") != std::string_view::npos);

    Request duplicate = request_with(
        {{Block{TextBlock{"q"}}},
         {Block{tool_use("call_1", "w", "{}", std::nullopt)},
          Block{tool_use("call_1", "w", "{}", std::nullopt)}},
         {Block{ToolResultBlock{"call_1", {}}}}},
        "user");
    st = validate_tool_pairs(duplicate);
    CHECK(!st.ok());
    CHECK(st.message().find("duplicate or empty call id") != std::string_view::npos);

    Request empty = request_with({{Block{TextBlock{"q"}}},
                                  {Block{tool_use("", "w", "{}", std::nullopt)}},
                                  {Block{ToolResultBlock{"", {}}}}},
                                 "user");
    st = validate_tool_pairs(empty);
    CHECK(!st.ok());
    CHECK(st.message().find("duplicate or empty call id") != std::string_view::npos);

    Request swapped = request_with(
        {{Block{TextBlock{"q"}}},
         {Block{tool_use("call_1", "w", "{}", std::nullopt)},
          Block{tool_use("call_2", "w", "{}", std::nullopt)}},
         {Block{ToolResultBlock{"call_2", {}}}, Block{ToolResultBlock{"call_1", {}}}}},
        "user");
    st = validate_tool_pairs(swapped);
    CHECK(!st.ok());
    CHECK(st.message().find("identity/type/order mismatch") != std::string_view::npos);

    Request missing_results = request_with(
        {{Block{TextBlock{"q"}}}, {Block{tool_use("call_1", "w", "{}", std::nullopt)}}}, "user");
    st = validate_tool_pairs(missing_results);
    CHECK(!st.ok());
    CHECK(st.message().find("require following results") != std::string_view::npos);

    Request valid = request_with(
        {{Block{TextBlock{"q"}}},
         {Block{tool_use("call_1", "w", "{}", std::nullopt)}},
         {Block{ToolResultBlock{"call_1", {}}}}},
        "user");
    CHECK(validate_tool_pairs(valid).ok());

    // Custom tool pairs must keep their kind.
    Request custom = request_with(
        {{Block{TextBlock{"q"}}},
         {Block{CustomToolUseBlock{"c1", "w", "x"}}},
         {Block{ToolResultBlock{"c1", {}}}}},
        "user");
    st = validate_tool_pairs(custom);
    CHECK(!st.ok());
    CHECK(st.message().find("identity/type/order mismatch") != std::string_view::npos);
}

void collector_tests() {
    SignatureCollector collector{std::string(SIGNATURE_ORIGIN_GENERATE_CONTENT)};
    // A signed tool block started in one batch and closed in the next.
    std::vector<Event> first{ContentBlockStart{0, Block{tool_use("call_1", "f", "{}", "SIG_T")}}};
    collector.observe(first);
    CHECK(collector.bindings().empty());
    collector.observe({ContentBlockStop{0}});
    CHECK(collector.bindings().size() == 1);
    CHECK(collector.bindings()[0].ref == response_signature_ref(0));
    CHECK(collector.bindings()[0].block_type == "tool_use");
    CHECK(collector.bindings()[0].signature_fingerprint == signature_fingerprint("SIG_T"));
    collector.bindings();
    CHECK(collector.bindings().size() == 1);

    // A signature delta supplies the signature of an unsigned start.
    SignatureCollector delta_collector{std::string(SIGNATURE_ORIGIN_ANTHROPIC)};
    delta_collector.observe({ContentBlockStart{0, Block{ThinkingBlock{"plan", std::nullopt}}}});
    delta_collector.observe({ContentBlockDelta{0, Delta{SignatureDelta{"SIG_D"}}}});
    CHECK(delta_collector.bindings().empty());
    delta_collector.observe({ContentBlockStop{0}});
    CHECK(delta_collector.bindings().size() == 1);
    CHECK(delta_collector.bindings()[0].signature_fingerprint == signature_fingerprint("SIG_D"));
    // A delta for another index contributes nothing.
    delta_collector.observe({ContentBlockStart{1, Block{ThinkingBlock{"t", std::nullopt}}}});
    delta_collector.observe({ContentBlockDelta{5, Delta{SignatureDelta{"SIG_X"}}}});
    delta_collector.observe({ContentBlockStop{1}});
    CHECK(delta_collector.bindings().size() == 1);
    // An unsigned block publishes nothing.
    delta_collector.observe({ContentBlockStart{2, Block{TextBlock{"plain"}}}});
    delta_collector.observe({ContentBlockStop{2}});
    CHECK(delta_collector.bindings().size() == 1);

    // bindings() returns an independent snapshot.
    SignatureCollector snap_collector{std::string(SIGNATURE_ORIGIN_GENERATE_CONTENT)};
    snap_collector.observe({ContentBlockStart{0, Block{tool_use("c", "f", "{}", "T")}},
                            ContentBlockStop{0}});
    const auto snapshot = snap_collector.bindings();
    CHECK(snapshot.size() == 1);
    snap_collector.observe({ContentBlockStart{1, Block{tool_use("d", "g", "{}", "U")}},
                            ContentBlockStop{1}});
    CHECK(snapshot.size() == 1);
    CHECK(snap_collector.bindings().size() == 2);

    // An unrecognized origin collects nothing.
    SignatureCollector invalid_collector{std::string("google")};
    invalid_collector.observe({ContentBlockStart{0, Block{tool_use("c", "f", "{}", "T")}},
                               ContentBlockStop{0}});
    CHECK(invalid_collector.bindings().empty());

    // The checked factory rejects an unrecognized origin.
    auto made = make_signature_collector(std::string(SIGNATURE_ORIGIN_ANTHROPIC));
    CHECK_MSG(made.ok(), std::string(made.status().message()));
    made->observe({ContentBlockStart{0, Block{ThinkingBlock{"p", std::string("S")}}},
                   ContentBlockStop{0}});
    CHECK(made->bindings().size() == 1);
    auto rejected_origin = make_signature_collector(std::string("google"));
    CHECK(!rejected_origin.ok());
    CHECK(rejected_origin.status().message().find("invalid signature origin") !=
          std::string_view::npos);
}

}  // namespace

int main() {
    origin_tests();
    fingerprint_tests();
    ref_and_bind_tests();
    response_bindings_tests();
    gate_tests();
    request_gate_tests();
    tool_pair_tests();
    collector_tests();
    std::printf("test_signature_ir: all checks passed\n");
    return 0;
}
