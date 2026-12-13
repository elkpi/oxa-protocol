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
	skippedParts   map[int]map[int]skippedPartRecord
}

type outputIdentityKey struct {
	id   string
	kind string
}

type skippedPartRecord struct {
	member   string
	partType string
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

	if d.customCall != nil && (strings.HasPrefix(ev.Type, "response.content_part.") || strings.HasPrefix(ev.Type, "response.output_text.") || strings.HasPrefix(ev.Type, "response.reasoning_summary_")) {
		return nil, fmt.Errorf("responses: content event on custom tool item")
	}
	if (d.applyPatchCall != nil || d.applyPatchResult != nil) && (strings.HasPrefix(ev.Type, "response.content_part.") || strings.HasPrefix(ev.Type, "response.output_text.") || strings.HasPrefix(ev.Type, "response.reasoning_summary_") || strings.HasPrefix(ev.Type, "response.function_call_arguments.") || strings.HasPrefix(ev.Type, "response.custom_tool_call_input.")) {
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
		if ev.Part == nil {
			return nil, fmt.Errorf("responses: response.content_part.added without part")
		}
		if d.skippedItem {
			d.skippedPart = true
			d.openSkippedMember = "content"
			return nil, nil
		}
		if ev.Part.Type != PartTypeOutputText {
			if d.terminalFacts && ev.Part.Type == "refusal" {
				d.refusalSeen = true
			}
			d.skippedPart = true
			d.openSkippedMember = "content"
			// The part is carried as the event's `part` member and, on the item
			// snapshot, as `item.content[i]`; both absorb the unit's unmodeled
			// members across its lifecycle (spec/20 N-S-3).
			if d.skippedParts == nil {
				d.skippedParts = make(map[int]map[int]skippedPartRecord)
			}
			if d.skippedParts[ev.OutputIndex] == nil {
				d.skippedParts[ev.OutputIndex] = make(map[int]skippedPartRecord)
			}
			d.skippedParts[ev.OutputIndex][ev.ContentIndex] = skippedPartRecord{
				member:   "content",
				partType: ev.Part.Type,
			}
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
			Index: d.blockIndex, Block: ir.TextBlock{Text: ev.Part.Text},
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
			if ev.ContentIndex != d.contentIndex {
				return nil, fmt.Errorf("responses: output_text.delta content_index %d does not match the skipped part", ev.ContentIndex)
			}
			return nil, nil
		}
		if !d.blockOpen || ev.ContentIndex != d.contentIndex {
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
			if ev.ContentIndex != d.contentIndex {
				return nil, fmt.Errorf("responses: output_text.done content_index %d does not match the skipped part", ev.ContentIndex)
			}
			return nil, nil
		}
		if !d.blockOpen || ev.ContentIndex != d.contentIndex {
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
		if !d.blockOpen || ev.ContentIndex != d.contentIndex {
			return nil, fmt.Errorf("responses: content_part.done does not match the open content part")
		}
		if !d.textDone {
			return nil, fmt.Errorf("responses: content_part.done before output_text.done")
		}
		d.blockOpen = false
		return []ir.Event{ir.ContentBlockStop{Index: d.blockIndex}}, nil
	case EventTypeResponseReasoningSummaryPartAdded:
		if err := d.requireActiveItem(ev, EventTypeResponseReasoningSummaryPartAdded); err != nil {
			return nil, err
		}
		if d.blockOpen || d.skippedPart {
			return nil, fmt.Errorf("responses: response.reasoning_summary_part.added with a part still open")
		}
		if ev.ContentIndex != d.nextContentIndex {
			return nil, fmt.Errorf("responses: reasoning_summary_part.added content_index %d, want %d", ev.ContentIndex, d.nextContentIndex)
		}
		if ev.Part == nil {
			return nil, fmt.Errorf("responses: response.reasoning_summary_part.added without part")
		}
		d.nextContentIndex++
		d.contentIndex = ev.ContentIndex
		if d.skippedItem {
			d.skippedPart = true
			d.openSkippedMember = "summary"
			return nil, nil
		}
		if ev.Part.Type != PartTypeOutputText && ev.Part.Type != PartTypeSummaryText {
			d.skippedPart = true
			d.openSkippedMember = "summary"
			if d.skippedParts == nil {
				d.skippedParts = make(map[int]map[int]skippedPartRecord)
			}
			if d.skippedParts[ev.OutputIndex] == nil {
				d.skippedParts[ev.OutputIndex] = make(map[int]skippedPartRecord)
			}
			d.skippedParts[ev.OutputIndex][ev.ContentIndex] = skippedPartRecord{
				member:   "summary",
				partType: ev.Part.Type,
			}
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
		return []ir.Event{ir.ContentBlockStart{
			Index: d.blockIndex, Block: ir.ThinkingBlock{Thinking: ""},
		}}, nil
	case EventTypeResponseReasoningSummaryTextDelta:
		if err := d.requireActiveItem(ev, EventTypeResponseReasoningSummaryTextDelta); err != nil {
			return nil, err
		}
		if d.skippedItem || d.skippedPart {
			if ev.ContentIndex != d.contentIndex {
				return nil, fmt.Errorf("responses: reasoning_summary_text.delta content_index %d does not match the skipped part", ev.ContentIndex)
			}
			return nil, nil
		}
		if !d.blockOpen || ev.ContentIndex != d.contentIndex {
			return nil, fmt.Errorf("responses: reasoning_summary_text.delta does not match the open content part")
		}
		return []ir.Event{ir.ContentBlockDelta{
			Index: d.blockIndex, Delta: ir.ThinkingDelta{Text: ev.Delta},
		}}, nil
	case EventTypeResponseReasoningSummaryTextDone:
		if err := d.requireActiveItem(ev, EventTypeResponseReasoningSummaryTextDone); err != nil {
			return nil, err
		}
		if d.skippedItem || d.skippedPart {
			if ev.ContentIndex != d.contentIndex {
				return nil, fmt.Errorf("responses: reasoning_summary_text.done content_index %d does not match the skipped part", ev.ContentIndex)
			}
			return nil, nil
		}
		if !d.blockOpen || ev.ContentIndex != d.contentIndex {
			return nil, fmt.Errorf("responses: reasoning_summary_text.done does not match the open content part")
		}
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
		if !d.blockOpen || ev.ContentIndex != d.contentIndex {
			return nil, fmt.Errorf("responses: reasoning_summary_part.done does not match the open content part")
		}
		d.blockOpen = false
		return []ir.Event{ir.ContentBlockStop{Index: d.blockIndex}}, nil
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
		if d.itemType == ItemTypeReasoning {
			if ev.Item.EncryptedContent != "" {
				index := d.nextBlockIndex
				d.nextBlockIndex++
				events = append(events,
					ir.ContentBlockStart{Index: index, Block: ir.EncryptedContentBlock{Data: ev.Item.EncryptedContent}},
					ir.ContentBlockStop{Index: index},
				)
			} else if d.nextContentIndex == 0 {
				// No summary part and no ciphertext: the same loss as the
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
		stop, losses, err := decodeStatus(ev.Response, d.toolUseSeen, "response.")
		if err != nil {
			return nil, err
		}
		if d.terminalFacts && (d.refusalSeen || snapshotRefusal) && ev.Response.Error == nil {
			stop = ir.StopRefusal
		}
		var usage ir.Usage
		if ev.Response.Usage != nil {
			if err := validateUsageCount(ev.Response.Usage.InputTokens, "usage.input_tokens"); err != nil {
				return nil, err
			}
			if err := validateUsageCount(ev.Response.Usage.OutputTokens, "usage.output_tokens"); err != nil {
				return nil, err
			}
			usage = ir.Usage{InputTokens: ev.Response.Usage.InputTokens, OutputTokens: ev.Response.Usage.OutputTokens}
			if ev.Response.Usage.InputTokenDetails != nil {
				cachedTokens := ev.Response.Usage.InputTokenDetails.CachedTokens
				if err := validateUsageCount(cachedTokens, "usage.input_tokens_details.cached_tokens"); err != nil {
					return nil, err
				}
				usage.InputTokensDetails = &ir.InputTokensDetails{
					CachedTokens: &cachedTokens,
				}
			}
			if ev.Response.Usage.OutputTokenDetails != nil {
				reasoningTokens := ev.Response.Usage.OutputTokenDetails.ReasoningTokens
				if err := validateUsageCount(reasoningTokens, "usage.output_tokens_details.reasoning_tokens"); err != nil {
					return nil, err
				}
				usage.OutputTokensDetails = &ir.OutputTokensDetails{
					ReasoningTokens: &reasoningTokens,
				}
			}
		}
		// The terminal state and its losses commit only after usage validates,
		// so a rejected terminal event can be retried.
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
		for index, part := range d.skippedParts[ev.OutputIndex] {
			if kind, ok := outputPartType(ev.Item, part.member, index); ok && kind == part.partType {
				paths = append(paths, fmt.Sprintf("item.%s[%d]", part.member, index))
			}
		}
	case EventTypeResponseContentPartAdded, EventTypeResponseContentPartDone,
		EventTypeResponseReasoningSummaryPartAdded, EventTypeResponseReasoningSummaryPartDone:
		if skippedItem {
			paths = append(paths, "part")
			break
		}
		if part, ok := d.skippedParts[ev.OutputIndex][ev.ContentIndex]; ok &&
			ev.Part != nil && ev.Part.Type == part.partType {
			paths = append(paths, "part")
		}
	case EventTypeResponseCompleted, EventTypeResponseIncomplete, EventTypeResponseFailed:
		if ev.Response == nil || (len(d.skippedItems) == 0 && len(d.skippedParts) == 0) {
			break
		}
		identities := d.streamedIdentities()
		snapshotCounts := make(map[outputIdentityKey]int, len(ev.Response.Output))
		for i := range ev.Response.Output {
			item := &ev.Response.Output[i]
			if item.ID == "" {
				continue
			}
			snapshotCounts[outputIdentityKey{id: item.ID, kind: item.Type}]++
		}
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
			for index, part := range d.skippedParts[outputIndex] {
				if kind, ok := outputPartType(item, part.member, index); ok && kind == part.partType {
					paths = append(paths, fmt.Sprintf("response.output[%d].%s[%d]", position, part.member, index))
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
		strings.HasPrefix(ev.Type, EventTypeResponseReasoningSummaryPartPrefix) || strings.HasPrefix(ev.Type, EventTypeResponseReasoningSummaryTextPrefix)) &&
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
