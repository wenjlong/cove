package coveui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/git"
	"cove/internal/remote"
)

func TestRemoteCrossHostTabsFilesPRReviewAgentsAndInbox(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
	}{
		{"light-en", false, "en"},
		{"dark-zh", true, "zh-Hans"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)

			var fileSaved, reviewSaved, prRefreshed atomic.Bool
			var currentFile = "package main\n"
			var notes []config.SavedReviewNote

			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/v1/auth/me", func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(remote.AuthMeResponse{
					Device: remote.PublicDevice{
						ID:     "dev-self",
						Kind:   remote.DeviceKindDesktop,
						Name:   "Client Mac",
						Scopes: []string{remote.ScopeWorkspace, remote.ScopeTerminal, remote.ScopeAdmin},
					},
					Host: core.HostInfo{Name: "Studio Host"},
				})
			})
			mux.HandleFunc("GET /api/v1/control", func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(map[string]any{
					"controllers": map[string]remote.ThreadController{
						"rth-1": {ThreadID: "rth-1", DeviceID: "dev-other", DeviceName: "Office Mac"},
					},
				})
			})
			mux.HandleFunc("GET /api/v1/snapshot", func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(core.Snapshot{
					Host: core.HostInfo{Name: "Studio Host", Online: true},
					Repos: []core.Repo{
						{ID: "repo-1", Name: "cove-demo", Path: "/work/cove-demo", BaseBranch: "main"},
					},
					Agents: []core.AgentInfo{
						{
							ID: "codex", Name: "Codex", Label: "Codex CLI", Enabled: true, Installed: true,
							Models:      []core.ModelOption{{ID: "gpt-5", Label: "GPT-5"}},
							Permissions: []core.PermissionOption{{ID: agent.ModeCodexWorkspaceWrite, Label: "Workspace Write"}},
						},
					},
					Threads: []core.Thread{
						{
							ID: "rth-1", RepoID: "repo-1", RepoName: "cove-demo", Title: "Remote feature",
							Branch: "feat/remote", Provider: "codex", Model: "GPT-5", ModelID: "gpt-5",
							Status: "waiting", Unread: true, PRNumber: "#42", PRURL: "https://github.com/example/cove/pull/42",
							PermissionMode: agent.ModeCodexWorkspaceWrite,
						},
					},
					Approvals: []core.Approval{
						{ID: "ap-1", ThreadID: "rth-1", ToolName: "bash", Command: "go test ./..."},
					},
					EventSeq: 10,
				})
			})
			mux.HandleFunc("GET /api/v1/events", func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, ": connected\n\n")
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			})
			mux.HandleFunc("GET /api/v1/threads/rth-1", func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(core.Thread{
					ID: "rth-1", RepoID: "repo-1", RepoName: "cove-demo", Title: "Remote feature",
					Branch: "feat/remote", Provider: "codex", Model: "GPT-5", ModelID: "gpt-5",
					Status: "ready", PRNumber: "#42", PRURL: "https://github.com/example/cove/pull/42",
					PermissionMode:    agent.ModeCodexWorkspaceWrite,
					AvailableCommands: []agent.SlashCommand{{Name: "review", Description: "Review changes"}},
					ReviewNotes:       notes,
					Messages: []core.Message{
						{ID: "m1", Role: "user", Text: "Check remote"},
						{
							ID: "m2", Role: "assistant", Text: "Updated `main.go`.",
							ReasoningSteps: []string{"Inspecting remote workspace"},
							Tools:          []core.ToolCall{{ID: "t1", Label: "Read main.go", Output: "package main"}},
							PlanSteps:      []core.PlanStep{{ID: "p1", Title: "Verify build", Status: "done"}},
						},
					},
				})
			})
			mux.HandleFunc("PUT /api/v1/threads/rth-1/unread", func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, "{}")
			})
			mux.HandleFunc("GET /api/v1/threads/rth-1/diff", func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(map[string]any{
					"files": []core.DiffFile{
						{Name: "main.go", Path: "main.go", ChangeKind: "M", Added: 1, Lines: []core.DiffLine{{Kind: "addition", LineNumber: 1, Text: "package main"}}},
					},
				})
			})
			mux.HandleFunc("GET /api/v1/threads/rth-1/files", func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(map[string]any{
					"entries": []core.FileEntry{{Name: "main.go", Path: "main.go", Size: 13}},
				})
			})
			mux.HandleFunc("GET /api/v1/threads/rth-1/file", func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(core.FileContent{Path: "main.go", Content: currentFile, Size: int64(len(currentFile))})
			})
			mux.HandleFunc("PUT /api/v1/threads/rth-1/file", func(w http.ResponseWriter, r *http.Request) {
				var body struct{ Path, Content string }
				_ = json.NewDecoder(r.Body).Decode(&body)
				currentFile = body.Content
				fileSaved.Store(true)
				fmt.Fprint(w, `{"ok":true}`)
			})
			mux.HandleFunc("POST /api/v1/threads/rth-1/review-notes", func(w http.ResponseWriter, r *http.Request) {
				var n config.SavedReviewNote
				_ = json.NewDecoder(r.Body).Decode(&n)
				n.ID = "rn-1"
				notes = append(notes, n)
				reviewSaved.Store(true)
				json.NewEncoder(w).Encode(map[string]any{"notes": notes})
			})
			mux.HandleFunc("GET /api/v1/threads/rth-1/pr", func(w http.ResponseWriter, r *http.Request) {
				prRefreshed.Store(true)
				json.NewEncoder(w).Encode(core.PRDetails{
					Found: true, Number: "#42", URL: "https://github.com/example/cove/pull/42",
					Title: "Remote desktop client", State: "OPEN", CI: "failed",
					Checks:   []git.PRCheck{{Name: "unit-tests", State: git.CheckFailed, RunID: "99"}},
					Comments: []git.PRComment{{Path: "main.go", Line: 1, Body: "Add doc comment"}},
				})
			})
			mux.HandleFunc("GET /api/v1/repos/repo-1/worktrees", func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(map[string]any{
					"worktrees": []core.WorktreeEntry{{Path: "/work/cove-demo-wt", Branch: "feat/remote"}},
				})
			})
			mux.HandleFunc("GET /api/v1/host/settings", func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(core.HostSettings{WorktreeRoot: "/work/wt", RunSetupScript: true, EnabledAgents: []string{"codex"}})
			})
			mux.HandleFunc("GET /api/v1/host/agents", func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(map[string]any{
					"agents": []core.HostAgentStatus{{ID: "codex", Name: "Codex", Label: "Codex CLI", Enabled: true, Installed: true, Version: "0.99.0"}},
				})
			})
			mux.HandleFunc("GET /api/v1/host/quota", func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(map[string]any{
					"quotas": []core.HostQuotaEntry{{Provider: "codex", Label: "Codex CLI", Status: "ok", Summary: "Pro · 22%"}},
				})
			})
			mux.HandleFunc("GET /api/v1/devices", func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(map[string]any{
					"devices": []remote.PublicDevice{{ID: "dev-self", Name: "Client Mac", Scopes: []string{remote.ScopeWorkspace, remote.ScopeTerminal, remote.ScopeAdmin}}},
				})
			})

			srv := httptest.NewServer(mux)
			defer srv.Close()
			defer app.Close()

			host := remote.Host{URL: srv.URL, Name: "Studio Host", Token: "tok-1"}
			app.saveHosts([]remote.Host{host})
			app.switchHost(host)

			rw := app.remoteWorkspace()
			frameUntil(t, tester, "remote connected and thread loaded", func() bool {
				return rw != nil && rw.online && rw.details["rth-1"] != nil && rw.meLoaded
			})

			// Verify cross-host tab coexists with local tabs and is excluded from local persistence.
			if len(app.Panes[0].Tabs) < 2 {
				t.Fatalf("expected both local and remote tabs in unified pane, got %d", len(app.Panes[0].Tabs))
			}
			savedPane := app.savePaneLayout(app.chatLayout, map[string]bool{app.threads()[0].ID: true})
			for _, st := range savedPane.Tabs {
				if st.ThreadID == "rth-1" {
					t.Fatal("remote cross-host tab leaked into local pane persistence")
				}
			}

			// Verify controller presence badge from Office Mac is visible.
			tester.Frame()
			if _, ok := tester.Find(app.t("remote.takeControl")); !ok {
				t.Error("expected Take Control button for thread controlled by Office Mac")
			}

			// Open right inspector -> Changes, Files, PR/CI tabs.
			app.ToggleDiffPanel()
			frameUntil(t, tester, "remote diffs loaded", func() bool { return len(rw.files) == 1 })
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				tester.Advance(250 * time.Millisecond)
				savePNG(t, filepath.Join(dir, "crosshost-diff-"+tc.name+".png"), tester.Image())
			}

			// Switch to Files tab, open and save main.go.
			if err := tester.Click(app.t("remote.tabFiles")); err != nil {
				t.Fatal(err)
			}
			frameUntil(t, tester, "remote files listed", func() bool { return len(rw.fileEntries["rth-1"]) == 1 })
			if err := tester.Click("main.go"); err != nil {
				t.Fatal(err)
			}
			frameUntil(t, tester, "remote file opened", func() bool { return rw.openFile["rth-1"] != nil })
			rw.fileDraft["rth-1"].Set("package main\n// edited remotely\n")
			tester.Frame()
			if err := tester.Click(app.t("remote.saveFile")); err != nil {
				t.Fatal(err)
			}
			frameUntil(t, tester, "remote file saved", func() bool { return fileSaved.Load() })

			// Switch to PR / CI tab.
			if err := tester.Click(app.t("remote.tabPR")); err != nil {
				t.Fatal(err)
			}
			frameUntil(t, tester, "remote PR loaded", func() bool { return prRefreshed.Load() && rw.prs["rth-1"] != nil })
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				tester.Advance(250 * time.Millisecond)
				savePNG(t, filepath.Join(dir, "crosshost-pr-"+tc.name+".png"), tester.Image())
			}

			// Verify review note creation via API helper.
			rw.upsertReviewNote("rth-1", config.SavedReviewNote{
				Text:   "Check error return",
				Anchor: config.SavedReviewAnchor{Path: "main.go", Start: 1, End: 1},
			})
			frameUntil(t, tester, "review note saved", func() bool { return reviewSaved.Load() })

			// Open Remote Agents page.
			if err := tester.Click(app.t("agents.title")); err != nil {
				t.Fatal(err)
			}
			frameUntil(t, tester, "remote agents loaded", func() bool { return len(rw.hostAgents) == 1 })
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				tester.Advance(250 * time.Millisecond)
				savePNG(t, filepath.Join(dir, "crosshost-agents-"+tc.name+".png"), tester.Image())
			}

			// Open Unified Inbox (must surface remote pending approval!).
			if err := tester.Click(app.t("inbox.title")); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if _, ok := tester.Find("Remote feature"); !ok {
				t.Error("expected remote waiting/approval thread in unified Inbox")
			}

			// Open Settings -> Remote Host Settings visible.
			app.OpenSettings()
			frameUntil(t, tester, "remote host settings loaded", func() bool { return rw.hostSettings != nil })
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				tester.Advance(250 * time.Millisecond)
				savePNG(t, filepath.Join(dir, "crosshost-settings-"+tc.name+".png"), tester.Image())
			}
		})
	}
}
