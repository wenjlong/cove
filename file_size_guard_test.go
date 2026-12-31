package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const (
	maxGoFileLines      = 800
	maxSplitTargetBytes = 30720
)

var skippedFileSizeGuardDirs = map[string]bool{
	".git":       true,
	".worktree":  true,
	".worktrees": true,
	"vendor":     true,
}

// fileLineAllowlist is a strict one-way ratchet of LF-normalized logical line
// counts for pre-existing Go files exceeding maxGoFileLines (800). Counts may
// only decrease: tighten entries whenever files shrink, and remove entries
// once a file drops to <= 800 lines or is deleted/renamed. Never add new files
// or raise existing ceilings.
var fileLineAllowlist = map[string]int{
	"internal/agent/acp.go":                                   2262,
	"internal/agent/acp_cli_harness.go":                       1234,
	"internal/agent/acp_cli_harness_quirks_test.go":           1161,
	"internal/agent/acp_general_harness.go":                   1483,
	"internal/agent/acp_pool.go":                              1197,
	"internal/agent/acp_safety_test.go":                       910,
	"internal/agent/acp_specialized_harness.go":               1352,
	"internal/agent/acp_specialized_harness_targeted_test.go": 1223,
	"internal/agent/agent_test.go":                            1042,
	"internal/agent/agenttest/runner_bridge.go":               1006,
	"internal/agent/antigravity_acp_test.go":                  1745,
	"internal/agent/capabilities_test.go":                     944,
	"internal/agent/claude_harness.go":                        986,
	"internal/agent/claude_harness_test.go":                   1291,
	"internal/agent/codex.go":                                 835,
	"internal/agent/codex_appserver.go":                       1649,
	"internal/agent/codex_harness.go":                         1030,
	"internal/agent/codex_harness_test.go":                    1622,
	"internal/agent/models.go":                                1456,
	"internal/agent/quota_test.go":                            1080,
	"internal/agent/quota_zcode.go":                           934,
	"internal/agent/session_history.go":                       1388,
	"internal/agent/tool_semantic.go":                         1138,
	"internal/agent/types.go":                                 890,
	"internal/agent/update.go":                                1054,
	"internal/agent/zcode.go":                                 1804,
	"internal/agent/zcode_harness_test.go":                    934,
	"internal/agent/zcode_test.go":                            2128,
	"internal/bots/bots_test.go":                              2760,
	"internal/bots/cli.go":                                    1487,
	"internal/bots/connectors.go":                             1483,
	"internal/bots/control_cli_test.go":                       1149,
	"internal/bots/control_server.go":                         823,
	"internal/bots/observability_test.go":                     901,
	"internal/bots/turn.go":                                   1015,
	"internal/bots/turn_test.go":                              1293,
	"internal/bots/types.go":                                  2438,
	"internal/core/capture_ops.go":                            1007,
	"internal/core/core_test.go":                              1820,
	"internal/core/remote_ops.go":                             891,
	"internal/diagram/math.go":                                925,
	"internal/git/git.go":                                     1633,
	"internal/git/git_test.go":                                1382,
	"internal/harness/harnesstest/conformance.go":             1253,
	"internal/harness/harnesstest/fake.go":                    1024,
	"internal/remote/bots_api.go":                             1412,
	"internal/remote/bots_api_test.go":                        1666,
	"internal/remote/bots_attachments.go":                     1076,
	"internal/remote/server.go":                               884,
	"internal/ui/agent_update.go":                             1066,
	"internal/ui/app_test.go":                                 5847,
	"internal/ui/bots_host_contract_test.go":                  938,
	"internal/ui/bots_host_local.go":                          1100,
	"internal/ui/bots_host_remote.go":                         928,
	"internal/ui/bots_inspector.go":                           1168,
	"internal/ui/bots_modals.go":                              4246,
	"internal/ui/bots_runner.go":                              864,
	"internal/ui/bots_test.go":                                4489,
	"internal/ui/chat.go":                                     4614,
	"internal/ui/contextmenu.go":                              1410,
	"internal/ui/diagrams.go":                                 864,
	"internal/ui/goal_test.go":                                967,
	"internal/ui/images.go":                                   1862,
	"internal/ui/images_test.go":                              1211,
	"internal/ui/markdown_links.go":                           1107,
	"internal/ui/markdown_links_test.go":                      961,
	"internal/ui/modelpicker.go":                              2147,
	"internal/ui/modelpicker_test.go":                         948,
	"internal/ui/questions.go":                                1148,
	"internal/ui/remote_bots_test.go":                         1243,
	"internal/ui/remote_bridge.go":                            866,
	"internal/ui/remote_bridge_test.go":                       1593,
	"internal/ui/remote_view.go":                              1032,
	"internal/ui/remote_workspace.go":                         1181,
	"internal/ui/runtime.go":                                  1932,
	"internal/ui/settings.go":                                 2228,
	"internal/ui/sidebar.go":                                  1584,
	"internal/ui/sidecars.go":                                 1081,
	"internal/ui/signals.go":                                  927,
	"internal/ui/stream_fixture_test.go":                      885,
	"internal/ui/stream_test.go":                              2347,
	"internal/ui/tabs.go":                                     1060,
	"internal/ui/update.go":                                   801,
	"internal/ui/workspace.go":                                967,
	"internal/ui/workspace_backend_contract_test.go":          2054,
	"internal/ui/workspace_contract_test.go":                  1777,
	"internal/ui/workspace_demo.go":                           2682,
	"internal/ui/workspace_modes_test.go":                     1026,
	"scripts/install_serve_test.go":                           838,
}

