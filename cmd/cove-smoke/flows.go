package main

import (
	"context"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"

	"cove/internal/bots"
	"cove/internal/core"
	"cove/internal/remote"
)

const (
	smokeRelaySecret = "cove-smoke-relay-secret"
	smokeRelayHostID = "smoke-host-01"
)

func runLocalTurnFlow(ctx context.Context, bin, root string) ([]string, error) {
	flowDir := filepath.Join(root, "local-turn")
	repoDir := filepath.Join(flowDir, "sample-repo")
	if err := initTempRepo(repoDir); err != nil {
		return nil, err
	}
	env, prefsPath, _ := isolatedEnv(filepath.Join(flowDir, "state"))
	if err := writeIsolatedPrefs(prefsPath); err != nil {
		return nil, err
	}
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	proc, err := startProc(bin, []string{
		"--addr", fmt.Sprintf("127.0.0.1:%d", port),
		"--hook-port", "0",
		"--no-tailscale",
		"--pair-scopes", "workspace,terminal,admin",
		"--host-name", "SmokeLocalHost",
		"--repo", repoDir,
	}, env)
	if err != nil {
		return nil, err
	}
	defer proc.stop()

	pairCode, err := parsePairCode(proc, ctx)
	if err != nil {
		return nil, err
	}
	if err := waitHealthy(ctx, baseURL+"/api/v1/health", http.StatusOK); err != nil {
		return nil, fmt.Errorf("local host health: %w\nlogs:\n%s", err, proc.logs())
	}

	host, err := remote.PairHost(ctx, baseURL, pairCode, "Smoke Local Client")
	if err != nil {
		return nil, fmt.Errorf("pair local host: %w", err)
	}

	// Connect to the real server SSE stream and wait for `: connected` before
	// creating threads so we only count genuine server-emitted events (never
	// remote.Host.Watch's synthetic local `resync_required` callback).
	sseCtx, sseCancel := context.WithCancel(ctx)
	sseResp, sseLines, sseReaderDone, err := openSSEConnected(sseCtx, baseURL+"/api/v1/events", host.Token)
	if err != nil {
		sseCancel()
		return nil, err
	}
	var sseCount atomic.Int64
	sseCountDone := make(chan struct{})
	go func() {
		defer close(sseCountDone)
		for line := range sseLines {
			if strings.HasPrefix(line, "event:") {
				sseCount.Add(1)
			}
		}
	}()
	defer func() {
		sseCancel()
		_ = sseResp.Body.Close()
		<-sseReaderDone
		<-sseCountDone
	}()

	snap, err := host.Snapshot(ctx)
	if err != nil {
		return nil, fmt.Errorf("snapshot: %w", err)
	}
	if len(snap.Repos) == 0 {
		return nil, fmt.Errorf("expected registered repo in snapshot, got 0")
	}
	repo := snap.Repos[0]

	runProviderTurn := func(provider, prompt string) (core.Thread, string, error) {
		th, err := host.CreateThread(ctx, core.CreateThreadInput{
			RepoName:      repo.Name,
			RepoPath:      repo.Path,
			WorkspaceMode: "main",
			Provider:      provider,
			Prompt:        prompt,
		})
		if err != nil {
			return core.Thread{}, "", fmt.Errorf("create thread (%s): %w", provider, err)
		}
		want := fmt.Sprintf("[smoke-runner:%s] echo: %s", provider, prompt)
		var matched string
		var final core.Thread
		var lastDiag string
		err = pollUntil(ctx, func() (bool, error) {
			cur, err := host.Thread(ctx, th.ID)
			if err != nil {
				return false, err
			}
			var msgs []string
			for _, m := range cur.Messages {
				msgs = append(msgs, fmt.Sprintf("%s:%q", m.Role, m.Text))
				if m.Role == "assistant" && strings.Contains(m.Text, want) && cur.Status == "ready" {
					matched = strings.TrimSpace(m.Text)
					final = cur
					return true, nil
				}
			}
			lastDiag = fmt.Sprintf("status=%q provider=%q messages=[%s]", cur.Status, cur.Provider, strings.Join(msgs, ", "))
			return false, nil
		})
		if err != nil {
			return core.Thread{}, "", fmt.Errorf("wait for %s turn output %q: %w (last=%s)\nlogs:\n%s", provider, want, err, lastDiag, proc.logs())
		}
		return final, matched, nil
	}

	th1, out1, err := runProviderTurn("claude", "hello from smoke claude")
	if err != nil {
		return nil, err
	}
	th2, out2, err := runProviderTurn("codex", "hello from smoke codex")
	if err != nil {
		return nil, err
	}
	if err := pollUntil(ctx, func() (bool, error) {
		return sseCount.Load() > 0, nil
	}); err != nil {
		return nil, fmt.Errorf("expected real server SSE events during local turns: %w", err)
	}

	return []string{
		fmt.Sprintf("repo=%s", repo.Name),
		fmt.Sprintf("sse_events=%d", sseCount.Load()),
		fmt.Sprintf("claude_thread=%s reply=%q", th1.ID, out1),
		fmt.Sprintf("codex_thread=%s reply=%q", th2.ID, out2),
	}, nil
}

