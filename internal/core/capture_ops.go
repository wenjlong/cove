package core

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"cove/internal/config"
	"cove/internal/harness"
	"cove/internal/harness/compat"
)

// ErrSessionAlreadyImported reports that a local CLI session is already linked
// to a canonical thread for the same provider.
var ErrSessionAlreadyImported = errors.New("session is already imported")

// TUISyncInput carries a captured CLI session transcript and recovery state for
// one thread. The Engine owns session binding, transcript alignment, placeholder
// title upgrade, and TUI recovery metadata.
type TUISyncInput struct {
	// Ref and Transcript are the neutral Registry-produced session shape. The
	// legacy SessionID/Turns fields remain accepted for direct host callers.
	Ref             harness.SessionRef
	Transcript      harness.SessionTranscript
	SessionID       string
	Turns           []harness.SessionTurn
	TUIStartedAt    string
	CacheGeneration string
}

// TUISyncResult returns the committed canonical thread plus the semantic
// changes observed by the caller.
type TUISyncResult struct {
	Thread            Thread
	TranscriptChanged bool
	SessionBound      bool
	TitleChanged      bool
}

// ExternalToolInput is one completed tool call imported from an external
// workspace snapshot.
type ExternalToolInput struct {
	ID       string
	Kind     string
	Label    string
	Command  string
	Detail   string
	ExitCode *int
	Failed   bool
}

// ExternalMessageInput is one message imported from an external workspace.
type ExternalMessageInput struct {
	ID             string
	IsUser         bool
	Text           string
	ReasoningSteps []string
	Tools          []ExternalToolInput
}

// ExternalThreadInput describes a new canonical thread imported from an
// external workspace snapshot.
type ExternalThreadInput struct {
	ID                string
	RepoID            string
	RepoName          string
	Title             string
	Branch            string
	BaseBranch        string
	WorktreePath      string
	Workspace         string
	Provider          string
	ModelID           string
	ModelLabel        string
	Effort            string
	ServiceTier       string
	SessionID         string
	PermissionMode    string
	Pinned            bool
	ExternalSource    string
	ExternalID        string
	ExternalUpdatedAt string
	UpdatedAt         time.Time
	Messages          []ExternalMessageInput
}

// ExternalThreadSyncInput describes one external workspace thread snapshot
// merged into an existing canonical thread.
type ExternalThreadSyncInput struct {
	Title             string
	Branch            string
	ModelID           string
	ModelLabel        string
	Effort            string
	ServiceTier       string
	NativeSessionID   string
	ExternalSource    string
	ExternalID        string
	ExternalUpdatedAt string
	UpdatedAt         time.Time
	Messages          []ExternalMessageInput
}

// ExternalThreadSyncResult returns the committed canonical thread and whether
// the sync changed it.
type ExternalThreadSyncResult struct {
	Thread  Thread
	Updated bool
}

// LocalSessionImportInput describes a local CLI session imported as a new
// quick-chat thread.
type LocalSessionImportInput struct {
	// Ref and Transcript are the neutral Registry-produced session shape. The
	// legacy Provider/SessionID/Title/Turns fields remain accepted for direct
	// host callers.
	Ref            harness.SessionRef
	Transcript     harness.SessionTranscript
	ID             string
	Title          string
	Provider       string
	SessionID      string
	ImportedDir    string
	ModelID        string
	ModelLabel     string
	Effort         string
	PermissionMode string
	UpdatedAt      time.Time
	Turns          []harness.SessionTurn
}

func shortBranchName(branch string) string {
	for _, prefix := range []string{"feat/", "fix/", "chore/", "task/"} {
		if strings.HasPrefix(branch, prefix) {
			return strings.TrimPrefix(branch, prefix)
		}
	}
	return branch
}

func sessionPromptTitle(text string) string {
	return truncate(strings.Join(strings.Fields(text), " "), 44)
}

func savedUsageFromAgent(u *harness.Usage) *config.SavedUsage {
	if u == nil {
		return nil
	}
	return &config.SavedUsage{
		InputTokens:    u.InputTokens,
		OutputTokens:   u.OutputTokens,
		CachedTokens:   u.CachedTokens,
		ThinkingTokens: u.ThinkingTokens,
		TotalTokens:    u.TotalTokens,
		ContextUsed:    u.ContextUsed,
		ContextWindow:  u.ContextWindow,
		CostUSD:        u.CostUSD,
	}
}

