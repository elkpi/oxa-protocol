package gemini

import (
	"sort"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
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