func runRelayFlow(ctx context.Context, bin, root string) ([]string, error) {
	flowDir := filepath.Join(root, "relay")
	env, prefsPath, _ := isolatedEnv(filepath.Join(flowDir, "state"))
	if err := writeIsolatedPrefs(prefsPath); err != nil {
		return nil, err
	}
	relayPort, err := freePort()
	if err != nil {
		return nil, err
	}
	relayBase := fmt.Sprintf("http://127.0.0.1:%d", relayPort)
	publicHostURL := relayBase + "/h/" + smokeRelayHostID

	relayProc, err := startProc(bin, []string{
		"relay",
		"--addr", fmt.Sprintf("127.0.0.1:%d", relayPort),
		"--secret", smokeRelaySecret,
		"--public-url", relayBase,
	}, env)
	if err != nil {
		return nil, err
	}
	defer relayProc.stop()

	if err := waitHealthy(ctx, relayBase+"/health", http.StatusOK); err != nil {
		return nil, fmt.Errorf("relay health: %w\nlogs:\n%s", err, relayProc.logs())
	}
	offlineCode, err := httpStatus(ctx, publicHostURL+"/api/v1/health")
	if err != nil {
		return nil, fmt.Errorf("relay offline probe: %w", err)
	}
	if offlineCode != http.StatusServiceUnavailable {
		return nil, fmt.Errorf("offline host status = %d, want 503", offlineCode)
	}

	startHost := func() (*managedProc, error) {
		hp, err := freePort()
		if err != nil {
			return nil, err
		}
		return startProc(bin, []string{
			"--addr", fmt.Sprintf("127.0.0.1:%d", hp),
			"--hook-port", "0",
			"--no-tailscale",
			"--pair-scopes", "workspace,terminal,admin",
			"--host-name", "SmokeRelayHost",
			"--relay", relayBase,
			"--relay-secret", smokeRelaySecret,
			"--relay-host-id", smokeRelayHostID,
		}, env)
	}

	hostProc, err := startHost()
	if err != nil {
		return nil, err
	}
	defer func() { hostProc.stop() }()

	pairCode, err := parsePairCode(hostProc, ctx)
	if err != nil {
		return nil, err
	}
	if err := waitHealthy(ctx, publicHostURL+"/api/v1/health", http.StatusOK); err != nil {
		return nil, fmt.Errorf("relay host tunnel online: %w\nrelay:\n%s\nhost:\n%s", err, relayProc.logs(), hostProc.logs())
	}

	// Pair through the relay tunnel.
	host, err := remote.PairHost(ctx, publicHostURL, pairCode, "Smoke Relay Client")
	if err != nil {
		return nil, fmt.Errorf("pair through relay: %w", err)
	}

	// Open SSE stream #1 and simultaneously fetch snapshot over stream #2.
	sseCtx, sseCancel := context.WithCancel(ctx)
	sseResp, _, sseDone, err := openSSEConnected(sseCtx, publicHostURL+"/api/v1/events", host.Token)
	if err != nil {
		sseCancel()
		return nil, fmt.Errorf("relay SSE: %w", err)
	}
	snap1, err := host.Snapshot(ctx)
	sseCancel()
	_ = sseResp.Body.Close()
	<-sseDone
	if err != nil {
		return nil, fmt.Errorf("relay multiplexed snapshot: %w", err)
	}

	// Disconnect host and confirm relay reports 503.
	hostProc.stop()
	if err := waitHealthy(ctx, publicHostURL+"/api/v1/health", http.StatusServiceUnavailable); err != nil {
		return nil, fmt.Errorf("relay offline after host stop: %w", err)
	}

	// Reconnect host with same isolated state and confirm previously paired token still works.
	hostProc, err = startHost()
	if err != nil {
		return nil, err
	}
	if _, err := parsePairCode(hostProc, ctx); err != nil {
		return nil, err
	}
	if err := waitHealthy(ctx, publicHostURL+"/api/v1/health", http.StatusOK); err != nil {
		return nil, fmt.Errorf("relay host reconnect online: %w\nhost:\n%s", err, hostProc.logs())
	}
	snap2, err := host.Snapshot(ctx)
	if err != nil {
		return nil, fmt.Errorf("snapshot after relay reconnect: %w", err)
	}

	return []string{
		fmt.Sprintf("offline_status=%d", offlineCode),
		fmt.Sprintf("paired_host=%s", snap1.Host.Name),
		"sse_connected=true",
		fmt.Sprintf("reconnect_status=200 host=%s", snap2.Host.Name),
	}, nil
}

