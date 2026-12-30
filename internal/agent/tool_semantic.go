package agent

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// SemanticTool holds the normalized semantic metadata for one tool invocation.
type SemanticTool struct {
	Action  ToolAction
	Kind    string // UI icon kind: "file", "edit", "delete", "search", "find", "command", "web", "subagent", "plan", "mcp", "status"
	Target  string // Clean subject (file path, pattern · scope, unwrapped command, URL, role, etc.)
	Summary string // Optional human-readable intent (e.g. Bash description / run_command toolSummary)
	Label   string // Clean English fallback label for logs and legacy consumers
}

// KindForAction returns the canonical UI icon kind for a ToolAction.
func KindForAction(action ToolAction, fallback string) string {
	switch action {
	case ToolActionRead:
		return "file"
	case ToolActionEdit, ToolActionWrite:
		return "edit"
	case ToolActionDelete:
		return "delete"
	case ToolActionSearch:
		return "search"
	case ToolActionFind:
		return "find"
	case ToolActionCommand:
		return "command"
	case ToolActionWebSearch, ToolActionWebFetch:
		return "web"
	case ToolActionSubagent:
		return "subagent"
	case ToolActionPlan:
		return "plan"
	case ToolActionMCP:
		return "mcp"
	case ToolActionAsk:
		return "status"
	default:
		if fallback != "" {
			return fallback
		}
		return "file"
	}
}

var shellWrapperRe = regexp.MustCompile(`^(?:(?:/[^\s'"]*/)?(?:sh|bash|zsh))(?:\s+-[a-zA-Z]+)*\s+-(?:[a-zA-Z]*c)\s+`)

// UnwrapShellCommand strips outer `/bin/zsh -lc "..."` / `bash -c '...'` wrappers
// commonly emitted by Codex CLI so command rows display the actual command directly.
func UnwrapShellCommand(cmd string) string {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return ""
	}
	loc := shellWrapperRe.FindStringIndex(trimmed)
	if loc == nil {
		return trimmed
	}
	rest := strings.TrimSpace(trimmed[loc[1]:])
	if len(rest) < 2 {
		return trimmed
	}
	quote := rest[0]
	if quote != '"' && quote != '\'' {
		return trimmed
	}
	if quote == '\'' {
		if rest[len(rest)-1] != '\'' {
			return trimmed
		}
		// Ensure there is no unescaped closing single quote before the final byte.
		inner := rest[1 : len(rest)-1]
		if strings.ContainsRune(inner, '\'') {
			return trimmed
		}
		return strings.TrimSpace(inner)
	}
	// Double-quoted script: scan escapes so trailing args after the quote do not unwrap.
	var b strings.Builder
	b.Grow(len(rest))
	for i := 1; i < len(rest); i++ {
		ch := rest[i]
		if ch == '\\' && i+1 < len(rest) {
			next := rest[i+1]
			if next == '"' || next == '\\' || next == '$' || next == '`' {
				b.WriteByte(next)
				i++
				continue
			}
		}
		if ch == '"' {
			if i == len(rest)-1 {
				return strings.TrimSpace(b.String())
			}
			return trimmed
		}
		b.WriteByte(ch)
	}
	return trimmed
}

