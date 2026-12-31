package agent

import "testing"

func TestParseProvider(t *testing.T) {
	cases := []struct {
		raw  string
		want Provider
	}{
		// Empty and whitespace fall back to Claude.
		{"", ProviderClaude},
		{"   ", ProviderClaude},
		{"\t\n", ProviderClaude},

		// Claude
		{"claude", ProviderClaude},
		{"Claude", ProviderClaude},
		{"claude code", ProviderClaude},
		{"  Claude Code  ", ProviderClaude},

		// Codex
		{"codex", ProviderCodex},
		{"Codex", ProviderCodex},
		{"codex cli", ProviderCodex},
		{"  CODEX CLI ", ProviderCodex},

		// Antigravity
		{"antigravity", ProviderAntigravity},
		{"Antigravity", ProviderAntigravity},
		{"agy", ProviderAntigravity},
		{"  AGY\t", ProviderAntigravity},

		// OpenCode
		{"opencode", ProviderOpenCode},
		{"OpenCode", ProviderOpenCode},

		// Hermes
		{"hermes", ProviderHermes},
		{"HERMES", ProviderHermes},

		// ZCode
		{"zcode", ProviderZCode},
		{"ZCode", ProviderZCode},
		{"z-code", ProviderZCode},
		{"z code", ProviderZCode},

		// Pi
		{"pi", ProviderPi},
		{"PI", ProviderPi},
		{"pi-coding-agent", ProviderPi},
		{"pi coding agent", ProviderPi},

		// Grok
		{"grok", ProviderGrok},
		{"grok build", ProviderGrok},
		{"Grok Build", ProviderGrok},

		// MiMo Code
		{"mimo", ProviderMiMoCode},
		{"mimocode", ProviderMiMoCode},
		{"mimo code", ProviderMiMoCode},
		{"MiMo Code", ProviderMiMoCode},
		{"mimo-code", ProviderMiMoCode},

		// Kimi
		{"kimi", ProviderKimi},
		{"kimi code", ProviderKimi},
		{"Kimi Code", ProviderKimi},
		{"kimi-code", ProviderKimi},
		{"kimicode", ProviderKimi},

		// DeepSeek Harness
		{"dsh", ProviderDSH},
		{"deepseek", ProviderDSH},
		{"deepseek harness", ProviderDSH},
		{"DeepSeek Harness", ProviderDSH},
		{"deepseek-harness", ProviderDSH},

		// Factory Droid
		{"droid", ProviderDroid},
		{"factory", ProviderDroid},
		{"factory droid", ProviderDroid},
		{"Factory Droid", ProviderDroid},
		{"factory-droid", ProviderDroid},
		{"factorydroid", ProviderDroid},

		// Oh My Pi
		{"ohmypi", ProviderOhMyPi},
		{"oh-my-pi", ProviderOhMyPi},
		{"oh my pi", ProviderOhMyPi},
		{"Oh My Pi", ProviderOhMyPi},
		{"omp", ProviderOhMyPi},
		{"OMP", ProviderOhMyPi},

		// CodeBuddy
		{"codebuddy", ProviderCodeBuddy},
		{"CodeBuddy", ProviderCodeBuddy},
		{"codebuddy-code", ProviderCodeBuddy},
		{"cbc", ProviderCodeBuddy},

		// Cursor
		{"cursor", ProviderCursor},
		{"cursor-agent", ProviderCursor},
		{"cursor agent", ProviderCursor},
		{"Cursor Agent", ProviderCursor},

		// GitHub Copilot
		{"copilot", ProviderCopilot},
		{"github copilot", ProviderCopilot},
		{"GitHub Copilot", ProviderCopilot},
		{"github copilot cli", ProviderCopilot},
		{"GitHub Copilot CLI", ProviderCopilot},
		{"github-copilot", ProviderCopilot},

		// Qwen
		{"qwen", ProviderQwen},
		{"qwen code", ProviderQwen},
		{"Qwen Code", ProviderQwen},
		{"qwen-code", ProviderQwen},
		{"qwencode", ProviderQwen},

		// Kiro
		{"kiro", ProviderKiro},
		{"kiro-cli", ProviderKiro},
		{"kiro cli", ProviderKiro},
		{"Kiro CLI", ProviderKiro},

		// Cline
		{"cline", ProviderCline},
		{"Cline", ProviderCline},
		{"cline-cli", ProviderCline},
		{"Cline CLI", ProviderCline},

		// Unknown providers preserve trimmed lowercase value.
		{"unknown", Provider("unknown")},
		{"  Custom-Agent  ", Provider("custom-agent")},
		{"FooBar", Provider("foobar")},
	}
	for _, tc := range cases {
		if got := ParseProvider(tc.raw); got != tc.want {
			t.Errorf("ParseProvider(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
