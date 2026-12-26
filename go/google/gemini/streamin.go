package gemini

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// StreamDecoder incrementally converts Gemini response chunks into IR events
// (spec/18 §7, N-S-12).
type StreamDecoder struct {
	signatures *ir.SignatureCollector
	o          *options

	id, model string
	started   bool
	done      bool
	flushed   bool
	nextIndex int
	openIndex int
	openKind  string // text | thinking | none
	sawDelta  bool

	bufferedCalls []bufferedCall
	skippedCalls  map[string]bool
	usedCallIDs   map[string]bool
	usage         ir.Usage
	losses        []ir.Loss
	lossSeen      map[string]bool
	// setAdds journals each member added to the sets above, oldest first.
	setAdds         []stringSetAdd
	pendingMetadata []pendingCitationMetadata
	textBlockSeen   bool
	streamText      []byte
}

type bufferedCall struct {
	call ir.ToolUseBlock
}

// SignatureBindings returns a snapshot of bindings for closed IR blocks.
func (d *StreamDecoder) SignatureBindings() []ir.SignatureBinding {
	return d.signatures.Bindings()
}

// NewStreamDecoder returns a decoder for Gemini stream chunks.
func NewStreamDecoder(opts ...Option) *StreamDecoder {
	o := newOptions(opts...)
	return &StreamDecoder{signatures: o.signatures.Collector(ir.SignatureOriginGenerateContent), o: o, lossSeen: map[string]bool{}, skippedCalls: map[string]bool{}, usedCallIDs: map[string]bool{}}
}

// Feed pushes one parsed GenerateContentResponse chunk.
func (d *StreamDecoder) Feed(chunk *Response) ([]ir.Event, error) {
	events, err := d.feed(chunk)
	if err == nil {
		d.signatures.Observe(events)
	}
	return events, err
}

// geminiSet names one of the decoder's string sets.
type geminiSet uint8

const (
	setSkippedCalls geminiSet = iota
	setUsedCallIDs
	setLossSeen
)

// stringSetAdd is one member added to one of the decoder's sets.
type stringSetAdd struct {
	set geminiSet
	key string
}

// addToSet adds key to set and journals it so a later restore can undo it.
func (d *StreamDecoder) addToSet(set geminiSet, key string) {
	d.setFor(set)[key] = true
	d.setAdds = append(d.setAdds, stringSetAdd{set: set, key: key})
}

func (d *StreamDecoder) setFor(set geminiSet) map[string]bool {
	switch set {
	case setSkippedCalls:
		return d.skippedCalls
	case setUsedCallIDs:
		return d.usedCallIDs
	default:
		return d.lossSeen
	}
}

// geminiSnapshot holds the mutable decoder state one chunk may change
// (spec/20 §2.6: a failed feed commits nothing).
type geminiSnapshot struct {
	id, model            string
	started, done        bool
	nextIndex, openIndex int
	openKind             string
	sawDelta             bool
	bufferedCalls        []bufferedCall
	// The decoder's sets only ever gain members, so the snapshot does not
	// copy them: it records how much of the decoder's journal of additions
	// already existed, and restore undoes the additions after that point.
	setAddsLen         int
	usage              ir.Usage
	lossesLen          int
	pendingMetadataLen int
	textBlockSeen      bool
	streamTextLen      int
}

func (d *StreamDecoder) snapshot() geminiSnapshot {
	buffered := make([]bufferedCall, len(d.bufferedCalls))
	copy(buffered, d.bufferedCalls)
	return geminiSnapshot{
		id: d.id, model: d.model,
		started: d.started, done: d.done,
		nextIndex: d.nextIndex, openIndex: d.openIndex,
		openKind: d.openKind, sawDelta: d.sawDelta,
		bufferedCalls:      buffered,
		setAddsLen:         len(d.setAdds),
		usage:              d.usage,
		lossesLen:          len(d.losses),
		pendingMetadataLen: len(d.pendingMetadata),
		textBlockSeen:      d.textBlockSeen,
		streamTextLen:      len(d.streamText),
	}
}

func cloneStringSet(source map[string]bool) map[string]bool {
	out := make(map[string]bool, len(source))
	for key, value := range source {
		out[key] = value
	}
	return out
}

