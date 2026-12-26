package coveui

import (
	"strings"

	"cove/internal/core"
)

// seedDemoWorkspace constructs the UI-local Demo Fixture adapter directly.
// Demo Fixture canonical values live only in this adapter and are rendered
// through the composite workspace seam; they never enter the Workspace Engine,
// persistence, remote sync, snapshots, or notifications.
func seedDemoWorkspace() (*demoWorkspaceAdapter, func(*App)) {
	demo := newDemoWorkspaceAdapter()
	for _, repo := range []core.Repo{
		{
			ID: "repo-1", Name: "acme/api-server", Path: "~/code/api-server",
			BaseBranch: "main", Branches: []string{"main", "develop"},
		},
		{
			ID: "repo-2", Name: "acme/web-console", Path: "~/code/web-console",
			BaseBranch: "main", Branches: []string{"main", "release/v2"},
		},
	} {
		demo.seedRepo(repo)
	}

	rateLimitNew := strings.TrimLeft(`
package middleware

import (
	"context"
	"net/http"
	"strconv"
	"time"
)

const (
	window = 60 * time.Second
	limit  = 60
)

func RateLimit(store CounterStore) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := "rate:" + apiKeyOrIP(r)
			count, err := store.Incr(r.Context(), key, window)
			if err != nil {
				next.ServeHTTP(w, r)
				return
			}
			rem := max(0, limit-count)
			w.Header().Set("RateLimit-Remaining", strconv.Itoa(rem))
			if count <= limit {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Retry-After", "60")
			http.Error(w, "too many requests", http.StatusTooManyRequests)
		})
	}
}
`, "\n")

	routesOld := strings.TrimLeft(`
package api

import "net/http"

func NewRouter() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/orders", handleOrders)
	return mux
}
`, "\n")

	routesNew := strings.TrimLeft(`
package api

import (
	"net/http"

	"acme/api-server/internal/middleware"
)

func NewRouter(store middleware.CounterStore) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/orders", handleOrders)
	return middleware.RateLimit(store)(mux)
}
`, "\n")

	jwtOld := strings.TrimLeft(`
package auth

import (
	"context"
	"sync"
)

type TokenManager struct {
	store TokenStore
	mu    sync.Mutex
}

func (m *TokenManager) Refresh(ctx context.Context, uid string) (Token, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.issueFresh(ctx, uid)
}
`, "\n")

	jwtNew := strings.TrimLeft(`
package auth

import (
	"context"

	"golang.org/x/sync/singleflight"
)

type TokenManager struct {
	store TokenStore
	sf    singleflight.Group
}

func (m *TokenManager) Refresh(ctx context.Context, uid string) (Token, error) {
	v, err, _ := m.sf.Do(uid, func() (any, error) {
		if tok, ok := m.store.GetFresh(uid); ok {
			return tok, nil
		}
		return m.issueFresh(ctx, uid)
	})
	if err != nil {
		return Token{}, err
	}
	return v.(Token), nil
}
`, "\n")

	tableOld := `<tr className="border-b border-zinc-800 hover:bg-zinc-900">
  {row.cells.map(renderCell)}
</tr>
`
	tableNew := `<tr className="border-b border-[var(--border-subtle)] hover:bg-[var(--surface-hover)]">
  {row.cells.map(renderCell)}
</tr>
`

	demo.seedThread(core.Thread{
		ID:           "th-1",
		RepoID:       "repo-1",
		RepoName:     "acme/api-server",
		Title:        "Add rate limiting to the public API",
		Branch:       "feat/api-rate-limit",
		BaseBranch:   "main",
		WorktreePath: "~/code/api-server/.worktrees/api-rate-limit",
		Provider:     string(ProviderClaude),
		Model:        "Claude Sonnet 5.5",
		Status:       "waiting",
		Diffs: []core.DiffFile{
			{ID: "internal/middleware/rate_limit.go", Name: "rate_limit.go", Path: "internal/middleware/rate_limit.go", ChangeKind: "A"},
			{ID: "internal/api/routes.go", Name: "routes.go", Path: "internal/api/routes.go", ChangeKind: "M"},
		},
		Messages: []core.Message{
			{
				ID:   "m-1",
				Role: "user",
				Text: "给公开 API 加上 Redis 固定窗口限流中间件，按 X-API-Key 每分钟限制 60 次请求，并在 routes.go 里统一挂载。",
			},
			{
				ID:                "m-2",
				Role:              "assistant",
				Text:              "已经梳理完公开路由结构，我新建了固定窗口限流中间件 `internal/middleware/rate_limit.go` 并挂载到了 `NewRouter` 上。",
				ReasoningDuration: "4s",
				ReasoningSteps: []string{
					"检查 `internal/api/routes.go`，确认所有 `/v1` 路由共用同一个 `ServeMux`，准备新增 `internal/middleware/rate_limit.go` 并使用固定 60 秒窗口计数与 `CounterStore` 接口以便无 Redis 单测。",
				},
				Tools: []core.ToolCall{
					{ID: "tc-1", Kind: "file", Label: "Read internal/api/routes.go", DurationText: "0.9s", Output: "Showing lines 1-14 of 14\n1: package api\n2:\n3: import \"net/http\"\n4:\n5: func NewRouter() http.Handler {\n6: \tmux := http.NewServeMux()\n7: \tmux.HandleFunc(\"/v1/orders\", handleOrders)\n8: \treturn mux\n9: }"},
					{ID: "tc-2", Kind: "search", Label: "Searched for rate limit middleware", DurationText: "1.0s", Output: "0 existing rate limit handlers found."},
					{ID: "tc-3", Kind: "edit", Label: "Created internal/middleware/rate_limit.go", DurationText: "1.2s", Output: "Added 60 req/min CounterStore middleware."},
					{ID: "tc-4", Kind: "edit", Label: "Edited internal/api/routes.go", DurationText: "0.6s", Output: "Wrapped mux with middleware.RateLimit(store)."},
				},
			},
		},
	})

	demo.seedThread(core.Thread{
		ID:           "th-2",
		RepoID:       "repo-1",
		RepoName:     "acme/api-server",
		Title:        "Fix concurrent JWT refresh race condition",
		Branch:       "fix/jwt-refresh-lock",
		BaseBranch:   "main",
		WorktreePath: "~/code/api-server/.worktrees/jwt-refresh-lock",
		Provider:     string(ProviderCodex),
		Model:        "Codex · GPT-6.1",
		Status:       "running",
		Diffs: []core.DiffFile{
			{ID: "internal/auth/token_manager.go", Name: "token_manager.go", Path: "internal/auth/token_manager.go", ChangeKind: "M"},
		},
		Messages: []core.Message{
			{
				ID:   "m-21",
				Role: "user",
				Text: "并发刷新 JWT 时偶尔会触发旧 token 提前失效，用 singleflight 合并同一用户的并发刷新请求，并跑 -race 测试。",
			},
			{
				ID:          "m-22",
				Role:        "assistant",
				Text:        "正在将 `TokenManager` 的互斥锁替换为 `singleflight.Group`，并运行 16 并发协程的竞态测试。",
				IsStreaming: true,
				Tools: []core.ToolCall{
					{ID: "tc-21", Kind: "edit", Label: "Edited internal/auth/token_manager.go", DurationText: "1.4s", Output: "Switched sync.Mutex to singleflight.Group."},
					{ID: "tc-22", Kind: "search", Label: "Running go test ./internal/auth/... -race", DurationText: "running", IsRunning: true, Output: "Checking concurrent refresh path under race detector."},
				},
			},
		},
	})

	demo.seedThread(core.Thread{
		ID:           "th-3",
		RepoID:       "repo-2",
		RepoName:     "acme/web-console",
		Title:        "Align DataTable hairlines to Arc foundation",
		Branch:       "chore/table-hairlines",
		BaseBranch:   "main",
		WorktreePath: "~/code/web-console/.worktrees/table-hairlines",
		Provider:     string(ProviderAntigravity),
		Model:        "Antigravity",
		Status:       "ready",
		Diffs: []core.DiffFile{
			{ID: "src/components/DataTable.tsx", Name: "DataTable.tsx", Path: "src/components/DataTable.tsx", ChangeKind: "M"},
		},
		Messages: []core.Message{
			{
				ID:   "m-31",
				Role: "user",
				Text: "把 DataTable.tsx 里的硬编码边框统一换成 Arc 的语义变量 --border-subtle。",
			},
			{
				ID:                "m-32",
				Role:              "assistant",
				Text:              "已完成替换，14 项 UI 测试全部通过。",
				ReasoningDuration: "2s",
				ReasoningSteps: []string{
					"替换 border-zinc-800 为语义 token，确保亮暗主题对比度一致。",
				},
				Tools: []core.ToolCall{
					{ID: "tc-31", Kind: "edit", Label: "Edited src/components/DataTable.tsx", DurationText: "0.7s", Output: "Updated hairline and hover background classes."},
					{ID: "tc-32", Kind: "file", Label: "Verified pnpm test --run (14/14)", DurationText: "2.1s", Output: "All snapshot and unit tests passed."},
				},
			},
		},
	})

	demo.seedPendingApproval(core.Approval{
		ID:        "ap-1",
		ThreadID:  "th-1",
		MessageID: "m-2",
		Command:   "Run go test ./internal/middleware/... -race",
		Provider:  string(ProviderClaude),
	})

	// Seed the rich preview-only Sidecar state (diff editor buffers, terminal
	// logs, and disclosed tool groups) that belongs to the demo previews.
	preview := func(a *App) {
		if a == nil {
			return
		}
		store := a.sidecarStore()
		sc1 := store.thread("th-1")
		sc1.Files = []*DiffFile{
			newDiffFile("rate_limit.go", "internal/middleware/rate_limit.go", "A", "", rateLimitNew),
			newDiffFile("routes.go", "internal/api/routes.go", "M", routesOld, routesNew),
		}
		sc1.TerminalLogs = []string{
			"[worktree] git worktree add -b feat/api-rate-limit .worktrees/api-rate-limit origin/main",
			"[setup] linked .env -> .worktrees/api-rate-limit/.env (14ms)",
			"$ claude --hook-url http://127.0.0.1:54912/hook/th-1",
			"Waiting for tool approval: go test ./internal/middleware/... -race",
		}
		store.message("th-1", "m-2").ToolsOpen = true
		store.message("th-1", "m-2").InlineDiff = &InlineDiffBlock{}

		sc2 := store.thread("th-2")
		sc2.Files = []*DiffFile{
			newDiffFile("token_manager.go", "internal/auth/token_manager.go", "M", jwtOld, jwtNew),
		}
		sc2.TerminalLogs = []string{
			"[worktree] git worktree add -b fix/jwt-refresh-lock .worktrees/jwt-refresh-lock origin/main",
			"$ codex --cwd .worktrees/jwt-refresh-lock",
			"$ go test ./internal/auth/... -race",
		}
		store.message("th-2", "m-22").ToolsOpen = true

		sc3 := store.thread("th-3")
		sc3.Files = []*DiffFile{
			newDiffFile("DataTable.tsx", "src/components/DataTable.tsx", "M", tableOld, tableNew),
		}
		sc3.TerminalLogs = []string{
			"$ agy \"align table hairlines\"",
			"✓ pnpm test --run (14/14 passed)",
		}
	}
	return demo, preview
}
