package core

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"cove/internal/config"
	"cove/internal/harness"
)

func (e *Engine) hydrateFromPreferences(p config.Preferences) {
	for _, r := range p.Repos {
		saved := r
		e.repos = append(e.repos, Repo{
			saved:          &saved,
			ID:             r.ID,
			Name:           r.Name,
			Path:           r.Path,
			BaseBranch:     r.BaseBranch,
			NonGit:         r.NonGit,
			SubRepos:       slices.Clone(r.SubRepos),
			RemoteHost:     r.RemoteHost,
			RemoteSlug:     r.RemoteSlug,
			AvatarPath:     r.AvatarPath,
			Pinned:         r.Pinned,
			ExternalSource: r.ExternalSource,
			ExternalID:     r.ExternalID,
		})
	}
	for _, st := range p.Threads {
		e.normalizeSavedThreadOptions(&st)
		repoName := st.RepoID
		for _, r := range e.repos {
			if r.ID == st.RepoID {
				repoName = r.Name
				break
			}
		}
		if repoName == "" {
			if st.Workspace == "quick" {
				repoName = "快速对话"
			} else if st.WorktreePath != "" {
				repoName = filepath.Base(st.WorktreePath)
			}
		}

		msgs := make([]Message, 0, len(st.Messages))
		var savedAdd, savedDel int
		var prNumber, prURL string
		for _, sm := range st.Messages {
			role := "assistant"
			if sm.IsUser {
				role = "user"
			}
			var plan []PlanStep
			for i, ps := range sm.Plan {
				plan = append(plan, PlanStep{ID: fmt.Sprintf("step-%d", i+1), Title: ps.Title, Status: ps.Status})
			}
			var tools []ToolCall
			for _, tl := range sm.Tools {
				lbl := firstNonEmptyStr(tl.Label, tl.Summary, tl.Target, tl.Command, tl.Kind)
				tools = append(tools, ToolCall{
					ID:           tl.ID,
					ParentID:     tl.ParentID,
					Kind:         tl.Kind,
					Target:       tl.Target,
					Summary:      tl.Summary,
					Approval:     tl.Approval,
					Label:        lbl,
					HookName:     tl.HookName,
					Command:      tl.Command,
					DurationText: tl.Meta,
					Failed:       tl.Failed,
					Output:       tl.Detail,
					Images:       slices.Clone(tl.Images),
					ExitCode:     tl.ExitCode,
					TextOffset:   tl.TextOffset,
					Action:       harness.ToolAction(tl.Action),
				})
			}
			var changedFiles []DiffFile
			if len(sm.ChangedFiles) > 0 {
				savedAdd, savedDel = 0, 0
				for _, cf := range sm.ChangedFiles {
					changedFiles = append(changedFiles, DiffFile{
						ID: cf.Path, Name: cf.Name, Path: cf.Path, ChangeKind: cf.ChangeKind,
						Added: cf.Added, Deleted: cf.Deleted,
					})
					savedAdd += cf.Added
					savedDel += cf.Deleted
				}
			}
			if sm.CreatedPR != nil && sm.CreatedPR.Number != "" {
				prNumber = sm.CreatedPR.Number
				prURL = sm.CreatedPR.URL
			}
			var questionHistory []QuestionHistoryEntry
			if len(sm.Questions) > 0 {
				_ = json.Unmarshal(sm.Questions, &questionHistory)
			}
			msgs = append(msgs, Message{
				saved:             &sm,
				ID:                sm.ID,
				Role:              role,
				Text:              sm.Text,
				AutoHandoff:       sm.AutoHandoff,
				Outcome:           sm.Outcome,
				WorkDuration:      sm.WorkDuration,
				ChangedFiles:      changedFiles,
				CI:                slices.Clone(sm.CI),
				Approvals:         append([]config.SavedApproval(nil), sm.Approvals...),
				QuestionHistory:   questionHistory,
				BackgroundRun:     sm.BackgroundRun,
				ReasoningDuration: sm.ReasoningDuration,
				ReasoningSteps:    slices.Clone(sm.ReasoningSteps),
				PlanSteps:         plan,
				Tools:             tools,
				timelineRecorded:  sm.TimelineRecorded,
				HandoffFrom:       sm.HandoffFrom,
				HandoffTo:         sm.HandoffTo,
				Usage:             sm.Usage,
				CreatedPR:         sm.CreatedPR,
			})
		}

		snippet := cleanSnippet(msgs)
		updatedAt := time.Now().UTC()
		if fp := config.ThreadFilePath(e.prefsPath, st.ID); fp != "" {
			if info, statErr := os.Stat(fp); statErr == nil {
				updatedAt = info.ModTime().UTC()
			}
		}
		modelName := firstNonEmptyStr(st.ModelLabel, st.ModelID)
		branchName := st.Branch
		if branchName == "" {
			if st.Workspace == "quick" {
				branchName = "quick"
			} else {
				branchName = firstNonEmptyStr(st.BaseBranch, "main")
			}
		}

		var queue []queuedMessage
		for _, q := range st.Queue {
			msg := Message{ID: q.ID, Text: q.Text, Role: "user", AttachedSummary: q.AttachedSummary, QuotedFiles: slices.Clone(q.QuotedFiles)}
			for _, file := range q.Attachments {
				if file.IsImage {
					msg.ImageFiles = append(msg.ImageFiles, file.Path)
				} else if file.Path != "" {
					msg.AttachmentFiles = append(msg.AttachmentFiles, file.Path)
				}
			}
			queue = append(queue, queuedMessage{message: msg, input: SendMessageInput{Text: q.Text, QuotedFiles: q.QuotedFiles, PermissionMode: q.PermissionMode, AttachedSummary: q.AttachedSummary}, attachments: q.Attachments})
		}
		contextUsed, contextWindow := st.ContextUsed, st.ContextWindow
		if contextUsed == 0 || contextWindow == 0 {
			for i := len(msgs) - 1; i >= 0; i-- {
				u := msgs[i].Usage
				if u == nil {
					continue
				}
				if contextUsed == 0 {
					contextUsed = u.ContextUsed
				}
				if contextWindow == 0 {
					contextWindow = u.ContextWindow
				}
				if contextUsed > 0 && contextWindow > 0 {
					break
				}
			}
		}
		e.threads = append(e.threads, &Thread{
			queue:             queue,
			saved:             &st,
			ID:                st.ID,
			RepoID:            st.RepoID,
			RepoName:          repoName,
			Title:             st.Title,
			CustomTitle:       st.CustomTitle,
			Pinned:            st.Pinned,
			customTitle:       st.CustomTitle,
			Snippet:           snippet,
			Branch:            branchName,
			BaseBranch:        firstNonEmptyStr(st.BaseBranch, "main"),
			WorktreePath:      st.WorktreePath,
			Workspace:         st.Workspace,
			Provider:          st.Provider,
			Model:             modelName,
			ModelID:           st.ModelID,
			Effort:            st.Effort,
			ServiceTier:       st.ServiceTier,
			serviceTier:       st.ServiceTier,
			ContextWindowID:   st.ContextWindowID,
			ContextUsed:       contextUsed,
			ContextWindow:     contextWindow,
			Goal:              st.Goal,
			HandoffSource:     st.HandoffSource,
			HandoffGoal:       st.HandoffGoal,
			ImportedDir:       st.ImportedDir,
			ExternalSource:    st.ExternalSource,
			ExternalID:        st.ExternalID,
			ExternalUpdatedAt: st.ExternalUpdatedAt,
			ExternalMsgCount:  st.ExternalMsgCount,
			PermissionMode:    harness.PermissionModeID(strings.TrimSpace(st.ModeKey)),
			SessionID:         st.SessionID,
			TUIStartedAt:      st.TUIStartedAt,
			Unread:            st.Unread,
			Status:            "ready",
			UpdatedAt:         updatedAt,
			Added:             savedAdd,
			Deleted:           savedDel,
			PRNumber:          prNumber,
			PRURL:             prURL,
			Messages:          msgs,
			AvailableCommands: restoreSlashCommands(st.AvailableCommands),
			reviewNotes:       st.ReviewNotes,
		})
	}
	for i := len(e.threads) - 1; i >= 0; i-- {
		th := e.threads[i]
		e.recordCachedCommandsLocked(th.Provider, th.WorktreePath, th.AvailableCommands)
		e.bumpThreadRevision(th.ID)
		e.bumpMessageRevisions(th.ID, th.Messages)
	}
}