// CleanSnippet derives the canonical one-line thread snippet from a transcript.
func CleanSnippet(msgs []Message) string {
	return cleanSnippet(msgs)
}

// UpgradeSessionTitle upgrades a placeholder branch/empty title from the first
// non-empty user message. It returns the original title when no upgrade applies.
func UpgradeSessionTitle(current, branch string, messages []Message) (string, bool) {
	cur := strings.TrimSpace(current)
	if cur != "" && !strings.EqualFold(cur, branch) && !strings.EqualFold(cur, shortBranchName(branch)) {
		return current, false
	}
	for _, m := range messages {
		if m.Role != "user" {
			continue
		}
		text := strings.TrimSpace(m.Text)
		if text == "" {
			continue
		}
		title := sessionPromptTitle(text)
		if title == "" || title == current {
			return current, false
		}
		return title, true
	}
	return current, false
}

func isSyntheticHookMessage(m Message) bool {
	if m.Role == "user" {
		return false
	}
	return len(m.Approvals) > 0 && len(m.Tools) == 0 && len(m.ReasoningSteps) == 0 && strings.HasPrefix(m.ID, "msg-hook")
}

func findMatchingTurn(turns []harness.SessionTurn, start int, isUser bool, text string) int {
	for k := start; k < len(turns); k++ {
		if turns[k].IsUser != isUser {
			continue
		}
		if textsAlign(text, turns[k].Text) {
			return k
		}
	}
	return -1
}

func textsAlign(existingText, incomingText string) bool {
	a := normalizeSyncText(existingText)
	b := normalizeSyncText(incomingText)
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	short, long := a, b
	if len(short) > len(long) {
		short, long = long, short
	}
	if len(short) >= 8 && strings.Contains(long, short) {
		return true
	}
	return false
}

func normalizeSyncText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Join(strings.Fields(s), " ")
}

func syncedToolsEqual(existing []ToolCall, incoming []harness.SessionToolCall) bool {
	if len(existing) != len(incoming) {
		return false
	}
	for i, tc := range incoming {
		it := existing[i]
		if it.Label != tc.Label || it.Target != tc.Target || it.Summary != tc.Summary ||
			it.Output != tc.Detail || it.Failed != tc.Failed {
			return false
		}
	}
	return true
}

func syncedThinkingEqual(existing []string, incoming []string) bool {
	var clean []string
	for _, s := range incoming {
		if s = strings.TrimSpace(s); s != "" {
			clean = append(clean, s)
		}
	}
	if len(existing) != len(clean) {
		return false
	}
	for i := range clean {
		if existing[i] != clean[i] {
			return false
		}
	}
	return true
}

func populateSyncedAssistantWork(msg *Message, turn harness.SessionTurn) {
	if len(turn.Reasoning) == 0 && len(turn.Tools) == 0 {
		msg.ReasoningSteps = nil
		msg.Tools = nil
		return
	}
	var tools []ToolCall
	var steps []string
	for _, step := range turn.Reasoning {
		step = strings.TrimSpace(step)
		if step == "" {
			continue
		}
		steps = append(steps, step)
		tools = append(tools, ToolCall{
			ID:     "rs-item-" + randomHex(4),
			Kind:   "reasoning",
			Output: step,
		})
	}
	if len(steps) > 0 {
		msg.ReasoningSteps = steps
	} else {
		msg.ReasoningSteps = nil
	}
	for _, tc := range turn.Tools {
		id := tc.ID
		if id == "" {
			id = "tc-" + randomHex(4)
		}
		kind := tc.Kind
		if kind == "" {
			kind = compat.KindForAction(tc.Action, "file")
		}
		tools = append(tools, ToolCall{
			ID:      id,
			Kind:    kind,
			Action:  tc.Action,
			Target:  tc.Target,
			Summary: tc.Summary,
			Label:   tc.Label,
			Output:  tc.Detail,
			Failed:  tc.Failed,
		})
	}
	if len(tools) > 0 {
		msg.Tools = tools
	} else {
		msg.Tools = nil
	}
}

