package coveui

import (
	"context"
	"path/filepath"
	"testing"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
)

func seedThreadSettingsUIRepoAndThread(t *testing.T, app *App, th core.Thread) core.Thread {
	t.Helper()
	ctx := context.Background()
	app.clearDemoData()
	if app.ensureEngine() == nil {
		t.Fatal("workspace engine unavailable")
	}
	repo, err := app.workspaceMutator().UpsertRepo(ctx, core.Repo{
		ID: "repo-ui-settings", Name: "Settings UI", Path: t.TempDir(), BaseBranch: "main",
	})
	if err != nil {
		t.Fatalf("UpsertRepo: %v", err)
	}
	th.RepoID = repo.ID
	th.RepoName = repo.Name
	if th.Workspace == "" {
		th.Workspace = "worktree"
	}
	if th.WorktreePath == "" {
		th.WorktreePath = filepath.Join(repo.Path, th.ID)
	}
	if th.Branch == "" {
		th.Branch = "feat/" + th.ID
	}
	if th.Status == "" {
		th.Status = "ready"
	}
	out, err := app.workspaceMutator().RegisterThread(ctx, th)
	if err != nil {
		t.Fatalf("RegisterThread: %v", err)
	}
	return out
}

func loadSavedThreadForTest(t *testing.T, path, threadID string) config.SavedThread {
	t.Helper()
	loaded, err := config.Load(path)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	for _, th := range loaded.Threads {
		if th.ID == threadID {
			return th
		}
	}
	t.Fatalf("thread %q not persisted: %+v", threadID, loaded.Threads)
	return config.SavedThread{}
}