func cloneSavedGoal(goal *config.SavedGoal) *config.SavedGoal {
	if goal == nil {
		return nil
	}
	cp := *goal
	return &cp
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func cleanSnippet(msgs []Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		txt := strings.TrimSpace(msgs[i].Text)
		if txt == "" {
			if len(msgs[i].Tools) > 0 {
				return truncate(msgs[i].Tools[len(msgs[i].Tools)-1].Label, 64)
			}
			continue
		}
		txt = strings.ReplaceAll(txt, "\r\n", " ")
		txt = strings.ReplaceAll(txt, "\n", " ")
		txt = strings.TrimLeft(txt, "#*>- ")
		fields := strings.Fields(txt)
		if len(fields) > 0 {
			return truncate(strings.Join(fields, " "), 64)
		}
	}
	return "已完成"
}

func (e *Engine) markThreadDirtyLocked(threadID string) {
	if threadID == "" {
		return
	}
	if e.dirtyThreads == nil {
		e.dirtyThreads = map[string]bool{}
	}
	e.dirtyThreads[threadID] = true
}

func (e *Engine) buildPrefsIndexLocked() config.Preferences {
	index := e.prefs
	index.Repos = make([]config.SavedRepo, 0, len(e.repos))
	for _, r := range e.repos {
		var item config.SavedRepo
		if r.saved != nil {
			item = *r.saved
		}
		item.ID = r.ID
		item.Name = r.Name
		item.Path = r.Path
		item.BaseBranch = r.BaseBranch
		item.NonGit = r.NonGit
		item.SubRepos = slices.Clone(r.SubRepos)
		item.RemoteHost = r.RemoteHost
		item.RemoteSlug = r.RemoteSlug
		item.AvatarPath = r.AvatarPath
		item.Pinned = r.Pinned
		item.ExternalSource = r.ExternalSource
		item.ExternalID = r.ExternalID
		index.Repos = append(index.Repos, item)
	}
	index.Threads = make([]config.SavedThread, 0, len(e.threads))
	for _, t := range e.threads {
		var item config.SavedThread
		if t.saved != nil {
			item = *t.saved
		}
		item.ID = t.ID
		item.RepoID = t.RepoID
		item.Title = t.Title
		item.CustomTitle = t.customTitle
		item.Pinned = t.Pinned
		item.Branch = t.Branch
		item.BaseBranch = t.BaseBranch
		item.WorktreePath = t.WorktreePath
		item.Workspace = t.Workspace
		item.Provider = t.Provider
		item.ModelID = t.ModelID
		item.Effort = t.Effort
		item.ServiceTier = t.serviceTier
		item.ContextWindowID = t.ContextWindowID
		item.ContextUsed = t.ContextUsed
		item.ContextWindow = t.ContextWindow
		item.AvailableCommands = savedSlashCommands(t.AvailableCommands)
		item.Goal = t.Goal
		item.HandoffSource = t.HandoffSource
		item.HandoffGoal = t.HandoffGoal
		item.ImportedDir = t.ImportedDir
		item.ExternalSource = t.ExternalSource
		item.ExternalID = t.ExternalID
		item.ExternalUpdatedAt = t.ExternalUpdatedAt
		item.ExternalMsgCount = t.ExternalMsgCount
		item.ModeKey = string(t.PermissionMode)
		item.ModelLabel = t.Model
		item.SessionID = t.SessionID
		item.TUIStartedAt = t.TUIStartedAt
		item.Unread = t.Unread
		item.ReviewNotes = slices.Clone(t.reviewNotes)
		item.Queue = nil
		for _, q := range t.queue {
			item.Queue = append(item.Queue, config.SavedPrompt{ID: q.message.ID, Text: q.message.Text, QuotedFiles: q.input.QuotedFiles, PermissionMode: q.input.PermissionMode, AttachedSummary: q.message.AttachedSummary, Attachments: q.attachments})
		}
		index.Threads = append(index.Threads, item)
	}
	e.prefs = index
	return index
}

