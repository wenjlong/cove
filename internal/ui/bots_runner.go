package coveui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/core"
	"cove/internal/git"
)

func (a *App) botRunKey(kind botViewKind, id string) string {
	return fmt.Sprintf("%d:%s", kind, id)
}

func (a *App) isBotRunActive(key string) bool {
	if a.bots == nil || a.bots.runs == nil {
		return false
	}
	return a.bots.runs.HasRun(key)
}

func (a *App) cancelBotRun(key string) {
	if a.bots == nil || a.bots.runs == nil {
		return
	}
	if a.bots.runs.CancelRun(key) {
		a.markBots()
	}
}

func applyBotMessageSnapshot(dst *bots.BotMessage, src bots.BotMessage) {
	dst.Text = src.Text
	dst.Thinking = src.Thinking
	dst.Tools = src.Tools
	dst.ToolCalls = src.ToolCalls
	dst.Worklog = src.Worklog
	dst.Streaming = src.Streaming
	dst.Failed = src.Failed
	dst.DurationMS = src.DurationMS
}

func (a *App) runBotStream(
	runKey, botID, chatID, msgID, permMode string,
	req agent.RunRequest,
	prepare func(ctx context.Context, req *agent.RunRequest),
	onSession func(string),
	followUp func(sessionID, answer string),
	onUpdate func(mutate func(*bots.BotMessage), persist bool),
) {
	ctx, cancel := context.WithCancel(context.Background())
	st := a.ensureBotsState()
	gen := st.runs.RegisterRun(runKey, cancel)
	questions := &botQuestions{}
	a.markBots()

	go func() {
		var textMu sync.Mutex
		var lastTextLen int
		var doneOK bool
		sessionID := req.SessionID
		defer func() {
			textMu.Lock()
			ok, sid := doneOK, sessionID
			textMu.Unlock()
			a.postOnUI(func() {
				defer cancel()
				defer a.markBots()
				// Release this slot and dispatch its queued answer in one UI callback.
				st.runs.ClearRun(runKey, gen)
				if ctx.Err() != nil || !ok {
					delete(st.questions, msgID)
					return
				}
				questions.cards = slices.DeleteFunc(questions.cards, func(card *QuestionCardState) bool { return !card.ReplyAsMessage })
				if len(questions.cards) == 0 {
					delete(st.questions, msgID)
				}
				questions.send = func(text string) bool {
					if st.runs.HasRun(runKey) {
						a.showToast(a.t("status.running"))
						return false
					}
					followUp(sid, text)
					return true
				}
				if len(questions.queued) > 0 {
					questions.send(strings.Join(questions.queued, "\n\n"))
					questions.queued = nil
				}
			})
		}()

		var prep func(context.Context, *agent.RunRequest) error
		if prepare != nil {
			// Resolve Keychain secrets, OAuth refreshes, ControlEnv, and workdir off the
			// UI thread so slow MCP auth never stalls typing or submitting messages.
			prep = func(ctx context.Context, r *agent.RunRequest) error {
				prepare(ctx, r)
				return nil
			}
		}

		bots.RunInteractiveTurn(ctx, bots.InteractiveTurnConfig{
			Runner:            a.Runner,
			Manager:           a.ensureBotsManager(),
			RunKey:            runKey,
			BotID:             botID,
			ChatID:            chatID,
			PermissionMode:    permMode,
			Request:           req,
			MessageID:         msgID,
			Message:           &bots.BotMessage{ID: msgID, Kind: "assistant", BotID: botID, Streaming: true},
			StartedAt:         time.Now(),
			Prepare:           prep,
			SyncToolDisplay:   true,
			FormatToolDisplay: formatBotToolDisplay,
			OnQuestions: func(_ context.Context, ev agent.Event) {
				textMu.Lock()
				end := lastTextLen
				textMu.Unlock()
				a.postOnUI(func() {
					// A withdrawal carries no new items but still invalidates the transcript row.
					defer a.markBots()
					if len(ev.Questions) == 0 {
						return
					}
					card := newQuestionCardState(ev.Questions, true)
					card.ID = a.nextID("bot-question")
					switch {
					case ev.AsyncQuestionID != "":
						card.ReplyAsMessage = true
						card.SourceText, card.SourceEnd = ev.Text, end
					case ev.QuestionRequest != nil && ev.QuestionRequest.Pending():
						card.Responder = ev.QuestionRequest
					default:
						return
					}
					questions.cards = append(questions.cards, card)
					st.questions[msgID] = questions
				})
			},
			OnApproval: func(_ context.Context, ev agent.Event, decide func(bool)) {
				// Interactive approval: surface a structured Needs-You card in the Bot chat/inbox.
				a.handleBotStreamApproval(req.ThreadID, ev, decide)
			},
			OnSessionConfig: func(modes []agent.PermissionOption) {
				a.postOnUI(func() {
					key := modelCatalogKey{Provider(req.Provider), req.WorktreePath}
					a.workspaceCatalog(key, a.CLIStatus[req.Provider]).modes = modes
					a.markBots()
				})
			},
			OnSession: func(sid string) {
				textMu.Lock()
				sessionID = sid
				textMu.Unlock()
				if onSession != nil {
					onSession(sid)
				}
			},
			OnUpdate: func(snap bots.BotMessage) {
				textMu.Lock()
				lastTextLen = len(snap.Text)
				textMu.Unlock()
				onUpdate(func(m *bots.BotMessage) {
					applyBotMessageSnapshot(m, snap)
				}, !snap.Streaming)
			},
			OnDone: func(_ bots.BotMessage, failed bool) {
				textMu.Lock()
				doneOK = !failed && ctx.Err() == nil
				textMu.Unlock()
			},
			Text: bots.TurnTextResolver{
				FormatStatus: func(key string, args map[string]any) string {
					return a.tf(key, args)
				},
				Stopped:     func() string { return a.t("bots.runStopped") },
				EmptyOutput: func() string { return a.t("bots.runEmptyOutput") },
				StartFailed: func(provider agent.Provider, err error) string {
					return a.tf("bots.runStartFailed", map[string]any{"provider": string(provider), "err": err.Error()})
				},
				GoalTUIOnly: func() string { return a.t("goal.tuiOnly") },
			},
		})
	}()
}

