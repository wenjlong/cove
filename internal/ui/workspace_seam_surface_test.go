package coveui

import (
	"reflect"
	"testing"
)

// TestWorkspaceMutationSeamExposesOnlyTypedSemanticOperations pins the final
// desktop workspace mutation surface: structural patch/update/transcript/
// presentation operations must not remain on the seam or either adapter.
func TestWorkspaceMutationSeamExposesOnlyTypedSemanticOperations(t *testing.T) {
	forbidden := []string{
		"PatchThread",
		"UpdateThread",
		"ReplaceThreadTranscript",
		"PatchMessagePresentation",
		"ReplaceThreadQueue",
		"UpdateQueue",
	}
	targets := []struct {
		name string
		typ  reflect.Type
	}{
		{"workspaceMutator", reflect.TypeOf((*workspaceMutator)(nil)).Elem()},
		{"workspace", reflect.TypeOf((*workspace)(nil)).Elem()},
		{"engineWorkspaceAdapter", reflect.TypeOf(&engineWorkspaceAdapter{})},
		{"demoWorkspaceAdapter", reflect.TypeOf(&demoWorkspaceAdapter{})},
		{"compositeWorkspace", reflect.TypeOf(&compositeWorkspace{})},
	}
	for _, target := range targets {
		for _, name := range forbidden {
			if _, ok := target.typ.MethodByName(name); ok {
				t.Errorf("%s still exposes structural mutation %s", target.name, name)
			}
		}
	}
}
