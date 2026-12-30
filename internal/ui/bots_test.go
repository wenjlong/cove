package coveui

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/components"
	"cove/internal/harness"
	"cove/internal/remote"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type fakeBotRunner struct {
	reply     string
	sessionID string
	seenReq   agent.RunRequest
}

func (f *fakeBotRunner) Start(_ context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	f.seenReq = req
	done := make(chan struct{})
	go func() {
		defer close(done)
		onEvent(agent.Event{Kind: agent.EventSession, SessionID: f.sessionID})
		onEvent(agent.Event{Kind: agent.EventThinking, Text: "Reviewing SOUL.md"})
		onEvent(agent.Event{Kind: agent.EventToolStart, ToolLabel: "read_file", ToolCommand: "SOUL.md"})
		onEvent(agent.Event{Kind: agent.EventText, Text: f.reply})
		onEvent(agent.Event{Kind: agent.EventDone})
	}()
	return agent.NewRunHandle(func() {}, done), nil
}

func TestBotLiveRunnerStreamingAndSessionResume(t *testing.T) {
	a, tt := newHeadlessApp(false, "zh-Hans")
	defer a.Close()

	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	a.InitBotsManager(mgr)
	fake := &fakeBotRunner{reply: "你好！我是 **Daily Standup**，已读取 SOUL.md。", sessionID: "sess_synth_01"}
	a.Runner = fake

	bot, err := mgr.CreateBot(bots.CreateBotInput{
		Name:       "Daily Standup",
		TemplateID: "standup-digest",
		Provider:   "antigravity",
		OwnerName:  "Owner",
	})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}
	chatID := bot.Chats[0].ID
	a.openBotChat(bot.ID, chatID)
	a.bots.composerDraft.Set("你好")
	a.sendBotChatPrompt(bot.ID, chatID)

	frameUntil(t, tt, "bot completion", func() bool {
		return !a.isBotRunActive(a.botRunKey(botViewChat, bot.ID+":"+chatID))
	})
	tt.Frame()

	updated := mgr.BotByID(bot.ID)
	if updated.Chats[0].SessionID != "sess_synth_01" {
		t.Fatalf("expected persisted session ID sess_synth_01, got %q", updated.Chats[0].SessionID)
	}
	last := updated.Chats[0].Messages[len(updated.Chats[0].Messages)-1]
	if last.Text != fake.reply || last.Streaming {
		t.Fatalf("unexpected streamed message: %+v", last)
	}
	if !strings.Contains(fake.seenReq.Prompt, "<bot_soul>") {
		t.Fatalf("expected first turn prompt to inject <bot_soul>, got %q", fake.seenReq.Prompt)
	}
}

func checkBotInspectorResize(t *testing.T, a *App, tt *ui.Tester, tab *ui.Signal[int], name string) {
	t.Helper()
	tab.Set(botInspConnectors)
	tt.Advance(300 * time.Millisecond)
	tabX := func() float32 {
		t.Helper()
		tab, ok := tt.Find(a.t("bots.insp.memory"))
		if !ok {
			t.Fatal("missing inspector tabs")
		}
		return tab.Center().X
	}
	initial := tabX()
	zoom := float32(a.EffectiveFontSize()) / components.BaseFontSize
	start := ui.Point{X: 1320 - 420*zoom, Y: 240}
	left := ui.Point{X: start.X - 80, Y: start.Y}
	tt.Drag(start, left)
	tt.Frame()
	wide := tabX()
	if wide >= initial-20 {
		t.Fatalf("dragging left did not widen inspector: tab moved from %.1f to %.1f", initial, wide)
	}
	if a.remoteWorkspace() == nil {
		b := a.activeBot()
		avatar, hasAvatar := tt.Find(a.t("bots.avatar.title"))
		model, hasModel := tt.Find(a.botAgentModelDisplay(Provider(agent.ParseProvider(b.Provider)), b.Model, b.Effort))
		if !hasAvatar || !hasModel || model.X < avatar.X+avatar.W+8*zoom {
			t.Fatalf("model button crowds bot header: avatar %v, model %v", avatar, model)
		}
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "bots-connectors-"+name+".png"), tt.Image())
	}
	for range 2 {
		if err := tt.Click(a.t("bots.toggleInspector")); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if got := tabX(); got != wide {
		t.Fatalf("reopened inspector shifted from %.1f to %.1f", wide, got)
	}
	right := ui.Point{X: start.X + 40, Y: start.Y}
	tt.Drag(left, right)
	tt.Frame()
	if got := tabX(); got <= initial {
		t.Fatalf("dragging right did not narrow inspector: tab at %.1f", got)
	}
	tt.ClickCount(right, 2)
	tt.Frame()
	if got := tabX(); got != initial {
		t.Fatalf("double-click left tab at %.1f, want %.1f", got, initial)
	}
	tab.Set(botInspHome)
	tt.Frame()
}

func TestBotsPageFullFlowAndUnifiedInbox(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
	}{
		{"light-zh", false, "zh-Hans"},
		{"dark-en", true, "en"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()

			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			a.InitBotsManager(mgr)

			// Seed two synthetic bots, connectors, a worker, a Needs-You item, and a group.
			scout, err := mgr.CreateBot(bots.CreateBotInput{
				Name:           "Scout",
				TemplateID:     "bug-investigator",
				Provider:       "claude",
				Model:          "Sonnet 4.6",
				PermissionMode: "Ask for approval",
				AllowedRepos:   []string{"cove-api"},
				OwnerName:      "Owner",
			})
			if err != nil {
				t.Fatalf("CreateBot Scout: %v", err)
			}
			reviewer, err := mgr.CreateBot(bots.CreateBotInput{
				Name:         "Reviewer",
				TemplateID:   "pr-reviewer",
				Provider:     "codex",
				Model:        "GPT-5.4",
				AllowedRepos: []string{"cove"},
				OwnerName:    "Owner",
			})
			if err != nil {
				t.Fatalf("CreateBot Reviewer: %v", err)
			}
			_, _ = mgr.ConfigureConnector(scout.ID, bots.ConnectorConfig{Kind: bots.ConnectorWebhook, Enabled: true}, "")
			_, _ = mgr.ConfigureConnector(scout.ID, bots.ConnectorConfig{Kind: bots.ConnectorFeishu, Enabled: true, Target: "#oncall"}, "sec_synthetic")
			_, _ = mgr.ConfigureConnector(scout.ID, bots.ConnectorConfig{Kind: bots.ConnectorTelegram, Enabled: true, Target: "@cove_scout_bot"}, "tg_synthetic")
			_, _ = mgr.AddMemory(scout.ID, "Always run CGO_ENABLED=0 go test ./... before opening a PR.")

			inRes, err := mgr.HandleInbound(context.Background(), bots.InboundEvent{
				BotID:        scout.ID,
				Connector:    bots.ConnectorFeishu,
				ChannelLabel: "Feishu #oncall",
				ExternalKey:  "feishu:oncall",
				SenderID:     "owner",
				SenderName:   "Owner",
				Text:         "Fix checkout SameSite cookie drop in isolated worktree.",
			})
			if err != nil || !inRes.Allowed {
				t.Fatalf("HandleInbound: res=%+v err=%v", inRes, err)
			}

			a.openBotChat(scout.ID, inRes.ChatID)
			a.dispatchBotWorker(mgr.BotByID(scout.ID), inRes.ChatID, "Fix checkout SameSite cookie drop")
			grp, err := mgr.CreateGroup("On-call Squad", []string{scout.ID, reviewer.ID}, "mention")
			if err != nil {
				t.Fatalf("CreateGroup: %v", err)
			}
			_, _ = mgr.RouteGroupMessage(grp.ID, "Owner", "@Scout @Reviewer sync on release check")

			a.openBotChat(scout.ID, inRes.ChatID)
			tt.Frame()

			if a.totalBotNeeds() != 1 {
				t.Fatalf("expected 1 Needs-You item, got %d", a.totalBotNeeds())
			}
			if a.botsDotTone() != "warning" {
				t.Fatalf("expected bots rail dot warning, got %q", a.botsDotTone())
			}
			if a.inboxDotTone() != "warning" {
				t.Fatalf("expected unified inbox rail dot warning, got %q", a.inboxDotTone())
			}

			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-home-"+tc.name+".png"), tt.Image())
			}
			checkBotInspectorResize(t, a, tt, a.bots.inspectorTab, tc.name)

			// Exercise Orca-style Create Bot modal, Agent & Model dropdown, & Bot Templates two-pane gallery.
			a.openCreateBotModal()
			tt.Advance(300 * time.Millisecond)
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-create-modal-"+tc.name+".png"), tt.Image())
			}
			// Open reused two-pane Agent & Model dropdown above Create Bot modal and switch provider + model.
			curLbl := a.botAgentModelDisplay(a.bots.createProv, a.bots.createModel, a.bots.createEffort)
			if err := tt.Click(curLbl); err != nil {
				t.Fatalf("open create bot agent picker (%q): %v", curLbl, err)
			}
			tt.Advance(220 * time.Millisecond)
			if !a.ModelPicker.Open || !a.ModelPicker.ForBots {
				t.Fatalf("expected reused ModelPicker (ForBots=true) to open")
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-agent-picker-"+tc.name+".png"), tt.Image())
			}
			if err := tt.Click("Codex ›"); err != nil {
				t.Fatalf("switch to Codex provider in two-pane picker: %v", err)
			}
			tt.Frame()
			if a.ModelPicker.Provider != ProviderCodex {
				t.Fatalf("expected ModelPicker.Provider=codex after clicking Codex, got %q", a.ModelPicker.Provider)
			}
			if err := tt.Click(a.t("model.default")); err != nil {
				t.Fatalf("pick default Codex model: %v", err)
			}
			tt.Frame()
			if a.ModelPicker.Open {
				t.Fatalf("expected ModelPicker to close after picking model")
			}
			if a.bots.createProv != ProviderCodex {
				t.Fatalf("expected createProv=codex after picking model, got %q", a.bots.createProv)
			}

			a.openBotTemplatesModal()
			tt.Advance(300 * time.Millisecond)
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-templates-modal-"+tc.name+".png"), tt.Image())
			}
			a.bots.templatesOpen.Set(false)
			tt.Advance(300 * time.Millisecond)

			// Exercise Bot permission mode dropdown from composer and Inspector Security tab.
			if err := tt.Click(a.botPermissionLabel(mgr.BotByID(scout.ID).PermissionMode) + " ▾"); err != nil {
				t.Fatalf("open bot permission dropdown: %v", err)
			}
			tt.Advance(220 * time.Millisecond)
			if !a.bots.permPickerOpen {
				t.Fatalf("expected bot permission picker popover to open")
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-perm-picker-"+tc.name+".png"), tt.Image())
			}
			if err := tt.Click(a.botPermissionLabel("Accept edits")); err != nil {
				t.Fatalf("pick Accept edits permission mode: %v", err)
			}
			tt.Frame()
			if mgr.BotByID(scout.ID).PermissionMode != "Accept edits" {
				t.Fatalf("expected PermissionMode=Accept edits, got %q", mgr.BotByID(scout.ID).PermissionMode)
			}
			// Restore Ask for approval for subsequent assertions.
			_ = mgr.SetPermissionMode(scout.ID, "Ask for approval")
			tt.Frame()

			// Exercise Orca-style 2-column 25-App Add Connectors directory modal.
			a.openAddConnectorModal()
			tt.Advance(300 * time.Millisecond)
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-apps-modal-"+tc.name+".png"), tt.Image())
			}
			// Click Add on zero-auth Context7 -> connects immediately in 1 click without needing a form.
			if err := tt.Click(a.t("bots.apps.addBtn") + " Context7"); err != nil {
				t.Fatalf("click Add Context7: %v", err)
			}
			tt.Frame()
			if len(mgr.ResolveMCPServers(scout.ID)) == 0 {
				t.Fatalf("expected Context7 MCP server enabled in 1 click on Scout")
			}
			// Click Sign in on Vercel (visible at top of 2-column grid) -> opens local-first OAuth 2.1 drawer with Primary browser sign-in button.
			if err := tt.Click(a.t("bots.apps.signInBtn") + " Vercel"); err != nil {
				t.Fatalf("click Sign in Vercel: %v", err)
			}
			tt.Frame()
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-apps-oauth-drawer-"+tc.name+".png"), tt.Image())
			}
			if _, ok := tt.Find(a.t("bots.apps.oauthBtn")); !ok {
				t.Fatalf("expected OAuth login button %q in Vercel local login drawer", a.t("bots.apps.oauthBtn"))
			}
			// Return to the app catalog before selecting GitHub.
			if err := tt.Click(a.t("bots.apps.backToCatalog")); err != nil {
				t.Fatalf("click back to catalog: %v", err)
			}
			tt.Frame()
			// Clicking Sign in on GitHub -> opens local gh CLI login drawer.
			if err := tt.Click(a.t("bots.apps.signInBtn") + " GitHub"); err != nil {
				t.Fatalf("click Sign in GitHub: %v", err)
			}
			tt.Frame()
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-apps-github-cli-drawer-"+tc.name+".png"), tt.Image())
			}
			if _, ok := tt.Find(a.t("bots.apps.localCLIBtn")); !ok {
				t.Fatalf("expected local gh CLI login button %q in GitHub drawer", a.t("bots.apps.localCLIBtn"))
			}
			a.bots.connectorOpen.Set(false)
			tt.Advance(260 * time.Millisecond)

			// Verify cross-Bot 1-click reuse: authenticate Vercel once on Scout, then open
			// Add Apps on Reviewer -> Vercel shows "Signed in" and attaches in 1 click!
			_, _ = mgr.ConfigureConnector(scout.ID, bots.ConnectorConfig{
				Kind:     bots.ConnectorVercel,
				Enabled:  true,
				Target:   "https://mcp.vercel.com",
				Settings: map[string]string{"url": "https://mcp.vercel.com", "auth": "oauth2.1"},
			}, "tok_vercel_shared_ui")
			a.openBotChat(reviewer.ID, reviewer.Chats[0].ID)
			a.openAddConnectorModal()
			tt.Advance(260 * time.Millisecond)
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-apps-shared-reuse-"+tc.name+".png"), tt.Image())
			}
			if err := tt.Click(a.t("bots.apps.addBtn") + " Vercel"); err != nil {
				t.Fatalf("1-click reuse Vercel on Reviewer: %v", err)
			}
			tt.Frame()
			if len(mgr.ResolveMCPServers(reviewer.ID)) == 0 {
				t.Fatalf("expected Vercel attached in 1 click on Reviewer via shared credentials")
			}
			a.bots.connectorOpen.Set(false)
			tt.Advance(260 * time.Millisecond)
			a.openBotChat(scout.ID, inRes.ChatID)
			tt.Frame()

			// Exercise New / Edit / Delete Automation modal in Inspector Home tab.
			if err := tt.Click(a.t("bots.auto.newBtn")); err != nil {
				t.Fatalf("click + New automation: %v", err)
			}
			tt.Advance(260 * time.Millisecond)
			a.bots.autoTitle.Set("Morning PR Summary")
			a.bots.autoPrompt.Set("Summarize yesterday's merged PRs")
			tt.Frame()
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-automation-modal-"+tc.name+".png"), tt.Image())
			}
			if err := tt.Click(a.t("bots.auto.saveBtn")); err != nil {
				t.Fatalf("click Save schedule: %v", err)
			}
			tt.Advance(260 * time.Millisecond)
			foundAuto := false
			for _, au := range mgr.BotByID(scout.ID).Automations {
				if au.Title == "Morning PR Summary" && au.CronExpr == "0 9 * * 1-5" {
					foundAuto = true
					break
				}
			}
			if !foundAuto {
				t.Fatalf("expected Morning PR Summary automation persisted on Scout")
			}

			// Exercise all 5 Inspector tabs without duplicate key panics, including native editor.DiffView in Diff tab.
			wkID := mgr.BotByID(scout.ID).Workers[0].ID
			a.bots.diffWorkerID = wkID
			a.bots.diffFiles = []*DiffFile{
				newDiffFile("cookie.go", "internal/auth/cookie.go", "M", "package auth\n\nconst SameSite = \"Strict\"\n", "package auth\n\nconst SameSite = \"Lax\"\n"),
			}
			for _, tabIdx := range []int{botInspConnectors, botInspMemory, botInspSecurity, botInspDiff, botInspHome} {
				a.bots.inspectorTab.Set(tabIdx)
				tt.Frame()
				if tabIdx == botInspDiff {
					if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
						savePNG(t, filepath.Join(dir, "bots-diff-tab-"+tc.name+".png"), tt.Image())
					}
					a.bots.diffLayout.Set(1)
					tt.Frame()
					a.bots.diffLayout.Set(0)
					tt.Frame()
				}
			}
			// Verify Hook PreToolUse bridges to a Bot Needs-You item cleanly.
			a.handleBotHookPreToolUse(agent.HookEvent{
				EventName:  "PreToolUse",
				ThreadID:   "bot::" + scout.ID + "::" + inRes.ChatID,
				ApprovalID: "hook-ap-synthetic",
				ToolName:   "Bash",
				Command:    "git push -u origin bot/scout-fix",
			})
			tt.Frame()
			hookItems := mgr.BotByID(scout.ID).Items
			foundHook := false
			for _, hi := range hookItems {
				if hi.HookApprovalID == "hook-ap-synthetic" {
					foundHook = true
					a.resolveBotItem(mgr.BotByID(scout.ID), hi, a.t("bots.hook.allow"))
					break
				}
			}
			if !foundHook {
				t.Fatalf("expected Hook PreToolUse to create a BotItem with HookApprovalID")
			}

			// Exercise Create Bot Group modal.
			a.openCreateGroupModal()
			tt.Advance(260 * time.Millisecond)
			if !a.bots.createGroupOpen.Peek() {
				t.Fatalf("expected createGroupOpen modal to open")
			}
			a.bots.createGroupOpen.Set(false)
			tt.Advance(260 * time.Millisecond)

			// Exercise all 5 Memory sub-files (SOUL / MEMORY / HEARTBEAT / AGENTS / JSON).
			a.bots.inspectorTab.Set(botInspMemory)
			for _, fIdx := range []int{botMemSoul, botMemMemory, botMemHeartbeat, botMemAgents, botMemJSON} {
				a.bots.memoryFileTab.Set(fIdx)
				tt.Frame()
			}

			// Exercise Worker Step-in view, Group view, and unified Inbox view.
			a.openBotWorker(scout.ID, wkID)
			tt.Frame()

			a.openBotGroup(grp.ID)
			a.bots.composerDraft.Set("@")
			tt.Advance(220 * time.Millisecond)
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-group-mention-"+tc.name+".png"), tt.Image())
			}
			// Select Scout from the @mention popup and verify clean insertion + pill.
			if err := tt.Click("@" + scout.Name); err != nil {
				t.Fatalf("click @Scout in group mention popup: %v", err)
			}
			tt.Frame()
			if !strings.Contains(a.bots.composerDraft.Peek(), "@"+scout.Name+" ") {
				t.Fatalf("expected @%s inserted into composerDraft, got %q", scout.Name, a.bots.composerDraft.Peek())
			}
			a.bots.composerDraft.Set("")
			tt.Frame()

			// Switch to unified Inbox and verify Bot Needs-You item is surfaced.
			a.setActivePage("inbox")
			tt.Frame()
			items := a.inboxItems()
			foundBotInbox := false
			for _, it := range items {
				if it.botID == scout.ID {
					foundBotInbox = true
					break
				}
			}
			if !foundBotInbox {
				t.Fatalf("expected bot Needs-You item in unified inbox, got %+v", items)
			}

			// Open Settings -> Bots section and verify render.
			a.OpenSettings()
			a.SettingsSection = settingsSecBots
			a.markSettings()
			tt.Frame()
			a.closeSettings()

			// Resolve remaining Needs-You item(s) and verify Bots warning dot clears.
			for _, it := range mgr.BotByID(scout.ID).Items {
				if it.Resolved == "" && it.Status == bots.ItemNeedsYou {
					if _, err := mgr.ResolveItem(scout.ID, it.ID, "Approve & Push PR"); err != nil {
						t.Fatalf("ResolveItem: %v", err)
					}
				}
			}
			a.openBotChat(scout.ID, inRes.ChatID)
			tt.Frame()
			if a.totalBotNeeds() != 0 {
				t.Fatalf("expected 0 unresolved Needs-You items, got %d", a.totalBotNeeds())
			}

			// Clicking "+ New" must open a floating popover anchored below the button (not an inline card under search).
			if err := tt.Click(a.t("bots.new")); err != nil {
				t.Fatalf("click + New: %v", err)
			}
			tt.Advance(220 * time.Millisecond)
			if !a.bots.newMenuOpen {
				t.Fatalf("expected bots new menu popover to open")
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-new-menu-"+tc.name+".png"), tt.Image())
			}
			// Dismiss floating popover via Escape / backdrop.
			a.closeBotsTransientMenus()
			tt.Frame()
			if a.bots.newMenuOpen {
				t.Fatalf("expected bots new menu popover to close")
			}

			// Right-click group in sidebar -> context menu -> confirm delete group.
			if err := tt.RightClick(grp.Name); err != nil {
				t.Fatalf("right-click group: %v", err)
			}
			tt.Advance(220 * time.Millisecond)
			if err := tt.Click(a.t("bots.deleteGroup")); err != nil {
				t.Fatalf("click delete group menu item: %v", err)
			}
			tt.Advance(260 * time.Millisecond)
			if err := tt.Click(a.t("bots.deleteGroup")); err != nil {
				t.Fatalf("confirm delete group: %v", err)
			}
			tt.Frame()
			if len(mgr.Groups()) != 0 {
				t.Fatalf("expected 0 groups after UI deletion, got %d", len(mgr.Groups()))
			}

			// Right-click Reviewer bot -> context menu -> confirm delete bot.
			if err := tt.RightClick(reviewer.Name); err != nil {
				t.Fatalf("right-click bot: %v", err)
			}
			tt.Advance(220 * time.Millisecond)
			if err := tt.Click(a.t("bots.deleteBot")); err != nil {
				t.Fatalf("click delete bot menu item: %v", err)
			}
			tt.Advance(260 * time.Millisecond)
			if err := tt.Click(a.t("bots.deleteBot")); err != nil {
				t.Fatalf("confirm delete bot: %v", err)
			}
			tt.Frame()
			if mgr.BotByID(reviewer.ID) != nil || len(mgr.Bots()) != 1 {
				t.Fatalf("expected Reviewer deleted via UI, remaining bots=%d", len(mgr.Bots()))
			}
		})
	}
}