func (a *App) startBotChatTurn(b *bots.Bot, chatID, userText string) {
	a.startBotChatTurnWithAttachments(b, chatID, userText, nil)
}

func (a *App) startBotChatTurnWithAttachments(b *bots.Bot, chatID, userText string, atts []Attachment) {
	mgr := a.ensureBotsManager()
	if mgr == nil || b == nil {
		return
	}
	if chatID == "" && len(b.Chats) > 0 {
		chatID = b.Chats[0].ID
	}

	attPaths := make([]string, 0, len(atts))
	for _, att := range atts {
		if strings.TrimSpace(att.Path) != "" {
			attPaths = append(attPaths, att.Path)
		}
	}
	_, _ = mgr.AppendChatMessage(b.ID, chatID, bots.BotMessage{
		Kind:        "user",
		Sender:      "Owner · Cove",
		Text:        userText,
		Attachments: attPaths,
	})

	// Headless tests run with Runner == nil; keep deterministic synthetic replies there.
	if a.Runner == nil {
		lower := strings.ToLower(userText)
		switch {
		case strings.Contains(lower, "worktree") || strings.Contains(userText, "修复") || strings.Contains(lower, "fix"):
			a.dispatchBotWorker(b, chatID, userText)
		case strings.Contains(lower, "cron") || strings.Contains(lower, "every day") || strings.Contains(userText, "每天") || strings.Contains(userText, "定时"):
			_, _ = mgr.AddAutomation(b.ID, bots.Automation{
				Trigger:  "Schedule",
				CronExpr: "0 9 * * 1-5",
				Title:    truncateRunes(userText, 32),
				Prompt:   userText,
				Schedule: "Weekdays 09:00",
				Enabled:  true,
			})
			_, _ = mgr.AppendChatMessage(b.ID, chatID, bots.BotMessage{
				Kind:  "assistant",
				BotID: b.ID,
				Text:  a.t("bots.replyScheduled"),
			})
		default:
			_, _ = mgr.AppendChatMessage(b.ID, chatID, bots.BotMessage{
				Kind:  "assistant",
				BotID: b.ID,
				Text:  a.tf("bots.replyDefault", map[string]any{"name": b.Name, "mode": a.botPermissionLabel(b.PermissionMode)}),
			})
		}
		a.markBots()
		return
	}

	sessionID := ""
	for _, ch := range b.Chats {
		if ch.ID == chatID {
			sessionID = ch.SessionID
			break
		}
	}
	assistantMsg, err := mgr.AppendChatMessage(b.ID, chatID, bots.BotMessage{
		Kind:      "assistant",
		BotID:     b.ID,
		Streaming: true,
	})
	if err != nil {
		return
	}

	workDir := mgr.Store().BotDir(b.Slug)
	prov := agent.ParseProvider(b.Provider)
	model := strings.TrimSpace(b.Model)
	if model == "" && a.DefaultModels != nil {
		model = a.DefaultModels[Provider(prov)]
	}
	promptWithFiles, imgPaths, filePaths := buildAgentPromptWithFiles(userText, atts)
	req := agent.RunRequest{
		Provider:     prov,
		WorktreePath: workDir,
		Prompt:       bots.BuildTurnPrompt(b, promptWithFiles, bots.TurnPromptOptions{Locale: a.lang(), IsFirstTurn: sessionID == "", InputLabel: "User message:"}),
		SessionID:    sessionID,
		Images:       imgPaths,
		Files:        filePaths,
		Model:        model,
		Effort:       strings.TrimSpace(b.Effort),
		ServiceTier:  strings.TrimSpace(b.ServiceTier),
		Mode:         bots.ParsePermissionMode(prov, b.PermissionMode),
		ThreadID:     "bot::" + b.ID + "::" + chatID,
	}
	if a.HookServer != nil {
		req.HookURL = a.HookServer.ThreadURL(req.ThreadID)
	}

	runKey := a.botRunKey(botViewChat, b.ID+":"+chatID)
	botID := b.ID
	msgID := assistantMsg.ID
	a.runBotStream(
		runKey, botID, chatID, msgID, b.PermissionMode,
		req,
		func(ctx context.Context, r *agent.RunRequest) {
			_ = os.MkdirAll(r.WorktreePath, 0o700)
			r.MCPServers = mgr.ResolveMCPServersContext(ctx, botID)
			r.Environment = mgr.ControlEnv(botID, chatID, nil)
		},
		func(sid string) { _ = mgr.SetChatSessionID(botID, chatID, sid) },
		func(sid, answer string) {
			current := mgr.BotByID(botID)
			if current == nil || current.Paused || agent.ParseProvider(current.Provider) != prov {
				return
			}
			for _, ch := range current.Chats {
				if ch.ID == chatID && ch.SessionID == sid {
					a.startBotChatTurn(current, chatID, answer)
					return
				}
			}
		},
		func(mutate func(*bots.BotMessage), persist bool) {
			_ = mgr.UpdateChatMessage(botID, chatID, msgID, mutate, persist)
		},
	)
}

