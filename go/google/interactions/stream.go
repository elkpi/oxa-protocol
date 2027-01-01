package interactions

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// StreamDecoder converts parsed Interactions SSE payloads into IR events.
type StreamDecoder struct {
	signatures         *ir.SignatureCollector
	o                  *options
	id, model          string
	started, completed bool
	flushed            bool
	next               int
	nativeIndex        int
	calls              int
	open               string
	toolID, toolName   string
	args               []string
	pending            []ir.Event
	signatureSeen      bool
	losses             []ir.Loss
}

// SignatureBindings returns a snapshot of bindings for closed IR blocks.
func (d *StreamDecoder) SignatureBindings() []ir.SignatureBinding {
	return d.signatures.Bindings()
}

// NewStreamDecoder returns a decoder for one Interactions event stream.
func NewStreamDecoder(opts ...Option) *StreamDecoder {
	o := newOptions(opts...)
	return &StreamDecoder{signatures: o.signatures.Collector(ir.SignatureOriginInteractions), o: o}
}

// FeedJSON accepts one parsed SSE data object.
func (d *StreamDecoder) FeedJSON(raw []byte) ([]ir.Event, error) {
	if err := ir.RejectDuplicateObjectKeys(raw); err != nil {
		return nil, err
	}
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
	kind := ""
	if value, present := event["event_type"]; present {
		parsed, _, err := jsonString(value)
		if err != nil || parsed == "" {
			return nil, fmt.Errorf("interactions: stream event event_type must be a non-empty string")
		}
		kind = parsed
	} else {
		parsed, _, err := jsonString(event["type"])
		if err != nil || parsed == "" {
			return nil, fmt.Errorf("interactions: stream event type is required")
		}
		kind = parsed
	}
	before := len(d.losses)
	wasDropped := d.open == "drop"
	events, err := d.feedEvent(kind, event)
	if err != nil {
		d.losses = d.losses[:before]
		return nil, err
	}
	audit := decoder{losses: d.losses}
	auditStreamEvent(&audit, event, kind, wasDropped, d.open == "drop")
	d.losses = audit.losses
	ir.OrderJSONLosses(raw, d.losses[before:])
	d.signatures.Observe(events)
	return events, nil
}

func (d *StreamDecoder) feedEvent(kind string, event map[string]json.RawMessage) ([]ir.Event, error) {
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
	return []ir.Event{ir.MessageStart{ID: d.id, Model: d.o.mapModel(d.model)}}, nil
}