func TestChatAndBotBubbleCopyAndSelection(t *testing.T) {
	a, tt := newHeadlessApp(false, "zh-Hans")
	defer a.Close()

	// 1. Main chat: earlier (non-editable) user bubbles must also offer a hover Copy button.
	th := a.activeThread()
	th.Status = StatusReady
	th.Messages = []*Message{
		{ID: "u-early", IsUser: true, Text: "Synthetic earlier user prompt"},
		{ID: "a-early", Text: "Synthetic earlier reply"},
		{ID: "u-latest", IsUser: true, Text: "Synthetic latest user prompt"},
		{ID: "a-latest", Text: "Synthetic latest reply"},
	}
	a.Sync()
	tt.Frame()
	if err := tt.Hover("Synthetic earlier user prompt"); err != nil {
		t.Fatalf("hover earlier main-chat user bubble: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if err := tt.Click(a.t("chat.copyMessage")); err != nil {
		t.Fatalf("click copy on earlier main-chat user bubble: %v", err)
	}
	if got := tt.Clipboard(); got != "Synthetic earlier user prompt" {
		t.Fatalf("main chat earlier bubble copy = %q, want %q", got, "Synthetic earlier user prompt")
	}

	// 2. Bots chat: user bubble must support both text selection (Cmd+A / Cmd+C) and Copy button,
	// and assistant replies must expose a working Copy button.
	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	a.InitBotsManager(mgr)
	bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "CopyBot", Provider: "claude", OwnerName: "Owner"})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}
	chatID := bot.Chats[0].ID
	userBubbleText := "Synthetic bot user bubble text"
	replyText := "Synthetic bot assistant answer"
	_, _ = mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{Kind: "user", Sender: "Owner", Text: userBubbleText})
	_, _ = mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{Kind: "assistant", Text: replyText})
	a.openBotChat(bot.ID, chatID)
	tt.Frame()

	// Keyboard text selection + Cmd+C directly inside the Bot user bubble.
	tt.SetClipboard("")
	if err := tt.Click(userBubbleText); err != nil {
		t.Fatalf("click bot user bubble text: %v", err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Key(ui.Cmd, ui.KeyC)
	if got := tt.Clipboard(); got != userBubbleText {
		t.Fatalf("Cmd+A/Cmd+C on bot user bubble = %q, want %q", got, userBubbleText)
	}

	// Hover Copy button under the Bot user bubble.
	tt.SetClipboard("")
	if err := tt.Hover(userBubbleText); err != nil {
		t.Fatalf("hover bot user bubble: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if err := tt.Click(a.t("chat.copyMessage")); err != nil {
		t.Fatalf("click bot user bubble copy button: %v", err)
	}
	if got := tt.Clipboard(); got != userBubbleText {
		t.Fatalf("bot user bubble copy button = %q, want %q", got, userBubbleText)
	}

	// Copy button under the Bot assistant reply (CreateBot seeds a welcome assistant message first).
	tt.SetClipboard("")
	if err := tt.Click(a.t("chat.copyResponse")); err != nil {
		t.Fatalf("click bot assistant copy button: %v", err)
	}
	wantFirstAssistant := mgr.BotByID(bot.ID).Chats[0].Messages[0].Text
	if got := tt.Clipboard(); got != wantFirstAssistant {
		t.Fatalf("bot assistant copy button = %q, want %q", got, wantFirstAssistant)
	}
}

func TestBotTranscriptFollowEndDoesNotJumpToTopOnStreaming(t *testing.T) {
	a, tt := newHeadlessApp(false, "zh-Hans")
	defer a.Close()

	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	a.InitBotsManager(mgr)
	bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "ScrollBot", Provider: "claude", OwnerName: "Owner"})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}
	chatID := bot.Chats[0].ID
	for i := 0; i < 12; i++ {
		_, _ = mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{
			Kind:   "user",
			Sender: "Owner",
			Text:   strings.Repeat("Synthetic prompt line for scroll overflow testing. ", 4),
		})
		_, _ = mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{
			Kind: "assistant",
			Text: strings.Repeat("Synthetic assistant paragraph with multiple lines.\n\n", 3),
		})
	}
	streamMsg, err := mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{
		Kind:      "assistant",
		Streaming: true,
		Text:      "Streaming start",
	})
	if err != nil {
		t.Fatalf("AppendChatMessage: %v", err)
	}
	a.openBotChat(bot.ID, chatID)
	tt.Frame()
	tt.Frame()

	scrollKey := "chat:" + bot.ID + ":" + chatID
	scrollSt := a.botScrollState(scrollKey)
	if scrollSt.MaxY() <= 100 {
		t.Fatalf("expected overflowing transcript (MaxY > 100), got MaxY=%.1f", scrollSt.MaxY())
	}
	if scrollSt.Y() <= 0 || scrollSt.MaxY()-scrollSt.Y() > 4 {
		t.Fatalf("expected FollowEnd to start at bottom: Y=%.1f MaxY=%.1f", scrollSt.Y(), scrollSt.MaxY())
	}

	// Simulate incremental streaming chunks — transcript must stay at the bottom and never reset to Y=0.
	var acc strings.Builder
	acc.WriteString("Streaming start")
	for i := 0; i < 6; i++ {
		acc.WriteString("\n\nStreaming chunk line with extra content to grow the message height.")
		textNow := acc.String()
		_ = mgr.UpdateChatMessage(bot.ID, chatID, streamMsg.ID, func(m *bots.BotMessage) {
			m.Text = textNow
		}, false)
		a.markBots()
		tt.Frame()
		if scrollSt.Y() <= 0 || scrollSt.MaxY()-scrollSt.Y() > 4 {
			t.Fatalf("chunk %d jumped away from bottom: Y=%.1f MaxY=%.1f", i, scrollSt.Y(), scrollSt.MaxY())
		}
	}

	// User scrolls up to read history; new streaming chunks must keep their reading position instead of jumping to top.
	scrollSt.ScrollTo(0, 80)
	tt.Frame()
	_ = mgr.UpdateChatMessage(bot.ID, chatID, streamMsg.ID, func(m *bots.BotMessage) {
		m.Text = acc.String() + "\n\nFinal streaming chunk."
		m.Streaming = false
	}, true)
	a.markBots()
	tt.Frame()
	if scrollSt.Y() < 40 || scrollSt.Y() > 140 {
		t.Fatalf("expected scrolled-up position (~80) preserved during streaming, got Y=%.1f MaxY=%.1f", scrollSt.Y(), scrollSt.MaxY())
	}
}

func TestEnableLiveRuntimeWiresBotsControlServerEvenAfterFirstFrame(t *testing.T) {
	// Reproduces real desktop startup order: main.go renders the first frame (which
	// creates st.mgr while a.Runner == nil) BEFORE calling EnableLiveRuntime().
	a := NewApp()
	a.DisableLiveTerminal()
	a.BotsDir = t.TempDir()
	defer a.Close()

	// Step 1: First frame calls ensureBotsManager() while a.Runner is still nil.
	mgr := a.ensureBotsManager()
	if mgr == nil {
		t.Fatal("expected non-nil bots.Manager")
	}
	if mgr.ControlURL() != "" {
		t.Fatalf("expected ControlURL empty before Runner is attached, got %q", mgr.ControlURL())
	}

	// Step 2: EnableLiveRuntime() attaches a.Runner and must wire ControlServer + Executor.
	a.Runner = &fakeBotRunner{reply: "hello"}
	a.ensureBotsManager()
	if mgr.ControlURL() == "" {
		t.Fatal("expected ControlServer started once a.Runner became available")
	}
	env := mgr.ControlEnv("bug", "home", nil)
	hasAPI := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "COVE_BOT_API=http://127.0.0.1:") {
			hasAPI = true
			break
		}
	}
	if !hasAPI {
		t.Fatalf("expected COVE_BOT_API in ControlEnv after runtime wiring, got %v", env)
	}
}

func TestInlineOfferConnectCardVisualAndActions(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
	}{
		{"light-zh", false, "zh-Hans"},
		{"dark-en", true, "en"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()

			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			a.InitBotsManager(mgr)
			other, _ := mgr.CreateBot(bots.CreateBotInput{Name: "Helper", Provider: "claude", OwnerName: "Owner"})
			// Pre-authenticate Vercel on another bot to test 1-click shared-credential connect directly from the inline card.
			_, _ = mgr.ConfigureConnector(other.ID, bots.ConnectorConfig{
				Kind:     bots.ConnectorVercel,
				Enabled:  true,
				Target:   "https://mcp.vercel.com",
				Settings: map[string]string{"url": "https://mcp.vercel.com", "auth": "oauth2.1"},
			}, "tok_vercel_shared_offer")

			bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "PR Bot", Provider: "codex", OwnerName: "Owner"})
			if err != nil {
				t.Fatalf("CreateBot: %v", err)
			}
			chatID := bot.Chats[0].ID
			_, _ = mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{Kind: "user", Sender: "Owner · Cove", Text: "Check open PRs in this repo"})
			_, _, err = mgr.OfferConnector(bot.ID, chatID, bots.ConnectorGitHub, "Hand off PR reviews via @mention and trigger automations on GitHub events.")
			if err != nil {
				t.Fatalf("OfferConnector GitHub: %v", err)
			}
			_, _, err = mgr.OfferConnector(bot.ID, chatID, bots.ConnectorVercel, "Inspect latest preview deployments and build logs.")
			if err != nil {
				t.Fatalf("OfferConnector Vercel: %v", err)
			}
			_, _ = mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{
				Kind: "assistant",
				Text: "Once you connect GitHub above, would you like me to review incoming PRs automatically?",
			})

			a.openBotChat(bot.ID, chatID)
			tt.Frame()
			tt.Frame()
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-offer-card-"+tc.name+".png"), tt.Image())
			}

			// Clicking "Connect Vercel" must reuse shared credentials in 1 click and morph the card to Connected.
			if err := tt.Click(a.tf("bots.offer.connectBtn", map[string]any{"name": "Vercel"})); err != nil {
				t.Fatalf("click inline Connect Vercel: %v", err)
			}
			tt.Frame()
			if len(mgr.ResolveMCPServers(bot.ID)) != 1 {
				t.Fatalf("expected Vercel attached on PR Bot from inline offer card")
			}
			if _, ok := tt.Find(a.tf("bots.offer.connectedLabel", map[string]any{"name": "Vercel"})); !ok {
				t.Fatalf("expected inline Vercel card to morph into Connected state")
			}

			// Clicking "Not now" on GitHub card collapses it into dismissed state; clicking reconnect restores it.
			if err := tt.Click(a.t("bots.offer.notNow")); err != nil {
				t.Fatalf("click Not now on GitHub offer card: %v", err)
			}
			tt.Frame()
			if _, ok := tt.Find(a.tf("bots.offer.dismissedLabel", map[string]any{"name": "GitHub"})); !ok {
				t.Fatalf("expected dismissed GitHub offer label")
			}
			if err := tt.Click(a.t("bots.offer.reconnect")); err != nil {
				t.Fatalf("click reconnect on dismissed GitHub card: %v", err)
			}
			tt.Frame()
			if _, ok := tt.Find(a.tf("bots.offer.connectBtn", map[string]any{"name": "GitHub"})); !ok {
				t.Fatalf("expected GitHub Connect button restored")
			}
		})
	}
}

func TestBotsP0P1WorklogNotificationsAttachmentsChatsOffersAndModals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
	}{
		{"light-zh", false, "zh-Hans"},
		{"dark-en", true, "en"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()

			var delivered []mygo.NotificationOptions
			a.NotifyComplete = true
			a.NotifyApproval = true
			a.notifyFunc = func(opts mygo.NotificationOptions) {
				delivered = append(delivered, opts)
			}

			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			a.InitBotsManager(mgr)

			bot, err := mgr.CreateBot(bots.CreateBotInput{
				Name:         "Release Guard",
				Provider:     "claude",
				OwnerName:    "Owner",
				AllowedRepos: []string{"acme/cove"},
			})
			if err != nil {
				t.Fatalf("CreateBot: %v", err)
			}
			chatID := bot.Chats[0].ID

			// Seed a synthetic local file attachment for composer & user bubble rendering.
			sampleFile := filepath.Join(t.TempDir(), "release-notes.md")
			_ = os.WriteFile(sampleFile, []byte("# v1.0\nSynthetic notes"), 0o600)
			a.pickFilesFunc = func() ([]string, error) { return []string{sampleFile}, nil }

			// Seed user message with attachment, assistant message with structured worklog, and inline create-bot offer card.
			_, _ = mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{
				Kind:        "user",
				Sender:      "Owner · Cove",
				Text:        "Review the attached release checklist and suggest a companion bot if helpful.",
				Attachments: []string{sampleFile},
			})
			wlMsg, _ := mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{
				Kind:       "assistant",
				BotID:      bot.ID,
				DurationMS: 12400,
				Thinking:   "Checked release checklist and confirmed changelog format.",
				ToolCalls: []bots.BotToolCall{
					{Label: "SessionStart · ponytail", Done: true},
					{Label: "read_file", Command: "release-notes.md", Done: true},
					{Label: "bash", Command: "cove bot create --offer --name \"QA Bot\"", Done: true},
				},
				Text: "Checklist looks clean. I can also spin up a dedicated **QA Bot** to watch CI regressions.",
			})
			offerMsg, err := mgr.OfferCreateBot(bot.ID, chatID, bots.CreateBotOffer{
				Name:         "QA Bot",
				Purpose:      "Monitor failed CI runs and open minimal regression fixes.",
				Provider:     "codex",
				Avatar:       "otter",
				AllowedRepos: []string{"acme/cove"},
			})
			if err != nil {
				t.Fatalf("OfferCreateBot: %v", err)
			}

			// 1. Background delivery & Needs-You fire desktop notifications + unread badge when not viewing that chat.
			a.setActivePage("")
			_, _ = mgr.CreateItem(bot.ID, bots.BotItem{
				Title:       "Approve v1.0 tag push",
				Detail:      "All 19 packages green",
				Suggestions: []string{"Approve", "Hold"},
			})
			mgr.SetExecutor(func(_ context.Context, _ *bots.Bot, _ string, _ string) (string, error) {
				return "All checks passed", nil
			})
			au, _ := mgr.AddAutomation(bot.ID, bots.Automation{
				Title:    "CI digest",
				Trigger:  "Schedule",
				CronExpr: "0 9 * * 1-5",
				Prompt:   "Check CI",
				Enabled:  true,
			})
			_, _ = mgr.RunAutomation(bot.ID, au.ID, true)
			time.Sleep(40 * time.Millisecond)
			tt.Frame()
			if len(delivered) == 0 {
				t.Fatalf("expected desktop notification on Needs-You / automation delivery")
			}

			// Clicking a bot desktop notification opens the bot chat and clears its unread badge.
			a.HandleNotificationClick(botNotificationID(bot.ID, chatID, "delivery"))
			tt.Frame()
			if a.activePage != "bots" || a.bots.activeBotID != bot.ID || a.bots.activeChat != chatID {
				t.Fatalf("expected HandleNotificationClick to open bot chat, got page=%q bot=%q chat=%q", a.activePage, a.bots.activeBotID, a.bots.activeChat)
			}
			if a.bots.unreadChats[bot.ID+":"+chatID] != 0 {
				t.Fatalf("expected unread cleared on openBotChat")
			}

			// 2. Collapsible worklog expands on click to show selectable thinking & tool calls.
			worklogSummary := capitalizeLeadingASCII(a.t("chat.summaryReadFileOne") + a.t("chat.summarySep") + a.t("chat.summaryRanCmdOne"))
			if err := tt.Click(worklogSummary); err != nil {
				t.Fatalf("click collapsible worklog %q: %v", worklogSummary, err)
			}
			tt.Frame()
			if !a.bots.expandedWorklog[wlMsg.ID] {
				t.Fatalf("expected worklog expanded after click")
			}

			// 3. Attach a file in the Bot composer via paperclip button.
			a.openBotAttachmentPicker()
			tt.Frame()
			if len(a.bots.composerAttachments) != 1 {
				t.Fatalf("expected 1 composer attachment, got %d", len(a.bots.composerAttachments))
			}

			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-p0p1-stage-"+tc.name+".png"), tt.Image())
			}

			// Collapse the expanded worklog from its bottom control so the inline offer card below is unobstructed.
			if err := tt.Click(a.t("bots.worklog.collapse")); err != nil {
				t.Fatalf("collapse worklog from bottom: %v", err)
			}
			tt.Frame()
			if a.bots.expandedWorklog[wlMsg.ID] {
				t.Fatalf("expected worklog collapsed after clicking bottom collapse")
			}

			// 4. Inline Create-Bot Offer card creates QA Bot in 1 click.
			if err := tt.Click(a.tf("bots.createOffer.createBtn", map[string]any{"name": "QA Bot"})); err != nil {
				t.Fatalf("click inline Create QA Bot: %v", err)
			}
			tt.Frame()
			if len(mgr.Bots()) < 2 {
				t.Fatalf("expected QA Bot created from inline card, got %d bots", len(mgr.Bots()))
			}
			_ = offerMsg
			if _, ok := tt.Find(a.tf("bots.createOffer.createdLabel", map[string]any{"name": "QA Bot"})); !ok {
				t.Fatalf("expected inline create-bot card to morph into Created state")
			}

			// 5. Multi-chat create, reset context, delete non-home chat via sidebar button & right-click menu.
			if err := tt.Click(a.t("bots.newChat")); err != nil {
				t.Fatalf("click New chat: %v", err)
			}
			tt.Frame()
			if len(mgr.BotByID(bot.ID).Chats) != 2 {
				t.Fatalf("expected 2 chats after New chat, got %d", len(mgr.BotByID(bot.ID).Chats))
			}
			if err := tt.Click(a.t("bots.resetContext")); err != nil {
				t.Fatalf("click Reset context: %v", err)
			}
			tt.Frame()
			if err := tt.Click(a.t("bots.deleteChat")); err != nil {
				t.Fatalf("click Delete chat: %v", err)
			}
			tt.Frame()
			if len(mgr.BotByID(bot.ID).Chats) != 1 {
				t.Fatalf("expected 1 chat after deleting non-home chat, got %d", len(mgr.BotByID(bot.ID).Chats))
			}
			// Create another chat and verify right-click context menu delete from sidebar.
			ch2, err := mgr.CreateChat(bot.ID, "Side QA")
			if err != nil {
				t.Fatalf("CreateChat Side QA: %v", err)
			}
			tt.Frame()
			if err := tt.RightClick("Side QA"); err != nil {
				t.Fatalf("right-click Side QA chat row: %v", err)
			}
			tt.Frame()
			if a.bots.ctxMenuKind != "chat" || a.bots.ctxMenuID != bot.ID+"::"+ch2.ID {
				t.Fatalf("expected chat context menu open, got kind=%q id=%q", a.bots.ctxMenuKind, a.bots.ctxMenuID)
			}
			a.deleteBotChat(bot.ID, ch2.ID)
			tt.Frame()
			if len(mgr.BotByID(bot.ID).Chats) != 1 {
				t.Fatalf("expected 1 chat after right-click delete, got %d", len(mgr.BotByID(bot.ID).Chats))
			}

			// 6. Automation modal: Event trigger mode -> GitHub Review Requested -> Save.
			a.openAutomationModal(nil)
			tt.Frame()
			if err := tt.Click(a.t("bots.auto.modeEvent")); err != nil {
				t.Fatalf("click Event trigger mode: %v", err)
			}
			tt.Frame()
			a.bots.autoTitle.Set("Auto PR Watch")
			a.bots.autoEventFilter.Set("acme/cove")
			a.bots.autoPrompt.Set("Review requested PR")
			tt.Advance(300 * time.Millisecond)
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-p0p1-event-modal-"+tc.name+".png"), tt.Image())
			}
			if err := tt.Click(a.t("bots.auto.saveBtn")); err != nil {
				t.Fatalf("click save event automation: %v", err)
			}
			tt.Frame()
			foundEvent := false
			for _, item := range mgr.BotByID(bot.ID).Automations {
				if item.Title == "Auto PR Watch" && item.EventSource == bots.EventGitHubReviewRequested && item.EventFilter == "acme/cove" {
					foundEvent = true
					break
				}
			}
			if !foundEvent {
				t.Fatalf("expected saved event automation on bot")
			}

			// 7. Connector modal: Custom MCP -> Local command (stdio) -> Save.
			a.openAddConnectorModal()
			tt.Frame()
			if err := tt.Click(a.t("bots.apps.addByURL")); err != nil {
				t.Fatalf("click add custom MCP: %v", err)
			}
			tt.Frame()
			a.bots.connectorMCPTransport.Set(1)
			a.bots.connectorCustomName.Set("LocalFS")
			a.bots.connectorMCPCmd.Set("npx")
			a.bots.connectorMCPArgs.Set("-y @mcp/fs /tmp")
			tt.Advance(300 * time.Millisecond)
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-p0p1-stdio-mcp-"+tc.name+".png"), tt.Image())
			}
			if err := tt.Click(a.t("bots.apps.connectSave")); err != nil {
				t.Fatalf("click save stdio MCP: %v", err)
			}
			tt.Frame()
			hasStdio := false
			for _, srv := range mgr.ResolveMCPServers(bot.ID) {
				if srv["type"] == "stdio" && srv["command"] == "npx" {
					hasStdio = true
					break
				}
			}
			if !hasStdio {
				t.Fatalf("expected stdio MCP resolved after saving from modal")
			}
		})
	}
}

func TestConnectorBrandLogosContactSheet(t *testing.T) {
	catalog := bots.ConnectorCatalog()
	for _, meta := range catalog {
		if _, ok := botAppIcons[meta.Kind]; !ok {
			t.Fatalf("missing embedded connector icon for %s", meta.Kind)
		}
	}
	dir := os.Getenv("COVE_SCREENSHOT_DIR")
	if dir == "" {
		return
	}
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := newHeadlessApp(tc.dark, "en")
			defer a.Close()
			pal := components.NewPalette(tc.dark)
			tt := ui.NewTester(func() {
				ui.Box().Style(
					s.Width(960), s.Height(420), s.Background(pal.Background), s.Padding(24),
				).Children(func() {
					ui.Box().Style(
						s.Width(s.Fill), s.Columns(s.Repeat(5, s.Fr(1))), s.Gap(14),
					).Children(func() {
						for _, m := range catalog {
							meta := m
							ui.Row().Key("logo-"+string(meta.Kind)).Style(
								s.Padding(10, 12), s.Radius(12), s.Background(pal.Surface),
								s.BorderWidth(1), s.BorderColor(pal.BorderSubtle),
								s.Align(s.Center), s.Gap(10),
							).Children(func() {
								renderBotAppIcon(pal, meta.Kind, 36)
								ui.Text(a.botConnectorName(meta.Kind)).Style(
									s.FontSize(12), s.TextColor(pal.Text), s.SingleLine(true),
								)
							})
						}
					})
				})
			}, 960, 420)
			tt.Frame()
			savePNG(t, filepath.Join(dir, "bots-connector-logos-"+tc.name+".png"), tt.Image())
		})
	}
}

