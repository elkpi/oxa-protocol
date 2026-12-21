package gemini

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"unicode/utf8"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

const (
	groundingSupportRangeDetail = "Gemini grounding support segment has no verifiable text range"
	groundingChunkIndexDetail   = "Gemini grounding chunk index is out of range"
	groundingChunkDetail        = "Gemini grounding chunk is not a verifiable web citation"
	citationSourceURIDetail     = "Gemini citation source has no verifiable web URI"
	citationSourceRangeDetail   = "Gemini citation source has no verifiable text range"
)

type pendingCitationMetadata struct {
	grounding json.RawMessage
	citation  json.RawMessage
}

type citationPart struct {
	blockIndex int
	text       string
	isText     bool
}

type citationChunk struct {
	usable bool
	url    string
	title  string
}

type citationSupport struct {
	path       string
	hasSegment bool
	partIndex  int64
	hasStart   bool
	hasEnd     bool
	start      int64
	end        int64
	hasText    bool
	text       string
	indices    []int64
}

type citationSource struct {
	path     string
	uri      string
	hasURI   bool
	title    string
	hasTitle bool
	hasStart bool
	hasEnd   bool
	start    int64
	end      int64
}

type pendingWebCitation struct {
	partIndex  int
	blockIndex int
	url        string
	title      string
	startByte  int64
	endByte    int64
}

func citationObject(raw json.RawMessage, what string) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("gemini: %s must be an object", what)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &object); err != nil {
		return nil, fmt.Errorf("gemini: %s: %w", what, err)
	}
	return object, nil
}

func citationArray(raw json.RawMessage, what string) ([]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, fmt.Errorf("gemini: %s must be an array", what)
	}
	var array []json.RawMessage
	if err := json.Unmarshal(trimmed, &array); err != nil {
		return nil, fmt.Errorf("gemini: %s: %w", what, err)
	}
	return array, nil
}

func citationString(raw json.RawMessage, what string) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", fmt.Errorf("gemini: %s must be a string", what)
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", fmt.Errorf("gemini: %s must be a string", what)
	}
	return value, nil
}

func citationInt(raw json.RawMessage, what string) (int64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] == '"' || trimmed[0] == 'n' {
		return 0, fmt.Errorf("gemini: %s must be an integer", what)
	}
	var value int64
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return 0, fmt.Errorf("gemini: %s must be an integer", what)
	}
	return value, nil
}

func citationUnmappedField(path, field string) ir.Loss {
	return loss(path, field, ir.LossUnmappedField,
		fmt.Sprintf("Gemini candidate field %s has no IR equivalent", field))
}

