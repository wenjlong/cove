package agent

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"os"
	"strings"

	"cove/internal/harness"
)

// turnReviewCommands loads the adapter command catalog only for /review
// prompts that need the built-in fallback check. Discovery failures are logged
// and explicitly fall back to nil commands (the historical fallback behavior)
// while context cancellation is returned to the caller.
func turnReviewCommands(ctx context.Context, adapter harness.Adapter, workspaceDir, prompt string) ([]harness.Command, error) {
	name, _ := SplitSlashCommand(prompt)
	if name != "review" {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	commands, err := adapter.DiscoverCommands(ctx, harness.CommandScope{WorkspaceDir: workspaceDir})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if !errors.Is(err, harness.ErrUnsupported) {
			log.Printf("agent: %s command discovery failed, using review fallback: %v", adapter.ID(), err)
		}
		return nil, nil
	}
	return commands, nil
}

// adapterCLIStatus resolves a provider binary through the shared adapter
// runtime and falls back to WSL probing when available.
func adapterCLIStatus(ctx context.Context, rt *adapterRuntime, provider Provider) harness.Status {
	if ctx != nil && ctx.Err() != nil {
		return harness.Status{}
	}
	resolve := ResolveCLI
	if rt != nil && rt.resolveCLI != nil {
		resolve = rt.resolveCLI
	}
	if path, err := resolve(BinaryName(provider)); err == nil && path != "" {
		return harness.Status{Installed: true, Path: path}
	}
	if rt != nil && rt.probeWSL != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		if status, ok := rt.probeWSL(ctx)[provider]; ok && status.Installed {
			return harness.Status{Installed: true, Path: status.Path, InWSL: status.InWSL()}
		}
	}
	return harness.Status{}
}

// listProviderNativeSessions wraps ListLocalSessions with neutral query
// filtering and summary conversion for read-only session listings.
func listProviderNativeSessions(
	ctx context.Context,
	adapterID harness.ID,
	provider Provider,
	q harness.NativeSessionQuery,
) ([]harness.NativeSessionSummary, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sessions, err := ListLocalSessions(ctx, provider)
	if err != nil {
		return nil, err
	}
	queryDir := strings.TrimSpace(q.WorkspaceDir)
	out := make([]harness.NativeSessionSummary, 0, len(sessions))
	for _, session := range sessions {
		if queryDir != "" && !sameWorkspaceDir(session.Dir, queryDir) {
			continue
		}
		if !q.Since.IsZero() && session.Updated.Before(q.Since) {
			continue
		}
		workspace := session.Dir
		if queryDir != "" {
			workspace = queryDir
		}
		out = append(out, harness.NativeSessionSummary{
			Ref:          harness.SessionRef{Harness: adapterID, ID: session.ID},
			Title:        session.Title,
			WorkspaceDir: workspace,
			UpdatedAt:    session.Updated,
		})
	}
	return out, nil
}

