package http

import (
	"net/http"
	"slices"
	"testing"
)

var noContent = []Response{{Status: http.StatusNoContent, Description: "No content"}}

// TestAnUnexportedOperationHasNoTool holds the nil case for both forms: a
// declaration without the option has no tool in its descriptor.
func TestAnUnexportedOperationHasNoTool(t *testing.T) {
	simple := NewOperation[struct{}, struct{}](
		"the.module.read", http.MethodGet, "/items", "", "", nil, noContent)
	if simple.Descriptor().Tool != nil {
		t.Errorf("an unexported simple operation carries a tool")
	}
	reply := NewReplyOperation[struct{}](
		"the.module.reply", http.MethodGet, "/items", "", "", nil, noContent)
	if reply.Descriptor().Tool != nil {
		t.Errorf("an unexported reply operation carries a tool")
	}
}

// TestAnExportedOperationCarriesItsTool holds that both forms copy the option
// into the declaration and the descriptor.
func TestAnExportedOperationCarriesItsTool(t *testing.T) {
	tool := ExportTool(Tool{Servers: []string{"agent", "admin"}, Description: "read one item"})

	simple := NewOperation[struct{}, struct{}](
		"the.module.read", http.MethodGet, "/items", "", "", nil, noContent, tool)
	if simple.Tool == nil {
		t.Fatal("the simple operation carries no tool")
	}
	if !slices.Equal(simple.Descriptor().Tool.Servers, []string{"agent", "admin"}) {
		t.Errorf("the simple descriptor's servers read %v", simple.Descriptor().Tool.Servers)
	}
	if simple.Descriptor().Tool.Description != "read one item" {
		t.Errorf("the simple descriptor's description reads %q", simple.Descriptor().Tool.Description)
	}

	reply := NewReplyOperation[struct{}](
		"the.module.reply", http.MethodGet, "/items", "", "", nil, noContent, tool)
	if reply.Tool == nil {
		t.Fatal("the reply operation carries no tool")
	}
	if !slices.Equal(reply.Descriptor().Tool.Servers, []string{"agent", "admin"}) {
		t.Errorf("the reply descriptor's servers read %v", reply.Descriptor().Tool.Servers)
	}
}

// TestExportToolCopiesTheCallersTool holds that mutating the Tool after
// ExportTool leaves the declaration and its descriptor unchanged, for both
// forms.
func TestExportToolCopiesTheCallersTool(t *testing.T) {
	t.Run("simple", func(t *testing.T) {
		tool := Tool{Servers: []string{"agent"}, Description: "read one item"}
		operation := NewOperation[struct{}, struct{}](
			"the.module.read", http.MethodGet, "/items", "", "", nil, noContent, ExportTool(tool))
		tool.Servers[0] = "changed"
		tool.Description = "changed"
		descriptor := operation.Descriptor()
		if !slices.Equal(descriptor.Tool.Servers, []string{"agent"}) {
			t.Errorf("the servers changed to %v", descriptor.Tool.Servers)
		}
		if descriptor.Tool.Description != "read one item" {
			t.Errorf("the description changed to %q", descriptor.Tool.Description)
		}
	})
	t.Run("reply", func(t *testing.T) {
		tool := Tool{Servers: []string{"agent"}, Description: "read one item"}
		operation := NewReplyOperation[struct{}](
			"the.module.reply", http.MethodGet, "/items", "", "", nil, noContent, ExportTool(tool))
		tool.Servers[0] = "changed"
		tool.Description = "changed"
		descriptor := operation.Descriptor()
		if !slices.Equal(descriptor.Tool.Servers, []string{"agent"}) {
			t.Errorf("the servers changed to %v", descriptor.Tool.Servers)
		}
		if descriptor.Tool.Description != "read one item" {
			t.Errorf("the description changed to %q", descriptor.Tool.Description)
		}
	})
}

