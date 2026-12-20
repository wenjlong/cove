package coveui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/remote"
)

func TestBotWorklogInterleavedOrderAndBottomCollapse(t *testing.T) {
	cases := []struct {
		name   string
		dark   bool
		locale string
	}{
		{"light-en", false, "en"},
		{"dark-en", true, "en"},
		{"light-zh", false, "zh-Hans"},
		{"dark-zh", true, "zh-Hans"},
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
			bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "OrderBot", Provider: "claude", OwnerName: "Owner"})
			if err != nil {
				t.Fatal(err)
			}
			chatID := bot.Chats[0].ID

			a.Runner = &stubBotRunner{
				onStart: func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
					done := make(chan struct{})
					go func() {
						defer close(done)
						emit(agent.Event{Kind: agent.EventThinking, Text: "Step 1 thought: "})
						emit(agent.Event{Kind: agent.EventThinking, Text: "inspecting repository config."})
						emit(agent.Event{Kind: agent.EventToolStart, ToolID: "tc-1", ToolLabel: "Read", ToolCommand: "internal/bots/types.go"})
						emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "tc-1"})
						emit(agent.Event{Kind: agent.EventThinking, Text: "Step 2 thought: checking renderer order."})
						emit(agent.Event{Kind: agent.EventToolStart, ToolID: "tc-2", ToolLabel: "Bash", ToolCommand: "go test ./internal/bots"})
						emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "tc-2"})
						emit(agent.Event{Kind: agent.EventText, Text: "Worklog verification complete."})
						emit(agent.Event{Kind: agent.EventDone})
					}()
					return agent.NewRunHandle(func() {}, done), nil
				},
			}

			runKey := a.botRunKey(botViewChat, bot.ID+":"+chatID)
			a.openBotChat(bot.ID, chatID)
			a.startBotChatTurn(bot, chatID, "Verify interleaved worklog")
			frameUntil(t, tt, "interleaved bot turn finish", func() bool { return !a.isBotRunActive(runKey) })
			tt.Frame()
			tt.Frame()

			botSnap := mgr.BotByID(bot.ID)
			msgs := botSnap.Chats[0].Messages
			last := msgs[len(msgs)-1]

			// Expand worklog via top toggle (semantic summary matching normal chat).
			tl := buildBotTimeline(last, last.Text, last.Text)
			if len(tl.groups) != 1 {
				t.Fatalf("expected 1 activity group for %+v, got %d", last, len(tl.groups))
			}
			summary := a.botActivityGroupLabel(tl.groups[0].entries, last.Streaming)
			if summary == "" {
				t.Fatalf("expected non-empty worklog summary for %+v", last)
			}
			if err := tt.Click(summary); err != nil {
				t.Fatalf("click top worklog toggle %q: %v", summary, err)
			}
			tt.Frame()
			tt.Frame()

			if !a.bots.expandedWorklog[last.ID] {
				t.Fatal("expected worklog to expand after top toggle click")
			}

			// Verify exact chronological vertical order: thinking1 < tool1 < thinking2 < tool2 < bottom collapse.
			rThink1, ok1 := tt.Find("Step 1 thought: inspecting repository config.")
			rTool1, ok2 := tt.Find("types.go")
			rThink2, ok3 := tt.Find("Step 2 thought: checking renderer order.")
			rTool2, ok4 := tt.Find("go test ./internal/bots")
			collapseLabel := a.t("bots.worklog.collapse")
			rCollapse, ok5 := tt.Find(collapseLabel)
			if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
				t.Fatalf("expected all interleaved entries + bottom collapse %q visible: ok=(%v,%v,%v,%v,%v) texts=%q",
					collapseLabel, ok1, ok2, ok3, ok4, ok5, tt.Texts())
			}
			if !(rThink1.Y < rTool1.Y && rTool1.Y < rThink2.Y && rThink2.Y < rTool2.Y && rTool2.Y < rCollapse.Y) {
				t.Fatalf("chronological vertical order violated: think1=%.1f tool1=%.1f think2=%.1f tool2=%.1f collapse=%.1f",
					rThink1.Y, rTool1.Y, rThink2.Y, rTool2.Y, rCollapse.Y)
			}

			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" && tc.locale == "zh-Hans" {
				mode := "light"
				if tc.dark {
					mode = "dark"
				}
				savePNG(t, filepath.Join(dir, "issue285-bot-worklog-"+mode+".png"), tt.Image())
			}

			// Clicking the bottom collapse control must collapse the worklog without needing the top toggle.
			if err := tt.Click(collapseLabel); err != nil {
				t.Fatalf("click bottom collapse %q: %v", collapseLabel, err)
			}
			tt.Frame()
			if a.bots.expandedWorklog[last.ID] {
				t.Fatal("expected bottom collapse button to collapse worklog")
			}
			if _, stillCollapse := tt.Find(collapseLabel); tt.HasText("Step 1 thought: inspecting repository config.") || stillCollapse {
				t.Fatalf("expected worklog body to be hidden after bottom collapse, texts=%q", tt.Texts())
			}
			if !tt.HasText(summary) {
				t.Fatalf("expected top worklog summary %q to remain visible after collapse", summary)
			}
		})
	}
}

