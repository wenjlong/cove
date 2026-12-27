package bots

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ControlServer exposes a private loopback-only HTTP API (127.0.0.1:<ephemeral>)
// authenticated by a per-process random Bearer token so Bot CLI subprocesses
// (`cove automations ...`, `cove bot ...`) mutate the live Manager in-memory,
// persist atomically, and trigger immediate UI refreshes.
type ControlServer struct {
	mu    sync.Mutex
	mgr   *Manager
	srv   *http.Server
	ln    net.Listener
	url   string
	token string
}

// StartControlServer starts (or returns the already-running) local Bot Control API.
func (m *Manager) StartControlServer() (string, error) {
	m.mu.Lock()
	if m.control != nil && m.control.url != "" {
		u := m.control.url
		m.mu.Unlock()
		return u, nil
	}
	m.mu.Unlock()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("listen bot control api: %w", err)
	}
	tokBytes := make([]byte, 24)
	if _, err := rand.Read(tokBytes); err != nil {
		_ = ln.Close()
		return "", err
	}
	token := hex.EncodeToString(tokBytes)
	cs := &ControlServer{
		mgr:   m,
		ln:    ln,
		url:   "http://" + ln.Addr().String(),
		token: token,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/bots", cs.handleBotsList)
	mux.HandleFunc("/v1/bots/", cs.handleBotRoute)
	cs.srv = &http.Server{
		Handler:           cs.authMiddleware(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}

	m.mu.Lock()
	if m.control != nil && m.control.url != "" {
		u := m.control.url
		m.mu.Unlock()
		_ = ln.Close()
		return u, nil
	}
	m.control = cs
	m.mu.Unlock()

	go func() {
		_ = cs.srv.Serve(ln)
	}()
	return cs.url, nil
}

// StopControlServer shuts down the local Bot Control API if running.
func (m *Manager) StopControlServer() {
	m.mu.Lock()
	cs := m.control
	m.control = nil
	m.mu.Unlock()
	if cs == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = cs.srv.Shutdown(ctx)
}

// ControlURL returns the active loopback API base URL, or "" if not started.
func (m *Manager) ControlURL() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.control == nil {
		return ""
	}
	return m.control.url
}

// ControlToken returns the per-process Bearer token for the local Bot Control API.
func (m *Manager) ControlToken() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.control == nil {
		return ""
	}
	return m.control.token
}

// EnsureCLIShim writes a tiny executable wrapper `<botsDir>/.bin/cove` pointing to
// the currently running Cove executable so `cove automations ...` and `cove bot ...`
// resolve reliably in dev, preview, and packaged builds without requiring global install.
func (m *Manager) EnsureCLIShim() string {
	exe := strings.TrimSpace(os.Getenv("COVE_BIN"))
	if exe == "" {
		var err error
		exe, err = os.Executable()
		if err != nil || strings.TrimSpace(exe) == "" {
			return ""
		}
		// Never point the shim at ephemeral `go test` or `go run` scratch executables
		// (which do not handle `cove automations|bot` subcommands and could self-recurse).
		base := filepath.Base(exe)
		if strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe") || strings.Contains(exe, "go-build") {
			return ""
		}
	}
	binDir := filepath.Join(m.store.Root(), ".bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		return ""
	}
	if runtime.GOOS == "windows" {
		shim := filepath.Join(binDir, "cove.cmd")
		body := fmt.Sprintf("@echo off\r\n\"%s\" %%*\r\n", exe)
		if err := writeExecutableAtomic(shim, []byte(body)); err != nil {
			return ""
		}
		return binDir
	}
	shim := filepath.Join(binDir, "cove")
	escaped := strings.ReplaceAll(exe, "'", "'\"'\"'")
	body := fmt.Sprintf("#!/bin/sh\nexec '%s' \"$@\"\n", escaped)
	if err := writeExecutableAtomic(shim, []byte(body)); err != nil {
		return ""
	}
	return binDir
}

