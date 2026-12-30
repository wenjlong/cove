package remote

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"cove/internal/core"
	"cove/internal/harness"
)

func makeSyntheticPNG(t *testing.T, w, h int, transparent bool) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			a := uint8(255)
			if transparent && x < w/4 {
				a = 120
			}
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8((x * 255) / max(1, w)),
				G: uint8((y * 255) / max(1, h)),
				B: uint8(((x + y) * 127) / max(1, w+h)),
				A: a,
			})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestMessageImageDimensionsThumbnailsAndETag(t *testing.T) {
	dir := t.TempDir()
	opaquePNG := makeSyntheticPNG(t, 2400, 1200, false)
	alphaPNG := makeSyntheticPNG(t, 600, 900, true)
	tinyPNG := makeSyntheticPNG(t, 64, 64, false)

	if err := os.WriteFile(filepath.Join(dir, "opaque.png"), opaquePNG, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "alpha.png"), alphaPNG, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tiny.png"), tinyPNG, 0600); err != nil {
		t.Fatal(err)
	}

	auth, err := NewAuthStore(filepath.Join(dir, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "Synthetic Phone")
	if err != nil {
		t.Fatal(err)
	}
	server := NewServer(imageThreadBackend{thread: core.Thread{
		ID:           "thread",
		WorktreePath: dir,
		Messages: []core.Message{
			{
				ID:   "m1",
				Role: "assistant",
				Text: "![Opaque](opaque.png)\n![Alpha](alpha.png)\n![Tiny](tiny.png)",
			},
		},
	}}, auth)

	doGet := func(path string, ifNoneMatch string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		return rec
	}

	detail := doGet("/api/v1/threads/thread", "")
	if detail.Code != http.StatusOK {
		t.Fatalf("thread detail status = %d", detail.Code)
	}
	var thread core.Thread
	if err := json.Unmarshal(detail.Body.Bytes(), &thread); err != nil {
		t.Fatal(err)
	}
	imgs := thread.Messages[0].Images
	if len(imgs) != 3 {
		t.Fatalf("expected 3 images, got %d", len(imgs))
	}
	if imgs[0].Width != 2400 || imgs[0].Height != 1200 {
		t.Fatalf("opaque dimensions = %dx%d, want 2400x1200", imgs[0].Width, imgs[0].Height)
	}
	if imgs[1].Width != 600 || imgs[1].Height != 900 {
		t.Fatalf("alpha dimensions = %dx%d, want 600x900", imgs[1].Width, imgs[1].Height)
	}
	if imgs[2].Width != 64 || imgs[2].Height != 64 {
		t.Fatalf("tiny dimensions = %dx%d, want 64x64", imgs[2].Width, imgs[2].Height)
	}

	opaqueURL := "/api/v1/threads/thread/messages/m1/images/" + imgs[0].ID + "?w=640"
	thumb := doGet(opaqueURL, "")
	if thumb.Code != http.StatusOK {
		t.Fatalf("opaque thumb status = %d", thumb.Code)
	}
	if ct := thumb.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("opaque thumb Content-Type = %q, want image/jpeg", ct)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(thumb.Body.Bytes()))
	if err != nil {
		t.Fatalf("decode thumb config: %v", err)
	}
	if cfg.Width != 640 || cfg.Height != 320 {
		t.Fatalf("thumb size = %dx%d, want 640x320", cfg.Width, cfg.Height)
	}
	if thumb.Body.Len() >= len(opaquePNG) {
		t.Fatalf("expected thumbnail (%d bytes) smaller than original (%d bytes)", thumb.Body.Len(), len(opaquePNG))
	}
	etag := thumb.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag header on image response")
	}
	notMod := doGet(opaqueURL, etag)
	if notMod.Code != http.StatusNotModified || notMod.Body.Len() != 0 {
		t.Fatalf("conditional GET status=%d body=%d, want 304 empty", notMod.Code, notMod.Body.Len())
	}

	alphaURL := "/api/v1/threads/thread/messages/m1/images/" + imgs[1].ID + "?w=400"
	alphaThumb := doGet(alphaURL, "")
	if alphaThumb.Code != http.StatusOK || alphaThumb.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("alpha thumb status=%d type=%q", alphaThumb.Code, alphaThumb.Header().Get("Content-Type"))
	}
	alphaCfg, _, err := image.DecodeConfig(bytes.NewReader(alphaThumb.Body.Bytes()))
	if err != nil {
		t.Fatalf("decode alpha thumb config: %v", err)
	}
	if alphaCfg.Height != 400 || alphaCfg.Width < 266 || alphaCfg.Width > 268 {
		t.Fatalf("alpha thumb size = %dx%d, want ~267x400", alphaCfg.Width, alphaCfg.Height)
	}

	tinyURL := "/api/v1/threads/thread/messages/m1/images/" + imgs[2].ID + "?w=1080"
	tinyResp := doGet(tinyURL, "")
	if tinyResp.Code != http.StatusOK || !bytes.Equal(tinyResp.Body.Bytes(), tinyPNG) {
		t.Fatalf("tiny image was unexpectedly modified: status=%d len=%d", tinyResp.Code, tinyResp.Body.Len())
	}
}

