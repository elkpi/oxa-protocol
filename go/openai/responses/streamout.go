package responses

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
	"github.com/elkpi/oxa-protocol/go/v4/modelmap"
)

type streamOutputItemKind uint8

const (
	streamMessageOutputItem streamOutputItemKind = iota
	streamFunctionCallOutputItem
	streamReasoningOutputItem
	streamCustomCallOutputItem
	streamApplyPatchCallOutputItem
	streamApplyPatchResultOutputItem
	streamRedactedBlock
	streamEncryptedBlock
	streamWebSearchBlock
	streamCompactionBlock
)

// streamOutputItem retains one native Responses output-item lifecycle. A message
// item can receive consecutive text parts; a function-call item owns exactly one
// ToolUse block and is completed at that block's stop.
type streamOutputItem struct {
	kind             streamOutputItemKind
	id               string
	outputIndex      int
	summary          []OutputContent
	content          []OutputContent
	nextSummaryIndex int
	nextContentIndex int
	phase            string
	callID           string
	name             string
	namespace        string
	encrypted        string
}

type streamEncodeBlock struct {
	index            int
	kind             streamOutputItemKind
	contentIndex     int
	text             string
	textTail         strings.Builder
	toolInput        string
	fragments        []string
	signature        string
	reasoningContent bool
	// partSignatureLossSeen reports a part-level signature once per block;
	// later carriers in the same block are absorbed.
	partSignatureLossSeen bool
	applyPatchCall        *ir.ApplyPatchToolUseBlock
	applyPatchResult      *ir.ApplyPatchToolResultBlock
	citationLossSeen      bool
	webSearch             *OutputItem
	compaction            *OutputItem
}

// StreamEncoder incrementally converts an IR event stream into OpenAI
// Responses streaming events. It maintains one serial native output-item
// lifecycle: consecutive text parts share a message item, while every ToolUse
// block creates and completes its own function_call item.
type StreamEncoder struct {
	models        modelmap.Table
	terminalFacts bool
	citations     bool
	toolCalls     int

	id      string
	model   string
	started bool
	delta   bool
	done    bool

	nextBlockIndex           int
	nextOutputIndex          int
	nextMessageItem          int
	nextFunctionItem         int
	nextCustomItem           int
	nextApplyPatchCallItem   int
	nextApplyPatchResultItem int
	nextReasoningItem        int
	activeItem               *streamOutputItem
	activeBlock              *streamEncodeBlock
	completed                []OutputItem
	eventOrdinal             int
}

// NewStreamEncoder returns a Responses event-stream encoder. The variadic
// Options match the package conversion functions; WithModelMap applies to
// response.created and the terminal response envelope.
func NewStreamEncoder(opts ...Option) *StreamEncoder {
	o := newOptions(opts...)
	return &StreamEncoder{models: o.models, terminalFacts: o.terminalFacts, citations: o.citations}
}

