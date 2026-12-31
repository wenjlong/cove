package harness

import "testing"

func TestQuestionNumberParse(t *testing.T) {
	number := QuestionNumber{Integer: true}
	if got, ok := number.Parse(" 42 "); !ok || got != int64(42) {
		t.Fatalf("Parse(42) = %v, %v", got, ok)
	}
	if _, ok := number.Parse("1.5"); ok {
		t.Fatal("integer parser accepted a fractional value")
	}
	min, max := 0.0, 10.0
	bounded := QuestionNumber{Minimum: &min, Maximum: &max}
	if got, ok := bounded.Parse("9.5"); !ok || got != 9.5 {
		t.Fatalf("Parse(9.5) = %v, %v", got, ok)
	}
	if _, ok := bounded.Parse("11"); ok {
		t.Fatal("parser accepted out-of-range value")
	}
}

func TestAllEventVariantsImplementSealedEvent(t *testing.T) {
	events := []Event{
		SessionBound{}, SessionInfo{}, TextDelta{}, ReasoningDelta{}, ToolEvent{},
		ToolDiscarded{}, PlanUpdated{}, UsageUpdated{}, StatusNote{}, CommandsChanged{},
		SessionConfigChanged{}, InteractionRequested{}, InteractionClosed{},
		BackgroundTasksChanged{}, GoalChanged{}, GoalUnsupported{}, SuggestionsUpdated{},
		LogEntry{},
	}
	for i, event := range events {
		if event == nil {
			t.Fatalf("event %d is nil", i)
		}
	}
}
