// Package codex 只读检查 Codex 客户端元数据，不负责转换或准入决策（spec/23）。
package codex

import (
	"encoding/json"
	"unicode/utf8"
)

// carrier 与全部键名来自 fields_generated.go（scripts/generate-codex-fields.py），
// 不在此手写。uiLocaleKey 是 spec/23 为 include_ui_locale 指定的唯一提取目标；
// observed 集合只用于分类，清单新增 observed 键不会被提取。
const (
	carrier     = generatedCarrier
	uiLocaleKey = "ui_locale"
)

// Options 的零值不提取原值。max_fields 可调高到硬上限，其余上限只能收紧默认预算。
type Options struct {
	IncludeUILocale bool `json:"include_ui_locale"`
	MaxRequestBytes int  `json:"max_request_bytes"`
	MaxTurnBytes    int  `json:"max_turn_bytes"`
	MaxDepth        int  `json:"max_depth"`
	MaxKeys         int  `json:"max_keys"`
	MaxFields       int  `json:"max_fields"`
}

// Field 仅列出路径、证据级别与实际类型。键名是不可信输入。
type Field struct {
	Path           []string `json:"path"`
	Classification string   `json:"classification"`
	Type           string   `json:"type"`
}

// Report 与转换器的 Loss 独立。检查失败时不返回部分字段或原值。
type Report struct {
	Source   string  `json:"source"`
	Status   string  `json:"status"`
	Fields   []Field `json:"fields"`
	Code     string  `json:"code,omitempty"`
	UILocale *string `json:"ui_locale,omitempty"`
}

func limit(n, maximum int) int {
	if n > 0 && n < maximum {
		return n
	}
	return maximum
}

// fieldLimit 是报告字段数预算：默认 1,024，可调高到硬上限 1,048,576（spec/23）。
func fieldLimit(n int) int {
	if n <= 0 {
		return 1024
	}
	if n > 1<<20 {
		return 1 << 20
	}
	return n
}

var (
	generatedFlatSet = func() map[string]bool {
		set := make(map[string]bool, len(generatedFlat))
		for _, name := range generatedFlat {
			set[name] = true
		}
		return set
	}()
	generatedTurnMap = func() map[string]string {
		m := make(map[string]string, len(generatedTurn))
		for _, entry := range generatedTurn {
			m[entry.Key] = entry.Kind
		}
		return m
	}()
	generatedObservedSet = func() map[string]bool {
		set := make(map[string]bool, len(generatedObservedTurn))
		for _, name := range generatedObservedTurn {
			set[name] = true
		}
		return set
	}()
)

// isUILocale 只放行 include_ui_locale 明确针对的键；observed 集合只用于分类。
func isUILocale(key string) bool { return key == uiLocaleKey }

// scanFailure 携带扫描中首个内容错误（语法或重复键）；预算超限已由
// preflight 保证先行。recover 只发生在 inspect 边界。
type scanFailure struct{ code string }

// preflight 不依赖语法：预算扫描先于内容错误执行（spec/23 错误优先级）。
func (o Options) preflight(raw []byte, budget int) string {
	if len(raw) > budget {
		return "byte_limit"
	}
	if !utf8.Valid(raw) {
		return "invalid_json"
	}
	maxDepth, maxKeys := limit(o.MaxDepth, 128), limit(o.MaxKeys, 1<<20)
	depth, keys, quoted := 0, 0, false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if quoted {
			if c == '\\' {
				i++
			} else if c == '"' {
				quoted = false
			}
			continue
		}
		switch c {
		case '"':
			quoted = true
		case '{', '[':
			depth++
			if depth > maxDepth {
				return "depth_limit"
			}
		case '}', ']':
			if depth > 0 {
				depth--
			}
		case ':':
			keys++
			if keys > maxKeys {
				return "key_limit"
			}
		}
	}
	return ""
}

// member 记录直接成员的键与值区间；区间指向原文，不复制值。
type member struct {
	key   string
	kind  string
	start int
	end   int
	size  int // 值为字符串时解码后的 UTF-8 字节数
}

// scanner 单遍校验语法、深度、键数、重复键并暴露成员区间，不构建值树。
// 与 ts/src/openai/codex/index.ts、cpp/src/openai/codex.cpp 的 Scanner 同构，
// 修改时三处同步（共享语料校验行为）。
type scanner struct {
	raw        []byte
	pos        int
	size       int    // 最近一个字符串值解码后的 UTF-8 字节数
	collectCap int    // <0 表示不限制成员收集
	wantKey    string // 非空时只收集该键的成员
	truncated  bool
}

