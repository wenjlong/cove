package history

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"cove/internal/harness"
	sqlite3 "github.com/ncruces/go-sqlite3"
)

func zcodeSessionDB() string {
	home, _ := os.UserHomeDir()
	root := strings.TrimSpace(os.Getenv("ZCODE_HOME"))
	if base := strings.TrimSpace(os.Getenv("ZCODE_DATA_BASE_DIR")); base != "" {
		root = filepath.Join(base, ".zcode")
	} else if root == "" && home != "" {
		root = filepath.Join(home, ".zcode")
	}
	if root == "" {
		return ""
	}
	return filepath.Join(root, "cli", "db", "db.sqlite")
}

func localSessionDB(p string) string {
	home, _ := os.UserHomeDir()
	switch p {
	case ProviderZCode:
		return zcodeSessionDB()
	case ProviderOpenCode:
		db := strings.TrimSpace(os.Getenv("OPENCODE_DB"))
		if db == ":memory:" {
			return ""
		}
		if filepath.IsAbs(db) {
			return db
		}
		root := os.Getenv("XDG_DATA_HOME")
		if root == "" && home != "" {
			root = filepath.Join(home, ".local", "share")
		}
		if root != "" {
			return filepath.Join(root, "opencode", firstNonEmpty(db, "opencode.db"))
		}
	case ProviderHermes:
		if root := os.Getenv("HERMES_HOME"); root != "" {
			return filepath.Join(root, "state.db")
		}
		if home != "" {
			db := filepath.Join(home, ".hermes", "state.db")
			if runtime.GOOS != "windows" || regularSessionFile(db) {
				return db
			}
		}
		if root := os.Getenv("LOCALAPPDATA"); root != "" {
			return filepath.Join(root, "hermes", "state.db")
		}
	}
	return ""
}

func hasSessionColumn(db *sqlite3.Conn, table, column string) bool {
	_, _, _, _, _, err := db.TableColumnMetadata("main", table, column)
	return err == nil
}

func listDatabaseSessions(ctx context.Context, p string, deps Deps) ([]LocalSession, error) {
	path := localSessionDB(p)
	if !regularSessionFile(path) {
		return nil, nil
	}
	db, closeDB, err := openReadOnlySQLiteSnapshot(ctx, path)
	if err != nil {
		return nil, err
	}
	defer closeDB()
	query := `
		SELECT id, title, directory, time_updated FROM session AS s
		WHERE COALESCE(parent_id,'')='' AND time_archived IS NULL
		  AND EXISTS (SELECT 1 FROM message WHERE session_id=s.id)`
	switch p {
	case ProviderZCode:
		query += " AND time_deleted IS NULL"
	case ProviderOpenCode:
		// V2 databases may retain migrated V1 rows. Only list the active store.
		if hasSessionColumn(db, "session_v2", "id") {
			query = `
				SELECT id, title, directory, time_updated FROM session_v2 AS s
				WHERE COALESCE(parent_id,'')='' AND time_archived IS NULL
				  AND EXISTS (SELECT 1 FROM session_message WHERE session_id=s.id AND type IN ('user','assistant'))`
		}
	case ProviderHermes:
		// Newer Hermes versions record the originating surface separately.
		// Exclude messaging gateways even when their sessions share this store.
		source := "source"
		if hasSessionColumn(db, "sessions", "created_source") {
			source = "CASE WHEN source='local' THEN created_source ELSE source END"
		}
		query = `
			SELECT id, title, cwd, CAST(started_at * 1000 AS INTEGER) FROM sessions AS s
			WHERE ` + source + ` IN ('cli','tui','acp','oneshot') AND COALESCE(parent_session_id,'')=''
			  AND NOT hidden AND NOT archived
			  AND EXISTS (SELECT 1 FROM messages WHERE session_id=s.id AND active AND role IN ('user','assistant'))`
	}
	stmt, _, err := db.Prepare(query + " ORDER BY 4 DESC, id")
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	var sessions []LocalSession
	for stmt.Step() {
		updated := time.UnixMilli(stmt.ColumnInt64(3))
		title := strings.TrimSpace(stmt.ColumnText(1))
		sessions = append(sessions, LocalSession{
			provider: p, path: path, named: title != "", deps: deps,
			ID: stmt.ColumnText(0), Dir: stmt.ColumnText(2), Updated: updated,
			Title: firstNonEmpty(title, updated.Format("2006-01-02")),
		})
	}
	return sessions, stmt.Err()
}

