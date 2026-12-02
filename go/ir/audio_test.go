package ir

import (
	"encoding/json"
	"testing"
)

func TestAudioRequestRoundTrip(t *testing.T) {
	input := []byte(`{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"audio","source":{"type":"inline","media_type":"audio/wav","data":"QQ=="}}]}]}`)
	req, err := UnmarshalRequest(input)
	if err != nil {
		t.Fatalf("decode audio request: %v", err)
	}
	output, err := MarshalRequest(req)
	if err != nil {
		t.Fatalf("encode audio request: %v", err)
	}
	var got, want any
	if err := json.Unmarshal(output, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(input, &want); err != nil {
		t.Fatal(err)
	}
	if !jsonEqual(got, want) {
		t.Fatalf("round trip got %s", output)
	}
}

func jsonEqual(a, b any) bool {
	aa, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return string(aa) == string(bb)
}

func TestAudioSourceValidation(t *testing.T) {
	cases := []struct {
		name string
		src  AudioSource
		ok   bool
	}{
		{"inline", AudioSource{Type: "inline", MediaType: "audio/ogg", Data: "QQ=="}, true},
		{"openai ref", AudioSource{Type: "reference", Provider: "openai", ReferenceType: "file_id", Value: "f"}, true},
		{"google ref", AudioSource{Type: "reference", Provider: "google", ReferenceType: "file_uri", Value: "u", MediaType: "audio/mpeg"}, true},
		{"missing google MIME", AudioSource{Type: "reference", Provider: "google", ReferenceType: "file_uri", Value: "u"}, false},
		{"mixed source", AudioSource{Type: "inline", MediaType: "audio/wav", Data: "QQ==", Value: "v"}, false},
		{"non audio", AudioSource{Type: "inline", MediaType: "image/png", Data: "QQ=="}, false},
		{"empty subtype", AudioSource{Type: "inline", MediaType: "audio/", Data: "QQ=="}, false},
		{"empty reference subtype", AudioSource{Type: "reference", Provider: "google", ReferenceType: "file_uri", Value: "u", MediaType: "audio/"}, false},
		{"unknown provider", AudioSource{Type: "reference", Provider: "other", ReferenceType: "file_id", Value: "f"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.src.Validate()
			if (err == nil) != tc.ok {
				t.Fatalf("Validate() error = %v, want ok=%v", err, tc.ok)
			}
		})
	}
}

func TestAudioRequestRejectsMalformedSourceShapes(t *testing.T) {
	for _, source := range []string{
		`{"type":"reference","provider":"openai","reference_type":"file_id","value":"fixture","media_type":null}`,
		`{"type":"reference","provider":"openai","reference_type":"file_id","value":"fixture","media_type":""}`,
		`{"type":"reference","provider":"openai","reference_type":"file_id","value":"fixture","data":""}`,
		`{"type":"inline","media_type":"audio/wav","data":"QQ==","provider":null}`,
	} {
		input := []byte(`{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"audio","source":` + source + `}]}]}`)
		if _, err := UnmarshalRequest(input); err == nil {
			t.Errorf("decoded malformed audio source: %s", source)
		}
	}
	valid := []byte(`{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"audio","source":{"type":"reference","provider":"openai","reference_type":"file_id","value":"fixture"}}]}]}`)
	if _, err := UnmarshalRequest(valid); err != nil {
		t.Fatalf("rejected valid audio reference: %v", err)
	}
	shadowed := []byte(`{"specVersion":"0.3.0","model":"m","messages":[{"role":"user","content":[{"type":"audio","source":{"type":"reference","provider":"openai","reference_type":"file_id","value":"fixture"},"Source":{"type":"inline","media_type":"audio/wav","data":"QQ=="}}]}]}`)
	if _, err := UnmarshalRequest(shadowed); err == nil {
		t.Fatal("accepted a case-variant source that overrides the validated source")
	}
}

func TestAudioBlockIsRequestOnly(t *testing.T) {
	if _, err := MarshalBlock(AudioBlock{Source: AudioSource{Type: "inline", MediaType: "audio/wav", Data: "QQ=="}}); err == nil {
		t.Fatal("response block union accepted audio")
	}
}

func TestAudioRequestRejectsAssistantContent(t *testing.T) {
	input := []byte(`{"specVersion":"0.3.0","model":"m","messages":[{"role":"assistant","content":[{"type":"audio","source":{"type":"inline","media_type":"audio/wav","data":"QQ=="}}]}]}`)
	if _, err := UnmarshalRequest(input); err == nil {
		t.Error("decoded audio in an assistant message")
	}
	req := &Request{Model: "m", Messages: []Message{{Role: RoleAssistant, Content: []Block{
		AudioBlock{Source: AudioSource{Type: "inline", MediaType: "audio/wav", Data: "QQ=="}},
	}}}}
	if _, err := MarshalRequest(req); err == nil {
		t.Error("encoded audio in an assistant message")
	}
}

func TestAudioRequestRejectsSystemContent(t *testing.T) {
	input := []byte(`{"specVersion":"0.3.0","model":"m","system":[{"type":"audio"}],"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`)
	if _, err := UnmarshalRequest(input); err == nil {
		t.Error("decoded audio in a system block")
	}
}
