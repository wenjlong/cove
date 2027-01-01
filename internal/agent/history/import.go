package history

import (
	"bufio"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	sqlite3 "github.com/ncruces/go-sqlite3"
)

// LocalSession keeps the exact file discovered during listing. Re-discovering
// by ID for each selection would walk the entire store once per conversation.
type LocalSession struct {
	ID, Title, Dir string
	Updated        time.Time
	provider       string
	path           string
	named          bool
	deps           Deps
}

// LoadedSession pairs a discovered local session with its parsed transcript.
type LoadedSession struct {
	Session    LocalSession
	Transcript Transcript
}

// LoadLocalSessions reads one picker selection, sharing a single SQLite snapshot
// across sessions from the same database even when the live database has a large WAL.
func LoadLocalSessions(ctx context.Context, chosen []LocalSession, deps Deps) []LoadedSession {
	var loaded []LoadedSession
	if len(chosen) == 0 {
		return nil
	}
	var db *sqlite3.Conn
	first := chosen[0]
	switch first.provider {
	case ProviderZCode, ProviderHermes, ProviderOpenCode:
		if !regularSessionFile(first.path) {
			return nil
		}
		conn, cleanup, err := openReadOnlySQLiteSnapshot(ctx, first.path)
		if err != nil {
			return nil
		}
		defer cleanup()
		db = conn
	}
	for _, s := range chosen {
		if ctx.Err() != nil {
			return nil
		}
		if s.provider != first.provider || (db != nil && s.path != first.path) {
			continue
		}
		tr, err := s.load(ctx, db, deps)
		if err == nil && len(tr.Turns) > 0 {
			loaded = append(loaded, LoadedSession{s, tr})
		}
	}
	return loaded
}

// Load reads this session's transcript using the Deps captured at discovery time.
func (s LocalSession) Load(ctx context.Context) (Transcript, error) {
	return s.load(ctx, nil, s.deps)
}

func (s LocalSession) load(ctx context.Context, db *sqlite3.Conn, deps Deps) (Transcript, error) {
	tr, err := s.readTranscript(ctx, db, deps)
	if err != nil {
		return Transcript{}, err
	}
	if tr.Title == "" {
		tr.Title = s.Title
		if !s.named {
			for _, turn := range tr.Turns {
				if turn.IsUser && turn.Text != "" {
					tr.Title = SessionPreviewTitle(turn.Text)
					break
				}
			}
		}
	}
	return tr, nil
}

func (s LocalSession) readTranscript(ctx context.Context, db *sqlite3.Conn, deps Deps) (Transcript, error) {
	if !regularSessionFile(s.path) {
		return Transcript{}, os.ErrNotExist
	}
	switch s.provider {
	case ProviderZCode, ProviderOpenCode, ProviderHermes:
		if db != nil {
			return readDatabaseTranscript(db, s.provider, s.ID, deps)
		}
		db, closeDB, err := openReadOnlySQLiteSnapshot(ctx, s.path)
		if err != nil {
			return Transcript{}, err
		}
		defer closeDB()
		return readDatabaseTranscript(db, s.provider, s.ID, deps)
	case ProviderClaude:
		return ReadClaudeTranscript(ctx, s.path, s.ID, deps)
	case ProviderCodex:
		return ReadCodexTranscript(ctx, s.path, s.ID, deps)
	case ProviderPi:
		return readPiTranscript(ctx, s.path, s.ID, deps)
	case ProviderAntigravity:
		return readAntigravityTranscript(ctx, filepath.Dir(s.path), s.ID, deps)
	}
	return Transcript{}, fs.ErrInvalid
}

func regularSessionFile(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.Mode().IsRegular()
}

// SupportsLocalSessions reports whether provider stores listable local sessions.
func SupportsLocalSessions(p string) bool {
	switch p {
	case ProviderClaude, ProviderCodex, ProviderPi, ProviderAntigravity, ProviderZCode, ProviderOpenCode, ProviderHermes:
		return true
	}
	return false
}

