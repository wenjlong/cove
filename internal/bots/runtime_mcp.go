package bots

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

const mcpOAuthTransientBackoff = 60 * time.Second

type oauthRefreshFailure struct {
	tokenHash  string
	permanent  bool
	retryAfter time.Time
}

func mcpRefreshTokenHash(tok string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(tok)))
	return hex.EncodeToString(sum[:])
}

// oauthRefreshLock returns a per-SecretRef mutex so concurrent bot turns,
// automations, and look-arounds serialize OAuth 2.1 token refreshes instead of
// racing on single-use rotating refresh tokens (which causes invalid_grant).
func (m *Manager) oauthRefreshLock(secretRef string) *sync.Mutex {
	m.oauthRefreshMu.Lock()
	defer m.oauthRefreshMu.Unlock()
	if m.oauthRefreshLocks == nil {
		m.oauthRefreshLocks = make(map[string]*sync.Mutex)
	}
	lk := m.oauthRefreshLocks[secretRef]
	if lk == nil {
		lk = &sync.Mutex{}
		m.oauthRefreshLocks[secretRef] = lk
	}
	return lk
}

func (m *Manager) getOAuthRefreshFailure(secretRef string) (oauthRefreshFailure, bool) {
	m.oauthRefreshMu.Lock()
	defer m.oauthRefreshMu.Unlock()
	st, ok := m.oauthRefreshState[secretRef]
	return st, ok
}

func (m *Manager) setOAuthRefreshFailure(secretRef string, st oauthRefreshFailure) {
	m.oauthRefreshMu.Lock()
	defer m.oauthRefreshMu.Unlock()
	if m.oauthRefreshState == nil {
		m.oauthRefreshState = make(map[string]oauthRefreshFailure)
	}
	m.oauthRefreshState[secretRef] = st
}

func (m *Manager) clearOAuthRefreshFailure(secretRef string) {
	if secretRef == "" {
		return
	}
	m.oauthRefreshMu.Lock()
	delete(m.oauthRefreshState, secretRef)
	m.oauthRefreshMu.Unlock()
}

// MCPURLsFromConfig returns all configured HTTP MCP endpoint URLs for cfg,
// supporting both multi-URL `urls` (newline/comma separated) and single `url`.
func MCPURLsFromConfig(cfg ConnectorConfig) []string {
	if len(cfg.Settings) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	addRaw := func(raw string) {
		for _, line := range strings.Split(raw, "\n") {
			for _, part := range strings.Split(line, ",") {
				u := strings.TrimSpace(part)
				if u == "" || seen[u] {
					continue
				}
				seen[u] = true
				out = append(out, u)
			}
		}
	}
	addRaw(cfg.Settings["urls"])
	addRaw(cfg.Settings["url"])
	return out
}

// ResolveMCPServers returns live MCP server descriptors for all enabled MCP-backed
// apps attached to botID, resolving Bearer tokens from SecretStore at runtime so
// credentials never touch bot.json or prompt text.
func (m *Manager) ResolveMCPServers(botID string) []map[string]any {
	return m.ResolveMCPServersContext(context.Background(), botID)
}