// TestExportToolCopiesBeforeTheOperationIsBuilt holds that the copy is taken
// when ExportTool is called: mutating the slice and the hint pointers between
// the option and the constructor leaves the descriptor unchanged.
func TestExportToolCopiesBeforeTheOperationIsBuilt(t *testing.T) {
	cases := []struct {
		name  string
		build func(option OperationOption) OperationDescriptor
	}{
		{"simple", func(option OperationOption) OperationDescriptor {
			return NewOperation[struct{}, struct{}](
				"the.module.read", http.MethodGet, "/items", "", "", nil, noContent, option).Descriptor()
		}},
		{"reply", func(option OperationOption) OperationDescriptor {
			return NewReplyOperation[struct{}](
				"the.module.reply", http.MethodGet, "/items", "", "", nil, noContent, option).Descriptor()
		}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			readOnly := false
			tool := Tool{Servers: []string{"agent"}, Description: "read one item", ReadOnly: &readOnly}
			option := ExportTool(tool)
			tool.Servers[0] = "changed"
			readOnly = true
			descriptor := testCase.build(option)
			if !slices.Equal(descriptor.Tool.Servers, []string{"agent"}) {
				t.Errorf("the servers changed to %v", descriptor.Tool.Servers)
			}
			if descriptor.Tool.ReadOnly == nil || *descriptor.Tool.ReadOnly {
				t.Errorf("read_only changed to %v", descriptor.Tool.ReadOnly)
			}
		})
	}
}

// TestAToolHintPointerIsClonedOnConstruction holds that a hint pointer is
// copied: changing the caller's value after construction leaves the
// descriptor's hint as it was.
func TestAToolHintPointerIsClonedOnConstruction(t *testing.T) {
	readOnly := false
	operation := NewOperation[struct{}, struct{}](
		"the.module.read", http.MethodGet, "/items", "", "", nil, noContent,
		ExportTool(Tool{Servers: []string{"agent"}, ReadOnly: &readOnly}))
	readOnly = true
	descriptor := operation.Descriptor()
	if descriptor.Tool.ReadOnly == nil || *descriptor.Tool.ReadOnly {
		t.Errorf("read_only follows the caller's pointer: %v", descriptor.Tool.ReadOnly)
	}
}

// TestOneExportToolOptionGivesEachOperationItsTool holds that one option
// applied to two operations leaves them independent: mutating one operation's
// tool changes neither the other's servers nor its hint.
func TestOneExportToolOptionGivesEachOperationItsTool(t *testing.T) {
	readOnly := true
	option := ExportTool(Tool{Servers: []string{"agent"}, ReadOnly: &readOnly})
	first := NewOperation[struct{}, struct{}](
		"the.module.read", http.MethodGet, "/items", "", "", nil, noContent, option)
	second := NewOperation[struct{}, struct{}](
		"the.module.list", http.MethodGet, "/items", "", "", nil, noContent, option)

	first.Tool.Servers[0] = "changed"
	*first.Tool.ReadOnly = false

	if !slices.Equal(second.Tool.Servers, []string{"agent"}) {
		t.Errorf("the second operation's servers changed to %v", second.Tool.Servers)
	}
	if second.Tool.ReadOnly == nil || !*second.Tool.ReadOnly {
		t.Errorf("the second operation's read_only changed to %v", second.Tool.ReadOnly)
	}
}

// TestDescriptorCopiesTheTool holds that mutating the descriptor's tool leaves
// the operation's declaration unchanged.
func TestDescriptorCopiesTheTool(t *testing.T) {
	operation := NewOperation[struct{}, struct{}](
		"the.module.read", http.MethodGet, "/items", "", "", nil, noContent,
		ExportTool(Tool{Servers: []string{"agent"}}))
	descriptor := operation.Descriptor()
	descriptor.Tool.Servers[0] = "changed"
	if !slices.Equal(operation.Descriptor().Tool.Servers, []string{"agent"}) {
		t.Errorf("mutating the descriptor's tool changed the operation: %v", operation.Descriptor().Tool.Servers)
	}
}
