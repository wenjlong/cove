package harnesstest_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"cove/internal/harness"
	"cove/internal/harness/harnesstest"
)

func TestFakeRecordsNormalizedRequestsAndScopes(t *testing.T) {
	fixture := harnesstest.NewFixture(t)
	fake := fixture.Adapter.(*harnesstest.Fake)
	ctx := context.Background()

	if _, err := fake.Catalog(ctx, harness.CatalogScope{WorkspaceDir: fixture.WorkspaceDir}); err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	ref := harness.SessionRef{Harness: fake.ID(), ID: "native-1"}
	if _, err := fake.Catalog(ctx, harness.CatalogScope{WorkspaceDir: fixture.WorkspaceDir, Session: &ref}); err != nil {
		t.Fatalf("session Catalog: %v", err)
	}
	scopes := fake.CatalogScopes()
	if len(scopes) != 2 || scopes[0].Session != nil || scopes[1].Session == nil || *scopes[1].Session != ref {
		t.Fatalf("catalog scopes = %+v", scopes)
	}

	commandScope := harness.CommandScope{WorkspaceDir: fixture.WorkspaceDir, Session: &ref}
	if _, err := fake.DiscoverCommands(ctx, commandScope); err != nil {
		t.Fatalf("DiscoverCommands: %v", err)
	}
	cmdScopes := fake.CommandScopes()
	if len(cmdScopes) != 1 || cmdScopes[0].Session == nil || *cmdScopes[0].Session != ref {
		t.Fatalf("command scopes = %+v", cmdScopes)
	}

	req := harnesstest.ValidTurnRequest(fixture)
	req.Model = "legacy-model"
	req.PermissionMode = "legacy-plan"
	run, err := fake.BeginTurn(ctx, req, func(harness.Event) {})
	if err != nil {
		t.Fatalf("BeginTurn: %v", err)
	}
	<-run.Done()
	if got, ok := fake.LastTurnRequest(); !ok || got.Model != "fake-model" || got.PermissionMode != "plan" {
		t.Fatalf("last request = %+v, ok=%v", got, ok)
	}

	fake.ReleaseThread(ctx, "thread-a")
	fake.ReleaseThread(ctx, "thread-b")
	if got := fake.ReleasedThreads(); !reflect.DeepEqual(got, []string{"thread-a", "thread-b"}) {
		t.Fatalf("released threads = %v", got)
	}
}

func TestFakeCommandUpdates(t *testing.T) {
	fake := harnesstest.NewFake()
	ctx := context.Background()
	initial, err := fake.DiscoverCommands(ctx, harness.CommandScope{WorkspaceDir: "/synthetic"})
	if err != nil {
		t.Fatalf("DiscoverCommands: %v", err)
	}
	if len(initial) == 0 {
		t.Fatal("expected initial commands")
	}
	for _, cmd := range initial {
		if cmd.Trigger == "" {
			t.Fatalf("command %q has empty trigger; adapter must normalize to \"/\"", cmd.Name)
		}
	}
	replacement := []harness.Command{{Name: "new", Trigger: "/"}}
	fake.SetCommands(replacement)
	updated, err := fake.DiscoverCommands(ctx, harness.CommandScope{WorkspaceDir: "/synthetic"})
	if err != nil {
		t.Fatalf("DiscoverCommands after SetCommands: %v", err)
	}
	if !reflect.DeepEqual(updated, replacement) {
		t.Fatalf("updated commands = %+v, want %+v", updated, replacement)
	}
}

func TestFakeCatalogAndDiscoveryErrors(t *testing.T) {
	ctx := context.Background()
	fake := harnesstest.NewFake()
	fake.CatalogErr = harness.ErrUnsupported
	if _, err := fake.Catalog(ctx, harness.CatalogScope{}); !errors.Is(err, harness.ErrUnsupported) {
		t.Fatalf("Catalog err = %v, want ErrUnsupported", err)
	}

	fake = harnesstest.NewFake()
	fake.CommandErr = errors.New("discovery failed")
	if _, err := fake.DiscoverCommands(ctx, harness.CommandScope{}); err == nil || err.Error() != "discovery failed" {
		t.Fatalf("DiscoverCommands err = %v", err)
	}

	fake = harnesstest.NewFake()
	fake.ListErr = errors.New("list failed")
	if _, err := fake.ListNativeSessions(ctx, harness.NativeSessionQuery{}); err == nil || err.Error() != "list failed" {
		t.Fatalf("ListNativeSessions err = %v", err)
	}

	fake = harnesstest.NewFake()
	fake.ExportErr = errors.New("export failed")
	if _, err := fake.ExportSession(ctx, harness.SessionRef{Harness: fake.ID(), ID: "native-1"}); err == nil || err.Error() != "export failed" {
		t.Fatalf("ExportSession err = %v", err)
	}
}

func TestRegistryResolutionAndLifecycle(t *testing.T) {
	first := harnesstest.NewFake()
	second := harnesstest.NewFake()
	second.HarnessID = "other"
	second.AliasList = []string{"o"}
	reg := harnesstest.NewRegistry(first, second)

	for _, id := range []string{"fake", "fake-alias", "fk"} {
		got, err := reg.Resolve(id)
		if err != nil || got != first {
			t.Fatalf("Resolve(%q) = %v, %v", id, got, err)
		}
	}
	if got, err := reg.Resolve("o"); err != nil || got != second {
		t.Fatalf("Resolve(alias other) = %v, %v", got, err)
	}
	if _, err := reg.Resolve("missing"); !errors.Is(err, harness.ErrUnknownHarness) {
		t.Fatalf("Resolve(missing) err = %v", err)
	}
	all := reg.All()
	if len(all) != 2 {
		t.Fatalf("All() len = %d", len(all))
	}
	all[0] = nil
	if again := reg.All(); again[0] != first {
		t.Fatal("All() must return a defensive copy")
	}

	got := make(chan harness.InteractionRequest, 2)
	unsubscribe := reg.SubscribeInteractions(func(req harness.InteractionRequest) { got <- req })
	first.PublishInteraction(harness.InteractionRequest{Ref: harness.InteractionRef{Harness: first.ID(), ID: "i-1"}, Kind: harness.InteractionApproval, Approval: &harness.ApprovalRequest{ToolID: "tool"}})
	select {
	case req := <-got:
		if req.Ref.ID != "i-1" {
			t.Fatalf("unexpected interaction %+v", req)
		}
	default:
		t.Fatal("registry did not receive out-of-band interaction")
	}
	unsubscribe()
	unsubscribe()
	first.PublishInteraction(harness.InteractionRequest{Ref: harness.InteractionRef{Harness: first.ID(), ID: "i-2"}, Kind: harness.InteractionApproval, Approval: &harness.ApprovalRequest{ToolID: "tool"}})
	select {
	case req := <-got:
		t.Fatalf("received interaction after unsubscribe: %+v", req)
	default:
	}
	if err := reg.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