func (d *StreamDecoder) restore(s geminiSnapshot) {
	d.id, d.model = s.id, s.model
	d.started, d.done = s.started, s.done
	d.nextIndex, d.openIndex = s.nextIndex, s.openIndex
	d.openKind, d.sawDelta = s.openKind, s.sawDelta
	d.bufferedCalls = s.bufferedCalls
	for _, add := range d.setAdds[s.setAddsLen:] {
		delete(d.setFor(add.set), add.key)
	}
	for i := s.setAddsLen; i < len(d.setAdds); i++ {
		d.setAdds[i] = stringSetAdd{}
	}
	d.setAdds = d.setAdds[:s.setAddsLen]
	d.usage = s.usage
	d.losses = d.losses[:s.lossesLen]
	d.pendingMetadata = d.pendingMetadata[:s.pendingMetadataLen]
	d.textBlockSeen = s.textBlockSeen
	d.streamText = d.streamText[:s.streamTextLen]
}

// feed pushes one chunk. A chunk whose processing fails commits nothing:
// buffered calls, identities, and losses roll back so the caller can
// correct and retry (spec/20 §2.6).
func (d *StreamDecoder) feed(chunk *Response) ([]ir.Event, error) {
	if d.done {
		return nil, fmt.Errorf("gemini: chunk after message_done")
	}
	if d.flushed {
		return nil, fmt.Errorf("gemini: chunk after Flush")
	}
	if d.started && (chunk.ResponseID != d.id || d.o.models.Map(chunk.ModelVersion) != d.model) {
		return nil, fmt.Errorf("gemini: chunk identity changed")
	}
	// Validate usage before mutating stream state so a rejected chunk can be
	// retried (spec/18 §7, spec/20 N-S-1).
	var usage *ir.Usage
	var usageLosses []ir.Loss
	if chunk.UsageMetadata != nil {
		decoded, losses, err := decodeUsage(chunk.UsageMetadata)
		if err != nil {
			return nil, err
		}
		usage = &decoded
		usageLosses = losses
	}
	// The first chunk and a terminal chunk are transactional; a rejected
	// non-terminal chunk after the first requires the caller to discard the
	// stream (spec/20 §2.2).
	if !d.started || isTerminalGeminiChunk(chunk) {
		starting := !d.started
		next := d.transactionCopy()
		rest, err := next.process(chunk, usage, usageLosses)
		if err != nil {
			return nil, err
		}
		if starting {
			id := chunk.ResponseID
			model := d.o.models.Map(chunk.ModelVersion)
			next.started = true
			next.id = id
			next.model = model
			*d = *next
			events := make([]ir.Event, 0, len(rest)+1)
			events = append(events, ir.MessageStart{ID: id, Model: model})
			return append(events, rest...), nil
		}
		*d = *next
		return rest, nil
	}
	// A rejected non-terminal chunk commits nothing: roll back so the caller
	// can correct and retry (spec/20 §2.6).
	s := d.snapshot()
	events, err := d.process(chunk, usage, usageLosses)
	if err != nil {
		d.restore(s)
		return nil, err
	}
	return events, nil
}

func isTerminalGeminiChunk(chunk *Response) bool {
	if len(chunk.Candidates) == 0 {
		return chunk.PromptFeedback != nil && chunk.PromptFeedback.BlockReason != ""
	}
	return chunk.Candidates[0].FinishReason != ""
}

