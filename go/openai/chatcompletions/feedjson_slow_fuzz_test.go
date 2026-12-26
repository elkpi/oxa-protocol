package chatcompletions

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// slowFeedJSON is FeedJSON with every fast path removed: it always parses the
// raw tree, canonicalizes envelope members, scrubs tool-call types and
// decodes through encoding/json. It is the reference for what the fast paths
// must produce.
func slowFeedJSON(d *StreamDecoder, raw []byte) ([]ir.Event, error) {
	root, err := parseRawJSON(raw)
	if err != nil {
		return nil, fmt.Errorf("chatcompletions: chunk JSON: %w", err)
	}
	reduced := canonicalizeChoicesRaw(root, raw)
	cleaned := reduced
	if choices := rawNodeLastChildren(root, "choices"); len(choices) > 0 && len(streamToolCalls(choices[0])) > 0 {
		reducedRoot := root
		if len(reduced) != len(raw) || len(raw) == 0 || &reduced[0] != &raw[0] {
			reducedRoot, err = parseRawJSON(reduced)
			if err != nil {
				return nil, fmt.Errorf("chatcompletions: chunk JSON: %w", err)
			}
		}
		cleaned, err = d.scrubStreamTypes(reducedRoot, reduced)
		if err != nil {
			return nil, fmt.Errorf("chatcompletions: chunk JSON: %w", err)
		}
	}
	var chunk Chunk
	if err := json.Unmarshal(cleaned, &chunk); err != nil {
		return nil, fmt.Errorf("chatcompletions: chunk JSON: %w", err)
	}
	before := len(d.losses)
	s := d.snapshot(&chunk)
	events, err := d.feed(&chunk)
	if err != nil {
		d.restore(s)
		return nil, err
	}
	defer d.finishToolExtensions(before)
	dropped, overrides := d.streamToolAudit(d.losses[before:], &chunk)
	audited, locations := inspectRawJSON(root, schemaForRawType(reflect.TypeOf(Chunk{})), "", dropped, overrides, len(d.losses[before:]) > 0)
	ordered := orderRawLosses(d.losses[before:], audited, locations)
	d.losses = append(d.losses[:before], ordered...)
	return events, nil
}