func (d *StreamDecoder) start(event map[string]json.RawMessage) ([]ir.Event, error) {
	if !d.started {
		return nil, fmt.Errorf("interactions: step before interaction.created")
	}
	if d.open != "" {
		return nil, fmt.Errorf("interactions: step.start before step.stop")
	}
	var nativeIndex int
	if raw := event["index"]; !isJSONNumber(raw) || json.Unmarshal(raw, &nativeIndex) != nil || nativeIndex < 0 {
		return nil, fmt.Errorf("interactions: step.start requires a non-negative index")
	}
	var step map[string]json.RawMessage
	if err := json.Unmarshal(event["step"], &step); err != nil {
		return nil, fmt.Errorf("interactions: step.start requires a step object")
	}
	kind, present, err := jsonString(step["type"])
	if err != nil || !present || kind == "" {
		return nil, fmt.Errorf("interactions: step.start requires a step type")
	}
	d.nativeIndex = nativeIndex
	d.signatureSeen = false
	index := d.next
	switch kind {
	case "model_output":
		d.open = "text"
		return []ir.Event{ir.ContentBlockStart{Index: index, Block: ir.TextBlock{}}}, nil
	case "thought":
		d.open = "thinking"
		return []ir.Event{ir.ContentBlockStart{Index: index, Block: ir.ThinkingBlock{}}}, nil
	case "function_call":
		id, _, err := jsonString(step["id"])
		if err != nil {
			return nil, fmt.Errorf("interactions: function_call step requires id and name")
		}
		name, _, err := jsonString(step["name"])
		if err != nil {
			return nil, fmt.Errorf("interactions: function_call step requires id and name")
		}
		if id == "" || name == "" {
			return nil, fmt.Errorf("interactions: function_call step requires id and name")
		}
		d.open = "tool"
		d.toolID, d.toolName = id, name
		d.args = nil
		d.pending = nil
		return nil, nil
	default:
		if serverStep(kind) {
			d.losses = append(d.losses, ir.Loss{Path: "step", Field: "type", Reason: ir.LossUnsupportedSemantic, Detail: "Interactions server tool step has no IR equivalent"})
			d.open = "drop"
			return nil, nil
		}
		d.losses = append(d.losses, ir.Loss{Path: "step", Field: "type", Reason: ir.LossUnsupportedSemantic, Detail: "Interactions stream step " + kind + " has no IR equivalent"})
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
	var delta map[string]json.RawMessage
	if err := json.Unmarshal(event["delta"], &delta); err != nil {
		return nil, fmt.Errorf("interactions: step.delta requires a delta object")
	}
	kind, present, err := jsonString(delta["type"])
	if err != nil || !present || kind == "" {
		return nil, fmt.Errorf("interactions: step.delta requires a delta type")
	}
	index := d.next
	switch kind {
	case "text":
		if d.open != "text" {
			return nil, fmt.Errorf("interactions: text delta outside model_output")
		}
		if d.signatureSeen {
			return nil, fmt.Errorf("interactions: text delta after signature")
		}
		text, present, err := jsonString(delta["text"])
		if err != nil || !present {
			return nil, fmt.Errorf("interactions: text delta requires a text string")
		}
		return []ir.Event{ir.ContentBlockDelta{Index: index, Delta: ir.TextDelta{Text: text}}}, nil
	case "thought_summary":
		if d.open != "thinking" {
			return nil, fmt.Errorf("interactions: thought summary outside thought")
		}
		if d.signatureSeen {
			return nil, fmt.Errorf("interactions: thought summary after signature")
		}
		var content map[string]json.RawMessage
		if err := json.Unmarshal(delta["content"], &content); err != nil {
			return nil, fmt.Errorf("interactions: thought summary requires content.text")
		}
		text, present, err := jsonString(content["text"])
		if err != nil || !present {
			return nil, fmt.Errorf("interactions: thought summary requires content.text")
		}
		return []ir.Event{ir.ContentBlockDelta{Index: index, Delta: ir.ThinkingDelta{Text: text}}}, nil
	case "thought_signature":
		if d.open != "thinking" && d.open != "text" && d.open != "tool" {
			return nil, fmt.Errorf("interactions: signature has no open block")
		}
		signature, present, err := jsonString(delta["signature"])
		if err != nil || !present || signature == "" {
			return nil, fmt.Errorf("interactions: thought_signature requires a non-empty signature string")
		}
		if d.signatureSeen {
			return nil, fmt.Errorf("interactions: second signature on one block")
		}
		d.signatureSeen = true
		event := ir.ContentBlockDelta{Index: index, Delta: ir.SignatureDelta{Signature: signature}}
		if d.open == "tool" {
			d.pending = append(d.pending, event)
			return nil, nil
		}
		return []ir.Event{event}, nil
	case "arguments_delta":
		if d.open != "tool" {
			return nil, fmt.Errorf("interactions: arguments delta outside function_call")
		}
		if d.signatureSeen {
			return nil, fmt.Errorf("interactions: arguments delta after signature")
		}
		arguments, present, err := jsonString(delta["arguments"])
		if err != nil || !present {
			return nil, fmt.Errorf("interactions: arguments_delta requires an arguments string")
		}
		d.args = append(d.args, arguments)
		return nil, nil
	default:
		d.losses = append(d.losses, ir.Loss{Path: "delta.type", Field: "type", Reason: ir.LossUnsupportedSemantic, Detail: "Interactions stream delta " + kind + " has no IR equivalent"})
		return nil, nil
	}
}

func (d *StreamDecoder) checkNativeIndex(event map[string]json.RawMessage) error {
	if d.open == "" {
		return fmt.Errorf("interactions: step event without an open step")
	}
	var index int
	if raw := event["index"]; !isJSONNumber(raw) || json.Unmarshal(raw, &index) != nil || index != d.nativeIndex {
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
		d.calls++
	}
	events = append(events, ir.ContentBlockStop{Index: d.next})
	d.next++
	d.open = ""
	d.signatureSeen = false
	return events, nil
}

func (d *StreamDecoder) complete(raw json.RawMessage) ([]ir.Event, error) {
	if !d.started {
		return nil, fmt.Errorf("interactions: completion before interaction.created")
	}
	var interaction map[string]json.RawMessage
	if err := json.Unmarshal(raw, &interaction); err != nil {
		return nil, fmt.Errorf("interactions: interaction.completed must be an object")
	}
	status, present, err := jsonString(interaction["status"])
	if err != nil || !present || status == "" {
		return nil, fmt.Errorf("interactions: interaction.completed requires status")
	}
	if id, present, err := jsonString(interaction["id"]); err != nil {
		return nil, fmt.Errorf("interactions: interaction.completed id must be a string")
	} else if present && !isJSONNull(interaction["id"]) && d.id != "" && id != d.id {
		return nil, fmt.Errorf("interactions: interaction.completed id %q does not match the stream identity %q", id, d.id)
	}
	if model, present, err := jsonString(interaction["model"]); err != nil {
		return nil, fmt.Errorf("interactions: interaction.completed model must be a string")
	} else if present && !isJSONNull(interaction["model"]) && d.model != "" && model != d.model {
		return nil, fmt.Errorf("interactions: interaction.completed model %q does not match the stream identity %q", model, d.model)
	}
	// An open tool block would be counted as a retained call when it is stopped.
	retainedCalls := d.calls
	if d.open == "tool" {
		retainedCalls++
	}
	stop := ir.StopEndTurn
	switch status {
	case "completed":
		if retainedCalls > 0 {
			return nil, fmt.Errorf("interactions: completed stream contains a function call")
		}
	case "requires_action":
		if retainedCalls == 0 {
			return nil, fmt.Errorf("interactions: requires_action stream has no function call")
		}
		stop = ir.StopToolUse
	default:
		stop = ir.StopOther
		d.losses = append(d.losses, ir.Loss{Path: "interaction.status", Field: "status", Reason: ir.LossUnmappedValue, Detail: "unmapped interaction status " + status})
	}
	usage := ir.Usage{}
	if rawUsage, ok := interaction["usage"]; ok {
		usage, err = streamUsage(rawUsage, &d.losses)
		if err != nil {
			return nil, err
		}
	}
	if err := ir.ValidateUsage(usage); err != nil {
		return nil, err
	}
	var events []ir.Event
	if d.open != "" {
		stopped, err := d.stop()
		if err != nil {
			return nil, err
		}
		events = append(events, stopped...)
	}
	d.completed = true
	delta := ir.MessageDelta{StopReason: stop, Usage: usage}
	if d.o != nil && d.o.terminalFacts {
		delta.Terminal = decodeTerminalStatus(status)
	}
	events = append(events, delta, ir.MessageDone{})
	return events, nil
}

func streamUsage(raw json.RawMessage, losses *[]ir.Loss) (ir.Usage, error) {
	if !isJSONObject(raw) {
		return ir.Usage{}, fmt.Errorf("interactions: usage must be an object")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return ir.Usage{}, fmt.Errorf("interactions: usage must be an object")
	}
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
			*losses = append(*losses, ir.Loss{Path: "interaction.usage.total_thought_tokens", Field: "total_thought_tokens", Reason: ir.LossUnmappedField, Detail: "Interactions total_thought_tokens has no confirmed IR equivalent"})
		default:
			*losses = append(*losses, ir.Loss{Path: "interaction.usage." + key, Field: key, Reason: ir.LossUnmappedField, Detail: "Interactions " + key + " has no IR equivalent"})
		}
	}
	if err := ir.ValidateUsage(usage); err != nil {
		return ir.Usage{}, fmt.Errorf("interactions: %w", err)
	}
	return usage, nil
}

