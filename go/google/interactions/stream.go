package interactions

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

// StreamDecoder converts parsed Interactions SSE payloads into IR events.
type StreamDecoder struct {
	id, model          string
	started, completed bool
	flushed            bool
	next               int
	nativeIndex        int
	open               string
	toolID, toolName   string
	args               []string
	pending            []ir.Event
	losses             []ir.Loss
}

// NewStreamDecoder returns a decoder for one Interactions event stream.
func NewStreamDecoder() *StreamDecoder { return &StreamDecoder{} }

// FeedJSON accepts one parsed SSE data object.
func (d *StreamDecoder) FeedJSON(raw []byte) ([]ir.Event, error) {
	if d.flushed {
		return nil, fmt.Errorf("interactions: event after Flush")
	}
	if d.completed {
		return nil, fmt.Errorf("interactions: event after completion")
	}
	var event map[string]json.RawMessage
	if err := json.Unmarshal(raw, &event); err != nil {
		return nil, fmt.Errorf("interactions: stream event: %w", err)
	}
	kind, _, err := jsonString(event["event_type"])
	if err != nil || kind == "" {
		kind, _, err = jsonString(event["type"])
		if err != nil || kind == "" {
			return nil, fmt.Errorf("interactions: stream event type is required")
		}
	}
	switch kind {
	case "interaction.created":
		return d.created(event["interaction"])
	case "interaction.status_update":
		return nil, nil
	case "step.start":
		return d.start(event)
	case "step.delta":
		return d.delta(event)
	case "step.stop":
		if err := d.checkNativeIndex(event); err != nil {
			return nil, err
		}
		return d.stop()
	case "interaction.completed":
		return d.complete(event["interaction"])
	default:
		d.losses = append(d.losses, ir.Loss{Path: "event_type", Field: "event_type", Reason: ir.LossUnsupportedSemantic, Detail: "Interactions stream event " + kind + " has no IR equivalent"})
		return nil, nil
	}
}

// Flush confirms the stream ended at interaction.completed.
func (d *StreamDecoder) Flush() ([]ir.Event, error) {
	if d.flushed {
		return nil, fmt.Errorf("interactions: Flush called twice")
	}
	d.flushed = true
	if !d.completed {
		return nil, fmt.Errorf("interactions: stream ended before interaction.completed")
	}
	return nil, nil
}

// Losses returns semantic losses recorded while decoding.
func (d *StreamDecoder) Losses() []ir.Loss { return d.losses }

func (d *StreamDecoder) created(raw json.RawMessage) ([]ir.Event, error) {
	var interaction struct {
		ID    string `json:"id"`
		Model string `json:"model"`
	}
	if err := json.Unmarshal(raw, &interaction); err != nil || interaction.ID == "" || interaction.Model == "" {
		return nil, fmt.Errorf("interactions: interaction.created requires id and model")
	}
	if d.started && (interaction.ID != d.id || interaction.Model != d.model) {
		return nil, fmt.Errorf("interactions: stream identity changed")
	}
	if d.started {
		return nil, nil
	}
	d.started = true
	d.id, d.model = interaction.ID, interaction.Model
	return []ir.Event{ir.MessageStart{ID: d.id, Model: d.model}}, nil
}

func (d *StreamDecoder) start(event map[string]json.RawMessage) ([]ir.Event, error) {
	if !d.started {
		return nil, fmt.Errorf("interactions: step before interaction.created")
	}
	if d.open != "" {
		return nil, fmt.Errorf("interactions: step.start before step.stop")
	}
	if err := json.Unmarshal(event["index"], &d.nativeIndex); err != nil || d.nativeIndex < 0 {
		return nil, fmt.Errorf("interactions: step.start requires a non-negative index")
	}
	var step struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(event["step"], &step); err != nil || step.Type == "" {
		return nil, fmt.Errorf("interactions: step.start requires a step type")
	}
	index := d.next
	switch step.Type {
	case "model_output":
		d.open = "text"
		return []ir.Event{ir.ContentBlockStart{Index: index, Block: ir.TextBlock{}}}, nil
	case "thought":
		d.open = "thinking"
		return []ir.Event{ir.ContentBlockStart{Index: index, Block: ir.ThinkingBlock{}}}, nil
	case "function_call":
		if step.ID == "" || step.Name == "" {
			return nil, fmt.Errorf("interactions: function_call step requires id and name")
		}
		d.open = "tool"
		d.toolID, d.toolName = step.ID, step.Name
		d.args = nil
		d.pending = nil
		return nil, nil
	default:
		if serverStep(step.Type) {
			d.losses = append(d.losses, ir.Loss{Path: "step", Field: "type", Reason: ir.LossUnsupportedSemantic, Detail: "Interactions server tool step has no IR equivalent"})
			d.open = "drop"
			return nil, nil
		}
		d.losses = append(d.losses, ir.Loss{Path: "step", Field: "type", Reason: ir.LossUnsupportedSemantic, Detail: "Interactions stream step " + step.Type + " has no IR equivalent"})
		d.open = "drop"
		return nil, nil
	}
}