func (a *App) startBotWorkerTurn(b *bots.Bot, workerID, userText string) {
	mgr := a.ensureBotsManager()
	if mgr == nil || b == nil {
		return
	}
	_, _ = mgr.AppendWorkerMessage(b.ID, workerID, bots.BotMessage{
		Kind:   "user",
		Sender: "Owner · Step in",
		Text:   userText,
	})
	if a.Runner == nil {
		_, _ = mgr.AppendWorkerMessage(b.ID, workerID, bots.BotMessage{
			Kind:  "assistant",
			BotID: b.ID,
			Text:  a.t("bots.workerStepInReply"),
		})
		a.markBots()
		return
	}

	var wk *bots.BotWorker
	for i := range b.Workers {
		if b.Workers[i].ID == workerID {
			cp := b.Workers[i]
			wk = &cp
			break
		}
	}
	if wk == nil {
		return
	}
	assistantMsg, err := mgr.AppendWorkerMessage(b.ID, workerID, bots.BotMessage{
		Kind:      "assistant",
		BotID:     b.ID,
		Streaming: true,
	})
	if err != nil {
		return
	}
	workDir := wk.WorktreePath
	if workDir == "" {
		workDir = mgr.Store().BotDir(b.Slug)
	}
	prov := agent.ParseProvider(b.Provider)
	model := strings.TrimSpace(b.Model)
	if model == "" && a.DefaultModels != nil {
		model = a.DefaultModels[Provider(prov)]
	}
	req := agent.RunRequest{
		Provider:     prov,
		WorktreePath: workDir,
		Prompt:       userText,
		SessionID:    wk.SessionID,
		Model:        model,
		Effort:       strings.TrimSpace(b.Effort),
		ServiceTier:  strings.TrimSpace(b.ServiceTier),
		Mode:         bots.ParsePermissionMode(prov, b.PermissionMode),
		ThreadID:     "bot-wk::" + b.ID + "::" + workerID,
	}
	if a.HookServer != nil {
		req.HookURL = a.HookServer.ThreadURL(req.ThreadID)
	}

	runKey := a.botRunKey(botViewWorker, workerID)
	botID := b.ID
	wkChatID := wk.ChatID
	msgID := assistantMsg.ID
	a.runBotStream(
		runKey, botID, "", msgID, b.PermissionMode,
		req,
		func(ctx context.Context, r *agent.RunRequest) {
			_ = os.MkdirAll(r.WorktreePath, 0o700)
			r.MCPServers = mgr.ResolveMCPServersContext(ctx, botID)
			r.Environment = mgr.ControlEnv(botID, wkChatID, nil)
		},
		func(sid string) { _ = mgr.SetWorkerSessionID(botID, workerID, sid) },
		func(sid, answer string) {
			current := mgr.BotByID(botID)
			if current == nil || current.Paused || agent.ParseProvider(current.Provider) != prov {
				return
			}
			for _, wk := range current.Workers {
				if wk.ID == workerID && wk.SessionID == sid {
					a.startBotWorkerTurn(current, workerID, answer)
					return
				}
			}
		},
		func(mutate func(*bots.BotMessage), persist bool) {
			_ = mgr.UpdateWorkerMessage(botID, workerID, msgID, mutate, persist)
		},
	)
}

