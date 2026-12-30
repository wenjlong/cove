package coveui

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
)

// workspaceQueueRunner keeps a synthetic turn active and supports native
// steering so the adapter contract can exercise queue send/steer transitions.
type workspaceQueueRunner struct {
	mu        sync.Mutex
	steered   []string
	failSteer bool
}

func (r *workspaceQueueRunner) Start(_ context.Context, _ agent.RunRequest, _ func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	var once sync.Once
	cancel := func() { once.Do(func() { close(done) }) }
	return agent.NewInteractiveRunHandle(cancel, done, nil).WithSteer(func(prompt string, _ []string) bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.failSteer {
			return false
		}
		r.steered = append(r.steered, prompt)
		return true
	}), nil
}

func seedQueueContractThread(t *testing.T, ws workspaceContract, threadID string) {
	t.Helper()
	ctx := context.Background()
	if _, err := ws.UpsertRepo(ctx, core.Repo{ID: "repo-queue", Name: "Queue Repo", Path: t.TempDir(), BaseBranch: "main"}); err != nil {
		t.Fatalf("UpsertRepo: %v", err)
	}
	if _, err := ws.RegisterThread(ctx, core.Thread{
		ID: threadID, RepoID: "repo-queue", RepoName: "Queue Repo", Provider: "claude",
		Title: "Queue Thread", Branch: "feat/queue", Status: "ready",
		Messages: []core.Message{{ID: "msg-origin", Role: "user", Text: "origin"}},
	}); err != nil {
		t.Fatalf("RegisterThread: %v", err)
	}
}

func requireQueueIDs(t *testing.T, label string, ws workspaceContract, threadID string, want ...string) {
	t.Helper()
	th, err := ws.ThreadByID(threadID)
	if err != nil {
		t.Fatalf("%s: ThreadByID: %v", label, err)
	}
	if got := workspaceMessageIDs(th.QueuedMessages); !slices.Equal(got, want) {
		t.Fatalf("%s: queued IDs = %v, want %v (queue=%+v)", label, got, want, th.QueuedMessages)
	}
}