func cloneBoolMap(in map[string]bool) map[string]bool {
	out := make(map[string]bool, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func (d *StreamDecoder) transactionCopy() *StreamDecoder {
	next := *d
	next.bufferedCalls = append([]bufferedCall(nil), d.bufferedCalls...)
	next.skippedCalls = cloneBoolMap(d.skippedCalls)
	next.usedCallIDs = cloneBoolMap(d.usedCallIDs)
	next.losses = append([]ir.Loss(nil), d.losses...)
	next.lossSeen = cloneBoolMap(d.lossSeen)
	// The copy has its own sets, so it must not share the journal that undoes
	// additions to the original's sets.
	next.setAdds = append([]stringSetAdd(nil), d.setAdds...)
	next.streamText = append([]byte(nil), d.streamText...)
	return &next
}

// FeedJSON parses a chunk and pushes it.
func (d *StreamDecoder) FeedJSON(raw []byte) ([]ir.Event, error) {
	chunk, simple, err := decodeSimpleGeminiResponse(raw)
	if err != nil {
		return nil, err
	}
	if !simple {
		if err := ir.RejectDuplicateObjectKeys(raw); err != nil {
			return nil, err
		}
		masked, err := maskExtraCandidates(raw)
		if err != nil {
			return nil, fmt.Errorf("gemini: chunk: %w", err)
		}
		if err := chunk.UnmarshalJSON(masked); err != nil {
			return nil, fmt.Errorf("gemini: chunk: %w", err)
		}
	}
	before := len(d.losses)
	events, err := d.Feed(&chunk)
	if err == nil {
		ir.OrderJSONLosses(raw, d.losses[before:])
	}
	return events, err
}

func (d *StreamDecoder) process(chunk *Response, usageUpdate *ir.Usage, usageLosses []ir.Loss) ([]ir.Event, error) {
	var events []ir.Event
	if chunk.PromptFeedback != nil && chunk.PromptFeedback.BlockReason != "" && len(chunk.Candidates) == 0 {
		if usageUpdate != nil {
			d.usage = *usageUpdate
		}
		for _, l := range usageLosses {
			d.add(l)
		}
		d.addLoss("promptFeedback.blockReason", "blockReason", ir.LossDegraded,
			"promptFeedback block reason degrades to refusal")
		for _, l := range safetyRatingLosses("promptFeedback.safetyRatings", chunk.PromptFeedback.SafetyRatings) {
			d.add(l)
		}
		events = append(events, d.openEvents()...)
		events = append(events, ir.MessageDelta{StopReason: ir.StopRefusal, Usage: d.usage})
		events = append(events, ir.MessageDone{})
		d.done = true
		return events, nil
	}
	if usageUpdate != nil {
		d.usage = *usageUpdate
	}
	for _, l := range usageLosses {
		d.add(l)
	}
	if len(chunk.Candidates) == 0 {
		return events, nil
	}
	for i := 1; i < len(chunk.Candidates); i++ {
		d.addLoss(fmt.Sprintf("candidates[%d]", i), "type", ir.LossUnsupportedSemantic,
			"additional candidates are not represented")
	}
	candidate := &chunk.Candidates[0]
	if d.o.citations && (len(bytes.TrimSpace(candidate.GroundingMetadata)) > 0 || len(bytes.TrimSpace(candidate.CitationMetadata)) > 0) {
		d.pendingMetadata = append(d.pendingMetadata, pendingCitationMetadata{
			grounding: append(json.RawMessage(nil), candidate.GroundingMetadata...),
			citation:  append(json.RawMessage(nil), candidate.CitationMetadata...),
		})
	}
	if candidate.Content != nil {
		for j := range candidate.Content.Parts {
			partEvents, err := d.part(&candidate.Content.Parts[j], j)
			if err != nil {
				return nil, err
			}
			events = append(events, partEvents...)
		}
	}
	if candidate.FinishReason != "" {
		var stop ir.StopReason
		switch {
		case candidate.FinishReason == "STOP" && len(d.bufferedCalls) > 0:
			stop = ir.StopToolUse
		case candidate.FinishReason == "STOP":
			stop = ir.StopEndTurn
		case candidate.FinishReason == "MAX_TOKENS":
			stop = ir.StopMaxTokens
		case filterFinishReasons[candidate.FinishReason] || len(candidate.FinishReason) > 6 && candidate.FinishReason[:6] == "IMAGE_":
			stop = ir.StopRefusal
			d.addLoss("candidates[0].finishReason", "finishReason", ir.LossDegraded,
				fmt.Sprintf("filtered finish reason %s has no IR equivalent", candidate.FinishReason))
		default:
			stop = ir.StopOther
			d.addLoss("candidates[0].finishReason", "finishReason", ir.LossUnmappedValue,
				fmt.Sprintf("unmapped finish reason %s", candidate.FinishReason))
		}
		var citations []ir.WebCitation
		if d.o.citations {
			var parts []citationPart
			if d.textBlockSeen && d.nextIndex == 1 && len(d.bufferedCalls) == 0 {
				parts = []citationPart{{blockIndex: 0, text: string(d.streamText), isText: true}}
			}
			metadataCitations, metadataLosses, err := extractWebCitations(d.pendingMetadata, parts)
			if err != nil {
				return nil, err
			}
			for _, l := range metadataLosses {
				d.add(l)
			}
			citations = metadataCitations
		}
		events = append(events, d.closeOpen()...)
		events = append(events, d.replayCalls()...)
		events = append(events, ir.MessageDelta{StopReason: stop, Usage: d.usage, Citations: citations})
		events = append(events, ir.MessageDone{})
		d.done = true
	}
	return events, nil
}

// geminiStreamPartPath names one candidate[0] part. The path is only built
// when a loss or error needs it; the common text part has neither.
func geminiStreamPartPath(partIndex int) string {
	return "candidates[0].content.parts[" + strconv.Itoa(partIndex) + "]"
}

func (d *StreamDecoder) part(part *Part, partIndex int) ([]ir.Event, error) {
	var events []ir.Event
	if len(part.Extra) > 0 || (part.FunctionCall != nil && len(part.FunctionCall.Extra) > 0) ||
		(part.FunctionResponse != nil && len(part.FunctionResponse.Extra) > 0) {
		for _, l := range partFieldLosses(geminiStreamPartPath(partIndex), part) {
			if part.FunctionCall != nil && l.Field == "partialArgs" {
				continue
			}
			if part.FunctionCall != nil && l.Field == "willContinue" {
				continue
			}
			d.add(l)
		}
	}
	switch {
	case len(part.ToolCall) > 0, len(part.ToolResponse) > 0, len(part.ExecutableCode) > 0, len(part.CodeExecutionResult) > 0:
		d.addLoss(geminiStreamPartPath(partIndex), "type", ir.LossUnsupportedSemantic, "Gemini server tool history has no IR equivalent")
		return nil, nil
	case part.FunctionCall != nil:
		call := part.FunctionCall
		key := "id:" + call.ID
		if call.ID == "" {
			key = "name:" + call.Name
		}
		_, partial := call.Extra["partialArgs"]
		_, continued := call.Extra["willContinue"]
		if d.skippedCalls[key] || partial || continued {
			if !d.skippedCalls[key] {
				d.addToSet(setSkippedCalls, key)
				d.losses = append(d.losses, loss(geminiStreamPartPath(partIndex), "functionCall", ir.LossUnsupportedSemantic,
					"streamed function call arguments are not supported"))
			}
			return nil, nil
		}
		if call.Name == "" {
			return nil, fmt.Errorf("gemini: %s functionCall requires a name", geminiStreamPartPath(partIndex))
		}
		input := "{}"
		if len(call.Args) > 0 {
			trimmed := bytes.TrimSpace(call.Args)
			if len(trimmed) == 0 || trimmed[0] != '{' {
				return nil, fmt.Errorf("gemini: %s functionCall args must be a JSON object", geminiStreamPartPath(partIndex))
			}
			input = string(trimmed)
		}
		id := call.ID
		if id == "" {
			id = d.o.toolID(ToolUseIDContext{PartIndex: partIndex, Name: call.Name, Input: input})
			if d.usedCallIDs[id] {
				for suffix := 1; d.usedCallIDs[id]; suffix++ {
					id = d.o.toolID(ToolUseIDContext{ContentIndex: suffix, PartIndex: partIndex, Name: call.Name, Input: input})
					if suffix > len(d.usedCallIDs) {
						return nil, fmt.Errorf("gemini: tool id generator produced a duplicate id")
					}
				}
			}
		} else if d.usedCallIDs[id] {
			return nil, fmt.Errorf("gemini: duplicate function call id %q", id)
		}
		d.addToSet(setUsedCallIDs, id)
		inputToken, err := json.Marshal(input)
		if err != nil {
			return nil, fmt.Errorf("gemini: %s functionCall args: %w", geminiStreamPartPath(partIndex), err)
		}
		tool := ir.ToolUseBlock{ID: id, Name: call.Name, Input: inputToken}
		if part.ThoughtSignature != nil {
			tool.Signature = *part.ThoughtSignature
		}
		d.bufferedCalls = append(d.bufferedCalls, bufferedCall{call: tool})
		return nil, nil
	case part.InlineData != nil || part.FileData != nil:
		d.addLoss(geminiStreamPartPath(partIndex), "type", ir.LossUnsupportedSemantic, "Gemini part has no supported IR representation")
		return nil, nil
	case part.Text != nil:
		text := *part.Text
		thought := part.Thought != nil && *part.Thought
		signature := ""
		if part.ThoughtSignature != nil {
			signature = *part.ThoughtSignature
		}
		if text == "" && signature == "" {
			return nil, nil
		}
		kind := "text"
		if thought {
			kind = "thinking"
		}
		if text == "" && signature != "" && d.openKind != kind {
			d.addLoss(geminiStreamPartPath(partIndex), "thoughtSignature", ir.LossUnsupportedSemantic, "stream part signature has no open block")
			return nil, nil
		}
		if thought && d.openKind != "thinking" {
			events = append(events, d.closeOpen()...)
			events = append(events, ir.ContentBlockStart{Index: d.nextIndex, Block: ir.ThinkingBlock{}})
			d.openKind = "thinking"
			d.openIndex = d.nextIndex
			d.nextIndex++
		}
		if !thought {
			if d.openKind == "thinking" {
				events = append(events, d.closeOpen()...)
			}
			if d.openKind != "text" && (text != "" || signature != "") {
				events = append(events, ir.ContentBlockStart{Index: d.nextIndex, Block: ir.TextBlock{}})
				d.openKind = "text"
				d.openIndex = d.nextIndex
				d.nextIndex++
				d.textBlockSeen = true
			}
		}
		if text != "" {
			if thought {
				events = append(events, ir.ContentBlockDelta{Index: d.openIndex, Delta: ir.ThinkingDelta{Text: text}})
			} else {
				events = append(events, ir.ContentBlockDelta{Index: d.openIndex, Delta: ir.TextDelta{Text: text}})
				if d.o.citations {
					d.streamText = append(d.streamText, text...)
				}
			}
		}
		if signature != "" {
			if d.openKind == "" {
				d.addLoss(geminiStreamPartPath(partIndex), "thoughtSignature", ir.LossUnsupportedSemantic,
					"stream part signature has no open block")
				return events, nil
			}
			events = append(events, ir.ContentBlockDelta{Index: d.openIndex,
				Delta: ir.SignatureDelta{Signature: signature}})
			events = append(events, d.closeOpen()...)
		}
		return events, nil
	}
	return nil, fmt.Errorf("gemini: %s carries no content", geminiStreamPartPath(partIndex))
}

func (d *StreamDecoder) openEvents() []ir.Event { return nil }

func (d *StreamDecoder) closeOpen() []ir.Event {
	if d.openKind == "" {
		return nil
	}
	events := []ir.Event{ir.ContentBlockStop{Index: d.openIndex}}
	d.openKind = ""
	d.sawDelta = false
	return events
}

func (d *StreamDecoder) replayCalls() []ir.Event {
	var events []ir.Event
	for _, buffered := range d.bufferedCalls {
		events = append(events, ir.ContentBlockStart{Index: d.nextIndex, Block: buffered.call})
		// INV-5: a buffered classic call replays its full args as one input
		// fragment so the IR block input equals the fragment concatenation.
		if len(buffered.call.Input) > 0 && string(buffered.call.Input) != "{}" {
			events = append(events, ir.ContentBlockDelta{Index: d.nextIndex,
				Delta: ir.InputJSONDelta{PartialJSON: buffered.call.Input}})
		}
		events = append(events, ir.ContentBlockStop{Index: d.nextIndex})
		d.nextIndex++
	}
	d.bufferedCalls = nil
	return events
}

// Flush confirms that the stream reached a terminal condition.
func (d *StreamDecoder) Flush() ([]ir.Event, error) {
	if d.flushed {
		return nil, fmt.Errorf("gemini: Flush called twice")
	}
	d.flushed = true
	if !d.done {
		return nil, fmt.Errorf("gemini: stream ended without a terminal finishReason")
	}
	return nil, nil
}

// Losses returns the losses the decoder recorded.
func (d *StreamDecoder) Losses() []ir.Loss { return append([]ir.Loss(nil), d.losses...) }

func (d *StreamDecoder) add(l ir.Loss) {
	key := dedupeKey(l.Path, l.Field, string(l.Reason))
	if d.lossSeen[key] {
		return
	}
	d.addToSet(setLossSeen, key)
	d.losses = append(d.losses, l)
}

// dedupeKey implements the repeated-loss rule (spec/20 §5, N-GM-60): two
// occurrences coincide when their array-index-free path, field name, and
// reason are all equal.
func dedupeKey(path, field, reason string) string {
	var b strings.Builder
	for i := 0; i < len(path); {
		j := strings.IndexByte(path[i:], '[')
		if j < 0 {
			b.WriteString(path[i:])
			break
		}
		b.WriteString(path[i : i+j])
		end := strings.IndexByte(path[i+j:], ']')
		if end < 0 {
			b.WriteString(path[i+j:])
			break
		}
		digits := end > 1
		for k := i + j + 1; k < i+j+end; k++ {
			if path[k] < '0' || path[k] > '9' {
				digits = false
				break
			}
		}
		if digits {
			b.WriteString("[]")
			i = i + j + end + 1
			continue
		}
		b.WriteString(path[i : i+j+end+1])
		i = i + j + end + 1
	}
	return b.String() + "|" + field + "|" + reason
}

func (d *StreamDecoder) addLoss(path, field string, reason ir.LossReason, detail string) {
	d.add(loss(path, field, reason, detail))
}
