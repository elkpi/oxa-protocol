package interactions

import "encoding/json"

func auditStreamEvent(d *decoder, event map[string]json.RawMessage, kind string, wasDropped, isDropped bool) {
	child := func(fields map[string]json.RawMessage, key string) map[string]json.RawMessage {
		var object map[string]json.RawMessage
		_ = json.Unmarshal(fields[key], &object)
		return object
	}
	switch kind {
	case "interaction.created", "interaction.completed":
		d.auditUnknown(event, keySet("event_type", "type", "interaction"), "")
		d.auditUnknown(child(event, "interaction"), keySet("id", "model", "status", "object", "usage"), "interaction")
	case "step.start":
		d.auditUnknown(event, keySet("event_type", "type", "index", "step"), "")
		if isDropped {
			return
		}
		step := child(event, "step")
		typ, _, _ := jsonString(step["type"])
		switch typ {
		case "function_call":
			d.auditUnknown(step, keySet("type", "id", "name", "arguments"), "step")
		case "model_output":
			d.auditUnknown(step, keySet("type", "content"), "step")
		case "thought":
			d.auditUnknown(step, keySet("type", "summary", "signature"), "step")
		}
	case "step.delta":
		if wasDropped {
			return
		}
		d.auditUnknown(event, keySet("event_type", "type", "index", "delta"), "")
		delta := child(event, "delta")
		typ, _, _ := jsonString(delta["type"])
		switch typ {
		case "text":
			d.auditUnknown(delta, keySet("type", "text"), "delta")
		case "thought_summary":
			d.auditUnknown(delta, keySet("type", "content"), "delta")
			d.auditUnknown(child(delta, "content"), keySet("type", "text"), "delta.content")
		case "thought_signature":
			d.auditUnknown(delta, keySet("type", "signature"), "delta")
		case "arguments_delta":
			d.auditUnknown(delta, keySet("type", "arguments"), "delta")
		}
	case "step.stop":
		if !wasDropped {
			d.auditUnknown(event, keySet("event_type", "type", "index"), "")
		}
	}
}