// SemanticizeToolCall normalizes any provider's raw tool name, ACP title/kind,
// JSON arguments, and file locations into a structured SemanticTool.
func SemanticizeToolCall(name, rawTitle, rawKind string, rawInput json.RawMessage, locations ...string) SemanticTool {
	name = strings.TrimSpace(name)
	rawTitle = strings.TrimSpace(rawTitle)
	rawKind = strings.TrimSpace(rawKind)

	var m map[string]any
	if isMeaningfulRawJSON(rawInput) {
		_ = json.Unmarshal(rawInput, &m)
	}

	// If an ACP server provided only a descriptive title with spaces (e.g. "Edit main.go"
	// or a full shell command) without a raw tool name, parse semantic intent from it.
	if name == "" && rawTitle != "" && strings.ContainsAny(rawTitle, " \t") {
		parsed := ParseSemanticTool(classifyACPToolKind("", rawKind), rawTitle, "")
		if parsed.Action == ToolActionCommand {
			if cmd := commandToolCommand(rawInput); cmd != "" {
				parsed.Target = truncateLine(UnwrapShellCommand(cmd), 80)
			}
			parsed.Summary = extractToolSummary(m)
		}
		if parsed.Action != ToolActionTool {
			parsed.Kind = KindForAction(parsed.Action, parsed.Kind)
			parsed.Label = buildSemanticFallbackLabel(parsed.Action, parsed.Target, parsed.Summary, rawTitle)
			return parsed
		}
		if strings.EqualFold(rawKind, "execute") {
			cmd := UnwrapShellCommand(firstNonEmpty(commandToolCommand(rawInput), rawTitle))
			sum := extractToolSummary(m)
			st := SemanticTool{
				Action:  ToolActionCommand,
				Kind:    "command",
				Target:  truncateLine(cmd, 80),
				Summary: sum,
			}
			st.Label = buildSemanticFallbackLabel(st.Action, st.Target, st.Summary, rawTitle)
			return st
		}
	}

	toolName := firstNonEmpty(name, rawTitle, "tool")
	action := classifyToolAction(toolName, rawKind)
	kind := KindForAction(action, classifyACPToolKind(toolName, rawKind))
	summary := extractToolSummary(m)
	var target string

	firstLoc := ""
	for _, loc := range locations {
		if strings.TrimSpace(loc) != "" {
			firstLoc = strings.TrimSpace(loc)
			break
		}
	}

	switch action {
	case ToolActionRead:
		p := firstMapString(m, "file_path", "filePath", "Path", "path", "AbsolutePath", "TargetFile", "file")
		if p == "" {
			p = firstLoc
		}
		target = formatPathWithLines(p, m)

	case ToolActionEdit, ToolActionWrite, ToolActionDelete:
		p := firstMapString(m, "file_path", "filePath", "notebook_path", "Path", "path", "AbsolutePath", "TargetFile", "file")
		if p == "" {
			p = firstLoc
		}
		target = strings.TrimSpace(p)

	case ToolActionSearch:
		pat := firstMapString(m, "pattern", "Query", "query", "regex", "text")
		scope := firstMapString(m, "path", "Path", "SearchPath", "filePath", "file_path", "include", "glob")
		if scope == "" {
			scope = firstLoc
		}
		target = joinTargetWithScope(pat, scope)

	case ToolActionFind:
		pat := firstMapString(m, "pattern", "Pattern", "glob", "name", "include")
		scope := firstMapString(m, "path", "Path", "SearchDirectory", "DirectoryPath", "directory", "dir")
		if scope == "" {
			scope = firstLoc
		}
		if pat != "" {
			target = joinTargetWithScope(pat, scope)
		} else {
			target = strings.TrimSpace(scope)
		}

	case ToolActionCommand:
		cmd := commandToolCommand(rawInput)
		if cmd == "" && rawTitle != "" && !isBareCommandWord(rawTitle) {
			cmd = rawTitle
		}
		target = truncateLine(UnwrapShellCommand(cmd), 80)

	case ToolActionWebSearch:
		target = truncateLine(firstMapString(m, "query", "Query", "q", "search_term", "keywords"), 80)

	case ToolActionWebFetch:
		rawURL := firstMapString(m, "url", "URL", "Url", "uri")
		target = cleanDisplayURL(rawURL)

	case ToolActionSubagent:
		target = truncateLine(firstMapString(m, "Role", "goal", "description", "subagent_type", "TypeName", "Description", "prompt"), 64)
		if target == "" {
			if tasks, ok := m["tasks"].([]any); ok && len(tasks) > 0 {
				target = fmt.Sprintf("%d tasks", len(tasks))
			}
		}

	case ToolActionPlan:
		target = extractPlanTarget(m, rawInput)

	case ToolActionMCP:
		target = formatMCPTarget(toolName, m)

	case ToolActionAsk:
		target = truncateLine(extractAskTarget(m), 64)

	default:
		arg := firstMapString(m, "command", "CommandLine", "cmd", "file_path", "filePath", "path", "Path", "AbsolutePath", "TargetFile", "pattern", "glob", "include", "Query", "query", "url")
		if arg == "" {
			arg = firstLoc
		}
		if arg != "" {
			target = truncateLine(toolName+" "+arg, 72)
		} else if rawTitle != "" && rawTitle != toolName {
			target = truncateLine(toolName+" "+rawTitle, 72)
		} else {
			target = toolName
		}
	}

	if target == "" && rawTitle != "" && !isRedundantRawTitle(rawTitle, toolName) {
		target = truncateLine(rawTitle, 72)
	}
	if strings.EqualFold(strings.TrimSpace(summary), strings.TrimSpace(target)) {
		summary = ""
	}

	st := SemanticTool{
		Action:  action,
		Kind:    kind,
		Target:  target,
		Summary: summary,
	}
	st.Label = buildSemanticFallbackLabel(action, target, summary, toolName)
	return st
}