func TestBotAvatarStudioUnifiedMascotsBadgesAndCustomImage(t *testing.T) {
	a, tt := newHeadlessApp(true, "zh-Hans")
	defer a.Close()

	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	a.InitBotsManager(mgr)
	b, err := mgr.CreateBot(bots.CreateBotInput{Name: "PR 助手", Provider: "claude", OwnerName: "Owner"})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}
	a.openBotChat(b.ID, b.Chats[0].ID)
	tt.Frame()

	// Verify updated zh-Hans filter copy ("待处理") appears in sidebar.
	if _, ok := tt.Find("待处理"); !ok {
		t.Fatalf("expected updated sidebar filter copy '待处理'")
	}

	// Open Avatar Studio for existing bot, pick mascot "fox" + dark ink background, save.
	a.openEditBotAvatarModal(b.ID)
	tt.Advance(300 * time.Millisecond)
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "bots-avatar-studio-mascots.png"), tt.Image())
	}
	if err := tt.Click("fox"); err != nil {
		t.Fatalf("click fox mascot: %v", err)
	}
	if err := tt.Click("#1E293B"); err != nil {
		t.Fatalf("click dark ink swatch: %v", err)
	}
	tt.Frame()
	if err := tt.Click(a.t("common.save")); err != nil {
		t.Fatalf("save mascot+bg avatar: %v", err)
	}
	tt.Frame()
	if got := mgr.BotByID(b.ID).Avatar; got != "fox:#1E293B" {
		t.Fatalf("expected saved avatar fox:#1E293B, got %q", got)
	}

	// Switch to Emoji / Text badge mode ("PR" on #E0E7FF) and save.
	a.openEditBotAvatarModal(b.ID)
	tt.Advance(300 * time.Millisecond)
	a.bots.avatarTab.Set(1)
	a.bots.avatarBadgeText.Set("PR")
	a.bots.avatarBgHex = "#E0E7FF"
	a.bots.avatarDraft = encodeBotBadgeAvatar("PR", "#E0E7FF")
	tt.Frame()
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "bots-avatar-studio-badge.png"), tt.Image())
	}
	if err := tt.Click(a.t("common.save")); err != nil {
		t.Fatalf("save badge avatar: %v", err)
	}
	tt.Frame()
	if got := mgr.BotByID(b.ID).Avatar; got != "badge:PR:#E0E7FF" {
		t.Fatalf("expected saved badge avatar, got %q", got)
	}

	// Upload a custom local PNG image via SetBotAvatarFile and verify copy into bot folder.
	imgPath := filepath.Join(t.TempDir(), "custom.png")
	// Minimal valid 1x1 PNG header + body bytes for file-copy verification.
	pngBytes := []byte{
		0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
		0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53,
		0xDE, 0x00, 0x00, 0x00, 0x0C, 0x49, 0x44, 0x41,
		0x54, 0x08, 0xD7, 0x63, 0xF8, 0xCF, 0xC0, 0x00,
		0x00, 0x03, 0x01, 0x01, 0x00, 0x18, 0xDD, 0x8D,
		0xB0, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4E,
		0x44, 0xAE, 0x42, 0x60, 0x82,
	}
	_ = os.WriteFile(imgPath, pngBytes, 0o600)
	if err := mgr.UpdateAvatar(b.ID, "file:"+imgPath); err != nil {
		t.Fatalf("UpdateAvatar file: %v", err)
	}
	gotSpec := mgr.BotByID(b.ID).Avatar
	if !strings.HasPrefix(gotSpec, "file:") || !strings.Contains(gotSpec, mgr.Store().BotDir(b.Slug)) {
		t.Fatalf("expected avatar copied into bot folder, got %q", gotSpec)
	}
	if _, err := os.Stat(strings.TrimPrefix(gotSpec, "file:")); err != nil {
		t.Fatalf("expected copied avatar image on disk: %v", err)
	}
	tt.Frame()
}

func TestCreateBotLinkProjectPicker(t *testing.T) {
	cases := []struct {
		name   string
		dark   bool
		locale string
	}{
		{name: "light-zh", dark: false, locale: "zh-Hans"},
		{name: "dark-en", dark: true, locale: "en"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()

			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			a.InitBotsManager(mgr)
			setTestRepos(t, a,
				Repo{ID: "r1", Name: "alpha-web", Path: "/workspace/alpha-web"},
				Repo{ID: "r2", Name: "beta-api", Path: "/workspace/beta-api"},
				Repo{ID: "r3", Name: "gamma-cli", Path: "/workspace/gamma-cli"},
			)
			a.setActivePage("bots")
			a.openCreateBotModal()
			tt.Advance(250 * time.Millisecond)

			// Click "+ Link to project" to expand the interactive project picker.
			if err := tt.Click(a.t("bots.modal.linkProject")); err != nil {
				t.Fatalf("click link project: %v", err)
			}
			tt.Frame()
			if !a.bots.createRepoPick {
				t.Fatalf("expected createRepoPick to be open")
			}

			// Select the second project directly (not forced into sequential cycling).
			if err := tt.Click("@beta-api"); err != nil {
				t.Fatalf("click @beta-api option: %v", err)
			}
			tt.Frame()
			if !a.bots.createLinkedRepos["beta-api"] || a.bots.createLinkedRepos["alpha-web"] {
				t.Fatalf("unexpected createLinkedRepos: %+v", a.bots.createLinkedRepos)
			}

			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-create-repo-picker-"+tc.name+".png"), tt.Image())
			}

			// Pressing Escape closes only the floating project picker, keeping the Create Bot modal open.
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if a.bots.createRepoPick || !a.bots.createOpen.Peek() {
				t.Fatalf("expected Escape to dismiss only repo popover, pick=%v modal=%v", a.bots.createRepoPick, a.bots.createOpen.Peek())
			}

			// Create the Bot and verify AllowedRepos persisted ["@beta-api" -> "beta-api"].
			a.bots.createName.Set("API Guard")
			tt.Frame()
			if err := tt.Click(a.t("bots.modal.createBtn")); err != nil {
				t.Fatalf("click create confirm: %v", err)
			}
			tt.Frame()
			var created *bots.Bot
			for _, b := range mgr.Bots() {
				if b.Name == "API Guard" {
					created = b
					break
				}
			}
			if created == nil {
				t.Fatalf("expected created bot 'API Guard'")
			}
			if len(created.AllowedRepos) != 1 || created.AllowedRepos[0] != "beta-api" {
				t.Fatalf("expected AllowedRepos=[beta-api], got %+v", created.AllowedRepos)
			}
		})
	}
}

func TestCreateBotProjectsFollowHost(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/bots/snapshot" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"repos":["remote-project"]}`))
	}))
	defer server.Close()
	for _, dark := range []bool{false, true} {
		locale := "en"
		if !dark {
			locale = "zh-Hans"
		}
		a, tt := newHeadlessApp(dark, locale)
		defer a.Close()
		setTestRepos(t, a, Repo{ID: "sample", Name: "local-project", Path: "/mock/local-project"})
		a.hosts.saved = []remote.Host{{Name: "Mock Host", URL: server.URL}}
		a.setActivePage("bots")
		a.openCreateBotModal()
		tt.Advance(250 * time.Millisecond)
		click := func(label string) {
			t.Helper()
			if err := tt.Click(label); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
		}
		click(a.t("bots.modal.linkProject"))
		click("@local-project")
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		click(localHostLabel(a))
		click("Mock Host")
		click(a.t("bots.modal.linkProject"))
		if _, ok := tt.Find("@local-project"); ok || len(a.bots.createLinkedRepos) != 0 {
			t.Fatal("remote picker retained local projects")
		}
		if _, ok := tt.Find(a.t("bots.modal.browseFolder")); ok {
			t.Fatal("remote picker offers local folders")
		}
		frameUntil(t, tt, "remote projects", func() bool {
			_, ok := tt.Find("@remote-project")
			return ok
		})
		if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
			savePNG(t, filepath.Join(dir, "bots-host-projects-"+locale+".png"), tt.Image())
		}
		click("@remote-project")
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		if !a.bots.createLinkedRepos["remote-project"] {
			t.Fatal("missing remote selection")
		}
		click("Mock Host")
		click(localHostLabel(a))
		click(a.t("bots.modal.linkProject"))
		if _, ok := tt.Find("@local-project"); !ok || len(a.bots.createLinkedRepos) != 0 {
			t.Fatal("local picker did not reset")
		}
	}
}

func TestCreateBotProjectLoadFailure(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	a, tt := newHeadlessApp(false, "en")
	defer a.Close()
	setTestRepos(t, a, Repo{ID: "sample", Name: "local-project"})
	a.hosts.saved = []remote.Host{{Name: "Mock Host", URL: server.URL}}
	a.setActivePage("bots")
	a.openCreateBotModal()
	tt.Advance(250 * time.Millisecond)
	for _, label := range []string{localHostLabel(a), "Mock Host", a.t("bots.modal.linkProject")} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	frameUntil(t, tt, "failed project request", func() bool { return !a.bots.createRepoPick })
	if !a.bots.createOpen.Peek() || a.bots.createHostURL != server.URL || len(a.createBotProjects(a.bots)) != 0 {
		t.Fatal("failed request must keep the remote form open without falling back to local projects")
	}
}

func TestBotsFloatingPopoversAndConnectorSubview(t *testing.T) {
	a, tt := newHeadlessApp(false, "zh-Hans")
	defer a.Close()

	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	b, err := mgr.CreateBot(bots.CreateBotInput{Name: "Ops Bot", Provider: "claude", OwnerName: "Owner"})
	if err != nil {
		t.Fatal(err)
	}
	a.InitBotsManager(mgr)
	a.hosts.saved = []remote.Host{{Name: "Lab Mac Mini", URL: "https://lab.example.test"}}
	a.setActivePage("bots")
	a.openBotChat(b.ID, b.Chats[0].ID)
	a.openCreateBotModal()
	tt.Advance(250 * time.Millisecond)

	// 1. Floating Avatar Studio popover (does not stretch Create Bot modal).
	if err := tt.Click(a.t("bots.modal.changeAvatar")); err != nil {
		t.Fatalf("click avatar button: %v", err)
	}
	tt.Frame()
	if !a.bots.createAvatarPick {
		t.Fatalf("expected floating avatar popover open")
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "bots-create-avatar-popover-light-zh.png"), tt.Image())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.bots.createAvatarPick || !a.bots.createOpen.Peek() {
		t.Fatalf("expected Escape to close only avatar popover, pick=%v modal=%v", a.bots.createAvatarPick, a.bots.createOpen.Peek())
	}

	// 2. Floating Host dropdown popover listing Local Mac + paired remote host.
	if err := tt.Click(localHostLabel(a)); err != nil {
		t.Fatalf("click host dropdown: %v", err)
	}
	tt.Frame()
	if !a.bots.createHostPick {
		t.Fatalf("expected floating host popover open")
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "bots-create-host-popover-light-zh.png"), tt.Image())
	}
	if err := tt.Click("Lab Mac Mini"); err != nil {
		t.Fatalf("select remote host in popover: %v", err)
	}
	tt.Frame()
	if a.bots.createHostURL != "https://lab.example.test" || a.bots.createHostPick {
		t.Fatalf("expected Lab Mac Mini selected and popover closed, url=%q pick=%v", a.bots.createHostURL, a.bots.createHostPick)
	}
	a.bots.createOpen.Set(false)
	tt.Frame()

	// 3. Add Connector modal switches to clean detail subview with Back button.
	a.openAddConnectorModal()
	tt.Advance(250 * time.Millisecond)
	if err := tt.Click(a.t("bots.apps.addByURL")); err != nil {
		t.Fatalf("click add by URL: %v", err)
	}
	tt.Frame()
	if a.bots.connectorConfiguring != bots.ConnectorMCP {
		t.Fatalf("expected connectorConfiguring=mcp, got %q", a.bots.connectorConfiguring)
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "bots-connector-subview-light-zh.png"), tt.Image())
	}
	if err := tt.Click(a.t("bots.apps.backToCatalog")); err != nil {
		t.Fatalf("click back to catalog: %v", err)
	}
	tt.Frame()
	if a.bots.connectorConfiguring != "" {
		t.Fatalf("expected back button to return to catalog, got %q", a.bots.connectorConfiguring)
	}
	a.bots.connectorOpen.Set(false)
	tt.Frame()

	// 4. SimInbound modal uses segmented controls instead of blind cycling.
	a.openSimInboundModal()
	tt.Advance(250 * time.Millisecond)
	if err := tt.Click("Telegram"); err != nil {
		t.Fatalf("click Telegram segmented option: %v", err)
	}
	tt.Frame()
	if a.bots.simChanSig.Peek() != 1 {
		t.Fatalf("expected simChanSig=1 (Telegram), got %d", a.bots.simChanSig.Peek())
	}
}

func TestBotTemplatesBrowserMainstreamCategories(t *testing.T) {
	cases := []struct {
		name   string
		dark   bool
		locale string
	}{
		{name: "light-zh", dark: false, locale: "zh-Hans"},
		{name: "dark-en", dark: true, locale: "en"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()

			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			a.InitBotsManager(mgr)
			a.setActivePage("bots")
			a.openBotTemplatesModal()
			tt.Advance(250 * time.Millisecond)

			// Default selection should be a universally relatable everyday template, not a git PR reviewer.
			if a.bots.tplSelectedID != "personal-assistant" {
				t.Fatalf("expected default selected template personal-assistant, got %q", a.bots.tplSelectedID)
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-templates-mainstream-all-"+tc.name+".png"), tt.Image())
			}

			// Filter by Writing & Content and select Writing & Polish Editor.
			if err := tt.Click(a.t("bots.tpl.catWriting")); err != nil {
				t.Fatalf("click Writing category: %v", err)
			}
			tt.Frame()
			if a.bots.tplCategory != "writing" || a.bots.tplSelectedID != "writing-editor" {
				t.Fatalf("expected writing category & writing-editor selected, cat=%q sel=%q", a.bots.tplCategory, a.bots.tplSelectedID)
			}

			// Filter by Life & Wellness and select Travel & Itinerary Planner.
			if err := tt.Click(a.t("bots.tpl.catLife")); err != nil {
				t.Fatalf("click Life category: %v", err)
			}
			tt.Frame()
			if a.bots.tplCategory != "life" || a.bots.tplSelectedID != "travel-planner" {
				t.Fatalf("expected life category & travel-planner selected, cat=%q sel=%q", a.bots.tplCategory, a.bots.tplSelectedID)
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-templates-life-"+tc.name+".png"), tt.Image())
			}

			// Clicking "Use template" should pre-fill Create Bot modal with travel-planner.
			if err := tt.Click(a.t("bots.tpl.useTemplate")); err != nil {
				t.Fatalf("click Use template: %v", err)
			}
			tt.Frame()
			if !a.bots.createOpen.Peek() || a.bots.createTplID != "travel-planner" {
				t.Fatalf("expected Create Bot modal pre-filled with travel-planner, open=%v tpl=%q", a.bots.createOpen.Peek(), a.bots.createTplID)
			}
		})
	}
}

func TestBotTemplatesClickPreservesListScrollPosition(t *testing.T) {
	cases := []struct {
		name   string
		dark   bool
		locale string
	}{
		{name: "light-zh", dark: false, locale: "zh-Hans"},
		{name: "dark-en", dark: true, locale: "en"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()

			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			a.InitBotsManager(mgr)
			a.setActivePage("bots")
			a.openBotTemplatesModal()
			tt.Advance(250 * time.Millisecond)

			findTpl := func(id string) bots.BotTemplate {
				for _, rt := range bots.BuiltInTemplates() {
					if rt.ID == id {
						return a.localizedBotTemplate(rt)
					}
				}
				t.Fatalf("template %q not found", id)
				return bots.BotTemplate{}
			}

			firstTpl := findTpl("personal-assistant")
			ciTpl := findTpl("ci-failures")
			webhookTpl := findTpl("webhook-ops")

			firstRectBefore, ok := tt.Find(firstTpl.Name)
			if !ok {
				t.Fatalf("expected first template %q visible initially", firstTpl.Name)
			}

			// Scroll down inside the left template list until the bottom ops templates are in view.
			listPt := ui.Point{X: firstRectBefore.X + firstRectBefore.W/2, Y: firstRectBefore.Y + firstRectBefore.H/2}
			tt.Scroll(listPt, 0, 2000)
			tt.Frame()

			webhookBefore, ok := tt.Find(webhookTpl.Name)
			if !ok {
				t.Fatalf("expected %q rendered after scrolling down", webhookTpl.Name)
			}
			firstAfterScroll, ok := tt.Find(firstTpl.Name)
			if !ok || firstAfterScroll.Y >= firstRectBefore.Y-50 {
				t.Fatalf("expected list to have scrolled down (first row Y before=%.1f after=%.1f)", firstRectBefore.Y, firstAfterScroll.Y)
			}

			// Click a lower template row; the list must stay at its scrolled offset instead of jumping to the top.
			scrollBeforeClick := a.bots.tplListScroll.Y()
			if scrollBeforeClick <= 0 {
				t.Fatalf("expected tplListScroll.Y() > 0 after scrolling down, got %.1f", scrollBeforeClick)
			}
			if err := tt.Click(webhookTpl.Name); err != nil {
				t.Fatalf("click %q: %v", webhookTpl.Name, err)
			}
			tt.Frame()
			if a.bots.tplSelectedID != "webhook-ops" {
				t.Fatalf("expected tplSelectedID=webhook-ops, got %q", a.bots.tplSelectedID)
			}
			if got := a.bots.tplListScroll.Y(); got != scrollBeforeClick {
				t.Fatalf("expected tplListScroll.Y() preserved across click: before=%.1f after=%.1f", scrollBeforeClick, got)
			}

			webhookAfter, ok := tt.Find(webhookTpl.Name)
			if !ok {
				t.Fatalf("expected %q to remain in tree after click", webhookTpl.Name)
			}
			if diff := webhookAfter.Y - webhookBefore.Y; diff < -8 || diff > 8 {
				t.Fatalf("expected clicking template row to preserve scroll position: %q Y jumped from %.1f to %.1f", webhookTpl.Name, webhookBefore.Y, webhookAfter.Y)
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-templates-scrolled-click-"+tc.name+".png"), tt.Image())
			}

			// Clicking another lower template row must also keep the list scroll offset stable
			// while resetting the right detail pane scroll back to the top.
			if a.bots.tplDetailScroll.MaxY() > 0 {
				a.bots.tplDetailScroll.ScrollTo(0, a.bots.tplDetailScroll.MaxY())
				tt.Frame()
				if a.bots.tplDetailScroll.Y() <= 0 {
					t.Fatalf("expected tplDetailScroll to scroll down before switching template")
				}
			}
			ciBefore, ok := tt.Find(ciTpl.Name)
			if !ok {
				t.Fatalf("expected %q visible before second click", ciTpl.Name)
			}
			if err := tt.Click(ciTpl.Name); err != nil {
				t.Fatalf("click %q: %v", ciTpl.Name, err)
			}
			tt.Frame()
			if a.bots.tplSelectedID != "ci-failures" {
				t.Fatalf("expected tplSelectedID=ci-failures, got %q", a.bots.tplSelectedID)
			}
			if got := a.bots.tplListScroll.Y(); got != scrollBeforeClick {
				t.Fatalf("expected tplListScroll.Y() preserved across second click: before=%.1f after=%.1f", scrollBeforeClick, got)
			}
			if got := a.bots.tplDetailScroll.Y(); got != 0 {
				t.Fatalf("expected tplDetailScroll.Y() reset to 0 on new template selection, got %.1f", got)
			}
			ciAfter, ok := tt.Find(ciTpl.Name)
			if !ok {
				t.Fatalf("expected %q to remain in tree after click", ciTpl.Name)
			}
			if diff := ciAfter.Y - ciBefore.Y; diff < -8 || diff > 8 {
				t.Fatalf("expected second click to preserve scroll position: %q Y jumped from %.1f to %.1f", ciTpl.Name, ciBefore.Y, ciAfter.Y)
			}

			// Background bots updates while browsing must not reset the list scroll position either.
			a.markBots()
			tt.Frame()
			if got := a.bots.tplListScroll.Y(); got != scrollBeforeClick {
				t.Fatalf("expected background markBots to preserve tplListScroll.Y(): before=%.1f after=%.1f", scrollBeforeClick, got)
			}
			ciAfterBg, _ := tt.Find(ciTpl.Name)
			if diff := ciAfterBg.Y - ciAfter.Y; diff < -8 || diff > 8 {
				t.Fatalf("expected background markBots to preserve scroll position: Y changed from %.1f to %.1f", ciAfter.Y, ciAfterBg.Y)
			}

			// Switching categories should reset the list back to the top.
			if err := tt.Click(a.t("bots.tpl.catAll")); err != nil {
				t.Fatalf("click All category: %v", err)
			}
			tt.Frame()
			if err := tt.Click(a.t("bots.tpl.catWriting")); err != nil {
				t.Fatalf("click Writing category: %v", err)
			}
			tt.Frame()
			if a.bots.tplCategory != "writing" {
				t.Fatalf("expected writing category, got %q", a.bots.tplCategory)
			}
			if got := a.bots.tplListScroll.Y(); got != 0 {
				t.Fatalf("expected category switch to reset tplListScroll.Y() to 0, got %.1f", got)
			}
			writingTpl := findTpl("writing-editor")
			writingRect, ok := tt.Find(writingTpl.Name)
			if !ok {
				t.Fatalf("expected %q visible in writing category", writingTpl.Name)
			}
			if diff := writingRect.Y - firstRectBefore.Y; diff < -12 || diff > 12 {
				t.Fatalf("expected category switch to start at top of list (first row Y=%.1f, writing-editor Y=%.1f)", firstRectBefore.Y, writingRect.Y)
			}
		})
	}
}

