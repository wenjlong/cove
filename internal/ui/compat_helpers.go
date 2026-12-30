package coveui

import (
	"cove/internal/agent"
	"cove/internal/core"
)

// Host-side conversion helpers retained for UI compatibility seams that still
// consume legacy agent catalogs while the Engine uses neutral contracts.
func convertPermissions(choices []agent.PermissionOption, translate func(string) string) []core.PermissionOption {
	out := make([]core.PermissionOption, 0, len(choices))
	for _, choice := range choices {
		label := choice.Label
		if choice.LabelKey != "" {
			label = translate(choice.LabelKey)
		}
		out = append(out, core.PermissionOption{ID: choice.ID, Label: label})
	}
	return out
}

func convertPermissionChoices(provider agent.Provider, translate func(string) string) []core.PermissionOption {
	return convertPermissions(agent.PermissionChoices(provider), translate)
}

func convertAgentModels(choices []agent.ModelChoice) []core.ModelOption {
	out := make([]core.ModelOption, 0, len(choices))
	for _, ch := range choices {
		var efforts []string
		for _, ef := range ch.Efforts {
			if ef.Level != "" {
				efforts = append(efforts, ef.Level)
			}
		}
		out = append(out, core.ModelOption{
			ID:            ch.ID,
			Label:         ch.Label,
			DefaultEffort: ch.DefaultEffort,
			Efforts:       efforts,
		})
	}
	return out
}
