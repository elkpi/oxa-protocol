package responses

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/modelmap"
)

// streamFunctionCall retains a native function_call output item until its
// item-completion event makes its complete opaque argument text available.
type streamFunctionCall struct {
	itemID        string
	outputIndex   int
	callID        string
	name          string
	rawName       string
	fragments     []string
	argumentsDone bool
}

// StreamDecoder incrementally converts an OpenAI Responses event stream into
// IR events. Assistant message items emit output_text blocks as they arrive;
// function_call items retain opaque arguments until item completion. Unsupported
// items and parts are skipped as native lifecycle units so their follow-up events
// do not duplicate losses.
type StreamDecoder struct {
	models        modelmap.Table
	terminalFacts bool
	losses        []ir.Loss

	started    bool
	terminated bool
	flushed    bool

	nextOutputIndex            int
	nextBlockIndex             int
	itemOpen                   bool
	skippedItem                bool
	itemType                   string
	itemID                     string
	skippedCallID              string
	outputIndex                int
	nextContentIndex           int
	nextSummaryIndex           int
	reasoningPartsSeen         bool
	activeMember               string
	itemPhase                  string
	itemPhases                 map[int]messagePhaseState
	functionCall               *streamFunctionCall
	customCall                 *streamCustomCall
	applyPatchCall             *streamApplyPatchCall
	applyPatchResult           *streamApplyPatchResult
	completedCustomCalls       map[string]OutputItem
	completedApplyPatchCalls   map[string]OutputItem
	completedApplyPatchResults map[string]OutputItem
	toolUseSeen                bool
	refusalSeen                bool

	blockOpen   bool
	skippedPart bool
	// openSkippedMember is "content" or "summary" while a skipped part is
	// open, so only the matching done event can close it (spec/20 N-S-3).
	openSkippedMember string
	blockIndex        int
	contentIndex      int
	textDone          bool
	// skippedItems records output indexes of items whose whole semantic was
	// dropped. itemIdentities remembers every streamed item's native identity
	// so a terminal snapshot can be matched by id and type rather than by array
	// position. skippedParts records, per output index, the dropped parts with
	// the snapshot member that carries them and their native type. The raw
	// audit absorbs these source members on the item snapshot and the terminal
	// response snapshot (spec/20 N-S-3).
	itemIdentities map[int]outputIdentityKey
	skippedItems   map[int]bool
	skippedParts   map[int]map[skippedPartKey]skippedPartRecord
	// reasoningParts records each delivered recognized reasoning part's
	// accumulated text so done events and snapshots can be verified and
	// snapshot-only parts can be reported (spec/20 N-S-11).
	reasoningParts map[int]map[skippedPartKey]reasoningPartState
}

type outputIdentityKey struct {
	id   string
	kind string
}

type skippedPartKey struct {
	member string
	index  int
}

type skippedPartRecord struct {
	partType string
}

type reasoningPartState struct {
	partType string
	text     string
}

type pendingSkippedPart struct {
	outputIndex int
	key         skippedPartKey
	partType    string
}

type messagePhaseState struct {
	phase           string
	set             bool
	unknownReported bool
	lateReported    bool
}

// NewStreamDecoder returns a Responses event-stream decoder. The variadic
// Options match the package conversion functions; WithModelMap applies to the
// response model in response.created.
func NewStreamDecoder(opts ...Option) *StreamDecoder {
	o := newOptions(opts...)
	return &StreamDecoder{models: o.models, terminalFacts: o.terminalFacts}
}