func TestThreadSettingsUIFlowsLightAndDark(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
			thRec := seedThreadSettingsUIRepoAndThread(t, app, core.Thread{
				ID: "th-ui-settings", Title: "Generated settings",
				Provider: "claude", Model: "Claude", ModelID: "sonnet", PermissionMode: agent.ModeClaudeManual,
				SessionID: "session-goal",
			})
			app.selectThread(thRec.ID)
			tester.SetLocale("en")
			th := app.threadByID(thRec.ID)
			if th == nil {
				t.Fatal("seeded thread view missing")
			}
			frameUntil(t, tester, "settings thread rendered", func() bool {
				return tester.HasText("Generated settings")
			})

			// Rename through the tab rename flow updates canonical custom title.
			app.startRenameTab("en", app.focusedPane(), app.activeTab())
			app.RenameTab.Draft = "Custom settings"
			app.commitRenameTab()
			frameUntil(t, tester, "renamed title canonical and rendered", func() bool {
				canonical, err := app.workspaceReader().ThreadByID(thRec.ID)
				return err == nil && canonical.CustomTitle == "Custom settings" && canonical.Title == "Generated settings" &&
					th.CustomTitle == "Custom settings" && th.displayTitle() == "Custom settings" &&
					app.tabTitle("en", app.activeTab()) == "Custom settings" &&
					tester.HasText("Custom settings")
			})

			// Model/effort selection through the model picker handler.
			pane := app.focusedPane()
			tab := app.activeTab()
			app.ModelPicker.PaneID, app.ModelPicker.TabID = pane.ID, tab.ID
			app.applyPickedModel(ProviderClaude, "opus", "xhigh")
			frameUntil(t, tester, "model/effort canonical and rendered", func() bool {
				canonical, err := app.ensureEngine().ThreadByID(thRec.ID)
				return err == nil && canonical.ModelID == "opus" && canonical.Effort == "xhigh" &&
					th.ModelID == "opus" && th.Effort == "xhigh" && th.ModelLabel != ""
			})
			tester.Frame()

			// Permission mode through the composer mode picker popover.
			label, _ := app.composerMode(ProviderClaude, th.Mode, app.effectiveWorkDir(th), th.SessionMode)
			if err := tester.Click(label + " ▾"); err != nil {
				t.Fatalf("open mode picker (%q): %v", label, err)
			}
			frameUntil(t, tester, "mode choices shown", func() bool {
				return tester.HasText(app.t("perm.claude.plan"))
			})
			if err := tester.Click(app.t("perm.claude.plan")); err != nil {
				t.Fatalf("select plan mode: %v", err)
			}
			wantMode := agent.NormalizePermissionMode(agent.ProviderClaude, agent.ModePlan)
			frameUntil(t, tester, "permission canonical and rendered", func() bool {
				canonical, err := app.ensureEngine().ThreadByID(thRec.ID)
				return err == nil && canonical.PermissionMode == wantMode && th.Mode == wantMode
			})

			// Goal reports commit normalized goal metadata and status transitions.
			msg := &Message{ID: "goal-msg"}
			app.applyStreamFixtureEventForTest(th, msg, agent.Event{
				Kind: agent.EventGoal, SessionID: "session-goal",
				Goal: &agent.Goal{ID: "g-1", Objective: "  Ship settings  ", Status: "active"},
			}, nil, false)
			frameUntil(t, tester, "goal set canonically", func() bool {
				canonical, err := app.ensureEngine().ThreadByID(thRec.ID)
				return err == nil && canonical.Goal != nil && canonical.Goal.Objective == "Ship settings" &&
					canonical.Goal.Status == "active" && th.goal != nil && th.goal.Objective == "Ship settings"
			})
			app.applyStreamFixtureEventForTest(th, msg, agent.Event{
				Kind: agent.EventGoal, SessionID: "session-goal",
				Goal: &agent.Goal{ID: "g-1", Objective: "Ship settings", Status: "paused"},
			}, nil, false)
			frameUntil(t, tester, "goal status transition canonically committed", func() bool {
				canonical, err := app.ensureEngine().ThreadByID(thRec.ID)
				return err == nil && canonical.Goal != nil && canonical.Goal.Status == "paused" &&
					th.goal != nil && th.goal.Status == "paused"
			})
			if saved := loadSavedThreadForTest(t, app.PrefsPath, thRec.ID); saved.Goal == nil || saved.Goal.Status != "paused" {
				t.Fatalf("persisted goal = %+v", saved.Goal)
			}

			// Session replacement clears session-scoped goal and commits the new
			// session through the workspace seam.
			app.setThreadSession(th, "session-replaced")
			frameUntil(t, tester, "session replaced canonically", func() bool {
				canonical, err := app.ensureEngine().ThreadByID(thRec.ID)
				return err == nil && canonical.SessionID == "session-replaced" && canonical.Goal == nil &&
					!canonical.ForkPending && th.SessionID == "session-replaced" && th.goal == nil && !th.ForkPending
			})

			// Forking a conversation creates a canonical thread with fork pending,
			// and a session acknowledgement clears the pending fork.
			forked := app.forkThreadToNewTab(app.focusedPane(), th)
			if forked == nil {
				t.Fatal("fork did not create a thread")
			}
			frameUntil(t, tester, "fork pending canonical", func() bool {
				canonical, err := app.ensureEngine().ThreadByID(forked.ID)
				return err == nil && canonical.ForkPending && canonical.SessionID == "session-replaced" &&
					forked.ForkPending && forked.SessionID == "session-replaced"
			})
			app.applyStreamFixtureEventForTest(forked, &Message{}, agent.Event{Kind: agent.EventSession, SessionID: "forked-session"}, nil, false)
			frameUntil(t, tester, "fork session acknowledged canonically", func() bool {
				canonical, err := app.ensureEngine().ThreadByID(forked.ID)
				return err == nil && !canonical.ForkPending && canonical.SessionID == "forked-session" &&
					!forked.ForkPending && forked.SessionID == "forked-session"
			})

			// Handoff creates a canonical target with handoff provenance, goal, and
			// receiving-agent permission mode.
			app.Runner = &featureCaptureRunner{}
			app.ensureEngine().SetRunner(app.Runner)
			h := app.makeHandoff(th, handoffContinue, ProviderCodex, "", "", false)
			target := app.startHandoff(app.focusedPane(), th, h, "continue the work")
			if target == nil {
				t.Fatal("handoff did not create a target thread")
			}
			frameUntil(t, tester, "handoff metadata canonical", func() bool {
				canonical, err := app.ensureEngine().ThreadByID(target.ID)
				return err == nil && canonical.HandoffSource == thRec.ID && canonical.HandoffGoal == handoffClip(h.goal, 8000) &&
					target.HandoffSource == thRec.ID && canonical.PermissionMode == h.mode && target.Mode == h.mode
			})

			// Unread and pin actions update canonical shared metadata and sidebar
			// presentation.
			app.setThreadUnread(th, true)
			app.togglePinThread(thRec.ID)
			frameUntil(t, tester, "unread and pin canonical and rendered", func() bool {
				canonical, err := app.ensureEngine().ThreadByID(thRec.ID)
				if err != nil || !canonical.Unread || !canonical.Pinned || !th.Unread || !th.Pinned {
					return false
				}
				row := sidebarRowByKey(t, app, tc.dark, "sess-"+thRec.ID)
				return row.unread && row.pinned
			})

			// Canonical state is persisted through the Engine single writer.
			saved := loadSavedThreadForTest(t, app.PrefsPath, thRec.ID)
			if saved.CustomTitle != "Custom settings" || saved.ModelID != "opus" || saved.Effort != "xhigh" ||
				saved.SessionID != "session-replaced" || !saved.Pinned || !saved.Unread || saved.Goal != nil {
				t.Fatalf("persisted thread settings = %+v", saved)
			}
			if saved.HandoffSource != "" {
				t.Fatalf("source thread unexpectedly gained handoff metadata: %+v", saved)
			}
			forkedSaved := loadSavedThreadForTest(t, app.PrefsPath, forked.ID)
			if forkedSaved.SessionID != "forked-session" {
				t.Fatalf("persisted forked thread = %+v", forkedSaved)
			}
			handoffSaved := loadSavedThreadForTest(t, app.PrefsPath, target.ID)
			if handoffSaved.HandoffSource != thRec.ID || handoffSaved.HandoffGoal != handoffClip(h.goal, 8000) {
				t.Fatalf("persisted handoff thread = %+v", handoffSaved)
			}
		})
	}
}

