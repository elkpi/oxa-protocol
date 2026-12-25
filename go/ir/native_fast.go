package ir

func skipJSONTextSpace(text string, pos int) int {
	for pos < len(text) {
		switch text[pos] {
		case ' ', '\t', '\r', '\n':
			pos++
		default:
			return pos
		}
	}
	return pos
}

func scanJSONTextString(text string, pos int) (int, bool) {
	if pos >= len(text) || text[pos] != '"' {
		return 0, false
	}
	for pos++; pos < len(text); pos++ {
		switch text[pos] {
		case '\\':
			pos++
			if pos >= len(text) {
				return 0, false
			}
			switch text[pos] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
			case 'u':
				if pos+4 >= len(text) {
					return 0, false
				}
				for offset := 1; offset <= 4; offset++ {
					digit := text[pos+offset]
					if !((digit >= '0' && digit <= '9') || (digit >= 'a' && digit <= 'f') || (digit >= 'A' && digit <= 'F')) {
						return 0, false
					}
				}
				pos += 4
			default:
				return 0, false
			}
		case '"':
			return pos + 1, true
		default:
			if text[pos] < 0x20 {
				return 0, false
			}
		}
	}
	return 0, false
}

func scanJSONTextNumber(text string, pos int) (int, bool) {
	if pos < len(text) && text[pos] == '-' {
		pos++
	}
	if pos >= len(text) {
		return 0, false
	}
	if text[pos] == '0' {
		pos++
	} else if text[pos] >= '1' && text[pos] <= '9' {
		for pos < len(text) && text[pos] >= '0' && text[pos] <= '9' {
			pos++
		}
	} else {
		return 0, false
	}
	if pos < len(text) && text[pos] == '.' {
		pos++
		start := pos
		for pos < len(text) && text[pos] >= '0' && text[pos] <= '9' {
			pos++
		}
		if pos == start {
			return 0, false
		}
	}
	if pos < len(text) && (text[pos] == 'e' || text[pos] == 'E') {
		pos++
		if pos < len(text) && (text[pos] == '+' || text[pos] == '-') {
			pos++
		}
		start := pos
		for pos < len(text) && text[pos] >= '0' && text[pos] <= '9' {
			pos++
		}
		if pos == start {
			return 0, false
		}
	}
	return pos, true
}

func scanJSONTextValue(text string, pos, depth int) (int, bool) {
	if depth > 512 {
		return 0, false
	}
	pos = skipJSONTextSpace(text, pos)
	if pos >= len(text) {
		return 0, false
	}
	switch text[pos] {
	case '"':
		return scanJSONTextString(text, pos)
	case '{':
		pos = skipJSONTextSpace(text, pos+1)
		if pos < len(text) && text[pos] == '}' {
			return pos + 1, true
		}
		for {
			end, ok := scanJSONTextString(text, pos)
			if !ok {
				return 0, false
			}
			pos = skipJSONTextSpace(text, end)
			if pos >= len(text) || text[pos] != ':' {
				return 0, false
			}
			pos, ok = scanJSONTextValue(text, pos+1, depth+1)
			if !ok {
				return 0, false
			}
			pos = skipJSONTextSpace(text, pos)
			if pos >= len(text) {
				return 0, false
			}
			switch text[pos] {
			case ',':
				pos = skipJSONTextSpace(text, pos+1)
			case '}':
				return pos + 1, true
			default:
				return 0, false
			}
		}
	case '[':
		pos = skipJSONTextSpace(text, pos+1)
		if pos < len(text) && text[pos] == ']' {
			return pos + 1, true
		}
		for {
			end, ok := scanJSONTextValue(text, pos, depth+1)
			if !ok {
				return 0, false
			}
			pos = skipJSONTextSpace(text, end)
			if pos >= len(text) {
				return 0, false
			}
			switch text[pos] {
			case ',':
				pos = skipJSONTextSpace(text, pos+1)
			case ']':
				return pos + 1, true
			default:
				return 0, false
			}
		}
	case 't':
		if pos+4 <= len(text) && text[pos:pos+4] == "true" {
			return pos + 4, true
		}
		return 0, false
	case 'f':
		if pos+5 <= len(text) && text[pos:pos+5] == "false" {
			return pos + 5, true
		}
		return 0, false
	case 'n':
		if pos+4 <= len(text) && text[pos:pos+4] == "null" {
			return pos + 4, true
		}
		return 0, false
	default:
		return scanJSONTextNumber(text, pos)
	}
}