// Feed pushes one Responses streaming event and returns any completed IR
// events. response.completed, response.incomplete, and response.failed are
// terminal events: each emits the final MessageDelta and MessageDone. Callers
// must still call Flush to confirm the completed wire stream.
func (d *StreamDecoder) Feed(ev *StreamEvent) ([]ir.Event, error) {
	if ev == nil {
		return nil, fmt.Errorf("responses: nil stream event")
	}
	if d.flushed {
		return nil, fmt.Errorf("responses: event fed after stream flush")
	}
	if d.terminated {
		return nil, fmt.Errorf("responses: event fed after terminal response")
	}

	if d.customCall != nil && (strings.HasPrefix(ev.Type, "response.content_part.") || strings.HasPrefix(ev.Type, "response.output_text.") || strings.HasPrefix(ev.Type, "response.reasoning_summary_") || strings.HasPrefix(ev.Type, EventTypeResponseReasoningTextPrefix)) {
		return nil, fmt.Errorf("responses: content event on custom tool item")
	}
	if (d.applyPatchCall != nil || d.applyPatchResult != nil) && (strings.HasPrefix(ev.Type, "response.content_part.") || strings.HasPrefix(ev.Type, "response.output_text.") || strings.HasPrefix(ev.Type, "response.reasoning_summary_") || strings.HasPrefix(ev.Type, EventTypeResponseReasoningTextPrefix) || strings.HasPrefix(ev.Type, "response.function_call_arguments.") || strings.HasPrefix(ev.Type, "response.custom_tool_call_input.")) {
		return nil, fmt.Errorf("responses: content or delta event on apply patch item")
	}
	switch ev.Type {
	case EventTypeResponseCustomToolInputDelta, EventTypeResponseCustomToolInputDone:
		return d.feedCustomInput(ev)
	case EventTypeResponseCreated:
		if d.started {
			return nil, fmt.Errorf("responses: duplicate response.created")
		}
		if ev.Response == nil {
			return nil, fmt.Errorf("responses: response.created without response")
		}
		d.started = true
		return []ir.Event{ir.MessageStart{
			ID: ev.Response.ID, Model: d.models.Map(ev.Response.Model),
		}}, nil
	case EventTypeResponseOutputItemAdded:
		if err := d.requireStarted(EventTypeResponseOutputItemAdded); err != nil {
			return nil, err
		}
		if d.itemOpen {
			return nil, fmt.Errorf("responses: response.output_item.added with an item still open")
		}
		if ev.OutputIndex != d.nextOutputIndex {
			return nil, fmt.Errorf("responses: output_item.added output_index %d, want %d", ev.OutputIndex, d.nextOutputIndex)
		}
		if ev.Item == nil {
			return nil, fmt.Errorf("responses: response.output_item.added without item")
		}
		d.nextOutputIndex++
		d.itemOpen = true
		d.itemType = ev.Item.Type
		d.outputIndex = ev.OutputIndex
		d.itemID = ev.Item.ID
		if d.itemIdentities == nil {
			d.itemIdentities = make(map[int]outputIdentityKey)
		}
		d.itemIdentities[ev.OutputIndex] = outputIdentityKey{id: ev.Item.ID, kind: ev.Item.Type}
		d.skippedCallID = ""
		d.nextContentIndex = 0
		d.nextSummaryIndex = 0
		d.reasoningPartsSeen = false
		d.activeMember = ""
		d.itemPhase = ""
		d.functionCall = nil
		d.applyPatchCall = nil
		d.applyPatchResult = nil
		switch {
		case ev.Item.Type == ItemTypeApplyPatchCall:
			if ev.Item.ID == "" || ev.Item.CallID == "" || ev.Item.Operation == nil || ev.Item.Status == "" {
				return nil, fmt.Errorf("responses: apply_patch_call item requires id, call_id, status and operation")
			}
			if _, exists := d.completedApplyPatchCalls[ev.Item.ID]; exists {
				return nil, fmt.Errorf("responses: duplicate apply_patch_call item id")
			}
			d.applyPatchCall = &streamApplyPatchCall{
				id: ev.Item.ID, callID: ev.Item.CallID, status: ev.Item.Status, operation: ev.Item.Operation,
			}
			return nil, nil
		case ev.Item.Type == ItemTypeApplyPatchCallOutput:
			if ev.Item.ID == "" || ev.Item.CallID == "" || ev.Item.Status == "" {
				return nil, fmt.Errorf("responses: apply_patch_call_output item requires id, call_id and status")
			}
			if _, exists := d.completedApplyPatchResults[ev.Item.ID]; exists {
				return nil, fmt.Errorf("responses: duplicate apply_patch_call_output item id")
			}
			outputStr, err := decodeApplyPatchResultOutput(ev.Item.Output, fmt.Sprintf("output[%d]", ev.OutputIndex))
			if err != nil {
				return nil, err
			}
			d.applyPatchResult = &streamApplyPatchResult{
				id: ev.Item.ID, callID: ev.Item.CallID, status: ev.Item.Status, output: outputStr,
			}
			return nil, nil
		case ev.Item.Type == ItemTypeCustomToolCall:
			if ev.Item.ID == "" || ev.Item.CallID == "" || ev.Item.Name == "" || ev.Item.Input == nil {
				return nil, fmt.Errorf("responses: custom item requires id, call_id, name and input")
			}
			if _, exists := d.completedCustomCalls[ev.Item.ID]; exists {
				return nil, fmt.Errorf("responses: duplicate custom item id")
			}
			d.customCall = &streamCustomCall{callID: ev.Item.CallID, name: ev.Item.Name, initial: *ev.Item.Input}
			return nil, nil
		case ev.Item.Type == ItemTypeMessage && ev.Item.Role == RoleAssistant:
			state := messagePhaseState{}
			if ev.Item.Phase != nil {
				phase, phaseLosses := decodeMessagePhase(ev.Item.Phase, fmt.Sprintf("output[%d]", ev.OutputIndex))
				d.losses = append(d.losses, phaseLosses...)
				d.itemPhase = phase
				state.phase = phase
				state.set = phase != ""
				state.unknownReported = len(phaseLosses) > 0
			}
			d.setPhaseState(ev.OutputIndex, state)
			return nil, nil
		case ev.Item.Type == ItemTypeReasoning:
			return nil, nil
		case ev.Item.Type == ItemTypeWebSearchCall:
			return nil, nil
		case ev.Item.Type == ItemTypeCompaction:
			return nil, nil
		case ev.Item.Type == ItemTypeFunctionCall:
			if ev.Item.ID == "" || ev.Item.CallID == "" || ev.Item.Name == "" {
				return nil, fmt.Errorf("responses: function_call item requires id, call_id, and name")
			}
			finalName := ev.Item.Name
			if ev.Item.Namespace != "" && !strings.HasPrefix(finalName, ev.Item.Namespace+".") {
				finalName = ev.Item.Namespace + "." + finalName
			}
			d.functionCall = &streamFunctionCall{
				itemID:      ev.Item.ID,
				outputIndex: ev.OutputIndex,
				callID:      ev.Item.CallID,
				name:        finalName,
				rawName:     ev.Item.Name,
				fragments:   []string{ev.Item.Arguments},
			}
			return nil, nil
		default:
			d.skippedItem = true
			if ev.Item.Type == ItemTypeFunctionCallOutput {
				d.skippedCallID = ev.Item.CallID
			}
			if d.skippedItems == nil {
				d.skippedItems = make(map[int]bool)
			}
			d.skippedItems[ev.OutputIndex] = true
			d.losses = append(d.losses, d.unsupportedItemLoss(ev.OutputIndex, ev.Item.Type))
			return nil, nil
		}
	case EventTypeResponseContentPartAdded:
		if err := d.requireActiveItem(ev, EventTypeResponseContentPartAdded); err != nil {
			return nil, err
		}
		if d.functionCall != nil {
			return nil, fmt.Errorf("responses: response.content_part.added on function_call item")
		}
		if d.blockOpen || d.skippedPart {
			return nil, fmt.Errorf("responses: response.content_part.added with a part still open")
		}
		if ev.ContentIndex != d.nextContentIndex {
			return nil, fmt.Errorf("responses: content_part.added content_index %d, want %d", ev.ContentIndex, d.nextContentIndex)
		}
		d.nextContentIndex++
		d.contentIndex = ev.ContentIndex
		d.activeMember = "content"
		if ev.Part == nil {
			return nil, fmt.Errorf("responses: response.content_part.added without part")
		}
		if d.skippedItem {
			d.skippedPart = true
			d.openSkippedMember = "content"
			if d.itemType == ItemTypeReasoning {
				d.reasoningPartsSeen = true
			}
			return nil, nil
		}
		if d.itemType == ItemTypeReasoning {
			d.reasoningPartsSeen = true
			if ev.Part.Type != PartTypeReasoningText {
				d.recordSkippedPart(ev.OutputIndex, ev.ContentIndex, "content", ev.Part.Type)
				d.losses = append(d.losses, ir.Loss{
					Path:   fmt.Sprintf("output[%d].content[%d]", ev.OutputIndex, ev.ContentIndex),
					Field:  "type",
					Reason: ir.LossUnsupportedSemantic,
					Detail: fmt.Sprintf("Responses reasoning content type %q is not decoded in the Responses stream profile", ev.Part.Type),
				})
				return nil, nil
			}
			d.blockOpen = true
			d.blockIndex = d.nextBlockIndex
			d.nextBlockIndex++
			d.textDone = false
			d.recordReasoningPart(ev.OutputIndex, ev.ContentIndex, "content", ev.Part.Type, ev.Part.Text)
			return []ir.Event{ir.ContentBlockStart{
				Index: d.blockIndex, Block: ir.ThinkingBlock{Thinking: ev.Part.Text, Kind: ir.ThinkingKindReasoningText},
			}}, nil
		}
		if ev.Part.Type != PartTypeOutputText {
			if d.terminalFacts && ev.Part.Type == "refusal" {
				d.refusalSeen = true
			}
			d.recordSkippedPart(ev.OutputIndex, ev.ContentIndex, "content", ev.Part.Type)
			d.losses = append(d.losses, ir.Loss{
				Path:   fmt.Sprintf("output[%d].content[%d]", ev.OutputIndex, ev.ContentIndex),
				Field:  "type",
				Reason: ir.LossUnsupportedSemantic,
				Detail: fmt.Sprintf("Responses streaming content type %q is not decoded in the Responses stream profile", ev.Part.Type),
			})
			return nil, nil
		}
		d.blockOpen = true
		d.blockIndex = d.nextBlockIndex
		d.nextBlockIndex++
		d.textDone = false
		return []ir.Event{ir.ContentBlockStart{
			Index: d.blockIndex, Block: ir.TextBlock{Text: ev.Part.Text, Phase: d.itemPhase},
		}}, nil
	case EventTypeResponseFunctionCallArgsDelta:
		if d.skippedItem {
			if err := d.requireActiveItem(ev, EventTypeResponseFunctionCallArgsDelta); err != nil {
				return nil, err
			}
			return nil, nil
		}
		if err := d.requireFunctionCall(ev, EventTypeResponseFunctionCallArgsDelta); err != nil {
			return nil, err
		}
		if d.functionCall.argumentsDone {
			return nil, fmt.Errorf("responses: response.function_call_arguments.delta after arguments.done")
		}
		d.functionCall.fragments = append(d.functionCall.fragments, ev.Delta)
		return nil, nil
	case EventTypeResponseFunctionCallArgsDone:
		if d.skippedItem {
			if err := d.requireActiveItem(ev, EventTypeResponseFunctionCallArgsDone); err != nil {
				return nil, err
			}
			return nil, nil
		}
		if err := d.requireFunctionCall(ev, EventTypeResponseFunctionCallArgsDone); err != nil {
			return nil, err
		}
		if d.functionCall.argumentsDone {
			return nil, fmt.Errorf("responses: duplicate response.function_call_arguments.done")
		}
		if ev.CallID != d.functionCall.callID || (ev.Name != d.functionCall.name && ev.Name != d.functionCall.rawName) || ev.Arguments != strings.Join(d.functionCall.fragments, "") {
			return nil, fmt.Errorf("responses: response.function_call_arguments.done does not match the active function call")
		}
		d.functionCall.argumentsDone = true
		return nil, nil
	case EventTypeResponseOutputTextDelta:
		if err := d.requireActiveItem(ev, EventTypeResponseOutputTextDelta); err != nil {
			return nil, err
		}
		if d.functionCall != nil {
			return nil, fmt.Errorf("responses: response.output_text.delta on function_call item")
		}
		if d.skippedItem || d.skippedPart {
			if d.openSkippedMember != "content" || ev.ContentIndex != d.contentIndex {
				return nil, fmt.Errorf("responses: output_text.delta content_index %d does not match the skipped part", ev.ContentIndex)
			}
			return nil, nil
		}
		if d.itemType == ItemTypeReasoning {
			return nil, fmt.Errorf("responses: response.output_text.delta on reasoning item")
		}
		if !d.blockOpen || d.activeMember != "content" || ev.ContentIndex != d.contentIndex {
			return nil, fmt.Errorf("responses: output_text.delta does not match the open content part")
		}
		if d.textDone {
			return nil, fmt.Errorf("responses: output_text.delta after output_text.done")
		}
		return []ir.Event{ir.ContentBlockDelta{
			Index: d.blockIndex, Delta: ir.TextDelta{Text: ev.Delta},
		}}, nil
	case EventTypeResponseOutputTextDone:
		if err := d.requireActiveItem(ev, EventTypeResponseOutputTextDone); err != nil {
			return nil, err
		}
		if d.functionCall != nil {
			return nil, fmt.Errorf("responses: response.output_text.done on function_call item")
		}
		if d.skippedItem || d.skippedPart {
			if d.openSkippedMember != "content" || ev.ContentIndex != d.contentIndex {
				return nil, fmt.Errorf("responses: output_text.done content_index %d does not match the skipped part", ev.ContentIndex)
			}
			return nil, nil
		}
		if d.itemType == ItemTypeReasoning {
			return nil, fmt.Errorf("responses: response.output_text.done on reasoning item")
		}
		if !d.blockOpen || d.activeMember != "content" || ev.ContentIndex != d.contentIndex {
			return nil, fmt.Errorf("responses: output_text.done does not match the open content part")
		}
		if d.textDone {
			return nil, fmt.Errorf("responses: duplicate output_text.done")
		}
		d.textDone = true
		return nil, nil
	case EventTypeResponseContentPartDone:
		if err := d.requireActiveItem(ev, EventTypeResponseContentPartDone); err != nil {
			return nil, err
		}
		if d.functionCall != nil {
			return nil, fmt.Errorf("responses: response.content_part.done on function_call item")
		}
		if ev.Part == nil {
			return nil, fmt.Errorf("responses: response.content_part.done without part")
		}
		if d.skippedPart {
			if d.openSkippedMember != "content" {
				return nil, fmt.Errorf("responses: content_part.done does not match the open content part")
			}
			if ev.ContentIndex != d.contentIndex {
				return nil, fmt.Errorf("responses: content_part.done content_index %d does not match the skipped part", ev.ContentIndex)
			}
			d.skippedPart = false
			d.openSkippedMember = ""
			return nil, nil
		}
		if !d.blockOpen || d.activeMember != "content" || ev.ContentIndex != d.contentIndex {
			return nil, fmt.Errorf("responses: content_part.done does not match the open content part")
		}
		if !d.textDone {
			if d.itemType == ItemTypeReasoning {
				return nil, fmt.Errorf("responses: content_part.done before reasoning_text.done")
			}
			return nil, fmt.Errorf("responses: content_part.done before output_text.done")
		}
		if d.itemType == ItemTypeReasoning {
			if text, ok := d.reasoningPartText(d.outputIndex, d.contentIndex, "content"); ok && ev.Part.Text != text {
				return nil, fmt.Errorf("responses: content_part.done part text does not match the streamed reasoning content")
			}
		}
		d.blockOpen = false
		return []ir.Event{ir.ContentBlockStop{Index: d.blockIndex}}, nil
	case EventTypeResponseReasoningSummaryPartAdded:
		if err := d.requireActiveItem(ev, EventTypeResponseReasoningSummaryPartAdded); err != nil {
			return nil, err
		}
		if d.itemType != ItemTypeReasoning {
			return nil, fmt.Errorf("responses: response.reasoning_summary_part.added on non-reasoning item")
		}
		if d.blockOpen || d.skippedPart {
			return nil, fmt.Errorf("responses: response.reasoning_summary_part.added with a part still open")
		}
		if ev.ContentIndex != d.nextSummaryIndex {
			return nil, fmt.Errorf("responses: reasoning_summary_part.added content_index %d, want %d", ev.ContentIndex, d.nextSummaryIndex)
		}
		if ev.Part == nil {
			return nil, fmt.Errorf("responses: response.reasoning_summary_part.added without part")
		}
		d.nextSummaryIndex++
		d.contentIndex = ev.ContentIndex
		d.activeMember = "summary"
		d.reasoningPartsSeen = true
		if d.skippedItem {
			d.skippedPart = true
			d.openSkippedMember = "summary"
			return nil, nil
		}
		if ev.Part.Type != PartTypeOutputText && ev.Part.Type != PartTypeSummaryText {
			d.recordSkippedPart(ev.OutputIndex, ev.ContentIndex, "summary", ev.Part.Type)
			d.losses = append(d.losses, ir.Loss{
				Path:   fmt.Sprintf("output[%d].summary[%d]", ev.OutputIndex, ev.ContentIndex),
				Field:  "type",
				Reason: ir.LossUnsupportedSemantic,
				Detail: fmt.Sprintf("Responses reasoning summary type %q is not decoded in the stream profile", ev.Part.Type),
			})
			return nil, nil
		}
		d.blockOpen = true
		d.blockIndex = d.nextBlockIndex
		d.nextBlockIndex++
		d.textDone = false
		d.recordReasoningPart(ev.OutputIndex, ev.ContentIndex, "summary", ev.Part.Type, ev.Part.Text)
		return []ir.Event{ir.ContentBlockStart{
			Index: d.blockIndex, Block: ir.ThinkingBlock{Thinking: ev.Part.Text},
		}}, nil
	case EventTypeResponseReasoningSummaryTextDelta:
		if err := d.requireActiveItem(ev, EventTypeResponseReasoningSummaryTextDelta); err != nil {
			return nil, err
		}
		if d.skippedItem || d.skippedPart {
			if d.openSkippedMember != "summary" || ev.ContentIndex != d.contentIndex {
				return nil, fmt.Errorf("responses: reasoning_summary_text.delta content_index %d does not match the skipped part", ev.ContentIndex)
			}
			return nil, nil
		}
		if !d.blockOpen || d.activeMember != "summary" || ev.ContentIndex != d.contentIndex {
			return nil, fmt.Errorf("responses: reasoning_summary_text.delta does not match the open content part")
		}
		if d.textDone {
			return nil, fmt.Errorf("responses: reasoning_summary_text.delta after reasoning_summary_text.done")
		}
		d.appendReasoningPartText(d.outputIndex, d.contentIndex, "summary", ev.Delta)
		return []ir.Event{ir.ContentBlockDelta{
			Index: d.blockIndex, Delta: ir.ThinkingDelta{Text: ev.Delta},
		}}, nil
	case EventTypeResponseReasoningSummaryTextDone:
		if err := d.requireActiveItem(ev, EventTypeResponseReasoningSummaryTextDone); err != nil {
			return nil, err
		}
		if d.skippedItem || d.skippedPart {
			if d.openSkippedMember != "summary" || ev.ContentIndex != d.contentIndex {
				return nil, fmt.Errorf("responses: reasoning_summary_text.done content_index %d does not match the skipped part", ev.ContentIndex)
			}
			return nil, nil
		}
		if !d.blockOpen || d.activeMember != "summary" || ev.ContentIndex != d.contentIndex {
			return nil, fmt.Errorf("responses: reasoning_summary_text.done does not match the open content part")
		}
		if d.textDone {
			return nil, fmt.Errorf("responses: duplicate reasoning_summary_text.done")
		}
		if text, ok := d.reasoningPartText(d.outputIndex, d.contentIndex, "summary"); ok && ev.Text != text {
			return nil, fmt.Errorf("responses: reasoning_summary_text.done text does not match the streamed reasoning summary")
		}
		d.textDone = true
		return nil, nil
	case EventTypeResponseReasoningSummaryPartDone:
		if err := d.requireActiveItem(ev, EventTypeResponseReasoningSummaryPartDone); err != nil {
			return nil, err
		}
		if d.skippedPart {
			if d.openSkippedMember != "summary" {
				return nil, fmt.Errorf("responses: reasoning_summary_part.done does not match the open content part")
			}
			if ev.ContentIndex != d.contentIndex {
				return nil, fmt.Errorf("responses: reasoning_summary_part.done content_index %d does not match the skipped part", ev.ContentIndex)
			}
			d.skippedPart = false
			d.openSkippedMember = ""
			return nil, nil
		}
		if !d.blockOpen || d.activeMember != "summary" || ev.ContentIndex != d.contentIndex {
			return nil, fmt.Errorf("responses: reasoning_summary_part.done does not match the open content part")
		}
		if ev.Part != nil {
			if text, ok := d.reasoningPartText(d.outputIndex, d.contentIndex, "summary"); ok && ev.Part.Text != text {
				return nil, fmt.Errorf("responses: reasoning_summary_part.done part text does not match the streamed reasoning summary")
			}
		}
		d.blockOpen = false
		return []ir.Event{ir.ContentBlockStop{Index: d.blockIndex}}, nil
	case EventTypeResponseReasoningTextDelta:
		if err := d.requireActiveItem(ev, EventTypeResponseReasoningTextDelta); err != nil {
			return nil, err
		}
		if d.itemType != ItemTypeReasoning {
			return nil, fmt.Errorf("responses: response.reasoning_text.delta on non-reasoning item")
		}
		if d.skippedItem || d.skippedPart {
			if d.openSkippedMember != "content" || ev.ContentIndex != d.contentIndex {
				return nil, fmt.Errorf("responses: reasoning_text.delta content_index %d does not match the skipped part", ev.ContentIndex)
			}
			return nil, nil
		}
		if !d.blockOpen || d.activeMember != "content" || ev.ContentIndex != d.contentIndex {
			return nil, fmt.Errorf("responses: reasoning_text.delta does not match the open content part")
		}
		if d.textDone {
			return nil, fmt.Errorf("responses: reasoning_text.delta after reasoning_text.done")
		}
		d.appendReasoningPartText(d.outputIndex, d.contentIndex, "content", ev.Delta)
		return []ir.Event{ir.ContentBlockDelta{
			Index: d.blockIndex, Delta: ir.ThinkingDelta{Text: ev.Delta},
		}}, nil
	case EventTypeResponseReasoningTextDone:
		if err := d.requireActiveItem(ev, EventTypeResponseReasoningTextDone); err != nil {
			return nil, err
		}
		if d.itemType != ItemTypeReasoning {
			return nil, fmt.Errorf("responses: response.reasoning_text.done on non-reasoning item")
		}
		if d.skippedItem || d.skippedPart {
			if d.openSkippedMember != "content" || ev.ContentIndex != d.contentIndex {
				return nil, fmt.Errorf("responses: reasoning_text.done content_index %d does not match the skipped part", ev.ContentIndex)
			}
			return nil, nil
		}
		if !d.blockOpen || d.activeMember != "content" || ev.ContentIndex != d.contentIndex {
			return nil, fmt.Errorf("responses: reasoning_text.done does not match the open content part")
		}
		if d.textDone {
			return nil, fmt.Errorf("responses: duplicate reasoning_text.done")
		}
		if text, ok := d.reasoningPartText(d.outputIndex, d.contentIndex, "content"); ok && ev.Text != text {
			return nil, fmt.Errorf("responses: reasoning_text.done text does not match the streamed reasoning content")
		}
		d.textDone = true
		return nil, nil
	case EventTypeResponseOutputItemDone:
		if err := d.requireStarted(EventTypeResponseOutputItemDone); err != nil {
			return nil, err
		}
		if !d.itemOpen || ev.OutputIndex != d.outputIndex {
			return nil, fmt.Errorf("responses: response.output_item.done does not match the open item")
		}
		if ev.Item == nil || ev.Item.ID != d.itemID || ev.Item.Type != d.itemType {
			return nil, fmt.Errorf("responses: response.output_item.done does not match the open item")
		}
		if d.skippedItem && d.itemType == ItemTypeFunctionCallOutput && ev.Item.CallID != d.skippedCallID {
			return nil, fmt.Errorf("responses: response.output_item.done does not match the active function_call_output")
		}
		if d.blockOpen || d.skippedPart {
			return nil, fmt.Errorf("responses: response.output_item.done with a content part still open")
		}
		var events []ir.Event
		if d.applyPatchCall != nil {
			var err error
			events, err = d.replayApplyPatchCall(ev.Item)
			if err != nil {
				return nil, err
			}
			if d.completedApplyPatchCalls == nil {
				d.completedApplyPatchCalls = map[string]OutputItem{}
			}
			d.completedApplyPatchCalls[ev.Item.ID] = *ev.Item
			d.applyPatchCall = nil
		}
		if d.applyPatchResult != nil {
			var err error
			events, err = d.replayApplyPatchResult(ev.Item)
			if err != nil {
				return nil, err
			}
			if d.completedApplyPatchResults == nil {
				d.completedApplyPatchResults = map[string]OutputItem{}
			}
			d.completedApplyPatchResults[ev.Item.ID] = *ev.Item
			d.applyPatchResult = nil
		}
		if d.customCall != nil {
			var err error
			events, err = d.replayCustomCall(ev.Item)
			if err != nil {
				return nil, err
			}
			d.customCall = nil
			d.toolUseSeen = true
			if d.completedCustomCalls == nil {
				d.completedCustomCalls = map[string]OutputItem{}
			}
			d.completedCustomCalls[ev.Item.ID] = *ev.Item
		}
		if d.functionCall != nil {
			joined := strings.Join(d.functionCall.fragments, "")
			if ev.Item.CallID != d.functionCall.callID || (ev.Item.Name != d.functionCall.name && ev.Item.Name != d.functionCall.rawName) || ev.Item.Arguments != joined {
				return nil, fmt.Errorf("responses: response.output_item.done does not match the active function call")
			}
			var err error
			events, err = d.replayFunctionCall(d.functionCall)
			if err != nil {
				return nil, err
			}
			d.toolUseSeen = true
		}
		if d.itemType == ItemTypeMessage {
			state := d.phaseState(ev.OutputIndex)
			if ev.Item.Phase == nil {
				if state.set {
					return nil, fmt.Errorf("responses: response.output_item.done message phase is absent but output_item.added had %q", state.phase)
				}
			} else {
				phase, phaseLosses := decodeMessagePhase(ev.Item.Phase, fmt.Sprintf("output[%d]", ev.OutputIndex))
				if len(phaseLosses) > 0 && !state.unknownReported {
					d.losses = append(d.losses, phaseLosses...)
					state.unknownReported = true
				}
				if phase != "" {
					if state.set {
						if state.phase != phase {
							return nil, fmt.Errorf("responses: response.output_item.done message phase %q does not match %q", phase, state.phase)
						}
					} else {
						if !state.lateReported {
							d.losses = append(d.losses, loss(
								fmt.Sprintf("output[%d].phase", ev.OutputIndex), "phase", ir.LossUnsupportedSemantic,
								"Responses message phase arrived after content blocks were emitted",
							))
							state.lateReported = true
						}
						state.phase = phase
						state.set = true
						d.itemPhase = phase
					}
				}
			}
			d.setPhaseState(ev.OutputIndex, state)
		}
		if d.itemType == ItemTypeReasoning {
			losses, pending, err := d.inspectReasoningSnapshot(ev.Item, ev.OutputIndex, fmt.Sprintf("output[%d]", ev.OutputIndex), "output item snapshot")
			if err != nil {
				return nil, err
			}
			d.losses = append(d.losses, losses...)
			for _, part := range pending {
				d.addSkippedPartRecord(part)
			}
			if len(ev.Item.Summary) > 0 || len(ev.Item.Content) > 0 {
				d.reasoningPartsSeen = true
			}
			if ev.Item.EncryptedContent != "" {
				index := d.nextBlockIndex
				d.nextBlockIndex++
				events = append(events,
					ir.ContentBlockStart{Index: index, Block: ir.EncryptedContentBlock{Data: ev.Item.EncryptedContent}},
					ir.ContentBlockStop{Index: index},
				)
			} else if !d.reasoningPartsSeen {
				// No summary/content part and no ciphertext: the same loss as the
				// non-streaming response (spec/11 N-R-13, spec/20 N-S-11).
				d.losses = append(d.losses, ir.Loss{
					Path:   fmt.Sprintf("output[%d]", ev.OutputIndex),
					Field:  "type",
					Reason: ir.LossUnsupportedSemantic,
					Detail: "Responses reasoning output item with empty summary carries no convertible content",
				})
			}
		}
		if d.itemType == ItemTypeCompaction {
			if ev.Item.EncryptedContent == "" {
				return nil, fmt.Errorf("responses: compaction item encrypted_content is required")
			}
			index := d.nextBlockIndex
			d.nextBlockIndex++
			events = append(events,
				ir.ContentBlockStart{Index: index, Block: ir.CompactionItemBlock{EncryptedContent: ev.Item.EncryptedContent, ID: ev.Item.ID, CreatedBy: ev.Item.CreatedBy}},
				ir.ContentBlockStop{Index: index},
			)
		}
		if d.itemType == ItemTypeWebSearchCall {
			block, callLosses, err := decodeWebSearchCall(ev.Item.ID, ev.Item.Status, ev.Item.Action, ev.Item.Extra, fmt.Sprintf("output[%d]", ev.OutputIndex))
			if err != nil {
				return nil, err
			}
			d.losses = append(d.losses, callLosses...)
			index := d.nextBlockIndex
			d.nextBlockIndex++
			events = append(events,
				ir.ContentBlockStart{Index: index, Block: block},
				ir.ContentBlockStop{Index: index},
			)
		}
		d.itemOpen = false
		d.itemType = ""
		d.itemID = ""
		d.skippedCallID = ""
		d.skippedItem = false
		d.nextContentIndex = 0
		d.nextSummaryIndex = 0
		d.reasoningPartsSeen = false
		d.activeMember = ""
		d.itemPhase = ""
		d.functionCall = nil
		return events, nil
	case EventTypeResponseCompleted, EventTypeResponseIncomplete, EventTypeResponseFailed:
		if err := d.requireStarted(ev.Type); err != nil {
			return nil, err
		}
		if d.itemOpen || d.blockOpen || d.skippedPart {
			return nil, fmt.Errorf("responses: %s before output lifecycle completed", ev.Type)
		}
		if d.terminalFacts && ev.Response != nil && ev.Response.Status != "" {
			valid := map[string]bool{
				EventTypeResponseCompleted:  ev.Response.Status == StatusCompleted,
				EventTypeResponseIncomplete: ev.Response.Status == StatusIncomplete,
				EventTypeResponseFailed:     ev.Response.Status == StatusFailed,
			}[ev.Type]
			if !valid {
				return nil, fmt.Errorf("responses: %s with status %q", ev.Type, ev.Response.Status)
			}
		}
		if ev.Response == nil {
			return nil, fmt.Errorf("responses: %s without response", ev.Type)
		}
		for _, item := range ev.Response.Output {
			switch item.Type {
			case ItemTypeCustomToolCall:
				prior, ok := d.completedCustomCalls[item.ID]
				if item.ID == "" {
					for _, candidate := range d.completedCustomCalls {
						if candidate.CallID == item.CallID {
							if ok {
								return nil, fmt.Errorf("responses: ambiguous terminal custom call_id")
							}
							prior, ok = candidate, true
						}
					}
				}
				if !ok || item.Input == nil || prior.Input == nil || *item.Input != *prior.Input || item.CallID != prior.CallID || item.Name != prior.Name {
					return nil, fmt.Errorf("responses: terminal custom snapshot mismatch")
				}
			case ItemTypeApplyPatchCall:
				prior, ok := d.completedApplyPatchCalls[item.ID]
				if !ok || item.CallID != prior.CallID || item.Status != prior.Status {
					return nil, fmt.Errorf("responses: terminal apply patch call snapshot mismatch")
				}
				if item.Operation == nil || prior.Operation == nil || item.Operation.Type != prior.Operation.Type || item.Operation.Path != prior.Operation.Path {
					return nil, fmt.Errorf("responses: terminal apply patch operation mismatch")
				}
				if item.Operation.Type != ir.ApplyPatchOperationDeleteFile {
					if (item.Operation.Diff == nil) != (prior.Operation.Diff == nil) {
						return nil, fmt.Errorf("responses: terminal apply patch diff mismatch")
					}
					if item.Operation.Diff != nil && item.Operation.Diff != prior.Operation.Diff {
						return nil, fmt.Errorf("responses: terminal apply patch diff mismatch")
					}
				}
			case ItemTypeApplyPatchCallOutput:
				prior, ok := d.completedApplyPatchResults[item.ID]
				if !ok || item.CallID != prior.CallID || item.Status != prior.Status {
					return nil, fmt.Errorf("responses: terminal apply patch result snapshot mismatch")
				}
				// Compare by text under the apply-patch output contract, so a
				// wrong JSON type stays structural and the typed *string form
				// compares equal to a plain string.
				currentOutput, err := decodeApplyPatchResultOutput(item.Output, "response.output")
				if err != nil {
					return nil, err
				}
				priorOutput, err := decodeApplyPatchResultOutput(prior.Output, "response.output")
				if err != nil {
					return nil, err
				}
				if (currentOutput == nil) != (priorOutput == nil) ||
					(currentOutput != nil && *currentOutput != *priorOutput) {
					return nil, fmt.Errorf("responses: terminal apply patch output mismatch")
				}
			}
		}
		snapshotRefusal := false
		if d.terminalFacts {
			for _, item := range ev.Response.Output {
				if item.Type != ItemTypeMessage {
					continue
				}
				for _, part := range item.Content {
					if part.Type == "refusal" {
						snapshotRefusal = true
					}
				}
			}
		}
		phaseLosses, err := d.terminalMessagePhaseLosses(ev.Response)
		if err != nil {
			return nil, err
		}
		reasoningLosses, pendingReasoningParts, err := d.terminalReasoningPartLosses(ev.Response)
		if err != nil {
			return nil, err
		}
		stop, statusLosses, err := decodeStatus(ev.Response, d.toolUseSeen, "response.")
		if err != nil {
			return nil, err
		}
		if d.terminalFacts && (d.refusalSeen || snapshotRefusal) && ev.Response.Error == nil {
			stop = ir.StopRefusal
		}
		losses := append(phaseLosses, reasoningLosses...)
		losses = append(losses, statusLosses...)
		usage, err := decodeUsage(ev.Response.Usage)
		if err != nil {
			return nil, err
		}
		// The terminal state and its losses commit only after usage validates,
		// so a rejected terminal event can be retried.
		for _, part := range pendingReasoningParts {
			d.addSkippedPartRecord(part)
		}
		d.losses = append(d.losses, losses...)
		d.refusalSeen = d.refusalSeen || snapshotRefusal
		d.terminated = true
		delta := ir.MessageDelta{StopReason: stop, Usage: usage}
		if d.terminalFacts {
			delta.Terminal = decodeTerminal(ev.Response, stop)
		}
		return []ir.Event{delta, ir.MessageDone{}}, nil
	default:
		if d.isSkippedItemDescendant(ev) || d.isSkippedPartDescendant(ev) {
			return nil, nil
		}
		if err := d.validateUnknownDescendant(ev); err != nil {
			return nil, err
		}
		d.losses = append(d.losses, ir.Loss{
			Path:   "type",
			Field:  "type",
			Reason: ir.LossUnsupportedSemantic,
			Detail: fmt.Sprintf("Responses stream event type %q is not decoded in the Responses stream profile", ev.Type),
		})
		return nil, nil
	}
}

