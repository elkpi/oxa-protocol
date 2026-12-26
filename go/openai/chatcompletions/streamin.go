package chatcompletions

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/modelmap"
)

// streamToolCall is decoder-private aggregation state for a single native
// tool_calls[index]. Native indexes validate the CC stream only; IR indexes
// are allocated independently when retained calls are replayed at Flush.
// freshLoss records a loss that became visible since the last Losses or
// LossesSince call, with its position in the cumulative loss order.
type freshLoss struct {
	index int
	loss  ir.Loss
}

type streamToolCall struct {
	index      int
	id         string
	name       string
	fragments  []string
	skipped    bool
	isCustom   bool
	bound      bool
	signature  string
	extensions []toolExtensionOccurrence
	dirty      bool
}

// bindVariant returns the loss detail for an unsupported type, if any.
func (call *streamToolCall) bindVariant(kind *string, custom, function bool) (string, error) {
	if call.skipped {
		return "", nil
	}
	if kind == nil {
		if !call.bound {
			call.isCustom = custom
			call.bound = custom || function
		}
		return "", nil
	}
	switch *kind {
	case ToolTypeFunction, ir.ToolTypeCustom:
		isCustom := *kind == ir.ToolTypeCustom
		if call.bound && call.isCustom != isCustom {
			return "", fmt.Errorf("chatcompletions: tool_calls[%d] has conflicting tool types", call.index)
		}
		call.isCustom = isCustom
		call.bound = true
		return "", nil
	case invalidStreamToolType:
		call.skipped = true
		return "Chat Completions streamed tool type must be a string", nil
	default:
		call.skipped = true
		return fmt.Sprintf("Chat Completions streamed tool type %q has no IR equivalent", *kind), nil
	}
}

// StreamDecoder incrementally converts a Chat Completions chunk stream into IR
// events (face -> IR), enforcing the INV-5 grammar. Chunks are pushed with
// Feed; the terminal events are emitted by Flush because the wire may deliver
// a usage-only chunk after the finish_reason chunk. Function tool calls buffer
// until Flush so their complete opaque input can be present in ToolUseBlock.
type StreamDecoder struct {
	signatures       *ir.SignatureCollector
	models           modelmap.Table
	losses           []ir.Loss
	started          bool
	role             string
	thinkingOpen     bool
	thinkingIndex    int
	textOpen         bool
	textIndex        int
	nextIRIndex      int
	id               string
	model            string
	finishSeen       bool
	stop             ir.StopReason
	usage            *ir.Usage
	flushed          bool
	toolCalls        []*streamToolCall
	stagedExtensions map[string]*streamToolCall
	resolutionQueue  []*streamToolCall
	hidden           []bool
	visible          []ir.Loss
	visibleValid     bool
	fresh            []freshLoss
	freshSeen        map[int]bool
	droppedCallPaths []string
	snapshotRecords  []chatRecordSnapshot
}

// SignatureBindings returns a snapshot of bindings for closed IR blocks.
func (d *StreamDecoder) SignatureBindings() []ir.SignatureBinding {
	return d.signatures.Bindings()
}

// NewStreamDecoder returns a chunk-stream decoder. The variadic Options match
// the package conversion functions (WithModelMap applies to
// MessageStart.Model).
func NewStreamDecoder(opts ...Option) *StreamDecoder {
	o := newOptions(opts...)
	return &StreamDecoder{signatures: o.signatures.Collector(""), models: o.models}
}

// chatRecordSnapshot restores one buffered tool record in place, so the
// pointer identity the staged-extension maps rely on survives a rollback.
type chatRecordSnapshot struct {
	record       *streamToolCall
	id, name     string
	fragmentsLen int
	skipped      bool
	isCustom     bool
	bound        bool
	signature    string
	// extensions keeps the original slice: a failed chunk never calls
	// finishToolExtensions, so this is the exact prefix to restore.
	extensions []toolExtensionOccurrence
	dirty      bool
}

// chatSnapshot holds the mutable decoder state one chunk may change
// (spec/20 §2.6: a failed feed commits nothing).
type chatSnapshot struct {
	lossesLen        int
	started          bool
	role             string
	thinkingOpen     bool
	thinkingIndex    int
	textOpen         bool
	textIndex        int
	nextIRIndex      int
	id, model        string
	finishSeen       bool
	stop             ir.StopReason
	usage            *ir.Usage
	toolCallsLen     int
	records          []chatRecordSnapshot
	stagedExtensions map[string]*streamToolCall
	resolutionQueue  []*streamToolCall
	hidden           []bool
	droppedCallPaths []string
}

