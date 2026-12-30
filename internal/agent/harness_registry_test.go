package agent

import (
	"context"
	"errors"
	"slices"
	"testing"

	"cove/internal/harness"
	"cove/internal/harness/harnesstest"
)

func TestHarnessRegistryResolvesRegisteredClaudeAdapter(t *testing.T) {
	reg := NewHarnessRegistry(RegistryOptions{DisableWSLProbe: true})
	defer func() {
		if err := reg.Close(context.Background()); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}()

	adapter, err := reg.Resolve("claude")
	if err != nil {
		t.Fatalf("Resolve(claude): %v", err)
	}
	if adapter.ID() != harness.ID("claude") {
		t.Fatalf("ID = %q, want claude", adapter.ID())
	}
	for _, alias := range []string{"claude code", "Claude Code", " claude "} {
		found, err := reg.Resolve(alias)
		if err != nil || found != adapter {
			t.Fatalf("Resolve(%q) = %v, %v; want Claude adapter", alias, found, err)
		}
	}
	for _, unknown := range []string{"", "not-a-harness", "codex"} {
		if _, err := reg.Resolve(unknown); !errors.Is(err, harness.ErrUnknownHarness) {
			t.Fatalf("Resolve(%q) error = %v, want ErrUnknownHarness", unknown, err)
		}
	}
	if got := adapter.Display(); got.Name != "Claude" || got.Label != "Claude Code" {
		t.Fatalf("Display = %+v", got)
	}
	aliases := adapter.Aliases()
	if len(aliases) == 0 || slices.Contains(aliases, "claude") {
		t.Fatalf("Aliases = %v", aliases)
	}
	all := reg.All()
	if !slices.Contains(all, adapter) {
		t.Fatalf("All = %v, want Claude adapter included", all)
	}
}

func TestHarnessRegistrySortsAdaptersAndFansOutInteractions(t *testing.T) {
	fakeB := harnesstest.NewFake()
	fakeB.HarnessID = "b-harness"
	fakeB.AliasList = []string{"bee"}
	fakeA := harnesstest.NewFake()
	fakeA.HarnessID = "a-harness"
	fakeA.AliasList = []string{"aye"}

	reg := NewHarnessRegistry(RegistryOptions{Adapters: []harness.Adapter{fakeB, fakeA}, DisableWSLProbe: true})
	all := reg.All()
	if len(all) != 2 || all[0].ID() != "a-harness" || all[1].ID() != "b-harness" {
		t.Fatalf("All order = %v", []harness.ID{all[0].ID(), all[1].ID()})
	}
	if found, err := reg.Resolve("bee"); err != nil || found != fakeB {
		t.Fatalf("Resolve(bee) = %v, %v", found, err)
	}

	adapterCh := make(chan harness.InteractionRequest, 2)
	registryCh := make(chan harness.InteractionRequest, 2)
	unsubAdapter := fakeA.SubscribeInteractions(func(req harness.InteractionRequest) { adapterCh <- req })
	unsubRegistry := reg.SubscribeInteractions(func(req harness.InteractionRequest) { registryCh <- req })
	req := harness.InteractionRequest{
		Ref:      harness.InteractionRef{Harness: "a-harness", ID: "oob-test"},
		Kind:     harness.InteractionApproval,
		Approval: &harness.ApprovalRequest{ToolID: "tool-1", Headline: "Approve?"},
	}
	fakeA.PublishInteraction(req)
	for name, ch := range map[string]<-chan harness.InteractionRequest{"adapter": adapterCh, "registry": registryCh} {
		select {
		case got := <-ch:
			if got.Ref != req.Ref || got.Kind != req.Kind {
				t.Fatalf("%s got %+v", name, got)
			}
		default:
			t.Fatalf("%s did not receive published interaction", name)
		}
	}
	unsubAdapter()
	unsubRegistry()
	unsubAdapter()
	unsubRegistry()
	fakeA.PublishInteraction(req)
	select {
	case got := <-adapterCh:
		t.Fatalf("adapter received after unsubscribe: %+v", got)
	default:
	}
	select {
	case got := <-registryCh:
		t.Fatalf("registry received after unsubscribe: %+v", got)
	default:
	}

	if err := reg.Close(context.Background()); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := reg.Close(context.Background()); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestClaudeCapabilitiesAdvertiseImplementedFeatures(t *testing.T) {
	reg := NewHarnessRegistry(RegistryOptions{DisableWSLProbe: true})
	adapter, err := reg.Resolve("claude")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	defer reg.Close(context.Background())
	caps := adapter.Capabilities()
	if !caps.Sessions.Resume || !caps.Sessions.Fork || !caps.Sessions.RequireExistingResume {
		t.Fatalf("session capabilities = %+v", caps.Sessions)
	}
	if !caps.Controls.Steer || !caps.Controls.StopTask {
		t.Fatalf("control capabilities = %+v", caps.Controls)
	}
	if !caps.Commands.Discovery || !caps.Interactions.Approvals || !caps.Interactions.Questions || !caps.Interactions.OutOfBand {
		t.Fatalf("command/interaction capabilities = %+v %+v", caps.Commands, caps.Interactions)
	}
	if !caps.NativeSessions.List || !caps.NativeSessions.Export {
		t.Fatalf("native session capabilities = %+v", caps.NativeSessions)
	}
	if !caps.Inputs.Images || !caps.Inputs.Files || !caps.Inputs.ExtraDirs || !caps.Inputs.MCPServers ||
		!caps.Inputs.Handoff || !caps.Inputs.Usage || !caps.Inputs.ContextWindow {
		t.Fatalf("input capabilities = %+v", caps.Inputs)
	}
}
