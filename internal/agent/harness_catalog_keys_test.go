package agent

import (
	"context"
	"errors"
	"slices"
	"testing"

	"cove/internal/harness"
	"cove/internal/harness/harnesstest"
	"cove/internal/i18n"
)

var allProviderIDs = []Provider{
	ProviderClaude, ProviderCodex, ProviderAntigravity, ProviderOpenCode, ProviderHermes,
	ProviderZCode, ProviderPi, ProviderGrok, ProviderMiMoCode, ProviderKimi, ProviderDSH,
	ProviderDroid, ProviderOhMyPi, ProviderCodeBuddy, ProviderCursor, ProviderCopilot,
	ProviderQwen, ProviderKiro, ProviderCline,
}

func assertLocalizedKey(t *testing.T, key string) {
	t.Helper()
	if key == "" {
		t.Fatal("empty i18n key")
	}
	for _, tag := range i18n.Supported {
		got := i18n.T(tag, key)
		if got == "" || got == key {
			t.Fatalf("i18n key %q missing in %s (got %q)", key, tag, got)
		}
	}
}

func TestPermissionChoiceKeysAreLocalizedAcrossAdapters(t *testing.T) {
	for _, provider := range allProviderIDs {
		choices := PermissionChoices(provider)
		if len(choices) == 0 {
			t.Fatalf("%s has no permission choices", provider)
		}
		for _, choice := range choices {
			labelKey, descKey := choice.LabelKey, choice.DescKey
			assertLocalizedKey(t, labelKey)
			assertLocalizedKey(t, descKey)
		}
	}
}

func TestACPLICatalogPermissionOptionsCarryLocalizedKeys(t *testing.T) {
	for _, provider := range []Provider{
		ProviderOhMyPi, ProviderCodeBuddy, ProviderCursor, ProviderCopilot,
		ProviderQwen, ProviderKiro, ProviderCline,
	} {
		t.Run(string(provider), func(t *testing.T) {
			adapter := newACPLIAdapter(acpCLIAdapterSpec{provider: provider}, acpCLIAdapterOptions{})
			options := adapter.permissionModes(context.Background(), "")
			if len(options) == 0 {
				t.Fatal("no permission modes")
			}
			for _, option := range options {
				if option.LabelKey == "" {
					t.Errorf("option %q has no LabelKey", option.ID)
					continue
				}
				if option.DescriptionKey == "" {
					t.Errorf("option %q has no DescriptionKey", option.ID)
				}
				assertLocalizedKey(t, option.LabelKey)
				if option.DescriptionKey != "" {
					assertLocalizedKey(t, option.DescriptionKey)
				}
			}
		})
	}
}

func TestSpecializedPermissionMetadataCarriesLocalizedKeys(t *testing.T) {
	for _, provider := range []Provider{ProviderMiMoCode, ProviderKimi, ProviderDSH, ProviderDroid} {
		t.Run(string(provider), func(t *testing.T) {
			spec := specializedACPSpecFor(provider)
			if len(spec.labels) == 0 {
				t.Fatal("missing specialized labels")
			}
			for mode, meta := range spec.labels {
				if meta.labelKey == "" || meta.descKey == "" {
					t.Errorf("mode %q labels = %+v, want both i18n keys", mode, meta)
					continue
				}
				assertLocalizedKey(t, meta.labelKey)
				assertLocalizedKey(t, meta.descKey)
			}
			if len(PermissionChoices(provider)) != len(spec.labels) {
				t.Fatalf("choices=%d labels=%d", len(PermissionChoices(provider)), len(spec.labels))
			}
			for _, option := range specializedPermissionBaseOptions(provider, spec.labels, spec.readOnlyMode) {
				if option.LabelKey == "" || option.DescriptionKey == "" {
					t.Errorf("option %q = %+v, want LabelKey and DescriptionKey", option.ID, option)
				}
			}
		})
	}
}

type reviewCommandStubAdapter struct {
	*harnesstest.Fake
	calls    int
	err      error
	commands []harness.Command
}

func (a *reviewCommandStubAdapter) DiscoverCommands(ctx context.Context, _ harness.CommandScope) ([]harness.Command, error) {
	a.calls++
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if a.err != nil {
		return nil, a.err
	}
	return a.commands, nil
}