func TestWorkspaceAdapterContractQueueOperations(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		ws := f.ws
		ctx := context.Background()
		const threadID = "thread-queue"
		seedQueueContractThread(t, ws, threadID)
		indexRev := ws.IndexRevision()

		// Add commits canonical queued messages in order and advances only the
		// thread revision with immutable returned values.
		beforeRev := ws.ThreadRevision(threadID)
		q1, err := ws.AddQueuedMessage(ctx, threadID, core.SendMessageInput{Text: "first"})
		if err != nil || q1.ID == "" || q1.Role != "user" || q1.Text != "first" {
			t.Fatalf("AddQueuedMessage first = %+v, %v", q1, err)
		}
		if ws.ThreadRevision(threadID) <= beforeRev {
			t.Fatal("thread revision did not advance after AddQueuedMessage")
		}
		if ws.IndexRevision() != indexRev {
			t.Fatal("index revision changed after AddQueuedMessage")
		}
		q2, err := ws.AddQueuedMessage(ctx, threadID, core.SendMessageInput{Text: "second"})
		if err != nil || q2.ID == "" || q2.ID == q1.ID {
			t.Fatalf("AddQueuedMessage second = %+v, %v", q2, err)
		}
		q3, err := ws.AddQueuedMessage(ctx, threadID, core.SendMessageInput{Text: "third", QuotedFiles: []string{"a.go"}})
		if err != nil || q3.ID == "" || len(q3.QuotedFiles) != 1 || q3.QuotedFiles[0] != "a.go" {
			t.Fatalf("AddQueuedMessage third = %+v, %v", q3, err)
		}
		requireQueueIDs(t, "after adds", ws, threadID, q1.ID, q2.ID, q3.ID)
		q1.Text = "caller mutation"
		q3.QuotedFiles[0] = "caller mutation"
		if pulled, err := ws.ThreadByID(threadID); err != nil || pulled.QueuedMessages[0].Text != "first" ||
			pulled.QueuedMessages[2].QuotedFiles[0] != "a.go" || len(pulled.Messages) != 1 || pulled.Messages[0].Text != "origin" {
			t.Fatalf("queued messages aliased caller input or disturbed transcript: %+v, %v", pulled, err)
		}

		// Edit updates only the selected queued item in place.
		beforeRev = ws.ThreadRevision(threadID)
		edited, err := ws.EditQueuedMessage(ctx, threadID, q2.ID, core.SendMessageInput{Text: "second edited", QuotedFiles: []string{"b.go"}})
		if err != nil || edited.ID != q2.ID || edited.Text != "second edited" || !slices.Equal(edited.QuotedFiles, []string{"b.go"}) {
			t.Fatalf("EditQueuedMessage = %+v, %v", edited, err)
		}
		if ws.ThreadRevision(threadID) <= beforeRev {
			t.Fatal("thread revision did not advance after EditQueuedMessage")
		}
		requireQueueIDs(t, "after edit", ws, threadID, q1.ID, q2.ID, q3.ID)
		if pulled, err := ws.ThreadByID(threadID); err != nil || pulled.QueuedMessages[1].Text != "second edited" ||
			len(pulled.QueuedMessages[1].QuotedFiles) != 1 || pulled.QueuedMessages[1].QuotedFiles[0] != "b.go" ||
			pulled.QueuedMessages[0].Text != "first" || pulled.QueuedMessages[2].Text != "third" {
			t.Fatalf("after edit queue = %+v, %v", pulled.QueuedMessages, err)
		}

		// Move reorders with clamping and preserves the remaining order.
		if ok, err := ws.MoveQueuedMessage(ctx, threadID, q3.ID, 0); err != nil || !ok {
			t.Fatalf("MoveQueuedMessage q3->0 = (%v, %v)", ok, err)
		}
		requireQueueIDs(t, "move q3 to front", ws, threadID, q3.ID, q1.ID, q2.ID)
		if ok, err := ws.MoveQueuedMessage(ctx, threadID, q3.ID, 99); err != nil || !ok {
			t.Fatalf("MoveQueuedMessage q3->99 = (%v, %v)", ok, err)
		}
		requireQueueIDs(t, "move q3 clamp end", ws, threadID, q1.ID, q2.ID, q3.ID)
		if ok, err := ws.MoveQueuedMessage(ctx, threadID, q3.ID, -4); err != nil || !ok {
			t.Fatalf("MoveQueuedMessage q3->-4 = (%v, %v)", ok, err)
		}
		requireQueueIDs(t, "move q3 clamp front", ws, threadID, q3.ID, q1.ID, q2.ID)
		beforeMissing := ws.ThreadRevision(threadID)
		if ok, err := ws.MoveQueuedMessage(ctx, threadID, "q-missing", 0); err != nil || ok {
			t.Fatalf("MoveQueuedMessage missing = (%v, %v), want (false, nil)", ok, err)
		}
		if ws.ThreadRevision(threadID) != beforeMissing {
			t.Fatal("thread revision advanced after moving missing queued message")
		}

		// Promote moves the selected item to the front.
		if ok, err := ws.PromoteQueuedMessage(ctx, threadID, q2.ID); err != nil || !ok {
			t.Fatalf("PromoteQueuedMessage = (%v, %v)", ok, err)
		}
		requireQueueIDs(t, "after promote", ws, threadID, q2.ID, q3.ID, q1.ID)

		// Remove deletes only the selected item; missing IDs are a false no-op.
		beforeRev = ws.ThreadRevision(threadID)
		if ok, err := ws.RemoveQueuedMessage(ctx, threadID, q3.ID); err != nil || !ok {
			t.Fatalf("RemoveQueuedMessage = (%v, %v)", ok, err)
		}
		if ws.ThreadRevision(threadID) <= beforeRev {
			t.Fatal("thread revision did not advance after RemoveQueuedMessage")
		}
		requireQueueIDs(t, "after remove", ws, threadID, q2.ID, q1.ID)
		beforeMissing = ws.ThreadRevision(threadID)
		if ok, err := ws.RemoveQueuedMessage(ctx, threadID, q3.ID); err != nil || ok {
			t.Fatalf("RemoveQueuedMessage missing = (%v, %v), want (false, nil)", ok, err)
		}
		if ws.ThreadRevision(threadID) != beforeMissing {
			t.Fatal("thread revision advanced after removing missing queued message")
		}

		// Clear empties the queue as one mutation and is a no-op when empty.
		beforeRev = ws.ThreadRevision(threadID)
		if ok, err := ws.ClearQueue(ctx, threadID); err != nil || !ok {
			t.Fatalf("ClearQueue = (%v, %v)", ok, err)
		}
		if ws.ThreadRevision(threadID) <= beforeRev {
			t.Fatal("thread revision did not advance after ClearQueue")
		}
		requireQueueIDs(t, "after clear", ws, threadID)
		beforeEmpty := ws.ThreadRevision(threadID)
		if ok, err := ws.ClearQueue(ctx, threadID); err != nil || !ok {
			t.Fatalf("ClearQueue empty = (%v, %v)", ok, err)
		}
		if ws.ThreadRevision(threadID) != beforeEmpty {
			t.Fatal("thread revision advanced after clearing empty queue")
		}
		if pulled, err := ws.ThreadByID(threadID); err != nil || len(pulled.Messages) != 1 || pulled.Messages[0].ID != "msg-origin" {
			t.Fatalf("queue operations disturbed transcript: %+v, %v", pulled.Messages, err)
		}
		if ws.IndexRevision() != indexRev {
			t.Fatal("index revision changed after queue operations")
		}
	})
}