// StreamEncoder converts IR events into Interactions SSE payloads.
type StreamEncoder struct {
	o                *options
	id, model        string
	next             int // next IR block index
	wireNext         int // next emitted Interactions step index
	open             string
	blockKind        string
	signature        string
	signatureSet     bool
	signaturePending string
	citationLossed   bool
	toolInput        string
	customInput      string
	toolFragments    strings.Builder
	fragmentSeen     bool
	calls            int
	ordinal          int
	callBlocksSeen   bool
	started          bool
	finished         bool
	done             bool
}

// streamBlockKind names the IR block for delta/block validation.
func streamBlockKind(block ir.Block) string {
	switch block.(type) {
	case ir.TextBlock:
		return "text"
	case ir.ThinkingBlock:
		return "thinking"
	case ir.ToolUseBlock:
		return "tool"
	case ir.CustomToolUseBlock:
		return "custom"
	case ir.ApplyPatchToolUseBlock:
		return "apply_patch"
	case ir.ImageBlock:
		return "image"
	case ir.DocumentBlock:
		return "document"
	case ir.RedactedThinkingBlock:
		return "redacted"
	default:
		return "other"
	}
}

// deltaFitsBlock reports whether a delta is legal for the block kind under
// spec/01 §5.2. A delta on any other combination is a structural error.
func deltaFitsBlock(kind string, delta ir.Delta) bool {
	switch kind {
	case "text":
		switch delta.(type) {
		case ir.TextDelta, ir.CitationDelta, ir.SignatureDelta:
			return true
		}
	case "thinking":
		switch delta.(type) {
		case ir.ThinkingDelta, ir.SignatureDelta:
			return true
		}
	case "tool":
		switch delta.(type) {
		case ir.InputJSONDelta, ir.SignatureDelta:
			return true
		}
	case "custom":
		_, ok := delta.(ir.CustomToolInputDelta)
		return ok
	}
	return false
}