func updateSyncedAssistantMessage(msg *Message, turn harness.SessionTurn) bool {
	newText := strings.TrimSpace(turn.Text)
	var oldTools []ToolCall
	for _, it := range msg.Tools {
		if it.Kind != "reasoning" {
			oldTools = append(oldTools, it)
		}
	}
	oldThinking := msg.ReasoningSteps
	toolsChanged := !syncedToolsEqual(oldTools, turn.Tools)
	thinkingChanged := !syncedThinkingEqual(oldThinking, turn.Reasoning)
	if newText == msg.Text && !toolsChanged && !thinkingChanged {
		return false
	}
	if len(newText) < len(msg.Text) && len(turn.Tools) <= len(oldTools) && len(turn.Reasoning) <= len(oldThinking) && !toolsChanged && !thinkingChanged {
		return false
	}
	msg.Text = newText
	populateSyncedAssistantWork(msg, turn)
	return true
}

func alignSessionTranscript(existing []Message, incoming []harness.SessionTurn) (int, bool) {
	if len(existing) == 0 {
		return 0, false
	}
	j := 0
	updatedTail := false
	prevMatchedUser := false
	for i := 0; i < len(existing) && j < len(incoming); i++ {
		m := &existing[i]
		if isSyntheticHookMessage(*m) {
			continue
		}
		if m.Role == "user" {
			prevMatchedUser = false
			match := findMatchingTurn(incoming, j, true, m.Text)
			if match >= 0 {
				j = match + 1
				prevMatchedUser = true
				continue
			}
			if i+1 < len(existing) && existing[i+1].Role != "user" {
				if j+1 < len(incoming) && incoming[j].IsUser && !incoming[j+1].IsUser &&
					textsAlign(existing[i+1].Text, incoming[j+1].Text) {
					j++
					prevMatchedUser = true
					continue
				}
			}
			continue
		}
		if !incoming[j].IsUser {
			if i == len(existing)-1 && m.tuiSynced {
				if updateSyncedAssistantMessage(m, incoming[j]) {
					updatedTail = true
				}
				j++
				prevMatchedUser = false
				continue
			}
			if prevMatchedUser || textsAlign(m.Text, incoming[j].Text) || (strings.TrimSpace(m.Text) == "" && len(incoming[j].Tools) > 0) {
				j++
				prevMatchedUser = false
				continue
			}
		}
		prevMatchedUser = false
		if match := findMatchingTurn(incoming, j, false, m.Text); match >= 0 {
			if i == len(existing)-1 && m.tuiSynced {
				if updateSyncedAssistantMessage(m, incoming[match]) {
					updatedTail = true
				}
			}
			j = match + 1
		}
	}
	return j, updatedTail
}

func messageFromSessionTurn(turn harness.SessionTurn) *Message {
	if turn.IsUser {
		text := strings.TrimSpace(turn.Text)
		if text == "" {
			return nil
		}
		return &Message{
			ID:        "msg-tui-u-" + randomHex(4),
			Role:      "user",
			Text:      text,
			tuiSynced: true,
		}
	}
	text := strings.TrimSpace(turn.Text)
	if text == "" && len(turn.Reasoning) == 0 && len(turn.Tools) == 0 {
		return nil
	}
	msg := &Message{
		ID:        "msg-tui-a-" + randomHex(4),
		Role:      "assistant",
		Text:      text,
		Usage:     savedUsageFromAgent(turn.Usage),
		tuiSynced: true,
	}
	populateSyncedAssistantWork(msg, turn)
	return msg
}

// MergeSessionTurns aligns a canonical transcript with a CLI session snapshot,
// preserving Cove-native metadata on existing turns, updating a trailing
// TUI-synced assistant turn if it grew, and appending newly completed turns.
func MergeSessionTurns(existing []Message, turns []harness.SessionTurn) ([]Message, bool) {
	if len(turns) == 0 {
		return existing, false
	}
	out := make([]Message, len(existing))
	for i := range existing {
		out[i] = cloneNotificationMessage(existing[i])
	}
	nextIdx, updatedTail := alignSessionTranscript(out, turns)
	changed := updatedTail
	for _, turn := range turns[nextIdx:] {
		msg := messageFromSessionTurn(turn)
		if msg == nil {
			continue
		}
		out = append(out, *msg)
		changed = true
	}
	if !changed {
		return existing, false
	}
	return out, true
}