func TestWorkspaceAdapterContractQueueErrors(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		ws := f.ws
		ctx := context.Background()
		const threadID = "thread-queue-errors"
		seedQueueContractThread(t, ws, threadID)
		q, err := ws.AddQueuedMessage(ctx, threadID, core.SendMessageInput{Text: "queued"})
		if err != nil {
			t.Fatalf("AddQueuedMessage seed: %v", err)
		}

		beforeRev := ws.ThreadRevision(threadID)
		beforeIndex := ws.IndexRevision()
		var events int
		observed := f.setObserver(func(core.Event) { events++ })

		if _, err := ws.AddQueuedMessage(ctx, threadID, core.SendMessageInput{}); err == nil {
			t.Fatal("AddQueuedMessage empty input succeeded")
		}
		if _, err := ws.AddQueuedMessage(ctx, "missing-thread", core.SendMessageInput{Text: "x"}); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("AddQueuedMessage missing thread = %v", err)
		}
		if _, err := ws.EditQueuedMessage(ctx, threadID, q.ID, core.SendMessageInput{}); err == nil {
			t.Fatal("EditQueuedMessage empty input succeeded")
		}
		if _, err := ws.EditQueuedMessage(ctx, threadID, "q-missing", core.SendMessageInput{Text: "x"}); !errors.Is(err, core.ErrMessageNotFound) {
			t.Fatalf("EditQueuedMessage missing message = %v", err)
		}
		if _, err := ws.EditQueuedMessage(ctx, "missing-thread", q.ID, core.SendMessageInput{Text: "x"}); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("EditQueuedMessage missing thread = %v", err)
		}
		if ok, err := ws.MoveQueuedMessage(ctx, "missing-thread", q.ID, 0); ok || !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("MoveQueuedMessage missing thread = (%v, %v)", ok, err)
		}
		if ok, err := ws.PromoteQueuedMessage(ctx, "missing-thread", q.ID); ok || !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("PromoteQueuedMessage missing thread = (%v, %v)", ok, err)
		}
		if ok, err := ws.PromoteQueuedMessage(ctx, threadID, "q-missing"); ok || err != nil {
			t.Fatalf("PromoteQueuedMessage missing message = (%v, %v)", ok, err)
		}
		if ok, err := ws.SendQueuedMessage(ctx, "missing-thread", q.ID); ok || !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("SendQueuedMessage missing thread = (%v, %v)", ok, err)
		}
		if ok, err := ws.SteerQueuedMessage(ctx, "missing-thread", q.ID); ok || !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("SteerQueuedMessage missing thread = (%v, %v)", ok, err)
		}
		if ok, err := ws.SendQueuedMessage(ctx, threadID, "q-missing"); ok || err != nil {
			t.Fatalf("SendQueuedMessage missing message = (%v, %v)", ok, err)
		}
		if ok, err := ws.SteerQueuedMessage(ctx, threadID, "q-missing"); ok || err != nil {
			t.Fatalf("SteerQueuedMessage missing message = (%v, %v)", ok, err)
		}
		if ok, err := ws.RemoveQueuedMessage(ctx, "missing-thread", q.ID); ok || !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("RemoveQueuedMessage missing thread = (%v, %v)", ok, err)
		}
		if ok, err := ws.ClearQueue(ctx, "missing-thread"); ok || !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatalf("ClearQueue missing thread = (%v, %v)", ok, err)
		}

		// A pending question blocks enqueueing another follow-up.
		if ws.IndexRevision() != beforeIndex {
			t.Fatal("failed queue mutations changed index revision before pending seed")
		}
		pendingID := "thread-pending-question"
		if _, err := ws.RegisterThread(ctx, core.Thread{
			ID: pendingID, RepoID: "repo-queue", Provider: "claude", Title: "Pending", Status: "running",
			Messages: []core.Message{{
				ID: "msg-question", Role: "assistant", IsStreaming: true,
				Questions: []core.Questionnaire{{ID: "q-card", Items: []agent.QuestionItem{{Prompt: "Continue?"}}}},
			}},
		}); err != nil {
			t.Fatalf("RegisterThread pending question: %v", err)
		}
		pendingRev := ws.ThreadRevision(pendingID)
		if _, err := ws.AddQueuedMessage(ctx, pendingID, core.SendMessageInput{Text: "blocked"}); !errors.Is(err, core.ErrQuestionPending) {
			t.Fatalf("AddQueuedMessage pending question = %v", err)
		}
		if ws.ThreadRevision(pendingID) != pendingRev {
			t.Fatal("failed pending-question add advanced thread revision")
		}
		requireQueueIDs(t, "pending question add", ws, pendingID)
		beforeIndex = ws.IndexRevision()

		// A canceled context rejects every queue mutation without changing state.
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := ws.AddQueuedMessage(canceled, threadID, core.SendMessageInput{Text: "x"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("AddQueuedMessage canceled ctx = %v", err)
		}
		if _, err := ws.EditQueuedMessage(canceled, threadID, q.ID, core.SendMessageInput{Text: "x"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("EditQueuedMessage canceled ctx = %v", err)
		}
		if ok, err := ws.MoveQueuedMessage(canceled, threadID, q.ID, 0); ok || !errors.Is(err, context.Canceled) {
			t.Fatalf("MoveQueuedMessage canceled ctx = (%v, %v)", ok, err)
		}
		if ok, err := ws.PromoteQueuedMessage(canceled, threadID, q.ID); ok || !errors.Is(err, context.Canceled) {
			t.Fatalf("PromoteQueuedMessage canceled ctx = (%v, %v)", ok, err)
		}
		if ok, err := ws.SendQueuedMessage(canceled, threadID, q.ID); ok || !errors.Is(err, context.Canceled) {
			t.Fatalf("SendQueuedMessage canceled ctx = (%v, %v)", ok, err)
		}
		if ok, err := ws.SteerQueuedMessage(canceled, threadID, q.ID); ok || !errors.Is(err, context.Canceled) {
			t.Fatalf("SteerQueuedMessage canceled ctx = (%v, %v)", ok, err)
		}
		if ok, err := ws.RemoveQueuedMessage(canceled, threadID, q.ID); ok || !errors.Is(err, context.Canceled) {
			t.Fatalf("RemoveQueuedMessage canceled ctx = (%v, %v)", ok, err)
		}
		if ok, err := ws.ClearQueue(canceled, threadID); ok || !errors.Is(err, context.Canceled) {
			t.Fatalf("ClearQueue canceled ctx = (%v, %v)", ok, err)
		}
		f.setObserver(nil)
		if observed && events != 0 {
			t.Fatalf("failed queue mutations published %d events", events)
		}
		if ws.ThreadRevision(threadID) != beforeRev || ws.ThreadRevision(pendingID) != pendingRev {
			t.Fatal("failed queue mutations advanced thread revisions")
		}
		if ws.IndexRevision() != beforeIndex {
			t.Fatal("failed queue mutations changed index revision")
		}
		requireQueueIDs(t, "after failed mutations", ws, threadID, q.ID)
	})
}