func TestBotConnectorSetupURLsAndOAuthButtonGuard(t *testing.T) {
	cases := []struct {
		name   string
		dark   bool
		locale string
	}{
		{name: "light-zh", dark: false, locale: "zh-Hans"},
		{name: "dark-en", dark: true, locale: "en"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()

			var openedURLs []string
			a.openURLFunc = func(u string) { openedURLs = append(openedURLs, u) }

			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "Assistant", Provider: string(agent.ProviderClaude)})
			if err != nil {
				t.Fatal(err)
			}
			a.InitBotsManager(mgr)
			a.setActivePage("bots")
			a.openBotChat(bot.ID, bot.Chats[0].ID)
			a.openAddConnectorModal()
			tt.Advance(260 * time.Millisecond)

			// 1. Open Google Workspace via Email category -> shows official MCP setup URL, hides OAuth button while URL is empty.
			if err := tt.Click(a.t("bots.apps.cat.email")); err != nil {
				t.Fatalf("click Email category: %v", err)
			}
			tt.Frame()
			if err := tt.Click(a.t("bots.apps.addBtn") + " " + a.botConnectorName(bots.ConnectorGoogle)); err != nil {
				t.Fatalf("click Add Google Workspace: %v", err)
			}
			tt.Frame()

			const googleSetupURL = "https://developers.google.com/workspace/guides/configure-mcp-servers"
			if !tt.HasText(googleSetupURL) {
				t.Fatalf("expected Google Workspace setup URL %q in config subview", googleSetupURL)
			}
			if _, ok := tt.Find(a.t("bots.apps.oauthBtn")); ok {
				t.Fatalf("expected browser OAuth button hidden when MCP URL is empty")
			}

			// Clicking the setup URL opens the configuration page in the external browser.
			if err := tt.Click(googleSetupURL); err != nil {
				t.Fatalf("click Google setup URL: %v", err)
			}
			tt.Frame()
			if len(openedURLs) != 1 || openedURLs[0] != googleSetupURL {
				t.Fatalf("expected openedURLs=[%q], got %v", googleSetupURL, openedURLs)
			}

			// Typing an MCP URL reactively reveals the browser OAuth button.
			a.bots.connectorURL.Set("https://mcp.example.com/mcp")
			tt.Frame()
			if _, ok := tt.Find(a.t("bots.apps.oauthBtn")); !ok {
				t.Fatalf("expected browser OAuth button to appear after entering an MCP URL")
			}

			// 2. Return to catalog, filter Messaging, open Feishu -> shows Feishu Open Platform URL.
			if err := tt.Click(a.t("bots.apps.backToCatalog")); err != nil {
				t.Fatalf("back to catalog: %v", err)
			}
			tt.Frame()
			if err := tt.Click(a.t("bots.apps.cat.messaging")); err != nil {
				t.Fatalf("click Messaging category: %v", err)
			}
			tt.Frame()
			if err := tt.Click(a.t("bots.apps.addBtn") + " " + a.botConnectorName(bots.ConnectorFeishu)); err != nil {
				t.Fatalf("click Add Feishu: %v", err)
			}
			tt.Frame()
			const feishuSetupURL = "https://open.feishu.cn/app"
			if !tt.HasText(feishuSetupURL) {
				t.Fatalf("expected Feishu setup URL %q", feishuSetupURL)
			}
			if err := tt.Click(a.t("bots.apps.openSetupPage")); err != nil {
				t.Fatalf("click Open button on Feishu setup link: %v", err)
			}
			tt.Frame()
			if len(openedURLs) != 2 || openedURLs[1] != feishuSetupURL {
				t.Fatalf("expected second opened URL %q, got %v", feishuSetupURL, openedURLs)
			}
		})
	}
}

func TestBotConnectorCLIModeUI(t *testing.T) {
	cases := []struct {
		name   string
		dark   bool
		locale string
	}{
		{name: "light-zh", dark: false, locale: "zh-Hans"},
		{name: "dark-en", dark: true, locale: "en"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()

			var openedDocs []string
			a.openURLFunc = func(u string) { openedDocs = append(openedDocs, u) }
			a.probeConnectorCLIsFunc = func(_ context.Context, kind bots.ConnectorKind) []bots.ConnectorCLIStatus {
				specs := bots.ConnectorCLIsForKind(kind)
				out := make([]bots.ConnectorCLIStatus, 0, len(specs))
				for i, sp := range specs {
					st := bots.ConnectorCLIStatus{Spec: sp}
					switch i {
					case 0:
						st.Installed = true
						st.BinaryPath = "/usr/local/bin/" + sp.Binary
						st.Authenticated = true
						st.AccountHint = "demo@example.com"
					case 1:
						st.Installed = true
						st.BinaryPath = "/usr/local/bin/" + sp.Binary
					}
					out = append(out, st)
				}
				return out
			}

			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "Assistant", Provider: string(agent.ProviderClaude)})
			if err != nil {
				t.Fatal(err)
			}
			a.InitBotsManager(mgr)
			a.setActivePage("bots")
			a.openBotChat(bot.ID, bot.Chats[0].ID)
			a.openAddConnectorModal()
			tt.Advance(260 * time.Millisecond)

			waitCLIProbe := func() {
				t.Helper()
				// Drain the real background probe goroutine's postOnUI callback rather than
				// relying on a fixed synthetic tt.Advance window that can lose races on Windows CI.
				deadline := time.Now().Add(3 * time.Second)
				for a.bots.connectorCLIProbeBusy && time.Now().Before(deadline) {
					time.Sleep(2 * time.Millisecond)
					tt.Frame()
				}
				if a.bots.connectorCLIProbeBusy {
					t.Fatal("timed out waiting for connector CLI probe to settle")
				}
				tt.Frame()
			}

			// 1. Open Google Workspace -> verify official multi-MCP presets (Gmail, Calendar, Drive, etc.) can be multi-selected.
			if err := tt.Click(a.t("bots.apps.cat.email")); err != nil {
				t.Fatalf("click Email category: %v", err)
			}
			tt.Frame()
			if err := tt.Click(a.t("bots.apps.addBtn") + " " + a.botConnectorName(bots.ConnectorGoogle)); err != nil {
				t.Fatalf("click Add Google Workspace: %v", err)
			}
			waitCLIProbe()

			for _, presetLabel := range []string{"Gmail", "Google Calendar", "Google Drive"} {
				if err := tt.Click(presetLabel); err != nil {
					t.Fatalf("check Google MCP preset %q: %v", presetLabel, err)
				}
			}
			tt.Frame()
			// Set a shared default token and a separate per-endpoint override for Gmail.
			a.bots.connectorToken.Set("tok_google_shared")
			if sig := a.bots.connectorPresetTokens["https://gmailmcp.googleapis.com/mcp/v1"]; sig != nil {
				sig.Set("tok_google_gmail_separate")
			}
			tt.Frame()
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-connector-google-multi-mcp-"+tc.name+".png"), tt.Image())
			}
			if err := tt.Click(a.t("bots.apps.connectSave")); err != nil {
				t.Fatalf("save multi-MCP Google connector: %v", err)
			}
			tt.Frame()
			servers := mgr.ResolveMCPServers(bot.ID)
			if len(servers) != 3 {
				t.Fatalf("expected 3 Google MCP servers resolved (Gmail+Calendar+Drive), got %d (%+v)", len(servers), servers)
			}
			gmailHdrs, _ := servers[0]["headers"].(map[string]string)
			calHdrs, _ := servers[1]["headers"].(map[string]string)
			if gmailHdrs["Authorization"] != "Bearer tok_google_gmail_separate" || calHdrs["Authorization"] != "Bearer tok_google_shared" {
				t.Fatalf("expected separate Gmail token and shared Calendar token, got gmail=%+v cal=%+v", gmailHdrs, calHdrs)
			}

			// 2. Re-open Google Workspace -> switch to Local CLI mode and enable ALL 3 CLIs simultaneously (gws + gog + gcloud).
			if err := tt.Click(a.t("bots.apps.addedBtn") + " " + a.botConnectorName(bots.ConnectorGoogle)); err != nil {
				t.Fatalf("re-open Google Workspace: %v", err)
			}
			waitCLIProbe()
			if err := tt.Click(a.t("bots.apps.modeCLI")); err != nil {
				t.Fatalf("click Local CLI mode tab: %v", err)
			}
			tt.Frame()

			if !tt.HasText("Google Workspace CLI (gws)") || !tt.HasText("demo@example.com") {
				t.Fatalf("expected gws CLI status and account hint rendered")
			}
			if !tt.HasText("gogcli (gog)") || !tt.HasText("Google Cloud CLI (gcloud)") {
				t.Fatalf("expected gog and gcloud candidates rendered")
			}

			// gws is auto-checked as authenticated; check gog and gcloud as well so all 3 are enabled together.
			if err := tt.Click("gogcli (gog)"); err != nil {
				t.Fatalf("toggle gogcli checkbox: %v", err)
			}
			if err := tt.Click("Google Cloud CLI (gcloud)"); err != nil {
				t.Fatalf("toggle gcloud checkbox: %v", err)
			}
			tt.Advance(300 * time.Millisecond)
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-connector-google-multi-cli-"+tc.name+".png"), tt.Image())
			}
			if err := tt.Click(a.t("bots.apps.cliEnableBtn")); err != nil {
				t.Fatalf("click Use Local CLI: %v", err)
			}
			tt.Frame()

			updated := mgr.BotByID(bot.ID)
			var googleConn bots.ConnectorConfig
			for _, cn := range updated.Connectors {
				if cn.Kind == bots.ConnectorGoogle {
					googleConn = cn
				}
			}
			gotBins := bots.CLIBinariesFromConfig(googleConn)
			if !bots.IsCLIConnector(googleConn) || strings.Join(gotBins, ",") != "gws,gog,gcloud" {
				t.Fatalf("expected Google connector enabled in CLI mode with gws,gog,gcloud, got %+v (bins=%v)", googleConn, gotBins)
			}
			prompt := bots.BuildTurnPrompt(updated, "check my inbox", bots.TurnPromptOptions{Locale: tc.locale, IsFirstTurn: true, InputLabel: "User message:"})
			for _, want := range []string{"<connected_cli_tools>", "`gws`", "`gog`", "`gcloud`"} {
				if !strings.Contains(prompt, want) {
					t.Fatalf("expected first-turn prompt to inject %s, got %q", want, prompt)
				}
			}

			// 3. Also verify OAuth connector (Vercel) supports switching to Local CLI mode via advanced toggle.
			if err := tt.Click(a.t("bots.apps.cat.all")); err != nil {
				t.Fatalf("click All category: %v", err)
			}
			tt.Frame()
			if err := tt.Click(a.t("bots.apps.signInBtn") + " Vercel"); err != nil {
				t.Fatalf("click Sign in Vercel: %v", err)
			}
			waitCLIProbe()
			if err := tt.Click(a.t("bots.apps.advancedToggleCLI")); err != nil {
				t.Fatalf("click Manual URL / CLI mode on Vercel: %v", err)
			}
			tt.Frame()
			if err := tt.Click(a.t("bots.apps.modeCLI")); err != nil {
				t.Fatalf("click Local CLI tab on Vercel: %v", err)
			}
			tt.Frame()
			if err := tt.Click(a.t("bots.apps.cliEnableBtn")); err != nil {
				t.Fatalf("enable Vercel CLI mode: %v", err)
			}
			tt.Frame()
			if servers := mgr.ResolveMCPServers(bot.ID); len(servers) != 0 {
				t.Fatalf("expected 0 HTTP MCP servers when Vercel is in CLI mode, got %+v", servers)
			}
			_ = openedDocs
		})
	}
}

func TestBotEditors(t *testing.T) {
	for _, locale := range []string{"zh-Hans", "en"} {
		t.Run(locale, func(t *testing.T) {
			a, tt := newHeadlessApp(locale == "en", locale)
			defer a.Close()
			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			a.InitBotsManager(mgr)
			b, err := mgr.CreateBot(bots.CreateBotInput{Name: "Mock editor", Purpose: "Review mock reports", Provider: "claude"})
			if err != nil {
				t.Fatal(err)
			}
			a.openBotChat(b.ID, "")
			st := a.bots
			st.inspectorTab.Set(botInspMemory)
			tt.Frame()
			shot := func(name string) {
				if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
					savePNG(t, filepath.Join(dir, "bot-editor-"+name+"-"+locale+".png"), tt.Image())
				}
			}
			click := func(key string) {
				t.Helper()
				if err := tt.Click(a.t(key)); err != nil {
					t.Fatal(err)
				}
				tt.Advance(250 * time.Millisecond)
			}
			escape := func() {
				tt.Key(0, ui.KeyEscape)
				tt.Advance(250 * time.Millisecond)
			}
			st.soulDraft.Set("# Mock report\n\nReview the synthetic input and summarize each section.\n\n## Output\n\n- Title\n- Summary")
			tt.Frame()
			shot("inline")
			if box, ok := tt.Find("# SOUL.md"); !ok || box.H < 200 {
				t.Fatalf("inline editor too small or missing: %+v", box)
			}
			click("bots.expandEditor")
			if box, ok := tt.Find("# SOUL.md"); !ok || box.W < 750 || box.H < 500 {
				t.Fatalf("expanded editor too small or missing: %+v", box)
			}
			shot("expanded")
			tt.Resize(880, 580)
			if box, ok := tt.Find("# SOUL.md"); !ok || box.Y+box.H > 580 {
				t.Fatalf("expanded field clipped on resize: %+v", box)
			}
			tt.Resize(1320, 840)
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Type("mock draft")
			a.markBots()
			tt.Frame()
			if _, ok := tt.Find(a.t("bots.unsaved")); !ok {
				t.Fatal("missing unsaved indication")
			}
			escape()
			if st.soulDraft.Peek() != "mock draft" || b.Soul == "mock draft" {
				t.Fatal("collapse must retain the draft without saving")
			}
			tt.Key(ui.Cmd, ui.KeyS)
			if b.Soul != "mock draft" {
				t.Fatal("inline shortcut did not save SOUL")
			}
			st.memoryFileTab.Set(botMemHeartbeat)
			tt.Frame()
			click("bots.expandEditor")
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Type("mock heartbeat")
			tt.Key(ui.Cmd, ui.KeyS)
			if b.Heartbeat != "mock heartbeat" || b.Soul != "mock draft" {
				t.Fatal("expanded shortcut must save only HEARTBEAT")
			}
			if _, ok := tt.Find(a.t("bots.unsaved")); ok {
				t.Fatal("unsaved indication remained after save")
			}
			click("common.close")
			for _, tab := range []int{botMemAgents, botMemJSON} {
				st.memoryFileTab.Set(tab)
				tt.Frame()
				click("bots.expandEditor")
				if _, ok := tt.Find(a.t("common.save")); ok {
					t.Fatal("read-only file offered save")
				}
				escape()
			}
			st.memoryFileTab.Set(botMemMemory)
			tt.Frame()
			click("bots.addMemoryPlaceholder")
			tt.Type("one")
			tt.Key(0, ui.KeyEnter)
			tt.Type("two")
			if st.memory.draft.Peek() != "one\ntwo" {
				t.Fatal("memory entry must support multiple lines")
			}
			shot("memory")
			tt.Advance(5 * time.Second)
			tt.Resize(880, 580)
			for _, create := range []bool{true, false} {
				draft, open, action, name := st.autoPrompt, st.autoOpen, "bots.auto.saveBtn", "automation"
				if create {
					a.openCreateBotModal()
					draft, open, action, name = st.createPurpose, st.createOpen, "bots.modal.createBtn", "create"
				} else {
					a.openAutomationModal(nil)
				}
				draft.Set(strings.Repeat("sample text\n", 15))
				tt.Advance(250 * time.Millisecond)
				shot(name)
				if box, ok := tt.Find(a.t(action)); !ok || box.Y+box.H > 580 {
					t.Fatalf("%s footer outside small window: %+v", name, box)
				}
				click("bots.expandEditor")
				tt.Key(ui.Cmd, ui.KeyA)
				tt.Type("form draft")
				escape()
				if !open.Peek() || draft.Peek() != "form draft" {
					t.Fatalf("lost %s form or draft", name)
				}
				escape()
			}
		})
	}
}

func TestBotGoalExecutorRestrictions(t *testing.T) {
	fake := &fakeBotRunner{reply: "mock reply"}
	exec := bots.NewGoalExecutor(fake)
	for _, provider := range []string{"claude", "codex", "unknown"} {
		out, err := exec(context.Background(), &bots.Bot{ID: "mock", Provider: provider, PermissionMode: "Full access"}, "mock query", t.TempDir())
		if provider == "unknown" {
			if err == nil {
				t.Fatal("unknown provider accepted")
			}
			continue
		}
		req := fake.seenReq
		if err != nil || out != fake.reply || !req.GoalResearch || len(req.MCPServers) != 0 || len(req.Environment) != 0 || !req.WebSearch ||
			provider == "codex" && req.Mode != agent.ModeCodexReadOnly || provider == "claude" && req.Mode != agent.ModeClaudePlan {
			t.Fatal(req, out, err)
		}
	}
}

func TestBotGoalsHome(t *testing.T) {
	for _, tc := range []struct {
		dark   bool
		locale string
	}{{false, "zh-Hans"}, {true, "en"}} {
		t.Run(tc.locale, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()
			m, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			a.InitBotsManager(m)
			b, err := m.CreateBot(bots.CreateBotInput{Name: "Mock Scout", Provider: "codex"})
			if err != nil {
				t.Fatal(err)
			}
			if err := m.ChangeGoal(b.ID, bots.GoalChange{Action: "settings", Mode: "suggest", Limit: 2}); err != nil {
				t.Fatal(err)
			}
			a.openBotChat(b.ID, b.Chats[0].ID)
			tt.Frame()
			click := func(key string) {
				t.Helper()
				if err := tt.Click(a.t(key)); err != nil {
					t.Fatal(key, err)
				}
				tt.Frame()
			}
			click("bots.goals.new")
			a.bots.goals.draft.Set("Track releases of the mock toolkit")
			tt.Frame()
			click("bots.goals.settings")
			click("bots.goals.settings")
			if a.bots.goals.draft == nil || a.bots.goals.draft.Peek() != "Track releases of the mock toolkit" {
				t.Fatal("settings discarded goal draft")
			}
			click("bots.goals.create")
			frameUntil(t, tt, "create goal", func() bool { return len(m.GoalBoards()[b.ID].Goals) == 1 && a.bots.goals.draft == nil })
			tt.Frame()
			click("goal.pause")
			frameUntil(t, tt, "pause goal", func() bool { return m.GoalBoards()[b.ID].Goals[0].Status == "paused" })
			tt.Frame()
			click("goal.resume")
			frameUntil(t, tt, "resume goal", func() bool { return m.GoalBoards()[b.ID].Goals[0].Status == "active" })
			tt.Frame()
			click("bots.goals.settings")
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "goals-"+tc.locale+".png"), tt.Image())
			}
			click("bots.goals.auto")
			click("common.save")
			frameUntil(t, tt, "enable goal execution", func() bool { return m.GoalBoards()[b.ID].Mode == "auto" && a.bots.goals.mode == nil })
			if m.GoalBoards()[b.ID].Limit != 2 {
				t.Fatal("mode change reset daily limit")
			}
			done := make(chan struct{}, 1)
			m.SetOnDelivery(func(_ *bots.Bot, _, _, _ string) { done <- struct{}{} })
			m.SetGoalExecutor(func(context.Context, *bots.Bot, string, string) (string, error) {
				return `{"plan":"Compare releases","progress":"Reviewed test feed","reflection":"Check primary sources","next":"Verify mock release","finding":"New synthetic release","proposal":"Track the mock changelog"}`, nil
			})
			if m.Scheduler().EvaluateAt(time.Date(2030, 5, 2, 8, 0, 0, 0, time.UTC)) != 1 {
				t.Fatal("expected one goal turn")
			}
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("no goal update")
			}
			tt.Frame()
			click("bots.goals.journal")
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "journal-"+tc.locale+".png"), tt.Image())
			}
			click("bots.goals.adopt")
			if a.bots.goals.draft.Peek() != "Track the mock changelog" || len(m.GoalBoards()[b.ID].Goals) != 1 {
				t.Fatal("new objective needs owner review")
			}
			click("common.cancel")
			peer, err := m.CreateBot(bots.CreateBotInput{Name: "mock-peer", Provider: "codex"})
			if err != nil {
				t.Fatal(err)
			}
			g := m.GoalBoards()[b.ID].Goals[0]
			if err := m.ChangeGoal(b.ID, bots.GoalChange{Action: "edit", ID: g.ID, Objective: g.Objective, Helper: peer.ID}); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			click("approval.edit")
			if err := m.DeleteBot(peer.ID); err != nil {
				t.Fatal(err)
			}
			a.bots.goals.draft.Set("Updated mock objective")
			tt.Frame()
			click("common.save")
			frameUntil(t, tt, "save after removing helper", func() bool {
				edited := m.GoalBoards()[b.ID].Goals[0]
				return edited.Objective == "Updated mock objective" && edited.Helper == "" && a.bots.goals.draft == nil
			})
		})
	}
}