// ParseSemanticTool infers structured semantic fields from legacy/persisted
// ToolCallItem labels or synthetic events that did not populate ToolAction.
func ParseSemanticTool(kind, label, command string) SemanticTool {
	lbl := strings.TrimSpace(label)
	cmd := strings.TrimSpace(command)
	kind = strings.ToLower(strings.TrimSpace(kind))

	// Explicit command input always takes precedence.
	if cmd != "" {
		clean := truncateLine(UnwrapShellCommand(cmd), 80)
		return SemanticTool{
			Action: ToolActionCommand,
			Kind:   "command",
			Target: clean,
			Label:  buildSemanticFallbackLabel(ToolActionCommand, clean, "", lbl),
		}
	}

	if lbl == "" {
		if kind == "command" {
			return SemanticTool{Action: ToolActionCommand, Kind: "command"}
		}
		return SemanticTool{Action: ToolActionTool, Kind: KindForAction(ToolActionTool, kind)}
	}

	// Exact bare tokens or phrases.
	low := strings.ToLower(lbl)
	switch low {
	case "shell", "bash", "run_command", "command_execution", "execute":
		return SemanticTool{Action: ToolActionCommand, Kind: "command"}
	case "applying patch", "edited files", "edit", "edit_file":
		return SemanticTool{Action: ToolActionEdit, Kind: "edit"}
	case "update_steps", "todowrite", "todo_write", "todo_list", "updated plan":
		return SemanticTool{Action: ToolActionPlan, Kind: "plan"}
	case "ask_question", "askuserquestion":
		return SemanticTool{Action: ToolActionAsk, Kind: "status"}
	}

	// Prefix patterns (ordered most-specific first).
	if rest, ok := trimPrefixFold(lbl, "subagent · "); ok {
		return SemanticTool{Action: ToolActionSubagent, Kind: "subagent", Target: strings.TrimSpace(rest), Label: lbl}
	}
	if rest, ok := trimPrefixFold(lbl, "mcp "); ok {
		return SemanticTool{Action: ToolActionMCP, Kind: "mcp", Target: normalizeMCPTarget(rest), Label: lbl}
	}
	if strings.HasPrefix(low, "mcp__") {
		head, rest, _ := strings.Cut(lbl, " ")
		target := formatMCPName(head)
		if strings.TrimSpace(rest) != "" {
			target += " · " + truncateLine(rest, 44)
		}
		return SemanticTool{Action: ToolActionMCP, Kind: "mcp", Target: target, Label: lbl}
	}
	if rest, ok := trimPrefixFold(lbl, "searched for "); ok {
		return SemanticTool{Action: ToolActionSearch, Kind: "search", Target: strings.TrimSpace(rest), Label: lbl}
	}

	// Leading tool name or verb + space + target.
	head, rest, hasRest := strings.Cut(lbl, " ")
	headLow := strings.ToLower(strings.TrimSpace(head))
	rest = strings.TrimSpace(rest)

	if hasRest && rest != "" {
		switch headLow {
		case "read", "read_file", "view_file", "open_file", "get_file":
			return SemanticTool{Action: ToolActionRead, Kind: "file", Target: rest, Label: lbl}
		case "edit", "edited", "edit_file", "multiedit", "multi_edit", "notebookedit", "replace_file_content", "multi_replace_file_content", "apply_patch", "patch":
			return SemanticTool{Action: ToolActionEdit, Kind: "edit", Target: rest, Label: lbl}
		case "write", "wrote", "write_file", "write_to_file", "create", "created", "create_file":
			return SemanticTool{Action: ToolActionWrite, Kind: "edit", Target: rest, Label: lbl}
		case "delete", "deleted", "delete_file", "remove_file", "move_file":
			return SemanticTool{Action: ToolActionDelete, Kind: "delete", Target: rest, Label: lbl}
		case "grep", "grep_search", "ripgrep", "rg", "search_code", "code_search", "search_files", "search", "searched":
			if kind == "web" {
				return SemanticTool{Action: ToolActionWebSearch, Kind: "web", Target: rest, Label: lbl}
			}
			return SemanticTool{Action: ToolActionSearch, Kind: "search", Target: rest, Label: lbl}
		case "glob", "find_by_name", "find_files", "list_dir", "list_directory", "ls", "list":
			return SemanticTool{Action: ToolActionFind, Kind: "find", Target: rest, Label: lbl}
		case "run", "running", "ran", "run_command", "bash", "shell", "exec", "execute", "command_execution":
			clean := truncateLine(UnwrapShellCommand(rest), 80)
			return SemanticTool{Action: ToolActionCommand, Kind: "command", Target: clean, Label: lbl}
		case "search_web", "web_search", "websearch":
			return SemanticTool{Action: ToolActionWebSearch, Kind: "web", Target: rest, Label: lbl}
		case "web_fetch", "webfetch", "read_url_content", "fetch", "fetch_url":
			return SemanticTool{Action: ToolActionWebFetch, Kind: "web", Target: cleanDisplayURL(rest), Label: lbl}
		case "invoke_subagent", "agent", "task", "subagent":
			return SemanticTool{Action: ToolActionSubagent, Kind: "subagent", Target: rest, Label: lbl}
		case "update_steps", "todowrite", "taskcreate", "taskupdate":
			if isRedundantRawTitle(rest, head) {
				rest = ""
			}
			return SemanticTool{Action: ToolActionPlan, Kind: "plan", Target: rest, Label: lbl}
		}
	}

	// If kind explicitly says command (e.g. OpenCode execute tool whose title is the command itself).
	if kind == "command" {
		clean := truncateLine(UnwrapShellCommand(lbl), 80)
		return SemanticTool{Action: ToolActionCommand, Kind: "command", Target: clean, Label: lbl}
	}

	// Preserve unrecognized custom labels verbatim without corrupting them.
	return SemanticTool{
		Action: ToolActionTool,
		Kind:   KindForAction(ToolActionTool, kind),
		Target: lbl,
		Label:  lbl,
	}
}

