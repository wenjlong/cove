package coveui

import (
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"

	"cove/internal/bots"
	"cove/internal/remote"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// sampleToggleHoverPixel returns a background pixel inside the right padding
// area of a worklog toggle button (well away from icons, text, and rounded corners).
func sampleToggleHoverPixel(tt *ui.Tester, rect ui.Rect) color.RGBA {
	x := int(rect.X + rect.W - 3)
	y := int(rect.Y + rect.H/2)
	return tt.Image().RGBAAt(x, y)
}

func TestBotWorklogHoverStableDuringStreaming(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, "zh-Hans")
			defer a.Close()

			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			a.InitBotsManager(mgr)
			bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "HoverBot", Provider: "claude", OwnerName: "Owner"})
			if err != nil {
				t.Fatal(err)
			}
			chatID := bot.Chats[0].ID

			msg, err := mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{
				Kind:      "assistant",
				Streaming: true,
				Thinking:  "Inspecting workspace files...",
				ToolCalls: []bots.BotToolCall{
					{ID: "tc-1", Label: "Read", Command: "internal/ui/bots.go", Done: false},
				},
			})
			if err != nil {
				t.Fatal(err)
			}

			a.openBotChat(bot.ID, chatID)
			tt.Frame()
			tt.Frame()

			summary1 := a.t("chat.usingToolOne")
			rect, ok := tt.Find(summary1)
			if !ok {
				t.Fatalf("expected worklog toggle %q to be visible, texts=%q", summary1, tt.Texts())
			}

			// Measure unhovered background pixel, then hover and settle the 130ms HoverTransition.
			unhovered := sampleToggleHoverPixel(tt, rect)
			hoverPt := ui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2}
			tt.MoveTo(hoverPt)
			tt.Advance(220 * time.Millisecond)
			hovered := sampleToggleHoverPixel(tt, rect)
			if hovered == unhovered {
				t.Fatalf("expected hover highlight on worklog toggle to differ from resting background: both %v", hovered)
			}
			if tt.Cursor() != style.CursorPointer {
				t.Fatalf("expected pointer cursor while hovering worklog toggle, got %v", tt.Cursor())
			}
			untrackedBefore := len(tt.Untracked())

			// Stream rapid thinking, tool-call, and text deltas while the pointer remains parked.
			// On every single frame after a delta, the hover highlight must remain rock-solid
			// at the settled hovered color (never dropping back to unhovered or restarting transition).
			for step := 1; step <= 6; step++ {
				s := step
				if err := mgr.UpdateChatMessage(bot.ID, chatID, msg.ID, func(m *bots.BotMessage) {
					m.Thinking += fmt.Sprintf("\nStep %d: checking symbols...", s)
					if s == 2 {
						m.ToolCalls[0].Done = true
						m.ToolCalls = append(m.ToolCalls, bots.BotToolCall{
							ID:      "tc-2",
							Label:   "Grep",
							Command: "renderBotWorklog",
							Done:    false,
						})
					}
					if s >= 4 {
						m.Text += fmt.Sprintf("Streaming paragraph chunk %d. ", s)
					}
				}, false); err != nil {
					t.Fatal(err)
				}
				a.markBots()
				tt.Frame()

				curSummary := a.t("chat.usingToolOne")
				curRect, ok := tt.Find(curSummary)
				if !ok {
					t.Fatalf("step %d: expected toggle %q to remain visible, texts=%q", s, curSummary, tt.Texts())
				}
				got := sampleToggleHoverPixel(tt, curRect)
				if got != hovered {
					t.Fatalf("step %d: worklog toggle hover highlight flickered: got %v, want steady hovered %v (unhovered %v)",
						s, got, hovered, unhovered)
				}
			}
			if got := len(tt.Untracked()); got != untrackedBefore {
				t.Fatalf("streaming deltas produced untracked signal reads: %v", tt.Untracked()[untrackedBefore:])
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bot-worklog-collapsed-hover-"+tc.name+".png"), tt.Image())
			}

			// Clicking while streaming must expand and collapse the worklog smoothly.
			summary2 := a.t("chat.usingToolOne")
			if err := tt.Click(summary2); err != nil {
				t.Fatalf("expand streaming worklog: %v", err)
			}
			tt.Frame()
			if !a.bots.expandedWorklog[msg.ID] || !tt.HasText("renderBotWorklog") {
				t.Fatalf("expected streaming worklog to expand on click, expanded=%v texts=%q",
					a.bots.expandedWorklog[msg.ID], tt.Texts())
			}

			// Streaming while expanded must ALSO keep the toggle hover stable!
			curRect, _ := tt.Find(summary2)
			tt.MoveTo(ui.Point{X: curRect.X + curRect.W/2, Y: curRect.Y + curRect.H/2})
			tt.Advance(220 * time.Millisecond)
			if err := mgr.UpdateChatMessage(bot.ID, chatID, msg.ID, func(m *bots.BotMessage) {
				m.Thinking += "\nExpanded streaming step..."
			}, false); err != nil {
				t.Fatal(err)
			}
			a.markBots()
			tt.Frame()
			curRect, _ = tt.Find(summary2)
			if got := sampleToggleHoverPixel(tt, curRect); got != hovered {
				t.Fatalf("expanded streaming delta flickered hover highlight: got %v, want %v", got, hovered)
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bot-worklog-expanded-hover-"+tc.name+".png"), tt.Image())
			}

			if err := tt.Click(summary2); err != nil {
				t.Fatalf("collapse streaming worklog: %v", err)
			}
			tt.Frame()
			if a.bots.expandedWorklog[msg.ID] {
				t.Fatal("expected second click to collapse streaming worklog")
			}

			// Transitioning from streaming -> completed must preserve hover stability too.
			curRect, _ = tt.Find(summary2)
			tt.MoveTo(ui.Point{X: curRect.X + curRect.W/2, Y: curRect.Y + curRect.H/2})
			tt.Advance(220 * time.Millisecond)
			if err := mgr.UpdateChatMessage(bot.ID, chatID, msg.ID, func(m *bots.BotMessage) {
				m.Streaming = false
				m.DurationMS = 8000
				m.ToolCalls[1].Done = true
			}, false); err != nil {
				t.Fatal(err)
			}
			a.markBots()
			tt.Frame()
			doneSummary := capitalizeLeadingASCII(a.t("chat.summaryReadFileOne") + a.t("chat.summarySep") + a.t("chat.summarySearchedOne"))
			doneRect, ok := tt.Find(doneSummary)
			if !ok {
				t.Fatalf("expected completed worklog summary %q, texts=%q", doneSummary, tt.Texts())
			}
			if got := sampleToggleHoverPixel(tt, doneRect); got != hovered {
				t.Fatalf("completion transition flickered hover highlight: got %v, want %v", got, hovered)
			}
		})
	}
}