func (d *StreamDecoder) requireStarted(eventType string) error {
	if !d.started {
		return fmt.Errorf("responses: %s before response.created", eventType)
	}
	return nil
}

func (d *StreamDecoder) phaseState(outputIndex int) messagePhaseState {
	if d.itemPhases == nil {
		return messagePhaseState{}
	}
	return d.itemPhases[outputIndex]
}

func (d *StreamDecoder) setPhaseState(outputIndex int, state messagePhaseState) {
	if d.itemPhases == nil {
		d.itemPhases = make(map[int]messagePhaseState)
	}
	d.itemPhases[outputIndex] = state
}

func terminalSnapshotCounts(response *Response) map[outputIdentityKey]int {
	counts := make(map[outputIdentityKey]int, len(response.Output))
	for i := range response.Output {
		item := &response.Output[i]
		if item.ID == "" {
			continue
		}
		counts[outputIdentityKey{id: item.ID, kind: item.Type}]++
	}
	return counts
}

func (d *StreamDecoder) terminalSnapshotLookup(response *Response) (map[outputIdentityKey][]int, map[outputIdentityKey]int) {
	return d.streamedIdentities(), terminalSnapshotCounts(response)
}

func (d *StreamDecoder) terminalMessagePhaseLosses(response *Response) ([]ir.Loss, error) {
	if response == nil || len(response.Output) == 0 {
		return nil, nil
	}
	identities, snapshotCounts := d.terminalSnapshotLookup(response)
	var losses []ir.Loss
	for position := range response.Output {
		item := &response.Output[position]
		if item.Type != ItemTypeMessage {
			continue
		}
		streamedIndex, matched := streamedOutputIndex(identities, snapshotCounts, item)
		state := messagePhaseState{}
		if matched {
			state = d.phaseState(streamedIndex)
		}
		if item.Phase == nil {
			if matched && state.set {
				return nil, fmt.Errorf("responses: terminal message phase is absent but streamed item had %q", state.phase)
			}
			continue
		}
		phase, phaseLosses := decodeMessagePhase(item.Phase, fmt.Sprintf("response.output[%d]", position))
		if len(phaseLosses) > 0 && (!matched || !state.unknownReported) {
			losses = append(losses, phaseLosses...)
		}
		if phase == "" || !matched {
			continue
		}
		if state.set {
			if state.phase != phase {
				return nil, fmt.Errorf("responses: terminal message phase %q does not match %q", phase, state.phase)
			}
			continue
		}
		if !state.lateReported {
			losses = append(losses, loss(
				fmt.Sprintf("response.output[%d].phase", position), "phase", ir.LossUnsupportedSemantic,
				"Responses message phase arrived after content blocks were emitted",
			))
		}
	}
	return losses, nil
}

