package core

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/harness"
)

var ErrThreadBusy = errors.New("thread is busy")

// EditMessageInput carries the typed replacement prompt for an edited user
// message. Handoff is host-only hidden context and is never persisted.
type EditMessageInput struct {
	Text             string
	Attachments      []AttachmentUpload
	LocalAttachments []StagedAttachment
	QuotedFiles      []string
	PermissionMode   string
	AttachedSummary  string
	Handoff          *Handoff
}

// RetryMessageInput carries the host-only hidden context for a retried prompt.
type RetryMessageInput struct {
	Handoff        *Handoff
	PermissionMode string
}

func (in EditMessageInput) sendInput() SendMessageInput {
	return SendMessageInput{
		Text:             in.Text,
		Attachments:      in.Attachments,
		LocalAttachments: in.LocalAttachments,
		QuotedFiles:      in.QuotedFiles,
		PermissionMode:   in.PermissionMode,
		AttachedSummary:  in.AttachedSummary,
		Handoff:          in.Handoff,
	}
}

func (e *Engine) stageMessageAttachments(in SendMessageInput) ([]StagedAttachment, func(), error) {
	root := AttachmentCacheDir()
	e.mu.RLock()
	if e.attachmentCacheDir != "" {
		root = e.attachmentCacheDir
	} else if e.prefsPath != "" {
		root = filepath.Join(filepath.Dir(e.prefsPath), "attachments")
	}
	e.mu.RUnlock()
	var attachments []StagedAttachment
	cleanup := func() {}
	if len(in.LocalAttachments) > 0 {
		attachments = append(attachments, in.LocalAttachments...)
	}
	if len(in.Attachments) > 0 {
		staged, stagedCleanup, err := StageAttachments(root, in.Attachments)
		if err != nil {
			return nil, nil, err
		}
		attachments = append(attachments, staged...)
		cleanup = stagedCleanup
	}
	return attachments, cleanup, nil
}

func (e *Engine) normalizedMessagePermission(ctx context.Context, th *Thread, raw string) (agent.PermissionMode, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	adapter, err := resolveHarnessFromRegistry(e.harnesses, th.Provider)
	if err != nil {
		return "", err
	}
	mode, err := e.normalizePermissionInput(ctx, adapter, harness.CatalogScope{WorkspaceDir: th.WorktreePath}, raw)
	if err != nil {
		return "", err
	}
	return agent.PermissionMode(mode), nil
}

func (e *Engine) buildIncomingUserMessage(ctx context.Context, th *Thread, text string, in SendMessageInput, attachments []StagedAttachment) (Message, error) {
	text = strings.TrimSpace(text)
	attachedSummary := strings.TrimSpace(in.AttachedSummary)
	if attachedSummary == "" && len(attachments) > 0 {
		names := make([]string, 0, len(attachments))
		for _, a := range attachments {
			if a.Name != "" {
				names = append(names, a.Name)
			}
		}
		attachedSummary = strings.Join(names, ", ")
	}
	permissionMode, err := e.normalizedMessagePermission(ctx, th, in.PermissionMode)
	if err != nil {
		return Message{}, err
	}
	userMsg := Message{
		ID:              "msg-" + randomHex(4),
		Role:            "user",
		Text:            text,
		AttachedSummary: attachedSummary,
		PermissionMode:  permissionMode,
	}
	if in.Handoff != nil {
		userMsg.HandoffFrom = in.Handoff.From
		userMsg.HandoffTo = in.Handoff.To
	}
	for _, attachment := range attachments {
		if attachment.IsImage {
			userMsg.ImageFiles = append(userMsg.ImageFiles, attachment.Path)
		} else if attachment.Path != "" {
			userMsg.AttachmentFiles = append(userMsg.AttachmentFiles, attachment.Path)
		}
	}
	return userMsg, nil
}

func (e *Engine) validateEditableThreadLocked(th *Thread) error {
	if th == nil {
		return ErrThreadNotFound
	}
	if e.removingWorktrees[filepath.Clean(th.WorktreePath)] {
		return ErrWorktreeBusy
	}
	if e.activeRuns[th.ID] != nil || th.Status == "running" || th.Status == "waiting" || len(th.queue) > 0 {
		return ErrThreadBusy
	}
	if len(th.Messages) > 0 && th.Messages[len(th.Messages)-1].IsStreaming {
		return ErrThreadBusy
	}
	return nil
}