func TestBotWorkerWorklogHoverStableDuringStreaming(t *testing.T) {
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
			a.InitBotsManager(mgr)
			bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "WorkerBot", Provider: "claude", OwnerName: "Owner"})
			if err != nil {
				t.Fatal(err)
			}
			wk, err := mgr.RegisterWorker(bot.ID, bots.BotWorker{
				ChatID:     bot.Chats[0].ID,
				RepoName:   "demo-repo",
				Branch:     "bot/hover-fix",
				AgentLabel: "claude",
				Status:     "running",
			})
			if err != nil {
				t.Fatal(err)
			}
			msg, err := mgr.AppendWorkerMessage(bot.ID, wk.ID, bots.BotMessage{
				Kind:      "assistant",
				Streaming: true,
				Thinking:  "Worker inspecting files...",
				ToolCalls: []bots.BotToolCall{
					{ID: "wtc-1", Label: "Bash", Command: "go test ./...", Done: false},
				},
			})
			if err != nil {
				t.Fatal(err)
			}

			a.openBotWorker(bot.ID, wk.ID)
			tt.Frame()
			tt.Frame()

			summary := a.t("chat.usingToolOne")
			rect, ok := tt.Find(summary)
			if !ok {
				t.Fatalf("expected worker worklog toggle %q, texts=%q", summary, tt.Texts())
			}

			unhovered := sampleToggleHoverPixel(tt, rect)
			tt.MoveTo(ui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2})
			tt.Advance(220 * time.Millisecond)
			hovered := sampleToggleHoverPixel(tt, rect)
			if hovered == unhovered {
				t.Fatalf("expected worker hover highlight to differ from unhovered %v", unhovered)
			}

			for step := 1; step <= 4; step++ {
				s := step
				if err := mgr.UpdateWorkerMessage(bot.ID, wk.ID, msg.ID, func(m *bots.BotMessage) {
					m.Thinking += fmt.Sprintf("\nWorker step %d", s)
					m.Text += fmt.Sprintf("delta %d ", s)
				}, false); err != nil {
					t.Fatal(err)
				}
				a.markBots()
				tt.Frame()

				curRect, ok := tt.Find(summary)
				if !ok {
					t.Fatalf("step %d: toggle %q disappeared", s, summary)
				}
				if got := sampleToggleHoverPixel(tt, curRect); got != hovered {
					t.Fatalf("step %d: worker worklog hover flickered: got %v, want %v (unhovered %v)",
						s, got, hovered, unhovered)
				}
			}
		})
	}
}

