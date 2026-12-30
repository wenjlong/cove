package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cove/internal/harness"
	"cove/internal/harness/harnesstest"

	sqlite3 "github.com/ncruces/go-sqlite3"
)

func newGeneralACPConformanceFixture(t *testing.T, provider Provider) (harnesstest.Fixture, *scriptedHarnessDriver, *acpGeneralAdapter, *HarnessRegistry) {
	t.Helper()
	workspace := t.TempDir()
	cfgRoot := t.TempDir()
	var adapter *acpGeneralAdapter
	var legacy []harnesstest.LegacyOption

	switch provider {
	case ProviderAntigravity:
		brainRoot := filepath.Join(cfgRoot, "brain")
		seedSyntheticAntigravitySession(t, brainRoot, workspace, "native-1", "Synthetic native session")
		prev := agyBrainRootsOverride
		agyBrainRootsOverride = []string{brainRoot}
		t.Cleanup(func() { agyBrainRootsOverride = prev })
		legacy = []harnesstest.LegacyOption{
			{Field: harnesstest.OptionPermissionMode, LegacyID: "bypass", CanonicalID: "bypass"},
			{Field: harnesstest.OptionPermissionMode, LegacyID: "read-only", CanonicalID: "plan"},
			{Field: harnesstest.OptionModel, LegacyID: "gemini-4-neon", CanonicalID: "gemini-4-neon-high"},
			{Field: harnesstest.OptionEffort, LegacyID: "extra-high", CanonicalID: "xhigh"},
		}
	case ProviderOpenCode:
		dbPath := filepath.Join(cfgRoot, "opencode.db")
		t.Setenv("OPENCODE_DB", dbPath)
		t.Setenv("XDG_DATA_HOME", cfgRoot)
		seedSyntheticOpenCodeDB(t, dbPath, workspace, "native-1", "Synthetic native session")
		legacy = []harnesstest.LegacyOption{
			{Field: harnesstest.OptionPermissionMode, LegacyID: "bypass", CanonicalID: "allow-all"},
			{Field: harnesstest.OptionPermissionMode, LegacyID: "read-only", CanonicalID: "plan"},
			{Field: harnesstest.OptionEffort, LegacyID: "extra-high", CanonicalID: "xhigh"},
		}
	case ProviderHermes:
		t.Setenv("HERMES_HOME", cfgRoot)
		seedSyntheticHermesDB(t, filepath.Join(cfgRoot, "state.db"), workspace, "native-1", "Synthetic native session")
		legacy = []harnesstest.LegacyOption{
			{Field: harnesstest.OptionPermissionMode, LegacyID: "read-only", CanonicalID: "default"},
			{Field: harnesstest.OptionPermissionMode, LegacyID: "accept-edits", CanonicalID: "accept_edits"},
			{Field: harnesstest.OptionEffort, LegacyID: "extra-high", CanonicalID: "xhigh"},
			{Field: harnesstest.OptionServiceTier, LegacyID: "standard", CanonicalID: "normal"},
		}
	case ProviderGrok:
		t.Setenv("XAI_API_KEY", "")
		legacy = []harnesstest.LegacyOption{
			{Field: harnesstest.OptionPermissionMode, LegacyID: "read-only", CanonicalID: "ask"},
			{Field: harnesstest.OptionPermissionMode, LegacyID: "default", CanonicalID: "ask"},
		}
	}

	driver := newScriptedHarnessDriver()
	rt := &adapterRuntime{
		resolveCLI: func(bin string) (string, error) { return "/synthetic/bin/" + bin, nil },
	}
	switch provider {
	case ProviderAntigravity:
		adapter = newAntigravityHarnessAdapter(antigravityAdapterOptions{runtime: rt, synthetic: driver})
	case ProviderOpenCode:
		adapter = newOpenCodeHarnessAdapter(opencodeAdapterOptions{runtime: rt, synthetic: driver})
	case ProviderHermes:
		adapter = newHermesHarnessAdapter(hermesAdapterOptions{runtime: rt, synthetic: driver})
	case ProviderGrok:
		adapter = newGrokHarnessAdapter(grokAdapterOptions{runtime: rt, synthetic: driver})
	}
	registry := NewHarnessRegistry(RegistryOptions{
		Adapters:        []harness.Adapter{adapter},
		DisableWSLProbe: true,
	})
	t.Cleanup(func() { _ = registry.Close(t.Context()) })

	fixture := harnesstest.Fixture{
		Adapter:       adapter,
		Registry:      registry,
		Driver:        driver,
		WorkspaceDir:  workspace,
		Prompt:        "Synthetic conformance prompt",
		ThreadID:      "conformance-thread",
		TaskID:        "conformance-task",
		LegacyOptions: legacy,
	}
	return fixture, driver, adapter, registry
}