// RecoverTruncatedPath restores a legacy 54-char truncated file path (ending
// in "…" or "...") by matching its prefix against untruncated paths present in
// tool output or input details (e.g. "Made 1 replacement in /abs/path/file.go").
func RecoverTruncatedPath(target, detail string) string {
	trimmed := strings.TrimSpace(target)
	var prefix string
	switch {
	case strings.HasSuffix(trimmed, "…"):
		prefix = strings.TrimSuffix(trimmed, "…")
	case strings.HasSuffix(trimmed, "..."):
		prefix = strings.TrimSuffix(trimmed, "...")
	default:
		return target
	}
	if len(prefix) < 4 || strings.TrimSpace(detail) == "" {
		return target
	}
	idx := strings.Index(detail, prefix)
	if idx < 0 && runtime.GOOS == "windows" {
		// Older labels may join paths with a different separator from the CLI detail.
		idx = strings.Index(filepath.ToSlash(detail), filepath.ToSlash(prefix))
	}
	if idx < 0 {
		return target
	}
	rest := detail[idx:]
	end := len(rest)
	for i := len(prefix); i < len(rest); i++ {
		switch rest[i] {
		case ' ', '\t', '\n', '\r', '"', '\'', '`', ',', ';', ')', ']', '}':
			end = i
			i = len(rest)
		}
	}
	cand := strings.TrimRight(rest[:end], ".:")
	if len(cand) > len(prefix) && !strings.HasSuffix(cand, "…") && !strings.HasSuffix(cand, "...") {
		return cand
	}
	return target
}

func isRedundantRawTitle(rawTitle, toolName string) bool {
	t := strings.TrimSpace(rawTitle)
	if t == "" {
		return true
	}
	if strings.EqualFold(t, toolName) || isBareActionWord(t) {
		return true
	}
	for _, p := range []string{"run ", "running ", "call ", "calling ", "execute ", "executing "} {
		if rest, ok := trimPrefixFold(t, p); ok {
			rest = strings.TrimSpace(rest)
			if strings.EqualFold(rest, toolName) || isBareActionWord(rest) {
				return true
			}
		}
	}
	return false
}

// RelativizeToolTarget strips the active worktree directory prefix (or home
// directory prefix) from file paths inside target, preserving line ranges and
// `"pattern · scope"` separators.
func RelativizeToolTarget(target, worktreePath, homeDir string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	if left, right, ok := strings.Cut(target, " · "); ok {
		relRight := relativizeSinglePath(right, worktreePath, homeDir)
		if relRight != right {
			return left + " · " + relRight
		}
		return target
	}
	return relativizeSinglePath(target, worktreePath, homeDir)
}

func relativizeSinglePath(p, worktreePath, homeDir string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	basePath, lineSuffix := splitLineSuffix(p)
	normPath := filepath.ToSlash(filepath.Clean(basePath))

	if wt := strings.TrimSpace(worktreePath); wt != "" {
		normWT := strings.TrimSuffix(filepath.ToSlash(filepath.Clean(wt)), "/")
		if normWT != "" && normWT != "." && normWT != "/" {
			if normPath == normWT {
				return "." + lineSuffix
			}
			if strings.HasPrefix(normPath, normWT+"/") {
				return strings.TrimPrefix(normPath, normWT+"/") + lineSuffix
			}
		}
	}
	if home := strings.TrimSpace(homeDir); home != "" {
		normHome := strings.TrimSuffix(filepath.ToSlash(filepath.Clean(home)), "/")
		if normHome != "" && normHome != "/" && strings.HasPrefix(normPath, normHome+"/") {
			return "~/" + strings.TrimPrefix(normPath, normHome+"/") + lineSuffix
		}
	}
	return p
}

var lineRangeSuffixRe = regexp.MustCompile(`:\d+(?:-\d+|\+)?$`)

func splitLineSuffix(p string) (string, string) {
	if loc := lineRangeSuffixRe.FindStringIndex(p); loc != nil && loc[0] > 1 {
		return p[:loc[0]], p[loc[0]:]
	}
	return p, ""
}

