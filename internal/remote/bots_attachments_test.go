package remote

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/bots"
)

func buildBotMultipartBody(t *testing.T, metadata string, files ...struct {
	name string
	data []byte
}) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if metadata != "" {
		mp, err := w.CreateFormField("metadata")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := mp.Write([]byte(metadata)); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range files {
		fp, err := w.CreateFormFile("file", f.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fp.Write(f.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf, w.FormDataContentType()
}

func TestBotAttachmentsUploadServeAndSecurity(t *testing.T) {
	root := t.TempDir()
	outsideDir := t.TempDir()
	outsideSecret := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideSecret, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	requests := make(chan agent.RunRequest, 8)
	mgr, err := bots.NewManager(filepath.Join(root, "bots"), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	bot, err := mgr.CreateBot(bots.CreateBotInput{
		Name:      "AttachBot",
		Provider:  "codex",
		OwnerName: "Owner",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bot.Chats) == 0 {
		t.Fatal("expected default chat on created bot")
	}
	chatID := bot.Chats[0].ID

	worktreeDir := filepath.Join(root, "wk-tree")
	if err := os.MkdirAll(worktreeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	wk, err := mgr.RegisterWorker(bot.ID, bots.BotWorker{
		ChatID:       chatID,
		RepoName:     "sample",
		Branch:       "bot/attach-test",
		WorktreePath: worktreeDir,
		Title:        "Worker attach test",
		Status:       "ready",
	})
	if err != nil {
		t.Fatal(err)
	}

	grp, err := mgr.CreateGroup("Attach Room", []string{bot.ID}, "mention")
	if err != nil {
		t.Fatal(err)
	}

	auth, err := NewAuthStore(filepath.Join(root, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "Mobile Phone")
	if err != nil {
		t.Fatal(err)
	}

	srv := NewServer(nil, auth)
	srv.SetBots(mgr, stubRunner{requests: requests})

	samplePNG := makeSyntheticPNG(t, 320, 180, false)
	noteBytes := []byte("hello bot attachment")
	htmlBytes := []byte("<!doctype html><html><body>deliverable</body></html>")

	doUpload := func(path, authToken, meta string, files ...struct {
		name string
		data []byte
	}) *httptest.ResponseRecorder {
		t.Helper()
		body, ct := buildBotMultipartBody(t, meta, files...)
		req := httptest.NewRequest(http.MethodPost, path, body)
		if authToken != "" {
			req.Header.Set("Authorization", "Bearer "+authToken)
		}
		req.Header.Set("Content-Type", ct)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	doGet := func(path, authToken, ifNoneMatch string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if authToken != "" {
			req.Header.Set("Authorization", "Bearer "+authToken)
		}
		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// 1. Chat upload: unauth rejected, valid upload returns 202 + attachment_meta + invokes runner.
	chatUploadURL := "/api/v1/bots/" + bot.ID + "/chats/" + chatID + "/messages/attachments"
	if unauth := doUpload(chatUploadURL, "", `{"text":"no auth"}`, struct {
		name string
		data []byte
	}{"note.txt", noteBytes}); unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth chat upload status=%d, want 401", unauth.Code)
	}

	chatRec := doUpload(chatUploadURL, token, `{"text":"Inspect these","sender":"Owner · Phone"}`,
		struct {
			name string
			data []byte
		}{"shot.png", samplePNG},
		struct {
			name string
			data []byte
		}{"note.txt", noteBytes},
	)
	if chatRec.Code != http.StatusAccepted {
		t.Fatalf("chat upload status=%d body=%s", chatRec.Code, chatRec.Body.String())
	}
	var chatResp struct {
		Message     wireBotMessage      `json:"message"`
		UserMessage wireBotMessage      `json:"user_message"`
		Attachments []WireBotAttachment `json:"attachments"`
	}
	if err := json.Unmarshal(chatRec.Body.Bytes(), &chatResp); err != nil {
		t.Fatalf("decode chat upload response: %v", err)
	}
	if len(chatResp.UserMessage.Attachments) != 2 || len(chatResp.Attachments) != 2 {
		t.Fatalf("expected 2 attachments, got paths=%v meta=%+v", chatResp.UserMessage.Attachments, chatResp.Attachments)
	}
	if !chatResp.Attachments[0].IsImage || chatResp.Attachments[0].MIMEType != "image/png" || chatResp.Attachments[0].Size != int64(len(samplePNG)) {
		t.Fatalf("unexpected image meta: %+v", chatResp.Attachments[0])
	}
	if chatResp.Attachments[0].Name != "shot.png" {
		t.Fatalf("image display name = %q, want shot.png", chatResp.Attachments[0].Name)
	}
	if chatResp.Attachments[1].IsImage || chatResp.Attachments[1].Size != int64(len(noteBytes)) || chatResp.Attachments[1].Name != "note.txt" {
		t.Fatalf("unexpected file meta: %+v", chatResp.Attachments[1])
	}
	wantImgURL := fmt.Sprintf("/api/v1/bots/%s/chats/%s/messages/%s/attachments/0", bot.ID, chatID, chatResp.UserMessage.ID)
	if chatResp.Attachments[0].URL != wantImgURL {
		t.Fatalf("image URL = %q, want %q", chatResp.Attachments[0].URL, wantImgURL)
	}

	// Verify stored strictly inside bot dir.
	botDir := mgr.Store().BotDir(bot.Slug)
	for _, p := range chatResp.UserMessage.Attachments {
		rel, relErr := filepath.Rel(botDir, p)
		if relErr != nil || !filepath.IsLocal(rel) {
			t.Fatalf("uploaded attachment %q not confined to botDir %q", p, botDir)
		}
	}

	select {
	case runReq := <-requests:
		if len(runReq.Images) != 1 || len(runReq.Files) != 1 {
			t.Fatalf("expected 1 image + 1 file in RunRequest, got %+v", runReq)
		}
		if !strings.Contains(runReq.Prompt, "[Attached image:") || !strings.Contains(runReq.Prompt, "[Attached file:") {
			t.Fatalf("expected attachment markers in prompt, got %q", runReq.Prompt)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for chat runner request")
	}

	// Snapshot includes attachment_meta alongside legacy attachments []string.
	snapRec := doGet("/api/v1/bots/snapshot", token, "")
	if snapRec.Code != http.StatusOK {
		t.Fatalf("snapshot status=%d body=%s", snapRec.Code, snapRec.Body.String())
	}
	var rawSnap struct {
		Bots []struct {
			ID    string `json:"id"`
			Chats []struct {
				ID       string `json:"id"`
				Messages []struct {
					ID             string              `json:"id"`
					Attachments    []string            `json:"attachments"`
					AttachmentMeta []WireBotAttachment `json:"attachment_meta"`
				} `json:"messages"`
			} `json:"chats"`
		} `json:"bots"`
	}
	if err := json.Unmarshal(snapRec.Body.Bytes(), &rawSnap); err != nil {
		t.Fatal(err)
	}
	var foundSnapMeta bool
	for _, b := range rawSnap.Bots {
		if b.ID != bot.ID {
			continue
		}
		for _, ch := range b.Chats {
			if ch.ID != chatID {
				continue
			}
			for _, m := range ch.Messages {
				if m.ID == chatResp.UserMessage.ID {
					foundSnapMeta = len(m.Attachments) == 2 && len(m.AttachmentMeta) == 2 && m.AttachmentMeta[0].URL == wantImgURL
				}
			}
		}
	}
	if !foundSnapMeta {
		t.Fatalf("snapshot did not expose attachment_meta for chat message %s", chatResp.UserMessage.ID)
	}

	// Serving image inline (with ?w= thumbnail + ETag/304) and ?download=1.
	if unauth := doGet(wantImgURL, "", ""); unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth image get status=%d, want 401", unauth.Code)
	}
	imgRec := doGet(wantImgURL+"?w=160", token, "")
	if imgRec.Code != http.StatusOK {
		t.Fatalf("chat image get status=%d body=%s", imgRec.Code, imgRec.Body.String())
	}
	if imgRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("missing X-Content-Type-Options: nosniff on chat image")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(imgRec.Body.Bytes()))
	if err != nil {
		t.Fatalf("decode served thumbnail: %v", err)
	}
	if cfg.Width != 160 || cfg.Height != 90 {
		t.Fatalf("thumbnail dims = %dx%d, want 160x90", cfg.Width, cfg.Height)
	}
	if etag := imgRec.Header().Get("ETag"); etag == "" {
		t.Fatal("expected ETag header")
	} else if notMod := doGet(wantImgURL+"?w=160", token, etag); notMod.Code != http.StatusNotModified {
		t.Fatalf("conditional GET status=%d, want 304", notMod.Code)
	}

	imgDL := doGet(wantImgURL+"?download=1", token, "")
	if imgDL.Code != http.StatusOK || !strings.HasPrefix(imgDL.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("chat image ?download=1 status=%d disp=%q", imgDL.Code, imgDL.Header().Get("Content-Disposition"))
	}
	if imgDL.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("missing nosniff on download")
	}
	if !bytes.Equal(imgDL.Body.Bytes(), samplePNG) {
		t.Fatalf("downloaded PNG bytes mismatch: got %d want %d", imgDL.Body.Len(), len(samplePNG))
	}

	// Bad indices must not serve anything.
	for _, bad := range []string{"-1", "01", "abc", "99"} {
		badURL := fmt.Sprintf("/api/v1/bots/%s/chats/%s/messages/%s/attachments/%s", bot.ID, chatID, chatResp.UserMessage.ID, bad)
		if r := doGet(badURL, token, ""); r.Code != http.StatusNotFound && r.Code != http.StatusBadRequest {
			t.Fatalf("bad index %q status=%d, want 400/404", bad, r.Code)
		}
	}

	// 2. Worker upload (including active HTML deliverable) + serving.
	wkUploadURL := "/api/v1/bots/" + bot.ID + "/workers/" + wk.ID + "/messages/attachments"
	wkRec := doUpload(wkUploadURL, token, `{"text":"Review deliverable"}`, struct {
		name string
		data []byte
	}{"report.html", htmlBytes})
	if wkRec.Code != http.StatusAccepted {
		t.Fatalf("worker upload status=%d body=%s", wkRec.Code, wkRec.Body.String())
	}
	var wkResp struct {
		UserMessage wireBotMessage      `json:"user_message"`
		Attachments []WireBotAttachment `json:"attachments"`
	}
	if err := json.Unmarshal(wkRec.Body.Bytes(), &wkResp); err != nil {
		t.Fatal(err)
	}
	if len(wkResp.Attachments) != 1 {
		t.Fatalf("expected 1 worker attachment, got %+v", wkResp.Attachments)
	}
	htmlGet := doGet(wkResp.Attachments[0].URL, token, "")
	if htmlGet.Code != http.StatusOK {
		t.Fatalf("worker html get status=%d", htmlGet.Code)
	}
	if !strings.HasPrefix(htmlGet.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("expected active HTML to force attachment disposition, got %q", htmlGet.Header().Get("Content-Disposition"))
	}
	if htmlGet.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("missing nosniff on worker deliverable")
	}
	if !bytes.Equal(htmlGet.Body.Bytes(), htmlBytes) {
		t.Fatal("worker html bytes mismatch")
	}
	// Drain runner request for worker turn.
	select {
	case <-requests:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for worker runner request")
	}

	// 3. Group upload + serving (with runner).
	grpUploadURL := "/api/v1/bots/groups/" + grp.ID + "/messages/attachments"
	grpRec := doUpload(grpUploadURL, token, `{"text":"Team file"}`, struct {
		name string
		data []byte
	}{"team.txt", noteBytes})
	if grpRec.Code != http.StatusAccepted {
		t.Fatalf("group upload status=%d body=%s", grpRec.Code, grpRec.Body.String())
	}
	var grpResp struct {
		Responders  int                 `json:"responders"`
		UserMessage wireBotMessage      `json:"user_message"`
		Attachments []WireBotAttachment `json:"attachments"`
	}
	if err := json.Unmarshal(grpRec.Body.Bytes(), &grpResp); err != nil {
		t.Fatal(err)
	}
	if grpResp.Responders != 1 || len(grpResp.Attachments) != 1 {
		t.Fatalf("unexpected group upload response: %+v", grpResp)
	}
	grpGet := doGet(grpResp.Attachments[0].URL, token, "")
	if grpGet.Code != http.StatusOK || !bytes.Equal(grpGet.Body.Bytes(), noteBytes) {
		t.Fatalf("group get status=%d body=%q", grpGet.Code, grpGet.Body.String())
	}
	select {
	case <-requests:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for group runner request")
	}

	// 4. Confinement: outside path & escaping leaf symlink must NOT be listed or served.
	escapeLink := filepath.Join(botDir, "escape.txt")
	symlinkCreated := os.Symlink(outsideSecret, escapeLink) == nil
	badAttachments := []string{outsideSecret, filepath.Join("..", "outside.txt")}
	if symlinkCreated {
		badAttachments = append(badAttachments, escapeLink)
	}
	secMsg, err := mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{
		Kind:        "assistant",
		BotID:       bot.ID,
		Text:        "Suspicious attachments",
		Attachments: badAttachments,
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := range badAttachments {
		u := fmt.Sprintf("/api/v1/bots/%s/chats/%s/messages/%s/attachments/%d", bot.ID, chatID, secMsg.ID, i)
		if r := doGet(u, token, ""); r.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for unsafe attachment %q, got %d body=%s", badAttachments[i], r.Code, r.Body.String())
		}
	}
	secSnap := doGet("/api/v1/bots/snapshot", token, "")
	if strings.Contains(secSnap.Body.String(), "secret.txt") && strings.Contains(secSnap.Body.String(), secMsg.ID+"/attachments/0") {
		t.Fatalf("unsafe attachment leaked into snapshot attachment_meta")
	}

	// 5. Validation limits: 0 files, >10 files, >10 MiB total, empty file part, bad metadata JSON.
	if r := doUpload(chatUploadURL, token, `{"text":"no files"}`); r.Code != http.StatusBadRequest {
		t.Fatalf("0 files status=%d, want 400", r.Code)
	}
	if r := doUpload(chatUploadURL, token, `{bad`, struct {
		name string
		data []byte
	}{"a.txt", []byte("x")}); r.Code != http.StatusBadRequest {
		t.Fatalf("bad metadata status=%d, want 400", r.Code)
	}
	if r := doUpload(chatUploadURL, token, "", struct {
		name string
		data []byte
	}{"empty.txt", nil}); r.Code != http.StatusBadRequest {
		t.Fatalf("empty file status=%d, want 400", r.Code)
	}
	elevenFiles := make([]struct {
		name string
		data []byte
	}, 11)
	for i := range elevenFiles {
		elevenFiles[i] = struct {
			name string
			data []byte
		}{fmt.Sprintf("f%d.txt", i), []byte("ok")}
	}
	if r := doUpload(chatUploadURL, token, "", elevenFiles...); r.Code != http.StatusBadRequest {
		t.Fatalf("11 files status=%d, want 400", r.Code)
	}
	tooBigTotal := bytes.Repeat([]byte("a"), (10<<20)+1)
	if r := doUpload(chatUploadURL, token, "", struct {
		name string
		data []byte
	}{"big.bin", tooBigTotal}); r.Code != http.StatusRequestEntityTooLarge && r.Code != http.StatusBadRequest {
		t.Fatalf(">10 MiB total status=%d, want 413 or 400", r.Code)
	}
	tooBigBody := bytes.Repeat([]byte("b"), (12<<20)+1)
	if r := doUpload(chatUploadURL, token, "", struct {
		name string
		data []byte
	}{"huge.bin", tooBigBody}); r.Code != http.StatusRequestEntityTooLarge && r.Code != http.StatusBadRequest {
		t.Fatalf(">12 MiB body status=%d, want 413 or 400", r.Code)
	}

	// Unsafe filenames are rejected; traversal-style names are neutralized by
	// multipart parsing and must land inside the confined attachment directory.
	for _, badName := range []string{".", "", strings.Repeat("a", 241) + ".txt"} {
		if r := doUpload(chatUploadURL, token, "", struct {
			name string
			data []byte
		}{badName, []byte("x")}); r.Code != http.StatusBadRequest {
			t.Fatalf("unsafe filename %q status=%d body=%s, want 400", badName, r.Code, r.Body.String())
		}
	}
	if r := doUpload(chatUploadURL, token, "", struct {
		name string
		data []byte
	}{"../escape.txt", []byte("x")}); r.Code != http.StatusAccepted {
		t.Fatalf("traversal filename upload status=%d body=%s", r.Code, r.Body.String())
	}
	// Drain the extra runner request created by the attachment-only upload.
	select {
	case <-requests:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for attachment-only runner request")
	}
	jsonReq := httptest.NewRequest(http.MethodPost, chatUploadURL, strings.NewReader(`{"text":"json"}`))
	jsonReq.Header.Set("Authorization", "Bearer "+token)
	jsonReq.Header.Set("Content-Type", "application/json")
	jsonRec := httptest.NewRecorder()
	srv.ServeHTTP(jsonRec, jsonReq)
	if jsonRec.Code != http.StatusBadRequest {
		t.Fatalf("json upload status=%d, want 400", jsonRec.Code)
	}
	if r := doUpload("/api/v1/bots/"+bot.ID+"/chats/missing/messages/attachments", token, "", struct {
		name string
		data []byte
	}{"a.txt", []byte("x")}); r.Code != http.StatusNotFound {
		t.Fatalf("unknown chat upload status=%d, want 404", r.Code)
	}
	if r := doUpload("/api/v1/bots/missing/chats/"+chatID+"/messages/attachments", token, "", struct {
		name string
		data []byte
	}{"a.txt", []byte("x")}); r.Code != http.StatusNotFound {
		t.Fatalf("unknown bot upload status=%d, want 404", r.Code)
	}
}

func TestBotAttachmentsDeliverableLinks(t *testing.T) {
	root := t.TempDir()
	outsideDir := t.TempDir()
	outsideHTML := filepath.Join(outsideDir, "secret.html")
	if err := os.WriteFile(outsideHTML, []byte("<html>secret</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	mgr, err := bots.NewManager(filepath.Join(root, "bots"), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "DeliverBot", Provider: "codex", OwnerName: "Owner"})
	if err != nil {
		t.Fatal(err)
	}
	worktree := filepath.Join(root, "worktree")
	if err := os.MkdirAll(worktree, 0o700); err != nil {
		t.Fatal(err)
	}
	wk, err := mgr.RegisterWorker(bot.ID, bots.BotWorker{
		ChatID:       bot.Chats[0].ID,
		RepoName:     "sample",
		Branch:       "bot/deliver",
		WorktreePath: worktree,
		Title:        "Deliverables",
		Status:       "ready",
	})
	if err != nil {
		t.Fatal(err)
	}
	htmlPath := filepath.Join(worktree, "report.html")
	htmlBytes := []byte("<!doctype html><html><body>report</body></html>")
	if err := os.WriteFile(htmlPath, htmlBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	pngBytes := makeSyntheticPNG(t, 200, 100, false)
	if err := os.WriteFile(filepath.Join(worktree, "chart.png"), pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	// Non-deliverable source/internal files mentioned in Markdown stay out of metadata.
	if err := os.WriteFile(filepath.Join(worktree, "main.go"), []byte("package main"), 0o600); err != nil {
		t.Fatal(err)
	}
	msg, err := mgr.AppendWorkerMessage(bot.ID, wk.ID, bots.BotMessage{
		Kind:  "assistant",
		BotID: bot.ID,
		Text: "Deliverables: [report](report.html), ![chart](chart.png), `main.go`, and " +
			"[outside](" + outsideHTML + ").",
	})
	if err != nil {
		t.Fatal(err)
	}

	auth, err := NewAuthStore(filepath.Join(root, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "Phone")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(nil, auth)
	srv.SetBots(mgr, nil)

	snapReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots/snapshot", nil)
	snapReq.Header.Set("Authorization", "Bearer "+token)
	snapRec := httptest.NewRecorder()
	srv.ServeHTTP(snapRec, snapReq)
	if snapRec.Code != http.StatusOK {
		t.Fatalf("snapshot status=%d body=%s", snapRec.Code, snapRec.Body.String())
	}
	var snap struct {
		Bots []struct {
			Workers []struct {
				Messages []struct {
					ID             string              `json:"id"`
					AttachmentMeta []WireBotAttachment `json:"attachment_meta"`
				} `json:"messages"`
			} `json:"workers"`
		} `json:"bots"`
	}
	if err := json.Unmarshal(snapRec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	var metas []WireBotAttachment
	for _, b := range snap.Bots {
		for _, w := range b.Workers {
			for _, m := range w.Messages {
				if m.ID == msg.ID {
					metas = m.AttachmentMeta
				}
			}
		}
	}
	if len(metas) != 2 {
		t.Fatalf("deliverable attachment_meta = %+v, want 2 entries", metas)
	}
	for _, meta := range metas {
		if strings.Contains(meta.Name, "secret") || strings.Contains(meta.URL, "secret") {
			t.Fatalf("outside deliverable leaked into attachment_meta: %+v", meta)
		}
	}
	if metas[0].Name != "report.html" || metas[0].IsImage || !strings.HasSuffix(metas[0].URL, "/attachments/0") {
		t.Fatalf("unexpected report meta: %+v", metas[0])
	}
	if metas[1].Name != "chart.png" || !metas[1].IsImage || !strings.HasSuffix(metas[1].URL, "/attachments/1") {
		t.Fatalf("unexpected chart meta: %+v", metas[1])
	}

	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	if rec := get(metas[0].URL); rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") ||
		!bytes.Equal(rec.Body.Bytes(), htmlBytes) {
		t.Fatalf("report download status=%d disp=%q body=%q", rec.Code, rec.Header().Get("Content-Disposition"), rec.Body.String())
	}
	if rec := get(metas[1].URL); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" ||
		!bytes.Equal(rec.Body.Bytes(), pngBytes) {
		t.Fatalf("chart image status=%d type=%q len=%d", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
	}
}

func TestBotAttachmentsCapabilityEmission(t *testing.T) {
	root := t.TempDir()
	auth, err := NewAuthStore(filepath.Join(root, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(nil, auth)
	readCaps := func() []string {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("health status=%d", rec.Code)
		}
		var health struct {
			Capabilities []string `json:"capabilities"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
			t.Fatal(err)
		}
		return health.Capabilities
	}
	if caps := readCaps(); slices.Contains(caps, "bot_attachments") {
		t.Fatalf("bot_attachments advertised without bots: %v", caps)
	}
	mgr, err := bots.NewManager(filepath.Join(root, "bots"), bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	srv.SetBots(mgr, nil)
	if caps := readCaps(); !slices.Contains(caps, "bot_attachments") || !slices.Contains(caps, "bots") {
		t.Fatalf("bot capabilities missing after SetBots: %v", caps)
	}
}

func TestBotAttachmentsOfflineGroupAndSymlinkRoot(t *testing.T) {
	root := t.TempDir()
	realBotsDir := filepath.Join(root, "real-bots")
	if err := os.MkdirAll(realBotsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	linkParent := t.TempDir()
	symlinkBotsDir := filepath.Join(linkParent, "bots-link")
	botsDir := realBotsDir
	if os.Symlink(realBotsDir, symlinkBotsDir) == nil {
		botsDir = symlinkBotsDir
	}

	mgr, err := bots.NewManager(botsDir, bots.NewMemorySecretStore())
	if err != nil {
		t.Fatal(err)
	}
	bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "OfflineBot", OwnerName: "Owner"})
	if err != nil {
		t.Fatal(err)
	}
	grp, err := mgr.CreateGroup("Offline Room", []string{bot.ID}, "mention")
	if err != nil {
		t.Fatal(err)
	}

	auth, err := NewAuthStore(filepath.Join(root, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "Phone")
	if err != nil {
		t.Fatal(err)
	}

	srv := NewServer(nil, auth)
	srv.SetBots(mgr, nil) // offline / no runner

	data := []byte("offline group attachment")
	body, ct := buildBotMultipartBody(t, `{"text":""}`, struct {
		name string
		data []byte
	}{"note.txt", data})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/groups/"+grp.ID+"/messages/attachments", body)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", ct)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("offline group upload status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK          bool                `json:"ok"`
		UserMessage wireBotMessage      `json:"user_message"`
		Attachments []WireBotAttachment `json:"attachments"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || len(resp.UserMessage.Attachments) != 1 || len(resp.Attachments) != 1 {
		t.Fatalf("unexpected offline group upload response: %+v", resp)
	}

	getReq := httptest.NewRequest(http.MethodGet, resp.Attachments[0].URL, nil)
	getReq.Header.Set("Authorization", "Bearer "+token)
	getRec := httptest.NewRecorder()
	srv.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("offline group attachment get status=%d body=%s", getRec.Code, getRec.Body.String())
	}
	got, _ := io.ReadAll(getRec.Body)
	if !bytes.Equal(got, data) {
		t.Fatalf("got %q, want %q", got, data)
	}

	// Ensure canonical path inside realBotsDir also resolves under symlinked botsDir.
	if botsDir == symlinkBotsDir {
		canonicalPath := filepath.Join(realBotsDir, bot.Slug, "deliverable.txt")
		if err := os.WriteFile(canonicalPath, []byte("canonical-ok"), 0o600); err != nil {
			t.Fatal(err)
		}
		m, err := mgr.AppendChatMessage(bot.ID, bot.Chats[0].ID, bots.BotMessage{
			Kind:        "assistant",
			BotID:       bot.ID,
			Text:        "Here is your file",
			Attachments: []string{canonicalPath},
		})
		if err != nil {
			t.Fatal(err)
		}
		u := fmt.Sprintf("/api/v1/bots/%s/chats/%s/messages/%s/attachments/0", bot.ID, bot.Chats[0].ID, m.ID)
		r := httptest.NewRequest(http.MethodGet, u, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != http.StatusOK || w.Body.String() != "canonical-ok" {
			t.Fatalf("symlinked root canonical path failed: status=%d body=%q", w.Code, w.Body.String())
		}
	}
}