// splitTargetByteFiles maps each targeted monolith from spec #77 to its split
// output Go files (repo-relative, forward-slash paths). Every listed file must
// exist and stay strictly under maxSplitTargetBytes (30,720 LF-normalized
// bytes). Each ticket (#79-#82) populates only its own entry when that split
// lands so parallel branches avoid merge conflicts.
var splitTargetByteFiles = map[string][]string{
	// Ticket #79: internal/bots/runtime.go split outputs.
	"internal/bots/runtime.go": {
		"internal/bots/runtime.go",
		"internal/bots/runtime_automations.go",
		"internal/bots/runtime_bot.go",
		"internal/bots/runtime_connectors.go",
		"internal/bots/runtime_groups.go",
		"internal/bots/runtime_inbound.go",
		"internal/bots/runtime_mcp.go",
		"internal/bots/runtime_memory.go",
		"internal/bots/runtime_messages.go",
	},

	// Ticket #80: internal/core/engine.go split outputs.
	"internal/core/engine.go": {
		"internal/core/engine.go",
		"internal/core/engine_approvals.go",
		"internal/core/engine_completion.go",
		"internal/core/engine_events.go",
		"internal/core/engine_git.go",
		"internal/core/engine_persistence.go",
		"internal/core/engine_repos.go",
		"internal/core/engine_threads.go",
		"internal/core/engine_turns.go",
	},

	// Ticket #81: internal/ui/app.go split outputs.
	"internal/ui/app.go": {
		"internal/ui/app.go",
		"internal/ui/app_actions.go",
		"internal/ui/app_cleanup.go",
		"internal/ui/app_messages.go",
		"internal/ui/app_persistence.go",
		"internal/ui/app_thread_create.go",
		"internal/ui/app_view.go",
		"internal/ui/app_worktree_modals.go",
	},

	// Ticket #82: internal/ui/bots.go split outputs.
	"internal/ui/bots.go": {
		"internal/ui/bots.go",
		"internal/ui/bots_actions.go",
		"internal/ui/bots_cards.go",
		"internal/ui/bots_mention.go",
		"internal/ui/bots_message.go",
		"internal/ui/bots_nav.go",
		"internal/ui/bots_page.go",
		"internal/ui/bots_stage.go",
		"internal/ui/bots_transcript.go",
		"internal/ui/bots_worker_group.go",
	},
}

