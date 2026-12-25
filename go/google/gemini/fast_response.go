package gemini

type geminiFastCursor struct {
	raw []byte
	pos int
}

func (c *geminiFastCursor) take(ch byte) bool {
	c.pos = geminiJSONSpace(c.raw, c.pos)
	if c.pos >= len(c.raw) || c.raw[c.pos] != ch {
		return false
	}
	c.pos++
	return true
}

func (c *geminiFastCursor) stringValue() (string, bool) {
	c.pos = geminiJSONSpace(c.raw, c.pos)
	if c.pos >= len(c.raw) || c.raw[c.pos] != '"' {
		return "", false
	}
	end, ok := geminiJSONStringEnd(c.raw, c.pos)
	if !ok {
		return "", false
	}
	body := c.raw[c.pos+1 : end-1]
	for _, b := range body {
		if b < 0x20 || b >= 0x80 || b == '\\' {
			return "", false
		}
	}
	c.pos = end
	return string(body), true
}

func (c *geminiFastCursor) int64Value() (int64, bool) {
	c.pos = geminiJSONSpace(c.raw, c.pos)
	if c.pos >= len(c.raw) {
		return 0, false
	}
	neg := false
	if c.raw[c.pos] == '-' {
		neg = true
		c.pos++
		if c.pos >= len(c.raw) {
			return 0, false
		}
	}
	if c.raw[c.pos] == '0' {
		c.pos++
		if c.pos < len(c.raw) && c.raw[c.pos] >= '0' && c.raw[c.pos] <= '9' {
			return 0, false
		}
		if neg {
			return 0, true
		}
		return 0, true
	}
	if c.raw[c.pos] < '1' || c.raw[c.pos] > '9' {
		return 0, false
	}
	var magnitude uint64
	for c.pos < len(c.raw) && c.raw[c.pos] >= '0' && c.raw[c.pos] <= '9' {
		digit := uint64(c.raw[c.pos] - '0')
		if magnitude > (^uint64(0)-digit)/10 {
			return 0, false
		}
		magnitude = magnitude*10 + digit
		c.pos++
	}
	if neg {
		if magnitude > uint64(1)<<63 {
			return 0, false
		}
		if magnitude == uint64(1)<<63 {
			return -1 << 63, true
		}
		return -int64(magnitude), true
	}
	if magnitude > (uint64(1)<<63)-1 {
		return 0, false
	}
	return int64(magnitude), true
}

func decodeSimpleGeminiResponse(raw []byte) (Response, bool) {
	c := geminiFastCursor{raw: raw}
	if !c.take('{') {
		return Response{}, false
	}
	var response Response
	c.pos = geminiJSONSpace(raw, c.pos)
	if c.pos < len(raw) && raw[c.pos] == '}' {
		return Response{}, false
	}
	for {
		key, ok := c.stringValue()
		if !ok || !c.take(':') {
			return Response{}, false
		}
		switch key {
		case "responseId":
			value, ok := c.stringValue()
			if !ok {
				return Response{}, false
			}
			response.ResponseID = value
		case "modelVersion":
			value, ok := c.stringValue()
			if !ok {
				return Response{}, false
			}
			response.ModelVersion = value
		case "candidates":
			candidates, ok := decodeSimpleGeminiCandidates(&c)
			if !ok {
				return Response{}, false
			}
			response.Candidates = candidates
		default:
			return Response{}, false
		}
		c.pos = geminiJSONSpace(raw, c.pos)
		if c.pos >= len(raw) {
			return Response{}, false
		}
		switch raw[c.pos] {
		case ',':
			c.pos++
			continue
		case '}':
			c.pos++
		default:
			return Response{}, false
		}
		break
	}
	if geminiJSONSpace(raw, c.pos) != len(raw) {
		return Response{}, false
	}
	return response, true
}