func (d *StreamDecoder) snapshot(chunk *Chunk) chatSnapshot {
	// Only records the chunk's tool_calls reference can change before a
	// rollback: recordToolCalls touches exactly those entries and appends new
	// ones past the old length, which restore drops. Copying every recorded
	// call on every chunk made a long stream quadratic.
	records := d.snapshotRecords[:0]
	if chunk != nil && len(chunk.Choices) > 0 {
		for _, call := range chunk.Choices[0].Delta.ToolCalls {
			if call.Index < 0 || call.Index >= len(d.toolCalls) {
				continue
			}
			record := d.toolCalls[call.Index]
			duplicate := false
			for _, previous := range records {
				if previous.record == record {
					duplicate = true
					break
				}
			}
			if duplicate {
				continue
			}
			records = append(records, chatRecordSnapshot{
				record:       record,
				id:           record.id,
				name:         record.name,
				fragmentsLen: len(record.fragments),
				skipped:      record.skipped,
				isCustom:     record.isCustom,
				bound:        record.bound,
				signature:    record.signature,
				extensions:   record.extensions,
				dirty:        record.dirty,
			})
		}
	}
	if len(records) < len(d.snapshotRecords) {
		clear(d.snapshotRecords[len(records):])
	}
	d.snapshotRecords = records
	var staged map[string]*streamToolCall
	if len(d.stagedExtensions) > 0 {
		staged = make(map[string]*streamToolCall, len(d.stagedExtensions))
		for key, value := range d.stagedExtensions {
			staged[key] = value
		}
	}
	var queue []*streamToolCall
	if len(d.resolutionQueue) > 0 {
		queue = make([]*streamToolCall, len(d.resolutionQueue))
		copy(queue, d.resolutionQueue)
	}
	var hidden []bool
	if len(d.hidden) > 0 {
		hidden = make([]bool, len(d.hidden))
		copy(hidden, d.hidden)
	}
	var paths []string
	if len(d.droppedCallPaths) > 0 {
		paths = make([]string, len(d.droppedCallPaths))
		copy(paths, d.droppedCallPaths)
	}
	return chatSnapshot{
		lossesLen: len(d.losses), started: d.started, role: d.role,
		thinkingOpen: d.thinkingOpen, thinkingIndex: d.thinkingIndex,
		textOpen: d.textOpen, textIndex: d.textIndex, nextIRIndex: d.nextIRIndex,
		id: d.id, model: d.model, finishSeen: d.finishSeen, stop: d.stop,
		usage: d.usage, toolCallsLen: len(d.toolCalls), records: records, stagedExtensions: staged,
		resolutionQueue: queue, hidden: hidden, droppedCallPaths: paths,
	}
}

func (d *StreamDecoder) restore(s chatSnapshot) {
	for _, snap := range s.records {
		record := snap.record
		record.id, record.name = snap.id, snap.name
		clear(record.fragments[snap.fragmentsLen:])
		record.fragments = record.fragments[:snap.fragmentsLen]
		record.skipped, record.isCustom, record.bound = snap.skipped, snap.isCustom, snap.bound
		record.signature = snap.signature
		record.extensions = snap.extensions
		record.dirty = snap.dirty
	}
	clear(d.toolCalls[s.toolCallsLen:])
	d.toolCalls = d.toolCalls[:s.toolCallsLen]
	d.stagedExtensions = s.stagedExtensions
	d.resolutionQueue = s.resolutionQueue
	d.hidden = s.hidden
	d.droppedCallPaths = s.droppedCallPaths
	clear(d.losses[s.lossesLen:])
	d.losses = d.losses[:s.lossesLen]
	d.started, d.role = s.started, s.role
	d.thinkingOpen, d.thinkingIndex = s.thinkingOpen, s.thinkingIndex
	d.textOpen, d.textIndex = s.textOpen, s.textIndex
	d.nextIRIndex = s.nextIRIndex
	d.id, d.model = s.id, s.model
	d.finishSeen, d.stop, d.usage = s.finishSeen, s.stop, s.usage
	// The visible-loss cache predates the rollback; recompute on demand.
	d.visible, d.visibleValid = nil, false
}