// ListLocalSessions never starts a CLI or loads credentials. In particular,
// session/load can authenticate or create state even if no prompt is sent.
func ListLocalSessions(ctx context.Context, p string, deps Deps) ([]LocalSession, error) {
	var roots []string
	titles := map[string]string{}
	switch p {
	case ProviderZCode, ProviderOpenCode, ProviderHermes:
		return listDatabaseSessions(ctx, p, deps)
	case ProviderClaude:
		if root := claudeConfigRoot(); root != "" {
			roots = []string{filepath.Join(root, "projects")}
		}
	case ProviderCodex:
		if root := CodexHomeRoot(); root != "" {
			roots = []string{filepath.Join(root, "sessions")}
			index := filepath.Join(root, "session_index.jsonl")
			if regularSessionFile(index) {
				_ = ReadJSONLLines(ctx, index, 1<<20, func(line []byte) {
					var row struct {
						ID   string
						Name string `json:"thread_name"`
					}
					if json.Unmarshal(line, &row) == nil && row.Name != "" {
						titles[row.ID] = row.Name
					}
				})
			}
		}
	case ProviderPi:
		if root := piSessionsRoot(); root != "" {
			roots = []string{root}
		}
	case ProviderAntigravity:
		roots = deps.agyBrainRoots()
	default:
		return nil, fs.ErrInvalid
	}
	byID := map[string]LocalSession{}
	for _, root := range roots {
		var summaries map[string]LocalSession
		if p == ProviderAntigravity {
			summaries = agySessionSummaries(ctx, root)
		}
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				if path == root && !os.IsNotExist(err) {
					return err
				}
				return nil
			}
			if d.IsDir() {
				if p == ProviderClaude && path != root && filepath.Dir(path) != root {
					return filepath.SkipDir
				}
				if p == ProviderAntigravity && path != root && filepath.Dir(path) != root && d.Name() != ".system_generated" && d.Name() != "logs" {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || !strings.HasSuffix(d.Name(), ".jsonl") {
				return nil
			}
			s := LocalSession{provider: p, path: path, deps: deps}
			if p == ProviderAntigravity {
				id := filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path))))
				if path != filepath.Join(root, id, ".system_generated", "logs", "transcript.jsonl") {
					return nil
				}
				meta, found := summaries[id]
				if found && meta.ID == "" {
					return nil
				}
				s.ID, s.Dir, s.Title = id, meta.Dir, meta.Title
			}
			st, err := d.Info()
			if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
				return nil
			}
			s.Updated = st.ModTime()
			if !s.readPreview(ctx, st.Size(), titles, deps) {
				return nil
			}
			if old, ok := byID[s.ID]; !ok || old.Updated.Before(s.Updated) {
				byID[s.ID] = s
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	list := make([]LocalSession, 0, len(byID))
	for _, s := range byID {
		list = append(list, s)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Updated.Equal(list[j].Updated) {
			return list[i].ID < list[j].ID
		}
		return list[i].Updated.After(list[j].Updated)
	})
	return list, ctx.Err()
}