func (a *App) startBotGroupTurn(groupID, userText string) {
	mgr := a.ensureBotsManager()
	if mgr == nil {
		return
	}
	if a.Runner == nil {
		_, _ = mgr.RouteGroupMessage(groupID, "Owner", userText)
		a.markBots()
		return
	}

	_, _ = mgr.AppendGroupMessage(groupID, bots.BotMessage{
		Kind:   "user",
		Sender: "Owner",
		Text:   userText,
	})
	responders := mgr.ResolveGroupResponders(groupID, userText)
	for _, b := range responders {
		a.startBotGroupReply(mgr, groupID, b, userText, "")
	}
	a.markBots()
}

func (a *App) startBotGroupReply(mgr *bots.Manager, groupID string, b *bots.Bot, userText, sessionID string) {
	msg, err := mgr.AppendGroupMessage(groupID, bots.BotMessage{
		Kind:      "assistant",
		BotID:     b.ID,
		Streaming: true,
	})
	if err != nil {
		return
	}
	workDir := mgr.Store().BotDir(b.Slug)
	prov := agent.ParseProvider(b.Provider)
	model := strings.TrimSpace(b.Model)
	if model == "" && a.DefaultModels != nil {
		model = a.DefaultModels[Provider(prov)]
	}
	req := agent.RunRequest{
		Provider:     prov,
		WorktreePath: workDir,
		Prompt:       bots.BuildTurnPrompt(b, userText, bots.TurnPromptOptions{Locale: a.lang(), IsFirstTurn: sessionID == "", InputLabel: "User message:"}),
		SessionID:    sessionID,
		Model:        model,
		Effort:       strings.TrimSpace(b.Effort),
		ServiceTier:  strings.TrimSpace(b.ServiceTier),
		Mode:         bots.ParsePermissionMode(prov, b.PermissionMode),
		ThreadID:     "bot-grp::" + groupID + "::" + b.ID,
	}
	if a.HookServer != nil {
		req.HookURL = a.HookServer.ThreadURL(req.ThreadID)
	}
	botID := b.ID
	runKey := a.botRunKey(botViewGroup, groupID+":"+botID)
	msgID := msg.ID
	a.runBotStream(
		runKey, botID, "", msgID, b.PermissionMode,
		req,
		func(ctx context.Context, r *agent.RunRequest) {
			_ = os.MkdirAll(r.WorktreePath, 0o700)
			r.MCPServers = mgr.ResolveMCPServersContext(ctx, botID)
			r.Environment = mgr.ControlEnv(botID, "", nil)
		},
		nil,
		func(sid, answer string) {
			current, group := mgr.BotByID(botID), mgr.GroupByID(groupID)
			if current == nil || current.Paused || agent.ParseProvider(current.Provider) != prov || group == nil || !slices.Contains(group.MemberBotIDs, botID) {
				return
			}
			// A question in a group belongs to the speaking bot, even when its answer mentions another member.
			if _, err := mgr.AppendGroupMessage(groupID, bots.BotMessage{Kind: "user", Sender: "Owner", Text: answer}); err == nil {
				a.startBotGroupReply(mgr, groupID, current, answer, sid)
			}
		},
		func(mutate func(*bots.BotMessage), persist bool) {
			_ = mgr.UpdateGroupMessage(groupID, msgID, mutate, persist)
		},
	)
}