func FuzzFeedJSONMatchesSlowPath(f *testing.F) {
	for _, seed := range []string{
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":"stop"}]}`,
		`{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_0","type":"function","function":{"name":"f","arguments":"{}"}}]},"finish_reason":null}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"type":"custom","custom":{"name":"c","input":"x"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"extra_content":{"google":{"thought_signature":"s","x":1}}}]},"finish_reason":"tool_calls"}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"id":"x","type":"function"}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"type":1,"function":{"name":"f"}}]}}]}`,
		`{"choices":[{"delta":{"content":"hi"},"extra":1}],"unknown":2}`,
		`{"choices":[{"delta":{"content":"hi"},"delta":{"role":"x"}}]}`,
		`{"choices":[{"delta":{"cont\u0065nt":"hi"},"finish_reason":"stop"}]}`,
		`{"choices":[{"Choices":1}],"Choices":[{"delta":{"content":"x"}}]}`,
		`{"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3},"choices":[]}`,
		`{"usage":{"prompt_tokens":-1},"choices":[]}`,
		`{"choices":[{"delta":{"reasoning_content":"think"},"finish_reason":"stop"}]}`,
		`{"created":1.5,"choices":[]}`,
		`{"created":9223372036854775808,"choices":[]}`,
		`{"choices":null}`, `null`, `[]`, `{}`, `{"choices":[]} trailing`,
		// 缺少 index：两条路径都应在 scrub 阶段拒绝。
		`{"choices":[{"delta":{"tool_calls":[{"id":"x","type":"function","function":{"name":"f"}}]},"finish_reason":"tool_calls"}]}`,
		// 转义键名解码成已知字段后仍按已知字段处理。
		`{"choices":[{"delta":{"tool_calls":[{"ind\u0065x":0,"id":"c","typ\u0065":"function","function":{"name":"f","arguments":"{}"}}]},"finish_reason":null}]}`,
		`{"id":"c","choices":[{"delta":{"cont\u0065nt":"x"}}],"x":1}`,
		// 延迟补发的元数据（后一个 chunk 补 id/type/name）由序列差分覆盖。
		`{"choices":[{"delta":{"tool_calls":[{"index":0}]},"finish_reason":null}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_0","type":"function","function":{"name":"f","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		fast := NewStreamDecoder()
		slow := NewStreamDecoder()
		fastEvents, fastErr := fast.FeedJSON(raw)
		slowEvents, slowErr := slowFeedJSON(slow, raw)
		if (fastErr == nil) != (slowErr == nil) || (fastErr != nil && fastErr.Error() != slowErr.Error()) {
			t.Fatalf("error mismatch for %q:\n fast: %v\n slow: %v", raw, fastErr, slowErr)
		}
		if !reflect.DeepEqual(fastEvents, slowEvents) {
			t.Fatalf("events mismatch for %q:\n fast: %#v\n slow: %#v", raw, fastEvents, slowEvents)
		}
		if !reflect.DeepEqual(fast.Losses(), slow.Losses()) {
			t.Fatalf("losses mismatch for %q:\n fast: %#v\n slow: %#v", raw, fast.Losses(), slow.Losses())
		}
		if fastErr == nil && len(fastEvents) == 0 && len(slowEvents) == 0 {
			// a single chunk may not flush; compare protected state indirectly via Flush failure
			_, fe := fast.Flush()
			_, se := slow.Flush()
			if (fe == nil) != (se == nil) || (fe != nil && fe.Error() != se.Error()) {
				t.Fatalf("Flush error mismatch for %q:\n fast: %v\n slow: %v", raw, fe, se)
			}
		}
	})
}

// FuzzFeedJSONSequenceMatchesSlowPath drives two chunks through both decoders
// so cross-chunk state (tool-call aggregation, conflicts, late metadata,
// deferred losses, rollback on a rejected chunk) must also agree.
func FuzzFeedJSONSequenceMatchesSlowPath(f *testing.F) {
	chunkA := []string{
		`{"choices":[{"delta":{"role":"assistant"},"finish_reason":null}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_0","type":"function","function":{"name":"f","arguments":"{\"a\":"}}]},"finish_reason":null}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_0","type":"function","function":{"name":"f","arguments":"1}"}}]},"finish_reason":null}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_0","type":"function","function":{"name":"f","arguments":""},"extra_content":{"google":{"thought_signature":"sig","x":1}}}]},"finish_reason":null}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"type":"custom","custom":{"name":"c","input":"x"}}]},"finish_reason":null}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_1","type":"function","function":{"name":"g"}}]},"finish_reason":null}]}`,
		`{"choices":[{"delta":{"content":"hi"},"finish_reason":"stop"}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"type":"bogus"}]},"finish_reason":"tool_calls"}]}`,
		`{"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3},"choices":[]}`,
	}
	chunkB := append([]string{`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"f","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`}, chunkA...)
	chunkB = append(chunkB,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_0","function":{"arguments":"{}"}}]},"finish_reason":null}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"type":"function","function":{"name":"f","arguments":"x"}}]},"finish_reason":"tool_calls"}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_1","function":{"name":"g","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`,
		// 延迟补发：首个 chunk 只给 index，之后补 id/type/name。
		`{"choices":[{"delta":{"tool_calls":[{"index":0}]},"finish_reason":null}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_0","type":"function","function":{"name":"f","arguments":"x"}}]},"finish_reason":null}]}`,
		// 冲突与越界 index 迫使上一 chunk 回滚后重试。
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"type":"custom"}]},"finish_reason":null}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":3,"id":"call_3"}]},"finish_reason":null}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"new_id"}]},"finish_reason":null}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"extra_content":{"google":{"thought_signature":"s"}}}]},"finish_reason":null}]}`,
	)
	for _, a := range chunkA {
		for _, b := range chunkB {
			f.Add([]byte(a), []byte(b))
		}
	}
	f.Fuzz(func(t *testing.T, first, second []byte) {
		fast := NewStreamDecoder()
		slow := NewStreamDecoder()
		for _, raw := range [][]byte{first, second} {
			fe, ferr := fast.FeedJSON(raw)
			se, serr := slowFeedJSON(slow, raw)
			if (ferr == nil) != (serr == nil) || (ferr != nil && ferr.Error() != serr.Error()) {
				t.Fatalf("error mismatch for %q:\n fast: %v\n slow: %v", raw, ferr, serr)
			}
			if !reflect.DeepEqual(fe, se) {
				t.Fatalf("events mismatch for %q:\n fast: %#v\n slow: %#v", raw, fe, se)
			}
			if !reflect.DeepEqual(fast.Losses(), slow.Losses()) {
				t.Fatalf("losses mismatch after %q:\n fast: %#v\n slow: %#v", raw, fast.Losses(), slow.Losses())
			}
		}
		fe, ferr := fast.Flush()
		se, serr := slow.Flush()
		if (ferr == nil) != (serr == nil) || (ferr != nil && ferr.Error() != serr.Error()) {
			t.Fatalf("Flush error mismatch:\n fast: %v\n slow: %v", ferr, serr)
		}
		if !reflect.DeepEqual(fe, se) {
			t.Fatalf("Flush events mismatch:\n fast: %#v\n slow: %#v", fe, se)
		}
	})
}
