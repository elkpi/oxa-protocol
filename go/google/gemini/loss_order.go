package gemini

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/elkpi/oxa-protocol/go/v3/ir"
)

// orderTypedLosses puts typed in-memory losses in a deterministic order
// (spec/02 §4 requires determinism when no source document order exists):
// ascending by path, then field, then reason.
func orderTypedLosses(losses []ir.Loss) {
	sort.SliceStable(losses, func(i, j int) bool {
		if losses[i].Path != losses[j].Path {
			return losses[i].Path < losses[j].Path
		}
		if losses[i].Field != losses[j].Field {
			return losses[i].Field < losses[j].Field
		}
		return losses[i].Reason < losses[j].Reason
	})
}

// orderJSONLosses places losses at their source locations, preserving the
// existing order when multiple losses point to the same JSON value.
func orderJSONLosses(raw []byte, losses []ir.Loss) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	positions := map[string]int{}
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
				positions[child] = int(decoder.InputOffset())
				if err := walk(child); err != nil {
					return err
				}
			}
		case '[':
			for i := 0; decoder.More(); i++ {
				child := fmt.Sprintf("%s[%d]", path, i)
				positions[child] = int(decoder.InputOffset())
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
	offset := func(path string) int {
		for path != "" {
			if value, ok := positions[path]; ok {
				return value
			}
			i := strings.LastIndexAny(path, ".[")
			if i < 0 {
				break
			}
			path = path[:i]
		}
		return len(raw) + 1
	}
	sort.SliceStable(losses, func(i, j int) bool { return offset(losses[i].Path) < offset(losses[j].Path) })
}