// newDesktopBotExecutor returns a live AgentExecutor for Automations, Look-around
// heartbeats, and Inbound connector events when running in the desktop app.
func (a *App) newDesktopBotExecutor() bots.AgentExecutor {
	return func(ctx context.Context, b *bots.Bot, prompt, workDir string) (string, error) {
		return bots.NewUnattendedExecutor(bots.UnattendedExecutorConfig{
			Runner:  a.Runner,
			Manager: a.ensureBotsManager(),
			Locale:  a.lang(),
			DefaultModel: func(prov agent.Provider) string {
				if a.DefaultModels != nil {
					return a.DefaultModels[Provider(prov)]
				}
				return ""
			},
			HookURL: func(threadID string) string {
				if a.HookServer != nil {
					return a.HookServer.ThreadURL(threadID)
				}
				return ""
			},
			GoalTUIOnly: func() string { return a.t("goal.tuiOnly") },
		})(ctx, b, prompt, workDir)
	}
}

type botApprovalTarget struct {
	kindPrefix string
	botID      string
	chatID     string
	workerID   string
	groupID    string
	unattended bool
}

// parseBotApprovalTarget unpacks Cove's bot thread ID formats:
//   - "bot::<botID>::<chatID>" (or chatID == "auto" for unattended desktop jobs)
//   - "bot-wk::<botID>::<workerID>"
//   - "bot-grp::<groupID>::<botID>" (note groupID precedes botID, matching remote/bots_api.go)
func parseBotApprovalTarget(threadID string) (botApprovalTarget, bool) {
	parts := strings.SplitN(threadID, "::", 3)
	if len(parts) < 3 {
		return botApprovalTarget{}, false
	}
	prefix, p1, p2 := parts[0], strings.TrimSpace(parts[1]), strings.TrimSpace(parts[2])
	if p1 == "" || p2 == "" {
		return botApprovalTarget{}, false
	}
	switch prefix {
	case "bot":
		if p2 == "auto" {
			return botApprovalTarget{kindPrefix: prefix, botID: p1, unattended: true}, true
		}
		return botApprovalTarget{kindPrefix: prefix, botID: p1, chatID: p2}, true
	case "bot-wk":
		return botApprovalTarget{kindPrefix: prefix, botID: p1, workerID: p2}, true
	case "bot-grp":
		return botApprovalTarget{kindPrefix: prefix, groupID: p1, botID: p2}, true
	default:
		return botApprovalTarget{}, false
	}
}