func (e *Engine) savedThreadMessagesLocked(th *Thread) []config.SavedMessage {
	if th == nil || len(th.Messages) == 0 {
		return nil
	}
	saved := make([]config.SavedMessage, 0, len(th.Messages))
	for _, m := range th.Messages {
		var plan []config.SavedPlanStep
		for _, ps := range m.PlanSteps {
			plan = append(plan, config.SavedPlanStep{Title: ps.Title, Status: ps.Status})
		}
		var tools []config.SavedToolItem
		for _, tl := range m.Tools {
			tools = append(tools, config.SavedToolItem{
				ID:         tl.ID,
				ParentID:   tl.ParentID,
				Kind:       tl.Kind,
				Action:     string(tl.Action),
				Target:     tl.Target,
				Summary:    tl.Summary,
				Command:    tl.Command,
				Approval:   tl.Approval,
				Label:      tl.Label,
				HookName:   tl.HookName,
				Meta:       tl.DurationText,
				Detail:     tl.Output,
				Images:     slices.Clone(tl.Images),
				ExitCode:   tl.ExitCode,
				Failed:     tl.Failed,
				TextOffset: tl.TextOffset,
			})
		}
		var changedFiles []config.SavedChangedFile
		for _, file := range m.ChangedFiles {
			changedFiles = append(changedFiles, config.SavedChangedFile{
				Name: file.Name, Path: file.Path, ChangeKind: file.ChangeKind,
				Added: file.Added, Deleted: file.Deleted,
			})
		}
		pending := m.BackgroundRun
		if active := e.activeRuns[th.ID]; active != nil && active.messageID == m.ID && active.journal != nil {
			pending = active.journal
		}
		var questions []byte
		if len(m.QuestionHistory) > 0 {
			if raw, marshalErr := json.Marshal(m.QuestionHistory); marshalErr == nil {
				questions = raw
			}
		}
		saved = append(saved, config.SavedMessage{
			BackgroundRun:     pending,
			ID:                m.ID,
			IsUser:            m.Role == "user",
			Text:              m.Text,
			HandoffFrom:       m.HandoffFrom,
			HandoffTo:         m.HandoffTo,
			AutoHandoff:       m.AutoHandoff,
			Outcome:           m.Outcome,
			WorkDuration:      m.WorkDuration,
			ReasoningDuration: m.ReasoningDuration,
			ReasoningSteps:    slices.Clone(m.ReasoningSteps),
			Plan:              plan,
			Tools:             tools,
			Questions:         questions,
			Approvals:         append([]config.SavedApproval(nil), m.Approvals...),
			ChangedFiles:      changedFiles,
			CI:                slices.Clone(m.CI),
			Usage:             m.Usage,
			CreatedPR:         m.CreatedPR,
			TimelineRecorded:  m.timelineRecorded,
		})
	}
	return saved
}

