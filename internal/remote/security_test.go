package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"cove/internal/bots"
	"cove/internal/core"
	"cove/internal/harnessfixture"
)

func TestBotsAdminScopeBoundaries(t *testing.T) {
	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "GuardBot", OwnerName: "Owner"})
	if err != nil {
		t.Fatal(err)
	}

	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	_, wsToken, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "Legacy Phone")
	if err != nil {
		t.Fatal(err)
	}
	_, adminToken, err := auth.ExchangePairingCode(auth.CreatePairingCodeWithScopes(time.Minute, []string{ScopeAdmin}), "Admin Phone")
	if err != nil {
		t.Fatal(err)
	}

	srv := NewServer(nil, auth)
	srv.SetBots(mgr, nil)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	doReq := func(method, path, token, body string) *http.Response {
		t.Helper()
		req, reqErr := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		if reqErr != nil {
			t.Fatal(reqErr)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, doErr := ts.Client().Do(req)
		if doErr != nil {
			t.Fatal(doErr)
		}
		return resp
	}

	// Everyday Bot routes continue working with legacy workspace scope.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/v1/bots/snapshot", ""},
		{http.MethodPatch, "/api/v1/bots/" + bot.ID, `{"soul":"helpful"}`},
		{http.MethodPost, "/api/v1/bots/" + bot.ID + "/pause", ""},
		{http.MethodPost, "/api/v1/bots/" + bot.ID + "/chats", `{"title":"Check"}`},
		{http.MethodPost, "/api/v1/bots/" + bot.ID + "/goals", `{"action":"add","title":"Goal"}`},
		{http.MethodPost, "/api/v1/bots/" + bot.ID + "/memory", `{"text":"remember this"}`},
	} {
		resp := doReq(tc.method, tc.path, wsToken, tc.body)
		resp.Body.Close()
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
			t.Fatalf("workspace device rejected on %s %s: status=%d", tc.method, tc.path, resp.StatusCode)
		}
	}

	// High-risk Bot management routes require admin scope and return structured 403.
	adminRoutes := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodDelete, "/api/v1/bots/" + bot.ID, ""},
		{http.MethodPost, "/api/v1/bots/" + bot.ID + "/connectors", `{"config":{"kind":"mcp","enabled":true}}`},
		{http.MethodDelete, "/api/v1/bots/" + bot.ID + "/connectors/mcp", ""},
		{http.MethodPost, "/api/v1/bots/" + bot.ID + "/allow-blocked", `{"channel":"feishu","sender_id":"u1"}`},
		{http.MethodPost, "/api/v1/bots/" + bot.ID + "/allowed-users", `{"name":"Alice","role":"Member"}`},
		{http.MethodPost, "/api/v1/bots/" + bot.ID + "/keep-only-owner", ""},
	}
	for _, tc := range adminRoutes {
		resp := doReq(tc.method, tc.path, wsToken, tc.body)
		var out struct {
			Error         string `json:"error"`
			RequiredScope string `json:"required_scope"`
		}
		err := json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s: got status %d, want 403", tc.method, tc.path, resp.StatusCode)
		}
		if err != nil || out.RequiredScope != ScopeAdmin || out.Error == "" {
			t.Fatalf("%s %s: expected structured required_scope=admin, got %+v (err=%v)", tc.method, tc.path, out, err)
		}
	}

	// Admin device succeeds on allowed-users and deleting the bot.
	resp := doReq(http.MethodPost, "/api/v1/bots/"+bot.ID+"/allowed-users", adminToken, `{"name":"Alice","role":"Member"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin allowed-users got status %d, want 200", resp.StatusCode)
	}
	resp = doReq(http.MethodDelete, "/api/v1/bots/"+bot.ID, adminToken, "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin delete bot got status %d, want 200", resp.StatusCode)
	}
}

func TestPairingRateLimit(t *testing.T) {
	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(nil, auth)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	srv.pairLimiter.now = func() time.Time { return now }

	postPair := func(remoteAddr, code string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/pair", strings.NewReader(`{"code":"`+code+`","device_name":"Phone"}`))
		req.RemoteAddr = remoteAddr
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	for i := 0; i < defaultPairMaxFailures; i++ {
		rec := postPair("203.0.113.10:50000", "BADCODE1")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: got %d, want 401", i+1, rec.Code)
		}
	}

	// Next attempt from same IP is rate-limited with 429 and Retry-After.
	blocked := postPair("203.0.113.10:50001", "BADCODE1")
	if blocked.Code != http.StatusTooManyRequests {
		t.Fatalf("rate-limited attempt: got %d, want 429", blocked.Code)
	}
	if blocked.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on 429 response")
	}

	// Distinct IP still works normally.
	validCode := auth.CreatePairingCode(time.Minute)
	other := postPair("203.0.113.20:50002", validCode)
	if other.Code != http.StatusOK {
		t.Fatalf("other IP valid pair: got %d, want 200", other.Code)
	}

	// Advancing clock past window lifts the rate limit.
	now = now.Add(defaultPairWindow + time.Second)
	validCode2 := auth.CreatePairingCode(time.Minute)
	recovered := postPair("203.0.113.10:50003", validCode2)
	if recovered.Code != http.StatusOK {
		t.Fatalf("recovered IP valid pair: got %d, want 200", recovered.Code)
	}
}

func TestQueryTokenRestrictedToStreams(t *testing.T) {
	eng, err := core.NewEngine(core.Options{Harnesses: harnessfixture.NewRegistry()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCodeWithScopes(time.Minute, []string{ScopeTerminal}), "Client")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(eng, auth)
	srv.SetBots(mgr, nil)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	// Ordinary REST endpoints must reject ?token=.
	for _, path := range []string{
		"/api/v1/snapshot",
		"/api/v1/auth/me",
		"/api/v1/bots/snapshot",
		"/api/v1/devices",
		"/api/v1/terminals",
	} {
		resp, reqErr := ts.Client().Get(ts.URL + path + "?token=" + token)
		if reqErr != nil {
			t.Fatal(reqErr)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("REST endpoint %s accepted ?token=: status=%d, want 401", path, resp.StatusCode)
		}
	}

	// SSE endpoints accept ?token=.
	for _, path := range []string{"/api/v1/events", "/api/v1/bots/events"} {
		ctx, cancel := context.WithCancel(context.Background())
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+path+"?token="+token, nil)
		if reqErr != nil {
			t.Fatal(reqErr)
		}
		resp, doErr := ts.Client().Do(req)
		cancel()
		if doErr != nil {
			t.Fatal(doErr)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("SSE endpoint %s rejected ?token=: status=%d, want 200", path, resp.StatusCode)
		}
	}

	// WebSocket upgrade route passes auth with ?token= (404 because terminal id doesn't exist, not 401).
	wsResp, wsErr := ts.Client().Get(ts.URL + "/api/v1/terminals/missing/ws?token=" + token)
	if wsErr != nil {
		t.Fatal(wsErr)
	}
	wsResp.Body.Close()
	if wsResp.StatusCode == http.StatusUnauthorized {
		t.Fatalf("WS endpoint rejected ?token=: got 401")
	}

	// Bearer header continues working on ordinary REST endpoints.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Bearer header failed on /api/v1/auth/me: status=%d", resp.StatusCode)
	}
}

func TestSoftThreadControlLocksAllMutatingRoutes(t *testing.T) {
	eng := &controlTestBackend{
		snap: core.Snapshot{
			Threads: []core.Thread{{ID: "th-1", Title: "Demo"}},
			Approvals: []core.Approval{{
				ID:       "ap-1",
				ThreadID: "th-1",
			}},
		},
	}
	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	devA, tokA, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "Desktop")
	if err != nil {
		t.Fatal(err)
	}
	_, tokB, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "Phone")
	if err != nil {
		t.Fatal(err)
	}

	srv := NewServer(eng, auth)
	// Device A acquires soft control lease on th-1.
	srv.control.TakeControl("th-1", devA.ID, devA.Name)

	doReq := func(method, path, token, body string, soft bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if soft {
			req.Header.Set("X-Cove-Control-Mode", "soft")
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodDelete, "/api/v1/threads/th-1", ""},
		{http.MethodPatch, "/api/v1/threads/th-1", `{"title":"Renamed"}`},
		{http.MethodPut, "/api/v1/threads/th-1/unread", `{"unread":true}`},
		{http.MethodPost, "/api/v1/threads/th-1/queue/m1/remove", ""},
		{http.MethodPost, "/api/v1/threads/th-1/questions/q1", `{"selected":["yes"]}`},
		{http.MethodPost, "/api/v1/threads/th-1/review-notes", `{"file":"a.go","body":"note"}`},
		{http.MethodDelete, "/api/v1/threads/th-1/review-notes/n1", ""},
		{http.MethodPost, "/api/v1/approvals/ap-1", `{"decision":"approved"}`},
	} {
		rec := doReq(tc.method, tc.path, tokB, tc.body, true)
		if rec.Code != http.StatusConflict {
			t.Fatalf("%s %s (soft by B): got %d, want 409 (body=%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		var out struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Code != "control_conflict" {
			t.Fatalf("%s %s: expected control_conflict, got %s", tc.method, tc.path, rec.Body.String())
		}
	}

	// Owner device A can delete th-1, which also clears the control lease.
	delRec := doReq(http.MethodDelete, "/api/v1/threads/th-1", tokA, "", true)
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE by owner A got %d, want 200 (%s)", delRec.Code, delRec.Body.String())
	}
	if _, exists := srv.control.Snapshot()["th-1"]; exists {
		t.Fatal("expected control lease to be cleared after thread deletion")
	}
}

type controlTestBackend struct {
	WorkspaceBackend
	snap core.Snapshot
}

func (b *controlTestBackend) Snapshot() core.Snapshot { return b.snap }

func (b *controlTestBackend) DeleteThread(_ context.Context, _ string, _, _ bool) error {
	return nil
}
