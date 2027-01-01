package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"cove/internal/harness"
	"cove/internal/harness/harnesstest"
)

// scriptedHarnessDriver is the synthetic backend shared by adapter conformance
// fixtures. It implements harnesstest.Driver and the adapter's SyntheticTurn
// test seam without spawning a process or touching the network.
type scriptedHarnessDriver struct {
	mu           sync.Mutex
	scripts      []harnesstest.TurnScript
	lastTurn     harness.TurnRequest
	hasLastTurn  bool
	released     []string
	nextSession  int
	publish      func(harness.InteractionRequest, func(harness.InteractionResponse) bool) error
	publishError error
}

func newScriptedHarnessDriver() *scriptedHarnessDriver {
	return &scriptedHarnessDriver{}
}

func (d *scriptedHarnessDriver) AttachSyntheticRuntime(_ harness.ID, publish func(harness.InteractionRequest, func(harness.InteractionResponse) bool) error) {
	d.mu.Lock()
	d.publish = publish
	d.mu.Unlock()
}

func (d *scriptedHarnessDriver) RecordSyntheticRelease(threadID string) {
	d.mu.Lock()
	d.released = append(d.released, threadID)
	d.mu.Unlock()
}

func (d *scriptedHarnessDriver) QueueTurn(script harnesstest.TurnScript) {
	d.mu.Lock()
	d.scripts = append(d.scripts, script)
	d.mu.Unlock()
}

func (d *scriptedHarnessDriver) PublishInteraction(req harness.InteractionRequest) {
	d.mu.Lock()
	publish := d.publish
	d.mu.Unlock()
	if publish == nil {
		d.mu.Lock()
		d.publishError = fmt.Errorf("synthetic runtime not attached")
		d.mu.Unlock()
		return
	}
	if err := publish(req, func(harness.InteractionResponse) bool { return true }); err != nil {
		d.mu.Lock()
		d.publishError = err
		d.mu.Unlock()
	}
}

func (d *scriptedHarnessDriver) ReleasedThreads() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.released...)
}

func (d *scriptedHarnessDriver) LastTurnRequest() (harness.TurnRequest, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.hasLastTurn {
		return harness.TurnRequest{}, false
	}
	return cloneHarnessTurnRequest(d.lastTurn), true
}

func (d *scriptedHarnessDriver) BeginSyntheticTurn(ctx context.Context, adapterID harness.ID, req harness.TurnRequest, host SyntheticTurnHost) (harness.Run, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	d.mu.Lock()
	d.lastTurn = cloneHarnessTurnRequest(req)
	d.hasLastTurn = true
	script := harnesstest.TurnScript{}
	haveScript := len(d.scripts) > 0
	if haveScript {
		script = d.scripts[0]
		d.scripts = d.scripts[1:]
	}
	if !haveScript {
		d.nextSession++
		ref := harness.SessionRef{Harness: adapterID, ID: fmt.Sprintf("synthetic-session-%d", d.nextSession)}
		script = harnesstest.TurnScript{
			Events:     []harness.Event{harness.SessionBound{Session: ref}},
			Completion: harness.Completion{Outcome: harness.OutcomeCompleted},
		}
	}
	d.mu.Unlock()

	completion := script.Completion
	if completion.Outcome == "" {
		completion.Outcome = harness.OutcomeCompleted
	}
	run := &scriptedSyntheticRun{
		adapterID:  adapterID,
		host:       host,
		script:     script,
		completion: completion,
		tasks:      map[string]bool{},
	}
	for _, event := range script.Events {
		if tasks, ok := event.(harness.BackgroundTasksChanged); ok {
			run.mu.Lock()
			for _, task := range tasks.Tasks {
				if task.ID != "" {
					run.tasks[task.ID] = true
				}
			}
			run.mu.Unlock()
		}
		if requested, ok := event.(harness.InteractionRequested); ok {
			afterResolved := (func())(nil)
			if script.CompleteOnResolve {
				afterResolved = func() { run.complete(completion) }
			}
			if err := host.RegisterInteraction(requested.Request, func(harness.InteractionResponse) bool { return true }, afterResolved); err != nil {
				return nil, err
			}
		}
		host.Emit(event)
	}
	if !script.Hold {
		run.complete(completion)
	}
	return run, nil
}

type scriptedSyntheticRun struct {
	adapterID  harness.ID
	host       SyntheticTurnHost
	script     harnesstest.TurnScript
	completion harness.Completion
	mu         sync.Mutex
	ended      bool
	tasks      map[string]bool
}

func (r *scriptedSyntheticRun) complete(completion harness.Completion) {
	r.mu.Lock()
	if r.ended {
		r.mu.Unlock()
		return
	}
	r.ended = true
	r.mu.Unlock()
	r.host.Complete(completion)
}

func (r *scriptedSyntheticRun) Cancel() {
	r.complete(harness.Completion{Outcome: harness.OutcomeCancelled})
}