func TestThreadSettingsUIServiceTierAndContextWindowFlowsLightAndDark(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
			ctx := context.Background()

			app.clearDemoData()
			if app.ensureEngine() == nil {
				t.Fatal("workspace engine unavailable")
			}
			repo, err := app.workspaceMutator().UpsertRepo(ctx, core.Repo{
				ID: "repo-ui-picker", Name: "Picker UI", Path: t.TempDir(), BaseBranch: "main",
			})
			if err != nil {
				t.Fatalf("UpsertRepo: %v", err)
			}
			hermes, err := app.workspaceMutator().RegisterThread(ctx, core.Thread{
				ID: "th-ui-hermes", RepoID: repo.ID, RepoName: repo.Name, Title: "Hermes settings",
				Provider: "hermes", Model: "Hermes", Workspace: "quick", Status: "ready",
			})
			if err != nil {
				t.Fatalf("RegisterThread Hermes: %v", err)
			}
			if _, err := app.workspaceMutator().ApplyThreadSessionConfig(ctx, hermes.ID, agent.SessionConfig{
				ServiceTiers: []agent.ServiceTier{{ID: "default"}, {ID: "fast"}}, CurrentTier: "default",
			}); err != nil {
				t.Fatalf("ApplyThreadSessionConfig Hermes: %v", err)
			}
			buddy, err := app.workspaceMutator().RegisterThread(ctx, core.Thread{
				ID: "th-ui-buddy", RepoID: repo.ID, RepoName: repo.Name, Title: "CodeBuddy settings",
				Provider: "codebuddy", Model: "CodeBuddy", Workspace: "quick", Status: "ready",
			})
			if err != nil {
				t.Fatalf("RegisterThread CodeBuddy: %v", err)
			}
			if _, err := app.workspaceMutator().ApplyThreadSessionConfig(ctx, buddy.ID, agent.SessionConfig{
				ContextWindow: &agent.ContextWindowConfig{
					Current: "200000",
					Choices: []agent.ContextWindowChoice{{Value: "200000", Label: "200K"}, {Value: "1000000", Label: "1M"}},
				},
			}); err != nil {
				t.Fatalf("ApplyThreadSessionConfig CodeBuddy: %v", err)
			}
			app.selectThread(hermes.ID)
			tester.SetLocale("en")
			thHermes := app.threadByID(hermes.ID)
			frameUntil(t, tester, "Hermes thread rendered", func() bool {
				return tester.HasText("Hermes settings")
			})

			// Service tier picker flow.
			if err := tester.Click("Hermes ▾"); err != nil {
				t.Fatalf("open Hermes model/speed picker: %v", err)
			}
			frameUntil(t, tester, "speed choices shown", func() bool {
				return tester.HasText(app.t("speed.fast"))
			})
			if err := tester.Click(app.t("speed.fast")); err != nil {
				t.Fatalf("pick fast tier: %v", err)
			}
			frameUntil(t, tester, "service tier canonical and rendered", func() bool {
				canonical, err := app.ensureEngine().ThreadByID(hermes.ID)
				return err == nil && canonical.ServiceTier == "fast" && thHermes.ServiceTier == "fast"
			})
			if saved := loadSavedThreadForTest(t, app.PrefsPath, hermes.ID); saved.ServiceTier != "fast" {
				t.Fatalf("persisted service tier = %q", saved.ServiceTier)
			}

			// Context window picker flow.
			app.selectThread(buddy.ID)
			thBuddy := app.threadByID(buddy.ID)
			frameUntil(t, tester, "CodeBuddy thread rendered", func() bool {
				return tester.HasText("CodeBuddy settings")
			})
			tester.Frame()
			if err := tester.Click("CodeBuddy ▾"); err != nil {
				t.Fatalf("open CodeBuddy model/context picker: %v", err)
			}
			frameUntil(t, tester, "context window choices shown", func() bool {
				return tester.HasText(app.t("picker.contextWindow")) && tester.HasText("1M")
			})
			if err := tester.Click("1M"); err != nil {
				t.Fatalf("pick 1M context window: %v", err)
			}
			frameUntil(t, tester, "context window canonical and rendered", func() bool {
				canonical, err := app.ensureEngine().ThreadByID(buddy.ID)
				return err == nil && canonical.ContextWindowID == "1000000" && canonical.ContextWindow == 200000 &&
					thBuddy.ContextWindowID == "1000000" && thBuddy.ContextWindow == 200000
			})
			if saved := loadSavedThreadForTest(t, app.PrefsPath, buddy.ID); saved.ContextWindowID != "1000000" || saved.ContextWindow != 200000 {
				t.Fatalf("persisted context window = %+v", saved)
			}
		})
	}
}

