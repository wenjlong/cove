package agent

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"cove/internal/harness"
)

// eventSink serializes adapter -> Engine event delivery and owns the Run's
// exactly-once Completion channel.
type eventSink struct {
	mu        sync.Mutex
	ended     bool
	emit      func(harness.Event)
	observe   func(harness.Event)
	done      chan harness.Completion
	closeOnce sync.Once
}

func newEventSink(emit func(harness.Event), observe func(harness.Event)) *eventSink {
	if emit == nil {
		emit = func(harness.Event) {}
	}
	return &eventSink{
		emit:    emit,
		observe: observe,
		done:    make(chan harness.Completion, 1),
	}
}

func (s *eventSink) Emit(event harness.Event) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	s.emitLocked(event)
}

func (s *eventSink) emitLocked(event harness.Event) {
	if s.observe != nil {
		s.observe(event)
	}
	s.emit(event)
}

// Complete emits any final interaction-closed events (via before, while the
// sink is still open) and then delivers the Completion and closes Done once.
func (s *eventSink) Complete(completion harness.Completion, before func(emitLocked func(harness.Event))) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return false
	}
	if before != nil {
		before(s.emitLocked)
	}
	s.ended = true
	if completion.Outcome == "" {
		completion.Outcome = harness.OutcomeCompleted
	}
	s.done <- completion
	s.closeOnce.Do(func() { close(s.done) })
	return true
}

func (s *eventSink) Ended() bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ended
}

func (s *eventSink) EmitInteractionClosed(ref harness.InteractionRef) {
	s.Emit(harness.InteractionClosed{Ref: ref})
}

func (s *eventSink) Done() <-chan harness.Completion {
	if s == nil {
		ch := make(chan harness.Completion, 1)
		ch <- harness.Completion{Outcome: harness.OutcomeCompleted}
		close(ch)
		return ch
	}
	return s.done
}

func completeRunSink(sink *eventSink, hub *interactionHub, runToken string, completion harness.Completion) {
	if sink == nil {
		return
	}
	sink.Complete(completion, func(emitLocked func(harness.Event)) {
		if hub == nil || runToken == "" {
			return
		}
		for _, ref := range hub.detachRun(runToken) {
			emitLocked(harness.InteractionClosed{Ref: ref})
		}
	})
}

func uniqueTasks(tasks []BackgroundTask) []BackgroundTask {
	seen := make(map[string]bool, len(tasks))
	return slices.DeleteFunc(tasks, func(task BackgroundTask) bool {
		if task.ID == "" || seen[task.ID] {
			return true
		}
		seen[task.ID] = true
		return false
	})
}

type taskList struct {
	mu    sync.Mutex
	tasks []BackgroundTask
}

func (l *taskList) replace(tasks []BackgroundTask) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if slices.Equal(tasks, l.tasks) {
		return false
	}
	l.tasks = tasks
	return true
}

func (l *taskList) contains(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return id != "" && slices.ContainsFunc(l.tasks, func(task BackgroundTask) bool { return task.ID == id })
}

func (l *taskList) active() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.tasks) > 0
}

type codexTerminals struct {
	taskList
	rpc     func(context.Context, string, any) (codexRPCMessage, error)
	refresh chan struct{}
}

func (c *codexTerminals) stop(ctx context.Context, thread, id string) bool {
	if !c.contains(id) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	resp, err := c.rpc(ctx, "thread/backgroundTerminals/terminate", map[string]string{"threadId": thread, "processId": id})
	var result struct{ Terminated bool }
	if err != nil || resp.Error != nil || json.Unmarshal(resp.Result, &result) != nil || !result.Terminated {
		return false
	}
	select {
	case c.refresh <- struct{}{}:
	default:
	}
	return true
}

// The list RPC covers the entire thread. Only show terminals that can be
// matched to command items observed by this run, including on resume.
func (c *codexTerminals) list(ctx context.Context, thread string, commands map[string]string) ([]BackgroundTask, bool) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	params := map[string]string{"threadId": thread}
	var tasks []BackgroundTask
	for {
		resp, err := c.rpc(ctx, "thread/backgroundTerminals/list", params)
		var page struct {
			Data       []struct{ ProcessID, ItemID, Command string }
			NextCursor string
		}
		if err != nil || resp.Error != nil || json.Unmarshal(resp.Result, &page) != nil || page.Data == nil {
			return nil, false
		}
		for _, row := range page.Data {
			if row.ProcessID != "" && commands[row.ItemID] == row.ProcessID {
				tasks = append(tasks, BackgroundTask{ID: row.ProcessID, ToolID: row.ItemID, Label: row.Command})
			}
		}
		if page.NextCursor == "" {
			return uniqueTasks(tasks), true
		}
		if params["cursor"] == page.NextCursor {
			return nil, false
		}
		params["cursor"] = page.NextCursor
	}
}
