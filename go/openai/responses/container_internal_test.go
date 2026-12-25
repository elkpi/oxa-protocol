package responses

import (
	"encoding/json"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/ir"
)

func TestPrepareToolContainerMetaCachesStructuredPaths(t *testing.T) {
	path := []ContainerEntry{
		{Type: ToolTypeNamespace, Name: "outer"},
		{Type: ToolTypeToolbox, Name: "inner", Description: "inner tools"},
	}
	payload, err := json.Marshal(containerAnnotationPayload{Path: path})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	tools := []ir.Tool{
		{
			Type: ir.ToolTypeFunction,
			Name: "outer.inner.read",
			Native: []ir.NativeAnnotation{{
				Source: ir.NativeSourceOpenAI,
				Kind:   ir.NativeKindContainer,
				Value:  string(payload),
			}},
		},
		{Type: ir.ToolTypeFunction, Name: "standalone"},
	}

	metas := prepareToolContainerMeta(tools)
	if len(metas) != len(tools) {
		t.Fatalf("metas length = %d, want %d", len(metas), len(tools))
	}
	if len(metas[0].path) != 2 || metas[0].path[0] != path[0] || metas[0].path[1] != path[1] {
		t.Fatalf("metas[0].path = %+v, want %+v", metas[0].path, path)
	}
	if metas[1].path != nil {
		t.Fatalf("standalone path = %+v, want nil", metas[1].path)
	}
}

func TestPrepareToolContainerMetaKeepsLegacyStringAnnotation(t *testing.T) {
	tools := []ir.Tool{{
		Type: ir.ToolTypeFunction,
		Name: "legacy.read",
		Native: []ir.NativeAnnotation{{
			Source: ir.NativeSourceOpenAI,
			Kind:   ir.NativeKindContainer,
			Value:  `"namespace"`,
		}},
	}}

	metas := prepareToolContainerMeta(tools)
	if len(metas) != 1 || len(metas[0].path) != 1 {
		t.Fatalf("metas = %+v, want one path entry", metas)
	}
	want := ContainerEntry{Type: "namespace", Name: "legacy"}
	if metas[0].path[0] != want {
		t.Fatalf("legacy path = %+v, want %+v", metas[0].path[0], want)
	}
}
