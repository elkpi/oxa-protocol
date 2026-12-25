package ir

import "testing"

func TestRejectDuplicateObjectKeys(t *testing.T) {
	for _, raw := range []string{
		`{"id":"r","id":"dup"}`,
		`{"vendor_meta":{"k":1,"k":2}}`,
		`{"arguments":"{\"a\":1,\"b\":2}","arguments":"{\"a\":2}"}`,
		`{"a":1,"\u0061":2}`,
		`{"é":1,"\u00e9":2}`,
		`{"":1,"":2}`,
		`{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"g":7,"h":8,"i":9,"a":2}`,
	} {
		if err := RejectDuplicateObjectKeys([]byte(raw)); err == nil {
			t.Fatalf("%s: want duplicate key error", raw)
		}
	}
	for _, raw := range []string{
		`{"id":"r","model":"m"}`,
		`{"arguments":"{\"a\":1,\"b\":\"}\"}"}`,
		`[{"a":1},{"a":2}]`,
		`{"outer":{"a":1},"other":{"a":2}}`,
		`[{},{}]`,
		`{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"g":7,"h":8,"i":9}`,
	} {
		if err := RejectDuplicateObjectKeys([]byte(raw)); err != nil {
			t.Fatalf("%s: unexpected error %v", raw, err)
		}
	}
}

func TestUnmarshalRequestRejectsDuplicateObjectKeys(t *testing.T) {
	for _, raw := range []string{
		`{"specVersion":"0.3.0","model":"m","model":"other","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`,
		`{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}],"vendor":{"k":1,"k":2}}`,
	} {
		if _, err := UnmarshalRequest([]byte(raw)); err == nil {
			t.Fatalf("%s: want duplicate key error", raw)
		}
	}
}