// MessagesFromSessionTurns converts a complete CLI session transcript into
// canonical transcript messages.
func MessagesFromSessionTurns(turns []harness.SessionTurn) []Message {
	if len(turns) == 0 {
		return nil
	}
	out := make([]Message, 0, len(turns))
	for _, turn := range turns {
		if msg := messageFromSessionTurn(turn); msg != nil {
			out = append(out, *msg)
		}
	}
	return out
}

// MessagesFromExternalInput converts external workspace messages into canonical
// transcript messages.
func MessagesFromExternalInput(src []ExternalMessageInput) []Message {
	if len(src) == 0 {
		return nil
	}
	out := make([]Message, 0, len(src))
	for _, sm := range src {
		id := strings.TrimSpace(sm.ID)
		if id == "" {
			id = "msg-" + randomHex(4)
		}
		role := "assistant"
		if sm.IsUser {
			role = "user"
		}
		msg := Message{ID: id, Role: role, Text: sm.Text}
		if len(sm.ReasoningSteps) > 0 {
			msg.ReasoningSteps = slices.Clone(sm.ReasoningSteps)
			msg.ReasoningDuration = "1s"
		}
		if len(sm.Tools) > 0 {
			msg.Tools = make([]ToolCall, 0, len(sm.Tools))
			for _, t := range sm.Tools {
				tid := strings.TrimSpace(t.ID)
				if tid == "" {
					tid = "tc-" + randomHex(4)
				}
				label := firstNonEmptyStr(t.Label, t.Command, t.Kind)
				tool := ToolCall{
					ID:      tid,
					Kind:    t.Kind,
					Label:   label,
					Command: t.Command,
					Output:  t.Detail,
					Failed:  t.Failed,
				}
				if t.ExitCode != nil {
					code := *t.ExitCode
					tool.ExitCode = &code
				}
				msg.Tools = append(msg.Tools, tool)
			}
		}
		out = append(out, msg)
	}
	return out
}

func workspaceThreadSnapshot(th *Thread) Thread {
	snapshot := cloneThread(th, true)
	snapshot.Title = th.Title
	snapshot.CustomTitle = th.customTitle
	return snapshot
}

