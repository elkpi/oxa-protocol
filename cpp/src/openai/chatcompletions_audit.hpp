#pragma once
#include "../wire_audit.hpp"
#include "oxa/openai/chatcompletions.hpp"

namespace oxa::openai::chatcompletions {
inline const detail::AuditProfile& wire_profile() {
    static const detail::AuditProfile profile = [] {
        detail::AuditProfile p{
        {{"request", {{"model", ""}, {"messages", "message[]"}, {"temperature", ""}, {"top_p", ""}, {"max_tokens", ""}, {"max_completion_tokens", ""}, {"store", ""}, {"stream", ""}, {"stream_options", "stream_options"}, {"stop", ""}, {"reasoning_effort", ""}, {"verbosity", ""}, {"tools", "tool[]"}, {"tool_choice", "tool_choice"}, {"parallel_tool_calls", ""}, {"prompt_cache_key", ""}, {"prompt_cache_options", "prompt_cache_options_def"}, {"response_format", "format"}, {"logprobs", ""}, {"top_logprobs", ""}, {"metadata", ""}}},
         {"prompt_cache_options_def", {{"mode", ""}, {"ttl", ""}}},
         {"prompt_cache_breakpoint_def", {{"mode", ""}, {"ttl", ""}}},
         {"stream_options", {{"include_usage", ""}, {"include_obfuscation", ""}}},
         {"response", {{"id", ""}, {"object", ""}, {"created", ""}, {"model", ""}, {"choices", "choice[]"}, {"usage", "usage"}}},
         {"event", {{"id", ""}, {"object", ""}, {"created", ""}, {"model", ""}, {"choices", "choice_delta[]"}, {"usage", "usage"}}},
         {"message", {{"role", ""}, {"content", "part[]"}, {"refusal", ""}, {"reasoning_content", ""}, {"tool_calls", "tool_call[]"}, {"tool_call_id", ""}}},
         {"text", {{"type", ""}, {"text", ""}, {"prompt_cache_breakpoint", "prompt_cache_breakpoint_def"}}},
         {"image", {{"type", ""}, {"image_url", "image_url"}, {"prompt_cache_breakpoint", "prompt_cache_breakpoint_def"}}},
         {"image_url", {{"url", ""}}},
         {"file_part", {{"type", ""}, {"file", "file_def"}, {"prompt_cache_breakpoint", "prompt_cache_breakpoint_def"}}},
         {"file_def", {{"file_id", ""}, {"file_data", ""}, {"filename", ""}}},
         {"input_audio_part", {{"type", ""}, {"input_audio", "input_audio_def"}}},
         {"input_audio_def", {{"data", ""}, {"format", ""}}},
         {"function_tool", {{"type", ""}, {"function", "function_definition"}}},
         {"custom_tool", {{"type", ""}, {"custom", "custom_decl"}}},
         {"custom_decl", {{"name", ""}, {"description", ""}, {"format", "custom_format"}}},
         {"custom_format", {{"type", ""}, {"syntax", ""}, {"definition", ""}}},
         {"function", {{"name", ""}, {"description", ""}, {"parameters", ""}, {"arguments", ""}}},
         {"function_definition", {{"name", ""}, {"description", ""}, {"parameters", ""}, {"strict", ""}, {"arguments", ""}}},
         {"tool_call", {{"id", ""}, {"type", ""}, {"function", "function"}, {"custom", "custom_args"}}},
         {"function_call", {{"id", ""}, {"type", ""}, {"function", "function"}, {"extra_content", "extra_content"}}},
         {"custom_call", {{"id", ""}, {"type", ""}, {"custom", "custom_args"}, {"extra_content", "extra_content"}}},
         {"custom_args", {{"name", ""}, {"input", ""}}},
         {"extra_content", {{"google", "google_extra"}}},
         {"google_extra", {{"thought_signature", ""}}},
         {"named_choice", {{"type", ""}, {"function", "named_function"}}},
         {"named_custom_choice", {{"type", ""}, {"custom", "named_function"}}},
         {"named_function", {{"name", ""}}},
         {"plain_format", {{"type", ""}}},
         {"schema_format", {{"type", ""}, {"json_schema", "json_schema"}}},
         {"json_schema", {{"name", ""}, {"description", ""}, {"schema", ""}, {"strict", ""}}},
         {"choice", {{"index", ""}, {"message", "message"}, {"finish_reason", ""}}},
         {"choice_delta", {{"index", ""}, {"delta", "delta"}, {"finish_reason", ""}}},
         {"delta", {{"role", ""}, {"content", ""}, {"reasoning_content", ""}, {"tool_calls", "tool_delta[]"}}},
         {"function_tool_delta", {{"index", ""}, {"id", ""}, {"type", ""}, {"function", "function_delta"}, {"extra_content", "extra_content"}}},
         {"custom_tool_delta", {{"index", ""}, {"id", ""}, {"type", ""}, {"custom", "custom_args"}, {"extra_content", "extra_content"}}},
         {"tool_delta", {{"index", ""}, {"id", ""}, {"type", ""}, {"function", "function_delta"}, {"custom", "custom_args"}, {"extra_content", "extra_content"}}},
         {"function_delta", {{"name", ""}, {"arguments", ""}}},
         {"usage", {{"prompt_tokens", ""}, {"completion_tokens", ""}, {"total_tokens", ""}, {"prompt_tokens_details", "input_detail"}, {"completion_tokens_details", "output_detail"}}},
         {"input_detail", {{"cached_tokens", ""}, {"cache_write_tokens", ""}}},
         {"output_detail", {{"reasoning_tokens", ""}}}},
        {{"part", {"type", {{CONTENT_PART_TYPE_TEXT, "text"},
                            {CONTENT_PART_TYPE_IMAGE_URL, "image"},
                            {CONTENT_PART_TYPE_FILE, "file_part"},
                            {"input_audio", "input_audio_part"}}, ""}},
         {"tool", {"type", {{TOOL_TYPE_FUNCTION, "function_tool"},
                            {"custom", "custom_tool"}}, ""}},
         {"tool_call", {"type", {{TOOL_TYPE_FUNCTION, "function_call"},
                                 {"custom", "custom_call"}}, "function_call"}},
         {"tool_choice", {"type", {{TOOL_TYPE_FUNCTION, "named_choice"},
                                   {"custom", "named_custom_choice"}}, ""}},
         {"format", {"type", {{"text", "plain_format"},
                              {"json_object", "plain_format"},
                              {"json_schema", "schema_format"}}, ""}}}
        };
        p.standard = {
            {"response", {"service_tier", "system_fingerprint"}},
            {"event", {"service_tier", "system_fingerprint"}},
            {"choice", {"logprobs"}},
            {"choice_delta", {"logprobs"}},
            {"input_detail", {"audio_tokens", "image_tokens", "text_tokens"}},
            {"output_detail", {"accepted_prediction_tokens", "audio_tokens", "rejected_prediction_tokens", "text_tokens"}},
        };
        return p;
    }();
    return profile;
}

}