// Apply pushes one IR event and emits its corresponding Responses event or
// events. The terminal response is emitted by MessageDelta, while MessageDone
// confirms the already-emitted terminal state.
func (e *StreamEncoder) Apply(ev ir.Event) ([]*StreamEvent, []ir.Loss, error) {
	if ev == nil {
		return nil, nil, fmt.Errorf("responses: nil event")
	}
	if e.done || (e.delta && !isMessageDone(ev)) {
		return nil, nil, fmt.Errorf("responses: event applied after stream termination (%T)", ev)
	}

	ordinal := e.eventOrdinal
	e.eventOrdinal++

	switch event := ev.(type) {
	case ir.MessageStart:
		if e.started {
			return nil, nil, fmt.Errorf("responses: duplicate MessageStart")
		}
		e.started = true
		e.id = event.ID
		e.model = e.models.Map(event.Model)
		return []*StreamEvent{{Type: EventTypeResponseCreated, Response: &Response{
			ID: e.id, Object: ObjectResponse, Status: StatusInProgress, Model: e.model, Output: []OutputItem{},
		}}}, nil, nil

	case ir.ContentBlockStart:
		if !e.started || e.activeBlock != nil || e.delta {
			return nil, nil, fmt.Errorf("responses: ContentBlockStart out of grammar order")
		}
		if event.Index != e.nextBlockIndex {
			return nil, nil, fmt.Errorf("responses: ContentBlockStart index %d, want %d", event.Index, e.nextBlockIndex)
		}
		if err := ir.ValidateBlockStandardFields(event.Block, fmt.Sprintf("events[%d].block", ordinal)); err != nil {
			return nil, nil, fmt.Errorf("responses: %w", err)
		}
		var (
			out    []*StreamEvent
			losses []ir.Loss
			err    error
		)
		switch block := event.Block.(type) {
		case ir.TextBlock:
			out, losses, err = e.startTextBlock(event.Index, block, ordinal)
		case ir.ThinkingBlock:
			out, losses, err = e.startThinkingBlock(event.Index, block, ordinal)
		case ir.EncryptedContentBlock:
			out, losses, err = e.startEncryptedBlock(event.Index, block)
		case ir.RedactedThinkingBlock:
			e.activeBlock = &streamEncodeBlock{
				index: event.Index,
				kind:  streamRedactedBlock,
			}
			losses = append(losses, loss(
				fmt.Sprintf("events[%d].block", ordinal), "type", ir.LossUnsupportedSemantic,
				"anthropic encrypted thinking replay state; the target face cannot preserve this block",
			))
			e.nextBlockIndex++
			return nil, losses, nil
		case ir.ApplyPatchToolUseBlock:
			out, losses, err = e.startApplyPatchCallBlock(event.Index, block)
		case ir.ApplyPatchToolResultBlock:
			out, losses, err = e.startApplyPatchResultBlock(event.Index, block)
		case ir.CustomToolUseBlock:
			out, losses, err = e.startCustomCallBlock(event.Index, block)
		case ir.ToolUseBlock:
			out, losses, err = e.startFunctionCallBlock(event.Index, block)
		case ir.WebSearchCallBlock:
			out, losses, err = e.startWebSearchBlock(event.Index, block)
		case ir.CompactionItemBlock:
			out, losses, err = e.startCompactionBlock(event.Index, block)
		default:
			return nil, nil, fmt.Errorf("responses: ContentBlockStart carries unsupported block %T", block)
		}
		if err != nil {
			return nil, nil, err
		}
		e.nextBlockIndex++
		return out, losses, nil

	case ir.ContentBlockDelta:
		if e.activeBlock == nil || event.Index != e.activeBlock.index {
			return nil, nil, fmt.Errorf("responses: ContentBlockDelta out of grammar order")
		}
		switch e.activeBlock.kind {
		case streamMessageOutputItem:
			switch d := event.Delta.(type) {
			case ir.TextDelta:
				e.activeBlock.textTail.WriteString(d.Text)
				return []*StreamEvent{{
					Type:         EventTypeResponseOutputTextDelta,
					ItemID:       e.activeItem.id,
					OutputIndex:  e.activeItem.outputIndex,
					ContentIndex: e.activeBlock.contentIndex,
					Delta:        d.Text,
				}}, nil, nil
			case ir.CitationDelta:
				if !e.activeBlock.citationLossSeen {
					e.activeBlock.citationLossSeen = true
					l := loss(
						fmt.Sprintf("events[%d].delta.citation", ordinal), "citations", ir.LossUnsupportedSemantic,
						"anthropic text citations; the target face cannot preserve source locations and replay metadata",
					)
					return nil, []ir.Loss{l}, nil
				}
				return nil, nil, nil
			case ir.SignatureDelta:
				return nil, e.partSignatureDeltaLoss(), nil
			default:
				return nil, nil, fmt.Errorf("responses: TextBlock received non-text delta %T", event.Delta)
			}
		case streamRedactedBlock:
			return nil, nil, fmt.Errorf("responses: RedactedThinkingBlock received unexpected delta %T", event.Delta)
		case streamEncryptedBlock:
			return nil, nil, fmt.Errorf("responses: EncryptedContentBlock received unexpected delta %T", event.Delta)
		case streamWebSearchBlock:
			return nil, nil, fmt.Errorf("responses: WebSearchCallBlock received unexpected delta %T", event.Delta)
		case streamCompactionBlock:
			return nil, nil, fmt.Errorf("responses: CompactionItemBlock received unexpected delta %T", event.Delta)
		case streamReasoningOutputItem:
			switch delta := event.Delta.(type) {
			case ir.ThinkingDelta:
				e.activeBlock.textTail.WriteString(delta.Text)
				eventType := EventTypeResponseReasoningSummaryTextDelta
				if e.activeBlock.reasoningContent {
					eventType = EventTypeResponseReasoningTextDelta
				}
				return []*StreamEvent{{
					Type:         eventType,
					ItemID:       e.activeItem.id,
					OutputIndex:  e.activeItem.outputIndex,
					ContentIndex: e.activeBlock.contentIndex,
					Delta:        delta.Text,
				}}, nil, nil
			case ir.SignatureDelta:
				if e.activeBlock.partSignatureLossSeen {
					return nil, nil, nil
				}
				e.activeBlock.partSignatureLossSeen = true
				return nil, []ir.Loss{{
					Path:   fmt.Sprintf("events[%d].delta", e.eventOrdinal-1),
					Field:  "signature",
					Reason: ir.LossUnmappedField,
					Detail: "Responses carries no signature delta in streaming reasoning",
				}}, nil
			default:
				return nil, nil, fmt.Errorf("responses: ThinkingBlock received non-thinking delta %T", event.Delta)
			}
		case streamApplyPatchCallOutputItem, streamApplyPatchResultOutputItem:
			return nil, nil, fmt.Errorf("responses: ApplyPatch block received unexpected delta")
		case streamCustomCallOutputItem:
			delta, ok := event.Delta.(ir.CustomToolInputDelta)
			if !ok {
				return nil, nil, fmt.Errorf("responses: custom call requires custom input delta")
			}
			fragment, err := unwrapStreamIRString(delta.Text)
			if err != nil {
				return nil, nil, err
			}
			e.activeBlock.fragments = append(e.activeBlock.fragments, fragment)
			return []*StreamEvent{{Type: EventTypeResponseCustomToolInputDelta, ItemID: e.activeItem.id, OutputIndex: e.activeItem.outputIndex, Delta: fragment}}, nil, nil
		case streamFunctionCallOutputItem:
			if _, ok := event.Delta.(ir.SignatureDelta); ok {
				return nil, e.partSignatureDeltaLoss(), nil
			}
			delta, ok := event.Delta.(ir.InputJSONDelta)
			if !ok {
				return nil, nil, fmt.Errorf("responses: ToolUseBlock received non-input-json delta %T", event.Delta)
			}
			fragment, err := unwrapStreamIRString(delta.PartialJSON)
			if err != nil {
				return nil, nil, fmt.Errorf("responses: InputJSONDelta partial_json: %w", err)
			}
			e.activeBlock.fragments = append(e.activeBlock.fragments, fragment)
			return []*StreamEvent{{
				Type:        EventTypeResponseFunctionCallArgsDelta,
				ItemID:      e.activeItem.id,
				OutputIndex: e.activeItem.outputIndex,
				Delta:       fragment,
			}}, nil, nil
		default:
			return nil, nil, fmt.Errorf("responses: unknown active block kind")
		}

	case ir.ContentBlockStop:
		if e.activeBlock == nil || event.Index != e.activeBlock.index {
			return nil, nil, fmt.Errorf("responses: ContentBlockStop out of grammar order")
		}
		switch e.activeBlock.kind {
		case streamRedactedBlock, streamEncryptedBlock:
			e.activeBlock = nil
			return nil, nil, nil
		case streamWebSearchBlock:
			return e.stopWebSearchBlock()
		case streamCompactionBlock:
			return e.stopCompactionBlock()
		case streamMessageOutputItem:
			return e.stopTextBlock()
		case streamReasoningOutputItem:
			return e.stopThinkingBlock()
		case streamApplyPatchCallOutputItem:
			return e.stopApplyPatchCallBlock()
		case streamApplyPatchResultOutputItem:
			return e.stopApplyPatchResultBlock()
		case streamCustomCallOutputItem:
			return e.stopCustomCallBlock()
		case streamFunctionCallOutputItem:
			return e.stopFunctionCallBlock()
		default:
			return nil, nil, fmt.Errorf("responses: unknown active block kind")
		}

	case ir.MessageDelta:
		// Build and fully validate the terminal event before mutating any
		// state, so a rejected event — grammar order, usage shape, counts,
		// derived total, or stop reason — leaves no partial output, rolls the
		// loss ordinal back, and can be retried (spec/20 §2.2).
		if !e.started || e.activeBlock != nil || e.delta {
			e.eventOrdinal--
			return nil, nil, fmt.Errorf("responses: MessageDelta out of grammar order")
		}
		terminal, losses, err := e.terminal(event)
		if err != nil {
			e.eventOrdinal--
			return nil, nil, err
		}
		if e.citations && len(event.Citations) > 0 {
			for k, citation := range event.Citations {
				if err := ir.ValidateWebCitation(citation); err != nil {
					e.eventOrdinal--
					return nil, nil, err
				}
				losses = append(losses, loss(
					fmt.Sprintf("events[%d].delta.citations[%d]", ordinal, k), "citations", ir.LossUnsupportedSemantic,
					"Responses streaming cannot attach citations after the text block closed",
				))
			}
		}
		if event.Resumption != nil {
			if err := ir.ValidateResumption(event.Resumption); err != nil {
				e.eventOrdinal--
				return nil, nil, fmt.Errorf("responses: %w", err)
			}
			losses = append(losses, loss("stop_details.resumption", "resumption", ir.LossUnsupportedSemantic, ir.ResumptionLossDetail))
		}
		if terminal == nil {
			e.delta = true
			return nil, losses, nil
		}
		var out []*StreamEvent
		if e.activeItem != nil {
			switch e.activeItem.kind {
			case streamMessageOutputItem:
				out = append(out, e.closeMessageItem())
			case streamReasoningOutputItem:
				out = append(out, e.closeReasoningItem())
			case streamWebSearchBlock:
				e.eventOrdinal--
				return nil, nil, fmt.Errorf("responses: MessageDelta before web_search_call block stop")
			case streamCompactionBlock:
				e.eventOrdinal--
				return nil, nil, fmt.Errorf("responses: MessageDelta before compaction block stop")
			default:
				e.eventOrdinal--
				return nil, nil, fmt.Errorf("responses: MessageDelta with an uncompleted function_call item")
			}
		}
		terminal.Response.Output = make([]OutputItem, len(e.completed))
		copy(terminal.Response.Output, e.completed)
		e.delta = true
		out = append(out, terminal)
		return out, losses, nil

	case ir.MessageDone:
		if !e.delta {
			return nil, nil, fmt.Errorf("responses: MessageDone out of grammar order")
		}
		e.done = true
		return nil, nil, nil
	default:
		return nil, nil, fmt.Errorf("responses: unknown event %T", ev)
	}
}

