package coveui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"cove/internal/bots"
	"cove/internal/git"
)

// ============================================================================
// BOT ACTIONS (CHAT, WORKER DISPATCH, GROUP ROUTING)
// ============================================================================

func (a *App) sendBotChatPrompt(botID, chatID string) {
	host := a.activeBotHost()
	st := a.activeBotsState()
	txt := strings.TrimSpace(st.composerDraft.Peek())
	var atts []Attachment
	if _, ok := host.(botAttachmentsHost); ok {
		atts = cloneAttachments(st.composerAttachments)
	}
	if txt == "" && len(atts) == 0 {
		return
	}
	st.composerDraft.Set("")
	st.composerAttachments = nil
	b := host.botByID(botID)
	if b == nil {
		return
	}
	if strings.HasPrefix(strings.ToLower(txt), "/worker ") {
		task := strings.TrimSpace(txt[len("/worker "):])
		if task != "" {
			host.dispatchWorker(botID, chatID, "", task, nil)
			return
		}
	}
	a.requestBotScrollBottomForHost(host, "chat:"+botID+":"+chatID)
	if !host.isRemote() {
		a.startBotChatTurnWithAttachments(b, chatID, txt, atts)
		return
	}
	host.sendChatMessage(botID, chatID, txt, nil)
}

func (a *App) dispatchBotWorker(b *bots.Bot, chatID, prompt string) {
	_, _ = a.dispatchBotWorkerForRepo(b, chatID, "", prompt)
}

func (a *App) dispatchBotWorkerForRepo(b *bots.Bot, chatID, preferredRepo, prompt string) (bots.BotWorker, error) {
	mgr := a.ensureBotsManager()
	if mgr == nil || b == nil {
		return bots.BotWorker{}, fmt.Errorf("bots manager unavailable")
	}
	repoName := strings.TrimSpace(preferredRepo)
	repoPath := ""
	if repoName == "" && len(b.AllowedRepos) > 0 {
		repoName = b.AllowedRepos[0]
	}
	if repoName == "" {
		repoName = "workspace"
	}
	// A path grant identifies a single checkout even when repository names collide.
	byPath := filepath.IsAbs(repoName)
	for _, r := range a.repos() {
		if (byPath && r.Path == repoName) || (!byPath && strings.EqualFold(r.Name, repoName)) {
			repoName = r.Name
			repoPath = r.Path
			break
		}
		if !byPath && repoPath == "" {
			repoName = r.Name
			repoPath = r.Path
		}
	}
	if byPath && repoPath == "" {
		return bots.BotWorker{}, bots.ErrRepoNotAllowed
	}
	branch := fmt.Sprintf("bot/%s-%d", b.Slug, time.Now().Unix()%10000)
	wtRoot := a.WorktreeRoot
	if strings.TrimSpace(wtRoot) == "" {
		wtRoot = "~/.worktrees"
	}
	plannedWTPath := filepath.Join(expandHome(wtRoot), repoName, strings.ReplaceAll(branch, "/", "-"))
	baseBranch := a.DefaultBaseBranch
	if baseBranch == "" {
		baseBranch = "main"
	}

	wk, err := mgr.RegisterWorker(b.ID, bots.BotWorker{
		ChatID:       chatID,
		RepoName:     repoName,
		RepoPath:     repoPath,
		Branch:       branch,
		WorktreePath: plannedWTPath,
		Title:        truncateRunes(prompt, 40),
		AgentLabel:   strings.TrimSpace(b.Provider + " " + b.Model),
		Status:       "waiting",
		Added:        18,
		Removed:      3,
		FilesCount:   2,
		Summary:      a.t("bots.workerReadySummary"),
		Messages: []bots.BotMessage{
			{
				ID:        "wm-init",
				Kind:      "assistant",
				BotID:     b.ID,
				Text:      fmt.Sprintf("Isolated worktree `%s` created for `%s`. Waiting for owner approval before pushing.", branch, repoName),
				CreatedAt: time.Now().UTC(),
			},
		},
	})
	if err != nil {
		return bots.BotWorker{}, err
	}
	// Provision real Git worktree off the UI frame when backed by an existing local Git repo.
	if repoPath != "" && !strings.HasPrefix(repoPath, "~") {
		if _, statErr := os.Stat(filepath.Join(repoPath, ".git")); statErr == nil {
			go func(botRef *bots.Bot, workerRef bots.BotWorker, rPath, wPath, br, base, taskPrompt string, runSetup bool) {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				_, _, _, err := git.CreateWorktree(ctx, rPath, wPath, br, base, runSetup)
				if err == nil {
					a.postOnUI(func() {
						a.refreshBotWorkerDiffsAsync(botRef, workerRef)
						if a.Runner != nil && strings.TrimSpace(taskPrompt) != "" {
							a.startBotWorkerTurn(botRef, workerRef.ID, taskPrompt)
						}
					})
				}
			}(b, wk, repoPath, plannedWTPath, branch, baseBranch, prompt, a.RunSetupScript)
		}
	}
	it, _ := mgr.CreateItem(b.ID, bots.BotItem{
		Kind:        bots.ItemKindApproval,
		Title:       a.tf("bots.workerApprovalTitle", map[string]any{"branch": branch}),
		Detail:      fmt.Sprintf("git push -u origin %s && gh pr create", branch),
		Origin:      b.Name + " · Worktree " + wk.ID,
		ChatID:      chatID,
		WorkerID:    wk.ID,
		Suggestions: []string{a.t("bots.actionApprovePush"), a.t("bots.actionDraftPR"), a.t("bots.actionDeny")},
	})
	_, _ = mgr.AppendChatMessage(b.ID, chatID, bots.BotMessage{
		Kind:      "assistant",
		BotID:     b.ID,
		Text:      a.tf("bots.replyWorkerDispatched", map[string]any{"worker": wk.ID, "branch": branch}),
		WorkerRef: wk.ID,
		ItemRef:   it.ID,
	})
	a.postOnUI(func() {
		a.markSidebar()
		a.markBots()
	})
	return wk, nil
}

