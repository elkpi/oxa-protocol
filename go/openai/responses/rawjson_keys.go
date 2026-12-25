package responses

var rawJSONInternedKeys = map[string]string{
	"Input_Tokens_Details":        "Input_Tokens_Details",
	"action":                      "action",
	"additionalProperties":        "additionalProperties",
	"after_message":               "after_message",
	"allowed_callers":             "allowed_callers",
	"annotations":                 "annotations",
	"arguments":                   "arguments",
	"audio_url":                   "audio_url",
	"block":                       "block",
	"cache_write_tokens":          "cache_write_tokens",
	"cache_write_tokens_details":  "cache_write_tokens_details",
	"cached_tokens":               "cached_tokens",
	"call_id":                     "call_id",
	"change":                      "change",
	"citations":                   "citations",
	"city":                        "city",
	"client_metadata":             "client_metadata",
	"code":                        "code",
	"compact_threshold":           "compact_threshold",
	"compaction_items":            "compaction_items",
	"content":                     "content",
	"content_index":               "content_index",
	"context_management":          "context_management",
	"conversion":                  "conversion",
	"created_by":                  "created_by",
	"data":                        "data",
	"defer_loading":               "defer_loading",
	"definition":                  "definition",
	"delta":                       "delta",
	"description":                 "description",
	"detail":                      "detail",
	"diff":                        "diff",
	"disable_parallel":            "disable_parallel",
	"doc_url":                     "doc_url",
	"effort":                      "effort",
	"encrypted_content":           "encrypted_content",
	"error":                       "error",
	"events":                      "events",
	"expected_ir":                 "expected_ir",
	"expected_losses":             "expected_losses",
	"expected_output":             "expected_output",
	"extra":                       "extra",
	"field":                       "field",
	"file_data":                   "file_data",
	"file_id":                     "file_id",
	"file_url":                    "file_url",
	"filename":                    "filename",
	"format":                      "format",
	"future":                      "future",
	"future_execution":            "future_execution",
	"id":                          "id",
	"image_url":                   "image_url",
	"incomplete_details":          "incomplete_details",
	"index":                       "index",
	"input":                       "input",
	"input[0].content[1]":         "input[0].content[1]",
	"input[0].content[1].literal": "input[0].content[1].literal",
	"input_audio":                 "input_audio",
	"input_schema":                "input_schema",
	"input_token_details":         "input_token_details",
	"input_tokens":                "input_tokens",
	"input_tokens_details":        "input_tokens_details",
	"instructions":                "instructions",
	"is_error":                    "is_error",
	"item":                        "item",
	"item_id":                     "item_id",
	"k":                           "k",
	"kind":                        "kind",
	"level":                       "level",
	"load_bearing":                "load_bearing",
	"logprobs":                    "logprobs",
	"max_num_results":             "max_num_results",
	"max_output_tokens":           "max_output_tokens",
	"max_tokens":                  "max_tokens",
	"maximum":                     "maximum",
	"media_type":                  "media_type",
	"message":                     "message",
	"message_index":               "message_index",
	"messages":                    "messages",
	"metadata":                    "metadata",
	"mode":                        "mode",
	"model":                       "model",
	"name":                        "name",
	"namespace":                   "namespace",
	"native":                      "native",
	"nested":                      "nested",
	"not":                         "not",
	"object":                      "object",
	"omission":                    "omission",
	"op":                          "op",
	"opaque":                      "opaque",
	"operation":                   "operation",
	"output":                      "output",
	"output_index":                "output_index",
	"output_token_details":        "output_token_details",
	"output_tokens":               "output_tokens",
	"output_tokens_details":       "output_tokens_details",
	"parallel_tool_calls":         "parallel_tool_calls",
	"parameters":                  "parameters",
	"params":                      "params",
	"parent_response_id":          "parent_response_id",
	"part":                        "part",
	"partExtra":                   "partExtra",
	"partial_json":                "partial_json",
	"parts":                       "parts",
	"path":                        "path",
	"pattern":                     "pattern",
	"phase":                       "phase",
	"previous_response_id":        "previous_response_id",
	"prompt_cache_breakpoint":     "prompt_cache_breakpoint",
	"prompt_cache_key":            "prompt_cache_key",
	"prompt_cache_options":        "prompt_cache_options",
	"properties":                  "properties",
	"protocol":                    "protocol",
	"provenance":                  "provenance",
	"provider":                    "provider",
	"q":                           "q",
	"queries":                     "queries",
	"query":                       "query",
	"reason":                      "reason",
	"reasoning":                   "reasoning",
	"reasoning_effort":            "reasoning_effort",
	"reasoning_tokens":            "reasoning_tokens",
	"reference_type":              "reference_type",
	"refusal":                     "refusal",
	"require_approval":            "require_approval",
	"required":                    "required",
	"response":                    "response",
	"response_format":             "response_format",
	"retrieved":                   "retrieved",
	"role":                        "role",
	"schema":                      "schema",
	"sequence_number":             "sequence_number",
	"server_label":                "server_label",
	"server_url":                  "server_url",
	"service_tier":                "service_tier",
	"session_id":                  "session_id",
	"signature":                   "signature",
	"size":                        "size",
	"source":                      "source",
	"sources":                     "sources",
	"specVersion":                 "specVersion",
	"spec_version":                "spec_version",
	"status":                      "status",
	"stop_reason":                 "stop_reason",
	"stop_sequences":              "stop_sequences",
	"store":                       "store",
	"stream":                      "stream",
	"strict":                      "strict",
	"summary":                     "summary",
	"syntax":                      "syntax",
	"system":                      "system",
	"tags":                        "tags",
	"target":                      "target",
	"temperature":                 "temperature",
	"text":                        "text",
	"thinking":                    "thinking",
	"title":                       "title",
	"tool":                        "tool",
	"tool_change_groups":          "tool_change_groups",
	"tool_choice":                 "tool_choice",
	"tool_type":                   "tool_type",
	"tool_use_id":                 "tool_use_id",
	"tools":                       "tools",
	"top_logprobs":                "top_logprobs",
	"top_p":                       "top_p",
	"total_tokens":                "total_tokens",
	"ttl_12h_tokens":              "ttl_12h_tokens",
	"ttl_30m_tokens":              "ttl_30m_tokens",
	"ttl_5m_tokens":               "ttl_5m_tokens",
	"type":                        "type",
	"unknown_extension":           "unknown_extension",
	"url":                         "url",
	"usage":                       "usage",
	"usage.input_tokens_details.cache_write_tokens": "usage.input_tokens_details.cache_write_tokens",
	"user_id":               "user_id",
	"value":                 "value",
	"vector_store_ids":      "vector_store_ids",
	"vendor":                "vendor",
	"vendor_a":              "vendor_a",
	"vendor_a_done":         "vendor_a_done",
	"vendor_added":          "vendor_added",
	"vendor_b":              "vendor_b",
	"vendor_b_done":         "vendor_b_done",
	"vendor_done":           "vendor_done",
	"vendor_event":          "vendor_event",
	"vendor_extension":      "vendor_extension",
	"vendor_extra":          "vendor_extra",
	"vendor_out":            "vendor_out",
	"vendor_snap":           "vendor_snap",
	"vendor_snap_a":         "vendor_snap_a",
	"vendor_snap_b":         "vendor_snap_b",
	"vendor_term":           "vendor_term",
	"vendor_term_a":         "vendor_term_a",
	"vendor_term_b":         "vendor_term_b",
	"vendor_term_out":       "vendor_term_out",
	"vendor_tokens":         "vendor_tokens",
	"verbosity":             "verbosity",
	"x-codex-turn-metadata": "x-codex-turn-metadata",
}