func classifyToolAction(name, rawKind string) ToolAction {
	n := strings.ToLower(strings.TrimSpace(name))
	k := strings.ToLower(strings.TrimSpace(rawKind))

	if strings.HasPrefix(n, "mcp__") || strings.HasPrefix(n, "mcp_") || n == "mcp_tool_call" {
		return ToolActionMCP
	}
	switch n {
	case "read", "read_file", "view_file", "view_file_outline", "view_code_item", "open_file", "get_file", "file_read", "read_notebook":
		return ToolActionRead
	case "write", "write_file", "write_to_file", "create_file", "new_file", "save_file":
		return ToolActionWrite
	case "edit", "edit_file", "multiedit", "multi_edit", "notebookedit", "notebook_edit",
		"replace_file_content", "multi_replace_file_content", "apply_patch", "patch",
		"file_change", "update_file", "str_replace", "str_replace_editor":
		return ToolActionEdit
	case "delete", "delete_file", "remove_file", "rm_file", "move_file", "rename_file":
		return ToolActionDelete
	case "grep", "grep_search", "ripgrep", "rg", "search_code", "code_search", "search_files", "search_in_files", "find_in_files":
		return ToolActionSearch
	case "glob", "find_by_name", "find_files", "find", "ls", "list", "list_dir", "list_directory", "list_files", "tree":
		return ToolActionFind
	case "bash", "shell", "run_command", "execute", "exec", "command", "command_execution", "terminal", "run_shell", "run_terminal_command":
		return ToolActionCommand
	case "web_search", "websearch", "search_web", "google_search", "internet_search":
		return ToolActionWebSearch
	case "web_fetch", "webfetch", "fetch", "fetch_url", "read_url_content", "read_url", "open_url", "browse_url":
		return ToolActionWebFetch
	case "agent", "task", "invoke_subagent", "subagent", "collab_tool_call", "spawn_agent", "delegate",
		"delegate_task", "define_subagent", "manage_subagents", "send_message", "run_workflow":
		return ToolActionSubagent
	case "update_steps", "todowrite", "todo_write", "todo_list", "taskcreate", "taskupdate", "task_create", "task_update", "tasklist", "taskget":
		return ToolActionPlan
	case "ask_question", "askuserquestion", "ask_user", "question":
		return ToolActionAsk
	}

	// Substring heuristics for vendor variants.
	switch {
	case strings.Contains(n, "subagent") || strings.Contains(n, "delegate_task"):
		return ToolActionSubagent
	case strings.Contains(n, "web_search") || strings.Contains(n, "websearch") || strings.Contains(n, "search_web"):
		return ToolActionWebSearch
	case strings.Contains(n, "webfetch") || strings.Contains(n, "web_fetch") || strings.Contains(n, "read_url") || strings.Contains(n, "browser"):
		return ToolActionWebFetch
	case strings.Contains(n, "command") || strings.Contains(n, "bash") || strings.Contains(n, "shell") || strings.Contains(n, "exec") || strings.Contains(n, "terminal"):
		return ToolActionCommand
	case strings.Contains(n, "delete") || strings.Contains(n, "remove_file"):
		return ToolActionDelete
	case strings.Contains(n, "write") || strings.Contains(n, "create"):
		return ToolActionWrite
	case strings.Contains(n, "edit") || strings.Contains(n, "patch") || strings.Contains(n, "replace"):
		return ToolActionEdit
	case strings.Contains(n, "grep") || strings.Contains(n, "search"):
		return ToolActionSearch
	case strings.Contains(n, "glob") || strings.Contains(n, "find") || strings.Contains(n, "list_dir"):
		return ToolActionFind
	case strings.Contains(n, "read") || strings.Contains(n, "view_file"):
		return ToolActionRead
	}

	// Fall back to ACP standard kind when the tool name itself is generic.
	switch k {
	case "execute":
		return ToolActionCommand
	case "edit":
		return ToolActionEdit
	case "delete", "move":
		return ToolActionDelete
	case "read":
		return ToolActionRead
	case "search":
		return ToolActionSearch
	case "fetch":
		return ToolActionWebFetch
	}
	return ToolActionTool
}

func firstMapString(m map[string]any, keys ...string) string {
	if len(m) == 0 {
		return ""
	}
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func firstMapInt(m map[string]any, keys ...string) (int, bool) {
	if len(m) == 0 {
		return 0, false
	}
	for _, k := range keys {
		if v, ok := m[k]; ok {
			switch n := v.(type) {
			case float64:
				return int(n), true
			case int:
				return n, true
			case string:
				if parsed, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
					return parsed, true
				}
			}
		}
	}
	return 0, false
}

func formatPathWithLines(p string, m map[string]any) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	start, hasStart := firstMapInt(m, "StartLine", "start_line", "offset", "line")
	end, hasEnd := firstMapInt(m, "EndLine", "end_line")
	if !hasEnd {
		if limit, hasLimit := firstMapInt(m, "limit"); hasLimit && limit > 0 {
			if hasStart && start > 0 {
				end = start + limit - 1
				hasEnd = true
			}
		}
	}
	if hasStart && start > 0 {
		if hasEnd && end >= start {
			return fmt.Sprintf("%s:%d-%d", p, start, end)
		}
		return fmt.Sprintf("%s:%d+", p, start)
	}
	return p
}