func TestTurnReviewCommandsDiscoversOnlyForReviewAndFallsBackExplicitly(t *testing.T) {
	base := harnesstest.NewFake()
	base.HarnessID = harness.ID(ProviderZCode)
	stub := &reviewCommandStubAdapter{Fake: base}
	ctx := context.Background()

	if commands, err := turnReviewCommands(ctx, stub, "/workspace", "ordinary prompt"); err != nil || commands != nil {
		t.Fatalf("ordinary prompt = %v, %v; want no discovery", commands, err)
	}
	if stub.calls != 0 {
		t.Fatalf("ordinary prompt called DiscoverCommands %d times", stub.calls)
	}

	stub.err = errors.New("synthetic discovery failure")
	if commands, err := turnReviewCommands(ctx, stub, "/workspace", "/review please"); err != nil || commands != nil {
		t.Fatalf("review discovery fallback = %v, %v; want nil, nil", commands, err)
	}
	if stub.calls != 1 {
		t.Fatalf("review discovery calls = %d, want 1", stub.calls)
	}

	stub.err = nil
	stub.commands = []harness.Command{{Name: "review", Builtin: "review"}}
	commands, err := turnReviewCommands(ctx, stub, "/workspace", "/review please")
	if err != nil || len(commands) != 1 || commands[0].Name != "review" {
		t.Fatalf("review discovery = %v, %v", commands, err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := turnReviewCommands(cancelled, stub, "/workspace", "/review"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled review discovery error = %v, want context.Canceled", err)
	}
}

func TestNormalizeAdapterOptionsAppliesSharedPipeline(t *testing.T) {
	var order []string
	legacy := 2
	normalizer := adapterOptionNormalizer{
		provider: ProviderClaude,
		catalog: func(context.Context, harness.CatalogScope) (harness.Catalog, error) {
			order = append(order, "catalog")
			return harness.Catalog{}, nil
		},
		model: func(_ context.Context, _ harness.CatalogScope, raw harness.ModelID, _ harness.Catalog) (harness.ModelID, error) {
			order = append(order, "model")
			return raw, nil
		},
		effort: func(_ context.Context, _ harness.CatalogScope, raw harness.EffortID, model harness.ModelID, _ harness.Catalog) (harness.EffortID, error) {
			order = append(order, "effort:"+string(model))
			return raw, nil
		},
		permission: func(_ context.Context, _ harness.CatalogScope, raw harness.PermissionModeID, _ harness.Catalog) (harness.PermissionModeID, error) {
			order = append(order, "permission:"+string(raw))
			return raw, nil
		},
		serviceTier: func(_ context.Context, _ harness.CatalogScope, raw harness.ServiceTierID, _ harness.Catalog) (harness.ServiceTierID, error) {
			order = append(order, "tier")
			return raw, nil
		},
		contextWindow: func(_ context.Context, _ harness.CatalogScope, raw harness.ContextWindowID, _ harness.Catalog) (harness.ContextWindowID, error) {
			order = append(order, "window")
			return raw, nil
		},
	}
	out, err := normalizeAdapterOptions(context.Background(), harness.CatalogScope{}, harness.OptionSelection{
		Model: "m", Effort: "high", LegacyMode: &legacy, ServiceTier: "fast", ContextWindow: "1m",
	}, normalizer)
	if err != nil {
		t.Fatalf("normalizeAdapterOptions: %v", err)
	}
	wantOrder := []string{
		"catalog", "model", "effort:m",
		"permission:" + string(NormalizePermissionMode(ProviderClaude, ModePlan)),
		"tier", "window",
	}
	if !slices.Equal(order, wantOrder) {
		t.Fatalf("pipeline order = %v, want %v", order, wantOrder)
	}
	if out.LegacyMode != nil {
		t.Fatal("normalizeAdapterOptions did not clear LegacyMode")
	}
	if out.Model != "m" || out.Effort != "high" || out.ServiceTier != "fast" || out.ContextWindow != "1m" {
		t.Fatalf("normalized selection = %+v", out)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	_, err = normalizeAdapterOptions(cancelled, harness.CatalogScope{}, harness.OptionSelection{}, adapterOptionNormalizer{
		catalog: func(context.Context, harness.CatalogScope) (harness.Catalog, error) {
			called = true
			return harness.Catalog{}, nil
		},
	})
	if !errors.Is(err, context.Canceled) || called {
		t.Fatalf("cancelled normalization = %v, catalog called=%v", err, called)
	}
}