// partSignatureDeltaLoss reports a signature_delta on the active text or
// tool_use block once; later carriers in the same block are absorbed.
func (e *StreamEncoder) partSignatureDeltaLoss() []ir.Loss {
	if e.activeBlock.partSignatureLossSeen {
		return nil
	}
	e.activeBlock.partSignatureLossSeen = true
	return []ir.Loss{partSignatureLoss(fmt.Sprintf("events[%d].delta", e.eventOrdinal-1))}
}

func (e *StreamEncoder) startTextBlock(index int, block ir.TextBlock, ordinal int) ([]*StreamEvent, []ir.Loss, error) {
	var out []*StreamEvent
	if e.activeItem != nil {
		switch e.activeItem.kind {
		case streamReasoningOutputItem:
			out = append(out, e.closeReasoningItem())
		case streamMessageOutputItem:
			if e.activeItem.phase != block.Phase {
				out = append(out, e.closeMessageItem())
			}
		default:
			return nil, nil, fmt.Errorf("responses: TextBlock cannot open before the active function_call item completes")
		}
	}
	if e.activeItem == nil {
		item, added := e.openMessageItem(block.Phase)
		e.activeItem = item
		out = append(out, added)
	}
	contentIndex := e.activeItem.nextContentIndex
	e.activeItem.nextContentIndex++
	part := OutputContent{Type: PartTypeOutputText, Text: block.Text, Annotations: []json.RawMessage{}}
	e.activeItem.content = append(e.activeItem.content, part)
	e.activeBlock = &streamEncodeBlock{
		index: index, kind: streamMessageOutputItem, contentIndex: contentIndex, text: block.Text,
	}
	out = append(out, &StreamEvent{
		Type:         EventTypeResponseContentPartAdded,
		ItemID:       e.activeItem.id,
		OutputIndex:  e.activeItem.outputIndex,
		ContentIndex: contentIndex,
		Part:         &part,
	})
	var losses []ir.Loss
	if block.Signature != "" {
		e.activeBlock.partSignatureLossSeen = true
		losses = append(losses, partSignatureLoss(fmt.Sprintf("events[%d].block", e.eventOrdinal-1)))
	}
	if len(block.Citations) > 0 {
		e.activeBlock.citationLossSeen = true
		losses = append(losses, loss(
			fmt.Sprintf("events[%d].block.citations", e.eventOrdinal-1), "citations", ir.LossUnsupportedSemantic,
			"anthropic text citations; the target face cannot preserve source locations and replay metadata",
		))
	}
	return out, losses, nil
}

