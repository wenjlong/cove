package history

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	sqlite3 "github.com/ncruces/go-sqlite3"
)

// discoverAntigravitySession finds the most recently modified root Antigravity
// conversation for worktreePath in conversation_summaries.db at or after
// discoveredAfter. It never writes to or locks the live Antigravity database.
func discoverAntigravitySession(ctx context.Context, worktreePath string, discoveredAfter time.Time, deps Deps) string {
	worktreePath = strings.TrimSpace(worktreePath)
	if worktreePath == "" || discoveredAfter.IsZero() {
		return ""
	}
	cutoff := discoveredAfter.Add(-2 * time.Second)
	var bestID string
	var bestTime time.Time

	seenDB := make(map[string]bool)
	for _, brainRoot := range deps.agyBrainRoots() {
		dbPath := filepath.Join(filepath.Dir(brainRoot), "conversation_summaries.db")
		if seenDB[dbPath] {
			continue
		}
		seenDB[dbPath] = true
		id, modTime := queryAntigravitySummaryDB(ctx, dbPath, worktreePath, cutoff)
		if id != "" && (bestID == "" || modTime.After(bestTime)) {
			bestID = id
			bestTime = modTime
		}
	}
	return bestID
}

func queryAntigravitySummaryDB(ctx context.Context, dbPath, worktreePath string, cutoff time.Time) (string, time.Time) {
	conn, cleanup, err := openReadOnlySQLiteSnapshot(ctx, dbPath)
	if err != nil {
		return "", time.Time{}
	}
	defer cleanup()

	stmt, _, err := conn.Prepare(`
		SELECT conversation_id, workspace_uris, last_modified_time
		FROM conversation_summaries
		WHERE COALESCE(parent_conversation_id, '') = ''
		  AND COALESCE(nesting_depth, 0) = 0
		ORDER BY last_modified_time DESC
	`)
	if err != nil {
		return "", time.Time{}
	}
	defer stmt.Close()

	for stmt.Step() {
		if ctx.Err() != nil {
			return "", time.Time{}
		}
		convID := strings.TrimSpace(stmt.ColumnText(0))
		rawURIs := strings.TrimSpace(stmt.ColumnText(1))
		rawMod := strings.TrimSpace(stmt.ColumnText(2))
		if convID == "" || rawURIs == "" {
			continue
		}
		modTime, ok := parseSQLiteTime(rawMod)
		if ok && modTime.Before(cutoff) {
			break
		}
		if agyWorkspaceURIsMatch(rawURIs, worktreePath) {
			return convID, modTime
		}
	}
	return "", time.Time{}
}

func agyWorkspaceURIsMatch(rawJSON, worktreePath string) bool {
	var uris []string
	if json.Unmarshal([]byte(rawJSON), &uris) != nil {
		return false
	}
	for _, raw := range uris {
		if p := fileURIToLocalPath(raw); p != "" && SameWorkspaceDir(p, worktreePath) {
			return true
		}
	}
	return false
}

func fileURIToLocalPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.HasPrefix(strings.ToLower(raw), "file://") {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	p := u.Path
	// Handle Windows file:///C:/... URIs by stripping the leading slash before drive letter.
	if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.FromSlash(p)
}

func parseSQLiteTime(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func openReadOnlySQLiteSnapshot(ctx context.Context, dbPath string) (*sqlite3.Conn, func(), error) {
	st, err := os.Stat(dbPath)
	if err != nil || !st.Mode().IsRegular() {
		return nil, nil, os.ErrNotExist
	}
	walPath := dbPath + "-wal"
	walInfo, walErr := os.Stat(walPath)
	hasActiveWAL := walErr == nil && walInfo.Mode().IsRegular() && walInfo.Size() > 0

	if !hasActiveWAL {
		if conn, err := openImmutableSQLite(ctx, dbPath); err == nil {
			return conn, func() { _ = conn.Close() }, nil
		}
	}

	tmpDir, err := os.MkdirTemp("", "cove-agy-db-*")
	if err != nil {
		return nil, nil, err
	}
	dstDB := filepath.Join(tmpDir, filepath.Base(dbPath))
	if err := copyRegularFile(dbPath, dstDB); err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, nil, err
	}
	if hasActiveWAL {
		// Copy -wal but omit -shm so SQLite reconstructs the WAL index cleanly
		// inside our disposable temp directory without touching the live DB.
		_ = copyRegularFile(walPath, dstDB+"-wal")
	}
	conn, err := sqlite3.OpenFlags(dstDB, sqlite3.OPEN_READONLY)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, nil, err
	}
	if ctx != nil {
		conn.SetInterrupt(ctx)
	}
	return conn, func() {
		_ = conn.Close()
		_ = os.RemoveAll(tmpDir)
	}, nil
}

func openImmutableSQLite(ctx context.Context, dbPath string) (*sqlite3.Conn, error) {
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, err
	}
	u := &url.URL{Scheme: "file", Path: filepath.ToSlash(absPath), RawQuery: "immutable=1"}
	if runtime.GOOS == "windows" && !strings.HasPrefix(u.Path, "/") {
		u.Path = "/" + u.Path
	}
	conn, err := sqlite3.OpenFlags(u.String(), sqlite3.OPEN_READONLY|sqlite3.OPEN_URI)
	if err != nil {
		return nil, err
	}
	if ctx != nil {
		conn.SetInterrupt(ctx)
	}
	return conn, nil
}

func copyRegularFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// Summaries supply the original workspace even when it no longer exists.
// A child entry is kept with an empty ID so it can be excluded from the picker.
func agySessionSummaries(ctx context.Context, root string) map[string]LocalSession {
	conn, cleanup, err := openReadOnlySQLiteSnapshot(ctx, filepath.Join(filepath.Dir(root), "conversation_summaries.db"))
	if err != nil {
		return nil
	}
	defer cleanup()
	stmt, _, err := conn.Prepare("SELECT * FROM conversation_summaries")
	if err != nil {
		return nil
	}
	defer stmt.Close()
	result := make(map[string]LocalSession)
	for stmt.Step() && ctx.Err() == nil {
		var s LocalSession
		var child bool
		for i := 0; i < stmt.ColumnCount(); i++ {
			switch stmt.ColumnName(i) {
			case "conversation_id":
				s.ID = stmt.ColumnText(i)
			case "parent_conversation_id":
				child = child || stmt.ColumnText(i) != ""
			case "nesting_depth":
				child = child || stmt.ColumnInt(i) > 0
			case "title", "summary":
				s.Title = firstNonEmpty(s.Title, stmt.ColumnText(i))
			case "workspace_uris":
				var uris []string
				if json.Unmarshal([]byte(stmt.ColumnText(i)), &uris) == nil && len(uris) > 0 {
					s.Dir = fileURIToLocalPath(uris[0])
				}
			}
		}
		if child {
			result[s.ID] = LocalSession{}
		} else {
			result[s.ID] = s
		}
	}
	return result
}
