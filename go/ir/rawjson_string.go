package ir

import (
	"encoding/binary"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

var jsonEscapedByte = [...]byte{'b': '\b', 'f': '\f', 'n': '\n', 'r': '\r', 't': '\t'}

// JSONStringValue decodes one quoted JSON string token into the string
// encoding/json produces for it: escapes are resolved, a surrogate pair
// becomes one rune, and invalid UTF-8 or an unpaired surrogate becomes
// U+FFFD. ok is false when the token is not a valid JSON string, so a raw
// decoding entrypoint can treat it as malformed JSON.
func JSONStringValue(token []byte) (string, bool) {
	if len(token) < 2 || token[0] != '"' || token[len(token)-1] != '"' {
		return "", false
	}
	body := token[1 : len(token)-1]
	// ASCII 可见字符和合法的多字节字符都不需要改写，可以整段沿用原字节。
	head := 0
	for head < len(body) {
		head += scanPlainJSONString(body[head:])
		if head >= len(body) || body[head] < utf8.RuneSelf {
			break
		}
		r, size := utf8.DecodeRune(body[head:])
		if r == utf8.RuneError && size == 1 {
			break
		}
		head += size
	}
	if head == len(body) {
		return string(body), true
	}
	out := make([]byte, head, len(body)+2*utf8.UTFMax)
	copy(out, body[:head])
	for index := head; index < len(body); {
		if c := body[index]; c == '\\' {
			index++
			if index >= len(body) {
				return "", false
			}
			switch escaped := body[index]; escaped {
			case '"', '\\', '/':
				out = append(out, escaped)
				index++
			case 'b', 'f', 'n', 'r', 't':
				out = append(out, jsonEscapedByte[escaped])
				index++
			case 'u':
				r, ok := jsonUnicodeEscape(body[index-1:])
				if !ok {
					return "", false
				}
				index += 5
				if utf16.IsSurrogate(r) {
					// 只有合法的代理项对才合并，落单的代理项按 U+FFFD 处理。
					next, _ := jsonUnicodeEscape(body[index:])
					if pair := utf16.DecodeRune(r, next); pair != unicode.ReplacementChar {
						index += 6
						out = utf8.AppendRune(out, pair)
						break
					}
					r = unicode.ReplacementChar
				}
				out = utf8.AppendRune(out, r)
			default:
				return "", false
			}
		} else if next := index + scanPlainJSONString(body[index:]); next > index {
			out = append(out, body[index:next]...)
			index = next
		} else if c == '"' || c < ' ' {
			return "", false
		} else {
			// 非法 UTF-8 逐字节替换为 U+FFFD。
			r, size := utf8.DecodeRune(body[index:])
			index += size
			out = utf8.AppendRune(out, r)
		}
	}
	return string(out), true
}

// scanPlainJSONString returns the index of the first byte of s that needs
// decoding: an escape, a quote, a control character, or a non-ASCII byte.
//
//go:noinline
func scanPlainJSONString(s []byte) int {
	const (
		ones      = 0x0101010101010101
		high      = 0x8080808080808080
		quote     = 0x2222222222222222
		backslash = 0x5C5C5C5C5C5C5C5C
		space     = 0x2020202020202020
	)
	index := 0
	for len(s)-index >= 8 {
		word := binary.LittleEndian.Uint64(s[index:])
		quoted := word ^ quote
		escaped := word ^ backslash
		control := word &^ high
		if word&high != 0 || (quoted-ones)&^quoted&high != 0 ||
			(escaped-ones)&^escaped&high != 0 || (control-space)&^control&high != 0 {
			break
		}
		index += 8
	}
	for index < len(s) {
		// 逐字节确认：按字判断只在目标字节的高一位产生假阳性，不影响结果。
		if c := s[index]; c == '\\' || c == '"' || c < ' ' || c >= utf8.RuneSelf {
			return index
		}
		index++
	}
	return len(s)
}

// JSONStringEnd returns the index just past the string token that starts at
// raw[pos], which must be its opening quote. A backslash always skips the byte
// after it, so an escaped quote does not end the token; any other quote does.
// ok is false when raw[pos] is not a quote or the token never closes.
func JSONStringEnd(raw []byte, pos int) (int, bool) {
	if pos < 0 || pos >= len(raw) || raw[pos] != '"' {
		return 0, false
	}
	return JSONStringEndFrom(raw, pos+1)
}

// JSONStringEndFrom continues the scan for the end of a string token from
// index, which is a byte inside the token after its opening quote (or the
// byte after an escaped pair). It applies the same rules as JSONStringEnd: a
// backslash skips the byte after it; the first other quote ends the token.
// ok is false when no closing quote follows.
func JSONStringEndFrom(raw []byte, index int) (int, bool) {
	const (
		ones      = 0x0101010101010101
		high      = 0x8080808080808080
		quote     = 0x2222222222222222
		backslash = 0x5C5C5C5C5C5C5C5C
	)
	// Words are read only while eight bytes remain, so the scan never reads
	// past raw. A byte that is neither a quote nor a backslash never matters,
	// so unlike scanPlainJSONString this needs no control or non-ASCII test.
	for index < len(raw) {
		if len(raw)-index >= 8 {
			word := binary.LittleEndian.Uint64(raw[index:])
			quoted := word ^ quote
			escaped := word ^ backslash
			if (quoted-ones)&^quoted&high == 0 && (escaped-ones)&^escaped&high == 0 {
				index += 8
				continue
			}
		}
		switch raw[index] {
		case '"':
			return index + 1, true
		case '\\':
			// The next byte is skipped whatever it is, including a quote.
			index += 2
		default:
			index++
		}
	}
	return 0, false
}

// JSONStringToken scans the string token that starts at raw[pos], which must
// be its opening quote. It returns the index just past the token and whether
// the body between the quotes is plain printable ASCII: no escape, no control
// byte and no byte at or above 0x80, so the body bytes are the decoded string.
// ok is false when raw[pos] is not a quote or the token never closes; a
// non-plain token that closes still reports ok, and JSONStringValue then
// decides whether its escapes are valid.
func JSONStringToken(raw []byte, pos int) (end int, plain bool, ok bool) {
	if pos < 0 || pos >= len(raw) || raw[pos] != '"' {
		return 0, false, false
	}
	const (
		ones      = 0x0101010101010101
		high      = 0x8080808080808080
		quote     = 0x2222222222222222
		backslash = 0x5C5C5C5C5C5C5C5C
		space     = 0x2020202020202020
	)
	for index := pos + 1; index < len(raw); {
		if len(raw)-index >= 8 {
			word := binary.LittleEndian.Uint64(raw[index:])
			quoted := word ^ quote
			escaped := word ^ backslash
			// All eight bytes plain: no high bit, no quote, no backslash,
			// no byte below 0x20. Only valid when no byte is >= 0x80, which
			// word&high == 0 establishes, so word-space&^word&high catches
			// control bytes here.
			if word&high == 0 && (quoted-ones)&^quoted&high == 0 &&
				(escaped-ones)&^escaped&high == 0 && (word-space)&^word&high == 0 {
				index += 8
				continue
			}
		}
		// Confirm byte by byte up to the first byte that is not plain.
		for index < len(raw) {
			b := raw[index]
			switch {
			case b == '"':
				return index + 1, true, true
			case b == '\\' || b < 0x20 || b >= 0x80:
				// Not plain: the token end still follows the escape rules.
				end, ok := JSONStringEnd(raw, pos)
				return end, false, ok
			default:
				index++
			}
		}
	}
	return 0, false, false
}

// jsonUnicodeEscape reads the \uXXXX escape at the start of s.
func jsonUnicodeEscape(s []byte) (rune, bool) {
	if len(s) < 6 || s[0] != '\\' || s[1] != 'u' {
		return -1, false
	}
	var value rune
	for _, c := range s[2:6] {
		var digit rune
		switch {
		case c >= '0' && c <= '9':
			digit = rune(c - '0')
		case c >= 'a' && c <= 'f':
			digit = rune(c-'a') + 10
		case c >= 'A' && c <= 'F':
			digit = rune(c-'A') + 10
		default:
			return -1, false
		}
		value = value<<4 | digit
	}
	return value, true
}