func (e *StreamEncoder) startThinkingBlock(index int, block ir.ThinkingBlock, ordinal int) ([]*StreamEvent, []ir.Loss, error) {
	var out []*StreamEvent
	if e.activeItem != nil {
		switch e.activeItem.kind {
		case streamMessageOutputItem:
			out = append(out, e.closeMessageItem())
		case streamReasoningOutputItem:
			// reasoning item remains active
		default:
			return nil, nil, fmt.Errorf("responses: ThinkingBlock cannot open before the active function_call item completes")
		}
	}
	if e.activeItem == nil {
		item, added := e.openReasoningItem()
		e.activeItem = item
		out = append(out, added)
	}
	reasoningContent := block.Kind == ir.ThinkingKindReasoningText
	var contentIndex int
	var part OutputContent
	var partAdded *StreamEvent
	if reasoningContent {
		contentIndex = e.activeItem.nextContentIndex
		e.activeItem.nextContentIndex++
		part = OutputContent{Type: PartTypeReasoningText, Text: block.Thinking}
		e.activeItem.content = append(e.activeItem.content, part)
		partAdded = &StreamEvent{
			Type:         EventTypeResponseContentPartAdded,
			ItemID:       e.activeItem.id,
			OutputIndex:  e.activeItem.outputIndex,
			ContentIndex: contentIndex,
			Part:         &part,
		}
	} else {
		contentIndex = e.activeItem.nextSummaryIndex
		e.activeItem.nextSummaryIndex++
		part = OutputContent{Type: PartTypeOutputText, Text: block.Thinking, Annotations: []json.RawMessage{}}
		e.activeItem.summary = append(e.activeItem.summary, part)
		partAdded = &StreamEvent{
			Type:         EventTypeResponseReasoningSummaryPartAdded,
			ItemID:       e.activeItem.id,
			OutputIndex:  e.activeItem.outputIndex,
			ContentIndex: contentIndex,
			Part:         &part,
		}
	}
	e.activeBlock = &streamEncodeBlock{
		index:            index,
		kind:             streamReasoningOutputItem,
		contentIndex:     contentIndex,
		text:             block.Thinking,
		signature:        block.Signature,
		reasoningContent: reasoningContent,
	}
	var losses []ir.Loss
	if block.Signature != "" {
		e.activeBlock.partSignatureLossSeen = true
		losses = append(losses, partSignatureLoss(fmt.Sprintf("events[%d].block", ordinal)))
	}
	out = append(out, partAdded)
	return out, losses, nil
}