func reasoningPartTypeRecognized(member, partType string) bool {
	switch member {
	case "summary":
		return partType == PartTypeOutputText || partType == PartTypeSummaryText
	case "content":
		return partType == PartTypeReasoningText
	default:
		return false
	}
}

func (d *StreamDecoder) recordReasoningPart(outputIndex, contentIndex int, member, partType, text string) {
	if d.reasoningParts == nil {
		d.reasoningParts = make(map[int]map[skippedPartKey]reasoningPartState)
	}
	if d.reasoningParts[outputIndex] == nil {
		d.reasoningParts[outputIndex] = make(map[skippedPartKey]reasoningPartState)
	}
	d.reasoningParts[outputIndex][skippedPartKey{member: member, index: contentIndex}] = reasoningPartState{partType: partType, text: text}
}

func (d *StreamDecoder) appendReasoningPartText(outputIndex, contentIndex int, member, delta string) {
	parts := d.reasoningParts[outputIndex]
	if parts == nil {
		return
	}
	key := skippedPartKey{member: member, index: contentIndex}
	state, ok := parts[key]
	if !ok {
		return
	}
	state.text += delta
	parts[key] = state
}

func (d *StreamDecoder) reasoningPartText(outputIndex, contentIndex int, member string) (string, bool) {
	parts := d.reasoningParts[outputIndex]
	if parts == nil {
		return "", false
	}
	state, ok := parts[skippedPartKey{member: member, index: contentIndex}]
	return state.text, ok
}

