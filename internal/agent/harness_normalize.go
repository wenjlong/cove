package agent

import (
	"context"

	"cove/internal/harness"
)

func normalizeLegacyPermissionInput(provider Provider, in harness.OptionSelection) harness.PermissionModeID {
	if in.PermissionMode != "" {
		return harness.PermissionModeID(in.PermissionMode)
	}
	if in.LegacyMode != nil {
		return harness.PermissionModeID(PermissionModeFromLegacyInt(provider, *in.LegacyMode))
	}
	return ""
}

type adapterOptionNormalizer struct {
	provider      Provider
	catalog       func(context.Context, harness.CatalogScope) (harness.Catalog, error)
	model         func(context.Context, harness.CatalogScope, harness.ModelID, harness.Catalog) (harness.ModelID, error)
	effort        func(context.Context, harness.CatalogScope, harness.EffortID, harness.ModelID, harness.Catalog) (harness.EffortID, error)
	permission    func(context.Context, harness.CatalogScope, harness.PermissionModeID, harness.Catalog) (harness.PermissionModeID, error)
	serviceTier   func(context.Context, harness.CatalogScope, harness.ServiceTierID, harness.Catalog) (harness.ServiceTierID, error)
	contextWindow func(context.Context, harness.CatalogScope, harness.ContextWindowID, harness.Catalog) (harness.ContextWindowID, error)
}

func normalizeAdapterOptions(ctx context.Context, scope harness.CatalogScope, in harness.OptionSelection, n adapterOptionNormalizer) (harness.OptionSelection, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return harness.OptionSelection{}, err
	}
	catalog, err := n.catalog(ctx, scope)
	if err != nil {
		return harness.OptionSelection{}, err
	}
	out := in
	if n.model != nil {
		if out.Model, err = n.model(ctx, scope, in.Model, catalog); err != nil {
			return harness.OptionSelection{}, err
		}
	}
	if n.effort != nil {
		if out.Effort, err = n.effort(ctx, scope, in.Effort, out.Model, catalog); err != nil {
			return harness.OptionSelection{}, err
		}
	}
	if n.permission != nil {
		mode := normalizeLegacyPermissionInput(n.provider, in)
		if out.PermissionMode, err = n.permission(ctx, scope, mode, catalog); err != nil {
			return harness.OptionSelection{}, err
		}
	}
	if n.serviceTier != nil {
		if out.ServiceTier, err = n.serviceTier(ctx, scope, in.ServiceTier, catalog); err != nil {
			return harness.OptionSelection{}, err
		}
	}
	if n.contextWindow != nil {
		if out.ContextWindow, err = n.contextWindow(ctx, scope, in.ContextWindow, catalog); err != nil {
			return harness.OptionSelection{}, err
		}
	}
	out.LegacyMode = nil
	return out, nil
}

func staticCatalog(build func(string) harness.Catalog) func(context.Context, harness.CatalogScope) (harness.Catalog, error) {
	return func(_ context.Context, scope harness.CatalogScope) (harness.Catalog, error) {
		return build(scope.WorkspaceDir), nil
	}
}

func initStaticCatalog(build func() harness.Catalog) func(context.Context, harness.CatalogScope) (harness.Catalog, error) {
	return func(context.Context, harness.CatalogScope) (harness.Catalog, error) {
		return build(), nil
	}
}

func (a *claudeAdapter) NormalizeOptions(ctx context.Context, scope harness.CatalogScope, in harness.OptionSelection) (harness.OptionSelection, error) {
	return normalizeAdapterOptions(ctx, scope, in, adapterOptionNormalizer{
		provider: ProviderClaude,
		catalog:  staticCatalog(claudeCatalog),
		model: func(_ context.Context, _ harness.CatalogScope, raw harness.ModelID, catalog harness.Catalog) (harness.ModelID, error) {
			return normalizeClaudeModel(raw, catalog)
		},
		effort: func(_ context.Context, _ harness.CatalogScope, raw harness.EffortID, model harness.ModelID, catalog harness.Catalog) (harness.EffortID, error) {
			return normalizeClaudeEffort(raw, model, catalog)
		},
		permission: func(_ context.Context, _ harness.CatalogScope, raw harness.PermissionModeID, catalog harness.Catalog) (harness.PermissionModeID, error) {
			return normalizeClaudePermissionMode(raw, catalog)
		},
		serviceTier: func(_ context.Context, _ harness.CatalogScope, raw harness.ServiceTierID, catalog harness.Catalog) (harness.ServiceTierID, error) {
			return normalizeClaudeServiceTier(raw, catalog)
		},
		contextWindow: func(_ context.Context, _ harness.CatalogScope, raw harness.ContextWindowID, catalog harness.Catalog) (harness.ContextWindowID, error) {
			return normalizeClaudeContextWindow(raw, catalog)
		},
	})
}