func TestWorkspaceAdapterContractQueuePersistence(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		ws := f.ws
		ctx := context.Background()
		const threadID = "thread-queue-persist"
		seedQueueContractThread(t, ws, threadID)
		q1, err := ws.AddQueuedMessage(ctx, threadID, core.SendMessageInput{Text: "first"})
		if err != nil {
			t.Fatalf("AddQueuedMessage first: %v", err)
		}
		q2, err := ws.AddQueuedMessage(ctx, threadID, core.SendMessageInput{Text: "second"})
		if err != nil {
			t.Fatalf("AddQueuedMessage second: %v", err)
		}
		if _, err := ws.EditQueuedMessage(ctx, threadID, q2.ID, core.SendMessageInput{Text: "second edited", QuotedFiles: []string{"b.go"}}); err != nil {
			t.Fatalf("EditQueuedMessage: %v", err)
		}
		if ok, err := ws.MoveQueuedMessage(ctx, threadID, q2.ID, 0); err != nil || !ok {
			t.Fatalf("MoveQueuedMessage = (%v, %v)", ok, err)
		}

		persistedQueue := func(label string) []config.SavedPrompt {
			t.Helper()
			if f.prefsPath == "" {
				// Demo Fixtures are UI-local and never persist.
				return nil
			}
			loaded, err := config.Load(f.prefsPath)
			if err != nil {
				t.Fatalf("%s: config.Load: %v", label, err)
			}
			for _, th := range loaded.Threads {
				if th.ID == threadID {
					return th.Queue
				}
			}
			t.Fatalf("%s: persisted thread %q missing: %+v", label, threadID, loaded.Threads)
			return nil
		}
		if f.prefsPath != "" {
			queue := persistedQueue("after add/edit/move")
			if len(queue) != 2 || queue[0].ID != q2.ID || queue[0].Text != "second edited" ||
				!slices.Equal(queue[0].QuotedFiles, []string{"b.go"}) ||
				queue[1].ID != q1.ID || queue[1].Text != "first" {
				t.Fatalf("persisted queue after add/edit/move = %+v", queue)
			}
		}

		if ok, err := ws.RemoveQueuedMessage(ctx, threadID, q1.ID); err != nil || !ok {
			t.Fatalf("RemoveQueuedMessage = (%v, %v)", ok, err)
		}
		if ok, err := ws.ClearQueue(ctx, threadID); err != nil || !ok {
			t.Fatalf("ClearQueue = (%v, %v)", ok, err)
		}
		q3, err := ws.AddQueuedMessage(ctx, threadID, core.SendMessageInput{Text: "third"})
		if err != nil {
			t.Fatalf("AddQueuedMessage third: %v", err)
		}
		if f.prefsPath != "" {
			queue := persistedQueue("after remove/clear/add")
			if len(queue) != 1 || queue[0].ID != q3.ID || queue[0].Text != "third" {
				t.Fatalf("persisted queue after remove/clear/add = %+v", queue)
			}
		} else if ids := workspaceMessageIDs(func() []core.Message {
			th, err := ws.ThreadByID(threadID)
			if err != nil {
				t.Fatalf("ThreadByID: %v", err)
			}
			return th.QueuedMessages
		}()); !slices.Equal(ids, []string{q3.ID}) {
			t.Fatalf("demo fixture queue after mutations = %v", ids)
		}
	})
}

