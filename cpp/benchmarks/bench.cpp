#include "oxa/anthropic/messages.hpp"
#include "oxa/google/gemini.hpp"
#include "oxa/openai/chatcompletions.hpp"
#include "oxa/openai/responses.hpp"
#include "oxa/ir.hpp"
#include "oxa/json.hpp"

#include <algorithm>
#include <chrono>
#include <cstddef>
#include <cstdint>
#include <cstdlib>
#include <fstream>
#include <iomanip>
#include <iostream>
#include <iterator>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

namespace chat = oxa::openai::chatcompletions;
namespace responses = oxa::openai::responses;
namespace anthropic = oxa::anthropic::messages;
namespace gemini = oxa::google::gemini;

namespace {

using Clock = std::chrono::steady_clock;

volatile std::size_t sink_value = 0;

[[noreturn]] void fail(const std::string& message) {
    std::cerr << "oxa_bench: " << message << "\n";
    std::exit(1);
}

std::string read_text(const std::string& path) {
    std::ifstream input(path, std::ios::binary);
    if (!input) {
        fail("cannot open " + path);
    }
    return std::string(std::istreambuf_iterator<char>(input), std::istreambuf_iterator<char>());
}

std::vector<std::string> read_lines(const std::string& path) {
    const std::string text = read_text(path);
    std::vector<std::string> lines;
    std::size_t start = 0;
    while (start < text.size()) {
        const std::size_t end = text.find('\n', start);
        if (end == std::string::npos) {
            lines.emplace_back(text.substr(start));
            break;
        }
        if (end > start) {
            lines.emplace_back(text.substr(start, end - start));
        }
        start = end + 1;
    }
    return lines;
}

template <typename Fn>
std::vector<double> measure(Fn&& fn, int sample_ms, int samples) {
    fn();
    std::uint64_t batch = 1;
    std::uint64_t elapsed_ns = 0;
    while (true) {
        const auto start = Clock::now();
        for (std::uint64_t index = 0; index < batch; ++index) {
            fn();
        }
        elapsed_ns = static_cast<std::uint64_t>(
            std::chrono::duration_cast<std::chrono::nanoseconds>(Clock::now() - start).count());
        if (elapsed_ns >= 20'000'000ULL || batch >= 1'000'000ULL) {
            break;
        }
        batch *= 2;
    }
    const double ns_per_op = static_cast<double>(elapsed_ns) / static_cast<double>(batch);
    const double target_ns = static_cast<double>(sample_ms) * 1'000'000.0;
    const double raw_iterations = target_ns / std::max(ns_per_op, 1.0);
    std::uint64_t iterations = static_cast<std::uint64_t>(raw_iterations + 0.5);
    iterations = std::max<std::uint64_t>(1, std::min<std::uint64_t>(1'000'000, iterations));
    std::vector<double> measured;
    measured.reserve(static_cast<std::size_t>(samples));
    for (int sample = 0; sample < samples; ++sample) {
        const auto start = Clock::now();
        for (std::uint64_t index = 0; index < iterations; ++index) {
            fn();
        }
        const auto elapsed = std::chrono::duration_cast<std::chrono::nanoseconds>(
            Clock::now() - start).count();
        measured.push_back(static_cast<double>(elapsed) / static_cast<double>(iterations));
    }
    return measured;
}

template <typename Fn>
void emit(const char* workload, const char* operation, Fn&& fn, int sample_ms, int samples) {
    const auto measured = measure(std::forward<Fn>(fn), sample_ms, samples);
    std::cout << "{\"language\":\"cpp\",\"workload\":\"" << workload
              << "\",\"operation\":\"" << operation << "\",\"samples_ns_per_op\":[";
    for (std::size_t index = 0; index < measured.size(); ++index) {
        if (index != 0) {
            std::cout << ',';
        }
        std::cout << std::setprecision(17) << measured[index];
    }
    std::cout << "]}\n";
}

const oxa::json::Value& require_array(
    const oxa::json::Value& value, std::string_view key, std::size_t expected, const char* label) {
    const auto* member = value.find(key);
    if (member == nullptr || !member->is_array() || member->as_array().size() != expected) {
        fail(std::string(label) + ": unexpected " + std::string(key));
    }
    return *member;
}

template <typename Decode>
oxa::ir::Request decode_request(Decode&& decode, const std::string& raw, const char* label) {
    auto result = decode(std::string_view(raw));
    if (!result.ok() || !result->losses.empty()) {
        fail(std::string(label) + " decode failed");
    }
    return std::move(result->value);
}

template <typename Decoder>
std::vector<oxa::ir::Event> decode_stream(
    const std::vector<std::string>& lines, std::size_t expected, const char* label) {
    Decoder decoder;
    std::vector<oxa::ir::Event> events;
    for (const auto& line : lines) {
        auto produced = decoder.feed(std::string_view(line));
        if (!produced.ok()) {
            fail(std::string(label) + " stream decode failed");
        }
        events.insert(events.end(), std::make_move_iterator(produced->begin()),
                      std::make_move_iterator(produced->end()));
    }
    auto tail = decoder.flush();
    if (!tail.ok()) {
        fail(std::string(label) + " stream flush failed");
    }
    events.insert(events.end(), std::make_move_iterator(tail->begin()),
                  std::make_move_iterator(tail->end()));
    if (!decoder.losses().empty() || events.size() != expected) {
        fail(std::string(label) + " stream decode validation failed");
    }
    return events;
}

template <typename Encoder>
void encode_stream(const std::vector<oxa::ir::Event>& events, const char* label) {
    Encoder encoder;
    for (const auto& event : events) {
        auto result = encoder.apply(event);
        if (!result.ok() || !result->losses.empty()) {
            fail(std::string(label) + " stream encode failed");
        }
        sink_value = result->value.size();
    }
}

struct Arguments {
    std::string workloads;
    int sample_ms = 100;
    int samples = 5;
};

bool parse_positive_int(const std::string& text, int& output) {
    if (text.empty() || text.size() > 9) {
        return false;
    }
    int value = 0;
    for (const char ch : text) {
        if (ch < '0' || ch > '9') {
            return false;
        }
        value = value * 10 + (ch - '0');
    }
    if (value <= 0) {
        return false;
    }
    output = value;
    return true;
}

Arguments parse_arguments(int argc, char** argv) {
    Arguments args;
    for (int index = 1; index < argc; ++index) {
        const std::string_view arg(argv[index]);
        if (arg == "--workloads") {
            if (++index >= argc) {
                fail("--workloads requires a directory");
            }
            args.workloads = argv[index];
        } else if (arg == "--sample-ms") {
            if (++index >= argc || !parse_positive_int(argv[index], args.sample_ms)) {
                fail("--sample-ms must be a positive integer");
            }
        } else if (arg == "--samples") {
            if (++index >= argc || !parse_positive_int(argv[index], args.samples)) {
                fail("--samples must be a positive integer");
            }
        } else {
            fail("unknown argument " + std::string(arg));
        }
    }
    if (args.workloads.empty()) {
        fail("--workloads is required");
    }
    return args;
}

}  // namespace