func TestFileSizeGuard(t *testing.T) {
	root, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working directory: %v", err)
	}
	violations, err := scanFileSizeViolations(root, fileLineAllowlist, splitTargetByteFiles)
	if err != nil {
		t.Fatalf("scan file size violations: %v", err)
	}
	for _, v := range violations {
		t.Error(v)
	}
}

func TestFileSizeGuardRules(t *testing.T) {
	writeFile := func(t *testing.T, root, rel, content string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	makeLines := func(n int, sep string) string {
		var b strings.Builder
		for i := range n {
			if i == 0 {
				b.WriteString("package p")
			} else {
				b.WriteString("// line")
			}
			b.WriteString(sep)
		}
		return b.String()
	}

	t.Run("skips nested git worktree worktrees and vendor directories", func(t *testing.T) {
		root := t.TempDir()
		over := makeLines(801, "\n")
		writeFile(t, root, ".git/hooks/big.go", over)
		writeFile(t, root, ".worktree/nested/big.go", over)
		writeFile(t, root, ".worktrees/nested/big.go", over)
		writeFile(t, root, "vendor/dep/big.go", over)
		writeFile(t, root, "pkg/ok.go", makeLines(800, "\n"))

		violations, err := scanFileSizeViolations(root, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(violations) != 0 {
			t.Fatalf("expected no violations, got: %v", violations)
		}
	})

	t.Run("enforces 800-line limit with CRLF CR and LF normalization", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, "pkg/lf_800.go", makeLines(800, "\n"))
		writeFile(t, root, "pkg/crlf_800.go", makeLines(800, "\r\n"))
		writeFile(t, root, "pkg/cr_800.go", makeLines(800, "\r"))
		writeFile(t, root, "pkg/no_trailing_800.go", strings.TrimSuffix(makeLines(800, "\n"), "\n"))
		writeFile(t, root, "pkg/empty.go", "")
		writeFile(t, root, "pkg/crlf_801.go", makeLines(801, "\r\n"))
		writeFile(t, root, "pkg/cr_801.go", makeLines(801, "\r"))
		writeFile(t, root, "pkg/lf_801_test.go", strings.TrimSuffix(makeLines(801, "\n"), "\n"))

		violations, err := scanFileSizeViolations(root, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(violations, "\n")
		for _, want := range []string{
			"pkg/cr_801.go: unlisted file exceeds line limit (actual=801 limit=800)",
			"pkg/crlf_801.go: unlisted file exceeds line limit (actual=801 limit=800)",
			"pkg/lf_801_test.go: unlisted file exceeds line limit (actual=801 limit=800)",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("missing expected violation %q in:\n%s", want, joined)
			}
		}
		if len(violations) != 3 {
			t.Fatalf("expected 3 violations, got %d:\n%s", len(violations), joined)
		}
	})

	t.Run("enforces strict one-way line-count ratchet allowlist", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, root, "pkg/over.go", makeLines(851, "\n"))
		writeFile(t, root, "pkg/under.go", makeLines(849, "\n"))
		writeFile(t, root, "pkg/at_global_limit.go", makeLines(800, "\n"))
		writeFile(t, root, "pkg/below_global_limit.go", makeLines(120, "\n"))
		writeFile(t, root, "pkg/bogus_ceiling.go", makeLines(800, "\n"))
		writeFile(t, root, "pkg/exact.go", makeLines(850, "\n"))
		writeFile(t, root, "pkg/unlisted_over.go", makeLines(802, "\n"))

		allow := map[string]int{
			"pkg/over.go":               850,
			"pkg/under.go":              850,
			"pkg/at_global_limit.go":    820,
			"pkg/below_global_limit.go": 900,
			"pkg/bogus_ceiling.go":      800,
			"pkg/missing.go":            900,
			"pkg/exact.go":              850,
		}
		violations, err := scanFileSizeViolations(root, allow, nil)
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(violations, "\n")
		for _, want := range []string{
			"pkg/over.go: line count exceeds allowlist ceiling (actual=851 allowed=850)",
			"pkg/under.go: line count dropped below allowlist ceiling; tighten fileLineAllowlist (actual=849 allowed=850)",
			"pkg/at_global_limit.go: allowlisted file is within global limit; remove it from fileLineAllowlist (actual=800 allowed=820 limit=800)",
			"pkg/below_global_limit.go: allowlisted file is within global limit; remove it from fileLineAllowlist (actual=120 allowed=900 limit=800)",
			"pkg/bogus_ceiling.go: allowlisted file is within global limit; remove it from fileLineAllowlist (actual=800 allowed=800 limit=800)",
			"pkg/missing.go: allowlisted file no longer exists; remove it from fileLineAllowlist (allowed=900)",
			"pkg/unlisted_over.go: unlisted file exceeds line limit (actual=802 limit=800)",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("missing expected diagnostic %q in:\n%s", want, joined)
			}
		}
		if strings.Contains(joined, "pkg/exact.go") {
			t.Errorf("exact allowlisted file should not fail:\n%s", joined)
		}
		if len(violations) != 7 {
			t.Fatalf("expected 7 violations, got %d:\n%s", len(violations), joined)
		}
	})

	t.Run("enforces strict 30KB LF-normalized byte limit on split target files", func(t *testing.T) {
		root := t.TempDir()
		makeSized := func(n int) string {
			prefix := "package p\n//"
			if n < len(prefix) {
				t.Fatalf("size %d too small", n)
			}
			return prefix + strings.Repeat("a", n-len(prefix))
		}
		// 300 lines * (101 chars + "\r\n") = 30,900 raw bytes (>= 30,720),
		// 300 lines * (101 chars + "\n")   = 30,600 LF bytes  (<  30,720).
		crlfLine := "//" + strings.Repeat("b", 99) + "\r\n"
		crlfContent := strings.Repeat(crlfLine, 300)
		if len(crlfContent) < maxSplitTargetBytes {
			t.Fatalf("expected raw CRLF size >= %d, got %d", maxSplitTargetBytes, len(crlfContent))
		}
		if got := len(strings.ReplaceAll(crlfContent, "\r\n", "\n")); got >= maxSplitTargetBytes {
			t.Fatalf("expected LF size < %d, got %d", maxSplitTargetBytes, got)
		}

		writeFile(t, root, "pkg/under.go", makeSized(maxSplitTargetBytes-1))
		writeFile(t, root, "pkg/exact.go", makeSized(maxSplitTargetBytes))
		writeFile(t, root, "pkg/over.go", makeSized(maxSplitTargetBytes+1))
		writeFile(t, root, "pkg/crlf_ok.go", crlfContent)
		writeFile(t, root, "pkg/unsplit.go", makeSized(maxSplitTargetBytes+500))

		targets := map[string][]string{
			"pkg/target.go": {
				"pkg/under.go",
				"pkg/exact.go",
				"pkg/over.go",
				"pkg/missing.go",
				"pkg/crlf_ok.go",
			},
			"pkg/unsplit.go": {},
		}
		violations, err := scanFileSizeViolations(root, nil, targets)
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(violations, "\n")
		for _, want := range []string{
			`pkg/exact.go: split target "pkg/target.go" exceeds byte limit (actual=30720 limit=<30720)`,
			`pkg/over.go: split target "pkg/target.go" exceeds byte limit (actual=30721 limit=<30720)`,
			`pkg/missing.go: split target "pkg/target.go" lists missing Go file`,
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("missing expected diagnostic %q in:\n%s", want, joined)
			}
		}
		for _, clean := range []string{"pkg/under.go", "pkg/crlf_ok.go", "pkg/unsplit.go"} {
			if strings.Contains(joined, clean) {
				t.Errorf("unexpected diagnostic for %q in:\n%s", clean, joined)
			}
		}
		if len(violations) != 3 {
			t.Fatalf("expected 3 violations, got %d:\n%s", len(violations), joined)
		}
	})
}