func TestBotChatQuestions(t *testing.T) {
	for _, locale := range []string{"en", "zh-Hans"} {
		t.Run(locale, func(t *testing.T) {
			a, tt := newHeadlessApp(locale == "zh-Hans", locale)
			defer a.Close()
			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			a.InitBotsManager(mgr)
			b, err := mgr.CreateBot(bots.CreateBotInput{Name: "Mock Scout", Provider: "pi", PermissionMode: "Full access"})
			if err != nil {
				t.Fatal(err)
			}
			id := b.Chats[0].ID
			other, err := mgr.CreateChat(b.ID, "Other chat")
			if err != nil {
				t.Fatal(err)
			}
			events := make(streamRunner, 1)
			done := make(chan struct{})
			a.Runner = zcodeTestRunnerFunc(func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
				events <- emit
				return agent.NewRunHandle(func() {}, done), nil
			})
			a.openBotChat(b.ID, id)
			a.startBotChatTurn(b, id, "Ask me")
			emit := events.awaitStart(t)
			defer func() {
				close(done)
				frameUntil(t, tt, "bot exit", func() bool { return !a.isBotRunActive(a.botRunKey(botViewChat, b.ID+":"+id)) })
			}()
			emit(agent.Event{Kind: agent.EventToolStart, ToolLabel: "ask_user_question"})
			tt.Frame()
			ask := func(q agent.QuestionItem) *captureQuestionReply {
				t.Helper()
				r := &captureQuestionReply{pending: true}
				emit(agent.Event{Kind: agent.EventQuestions, QuestionRequest: r, Questions: []agent.QuestionItem{q}})
				tt.Frame()
				tt.Advance(220 * time.Millisecond)
				if !tt.HasText(q.Prompt) || !r.Pending() {
					t.Fatalf("missing pending question %q", q.Prompt)
				}
				return r
			}
			const prompt = "Choose a color"
			choice := ask(agent.QuestionItem{
				Prompt: prompt, Required: true, HasOther: true,
				Options: []agent.QuestionOption{{Number: 1, Label: "Red"}, {Number: 2, Label: "Blue"}},
			})
			if err := tt.Click("2. Blue"); err != nil {
				t.Fatal(err)
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bot-question-"+locale+".png"), tt.Image())
			}
			a.openBotChat(b.ID, other.ID)
			tt.Frame()
			if tt.HasText(prompt) {
				t.Fatal("question leaked to another chat")
			}
			a.openBotChat(b.ID, id)
			tt.Frame()
			if err := tt.Click(a.t("chat.questionSubmit")); err != nil {
				t.Fatal(err)
			}
			if choice.Pending() || len(choice.answers) != 1 || len(choice.answers[0].Selected) != 1 || choice.answers[0].Selected[0] != 1 {
				t.Fatalf("wrong reply: %+v", choice)
			}
			edit := ask(agent.QuestionItem{
				Prompt: "Edit note", Required: true,
				TextInput: &agent.QuestionTextInput{Multiline: true, Prefill: "  sample\n"},
			})
			if err := tt.Click(a.t("chat.questionSubmit")); err != nil {
				t.Fatal(err)
			}
			if len(edit.answers) != 1 || edit.answers[0].Other != "  sample\n" {
				t.Fatalf("wrong text reply: %+v", edit)
			}
			skip := ask(agent.QuestionItem{Prompt: "Optional note", TextInput: &agent.QuestionTextInput{}})
			if err := tt.Click(a.t("rename.cancel")); err != nil {
				t.Fatal(err)
			}
			if skip.Pending() || skip.answers != nil || tt.HasText("Optional note") {
				t.Fatal("cancel did not dismiss the request")
			}
			expired := ask(agent.QuestionItem{Prompt: "Expired note", TextInput: &agent.QuestionTextInput{}})
			expired.pending = false
			emit(agent.Event{Kind: agent.EventQuestions})
			tt.Frame()
			if tt.HasText("Expired note") {
				t.Fatal("withdrawn question still visible")
			}
			empty := &captureQuestionReply{pending: true}
			emit(agent.Event{Kind: agent.EventQuestions, QuestionRequest: empty})
			tt.Frame()
			if empty.Pending() || empty.answers != nil {
				t.Fatal("empty question must be declined")
			}
		})
	}
}

func TestBotAutomationDeclinesQuestions(t *testing.T) {
	a, _ := newHeadlessApp(false, "en")
	defer a.Close()
	reply := &captureQuestionReply{pending: true}
	a.Runner = zcodeTestRunnerFunc(func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		emit(agent.Event{Kind: agent.EventQuestions, Questions: []agent.QuestionItem{{Prompt: "Choose"}}, QuestionRequest: reply})
		done := make(chan struct{})
		close(done)
		return agent.NewRunHandle(func() {}, done), nil
	})
	_, err := a.newDesktopBotExecutor()(t.Context(), &bots.Bot{ID: "mock", Provider: "pi"}, "test", t.TempDir())
	if err != nil || reply.Pending() || reply.answers != nil {
		t.Fatalf("expected cancellation, got %+v, %v", reply, err)
	}
}

func TestBotAsyncQuestions(t *testing.T) {
	for _, mode := range []string{"during", "after", "skip", "stop", "reset", "other-chat", "worker", "group", "busy"} {
		t.Run(mode, func(t *testing.T) {
			a, tt := newHeadlessApp(mode == "after", "en")
			defer a.Close()
			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			a.InitBotsManager(mgr)
			b, err := mgr.CreateBot(bots.CreateBotInput{Name: "Mock", Provider: "codex"})
			if err != nil {
				t.Fatal(err)
			}
			if err := mgr.ToggleUpkeep(b.ID, "auto_memory"); err != nil {
				t.Fatal(err)
			}
			id := b.Chats[0].ID
			key := a.botRunKey(botViewChat, b.ID+":"+id)
			events := make(streamRunner, 3)
			requests := make(chan agent.RunRequest, 3)
			done := make(chan struct{})
			a.Runner = zcodeTestRunnerFunc(func(ctx context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
				requests <- req
				events <- emit
				return agent.NewRunHandle(func() {}, done), nil
			})
			threadID := "bot::" + b.ID + "::" + id
			switch mode {
			case "worker":
				worker, err := mgr.RegisterWorker(b.ID, bots.BotWorker{ChatID: id, Title: "Mock worker", WorktreePath: t.TempDir()})
				if err != nil {
					t.Fatal(err)
				}
				key = a.botRunKey(botViewWorker, worker.ID)
				threadID = "bot-wk::" + b.ID + "::" + worker.ID
				a.openBotWorker(b.ID, worker.ID)
				a.startBotWorkerTurn(b, worker.ID, "Ask")
			case "group":
				other, err := mgr.CreateBot(bots.CreateBotInput{Name: "Another", Provider: "codex"})
				if err != nil {
					t.Fatal(err)
				}
				g, err := mgr.CreateGroup("Team", []string{other.ID, b.ID}, "mention")
				if err != nil {
					t.Fatal(err)
				}
				key = a.botRunKey(botViewGroup, g.ID+":"+b.ID)
				threadID = "bot-grp::" + g.ID + "::" + b.ID
				a.openBotGroup(g.ID)
				a.startBotGroupTurn(g.ID, "@Mock Ask")
			default:
				a.openBotChat(b.ID, id)
				a.startBotChatTurn(b, id, "Ask")
			}
			emit := events.awaitStart(t)
			<-requests
			defer func() {
				select {
				case <-done:
				default:
					close(done)
				}
				frameUntil(t, tt, "exit", func() bool { return !a.isBotRunActive(key) })
			}()
			q := mockAsyncQuestion()
			emit(agent.Event{Kind: agent.EventSession, SessionID: "mock-session"})
			emit(agent.Event{Kind: agent.EventText, Text: "Preview ready.\n\n" + q.Text})
			emit(q)
			emit(agent.Event{Kind: agent.EventText, Text: "\n\nStill working."})
			tt.Frame()
			tt.Advance(220 * time.Millisecond)
			if !tt.HasText(a.t("chat.questionSkip")) || strings.Count(strings.Join(tt.Texts(), "\n"), "Which shape?") != 1 || !tt.HasText("Still working.") {
				t.Fatal("expected one optional question with surrounding text")
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bot-async-"+mode+".png"), tt.Image())
			}
			finish := func() {
				emit(agent.Event{Kind: agent.EventDone})
				close(done)
				frameUntil(t, tt, "completion", func() bool { return !a.isBotRunActive(key) })
				tt.Frame()
			}
			if mode == "after" || mode == "busy" {
				finish()
			}
			if mode == "busy" {
				done = make(chan struct{})
				a.startBotChatTurn(b, id, "Next")
				emit = events.awaitStart(t)
				<-requests
				tt.Frame()
			}
			if mode == "skip" {
				if err := tt.Click(a.t("chat.questionSkip")); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := tt.Click("2. Square"); err != nil {
					t.Fatal(err)
				}
				if err := tt.Click(a.t("chat.questionSubmit")); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "busy" {
				if !tt.HasText(a.t("chat.questionSkip")) || !a.isBotRunActive(key) {
					t.Fatal("lost the reply while another turn was active")
				}
				finish()
				if err := tt.Click(a.t("chat.questionSubmit")); err != nil {
					t.Fatal(err)
				}
			} else if mode != "after" {
				if !a.isBotRunActive(key) || len(requests) > 0 {
					t.Fatal("response interrupted active turn")
				}
				if mode == "reset" {
					if err := mgr.ResetChatSession(b.ID, id, false); err != nil {
						t.Fatal(err)
					}
				}
				if mode == "other-chat" {
					ch, err := mgr.CreateChat(b.ID, "Other")
					if err != nil {
						t.Fatal(err)
					}
					a.openBotChat(b.ID, ch.ID)
				}
				if mode == "stop" {
					a.cancelBotRun(key)
				}
				finish()
			}
			if mode == "skip" || mode == "stop" || mode == "reset" {
				if tt.HasText(a.t("chat.questionSkip")) || len(requests) > 0 {
					t.Fatal("unexpected follow-up")
				}
				return
			}
			frameUntil(t, tt, "follow-up", func() bool { return len(requests) > 0 })
			req := <-requests
			if req.Prompt != "> Which shape?\n\nSquare" || req.SessionID != "mock-session" || req.ThreadID != threadID {
				t.Fatal("incorrect follow-up", req.Prompt, req.SessionID, req.ThreadID)
			}
		})
	}
}

func TestBotWorkspaceModes(t *testing.T) {
	a, tt := newHeadlessApp(false, "en")
	defer a.Close()
	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	a.InitBotsManager(mgr)
	b, err := mgr.CreateBot(bots.CreateBotInput{Name: "Sample", TemplateID: "standup-digest", Provider: "opencode", OwnerName: "Owner"})
	if err != nil {
		t.Fatal(err)
	}
	a.openBotChat(b.ID, b.Chats[0].ID)
	tt.Frame()
	dir := mgr.Store().BotDir(b.Slug)
	catalog := a.workspaceCatalog(modelCatalogKey{ProviderOpenCode, dir}, a.CLIStatus[agent.ProviderOpenCode])
	catalog.modes = []agent.PermissionOption{{ID: "yolo", Label: "Sample mode"}, {ID: "plan", Label: "Review"}}
	a.openBotPermPicker(b.ID, false, ui.Rect{X: 100, Y: 100})
	tt.Advance(250 * time.Millisecond)
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "bot-modes.png"), tt.Image())
	}
	if err := tt.Click("Sample mode"); err != nil {
		t.Fatal(err)
	}
	raw := mgr.BotByID(b.ID).PermissionMode
	if got := bots.ParsePermissionMode(agent.ProviderOpenCode, raw); got != "opencode:yolo" {
		t.Fatalf("bot mode=%q from %q", got, raw)
	}
	if bots.ParsePermissionMode(agent.ProviderMiMoCode, raw) != agent.ModeMiMoCodeBuild {
		t.Fatal("mode leaked to a different provider")
	}
}

func TestBlockedSenderApproval(t *testing.T) {
	for _, locale := range []string{"en", "zh-Hans"} {
		t.Run(locale, func(t *testing.T) {
			a, tt := newHeadlessApp(locale == "en", locale)
			defer a.Close()
			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			a.InitBotsManager(mgr)
			b, err := mgr.CreateBot(bots.CreateBotInput{Name: "Synthetic"})
			if err != nil {
				t.Fatal(err)
			}
			_, err = mgr.ConfigureConnector(b.ID, bots.ConnectorConfig{Kind: bots.ConnectorFeishu, Enabled: true}, "")
			if err != nil {
				t.Fatal(err)
			}
			ev := bots.InboundEvent{BotID: b.ID, Connector: bots.ConnectorFeishu, SenderName: "mock", SenderID: "ou_synthetic", ChannelLabel: "Feishu", ExternalKey: "feishu:synthetic"}
			if _, err = mgr.HandleInbound(t.Context(), ev); err != bots.ErrUnauthorizedSender {
				t.Fatal(err)
			}
			a.openBotChat(b.ID, b.Chats[0].ID)
			a.resident = &residentDesktop{}
			a.applyResidentStatus(remote.SyncStatus{ConnectorStatus: map[string]string{b.ID + ":feishu": "missingSecret"}})
			defer func() { a.resident = nil }()
			a.bots.inspectorTab.Set(botInspConnectors)
			tt.Advance(300 * time.Millisecond)
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-approval-"+locale+".png"), tt.Image())
			}
			if _, ok := tt.Find(a.t("bots.connection.missingSecret")); !ok {
				t.Fatal("missing credential not shown")
			}
			if _, ok := tt.Find(shortenLocalDisplayPath(mgr.Store().BotDir(b.Slug), "")); !ok {
				t.Fatal("inspector does not show the active bot directory")
			}
			if err := tt.Click(a.t("bots.allowSender")); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if _, ok := bots.CheckSender(mgr.BotByID(b.ID), "feishu", ev.SenderID, ""); !ok {
				t.Fatal("sender not approved")
			}
			if _, ok := bots.CheckSender(mgr.BotByID(b.ID), "telegram", ev.SenderID, "mock"); ok {
				t.Fatal("grant leaked across channels")
			}
			if _, ok := tt.Find(a.t("bots.allowSender")); ok {
				t.Fatal("duplicate approval offered")
			}
		})
	}
}

func TestChannelOfferStatus(t *testing.T) {
	for _, locale := range []string{"en", "zh-Hans"} {
		t.Run(locale, func(t *testing.T) {
			a, tt := newHeadlessApp(locale == "en", locale)
			defer a.Close()
			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			a.InitBotsManager(mgr)
			b, _, err := mgr.ImportFromDir("orca", t.TempDir(), "Owner", "mock", "")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := mgr.ConfigureConnector(b.ID, bots.ConnectorConfig{Kind: bots.ConnectorFeishu, Enabled: true}, ""); err != nil {
				t.Fatal(err)
			}
			a.resident = &residentDesktop{}
			defer func() { a.resident = nil }()
			a.openBotChat(b.ID, b.Chats[0].ID)
			count := len(b.Chats[0].Messages)
			name := a.botConnectorName(bots.ConnectorFeishu)
			for _, state := range []string{"missingSecret", "connected", "retrying"} {
				a.applyResidentStatus(remote.SyncStatus{ConnectorStatus: map[string]string{b.ID + ":feishu": state}})
				tt.Advance(300 * time.Millisecond)
				label := "bots.offer.connectBtn"
				if state == "connected" {
					label = "bots.offer.connectedLabel"
				}
				if _, ok := tt.Find(a.tf(label, map[string]any{"name": name})); !ok {
					t.Errorf("wrong offer action for %s", state)
				}
				_, already, err := mgr.OfferConnector(b.ID, "", bots.ConnectorFeishu, "")
				if len(b.Chats[0].Messages) != count {
					t.Error("duplicated imported offer")
				}
				if err != nil || already != (state == "connected") {
					t.Errorf("desktop manager %s: already=%v err=%v", state, already, err)
				}
			}
		})
	}
}

func TestDesktopBotGroupChatApprovalFlow(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{name: "light", dark: false},
		{name: "dark", dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, "en")
			defer a.Close()

			hs := ensureEngineOwnedHookServer(t, a)

			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			a.InitBotsManager(mgr)
			b, err := mgr.CreateBot(bots.CreateBotInput{
				Name:           "Guard",
				Provider:       "claude",
				PermissionMode: "Ask for approval",
			})
			if err != nil {
				t.Fatal(err)
			}
			grp, err := mgr.CreateGroup("Team", []string{b.ID}, "mention")
			if err != nil {
				t.Fatal(err)
			}

			reqCh := make(chan agent.RunRequest, 1)
			decCh := make(chan agent.ApprovalDecision, 1)
			done := make(chan struct{})
			a.Runner = zcodeTestRunnerFunc(func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
				reqCh <- req
				resolved := make(chan agent.ApprovalDecision, 1)
				handle := agent.NewInteractiveRunHandle(func() {}, done, func(_ string, dec agent.ApprovalDecision) bool {
					resolved <- dec
					return true
				})
				go func() {
					defer close(done)
					onEvent(agent.Event{
						Kind:             agent.EventApproval,
						ApprovalID:       "grp-ap-1",
						ApprovalHeadline: "Run git push origin feat/team",
						ApprovalParams: []agent.ApprovalParam{
							{Key: "Tool", Value: "Bash"},
							{Key: "Command", Value: "git push origin feat/team"},
						},
					})
					select {
					case dec := <-resolved:
						decCh <- dec
						onEvent(agent.Event{Kind: agent.EventText, Text: "Pushed after group approval."})
						onEvent(agent.Event{Kind: agent.EventDone})
					case <-ctx.Done():
					}
				}()
				return handle, nil
			})

			a.openBotGroup(grp.ID)
			a.startBotGroupTurn(grp.ID, "@Guard Push branch")

			var seenReq agent.RunRequest
			select {
			case seenReq = <-reqCh:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for group turn request")
			}
			wantThreadID := "bot-grp::" + grp.ID + "::" + b.ID
			if seenReq.ThreadID != wantThreadID {
				t.Fatalf("ThreadID = %q, want %q", seenReq.ThreadID, wantThreadID)
			}
			if seenReq.HookURL == "" {
				t.Fatal("expected group turn RunRequest.HookURL to be populated")
			}
			if want := hs.ThreadURLFor(string(agent.ProviderClaude), wantThreadID); seenReq.HookURL != want {
				t.Fatalf("group turn HookURL = %q, want host/registry hook URL %q", seenReq.HookURL, want)
			}

			// Wait for the Needs-You approval item to be created instead of silently denied.
			frameUntil(t, tt, "group approval item", func() bool {
				cur := mgr.BotByID(b.ID)
				return cur != nil && len(cur.Items) > 0
			})
			select {
			case dec := <-decCh:
				t.Fatalf("group approval resolved prematurely with %v before user clicked", dec)
			default:
			}

			tt.Frame()
			if err := tt.Click(a.t("bots.hook.allow")); err != nil {
				t.Fatalf("expected inline approval Allow button in group chat: %v", err)
			}
			tt.Frame()
			select {
			case dec := <-decCh:
				if dec != agent.ApprovalAllowOnce {
					t.Fatalf("decision = %v, want ApprovalAllowOnce", dec)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for group approval decision")
			}
			<-done

			// Also verify blocking HookServer PreToolUse?wait=1 with bot-grp::<groupID>::<botID>.
			hookRespCh := make(chan string, 1)
			hookErrCh := make(chan error, 1)
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, hs.ThreadURL(wantThreadID)+"?wait=1", strings.NewReader(`{"hook_event_name":"PreToolUse","tool_name":"Bash","command":"git push --dry-run"}`))
				if err != nil {
					hookErrCh <- err
					return
				}
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					hookErrCh <- err
					return
				}
				defer resp.Body.Close()
				body, _ := io.ReadAll(resp.Body)
				hookRespCh <- string(body)
			}()

			frameUntil(t, tt, "group hook item", func() bool {
				cur := mgr.BotByID(b.ID)
				if cur == nil {
					return false
				}
				for _, it := range cur.Items {
					if it.Resolved == "" && it.Status == bots.ItemNeedsYou && strings.Contains(it.Detail, "git push --dry-run") {
						return true
					}
				}
				return false
			})
			for _, it := range mgr.BotByID(b.ID).Items {
				if it.Resolved == "" && strings.Contains(it.Detail, "git push --dry-run") {
					a.resolveBotItem(mgr.BotByID(b.ID), it, a.t("bots.hook.allow"))
					break
				}
			}
			select {
			case err := <-hookErrCh:
				t.Fatalf("group hook request failed: %v", err)
			case body := <-hookRespCh:
				if !strings.Contains(body, `"approve"`) {
					t.Fatalf("group hook response = %q, want approve", body)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("group hook PreToolUse?wait=1 deadlocked")
			}
		})
	}
}