func joinTargetWithScope(primary, scope string) string {
	primary = truncateLine(strings.TrimSpace(primary), 60)
	scope = strings.TrimSpace(scope)
	if primary == "" {
		return scope
	}
	if scope != "" && scope != primary {
		return primary + " · " + scope
	}
	return primary
}

func extractToolSummary(m map[string]any) string {
	return truncateLine(firstMapString(m, "toolSummary", "description", "summary"), 72)
}

func cleanDisplayURL(raw string) string {
	u := strings.TrimSpace(raw)
	u = strings.TrimPrefix(u, "https://")
	u = strings.TrimPrefix(u, "http://")
	u = strings.TrimSuffix(u, "/")
	return truncateLine(u, 72)
}

func formatMCPTarget(name string, m map[string]any) string {
	base := formatMCPName(name)
	if base == "" {
		server := firstMapString(m, "server")
		tool := firstMapString(m, "tool")
		base = normalizeMCPTarget(strings.Trim(server+"/"+tool, "/"))
	}
	return truncateLine(base, 72)
}

func formatMCPName(name string) string {
	if rest, ok := trimPrefixFold(name, "mcp__"); ok {
		if server, tool, found := strings.Cut(rest, "__"); found && server != "" && tool != "" {
			return server + " / " + tool
		}
		return rest
	}
	return normalizeMCPTarget(name)
}

func normalizeMCPTarget(s string) string {
	s = strings.TrimSpace(s)
	if server, tool, ok := strings.Cut(s, "/"); ok {
		return strings.TrimSpace(server) + " / " + strings.TrimSpace(tool)
	}
	return s
}

func extractPlanTarget(m map[string]any, rawInput json.RawMessage) string {
	if subj := firstMapString(m, "subject"); subj != "" {
		return truncateLine(subj, 64)
	}
	if steps := parseUpdateStepsPlan(rawInput); len(steps) > 0 {
		for _, st := range steps {
			if st.Status == "in_progress" {
				return truncateLine(st.Title, 64)
			}
		}
	}
	if len(rawInput) > 0 {
		var payload struct {
			Todos []struct {
				Content string `json:"content"`
				Subject string `json:"subject"`
				Status  string `json:"status"`
			} `json:"todos"`
		}
		if json.Unmarshal(rawInput, &payload) == nil {
			for _, td := range payload.Todos {
				if normalizePlanStatus(td.Status) == "in_progress" {
					if title := strings.TrimSpace(firstNonEmpty(td.Content, td.Subject)); title != "" {
						return truncateLine(title, 64)
					}
				}
			}
		}
	}
	return ""
}

func extractAskTarget(m map[string]any) string {
	if q := firstMapString(m, "question"); q != "" {
		return q
	}
	if qs, ok := m["questions"].([]any); ok && len(qs) > 0 {
		if first, ok := qs[0].(map[string]any); ok {
			if q, ok := first["question"].(string); ok {
				return strings.TrimSpace(q)
			}
		}
	}
	return ""
}

func isBareCommandWord(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "shell", "bash", "sh", "zsh", "run_command", "execute", "exec", "command", "terminal":
		return true
	default:
		return false
	}
}

// IsGenericToolLabel reports whether a display label names only an action.
func IsGenericToolLabel(label, kind string) bool {
	if isRedundantRawTitle(label, kind) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "web search", "web fetch", "fetch", "create", "search", "update plan", "ask user", "applying patch", "edited files":
		return true
	}
	return false
}

func isBareActionWord(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "read", "read_file", "edit", "edit_file", "write", "write_file", "delete", "delete_file",
		"grep", "grep_search", "glob", "find", "ls", "list", "list_dir",
		"shell", "bash", "run_command", "execute", "command",
		"web_search", "search_web", "web_fetch", "webfetch",
		"agent", "task", "subagent", "invoke_subagent",
		"update_steps", "todowrite", "todo_write", "ask_question", "tool":
		return true
	default:
		return false
	}
}

func trimPrefixFold(s, prefix string) (string, bool) {
	if len(s) < len(prefix) {
		return "", false
	}
	if strings.EqualFold(s[:len(prefix)], prefix) {
		return s[len(prefix):], true
	}
	return "", false
}

func buildSemanticFallbackLabel(action ToolAction, target, summary, fallbackName string) string {
	if action == ToolActionCommand {
		if target != "" {
			return target
		}
		if summary != "" {
			return summary
		}
		return "Command"
	}
	verb := ""
	switch action {
	case ToolActionRead:
		verb = "Read"
	case ToolActionEdit:
		verb = "Edit"
	case ToolActionWrite:
		verb = "Create"
	case ToolActionDelete:
		verb = "Delete"
	case ToolActionSearch:
		verb = "Search"
	case ToolActionFind:
		verb = "Find"
	case ToolActionWebSearch:
		verb = "Web search"
	case ToolActionWebFetch:
		verb = "Fetch"
	case ToolActionSubagent:
		verb = "Subagent"
	case ToolActionPlan:
		verb = "Update plan"
	case ToolActionMCP:
		verb = "MCP"
	case ToolActionAsk:
		verb = "Ask user"
	default:
		if target != "" {
			return target
		}
		return fallbackName
	}
	if target != "" {
		return verb + " " + target
	}
	return verb
}