func (a *codexAdapter) NormalizeOptions(ctx context.Context, scope harness.CatalogScope, in harness.OptionSelection) (harness.OptionSelection, error) {
	return normalizeAdapterOptions(ctx, scope, in, adapterOptionNormalizer{
		provider: ProviderCodex,
		catalog:  staticCatalog(codexCatalog),
		model: func(_ context.Context, _ harness.CatalogScope, raw harness.ModelID, catalog harness.Catalog) (harness.ModelID, error) {
			return normalizeCodexModel(raw, catalog)
		},
		effort: func(_ context.Context, _ harness.CatalogScope, raw harness.EffortID, model harness.ModelID, catalog harness.Catalog) (harness.EffortID, error) {
			return normalizeCodexEffort(raw, model, catalog)
		},
		permission: func(_ context.Context, _ harness.CatalogScope, raw harness.PermissionModeID, catalog harness.Catalog) (harness.PermissionModeID, error) {
			return normalizeCodexPermissionMode(raw, catalog)
		},
		serviceTier: func(_ context.Context, _ harness.CatalogScope, raw harness.ServiceTierID, catalog harness.Catalog) (harness.ServiceTierID, error) {
			return normalizeCodexServiceTier(raw, catalog)
		},
		contextWindow: func(_ context.Context, _ harness.CatalogScope, raw harness.ContextWindowID, catalog harness.Catalog) (harness.ContextWindowID, error) {
			return normalizeCodexContextWindow(raw, catalog)
		},
	})
}

func (a *zcodeAdapter) NormalizeOptions(ctx context.Context, scope harness.CatalogScope, in harness.OptionSelection) (harness.OptionSelection, error) {
	return normalizeAdapterOptions(ctx, scope, in, adapterOptionNormalizer{
		provider: ProviderZCode,
		catalog:  initStaticCatalog(zcodeCatalog),
		model: func(_ context.Context, _ harness.CatalogScope, raw harness.ModelID, catalog harness.Catalog) (harness.ModelID, error) {
			return normalizeProviderModel(raw, catalog)
		},
		effort: func(_ context.Context, _ harness.CatalogScope, raw harness.EffortID, model harness.ModelID, catalog harness.Catalog) (harness.EffortID, error) {
			return normalizeProviderEffort(raw, model, catalog)
		},
		permission: func(_ context.Context, _ harness.CatalogScope, raw harness.PermissionModeID, catalog harness.Catalog) (harness.PermissionModeID, error) {
			return normalizeZCodePermissionMode(raw, catalog)
		},
		serviceTier: func(_ context.Context, _ harness.CatalogScope, raw harness.ServiceTierID, catalog harness.Catalog) (harness.ServiceTierID, error) {
			return normalizeProviderServiceTier(raw, catalog)
		},
		contextWindow: func(_ context.Context, _ harness.CatalogScope, raw harness.ContextWindowID, catalog harness.Catalog) (harness.ContextWindowID, error) {
			return normalizeProviderContextWindow(raw, catalog)
		},
	})
}

func (a *piAdapter) NormalizeOptions(ctx context.Context, scope harness.CatalogScope, in harness.OptionSelection) (harness.OptionSelection, error) {
	return normalizeAdapterOptions(ctx, scope, in, adapterOptionNormalizer{
		provider: ProviderPi,
		catalog: func(ctx context.Context, scope harness.CatalogScope) (harness.Catalog, error) {
			return a.catalog(ctx, scope.WorkspaceDir), nil
		},
		model: func(_ context.Context, _ harness.CatalogScope, raw harness.ModelID, catalog harness.Catalog) (harness.ModelID, error) {
			return normalizeProviderModel(raw, catalog)
		},
		effort: func(_ context.Context, _ harness.CatalogScope, raw harness.EffortID, model harness.ModelID, catalog harness.Catalog) (harness.EffortID, error) {
			return normalizeProviderEffort(raw, model, catalog)
		},
		permission: func(_ context.Context, _ harness.CatalogScope, raw harness.PermissionModeID, catalog harness.Catalog) (harness.PermissionModeID, error) {
			return normalizePiPermissionMode(raw, catalog)
		},
		serviceTier: func(_ context.Context, _ harness.CatalogScope, raw harness.ServiceTierID, catalog harness.Catalog) (harness.ServiceTierID, error) {
			return normalizeProviderServiceTier(raw, catalog)
		},
		contextWindow: func(_ context.Context, _ harness.CatalogScope, raw harness.ContextWindowID, catalog harness.Catalog) (harness.ContextWindowID, error) {
			return normalizeProviderContextWindow(raw, catalog)
		},
	})
}

