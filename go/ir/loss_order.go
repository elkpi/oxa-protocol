package ir

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// OrderJSONLosses places losses at their source locations, preserving the
// existing order when multiple losses point to the same JSON value.
func OrderJSONLosses(raw []byte, losses []Loss) {
	if len(losses) < 2 {
		return
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	// A loss is keyed by both its node path and, for field losses, the member
	// name that produced it. The pair keeps a dotted source key (for example
	// "contents[0].parts[0].inlineData.nested" appearing literally at the root)
	// from colliding with the nested path of the same spelling.
	type sourceKey struct {
		path  string
		field string
	}
	positions := map[sourceKey]int{}
	record := func(path, field string, offset int) {
		positions[sourceKey{path, field}] = offset
		node := sourceKey{path, ""}
		if _, seen := positions[node]; !seen {
			positions[node] = offset
		}
	}
	var walk func(string) error
	walk = func(path string) error {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			for decoder.More() {
				key, err := decoder.Token()
				if err != nil {
					return err
				}
				name, ok := key.(string)
				if !ok {
					return fmt.Errorf("invalid object key")
				}
				child := name
				if path != "" {
					child = path + "." + name
				}
				record(child, name, int(decoder.InputOffset()))
				if err := walk(child); err != nil {
					return err
				}
			}
		case '[':
			for i := 0; decoder.More(); i++ {
				child := fmt.Sprintf("%s[%d]", path, i)
				record(child, "", int(decoder.InputOffset()))
				if err := walk(child); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("invalid delimiter")
		}
		_, err = decoder.Token()
		return err
	}
	if walk("") != nil {
		return
	}
	offset := func(loss Loss) int {
		if loss.Reason != LossUnsupportedSemantic {
			if value, ok := positions[sourceKey{loss.Path, loss.Field}]; ok {
				return value
			}
		}
		path := loss.Path
		for {
			if value, ok := positions[sourceKey{path, ""}]; ok {
				return value
			}
			if path == "" {
				break
			}
			i := strings.LastIndexAny(path, ".[")
			if i < 0 {
				break
			}
			path = path[:i]
		}
		return len(raw) + 1
	}
	sort.SliceStable(losses, func(i, j int) bool { return offset(losses[i]) < offset(losses[j]) })
}
