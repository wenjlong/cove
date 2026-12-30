package remote

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"cove/internal/bots"
	"cove/internal/core"
	"cove/internal/harnessfixture"
)

func TestImageSymlinkRootResolution(t *testing.T) {
	realDir := t.TempDir()
	realWorktree := filepath.Join(realDir, "worktree")
	if err := os.MkdirAll(realWorktree, 0o700); err != nil {
		t.Fatal(err)
	}
	outsideDir := t.TempDir()
	outsidePNG := filepath.Join(outsideDir, "secret.png")
	if err := os.WriteFile(outsidePNG, makeSyntheticPNG(t, 16, 16, false), 0o600); err != nil {
		t.Fatal(err)
	}
	insidePNG := filepath.Join(realWorktree, "shot.png")
	if err := os.WriteFile(insidePNG, makeSyntheticPNG(t, 32, 32, false), 0o600); err != nil {
		t.Fatal(err)
	}

	linkParent := t.TempDir()
	symlinkWorktree := filepath.Join(linkParent, "wt-link")
	if err := os.Symlink(realWorktree, symlinkWorktree); err != nil {
		t.Skipf("symlinks unavailable on this environment: %v", err)
	}
	// Leaf symlink escaping worktree must NOT be served.
	escapeLink := filepath.Join(realWorktree, "escape.png")
	if err := os.Symlink(outsidePNG, escapeLink); err != nil {
		t.Skipf("file symlinks unavailable on this environment: %v", err)
	}

	// Agent writes canonical path while thread holds symlinked WorktreePath.
	insideURL := "file://" + filepath.ToSlash(insidePNG)
	if !strings.HasPrefix(filepath.ToSlash(insidePNG), "/") {
		insideURL = "file:///" + filepath.ToSlash(insidePNG)
	}
	th := core.Thread{ID: "t1", WorktreePath: symlinkWorktree}
	msg := core.Message{
		ID:   "m1",
		Role: "assistant",
		Text: "![shot](" + insideURL + ")\n![escape](escape.png)",
	}
	imgs := messageImages(th, msg)
	if len(imgs) == 0 {
		t.Fatal("expected symlink-resolved image to be discovered")
	}
	rec := httptest.NewRecorder()
	if !serveMessageImage(rec, imgs[0]) || rec.Code != http.StatusOK || rec.Body.Len() == 0 {
		t.Fatalf("expected symlinked root image to serve 200 with bytes, got code=%d len=%d root=%q path=%q", rec.Code, rec.Body.Len(), imgs[0].root, imgs[0].path)
	}
	if len(imgs) >= 2 {
		escRec := httptest.NewRecorder()
		if serveMessageImage(escRec, imgs[1]) {
			t.Fatal("escaping leaf symlink must not be served")
		}
	}
}