func (r *scriptedSyntheticRun) Steer(string, []harness.Attachment) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ended {
		return false
	}
	return r.script.SteerResult
}

func (r *scriptedSyntheticRun) StopTask(taskID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ended || taskID == "" || !r.tasks[taskID] {
		return false
	}
	return r.script.StopTaskResult
}

func (r *scriptedSyntheticRun) Done() <-chan harness.Completion { return r.host.Done() }

// seedSyntheticClaudeSession writes a Claude JSONL transcript under a temporary
// CLAUDE_CONFIG_DIR so native-session listing/export and strict resume tests
// never read the user's real home directory.
func seedSyntheticClaudeSession(t *testing.T, cfgDir, workspace, sessionID, title string) string {
	t.Helper()
	projDir := filepath.Join(cfgDir, "projects", "-synthetic")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	lines := []string{
		`{"type":"user","isSidechain":false,"cwd":` + mustJSON(t, workspace) + `,"sessionId":` + mustJSON(t, sessionID) +
			`,"customTitle":` + mustJSON(t, title) + `,"message":{"role":"user","content":"Hello synthetic"}}`,
		`{"type":"assistant","isSidechain":false,"sessionId":` + mustJSON(t, sessionID) +
			`,"message":{"id":"msg-1","role":"assistant","usage":{"input_tokens":10,"output_tokens":5},"content":[` +
			`{"type":"thinking","thinking":"Synthetic reasoning"},` +
			`{"type":"tool_use","id":"tool-1","name":"Bash","input":{"command":"echo synthetic"}},` +
			`{"type":"text","text":"Done synthetic"}]}}`,
		`{"type":"user","isSidechain":false,"sessionId":` + mustJSON(t, sessionID) +
			`,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool-1","content":"synthetic output","is_error":false}]}}`,
	}
	path := filepath.Join(projDir, sessionID+".jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("write synthetic session: %v", err)
	}
	return path
}

func newClaudeHarnessFixture(t *testing.T) (harnesstest.Fixture, *scriptedHarnessDriver, *claudeAdapter, *HarnessRegistry) {
	t.Helper()
	cfgDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	workspace := t.TempDir()
	seedSyntheticClaudeSession(t, cfgDir, workspace, "native-1", "Synthetic native session")

	driver := newScriptedHarnessDriver()
	rt := &adapterRuntime{
		resolveCLI: func(string) (string, error) { return "/synthetic/bin/claude", nil },
	}
	adapter := newClaudeHarnessAdapter(claudeAdapterOptions{
		runtime:   rt,
		synthetic: driver,
	})
	registry := NewHarnessRegistry(RegistryOptions{
		Adapters:        []harness.Adapter{adapter},
		DisableWSLProbe: true,
	})
	t.Cleanup(func() { _ = registry.Close(context.Background()) })

	fixture := harnesstest.Fixture{
		Adapter:      adapter,
		Registry:     registry,
		Driver:       driver,
		WorkspaceDir: workspace,
		Prompt:       "Synthetic conformance prompt",
		ThreadID:     "conformance-thread",
		TaskID:       "conformance-task",
		LegacyOptions: []harnesstest.LegacyOption{
			{Field: harnesstest.OptionPermissionMode, LegacyID: "read-only", CanonicalID: "plan"},
			{Field: harnesstest.OptionPermissionMode, LegacyID: "accept-edits", CanonicalID: "acceptEdits"},
			{Field: harnesstest.OptionPermissionMode, LegacyID: "bypass", CanonicalID: "bypassPermissions"},
			{Field: harnesstest.OptionModel, LegacyID: "claude-opus", CanonicalID: "opus"},
			{Field: harnesstest.OptionEffort, LegacyID: "extra-high", CanonicalID: "xhigh"},
			{Field: harnesstest.OptionServiceTier, LegacyID: "standard", CanonicalID: "default"},
			{Field: harnesstest.OptionContextWindow, LegacyID: "200K", CanonicalID: "200k"},
		},
	}
	return fixture, driver, adapter, registry
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestClaudeAdapterConformance(t *testing.T) {
	fixture, driver, _, _ := newClaudeHarnessFixture(t)
	harnesstest.RunConformance(t, fixture)
	if driver.publishError != nil {
		t.Fatalf("synthetic publish error: %v", driver.publishError)
	}
}

func TestProductionAdaptersImplementOptionNormalizer(t *testing.T) {
	registry := NewHarnessRegistry(RegistryOptions{DisableWSLProbe: true})
	defer func() { _ = registry.Close(context.Background()) }()
	adapters := registry.All()
	if len(adapters) == 0 {
		t.Fatal("production registry has no adapters")
	}
	for _, adapter := range adapters {
		if _, ok := adapter.(harness.OptionNormalizer); !ok {
			t.Errorf("adapter %q does not implement harness.OptionNormalizer", adapter.ID())
		}
	}
}