func (e *StreamEncoder) startFunctionCallBlock(index int, block ir.ToolUseBlock) ([]*StreamEvent, []ir.Loss, error) {
	if block.ID == "" || block.Name == "" {
		return nil, nil, fmt.Errorf("responses: ToolUseBlock requires nonempty ID and name")
	}
	input, err := unwrapStreamIRString(block.Input)
	if err != nil {
		return nil, nil, fmt.Errorf("responses: ToolUseBlock input: %w", err)
	}
	var out []*StreamEvent
	if e.activeItem != nil {
		switch e.activeItem.kind {
		case streamMessageOutputItem:
			out = append(out, e.closeMessageItem())
		case streamReasoningOutputItem:
			out = append(out, e.closeReasoningItem())
		default:
			return nil, nil, fmt.Errorf("responses: ToolUseBlock cannot open before the active function_call item completes")
		}
	}
	item, added := e.openFunctionCallItem(block.ID, block.Name)
	e.activeItem = item
	e.activeBlock = &streamEncodeBlock{
		index: index, kind: streamFunctionCallOutputItem, toolInput: input,
	}
	e.toolCalls++
	if block.Signature != "" {
		e.activeBlock.partSignatureLossSeen = true
		return append(out, added), []ir.Loss{partSignatureLoss(fmt.Sprintf("events[%d].block", e.eventOrdinal-1))}, nil
	}
	return append(out, added), nil, nil
}

func (b *streamEncodeBlock) fullText() string {
	if b.textTail.Len() == 0 {
		return b.text
	}
	return b.text + b.textTail.String()
}

func (e *StreamEncoder) stopTextBlock() ([]*StreamEvent, []ir.Loss, error) {
	if e.activeItem == nil || e.activeItem.kind != streamMessageOutputItem {
		return nil, nil, fmt.Errorf("responses: text block without an active message item")
	}
	block := e.activeBlock
	fullText := block.fullText()
	e.activeItem.content[block.contentIndex].Text = fullText
	part := e.activeItem.content[block.contentIndex]
	e.activeBlock = nil
	return []*StreamEvent{
		{
			Type:         EventTypeResponseOutputTextDone,
			ItemID:       e.activeItem.id,
			OutputIndex:  e.activeItem.outputIndex,
			ContentIndex: block.contentIndex,
			Text:         fullText,
		},
		{
			Type:         EventTypeResponseContentPartDone,
			ItemID:       e.activeItem.id,
			OutputIndex:  e.activeItem.outputIndex,
			ContentIndex: block.contentIndex,
			Part:         &part,
		},
	}, nil, nil
}

func (e *StreamEncoder) stopThinkingBlock() ([]*StreamEvent, []ir.Loss, error) {
	if e.activeItem == nil || e.activeItem.kind != streamReasoningOutputItem {
		return nil, nil, fmt.Errorf("responses: thinking block without an active reasoning item")
	}
	block := e.activeBlock
	fullText := block.fullText()
	if block.reasoningContent {
		e.activeItem.content[block.contentIndex].Text = fullText
		part := e.activeItem.content[block.contentIndex]
		e.activeBlock = nil
		return []*StreamEvent{
			{
				Type:         EventTypeResponseReasoningTextDone,
				ItemID:       e.activeItem.id,
				OutputIndex:  e.activeItem.outputIndex,
				ContentIndex: block.contentIndex,
				Text:         fullText,
			},
			{
				Type:         EventTypeResponseContentPartDone,
				ItemID:       e.activeItem.id,
				OutputIndex:  e.activeItem.outputIndex,
				ContentIndex: block.contentIndex,
				Part:         &part,
			},
		}, nil, nil
	}
	e.activeItem.summary[block.contentIndex].Text = fullText
	part := e.activeItem.summary[block.contentIndex]
	e.activeBlock = nil
	return []*StreamEvent{
		{
			Type:         EventTypeResponseReasoningSummaryPartDone,
			ItemID:       e.activeItem.id,
			OutputIndex:  e.activeItem.outputIndex,
			ContentIndex: block.contentIndex,
			Part:         &part,
		},
	}, nil, nil
}