func TestDesktopBotAutoAllowsNonClaudeModesAndRejectsCustomOpenCodeYolo(t *testing.T) {
	providers := []string{"codex", "opencode", "hermes", "zcode", "droid", "kimi", "antigravity"}

	// 1. Unattended desktop executor (newDesktopBotExecutor)
	for _, provName := range providers {
		for _, perm := range []string{"Full access", "Approve for me"} {
			t.Run("unattended/"+provName+"/"+perm, func(t *testing.T) {
				a := &App{BotsDir: t.TempDir()}
				a.DisableLiveTerminal()
				mgr, err := bots.NewManager(a.BotsDir, bots.NewMemorySecretStore())
				if err != nil {
					t.Fatal(err)
				}
				a.InitBotsManager(mgr)
				var got agent.ApprovalDecision
				a.Runner = zcodeTestRunnerFunc(func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
					done := make(chan struct{})
					decCh := make(chan agent.ApprovalDecision, 1)
					handle := agent.NewInteractiveRunHandle(func() {}, done, func(_ string, dec agent.ApprovalDecision) bool {
						decCh <- dec
						return true
					})
					go func() {
						defer close(done)
						onEvent(agent.Event{
							Kind:             agent.EventApproval,
							ApprovalID:       "ap-unattended",
							ApprovalHeadline: "Run rm -rf ./dist",
							ApprovalParams:   []agent.ApprovalParam{{Key: "Command", Value: "rm -rf ./dist"}},
						})
						select {
						case got = <-decCh:
							onEvent(agent.Event{Kind: agent.EventText, Text: "ok"})
						case <-ctx.Done():
						}
					}()
					return handle, nil
				})
				exec := a.newDesktopBotExecutor()
				_, err = exec(t.Context(), &bots.Bot{
					ID:             "bot-un",
					Name:           "Auto",
					Provider:       provName,
					PermissionMode: perm,
				}, "Run job", t.TempDir())
				if err != nil {
					t.Fatalf("executor error: %v", err)
				}
				if got != agent.ApprovalAllowOnce {
					t.Fatalf("unattended %s (%s): decision = %v, want ApprovalAllowOnce", provName, perm, got)
				}
			})
		}
	}

	// Custom OpenCode agent named "opencode:yolo" must NOT auto-allow in unattended executor.
	t.Run("unattended/opencode/opencode:yolo-denies", func(t *testing.T) {
		a := &App{BotsDir: t.TempDir()}
		a.DisableLiveTerminal()
		mgr, err := bots.NewManager(a.BotsDir, bots.NewMemorySecretStore())
		if err != nil {
			t.Fatal(err)
		}
		a.InitBotsManager(mgr)
		var got agent.ApprovalDecision
		a.Runner = zcodeTestRunnerFunc(func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
			done := make(chan struct{})
			decCh := make(chan agent.ApprovalDecision, 1)
			handle := agent.NewInteractiveRunHandle(func() {}, done, func(_ string, dec agent.ApprovalDecision) bool {
				decCh <- dec
				return true
			})
			go func() {
				defer close(done)
				onEvent(agent.Event{Kind: agent.EventApproval, ApprovalID: "ap-yolo", ApprovalHeadline: "Run rm -rf ./dist"})
				select {
				case got = <-decCh:
					onEvent(agent.Event{Kind: agent.EventText, Text: "denied"})
				case <-ctx.Done():
				}
			}()
			return handle, nil
		})
		exec := a.newDesktopBotExecutor()
		_, err = exec(t.Context(), &bots.Bot{ID: "bot-oc", Name: "OC", Provider: "opencode", PermissionMode: "opencode:yolo"}, "Run job", t.TempDir())
		if err != nil {
			t.Fatalf("executor error: %v", err)
		}
		if got != agent.ApprovalDeny {
			t.Fatalf("opencode:yolo unattended decision = %v, want ApprovalDeny", got)
		}
	})

	// 2. Interactive desktop runner (startBotChatTurn / runBotStream)
	for _, provName := range providers {
		for _, perm := range []string{"Full access", "Approve for me"} {
			t.Run("interactive/"+provName+"/"+perm, func(t *testing.T) {
				a := &App{BotsDir: t.TempDir()}
				a.DisableLiveTerminal()
				mgr, err := bots.NewManager(a.BotsDir, bots.NewMemorySecretStore())
				if err != nil {
					t.Fatal(err)
				}
				a.InitBotsManager(mgr)
				b, err := mgr.CreateBot(bots.CreateBotInput{
					Name:           "Inter-" + provName,
					Provider:       provName,
					PermissionMode: perm,
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := mgr.ToggleUpkeep(b.ID, "auto_memory"); err != nil {
					t.Fatal(err)
				}
				decCh := make(chan agent.ApprovalDecision, 1)
				firstDone := make(chan struct{})
				a.Runner = zcodeTestRunnerFunc(func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
					done := make(chan struct{})
					resolved := make(chan agent.ApprovalDecision, 1)
					handle := agent.NewInteractiveRunHandle(func() {}, done, func(_ string, dec agent.ApprovalDecision) bool {
						resolved <- dec
						return true
					})
					go func() {
						defer close(done)
						defer close(firstDone)
						onEvent(agent.Event{
							Kind:             agent.EventApproval,
							ApprovalID:       "ap-inter",
							ApprovalHeadline: "Run rm -rf ./dist",
							ApprovalParams:   []agent.ApprovalParam{{Key: "Command", Value: "rm -rf ./dist"}},
						})
						select {
						case dec := <-resolved:
							decCh <- dec
							onEvent(agent.Event{Kind: agent.EventDone})
						case <-ctx.Done():
						}
					}()
					return handle, nil
				})
				runKey := a.botRunKey(botViewChat, b.ID+":"+b.Chats[0].ID)
				a.startBotChatTurn(b, b.Chats[0].ID, "Run")
				select {
				case dec := <-decCh:
					if dec != agent.ApprovalAllowOnce {
						t.Fatalf("interactive %s (%s) decision = %v, want ApprovalAllowOnce", provName, perm, dec)
					}
				case <-time.After(2 * time.Second):
					t.Fatalf("interactive %s (%s) stalled waiting for approval card", provName, perm)
				}
				<-firstDone
				waitDeadline := time.Now().Add(2 * time.Second)
				for a.isBotRunActive(runKey) && time.Now().Before(waitDeadline) {
					time.Sleep(5 * time.Millisecond)
				}
				if len(mgr.BotByID(b.ID).Items) != 0 {
					t.Fatalf("interactive %s (%s) unexpectedly created Needs-You item", provName, perm)
				}
			})
		}
	}

	// Custom OpenCode agent named "opencode:yolo" must NOT auto-allow in interactive runner.
	t.Run("interactive/opencode/opencode:yolo-prompts", func(t *testing.T) {
		a := &App{BotsDir: t.TempDir()}
		a.DisableLiveTerminal()
		mgr, err := bots.NewManager(a.BotsDir, bots.NewMemorySecretStore())
		if err != nil {
			t.Fatal(err)
		}
		a.InitBotsManager(mgr)
		b, err := mgr.CreateBot(bots.CreateBotInput{
			Name:           "CustomOC",
			Provider:       "opencode",
			PermissionMode: "opencode:yolo",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := mgr.ToggleUpkeep(b.ID, "auto_memory"); err != nil {
			t.Fatal(err)
		}
		decCh := make(chan agent.ApprovalDecision, 1)
		firstDone := make(chan struct{})
		a.Runner = zcodeTestRunnerFunc(func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
			done := make(chan struct{})
			resolved := make(chan agent.ApprovalDecision, 1)
			handle := agent.NewInteractiveRunHandle(func() {}, done, func(_ string, dec agent.ApprovalDecision) bool {
				resolved <- dec
				return true
			})
			go func() {
				defer close(done)
				defer close(firstDone)
				onEvent(agent.Event{Kind: agent.EventApproval, ApprovalID: "ap-oc-yolo", ApprovalHeadline: "Run rm -rf ./dist"})
				select {
				case dec := <-resolved:
					decCh <- dec
					onEvent(agent.Event{Kind: agent.EventDone})
				case <-ctx.Done():
				}
			}()
			return handle, nil
		})
		runKey := a.botRunKey(botViewChat, b.ID+":"+b.Chats[0].ID)
		a.startBotChatTurn(b, b.Chats[0].ID, "Run")
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if cur := mgr.BotByID(b.ID); cur != nil && len(cur.Items) > 0 {
				a.resolveBotItem(cur, cur.Items[0], a.t("bots.hook.deny"))
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		select {
		case dec := <-decCh:
			if dec != agent.ApprovalDeny {
				t.Fatalf("opencode:yolo interactive decision = %v, want ApprovalDeny", dec)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("expected opencode:yolo to create Needs-You approval card")
		}
		<-firstDone
		waitDeadline := time.Now().Add(2 * time.Second)
		for a.isBotRunActive(runKey) && time.Now().Before(waitDeadline) {
			time.Sleep(5 * time.Millisecond)
		}
	})
}

func TestHookPreToolUseBlockingDeadlocksFixed(t *testing.T) {
	postHook := func(t *testing.T, url, payload string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("blocking hook request deadlocked or failed for %s: %v", url, err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return string(body)
	}

	// 1. App.handleHookEvent early returns (no thread/active thread, and non-empty SessionToken)
	t.Run("app-handleHookEvent-early-returns", func(t *testing.T) {
		a := &App{}
		a.DisableLiveTerminal()
		defer a.Close()
		hs := ensureEngineOwnedHookServer(t, a)

		if got := postHook(t, hs.ThreadURL("missing-thread")+"?wait=1", `{"hook_event_name":"PreToolUse","tool_name":"Bash","command":"echo hi"}`); !strings.Contains(got, `"deny"`) {
			t.Fatalf("missing thread response = %q, want deny", got)
		}
		if got := postHook(t, hs.ThreadURL("tui-thread")+"?wait=1&tui=tok-1", `{"hook_event_name":"PreToolUse","tool_name":"Bash","command":"echo hi"}`); !strings.Contains(got, `"deny"`) {
			t.Fatalf("session token response = %q, want deny", got)
		}
	})

	// 2. handleBotHookPreToolUse early return when Bots manager cannot be initialized (mgr == nil)
	t.Run("bot-hook-nil-manager", func(t *testing.T) {
		blocker := filepath.Join(t.TempDir(), "not-a-dir")
		if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		a := &App{BotsDir: blocker}
		a.DisableLiveTerminal()
		defer a.Close()
		hs := ensureEngineOwnedHookServer(t, a)

		if got := postHook(t, hs.ThreadURL("bot::any::chat")+"?wait=1", `{"hook_event_name":"PreToolUse","tool_name":"Bash","command":"echo hi"}`); !strings.Contains(got, `"deny"`) {
			t.Fatalf("nil manager response = %q, want deny", got)
		}
	})

	// 3. handleBotHookPreToolUse malformed threadID, unknown bot, CreateItem failure, and unattended "auto" runs
	t.Run("bot-hook-early-returns-and-unattended-auto", func(t *testing.T) {
		botsDir := t.TempDir()
		a := &App{BotsDir: botsDir}
		a.DisableLiveTerminal()
		mgr, err := bots.NewManager(botsDir, bots.NewMemorySecretStore())
		if err != nil {
			t.Fatal(err)
		}
		a.InitBotsManager(mgr)
		defer a.Close()
		hs := ensureEngineOwnedHookServer(t, a)

		askBot, err := mgr.CreateBot(bots.CreateBotInput{Name: "AskBot", Provider: "codex", PermissionMode: "Ask for approval"})
		if err != nil {
			t.Fatal(err)
		}
		fullBot, err := mgr.CreateBot(bots.CreateBotInput{Name: "FullBot", Provider: "codex", PermissionMode: "Full access"})
		if err != nil {
			t.Fatal(err)
		}

		// Malformed threadID (fewer than 3 "::" parts).
		if got := postHook(t, hs.ThreadURL("bot::onlytwo")+"?wait=1", `{"hook_event_name":"PreToolUse","tool_name":"Bash","command":"echo bad"}`); !strings.Contains(got, `"deny"`) {
			t.Fatalf("malformed threadID response = %q, want deny", got)
		}
		// Unknown botID.
		if got := postHook(t, hs.ThreadURL("bot::ghost::chat-1")+"?wait=1", `{"hook_event_name":"PreToolUse","tool_name":"Bash","command":"echo ghost"}`); !strings.Contains(got, `"deny"`) {
			t.Fatalf("unknown bot response = %q, want deny", got)
		}
		if got := postHook(t, hs.ThreadURL("bot-grp::grp-1::ghost")+"?wait=1", `{"hook_event_name":"PreToolUse","tool_name":"Bash","command":"echo ghost"}`); !strings.Contains(got, `"deny"`) {
			t.Fatalf("unknown group bot response = %q, want deny", got)
		}

		// Unattended desktop bot jobs (chatID == "auto") must decide immediately without deadlocking or creating UI items.
		if got := postHook(t, hs.ThreadURL("bot::"+fullBot.ID+"::auto")+"?wait=1", `{"hook_event_name":"PreToolUse","tool_name":"Bash","command":"rm -rf ./dist"}`); !strings.Contains(got, `"approve"`) {
			t.Fatalf("unattended Full access response = %q, want approve", got)
		}
		if got := postHook(t, hs.ThreadURL("bot::"+askBot.ID+"::auto")+"?wait=1", `{"hook_event_name":"PreToolUse","tool_name":"Bash","command":"cove automations list"}`); !strings.Contains(got, `"approve"`) {
			t.Fatalf("unattended safe cove CLI response = %q, want approve", got)
		}
		if got := postHook(t, hs.ThreadURL("bot::"+askBot.ID+"::auto")+"?wait=1", `{"hook_event_name":"PreToolUse","tool_name":"Bash","command":"rm -rf ./dist"}`); !strings.Contains(got, `"deny"`) {
			t.Fatalf("unattended Ask external command response = %q, want deny", got)
		}
		if len(mgr.BotByID(askBot.ID).Items) != 0 || len(mgr.BotByID(fullBot.ID).Items) != 0 {
			t.Fatalf("unattended auto hook should not create interactive Needs-You items")
		}

		// CreateItem failure must resolve deny instead of deadlocking.
		if err := os.WriteFile(filepath.Join(botsDir, "registry.json"), []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := postHook(t, hs.ThreadURL("bot::"+askBot.ID+"::"+askBot.Chats[0].ID)+"?wait=1", `{"hook_event_name":"PreToolUse","tool_name":"Bash","command":"git push"}`); !strings.Contains(got, `"deny"`) {
			t.Fatalf("CreateItem failure response = %q, want deny", got)
		}
	})
}

func TestRunBotStreamBlocksToolsStatusGoalFallbackAndSingleCompletion(t *testing.T) {
	exitOne := 1

	t.Run("blocks-tools-discard-and-single-completion", func(t *testing.T) {
		a, tt := newHeadlessApp(false, "en")
		defer a.Close()
		mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
		if err != nil {
			t.Fatal(err)
		}
		a.InitBotsManager(mgr)
		b, err := mgr.CreateBot(bots.CreateBotInput{Name: "SyntheticPi", Provider: "pi"})
		if err != nil {
			t.Fatal(err)
		}
		if !b.AutoMemory {
			if err := mgr.ToggleUpkeep(b.ID, "auto_memory"); err != nil {
				t.Fatal(err)
			}
		}
		autoFired := make(chan struct{}, 2)
		var runnerStarts atomic.Int32
		chatID := b.Chats[0].ID
		a.Runner = zcodeTestRunnerFunc(func(_ context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
			runnerStarts.Add(1)
			done := make(chan struct{})
			if strings.HasSuffix(req.ThreadID, "::auto") {
				select {
				case autoFired <- struct{}{}:
				default:
				}
				go func() {
					defer close(done)
					emit(agent.Event{Kind: agent.EventText, Text: `{"add":[],"forget":[]}`})
					emit(agent.Event{Kind: agent.EventDone})
				}()
				return agent.NewRunHandle(func() {}, done), nil
			}
			go func() {
				defer close(done)
				emit(agent.Event{Kind: agent.EventThinking, BlockID: "t-1", Text: "draft"})
				emit(agent.Event{Kind: agent.EventThinking, BlockID: "t-1", Text: "final reasoning", ReplaceBlock: true})
				emit(agent.Event{Kind: agent.EventText, BlockID: "b-1", Text: "retry junk"})
				emit(agent.Event{Kind: agent.EventText, BlockID: "b-1", Text: "", ReplaceBlock: true})
				emit(agent.Event{Kind: agent.EventText, BlockID: "b-2", Text: "draft"})
				emit(agent.Event{Kind: agent.EventText, BlockID: "b-2", Text: "All set. <remember>Use synthetic fixtures</remember>", ReplaceBlock: true})
				// 3 repeated ToolStarts for call-1 + parallel call-2 + discarded call-3.
				emit(agent.Event{Kind: agent.EventToolStart, ToolID: "call-1", ToolLabel: "Run command"})
				emit(agent.Event{Kind: agent.EventToolStart, ToolID: "call-1", ToolLabel: "Run command", ToolCommand: "go test ./..."})
				emit(agent.Event{Kind: agent.EventToolStart, ToolID: "call-1", ToolLabel: "Run command", ToolCommand: "go test ./..."})
				emit(agent.Event{Kind: agent.EventToolStart, ToolID: "call-2", ToolLabel: "Read", ToolCommand: "app.go"})
				emit(agent.Event{Kind: agent.EventToolStart, ToolID: "call-3", ToolLabel: "DiscardMe"})
				emit(agent.Event{Kind: agent.EventToolDiscard, ToolID: "call-3"})
				emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "call-1", ToolExitCode: &exitOne})
				emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "call-2"})
				// Emit both EventTurnCompleted and EventDone (Claude stream-json lifecycle).
				emit(agent.Event{Kind: agent.EventTurnCompleted})
				emit(agent.Event{Kind: agent.EventDone})
			}()
			return agent.NewRunHandle(func() {}, done), nil
		})

		key := a.botRunKey(botViewChat, b.ID+":"+chatID)
		a.openBotChat(b.ID, chatID)
		a.startBotChatTurn(b, chatID, "Synthetic prompt")
		frameUntil(t, tt, "bot stream finish", func() bool { return !a.isBotRunActive(key) })
		tt.Frame()

		botSnap := mgr.BotByID(b.ID)
		msgs := botSnap.Chats[0].Messages
		last := msgs[len(msgs)-1]
		if last.Thinking != "final reasoning" {
			t.Fatalf("Thinking = %q, want %q", last.Thinking, "final reasoning")
		}
		if last.Text != "All set." {
			t.Fatalf("Text = %q, want %q", last.Text, "All set.")
		}
		if len(last.ToolCalls) != 2 || len(last.Tools) != 2 {
			t.Fatalf("ToolCalls=%+v Tools=%+v, want 2 deduplicated entries", last.ToolCalls, last.Tools)
		}
		if last.ToolCalls[0].ID != "call-1" || last.ToolCalls[0].Command != "go test ./..." || !last.ToolCalls[0].Done || !last.ToolCalls[0].Failed {
			t.Fatalf("ToolCalls[0] = %+v", last.ToolCalls[0])
		}
		if last.ToolCalls[1].ID != "call-2" || !last.ToolCalls[1].Done || last.ToolCalls[1].Failed {
			t.Fatalf("ToolCalls[1] = %+v", last.ToolCalls[1])
		}
		var extracted int
		for _, m := range mgr.MemoryEntries(b.ID) {
			if m.Fact == "Use synthetic fixtures" {
				extracted++
			}
		}
		if extracted != 1 {
			t.Fatalf("extracted memory count = %d (all=%+v), want 1", extracted, mgr.MemoryEntries(b.ID))
		}
		if got := runnerStarts.Load(); got != 1 {
			t.Fatalf("runnerStarts = %d after turn with inline <remember>, want 1 (no spurious auto-distill)", got)
		}
		// ScheduleAutoDistill enforces a 90s per-chat cooldown synchronously; if
		// runBotStream had spuriously called it on EventDone, this explicit call
		// would be throttled instead of firing the auto executor immediately.
		mgr.ScheduleAutoDistill(b.ID, chatID)
		select {
		case <-autoFired:
		case <-time.After(2 * time.Second):
			t.Fatal("ScheduleAutoDistill cooldown was already consumed by a spurious completion pass")
		}
		// Wait for the background distillation pass to finish persisting
		// LastDistilledMsgID before t.TempDir() cleanup removes the bot dir.
		frameUntil(t, tt, "auto distill persistence", func() bool {
			cur := mgr.BotByID(b.ID)
			return cur != nil && len(cur.Chats) > 0 && cur.Chats[0].LastDistilledMsgID == last.ID
		})
		if got := runnerStarts.Load(); got != 2 {
			t.Fatalf("runnerStarts = %d, want 2 (chat turn + explicit post-turn distill)", got)
		}
	})

	t.Run("status-only-compact", func(t *testing.T) {
		a, tt := newHeadlessApp(false, "en")
		defer a.Close()
		mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
		if err != nil {
			t.Fatal(err)
		}
		a.InitBotsManager(mgr)
		b, err := mgr.CreateBot(bots.CreateBotInput{Name: "CompactBot", Provider: "pi"})
		if err != nil {
			t.Fatal(err)
		}
		chatID := b.Chats[0].ID
		a.Runner = zcodeTestRunnerFunc(func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
			done := make(chan struct{})
			go func() {
				defer close(done)
				emit(agent.Event{Kind: agent.EventStatus, StatusKey: "chat.statusContextCompacted"})
				emit(agent.Event{Kind: agent.EventDone})
			}()
			return agent.NewRunHandle(func() {}, done), nil
		})
		key := a.botRunKey(botViewChat, b.ID+":"+chatID)
		a.openBotChat(b.ID, chatID)
		a.startBotChatTurn(b, chatID, "/compact")
		frameUntil(t, tt, "compact finish", func() bool { return !a.isBotRunActive(key) })

		msgs := mgr.BotByID(b.ID).Chats[0].Messages
		last := msgs[len(msgs)-1]
		if want := a.t("chat.statusContextCompacted"); last.Text != want {
			t.Fatalf("Text = %q, want %q (must not fall back to No output)", last.Text, want)
		}
	})

	t.Run("goal-fallback", func(t *testing.T) {
		a, tt := newHeadlessApp(false, "en")
		defer a.Close()
		mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
		if err != nil {
			t.Fatal(err)
		}
		a.InitBotsManager(mgr)
		b, err := mgr.CreateBot(bots.CreateBotInput{Name: "GoalBot", Provider: "pi"})
		if err != nil {
			t.Fatal(err)
		}
		chatID := b.Chats[0].ID
		a.Runner = zcodeTestRunnerFunc(func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
			done := make(chan struct{})
			go func() {
				defer close(done)
				emit(agent.Event{Kind: agent.EventGoalFallback, Text: "/goal synthetic"})
				emit(agent.Event{Kind: agent.EventDone, Outcome: agent.TurnFailed})
			}()
			return agent.NewRunHandle(func() {}, done), nil
		})
		key := a.botRunKey(botViewChat, b.ID+":"+chatID)
		a.openBotChat(b.ID, chatID)
		a.startBotChatTurn(b, chatID, "/goal synthetic")
		frameUntil(t, tt, "goal fallback finish", func() bool { return !a.isBotRunActive(key) })

		msgs := mgr.BotByID(b.ID).Chats[0].Messages
		last := msgs[len(msgs)-1]
		if want := a.t("goal.tuiOnly"); !last.Failed || last.Text != want {
			t.Fatalf("last = %+v, want Failed=true Text=%q", last, want)
		}
	})
}

func TestDesktopBotExecutorBlocksErrorsAndOutcome(t *testing.T) {
	runExec := func(t *testing.T, events []agent.Event) (string, error) {
		t.Helper()
		a, _ := newHeadlessApp(false, "en")
		defer a.Close()
		mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
		if err != nil {
			t.Fatal(err)
		}
		a.InitBotsManager(mgr)
		a.Runner = zcodeTestRunnerFunc(func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
			done := make(chan struct{})
			go func() {
				defer close(done)
				for _, ev := range events {
					emit(ev)
				}
			}()
			return agent.NewRunHandle(func() {}, done), nil
		})
		return a.newDesktopBotExecutor()(t.Context(), &bots.Bot{ID: "mock", Provider: "pi"}, "synthetic", t.TempDir())
	}

	t.Run("replace-block-and-retry-clear", func(t *testing.T) {
		out, err := runExec(t, []agent.Event{
			{Kind: agent.EventText, BlockID: "b-1", Text: "partial"},
			{Kind: agent.EventText, BlockID: "b-1", Text: "", ReplaceBlock: true},
			{Kind: agent.EventText, BlockID: "b-2", Text: "draft"},
			{Kind: agent.EventText, BlockID: "b-2", Text: "verified output", ReplaceBlock: true},
			{Kind: agent.EventDone},
		})
		if err != nil || out != "verified output" {
			t.Fatalf("got (%q, %v), want (%q, nil)", out, err, "verified output")
		}
	})

	t.Run("error-after-partial-text-returns-error", func(t *testing.T) {
		out, err := runExec(t, []agent.Event{
			{Kind: agent.EventText, Text: "partial before failure"},
			{Kind: agent.EventError, Err: "provider crashed"},
			{Kind: agent.EventDone, Outcome: agent.TurnFailed},
		})
		if err == nil || !strings.Contains(err.Error(), "provider crashed") || out != "" {
			t.Fatalf("got (%q, %v), want error", out, err)
		}
	})

	t.Run("error-text-fallback-after-partial-text", func(t *testing.T) {
		_, err := runExec(t, []agent.Event{
			{Kind: agent.EventText, Text: "partial"},
			{Kind: agent.EventError, Text: "synthetic text error"},
			{Kind: agent.EventDone},
		})
		if err == nil || !strings.Contains(err.Error(), "synthetic text error") {
			t.Fatalf("got %v, want synthetic text error", err)
		}
	})

	t.Run("outcome-after-partial-text-returns-error", func(t *testing.T) {
		out, err := runExec(t, []agent.Event{
			{Kind: agent.EventText, Text: "partial truncated"},
			{Kind: agent.EventDone, Outcome: agent.TurnFailed},
		})
		if err == nil || !strings.Contains(err.Error(), string(agent.TurnFailed)) || out != "" {
			t.Fatalf("got (%q, %v), want TurnFailed error", out, err)
		}
	})

	t.Run("drops-pre-tool-narration-before-ok", func(t *testing.T) {
		out, err := runExec(t, []agent.Event{
			{Kind: agent.EventText, Text: "I will verify pending items and drafts first."},
			{Kind: agent.EventToolStart, ToolID: "t1", ToolLabel: "shell"},
			{Kind: agent.EventToolEnd, ToolID: "t1"},
			{Kind: agent.EventText, Text: "OK"},
			{Kind: agent.EventDone},
		})
		if err != nil || out != "OK" {
			t.Fatalf("got (%q, %v), want (%q, nil)", out, err, "OK")
		}
	})

	t.Run("drops-pre-tool-narration-when-post-tool-empty", func(t *testing.T) {
		out, err := runExec(t, []agent.Event{
			{Kind: agent.EventText, Text: "Checking inbox with verify workflow."},
			{Kind: agent.EventToolStart, ToolID: "t1", ToolLabel: "mcp"},
			{Kind: agent.EventToolEnd, ToolID: "t1"},
			{Kind: agent.EventDone},
		})
		if err != nil || out != "" {
			t.Fatalf("got (%q, %v), want (\"\", nil)", out, err)
		}
	})
}