func (e *Engine) persistLocked() error {
	if e.prefsPath == "" && e.saveDelegate == nil {
		return nil
	}
	index := e.buildPrefsIndexLocked()
	messages := make(map[string][]config.SavedMessage)
	for id := range e.dirtyThreads {
		if th := e.findThreadLocked(id); th != nil {
			messages[id] = e.savedThreadMessagesLocked(th)
		}
	}
	batch := config.WorkspaceUpdate{Index: index, Messages: messages, Prune: e.prunePending}
	var err error
	if e.saveDelegate != nil {
		err = e.saveDelegate(batch)
	} else {
		err = batch.Save(e.prefsPath)
	}
	if err != nil {
		return err
	}
	for id := range messages {
		delete(e.dirtyThreads, id)
	}
	e.prunePending = false
	return nil
}

func (e *Engine) persistThreadMessagesLocked(th *Thread) error {
	if th == nil || (e.prefsPath == "" && e.saveDelegate == nil) {
		return nil
	}
	e.markThreadDirtyLocked(th.ID)
	if e.saveDelegate != nil {
		// Delegated hosts receive one complete WorkspaceUpdate from persistLocked.
		return nil
	}
	saved := e.savedThreadMessagesLocked(th)
	if e.prefsPath == "" {
		return nil
	}
	if err := config.SaveThreadMessages(e.prefsPath, th.ID, saved); err != nil {
		return err
	}
	delete(e.dirtyThreads, th.ID)
	return nil
}

func parseLegacyPermissionMode(raw string) harness.PermissionModeID {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "auto_edit", "autoedit", "auto":
		return "auto"
	case "plan_only", "plan":
		return "plan"
	case "ask":
		return "ask"
	default:
		return harness.PermissionModeID(strings.TrimSpace(raw))
	}
}

func normalizeDecision(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "always", "always_allowed", "alwaysallowed":
		return "always_allowed"
	case "deny", "denied":
		return "denied"
	default:
		return "approved"
	}
}

var slugCleanRe = regexp.MustCompile(`[^a-z0-9]+`)

func shortSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = slugCleanRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 24 {
		s = strings.Trim(s[:24], "-")
	}
	return s
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func truncate(s string, maxRunes int) string {
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	return string(rs[:maxRunes]) + "…"
}

func expandHomeDir(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
