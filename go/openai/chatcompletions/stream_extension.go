package chatcompletions

import (
	"strings"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

// toolExtensionOccurrence anchors one staged extension in the loss slice. The
// marker index stays valid because resolution hides entries instead of moving
// them, so unrelated losses keep their source positions (spec/02 §4).
type toolExtensionOccurrence struct {
	marker   int
	children []int
	parent   ir.Loss
}

func toolExtensionLoss(path string) ir.Loss {
	return loss(path, "extra_content", ir.LossUnmappedField,
		"unrecognized extra_content shape; only google.thought_signature is modeled")
}

func (d *StreamDecoder) stageToolExtension(path string, slot *streamToolCall) {
	// The marker sorts at the extension's wire position. Its empty field lets
	// the audit collect child losses in case the slot binds as a function.
	marker := path + ".extra_content"
	if d.stagedExtensions == nil {
		d.stagedExtensions = make(map[string]*streamToolCall)
	}
	d.stagedExtensions[marker] = slot
	d.losses = append(d.losses, loss(marker, "", ir.LossUnmappedField, ""))
}

func (d *StreamDecoder) queueToolResolution(slot *streamToolCall) {
	if slot.dirty {
		return
	}
	slot.dirty = true
	d.resolutionQueue = append(d.resolutionQueue, slot)
}

func (d *StreamDecoder) syncHidden() {
	if len(d.hidden) > len(d.losses) {
		d.hidden = d.hidden[:len(d.losses)]
	}
	if len(d.hidden) < len(d.losses) {
		d.hidden = append(d.hidden, make([]bool, len(d.losses)-len(d.hidden))...)
	}
}

func (d *StreamDecoder) finishToolExtensions(before int) {
	d.syncHidden()
	if len(d.stagedExtensions) != 0 {
		for index := before; index < len(d.losses); {
			item := d.losses[index]
			slot := d.stagedExtensions[item.Path]
			if item.Field != "" || slot == nil {
				index++
				continue
			}
			var children []int
			for child := index + 1; child < len(d.losses); child++ {
				entry := d.losses[child]
				parent := strings.TrimSuffix(entry.Path, "."+entry.Field)
				if parent != item.Path && parent != item.Path+".google" {
					break
				}
				children = append(children, child)
			}
			// The marker and its children stay withheld until the slot binds: a
			// function binding restores the children, a custom binding replaces
			// the marker with one parent loss, and a dropped slot emits neither.
			d.hidden[index] = true
			for _, child := range children {
				d.hidden[child] = true
			}
			slot.extensions = append(slot.extensions, toolExtensionOccurrence{
				marker:   index,
				children: children,
				parent:   toolExtensionLoss(strings.TrimSuffix(item.Path, ".extra_content")),
			})
			index += 1 + len(children)
		}
		clear(d.stagedExtensions)
	}

	// Native extension losses recorded for an earlier entry of a slot dropped
	// later in this chunk are absorbed with the unit (spec/20 N-S-10). Audit
	// children are already excluded through the dropped call paths.
	if len(d.droppedCallPaths) != 0 {
		dropped := make(map[string]bool, len(d.droppedCallPaths))
		for _, path := range d.droppedCallPaths {
			dropped[path] = true
		}
		for index := before; index < len(d.losses); index++ {
			item := d.losses[index]
			if item.Field == "extra_content" && dropped[item.Path] {
				d.hidden[index] = true
			}
		}
		d.droppedCallPaths = d.droppedCallPaths[:0]
	}

	var crossVisible bool
	for _, slot := range d.resolutionQueue {
		slot.dirty = false
		if slot.skipped {
			for _, occurrence := range slot.extensions {
				d.hidden[occurrence.marker] = true
				for _, child := range occurrence.children {
					d.hidden[child] = true
				}
			}
			slot.extensions = nil
			continue
		}
		for _, occurrence := range slot.extensions {
			if slot.isCustom {
				d.losses[occurrence.marker] = occurrence.parent
				d.hidden[occurrence.marker] = false
				d.pushFresh(occurrence.marker, occurrence.parent)
				if occurrence.marker < before {
					crossVisible = true
				}
				for _, child := range occurrence.children {
					d.hidden[child] = true
				}
			} else {
				for _, child := range occurrence.children {
					d.hidden[child] = false
					d.pushFresh(child, d.losses[child])
					if child < before {
						crossVisible = true
					}
				}
			}
		}
		slot.extensions = nil
	}
	d.resolutionQueue = d.resolutionQueue[:0]
	d.syncVisible(before, crossVisible)
}

// syncVisible keeps the reported slice in step with new losses. A cross-chunk
// visibility change only invalidates the cache: it is rebuilt on the next
// read, so binding n deferred units stays O(n) when losses are read once at
// the end.
func (d *StreamDecoder) syncVisible(before int, cross bool) {
	for index := before; index < len(d.losses); index++ {
		if !d.hidden[index] {
			d.pushFresh(index, d.losses[index])
		}
	}
	if cross {
		d.visibleValid = false
		return
	}
	if !d.visibleValid {
		return
	}
	for index := before; index < len(d.losses); index++ {
		if !d.hidden[index] {
			d.visible = append(d.visible, d.losses[index])
		}
	}
}
