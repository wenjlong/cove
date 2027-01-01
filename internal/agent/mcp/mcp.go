// Package mcp encodes MCP server configurations for CLI coding agents using
// only the Go standard library.
package mcp

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// sanitizeServerKey produces a TOML/JSON-safe identifier for MCP server names.
func sanitizeServerKey(raw string, idx int) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else if r == ' ' || r == '.' || r == '/' {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_-")
	if out == "" {
		return fmt.Sprintf("mcp_%d", idx)
	}
	return out
}

// ClaudeConfigJSON converts MCP server definitions into Claude Code's
// `--mcp-config` JSON schema: {"mcpServers": {"<name>": {...}}}.
func ClaudeConfigJSON(servers []map[string]any) ([]byte, bool) {
	if len(servers) == 0 {
		return nil, false
	}
	root := map[string]any{}
	for idx, srv := range servers {
		if len(srv) == 0 {
			continue
		}
		name, _ := srv["name"].(string)
		key := sanitizeServerKey(name, idx)
		entry := map[string]any{}
		if typ, _ := srv["type"].(string); strings.TrimSpace(typ) != "" {
			entry["type"] = strings.TrimSpace(typ)
		}
		if url, _ := srv["url"].(string); strings.TrimSpace(url) != "" {
			entry["url"] = strings.TrimSpace(url)
			if _, hasType := entry["type"]; !hasType {
				entry["type"] = "http"
			}
		}
		if cmd, _ := srv["command"].(string); strings.TrimSpace(cmd) != "" {
			entry["command"] = strings.TrimSpace(cmd)
		}
		if args, ok := srv["args"]; ok {
			entry["args"] = args
		}
		if env, ok := srv["env"]; ok {
			entry["env"] = env
		}
		if hdrs := ExtractHeaders(srv["headers"]); len(hdrs) > 0 {
			entry["headers"] = hdrs
		}
		if len(entry) > 0 {
			root[key] = entry
		}
	}
	if len(root) == 0 {
		return nil, false
	}
	data, err := json.Marshal(map[string]any{"mcpServers": root})
	if err != nil {
		return nil, false
	}
	return data, true
}

// WriteClaudeConfigFile writes a private 0600 temporary JSON file for
// Claude Code `--mcp-config` so auth headers never appear in argv/ps output.
func WriteClaudeConfigFile(servers []map[string]any) (string, func(), error) {
	data, ok := ClaudeConfigJSON(servers)
	if !ok {
		return "", func() {}, nil
	}
	f, err := os.CreateTemp("", "cove-claude-mcp-*.json")
	if err != nil {
		return "", func() {}, err
	}
	path := f.Name()
	_ = f.Chmod(0o600)
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", func() {}, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", func() {}, err
	}
	return path, func() { _ = os.Remove(path) }, nil
}

// CodexArgsAndEnv builds `-c mcp_servers.<name>...` overrides and secret
// environment variables (using Codex's `bearer_token_env_var` so bearer tokens
// never appear on the command line).
func CodexArgsAndEnv(servers []map[string]any) (args []string, extraEnv []string) {
	if len(servers) == 0 {
		return nil, nil
	}
	for idx, srv := range servers {
		if len(srv) == 0 {
			continue
		}
		name, _ := srv["name"].(string)
		key := sanitizeServerKey(name, idx)
		cmd, _ := srv["command"].(string)
		cmd = strings.TrimSpace(cmd)
		if cmd != "" {
			args = append(args, "-c", fmt.Sprintf("mcp_servers.%s.command=%q", key, cmd))
			if rawArgs := extractStringSlice(srv["args"]); len(rawArgs) > 0 {
				var quoted []string
				for _, a := range rawArgs {
					quoted = append(quoted, fmt.Sprintf("%q", a))
				}
				args = append(args, "-c", fmt.Sprintf("mcp_servers.%s.args=[%s]", key, strings.Join(quoted, ",")))
			}
			// Forward stdio env secrets via process environment (`env_vars`) so API keys
			// never appear in process argv / `ps`.
			if envMap := ExtractHeaders(srv["env"]); len(envMap) > 0 {
				keys := make([]string, 0, len(envMap))
				for ek := range envMap {
					keys = append(keys, ek)
				}
				sort.Strings(keys)
				var quotedKeys []string
				for _, ek := range keys {
					extraEnv = append(extraEnv, ek+"="+envMap[ek])
					quotedKeys = append(quotedKeys, fmt.Sprintf("%q", ek))
				}
				args = append(args, "-c", fmt.Sprintf("mcp_servers.%s.env_vars=[%s]", key, strings.Join(quotedKeys, ",")))
			}
			continue
		}
		url, _ := srv["url"].(string)
		url = strings.TrimSpace(url)
		if url == "" {
			continue
		}
		args = append(args, "-c", fmt.Sprintf("mcp_servers.%s.url=%q", key, url))
		hdrs := ExtractHeaders(srv["headers"])
		for hk, hv := range hdrs {
			if strings.EqualFold(hk, "Authorization") {
				tok := strings.TrimSpace(hv)
				if strings.HasPrefix(strings.ToLower(tok), "bearer ") {
					tok = strings.TrimSpace(tok[len("bearer "):])
				}
				if tok != "" {
					envName := fmt.Sprintf("COVE_MCP_TOKEN_%d", idx)
					extraEnv = append(extraEnv, envName+"="+tok)
					args = append(args, "-c", fmt.Sprintf("mcp_servers.%s.bearer_token_env_var=%q", key, envName))
				}
				continue
			}
			args = append(args, "-c", fmt.Sprintf("mcp_servers.%s.http_headers.%s=%q", key, hk, hv))
		}
	}
	return args, extraEnv
}

func extractStringSlice(raw any) []string {
	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

// ExtractHeaders normalizes a map of string headers (or env vars) from either
// map[string]string or map[string]any, dropping empty keys and values.
func ExtractHeaders(raw any) map[string]string {
	if raw == nil {
		return nil
	}
	out := map[string]string{}
	switch v := raw.(type) {
	case map[string]string:
		for k, val := range v {
			if strings.TrimSpace(k) != "" && strings.TrimSpace(val) != "" {
				out[strings.TrimSpace(k)] = strings.TrimSpace(val)
			}
		}
	case map[string]any:
		for k, val := range v {
			if s, ok := val.(string); ok && strings.TrimSpace(k) != "" && strings.TrimSpace(s) != "" {
				out[strings.TrimSpace(k)] = strings.TrimSpace(s)
			}
		}
	}
	return out
}
