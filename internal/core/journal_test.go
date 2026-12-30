package core

import (
	"context"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/harnessfixture"
)

type syntheticJournal struct {
	mu          sync.Mutex
	submits     []string
	actions     []JournalAction
	acks        []string
	readStarted chan struct{}
	steerGate   chan JournalAction
	steerSeen   chan JournalAction
	approval    chan JournalAction
	question    chan JournalAction

	frames func(emit func(JournalEvent))
}

func newSyntheticJournal() *syntheticJournal {
	return &syntheticJournal{
		readStarted: make(chan struct{}, 4),
		steerGate:   make(chan JournalAction, 4),
		steerSeen:   make(chan JournalAction, 4),
		approval:    make(chan JournalAction, 4),
		question:    make(chan JournalAction, 4),
	}
}

func (j *syntheticJournal) Submit(_ context.Context, id string, _ agent.RunRequest) error {
	j.mu.Lock()
	j.submits = append(j.submits, id)
	j.mu.Unlock()
	return nil
}

func (j *syntheticJournal) ReadRun(ctx context.Context, _ string, _ *config.SavedAgentRun, emit func(JournalEvent)) error {
	select {
	case j.readStarted <- struct{}{}:
	default:
	}
	if j.frames != nil {
		j.frames(emit)
	}
	return nil
}

func (j *syntheticJournal) Action(_ context.Context, _ string, action JournalAction) error {
	j.mu.Lock()
	j.actions = append(j.actions, action)
	j.mu.Unlock()
	switch {
	case action.Steer != nil:
		select {
		case j.steerGate <- action:
		default:
		}
		select {
		case j.steerSeen <- action:
		default:
		}
	case action.ApprovalID != "":
		select {
		case j.approval <- action:
		default:
		}
	case action.QuestionID != "":
		select {
		case j.question <- action:
		default:
		}
	}
	return nil
}

func (j *syntheticJournal) Acknowledge(id string) {
	j.mu.Lock()
	j.acks = append(j.acks, id)
	j.mu.Unlock()
}

func (j *syntheticJournal) snapshot() (submits []string, actions []JournalAction, acks []string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.submits), slices.Clone(j.actions), slices.Clone(j.acks)
}

func waitJournal(t *testing.T, description string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", description)
		}
		runtime.Gosched()
	}
}

