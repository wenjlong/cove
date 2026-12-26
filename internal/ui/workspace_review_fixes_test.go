package coveui

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"cove/internal/config"
	"cove/internal/core"
)

func TestThreadSidecarContainsNoCanonicalOrThreadViewFields(t *testing.T) {
	typ := reflect.TypeOf(ThreadSidecar{})
	threadType := reflect.TypeOf(Thread{})
	threadPtrType := reflect.TypeOf((*Thread)(nil))
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if f.Type == threadType || f.Type == threadPtrType {
			t.Fatalf("ThreadSidecar field %q holds canonical Thread view state", f.Name)
		}
		lower := strings.ToLower(f.Name)
		for _, banned := range []string{"view", "title", "status", "messages", "queue", "draft", "label"} {
			// Drafts are ephemeral and intentionally allowed (ComposerDraft).
			if banned == "draft" {
				continue
			}
			if lower == banned || strings.HasSuffix(lower, banned) || strings.HasPrefix(lower, banned) {
				t.Fatalf("ThreadSidecar field %q looks like canonical/view cache state", f.Name)
			}
		}
	}
}

func TestDerivedThreadViewCacheReusesUnchangedRevision(t *testing.T) {
	app, _ := newHeadlessApp(false, "en")
	defer app.Close()
	view := app.threadByID("th-1")
	if view == nil {
		t.Fatal("missing seeded demo thread view")
	}
	rev := app.threadViewRevision("th-1")
	same := app.threadByID("th-1")
	if same != view {
		t.Fatal("unchanged thread revision rebuilt cached view")
	}
	if got := app.threadViewRevision("th-1"); got != rev {
		t.Fatalf("derived view revision changed without mutation: %d -> %d", rev, got)
	}
	// The cache lives on App wiring, not in the ThreadSidecar store.
	if _, ok := reflect.TypeOf(app.sidecarStore()).Elem().FieldByName("views"); ok {
		t.Fatal("sidecarStore unexpectedly owns derived thread views")
	}
}

func TestWorkspaceMetadataHelpersGuardNilViews(t *testing.T) {
	applyThreadMetadataToView(nil, core.Thread{Branch: "feat/x"})
	applyCIMetadataToView(nil, nil, core.Message{})
	var nilApp *App
	nilApp.applyThreadMetadataToView(nil, core.Thread{})
	nilApp.applyMessageMetadataToView(nil, nil, core.Message{})
	if nilApp.setThreadReviewNotesCanonical(nil, nil) {
		t.Fatal("nil app review-note mutation succeeded")
	}
	if nilApp.setMessageCreatedPRCanonical(nil, nil, nil) {
		t.Fatal("nil app PR mutation succeeded")
	}
	app, _ := newHeadlessApp(false, "en")
	defer app.Close()
	if app.setThreadBranchCanonical(nil, "feat/x") {
		t.Fatal("nil thread branch mutation succeeded")
	}
	if app.setThreadWorktreeCanonical(nil, "/tmp/x") {
		t.Fatal("nil thread worktree mutation succeeded")
	}
	if app.setThreadImportedDirCanonical(nil, "/tmp/x") {
		t.Fatal("nil thread imported-dir mutation succeeded")
	}
	if app.setThreadReviewNotesCanonical(nil, nil) {
		t.Fatal("nil thread review-note mutation succeeded")
	}
	if app.setMessageChangedFilesCanonical(nil, nil, nil) {
		t.Fatal("nil message changed-files mutation succeeded")
	}
	if app.recordMessageCIWatchCanonical(nil, nil, config.SavedCI{}) {
		t.Fatal("nil message CI mutation succeeded")
	}
}

func TestProductionDemoAssemblyAndConvertersRemoved(t *testing.T) {
	forbidden := []string{
		"initialThreadRecord",
		"localTurnInput",
		"RecordLocalTurn",
		"RecordLocalHookPrompt",
	}
	handlers := []string{"app.go", "thread_views.go", "workspace_metadata.go", "engine_mutations.go"}
	for _, name := range handlers {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		source := string(data)
		for _, token := range forbidden {
			if strings.Contains(source, token) {
				t.Fatalf("%s still contains removed demo assembly/converter token %q", name, token)
			}
		}
	}
	appData, err := os.ReadFile("app.go")
	if err != nil {
		t.Fatal(err)
	}
	appSource := string(appData)
	for _, token := range []string{"engineOwnsThread", "ownsDemoRepo", "ownsDemoThread", "core.Approval{", "core.Message{"} {
		if strings.Contains(appSource, token) {
			t.Fatalf("app.go still contains demo identity/assembly token %q", token)
		}
	}
	for _, name := range []string{"workspace_metadata.go", "engine_mutations.go"} {
		data, err := os.ReadFile(filepath.Clean(name))
		if err != nil {
			t.Fatal(err)
		}
		source := string(data)
		for _, token := range []string{"ownsDemoRepo", "ownsDemoThread", "initialThreadRecord"} {
			if strings.Contains(source, token) {
				t.Fatalf("%s still contains demo identity/converter token %q", name, token)
			}
		}
	}
}