func resolveBotApprovalContext(mgr *bots.Manager, b *bots.Bot, target botApprovalTarget, originSuffix string) (chatID, workerID, groupID, origin string) {
	chatID = target.chatID
	workerID = target.workerID
	groupID = target.groupID
	origin = b.Name + " · " + originSuffix
	switch target.kindPrefix {
	case "bot-wk":
		for _, w := range b.Workers {
			if w.ID == workerID {
				chatID = w.ChatID
				break
			}
		}
	case "bot-grp":
		if g := mgr.GroupByID(groupID); g != nil && strings.TrimSpace(g.Name) != "" {
			origin = b.Name + " · #" + g.Name + " · " + originSuffix
		}
	}
	if chatID == "" && len(b.Chats) > 0 {
		chatID = b.Chats[0].ID
	}
	return chatID, workerID, groupID, origin
}

func appendBotApprovalMessage(mgr *bots.Manager, b *bots.Bot, groupID, chatID, text, itemID string) {
	msg := bots.BotMessage{
		Kind:    "assistant",
		BotID:   b.ID,
		Text:    text,
		ItemRef: itemID,
	}
	if groupID != "" && mgr.GroupByID(groupID) != nil {
		_, _ = mgr.AppendGroupMessage(groupID, msg)
		return
	}
	if chatID != "" {
		_, _ = mgr.AppendChatMessage(b.ID, chatID, msg)
	}
}

// handleBotStreamApproval bridges a bidirectional CLI EventApproval (Claude
// stream-json / Codex app-server) into a Needs-You BotItem approval card.
func (a *App) handleBotStreamApproval(threadID string, ev agent.Event, resolve func(bool)) {
	mgr := a.ensureBotsManager()
	if mgr == nil {
		resolve(false)
		return
	}
	target, ok := parseBotApprovalTarget(threadID)
	if !ok {
		resolve(false)
		return
	}
	b := mgr.BotByID(target.botID)
	if b == nil {
		resolve(false)
		return
	}
	headline := strings.TrimSpace(ev.ApprovalHeadline)
	if headline == "" {
		headline = strings.TrimSpace(ev.ToolLabel)
	}
	if headline == "" {
		headline = strings.TrimSpace(ev.ToolCommand)
	}
	if headline == "" {
		headline = "Tool approval"
	}
	detail := strings.TrimSpace(ev.ToolCommand)
	if detail == "" {
		for _, p := range ev.ApprovalParams {
			if p.Value != "" {
				detail = p.Key + ": " + p.Value
				break
			}
		}
	}
	if detail == "" {
		detail = strings.TrimSpace(ev.ApprovalNote)
	}
	chatID, workerID, groupID, origin := resolveBotApprovalContext(mgr, b, target, "Tool approval")
	streamKey := "stream:" + ev.ApprovalID
	st := a.ensureBotsState()
	st.runs.RegisterApproval(streamKey, resolve)
	promptTitle := a.tf("bots.hook.promptTitle", map[string]any{"headline": headline})
	it, err := mgr.CreateItem(b.ID, bots.BotItem{
		Kind:           bots.ItemKindApproval,
		Title:          promptTitle,
		Detail:         detail,
		Origin:         origin,
		HookApprovalID: streamKey,
		ChatID:         chatID,
		WorkerID:       workerID,
		Suggestions:    []string{a.t("bots.hook.allow"), a.t("bots.hook.deny")},
	})
	if err != nil {
		st.runs.ResolveApproval(streamKey, false)
		return
	}
	appendBotApprovalMessage(mgr, b, groupID, chatID, promptTitle, it.ID)
	a.postOnUI(func() {
		a.markSidebar()
		a.markBots()
	})
}