func TestThreadSettingsUIFailureKeepsCommittedStateAndShowsFeedbackLightAndDark(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
			thRec := seedThreadSettingsUIRepoAndThread(t, app, core.Thread{
				ID: "th-ui-failure", Title: "Stable title",
				Provider: "claude", Model: "Claude", ModelID: "sonnet", PermissionMode: agent.ModeClaudeManual,
				SessionID: "stable-session",
			})
			app.selectThread(thRec.ID)
			tester.SetLocale("en")
			th := app.threadByID(thRec.ID)
			frameUntil(t, tester, "failure thread rendered", func() bool {
				return tester.HasText("Stable title")
			})
			wantMode := agent.NormalizePermissionMode(agent.ProviderClaude, agent.ModePlan)
			eng := app.ensureEngine()

			// Close the Engine so subsequent semantic settings mutations fail
			// while canonical reads remain available as the last committed state.
			if err := eng.Close(); err != nil {
				t.Fatalf("Engine.Close: %v", err)
			}
			feedback := app.t("toast.threadUpdateFailed")

			// Failed title rename keeps the committed title and shows feedback.
			app.startRenameTab("en", app.focusedPane(), app.activeTab())
			app.RenameTab.Draft = "Uncommitted title"
			app.commitRenameTab()
			frameUntil(t, tester, "failed rename feedback", func() bool {
				return tester.HasText(feedback) && th.CustomTitle == "" && th.Title == "Stable title"
			})

			// Failed model/effort selection leaves canonical model/effort intact.
			app.ModelPicker.PaneID, app.ModelPicker.TabID = app.focusedPane().ID, app.activeTab().ID
			app.applyPickedModel(ProviderClaude, "opus", "low")
			tester.Frame()
			if canonical, err := eng.ThreadByID(thRec.ID); err != nil || canonical.ModelID != "sonnet" || canonical.Effort != "" ||
				th.ModelID != "sonnet" || th.Effort != "" {
				t.Fatalf("failed model mutation changed state: canonical=%+v view=%+v err=%v", canonical, th, err)
			}

			// Failed permission change leaves canonical mode intact.
			label, _ := app.composerMode(ProviderClaude, th.Mode, app.effectiveWorkDir(th), th.SessionMode)
			if err := tester.Click(label + " ▾"); err != nil {
				t.Fatalf("open mode picker after close: %v", err)
			}
			frameUntil(t, tester, "mode picker shown after close", func() bool {
				return tester.HasText(app.t("perm.claude.plan"))
			})
			if err := tester.Click(app.t("perm.claude.plan")); err != nil {
				t.Fatalf("click plan mode after close: %v", err)
			}
			tester.Frame()
			if canonical, err := eng.ThreadByID(thRec.ID); err != nil || canonical.PermissionMode == wantMode ||
				canonical.PermissionMode != agent.ModeClaudeManual || th.Mode != agent.ModeClaudeManual {
				t.Fatalf("failed permission mutation changed state: canonical=%+v view=%+v err=%v", canonical, th, err)
			}

			// Failed unread and pin mutations leave canonical flags unchanged.
			app.setThreadUnread(th, true)
			app.togglePinThread(thRec.ID)
			tester.Frame()
			if canonical, err := eng.ThreadByID(thRec.ID); err != nil || canonical.Unread || canonical.Pinned || th.Unread || th.Pinned {
				t.Fatalf("failed unread/pin changed state: canonical=%+v view=%+v err=%v", canonical, th, err)
			}

			// Failed goal mutation leaves the committed (nil) goal and feedback.
			app.applyStreamFixtureEventForTest(th, &Message{ID: "failed-goal"}, agent.Event{
				Kind: agent.EventGoal, SessionID: "stable-session",
				Goal: &agent.Goal{ID: "g-bad", Objective: "Should not persist", Status: "active"},
			}, nil, false)
			frameUntil(t, tester, "failed goal feedback", func() bool {
				canonical, err := eng.ThreadByID(thRec.ID)
				return err == nil && canonical.Goal == nil && th.goal == nil && tester.HasText(feedback)
			})
		})
	}
}