// Feed pushes one wire chunk and returns any IR events it completes. Only
// choices[0] participates; additional choices are ignored (envelope). Text is
// emitted live, while function tool calls are retained until Flush so each
// ToolUseBlock carries its complete opaque input. A chunk whose processing
// fails commits nothing: buffered call records, terminal state, and losses
// roll back so the caller can correct and retry (spec/20 §2.6).
func (d *StreamDecoder) Feed(chunk *Chunk) ([]ir.Event, error) {
	before := len(d.losses)
	s := d.snapshot(chunk)
	events, err := d.feed(chunk)
	if err != nil {
		d.restore(s)
		return nil, err
	}
	d.finishToolExtensions(before)
	return events, nil
}

func (d *StreamDecoder) feed(chunk *Chunk) ([]ir.Event, error) {
	if chunk == nil {
		return nil, fmt.Errorf("chatcompletions: nil chunk")
	}
	if d.flushed {
		return nil, fmt.Errorf("chatcompletions: chunk fed after stream flush")
	}
	if chunk.Usage != nil {
		// Usually the trailing usage-only chunk (stream_options.include_usage),
		// sometimes merged into the finish chunk. Arriving before the
		// finish_reason chunk is wire-tolerated; the last value wins.
		usage := &ir.Usage{
			InputTokens:  chunk.Usage.PromptTokens,
			OutputTokens: chunk.Usage.CompletionTokens,
		}
		if chunk.Usage.PromptTokensDetails != nil {
			usage.InputTokensDetails = decodePromptTokensDetails(chunk.Usage.PromptTokensDetails)
		}
		if chunk.Usage.CompletionTokensDetails != nil {
			reasoningTokens := chunk.Usage.CompletionTokensDetails.ReasoningTokens
			usage.OutputTokensDetails = &ir.OutputTokensDetails{
				ReasoningTokens: &reasoningTokens,
			}
		}
		if err := ir.ValidateUsage(*usage); err != nil {
			return nil, fmt.Errorf("chatcompletions: %w", err)
		}
		d.usage = usage
	}
	if len(chunk.Choices) == 0 {
		return nil, nil
	}

	choice := chunk.Choices[0]
	// delta.role is envelope metadata: the opening chunk establishes the stream
	// role; a later identical role is redundant and tolerated, while any other
	// non-empty role after start is a genuine conflict. See spec/20 §3 (N-S-5).
	if !d.started {
		d.role = choice.Delta.Role
	} else if choice.Delta.Role != "" && choice.Delta.Role != d.role {
		if d.finishSeen {
			return nil, fmt.Errorf("chatcompletions: chunk stream restarted after finish_reason")
		}
		return nil, fmt.Errorf("chatcompletions: chunk stream already started")
	}

	var events []ir.Event
	if !d.started {
		d.started = true
		d.id = chunk.ID
		d.model = d.models.Map(chunk.Model)
		events = append(events, ir.MessageStart{ID: d.id, Model: d.model})
	}

	if err := d.recordToolCalls(choice.Delta.ToolCalls); err != nil {
		return nil, err
	}
	if choice.Delta.ReasoningContent != nil {
		if d.textOpen {
			events = append(events, ir.ContentBlockStop{Index: d.textIndex})
			d.textOpen = false
		}
		if !d.thinkingOpen {
			d.thinkingOpen = true
			d.thinkingIndex = d.nextIRIndex
			d.nextIRIndex++
			events = append(events, ir.ContentBlockStart{Index: d.thinkingIndex, Block: ir.ThinkingBlock{Thinking: ""}})
		}
		events = append(events, ir.ContentBlockDelta{Index: d.thinkingIndex, Delta: ir.ThinkingDelta{Text: *choice.Delta.ReasoningContent}})
	}
	if choice.Delta.Content != nil {
		if d.thinkingOpen {
			events = append(events, ir.ContentBlockStop{Index: d.thinkingIndex})
			d.thinkingOpen = false
		}
		if !d.textOpen {
			d.textOpen = true
			d.textIndex = d.nextIRIndex
			d.nextIRIndex++
			events = append(events, ir.ContentBlockStart{Index: d.textIndex, Block: ir.TextBlock{Text: ""}})
		}
		events = append(events, ir.ContentBlockDelta{Index: d.textIndex, Delta: ir.TextDelta{Text: *choice.Delta.Content}})
	}
	if choice.FinishReason != nil {
		if d.finishSeen {
			return nil, fmt.Errorf("chatcompletions: duplicate finish_reason")
		}
		stop, finishLoss, err := decodeFinishReason(*choice.FinishReason)
		if err != nil {
			return nil, err
		}
		if finishLoss != nil {
			d.losses = append(d.losses, *finishLoss)
		}
		d.stop = stop
		d.finishSeen = true
		// No MessageDelta yet: a usage-only chunk may follow. Retained tool
		// calls close at Flush, after the native terminal state is known.
	}
	return events, nil
}