// handleBotHookPreToolUse bridges a blocking PreToolUse hook from a running Bot
// CLI turn into a structured BotItem ("Needs you") card in the Bot chat, Inspector,
// and unified Inbox.
func (a *App) handleBotHookPreToolUse(ev agent.HookEvent) {
	resolveHook := func(allow bool) {
		// Blocking PreToolUse?wait=1 HTTP requests wait until ResolveApproval is
		// invoked; always resolve on early returns so the hook call never deadlocks.
		if ev.Blocking && ev.ApprovalID != "" && a.HookServer != nil {
			a.HookServer.ResolveApproval(ev.ApprovalID, allow)
		}
	}
	if !strings.EqualFold(ev.EventName, "pretooluse") {
		resolveHook(false)
		return
	}
	mgr := a.ensureBotsManager()
	if mgr == nil {
		resolveHook(false)
		return
	}
	target, ok := parseBotApprovalTarget(ev.ThreadID)
	if !ok {
		resolveHook(false)
		return
	}
	b := mgr.BotByID(target.botID)
	if b == nil {
		resolveHook(false)
		return
	}
	if target.unattended {
		// Unattended desktop bot jobs (automations, heartbeats, inbound connectors)
		// have no interactive chat UI to click Allow/Deny; apply the non-interactive
		// policy immediately so blocking PreToolUse hooks never hang.
		prov := agent.ParseProvider(b.Provider)
		mode := bots.ParsePermissionMode(prov, b.PermissionMode)
		allow := bots.IsSafeSelfManagementCommand(ev.Command) || bots.AutoAllowsApprovals(b.PermissionMode, prov, mode)
		resolveHook(allow)
		return
	}
	headline := strings.TrimSpace(ev.Command)
	if headline == "" {
		headline = "Tool · " + strings.TrimSpace(ev.ToolName)
	}
	chatID, workerID, groupID, origin := resolveBotApprovalContext(mgr, b, target, "Hook PreToolUse")
	promptTitle := a.tf("bots.hook.promptTitle", map[string]any{"headline": headline})
	it, err := mgr.CreateItem(b.ID, bots.BotItem{
		Kind:           bots.ItemKindApproval,
		Title:          promptTitle,
		Detail:         strings.TrimSpace(ev.Command),
		Origin:         origin,
		HookApprovalID: ev.ApprovalID,
		ChatID:         chatID,
		WorkerID:       workerID,
		Suggestions:    []string{a.t("bots.hook.allow"), a.t("bots.hook.deny")},
	})
	if err != nil {
		resolveHook(false)
		return
	}
	appendBotApprovalMessage(mgr, b, groupID, chatID, promptTitle, it.ID)
	a.markSidebar()
	a.markBots()
}

func isBotItemDenied(choice string, extraDenyLabels ...string) bool {
	trimmed := strings.TrimSpace(choice)
	for _, label := range extraDenyLabels {
		if label != "" && strings.EqualFold(trimmed, label) {
			return true
		}
	}
	lower := strings.ToLower(trimmed)
	return strings.Contains(lower, "deny") ||
		strings.Contains(lower, "decline") ||
		strings.Contains(lower, "reject") ||
		strings.Contains(lower, "cancel") ||
		strings.Contains(lower, "拒绝") ||
		strings.Contains(lower, "取消")
}

func (a *App) resolveLocalBotApproval(hookApprovalID string, allow bool) bool {
	if hookApprovalID == "" {
		return false
	}
	if strings.HasPrefix(hookApprovalID, "stream:") {
		if a.bots == nil || a.bots.runs == nil {
			return false
		}
		return a.bots.runs.ResolveApproval(hookApprovalID, allow)
	}
	if a.HookServer != nil {
		return a.HookServer.ResolveApproval(hookApprovalID, allow)
	}
	return false
}

// resolveBotItem resolves a Needs-You item and executes any bound side effects:
// unblocking a waiting HookServer PreToolUse approval, forwarding Resident-owned
// approvals over core.sock, or running real git push + gh pr create.
func (a *App) resolveBotItem(b *bots.Bot, it bots.BotItem, choice string) {
	mgr := a.ensureBotsManager()
	if mgr == nil || b == nil {
		return
	}
	_, err := mgr.ResolveItem(b.ID, it.ID, choice)
	if err != nil {
		return
	}
	a.showToast(a.tf("bots.toastResolved", map[string]any{"num": it.Num, "answer": choice}))

	// 1. Unblock any waiting CLI PreToolUse hook, bidirectional stream EventApproval,
	// or a Resident-owned approval whose callback lives in the background daemon.
	allow := !isBotItemDenied(choice, a.t("bots.hook.deny"), a.t("bots.actionDeny"))
	if !a.resolveLocalBotApproval(it.HookApprovalID, allow) && a.resident != nil && a.resident.client != nil {
		client := a.resident.client
		botID, itemID := b.ID, it.ID
		go func() {
			_ = client.ResolveBotApproval(context.Background(), botID, itemID, allow)
		}()
	}

	// 2. Execute real git push & PR creation when approving a Worktree Worker push item.
	if it.WorkerID != "" && (choice == a.t("bots.actionApprovePush") || choice == a.t("bots.actionDraftPR")) {
		for _, w := range b.Workers {
			if w.ID == it.WorkerID {
				a.pushBotWorkerPRAsync(b, w, choice == a.t("bots.actionDraftPR"))
				break
			}
		}
	}
	a.markSidebar()
	a.markBots()
}