func TestCapabilitiesAndAttachedEventSeqAndControlChanged(t *testing.T) {
	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "Phone")
	if err != nil {
		t.Fatal(err)
	}

	var published []string
	srv := NewServer(nil, auth)
	srv.workspace = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	srv.host = core.HostInfo{ID: "h1", Name: "Desktop", Version: "v1.0.0"}
	srv.setBotsHub(newBotsHub(mgr, nil))
	srv.SetAPNSEnabled(true)
	srv.eventSeq = func() uint64 { return 42 }
	srv.publishEvent = func(kind string, _ any) {
		published = append(published, kind)
	}

	healthRec := httptest.NewRecorder()
	srv.ServeHTTP(healthRec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if healthRec.Code != http.StatusOK {
		t.Fatalf("health status=%d", healthRec.Code)
	}
	var health struct {
		EventSeq     uint64   `json:"event_seq"`
		Capabilities []string `json:"capabilities"`
	}
	if err := json.Unmarshal(healthRec.Body.Bytes(), &health); err != nil {
		t.Fatal(err)
	}
	if health.EventSeq != 42 {
		t.Fatalf("attached health event_seq = %d, want 42", health.EventSeq)
	}
	wantCaps := []string{"bot_attachments", "bots", "files", "pr", "push_apns", "review_notes", "service_tier", "terminals"}
	if !slices.Equal(health.Capabilities, wantCaps) {
		t.Fatalf("health capabilities = %v, want %v", health.Capabilities, wantCaps)
	}

	// /api/v1/auth/me exposes the same capabilities in host.
	meReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+token)
	meRec := httptest.NewRecorder()
	srv.ServeHTTP(meRec, meReq)
	var me struct {
		Host core.HostInfo `json:"host"`
	}
	if err := json.Unmarshal(meRec.Body.Bytes(), &me); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(me.Host.Capabilities, wantCaps) {
		t.Fatalf("auth/me capabilities = %v, want %v", me.Host.Capabilities, wantCaps)
	}

	// /api/v1/snapshot also exposes the same capabilities in host.
	eng, err := core.NewEngine(core.Options{Harnesses: harnessfixture.NewRegistry(), PrefsPath: filepath.Join(t.TempDir(), "prefs.json"), HookPort: "0", DisableStartupRefresh: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	snapSrv := NewServer(eng, auth)
	snapSrv.setBotsHub(newBotsHub(mgr, nil))
	snapSrv.SetAPNSEnabled(true)
	snapReq := httptest.NewRequest(http.MethodGet, "/api/v1/snapshot", nil)
	snapReq.Header.Set("Authorization", "Bearer "+token)
	snapRec := httptest.NewRecorder()
	snapSrv.ServeHTTP(snapRec, snapReq)
	var snap core.Snapshot
	if err := json.Unmarshal(snapRec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(snap.Host.Capabilities, wantCaps) {
		t.Fatalf("snapshot capabilities = %v, want %v", snap.Host.Capabilities, wantCaps)
	}

	// Taking control while Desktop is attached still emits control.changed.
	ctrlReq := httptest.NewRequest(http.MethodPost, "/api/v1/threads/th-9/control", nil)
	ctrlReq.Header.Set("Authorization", "Bearer "+token)
	ctrlRec := httptest.NewRecorder()
	srv.ServeHTTP(ctrlRec, ctrlReq)
	if ctrlRec.Code != http.StatusOK {
		t.Fatalf("control status=%d", ctrlRec.Code)
	}
	if !slices.Equal(published, []string{"control.changed"}) {
		t.Fatalf("published events = %v, want [control.changed]", published)
	}
}

func TestBotsEventStreamMonotonicSeq(t *testing.T) {
	mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "Phone")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(nil, auth)
	srv.SetBots(mgr, nil)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/bots/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	scan := bufio.NewScanner(resp.Body)
	readEvent := func() (idLine, eventLine, dataLine string) {
		for scan.Scan() {
			line := scan.Text()
			if line == "" {
				if eventLine != "" {
					return
				}
				continue
			}
			switch {
			case strings.HasPrefix(line, "id: "):
				idLine = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "event: "):
				eventLine = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				dataLine = strings.TrimPrefix(line, "data: ")
			}
		}
		return
	}

	id0, ev0, data0 := readEvent()
	if ev0 != "bots.ready" || id0 != "0" || data0 != `{"seq":0}` {
		t.Fatalf("unexpected bots.ready: id=%q event=%q data=%q", id0, ev0, data0)
	}

	srv.bots.broadcast()
	id1, ev1, data1 := readEvent()
	if ev1 != "bots.changed" || id1 != "1" || data1 != `{"seq":1}` {
		t.Fatalf("unexpected first bots.changed: id=%q event=%q data=%q", id1, ev1, data1)
	}

	snapReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/bots/snapshot", nil)
	snapReq.Header.Set("Authorization", "Bearer "+token)
	snapResp, err := ts.Client().Do(snapReq)
	if err != nil {
		t.Fatal(err)
	}
	defer snapResp.Body.Close()
	var snap BotsSnapshot
	if err := json.NewDecoder(snapResp.Body).Decode(&snap); err != nil {
		t.Fatal(err)
	}
	if snap.EventSeq != 1 {
		t.Fatalf("BotsSnapshot.EventSeq = %d, want 1", snap.EventSeq)
	}
}

