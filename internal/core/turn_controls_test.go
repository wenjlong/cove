package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"cove/internal/config"
	"cove/internal/harness"
)

func TestEngineSteerAcceptedCreatesUserAndAssistantAndRoutesEvents(t *testing.T) {
	steered := make(chan string, 1)
	started := make(chan *coreRun, 1)
	fixture := newCoreFixture()
	fixture.onTurn(func(_ context.Context, _ harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
		run := newCoreRun(emit).withSteer(func(prompt string, _ []harness.Attachment) bool {
			steered <- prompt
			return true
		})
		started <- run
		return run, nil
	})
	eng, err := NewEngine(Options{Harnesses: fixture.registry, DisableStartupRefresh: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "first"}); err != nil {
		t.Fatal(err)
	}
	var run *coreRun
	select {
	case run = <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("adapter did not start")
	}
	queued, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "steered"})
	if err != nil {
		t.Fatal(err)
	}
	ok, err := eng.UpdateQueue(t.Context(), th.ID, queued.ID, "send")
	if err != nil || !ok {
		t.Fatalf("UpdateQueue send = (%v, %v)", ok, err)
	}
	select {
	case got := <-steered:
		if got != "steered" {
			t.Fatalf("steer prompt = %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("adapter did not receive steer")
	}
	run.Emit(harness.TextDelta{Text: "after steer"})
	snapshot, err := eng.ThreadByID(th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Messages) != 4 {
		t.Fatalf("messages after steer = %d, want 4: %+v", len(snapshot.Messages), snapshot.Messages)
	}
	if snapshot.Messages[1].IsStreaming {
		t.Fatal("first assistant reply should stop streaming after steer")
	}
	if snapshot.Messages[2].Role != "user" || snapshot.Messages[2].Text != "steered" || snapshot.Messages[2].ID != queued.ID {
		t.Fatalf("steered user message mismatch: %+v", snapshot.Messages[2])
	}
	if snapshot.Messages[3].Role != "assistant" || !snapshot.Messages[3].IsStreaming || snapshot.Messages[3].Text != "after steer" {
		t.Fatalf("steered assistant message mismatch: %+v", snapshot.Messages[3])
	}
	run.Complete(harness.Completion{Outcome: harness.OutcomeCompleted})
}

func TestEngineSteerThreadIsLiveOnlyAndNeverCancels(t *testing.T) {
	started := make(chan *coreRun, 1)
	steered := make(chan string, 2)
	fixture := newCoreFixture()
	fixture.onTurn(func(_ context.Context, _ harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
		run := newCoreRun(emit).withSteer(func(prompt string, _ []harness.Attachment) bool {
			if prompt == "reject" {
				return false
			}
			steered <- prompt
			return true
		})
		started <- run
		return run, nil
	})
	eng, err := NewEngine(Options{Harnesses: fixture.registry, DisableStartupRefresh: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "first"}); err != nil {
		t.Fatal(err)
	}
	run := <-started
	if !eng.SteerThread(th.ID, "/goal pause") {
		t.Fatal("SteerThread rejected a steerable live run")
	}
	if got := <-steered; got != "/goal pause" {
		t.Fatalf("steer prompt = %q", got)
	}
	if eng.SteerThread(th.ID, "reject") {
		t.Fatal("SteerThread reported success for a rejected live request")
	}
	if !eng.HasActiveRun(th.ID) {
		t.Fatal("failed live steer cancelled the active turn")
	}
	snap, err := eng.ThreadByID(th.ID)
	if err != nil || snap.Status != "running" || len(snap.Messages) != 2 {
		t.Fatalf("live steer mutated transcript: %+v, %v", snap, err)
	}
	run.Complete(harness.Completion{Outcome: harness.OutcomeCompleted})
}

func TestEngineMoveQueuedMessageReorders(t *testing.T) {
	started := make(chan *coreRun, 1)
	fixture := newCoreFixture()
	fixture.onTurn(func(_ context.Context, _ harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
		run := newCoreRun(emit)
		started <- run
		return run, nil
	})
	eng, err := NewEngine(Options{Harnesses: fixture.registry, DisableStartupRefresh: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "first"}); err != nil {
		t.Fatal(err)
	}
	run := <-started
	q2, _ := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "second"})
	q3, _ := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "third"})
	if ok, err := eng.MoveQueuedMessage(t.Context(), th.ID, q3.ID, 0); err != nil || !ok {
		t.Fatalf("MoveQueuedMessage = (%v, %v)", ok, err)
	}
	snap, err := eng.ThreadByID(th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.QueuedMessages) != 2 || snap.QueuedMessages[0].ID != q3.ID || snap.QueuedMessages[1].ID != q2.ID {
		t.Fatalf("queue order = %+v", snap.QueuedMessages)
	}
	run.Complete(harness.Completion{Outcome: harness.OutcomeCompleted})
}

func TestEngineLocalAttachmentsPreserveHostPaths(t *testing.T) {
	reqCh := make(chan harness.TurnRequest, 1)
	fixture := newCoreFixture()
	fixture.onTurn(func(_ context.Context, req harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
		reqCh <- cloneTurnRequest(req)
		run := newCoreRun(emit)
		run.Complete(harness.Completion{Outcome: harness.OutcomeCompleted})
		return run, nil
	})
	eng, err := NewEngine(Options{Harnesses: fixture.registry, DisableStartupRefresh: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	img := filepath.Join(dir, "shot.png")
	doc := filepath.Join(dir, "notes.txt")
	folder := filepath.Join(dir, "assets")
	if err := os.WriteFile(img, []byte("img"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(doc, []byte("doc"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{
		Text: "check",
		LocalAttachments: []config.SavedAttachment{
			{Name: "shot.png", Path: img, IsImage: true},
			{Name: "notes.txt", Path: doc},
			{Name: "assets", Path: folder, IsDir: true},
		},
	}); err != nil {
		t.Fatal(err)
	}
	var req harness.TurnRequest
	select {
	case req = <-reqCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for request")
	}
	if req.Prompt != "check" || len(req.Attachments) != 3 {
		t.Fatalf("neutral request = %+v", req)
	}
	byName := map[string]harness.Attachment{}
	for _, attachment := range req.Attachments {
		byName[attachment.Name] = attachment
	}
	if got := byName["shot.png"]; got.Kind != harness.AttachmentImage || got.Path != img {
		t.Fatalf("image attachment = %+v", got)
	}
	if got := byName["notes.txt"]; got.Kind != harness.AttachmentFile || got.Path != doc {
		t.Fatalf("file attachment = %+v", got)
	}
	if got := byName["assets"]; got.Kind != harness.AttachmentFile || got.Path != folder || got.MIMEType != "inode/directory" {
		t.Fatalf("folder attachment = %+v", got)
	}
}