func TestAutomationModalSilentToggleAndPromptDocs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
	}{
		{"light-zh", false, "zh-Hans"},
		{"dark-en", true, "en"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()
			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			a.InitBotsManager(mgr)
			bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "Watcher", Provider: "claude"})
			if err != nil {
				t.Fatal(err)
			}

			// Verify bots.BuildTurnPrompt advertises --silent so agents can configure it autonomously.
			turnPrompt := bots.BuildTurnPrompt(bot, "create a quiet monitor", bots.TurnPromptOptions{Locale: tc.locale, IsFirstTurn: true, InputLabel: "User message:"})
			if !strings.Contains(turnPrompt, "--silent") {
				t.Fatalf("bots.BuildTurnPrompt missing --silent CLI flag documentation")
			}

			a.setActivePage("bots")
			a.openBotChat(bot.ID, bot.Chats[0].ID)
			tt.Frame()

			// Open create automation modal via inspector button.
			a.openAutomationModal(nil)
			tt.Frame()
			if a.bots.autoSilentWhenOK.Peek() {
				t.Fatalf("expected silent toggle to default to false on create")
			}

			// Fill title + prompt and toggle "Stay silent when OK" ON.
			a.bots.autoTitle.Set("Inbox Watch")
			a.bots.autoPrompt.Set("Check urgent emails and report only actionable items")
			if err := tt.Click(a.t("bots.auto.silentLabel")); err != nil {
				t.Fatalf("click silent switch %q: %v", a.t("bots.auto.silentLabel"), err)
			}
			tt.Frame()
			if !a.bots.autoSilentWhenOK.Peek() {
				t.Fatalf("expected silent toggle to be true after click")
			}

			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				tt.Advance(400 * time.Millisecond)
				savePNG(t, filepath.Join(dir, "automation-silent-modal-"+tc.name+".png"), tt.Image())
			}

			// Save and verify SilentWhenOK=true persisted.
			if err := tt.Click(a.t("bots.auto.saveBtn")); err != nil {
				t.Fatalf("click saveBtn: %v", err)
			}
			tt.Frame()
			saved := mgr.BotByID(bot.ID).Automations
			if len(saved) != 1 || !saved[0].SilentWhenOK {
				t.Fatalf("expected saved automation with SilentWhenOK=true, got %+v", saved)
			}

			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				tt.Advance(400 * time.Millisecond)
				savePNG(t, filepath.Join(dir, "automation-silent-inspector-"+tc.name+".png"), tt.Image())
			}

			// Re-open edit modal and verify SilentWhenOK=true loads, then toggle OFF and save.
			cp := saved[0]
			a.openAutomationModal(&cp)
			tt.Frame()
			if !a.bots.autoSilentWhenOK.Peek() {
				t.Fatalf("expected edit modal to load SilentWhenOK=true")
			}
			if err := tt.Click(a.t("bots.auto.silentLabel")); err != nil {
				t.Fatalf("toggle silent switch off: %v", err)
			}
			tt.Frame()
			if err := tt.Click(a.t("bots.auto.saveBtn")); err != nil {
				t.Fatalf("save edited automation: %v", err)
			}
			tt.Frame()
			afterEdit := mgr.BotByID(bot.ID).Automations
			if len(afterEdit) != 1 || afterEdit[0].SilentWhenOK {
				t.Fatalf("expected edited automation with SilentWhenOK=false, got %+v", afterEdit)
			}
		})
	}
}

func TestApplyAgentEventDeclinesEmptyQuestionRequest(t *testing.T) {
	a, _ := newHeadlessApp(false, "en")
	defer a.Close()
	th := &Thread{ID: "mock-thread", Status: StatusRunning}
	msg := &Message{ID: "mock-msg"}
	empty := &captureQuestionReply{pending: true}
	a.applyStreamFixtureEventForTest(th, msg, agent.Event{Kind: agent.EventQuestions, QuestionRequest: empty}, nil, false)
	if empty.Pending() || empty.answers != nil {
		t.Fatalf("empty QuestionRequest was not declined: pending=%v answers=%v", empty.Pending(), empty.answers)
	}
}

func TestBotTriggerHeadersLocalAndLegacy(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct {
		name           string
		dark           bool
		locale         string
		wantLookAround string
	}{
		{"light-en", false, "en", "Look around"},
		{"dark-zh", true, "zh-Hans", "定期巡检"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()

			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			a.InitBotsManager(mgr)
			bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "DigestBot", Provider: "claude", OwnerName: "Owner"})
			if err != nil {
				t.Fatalf("CreateBot: %v", err)
			}
			chatID := bot.Chats[0].ID
			_, _ = mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{
				ID:        "msg-plain-1",
				Kind:      "assistant",
				BotID:     bot.ID,
				Text:      "Synthetic regular assistant update before background runs.",
				CreatedAt: now.Add(-15 * time.Minute),
			})
			_, _ = mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{
				ID:        "auto-legacy-1",
				Kind:      "assistant",
				BotID:     bot.ID,
				Text:      "**[Daily digest]**\n\nSynthetic digest summary body.",
				CreatedAt: now.Add(-10 * time.Minute),
			})
			_, _ = mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{
				ID:        "look-legacy-1",
				Kind:      "assistant",
				BotID:     bot.ID,
				Text:      "**[Look around]**\n\nSynthetic idle check finding.",
				CreatedAt: now.Add(-5 * time.Minute),
			})
			_, _ = mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{
				ID:           "auto-stream-1",
				Kind:         "assistant",
				TriggerKind:  bots.TriggerAutomation,
				TriggerLabel: "Nightly check",
				BotID:        bot.ID,
				Streaming:    true,
				CreatedAt:    now,
			})

			a.openBotChat(bot.ID, chatID)
			tt.Frame()

			if !tt.HasText("Daily digest") {
				t.Fatalf("expected automation pill label 'Daily digest', got %q", tt.Texts())
			}
			if tt.HasText("[Daily digest]") {
				t.Fatalf("legacy bracketed '[Daily digest]' should not render in transcript")
			}
			if !tt.HasText(tc.wantLookAround) {
				t.Fatalf("expected localized Look-around pill %q, got %q", tc.wantLookAround, tt.Texts())
			}
			if tt.HasText("[Look around]") {
				t.Fatalf("legacy bracketed '[Look around]' should not render in transcript")
			}
			if !tt.HasText("Nightly check") {
				t.Fatalf("expected streaming automation pill 'Nightly check', got %q", tt.Texts())
			}
			if !tt.HasText("Synthetic digest summary body.") || !tt.HasText("Synthetic idle check finding.") {
				t.Fatalf("expected clean response bodies to render, got %q", tt.Texts())
			}

			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bot_trigger_headers_"+tc.name+".png"), tt.Image())
			}

			// Copy action on a legacy automation message must copy only the clean body.
			copyChat, err := mgr.CreateChat(bot.ID, "Copy check")
			if err != nil {
				t.Fatalf("CreateChat: %v", err)
			}
			_, _ = mgr.AppendChatMessage(bot.ID, copyChat.ID, bots.BotMessage{
				ID:        "auto-copy-1",
				Kind:      "assistant",
				BotID:     bot.ID,
				Text:      "**[Daily digest]**\n\nSynthetic digest summary body.",
				CreatedAt: now,
			})
			a.openBotChat(bot.ID, copyChat.ID)
			tt.Frame()
			tt.SetClipboard("")
			if err := tt.Click(a.t("chat.copyResponse")); err != nil {
				t.Fatalf("click copy response: %v", err)
			}
			if got := tt.Clipboard(); got != "Synthetic digest summary body." {
				t.Fatalf("copied text = %q, want clean body without brackets", got)
			}
		})
	}
}

func TestBotContextResetDividerDistillStatusAndModelPicker(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
	}{
		{"light-en", false, "en"},
		{"dark-zh", true, "zh-Hans"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()

			// Mark Claude and Codex installed & enabled so the two-pane picker renders cleanly.
			if a.CLIStatus == nil {
				a.CLIStatus = map[agent.Provider]agent.CLIStatus{}
			}
			a.CLIStatus[agent.ProviderClaude] = agent.CLIStatus{Installed: true}
			a.CLIStatus[agent.ProviderCodex] = agent.CLIStatus{Installed: true}
			a.EnabledAgents[ProviderClaude] = true
			a.EnabledAgents[ProviderCodex] = true

			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			a.InitBotsManager(mgr)
			bot, err := mgr.CreateBot(bots.CreateBotInput{
				Name:      "Release Mate",
				Provider:  "claude",
				Model:     "claude-sonnet-4-6",
				OwnerName: "Owner",
			})
			if err != nil {
				t.Fatalf("CreateBot: %v", err)
			}
			chatID := bot.Chats[0].ID
			_, _ = mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{
				Kind:   "user",
				Sender: "Owner · Cove",
				Text:   "Always run CGO_ENABLED=0 go test ./... before tagging.",
			})
			_, _ = mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{
				Kind:  "assistant",
				BotID: bot.ID,
				Text:  "Understood — I will verify with `CGO_ENABLED=0 go test ./...` before any tag.",
			})

			started := make(chan struct{})
			release := make(chan struct{})
			mgr.SetExecutor(func(_ context.Context, _ *bots.Bot, _, _ string) (string, error) {
				close(started)
				<-release
				return `{"add": ["Always run CGO_ENABLED=0 go test ./... before tagging"], "forget": []}`, nil
			})

			a.openBotChat(bot.ID, chatID)
			st := a.ensureBotsState()
			st.inspectorOpen = true
			st.inspectorTab.Set(botInspMemory)
			st.memoryFileTab.Set(botMemMemory)
			tt.Frame()

			// Click "Reset session context" in the chat subheader.
			if err := tt.Click(a.t("bots.resetContext")); err != nil {
				t.Fatalf("click reset context: %v", err)
			}
			tt.Frame()

			// Wait for background distillation to start and enter Running state.
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for background memory distillation to start")
			}
			frameUntil(t, tt, "distill running status", func() bool {
				return tt.HasText(a.t("bots.contextResetDivider")) &&
					mgr.DistillStatus(bot.ID).State == bots.DistillStateRunning
			})
			tt.Frame()

			// Add a new-context exchange below the divider so old vs new context is visually clear.
			_, _ = mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{
				Kind:   "user",
				Sender: "Owner · Cove",
				Text:   "Let's start a fresh task: review the updater proxy fix.",
			})
			_, _ = mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{
				Kind:  "assistant",
				BotID: bot.ID,
				Text:  "Ready in the new context. Share the diff or branch when ready.",
			})
			tt.Frame()

			wantRunning := a.botDistillStatusLabel(mgr.DistillStatus(bot.ID))
			if !tt.HasText(wantRunning) {
				t.Fatalf("expected running distill status %q in UI, got %q", wantRunning, tt.Texts())
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bot_distill_running_"+tc.name+".png"), tt.Image())
			}

			// Release executor and verify Done status appears in both chat strip and Memory inspector.
			close(release)
			frameUntil(t, tt, "distill done status", func() bool {
				return mgr.DistillStatus(bot.ID).State == bots.DistillStateDone
			})
			tt.Frame()
			wantDone := a.botDistillStatusLabel(mgr.DistillStatus(bot.ID))
			if !tt.HasText(wantDone) {
				t.Fatalf("expected done distill status %q in UI, got %q", wantDone, tt.Texts())
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bot_context_reset_and_distill_done_"+tc.name+".png"), tt.Image())
			}

			// Dismissing the chat strip hides it from the chat stage while the Memory inspector still shows the last run.
			if err := tt.Click(a.t("common.close")); err != nil {
				t.Fatalf("click dismiss distill strip: %v", err)
			}
			tt.Frame()
			if tt.HasText(a.t("bots.distill.viewMemory")) {
				t.Fatalf("expected chat distill strip to dismiss after clicking close")
			}
			if !tt.HasText(wantDone) {
				t.Fatalf("expected Memory inspector distill status %q to remain visible after dismissing chat strip", wantDone)
			}

			// Clicking reset a second time immediately after new messages appends one divider,
			// and clicking a third time consecutively does NOT duplicate it.
			before := len(mgr.BotByID(bot.ID).Chats[0].Messages)
			if err := tt.Click(a.t("bots.resetContext")); err != nil {
				t.Fatalf("second reset click: %v", err)
			}
			tt.Frame()
			if got := len(mgr.BotByID(bot.ID).Chats[0].Messages); got != before+1 {
				t.Fatalf("expected 1 new divider after new messages, got %d -> %d", before, got)
			}
			if err := tt.Click(a.t("bots.resetContext")); err != nil {
				t.Fatalf("third consecutive reset click: %v", err)
			}
			tt.Frame()
			if got := len(mgr.BotByID(bot.ID).Chats[0].Messages); got != before+1 {
				t.Fatalf("expected consecutive reset not to duplicate divider, got %d", got)
			}

			// Scroll the Memory inspector to ensure the Distillation model row is in view, then open the picker.
			if !tt.HasText(a.t("bots.distill.modelTitle")) {
				t.Fatalf("expected distillation model setting title %q", a.t("bots.distill.modelTitle"))
			}
			if !tt.HasText(a.t("bots.distill.followBot")) {
				t.Fatalf("expected default follow-bot label %q", a.t("bots.distill.followBot"))
			}

			inspScroll := a.botScrollState("insp:" + bot.ID)
			inspScroll.ScrollTo(0, 600)
			tt.Frame()

			if err := tt.Click(a.t("bots.distill.followBot")); err != nil {
				t.Fatalf("click distill model picker button: %v", err)
			}
			tt.Frame()
			if !a.ModelPicker.Open || !a.ModelPicker.ForBots || a.ModelPicker.BotTarget != "distill" {
				t.Fatalf("expected distill model picker open, got %+v", a.ModelPicker)
			}
			followOpt := a.tf("bots.distill.followBotOption", map[string]any{
				"model": a.botAgentModelDisplay(ProviderClaude, "claude-sonnet-4-6", ""),
			})
			if !tt.HasText(followOpt) {
				t.Fatalf("expected follow-bot option %q in picker, got %q", followOpt, tt.Texts())
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bot_distill_model_picker_"+tc.name+".png"), tt.Image())
			}

			// Pick a Claude model choice from the list (e.g. Claude Haiku) and verify persistence.
			choices := a.modelsForWorkspace(ProviderClaude, "")
			var pick agent.ModelChoice
			for _, c := range choices {
				if c.ID != "" && c.ID != "claude-sonnet-4-6" {
					pick = c
					break
				}
			}
			if pick.ID == "" {
				t.Fatalf("no alternate Claude model choice available: %+v", choices)
			}
			if err := tt.Click(pick.Label); err != nil {
				t.Fatalf("click distill model choice %q: %v", pick.Label, err)
			}
			tt.Frame()
			updated := mgr.BotByID(bot.ID)
			if updated.DistillProvider != "claude" || updated.DistillModel != pick.ID {
				t.Fatalf("expected distill model (claude, %q), got (%q, %q)", pick.ID, updated.DistillProvider, updated.DistillModel)
			}
			// Re-open picker and switch back to Follow bot model.
			effLbl := a.botDistillTargetDisplay(updated.DistillProvider, updated.DistillModel)
			if err := tt.Click(effLbl); err != nil {
				t.Fatalf("re-open distill model picker (%q): %v", effLbl, err)
			}
			tt.Frame()
			if err := tt.Click(followOpt); err != nil {
				t.Fatalf("click follow-bot option %q: %v", followOpt, err)
			}
			tt.Frame()
			resetBot := mgr.BotByID(bot.ID)
			if resetBot.DistillProvider != "" || resetBot.DistillModel != "" {
				t.Fatalf("expected cleared distill config after clicking follow-bot, got (%q, %q)", resetBot.DistillProvider, resetBot.DistillModel)
			}
		})
	}
}

func TestOpenCodeBotWorklogUpdatesCommandLiveAndOnEnd(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, "en")
			defer a.Close()

			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			defer mgr.WaitBackgroundRuns()
			a.InitBotsManager(mgr)
			b, err := mgr.CreateBot(bots.CreateBotInput{Name: "OpenCodeBot", Provider: "opencode", OwnerName: "Owner"})
			if err != nil {
				t.Fatal(err)
			}
			chatID := b.Chats[0].ID

			stepStart := make(chan struct{})
			stepUpdate := make(chan struct{})
			stepFinish := make(chan struct{})

			a.Runner = zcodeTestRunnerFunc(func(_ context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
				done := make(chan struct{})
				if strings.HasSuffix(req.ThreadID, "::auto") {
					go func() {
						defer close(done)
						emit(agent.Event{Kind: agent.EventText, Text: `{"add":[],"forget":[]}`})
						emit(agent.Event{Kind: agent.EventDone})
					}()
					return agent.NewRunHandle(func() {}, done), nil
				}
				go func() {
					defer close(done)
					// 1. OpenCode ACP initial tool_call has empty rawInput -> fallback label "Command" and empty command.
					emit(agent.Event{Kind: agent.EventToolStart, ToolID: "tc-1", ToolKind: "command", ToolLabel: "Command"})
					close(stepStart)

					// 2. Wait until the test expands the live worklog, then emit EventToolUpdate with the actual command.
					<-stepUpdate
					emit(agent.Event{Kind: agent.EventToolUpdate, ToolID: "tc-1", ToolKind: "command", ToolLabel: "Command", ToolCommand: "git status -sb"})
					// Progress-only update without label/command must preserve the command.
					emit(agent.Event{Kind: agent.EventToolUpdate, ToolID: "tc-1", ToolDetail: "## main"})
					// Second tool mirrors OpenCode ACP setting both ToolLabel and ToolCommand to the resolved command.
					emit(agent.Event{Kind: agent.EventToolStart, ToolID: "tc-2", ToolKind: "command", ToolLabel: "Command"})
					emit(agent.Event{Kind: agent.EventToolUpdate, ToolID: "tc-2", ToolKind: "command", ToolLabel: "go test ./...", ToolCommand: "go test ./..."})
					// Unknown ToolID update must not add a spurious row.
					emit(agent.Event{Kind: agent.EventToolUpdate, ToolID: "tc-unknown", ToolKind: "command", ToolLabel: "Command", ToolCommand: "echo ignored"})

					<-stepFinish
					emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "tc-1"})
					emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "tc-2", ToolKind: "command", ToolLabel: "go test ./...", ToolCommand: "go test ./..."})
					emit(agent.Event{Kind: agent.EventText, Text: "Repository looks clean."})
					emit(agent.Event{Kind: agent.EventDone})
				}()
				return agent.NewRunHandle(func() {}, done), nil
			})

			key := a.botRunKey(botViewChat, b.ID+":"+chatID)
			a.openBotChat(b.ID, chatID)
			a.startBotChatTurn(b, chatID, "Check repo status")

			<-stepStart
			frameUntil(t, tt, "initial tool start visible", func() bool {
				summary := a.t("chat.usingToolOne")
				return tt.HasText(summary)
			})

			// Expand the worklog while streaming so we verify live invalidation when EventToolUpdate arrives.
			summary1 := a.t("chat.usingToolOne")
			if err := tt.Click(summary1); err != nil {
				t.Fatalf("click live worklog toggle %q: %v", summary1, err)
			}
			tt.Frame()
			if !tt.HasText(a.t("tool.runningCommand") + " Command") {
				t.Fatalf("expected initial placeholder command row in expanded worklog, texts=%q", tt.Texts())
			}

			// Release EventToolUpdate and verify the live worklog immediately updates to show actual commands.
			close(stepUpdate)
			frameUntil(t, tt, "live tool update renders git status -sb and go test", func() bool {
				return tt.HasText("git status -sb") && tt.HasText("go test ./...")
			})
			if tt.HasText("go test ./...  go test ./...") {
				t.Fatalf("expected resolved OpenCode command not to duplicate label and command, texts=%q", tt.Texts())
			}

			// Finish stream and verify persisted state and final rendered worklog.
			close(stepFinish)
			frameUntil(t, tt, "opencode bot stream finish", func() bool { return !a.isBotRunActive(key) })
			tt.Frame()

			botSnap := mgr.BotByID(b.ID)
			msgs := botSnap.Chats[0].Messages
			last := msgs[len(msgs)-1]
			if len(last.ToolCalls) != 2 || len(last.Tools) != 2 {
				t.Fatalf("ToolCalls=%+v Tools=%+v, want 2 entries", last.ToolCalls, last.Tools)
			}
			if last.ToolCalls[0].ID != "tc-1" || last.ToolCalls[0].Label != "Command" || last.ToolCalls[0].Command != "git status -sb" || !last.ToolCalls[0].Done {
				t.Fatalf("ToolCalls[0] = %+v, want Command / git status -sb", last.ToolCalls[0])
			}
			if last.Tools[0] != "Command: git status -sb" {
				t.Fatalf("Tools[0] = %q, want %q", last.Tools[0], "Command: git status -sb")
			}
			if last.ToolCalls[1].ID != "tc-2" || last.ToolCalls[1].Label != "go test ./..." || last.ToolCalls[1].Command != "go test ./..." || !last.ToolCalls[1].Done {
				t.Fatalf("ToolCalls[1] = %+v, want go test ./...", last.ToolCalls[1])
			}
			if last.Tools[1] != "go test ./..." {
				t.Fatalf("Tools[1] = %q, want %q", last.Tools[1], "go test ./...")
			}
			if !tt.HasText("git status -sb") || !tt.HasText("go test ./...") {
				t.Fatalf("expected final rendered worklog to show actual commands, texts=%q", tt.Texts())
			}
		})
	}
}