// ResolveMCPServersContext resolves enabled MCP servers for botID while honoring
// ctx cancellation for Keychain/OAuth work so interactive turns can abort cleanly.
func (m *Manager) ResolveMCPServersContext(ctx context.Context, botID string) []map[string]any {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil
	}
	m.mu.RLock()
	bot := m.findBotLocked(botID)
	if bot == nil {
		m.mu.RUnlock()
		return nil
	}
	botSlug := bot.Slug
	conns := slices.Clone(bot.Connectors)
	m.mu.RUnlock()

	defaults := map[ConnectorKind]string{}
	presetIDByURL := map[ConnectorKind]map[string]string{}
	authHeaderByKind := map[ConnectorKind]string{}
	authModeByKind := map[ConnectorKind]ConnectorAuthMode{}
	for _, meta := range ConnectorCatalog() {
		if meta.DefaultMCPURL != "" {
			defaults[meta.Kind] = meta.DefaultMCPURL
		}
		if meta.AuthHeader != "" {
			authHeaderByKind[meta.Kind] = meta.AuthHeader
		}
		authModeByKind[meta.Kind] = meta.AuthMode
		if len(meta.MCPPresets) > 0 {
			pm := map[string]string{}
			for _, p := range meta.MCPPresets {
				pm[strings.TrimSpace(p.URL)] = p.ID
			}
			presetIDByURL[meta.Kind] = pm
		}
	}

	recordMCPWarn := func(connName, summary string) {
		log.Printf("bots: mcp %s (%s): %s", connName, botSlug, summary)
		// Do not call notifyChange here: ResolveMCPServers runs on the agent startup path
		// and emitting change broadcasts could re-trigger workspace refreshes in a loop.
		_ = m.recordActivity(botSlug, ActivityEntry{
			Trigger: "MCP · " + connName,
			Summary: summary,
			Status:  "warn",
		})
	}

	// Track server names across all connectors on the bot so multiple custom MCPs
	// with empty or colliding names never overwrite each other in downstream CLI configs.
	usedNames := map[string]bool{}
	claimServerName := func(base string) string {
		base = strings.TrimSpace(base)
		if base == "" {
			base = "mcp"
		}
		if !usedNames[base] {
			usedNames[base] = true
			return base
		}
		for n := 2; ; n++ {
			cand := fmt.Sprintf("%s-%d", base, n)
			if !usedNames[cand] {
				usedNames[cand] = true
				return cand
			}
		}
	}

	var servers []map[string]any
	for _, c := range conns {
		if ctx.Err() != nil {
			return nil
		}
		if !c.Enabled {
			continue
		}
		name := strings.TrimSpace(c.Settings["name"])
		if name == "" {
			name = string(c.Kind)
		}
		// CLI-mode connectors run via local shell executables (injected via FormatConnectedCLIsPrompt)
		// and must not fall back to an unauthenticated default remote MCP URL.
		if strings.EqualFold(strings.TrimSpace(c.Settings["transport"]), "cli") {
			continue
		}
		// Local stdio MCP server (e.g. `npx -y @modelcontextprotocol/server-filesystem /tmp`).
		if strings.EqualFold(strings.TrimSpace(c.Settings["transport"]), "stdio") || strings.TrimSpace(c.Settings["command"]) != "" {
			cmd := strings.TrimSpace(c.Settings["command"])
			if cmd == "" {
				continue
			}
			srvName := claimServerName(name)
			entry := map[string]any{
				"name":    srvName,
				"type":    "stdio",
				"command": cmd,
			}
			if rawArgs := strings.TrimSpace(c.Settings["args"]); rawArgs != "" {
				entry["args"] = splitCommandArgs(rawArgs)
			}
			if c.SecretRef != "" && m.secrets != nil {
				rawEnv, err := m.secrets.Get(c.SecretRef)
				if err != nil {
					if !errors.Is(err, os.ErrNotExist) {
						recordMCPWarn(name, fmt.Sprintf("Failed to read MCP stdio credentials for %s: %v", name, err))
					}
				} else if strings.TrimSpace(rawEnv) != "" {
					if envMap := parseMCPStdioEnv(rawEnv); len(envMap) > 0 {
						entry["env"] = envMap
					}
				}
			}
			servers = append(servers, entry)
			continue
		}
		urls := MCPURLsFromConfig(c)
		if len(urls) == 0 && defaults[c.Kind] != "" {
			urls = []string{defaults[c.Kind]}
		}
		if len(urls) == 0 {
			continue
		}
		// Resolve and auto-refresh the shared Keychain credential (and any per-endpoint overrides) once for c.
		var defaultSecret string
		var endpointSecrets map[string]string
		var isOAuth bool
		skipDeadOAuthServer := false
		if c.SecretRef != "" && m.secrets != nil {
			noAuth := c.Settings["auth"] == "none" || authModeByKind[c.Kind] == ConnectorAuthNone
			rawSec, err := m.secrets.Get(c.SecretRef)
			if err != nil {
				if !noAuth || !errors.Is(err, os.ErrNotExist) {
					recordMCPWarn(name, fmt.Sprintf("Unable to read MCP credentials for %s: %v", name, err))
				}
			} else if strings.TrimSpace(rawSec) != "" {
				defTok, epToks, oauthTok := ParseStoredMCPSecretBundle(rawSec)
				if oauthTok != nil {
					isOAuth = true
					now := time.Now().UTC()
					if !oauthTok.ExpiresAt.IsZero() && now.Add(60*time.Second).After(oauthTok.ExpiresAt) && oauthTok.RefreshToken != "" {
						// Serialize refreshes per SecretRef and re-read under lock so concurrent
						// callers reuse a newly rotated token instead of burning a single-use
						// refresh_token, and circuit-break permanent invalid_grant failures.
						refLock := m.oauthRefreshLock(c.SecretRef)
						refLock.Lock()
						if ctx.Err() != nil {
							refLock.Unlock()
							return nil
						}
						if latestRaw, rErr := m.secrets.Get(c.SecretRef); rErr == nil && strings.TrimSpace(latestRaw) != "" {
							latestDef, latestEp, latestOAuth := ParseStoredMCPSecretBundle(latestRaw)
							if latestOAuth != nil {
								defTok, epToks, oauthTok = latestDef, latestEp, latestOAuth
							}
						}
						now = time.Now().UTC()
						needsRefresh := oauthTok != nil && !oauthTok.ExpiresAt.IsZero() && now.Add(60*time.Second).After(oauthTok.ExpiresAt) && oauthTok.RefreshToken != ""
						if needsRefresh {
							tokHash := mcpRefreshTokenHash(oauthTok.RefreshToken)
							failSt, hasFail := m.getOAuthRefreshFailure(c.SecretRef)
							if hasFail && failSt.tokenHash == tokHash && (failSt.permanent || now.Before(failSt.retryAfter)) {
								if failSt.permanent && now.After(oauthTok.ExpiresAt) {
									skipDeadOAuthServer = true
								}
							} else {
								refCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
								refreshed, rErr := RefreshMCPOAuthToken(refCtx, nil, *oauthTok)
								cancel()
								if rErr != nil {
									if ctx.Err() != nil {
										refLock.Unlock()
										return nil
									}
									var exErr *MCPOAuthExchangeError
									perm := errors.As(rErr, &exErr) && exErr.IsPermanent()
									m.setOAuthRefreshFailure(c.SecretRef, oauthRefreshFailure{
										tokenHash:  tokHash,
										permanent:  perm,
										retryAfter: time.Now().UTC().Add(mcpOAuthTransientBackoff),
									})
									recordMCPWarn(name, fmt.Sprintf("MCP OAuth token refresh failed for %s: %v", name, rErr))
									if perm && time.Now().UTC().After(oauthTok.ExpiresAt) {
										skipDeadOAuthServer = true
									}
								} else if refreshed.AccessToken != "" {
									m.clearOAuthRefreshFailure(c.SecretRef)
									defTok = refreshed.AccessToken
									if rawRef, mErr := json.Marshal(refreshed); mErr == nil {
										if sErr := m.secrets.Set(c.SecretRef, string(rawRef)); sErr != nil {
											recordMCPWarn(name, fmt.Sprintf("Failed to store refreshed MCP OAuth token for %s: %v", name, sErr))
										}
									}
								}
							}
						}
						refLock.Unlock()
					}
				}
				defaultSecret = strings.TrimSpace(defTok)
				endpointSecrets = epToks
			}
		}
		if skipDeadOAuthServer {
			continue
		}
		authHeader := authHeaderByKind[c.Kind]
		for i, mcpURL := range urls {
			srvName := name
			if pid := presetIDByURL[c.Kind][mcpURL]; pid != "" {
				srvName = name + "-" + pid
			} else if len(urls) > 1 {
				srvName = fmt.Sprintf("%s-%d", name, i+1)
			}
			srvName = claimServerName(srvName)
			entry := map[string]any{
				"name": srvName,
				"type": "http",
				"url":  mcpURL,
			}
			var hdrs map[string]string
			if epTok := strings.TrimSpace(endpointSecrets[mcpURL]); epTok != "" {
				hdrs = BuildMCPAuthHeaders(epTok, authHeader, false)
			} else if defaultSecret != "" {
				hdrs = BuildMCPAuthHeaders(defaultSecret, authHeader, isOAuth)
			}
			if len(hdrs) > 0 {
				entry["headers"] = hdrs
			}
			servers = append(servers, entry)
		}
	}
	return servers
}