// commandToolCommand returns the displayable command for command/execute tools.
// Explicit CommandLine/command/cmd keys always take precedence. When absent,
// OpenCode Code Mode's `code` JS snippet is inspected so `execute` tool calls
// surface the invoked shell command(s) or a concise single-line snippet summary
// instead of generic "Command". Non-command tools must keep using toolCommand
// directly so an unrelated "code" argument is never treated as a shell command.
func commandToolCommand(raw json.RawMessage) string {
	if cmd := toolCommand(raw); cmd != "" {
		return cmd
	}
	var input map[string]any
	if json.Unmarshal(raw, &input) != nil {
		return ""
	}
	code, ok := input["code"].(string)
	if !ok || strings.TrimSpace(code) == "" {
		return ""
	}
	return extractCodeModeCommand(code)
}

func extractCodeModeCommand(code string) string {
	if cmds := extractCodeModeShellCommands(code); len(cmds) > 0 {
		return strings.Join(cmds, " && ")
	}
	collapsed := strings.Join(strings.Fields(code), " ")
	if collapsed == "" {
		return ""
	}
	// Cap fallback JS snippet summaries so large Code Mode scripts remain
	// readable in single-line worklogs while ToolDetail keeps the full code block.
	return truncateLine(collapsed, 160)
}

func extractCodeModeShellCommands(src string) []string {
	var cmds []string
	var prevByte byte
	for i := 0; i < len(src); {
		if next := skipJSTrivia(src, i); next != i {
			i = next
			continue
		}
		ch := src[i]
		if ch == '"' || ch == '\'' || ch == '`' {
			_, end, _ := parseJSStringLiteral(src, i)
			prevByte = ch
			i = end
			continue
		}
		if isJSIdentStart(ch) {
			ident, next := readJSIdent(src, i)
			if ident == "tools" && prevByte != '.' {
				if cmd, after, ok := matchCodeModeShellCall(src, next); ok {
					if cmd != "" {
						cmds = append(cmds, cmd)
					}
					prevByte = ')'
					i = after
					continue
				}
			}
			prevByte = src[next-1]
			i = next
			continue
		}
		prevByte = ch
		i++
	}
	return cmds
}

func matchCodeModeShellCall(src string, pos int) (cmd string, after int, ok bool) {
	i := skipJSTrivia(src, pos)
	if i >= len(src) || src[i] != '.' {
		return "", pos, false
	}
	i = skipJSTrivia(src, i+1)
	if i >= len(src) || !isJSIdentStart(src[i]) {
		return "", pos, false
	}
	method, i := readJSIdent(src, i)
	if !isCodeModeShellMethod(method) {
		return "", pos, false
	}
	i = skipJSTrivia(src, i)
	if i >= len(src) || src[i] != '(' {
		return "", pos, false
	}
	i = skipJSTrivia(src, i+1)
	if i >= len(src) {
		return "", pos, false
	}
	switch src[i] {
	case '{':
		extracted, next := extractCommandFromJSObject(src, i)
		return extracted, next, true
	case '"', '\'', '`':
		val, end, litOK := parseJSStringLiteral(src, i)
		// Require a terminating ')' or ',' so dynamic string concatenations
		// like tools.shell("git show " + sha) fall back to the full snippet.
		afterLit := skipJSTrivia(src, end)
		if litOK && afterLit < len(src) && (src[afterLit] == ')' || src[afterLit] == ',') {
			return normalizeExtractedCommand(val), end, true
		}
		return "", end, true
	default:
		return "", i, false
	}
}