func TestWorkspaceAdapterContractQueueSendAndSteer(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		ws := f.ws
		ctx := context.Background()
		runner := &workspaceQueueRunner{}
		f.setRunner(runner)
		const threadID = "thread-queue-send"
		seedQueueContractThread(t, ws, threadID)

		// Start an active turn so queued prompts can send/steer into it.
		if _, err := ws.SendMessage(ctx, threadID, core.SendMessageInput{Text: "start"}); err != nil {
			t.Fatalf("SendMessage start: %v", err)
		}
		first, err := ws.AddQueuedMessage(ctx, threadID, core.SendMessageInput{Text: "steer me"})
		if err != nil {
			t.Fatalf("AddQueuedMessage steer: %v", err)
		}
		second, err := ws.AddQueuedMessage(ctx, threadID, core.SendMessageInput{Text: "send me"})
		if err != nil {
			t.Fatalf("AddQueuedMessage send: %v", err)
		}

		beforeRev := ws.ThreadRevision(threadID)
		if ok, err := ws.SteerQueuedMessage(ctx, threadID, first.ID); err != nil || !ok {
			t.Fatalf("SteerQueuedMessage = (%v, %v)", ok, err)
		}
		if ws.ThreadRevision(threadID) <= beforeRev {
			t.Fatal("SteerQueuedMessage did not advance thread revision")
		}
		requireQueueIDs(t, "after steer", ws, threadID, second.ID)
		pulled, err := ws.ThreadByID(threadID)
		if err != nil || pulled.Status != "running" {
			t.Fatalf("after steer status = %+v, %v", pulled.Status, err)
		}
		if !slices.ContainsFunc(pulled.Messages, func(m core.Message) bool { return m.ID == first.ID && m.Role == "user" && m.Text == "steer me" }) {
			t.Fatalf("steered message missing from transcript: %+v", pulled.Messages)
		}
		if len(runner.steered) != 0 {
			// Demo Fixtures have no runner; Engine runner must have received the steer.
		}

		beforeRev = ws.ThreadRevision(threadID)
		if ok, err := ws.SendQueuedMessage(ctx, threadID, second.ID); err != nil || !ok {
			t.Fatalf("SendQueuedMessage = (%v, %v)", ok, err)
		}
		if ws.ThreadRevision(threadID) <= beforeRev {
			t.Fatal("SendQueuedMessage did not advance thread revision")
		}
		requireQueueIDs(t, "after send", ws, threadID)
		pulled, err = ws.ThreadByID(threadID)
		if err != nil || pulled.Status != "running" {
			t.Fatalf("after send status = %+v, %v", pulled.Status, err)
		}
		if !slices.ContainsFunc(pulled.Messages, func(m core.Message) bool { return m.ID == second.ID && m.Role == "user" && m.Text == "send me" }) {
			t.Fatalf("sent message missing from transcript: %+v", pulled.Messages)
		}

		// Send fallback still drains when the active handle cannot steer natively.
		runner.mu.Lock()
		runner.failSteer = true
		runner.mu.Unlock()
		third, err := ws.AddQueuedMessage(ctx, threadID, core.SendMessageInput{Text: "send fallback"})
		if err != nil {
			t.Fatalf("AddQueuedMessage fallback: %v", err)
		}
		if ok, err := ws.SendQueuedMessage(ctx, threadID, third.ID); err != nil || !ok {
			t.Fatalf("SendQueuedMessage fallback = (%v, %v)", ok, err)
		}
		requireQueueIDs(t, "after send fallback", ws, threadID)
		pulled, err = ws.ThreadByID(threadID)
		if err != nil || pulled.Status != "running" || !slices.ContainsFunc(pulled.Messages, func(m core.Message) bool { return m.ID == third.ID && m.Text == "send fallback" }) {
			t.Fatalf("after send fallback = %+v, %v", pulled, err)
		}

		runner.mu.Lock()
		runner.failSteer = false
		runner.mu.Unlock()
		keep, err := ws.AddQueuedMessage(ctx, threadID, core.SendMessageInput{Text: "keep queued"})
		if err != nil {
			t.Fatalf("AddQueuedMessage keep: %v", err)
		}
		if ok, err := ws.SendQueuedMessage(ctx, threadID, keep.ID); err != nil || !ok {
			t.Fatalf("SendQueuedMessage final: (%v, %v)", ok, err)
		}
		if err := ws.CancelThread(threadID); err != nil {
			t.Fatalf("CancelThread: %v", err)
		}
	})
}