func (e *StreamEncoder) stopFunctionCallBlock() ([]*StreamEvent, []ir.Loss, error) {
	if e.activeItem == nil || e.activeItem.kind != streamFunctionCallOutputItem {
		return nil, nil, fmt.Errorf("responses: tool block without an active function_call item")
	}
	block := e.activeBlock
	var out []*StreamEvent
	if len(block.fragments) == 0 {
		block.fragments = append(block.fragments, block.toolInput)
		out = append(out, &StreamEvent{
			Type:        EventTypeResponseFunctionCallArgsDelta,
			ItemID:      e.activeItem.id,
			OutputIndex: e.activeItem.outputIndex,
			Delta:       block.toolInput,
		})
	}
	arguments := strings.Join(block.fragments, "")
	if arguments != block.toolInput {
		return nil, nil, fmt.Errorf("responses: ToolUseBlock input does not equal concatenated InputJSONDelta fragments")
	}
	completed := OutputItem{
		ID: e.activeItem.id, Type: ItemTypeFunctionCall, Status: StatusCompleted,
		CallID: e.activeItem.callID, Name: e.activeItem.name, Namespace: e.activeItem.namespace, Arguments: arguments,
	}
	out = append(out,
		&StreamEvent{
			Type:        EventTypeResponseFunctionCallArgsDone,
			ItemID:      e.activeItem.id,
			OutputIndex: e.activeItem.outputIndex,
			CallID:      e.activeItem.callID,
			Name:        e.activeItem.name,
			Arguments:   arguments,
		},
		&StreamEvent{Type: EventTypeResponseOutputItemDone, OutputIndex: e.activeItem.outputIndex, Item: &completed},
	)
	e.completed = append(e.completed, completed)
	e.activeBlock = nil
	e.activeItem = nil
	return out, nil, nil
}

func (e *StreamEncoder) openMessageItem(phase string) (*streamOutputItem, *StreamEvent) {
	id := streamGeneratedItemID("msg", e.nextMessageItem)
	e.nextMessageItem++
	item := &streamOutputItem{
		kind: streamMessageOutputItem, id: id, outputIndex: e.nextOutputIndex, phase: phase,
	}
	e.nextOutputIndex++
	return item, &StreamEvent{Type: EventTypeResponseOutputItemAdded, OutputIndex: item.outputIndex, Item: &OutputItem{
		ID: item.id, Type: ItemTypeMessage, Status: StatusInProgress, Role: RoleAssistant, Content: []OutputContent{}, Phase: phasePtr(phase),
	}}
}

func (e *StreamEncoder) openFunctionCallItem(callID, name string) (*streamOutputItem, *StreamEvent) {
	id := streamGeneratedItemID("fc", e.nextFunctionItem)
	e.nextFunctionItem++
	rawName := name
	namespace := ""
	if dotIdx := strings.Index(name, "."); dotIdx > 0 {
		namespace = name[:dotIdx]
		rawName = name[dotIdx+1:]
	}
	item := &streamOutputItem{
		kind: streamFunctionCallOutputItem, id: id, outputIndex: e.nextOutputIndex, callID: callID, name: rawName, namespace: namespace,
	}
	e.nextOutputIndex++
	return item, &StreamEvent{Type: EventTypeResponseOutputItemAdded, OutputIndex: item.outputIndex, Item: &OutputItem{
		ID: item.id, Type: ItemTypeFunctionCall, Status: StatusInProgress, CallID: callID, Name: rawName, Namespace: namespace, Arguments: "",
	}}
}

func (e *StreamEncoder) closeMessageItem() *StreamEvent {
	outputIndex := e.activeItem.outputIndex
	completed := OutputItem{
		ID: e.activeItem.id, Type: ItemTypeMessage, Status: StatusCompleted, Role: RoleAssistant,
		Content: append([]OutputContent(nil), e.activeItem.content...), Phase: phasePtr(e.activeItem.phase),
	}
	e.completed = append(e.completed, completed)
	e.activeItem = nil
	return &StreamEvent{Type: EventTypeResponseOutputItemDone, OutputIndex: outputIndex, Item: &completed}
}

