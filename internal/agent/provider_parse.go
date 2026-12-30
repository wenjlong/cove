package agent

import "strings"

// ParseProvider resolves a persisted provider ID or display name alias
// (e.g. "Codex CLI", "Claude Code", "agy") to its canonical Provider ID.
// Empty/whitespace input defaults to ProviderClaude; unrecognized strings
// are returned trimmed and lowercased.
func ParseProvider(raw string) Provider {
	low := strings.ToLower(strings.TrimSpace(raw))
	switch low {
	case "", "claude", "claude code":
		return ProviderClaude
	case "codex", "codex cli":
		return ProviderCodex
	case "antigravity", "agy":
		return ProviderAntigravity
	case "opencode":
		return ProviderOpenCode
	case "hermes":
		return ProviderHermes
	case "zcode", "z-code", "z code":
		return ProviderZCode
	case "pi", "pi-coding-agent", "pi coding agent":
		return ProviderPi
	case "grok", "grok build":
		return ProviderGrok
	case "mimo", "mimocode", "mimo code", "mimo-code":
		return ProviderMiMoCode
	case "kimi", "kimi code", "kimi-code", "kimicode":
		return ProviderKimi
	case "dsh", "deepseek", "deepseek harness", "deepseek-harness":
		return ProviderDSH
	case "droid", "factory", "factory droid", "factory-droid", "factorydroid":
		return ProviderDroid
	case "ohmypi", "oh-my-pi", "oh my pi", "omp":
		return ProviderOhMyPi
	case "codebuddy", "codebuddy-code", "cbc":
		return ProviderCodeBuddy
	case "cursor", "cursor-agent", "cursor agent":
		return ProviderCursor
	case "copilot", "github copilot", "github copilot cli", "github-copilot":
		return ProviderCopilot
	case "qwen", "qwen code", "qwen-code", "qwencode":
		return ProviderQwen
	case "kiro", "kiro-cli", "kiro cli":
		return ProviderKiro
	case "cline", "cline-cli", "cline cli":
		return ProviderCline
	default:
		return Provider(low)
	}
}