func runBotTriggerFlow(ctx context.Context, bin, root string) ([]string, error) {
	flowDir := filepath.Join(root, "bot-trigger")
	env, prefsPath, botsDir := isolatedEnv(filepath.Join(flowDir, "state"))
	if err := writeIsolatedPrefs(prefsPath); err != nil {
		return nil, err
	}
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	proc, err := startProc(bin, []string{
		"--addr", fmt.Sprintf("127.0.0.1:%d", port),
		"--hook-port", "0",
		"--no-tailscale",
		"--pair-scopes", "workspace,terminal,admin",
		"--host-name", "SmokeBotHost",
	}, env)
	if err != nil {
		return nil, err
	}
	defer proc.stop()

	pairCode, err := parsePairCode(proc, ctx)
	if err != nil {
		return nil, err
	}
	if err := waitHealthy(ctx, baseURL+"/api/v1/health", http.StatusOK); err != nil {
		return nil, fmt.Errorf("bot host health: %w\nlogs:\n%s", err, proc.logs())
	}

	host, err := remote.PairHost(ctx, baseURL, pairCode, "Smoke Bot Client")
	if err != nil {
		return nil, fmt.Errorf("pair bot host: %w", err)
	}

	bot, err := host.CreateBot(ctx, bots.CreateBotInput{
		Name:           "Smoke Guard",
		Purpose:        "Verify unattended bot turn denies non-auto-allowed approvals",
		Provider:       "claude",
		PermissionMode: "ask",
	})
	if err != nil {
		return nil, fmt.Errorf("create bot: %w", err)
	}

	auto, err := host.AddBotAutomation(ctx, bot.ID, bots.Automation{
		Title:    "Smoke Approval Gate",
		Trigger:  "Schedule",
		Schedule: "daily",
		Prompt:   "Run smoke check [smoke:approve]",
		Enabled:  true,
	})
	if err != nil {
		return nil, fmt.Errorf("add bot automation: %w", err)
	}

	if err := host.RunBotAutomation(ctx, bot.ID, auto.ID); err != nil {
		return nil, fmt.Errorf("run bot automation: %w", err)
	}

	const wantReply = "[smoke-bot] approval=deny"
	var observed string
	var lastDiag string
	err = pollUntil(ctx, func() (bool, error) {
		snap, err := host.BotsSnapshot(ctx)
		if err != nil {
			return false, err
		}
		for _, b := range snap.Bots {
			if b.ID != bot.ID {
				continue
			}
			var msgs []string
			for _, ch := range b.Chats {
				for _, m := range ch.Messages {
					msgs = append(msgs, fmt.Sprintf("%s:%q", m.Kind, m.Text))
					if m.Kind == "assistant" && strings.Contains(m.Text, wantReply) {
						observed = strings.TrimSpace(m.Text)
						return true, nil
					}
					if m.Kind == "assistant" && strings.Contains(m.Text, "approval=allow") {
						return false, fmt.Errorf("UNEXPECTED: unattended bot turn auto-allowed approval: %q", m.Text)
					}
				}
			}
			lastDiag = fmt.Sprintf("chats=%d perm=%q messages=[%s] activity=%d", len(b.Chats), b.PermissionMode, strings.Join(msgs, ", "), len(b.Activity))
		}
		return false, nil
	})
	if err != nil {
		return nil, fmt.Errorf("wait for unattended bot approval denial: %w (last=%s)\nlogs:\n%s", err, lastDiag, proc.logs())
	}

	// Verify self-management CLI (`cove-serve bot list`) against the isolated bots dir.
	cliCmd := exec.CommandContext(ctx, bin, "bot", "list")
	cliCmd.Env = filteredEnv(env)
	cliOut, err := cliCmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("cove-serve bot list: %w\n%s", err, string(cliOut))
	}
	if !strings.Contains(string(cliOut), "Smoke Guard") {
		return nil, fmt.Errorf("cove-serve bot list missing bot name 'Smoke Guard':\n%s", string(cliOut))
	}

	return []string{
		fmt.Sprintf("bot=%s (%s)", bot.ID, bot.Name),
		fmt.Sprintf("automation=%s", auto.ID),
		fmt.Sprintf("unattended_reply=%q", observed),
		fmt.Sprintf("cli_bot_list=exit_0 bots_dir=%s", botsDir),
	}, nil
}
