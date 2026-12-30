package core

import (
	"encoding/base64"
	"encoding/json"
	"testing"

	"cove/internal/agent"
	"cove/internal/harnessfixture"
)

func TestMessageSavedQuestionsWireProjection(t *testing.T) {
	msg := Message{
		ID:   "m-q",
		Role: "assistant",
		Text: "Answer",
		QuestionHistory: []QuestionHistoryEntry{{
			ID:        "q-1",
			Items:     []agent.QuestionItem{{Prompt: "Which color?", Options: []agent.QuestionOption{{Number: 1, Label: "Red"}}}},
			Answers:   []agent.QuestionAnswer{{Selected: []int{0}}},
			Submitted: true,
		}},
	}
	data, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("Unmarshal map: %v", err)
	}
	if _, ok := raw["QuestionHistory"]; ok {
		t.Fatalf("canonical QuestionHistory leaked into wire JSON: %s", data)
	}
	savedRaw, ok := raw["SavedQuestions"]
	if !ok {
		t.Fatalf("SavedQuestions missing from wire JSON: %s", data)
	}
	var savedB64 string
	if err := json.Unmarshal(savedRaw, &savedB64); err != nil {
		t.Fatalf("SavedQuestions is not a byte string: %v (%s)", err, savedRaw)
	}
	decoded, err := base64.StdEncoding.DecodeString(savedB64)
	if err != nil {
		t.Fatalf("SavedQuestions base64: %v", err)
	}
	var history []QuestionHistoryEntry
	if err := json.Unmarshal(decoded, &history); err != nil {
		t.Fatalf("SavedQuestions JSON: %v (%s)", err, decoded)
	}
	if len(history) != 1 || history[0].ID != "q-1" || !history[0].Submitted ||
		len(history[0].Items) != 1 || history[0].Items[0].Prompt != "Which color?" ||
		len(history[0].Answers) != 1 || len(history[0].Answers[0].Selected) != 1 || history[0].Answers[0].Selected[0] != 0 {
		t.Fatalf("SavedQuestions projection = %+v", history)
	}

	empty, err := json.Marshal(Message{ID: "m-empty", Role: "user", Text: "hi"})
	if err != nil {
		t.Fatalf("Marshal empty: %v", err)
	}
	var emptyRaw map[string]json.RawMessage
	if err := json.Unmarshal(empty, &emptyRaw); err != nil {
		t.Fatalf("Unmarshal empty map: %v", err)
	}
	if saved, ok := emptyRaw["SavedQuestions"]; !ok || string(saved) != "null" {
		t.Fatalf("empty message SavedQuestions = %s (present=%v), want null", saved, ok)
	}
}

func TestSnapshotWireProjectionPreservesSavedQuestions(t *testing.T) {
	eng, err := NewEngine(Options{Harnesses: harnessfixture.NewRegistry(),
		DisableHookServer:     true,
		DisableStartupRefresh: true,
		DisableDefaultRunner:  true,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	if _, err := eng.RegisterDesktopThread(Thread{
		ID: "th-wire", Title: "Wire", Status: "ready",
		Messages: []Message{
			{ID: "m-wire", Role: "assistant", Text: "History"},
		},
	}); err != nil {
		t.Fatalf("RegisterDesktopThread: %v", err)
	}
	eng.mu.Lock()
	th := eng.findThreadLocked("th-wire")
	th.Messages[0].QuestionHistory = []QuestionHistoryEntry{{
		ID:        "q-wire",
		Items:     []agent.QuestionItem{{Prompt: "Proceed?"}},
		Submitted: true,
		Skipped:   false,
	}}
	eng.mu.Unlock()

	thread, err := eng.ThreadByID("th-wire")
	if err != nil {
		t.Fatalf("ThreadByID: %v", err)
	}
	data, err := json.Marshal(thread)
	if err != nil {
		t.Fatalf("Marshal thread: %v", err)
	}
	var wire struct {
		ID       string
		Messages []map[string]json.RawMessage
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatalf("Unmarshal thread: %v", err)
	}
	if wire.ID != "th-wire" || len(wire.Messages) != 1 {
		t.Fatalf("thread wire messages = %+v", wire)
	}
	msgRaw := wire.Messages[0]
	if _, ok := msgRaw["QuestionHistory"]; ok {
		t.Fatal("thread detail wire leaked canonical QuestionHistory")
	}
	saved, ok := msgRaw["SavedQuestions"]
	if !ok || string(saved) == "null" {
		t.Fatalf("thread detail wire SavedQuestions = %s present=%v", saved, ok)
	}
	msg, err := eng.WorkspaceThreadMessageByID("th-wire", "m-wire")
	if err != nil {
		t.Fatalf("WorkspaceThreadMessageByID: %v", err)
	}
	msgData, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("Marshal message: %v", err)
	}
	var msgFields map[string]json.RawMessage
	if err := json.Unmarshal(msgData, &msgFields); err != nil {
		t.Fatalf("Unmarshal message: %v", err)
	}
	if _, ok := msgFields["QuestionHistory"]; ok {
		t.Fatal("message wire leaked canonical QuestionHistory")
	}
	if saved, ok := msgFields["SavedQuestions"]; !ok || string(saved) == "null" {
		t.Fatalf("message wire SavedQuestions = %s present=%v", saved, ok)
	}
}