func (s *LocalSession) readPreview(ctx context.Context, size int64, titles map[string]string, deps Deps) bool {
	f, err := os.Open(s.path)
	if err != nil {
		return false
	}
	defer f.Close()
	var first string
	// Names may be appended well after the first user turn. Sample both
	// ends for the picker, leaving the full transcript for explicit import.
	const window = 128 << 10
	offsets := []int64{0}
	if size > window && (s.provider == ProviderClaude || s.provider == ProviderPi) {
		offsets = append(offsets, size-window)
	}
	for _, offset := range offsets {
		if _, err := f.Seek(offset, 0); err != nil {
			return false
		}
		scanner := bufio.NewScanner(f)
		scanner.Buffer(nil, defaultAgentLineLimit)
		// Finish whole lines, including oversized Codex session_meta headers.
		read := 0
		for n := 0; (read < window || n < 4) && scanner.Scan(); n++ {
			if ctx.Err() != nil {
				return false
			}
			read += len(scanner.Bytes()) + 1
			var row struct {
				Type, ID, CWD, SessionID, Name, CustomTitle, AutoTitle, Source string
				IsSidechain, IsMeta                                            bool
				Content                                                        string
				Message                                                        struct {
					Role    string
					Content json.RawMessage
				}
				Payload struct {
					Type, ID, CWD, Role, Message, Text string
					SessionID                          string `json:"session_id"`
					Parent                             string `json:"parent_thread_id"`
					Content                            json.RawMessage
					Item                               json.RawMessage
					Source                             json.RawMessage
				}
			}
			if json.Unmarshal(scanner.Bytes(), &row) != nil {
				continue
			}
			switch s.provider {
			case ProviderClaude:
				if row.IsSidechain || row.IsMeta {
					continue
				}
				if row.Type == "user" || row.Type == "assistant" {
					s.ID = firstNonEmpty(s.ID, row.SessionID, strings.TrimSuffix(filepath.Base(s.path), ".jsonl"))
					s.Dir = firstNonEmpty(s.Dir, row.CWD)
					if first == "" && row.Type == "user" {
						first = cleanClaudeUserText(extractRawText(row.Message.Content))
					}
				}
				s.Title = firstNonEmpty(row.CustomTitle, s.Title, row.AutoTitle)
			case ProviderPi:
				if row.Type == "session" {
					s.ID, s.Dir = row.ID, row.CWD
				}
				if row.Type == "session_info" && row.Name != "" {
					s.Title = row.Name
				}
				if first == "" && row.Message.Role == "user" {
					first = extractRawText(row.Message.Content)
				}
			case ProviderCodex:
				v := row.Payload
				if row.Type == "session_meta" {
					var source struct{ Subagent json.RawMessage }
					_ = json.Unmarshal(v.Source, &source)
					if v.Parent != "" || len(source.Subagent) > 0 {
						return false
					}
					s.ID, s.Dir = firstNonEmpty(v.ID, v.SessionID), v.CWD
					s.Title = titles[s.ID]
				}
				if first == "" {
					switch {
					case v.Type == "user_message":
						first = cleanCodexUserText(firstNonEmpty(v.Message, v.Text))
					case v.Role == "user":
						first = cleanCodexUserText(extractRawText(v.Content))
					case v.Type == "item_completed":
						var b TranscriptBuilder
						if applyCodexCompletedItem(&b, v.Item, deps) && len(b.turns) > 0 && b.turns[0].IsUser {
							first = cleanCodexUserText(b.turns[0].Text)
						}
					}
				}
			case ProviderAntigravity:
				if row.Type == "USER_INPUT" && (row.Source == "" || row.Source == "USER_EXPLICIT") && first == "" {
					first = cleanAgyUserText(row.Content)
				}
			}
			if (s.provider == ProviderCodex || s.provider == ProviderAntigravity) && s.ID != "" && (first != "" || s.Title != "") {
				break
			}
		}
	}
	if s.ID == "" || strings.HasPrefix(s.ID, "-") || strings.ContainsAny(s.ID, `/\`) || strings.IndexFunc(s.ID, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return false
	}
	s.named = strings.TrimSpace(s.Title) != ""
	s.Title = firstNonEmpty(s.Title, SessionPreviewTitle(first), s.Updated.Format("2006-01-02"))
	return true
}

// SessionPreviewTitle normalizes and truncates a prompt string into a concise title.
func SessionPreviewTitle(first string) string {
	first = strings.Join(strings.Fields(first), " ")
	if r := []rune(first); len(r) > 80 {
		first = string(r[:80]) + "…"
	}
	return first
}