func (d *StreamDecoder) addSkippedPartRecord(part pendingSkippedPart) {
	if d.skippedParts == nil {
		d.skippedParts = make(map[int]map[skippedPartKey]skippedPartRecord)
	}
	if d.skippedParts[part.outputIndex] == nil {
		d.skippedParts[part.outputIndex] = make(map[skippedPartKey]skippedPartRecord)
	}
	d.skippedParts[part.outputIndex][part.key] = skippedPartRecord{partType: part.partType}
}

// inspectReasoningSnapshot checks a completed reasoning item's summary and
// content arrays against the parts delivered by the stream. A recognized
// delivered part must be repeated with the same accumulated text; a part that
// was never streamed records a snapshot-only loss (spec/20 N-S-11).
func (d *StreamDecoder) inspectReasoningSnapshot(item *OutputItem, outputIndex int, prefix, snapshotLabel string) ([]ir.Loss, []pendingSkippedPart, error) {
	if item == nil {
		return nil, nil, nil
	}
	var losses []ir.Loss
	var pending []pendingSkippedPart
	delivered := d.reasoningParts[outputIndex]
	skipped := d.skippedParts[outputIndex]
	for _, member := range []string{"summary", "content"} {
		parts := item.Content
		if member == "summary" {
			parts = item.Summary
		}
		for index := range parts {
			part := parts[index]
			key := skippedPartKey{member: member, index: index}
			if _, already := skipped[key]; already {
				continue
			}
			if state, ok := delivered[key]; ok {
				if !reasoningPartTypeRecognized(member, part.Type) || part.Text != state.text {
					return nil, nil, fmt.Errorf("responses: %s.%s[%d] does not match the streamed reasoning %s", prefix, member, index, member)
				}
				continue
			}
			losses = append(losses, ir.Loss{
				Path:   fmt.Sprintf("%s.%s[%d]", prefix, member, index),
				Field:  "type",
				Reason: ir.LossUnsupportedSemantic,
				Detail: fmt.Sprintf("Responses reasoning %s part appears only in the %s and is not decoded from the stream", member, snapshotLabel),
			})
			pending = append(pending, pendingSkippedPart{outputIndex: outputIndex, key: key, partType: part.Type})
		}
	}
	return losses, pending, nil
}