const rawJSONKeyTableSize = 512

var rawJSONInternedKeyTable = func() [rawJSONKeyTableSize]string {
	var table [rawJSONKeyTableSize]string
	for key := range rawJSONInternedKeys {
		hash := uint32(2166136261)
		for index := 0; index < len(key); index++ {
			hash ^= uint32(key[index])
			hash *= 16777619
		}
		slot := hash & (rawJSONKeyTableSize - 1)
		for table[slot] != "" {
			slot = (slot + 1) & (rawJSONKeyTableSize - 1)
		}
		table[slot] = key
	}
	return table
}()

func rawJSONKeyMatches(raw []byte, key string) bool {
	if len(raw) != len(key) {
		return false
	}
	for index := range raw {
		if raw[index] != key[index] {
			return false
		}
	}
	return true
}

func simpleRawJSONKey(raw []byte) (string, bool) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return "", false
	}
	body := raw[1 : len(raw)-1]
	hash := uint32(2166136261)
	for _, b := range body {
		if b < 0x20 || b >= 0x80 || b == '\\' {
			return "", false
		}
		hash ^= uint32(b)
		hash *= 16777619
	}
	slot := hash & (rawJSONKeyTableSize - 1)
	for {
		candidate := rawJSONInternedKeyTable[slot]
		if candidate == "" {
			return string(body), true
		}
		if rawJSONKeyMatches(body, candidate) {
			return candidate, true
		}
		slot = (slot + 1) & (rawJSONKeyTableSize - 1)
	}
}