func (a *acpCLIAdapter) NormalizeOptions(ctx context.Context, scope harness.CatalogScope, in harness.OptionSelection) (harness.OptionSelection, error) {
	return normalizeAdapterOptions(ctx, scope, in, adapterOptionNormalizer{
		provider: a.provider,
		catalog: func(ctx context.Context, scope harness.CatalogScope) (harness.Catalog, error) {
			return a.catalog(ctx, scope.WorkspaceDir), nil
		},
		model: func(_ context.Context, _ harness.CatalogScope, raw harness.ModelID, catalog harness.Catalog) (harness.ModelID, error) {
			return normalizeACPCLIModel(raw, catalog)
		},
		effort: func(_ context.Context, _ harness.CatalogScope, raw harness.EffortID, model harness.ModelID, catalog harness.Catalog) (harness.EffortID, error) {
			return normalizeACPCLIEffort(raw, model, catalog)
		},
		permission: func(_ context.Context, _ harness.CatalogScope, raw harness.PermissionModeID, catalog harness.Catalog) (harness.PermissionModeID, error) {
			return a.normalizePermissionMode(raw, catalog)
		},
		serviceTier: func(_ context.Context, _ harness.CatalogScope, raw harness.ServiceTierID, catalog harness.Catalog) (harness.ServiceTierID, error) {
			return normalizeACPCLIServiceTier(raw, catalog)
		},
		contextWindow: func(_ context.Context, _ harness.CatalogScope, raw harness.ContextWindowID, catalog harness.Catalog) (harness.ContextWindowID, error) {
			return normalizeACPCLIContextWindow(raw, catalog)
		},
	})
}

func (a *acpGeneralAdapter) NormalizeOptions(ctx context.Context, scope harness.CatalogScope, in harness.OptionSelection) (harness.OptionSelection, error) {
	return normalizeAdapterOptions(ctx, scope, in, adapterOptionNormalizer{
		provider: a.provider,
		catalog: func(ctx context.Context, scope harness.CatalogScope) (harness.Catalog, error) {
			return a.Catalog(ctx, scope)
		},
		model: func(ctx context.Context, scope harness.CatalogScope, raw harness.ModelID, catalog harness.Catalog) (harness.ModelID, error) {
			return a.normalizeModel(ctx, raw, scope.WorkspaceDir, catalog)
		},
		effort: func(_ context.Context, _ harness.CatalogScope, raw harness.EffortID, model harness.ModelID, catalog harness.Catalog) (harness.EffortID, error) {
			return a.normalizeEffort(raw, model, catalog)
		},
		permission: func(_ context.Context, _ harness.CatalogScope, raw harness.PermissionModeID, catalog harness.Catalog) (harness.PermissionModeID, error) {
			return a.normalizePermissionMode(raw, catalog)
		},
		serviceTier: func(ctx context.Context, scope harness.CatalogScope, raw harness.ServiceTierID, catalog harness.Catalog) (harness.ServiceTierID, error) {
			return a.normalizeServiceTier(ctx, raw, scope.WorkspaceDir, catalog)
		},
		contextWindow: func(_ context.Context, _ harness.CatalogScope, raw harness.ContextWindowID, catalog harness.Catalog) (harness.ContextWindowID, error) {
			return normalizeContextWindowOption(raw, catalog)
		},
	})
}

func (a *specializedACPAdapter) NormalizeOptions(ctx context.Context, scope harness.CatalogScope, in harness.OptionSelection) (harness.OptionSelection, error) {
	return normalizeAdapterOptions(ctx, scope, in, adapterOptionNormalizer{
		provider: a.spec.provider,
		catalog: func(ctx context.Context, scope harness.CatalogScope) (harness.Catalog, error) {
			return a.Catalog(ctx, scope)
		},
		model: func(_ context.Context, _ harness.CatalogScope, raw harness.ModelID, catalog harness.Catalog) (harness.ModelID, error) {
			return normalizeSpecializedModel(raw, catalog)
		},
		effort: func(_ context.Context, _ harness.CatalogScope, raw harness.EffortID, model harness.ModelID, catalog harness.Catalog) (harness.EffortID, error) {
			return normalizeSpecializedEffort(raw, model, catalog)
		},
		permission: func(_ context.Context, _ harness.CatalogScope, raw harness.PermissionModeID, catalog harness.Catalog) (harness.PermissionModeID, error) {
			return a.normalizePermissionMode(raw, catalog)
		},
		serviceTier: func(_ context.Context, _ harness.CatalogScope, raw harness.ServiceTierID, catalog harness.Catalog) (harness.ServiceTierID, error) {
			return normalizeSpecializedServiceTier(raw, catalog)
		},
		contextWindow: func(_ context.Context, _ harness.CatalogScope, raw harness.ContextWindowID, catalog harness.Catalog) (harness.ContextWindowID, error) {
			return normalizeSpecializedContextWindow(raw, catalog)
		},
	})
}