func (e *StreamEncoder) openReasoningItem() (*streamOutputItem, *StreamEvent) {
	id := streamGeneratedItemID("rs", e.nextReasoningItem)
	e.nextReasoningItem++
	item := &streamOutputItem{
		kind: streamReasoningOutputItem, id: id, outputIndex: e.nextOutputIndex,
	}
	e.nextOutputIndex++
	return item, &StreamEvent{Type: EventTypeResponseOutputItemAdded, OutputIndex: item.outputIndex, Item: &OutputItem{
		ID: item.id, Type: ItemTypeReasoning, Status: StatusInProgress, Summary: []OutputContent{},
	}}
}

func (e *StreamEncoder) closeReasoningItem() *StreamEvent {
	outputIndex := e.activeItem.outputIndex
	completed := OutputItem{
		ID: e.activeItem.id, Type: ItemTypeReasoning, Status: StatusCompleted,
		Summary:          append([]OutputContent(nil), e.activeItem.summary...),
		Content:          append([]OutputContent(nil), e.activeItem.content...),
		EncryptedContent: e.activeItem.encrypted,
	}
	e.completed = append(e.completed, completed)
	e.activeItem = nil
	return &StreamEvent{Type: EventTypeResponseOutputItemDone, OutputIndex: outputIndex, Item: &completed}
}

func streamGeneratedItemID(prefix string, ordinal int) string {
	return fmt.Sprintf("%s_abc%03d", prefix, 123+333*ordinal)
}

// unwrapStreamIRString validates and unwraps only the outer IR raw JSON string
// token. The returned payload remains opaque function argument text.
func unwrapStreamIRString(raw json.RawMessage) (string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed[0] != '"' {
		return "", fmt.Errorf("IR token is not a JSON string")
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", err
	}
	return value, nil
}

func (e *StreamEncoder) terminal(delta ir.MessageDelta) (*StreamEvent, []ir.Loss, error) {
	usage, err := encodeUsage(delta.Usage)
	if err != nil {
		return nil, nil, err
	}
	response := &Response{
		ID: e.id, Object: ObjectResponse, Model: e.model, Output: []OutputItem{},
		Usage: usage,
	}
	if e.terminalFacts && delta.Terminal != nil {
		if err := ir.ValidateTerminal(delta.Terminal, delta.StopReason); err != nil {
			return nil, nil, err
		}
		switch delta.Terminal.Category {
		case ir.TerminalRequiresAction:
			if e.toolCalls == 0 {
				return nil, nil, fmt.Errorf("responses: requires_action terminal has no retained call")
			}
		case ir.TerminalIncomplete:
			if delta.Terminal.Native != "max_output_tokens" && delta.Terminal.Native != "content_filter" {
				return nil, []ir.Loss{ir.TerminalNotEncodableLoss(delta.Terminal)}, nil
			}
			response.Status = StatusIncomplete
			response.IncompleteDetails = &IncompleteWire{Reason: delta.Terminal.Native}
			return &StreamEvent{Type: EventTypeResponseIncomplete, Response: response}, nil, nil
		case ir.TerminalFailed:
			response.Status = StatusFailed
			return &StreamEvent{Type: EventTypeResponseFailed, Response: response}, nil, nil
		case ir.TerminalCancelled, ir.TerminalBudgetExceeded:
			return nil, []ir.Loss{ir.TerminalNotEncodableLoss(delta.Terminal)}, nil
		}
	}
	switch delta.StopReason {
	case ir.StopEndTurn, ir.StopToolUse:
		response.Status = StatusCompleted
		return &StreamEvent{Type: EventTypeResponseCompleted, Response: response}, nil, nil
	case ir.StopMaxTokens:
		response.Status = StatusIncomplete
		response.IncompleteDetails = &IncompleteWire{Reason: IncompleteReasonMaxOutputTokens}
		return &StreamEvent{Type: EventTypeResponseIncomplete, Response: response}, nil, nil
	case ir.StopRefusal:
		response.Status = StatusFailed
		response.Error = &ErrorWire{Code: ErrorCodeRefusal}
		return &StreamEvent{Type: EventTypeResponseFailed, Response: response}, nil, nil
	case ir.StopSequence:
		response.Status = StatusCompleted
		return &StreamEvent{Type: EventTypeResponseCompleted, Response: response}, []ir.Loss{{
			Field:  "stop_sequence",
			Reason: ir.LossUnmappedValue,
			Detail: "Responses status carries no stop-sequence identity; the matched IR stop sequence is lost",
		}}, nil
	default:
		return nil, nil, fmt.Errorf("responses: stop reason %q has no Responses equivalent", delta.StopReason)
	}
}

func isMessageDone(ev ir.Event) bool {
	_, ok := ev.(ir.MessageDone)
	return ok
}