// SyncTUISession commits a captured CLI session transcript for threadID. It
// binds a discovered session, merges turns through Engine transcript
// invariants, upgrades placeholder titles, and records TUI recovery metadata.
func (e *Engine) SyncTUISession(ctx context.Context, threadID string, in TUISyncInput) (TUISyncResult, error) {
	if err := semanticContextErr(ctx); err != nil {
		return TUISyncResult{}, err
	}
	if e == nil {
		return TUISyncResult{}, ErrThreadNotFound
	}
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return TUISyncResult{}, ErrThreadNotFound
	}
	if e.activeRuns[threadID] != nil {
		e.mu.Unlock()
		return TUISyncResult{}, ErrThreadBusy
	}
	threadSnap := cloneThreadForRollback(th)
	changed := false
	transcriptChanged := false
	sessionBound := false
	titleChanged := false
	var bumpedMessageIDs []string
	sessionID := firstNonEmptyStr(in.Transcript.Ref.ID, in.Ref.ID, in.SessionID)
	turns := in.Turns
	if len(in.Transcript.Turns) > 0 {
		turns = in.Transcript.Turns
	}
	if sid := strings.TrimSpace(sessionID); sid != "" && strings.TrimSpace(th.SessionID) == "" {
		if applyThreadSessionLocked(th, sid, false) {
			changed = true
			sessionBound = true
		}
	}
	hadMessages := len(th.Messages) > 0
	if len(turns) > 0 {
		merged, mergedChanged := MergeSessionTurns(th.Messages, turns)
		if mergedChanged {
			oldByID := make(map[string]Message, len(th.Messages))
			for _, m := range th.Messages {
				if m.ID != "" {
					oldByID[m.ID] = m
				}
			}
			th.Messages = merged
			for _, m := range th.Messages {
				if old, ok := oldByID[m.ID]; ok && MessagesEqual(old, m) {
					continue
				}
				bumpedMessageIDs = append(bumpedMessageIDs, m.ID)
			}
			if len(th.Messages) > 0 {
				th.Snippet = cleanSnippet(th.Messages)
			}
			transcriptChanged = true
			changed = true
			if !hadMessages {
				if title, ok := UpgradeSessionTitle(th.Title, th.Branch, th.Messages); ok {
					th.Title = title
					titleChanged = true
				}
			}
		}
	}
	tui := strings.TrimSpace(in.TUIStartedAt)
	if th.TUIStartedAt != tui {
		th.TUIStartedAt = tui
		changed = true
	}
	if gen := strings.TrimSpace(in.CacheGeneration); gen != "" && th.CacheGeneration != gen {
		th.CacheGeneration = gen
		changed = true
	}
	if !changed {
		snapshot := workspaceThreadSnapshot(th)
		e.mu.Unlock()
		return TUISyncResult{Thread: snapshot}, nil
	}
	th.UpdatedAt = time.Now().UTC()
	if err := e.commitThreadLocked(th, threadSnap, transcriptChanged); err != nil {
		e.mu.Unlock()
		return TUISyncResult{}, err
	}
	for _, id := range bumpedMessageIDs {
		e.bumpMessageRevision(threadID, id)
	}
	snapshot := workspaceThreadSnapshot(th)
	e.mu.Unlock()
	e.deltas.flushThread(threadID)
	e.publishEvent("thread.updated", map[string]any{"thread_id": threadID})
	return TUISyncResult{
		Thread:            snapshot,
		TranscriptChanged: transcriptChanged,
		SessionBound:      sessionBound,
		TitleChanged:      titleChanged,
	}, nil
}

func validateExternalIdentity(source, id string) error {
	if strings.TrimSpace(source) == "" || strings.TrimSpace(id) == "" {
		return errors.New("external source and id are required")
	}
	return nil
}

