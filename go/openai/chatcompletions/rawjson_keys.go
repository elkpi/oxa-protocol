package chatcompletions

var rawJSONInternedKeys = map[string]string{
	"CUSTOM":                         "CUSTOM",
	"Choices":                        "Choices",
	"Delta":                          "Delta",
	"Extra_Content":                  "Extra_Content",
	"ID":                             "ID",
	"Usage":                          "Usage",
	"accepted_prediction_tokens":     "accepted_prediction_tokens",
	"additionalProperties":           "additionalProperties",
	"age":                            "age",
	"annotations":                    "annotations",
	"arguments":                      "arguments",
	"audio_tokens":                   "audio_tokens",
	"block":                          "block",
	"bytes":                          "bytes",
	"cache_write_tokens":             "cache_write_tokens",
	"cached_tokens":                  "cached_tokens",
	"choices":                        "choices",
	"choices[0].logprobs":            "choices[0].logprobs",
	"city":                           "city",
	"completion_tokens":              "completion_tokens",
	"completion_tokens_details":      "completion_tokens_details",
	"content":                        "content",
	"conversion":                     "conversion",
	"created":                        "created",
	"custom":                         "custom",
	"data":                           "data",
	"date":                           "date",
	"delta":                          "delta",
	"description":                    "description",
	"detail":                         "detail",
	"disable_parallel":               "disable_parallel",
	"doc_url":                        "doc_url",
	"end_index":                      "end_index",
	"events":                         "events",
	"expected_ir":                    "expected_ir",
	"expected_losses":                "expected_losses",
	"expected_output":                "expected_output",
	"extra":                          "extra",
	"extra_content":                  "extra_content",
	"field":                          "field",
	"file":                           "file",
	"file_data":                      "file_data",
	"file_id":                        "file_id",
	"filename":                       "filename",
	"finish_reason":                  "finish_reason",
	"format":                         "format",
	"function":                       "function",
	"function_call":                  "function_call",
	"functions":                      "functions",
	"google":                         "google",
	"i":                              "i",
	"id":                             "id",
	"image_tokens":                   "image_tokens",
	"image_url":                      "image_url",
	"include_obfuscation":            "include_obfuscation",
	"include_usage":                  "include_usage",
	"index":                          "index",
	"input":                          "input",
	"input_audio":                    "input_audio",
	"input_schema":                   "input_schema",
	"input_tokens":                   "input_tokens",
	"input_tokens_details":           "input_tokens_details",
	"is_error":                       "is_error",
	"job":                            "job",
	"json_schema":                    "json_schema",
	"k":                              "k",
	"kind":                           "kind",
	"load_bearing":                   "load_bearing",
	"logprob":                        "logprob",
	"logprobs":                       "logprobs",
	"max_completion_tokens":          "max_completion_tokens",
	"max_tokens":                     "max_tokens",
	"media_type":                     "media_type",
	"message":                        "message",
	"messages":                       "messages",
	"messages[0].content[1].literal": "messages[0].content[1].literal",
	"metadata":                       "metadata",
	"minimum":                        "minimum",
	"mode":                           "mode",
	"model":                          "model",
	"name":                           "name",
	"native":                         "native",
	"nested":                         "nested",
	"object":                         "object",
	"omission":                       "omission",
	"other_field":                    "other_field",
	"other_vendor":                   "other_vendor",
	"output":                         "output",
	"output_tokens":                  "output_tokens",
	"output_tokens_details":          "output_tokens_details",
	"parallel_tool_calls":            "parallel_tool_calls",
	"parameters":                     "parameters",
	"params":                         "params",
	"partExtra":                      "partExtra",
	"partial_json":                   "partial_json",
	"party_size":                     "party_size",
	"path":                           "path",
	"prompt_cache_breakpoint":        "prompt_cache_breakpoint",
	"prompt_cache_key":               "prompt_cache_key",
	"prompt_cache_options":           "prompt_cache_options",
	"prompt_tokens":                  "prompt_tokens",
	"prompt_tokens_details":          "prompt_tokens_details",
	"properties":                     "properties",
	"protocol":                       "protocol",
	"provenance":                     "provenance",
	"provider":                       "provider",
	"q":                              "q",
	"reason":                         "reason",
	"reasoning_content":              "reasoning_content",
	"reasoning_effort":               "reasoning_effort",
	"reasoning_tokens":               "reasoning_tokens",
	"reference_type":                 "reference_type",
	"refusal":                        "refusal",
	"rejected_prediction_tokens":     "rejected_prediction_tokens",
	"required":                       "required",
	"response_format":                "response_format",
	"retrieved":                      "retrieved",
	"role":                           "role",
	"schema":                         "schema",
	"service_tier":                   "service_tier",
	"sig":                            "sig",
	"signature":                      "signature",
	"source":                         "source",
	"specVersion":                    "specVersion",
	"spec_version":                   "spec_version",
	"start_index":                    "start_index",
	"stop":                           "stop",
	"stop_reason":                    "stop_reason",
	"stop_sequences":                 "stop_sequences",
	"store":                          "store",
	"stream":                         "stream",
	"stream_options":                 "stream_options",
	"strict":                         "strict",
	"system":                         "system",
	"system_fingerprint":             "system_fingerprint",
	"tags":                           "tags",
	"target":                         "target",
	"temperature":                    "temperature",
	"text":                           "text",
	"text_tokens":                    "text_tokens",
	"thinking":                       "thinking",
	"thought_signature":              "thought_signature",
	"title":                          "title",
	"token":                          "token",
	"tool_call_id":                   "tool_call_id",
	"tool_calls":                     "tool_calls",
	"tool_choice":                    "tool_choice",
	"tool_type":                      "tool_type",
	"tool_use_id":                    "tool_use_id",
	"tools":                          "tools",
	"top_logprobs":                   "top_logprobs",
	"top_p":                          "top_p",
	"total_tokens":                   "total_tokens",
	"type":                           "type",
	"unknown":                        "unknown",
	"unknown_extension":              "unknown_extension",
	"url":                            "url",
	"url_citation":                   "url_citation",
	"usage":                          "usage",
	"user_id":                        "user_id",
	"value":                          "value",
	"vendor_extension":               "vendor_extension",
	"vendor_extra":                   "vendor_extra",
	"vendor_neighbor":                "vendor_neighbor",
	"vendor_note":                    "vendor_note",
	"vendor_retained":                "vendor_retained",
	"vendor_same_chunk":              "vendor_same_chunk",
	"vendor_skipped":                 "vendor_skipped",
	"vendor_supported":               "vendor_supported",
	"vendor_unsupported":             "vendor_unsupported",
	"verbosity":                      "verbosity",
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
