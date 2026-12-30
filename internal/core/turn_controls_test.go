package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"cove/internal/config"
	"cove/internal/harness/compat"
	"cove/internal/harnessfixture"
)

func TestEngineSteerAcceptedCreatesUserAndAssistantAndRoutesEvents(t *testing.T) {
	started := make(chan struct{})
	steered := make(chan string, 1)
	release := make(chan struct{})
	var (
		emitMu sync.Mutex
		emit   func(compat.Event)
	)
	runner := &fakeRunner{OnStart: func(_ context.Context, _ harnessfixture.Request, onEvent func(compat.Event)) (*harnessfixture.RunHandle, error) {
		emitMu.Lock()
		emit = onEvent
		emitMu.Unlock()
		close(started)
		done := make(chan struct{})
		go func() {
			<-release
			onEvent(compat.Event{Kind: compat.EventDone})
			close(done)
		}()
		return harnessfixture.NewInteractiveRunHandle(func() {}, done, nil).WithSteer(func(prompt string, _ []string) bool {
			steered <- prompt
			return true
		}), nil
	}}
	eng, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistryWithRunner(runner), DisableStartupRefresh: true})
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
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("runner did not start")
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
		t.Fatal("runner did not receive steer")
	}
	emitMu.Lock()
	emitFn := emit
	emitMu.Unlock()
	emitFn(compat.Event{Kind: compat.EventText, Text: "after steer"})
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
	close(release)
}

func TestEngineSteerThreadIsLiveOnlyAndNeverCancels(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	steered := make(chan string, 2)
	runner := &fakeRunner{OnStart: func(_ context.Context, _ harnessfixture.Request, _ func(compat.Event)) (*harnessfixture.RunHandle, error) {
		close(started)
		done := make(chan struct{})
		go func() {
			<-release
			close(done)
		}()
		return harnessfixture.NewInteractiveRunHandle(func() {}, done, nil).WithSteer(func(prompt string, _ []string) bool {
			if prompt == "reject" {
				return false
			}
			steered <- prompt
			return true
		}), nil
	}}
	eng, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistryWithRunner(runner), DisableStartupRefresh: true})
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
	<-started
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
	close(release)
}

func TestEngineMoveQueuedMessageReorders(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	runner := &fakeRunner{OnStart: func(_ context.Context, _ harnessfixture.Request, _ func(compat.Event)) (*harnessfixture.RunHandle, error) {
		started <- struct{}{}
		done := make(chan struct{})
		go func() {
			<-release
			close(done)
		}()
		return harnessfixture.NewRunHandle(func() {}, done), nil
	}}
	eng, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistryWithRunner(runner), DisableStartupRefresh: true})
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
	<-started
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
	close(release)
}

func TestEngineLocalAttachmentsPreserveHostPaths(t *testing.T) {
	reqCh := make(chan harnessfixture.Request, 1)
	runner := &fakeRunner{OnStart: func(_ context.Context, req harnessfixture.Request, _ func(compat.Event)) (*harnessfixture.RunHandle, error) {
		reqCh <- req
		done := make(chan struct{})
		close(done)
		return harnessfixture.NewRunHandle(func() {}, done), nil
	}}
	eng, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistryWithRunner(runner), DisableStartupRefresh: true})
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
	var req harnessfixture.Request
	select {
	case req = <-reqCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for request")
	}
	if len(req.Images) != 1 || req.Images[0] != img || len(req.Files) != 1 || req.Files[0] != doc {
		t.Fatalf("attachments = images %v files %v", req.Images, req.Files)
	}
	if !strings.Contains(req.Prompt, "[Attached folder: "+folder+"]") || !strings.Contains(req.Prompt, "[Attached file: "+doc+"]") {
		t.Fatalf("prompt = %q", req.Prompt)
	}
}