func (d *StreamDecoder) terminalReasoningPartLosses(response *Response) ([]ir.Loss, []pendingSkippedPart, error) {
	if response == nil || len(response.Output) == 0 {
		return nil, nil, nil
	}
	identities, snapshotCounts := d.terminalSnapshotLookup(response)
	var losses []ir.Loss
	var pending []pendingSkippedPart
	for position := range response.Output {
		item := &response.Output[position]
		if item.Type != ItemTypeReasoning {
			continue
		}
		outputIndex, matched := streamedOutputIndex(identities, snapshotCounts, item)
		if !matched {
			continue
		}
		snapshotLosses, snapshotPending, err := d.inspectReasoningSnapshot(
			item, outputIndex, fmt.Sprintf("response.output[%d]", position), "terminal response snapshot",
		)
		if err != nil {
			return nil, nil, err
		}
		losses = append(losses, snapshotLosses...)
		pending = append(pending, snapshotPending...)
	}
	return losses, pending, nil
}

func (d *StreamDecoder) recordSkippedPart(outputIndex, contentIndex int, member, partType string) {
	d.skippedPart = true
	d.openSkippedMember = member
	d.addSkippedPartRecord(pendingSkippedPart{
		outputIndex: outputIndex,
		key:         skippedPartKey{member: member, index: contentIndex},
		partType:    partType,
	})
}