// writeExecutableAtomic replaces path via same-directory temp file + rename so
// concurrent Desktop and Resident turns never truncate an executing CLI shim
// (ETXTBSY). Skips rewriting when the existing shim already matches.
func writeExecutableAtomic(path string, data []byte) error {
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, data) {
		if runtime.GOOS == "windows" {
			return nil
		}
		if info, statErr := os.Stat(path); statErr == nil && info.Mode().Perm() == 0o755 {
			return nil
		}
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".cove-shim-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// ControlEnv builds the environment overlay injected into Bot CLI agent runs so
// `cove automations ...` and `cove bot ...` work zero-config inside any agent turn.
func (m *Manager) ControlEnv(botID, chatID string, baseEnv []string) []string {
	env := make([]string, 0, len(baseEnv)+8)
	if len(baseEnv) == 0 {
		baseEnv = os.Environ()
	}
	binDir := m.EnsureCLIShim()
	pathUpdated := false
	for _, kv := range baseEnv {
		if binDir != "" {
			if key, cur, ok := strings.Cut(kv, "="); ok && (key == "PATH" || (runtime.GOOS == "windows" && strings.EqualFold(key, "PATH"))) {
				if !strings.Contains(cur, binDir) {
					kv = key + "=" + binDir + string(os.PathListSeparator) + cur
				}
				pathUpdated = true
			}
		}
		if strings.HasPrefix(kv, "COVE_BOT_ID=") ||
			strings.HasPrefix(kv, "COVE_BOT_CHAT_ID=") ||
			strings.HasPrefix(kv, "COVE_BOT_API=") ||
			strings.HasPrefix(kv, "COVE_BOT_AUTH=") ||
			strings.HasPrefix(kv, "COVE_BOT_TOKEN=") ||
			strings.HasPrefix(kv, "COVE_BOTS_DIR=") {
			continue
		}
		env = append(env, kv)
	}
	if binDir != "" && !pathUpdated {
		env = append(env, "PATH="+binDir)
	}
	if strings.TrimSpace(botID) != "" {
		env = append(env, "COVE_BOT_ID="+strings.TrimSpace(botID))
	}
	if strings.TrimSpace(chatID) != "" {
		env = append(env, "COVE_BOT_CHAT_ID="+strings.TrimSpace(chatID))
	}
	env = append(env, "COVE_BOTS_DIR="+m.store.Root())
	if apiURL := m.ControlURL(); apiURL != "" {
		env = append(env, "COVE_BOT_API="+apiURL)
	}
	if tok := m.ControlToken(); tok != "" {
		// Export COVE_BOT_AUTH in addition to COVE_BOT_TOKEN because agent sandboxes
		// (notably Codex shell_environment_policy) automatically strip env vars whose
		// names contain TOKEN, KEY, or SECRET.
		env = append(env, "COVE_BOT_AUTH="+tok)
		env = append(env, "COVE_BOT_TOKEN="+tok)
	}
	return env
}

func (cs *ControlServer) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		const prefix = "Bearer "
		if !strings.HasPrefix(auth, prefix) {
			writeControlError(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		got := strings.TrimSpace(strings.TrimPrefix(auth, prefix))
		if subtle.ConstantTimeCompare([]byte(got), []byte(cs.token)) != 1 {
			writeControlError(w, http.StatusForbidden, "invalid bearer token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (cs *ControlServer) handleBotsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeControlError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	type botSummary struct {
		ID           string   `json:"id"`
		Slug         string   `json:"slug"`
		Name         string   `json:"name"`
		Provider     string   `json:"provider"`
		Purpose      string   `json:"purpose"`
		Paused       bool     `json:"paused"`
		AllowedRepos []string `json:"allowed_repos,omitempty"`
	}
	list := cs.mgr.Bots()
	out := make([]botSummary, 0, len(list))
	for _, b := range list {
		out = append(out, botSummary{
			ID:           b.ID,
			Slug:         b.Slug,
			Name:         b.Name,
			Provider:     b.Provider,
			Purpose:      b.Purpose,
			Paused:       b.Paused,
			AllowedRepos: b.AllowedRepos,
		})
	}
	writeControlJSON(w, http.StatusOK, out)
}

func (cs *ControlServer) handleBotRoute(w http.ResponseWriter, r *http.Request) {
	// Path: /v1/bots/<botIDOrSlug>/<resource>[/<subID>[/<action>]]
	trimmed := strings.TrimPrefix(r.URL.Path, "/v1/bots/")
	parts := strings.Split(strings.Trim(trimmed, "/"), "/")
	if len(parts) < 2 {
		writeControlError(w, http.StatusNotFound, "invalid bot control path")
		return
	}
	botKey := parts[0]
	resource := parts[1]
	sub := ""
	action := ""
	if len(parts) >= 3 {
		sub = parts[2]
	}
	if len(parts) >= 4 {
		action = parts[3]
	}

	switch resource {
	case "automations":
		cs.handleAutomations(w, r, botKey, sub, action)
	case "memory":
		cs.handleMemory(w, r, botKey, sub)
	case "items":
		cs.handleItems(w, r, botKey, sub, action)
	case "workers":
		cs.handleWorkers(w, r, botKey)
	case "connectors":
		cs.handleConnectors(w, r, botKey, sub)
	case "tools":
		cs.handleTools(w, r, botKey, sub)
	case "ask":
		cs.handleAskBot(w, r, botKey)
	case "offer-create":
		cs.handleOfferCreateBot(w, r, botKey)
	default:
		writeControlError(w, http.StatusNotFound, "unknown resource: "+resource)
	}
}

func (cs *ControlServer) handleAskBot(w http.ResponseWriter, r *http.Request, fromBotKey string) {
	if r.Method != http.MethodPost {
		writeControlError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		To     string `json:"to"`
		Prompt string `json:"prompt"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeControlError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	reply, err := cs.mgr.AskBot(r.Context(), fromBotKey, strings.TrimSpace(req.To), req.Prompt)
	if err != nil {
		writeControlError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeControlJSON(w, http.StatusOK, map[string]string{
		"to":    strings.TrimSpace(req.To),
		"reply": reply,
	})
}

func (cs *ControlServer) handleOfferCreateBot(w http.ResponseWriter, r *http.Request, botKey string) {
	if r.Method != http.MethodPost {
		writeControlError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		ChatID string         `json:"chat_id"`
		Offer  CreateBotOffer `json:"offer"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeControlError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	msg, err := cs.mgr.OfferCreateBot(botKey, req.ChatID, req.Offer)
	if err != nil {
		writeControlError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeControlJSON(w, http.StatusCreated, msg)
}

func (cs *ControlServer) handleAutomations(w http.ResponseWriter, r *http.Request, botKey, autoID, action string) {
	switch {
	case r.Method == http.MethodGet && autoID == "":
		b := cs.mgr.BotByID(botKey)
		if b == nil {
			writeControlError(w, http.StatusNotFound, "bot not found")
			return
		}
		writeControlJSON(w, http.StatusOK, b.Automations)

	case r.Method == http.MethodPost && autoID == "":
		var req Automation
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeControlError(w, http.StatusBadRequest, "invalid json: "+err.Error())
			return
		}
		created, err := cs.mgr.AddAutomation(botKey, req)
		if err != nil {
			writeControlError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeControlJSON(w, http.StatusCreated, created)

	case r.Method == http.MethodPatch && autoID != "" && action == "":
		var patch struct {
			Title        *string    `json:"title,omitempty"`
			Prompt       *string    `json:"prompt,omitempty"`
			Trigger      *string    `json:"trigger,omitempty"`
			CronExpr     *string    `json:"cron,omitempty"`
			Schedule     *string    `json:"schedule,omitempty"`
			Once         *bool      `json:"once,omitempty"`
			RunAt        *time.Time `json:"run_at,omitempty"`
			EventSource  *string    `json:"event_source,omitempty"`
			EventFilter  *string    `json:"event_filter,omitempty"`
			Precheck     *string    `json:"precheck,omitempty"`
			SilentWhenOK *bool      `json:"silent_when_ok,omitempty"`
			Enabled      *bool      `json:"enabled,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
			writeControlError(w, http.StatusBadRequest, "invalid json: "+err.Error())
			return
		}
		updated, err := cs.mgr.UpdateAutomation(botKey, autoID, func(au *Automation) {
			if patch.Title != nil {
				au.Title = *patch.Title
			}
			if patch.Prompt != nil {
				au.Prompt = *patch.Prompt
			}
			if patch.Trigger != nil {
				au.Trigger = *patch.Trigger
			}
			if patch.CronExpr != nil {
				au.CronExpr = *patch.CronExpr
			}
			if patch.Schedule != nil {
				au.Schedule = *patch.Schedule
			}
			if patch.Once != nil {
				au.Once = *patch.Once
			}
			if patch.RunAt != nil {
				au.RunAt = *patch.RunAt
			}
			if patch.EventSource != nil {
				au.EventSource = *patch.EventSource
			}
			if patch.EventFilter != nil {
				au.EventFilter = *patch.EventFilter
			}
			if patch.Precheck != nil {
				au.Precheck = *patch.Precheck
			}
			if patch.SilentWhenOK != nil {
				au.SilentWhenOK = *patch.SilentWhenOK
			}
			if patch.Enabled != nil {
				au.Enabled = *patch.Enabled
			}
		})
		if err != nil {
			writeControlError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeControlJSON(w, http.StatusOK, updated)

	case r.Method == http.MethodDelete && autoID != "" && action == "":
		if err := cs.mgr.DeleteAutomation(botKey, autoID); err != nil {
			writeControlError(w, http.StatusNotFound, err.Error())
			return
		}
		writeControlJSON(w, http.StatusOK, map[string]any{"deleted": autoID})

	case r.Method == http.MethodPost && autoID != "" && action == "toggle":
		en, err := cs.mgr.ToggleAutomation(botKey, autoID)
		if err != nil {
			writeControlError(w, http.StatusNotFound, err.Error())
			return
		}
		writeControlJSON(w, http.StatusOK, map[string]any{"id": autoID, "enabled": en})

	case r.Method == http.MethodPost && autoID != "" && action == "run":
		entry, err := cs.mgr.RunAutomation(botKey, autoID, true)
		if err != nil {
			writeControlError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeControlJSON(w, http.StatusOK, entry)

	default:
		writeControlError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (cs *ControlServer) handleMemory(w http.ResponseWriter, r *http.Request, botKey, sub string) {
	switch {
	case r.Method == http.MethodGet && sub == "":
		b := cs.mgr.BotByID(botKey)
		if b == nil {
			writeControlError(w, http.StatusNotFound, "bot not found")
			return
		}
		writeControlJSON(w, http.StatusOK, b.Memories)

	case r.Method == http.MethodPost && sub == "":
		var req struct {
			Fact string `json:"fact"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeControlError(w, http.StatusBadRequest, "invalid json: "+err.Error())
			return
		}
		entry, err := cs.mgr.AddMemory(botKey, req.Fact)
		if err != nil {
			writeControlError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeControlJSON(w, http.StatusCreated, entry)

	case r.Method == http.MethodPost && sub == "forget":
		var req struct {
			Fact string `json:"fact"`
			ID   string `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeControlError(w, http.StatusBadRequest, "invalid json: "+err.Error())
			return
		}
		needle := strings.TrimSpace(req.Fact)
		if needle == "" {
			needle = strings.TrimSpace(req.ID)
		}
		removed, err := cs.mgr.ForgetMemoryByFact(botKey, needle)
		if err != nil {
			writeControlError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeControlJSON(w, http.StatusOK, map[string]any{"removed": removed})

	default:
		writeControlError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (cs *ControlServer) handleItems(w http.ResponseWriter, r *http.Request, botKey, itemID, action string) {
	switch {
	case r.Method == http.MethodGet && itemID == "":
		b := cs.mgr.BotByID(botKey)
		if b == nil {
			writeControlError(w, http.StatusNotFound, "bot not found")
			return
		}
		writeControlJSON(w, http.StatusOK, b.Items)

	case r.Method == http.MethodPost && itemID == "":
		var req BotItem
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeControlError(w, http.StatusBadRequest, "invalid json: "+err.Error())
			return
		}
		created, err := cs.mgr.CreateItem(botKey, req)
		if err != nil {
			writeControlError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeControlJSON(w, http.StatusCreated, created)

	case r.Method == http.MethodPost && itemID != "" && action == "reassign":
		var req struct {
			To string `json:"to"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeControlError(w, http.StatusBadRequest, "invalid json: "+err.Error())
			return
		}
		woke, err := cs.mgr.ReassignItem(botKey, itemID, req.To)
		if err != nil {
			writeControlError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeControlJSON(w, http.StatusOK, map[string]any{"id": itemID, "to": req.To, "woke_target": woke})

	default:
		writeControlError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (cs *ControlServer) handleWorkers(w http.ResponseWriter, r *http.Request, botKey string) {
	switch r.Method {
	case http.MethodGet:
		b := cs.mgr.BotByID(botKey)
		if b == nil {
			writeControlError(w, http.StatusNotFound, "bot not found")
			return
		}
		writeControlJSON(w, http.StatusOK, b.Workers)

	case http.MethodPost:
		var req struct {
			ChatID string `json:"chat_id"`
			Repo   string `json:"repo"`
			Prompt string `json:"prompt"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeControlError(w, http.StatusBadRequest, "invalid json: "+err.Error())
			return
		}
		wk, err := cs.mgr.DispatchWorker(botKey, req.ChatID, req.Repo, req.Prompt)
		if err != nil {
			writeControlError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeControlJSON(w, http.StatusCreated, wk)

	default:
		writeControlError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (cs *ControlServer) handleConnectors(w http.ResponseWriter, r *http.Request, botKey, action string) {
	if r.Method == http.MethodPost && action == "offer" {
		var req struct {
			ChatID string `json:"chat_id"`
			Kind   string `json:"kind"`
			Reason string `json:"reason"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeControlError(w, http.StatusBadRequest, "invalid json: "+err.Error())
			return
		}
		kind, ok := NormalizeConnectorKind(req.Kind)
		if !ok {
			writeControlError(w, http.StatusBadRequest, "unknown connector: "+req.Kind)
			return
		}
		msg, already, err := cs.mgr.OfferConnector(botKey, req.ChatID, kind, req.Reason)
		if err != nil {
			writeControlError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeControlJSON(w, http.StatusOK, map[string]any{
			"kind":              kind,
			"already_connected": already,
			"message":           msg,
		})
		return
	}
	if r.Method != http.MethodGet || action != "" {
		writeControlError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	b := cs.mgr.BotByID(botKey)
	if b == nil {
		writeControlError(w, http.StatusNotFound, "bot not found")
		return
	}
	type connectorStatus struct {
		connectorView
		Settings map[string]string `json:"settings,omitempty"`
	}
	out := make([]connectorStatus, 0, len(b.Connectors))
	for _, c := range b.Connectors {
		out = append(out, connectorStatus{cs.mgr.connectorView(b, c), c.Settings})
	}
	writeControlJSON(w, http.StatusOK, out)
}

func (cs *ControlServer) handleTools(w http.ResponseWriter, r *http.Request, botKey, kindStr string) {
	switch {
	case r.Method == http.MethodGet && kindStr == "":
		b := cs.mgr.BotByID(botKey)
		if b == nil {
			writeControlError(w, http.StatusNotFound, "bot not found")
			return
		}
		// Never return raw secret headers over the list endpoint; expose safe descriptors.
		type toolInfo struct {
			ID      string        `json:"id,omitempty"`
			Kind    ConnectorKind `json:"kind"`
			Name    string        `json:"name"`
			URL     string        `json:"url"`
			Command string        `json:"command,omitempty"`
			Enabled bool          `json:"enabled"`
			HasAuth bool          `json:"has_auth"`
		}
		var out []toolInfo
		for _, c := range b.Connectors {
			if !c.Enabled || c.Kind == ConnectorFeishu || c.Kind == ConnectorTelegram || c.Kind == ConnectorWebhook {
				continue
			}
			u := strings.TrimSpace(c.Settings["url"])
			if u == "" && strings.TrimSpace(c.Settings["command"]) == "" {
				for _, m := range ConnectorCatalog() {
					if m.Kind == c.Kind {
						u = m.DefaultMCPURL
						break
					}
				}
			}
			name := strings.TrimSpace(c.Settings["name"])
			if name == "" {
				name = string(c.Kind)
			}
			hasAuth := false
			if c.SecretRef != "" {
				if raw, err := cs.mgr.Secrets().Get(c.SecretRef); err == nil && strings.TrimSpace(raw) != "" {
					hasAuth = true
				}
			}
			out = append(out, toolInfo{
				ID:      c.ID,
				Kind:    c.Kind,
				Name:    name,
				URL:     u,
				Command: strings.TrimSpace(c.Settings["command"]),
				Enabled: c.Enabled,
				HasAuth: hasAuth,
			})
		}
		writeControlJSON(w, http.StatusOK, out)

	case r.Method == http.MethodPost && kindStr == "":
		var req struct {
			ID        string `json:"id"`
			Kind      string `json:"kind"`
			Name      string `json:"name"`
			Transport string `json:"transport"`
			URL       string `json:"url"`
			Command   string `json:"command"`
			Args      string `json:"args"`
			Token     string `json:"token"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeControlError(w, http.StatusBadRequest, "invalid json: "+err.Error())
			return
		}
		kind := ConnectorKind(strings.TrimSpace(req.Kind))
		if kind == "" {
			kind = ConnectorMCP
		}
		settings := map[string]string{}
		if strings.TrimSpace(req.Name) != "" {
			settings["name"] = strings.TrimSpace(req.Name)
		}
		var target string
		if strings.TrimSpace(req.Command) != "" || strings.EqualFold(strings.TrimSpace(req.Transport), "stdio") {
			if strings.TrimSpace(req.Command) == "" {
				writeControlError(w, http.StatusBadRequest, "command is required for stdio MCP")
				return
			}
			settings["transport"] = "stdio"
			settings["command"] = strings.TrimSpace(req.Command)
			target = settings["command"]
			if strings.TrimSpace(req.Args) != "" {
				settings["args"] = strings.TrimSpace(req.Args)
			}
		} else {
			if strings.TrimSpace(req.URL) == "" {
				writeControlError(w, http.StatusBadRequest, "url or command is required")
				return
			}
			settings["url"] = strings.TrimSpace(req.URL)
			target = settings["url"]
		}
		cfg, err := cs.mgr.ConfigureConnector(botKey, ConnectorConfig{
			ID:       strings.TrimSpace(req.ID),
			Kind:     kind,
			Enabled:  true,
			Target:   target,
			Settings: settings,
		}, strings.TrimSpace(req.Token))
		if err != nil {
			writeControlError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeControlJSON(w, http.StatusCreated, cfg)

	case r.Method == http.MethodDelete && kindStr != "":
		connID := strings.TrimSpace(r.URL.Query().Get("id"))
		var err error
		if connID != "" {
			err = cs.mgr.RemoveConnectorByID(botKey, ConnectorKind(kindStr), connID)
		} else {
			matchedByID := false
			if b := cs.mgr.BotByID(botKey); b != nil {
				for _, c := range b.Connectors {
					if c.ID != "" && c.ID == kindStr {
						matchedByID = true
						break
					}
				}
			}
			if matchedByID {
				err = cs.mgr.RemoveConnectorByID(botKey, "", kindStr)
			} else {
				err = cs.mgr.RemoveConnector(botKey, ConnectorKind(kindStr))
			}
		}
		if err != nil {
			writeControlError(w, http.StatusNotFound, err.Error())
			return
		}
		writeControlJSON(w, http.StatusOK, map[string]any{"removed": kindStr, "id": connID})

	default:
		writeControlError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func writeControlJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeControlError(w http.ResponseWriter, status int, msg string) {
	writeControlJSON(w, status, map[string]string{"error": msg})
}

// errControlUnavailable indicates no local COVE_BOT_API endpoint is configured.
var errControlUnavailable = errors.New("bot control api unavailable")
