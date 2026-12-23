package core

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"cove/internal/agent"
)

const reviewSlashPrompt = "Review the changes on the current branch. Report actionable findings with file and line references where available. Do not edit files."

// ExpandSlashCommandPrompt applies the built-in /review fallback when the
// provider did not advertise its own review command. Codex handles /review
// natively, so its prompt is left untouched.
func ExpandSlashCommandPrompt(provider agent.Provider, commands []agent.SlashCommand, prompt string) string {
	name, args := agent.SplitSlashCommand(prompt)
	if name != "review" || provider == agent.ProviderCodex {
		return prompt
	}
	for _, command := range commands {
		if command.Name == name && command.Builtin != "review" {
			return prompt
		}
	}
	if args != "" {
		return reviewSlashPrompt + "\n\n" + args
	}
	return reviewSlashPrompt
}

// GoalControlKey identifies an exact goal control command (such as
// "/goal pause") without treating an objective as an action.
func GoalControlKey(provider agent.Provider, hasGoal bool, text string) string {
	if !agent.IsGoalCommand(provider, text) {
		return ""
	}
	_, args := agent.SplitSlashCommand(text)
	controls := agent.GoalControls(provider)
	if provider == agent.ProviderGrok && hasGoal {
		controls = append(controls, agent.GoalControl{LabelKey: "goal.clear", Prompt: "/goal clear"})
	}
	for _, control := range controls {
		_, arg := agent.SplitSlashCommand(control.Prompt)
		if args == arg {
			return control.LabelKey
		}
	}
	return ""
}

func resolveTurnWorkDir(th *Thread) string {
	if th == nil {
		return ""
	}
	if th.ImportedDir != nil {
		return *th.ImportedDir
	}
	if p := strings.TrimSpace(th.WorktreePath); p != "" {
		return expandHomeDir(p)
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return ""
}

// buildTurnRequest is the single owner of RunRequest decoration for every
// non-demo thread turn, on desktop and headless hosts alike.
func (e *Engine) buildTurnRequest(th *Thread, userMsg Message, in SendMessageInput, attachments []StagedAttachment, forkSession bool) agent.RunRequest {
	prompt := userMsg.Text
	if len(in.QuotedFiles) > 0 {
		prompt = fmt.Sprintf("Referenced files: %s\n\n%s", strings.Join(in.QuotedFiles, ", "), prompt)
	}
	prompt, images, files := AttachmentPrompt(prompt, attachments)
	provider := NormalizeProvider(th.Provider)
	pendingGoal := GoalControlKey(provider, th.Goal != nil, prompt)
	prompt = ExpandSlashCommandPrompt(provider, th.AvailableCommands, prompt)
	if in.Handoff != nil {
		prompt = in.Handoff.Prompt(prompt)
	}

	req := agent.RunRequest{
		MonitorTasks:           true,
		Provider:               provider,
		WorktreePath:           resolveTurnWorkDir(th),
		Prompt:                 prompt,
		Images:                 images,
		Files:                  files,
		SessionID:              th.SessionID,
		ForkSession:            forkSession,
		RequireResume:          th.ImportedDir != nil && strings.TrimSpace(th.SessionID) != "",
		Model:                  th.ModelID,
		Effort:                 th.Effort,
		ServiceTier:            firstNonEmptyStr(th.serviceTier, th.ServiceTier),
		Mode:                   agent.NormalizePermissionMode(provider, th.PermissionMode),
		ThreadID:               th.ID,
		SessionCacheGeneration: e.sessionCacheGeneration + th.CacheGeneration,
		ContextWindow:          th.ContextWindowID,
	}
	if in.Handoff != nil {
		req.HandoffSnapshot = in.Handoff.Snapshot
	}
	if !req.ForkSession && strings.TrimSpace(th.SessionID) != "" &&
		(provider == agent.ProviderClaude || provider == agent.ProviderCodex && pendingGoal != "") {
		if th.Goal != nil {
			goal := agent.Goal(*th.Goal)
			req.SessionGoal = &goal
		}
	}
	if e.hookServer != nil {
		req.HookURL = e.hookServer.ThreadURL(th.ID)
	}
	return req
}

// cloneRunRequest isolates desktop-side-effect hooks from the outgoing request.
func cloneRunRequest(req agent.RunRequest) agent.RunRequest {
	cp := req
	cp.Images = slices.Clone(req.Images)
	cp.Files = slices.Clone(req.Files)
	cp.AddDirs = slices.Clone(req.AddDirs)
	cp.Environment = slices.Clone(req.Environment)
	cp.WorkspaceModes = slices.Clone(req.WorkspaceModes)
	if req.SessionGoal != nil {
		goal := *req.SessionGoal
		cp.SessionGoal = &goal
	}
	return cp
}