func (d *StreamDecoder) requireActiveItem(ev *StreamEvent, eventType string) error {
	if err := d.requireStarted(eventType); err != nil {
		return err
	}
	if !d.itemOpen || ev.OutputIndex != d.outputIndex || ev.ItemID != d.itemID {
		return fmt.Errorf("responses: %s does not match the open output item", eventType)
	}
	return nil
}

func (d *StreamDecoder) requireFunctionCall(ev *StreamEvent, eventType string) error {
	if err := d.requireActiveItem(ev, eventType); err != nil {
		return err
	}
	if d.functionCall == nil {
		return fmt.Errorf("responses: %s without an active function_call item", eventType)
	}
	return nil
}

func (d *StreamDecoder) replayFunctionCall(call *streamFunctionCall) ([]ir.Event, error) {
	input, err := json.Marshal(strings.Join(call.fragments, ""))
	if err != nil {
		return nil, fmt.Errorf("responses: wrap function_call arguments: %w", err)
	}
	partials := make([]json.RawMessage, len(call.fragments))
	for index, fragment := range call.fragments {
		partial, err := json.Marshal(fragment)
		if err != nil {
			return nil, fmt.Errorf("responses: wrap function_call argument fragment: %w", err)
		}
		partials[index] = partial
	}
	index := d.nextBlockIndex
	d.nextBlockIndex++
	events := make([]ir.Event, 0, len(partials)+2)
	events = append(events, ir.ContentBlockStart{
		Index: index,
		Block: ir.ToolUseBlock{ID: call.callID, Name: call.name, Input: input},
	})
	for _, partial := range partials {
		events = append(events, ir.ContentBlockDelta{
			Index: index,
			Delta: ir.InputJSONDelta{PartialJSON: partial},
		})
	}
	return append(events, ir.ContentBlockStop{Index: index}), nil
}