func TestBotWorklogLegacyFallbackAndBottomCollapse(t *testing.T) {
	a, tt := newHeadlessApp(false, "en")
	defer a.Close()

	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	a.InitBotsManager(mgr)
	bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "LegacyBot", Provider: "claude", OwnerName: "Owner"})
	if err != nil {
		t.Fatal(err)
	}
	chatID := bot.Chats[0].ID

	msg, err := mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{
		Kind:       "assistant",
		Text:       "Legacy reply.",
		Thinking:   "Legacy single thinking trace.",
		ToolCalls:  []bots.BotToolCall{{ID: "legacy-tc-1", Label: "Read", Command: "README.md", Done: true}},
		DurationMS: 4000,
	})
	if err != nil {
		t.Fatal(err)
	}

	a.openBotChat(bot.ID, chatID)
	tt.Frame()
	tt.Frame()

	tl := buildBotTimeline(msg, msg.Text, msg.Text)
	if len(tl.groups) != 1 {
		t.Fatalf("expected 1 legacy activity group, got %d", len(tl.groups))
	}
	summary := a.botActivityGroupLabel(tl.groups[0].entries, msg.Streaming)
	if err := tt.Click(summary); err != nil {
		t.Fatalf("expand legacy worklog: %v", err)
	}
	tt.Frame()

	rThink, okT := tt.Find("Legacy single thinking trace.")
	rTool, okC := tt.Find("README.md")
	collapseLabel := a.t("bots.worklog.collapse")
	rCollapse, okB := tt.Find(collapseLabel)
	if !okT || !okC || !okB {
		t.Fatalf("legacy worklog entries missing: think=%v tool=%v collapse=%v", okT, okC, okB)
	}
	if !(rThink.Y < rTool.Y && rTool.Y < rCollapse.Y) {
		t.Fatalf("legacy vertical order violated: think=%.1f tool=%.1f collapse=%.1f", rThink.Y, rTool.Y, rCollapse.Y)
	}

	if err := tt.Click(collapseLabel); err != nil {
		t.Fatalf("collapse legacy worklog from bottom: %v", err)
	}
	tt.Frame()
	if a.bots.expandedWorklog[msg.ID] {
		t.Fatal("expected legacy worklog collapsed after clicking bottom collapse")
	}
}