func TestJournalRefreshesApprovalQuestionAndSteerFramesFromReplay(t *testing.T) {
	journal := newSyntheticJournal()
	var eventMu sync.Mutex
	eventCounts := map[string]int{}
	observer := func(ev Event) {
		eventMu.Lock()
		eventCounts[ev.Kind]++
		eventMu.Unlock()
	}
	eventSeen := func(kind string) bool {
		eventMu.Lock()
		defer eventMu.Unlock()
		return eventCounts[kind] > 0
	}
	approvalRelease := make(chan struct{})
	questionRelease := make(chan struct{})
	steerRelease := make(chan struct{})
	journal.frames = func(emit func(JournalEvent)) {
		emit(JournalEvent{Agent: &agent.Event{Kind: agent.EventText, Text: "working"}})
		emit(JournalEvent{Agent: &agent.Event{
			Kind: agent.EventApproval, ApprovalID: "replay-approval", ApprovalHeadline: "Run replay check",
			ToolID: "tool-1", ToolLabel: "Bash", ToolCommand: "echo replay",
		}})
		<-approvalRelease
		emit(JournalEvent{ApprovalID: "replay-approval", Decision: agent.ApprovalAllowOnce})
		emit(JournalEvent{
			Agent: &agent.Event{
				Kind: agent.EventQuestions, QuestionID: "replay-question", Questions: []agent.QuestionItem{{
					Prompt: "Which shape?", Required: true,
					Options: []agent.QuestionOption{{Number: 1, Label: "Circle"}, {Number: 2, Label: "Square"}},
				}},
			},
			StructuredQuestion: true,
		})
		<-questionRelease
		emit(JournalEvent{
			QuestionID:    "replay-question",
			Answers:       []agent.QuestionAnswer{{Selected: []int{1}}},
			QuestionReply: true,
		})
		emit(JournalEvent{Agent: &agent.Event{Kind: agent.EventText, Text: " done"}})
		emit(JournalEvent{Steered: &JournalSteer{ID: "steer-ack", Text: "steer ack"}})
		<-steerRelease
		emit(JournalEvent{Agent: &agent.Event{Kind: agent.EventDone}})
	}

	eng, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistry(),
		PrefsPath:             filepath.Join(t.TempDir(), "preferences.json"),
		Journal:               journal,
		DisableDefaultRunner:  true,
		DisableHookServer:     true,
		DisableStartupRefresh: true,
		Observer:              observer,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "recover"}); err != nil {
		t.Fatal(err)
	}
	waitJournal(t, "journal approval request", func() bool {
		current, err := eng.ThreadByID(th.ID)
		return err == nil && current.Status == "waiting" && eventSeen("approval.requested")
	})
	close(approvalRelease)
	waitJournal(t, "journal approval decision frame", func() bool {
		if !eventSeen("approval.resolved") {
			return false
		}
		current, err := eng.ThreadByID(th.ID)
		if err != nil || len(current.Messages) < 2 {
			return false
		}
		for _, m := range current.Messages {
			if len(m.Approvals) == 1 && m.Approvals[0].Decision == "approved" && m.Approvals[0].Headline == "echo replay" {
				return true
			}
		}
		return false
	})
	waitJournal(t, "journal question request", func() bool {
		current, err := eng.ThreadByID(th.ID)
		if err != nil || current.Status != "waiting" || len(current.Messages) < 2 {
			return false
		}
		questions := current.Messages[len(current.Messages)-1].Questions
		return len(questions) == 1 && questions[0].RunnerID == "replay-question"
	})
	close(questionRelease)
	waitJournal(t, "journal question reply frame", func() bool {
		current, err := eng.ThreadByID(th.ID)
		if err != nil || len(current.Messages) < 2 {
			return false
		}
		last := current.Messages[len(current.Messages)-1]
		return len(last.Questions) == 0 && len(last.QuestionHistory) == 1 &&
			last.QuestionHistory[0].Submitted && !last.QuestionHistory[0].Skipped &&
			len(last.QuestionHistory[0].Answers) == 1 && len(last.QuestionHistory[0].Answers[0].Selected) == 1 &&
			last.QuestionHistory[0].Answers[0].Selected[0] == 1 && current.Status == "running"
	})
	// The Steered frame only acknowledges an Engine-owned steer; it must never
	// duplicate transcript messages.
	close(steerRelease)
	waitJournal(t, "journal turn completion", func() bool {
		current, err := eng.ThreadByID(th.ID)
		return err == nil && current.Status == "ready"
	})
	_, _, acks := journal.snapshot()
	if len(acks) != 1 {
		t.Fatalf("journal acknowledges = %v", acks)
	}
	current, err := eng.ThreadByID(th.ID)
	if err != nil || len(current.Messages) != 2 || current.Messages[1].Text != "working done" {
		t.Fatalf("journal transcript = %+v, %v", current.Messages, err)
	}
	seen := map[string]int{}
	eventMu.Lock()
	for kind, count := range eventCounts {
		seen[kind] = count
	}
	eventMu.Unlock()
	for _, kind := range []string{"approval.requested", "approval.resolved", "question.updated", "question.resolved", "thread.finished"} {
		if seen[kind] == 0 {
			t.Fatalf("journal replay missed %q event; got %v", kind, seen)
		}
	}
}

func TestJournalSteerActionAndLocalTranscriptMatchForegroundSteer(t *testing.T) {
	journal := newSyntheticJournal()
	journal.frames = func(emit func(JournalEvent)) {
		emit(JournalEvent{Agent: &agent.Event{Kind: agent.EventText, Text: "first"}})
		action := <-journal.steerGate
		emit(JournalEvent{Steered: &JournalSteer{ID: action.Steer.ID, Text: action.Steer.Text}})
		emit(JournalEvent{Agent: &agent.Event{Kind: agent.EventText, Text: "after steer"}})
		emit(JournalEvent{Agent: &agent.Event{Kind: agent.EventDone}})
	}
	eng, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistry(),
		PrefsPath:             filepath.Join(t.TempDir(), "preferences.json"),
		Journal:               journal,
		DisableDefaultRunner:  true,
		DisableHookServer:     true,
		DisableStartupRefresh: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "first prompt"}); err != nil {
		t.Fatal(err)
	}
	waitJournal(t, "journal initial text", func() bool {
		current, err := eng.ThreadByID(th.ID)
		return err == nil && len(current.Messages) == 2 && current.Messages[1].Text == "first"
	})
	queued, err := eng.AddQueuedMessage(t.Context(), th.ID, SendMessageInput{Text: "steer me"})
	if err != nil {
		t.Fatal(err)
	}
	ok, err := eng.SteerQueuedMessage(t.Context(), th.ID, queued.ID)
	if err != nil || !ok {
		t.Fatalf("SteerQueuedMessage = (%v, %v)", ok, err)
	}
	waitJournal(t, "journal steered turn finished", func() bool {
		current, err := eng.ThreadByID(th.ID)
		return err == nil && current.Status == "ready" && len(current.Messages) == 4 &&
			current.Messages[2].Text == "steer me" && current.Messages[3].Text == "after steer"
	})
	_, actions, acks := journal.snapshot()
	if len(actions) != 1 || actions[0].Steer == nil || actions[0].Steer.Text != "steer me" || actions[0].Prompt != "steer me" || len(acks) != 1 {
		t.Fatalf("journal actions = %+v, acks = %v", actions, acks)
	}
}