func (a *App) pushBotWorkerPRAsync(b *bots.Bot, wk bots.BotWorker, draft bool) {
	if b == nil || strings.TrimSpace(wk.WorktreePath) == "" {
		return
	}
	wtPath := expandHome(wk.WorktreePath)
	if _, err := os.Stat(wtPath); err != nil {
		return
	}
	a.showToast(a.tf("bots.toastPushStarted", map[string]any{"branch": wk.Branch}))
	baseBranch := a.DefaultBaseBranch
	if baseBranch == "" {
		baseBranch = "main"
	}
	botID := b.ID
	chatID := wk.ChatID
	if chatID == "" && len(b.Chats) > 0 {
		chatID = b.Chats[0].ID
	}
	title := wk.Title
	if title == "" {
		title = "Bot change: " + wk.Branch
	}
	if draft && !strings.HasPrefix(strings.ToLower(title), "draft:") {
		title = "Draft: " + title
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		pushSummary, err := git.CommitAndPush(ctx, wtPath, wk.Branch, title)
		if err != nil {
			a.postOnUI(func() {
				a.showToast(a.tf("bots.toastPushFailed", map[string]any{"err": err.Error()}))
			})
			return
		}
		detail := pushSummary
		if prRes, prErr := core.CreatePRViaGH(ctx, wtPath, baseBranch, title, "Created by Cove Bot "+b.Name); prErr == nil && prRes.URL != "" {
			detail = prRes.URL
		}
		if mgr := a.ensureBotsManager(); mgr != nil && chatID != "" {
			_, _ = mgr.AppendChatMessage(botID, chatID, bots.BotMessage{
				Kind:  "assistant",
				BotID: botID,
				Text:  fmt.Sprintf("Pushed `%s` -> %s", wk.Branch, detail),
			})
		}
		a.postOnUI(func() {
			a.showToast(a.tf("bots.toastPushDone", map[string]any{"branch": wk.Branch, "detail": detail}))
			a.markBots()
		})
	}()
}

// refreshBotWorkerDiffsAsync loads real git.StatusAndDiffs for wk.WorktreePath off the UI thread.
func (a *App) refreshBotWorkerDiffsAsync(b *bots.Bot, wk bots.BotWorker) {
	st := a.ensureBotsState()
	st.diffWorkerID = wk.ID
	wtPath := expandHome(wk.WorktreePath)
	if strings.TrimSpace(wtPath) == "" {
		st.diffFiles = nil
		st.diffLoading = false
		a.markBots()
		return
	}
	if _, err := os.Stat(wtPath); err != nil {
		st.diffFiles = nil
		st.diffLoading = false
		a.markBots()
		return
	}
	st.diffLoading = true
	a.markBots()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		changes, err := git.StatusAndDiffs(ctx, wtPath, "")
		var files []*DiffFile
		if err == nil {
			for _, fc := range changes {
				name := fc.Name
				if name == "" {
					name = filepath.Base(fc.Path)
				}
				df := newDiffFile(name, fc.Path, fc.ChangeKind, fc.OldContent, fc.NewContent)
				files = append(files, df)
			}
		}
		a.postOnUI(func() {
			if st.diffWorkerID != wk.ID {
				return
			}
			st.diffFiles = files
			st.diffLoading = false
			if st.diffSelected >= len(files) {
				st.diffSelected = 0
			}
			a.markBots()
		})
	}()
}