func (s *scanner) fail(code string) {
	panic(scanFailure{code})
}

func (s *scanner) skipWs() {
	for s.pos < len(s.raw) {
		switch s.raw[s.pos] {
		case ' ', '\t', '\n', '\r':
			s.pos++
		default:
			return
		}
	}
}

func (s *scanner) value() string {
	s.skipWs()
	if s.pos >= len(s.raw) {
		s.fail("invalid_json")
	}
	switch c := s.raw[s.pos]; {
	case c == '{':
		s.object(false)
		return "object"
	case c == '[':
		s.array()
		return "array"
	case c == '"':
		_, s.size = s.string(false)
		return "string"
	case c == 't':
		s.literal("true")
		return "boolean"
	case c == 'f':
		s.literal("false")
		return "boolean"
	case c == 'n':
		s.literal("null")
		return "null"
	case c == '-' || (c >= '0' && c <= '9'):
		s.number()
		return "number"
	default:
		s.fail("invalid_json")
	}
	return ""
}

func (s *scanner) object(collect bool) []member {
	s.pos++ // '{'
	s.skipWs()
	if s.pos < len(s.raw) && s.raw[s.pos] == '}' {
		s.pos++
		return nil
	}
	var members []member
	seen := make(map[string]bool)
	for {
		s.skipWs()
		if s.pos >= len(s.raw) || s.raw[s.pos] != '"' {
			s.fail("invalid_json")
		}
		key, _ := s.string(true)
		if seen[key] {
			s.fail("duplicate_key")
		}
		seen[key] = true
		s.skipWs()
		if s.pos >= len(s.raw) || s.raw[s.pos] != ':' {
			s.fail("invalid_json")
		}
		s.pos++
		s.skipWs()
		start := s.pos
		kind := s.value()
		if collect && (s.wantKey == "" || key == s.wantKey) {
			if s.collectCap < 0 || len(members) < s.collectCap {
				members = append(members, member{key: key, kind: kind, start: start, end: s.pos, size: s.size})
			} else {
				s.truncated = true
			}
		}
		s.skipWs()
		if s.pos >= len(s.raw) {
			s.fail("invalid_json")
		}
		switch s.raw[s.pos] {
		case ',':
			s.pos++
		case '}':
			s.pos++
			return members
		default:
			s.fail("invalid_json")
		}
	}
}

func (s *scanner) array() {
	s.pos++ // '['
	s.skipWs()
	if s.pos < len(s.raw) && s.raw[s.pos] == ']' {
		s.pos++
		return
	}
	for {
		s.value()
		s.skipWs()
		if s.pos >= len(s.raw) {
			s.fail("invalid_json")
		}
		switch s.raw[s.pos] {
		case ',':
			s.pos++
		case ']':
			s.pos++
			return
		default:
			s.fail("invalid_json")
		}
	}
}

func (s *scanner) hex4() int {
	if s.pos+4 > len(s.raw) {
		s.fail("invalid_json")
	}
	v := 0
	for k := 0; k < 4; k++ {
		c := s.raw[s.pos]
		s.pos++
		switch {
		case c >= '0' && c <= '9':
			v = v*16 + int(c-'0')
		case c >= 'a' && c <= 'f':
			v = v*16 + int(c-'a') + 10
		case c >= 'A' && c <= 'F':
			v = v*16 + int(c-'A') + 10
		default:
			s.fail("invalid_json")
		}
	}
	return v
}