func citationLoss() ir.Loss {
	return ir.Loss{Path: "block", Field: "citations", Reason: ir.LossUnsupportedSemantic, Detail: "Interactions has no text citation representation"}
}

// completedEvent builds the single interaction.completed envelope shared by
// the ordinary and terminal-companion paths.
func (e *StreamEncoder) completedEvent(status string, usage ir.Usage) json.RawMessage {
	return mustJSON(map[string]any{
		"event_type": "interaction.completed",
		"interaction": map[string]any{
			"id": e.id, "status": status,
			"usage": map[string]any{"total_input_tokens": usage.InputTokens, "total_output_tokens": usage.OutputTokens},
		},
	})
}

// NewStreamEncoder returns an encoder for one IR event stream.
func NewStreamEncoder(opts ...Option) *StreamEncoder { return &StreamEncoder{o: newOptions(opts...)} }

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
	ordinal := e.ordinal
	e.ordinal++
	switch event := event.(type) {
	case ir.MessageStart:
		if e.started {
			return nil, nil, fmt.Errorf("interactions: duplicate message_start")
		}
		if event.ID == "" || event.Model == "" {
			return nil, nil, fmt.Errorf("interactions: message_start requires id and model")
		}
		e.started = true
		e.id, e.model = event.ID, event.Model
		return []json.RawMessage{mustJSON(map[string]any{"event_type": "interaction.created", "interaction": map[string]any{"id": e.id, "model": e.o.mapModel(e.model), "status": "in_progress", "object": "interaction"}})}, nil, nil
	case ir.ContentBlockStart:
		if e.open != "" {
			return nil, nil, fmt.Errorf("interactions: content block started before the previous block stopped")
		}
		if event.Index != e.next {
			return nil, nil, fmt.Errorf("interactions: content block index %d, want %d", event.Index, e.next)
		}
		if err := ir.ValidateBlockStandardFields(event.Block, fmt.Sprintf("events[%d].block", ordinal)); err != nil {
			return nil, nil, fmt.Errorf("interactions: %w", err)
		}
		e.signatureSet = false
		e.blockKind = streamBlockKind(event.Block)
		switch e.blockKind {
		case "tool", "custom", "apply_patch":
			e.callBlocksSeen = true
		}
		e.citationLossed = false
		var initial json.RawMessage
		var losses []ir.Loss
		switch block := event.Block.(type) {
		case ir.TextBlock:
			e.open, e.signature = "model_output", block.Signature
			losses = append(losses, ir.PhaseOmissions(fmt.Sprintf("events[%d].block.phase", ordinal), block.Phase)...)
			if len(block.Citations) > 0 {
				losses = append(losses, citationLoss())
				e.citationLossed = true
			}
			if block.Text != "" {
				initial = mustJSON(map[string]any{"event_type": "step.delta", "index": e.wireNext, "delta": map[string]any{"type": "text", "text": block.Text}})
			}
		case ir.ThinkingBlock:
			e.open, e.signature = "thought", block.Signature
			losses = append(losses, ir.ThinkingKindOmissions(fmt.Sprintf("events[%d].block.kind", ordinal), block.Kind)...)
			if block.Thinking != "" {
				initial = mustJSON(map[string]any{"event_type": "step.delta", "index": e.wireNext, "delta": map[string]any{"type": "thought_summary", "content": map[string]any{"type": "text", "text": block.Thinking}}})
			}
		case ir.ToolUseBlock:
			if block.ID == "" || block.Name == "" {
				return nil, nil, fmt.Errorf("interactions: tool block requires id and name")
			}
			var input string
			if err := json.Unmarshal(block.Input, &input); err != nil {
				return nil, nil, fmt.Errorf("interactions: invalid tool input string: %w", err)
			}
			trimmed := strings.TrimSpace(input)
			if trimmed == "" || trimmed[0] != '{' || !json.Valid([]byte(trimmed)) {
				return nil, nil, fmt.Errorf("interactions: tool input must be a JSON object")
			}
			e.toolInput, e.fragmentSeen = input, false
			e.toolFragments.Reset()
			e.open, e.signature = "function_call", block.Signature
			raw := mustJSON(map[string]any{"event_type": "step.start", "index": e.wireNext, "step": map[string]any{"type": "function_call", "id": block.ID, "name": block.Name, "arguments": map[string]any{}}})
			return []json.RawMessage{raw}, nil, nil
		case ir.CompactionItemBlock:
			if block.EncryptedContent == "" {
				return nil, nil, fmt.Errorf("interactions: compaction item encrypted_content is required")
			}
			e.open = "drop"
			return nil, []ir.Loss{{Path: fmt.Sprintf("events[%d].block", ordinal), Field: "type", Reason: ir.LossUnsupportedSemantic, Detail: ir.CompactionItemLossDetail}}, nil
		case ir.CustomToolUseBlock:
			input, present, err := jsonString(block.Input)
			if err != nil || !present {
				return nil, nil, fmt.Errorf("interactions: custom tool input must be a string")
			}
			e.customInput, e.fragmentSeen = input, false
			e.toolFragments.Reset()
			e.open = "drop"
			return nil, []ir.Loss{{Path: "block", Field: "type", Reason: ir.LossUnsupportedSemantic, Detail: "Interactions has no representation for this block"}}, nil
		default:
			e.open = "drop"
			return nil, []ir.Loss{{Path: "block", Field: "type", Reason: ir.LossUnsupportedSemantic, Detail: "Interactions has no representation for this block"}}, nil
		}
		start := mustJSON(map[string]any{"event_type": "step.start", "index": e.wireNext, "step": map[string]any{"type": e.open}})
		if initial != nil {
			return []json.RawMessage{start, initial}, losses, nil
		}
		return []json.RawMessage{start}, losses, nil
	case ir.ContentBlockDelta:
		if e.open == "" || event.Index != e.next {
			return nil, nil, fmt.Errorf("interactions: delta does not match open block")
		}
		if !deltaFitsBlock(e.blockKind, event.Delta) {
			return nil, nil, fmt.Errorf("interactions: delta type does not match the open block")
		}
		if e.open == "drop" {
			if e.blockKind == "custom" {
				fragment, ok := event.Delta.(ir.CustomToolInputDelta)
				if !ok {
					return nil, nil, fmt.Errorf("interactions: delta type does not match the open block")
				}
				text, present, err := jsonString(fragment.Text)
				if err != nil || !present {
					return nil, nil, fmt.Errorf("interactions: custom tool input fragment must be a string")
				}
				e.fragmentSeen = true
				e.toolFragments.WriteString(text)
			}
			return nil, nil, nil
		}
		if e.signatureSet {
			return nil, nil, fmt.Errorf("interactions: delta after signature")
		}
		switch delta := event.Delta.(type) {
		case ir.TextDelta:
			return []json.RawMessage{mustJSON(map[string]any{"event_type": "step.delta", "index": e.wireNext, "delta": map[string]any{"type": "text", "text": delta.Text}})}, nil, nil
		case ir.ThinkingDelta:
			return []json.RawMessage{mustJSON(map[string]any{"event_type": "step.delta", "index": e.wireNext, "delta": map[string]any{"type": "thought_summary", "content": map[string]any{"type": "text", "text": delta.Text}}})}, nil, nil
		case ir.SignatureDelta:
			if delta.Signature == "" {
				return nil, nil, fmt.Errorf("interactions: signature delta requires a non-empty signature")
			}
			e.signature, e.signatureSet = "", true
			if e.open == "function_call" {
				e.signaturePending = delta.Signature
				return nil, nil, nil
			}
			return []json.RawMessage{mustJSON(map[string]any{"event_type": "step.delta", "index": e.wireNext, "delta": map[string]any{"type": "thought_signature", "signature": delta.Signature}})}, nil, nil
		case ir.InputJSONDelta:
			var fragment string
			trimmed := bytes.TrimSpace(delta.PartialJSON)
			if len(trimmed) == 0 || trimmed[0] != '"' || json.Unmarshal(delta.PartialJSON, &fragment) != nil {
				return nil, nil, fmt.Errorf("interactions: input delta must be a JSON string")
			}
			e.fragmentSeen = true
			e.toolFragments.WriteString(fragment)
			return []json.RawMessage{mustJSON(map[string]any{"event_type": "step.delta", "index": e.wireNext, "delta": map[string]any{"type": "arguments_delta", "arguments": delta.PartialJSON}})}, nil, nil
		case ir.CitationDelta:
			if e.citationLossed {
				return nil, nil, nil
			}
			e.citationLossed = true
			return nil, []ir.Loss{citationLoss()}, nil
		default:
			return nil, nil, fmt.Errorf("interactions: unsupported delta for the open block")
		}
	case ir.ContentBlockStop:
		if e.open == "" || event.Index != e.next {
			return nil, nil, fmt.Errorf("interactions: stop does not match open block")
		}
		if e.open == "drop" {
			if e.blockKind == "custom" && e.fragmentSeen && e.toolFragments.String() != e.customInput {
				return nil, nil, fmt.Errorf("interactions: custom tool input does not match delta fragments")
			}
			e.next++
			e.open, e.blockKind, e.signature, e.signatureSet, e.citationLossed = "", "", "", false, false
			e.customInput, e.fragmentSeen = "", false
			e.toolFragments.Reset()
			return nil, nil, nil
		}
		var events []json.RawMessage
		if e.open == "function_call" {
			e.calls++
			if e.fragmentSeen && e.toolFragments.String() != e.toolInput {
				return nil, nil, fmt.Errorf("interactions: tool input does not match delta fragments")
			}
			if !e.fragmentSeen {
				events = append(events, mustJSON(map[string]any{"event_type": "step.delta", "index": e.wireNext, "delta": map[string]any{"type": "arguments_delta", "arguments": e.toolInput}}))
			}
		}
		if e.signature != "" {
			events = append(events, mustJSON(map[string]any{"event_type": "step.delta", "index": e.wireNext, "delta": map[string]any{"type": "thought_signature", "signature": e.signature}}))
		}
		if e.signaturePending != "" {
			events = append(events, mustJSON(map[string]any{"event_type": "step.delta", "index": e.wireNext, "delta": map[string]any{"type": "thought_signature", "signature": e.signaturePending}}))
		}
		events = append(events, mustJSON(map[string]any{"event_type": "step.stop", "index": e.wireNext}))
		e.next++
		e.wireNext++
		e.open, e.blockKind, e.signature, e.signatureSet, e.signaturePending, e.citationLossed = "", "", "", false, "", false
		return events, nil, nil
	case ir.MessageDelta:
		if e.open != "" {
			return nil, nil, fmt.Errorf("interactions: message_delta with an open block")
		}
		if e.finished {
			return nil, nil, fmt.Errorf("interactions: duplicate message_delta")
		}
		var resumptionLoss []ir.Loss
		if event.Resumption != nil {
			if err := ir.ValidateResumption(event.Resumption); err != nil {
				return nil, nil, fmt.Errorf("interactions: %w", err)
			}
			resumptionLoss = []ir.Loss{{
				Path: "stop_details.resumption", Field: "resumption",
				Reason: ir.LossUnsupportedSemantic, Detail: ir.ResumptionLossDetail,
			}}
		}
		status := "completed"
		if e.o != nil && e.o.terminalFacts && event.Terminal != nil {
			if err := ir.ValidateTerminal(event.Terminal, event.StopReason); err != nil {
				return nil, nil, err
			}
			switch event.Terminal.Category {
			case ir.TerminalFailed, ir.TerminalCancelled, ir.TerminalBudgetExceeded, ir.TerminalIncomplete:
				if event.Usage.InputTokens < 0 || event.Usage.OutputTokens < 0 {
					return nil, nil, fmt.Errorf("interactions: usage token counts must be non-negative")
				}
				status := string(event.Terminal.Category)
				if event.Terminal.Category == ir.TerminalBudgetExceeded {
					status = "incomplete"
				}
				e.finished = true
				losses := append([]ir.Loss{}, resumptionLoss...)
				losses = append(losses, usageLosses(event.Usage)...)
				return []json.RawMessage{e.completedEvent(status, event.Usage)}, losses, nil
			case ir.TerminalRefusal:
				e.finished = true
				losses := append([]ir.Loss{}, resumptionLoss...)
				losses = append(losses, ir.TerminalNotEncodableLoss(event.Terminal))
				return nil, losses, nil
			case ir.TerminalRequiresAction:
				if !e.callBlocksSeen {
					return nil, nil, fmt.Errorf("interactions: requires_action terminal has no call block")
				}
				if e.calls == 0 {
					e.finished = true
					losses := append([]ir.Loss{}, resumptionLoss...)
					losses = append(losses, ir.TerminalNotEncodableLoss(event.Terminal))
					return nil, losses, nil
				}
			}
		}
		switch event.StopReason {
		case ir.StopToolUse:
			if e.calls == 0 {
				return nil, nil, fmt.Errorf("interactions: tool_use stream has no function call")
			}
			status = "requires_action"
		case ir.StopEndTurn:
			if e.calls > 0 {
				return nil, nil, fmt.Errorf("interactions: end_turn stream contains a function call")
			}
		default:
			return nil, nil, fmt.Errorf("interactions: stop reason %s cannot be encoded", event.StopReason)
		}
		if err := ir.ValidateUsage(event.Usage); err != nil {
			return nil, nil, fmt.Errorf("interactions: %w", err)
		}
		e.finished = true
		losses := append([]ir.Loss{}, resumptionLoss...)
		losses = append(losses, usageLosses(event.Usage)...)
		return []json.RawMessage{e.completedEvent(status, event.Usage)}, losses, nil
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