func TestMultipartAttachmentUpload(t *testing.T) {
	root := t.TempDir()
	requests := make(chan harness.TurnRequest, 1)
	engine, err := core.NewEngine(core.Options{Harnesses: remoteScriptedRegistry(requests),
		PrefsPath: filepath.Join(root, "prefs.json"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()

	thread, err := engine.CreateThread(t.Context(), core.CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	auth, err := NewAuthStore(filepath.Join(root, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "Synthetic Phone")
	if err != nil {
		t.Fatal(err)
	}
	handler := NewServer(engine, auth)
	samplePNG := makeSyntheticPNG(t, 320, 180, false)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	metaPart, err := writer.CreateFormField("metadata")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = metaPart.Write([]byte(`{"text":"Inspect this","attached_summary":"[shot.png] · [note.txt]","permission_mode":"ask"}`))
	imgPart, err := writer.CreateFormFile("file", "shot.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = imgPart.Write(samplePNG)
	txtPart, err := writer.CreateFormFile("file", "note.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = txtPart.Write([]byte("synthetic note"))
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/threads/"+thread.ID+"/messages/attachments", &body)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("multipart upload status=%d body=%s", rec.Code, rec.Body.String())
	}

	select {
	case runReq := <-requests:
		var imagePath, filePath string
		for _, attachment := range runReq.Attachments {
			switch attachment.Kind {
			case harness.AttachmentImage:
				imagePath = attachment.Path
			case harness.AttachmentFile:
				filePath = attachment.Path
			}
		}
		if imagePath == "" || filePath == "" {
			t.Fatalf("unexpected staged attachments: %+v", runReq.Attachments)
		}
		gotPNG, err := os.ReadFile(imagePath)
		if err != nil || !bytes.Equal(gotPNG, samplePNG) {
			t.Fatalf("staged image mismatch: err=%v len=%d", err, len(gotPNG))
		}
		gotTxt, err := os.ReadFile(filePath)
		if err != nil || string(gotTxt) != "synthetic note" {
			t.Fatalf("staged file mismatch: %q, %v", gotTxt, err)
		}
	default:
		t.Fatal("adapter did not receive multipart turn")
	}

	detailReq := httptest.NewRequest(http.MethodGet, "/api/v1/threads/"+thread.ID, nil)
	detailReq.Header.Set("Authorization", "Bearer "+token)
	detailRec := httptest.NewRecorder()
	handler.ServeHTTP(detailRec, detailReq)
	var gotThread core.Thread
	if err := json.Unmarshal(detailRec.Body.Bytes(), &gotThread); err != nil {
		t.Fatal(err)
	}
	if len(gotThread.Messages) == 0 || len(gotThread.Messages[0].Images) != 1 {
		t.Fatalf("expected 1 uploaded image in transcript: %+v", gotThread.Messages)
	}
	if gotThread.Messages[0].Images[0].Width != 320 || gotThread.Messages[0].Images[0].Height != 180 {
		t.Fatalf("uploaded image dimensions = %dx%d, want 320x180",
			gotThread.Messages[0].Images[0].Width, gotThread.Messages[0].Images[0].Height)
	}
}