// The CLI stores internal context as separate user messages and as synthetic
// parts of real prompts. Neither belongs in the visible conversation.
func readDatabaseTranscript(db *sqlite3.Conn, p, id string, deps Deps) (Transcript, error) {
	if p == ProviderHermes {
		return readHermesTranscript(db, id, deps)
	}
	// OpenCode and ZCode share a message/part layout but use different order keys.
	query := `
		SELECT m.id, json_extract(m.data,'$.role'), json_extract(m.data,'$.tokens'), p.data
		FROM message m JOIN part p ON p.message_id=m.id AND p.session_id=m.session_id
		JOIN session s ON s.id=m.session_id
		WHERE m.session_id=? AND s.time_archived IS NULL
		AND NOT COALESCE(json_extract(m.data,'$.synthetic'),0)
		AND COALESCE(json_extract(m.data,'$.visibility'),'') != 'model-only'`
	if p == ProviderZCode {
		query += " AND s.time_deleted IS NULL ORDER BY m.sequence,p.sequence"
	} else if hasSessionColumn(db, "session_v2", "id") {
		// V2 stores prompts on the message itself and replies in ordered parts.
		query = `
			SELECT m.id, m.type, json_extract(m.data,'$.tokens'),
			       CASE WHEN m.type='user' THEN json_object('type','text','text',json_extract(m.data,'$.text')) ELSE p.data END
			FROM session_message m JOIN session_v2 s ON s.id=m.session_id
			LEFT JOIN session_part p ON m.type='assistant' AND p.message_id=m.id AND p.session_id=m.session_id
			WHERE m.session_id=? AND s.time_archived IS NULL AND m.type IN ('user','assistant')
			  AND NOT COALESCE(json_extract(m.data,'$.synthetic'),0)
			  AND COALESCE(json_extract(m.data,'$.visibility'),'') != 'model-only'
			ORDER BY m.seq, p.ordinal`
	} else {
		query += " ORDER BY m.time_created,m.id,p.time_created,p.id"
	}
	stmt, _, err := db.Prepare(query)
	if err != nil {
		return Transcript{}, err
	}
	defer stmt.Close()
	if err = stmt.BindText(1, id); err != nil {
		return Transcript{}, err
	}
	var b TranscriptBuilder
	var lastID string
	var usage harness.Usage
	for stmt.Step() {
		var part struct {
			Type, Text, Tool, CallID, Visibility string
			Synthetic                            bool
			State                                struct {
				Status, Title string
				Input         json.RawMessage
			}
		}
		if json.Unmarshal(stmt.ColumnRawText(3), &part) != nil || part.Synthetic || part.Visibility == "model-only" {
			continue
		}
		mid := stmt.ColumnText(0)
		switch stmt.ColumnText(1) {
		case "user":
			if part.Type != "text" || strings.TrimSpace(part.Text) == "" {
				continue
			}
			if mid == lastID && len(b.turns) > 0 {
				b.turns[len(b.turns)-1].Text += "\n" + part.Text
			} else {
				b.AddUser(part.Text)
				usage = harness.Usage{}
			}
		case "assistant":
			// Tool steps can produce several messages per turn. Count each message once.
			if mid != lastID {
				var tokens struct {
					Input, Output, Reasoning, Total int
					Cache                           struct{ Read, Write int }
				}
				if json.Unmarshal(stmt.ColumnRawText(2), &tokens) == nil {
					if p == ProviderOpenCode {
						tokens.Input += tokens.Cache.Read + tokens.Cache.Write
					}
					usage.InputTokens += tokens.Input
					usage.OutputTokens += tokens.Output
					usage.CachedTokens += tokens.Cache.Read
					usage.ThinkingTokens += tokens.Reasoning
					usage.TotalTokens += tokens.Total
				}
			}
			switch part.Type {
			case "text":
				b.AppendAssistantText(part.Text, true)
			case "reasoning":
				b.AppendThinking(part.Text)
			case "tool":
				sem := deps.semanticize(part.Tool, part.State.Title, "", part.State.Input)
				b.AddOrUpdateTool(harness.SessionToolCall{
					ID: part.CallID, Kind: sem.Kind, Action: sem.Action, Target: sem.Target,
					Summary: sem.Summary, Label: sem.Label, Failed: part.State.Status == "error",
				})
			}
			b.SetUsage(usage)
		}
		lastID = mid
	}
	return Transcript{SessionID: id, Turns: b.Build()}, stmt.Err()
}

func readHermesTranscript(db *sqlite3.Conn, id string, deps Deps) (Transcript, error) {
	stmt, _, err := db.Prepare(`
		SELECT m.role, m.content, m.reasoning, m.tool_calls, m.tool_call_id
		FROM messages m JOIN sessions s ON s.id=m.session_id
		WHERE m.session_id=? AND m.active AND NOT s.hidden AND NOT s.archived
		ORDER BY m.timestamp, m.id`)
	if err != nil {
		return Transcript{}, err
	}
	defer stmt.Close()
	if err = stmt.BindText(1, id); err != nil {
		return Transcript{}, err
	}
	var b TranscriptBuilder
	for stmt.Step() {
		text := stmt.ColumnText(1)
		if strings.HasPrefix(text, "[") {
			if parts := extractRawText(json.RawMessage(text)); parts != "" {
				text = parts
			}
		}
		switch stmt.ColumnText(0) {
		case "user":
			b.AddUser(text)
		case "assistant":
			b.AppendThinking(stmt.ColumnText(2))
			b.AppendAssistantText(text, true)
			var calls []struct {
				ID       string
				Function struct {
					Name      string
					Arguments json.RawMessage
				}
			}
			if json.Unmarshal(stmt.ColumnRawText(3), &calls) == nil {
				for _, call := range calls {
					args := call.Function.Arguments
					var raw string
					if json.Unmarshal(args, &raw) == nil {
						args = json.RawMessage(raw)
					}
					sem := deps.semanticize(call.Function.Name, "", "", args)
					b.AddOrUpdateTool(harness.SessionToolCall{ID: call.ID, Kind: sem.Kind, Action: sem.Action, Target: sem.Target, Summary: sem.Summary, Label: sem.Label})
				}
			}
		case "tool":
			b.AttachToolResult(stmt.ColumnText(4), text, false)
		}
	}
	return Transcript{SessionID: id, Turns: b.Build()}, stmt.Err()
}