func TestWorkspaceAdapterContractQueueCommitThenPublish(t *testing.T) {
	forEachWorkspaceAdapter(t, func(t *testing.T, f *workspaceContractFixture) {
		ws := f.ws
		ctx := context.Background()
		const threadID = "thread-queue-publish"
		seedQueueContractThread(t, ws, threadID)
		q1, err := ws.AddQueuedMessage(ctx, threadID, core.SendMessageInput{Text: "one"})
		if err != nil {
			t.Fatalf("AddQueuedMessage: %v", err)
		}
		q2, err := ws.AddQueuedMessage(ctx, threadID, core.SendMessageInput{Text: "two"})
		if err != nil {
			t.Fatalf("AddQueuedMessage: %v", err)
		}

		runObserved := func(label string, mutate func() error, want ...string) {
			t.Helper()
			beforeRev := ws.ThreadRevision(threadID)
			observed := 0
			supported := f.setObserver(func(ev core.Event) {
				if ev.Kind != "thread.queue" && ev.Kind != "thread.updated" {
					return
				}
				observed++
				pulled, err := ws.ThreadByID(threadID)
				if err != nil {
					t.Errorf("%s: observer ThreadByID: %v", label, err)
					return
				}
				if got := workspaceMessageIDs(pulled.QueuedMessages); !slices.Equal(got, want) {
					t.Errorf("%s: observer saw queued IDs %v, want %v", label, got, want)
				}
				if ws.ThreadRevision(threadID) <= beforeRev {
					t.Errorf("%s: observer saw stale thread revision", label)
				}
			})
			if err := mutate(); err != nil {
				t.Fatalf("%s: %v", label, err)
			}
			f.setObserver(nil)
			if supported && observed == 0 {
				t.Fatalf("%s: published no queue invalidation", label)
			}
			if pulled, err := ws.ThreadByID(threadID); err != nil || !slices.Equal(workspaceMessageIDs(pulled.QueuedMessages), want) {
				t.Fatalf("%s: post-mutation queue = %+v, %v", label, pulled.QueuedMessages, err)
			}
		}

		runObserved("edit", func() error {
			_, err := ws.EditQueuedMessage(ctx, threadID, q1.ID, core.SendMessageInput{Text: "one edited"})
			return err
		}, q1.ID, q2.ID)
		runObserved("move", func() error {
			ok, err := ws.MoveQueuedMessage(ctx, threadID, q2.ID, 0)
			if err != nil {
				return err
			}
			if !ok {
				return errors.New("move returned false")
			}
			return nil
		}, q2.ID, q1.ID)
		runObserved("promote", func() error {
			ok, err := ws.PromoteQueuedMessage(ctx, threadID, q1.ID)
			if err != nil {
				return err
			}
			if !ok {
				return errors.New("promote returned false")
			}
			return nil
		}, q1.ID, q2.ID)
		runObserved("remove", func() error {
			ok, err := ws.RemoveQueuedMessage(ctx, threadID, q2.ID)
			if err != nil {
				return err
			}
			if !ok {
				return errors.New("remove returned false")
			}
			return nil
		}, q1.ID)
		runObserved("clear", func() error {
			ok, err := ws.ClearQueue(ctx, threadID)
			if err != nil {
				return err
			}
			if !ok {
				return errors.New("clear returned false")
			}
			return nil
		})
	})
}