func TestRemoteBotWorklogInterleavedOrderAndBottomCollapse(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
	}{
		{"light-en", false, "en"},
		{"dark-zh", true, "zh-Hans"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tt := newHeadlessApp(tc.dark, tc.locale)
			defer app.Close()

			var msg bots.BotMessage
			msg.ID = "rmsg-interleaved-1"
			msg.Kind = "assistant"
			msg.Text = "Remote answer ready."
			msg.DurationMS = 6000
			msg.AppendThinking("Remote thought one.")
			msg.ApplyToolStart(agent.Event{Kind: agent.EventToolStart, ToolID: "rtc-1", ToolLabel: "Read", ToolCommand: "remote_a.go"}, false, nil)
			msg.ApplyToolEnd(agent.Event{Kind: agent.EventToolEnd, ToolID: "rtc-1"}, false, nil)
			msg.AppendThinking("Remote thought two.")
			msg.ApplyToolStart(agent.Event{Kind: agent.EventToolStart, ToolID: "rtc-2", ToolLabel: "Bash", ToolCommand: "go vet ./..."}, false, nil)
			msg.ApplyToolEnd(agent.Event{Kind: agent.EventToolEnd, ToolID: "rtc-2"}, false, nil)

			// Round-trip through remote.BotsSnapshot JSON to verify wire preservation.
			wireSnap := remote.BotsSnapshot{
				Bots: []*bots.Bot{{
					ID:       "rbot-order",
					Name:     "Remote Order",
					Avatar:   "whale",
					Provider: "claude",
					Chats: []bots.BotChat{{
						ID:       "rchat-order",
						Title:    "General",
						Messages: []bots.BotMessage{msg},
					}},
				}},
			}
			raw, err := json.Marshal(wireSnap)
			if err != nil {
				t.Fatalf("marshal snapshot: %v", err)
			}
			var decoded remote.BotsSnapshot
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("unmarshal snapshot: %v", err)
			}

			r := attachSyntheticRemoteBots(app, decoded)
			tt.Frame()
			tt.Frame()

			tl := buildBotTimeline(msg, msg.Text, msg.Text)
			summary := app.botActivityGroupLabel(tl.groups[0].entries, false)
			if err := tt.Click(summary); err != nil {
				t.Fatalf("expand remote worklog %q: %v", summary, err)
			}
			tt.Frame()
			tt.Frame()

			rThink1, ok1 := tt.Find("Remote thought one.")
			rTool1, ok2 := tt.Find("remote_a.go")
			rThink2, ok3 := tt.Find("Remote thought two.")
			rTool2, ok4 := tt.Find("go vet ./...")
			collapseLabel := app.t("bots.worklog.collapse")
			rCollapse, ok5 := tt.Find(collapseLabel)
			if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
				t.Fatalf("remote interleaved entries missing: ok=(%v,%v,%v,%v,%v) texts=%q",
					ok1, ok2, ok3, ok4, ok5, tt.Texts())
			}
			if !(rThink1.Y < rTool1.Y && rTool1.Y < rThink2.Y && rThink2.Y < rTool2.Y && rTool2.Y < rCollapse.Y) {
				t.Fatalf("remote vertical order violated: think1=%.1f tool1=%.1f think2=%.1f tool2=%.1f collapse=%.1f",
					rThink1.Y, rTool1.Y, rThink2.Y, rTool2.Y, rCollapse.Y)
			}

			if err := tt.Click(collapseLabel); err != nil {
				t.Fatalf("collapse remote worklog from bottom %q: %v", collapseLabel, err)
			}
			tt.Frame()
			if r.botsUI.expandedWorklog[msg.ID] {
				t.Fatal("expected remote worklog collapsed after clicking bottom collapse")
			}
			if _, stillCollapse := tt.Find(collapseLabel); tt.HasText("Remote thought one.") || stillCollapse {
				t.Fatalf("expected remote worklog body hidden after bottom collapse, texts=%q", tt.Texts())
			}
		})
	}
}