func TestGeneralACPAdaptersConformance(t *testing.T) {
	for _, provider := range []Provider{ProviderAntigravity, ProviderOpenCode, ProviderHermes, ProviderGrok} {
		t.Run(string(provider), func(t *testing.T) {
			fixture, driver, _, _ := newGeneralACPConformanceFixture(t, provider)
			harnesstest.RunConformance(t, fixture)
			if driver.publishError != nil {
				t.Fatalf("synthetic publish error: %v", driver.publishError)
			}
		})
	}
}

func seedSyntheticAntigravitySession(t *testing.T, brainRoot, workspace, sessionID, title string) {
	t.Helper()
	logDir := filepath.Join(brainRoot, sessionID, ".system_generated", "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatalf("mkdir antigravity logs: %v", err)
	}
	lines := []string{
		`{"type":"USER_INPUT","source":"USER_EXPLICIT","content":"Hello synthetic"}`,
		`{"type":"PLANNER_RESPONSE","content":"Done synthetic","thinking":"Synthetic reasoning","input_tokens":10,"output_tokens":5}`,
	}
	if err := os.WriteFile(filepath.Join(logDir, "transcript.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("write antigravity transcript: %v", err)
	}
	dbPath := filepath.Join(filepath.Dir(brainRoot), "conversation_summaries.db")
	db, err := sqlite3.Open(dbPath)
	if err != nil {
		t.Fatalf("open antigravity summaries db: %v", err)
	}
	defer db.Close()
	stmt := fmt.Sprintf(`
		CREATE TABLE conversation_summaries(
			conversation_id TEXT, parent_conversation_id TEXT, nesting_depth INTEGER,
			title TEXT, summary TEXT, workspace_uris TEXT, last_modified_time TEXT
		);
		INSERT INTO conversation_summaries VALUES (%s, NULL, 0, %s, NULL, %s, '2026-01-02T03:04:05Z');
	`, sqlQuote(sessionID), sqlQuote(title), sqlQuote(`["`+strings.ReplaceAll(workspace, `\`, `\\`)+`"]`))
	if err := db.Exec(stmt); err != nil {
		t.Fatalf("seed antigravity summaries db: %v", err)
	}
}

func seedSyntheticOpenCodeDB(t *testing.T, path, workspace, sessionID, title string) {
	t.Helper()
	db, err := sqlite3.Open(path)
	if err != nil {
		t.Fatalf("open opencode db: %v", err)
	}
	defer db.Close()
	userPart := `{"type":"text","text":"Hello synthetic"}`
	assistantPart := `{"type":"text","text":"Done synthetic"}`
	usageData := `{"role":"assistant","tokens":{"input":10,"output":5}}`
	stmt := fmt.Sprintf(`
		CREATE TABLE session(id TEXT,title TEXT,directory TEXT,time_updated INTEGER,parent_id TEXT,time_archived INTEGER);
		CREATE TABLE message(id TEXT,session_id TEXT,time_created INTEGER,data TEXT);
		CREATE TABLE part(id TEXT,message_id TEXT,session_id TEXT,time_created INTEGER,data TEXT);
		INSERT INTO session VALUES (%s,%s,%s,1767323045000,NULL,NULL);
		INSERT INTO message VALUES ('u',%s,1,'{"role":"user"}'),('a',%s,2,%s);
		INSERT INTO part VALUES ('p1','u',%s,1,%s),('p2','a',%s,2,%s);
	`, sqlQuote(sessionID), sqlQuote(title), sqlQuote(workspace),
		sqlQuote(sessionID), sqlQuote(sessionID), sqlQuote(usageData),
		sqlQuote(sessionID), sqlQuote(userPart),
		sqlQuote(sessionID), sqlQuote(assistantPart))
	if err := db.Exec(stmt); err != nil {
		t.Fatalf("seed opencode db: %v", err)
	}
}

func seedSyntheticHermesDB(t *testing.T, path, workspace, sessionID, title string) {
	t.Helper()
	db, err := sqlite3.Open(path)
	if err != nil {
		t.Fatalf("open hermes db: %v", err)
	}
	defer db.Close()
	stmt := fmt.Sprintf(`
		CREATE TABLE sessions(
			id TEXT, title TEXT, cwd TEXT, started_at REAL, parent_session_id TEXT,
			source TEXT, hidden INTEGER, archived INTEGER, created_source TEXT
		);
		CREATE TABLE messages(
			id INTEGER, session_id TEXT, role TEXT, content TEXT, timestamp REAL,
			active INTEGER, reasoning TEXT, tool_calls TEXT, tool_call_id TEXT
		);
		INSERT INTO sessions VALUES (%s,%s,%s,1700000000,NULL,'local',0,0,'tui');
		INSERT INTO messages VALUES
			(1,%s,'user','Hello synthetic',1,1,NULL,NULL,NULL),
			(2,%s,'assistant','Done synthetic',2,1,'Synthetic reasoning',NULL,NULL);
	`, sqlQuote(sessionID), sqlQuote(title), sqlQuote(workspace), sqlQuote(sessionID), sqlQuote(sessionID))
	if err := db.Exec(stmt); err != nil {
		t.Fatalf("seed hermes db: %v", err)
	}
}

func sqlQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}