func TestJournalCancelSendsCancelActionAndKeepsTranscriptReady(t *testing.T) {
	journal := newSyntheticJournal()
	release := make(chan struct{})
	journal.frames = func(emit func(JournalEvent)) {
		emit(JournalEvent{Agent: &agent.Event{Kind: agent.EventText, Text: "working"}})
		<-release
	}
	eng, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistry(),
		PrefsPath:             filepath.Join(t.TempDir(), "preferences.json"),
		Journal:               journal,
		DisableDefaultRunner:  true,
		DisableHookServer:     true,
		DisableStartupRefresh: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "long"}); err != nil {
		t.Fatal(err)
	}
	waitJournal(t, "journal turn running", func() bool {
		current, err := eng.ThreadByID(th.ID)
		return err == nil && current.Status == "running" && len(current.Messages) == 2 && current.Messages[1].Text == "working"
	})
	if err := eng.CancelThread(th.ID); err != nil {
		t.Fatal(err)
	}
	_, actions, _ := journal.snapshot()
	if len(actions) != 1 || !actions[0].Cancel {
		t.Fatalf("cancel actions = %+v", actions)
	}
	close(release)
	waitJournal(t, "journal turn cancelled", func() bool {
		current, err := eng.ThreadByID(th.ID)
		return err == nil && current.Status == "ready" && len(current.Messages) == 2 && !current.Messages[1].IsStreaming
	})
	if actions, _ := func() ([]JournalAction, []string) { _, a, k := journal.snapshot(); return a, k }(); len(actions) != 1 {
		t.Fatalf("cancelled journal turn sent unexpected actions: %+v", actions)
	}
}

func TestJournalNewTurnsRequirePreferenceWhileRecoveryStillUsesJournal(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	prefs := config.DefaultPreferences()
	prefs.Onboarded = true
	savedRun := &config.SavedAgentRun{ID: "0123456789abcdef0123456789abcdef", StartedAt: time.Now().UTC(), Request: []byte(`{"ThreadID":"th-recover","Prompt":"old prompt"}`)}
	prefs.Threads = []config.SavedThread{{
		ID: "th-recover", Workspace: "quick", Provider: "codex",
		Messages: []config.SavedMessage{
			{ID: "msg-u", IsUser: true, Text: "old prompt"},
			{ID: "msg-a", BackgroundRun: savedRun},
		},
	}}
	if err := config.SaveIndex(prefsPath, prefs); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveThreadMessages(prefsPath, "th-recover", prefs.Threads[0].Messages); err != nil {
		t.Fatal(err)
	}
	journal := &gatedSyntheticJournal{syntheticJournal: newSyntheticJournal()}
	runner := &fakeRunner{onStart: func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			emit(agent.Event{Kind: agent.EventText, Text: "local reply"})
			emit(agent.Event{Kind: agent.EventDone})
		}()
		return agent.NewRunHandle(func() {}, done), nil
	}}
	journal.frames = func(emit func(JournalEvent)) {
		emit(JournalEvent{Agent: &agent.Event{Kind: agent.EventText, Text: "recovered"}})
		emit(JournalEvent{Agent: &agent.Event{Kind: agent.EventDone}})
	}
	eng, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistry(),
		PrefsPath:             prefsPath,
		Journal:               journal,
		Runner:                runner,
		DisableHookServer:     true,
		DisableStartupRefresh: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	waitJournal(t, "persisted journal recovery", func() bool {
		current, err := eng.ThreadByID("th-recover")
		if err != nil || len(current.Messages) != 2 || current.Messages[1].Text != "recovered" {
			return false
		}
		_, _, acks := journal.snapshot()
		return len(acks) == 1 && acks[0] == savedRun.ID
	})
	_, _, acks := journal.snapshot()
	if len(acks) != 1 || acks[0] != savedRun.ID {
		t.Fatalf("recovered journal acks = %v", acks)
	}
	created, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SendMessage(t.Context(), created.ID, SendMessageInput{Text: "new prompt"}); err != nil {
		t.Fatal(err)
	}
	waitJournal(t, "gated journal routes new turn to local runner", func() bool {
		current, err := eng.ThreadByID(created.ID)
		return err == nil && len(current.Messages) == 2 && current.Messages[1].Text == "local reply"
	})
	submits, _, _ := journal.snapshot()
	if len(submits) != 0 {
		t.Fatalf("gated journal received new turn submits: %v", submits)
	}
}

type gatedSyntheticJournal struct {
	*syntheticJournal
}

func (g *gatedSyntheticJournal) AcceptsNewTurns() bool { return false }