int main(int argc, char** argv) {
    const Arguments args = parse_arguments(argc, argv);
    const auto path = [&](const char* name) { return args.workloads + "/" + name; };

    {
        const std::string raw = read_text(path("chat_text.json"));
        const auto decode = [](std::string_view input) { return chat::decode_request(input); };
        oxa::ir::Request req = decode_request(decode, raw, "chat_text");
        if (req.messages.size() != std::size_t{512}) {
            fail("chat_text message count");
        }
        auto encoded = chat::encode_request(req);
        if (!encoded.ok() || !encoded->losses.empty()) {
            fail("chat_text encode setup");
        }
        require_array(encoded->value, "messages", 512, "chat_text encode");
        emit("chat_text", "decode_request_json", [&] {
            auto result = chat::decode_request(std::string_view(raw));
            if (!result.ok() || !result->losses.empty()) {
                fail("chat_text decode");
            }
            sink_value = result->value.messages.size();
        }, args.sample_ms, args.samples);
        emit("chat_text", "encode_request", [&] {
            auto result = chat::encode_request(req);
            if (!result.ok() || !result->losses.empty()) {
                fail("chat_text encode");
            }
            sink_value = result->value.is_object() ? result->value.as_object().size() : 0;
        }, args.sample_ms, args.samples);
    }

    {
        const std::string raw = read_text(path("chat_tools.json"));
        const auto decode = [](std::string_view input) { return chat::decode_request(input); };
        oxa::ir::Request req = decode_request(decode, raw, "chat_tools");
        if (!req.tools.has_value() || req.tools->size() != std::size_t{128}) {
            fail("chat_tools tool count");
        }
        auto encoded = chat::encode_request(req);
        if (!encoded.ok() || !encoded->losses.empty()) {
            fail("chat_tools encode setup");
        }
        require_array(encoded->value, "tools", 128, "chat_tools encode");
        emit("chat_tools", "decode_request_json", [&] {
            auto result = chat::decode_request(std::string_view(raw));
            if (!result.ok() || !result->losses.empty()) {
                fail("chat_tools decode");
            }
            sink_value = result->value.tools.has_value() ? result->value.tools->size() : 0;
        }, args.sample_ms, args.samples);
        emit("chat_tools", "encode_request", [&] {
            auto result = chat::encode_request(req);
            if (!result.ok() || !result->losses.empty()) {
                fail("chat_tools encode");
            }
            sink_value = result->value.is_object() ? result->value.as_object().size() : 0;
        }, args.sample_ms, args.samples);
    }

    {
        const std::string raw = read_text(path("responses_containers.json"));
        const auto decode = [](std::string_view input) { return responses::decode_request(input); };
        oxa::ir::Request req = decode_request(decode, raw, "responses_containers");
        if (!req.tools.has_value() || req.tools->size() != std::size_t{64}) {
            fail("responses_containers tool count");
        }
        auto encoded = responses::encode_request(req);
        if (!encoded.ok() || !encoded->losses.empty()) {
            fail("responses_containers encode setup");
        }
        require_array(encoded->value, "tools", 1, "responses_containers encode");
        emit("responses_containers", "decode_request_json", [&] {
            auto result = responses::decode_request(std::string_view(raw));
            if (!result.ok() || !result->losses.empty()) {
                fail("responses_containers decode");
            }
            sink_value = result->value.tools.has_value() ? result->value.tools->size() : 0;
        }, args.sample_ms, args.samples);
        emit("responses_containers", "encode_request", [&] {
            auto result = responses::encode_request(req);
            if (!result.ok() || !result->losses.empty()) {
                fail("responses_containers encode");
            }
            sink_value = result->value.is_object() ? result->value.as_object().size() : 0;
        }, args.sample_ms, args.samples);
    }

    {
        const std::string raw = read_text(path("anthropic_nested_tool_result.json"));
        const auto decode = [](std::string_view input) { return anthropic::decode_request(input); };
        oxa::ir::Request req = decode_request(decode, raw, "anthropic_nested_tool_result");
        if (req.messages.size() != std::size_t{12}) {
            fail("anthropic_nested_tool_result message count");
        }
        auto encoded = anthropic::encode_request(req);
        if (!encoded.ok() || !encoded->losses.empty()) {
            fail("anthropic_nested_tool_result encode setup");
        }
        require_array(encoded->value, "messages", 12, "anthropic_nested_tool_result encode");
        emit("anthropic_nested_tool_result", "decode_request_json", [&] {
            auto result = anthropic::decode_request(std::string_view(raw));
            if (!result.ok() || !result->losses.empty()) {
                fail("anthropic_nested_tool_result decode");
            }
            sink_value = result->value.messages.size();
        }, args.sample_ms, args.samples);
        emit("anthropic_nested_tool_result", "encode_request", [&] {
            auto result = anthropic::encode_request(req);
            if (!result.ok() || !result->losses.empty()) {
                fail("anthropic_nested_tool_result encode");
            }
            sink_value = result->value.is_object() ? result->value.as_object().size() : 0;
        }, args.sample_ms, args.samples);
    }

    {
        const std::string raw = read_text(path("anthropic_schema_no_ref.json"));
        const auto decode = [](std::string_view input) { return anthropic::decode_request(input); };
        oxa::ir::Request req = decode_request(decode, raw, "anthropic_schema_no_ref");
        if (!req.tools.has_value() || req.tools->size() != std::size_t{1}) {
            fail("anthropic_schema_no_ref tool count");
        }
        anthropic::Options options;
        options.host_schema_validation = true;
        auto strict = anthropic::encode_request_strict_schema(req, options);
        if (!strict.ok() || !strict->losses.empty() || !strict->value.has_value()) {
            fail("anthropic_schema_no_ref strict setup");
        }
        emit("anthropic_schema_no_ref", "encode_request_strict_schema", [&] {
            auto result = anthropic::encode_request_strict_schema(req, options);
            if (!result.ok() || !result->losses.empty() || !result->value.has_value()) {
                fail("anthropic_schema_no_ref strict encode");
            }
            sink_value = result->value->is_object() ? 1 : 0;
        }, args.sample_ms, args.samples);
    }

    {
        const auto lines = read_lines(path("chat_stream_text.jsonl"));
        const auto events = decode_stream<chat::StreamDecoder>(lines, 2053, "chat_stream_text");
        encode_stream<chat::StreamEncoder>(events, "chat_stream_text");
        emit("chat_stream_text", "stream_decode", [&] {
            sink_value = decode_stream<chat::StreamDecoder>(lines, 2053, "chat_stream_text").size();
        }, args.sample_ms, args.samples);
        emit("chat_stream_text", "stream_encode", [&] {
            encode_stream<chat::StreamEncoder>(events, "chat_stream_text");
        }, args.sample_ms, args.samples);
    }

    {
        const auto lines = read_lines(path("chat_stream_tools.jsonl"));
        const auto events = decode_stream<chat::StreamDecoder>(lines, 483, "chat_stream_tools");
        encode_stream<chat::StreamEncoder>(events, "chat_stream_tools");
        emit("chat_stream_tools", "stream_decode", [&] {
            sink_value = decode_stream<chat::StreamDecoder>(lines, 483, "chat_stream_tools").size();
        }, args.sample_ms, args.samples);
        emit("chat_stream_tools", "stream_encode", [&] {
            encode_stream<chat::StreamEncoder>(events, "chat_stream_tools");
        }, args.sample_ms, args.samples);
    }

    {
        const auto lines = read_lines(path("responses_stream_text.jsonl"));
        const auto events =
            decode_stream<responses::StreamDecoder>(lines, 1029, "responses_stream_text");
        encode_stream<responses::StreamEncoder>(events, "responses_stream_text");
        emit("responses_stream_text", "stream_decode", [&] {
            sink_value = decode_stream<responses::StreamDecoder>(
                lines, 1029, "responses_stream_text").size();
        }, args.sample_ms, args.samples);
        emit("responses_stream_text", "stream_encode", [&] {
            encode_stream<responses::StreamEncoder>(events, "responses_stream_text");
        }, args.sample_ms, args.samples);
    }

    {
        const auto lines = read_lines(path("gemini_stream_text.jsonl"));
        const auto events =
            decode_stream<gemini::StreamDecoder>(lines, 1030, "gemini_stream_text");
        encode_stream<gemini::StreamEncoder>(events, "gemini_stream_text");
        emit("gemini_stream_text", "stream_decode", [&] {
            sink_value =
                decode_stream<gemini::StreamDecoder>(lines, 1030, "gemini_stream_text").size();
        }, args.sample_ms, args.samples);
        emit("gemini_stream_text", "stream_encode", [&] {
            encode_stream<gemini::StreamEncoder>(events, "gemini_stream_text");
        }, args.sample_ms, args.samples);
    }

    return 0;
}