func TestRemoteBotWorklogHoverStableDuringStreaming(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tt := newHeadlessApp(tc.dark, "en")
			defer app.Close()

			r := attachSyntheticRemoteBots(app, remote.BotsSnapshot{
				Bots: []*bots.Bot{{
					ID:       "rbot-hover",
					Name:     "Remote Hover",
					Avatar:   "penguin",
					Provider: "claude",
					Chats: []bots.BotChat{{
						ID:    "rchat-hover",
						Title: "General",
						Messages: []bots.BotMessage{{
							ID:        "rmsg-hover-1",
							Kind:      "assistant",
							Streaming: true,
							Thinking:  "Remote thinking step 0...",
							ToolCalls: []bots.BotToolCall{
								{ID: "rtc-1", Label: "Read", Command: "main.go", Done: false},
							},
						}},
					}},
				}},
			})
			tt.Frame()
			tt.Frame()

			summary1 := app.t("chat.usingToolOne")
			rect, ok := tt.Find(summary1)
			if !ok {
				t.Fatalf("expected remote worklog toggle %q, texts=%q", summary1, tt.Texts())
			}

			unhovered := sampleToggleHoverPixel(tt, rect)
			tt.MoveTo(ui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2})
			tt.Advance(220 * time.Millisecond)
			hovered := sampleToggleHoverPixel(tt, rect)
			if hovered == unhovered {
				t.Fatalf("expected remote hover highlight to differ from unhovered %v", unhovered)
			}

			for step := 1; step <= 5; step++ {
				msg := &r.botsHost.snap.Bots[0].Chats[0].Messages[0]
				msg.Thinking += fmt.Sprintf("\nRemote step %d...", step)
				if step == 2 {
					msg.ToolCalls = append(msg.ToolCalls, bots.BotToolCall{
						ID:      "rtc-2",
						Label:   "Bash",
						Command: "go test ./...",
						Done:    false,
					})
				}
				if step >= 3 {
					msg.Text += fmt.Sprintf("Remote delta %d. ", step)
				}
				bumpSig(r.botsHost.rev())
				tt.Frame()

				curSummary := app.t("chat.usingToolOne")
				if step >= 2 {
					curSummary = app.tf("chat.usingTools", map[string]any{"count": 2})
				}
				curRect, ok := tt.Find(curSummary)
				if !ok {
					t.Fatalf("step %d: remote toggle %q missing, texts=%q", step, curSummary, tt.Texts())
				}
				if got := sampleToggleHoverPixel(tt, curRect); got != hovered {
					t.Fatalf("step %d: remote worklog hover flickered: got %v, want %v (unhovered %v)",
						step, got, hovered, unhovered)
				}
			}

			summary2 := app.tf("chat.usingTools", map[string]any{"count": 2})
			if err := tt.Click(summary2); err != nil {
				t.Fatalf("expand remote streaming worklog: %v", err)
			}
			tt.Frame()
			if !r.botsUI.expandedWorklog["rmsg-hover-1"] || !tt.HasText("go test ./...") {
				t.Fatalf("expected remote worklog to expand while streaming, texts=%q", tt.Texts())
			}
		})
	}
}

func TestMainChatWorklogHoverStableDuringStreaming(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tt := newHeadlessApp(tc.dark, "en")
			defer app.Close()

			th := app.activeThread()
			if th == nil {
				t.Fatal("expected active thread")
			}
			msg := &Message{
				ID:           "msg-hover-stream",
				ThinkingLive: true,
				Tools: &ToolCallGroup{
					ID:   "tg-hover-1",
					Open: false,
					Items: []*ToolCallItem{
						{ID: "ti-1", Kind: "tool", Label: "Read main.go", Running: true},
					},
				},
			}
			th.Status = StatusRunning
			th.Messages = []*Message{
				{ID: "msg-hover-user", IsUser: true, Text: "Investigate hover"},
				msg,
			}
			app.markChat()
			tt.Frame()
			tt.Frame()

			label := app.t("chat.working")
			rect, ok := tt.Find(label)
			if !ok {
				t.Fatalf("expected main chat work status %q, texts=%q", label, tt.Texts())
			}

			unhovered := sampleToggleHoverPixel(tt, rect)
			tt.MoveTo(ui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2})
			tt.Advance(220 * time.Millisecond)
			hovered := sampleToggleHoverPixel(tt, rect)
			if hovered == unhovered {
				t.Fatalf("expected main chat work header hover highlight to differ from unhovered %v", unhovered)
			}

			// Trigger chatRev, turnRev, and activityRev bumps while pointer stays on work-hdr.
			for step := 1; step <= 4; step++ {
				msg.Tools.Items = append(msg.Tools.Items, &ToolCallItem{
					ID:      fmt.Sprintf("ti-%d", step+1),
					Kind:    "tool",
					Label:   fmt.Sprintf("Inspect file %d", step),
					Running: true,
				})
				bumpSig(msg.activityRev)
				bumpSig(th.turnRev)
				app.markChat()
				tt.Frame()

				curRect, ok := tt.Find(label)
				if !ok {
					t.Fatalf("step %d: main chat work header %q missing", step, label)
				}
				if got := sampleToggleHoverPixel(tt, curRect); got != hovered {
					t.Fatalf("step %d: main chat work header hover flickered: got %v, want %v (unhovered %v)",
						step, got, hovered, unhovered)
				}
			}

			// Clicking main chat work header while streaming must collapse and re-expand cleanly.
			if err := tt.Click(label); err != nil {
				t.Fatalf("collapse main chat worklog: %v", err)
			}
			tt.Frame()
			if !msg.WorkLiveCollapsed {
				t.Fatal("expected click to set WorkLiveCollapsed during live turn")
			}
			if err := tt.Click(label); err != nil {
				t.Fatalf("re-expand main chat worklog: %v", err)
			}
			tt.Frame()
			if msg.WorkLiveCollapsed {
				t.Fatal("expected second click to clear WorkLiveCollapsed")
			}
		})
	}
}