func (e *StreamEncoder) startEncryptedBlock(index int, block ir.EncryptedContentBlock) ([]*StreamEvent, []ir.Loss, error) {
	if block.Data == "" {
		return nil, nil, fmt.Errorf("responses: encrypted_content data is required")
	}
	var out []*StreamEvent
	if e.activeItem != nil && e.activeItem.kind == streamMessageOutputItem {
		out = append(out, e.closeMessageItem())
	}
	if e.activeItem != nil && e.activeItem.kind != streamReasoningOutputItem {
		return nil, nil, fmt.Errorf("responses: encrypted_content cannot open before the active item completes")
	}
	if e.activeItem != nil && e.activeItem.encrypted != "" {
		out = append(out, e.closeReasoningItem())
	}
	if e.activeItem == nil {
		item, added := e.openReasoningItem()
		e.activeItem = item
		out = append(out, added)
	}
	e.activeItem.encrypted = block.Data
	e.activeBlock = &streamEncodeBlock{index: index, kind: streamEncryptedBlock}
	return out, nil, nil
}

func (e *StreamEncoder) startWebSearchBlock(index int, block ir.WebSearchCallBlock) ([]*StreamEvent, []ir.Loss, error) {
	item, err := encodeWebSearchCall(block, fmt.Sprintf("events[%d].block", index))
	if err != nil {
		return nil, nil, err
	}
	var out []*StreamEvent
	if e.activeItem != nil {
		switch e.activeItem.kind {
		case streamMessageOutputItem:
			out = append(out, e.closeMessageItem())
		case streamReasoningOutputItem:
			out = append(out, e.closeReasoningItem())
		default:
			return nil, nil, fmt.Errorf("responses: web_search_call cannot open before the active item completes")
		}
	}
	wire := &OutputItem{Type: item.Type, ID: item.ID, Status: item.Status, Action: item.Action, Extra: item.Extra}
	e.activeItem = &streamOutputItem{kind: streamWebSearchBlock, id: item.ID, outputIndex: e.nextOutputIndex}
	e.nextOutputIndex++
	e.activeBlock = &streamEncodeBlock{index: index, kind: streamWebSearchBlock, webSearch: wire}
	out = append(out, &StreamEvent{Type: EventTypeResponseOutputItemAdded, OutputIndex: e.activeItem.outputIndex, Item: wire})
	return out, nil, nil
}

func (e *StreamEncoder) stopWebSearchBlock() ([]*StreamEvent, []ir.Loss, error) {
	if e.activeItem == nil || e.activeBlock == nil || e.activeBlock.webSearch == nil {
		return nil, nil, fmt.Errorf("responses: web_search_call stop without an active item")
	}
	done := *e.activeBlock.webSearch
	e.completed = append(e.completed, done)
	outputIndex := e.activeItem.outputIndex
	e.activeItem = nil
	e.activeBlock = nil
	return []*StreamEvent{{Type: EventTypeResponseOutputItemDone, OutputIndex: outputIndex, Item: &done}}, nil, nil
}

func (e *StreamEncoder) startCompactionBlock(index int, block ir.CompactionItemBlock) ([]*StreamEvent, []ir.Loss, error) {
	if block.EncryptedContent == "" {
		return nil, nil, fmt.Errorf("responses: compaction item encrypted_content is required")
	}
	var out []*StreamEvent
	if e.activeItem != nil {
		switch e.activeItem.kind {
		case streamMessageOutputItem:
			out = append(out, e.closeMessageItem())
		case streamReasoningOutputItem:
			out = append(out, e.closeReasoningItem())
		default:
			return nil, nil, fmt.Errorf("responses: compaction cannot open before the active item completes")
		}
	}
	id := block.ID
	if id == "" {
		id = "cmp_abc123"
	}
	wire := &OutputItem{Type: ItemTypeCompaction, ID: id, EncryptedContent: block.EncryptedContent, CreatedBy: block.CreatedBy}
	e.activeItem = &streamOutputItem{kind: streamCompactionBlock, id: id, outputIndex: e.nextOutputIndex}
	e.nextOutputIndex++
	e.activeBlock = &streamEncodeBlock{index: index, kind: streamCompactionBlock, compaction: wire}
	out = append(out, &StreamEvent{Type: EventTypeResponseOutputItemAdded, OutputIndex: e.activeItem.outputIndex, Item: wire})
	return out, nil, nil
}

func (e *StreamEncoder) stopCompactionBlock() ([]*StreamEvent, []ir.Loss, error) {
	if e.activeItem == nil || e.activeBlock == nil || e.activeBlock.compaction == nil {
		return nil, nil, fmt.Errorf("responses: compaction stop without an active item")
	}
	done := *e.activeBlock.compaction
	e.completed = append(e.completed, done)
	outputIndex := e.activeItem.outputIndex
	e.activeItem = nil
	e.activeBlock = nil
	return []*StreamEvent{{Type: EventTypeResponseOutputItemDone, OutputIndex: outputIndex, Item: &done}}, nil, nil
}