func findUserMessageIndex(th *Thread, messageID string) (int, int, error) {
	if th == nil {
		return -1, -1, ErrThreadNotFound
	}
	idx := -1
	for i := range th.Messages {
		if th.Messages[i].ID == messageID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return -1, -1, ErrMessageNotFound
	}
	if th.Messages[idx].Role != "user" {
		return -1, -1, errors.New("only user messages can be edited or retried")
	}
	lastUser := -1
	for i := len(th.Messages) - 1; i >= 0; i-- {
		if th.Messages[i].Role == "user" {
			lastUser = i
			break
		}
	}
	return idx, lastUser, nil
}

// EditMessage atomically rewrites a thread at messageID: the target user
// message and every later message are replaced by a fresh turn carrying the
// edited prompt, with a reset agent session. Validation, persistence, status
// transitions, and commit-then-publish live here.
func (e *Engine) EditMessage(ctx context.Context, threadID, messageID string, in EditMessageInput) (Thread, error) {
	sendIn := in.sendInput()
	text := strings.TrimSpace(sendIn.Text)
	if text == "" && len(sendIn.Attachments) == 0 && len(sendIn.LocalAttachments) == 0 {
		return Thread{}, errors.New("message text is required")
	}
	attachments, cleanup, err := e.stageMessageAttachments(sendIn)
	if err != nil {
		return Thread{}, err
	}
	accepted := false
	defer func() {
		if !accepted {
			cleanup()
		}
	}()

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return Thread{}, errors.New("engine is closed")
	}
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Thread{}, ErrThreadNotFound
	}
	if err := e.validateEditableThreadLocked(th); err != nil {
		e.mu.Unlock()
		return Thread{}, err
	}
	idx, lastUser, err := findUserMessageIndex(th, messageID)
	if err != nil {
		e.mu.Unlock()
		return Thread{}, err
	}
	if idx != lastUser {
		e.mu.Unlock()
		return Thread{}, errors.New("only the latest user message can be edited")
	}
	if e.runner == nil && journalForNewTurns(e.journal) == nil {
		e.mu.Unlock()
		return Thread{}, errors.New("agent CLI is unavailable")
	}
	userMsg, err := e.buildIncomingUserMessage(ctx, th, text, sendIn, attachments)
	if err != nil {
		e.mu.Unlock()
		return Thread{}, err
	}
	origSnap := cloneThreadForRollback(th)
	th.Messages = slices.Clone(th.Messages[:idx])
	th.SessionID = ""
	th.ForkPending = false
	th.CacheGeneration = randomHex(4)
	th.ContextWindowID = ""
	th.ContextOptions = nil
	th.ContextUsed = 0
	th.ContextWindow = 0
	th.AvailableCommands = nil
	th.Goal = nil
	th.Tasks = nil
	th.TUIStartedAt = ""
	accepted = true
	sendIn.Attachments = nil
	startErr := e.startTurnLocked(ctx, th, userMsg, sendIn, attachments, false, &origSnap)
	if startErr != nil {
		var pf persistFailure
		if errors.As(startErr, &pf) {
			*th = origSnap
		}
		return Thread{}, startErr
	}
	e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
	return e.WorkspaceThreadByID(threadID)
}