func splitCommandArgs(raw string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	escaped := false
	for _, r := range raw {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if r == '"' || r == '\'' {
			quote = r
			continue
		}
		if r == ' ' || r == '\t' || r == '\n' {
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func parseMCPStdioEnv(raw string) map[string]string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if strings.HasPrefix(raw, "{") {
		var m map[string]string
		if json.Unmarshal([]byte(raw), &m) == nil && len(m) > 0 {
			return m
		}
	}
	out := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if k, v, ok := strings.Cut(line, "="); ok {
			k = strings.TrimSpace(k)
			if k != "" {
				out[k] = strings.TrimSpace(v)
			}
		}
	}
	return out
}

// AuthorizeMCPConnector performs a 100% local OAuth 2.1 + PKCE + Dynamic Client
// Registration login against mcpURL via an ephemeral 127.0.0.1 callback server,
// stores the resulting token blob strictly in SecretStore, and enables the connector.
func (m *Manager) AuthorizeMCPConnector(ctx context.Context, botID string, kind ConnectorKind, mcpURL, customName string, httpClient *http.Client, openBrowser func(string) error) (ConnectorConfig, error) {
	return m.AuthorizeMCPConnectorWithID(ctx, botID, kind, "", mcpURL, customName, httpClient, openBrowser)
}

// AuthorizeMCPConnectorWithID is like AuthorizeMCPConnector, targeting a specific
// connector instance ID when editing an existing multi-instance Custom MCP.
func (m *Manager) AuthorizeMCPConnectorWithID(ctx context.Context, botID string, kind ConnectorKind, connectorID, mcpURL, customName string, httpClient *http.Client, openBrowser func(string) error) (ConnectorConfig, error) {
	mcpURL = strings.TrimSpace(mcpURL)
	if mcpURL == "" {
		for _, meta := range ConnectorCatalog() {
			if meta.Kind == kind && meta.DefaultMCPURL != "" {
				mcpURL = meta.DefaultMCPURL
				break
			}
		}
	}
	if mcpURL == "" {
		return ConnectorConfig{}, errors.New("MCP server URL is required for browser OAuth")
	}
	tok, err := RunMCPOAuthLogin(ctx, httpClient, mcpURL, openBrowser)
	if err != nil {
		return ConnectorConfig{}, err
	}
	rawTok, err := json.Marshal(tok)
	if err != nil {
		return ConnectorConfig{}, err
	}
	settings := map[string]string{
		"url":  mcpURL,
		"auth": "oauth2.1",
	}
	if strings.TrimSpace(customName) != "" && kind == ConnectorMCP {
		settings["name"] = strings.TrimSpace(customName)
	}
	return m.ConfigureConnector(botID, ConnectorConfig{
		ID:       strings.TrimSpace(connectorID),
		Kind:     kind,
		Enabled:  true,
		Target:   mcpURL,
		Settings: settings,
	}, string(rawTok))
}

// ConnectLocalCLIConnector imports a token from an already-authenticated local CLI
// (e.g. `gh auth token` for GitHub) directly into SecretStore and enables the connector.
// Pass a custom tokenReader in tests to stay hermetic without shelling out.
func (m *Manager) ConnectLocalCLIConnector(ctx context.Context, botID string, kind ConnectorKind, mcpURL string, tokenReader func(context.Context, ConnectorKind) (string, error)) (ConnectorConfig, error) {
	if tokenReader == nil {
		tokenReader = ReadLocalCLIToken
	}
	mcpURL = strings.TrimSpace(mcpURL)
	if mcpURL == "" {
		for _, meta := range ConnectorCatalog() {
			if meta.Kind == kind && meta.DefaultMCPURL != "" {
				mcpURL = meta.DefaultMCPURL
				break
			}
		}
	}
	tok, err := tokenReader(ctx, kind)
	if err != nil {
		return ConnectorConfig{}, err
	}
	settings := map[string]string{
		"auth": "local_cli",
	}
	if mcpURL != "" {
		settings["url"] = mcpURL
	}
	return m.ConfigureConnector(botID, ConnectorConfig{
		Kind:     kind,
		Enabled:  true,
		Target:   mcpURL,
		Settings: settings,
	}, strings.TrimSpace(tok))
}