func extractCommandFromJSObject(src string, openBrace int) (cmd string, nextPos int) {
	i := openBrace + 1
	for i < len(src) {
		i = skipJSTrivia(src, i)
		if i >= len(src) {
			return cmd, i
		}
		if src[i] == '}' {
			return cmd, i + 1
		}
		if src[i] == ',' {
			i++
			continue
		}
		var key string
		var keyOK bool
		switch {
		case src[i] == '"' || src[i] == '\'':
			var end int
			key, end, keyOK = parseJSStringLiteral(src, i)
			i = end
		case isJSIdentStart(src[i]):
			key, i = readJSIdent(src, i)
			keyOK = true
		default:
			i = skipJSValue(src, i)
			continue
		}
		i = skipJSTrivia(src, i)
		if i >= len(src) || src[i] != ':' {
			// Handle shorthand object properties (e.g. `{ cwd, command: "ls" }`)
			// without consuming the surrounding object terminator.
			if i < len(src) && src[i] != ',' && src[i] != '}' {
				i = skipJSValue(src, i)
			}
			continue
		}
		i = skipJSTrivia(src, i+1)
		if cmd == "" && keyOK && isCodeModeCommandKey(key) && i < len(src) && (src[i] == '"' || src[i] == '\'' || src[i] == '`') {
			val, end, litOK := parseJSStringLiteral(src, i)
			afterLit := skipJSTrivia(src, end)
			if litOK && afterLit < len(src) && (src[afterLit] == ',' || src[afterLit] == '}') {
				cmd = normalizeExtractedCommand(val)
				i = end
				continue
			}
		}
		i = skipJSValue(src, i)
	}
	return cmd, i
}

// parseJSStringLiteral parses a JS single-quoted, double-quoted, or backtick
// string literal starting at src[start]. Template literals containing unescaped
// `${...}` interpolations still advance past the closing backtick but return
// ok=false so callers fall back to showing the surrounding code context.
func parseJSStringLiteral(src string, start int) (val string, end int, ok bool) {
	quote := src[start]
	var b strings.Builder
	interpolated := false
	for i := start + 1; i < len(src); i++ {
		ch := src[i]
		if ch == '\\' && i+1 < len(src) {
			i++
			switch src[i] {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case '\\', '"', '\'', '`', '$':
				b.WriteByte(src[i])
			case '\n':
			case '\r':
				if i+1 < len(src) && src[i+1] == '\n' {
					i++
				}
			default:
				b.WriteByte('\\')
				b.WriteByte(src[i])
			}
			continue
		}
		if quote == '`' && ch == '$' && i+1 < len(src) && src[i+1] == '{' {
			interpolated = true
			i = skipJSBalanced(src, i+1, '{', '}')
			continue
		}
		if ch == quote {
			return b.String(), i + 1, !interpolated
		}
		b.WriteByte(ch)
	}
	return "", len(src), false
}

func skipJSTrivia(src string, i int) int {
	for i < len(src) {
		switch src[i] {
		case ' ', '\t', '\n', '\r':
			i++
		case '/':
			if i+1 < len(src) && src[i+1] == '/' {
				i += 2
				for i < len(src) && src[i] != '\n' {
					i++
				}
				continue
			}
			if i+1 < len(src) && src[i+1] == '*' {
				i += 2
				for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
					i++
				}
				if i+1 < len(src) {
					i += 2
				} else {
					i = len(src)
				}
				continue
			}
			return i
		default:
			return i
		}
	}
	return i
}

func skipJSValue(src string, i int) int {
	depth := 0
	for i < len(src) {
		if next := skipJSTrivia(src, i); next != i {
			i = next
			continue
		}
		switch src[i] {
		case '"', '\'', '`':
			_, end, _ := parseJSStringLiteral(src, i)
			i = end
			continue
		case '{', '[', '(':
			depth++
		case '}', ']', ')':
			if depth == 0 && src[i] == '}' {
				return i
			}
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				return i
			}
		}
		i++
	}
	return i
}

func skipJSBalanced(src string, openPos int, openCh, closeCh byte) int {
	depth := 0
	for i := openPos; i < len(src); {
		if i > openPos {
			if next := skipJSTrivia(src, i); next != i {
				i = next
				continue
			}
		}
		switch src[i] {
		case '"', '\'', '`':
			_, end, _ := parseJSStringLiteral(src, i)
			i = end
			continue
		case openCh:
			depth++
		case closeCh:
			depth--
			if depth == 0 {
				return i
			}
		}
		i++
	}
	return len(src) - 1
}

func isJSIdentStart(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_' || ch == '$'
}

func isJSIdentPart(ch byte) bool {
	return isJSIdentStart(ch) || (ch >= '0' && ch <= '9')
}

func readJSIdent(src string, start int) (string, int) {
	i := start
	for i < len(src) && isJSIdentPart(src[i]) {
		i++
	}
	return src[start:i], i
}

func isCodeModeShellMethod(name string) bool {
	switch strings.ToLower(name) {
	case "shell", "bash", "exec", "run_command", "terminal":
		return true
	default:
		return false
	}
}

func isCodeModeCommandKey(key string) bool {
	switch key {
	case "command", "cmd", "CommandLine":
		return true
	default:
		return false
	}
}

// normalizeExtractedCommand keeps single-line shell commands verbatim (trimmed)
// and collapses multi-line template commands into a single line so ToolCommand
// stays aligned with truncateLine(ToolTarget) and bot worklog deduplication.
func normalizeExtractedCommand(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || !strings.ContainsAny(s, "\r\n") {
		return s
	}
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	parts := make([]string, 0, len(lines))
	for _, line := range lines {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	return strings.Join(parts, "; ")
}