func (d *StreamDecoder) recordToolCalls(calls []ToolCallDelta) error {
	for position, call := range calls {
		if call.Index < 0 || call.Index > len(d.toolCalls) {
			return fmt.Errorf("chatcompletions: tool_calls index %d is not the next consecutive native index", call.Index)
		}
		if call.Index == len(d.toolCalls) {
			d.toolCalls = append(d.toolCalls, &streamToolCall{index: call.Index})
		}
		record := d.toolCalls[call.Index]
		wasBound, wasSkipped := record.bound, record.skipped
		if call.ID != nil && *call.ID != "" {
			if record.id != "" && record.id != *call.ID {
				return fmt.Errorf("chatcompletions: tool_calls[%d] has conflicting IDs %q and %q", call.Index, record.id, *call.ID)
			}
			record.id = *call.ID
		}
		detail, err := record.bindVariant(call.Type, call.Custom != nil, call.Function != nil)
		if err != nil {
			return err
		}
		path := fmt.Sprintf("choices[0].delta.tool_calls[%d]", position)
		if detail != "" {
			d.losses = append(d.losses, loss(path, "type", ir.LossUnsupportedSemantic, detail))
		}
		if record.skipped != wasSkipped || (record.bound && !wasBound) {
			d.queueToolResolution(record)
		}
		if record.skipped {
			continue
		}
		if call.ExtraContent != nil {
			sig, invalid := decodeExtraContent(*call.ExtraContent)
			if invalid || record.isCustom {
				d.losses = append(d.losses, toolExtensionLoss(path))
			} else {
				if !record.bound {
					d.stageToolExtension(path, record)
				}
				if sig != "" {
					record.signature = sig
				}
			}
		}
		if record.isCustom {
			if call.Custom != nil {
				if call.Custom.Name != "" {
					record.name += call.Custom.Name
				}
				if call.Custom.Input != nil {
					record.fragments = append(record.fragments, *call.Custom.Input)
				}
			}
			continue
		}
		if call.Function == nil {
			continue
		}
		if call.Function.Name != nil {
			record.name += *call.Function.Name
		}
		if call.Function.Arguments != nil {
			record.fragments = append(record.fragments, *call.Function.Arguments)
		}
	}
	// A slot dropped later in the same chunk absorbs losses already recorded
	// for its earlier entries (spec/20 N-S-10).
	d.droppedCallPaths = d.droppedCallPaths[:0]
	for position, call := range calls {
		if d.toolCalls[call.Index].skipped {
			d.droppedCallPaths = append(d.droppedCallPaths,
				fmt.Sprintf("choices[0].delta.tool_calls[%d]", position))
		}
	}
	return nil
}