// ImportExternalThread creates a canonical thread from an external workspace
// snapshot, persists it, and publishes thread.created after commit.
func (e *Engine) ImportExternalThread(ctx context.Context, in ExternalThreadInput) (Thread, error) {
	if err := semanticContextErr(ctx); err != nil {
		return Thread{}, err
	}
	if e == nil {
		return Thread{}, errWorkspaceClosed
	}
	if err := validateExternalIdentity(in.ExternalSource, in.ExternalID); err != nil {
		return Thread{}, err
	}
	worktreePath := strings.TrimSpace(in.WorktreePath)
	if worktreePath == "" {
		return Thread{}, errors.New("worktree path is required")
	}
	adapter, err := e.resolveHarness(in.Provider)
	if err != nil {
		return Thread{}, err
	}
	provider := adapter.ID()
	workspace := strings.TrimSpace(in.Workspace)
	if workspace == "" {
		workspace = "worktree"
	}
	baseBranch := strings.TrimSpace(in.BaseBranch)
	if baseBranch == "" {
		baseBranch = "main"
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = strings.TrimSpace(in.Branch)
	}
	if title == "" {
		title = filepath.Base(worktreePath)
	}
	selection, err := e.normalizeThreadSelection(ctx, adapter, harness.CatalogScope{WorkspaceDir: worktreePath}, harness.OptionSelection{
		Model:          harness.ModelID(strings.TrimSpace(in.ModelID)),
		Effort:         harness.EffortID(strings.TrimSpace(in.Effort)),
		PermissionMode: harness.PermissionModeID(strings.TrimSpace(in.PermissionMode)),
		ServiceTier:    harness.ServiceTierID(strings.TrimSpace(in.ServiceTier)),
	}, true)
	if err != nil {
		return Thread{}, err
	}
	modelLabel := firstNonEmptyStr(in.ModelLabel, string(selection.Model), adapter.Display().Label)
	permissionMode := harness.PermissionModeID(selection.PermissionMode)
	updatedAt := in.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	msgs := MessagesFromExternalInput(in.Messages)
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = "th-" + randomHex(4)
	}
	th := &Thread{
		ID:                id,
		RepoID:            strings.TrimSpace(in.RepoID),
		RepoName:          strings.TrimSpace(in.RepoName),
		Title:             title,
		Branch:            strings.TrimSpace(in.Branch),
		BaseBranch:        baseBranch,
		WorktreePath:      worktreePath,
		Workspace:         workspace,
		Provider:          string(provider),
		Model:             modelLabel,
		ModelID:           string(selection.Model),
		Effort:            string(selection.Effort),
		ServiceTier:       string(selection.ServiceTier),
		serviceTier:       string(selection.ServiceTier),
		SessionID:         strings.TrimSpace(in.SessionID),
		PermissionMode:    permissionMode,
		Pinned:            in.Pinned,
		Status:            "ready",
		UpdatedAt:         updatedAt,
		ExternalSource:    strings.TrimSpace(in.ExternalSource),
		ExternalID:        strings.TrimSpace(in.ExternalID),
		ExternalUpdatedAt: strings.TrimSpace(in.ExternalUpdatedAt),
		ExternalMsgCount:  len(msgs),
		Messages:          msgs,
		Snippet:           cleanSnippet(msgs),
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return Thread{}, errWorkspaceClosed
	}
	if e.findThreadLocked(id) != nil {
		e.mu.Unlock()
		return Thread{}, errors.New("thread already exists")
	}
	persistSnap := e.snapshotPersistLocked()
	prevThreads := e.threads
	e.threads = append([]*Thread{th}, e.threads...)
	if len(th.Messages) > 0 {
		if err := e.persistThreadMessagesLocked(th); err != nil {
			e.threads = prevThreads
			e.restorePersistLocked(persistSnap)
			e.mu.Unlock()
			return Thread{}, wrapPersistFailure(err)
		}
	}
	if err := e.persistLocked(); err != nil {
		e.threads = prevThreads
		e.restorePersistLocked(persistSnap)
		e.mu.Unlock()
		return Thread{}, wrapPersistFailure(err)
	}
	snapshot := workspaceThreadSnapshot(th)
	e.bumpMessageRevisions(th.ID, th.Messages)
	e.mu.Unlock()
	e.publishEvent("thread.created", snapshot)
	return snapshot, nil
}

