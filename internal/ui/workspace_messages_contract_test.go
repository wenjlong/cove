package coveui

import (
	"context"
	"slices"
	"testing"

	"cove/internal/core"
)

func TestWorkspaceAdapterContractPerMessagePullsAndRevisions(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		ws := f.ws
		ctx := context.Background()

		if _, err := ws.UpsertRepo(ctx, core.Repo{ID: "repo-messages", Name: "Messages", Path: t.TempDir(), BaseBranch: "main"}); err != nil {
			t.Fatalf("UpsertRepo: %v", err)
		}
		if _, err := ws.RegisterThread(ctx, core.Thread{
			ID: "thread-messages", RepoID: "repo-messages", RepoName: "Messages",
			Title: "Generated title", CustomTitle: "Custom title", Branch: "feat/messages",
			Status: "ready",
			Messages: []core.Message{
				{ID: "msg-1", Role: "user", Text: "first"},
				{ID: "msg-2", Role: "assistant", Text: "second", ReasoningSteps: []string{"thinking"}, Tools: []core.ToolCall{{ID: "tool-1", Kind: "command", Label: "run"}}},
				{ID: "msg-3", Role: "assistant", Text: "third"},
			},
		}); err != nil {
			t.Fatalf("RegisterThread: %v", err)
		}

		// Header reads expose thread metadata without cloning any transcript.
		header, err := ws.ThreadHeaderByID("thread-messages")
		if err != nil {
			t.Fatalf("ThreadHeaderByID: %v", err)
		}
		if header.ID != "thread-messages" || header.Title != "Generated title" || header.CustomTitle != "Custom title" || len(header.Messages) != 0 {
			t.Fatalf("header = %+v", header)
		}
		header.Title = "mutated"
		freshHeader, err := ws.ThreadHeaderByID("thread-messages")
		if err != nil || freshHeader.Title != "Generated title" {
			t.Fatalf("header aliased canonical state: %+v, %v", freshHeader, err)
		}

		requireStringSlice(t, "message ID index", ws.ThreadMessageIDs("thread-messages"), []string{"msg-1", "msg-2", "msg-3"})
		ids := ws.ThreadMessageIDs("thread-messages")
		ids[0] = "mutated"
		ids = append(ids, "spoof")
		requireStringSlice(t, "message ID index after mutation", ws.ThreadMessageIDs("thread-messages"), []string{"msg-1", "msg-2", "msg-3"})

		pulled, err := ws.ThreadMessageByID("thread-messages", "msg-2")
		if err != nil {
			t.Fatalf("ThreadMessageByID: %v", err)
		}
		if pulled.ID != "msg-2" || pulled.Role != "assistant" || pulled.Text != "second" || !slices.Equal(pulled.ReasoningSteps, []string{"thinking"}) || len(pulled.Tools) != 1 || pulled.Tools[0].ID != "tool-1" {
			t.Fatalf("pulled msg-2 = %+v", pulled)
		}
		pulled.Text = "mutated"
		pulled.ReasoningSteps[0] = "mutated"
		pulled.Tools[0].Label = "mutated"
		fresh, err := ws.ThreadMessageByID("thread-messages", "msg-2")
		if err != nil || fresh.Text != "second" || fresh.ReasoningSteps[0] != "thinking" || fresh.Tools[0].Label != "run" {
			t.Fatalf("message read aliased canonical state: %+v, %v", fresh, err)
		}
		if _, err := ws.ThreadMessageByID("thread-messages", "msg-missing"); !core.IsMessageNotFound(err) {
			t.Fatalf("missing message error = %v", err)
		}

		revs := map[string]uint64{}
		for _, id := range []string{"msg-1", "msg-2", "msg-3"} {
			revs[id] = ws.MessageRevision("thread-messages", id)
			if revs[id] == 0 {
				t.Fatalf("initial MessageRevision(%s) = 0", id)
			}
		}

		// Thread metadata edits advance only the thread revision, never message
		// revisions, so unchanged transcript entities remain skippable.
		threadRev := ws.ThreadRevision("thread-messages")
		if _, err := ws.RenameThread(ctx, "thread-messages", "Renamed"); err != nil {
			t.Fatalf("RenameThread: %v", err)
		}
		if ws.ThreadRevision("thread-messages") == threadRev {
			t.Fatal("thread revision did not move on metadata edit")
		}
		for _, id := range []string{"msg-1", "msg-2", "msg-3"} {
			if got := ws.MessageRevision("thread-messages", id); got != revs[id] {
				t.Fatalf("metadata edit changed MessageRevision(%s): %d -> %d", id, revs[id], got)
			}
		}

		// Patching one message advances only that message revision.
		changedFiles := []core.DiffFile{{ID: "a.go", Name: "a.go", Path: "a.go", ChangeKind: "M", Added: 1}}
		if err := ws.PatchMessagePresentation("thread-messages", "msg-2", core.MessagePatch{ChangedFiles: &changedFiles}); err != nil {
			t.Fatalf("PatchMessagePresentation: %v", err)
		}
		if ws.MessageRevision("thread-messages", "msg-2") == revs["msg-2"] {
			t.Fatal("patched message revision did not advance")
		}
		if ws.MessageRevision("thread-messages", "msg-1") != revs["msg-1"] || ws.MessageRevision("thread-messages", "msg-3") != revs["msg-3"] {
			t.Fatal("patching one message changed sibling message revisions")
		}
		patched, err := ws.ThreadMessageByID("thread-messages", "msg-2")
		if err != nil || len(patched.ChangedFiles) != 1 || patched.ChangedFiles[0].Path != "a.go" {
			t.Fatalf("patched msg-2 = %+v, %v", patched, err)
		}

		// Replacing the transcript leaves semantically unchanged messages on
		// their existing revisions while changed/new messages advance.
		beforeReplace := map[string]uint64{}
		for _, id := range []string{"msg-1", "msg-2", "msg-3"} {
			beforeReplace[id] = ws.MessageRevision("thread-messages", id)
			revs[id] = beforeReplace[id]
		}
		unchanged2 := patched
		if err := ws.ReplaceThreadTranscript("thread-messages", []core.Message{
			{ID: "msg-1", Role: "user", Text: "first"},
			unchanged2,
			{ID: "msg-4", Role: "assistant", Text: "fourth"},
		}); err != nil {
			t.Fatalf("ReplaceThreadTranscript: %v", err)
		}
		if ws.MessageRevision("thread-messages", "msg-1") != revs["msg-1"] {
			t.Fatal("unchanged message revision advanced after transcript replacement")
		}
		if ws.MessageRevision("thread-messages", "msg-2") != revs["msg-2"] {
			t.Fatal("unchanged patched message revision advanced after transcript replacement")
		}
		if ws.MessageRevision("thread-messages", "msg-4") == 0 {
			t.Fatal("new transcript message has zero revision")
		}
		requireStringSlice(t, "message IDs after replacement", ws.ThreadMessageIDs("thread-messages"), []string{"msg-1", "msg-2", "msg-4"})
		if _, err := ws.ThreadMessageByID("thread-messages", "msg-3"); !core.IsMessageNotFound(err) {
			t.Fatalf("removed message still readable: %v", err)
		}
	})
}