// RetryMessage appends a new turn using the prompt and attachments of the
// target user message. Handoff may decorate the outgoing request without
// repeating provider switches on the persisted transcript.
func (e *Engine) RetryMessage(ctx context.Context, threadID, messageID string, in RetryMessageInput) (Thread, error) {
	e.mu.RLock()
	pre := e.findThreadLocked(threadID)
	if pre == nil {
		e.mu.RUnlock()
		return Thread{}, ErrThreadNotFound
	}
	idx := -1
	for i := range pre.Messages {
		if pre.Messages[i].ID == messageID {
			idx = i
			break
		}
	}
	if idx < 0 {
		e.mu.RUnlock()
		return Thread{}, ErrMessageNotFound
	}
	target := pre.Messages[idx]
	targetText := target.Text
	targetRole := target.Role
	targetImageFiles := slices.Clone(target.ImageFiles)
	targetAttachmentFiles := slices.Clone(target.AttachmentFiles)
	targetQuotedFiles := slices.Clone(target.QuotedFiles)
	targetAttachedSummary := target.AttachedSummary
	e.mu.RUnlock()
	if targetRole != "user" {
		return Thread{}, errors.New("only user messages can be retried")
	}

	var localAtts []StagedAttachment
	for _, p := range targetImageFiles {
		if strings.TrimSpace(p) != "" {
			localAtts = append(localAtts, StagedAttachment{Name: filepath.Base(p), Path: p, IsImage: true})
		}
	}
	for _, p := range targetAttachmentFiles {
		if strings.TrimSpace(p) != "" {
			localAtts = append(localAtts, StagedAttachment{Name: filepath.Base(p), Path: p})
		}
	}
	text := strings.TrimSpace(targetText)
	if text == "" && len(localAtts) == 0 {
		return Thread{}, errors.New("message text is required")
	}
	sendIn := SendMessageInput{
		Text:             text,
		LocalAttachments: localAtts,
		QuotedFiles:      targetQuotedFiles,
		AttachedSummary:  targetAttachedSummary,
		PermissionMode:   in.PermissionMode,
		Handoff:          in.Handoff,
	}

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return Thread{}, errors.New("engine is closed")
	}
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Thread{}, ErrThreadNotFound
	}
	if err := e.validateEditableThreadLocked(th); err != nil {
		e.mu.Unlock()
		return Thread{}, err
	}
	idx, lastUser, err := findUserMessageIndex(th, messageID)
	if err != nil {
		e.mu.Unlock()
		return Thread{}, err
	}
	if idx != lastUser {
		e.mu.Unlock()
		return Thread{}, errors.New("only the latest user message can be retried")
	}
	if e.runner == nil && journalForNewTurns(e.journal) == nil {
		e.mu.Unlock()
		return Thread{}, errors.New("agent CLI is unavailable")
	}
	userMsg, err := e.buildIncomingUserMessage(ctx, th, text, SendMessageInput{
		Text:            sendIn.Text,
		AttachedSummary: sendIn.AttachedSummary,
		PermissionMode:  sendIn.PermissionMode,
	}, localAtts)
	if err != nil {
		e.mu.Unlock()
		return Thread{}, err
	}
	// A retried prompt never repeats the original cross-agent switch marker.
	userMsg.HandoffFrom, userMsg.HandoffTo = "", ""
	startErr := e.startTurnLocked(ctx, th, userMsg, sendIn, localAtts, false, nil)
	if startErr != nil {
		return Thread{}, startErr
	}
	e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
	return e.WorkspaceThreadByID(threadID)
}

// DeleteMessage removes one transcript message atomically and persists the
// resulting thread state.
func (e *Engine) DeleteMessage(ctx context.Context, threadID, messageID string) (Thread, error) {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return Thread{}, errors.New("engine is closed")
	}
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Thread{}, ErrThreadNotFound
	}
	if e.removingWorktrees[filepath.Clean(th.WorktreePath)] {
		e.mu.Unlock()
		return Thread{}, ErrWorktreeBusy
	}
	if e.activeRuns[threadID] != nil || th.Status == "waiting" || th.Status == "running" || len(th.queue) > 0 {
		e.mu.Unlock()
		return Thread{}, ErrThreadBusy
	}
	idx := -1
	for i := range th.Messages {
		if th.Messages[i].ID == messageID {
			idx = i
			break
		}
	}
	if idx < 0 {
		e.mu.Unlock()
		return Thread{}, ErrMessageNotFound
	}
	if th.Messages[idx].IsStreaming {
		e.mu.Unlock()
		return Thread{}, ErrThreadBusy
	}
	threadSnap := cloneThreadForRollback(th)
	th.Messages = slices.Delete(th.Messages, idx, idx+1)
	if len(th.Messages) == 0 {
		th.Snippet = ""
	} else {
		th.Snippet = cleanSnippet(th.Messages)
	}
	th.UpdatedAt = time.Now().UTC()
	if err := e.commitThreadLocked(th, threadSnap, true); err != nil {
		e.mu.Unlock()
		return Thread{}, err
	}
	e.bumpMessageRevision(threadID, messageID)
	e.mu.Unlock()
	e.deltas.flushThread(threadID)
	e.publishEvent("thread.updated", map[string]string{"thread_id": threadID})
	return e.WorkspaceThreadByID(threadID)
}