func TestBotStreamingInterleavedTimelineMatchesMainChat(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
	}{
		{"light-en", false, "en"},
		{"dark-en", true, "en"},
		{"light-zh", false, "zh-Hans"},
		{"dark-zh", true, "zh-Hans"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()

			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			a.InitBotsManager(mgr)
			bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "OpsBot", Provider: "claude", OwnerName: "Owner"})
			if err != nil {
				t.Fatal(err)
			}
			chatID := bot.Chats[0].ID

			stepMid := make(chan struct{})
			stepFinish := make(chan struct{})
			var turnStarted atomic.Bool
			a.Runner = &stubBotRunner{
				onStart: func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
					done := make(chan struct{})
					if !turnStarted.CompareAndSwap(false, true) {
						go func() {
							defer close(done)
							emit(agent.Event{Kind: agent.EventDone})
						}()
						return agent.NewRunHandle(func() {}, done), nil
					}
					go func() {
						defer close(done)
						// Phase 1: read 2 files + run 1 command, then post progress update 1.
						emit(agent.Event{Kind: agent.EventToolStart, ToolID: "p1-r1", ToolKind: "file", ToolAction: agent.ToolActionRead, ToolTarget: "config/routes.json", ToolLabel: "Read config/routes.json"})
						emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "p1-r1"})
						emit(agent.Event{Kind: agent.EventToolStart, ToolID: "p1-r2", ToolKind: "file", ToolAction: agent.ToolActionRead, ToolTarget: "config/models.json", ToolLabel: "Read config/models.json"})
						emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "p1-r2"})
						emit(agent.Event{Kind: agent.EventToolStart, ToolID: "p1-c1", ToolKind: "command", ToolAction: agent.ToolActionCommand, ToolCommand: "curl -s https://example.test/health", ToolLabel: "Bash"})
						emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "p1-c1"})
						emit(agent.Event{Kind: agent.EventText, Text: "Phase 1 complete: verified routing config."})

						// Phase 2: start a search + running command so we can inspect live interleaved streaming.
						emit(agent.Event{Kind: agent.EventToolStart, ToolID: "p2-s1", ToolKind: "search", ToolAction: agent.ToolActionSearch, ToolTarget: "probeApiKeyConfigured", ToolLabel: "Grep probeApiKeyConfigured"})
						emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "p2-s1"})
						emit(agent.Event{Kind: agent.EventToolStart, ToolID: "p2-c1", ToolKind: "command", ToolAction: agent.ToolActionCommand, ToolCommand: "go test ./internal/bots", ToolLabel: "Bash"})
						close(stepMid)

						<-stepFinish
						emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "p2-c1"})
						emit(agent.Event{Kind: agent.EventText, Text: "Phase 2 complete: all probe checks passed."})
						emit(agent.Event{Kind: agent.EventDone})
					}()
					return agent.NewRunHandle(func() {}, done), nil
				},
			}

			runKey := a.botRunKey(botViewChat, bot.ID+":"+chatID)
			a.openBotChat(bot.ID, chatID)
			a.startBotChatTurn(bot, chatID, "Sync upstream models")

			<-stepMid
			frameUntil(t, tt, "live interleaved phase 2 visible", func() bool {
				return tt.HasText("Phase 1 complete: verified routing config.") && tt.HasText(a.t("chat.usingToolOne"))
			})
			tt.Frame()

			// While streaming: top status shows Working... without a duplicate bottom Running spinner
			// inside the transcript (only the left sidebar "Running" filter pill uses status.running).
			if !tt.HasText(a.t("chat.working")) {
				t.Fatalf("expected top working status %q, texts=%q", a.t("chat.working"), tt.Texts())
			}
			runningCount := 0
			for _, txt := range tt.Texts() {
				if txt == a.t("status.running") {
					runningCount++
				}
			}
			if runningCount > 1 {
				t.Fatalf("expected no duplicate %q indicator inside transcript during streaming (count=%d), texts=%q",
					a.t("status.running"), runningCount, tt.Texts())
			}
			// Collapsed active group shows shimmer preview of running command.
			if !tt.HasText(a.t("tool.runningCommand") + " go test ./internal/bots") {
				t.Fatalf("expected live shimmer preview for running command, texts=%q", tt.Texts())
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" && tc.locale == "zh-Hans" {
				mode := "light"
				if tc.dark {
					mode = "dark"
				}
				savePNG(t, filepath.Join(dir, "bot-stream-interleaved-live-"+mode+".png"), tt.Image())
			}

			// Finish the turn and verify chronological interleaved layout:
			// statusHeader < group1 < phase1Prose < group2 < phase2Prose.
			close(stepFinish)
			frameUntil(t, tt, "interleaved stream finish", func() bool { return !a.isBotRunActive(runKey) })
			tt.Frame()
			tt.Frame()

			botSnap := mgr.BotByID(bot.ID)
			msgs := botSnap.Chats[0].Messages
			last := msgs[len(msgs)-1]
			tl := buildBotTimeline(last, last.Text, last.Text)
			if len(tl.groups) != 2 {
				t.Fatalf("expected 2 interleaved activity groups, got %d (%+v)", len(tl.groups), tl.groups)
			}
			g1Label := a.botActivityGroupLabel(tl.groups[0].entries, false)
			g2Label := a.botActivityGroupLabel(tl.groups[1].entries, false)

			rG1, ok1 := tt.Find(g1Label)
			rP1, ok2 := tt.Find("Phase 1 complete: verified routing config.")
			rG2, ok3 := tt.Find(g2Label)
			rP2, ok4 := tt.Find("Phase 2 complete: all probe checks passed.")
			if !ok1 || !ok2 || !ok3 || !ok4 {
				t.Fatalf("expected interleaved timeline elements visible: ok=(%v,%v,%v,%v) g1=%q g2=%q texts=%q",
					ok1, ok2, ok3, ok4, g1Label, g2Label, tt.Texts())
			}
			if !(rG1.Y < rP1.Y && rP1.Y < rG2.Y && rG2.Y < rP2.Y) {
				t.Fatalf("interleaved vertical order violated: g1=%.1f p1=%.1f g2=%.1f p2=%.1f",
					rG1.Y, rP1.Y, rG2.Y, rP2.Y)
			}

			// Expanding group 2 reveals only group 2's tools without expanding group 1.
			if err := tt.Click(g2Label); err != nil {
				t.Fatalf("expand group 2 %q: %v", g2Label, err)
			}
			tt.Frame()
			if !tt.HasText("probeApiKeyConfigured") || tt.HasText("routes.json") {
				t.Fatalf("expected only group 2 expanded, texts=%q", tt.Texts())
			}

			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" && tc.locale == "zh-Hans" {
				mode := "light"
				if tc.dark {
					mode = "dark"
				}
				savePNG(t, filepath.Join(dir, "bot-stream-interleaved-done-"+mode+".png"), tt.Image())
			}
		})
	}
}