// Flush closes the stream and returns a stop event for any live text block,
// then complete retained tool blocks in native-index order, followed by the
// required terminal message events. A stream that never carried a finish_reason
// is a structural error, not a default.
func (d *StreamDecoder) Flush() ([]ir.Event, error) {
	if d.flushed {
		return nil, fmt.Errorf("chatcompletions: stream flushed twice")
	}
	if !d.finishSeen {
		return nil, fmt.Errorf("chatcompletions: stream ended without finish_reason")
	}
	d.flushed = true
	capacity := 2
	if d.thinkingOpen {
		capacity++
	}
	if d.textOpen {
		capacity++
	}
	for _, call := range d.toolCalls {
		if call.skipped {
			continue
		}
		capacity += 2 + len(call.fragments)
	}
	events := make([]ir.Event, 0, capacity)
	if d.thinkingOpen {
		events = append(events, ir.ContentBlockStop{Index: d.thinkingIndex})
		d.thinkingOpen = false
	}
	if d.textOpen {
		events = append(events, ir.ContentBlockStop{Index: d.textIndex})
		d.textOpen = false
	}
	for _, call := range d.toolCalls {
		if call.skipped {
			continue
		}
		if call.id == "" {
			return nil, fmt.Errorf("chatcompletions: tool_calls[%d] is missing final ID", call.index)
		}
		if call.name == "" {
			return nil, fmt.Errorf("chatcompletions: tool_calls[%d] is missing final function name", call.index)
		}
		input := appendJSONQuoted(nil, strings.Join(call.fragments, ""))
		index := d.nextIRIndex
		d.nextIRIndex++
		if call.isCustom {
			events = append(events, ir.ContentBlockStart{
				Index: index,
				Block: ir.CustomToolUseBlock{ID: call.id, Name: call.name, Input: json.RawMessage(input)},
			})
			for _, fragment := range call.fragments {
				partial := appendJSONQuoted(nil, fragment)
				events = append(events, ir.ContentBlockDelta{
					Index: index,
					Delta: ir.CustomToolInputDelta{Text: json.RawMessage(partial)},
				})
			}
			events = append(events, ir.ContentBlockStop{Index: index})
			continue
		}
		toolBlock := ir.ToolUseBlock{ID: call.id, Name: call.name, Input: input}
		if call.signature != "" {
			toolBlock.Signature = call.signature
		}
		events = append(events, ir.ContentBlockStart{
			Index: index,
			Block: toolBlock,
		})
		for _, fragment := range call.fragments {
			partial := appendJSONQuoted(nil, fragment)
			events = append(events, ir.ContentBlockDelta{
				Index: index,
				Delta: ir.InputJSONDelta{PartialJSON: partial},
			})
		}
		events = append(events, ir.ContentBlockStop{Index: index})
	}
	var usage ir.Usage
	if d.usage != nil {
		usage = *d.usage
	}
	// Chat Completions carries no stop sequence; the empty StopSequence is an
	// envelope default and records no loss.
	events = append(events,
		ir.MessageDelta{StopReason: d.stop, StopSequence: "", Usage: usage},
		ir.MessageDone{},
	)
	d.signatures.Observe(events)
	return events, nil
}

// Losses returns the losses accumulated across the stream so far, excluding
// entries absorbed by the unit-resolution rules (spec/20 N-S-10).
func (d *StreamDecoder) Losses() []ir.Loss {
	if !d.visibleValid {
		d.visible = make([]ir.Loss, 0, len(d.losses))
		for index, item := range d.losses {
			if !d.hidden[index] {
				d.visible = append(d.visible, item)
			}
		}
		d.visibleValid = true
	}
	d.fresh = d.fresh[:0]
	return d.visible
}

func (d *StreamDecoder) pushFresh(index int, item ir.Loss) {
	if d.freshSeen == nil {
		d.freshSeen = make(map[int]bool)
	}
	if d.freshSeen[index] {
		return
	}
	d.freshSeen[index] = true
	d.fresh = append(d.fresh, freshLoss{index, item})
}

// LossesSince returns the losses that became visible since the previous
// Losses or LossesSince call, in cumulative source order (spec/20 §2.1).
func (d *StreamDecoder) LossesSince() []ir.Loss {
	sort.SliceStable(d.fresh, func(i, j int) bool { return d.fresh[i].index < d.fresh[j].index })
	out := make([]ir.Loss, 0, len(d.fresh))
	for _, item := range d.fresh {
		out = append(out, item.loss)
	}
	d.fresh = d.fresh[:0]
	return out
}

// appendJSONQuoted appends value as a JSON string in the exact form
// json.Marshal produces. Printable ASCII with no character that json escapes
// is written directly; anything else goes through encoding/json.
func appendJSONQuoted(dst []byte, value string) []byte {
	for i := 0; i < len(value); i++ {
		b := value[i]
		if b < 0x20 || b >= 0x80 || b == '"' || b == '\\' || b == '<' || b == '>' || b == '&' {
			encoded, _ := json.Marshal(value)
			return append(dst, encoded...)
		}
	}
	if dst == nil {
		dst = make([]byte, 0, len(value)+2)
	}
	dst = append(dst, '"')
	dst = append(dst, value...)
	return append(dst, '"')
}