// exportProviderNativeSession resolves a session by ID across the provider's
// local store and converts the legacy transcript into the neutral shape.
func exportProviderNativeSession(
	ctx context.Context,
	adapterID harness.ID,
	provider Provider,
	ref harness.SessionRef,
) (harness.SessionTranscript, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return harness.SessionTranscript{}, err
	}
	if ref.Harness != adapterID || strings.TrimSpace(ref.ID) == "" || strings.ContainsAny(ref.ID, `/\`) {
		return harness.SessionTranscript{}, harness.ErrInvalidSession
	}
	sessions, err := ListLocalSessions(ctx, provider)
	if err != nil {
		return harness.SessionTranscript{}, err
	}
	var found *LocalSession
	for i := range sessions {
		if sessions[i].ID == ref.ID {
			session := sessions[i]
			found = &session
			break
		}
	}
	if found == nil {
		return harness.SessionTranscript{}, harness.ErrSessionNotFound
	}
	legacy, err := found.Load(ctx)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || os.IsNotExist(err) {
			return harness.SessionTranscript{}, harness.ErrSessionNotFound
		}
		return harness.SessionTranscript{}, err
	}
	title := legacy.Title
	if strings.TrimSpace(title) == "" {
		for _, turn := range legacy.Turns {
			if turn.IsUser && strings.TrimSpace(turn.Text) != "" {
				title = sessionPreviewTitle(turn.Text)
				break
			}
		}
	}
	legacy.Title = title
	return legacyTranscriptToHarness(legacy, ref), nil
}

// legacyTranscriptToHarness turns an internal SessionTranscript value into the
// neutral exported transcript shape.
func legacyTranscriptToHarness(legacy SessionTranscript, ref harness.SessionRef) harness.SessionTranscript {
	title := legacy.Title
	if strings.TrimSpace(title) == "" {
		for _, turn := range legacy.Turns {
			if turn.IsUser && strings.TrimSpace(turn.Text) != "" {
				title = sessionPreviewTitle(turn.Text)
				break
			}
		}
	}
	turns := make([]harness.SessionTurn, 0, len(legacy.Turns))
	for _, turn := range legacy.Turns {
		converted := harness.SessionTurn{
			IsUser:    turn.IsUser,
			Text:      turn.Text,
			Reasoning: append([]string(nil), turn.Reasoning...),
			Tools:     append([]harness.SessionToolCall(nil), turn.Tools...),
		}
		if turn.Usage != nil {
			usage := *turn.Usage
			converted.Usage = &usage
		}
		turns = append(turns, converted)
	}
	return harness.SessionTranscript{Ref: ref, Title: title, Turns: turns}
}

// expandProviderReviewPrompt applies Cove's built-in /review fallback unless
// the provider advertised a native review command for this workspace.
func expandProviderReviewPrompt(prompt string, commands []harness.Command) string {
	name, args := SplitSlashCommand(prompt)
	if name != "review" {
		return prompt
	}
	for _, command := range commands {
		if command.Name == name && command.Builtin != "review" {
			return prompt
		}
	}
	if args != "" {
		return claudeReviewPrompt + "\n\n" + args
	}
	return claudeReviewPrompt
}

func adapterModelOptions(choices []ModelChoice) []harness.ModelOption {
	out := make([]harness.ModelOption, 0, len(choices))
	seen := map[harness.ModelID]bool{}
	for _, choice := range choices {
		id := strings.TrimSpace(choice.ID)
		if id == "" {
			id = "default"
		}
		modelID := harness.ModelID(id)
		if seen[modelID] {
			continue
		}
		seen[modelID] = true
		label := strings.TrimSpace(choice.Label)
		if label == "" {
			label = id
		}
		efforts := make([]harness.EffortOption, 0, len(choice.Efforts))
		seenEffort := map[harness.EffortID]bool{}
		for _, effort := range choice.Efforts {
			level := strings.TrimSpace(effort.Level)
			if level == "" {
				continue
			}
			effortID := harness.EffortID(level)
			if seenEffort[effortID] {
				continue
			}
			seenEffort[effortID] = true
			effortLabel := strings.TrimSpace(effort.Label)
			if effortLabel == "" {
				effortLabel = EffortDisplayLabel(level)
			}
			efforts = append(efforts, harness.EffortOption{ID: effortID, Label: effortLabel})
		}
		defaultEffort := harness.EffortID(strings.TrimSpace(choice.DefaultEffort))
		if defaultEffort != "" && !seenEffort[defaultEffort] {
			defaultEffort = ""
		}
		out = append(out, harness.ModelOption{
			ID:            modelID,
			Label:         label,
			DefaultEffort: defaultEffort,
			Efforts:       efforts,
		})
	}
	if len(out) == 0 {
		out = append(out, harness.ModelOption{ID: "default", Label: "Default (CLI)"})
	}
	return out
}

func providerPermissionModeOptions(provider Provider, labels map[PermissionMode]string, readOnly PermissionMode) []harness.PermissionModeOption {
	choices := PermissionChoices(provider)
	defaultMode := DefaultPermissionMode(provider)
	out := make([]harness.PermissionModeOption, 0, len(choices))
	for _, choice := range choices {
		label := choice.Label
		if label == "" {
			if mapped, ok := labels[choice.ID]; ok {
				label = mapped
			} else {
				label = permissionModeFallbackLabel(choice.ID)
			}
		}
		out = append(out, harness.PermissionModeOption{
			ID:                harness.PermissionModeID(choice.ID),
			LabelKey:          choice.LabelKey,
			Label:             label,
			DescriptionKey:    choice.DescKey,
			Description:       choice.Description,
			Danger:            choice.Danger,
			Default:           choice.ID == defaultMode,
			AutoApprovesTools: IsAutoApproveMode(provider, choice.ID),
			ReadOnly:          readOnly != "" && choice.ID == readOnly,
		})
	}
	return out
}

func permissionModeFallbackLabel(id PermissionMode) string {
	text := strings.TrimSpace(string(id))
	if text == "" {
		return "Default"
	}
	parts := strings.FieldsFunc(text, func(r rune) bool { return r == '-' || r == '_' || r == ' ' })
	for i, part := range parts {
		if part == "" {
			continue
		}
		parts[i] = strings.ToUpper(part[:1]) + part[1:]
	}
	if len(parts) == 0 {
		return text
	}
	return strings.Join(parts, " ")
}

func providerGoalSupport(provider Provider) harness.GoalSupport {
	support := harness.GoalSupport{Command: "goal"}
	for _, control := range GoalControls(provider) {
		support.Controls = append(support.Controls, harness.GoalControl{
			Action:   goalActionForCommand(control.Prompt),
			LabelKey: control.LabelKey,
			Command:  control.Prompt,
		})
	}
	return support
}

func normalizeProviderModel(raw harness.ModelID, catalog harness.Catalog) (harness.ModelID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	for _, model := range catalog.Models {
		if strings.ToLower(string(model.ID)) == value {
			return model.ID, nil
		}
	}
	return "", harness.ErrInvalidOption
}

func normalizeProviderEffort(raw harness.EffortID, modelID harness.ModelID, catalog harness.Catalog) (harness.EffortID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	switch value {
	case "extra-high", "extra_high", "extrahigh", "x-high":
		value = "xhigh"
	case "ultra":
		value = "max"
	}
	for _, model := range catalog.Models {
		if modelID != "" && model.ID != modelID {
			continue
		}
		for _, effort := range model.Efforts {
			if strings.ToLower(string(effort.ID)) == value {
				return effort.ID, nil
			}
		}
	}
	return "", harness.ErrInvalidOption
}

func normalizeProviderServiceTier(raw harness.ServiceTierID, catalog harness.Catalog) (harness.ServiceTierID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	switch value {
	case "standard", "standard-mode":
		value = "default"
	case "fast-mode", "fastmode":
		value = "fast"
	}
	for _, tier := range catalog.ServiceTiers {
		if strings.ToLower(string(tier.ID)) == value {
			return tier.ID, nil
		}
	}
	return "", harness.ErrInvalidOption
}

func normalizeProviderContextWindow(raw harness.ContextWindowID, catalog harness.Catalog) (harness.ContextWindowID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	for _, window := range catalog.ContextWindows {
		if strings.ToLower(string(window.ID)) == value {
			return window.ID, nil
		}
	}
	return "", harness.ErrInvalidOption
}