func sortedRawKeys(object map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func parseCitationChunk(fields map[string]json.RawMessage, path string) (citationChunk, []ir.Loss, error) {
	var chunk citationChunk
	var losses []ir.Loss
	for _, key := range sortedRawKeys(fields) {
		if key != "web" {
			losses = append(losses, citationUnmappedField(path+"."+key, key))
			continue
		}
		web, err := citationObject(fields[key], path+".web")
		if err != nil {
			return chunk, nil, err
		}
		hasURI := false
		uri := ""
		title := ""
		for _, webKey := range sortedRawKeys(web) {
			switch webKey {
			case "uri":
				value, err := citationString(web[webKey], path+".web.uri")
				if err != nil {
					return chunk, nil, err
				}
				hasURI = true
				uri = value
			case "title":
				value, err := citationString(web[webKey], path+".web.title")
				if err != nil {
					return chunk, nil, err
				}
				title = value
			default:
				losses = append(losses, citationUnmappedField(path+".web."+webKey, webKey))
			}
		}
		if hasURI && uri != "" {
			chunk.usable = true
			chunk.url = uri
			chunk.title = title
		}
	}
	return chunk, losses, nil
}

func parseCitationSupport(fields map[string]json.RawMessage, path string) (citationSupport, []ir.Loss, error) {
	support := citationSupport{path: path}
	var losses []ir.Loss
	for _, key := range sortedRawKeys(fields) {
		switch key {
		case "segment":
			segment, err := citationObject(fields[key], path+".segment")
			if err != nil {
				return support, nil, err
			}
			support.hasSegment = true
			for _, segmentKey := range sortedRawKeys(segment) {
				switch segmentKey {
				case "partIndex":
					value, err := citationInt(segment[segmentKey], path+".segment.partIndex")
					if err != nil {
						return support, nil, err
					}
					support.partIndex = value
				case "startIndex":
					value, err := citationInt(segment[segmentKey], path+".segment.startIndex")
					if err != nil {
						return support, nil, err
					}
					support.hasStart = true
					support.start = value
				case "endIndex":
					value, err := citationInt(segment[segmentKey], path+".segment.endIndex")
					if err != nil {
						return support, nil, err
					}
					support.hasEnd = true
					support.end = value
				case "text":
					value, err := citationString(segment[segmentKey], path+".segment.text")
					if err != nil {
						return support, nil, err
					}
					support.hasText = true
					support.text = value
				default:
					losses = append(losses, citationUnmappedField(path+".segment."+segmentKey, segmentKey))
				}
			}
		case "groundingChunkIndices":
			array, err := citationArray(fields[key], path+".groundingChunkIndices")
			if err != nil {
				return support, nil, err
			}
			for _, item := range array {
				value, err := citationInt(item, path+".groundingChunkIndices")
				if err != nil {
					return support, nil, err
				}
				support.indices = append(support.indices, value)
			}
		default:
			losses = append(losses, citationUnmappedField(path+"."+key, key))
		}
	}
	return support, losses, nil
}

func parseCitationSource(fields map[string]json.RawMessage, path string) (citationSource, []ir.Loss, error) {
	source := citationSource{path: path}
	var losses []ir.Loss
	for _, key := range sortedRawKeys(fields) {
		switch key {
		case "uri":
			value, err := citationString(fields[key], path+".uri")
			if err != nil {
				return source, nil, err
			}
			source.hasURI = true
			source.uri = value
		case "title":
			value, err := citationString(fields[key], path+".title")
			if err != nil {
				return source, nil, err
			}
			source.hasTitle = true
			source.title = value
		case "startIndex":
			value, err := citationInt(fields[key], path+".startIndex")
			if err != nil {
				return source, nil, err
			}
			source.hasStart = true
			source.start = value
		case "endIndex":
			value, err := citationInt(fields[key], path+".endIndex")
			if err != nil {
				return source, nil, err
			}
			source.hasEnd = true
			source.end = value
		default:
			losses = append(losses, citationUnmappedField(path+"."+key, key))
		}
	}
	return source, losses, nil
}

func validUTF8Range(text string, start, end int64) bool {
	if start < 0 || end <= start || end > int64(len(text)) {
		return false
	}
	s, e := int(start), int(end)
	if start > 0 && !utf8.RuneStart(text[s]) {
		return false
	}
	if end < int64(len(text)) && !utf8.RuneStart(text[e]) {
		return false
	}
	return true
}

// extractWebCitations applies spec/18 N-GM-63–N-GM-65 to the accumulated
// metadata documents. It returns normalized citations and metadata losses.
func extractWebCitations(docs []pendingCitationMetadata, parts []citationPart) ([]ir.WebCitation, []ir.Loss, error) {
	var chunks []citationChunk
	var supports []citationSupport
	var sources []citationSource
	var losses []ir.Loss
	for _, doc := range docs {
		if len(bytes.TrimSpace(doc.grounding)) > 0 {
			fields, err := citationObject(doc.grounding, "candidates[0].groundingMetadata")
			if err != nil {
				return nil, nil, err
			}
			for _, key := range sortedRawKeys(fields) {
				switch key {
				case "groundingChunks":
					array, err := citationArray(fields[key], "candidates[0].groundingMetadata.groundingChunks")
					if err != nil {
						return nil, nil, err
					}
					for _, item := range array {
						path := fmt.Sprintf("candidates[0].groundingMetadata.groundingChunks[%d]", len(chunks))
						itemFields, err := citationObject(item, path)
						if err != nil {
							return nil, nil, err
						}
						chunk, chunkLosses, err := parseCitationChunk(itemFields, path)
						if err != nil {
							return nil, nil, err
						}
						losses = append(losses, chunkLosses...)
						chunks = append(chunks, chunk)
					}
				case "groundingSupports":
					array, err := citationArray(fields[key], "candidates[0].groundingMetadata.groundingSupports")
					if err != nil {
						return nil, nil, err
					}
					for _, item := range array {
						path := fmt.Sprintf("candidates[0].groundingMetadata.groundingSupports[%d]", len(supports))
						itemFields, err := citationObject(item, path)
						if err != nil {
							return nil, nil, err
						}
						support, supportLosses, err := parseCitationSupport(itemFields, path)
						if err != nil {
							return nil, nil, err
						}
						losses = append(losses, supportLosses...)
						supports = append(supports, support)
					}
				default:
					losses = append(losses, citationUnmappedField("candidates[0].groundingMetadata."+key, key))
				}
			}
		}
		if len(bytes.TrimSpace(doc.citation)) > 0 {
			fields, err := citationObject(doc.citation, "candidates[0].citationMetadata")
			if err != nil {
				return nil, nil, err
			}
			for _, key := range sortedRawKeys(fields) {
				if key != "citationSources" {
					losses = append(losses, citationUnmappedField("candidates[0].citationMetadata."+key, key))
					continue
				}
				array, err := citationArray(fields[key], "candidates[0].citationMetadata.citationSources")
				if err != nil {
					return nil, nil, err
				}
				for _, item := range array {
					path := fmt.Sprintf("candidates[0].citationMetadata.citationSources[%d]", len(sources))
					itemFields, err := citationObject(item, path)
					if err != nil {
						return nil, nil, err
					}
					source, sourceLosses, err := parseCitationSource(itemFields, path)
					if err != nil {
						return nil, nil, err
					}
					losses = append(losses, sourceLosses...)
					sources = append(sources, source)
				}
			}
		}
	}

	var textPartIndexes []int
	seenTextBlocks := make(map[int]bool)
	for index := range parts {
		if parts[index].isText && !seenTextBlocks[parts[index].blockIndex] {
			seenTextBlocks[parts[index].blockIndex] = true
			textPartIndexes = append(textPartIndexes, index)
		}
	}
	var pending []pendingWebCitation
	for _, support := range supports {
		if len(support.indices) == 0 {
			continue
		}
		valid := support.hasSegment && support.hasStart && support.hasEnd &&
			support.partIndex >= 0 && support.partIndex < int64(len(parts))
		if valid {
			partIndex := int(support.partIndex)
			text := parts[partIndex].text
			valid = parts[partIndex].isText && validUTF8Range(text, support.start, support.end)
			if valid && support.hasText {
				valid = text[int(support.start):int(support.end)] == support.text
			}
			if valid {
				blockIndex := parts[partIndex].blockIndex
				for k, chunkIndex := range support.indices {
					path := fmt.Sprintf("%s.groundingChunkIndices[%d]", support.path, k)
					if chunkIndex < 0 || chunkIndex >= int64(len(chunks)) {
						losses = append(losses, loss(path, "groundingChunkIndices", ir.LossUnsupportedSemantic, groundingChunkIndexDetail))
						continue
					}
					chunk := chunks[int(chunkIndex)]
					if !chunk.usable {
						losses = append(losses, loss(path, "groundingChunkIndices", ir.LossUnsupportedSemantic, groundingChunkDetail))
						continue
					}
					pending = append(pending, pendingWebCitation{
						partIndex:  partIndex,
						blockIndex: blockIndex,
						url:        chunk.url,
						title:      chunk.title,
						startByte:  support.start,
						endByte:    support.end,
					})
				}
				continue
			}
		}
		losses = append(losses, loss(support.path, "segment", ir.LossUnsupportedSemantic, groundingSupportRangeDetail))
	}

	for _, source := range sources {
		if !source.hasURI || source.uri == "" {
			losses = append(losses, loss(source.path, "uri", ir.LossUnsupportedSemantic, citationSourceURIDetail))
			continue
		}
		if len(textPartIndexes) != 1 {
			losses = append(losses, loss(source.path, "startIndex", ir.LossUnsupportedSemantic, citationSourceRangeDetail))
			continue
		}
		partIndex := textPartIndexes[0]
		part := parts[partIndex]
		text := part.text
		if !source.hasStart || !source.hasEnd || !validUTF8Range(text, source.start, source.end) {
			losses = append(losses, loss(source.path, "startIndex", ir.LossUnsupportedSemantic, citationSourceRangeDetail))
			continue
		}
		title := ""
		if source.hasTitle {
			title = source.title
		}
		pending = append(pending, pendingWebCitation{
			partIndex:  partIndex,
			blockIndex: part.blockIndex,
			url:        source.uri,
			title:      title,
			startByte:  source.start,
			endByte:    source.end,
		})
	}

	offsetsByPart := make(map[int][]int64)
	for _, citation := range pending {
		offsetsByPart[citation.partIndex] = append(offsetsByPart[citation.partIndex],
			citation.startByte, citation.endByte)
	}
	scalarsByPart := make(map[int]map[int64]int, len(offsetsByPart))
	for partIndex, offsets := range offsetsByPart {
		sort.Slice(offsets, func(i, j int) bool { return offsets[i] < offsets[j] })
		unique := offsets[:0]
		for _, offset := range offsets {
			if len(unique) == 0 || unique[len(unique)-1] != offset {
				unique = append(unique, offset)
			}
		}
		text := parts[partIndex].text
		scalars := make(map[int64]int, len(unique))
		scalar, pos := 0, int64(0)
		for _, offset := range unique {
			scalar += utf8.RuneCountInString(text[int(pos):int(offset)])
			scalars[offset] = scalar
			pos = offset
		}
		scalarsByPart[partIndex] = scalars
	}
	var citations []ir.WebCitation
	if len(pending) > 0 {
		citations = make([]ir.WebCitation, 0, len(pending))
	}
	for _, citation := range pending {
		scalars := scalarsByPart[citation.partIndex]
		citations = append(citations, ir.WebCitation{
			BlockIndex: citation.blockIndex,
			URL:        citation.url,
			Title:      citation.title,
			StartIndex: scalars[citation.startByte],
			EndIndex:   scalars[citation.endByte],
		})
	}
	orderTypedLosses(losses)
	return citations, losses, nil
}