func validJSONTextString(text string) bool {
	end, ok := scanJSONTextValue(text, 0, 0)
	if !ok {
		return false
	}
	return skipJSONTextSpace(text, end) == len(text)
}

func simpleLowerJSONKey(text string, start, end int) (string, bool) {
	for index := start; index < end; index++ {
		b := text[index]
		if b < 'a' || b > 'z' {
			return "", false
		}
	}
	return text[start:end], true
}

func validContainerAnnotationString(text string) bool {
	pos := skipJSONTextSpace(text, 0)
	if pos >= len(text) {
		return false
	}
	switch text[pos] {
	case '"':
		return true
	case 'n':
		return true
	case '{':
	default:
		return false
	}
	pos = skipJSONTextSpace(text, pos+1)
	if pos < len(text) && text[pos] == '}' {
		return skipJSONTextSpace(text, pos+1) == len(text)
	}
	for {
		keyStart := pos + 1
		keyEnd, ok := scanJSONTextString(text, pos)
		if !ok {
			return false
		}
		key, ok := simpleLowerJSONKey(text, keyStart, keyEnd-1)
		if !ok {
			return false
		}
		pos = skipJSONTextSpace(text, keyEnd)
		if pos >= len(text) || text[pos] != ':' {
			return false
		}
		pos = skipJSONTextSpace(text, pos+1)
		if key == "path" {
			if pos >= len(text) {
				return false
			}
			if text[pos] == 'n' {
				pos = skipJSONTextSpace(text, pos+4)
			} else if text[pos] == '[' {
				pos = skipJSONTextSpace(text, pos+1)
				if pos < len(text) && text[pos] == ']' {
					pos++
				} else {
					for {
						if pos >= len(text) {
							return false
						}
						if text[pos] == 'n' {
							pos = skipJSONTextSpace(text, pos+4)
						} else if text[pos] == '{' {
							pos = skipJSONTextSpace(text, pos+1)
							if pos < len(text) && text[pos] == '}' {
								pos++
							} else {
								for {
									fieldStart := pos + 1
									fieldEnd, ok := scanJSONTextString(text, pos)
									if !ok {
										return false
									}
									field, ok := simpleLowerJSONKey(text, fieldStart, fieldEnd-1)
									if !ok {
										return false
									}
									pos = skipJSONTextSpace(text, fieldEnd)
									if pos >= len(text) || text[pos] != ':' {
										return false
									}
									pos = skipJSONTextSpace(text, pos+1)
									if field == "type" || field == "name" || field == "description" {
										if pos >= len(text) || (text[pos] != '"' && text[pos] != 'n') {
											return false
										}
										if text[pos] == '"' {
											end, ok := scanJSONTextString(text, pos)
											if !ok {
												return false
											}
											pos = skipJSONTextSpace(text, end)
										} else {
											pos = skipJSONTextSpace(text, pos+4)
										}
									} else {
										end, ok := scanJSONTextValue(text, pos, 2)
										if !ok {
											return false
										}
										pos = skipJSONTextSpace(text, end)
									}
									if pos >= len(text) {
										return false
									}
									switch text[pos] {
									case ',':
										pos = skipJSONTextSpace(text, pos+1)
									case '}':
										pos++
										goto fieldDone
									default:
										return false
									}
								}
							fieldDone:
							}
						} else {
							return false
						}
						pos = skipJSONTextSpace(text, pos)
						if pos >= len(text) {
							return false
						}
						switch text[pos] {
						case ',':
							pos = skipJSONTextSpace(text, pos+1)
						case ']':
							pos++
							goto pathDone
						default:
							return false
						}
					}
				pathDone:
				}
			} else {
				return false
			}
		} else {
			end, ok := scanJSONTextValue(text, pos, 2)
			if !ok {
				return false
			}
			pos = skipJSONTextSpace(text, end)
		}
		if pos >= len(text) {
			return false
		}
		switch text[pos] {
		case ',':
			pos = skipJSONTextSpace(text, pos+1)
		case '}':
			return skipJSONTextSpace(text, pos+1) == len(text)
		default:
			return false
		}
	}
}