// SyncExternalThread merges one external workspace thread snapshot into an
// existing canonical thread without overwriting local Cove edits or running
// turns. It returns the committed thread and whether anything changed.
func (e *Engine) SyncExternalThread(ctx context.Context, threadID string, in ExternalThreadSyncInput) (ExternalThreadSyncResult, error) {
	if err := semanticContextErr(ctx); err != nil {
		return ExternalThreadSyncResult{}, err
	}
	if e == nil {
		return ExternalThreadSyncResult{}, ErrThreadNotFound
	}
	if err := validateExternalIdentity(in.ExternalSource, in.ExternalID); err != nil {
		return ExternalThreadSyncResult{}, err
	}
	e.mu.RLock()
	pre := e.findThreadLocked(threadID)
	preProvider, preWorktree := "", ""
	if pre != nil {
		preProvider, preWorktree = pre.Provider, pre.WorktreePath
	}
	e.mu.RUnlock()
	if pre == nil {
		return ExternalThreadSyncResult{}, ErrThreadNotFound
	}
	var externalSelection harness.OptionSelection
	if strings.TrimSpace(in.ModelID) != "" || strings.TrimSpace(in.Effort) != "" || strings.TrimSpace(in.ServiceTier) != "" {
		adapter, resolveErr := e.resolveHarness(preProvider)
		if resolveErr != nil {
			return ExternalThreadSyncResult{}, resolveErr
		}
		externalSelection, resolveErr = normalizeHarnessSelection(ctx, adapter, harness.CatalogScope{WorkspaceDir: preWorktree}, harness.OptionSelection{
			Model:       harness.ModelID(strings.TrimSpace(in.ModelID)),
			Effort:      harness.EffortID(strings.TrimSpace(in.Effort)),
			ServiceTier: harness.ServiceTierID(strings.TrimSpace(in.ServiceTier)),
		})
		if resolveErr != nil {
			return ExternalThreadSyncResult{}, resolveErr
		}
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return ExternalThreadSyncResult{}, errWorkspaceClosed
	}
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return ExternalThreadSyncResult{}, ErrThreadNotFound
	}
	if e.activeRuns[threadID] != nil || th.Status == "running" {
		snapshot := workspaceThreadSnapshot(th)
		e.mu.Unlock()
		return ExternalThreadSyncResult{Thread: snapshot}, nil
	}
	threadSnap := cloneThreadForRollback(th)
	changed := false
	transcriptChanged := false
	var bumpedMessageIDs []string
	extSource := strings.TrimSpace(in.ExternalSource)
	extID := strings.TrimSpace(in.ExternalID)
	if th.ExternalSource == "" {
		th.ExternalSource = extSource
		th.ExternalID = extID
		changed = true
	}
	if th.SessionID == "" && strings.TrimSpace(in.NativeSessionID) != "" {
		if applyThreadSessionLocked(th, in.NativeSessionID, false) {
			changed = true
		}
	}
	if th.Branch == "" && strings.TrimSpace(in.Branch) != "" {
		th.Branch = strings.TrimSpace(in.Branch)
		changed = true
	}
	if th.ModelID == "" && strings.TrimSpace(in.ModelID) != "" {
		th.ModelID = string(externalSelection.Model)
		if th.Model == "" {
			th.Model = firstNonEmptyStr(in.ModelLabel, th.ModelID)
		}
		changed = true
	}
	if th.Effort == "" && strings.TrimSpace(in.Effort) != "" {
		th.Effort = string(externalSelection.Effort)
		changed = true
	}
	if th.ServiceTier == "" && strings.TrimSpace(in.ServiceTier) != "" {
		th.ServiceTier = string(externalSelection.ServiceTier)
		th.serviceTier = th.ServiceTier
		changed = true
	}
	if th.CustomTitle == "" && strings.TrimSpace(in.Title) != "" && th.Title != strings.TrimSpace(in.Title) {
		th.Title = strings.TrimSpace(in.Title)
		changed = true
	}
	extUpdated := strings.TrimSpace(in.ExternalUpdatedAt)
	localUntouched := len(th.Messages) == 0 || len(th.Messages) <= th.ExternalMsgCount
	if localUntouched && len(in.Messages) > 0 {
		hasNewer := len(in.Messages) > len(th.Messages) ||
			(extUpdated != "" && extUpdated != th.ExternalUpdatedAt && len(in.Messages) >= len(th.Messages))
		if hasNewer {
			oldByID := make(map[string]Message, len(th.Messages))
			for _, m := range th.Messages {
				if m.ID != "" {
					oldByID[m.ID] = m
				}
			}
			th.Messages = MessagesFromExternalInput(in.Messages)
			for _, m := range th.Messages {
				if old, ok := oldByID[m.ID]; ok && MessagesEqual(old, m) {
					continue
				}
				bumpedMessageIDs = append(bumpedMessageIDs, m.ID)
			}
			th.ExternalMsgCount = len(th.Messages)
			th.ExternalUpdatedAt = extUpdated
			if len(th.Messages) > 0 {
				th.Snippet = cleanSnippet(th.Messages)
			}
			changed = true
			transcriptChanged = true
		}
	}
	if !changed {
		snapshot := workspaceThreadSnapshot(th)
		e.mu.Unlock()
		return ExternalThreadSyncResult{Thread: snapshot}, nil
	}
	th.UpdatedAt = time.Now().UTC()
	if err := e.commitThreadLocked(th, threadSnap, transcriptChanged); err != nil {
		e.mu.Unlock()
		return ExternalThreadSyncResult{}, err
	}
	for _, id := range bumpedMessageIDs {
		e.bumpMessageRevision(threadID, id)
	}
	snapshot := workspaceThreadSnapshot(th)
	e.mu.Unlock()
	e.deltas.flushThread(threadID)
	e.publishEvent("thread.updated", map[string]any{"thread_id": threadID})
	return ExternalThreadSyncResult{Thread: snapshot, Updated: true}, nil
}

