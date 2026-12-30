package agent

import (
	"context"
	"strings"

	"cove/internal/harness"
)

func normalizeLegacyPermissionInput(provider Provider, in harness.OptionSelection) harness.PermissionModeID {
	if strings.TrimSpace(string(in.PermissionMode)) != "" {
		return in.PermissionMode
	}
	if in.LegacyMode != nil {
		return harness.PermissionModeID(PermissionModeFromLegacyInt(provider, *in.LegacyMode))
	}
	return ""
}

func (a *claudeAdapter) NormalizeOptions(ctx context.Context, scope harness.CatalogScope, in harness.OptionSelection) (harness.OptionSelection, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return harness.OptionSelection{}, err
		}
	}
	catalog := claudeCatalog(scope.WorkspaceDir)
	out := in
	var err error
	if out.Model, err = normalizeClaudeModel(in.Model, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.Effort, err = normalizeClaudeEffort(in.Effort, out.Model, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.PermissionMode, err = normalizeClaudePermissionMode(normalizeLegacyPermissionInput(ProviderClaude, in), catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.ServiceTier, err = normalizeClaudeServiceTier(in.ServiceTier, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.ContextWindow, err = normalizeClaudeContextWindow(in.ContextWindow, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	out.LegacyMode = nil
	return out, nil
}

func (a *codexAdapter) NormalizeOptions(ctx context.Context, scope harness.CatalogScope, in harness.OptionSelection) (harness.OptionSelection, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return harness.OptionSelection{}, err
		}
	}
	catalog := codexCatalog(scope.WorkspaceDir)
	out := in
	var err error
	if out.Model, err = normalizeCodexModel(in.Model, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.Effort, err = normalizeCodexEffort(in.Effort, out.Model, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.PermissionMode, err = normalizeCodexPermissionMode(normalizeLegacyPermissionInput(ProviderCodex, in), catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.ServiceTier, err = normalizeCodexServiceTier(in.ServiceTier, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.ContextWindow, err = normalizeCodexContextWindow(in.ContextWindow, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	out.LegacyMode = nil
	return out, nil
}

func (a *zcodeAdapter) NormalizeOptions(ctx context.Context, scope harness.CatalogScope, in harness.OptionSelection) (harness.OptionSelection, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return harness.OptionSelection{}, err
		}
	}
	catalog := zcodeCatalog()
	out := in
	var err error
	if out.Model, err = normalizeProviderModel(in.Model, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.Effort, err = normalizeProviderEffort(in.Effort, out.Model, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.PermissionMode, err = normalizeZCodePermissionMode(normalizeLegacyPermissionInput(ProviderZCode, in), catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.ServiceTier, err = normalizeProviderServiceTier(in.ServiceTier, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.ContextWindow, err = normalizeProviderContextWindow(in.ContextWindow, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	out.LegacyMode = nil
	return out, nil
}

func (a *piAdapter) NormalizeOptions(ctx context.Context, scope harness.CatalogScope, in harness.OptionSelection) (harness.OptionSelection, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return harness.OptionSelection{}, err
	}
	catalog := a.catalog(ctx, scope.WorkspaceDir)
	out := in
	var err error
	if out.Model, err = normalizeProviderModel(in.Model, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.Effort, err = normalizeProviderEffort(in.Effort, out.Model, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.PermissionMode, err = normalizePiPermissionMode(normalizeLegacyPermissionInput(ProviderPi, in), catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.ServiceTier, err = normalizeProviderServiceTier(in.ServiceTier, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.ContextWindow, err = normalizeProviderContextWindow(in.ContextWindow, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	out.LegacyMode = nil
	return out, nil
}

func (a *acpCLIAdapter) NormalizeOptions(ctx context.Context, scope harness.CatalogScope, in harness.OptionSelection) (harness.OptionSelection, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return harness.OptionSelection{}, err
		}
	}
	catalog := a.catalog(ctx, scope.WorkspaceDir)
	out := in
	var err error
	if out.Model, err = normalizeACPCLIModel(in.Model, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.Effort, err = normalizeACPCLIEffort(in.Effort, out.Model, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.PermissionMode, err = a.normalizePermissionMode(normalizeLegacyPermissionInput(a.provider, in), catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.ServiceTier, err = normalizeACPCLIServiceTier(in.ServiceTier, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.ContextWindow, err = normalizeACPCLIContextWindow(in.ContextWindow, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	out.LegacyMode = nil
	return out, nil
}

func (a *acpGeneralAdapter) NormalizeOptions(ctx context.Context, scope harness.CatalogScope, in harness.OptionSelection) (harness.OptionSelection, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return harness.OptionSelection{}, err
	}
	catalog, err := a.Catalog(ctx, scope)
	if err != nil {
		return harness.OptionSelection{}, err
	}
	out := in
	if out.Model, err = a.normalizeModel(ctx, in.Model, scope.WorkspaceDir, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.Effort, err = a.normalizeEffort(in.Effort, out.Model, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.PermissionMode, err = a.normalizePermissionMode(normalizeLegacyPermissionInput(a.provider, in), catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.ServiceTier, err = a.normalizeServiceTier(ctx, in.ServiceTier, scope.WorkspaceDir, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.ContextWindow, err = normalizeContextWindowOption(in.ContextWindow, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	out.LegacyMode = nil
	return out, nil
}

func (a *specializedACPAdapter) NormalizeOptions(ctx context.Context, scope harness.CatalogScope, in harness.OptionSelection) (harness.OptionSelection, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return harness.OptionSelection{}, err
	}
	catalog, err := a.Catalog(ctx, scope)
	if err != nil {
		return harness.OptionSelection{}, err
	}
	out := in
	if out.Model, err = normalizeSpecializedModel(in.Model, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.Effort, err = normalizeSpecializedEffort(in.Effort, out.Model, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.PermissionMode, err = a.normalizePermissionMode(normalizeLegacyPermissionInput(a.spec.provider, in), catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.ServiceTier, err = normalizeSpecializedServiceTier(in.ServiceTier, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	if out.ContextWindow, err = normalizeSpecializedContextWindow(in.ContextWindow, catalog); err != nil {
		return harness.OptionSelection{}, err
	}
	out.LegacyMode = nil
	return out, nil
}