// string 校验并按需解码一个 JSON 字符串，同时返回解码后的 UTF-8 字节数
// （内层预算在解码前判定）；孤立代理码点按 spec/23 拒绝。
// 解码结果不与输入共享存储，调用方持有报告不会延长请求的生命周期。
func (s *scanner) string(decode bool) (string, int) {
	s.pos++ // '"'
	start, plain, size := s.pos, s.pos, 0
	var out []byte
	for {
		if s.pos >= len(s.raw) {
			s.fail("invalid_json")
		}
		c := s.raw[s.pos]
		if c == '"' {
			var text string
			if decode {
				if out == nil {
					text = string(s.raw[plain:s.pos]) // 无转义：一次拷贝
				} else {
					text = string(append(out, s.raw[plain:s.pos]...))
				}
			}
			s.pos++
			return text, size + s.pos - 1 - plain
		}
		if c < 0x20 {
			s.fail("invalid_json")
		}
		if c != '\\' {
			s.pos++
			continue
		}
		size += s.pos - plain // 转义之前的无转义段逐字节计数
		if decode {
			if out == nil {
				out = make([]byte, 0, s.pos-start+16)
			}
			out = append(out, s.raw[plain:s.pos]...)
		}
		s.pos++
		if s.pos >= len(s.raw) {
			s.fail("invalid_json")
		}
		e := s.raw[s.pos]
		s.pos++
		if e != 'u' {
			mapped, ok := simpleEscapes[e]
			if !ok {
				s.fail("invalid_json")
			}
			if decode {
				out = append(out, mapped)
			}
			size++
			plain = s.pos
			continue
		}
		cp := s.hex4()
		switch {
		case cp >= 0xd800 && cp <= 0xdbff:
			if s.pos+1 >= len(s.raw) || s.raw[s.pos] != '\\' || s.raw[s.pos+1] != 'u' {
				s.fail("invalid_json")
			}
			s.pos += 2
			lo := s.hex4()
			if lo < 0xdc00 || lo > 0xdfff {
				s.fail("invalid_json")
			}
			cp = 0x10000 + (cp-0xd800)<<10 + (lo - 0xdc00)
		case cp >= 0xdc00 && cp <= 0xdfff:
			s.fail("invalid_json")
		}
		if decode {
			out = utf8AppendRune(out, cp)
		}
		switch {
		case cp < 0x80:
			size++
		case cp < 0x800:
			size += 2
		case cp < 0x10000:
			size += 3
		default:
			size += 4
		}
		plain = s.pos
	}
}

var simpleEscapes = map[byte]byte{
	'"': '"', '\\': '\\', '/': '/', 'b': '\b', 'f': '\f', 'n': '\n', 'r': '\r', 't': '\t',
}

func utf8AppendRune(out []byte, cp int) []byte {
	switch {
	case cp < 0x80:
		return append(out, byte(cp))
	case cp < 0x800:
		return append(out, byte(0xc0|cp>>6), byte(0x80|cp&0x3f))
	case cp < 0x10000:
		return append(out, byte(0xe0|cp>>12), byte(0x80|cp>>6&0x3f), byte(0x80|cp&0x3f))
	default:
		return append(out, byte(0xf0|cp>>18), byte(0x80|cp>>12&0x3f), byte(0x80|cp>>6&0x3f), byte(0x80|cp&0x3f))
	}
}

func (s *scanner) literal(word string) {
	if s.pos+len(word) > len(s.raw) || string(s.raw[s.pos:s.pos+len(word)]) != word {
		s.fail("invalid_json")
	}
	s.pos += len(word)
}

func (s *scanner) number() {
	digit := func(c byte) bool { return c >= '0' && c <= '9' }
	if s.pos < len(s.raw) && s.raw[s.pos] == '-' {
		s.pos++
	}
	if s.pos >= len(s.raw) {
		s.fail("invalid_json")
	}
	if s.raw[s.pos] == '0' {
		s.pos++
	} else if digit(s.raw[s.pos]) {
		for s.pos < len(s.raw) && digit(s.raw[s.pos]) {
			s.pos++
		}
	} else {
		s.fail("invalid_json")
	}
	if s.pos < len(s.raw) && s.raw[s.pos] == '.' {
		s.pos++
		if s.pos >= len(s.raw) || !digit(s.raw[s.pos]) {
			s.fail("invalid_json")
		}
		for s.pos < len(s.raw) && digit(s.raw[s.pos]) {
			s.pos++
		}
	}
	if s.pos < len(s.raw) && (s.raw[s.pos] == 'e' || s.raw[s.pos] == 'E') {
		s.pos++
		if s.pos < len(s.raw) && (s.raw[s.pos] == '+' || s.raw[s.pos] == '-') {
			s.pos++
		}
		if s.pos >= len(s.raw) || !digit(s.raw[s.pos]) {
			s.fail("invalid_json")
		}
		for s.pos < len(s.raw) && digit(s.raw[s.pos]) {
			s.pos++
		}
	}
}

// openDocument 校验整份文档并要求根为对象；返回源顺序的根直接成员。
func (s *scanner) openDocument() []member {
	s.skipWs()
	if s.pos >= len(s.raw) {
		s.fail("invalid_json")
	}
	if s.raw[s.pos] != '{' {
		s.value()
		s.skipWs()
		if s.pos != len(s.raw) {
			s.fail("invalid_json")
		}
		s.fail("type_mismatch")
	}
	members := s.object(true)
	s.skipWs()
	if s.pos != len(s.raw) {
		s.fail("invalid_json")
	}
	return members
}

