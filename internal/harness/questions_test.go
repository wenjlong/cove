package harness

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExtractQuestionPromptNeutral(t *testing.T) {
	src := strings.Join([]string{
		"Intro sentence before checking files.",
		"",
		"Which targets should we build? (select all that apply)",
		"",
		"- [1] (Recommended) macOS",
		"- [2] Linux",
		"- [3] Other (specify)",
		"",
		"Trailing note.",
	}, "\r\n")

	got, ok := ExtractQuestionPrompt(src)
	if !ok || got == nil {
		t.Fatal("expected questionnaire match")
	}
	if got.BeforeText != "Intro sentence before checking files." {
		t.Fatalf("BeforeText = %q", got.BeforeText)
	}
	if got.AfterText != "Trailing note." {
		t.Fatalf("AfterText = %q", got.AfterText)
	}
	if got.EndOffset <= 0 || got.EndOffset > len(src) {
		t.Fatalf("EndOffset = %d out of range [1..%d]", got.EndOffset, len(src))
	}
	if !strings.HasSuffix(src[:got.EndOffset], "- [3] Other (specify)") {
		t.Fatalf("EndOffset cut at %q", src[:got.EndOffset])
	}
	if len(got.Questions) != 1 {
		t.Fatalf("len(Questions) = %d, want 1", len(got.Questions))
	}
	q := got.Questions[0]
	if !q.MultiSelect || !q.HasOther {
		t.Fatalf("unexpected flags: MultiSelect=%v HasOther=%v", q.MultiSelect, q.HasOther)
	}
	if !q.Options[0].Recommended || q.Options[0].Label != "macOS" {
		t.Fatalf("unexpected first option: %+v", q.Options[0])
	}
}

func TestExtractQuestionPromptSkipsCodeFenceAndGluedPreamble(t *testing.T) {
	src := strings.Join([]string{
		"```md",
		"Ignored?",
		"- [1] Alpha",
		"- [2] Beta",
		"```",
		"",
		"Please confirm the configuration details before I start: Which runtime should we use?",
		"",
		"- [1] Go (Recommended)",
		"- [2] Rust",
	}, "\n")

	got, ok := ExtractQuestionPrompt(src)
	if !ok || got == nil {
		t.Fatal("expected questionnaire match")
	}
	if len(got.Questions) != 1 {
		t.Fatalf("len(Questions) = %d, want 1", len(got.Questions))
	}
	if got.Questions[0].Prompt != "Which runtime should we use?" {
		t.Fatalf("Prompt = %q", got.Questions[0].Prompt)
	}
	if !strings.Contains(got.BeforeText, "Please confirm the configuration details before I start:") {
		t.Fatalf("expected preamble in BeforeText, got %q", got.BeforeText)
	}
}

func TestParseStructuredQuestionsAndFormatting(t *testing.T) {
	raw := json.RawMessage(`{
		"questions": [
			{
				"question": "Pick runtime",
				"options": ["(Recommended) Go", "Rust"]
			},
			{
				"header": "Pick extras",
				"multiSelect": true,
				"options": [
					{"label": "CLI", "description": "Command-line tool"},
					{"title": "Other", "value": "other"}
				]
			}
		]
	}`)
	items := ParseStructuredQuestions(raw)
	if len(items) != 2 {
		t.Fatalf("len(items) = %d, want 2", len(items))
	}
	if items[0].Options[0].Label != "Go" || !items[0].Options[0].Recommended || items[0].Options[0].Value != "(Recommended) Go" {
		t.Fatalf("unexpected items[0].Options[0]: %+v", items[0].Options[0])
	}
	if !items[1].MultiSelect || !items[1].HasOther || items[1].Options[0].Description != "Command-line tool" {
		t.Fatalf("unexpected items[1]: %+v", items[1])
	}

	reply := FormatQuestionReply(items, []QuestionAnswer{
		{Selected: []int{0}},
		{Selected: []int{0}, Other: "SDK"},
	}, "Other")
	want := "1. Pick runtime\n[1] Go\n\n2. Pick extras\n[1] CLI\nOther: SDK"
	if reply != want {
		t.Fatalf("FormatQuestionReply = %q, want %q", reply, want)
	}
}

func TestPublicQuestionAndAnswerRedactionAndAsyncFormat(t *testing.T) {
	items := []QuestionItem{
		{
			Prompt:    "API Token",
			IsSecret:  true,
			TextInput: &QuestionTextInput{Placeholder: "tok", Prefill: "super-secret"},
		},
		{
			Prompt: "Deploy   target",
			Options: []QuestionOption{
				{Number: 1, Label: "staging"},
				{Number: 2, Label: "prod"},
			},
		},
	}

	pubQs := PublicQuestions(items)
	if pubQs[0].TextInput.Prefill != "" {
		t.Fatalf("expected secret prefill stripped, got %q", pubQs[0].TextInput.Prefill)
	}
	if items[0].TextInput.Prefill != "super-secret" {
		t.Fatal("PublicQuestions mutated original slice's TextInput")
	}

	answers := []QuestionAnswer{
		{Other: "secret-value"},
		{Selected: []int{1}},
	}
	pubAs := PublicAnswers(items, answers)
	if pubAs[0].Other != "" || len(pubAs[0].Selected) != 0 {
		t.Fatalf("expected secret answer cleared, got %+v", pubAs[0])
	}
	if len(pubAs[1].Selected) != 1 || pubAs[1].Selected[0] != 1 {
		t.Fatalf("expected public answer preserved, got %+v", pubAs[1])
	}
	if PublicAnswers(items, answers[:1]) != nil {
		t.Fatal("expected nil when item and answer lengths differ")
	}

	async := FormatAsyncReply(items, answers)
	want := "> Deploy target\n\nprod"
	if async != want {
		t.Fatalf("FormatAsyncReply = %q, want %q", async, want)
	}
}