func TestAPNSLocalizationRealMetricsAnd410Pruning(t *testing.T) {
	privKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(privKey)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})

	// P-384 SEC1 EC private key fallback must be rejected.
	p384Key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p384DER, err := x509.MarshalECPrivateKey(p384Key)
	if err != nil {
		t.Fatal(err)
	}
	p384PEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: p384DER})
	if _, err := parseP8PrivateKey(p384PEM); err == nil {
		t.Fatal("expected P-384 EC key fallback to be rejected")
	}

	var mu sync.Mutex
	var bodies []map[string]any
	mockAPNS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/stale-device") || strings.HasSuffix(r.URL.Path, "/stale-live") {
			w.WriteHeader(http.StatusGone)
			_, _ = w.Write([]byte(`{"reason":"Unregistered"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer mockAPNS.Close()

	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	dev, _, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "iPhone")
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.UpdatePushTokens(dev.ID, "stale-device", "stale-live"); err != nil {
		t.Fatal(err)
	}

	cli, err := NewAPNSClient(APNSConfig{
		KeyPEM:     pemBytes,
		KeyID:      "KEY1234567",
		TeamID:     "TEAM123456",
		Locale:     "en",
		BaseURL:    mockAPNS.URL,
		HTTPClient: mockAPNS.Client(),
	}, auth)
	if err != nil {
		t.Fatal(err)
	}

	targets := auth.SnapshotPushTargets()
	cli.dispatchApproval(context.Background(), targets, core.Approval{
		ID:       "ap-1",
		ThreadID: "th-1",
		RepoName: "cove",
		Branch:   "main",
		Provider: "claude",
		Command:  "go test ./...",
	}, 1, 1)

	// Both stale tokens must be pruned on 410 Unregistered.
	after := auth.SnapshotPushTargets()
	if after[0].APNSDeviceToken != "" || after[0].LiveActivityPushToken != "" {
		t.Fatalf("expected stale tokens pruned on 410, got %+v", after[0])
	}

	// Verify localized English copy (no hardcoded Chinese) and no fake latencyMs=18 / progress=0.65.
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("expected 2 payloads, got %d", len(bodies))
	}
	alert := bodies[0]["aps"].(map[string]any)["alert"].(map[string]any)
	if title := alert["title"].(string); title != "claude requests command approval" {
		t.Fatalf("unexpected English alert title: %q", title)
	}
	state := bodies[1]["aps"].(map[string]any)["content-state"].(map[string]any)
	if state["latencyMs"].(float64) != 0 {
		t.Fatalf("expected unknown latencyMs=0, got %v", state["latencyMs"])
	}
	if state["progress"].(float64) != 0.5 {
		t.Fatalf("expected real count-derived progress=0.5, got %v", state["progress"])
	}
	if state["activeThreadID"].(string) != "th-1" {
		t.Fatalf("expected activeThreadID=th-1, got %v", state["activeThreadID"])
	}

	// Verify plan-step progress helper.
	th := core.Thread{
		Status: "running",
		Messages: []core.Message{{
			PlanSteps: []core.PlanStep{
				{Status: "done"},
				{Status: "in_progress"},
				{Status: "skipped"},
				{Status: "pending"},
			},
		}},
	}
	if got := threadLiveActivityProgress(th); got != 0.5 {
		t.Fatalf("threadLiveActivityProgress = %v, want 0.5", got)
	}

	// Verify non-stale re-registered token is never wiped by a late 410.
	if err := auth.UpdatePushTokens(dev.ID, "fresh-device", ""); err != nil {
		t.Fatal(err)
	}
	_ = auth.ClearPushToken(dev.ID, "stale-device", false)
	if got := auth.SnapshotPushTargets()[0].APNSDeviceToken; got != "fresh-device" {
		t.Fatalf("fresh token was clobbered by stale clear: %q", got)
	}
}