func (a *App) sendBotWorkerPrompt(botID, workerID string) {
	host := a.activeBotHost()
	st := a.activeBotsState()
	txt := strings.TrimSpace(st.composerDraft.Peek())
	if txt == "" {
		return
	}
	st.composerDraft.Set("")
	if host.botByID(botID) == nil {
		return
	}
	a.requestBotScrollBottomForHost(host, "wk:"+botID+":"+workerID)
	host.sendWorkerMessage(botID, workerID, txt, nil)
}

func (a *App) sendBotGroupPrompt(groupID string) {
	host := a.activeBotHost()
	st := a.activeBotsState()
	txt := strings.TrimSpace(st.composerDraft.Peek())
	if txt == "" {
		return
	}
	st.composerDraft.Set("")
	a.requestBotScrollBottomForHost(host, "grp:"+groupID)
	host.sendGroupMessage(groupID, txt, nil)
}

func (a *App) createQuickBotGroup() {
	mgr := a.ensureBotsManager()
	if mgr == nil {
		return
	}
	var memberIDs []string
	for _, b := range mgr.Bots() {
		memberIDs = append(memberIDs, b.ID)
		if len(memberIDs) >= 3 {
			break
		}
	}
	grp, err := mgr.CreateGroup(a.t("bots.defaultGroupName"), memberIDs, "mention")
	if err != nil {
		return
	}
	a.openBotGroup(grp.ID)
	a.showToast(a.tf("bots.toastGroupCreated", map[string]any{"name": grp.Name}))
}

func boolPtr(v bool) *bool { return &v }

func (a *App) showToast(msg string) {
	if msg == "" {
		return
	}
	if a.uiCtx != nil {
		a.uiCtx.Toast(msg)
		return
	}
	a.pendingToast = msg
}

func (a *App) copyText(text string) {
	if a.uiCtx != nil {
		a.uiCtx.Clipboard().SetText(text)
	}
}