func decodeSimpleGeminiCandidates(c *geminiFastCursor) ([]Candidate, bool) {
	if !c.take('[') {
		return nil, false
	}
	c.pos = geminiJSONSpace(c.raw, c.pos)
	if c.pos < len(c.raw) && c.raw[c.pos] == ']' {
		c.pos++
		return []Candidate{}, true
	}
	candidate, ok := decodeSimpleGeminiCandidate(c)
	if !ok {
		return nil, false
	}
	c.pos = geminiJSONSpace(c.raw, c.pos)
	if c.pos >= len(c.raw) || c.raw[c.pos] != ']' {
		return nil, false
	}
	c.pos++
	return []Candidate{candidate}, true
}

func decodeSimpleGeminiCandidate(c *geminiFastCursor) (Candidate, bool) {
	if !c.take('{') {
		return Candidate{}, false
	}
	var candidate Candidate
	for {
		key, ok := c.stringValue()
		if !ok || !c.take(':') {
			return Candidate{}, false
		}
		switch key {
		case "index":
			value, ok := c.int64Value()
			if !ok {
				return Candidate{}, false
			}
			candidate.Index = value
		case "content":
			content, ok := decodeSimpleGeminiContent(c)
			if !ok {
				return Candidate{}, false
			}
			candidate.Content = &content
		case "finishReason":
			value, ok := c.stringValue()
			if !ok {
				return Candidate{}, false
			}
			candidate.FinishReason = value
		default:
			return Candidate{}, false
		}
		c.pos = geminiJSONSpace(c.raw, c.pos)
		if c.pos >= len(c.raw) {
			return Candidate{}, false
		}
		switch c.raw[c.pos] {
		case ',':
			c.pos++
			continue
		case '}':
			c.pos++
			return candidate, true
		default:
			return Candidate{}, false
		}
	}
}

func decodeSimpleGeminiContent(c *geminiFastCursor) (Content, bool) {
	if !c.take('{') {
		return Content{}, false
	}
	var content Content
	for {
		key, ok := c.stringValue()
		if !ok || !c.take(':') {
			return Content{}, false
		}
		switch key {
		case "role":
			value, ok := c.stringValue()
			if !ok {
				return Content{}, false
			}
			content.Role = value
		case "parts":
			parts, ok := decodeSimpleGeminiParts(c)
			if !ok {
				return Content{}, false
			}
			content.Parts = parts
		default:
			return Content{}, false
		}
		c.pos = geminiJSONSpace(c.raw, c.pos)
		if c.pos >= len(c.raw) {
			return Content{}, false
		}
		switch c.raw[c.pos] {
		case ',':
			c.pos++
			continue
		case '}':
			c.pos++
			return content, true
		default:
			return Content{}, false
		}
	}
}

func decodeSimpleGeminiParts(c *geminiFastCursor) ([]Part, bool) {
	if !c.take('[') {
		return nil, false
	}
	c.pos = geminiJSONSpace(c.raw, c.pos)
	if c.pos < len(c.raw) && c.raw[c.pos] == ']' {
		c.pos++
		return []Part{}, true
	}
	var parts []Part
	for {
		part, ok := decodeSimpleGeminiPart(c)
		if !ok {
			return nil, false
		}
		parts = append(parts, part)
		c.pos = geminiJSONSpace(c.raw, c.pos)
		if c.pos >= len(c.raw) {
			return nil, false
		}
		switch c.raw[c.pos] {
		case ',':
			c.pos++
			continue
		case ']':
			c.pos++
			return parts, true
		default:
			return nil, false
		}
	}
}

func decodeSimpleGeminiPart(c *geminiFastCursor) (Part, bool) {
	if !c.take('{') {
		return Part{}, false
	}
	var part Part
	for {
		key, ok := c.stringValue()
		if !ok || !c.take(':') {
			return Part{}, false
		}
		switch key {
		case "text":
			value, ok := c.stringValue()
			if !ok {
				return Part{}, false
			}
			part.Text = &value
		default:
			return Part{}, false
		}
		c.pos = geminiJSONSpace(c.raw, c.pos)
		if c.pos >= len(c.raw) {
			return Part{}, false
		}
		switch c.raw[c.pos] {
		case ',':
			c.pos++
			continue
		case '}':
			c.pos++
			return part, true
		default:
			return Part{}, false
		}
	}
}