func scanFileSizeViolations(root string, lineAllowlist map[string]int, splitTargets map[string][]string) ([]string, error) {
	fileLines := map[string]int{}
	fileBytes := map[string]int{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path != root && skippedFileSizeGuardDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		relPath, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(relPath)
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read %s: %w", rel, err)
		}
		norm := normalizeLF(data)
		fileLines[rel] = countLogicalLinesLF(norm)
		fileBytes[rel] = len(norm)
		return nil
	})
	if err != nil {
		return nil, err
	}

	seen := map[string]bool{}
	var files []string
	for rel := range fileLines {
		seen[rel] = true
		files = append(files, rel)
	}
	for rel := range lineAllowlist {
		if !seen[rel] {
			files = append(files, rel)
		}
	}
	sort.Strings(files)

	var violations []string
	for _, rel := range files {
		actual, exists := fileLines[rel]
		allowed, listed := lineAllowlist[rel]
		switch {
		case !listed && actual > maxGoFileLines:
			violations = append(violations, fmt.Sprintf("%s: unlisted file exceeds line limit (actual=%d limit=%d)", rel, actual, maxGoFileLines))
		case listed && !exists:
			violations = append(violations, fmt.Sprintf("%s: allowlisted file no longer exists; remove it from fileLineAllowlist (allowed=%d)", rel, allowed))
		case listed && actual <= maxGoFileLines:
			violations = append(violations, fmt.Sprintf("%s: allowlisted file is within global limit; remove it from fileLineAllowlist (actual=%d allowed=%d limit=%d)", rel, actual, allowed, maxGoFileLines))
		case listed && actual > allowed:
			violations = append(violations, fmt.Sprintf("%s: line count exceeds allowlist ceiling (actual=%d allowed=%d)", rel, actual, allowed))
		case listed && actual < allowed:
			violations = append(violations, fmt.Sprintf("%s: line count dropped below allowlist ceiling; tighten fileLineAllowlist (actual=%d allowed=%d)", rel, actual, allowed))
		}
	}

	var targetNames []string
	for target := range splitTargets {
		targetNames = append(targetNames, target)
	}
	sort.Strings(targetNames)
	for _, target := range targetNames {
		targetFiles := append([]string(nil), splitTargets[target]...)
		sort.Strings(targetFiles)
		for _, rel := range targetFiles {
			actual, exists := fileBytes[rel]
			switch {
			case !exists:
				violations = append(violations, fmt.Sprintf("%s: split target %q lists missing Go file", rel, target))
			case actual >= maxSplitTargetBytes:
				violations = append(violations, fmt.Sprintf("%s: split target %q exceeds byte limit (actual=%d limit=<%d)", rel, target, actual, maxSplitTargetBytes))
			}
		}
	}
	return violations, nil
}

// normalizeLF converts CRLF (\r\n) and lone CR (\r) line endings to LF (\n)
// so line and byte counts match across Windows, macOS, and Linux.
func normalizeLF(content []byte) []byte {
	norm := bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n"))
	return bytes.ReplaceAll(norm, []byte("\r"), []byte("\n"))
}

// countLogicalLinesLF returns the number of logical lines in LF-normalized
// content: an empty file has 0 lines, and a trailing newline does not add an
// extra phantom line (matching wc -l while still counting a final line without
// a trailing newline).
func countLogicalLinesLF(norm []byte) int {
	if len(norm) == 0 {
		return 0
	}
	lines := bytes.Count(norm, []byte("\n"))
	if norm[len(norm)-1] != '\n' {
		lines++
	}
	return lines
}