// decodeStringLiteral 只解码一个字符串字面量的原文区间，不复制整份文档。
func decodeStringLiteral(lit []byte) (string, string) {
	var text string
	if err := json.Unmarshal(lit, &text); err != nil {
		return "", "invalid_json"
	}
	return text, ""
}

// push 追加字段并执行跨层累计的字段数预算（spec/23）。
func (r *Report) push(f Field, maxFields int) {
	if len(r.Fields)+1 > maxFields {
		panic(scanFailure{"field_limit"})
	}
	r.Fields = append(r.Fields, f)
}

func (r *Report) turnMembers(raw []byte, o Options) string {
	if code := o.preflight(raw, limit(o.MaxTurnBytes, 1<<20)); code != "" {
		return code
	}
	remaining := fieldLimit(o.MaxFields) - len(r.Fields)
	if remaining < 0 {
		remaining = 0
	}
	sc := &scanner{raw: raw, collectCap: remaining}
	members := sc.openDocument()
	if sc.truncated {
		return "field_limit"
	}
	for _, m := range members {
		f := Field{Type: m.kind, Classification: "unknown"}
		f.Path = []string{"client_metadata", carrier, m.key}
		if expected, ok := generatedTurnMap[m.key]; ok {
			if expected != "any" && expected != f.Type {
				return "type_mismatch"
			}
			f.Classification = "declared"
		} else if generatedObservedSet[m.key] {
			f.Classification = "observed"
		}
		r.push(f, fieldLimit(o.MaxFields))
		// 提取与分类相互独立：ui_locale 将来升级为 declared 仍可显式提取（spec/23）。
		if isUILocale(m.key) && o.IncludeUILocale && f.Type == "string" {
			text, code := decodeStringLiteral(raw[m.start:m.end])
			if code != "" {
				return code
			}
			r.UILocale = &text
		}
	}
	return ""
}

func (r *Report) inspect(raw []byte, turn bool, o Options) (code string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			code = recovered.(scanFailure).code
		}
	}()
	if turn {
		return r.turnMembers(raw, o)
	}
	if code := o.preflight(raw, limit(o.MaxRequestBytes, 32<<20)); code != "" {
		return code
	}
	s := &scanner{raw: raw, collectCap: -1, wantKey: "client_metadata"}
	// 根对象只保留 client_metadata 成员，其余顶层成员只校验、不留存。
	root := s.openDocument()
	if len(root) == 0 {
		r.Status = "absent"
		return ""
	}
	meta := root[0]
	if meta.kind != "object" {
		return "type_mismatch"
	}
	metaRaw := raw[meta.start:meta.end]
	remaining := fieldLimit(o.MaxFields) - len(r.Fields)
	if remaining < 0 {
		remaining = 0
	}
	ms := &scanner{raw: metaRaw, collectCap: remaining}
	members := ms.openDocument()
	if ms.truncated {
		return "field_limit"
	}
	for _, m := range members {
		if m.kind != "string" {
			return "type_mismatch"
		}
		f := Field{Type: "string", Classification: "unknown"}
		f.Path = []string{"client_metadata", m.key}
		if generatedFlatSet[m.key] {
			f.Classification = "declared"
		}
		r.push(f, fieldLimit(o.MaxFields))
		if m.key == carrier {
			// 内层字节预算先于载体解码（spec/23）：超限时不构造解码副本。
			if m.size > limit(o.MaxTurnBytes, 1<<20) {
				return "byte_limit"
			}
			text, c := decodeStringLiteral(metaRaw[m.start:m.end])
			if c != "" {
				return c
			}
			if c := r.turnMembers([]byte(text), o); c != "" {
				return c
			}
		}
	}
	return ""
}

func (r Report) finish(code string) Report {
	if code == "" {
		return r
	}
	status := "malformed"
	if len(code) > 6 && code[len(code)-6:] == "_limit" {
		status = "limit_exceeded"
	}
	return Report{Source: r.Source, Status: status, Fields: []Field{}, Code: code}
}

// InspectRequest 检查原始请求，不要求存在 model 或 input。
func InspectRequest(raw []byte, o Options) Report {
	r := Report{Source: "request", Status: "parsed", Fields: []Field{}}
	return r.finish(r.inspect(raw, false, o))
}

// InspectTurn 直接检查解出的 turn JSON 对象文本（例如兼容头值）。
func InspectTurn(raw []byte, o Options) Report {
	r := Report{Source: "turn", Status: "parsed", Fields: []Field{}}
	return r.finish(r.inspect(raw, true, o))
}