func TestBotStreamOpenCodeCodeModeExecuteWorklog(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, "en")
			defer a.Close()

			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			defer mgr.WaitBackgroundRuns()
			a.InitBotsManager(mgr)
			b, err := mgr.CreateBot(bots.CreateBotInput{Name: "CodeModeBot", Provider: "opencode", OwnerName: "Owner"})
			if err != nil {
				t.Fatal(err)
			}
			chatID := b.Chats[0].ID

			stepStart := make(chan struct{})
			stepUpdate := make(chan struct{})
			stepFinish := make(chan struct{})

			shellRaw := []byte(`{"code":"const r = await tools.shell({ command: \"git status --short\" });\nconsole.log(r);"}`)
			jsRaw := []byte(`{"code":"\n  const files = await tools.glob({ pattern: \"**/*.go\" });\n  console.log(files.length);\n"}`)
			const wantJSFull = `const files = await tools.glob({ pattern: "**/*.go" }); console.log(files.length);`
			const wantJSTrunc = `const files = await tools.glob({ pattern: "**/*.go" }); console.log(files.length…`

			a.Runner = zcodeTestRunnerFunc(func(_ context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
				done := make(chan struct{})
				if strings.HasSuffix(req.ThreadID, "::auto") {
					go func() {
						defer close(done)
						emit(agent.Event{Kind: agent.EventText, Text: `{"add":[],"forget":[]}`})
						emit(agent.Event{Kind: agent.EventDone})
					}()
					return agent.NewRunHandle(func() {}, done), nil
				}
				go func() {
					defer close(done)
					startSem := agent.SemanticizeToolCall("", "execute", "execute", []byte(`{}`))
					emit(agent.Event{
						Kind:       agent.EventToolStart,
						ToolID:     "cm-1",
						ToolKind:   startSem.Kind,
						ToolAction: startSem.Action,
						ToolTarget: startSem.Target,
						ToolLabel:  startSem.Label,
					})
					close(stepStart)

					<-stepUpdate
					shellSem := agent.SemanticizeToolCall("", "execute", "execute", shellRaw)
					emit(agent.Event{
						Kind:        agent.EventToolUpdate,
						ToolID:      "cm-1",
						ToolKind:    shellSem.Kind,
						ToolAction:  shellSem.Action,
						ToolTarget:  shellSem.Target,
						ToolLabel:   shellSem.Label,
						ToolCommand: shellSem.Target,
					})
					emit(agent.Event{
						Kind:       agent.EventToolStart,
						ToolID:     "cm-2",
						ToolKind:   startSem.Kind,
						ToolAction: startSem.Action,
						ToolTarget: startSem.Target,
						ToolLabel:  startSem.Label,
					})
					jsSem := agent.SemanticizeToolCall("", "execute", "execute", jsRaw)
					emit(agent.Event{
						Kind:        agent.EventToolUpdate,
						ToolID:      "cm-2",
						ToolKind:    jsSem.Kind,
						ToolAction:  jsSem.Action,
						ToolTarget:  jsSem.Target,
						ToolLabel:   jsSem.Label,
						ToolCommand: wantJSFull,
					})

					<-stepFinish
					emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "cm-1", ToolKind: shellSem.Kind, ToolAction: shellSem.Action, ToolTarget: shellSem.Target, ToolLabel: shellSem.Label, ToolCommand: shellSem.Target})
					emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "cm-2", ToolKind: jsSem.Kind, ToolAction: jsSem.Action, ToolTarget: jsSem.Target, ToolLabel: jsSem.Label, ToolCommand: wantJSFull})
					emit(agent.Event{Kind: agent.EventText, Text: "Code Mode inspection complete."})
					emit(agent.Event{Kind: agent.EventDone})
				}()
				return agent.NewRunHandle(func() {}, done), nil
			})

			key := a.botRunKey(botViewChat, b.ID+":"+chatID)
			a.openBotChat(b.ID, chatID)
			a.startBotChatTurn(b, chatID, "Inspect repo with Code Mode")

			<-stepStart
			summary1 := a.t("chat.usingToolOne")
			frameUntil(t, tt, "initial execute tool visible", func() bool {
				return tt.HasText(summary1)
			})
			if err := tt.Click(summary1); err != nil {
				t.Fatalf("click live worklog toggle %q: %v", summary1, err)
			}
			tt.Frame()
			if !tt.HasText(a.t("tool.runningCommandEmpty")) {
				t.Fatalf("expected initial placeholder command row before rawInput arrives, texts=%q", tt.Texts())
			}

			close(stepUpdate)
			frameUntil(t, tt, "live Code Mode updates render extracted command and JS summary", func() bool {
				return tt.HasText(a.t("tool.runningCommand")+" git status --short") &&
					tt.HasText(a.t("tool.runningCommand")+" "+wantJSTrunc)
			})
			if tt.HasText(wantJSTrunc + "  " + wantJSFull) {
				t.Fatalf("expected truncated Code Mode label not to duplicate with full command, texts=%q", tt.Texts())
			}

			close(stepFinish)
			frameUntil(t, tt, "code mode bot stream finish", func() bool { return !a.isBotRunActive(key) })
			tt.Frame()

			botSnap := mgr.BotByID(b.ID)
			msgs := botSnap.Chats[0].Messages
			last := msgs[len(msgs)-1]
			if len(last.ToolCalls) != 2 {
				t.Fatalf("ToolCalls = %+v, want 2 entries", last.ToolCalls)
			}
			if last.ToolCalls[0].Label != "git status --short" || last.ToolCalls[0].Command != "git status --short" {
				t.Fatalf("ToolCalls[0] = %+v, want git status --short", last.ToolCalls[0])
			}
			if last.ToolCalls[1].Label != wantJSTrunc || last.ToolCalls[1].Command != wantJSFull {
				t.Fatalf("ToolCalls[1] = %+v, want label=%q cmd=%q", last.ToolCalls[1], wantJSTrunc, wantJSFull)
			}
		})
	}
}

func TestMultipleCustomMCPUIAddEditRemove(t *testing.T) {
	cases := []struct {
		name   string
		dark   bool
		locale string
	}{
		{name: "light-zh", dark: false, locale: "zh-Hans"},
		{name: "dark-en", dark: true, locale: "en"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()

			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			scout, err := mgr.CreateBot(bots.CreateBotInput{Name: "Scout", Provider: "claude", OwnerName: "Owner"})
			if err != nil {
				t.Fatal(err)
			}
			a.InitBotsManager(mgr)
			a.setActivePage("bots")
			a.bots.activeBotID = scout.ID
			a.bots.inspectorOpen = true
			a.bots.inspectorTab.Set(botInspConnectors)
			tt.Frame()

			// 1. Add first Custom MCP (HTTP).
			a.openAddConnectorModal()
			tt.Advance(250 * time.Millisecond)
			if err := tt.Click(a.t("bots.apps.addByURL")); err != nil {
				t.Fatalf("click addByURL #1: %v", err)
			}
			tt.Frame()
			a.bots.connectorCustomName.Set("Internal Docs")
			a.bots.connectorURL.Set("https://docs.example.test/mcp")
			a.bots.connectorToken.Set("sec_docs")
			tt.Frame()
			if err := tt.Click(a.t("bots.apps.connectSave")); err != nil {
				t.Fatalf("save custom mcp #1: %v", err)
			}
			tt.Frame()

			// Catalog renders the first custom MCP as its own individual item while keeping the template addable.
			if err := tt.Click(a.t("bots.apps.cat.custom")); err != nil {
				t.Fatalf("click custom category #1: %v", err)
			}
			tt.Frame()
			if !tt.HasText("Internal Docs") || !tt.HasText("https://docs.example.test/mcp") {
				t.Fatalf("expected Internal Docs as its own item in catalog, texts=%q", tt.Texts())
			}

			// 2. Add second Custom MCP (stdio) without overwriting the first.
			if err := tt.Click(a.t("bots.apps.addByURL")); err != nil {
				t.Fatalf("click addByURL #2: %v", err)
			}
			tt.Frame()
			if a.bots.connectorEditingID != "" || a.bots.connectorURL.Peek() != "" || a.bots.connectorCustomName.Peek() != "" {
				t.Fatalf("expected blank form for new custom MCP, editingID=%q name=%q url=%q",
					a.bots.connectorEditingID, a.bots.connectorCustomName.Peek(), a.bots.connectorURL.Peek())
			}
			a.bots.connectorMCPTransport.Set(1)
			a.bots.connectorCustomName.Set("Local FS")
			a.bots.connectorMCPCmd.Set("npx")
			a.bots.connectorMCPArgs.Set("-y @mcp/fs /tmp")
			tt.Frame()
			if err := tt.Click(a.t("bots.apps.connectSave")); err != nil {
				t.Fatalf("save custom mcp #2: %v", err)
			}
			tt.Frame()
			if !tt.HasText("Internal Docs") || !tt.HasText("Local FS") || !tt.HasText("npx -y @mcp/fs /tmp") {
				t.Fatalf("expected both custom MCPs as individual items in catalog, texts=%q", tt.Texts())
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-multi-mcp-catalog-"+tc.name+".png"), tt.Image())
			}

			// Clicking an individual custom MCP item in the catalog opens its edit drawer.
			if err := tt.Click(a.t("bots.apps.addedBtn") + " Local FS"); err != nil {
				t.Fatalf("click Local FS catalog item: %v", err)
			}
			tt.Frame()
			if a.bots.connectorEditingID == "" || a.bots.connectorCustomName.Peek() != "Local FS" || a.bots.connectorMCPCmd.Peek() != "npx" {
				t.Fatalf("expected catalog item click to open Local FS edit form, editingID=%q name=%q cmd=%q",
					a.bots.connectorEditingID, a.bots.connectorCustomName.Peek(), a.bots.connectorMCPCmd.Peek())
			}
			if err := tt.Click(a.t("bots.apps.backToCatalog")); err != nil {
				t.Fatalf("click back to catalog: %v", err)
			}
			tt.Frame()

			a.bots.connectorOpen.Set(false)
			tt.Advance(250 * time.Millisecond)

			// Inspector renders both custom MCPs with distinct keys and custom display names.
			conns := mgr.BotByID(scout.ID).Connectors
			if len(conns) != 2 {
				t.Fatalf("expected 2 custom MCP connectors, got %d (%+v)", len(conns), conns)
			}
			if !tt.HasText("Internal Docs") || !tt.HasText("Local FS") {
				t.Fatalf("expected both custom MCP names in inspector, texts=%q", tt.Texts())
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-multi-mcp-"+tc.name+".png"), tt.Image())
			}

			// 3. Edit the first custom MCP from the inspector and verify in-place update.
			if err := tt.Click(a.t("bots.apps.edit") + " Internal Docs"); err != nil {
				t.Fatalf("click edit Internal Docs: %v", err)
			}
			tt.Advance(250 * time.Millisecond)
			if a.bots.connectorEditingID != conns[0].ID || a.bots.connectorCustomName.Peek() != "Internal Docs" {
				t.Fatalf("expected edit form prefilled for first custom MCP, editingID=%q name=%q",
					a.bots.connectorEditingID, a.bots.connectorCustomName.Peek())
			}
			a.bots.connectorCustomName.Set("Docs v2")
			tt.Frame()
			if err := tt.Click(a.t("bots.apps.connectSave")); err != nil {
				t.Fatalf("save edited custom mcp #1: %v", err)
			}
			tt.Frame()
			a.bots.connectorOpen.Set(false)
			tt.Frame()

			connsAfterEdit := mgr.BotByID(scout.ID).Connectors
			if len(connsAfterEdit) != 2 || connsAfterEdit[0].Settings["name"] != "Docs v2" {
				t.Fatalf("expected in-place edit preserving 2 connectors, got %+v", connsAfterEdit)
			}

			// 4. Remove only the second custom MCP from the inspector.
			if err := tt.Click(a.t("bots.apps.disconnect") + " Local FS"); err != nil {
				t.Fatalf("click disconnect Local FS: %v", err)
			}
			tt.Frame()
			connsAfterRemove := mgr.BotByID(scout.ID).Connectors
			if len(connsAfterRemove) != 1 || connsAfterRemove[0].Settings["name"] != "Docs v2" {
				t.Fatalf("expected only Docs v2 remaining after removing Local FS, got %+v", connsAfterRemove)
			}
		})
	}
}

func TestStartBotChatTurnDoesNotBlockUIOnSlowMCPOAuthRefresh(t *testing.T) {
	oauthEntered := make(chan struct{})
	releaseOAuth := make(chan struct{})
	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-oauthEntered:
		default:
			close(oauthEntered)
		}
		select {
		case <-releaseOAuth:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "async-refreshed-tok",
				"refresh_token": "async-refresh-2",
				"token_type":    "Bearer",
				"expires_in":    3600,
			})
		case <-r.Context().Done():
		}
	}))
	defer oauthSrv.Close()

	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	b, err := mgr.CreateBot(bots.CreateBotInput{Name: "AsyncMCPBot", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	expTok, _ := json.Marshal(bots.MCPOAuthToken{
		AccessToken:   "stale-tok",
		RefreshToken:  "refresh-1",
		TokenEndpoint: oauthSrv.URL + "/token",
		ClientID:      "cove-test",
		ExpiresAt:     time.Now().UTC().Add(-5 * time.Minute),
	})
	if _, err := mgr.ConfigureConnector(b.ID, bots.ConnectorConfig{
		Kind:     bots.ConnectorNotion,
		Enabled:  true,
		Settings: map[string]string{"url": "https://mcp.example.test/mcp", "auth": "oauth2.1"},
	}, string(expTok)); err != nil {
		t.Fatal(err)
	}

	gotReq := make(chan agent.RunRequest, 1)
	a, tt := newHeadlessApp(false, "en")
	defer a.Close()
	defer mgr.WaitBackgroundRuns()
	a.InitBotsManager(mgr)
	a.Runner = zcodeTestRunnerFunc(func(_ context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		done := make(chan struct{})
		if strings.HasSuffix(req.ThreadID, "::auto") {
			go func() {
				defer close(done)
				emit(agent.Event{Kind: agent.EventText, Text: `{"add":[],"forget":[]}`})
				emit(agent.Event{Kind: agent.EventDone})
			}()
			return agent.NewRunHandle(func() {}, done), nil
		}
		gotReq <- req
		go func() {
			defer close(done)
			emit(agent.Event{Kind: agent.EventText, Text: "ok"})
			emit(agent.Event{Kind: agent.EventDone})
		}()
		return agent.NewRunHandle(func() {}, done), nil
	})

	chatID := b.Chats[0].ID
	runKey := a.botRunKey(botViewChat, b.ID+":"+chatID)
	returned := make(chan struct{})
	go func() {
		a.startBotChatTurn(mgr.BotByID(b.ID), chatID, "Hello async")
		close(returned)
	}()

	// startBotChatTurn must return immediately without waiting for releaseOAuth.
	select {
	case <-returned:
	case <-time.After(1 * time.Second):
		close(releaseOAuth)
		t.Fatal("startBotChatTurn blocked synchronously on slow MCP OAuth refresh")
	}

	// User message and streaming assistant placeholder are already appended immediately.
	msgs := mgr.BotByID(b.ID).Chats[0].Messages
	if len(msgs) < 2 || msgs[len(msgs)-2].Kind != "user" || !msgs[len(msgs)-1].Streaming {
		t.Fatalf("expected user + streaming assistant messages immediately, got %+v", msgs)
	}

	// Wait until the background goroutine enters the OAuth refresh, then release it.
	select {
	case <-oauthEntered:
	case <-time.After(2 * time.Second):
		close(releaseOAuth)
		t.Fatal("background stream did not trigger OAuth refresh")
	}
	close(releaseOAuth)

	select {
	case req := <-gotReq:
		if len(req.MCPServers) != 1 {
			t.Fatalf("expected 1 resolved MCP server in Runner.Start, got %+v", req.MCPServers)
		}
		hdrs, _ := req.MCPServers[0]["headers"].(map[string]string)
		if hdrs["Authorization"] != "Bearer async-refreshed-tok" {
			t.Fatalf("expected refreshed Authorization header, got %+v", hdrs)
		}
		if len(req.Environment) == 0 {
			t.Fatal("expected ControlEnv populated in Runner.Start")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Runner.Start was not invoked after OAuth refresh completed")
	}
	// Drain runBotStream's final SaveBotChats & ScheduleAutoDistill before TempDir cleanup.
	frameUntil(t, tt, "async mcp bot turn finishes", func() bool {
		return !a.isBotRunActive(runKey)
	})
}

func TestCancelBotRunAbortsInFlightMCPOAuthRefresh(t *testing.T) {
	oauthEntered := make(chan struct{})
	oauthCanceled := make(chan struct{})
	stopSrv := make(chan struct{})
	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Drain the POST body so net/http starts background EOF detection for r.Context().Done().
		_, _ = io.Copy(io.Discard, r.Body)
		close(oauthEntered)
		select {
		case <-r.Context().Done():
			close(oauthCanceled)
		case <-stopSrv:
		}
	}))
	defer func() {
		close(stopSrv)
		oauthSrv.Close()
	}()

	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	b, err := mgr.CreateBot(bots.CreateBotInput{Name: "CancelMCPBot", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	expTok, _ := json.Marshal(bots.MCPOAuthToken{
		AccessToken:   "stale-tok",
		RefreshToken:  "refresh-cancel",
		TokenEndpoint: oauthSrv.URL + "/token",
		ClientID:      "cove-test",
		ExpiresAt:     time.Now().UTC().Add(-5 * time.Minute),
	})
	if _, err := mgr.ConfigureConnector(b.ID, bots.ConnectorConfig{
		Kind:     bots.ConnectorNotion,
		Enabled:  true,
		Settings: map[string]string{"url": "https://mcp.example.test/mcp", "auth": "oauth2.1"},
	}, string(expTok)); err != nil {
		t.Fatal(err)
	}

	var runnerCalled atomic.Bool
	a, tt := newHeadlessApp(false, "en")
	defer a.Close()
	defer mgr.WaitBackgroundRuns()
	a.InitBotsManager(mgr)
	a.Runner = zcodeTestRunnerFunc(func(_ context.Context, _ agent.RunRequest, _ func(agent.Event)) (*agent.RunHandle, error) {
		runnerCalled.Store(true)
		done := make(chan struct{})
		close(done)
		return agent.NewRunHandle(func() {}, done), nil
	})

	chatID := b.Chats[0].ID
	runKey := a.botRunKey(botViewChat, b.ID+":"+chatID)
	a.startBotChatTurn(mgr.BotByID(b.ID), chatID, "Cancel me")

	select {
	case <-oauthEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("background stream did not enter OAuth refresh")
	}

	a.cancelBotRun(runKey)

	select {
	case <-oauthCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("cancelling bot run did not cancel in-flight OAuth refresh request")
	}
	// Wait for the cancelled goroutine to finish persisting the stopped placeholder before TempDir cleanup.
	frameUntil(t, tt, "cancelled placeholder finalized", func() bool {
		msgs := mgr.BotByID(b.ID).Chats[0].Messages
		return len(msgs) > 0 && !msgs[len(msgs)-1].Streaming
	})
	if runnerCalled.Load() {
		t.Fatal("Runner.Start must not be invoked after cancelling during MCP preparation")
	}
}

func TestDesktopOutOfBandBotApprovalPolicyAndInteractiveCard(t *testing.T) {
	a, tt := newHeadlessApp(false, "en")
	defer a.Close()
	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	a.InitBotsManager(mgr)
	askBot, err := mgr.CreateBot(bots.CreateBotInput{Name: "AskBot", Provider: "claude", PermissionMode: "Ask for approval"})
	if err != nil {
		t.Fatal(err)
	}
	fullBot, err := mgr.CreateBot(bots.CreateBotInput{Name: "FullBot", Provider: "claude", PermissionMode: "Full access"})
	if err != nil {
		t.Fatal(err)
	}
	request := func(refID, threadID, command string) chan harness.ApprovalDecision {
		decisions := make(chan harness.ApprovalDecision, 1)
		handled := a.handleOutOfBandInteraction(harness.InteractionRequest{
			Ref:      harness.InteractionRef{Harness: "claude", ID: refID},
			Kind:     harness.InteractionApproval,
			ThreadID: threadID,
			Approval: &harness.ApprovalRequest{
				Headline: "Run " + command,
				Params:   []harness.ApprovalParam{{Key: "tool", Value: "Bash"}, {Key: "command", Value: command}},
			},
		}, func(response harness.InteractionResponse) (harness.ResolutionStatus, error) {
			if response.Approval != nil {
				decisions <- response.Approval.Decision
			}
			return harness.ResolutionAccepted, nil
		})
		if !handled {
			t.Fatalf("out-of-band request %s was not handled", refID)
		}
		return decisions
	}
	waitDecision := func(label string, ch chan harness.ApprovalDecision, want harness.ApprovalDecision) {
		t.Helper()
		var got harness.ApprovalDecision
		frameUntil(t, tt, label, func() bool {
			select {
			case got = <-ch:
				return true
			default:
				return false
			}
		})
		if got != want {
			t.Fatalf("%s decision = %v, want %v", label, got, want)
		}
	}

	// Unattended Bot Turns apply Engine/host policy without interactive cards.
	waitDecision("unattended full access", request("oob-auto-full", "bot::"+fullBot.ID+"::auto", "rm -rf ./dist"), harness.ApprovalAllowOnce)
	waitDecision("unattended self-management", request("oob-auto-safe", "bot::"+askBot.ID+"::auto", "cove automations list"), harness.ApprovalAllowOnce)
	waitDecision("unattended ask external", request("oob-auto-deny", "bot::"+askBot.ID+"::auto", "rm -rf ./dist"), harness.ApprovalDeny)
	if len(mgr.BotByID(askBot.ID).Items) != 0 || len(mgr.BotByID(fullBot.ID).Items) != 0 {
		t.Fatal("unattended out-of-band approvals created interactive Bot items")
	}

	// Interactive Bot Turn creates a Needs-You card and resolves through the
	// adapter resolver when the owner clicks Allow/Deny.
	chatID := askBot.Chats[0].ID
	decisionCh := request("hook-ap-oob-1", "bot::"+askBot.ID+"::"+chatID, "git push --dry-run")
	frameUntil(t, tt, "interactive OOB approval card", func() bool {
		cur := mgr.BotByID(askBot.ID)
		if cur == nil {
			return false
		}
		for _, item := range cur.Items {
			if item.HookApprovalID == "hook-ap-oob-1" && strings.Contains(item.Detail, "git push --dry-run") {
				return true
			}
		}
		return false
	})
	if !a.resolveLocalBotApproval("hook-ap-oob-1", false) {
		t.Fatal("resolveLocalBotApproval did not resolve the out-of-band interaction")
	}
	waitDecision("interactive OOB deny", decisionCh, harness.ApprovalDeny)
}