func (d *StreamDecoder) unsupportedItemLoss(outputIndex int, itemType string) ir.Loss {
	detail := fmt.Sprintf("Responses streaming output item type %q is not decoded", itemType)
	if itemType == ItemTypeFunctionCallOutput {
		detail = "N-S-10: Responses function_call_output has no supported IR block mapping; response.output_item.done completes and is absorbed for this item-only lifecycle vector"
	}
	return ir.Loss{
		Path:   fmt.Sprintf("output[%d]", outputIndex),
		Field:  "type",
		Reason: ir.LossUnsupportedSemantic,
		Detail: detail,
	}
}

// outputPartType reads the native type of a snapshot part at index.
func outputPartType(item *OutputItem, member string, index int) (string, bool) {
	if item == nil || index < 0 {
		return "", false
	}
	var parts []OutputContent
	switch member {
	case "content":
		parts = item.Content
	case "summary":
		parts = item.Summary
	default:
		return "", false
	}
	if index >= len(parts) {
		return "", false
	}
	return parts[index].Type, true
}

// streamedIdentities groups the streamed output indexes by native identity so
// a terminal snapshot entry is absorbed only when that identity is unique.
func (d *StreamDecoder) streamedIdentities() map[outputIdentityKey][]int {
	identities := make(map[outputIdentityKey][]int, len(d.itemIdentities))
	for index := 0; index < d.nextOutputIndex; index++ {
		identity, ok := d.itemIdentities[index]
		if !ok || identity.id == "" {
			continue
		}
		identities[identity] = append(identities[identity], index)
	}
	return identities
}

// streamedOutputIndex matches a terminal snapshot entry to the output index
// the stream assigned to that item. A missing or duplicated identity is
// ambiguous and is not absorbed; the snapshot member is audited normally.
func streamedOutputIndex(identities map[outputIdentityKey][]int, snapshotCounts map[outputIdentityKey]int, item *OutputItem) (int, bool) {
	if item == nil || item.ID == "" {
		return 0, false
	}
	key := outputIdentityKey{id: item.ID, kind: item.Type}
	matches := identities[key]
	if len(matches) != 1 || snapshotCounts[key] != 1 {
		return 0, false
	}
	return matches[0], true
}

// absorbedEventPaths names the source members of already-dropped units that
// this event carries, so the raw audit does not report their unmodeled
// members again (spec/20 N-S-3). Absorption is scoped to the unit's own
// payload and verified against the snapshot's identity and part type: an
// unrelated part, a reused position, or an event-level extension still
// reports its own losses.
func (d *StreamDecoder) absorbedEventPaths(ev *StreamEvent) []string {
	var paths []string
	skippedItem := d.skippedItems[ev.OutputIndex]
	switch ev.Type {
	case EventTypeResponseOutputItemAdded, EventTypeResponseOutputItemDone:
		if skippedItem {
			return []string{"item"}
		}
		for key, part := range d.skippedParts[ev.OutputIndex] {
			if kind, ok := outputPartType(ev.Item, key.member, key.index); ok && kind == part.partType {
				paths = append(paths, fmt.Sprintf("item.%s[%d]", key.member, key.index))
			}
		}
	case EventTypeResponseContentPartAdded, EventTypeResponseContentPartDone,
		EventTypeResponseReasoningSummaryPartAdded, EventTypeResponseReasoningSummaryPartDone:
		if skippedItem {
			paths = append(paths, "part")
			break
		}
		member := "content"
		if strings.HasPrefix(ev.Type, EventTypeResponseReasoningSummaryPartPrefix) {
			member = "summary"
		}
		if part, ok := d.skippedParts[ev.OutputIndex][skippedPartKey{member: member, index: ev.ContentIndex}]; ok &&
			ev.Part != nil && ev.Part.Type == part.partType {
			paths = append(paths, "part")
		}
	case EventTypeResponseCompleted, EventTypeResponseIncomplete, EventTypeResponseFailed:
		if ev.Response == nil || (len(d.skippedItems) == 0 && len(d.skippedParts) == 0) {
			break
		}
		identities, snapshotCounts := d.terminalSnapshotLookup(ev.Response)
		for position := range ev.Response.Output {
			item := &ev.Response.Output[position]
			outputIndex, ok := streamedOutputIndex(identities, snapshotCounts, item)
			if !ok {
				continue
			}
			if d.skippedItems[outputIndex] {
				paths = append(paths, fmt.Sprintf("response.output[%d]", position))
				continue
			}
			for key, part := range d.skippedParts[outputIndex] {
				if kind, ok := outputPartType(item, key.member, key.index); ok && kind == part.partType {
					paths = append(paths, fmt.Sprintf("response.output[%d].%s[%d]", position, key.member, key.index))
				}
			}
		}
	}
	return paths
}

func (d *StreamDecoder) isSkippedItemDescendant(ev *StreamEvent) bool {
	return d.itemOpen && d.skippedItem && ev.OutputIndex == d.outputIndex &&
		ev.ItemID != "" && ev.ItemID == d.itemID
}

func (d *StreamDecoder) isSkippedPartDescendant(ev *StreamEvent) bool {
	return d.itemOpen && d.skippedPart && ev.OutputIndex == d.outputIndex &&
		ev.ItemID != "" && ev.ItemID == d.itemID && ev.ContentIndex == d.contentIndex
}

func (d *StreamDecoder) validateUnknownDescendant(ev *StreamEvent) error {
	if !d.itemOpen || ev.ItemID == "" {
		return nil
	}
	if ev.OutputIndex != d.outputIndex || ev.ItemID != d.itemID {
		return fmt.Errorf("responses: unknown event %s does not match the open output item", ev.Type)
	}
	if d.skippedItem {
		return nil
	}
	if d.skippedPart && ev.ContentIndex != d.contentIndex {
		return fmt.Errorf("responses: unknown event %s does not match the open content part", ev.Type)
	}
	if (strings.HasPrefix(ev.Type, EventTypeResponseContentPartPrefix) || strings.HasPrefix(ev.Type, EventTypeResponseOutputTextPrefix) ||
		strings.HasPrefix(ev.Type, EventTypeResponseReasoningSummaryPartPrefix) || strings.HasPrefix(ev.Type, EventTypeResponseReasoningSummaryTextPrefix) ||
		strings.HasPrefix(ev.Type, EventTypeResponseReasoningTextPrefix)) &&
		(!d.blockOpen || ev.ContentIndex != d.contentIndex) {
		return fmt.Errorf("responses: unknown event %s does not match the open content part", ev.Type)
	}
	return nil
}

// Flush confirms the terminal Responses event. Terminal IR events are emitted
// by Feed because the terminal response carries final usage and status.
func (d *StreamDecoder) Flush() ([]ir.Event, error) {
	if d.flushed {
		return nil, fmt.Errorf("responses: stream flushed twice")
	}
	if !d.terminated {
		return nil, fmt.Errorf("responses: stream ended without a terminal response event")
	}
	d.flushed = true
	return nil, nil
}

// Losses returns the losses accumulated across the stream so far.
func (d *StreamDecoder) Losses() []ir.Loss {
	return d.losses
}