func (d *StreamDecoder) delta(event map[string]json.RawMessage) ([]ir.Event, error) {
	if d.open == "" {
		return nil, fmt.Errorf("interactions: step.delta without an open step")
	}
	if err := d.checkNativeIndex(event); err != nil {
		return nil, err
	}
	if d.open == "drop" {
		return nil, nil
	}
	var delta struct {
		Type      string `json:"type"`
		Text      string `json:"text"`
		Arguments string `json:"arguments"`
		Signature string `json:"signature"`
		Content   struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(event["delta"], &delta); err != nil || delta.Type == "" {
		return nil, fmt.Errorf("interactions: step.delta requires a delta type")
	}
	index := d.next
	switch delta.Type {
	case "text":
		if d.open != "text" {
			return nil, fmt.Errorf("interactions: text delta outside model_output")
		}
		return []ir.Event{ir.ContentBlockDelta{Index: index, Delta: ir.TextDelta{Text: delta.Text}}}, nil
	case "thought_summary":
		if d.open != "thinking" {
			return nil, fmt.Errorf("interactions: thought summary outside thought")
		}
		return []ir.Event{ir.ContentBlockDelta{Index: index, Delta: ir.ThinkingDelta{Text: delta.Content.Text}}}, nil
	case "thought_signature":
		if d.open != "thinking" && d.open != "text" && d.open != "tool" {
			return nil, fmt.Errorf("interactions: signature has no open block")
		}
		event := ir.ContentBlockDelta{Index: index, Delta: ir.SignatureDelta{Signature: delta.Signature}}
		if d.open == "tool" {
			d.pending = append(d.pending, event)
			return nil, nil
		}
		return []ir.Event{event}, nil
	case "arguments_delta":
		if d.open != "tool" {
			return nil, fmt.Errorf("interactions: arguments delta outside function_call")
		}
		d.args = append(d.args, delta.Arguments)
		return nil, nil
	default:
		d.losses = append(d.losses, ir.Loss{Path: "delta.type", Field: "type", Reason: ir.LossUnsupportedSemantic, Detail: "Interactions stream delta " + delta.Type + " has no IR equivalent"})
		return nil, nil
	}
}

func (d *StreamDecoder) checkNativeIndex(event map[string]json.RawMessage) error {
	if d.open == "" {
		return fmt.Errorf("interactions: step event without an open step")
	}
	var index int
	if err := json.Unmarshal(event["index"], &index); err != nil || index != d.nativeIndex {
		return fmt.Errorf("interactions: step index does not match open step")
	}
	return nil
}

func (d *StreamDecoder) stop() ([]ir.Event, error) {
	if d.open == "" {
		return nil, fmt.Errorf("interactions: step.stop without an open step")
	}
	if d.open == "drop" {
		d.open = ""
		return nil, nil
	}
	var events []ir.Event
	if d.open == "tool" {
		frags := d.args
		if len(frags) == 0 {
			frags = []string{"{}"}
		}
		joined := strings.Join(frags, "")
		input, err := json.Marshal(joined)
		if err != nil {
			return nil, err
		}
		events = append(events, ir.ContentBlockStart{Index: d.next, Block: ir.ToolUseBlock{ID: d.toolID, Name: d.toolName, Input: input}})
		for _, frag := range frags {
			token, err := json.Marshal(frag)
			if err != nil {
				return nil, err
			}
			events = append(events, ir.ContentBlockDelta{Index: d.next, Delta: ir.InputJSONDelta{PartialJSON: token}})
		}
		events = append(events, d.pending...)
		d.pending = nil
	}
	events = append(events, ir.ContentBlockStop{Index: d.next})
	d.next++
	d.open = ""
	return events, nil
}

func (d *StreamDecoder) complete(raw json.RawMessage) ([]ir.Event, error) {
	if !d.started {
		return nil, fmt.Errorf("interactions: completion before interaction.created")
	}
	var events []ir.Event
	if d.open != "" {
		stopped, err := d.stop()
		if err != nil {
			return nil, err
		}
		events = append(events, stopped...)
	}
	var interaction struct {
		Status string                     `json:"status"`
		Usage  map[string]json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal(raw, &interaction); err != nil || interaction.Status == "" {
		return nil, fmt.Errorf("interactions: interaction.completed requires status")
	}
	usage, err := streamUsage(interaction.Usage, &d.losses)
	if err != nil {
		return nil, err
	}
	stop := ir.StopEndTurn
	switch interaction.Status {
	case "completed":
	case "requires_action":
		stop = ir.StopToolUse
	default:
		stop = ir.StopOther
		d.losses = append(d.losses, ir.Loss{Path: "status", Field: "status", Reason: ir.LossUnmappedValue, Detail: "unmapped interaction status " + interaction.Status})
	}
	d.completed = true
	events = append(events, ir.MessageDelta{StopReason: stop, Usage: usage}, ir.MessageDone{})
	return events, nil
}

func streamUsage(fields map[string]json.RawMessage, losses *[]ir.Loss) (ir.Usage, error) {
	var usage ir.Usage
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		raw := fields[key]
		switch key {
		case "total_input_tokens", "total_output_tokens":
			var value int64
			if !isJSONNumber(raw) || json.Unmarshal(raw, &value) != nil {
				return ir.Usage{}, fmt.Errorf("interactions: usage %s must be an integer", key)
			}
			if key == "total_input_tokens" {
				usage.InputTokens = value
			} else {
				usage.OutputTokens = value
			}
		case "total_thought_tokens":
			*losses = append(*losses, ir.Loss{Path: "usage.total_thought_tokens", Field: "total_thought_tokens", Reason: ir.LossUnmappedField, Detail: "Interactions total_thought_tokens has no confirmed IR equivalent"})
		default:
			*losses = append(*losses, ir.Loss{Path: "usage." + key, Field: key, Reason: ir.LossUnmappedField, Detail: "Interactions " + key + " has no IR equivalent"})
		}
	}
	return usage, nil
}

// StreamEncoder converts IR events into Interactions SSE payloads.
type StreamEncoder struct {
	id, model        string
	next             int
	open             string
	signature        string
	signatureSet     bool
	signaturePending string
	toolInput        string
	toolFragments    strings.Builder
	fragmentSeen     bool
	started          bool
	finished         bool
	done             bool
}

// NewStreamEncoder returns an encoder for one IR event stream.
func NewStreamEncoder() *StreamEncoder { return &StreamEncoder{} }

// Apply converts one IR event into zero or more parsed SSE payloads.
func (e *StreamEncoder) Apply(event ir.Event) ([]json.RawMessage, []ir.Loss, error) {
	_, isStart := event.(ir.MessageStart)
	_, isDone := event.(ir.MessageDone)
	if e.done || (e.finished && !isDone) {
		return nil, nil, fmt.Errorf("interactions: event after stream termination")
	}
	if !e.started && !isStart {
		return nil, nil, fmt.Errorf("interactions: stream must start with message_start")
	}
	switch event := event.(type) {
	case ir.MessageStart:
		if e.started {
			return nil, nil, fmt.Errorf("interactions: duplicate message_start")
		}
		e.started = true
		e.id, e.model = event.ID, event.Model
		return []json.RawMessage{mustJSON(map[string]any{"event_type": "interaction.created", "interaction": map[string]any{"id": e.id, "model": e.model, "status": "in_progress", "object": "interaction"}})}, nil, nil
	case ir.ContentBlockStart:
		if e.open != "" {
			return nil, nil, fmt.Errorf("interactions: content block started before the previous block stopped")
		}
		if event.Index != e.next {
			return nil, nil, fmt.Errorf("interactions: content block index %d, want %d", event.Index, e.next)
		}
		e.signatureSet = false
		switch block := event.Block.(type) {
		case ir.TextBlock:
			e.open, e.signature = "model_output", block.Signature
		case ir.ThinkingBlock:
			e.open, e.signature = "thought", block.Signature
		case ir.ToolUseBlock:
			var input string
			if err := json.Unmarshal(block.Input, &input); err != nil {
				return nil, nil, fmt.Errorf("interactions: invalid tool input string: %w", err)
			}
			e.toolInput, e.fragmentSeen = input, false
			e.toolFragments.Reset()
			e.open, e.signature = "function_call", block.Signature
			raw := mustJSON(map[string]any{"event_type": "step.start", "index": e.next, "step": map[string]any{"type": "function_call", "id": block.ID, "name": block.Name, "arguments": map[string]any{}}})
			return []json.RawMessage{raw}, nil, nil
		default:
			e.open = "drop"
			return nil, []ir.Loss{{Path: "block", Field: "type", Reason: ir.LossUnsupportedSemantic, Detail: "Interactions has no representation for this block"}}, nil
		}
		return []json.RawMessage{mustJSON(map[string]any{"event_type": "step.start", "index": e.next, "step": map[string]any{"type": e.open}})}, nil, nil
	case ir.ContentBlockDelta:
		if e.open == "" || event.Index != e.next {
			return nil, nil, fmt.Errorf("interactions: delta does not match open block")
		}
		if e.open == "drop" {
			return nil, nil, nil
		}
		if e.signatureSet {
			return nil, nil, fmt.Errorf("interactions: delta after signature")
		}
		switch delta := event.Delta.(type) {
		case ir.TextDelta:
			if e.open != "model_output" {
				return nil, nil, fmt.Errorf("interactions: text delta on %s block", e.open)
			}
			return []json.RawMessage{mustJSON(map[string]any{"event_type": "step.delta", "index": e.next, "delta": map[string]any{"type": "text", "text": delta.Text}})}, nil, nil
		case ir.ThinkingDelta:
			if e.open != "thought" {
				return nil, nil, fmt.Errorf("interactions: thinking delta on %s block", e.open)
			}
			return []json.RawMessage{mustJSON(map[string]any{"event_type": "step.delta", "index": e.next, "delta": map[string]any{"type": "thought_summary", "content": map[string]any{"type": "text", "text": delta.Text}}})}, nil, nil
		case ir.SignatureDelta:
			e.signature, e.signatureSet = "", true
			if e.open == "function_call" {
				e.signaturePending = delta.Signature
				return nil, nil, nil
			}
			return []json.RawMessage{mustJSON(map[string]any{"event_type": "step.delta", "index": e.next, "delta": map[string]any{"type": "thought_signature", "signature": delta.Signature}})}, nil, nil
		case ir.InputJSONDelta:
			if e.open != "function_call" {
				return nil, nil, fmt.Errorf("interactions: input delta on %s block", e.open)
			}
			var fragment string
			if err := json.Unmarshal(delta.PartialJSON, &fragment); err != nil {
				return nil, nil, fmt.Errorf("interactions: input delta must be a JSON string: %w", err)
			}
			e.fragmentSeen = true
			e.toolFragments.WriteString(fragment)
			return []json.RawMessage{mustJSON(map[string]any{"event_type": "step.delta", "index": e.next, "delta": map[string]any{"type": "arguments_delta", "arguments": delta.PartialJSON}})}, nil, nil
		default:
			return nil, []ir.Loss{{Path: "delta", Field: "type", Reason: ir.LossUnsupportedSemantic, Detail: "Interactions has no representation for this delta"}}, nil
		}
	case ir.ContentBlockStop:
		if e.open == "" || event.Index != e.next {
			return nil, nil, fmt.Errorf("interactions: stop does not match open block")
		}
		if e.open == "drop" {
			e.next++
			e.open, e.signature, e.signatureSet = "", "", false
			return nil, nil, nil
		}
		var events []json.RawMessage
		if e.open == "function_call" {
			if e.fragmentSeen && e.toolFragments.String() != e.toolInput {
				return nil, nil, fmt.Errorf("interactions: tool input does not match delta fragments")
			}
			if !e.fragmentSeen {
				events = append(events, mustJSON(map[string]any{"event_type": "step.delta", "index": e.next, "delta": map[string]any{"type": "arguments_delta", "arguments": e.toolInput}}))
			}
		}
		if e.signature != "" {
			events = append(events, mustJSON(map[string]any{"event_type": "step.delta", "index": e.next, "delta": map[string]any{"type": "thought_signature", "signature": e.signature}}))
		}
		if e.signaturePending != "" {
			events = append(events, mustJSON(map[string]any{"event_type": "step.delta", "index": e.next, "delta": map[string]any{"type": "thought_signature", "signature": e.signaturePending}}))
		}
		events = append(events, mustJSON(map[string]any{"event_type": "step.stop", "index": e.next}))
		e.next++
		e.open, e.signature, e.signatureSet, e.signaturePending = "", "", false, ""
		return events, nil, nil
	case ir.MessageDelta:
		if e.open != "" {
			return nil, nil, fmt.Errorf("interactions: message_delta with an open block")
		}
		if e.finished {
			return nil, nil, fmt.Errorf("interactions: duplicate message_delta")
		}
		status := "completed"
		if event.StopReason == ir.StopToolUse {
			status = "requires_action"
		} else if event.StopReason != ir.StopEndTurn {
			return nil, nil, fmt.Errorf("interactions: stop reason %s cannot be encoded", event.StopReason)
		}
		e.finished = true
		return []json.RawMessage{mustJSON(map[string]any{"event_type": "interaction.completed", "interaction": map[string]any{"id": e.id, "status": status, "usage": map[string]any{"total_input_tokens": event.Usage.InputTokens, "total_output_tokens": event.Usage.OutputTokens}}})}, nil, nil
	case ir.MessageDone:
		if !e.finished {
			return nil, nil, fmt.Errorf("interactions: message_done before message_delta")
		}
		e.done = true
		return nil, nil, nil
	default:
		return nil, nil, fmt.Errorf("interactions: unsupported IR stream event")
	}
}

func mustJSON(value any) json.RawMessage {
	raw, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return raw
}
