package mcp_test

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"cove/internal/agent/mcp"
)

func TestClaudeAndCodexMCPConfigEncoding(t *testing.T) {
	servers := []map[string]any{
		{
			"name": "context7",
			"type": "http",
			"url":  "https://mcp.context7.com/mcp",
		},
		{
			"name": "Internal Docs",
			"type": "http",
			"url":  "https://docs.example.test/mcp",
			"headers": map[string]string{
				"Authorization": "Bearer sec_synthetic_mcp_token",
				"X-Tenant":      "acme",
			},
		},
	}

	// 1. Claude temp file encoding & cleanup.
	path, cleanup, err := mcp.WriteClaudeConfigFile(servers)
	if err != nil || path == "" {
		t.Fatalf("WriteClaudeConfigFile: path=%q err=%v", path, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read temp mcp config: %v", err)
	}
	var parsed struct {
		MCPServers map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal claude mcp config: %v", err)
	}
	if parsed.MCPServers["context7"].URL != "https://mcp.context7.com/mcp" {
		t.Fatalf("unexpected context7 entry: %+v", parsed.MCPServers["context7"])
	}
	docs := parsed.MCPServers["internal_docs"]
	if docs.URL != "https://docs.example.test/mcp" || docs.Headers["Authorization"] != "Bearer sec_synthetic_mcp_token" || docs.Headers["X-Tenant"] != "acme" {
		t.Fatalf("unexpected internal_docs entry: %+v", docs)
	}
	cleanup()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected temp mcp config file deleted by cleanup, stat err=%v", err)
	}

	// 2. Codex args + env (secret token must live in env, never argv!).
	args, env := mcp.CodexArgsAndEnv(servers)
	joinedArgs := strings.Join(args, " ")
	if strings.Contains(joinedArgs, "sec_synthetic_mcp_token") {
		t.Fatalf("bearer token must never appear in codex argv: %s", joinedArgs)
	}
	if !strings.Contains(joinedArgs, `mcp_servers.context7.url="https://mcp.context7.com/mcp"`) {
		t.Fatalf("missing context7 url arg: %s", joinedArgs)
	}
	if !strings.Contains(joinedArgs, `mcp_servers.internal_docs.bearer_token_env_var="COVE_MCP_TOKEN_1"`) {
		t.Fatalf("missing bearer_token_env_var arg: %s", joinedArgs)
	}
	if !slices.Contains(env, "COVE_MCP_TOKEN_1=sec_synthetic_mcp_token") {
		t.Fatalf("expected COVE_MCP_TOKEN_1 in env, got %v", env)
	}
}

func TestClaudeAndCodexStdioMCPConfig(t *testing.T) {
	servers := []map[string]any{
		{
			"name":    "local-fs",
			"type":    "stdio",
			"command": "npx",
			"args":    []string{"-y", "@modelcontextprotocol/server-filesystem", "/tmp/demo"},
			"env":     map[string]string{"DEMO_API_KEY": "secret_synthetic_value"},
		},
	}

	raw, ok := mcp.ClaudeConfigJSON(servers)
	if !ok {
		t.Fatalf("ClaudeConfigJSON stdio: expected ok=true")
	}
	var parsed struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal claude stdio config: %v", err)
	}
	srv, ok := parsed.MCPServers["local-fs"]
	if !ok || srv["command"] != "npx" {
		t.Fatalf("unexpected claude stdio entry: %+v", srv)
	}

	args, env := mcp.CodexArgsAndEnv(servers)
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, `mcp_servers.local-fs.command="npx"`) {
		t.Fatalf("expected codex stdio command arg, got %v", args)
	}
	if !strings.Contains(joined, `mcp_servers.local-fs.args=["-y","@modelcontextprotocol/server-filesystem","/tmp/demo"]`) {
		t.Fatalf("expected codex stdio args array, got %v", args)
	}
	if !strings.Contains(joined, `mcp_servers.local-fs.env_vars=["DEMO_API_KEY"]`) {
		t.Fatalf("expected codex stdio env_vars reference, got %v", args)
	}
	if strings.Contains(joined, "secret_synthetic_value") {
		t.Fatalf("stdio env secret must not leak into codex argv: %v", args)
	}
	if len(env) != 1 || env[0] != "DEMO_API_KEY=secret_synthetic_value" {
		t.Fatalf("expected secret in extraEnv, got %v", env)
	}
}
