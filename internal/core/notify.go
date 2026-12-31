package core

import (
	"cove/internal/config"
	"cove/internal/harness"
)

// ThreadNotificationKind identifies why the Engine decided a host should
// notify the user for a thread. Cancellation is intentionally never notified.
type ThreadNotificationKind string

const (
	ThreadNotificationCompleted   ThreadNotificationKind = "completed"
	ThreadNotificationFailed      ThreadNotificationKind = "failed"
	ThreadNotificationInterrupted ThreadNotificationKind = "interrupted"
	ThreadNotificationQuestion    ThreadNotificationKind = "question"
)

// ThreadNotification is a detached snapshot emitted by the Engine after it owns
// an unread/waiting transition. Hosts implement Notifier to render OS or push
// notifications; they must not mutate transcript, queue, or run state.
type ThreadNotification struct {
	Kind             ThreadNotificationKind
	Thread           Thread
	Message          Message
	Question         Questionnaire
	QuestionOptional bool
	ErrorText        string
	Reason           string
}

func cloneNotificationMessage(m Message) Message {
	cp := m
	cp.ReasoningSteps = append([]string(nil), m.ReasoningSteps...)
	cp.PlanSteps = append([]PlanStep(nil), m.PlanSteps...)
	cp.Tools = append([]ToolCall(nil), m.Tools...)
	for i := range cp.Tools {
		cp.Tools[i].Images = append([]string(nil), cp.Tools[i].Images...)
		if cp.Tools[i].ExitCode != nil {
			code := *cp.Tools[i].ExitCode
			cp.Tools[i].ExitCode = &code
		}
	}
	cp.Questions = append([]Questionnaire(nil), m.Questions...)
	cp.ChangedFiles = CloneDiffFiles(m.ChangedFiles)
	cp.CI = append([]config.SavedCI(nil), m.CI...)
	cp.Images = append([]MessageImage(nil), m.Images...)
	cp.ImageFiles = append([]string(nil), m.ImageFiles...)
	cp.Files = append([]MessageFile(nil), m.Files...)
	cp.AttachmentFiles = append([]string(nil), m.AttachmentFiles...)
	cp.Suggestions = append([]string(nil), m.Suggestions...)
	cp.QuestionHistory = cloneQuestionHistory(m.QuestionHistory)
	if len(cp.QuestionHistory) > 0 {
		cp.SavedQuestions = projectSavedQuestions(cp.QuestionHistory)
	} else {
		cp.SavedQuestions = append([]byte(nil), m.SavedQuestions...)
	}
	cp.Approvals = append([]config.SavedApproval(nil), m.Approvals...)
	if m.Usage != nil {
		usage := *m.Usage
		cp.Usage = &usage
	}
	if m.CreatedPR != nil {
		pr := *m.CreatedPR
		cp.CreatedPR = &pr
	}
	if m.BackgroundRun != nil {
		run := *m.BackgroundRun
		cp.BackgroundRun = &run
	}
	cp.saved = nil
	return cp
}

func cloneNotificationQuestion(q Questionnaire) Questionnaire {
	cp := q
	cp.Items = make([]harness.QuestionItem, len(q.Items))
	for i, item := range q.Items {
		cp.Items[i] = cloneQuestionItem(item)
	}
	return cp
}
