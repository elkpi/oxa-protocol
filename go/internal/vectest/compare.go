package vectest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
)

// CompareJSON implements the normative comparison rules of vectors/README.md
// (rules 1-3):
//
//  1. structural equality: object key order is irrelevant, arrays are ordered
//     and compare element-wise, strings compare by exact code-point sequence;
//  2. integers stay integers: numeric leaves compare numerically but with
//     type fidelity, expected 1 does not match actual 1.0 (spec/01 INV-7);
//  3. raw-JSON string leaves (tool_use.input, input_json_delta.partial_json,
//     face-side tool-argument strings) are JSON strings and therefore already
//     covered by exact string comparison; they are never structurally
//     compared.
//
// It returns nil when the two documents are structurally equal, and an error
// describing the first difference otherwise.
func CompareJSON(expected, actual []byte) error {
	e, err := decode(expected)
	if err != nil {
		return fmt.Errorf("expected side: %w", err)
	}
	a, err := decode(actual)
	if err != nil {
		return fmt.Errorf("actual side: %w", err)
	}
	if diff := equalJSON(e, a); diff != "" {
		return fmt.Errorf("structural mismatch at %s", diff)
	}
	return nil
}

func decode(doc []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// equalJSON returns "" when a and b are structurally equal, else a path
// describing the first difference.
func equalJSON(a, b any) string {
	switch av := a.(type) {
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok {
			return fmt.Sprintf(": expected object, got %T", b)
		}
		for k, v := range av {
			w, ok := bv[k]
			if !ok {
				return fmt.Sprintf(".%s: missing in actual", k)
			}
			if k == "specVersion" && isCompatibleSpecVersion(v, w) {
				continue
			}
			if d := equalJSON(v, w); d != "" {
				return "." + k + d
			}
		}
		for k := range bv {
			if _, ok := av[k]; !ok {
				return fmt.Sprintf(".%s: unexpected in actual", k)
			}
		}
		return ""
	case []any:
		bv, ok := b.([]any)
		if !ok {
			return fmt.Sprintf(": expected array, got %T", b)
		}
		if len(av) != len(bv) {
			return fmt.Sprintf(": expected %d elements, got %d", len(av), len(bv))
		}
		for i := range av {
			if d := equalJSON(av[i], bv[i]); d != "" {
				return fmt.Sprintf("[%d]", i) + d
			}
		}
		return ""
	case json.Number:
		bv, ok := b.(json.Number)
		if !ok {
			return fmt.Sprintf(": expected number, got %T", b)
		}
		return equalNumber(av, bv)
	case string:
		bv, ok := b.(string)
		if !ok {
			return fmt.Sprintf(": expected string, got %T", b)
		}
		if av != bv {
			return fmt.Sprintf(": string differs: expected %q, got %q", av, bv)
		}
		return ""
	case bool:
		bv, ok := b.(bool)
		if !ok {
			return fmt.Sprintf(": expected bool, got %T", b)
		}
		if av != bv {
			return fmt.Sprintf(": bool differs: expected %v, got %v", av, bv)
		}
		return ""
	case nil:
		if b != nil {
			return fmt.Sprintf(": expected null, got %T", b)
		}
		return ""
	default:
		return fmt.Sprintf(": unexpected type %T", a)
	}
}

// equalNumber compares two JSON numbers numerically but with type fidelity
// (rule 2): an integer representation (no fraction or exponent part) does not
// equal a floating-point representation of the same value. 1 != 1.0, while
// 0.5 == 0.50. Decimals compare by exact value, never through a binary float.
func equalNumber(a, b json.Number) string {
	aText := a.String()
	bText := b.String()
	if isIntegerLiteral(aText) != isIntegerLiteral(bText) {
		return fmt.Sprintf(": number type fidelity: expected %s, got %s", a, b)
	}
	aIdentity, aOK := decimalIdentity(aText)
	bIdentity, bOK := decimalIdentity(bText)
	if !aOK || !bOK {
		return fmt.Sprintf(": unparseable number: expected %s, got %s", a, b)
	}
	if aIdentity != bIdentity {
		return fmt.Sprintf(": number differs: expected %s, got %s", a, b)
	}
	return ""
}

// maxExponentMagnitude bounds a non-zero token's exponent magnitude
// (vectors/README.md rule 2), shared with the other harnesses.
var maxExponentMagnitude = new(big.Int).SetUint64(999999999999999999)

// decimalIdentity returns the canonical identity of a JSON number token: sign,
// significant digits with leading/trailing zeros stripped, and a decimal
// exponent. Tokens with equal identity are the same exact value (10.0 == 1e+01,
// 1.50 == 1.5). ok is false for a malformed token or a non-zero token whose
// exponent magnitude exceeds maxExponentMagnitude. Zero is exact at any
// exponent, checked before the bound so its exponent is never converted.
func decimalIdentity(token string) (string, bool) {
	i := 0
	negative := i < len(token) && token[i] == '-'
	if negative {
		i++
	}
	intStart := i
	for i < len(token) && token[i] >= '0' && token[i] <= '9' {
		i++
	}
	if i == intStart {
		return "", false
	}
	intPart := token[intStart:i]
	fraction := ""
	if i < len(token) && token[i] == '.' {
		i++
		fracStart := i
		for i < len(token) && token[i] >= '0' && token[i] <= '9' {
			i++
		}
		fraction = token[fracStart:i]
	}
	// Parse the exponent grammar separately from its value so a zero mantissa is
	// accepted at any exponent and the conversion below only runs for non-zero.
	expText := ""
	expNegative := false
	if i < len(token) && (token[i] == 'e' || token[i] == 'E') {
		i++
		if i < len(token) && (token[i] == '+' || token[i] == '-') {
			expNegative = token[i] == '-'
			i++
		}
		expStart := i
		for i < len(token) && token[i] >= '0' && token[i] <= '9' {
			i++
		}
		if i == expStart {
			return "", false
		}
		expText = token[expStart:i]
	}
	if i != len(token) {
		return "", false
	}
	digits := intPart + fraction
	if strings.Trim(digits, "0") == "" {
		return "+0e0", true
	}
	exp := new(big.Int)
	if expText != "" {
		if _, ok := exp.SetString(expText, 10); !ok {
			return "", false
		}
		if expNegative {
			exp.Neg(exp)
		}
	}
	if new(big.Int).Abs(exp).Cmp(maxExponentMagnitude) > 0 {
		return "", false
	}
	significant := strings.TrimLeft(digits, "0")
	trimmed := strings.TrimRight(significant, "0")
	scale := new(big.Int).SetInt64(int64(len(fraction)))
	scale.Sub(scale, exp)
	scale.Sub(scale, big.NewInt(int64(len(significant)-len(trimmed))))
	sign := "+"
	if negative {
		sign = "-"
	}
	return sign + trimmed + "e" + scale.String(), true
}

// isIntegerLiteral reports whether a token is spelled as an integer (no
// fraction or exponent), the INV-7 distinction between 1 and 1.0.
func isIntegerLiteral(token string) bool {
	i := 0
	if i < len(token) && token[i] == '-' {
		i++
	}
	if i == len(token) {
		return false
	}
	for ; i < len(token); i++ {
		if token[i] < '0' || token[i] > '9' {
			return false
		}
	}
	return true
}

// CompareLosses implements comparison rule 4: expected and reported losses
// match as unordered sets keyed on (path, field, reason); detail is
// informational and not compared. Every expected loss must be reported and
// every reported loss must be expected.
func CompareLosses(expected []Loss, reported []Loss) error {
	type key struct{ path, field, reason string }
	count := func(list []Loss) map[key]int {
		m := make(map[key]int, len(list))
		for _, l := range list {
			m[key{l.Path, l.Field, l.Reason}]++
		}
		return m
	}
	exp, got := count(expected), count(reported)
	var problems []string
	for k, n := range exp {
		if got[k] < n {
			problems = append(problems, fmt.Sprintf(
				"expected loss not reported (or reported fewer times): path=%q field=%q reason=%q", k.path, k.field, k.reason))
		}
	}
	for k, n := range got {
		if exp[k] < n {
			problems = append(problems, fmt.Sprintf(
				"unexpected loss reported: path=%q field=%q reason=%q", k.path, k.field, k.reason))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	return nil
}

// ConvertLosses adapts an arbitrary loss slice with the canonical loss shape
// (path, field, reason, detail) into harness losses. Faces using ir.Loss get
// this conversion for free via json round-trip.
func ConvertLosses(losses any) ([]Loss, error) {
	if losses == nil {
		return nil, nil
	}
	raw, err := json.Marshal(losses)
	if err != nil {
		return nil, err
	}
	var out []Loss
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func isCompatibleSpecVersion(a, b any) bool {
	as, aok := a.(string)
	bs, bok := b.(string)
	if !aok || !bok {
		return false
	}
	if as == bs {
		return true
	}
	known := func(v string) bool { return v == "0.1.0" || v == "0.2.0" || v == "0.3.0" }
	return known(as) && known(bs)
}