// ImportLocalSession creates a canonical quick-chat thread from a local CLI
// session transcript, persists it, and publishes thread.created after commit.
func (e *Engine) ImportLocalSession(ctx context.Context, in LocalSessionImportInput) (Thread, error) {
	if err := semanticContextErr(ctx); err != nil {
		return Thread{}, err
	}
	if e == nil {
		return Thread{}, errWorkspaceClosed
	}
	sessionID := firstNonEmptyStr(in.Transcript.Ref.ID, in.Ref.ID, in.SessionID)
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return Thread{}, errors.New("session id is required")
	}
	providerRaw := firstNonEmptyStr(string(in.Transcript.Ref.Harness), string(in.Ref.Harness), in.Provider)
	adapter, err := e.resolveHarness(providerRaw)
	if err != nil {
		return Thread{}, err
	}
	provider := adapter.ID()
	turns := in.Turns
	if len(in.Transcript.Turns) > 0 {
		turns = in.Transcript.Turns
	}
	msgs := MessagesFromSessionTurns(turns)
	if len(msgs) == 0 {
		return Thread{}, errors.New("session transcript is empty")
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = "th-" + randomHex(4)
	}
	title := firstNonEmptyStr(in.Title, in.Transcript.Title)
	if title == "" {
		for _, m := range msgs {
			if m.Role == "user" && strings.TrimSpace(m.Text) != "" {
				title = sessionPromptTitle(m.Text)
				break
			}
		}
	}
	if title == "" {
		title = "Session"
	}
	selection, err := e.normalizeThreadSelection(ctx, adapter, harness.CatalogScope{}, harness.OptionSelection{
		Model:          harness.ModelID(strings.TrimSpace(in.ModelID)),
		Effort:         harness.EffortID(strings.TrimSpace(in.Effort)),
		PermissionMode: harness.PermissionModeID(strings.TrimSpace(in.PermissionMode)),
	}, true)
	if err != nil {
		return Thread{}, err
	}
	modelLabel := firstNonEmptyStr(in.ModelLabel, string(selection.Model), adapter.Display().Label)
	permissionMode := harness.PermissionModeID(selection.PermissionMode)
	updatedAt := in.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	var importedDir *string
	if dir := strings.TrimSpace(in.ImportedDir); dir != "" {
		importedDir = &dir
	}
	th := &Thread{
		ID:             id,
		Title:          title,
		Workspace:      "quick",
		Provider:       string(provider),
		Model:          modelLabel,
		ModelID:        string(selection.Model),
		Effort:         string(selection.Effort),
		SessionID:      sessionID,
		ImportedDir:    importedDir,
		PermissionMode: permissionMode,
		Status:         "ready",
		UpdatedAt:      updatedAt,
		Messages:       msgs,
		Snippet:        cleanSnippet(msgs),
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return Thread{}, errWorkspaceClosed
	}
	if e.findThreadLocked(id) != nil {
		e.mu.Unlock()
		return Thread{}, errors.New("thread already exists")
	}
	for _, existing := range e.threads {
		existingID := existing.Provider
		if a, resolveErr := resolveHarnessFromRegistry(e.harnesses, existing.Provider); resolveErr == nil {
			existingID = string(a.ID())
		}
		if existingID == string(provider) && strings.TrimSpace(existing.SessionID) == sessionID {
			e.mu.Unlock()
			return Thread{}, ErrSessionAlreadyImported
		}
	}
	persistSnap := e.snapshotPersistLocked()
	prevThreads := e.threads
	e.threads = append([]*Thread{th}, e.threads...)
	if err := e.persistThreadMessagesLocked(th); err != nil {
		e.threads = prevThreads
		e.restorePersistLocked(persistSnap)
		e.mu.Unlock()
		return Thread{}, wrapPersistFailure(err)
	}
	if err := e.persistLocked(); err != nil {
		e.threads = prevThreads
		e.restorePersistLocked(persistSnap)
		e.mu.Unlock()
		return Thread{}, wrapPersistFailure(err)
	}
	snapshot := workspaceThreadSnapshot(th)
	e.bumpMessageRevisions(th.ID, th.Messages)
	e.mu.Unlock()
	e.publishEvent("thread.created", snapshot)
	return snapshot, nil
}
