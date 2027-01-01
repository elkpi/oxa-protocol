package messages

var rawJSONInternedKeys = map[string]string{
	"a":                           "a",
	"arbitrary":                   "arbitrary",
	"b":                           "b",
	"block":                       "block",
	"budget":                      "budget",
	"budget_tokens":               "budget_tokens",
	"cache_control":               "cache_control",
	"cache_creation_input_tokens": "cache_creation_input_tokens",
	"cache_read_input_tokens":     "cache_read_input_tokens",
	"caller":                      "caller",
	"category":                    "category",
	"change":                      "change",
	"citation":                    "citation",
	"citations":                   "citations",
	"cited_text":                  "cited_text",
	"city":                        "city",
	"clear_at":                    "clear_at",
	"clear_at_least":              "clear_at_least",
	"clear_tool_inputs":           "clear_tool_inputs",
	"config":                      "config",
	"content":                     "content",
	"content_block":               "content_block",
	"content_index":               "content_index",
	"content_text":                "content_text",
	"context":                     "context",
	"context_management":          "context_management",
	"conversion":                  "conversion",
	"data":                        "data",
	"date":                        "date",
	"days":                        "days",
	"defer_loading":               "defer_loading",
	"definition":                  "definition",
	"definition_extra":            "definition_extra",
	"delta":                       "delta",
	"description":                 "description",
	"detail":                      "detail",
	"disable_parallel":            "disable_parallel",
	"disable_parallel_tool_use":   "disable_parallel_tool_use",
	"display":                     "display",
	"doc_url":                     "doc_url",
	"document_index":              "document_index",
	"document_title":              "document_title",
	"eager_input_streaming":       "eager_input_streaming",
	"edits":                       "edits",
	"effort":                      "effort",
	"enabled":                     "enabled",
	"encrypted_content":           "encrypted_content",
	"encrypted_index":             "encrypted_index",
	"end_block_index":             "end_block_index",
	"end_char_index":              "end_char_index",
	"end_page_number":             "end_page_number",
	"error_code":                  "error_code",
	"escaped":                     "escaped",
	"events":                      "events",
	"exclude_tools":               "exclude_tools",
	"expected_ir":                 "expected_ir",
	"expected_losses":             "expected_losses",
	"expected_output":             "expected_output",
	"explanation":                 "explanation",
	"extra":                       "extra",
	"field":                       "field",
	"file_id":                     "file_id",
	"foo":                         "foo",
	"format":                      "format",
	"future":                      "future",
	"future_block":                "future_block",
	"future_def":                  "future_def",
	"future_keyword":              "future_keyword",
	"future_ref":                  "future_ref",
	"future_wrapper":              "future_wrapper",
	"hour":                        "hour",
	"id":                          "id",
	"include_usage":               "include_usage",
	"incomplete_content":          "incomplete_content",
	"index":                       "index",
	"input":                       "input",
	"input_schema":                "input_schema",
	"input_tokens":                "input_tokens",
	"is_error":                    "is_error",
	"status":                      "status",
	"k":                           "k",
	"keep":                        "keep",
	"kind":                        "kind",
	"location":                    "location",
	"max_tokens":                  "max_tokens",
	"max_uses":                    "max_uses",
	"media_type":                  "media_type",
	"message":                     "message",
	"message_index":               "message_index",
	"messages":                    "messages",
	"metadata":                    "metadata",
	"minimum":                     "minimum",
	"mode":                        "mode",
	"model":                       "model",
	"name":                        "name",
	"native":                      "native",
	"omission":                    "omission",
	"op":                          "op",
	"opaque":                      "opaque",
	"origin":                      "origin",
	"output":                      "output",
	"output_config":               "output_config",
	"output_tokens":               "output_tokens",
	"page_age":                    "page_age",
	"params":                      "params",
	"partial_json":                "partial_json",
	"parts":                       "parts",
	"party_size":                  "party_size",
	"path":                        "path",
	"pause_after_compaction":      "pause_after_compaction",
	"projection":                  "projection",
	"properties":                  "properties",
	"protocol":                    "protocol",
	"provenance":                  "provenance",
	"provider":                    "provider",
	"query":                       "query",
	"reason":                      "reason",
	"reasoning_effort":            "reasoning_effort",
	"ref":                         "ref",
	"reference_type":              "reference_type",
	"refusal":                     "refusal",
	"required":                    "required",
	"response_format":             "response_format",
	"resumption":                  "resumption",
	"retrieved":                   "retrieved",
	"role":                        "role",
	"schema":                      "schema",
	"search_result_index":         "search_result_index",
	"server_name":                 "server_name",
	"signature":                   "signature",
	"source":                      "source",
	"specVersion":                 "specVersion",
	"spec_version":                "spec_version",
	"start_block_index":           "start_block_index",
	"start_char_index":            "start_char_index",
	"start_page_number":           "start_page_number",
	"stop_details":                "stop_details",
	"stop_reason":                 "stop_reason",
	"stop_sequence":               "stop_sequence",
	"stop_sequences":              "stop_sequences",
	"stream":                      "stream",
	"strict":                      "strict",
	"system":                      "system",
	"tags":                        "tags",
	"target":                      "target",
	"temperature":                 "temperature",
	"text":                        "text",
	"thinking":                    "thinking",
	"title":                       "title",
	"token":                       "token",
	"tool":                        "tool",
	"tool_change_groups":          "tool_change_groups",
	"tool_changes":                "tool_changes",
	"tool_choice":                 "tool_choice",
	"tool_extra":                  "tool_extra",
	"tool_name":                   "tool_name",
	"tool_type":                   "tool_type",
	"tool_use_id":                 "tool_use_id",
	"tools":                       "tools",
	"top_k":                       "top_k",
	"top_p":                       "top_p",
	"trigger":                     "trigger",
	"ttl":                         "ttl",
	"type":                        "type",
	"tz":                          "tz",
	"unknown":                     "unknown",
	"unknown_extension":           "unknown_extension",
	"url":                         "url",
	"usage":                       "usage",
	"user_id":                     "user_id",
	"value":                       "value",
	"vendor_config":               "vendor_config",
	"weight":                      "weight",
	"x":                           "x",
	"z":                           "z",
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
