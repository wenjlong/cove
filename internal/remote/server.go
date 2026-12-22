package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/core"
	"cove/internal/git"
)

// Server exposes Cove's workspace backend over authenticated REST and SSE endpoints.
type Server struct {
	host         core.HostInfo
	workspace    http.Handler
	engine       WorkspaceBackend
	auth         *AuthStore
	bots         *botsHub
	terminals    *TerminalManager
	control      *controlTracker
	pairLimiter  *pairRateLimiter
	thumbs       *imageThumbnailCache
	apnsEnabled  bool
	eventSeq     func() uint64
	publishEvent func(kind string, payload any)
	handler      http.Handler
}

// SetAPNSEnabled records whether direct APNs push delivery is configured on this host.
func (s *Server) SetAPNSEnabled(enabled bool) {
	s.apnsEnabled = enabled
}

func (s *Server) capabilities() []string {
	caps := []string{"files", "pr", "review_notes", "service_tier"}
	if s.bots != nil && s.bots.mgr != nil {
		caps = append(caps, "bots", "bot_attachments")
	}
	if s.terminals != nil {
		caps = append(caps, "terminals")
	}
	if s.apnsEnabled {
		caps = append(caps, "push_apns")
	}
	slices.Sort(caps)
	return caps
}

// SetTerminals attaches a host-level TerminalManager (typically owned by resident
// so interactive remote shells survive desktop attach/detach transitions).
func (s *Server) SetTerminals(tm *TerminalManager) {
	s.terminals = tm
}

// Terminals returns the active TerminalManager for this server.
func (s *Server) Terminals() *TerminalManager {
	return s.terminals
}

func (s *Server) setControlTracker(ct *controlTracker) {
	if ct != nil {
		s.control = ct
	}
}

// SetBots attaches a Bots runtime manager and CLI runner so authenticated
// remote desktop clients can view, chat with, and administer this host's Bots.
func (s *Server) SetBots(mgr *bots.Manager, runner agent.Runner) {
	if mgr == nil {
		s.bots = nil
		return
	}
	s.bots = newBotsHub(mgr, runner)
}

func (s *Server) setBotsHub(h *botsHub) {
	s.bots = h
}

// NewServer constructs an HTTP handler wiring /api/v1/* to backend and auth.
func NewServer(engine WorkspaceBackend, auth *AuthStore) *Server {
	s := &Server{
		engine:      engine,
		auth:        auth,
		control:     newControlTracker(),
		pairLimiter: newPairRateLimiter(),
		thumbs:      newImageThumbnailCache(thumbnailCacheMaxBytes, thumbnailCacheMaxEntries),
	}
	tm := NewTerminalManager()
	tm.ResolveCommand = s.resolveTerminalCommand
	s.terminals = tm

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	mux.HandleFunc("POST /api/v1/pair", s.handlePair)
	mux.HandleFunc("GET /api/v1/auth/me", s.requireAuth(s.handleAuthMe))

	s.workspaceRoutes(mux, func(next authedHandler) http.HandlerFunc {
		return s.requireAuth(func(w http.ResponseWriter, r *http.Request, dev PairedDevice) {
			if !s.checkRouteScope(w, r, dev) {
				return
			}
			if !s.checkThreadControl(w, r, dev) {
				return
			}
			if s.workspace != nil {
				s.workspace.ServeHTTP(w, r)
				return
			}
			next(w, r, dev)
		})
	})

	// Multi-client thread control leases (daemon-resident across attach/detach).
	mux.HandleFunc("GET /api/v1/control", s.requireAuth(s.handleListControls))
	mux.HandleFunc("POST /api/v1/threads/{id}/control", s.requireAuth(s.handleTakeThreadControl))
	mux.HandleFunc("DELETE /api/v1/threads/{id}/control", s.requireAuth(s.handleReleaseThreadControl))

	// Interactive PTY terminals (gated by ScopeTerminal).
	mux.HandleFunc("GET /api/v1/terminals", s.requireScope(ScopeTerminal, s.handleListTerminals))
	mux.HandleFunc("POST /api/v1/terminals", s.requireScope(ScopeTerminal, s.handleCreateTerminal))
	mux.HandleFunc("DELETE /api/v1/terminals/{id}", s.requireScope(ScopeTerminal, s.handleDeleteTerminal))
	mux.HandleFunc("POST /api/v1/terminals/{id}/control", s.requireScope(ScopeTerminal, s.handleTerminalTakeControl))
	mux.HandleFunc("GET /api/v1/terminals/{id}/ws", s.requireScope(ScopeTerminal, s.handleTerminalWS))

	mux.HandleFunc("POST /api/v1/devices/push-tokens", s.requireAuth(s.handleRegisterPushTokens))
	mux.HandleFunc("GET /api/v1/devices", s.requireAuth(s.handleListDevices))
	mux.HandleFunc("PATCH /api/v1/devices/{id}/scopes", s.requireScope(ScopeAdmin, s.handleUpdateDeviceScopes))
	mux.HandleFunc("DELETE /api/v1/devices/{id}", s.requireAuth(s.handleRevokeDevice))
	s.registerBotsRoutes(mux)

	s.handler = mux
	return s
}

func (s *Server) workspaceRoutes(mux *http.ServeMux, wrap func(authedHandler) http.HandlerFunc) {
	mux.HandleFunc("GET /api/v1/snapshot", wrap(s.handleSnapshot))
	mux.HandleFunc("GET /api/v1/events", wrap(s.handleEventsSSE))
	mux.HandleFunc("GET /api/v1/fs/list", wrap(s.handleListDir))
	mux.HandleFunc("POST /api/v1/repos", wrap(s.handleRegisterRepo))
	mux.HandleFunc("DELETE /api/v1/repos/{id}", wrap(s.handleRemoveRepo))
	mux.HandleFunc("GET /api/v1/repos/{id}/worktrees", wrap(s.handleListWorktrees))
	mux.HandleFunc("POST /api/v1/threads", wrap(s.handleCreateThread))
	mux.HandleFunc("GET /api/v1/threads/{id}", wrap(s.handleGetThread))
	mux.HandleFunc("PATCH /api/v1/threads/{id}", wrap(s.handleUpdateThread))
	mux.HandleFunc("PUT /api/v1/threads/{id}/unread", wrap(s.handleUpdateThread))
	mux.HandleFunc("DELETE /api/v1/threads/{id}", wrap(s.handleDeleteThread))
	mux.HandleFunc("GET /api/v1/threads/{id}/worktree/inspect", wrap(s.handleInspectWorktreeRemoval))
	mux.HandleFunc("GET /api/v1/threads/{id}/messages/{message}/images/{image}", wrap(s.handleMessageImage))
	mux.HandleFunc("GET /api/v1/threads/{id}/messages/{message}/files/{file}", wrap(s.handleMessageFile))
	mux.HandleFunc("GET /api/v1/threads/{id}/diff", wrap(s.handleGetThreadDiff))
	mux.HandleFunc("GET /api/v1/threads/{id}/files", wrap(s.handleListThreadFiles))
	mux.HandleFunc("GET /api/v1/threads/{id}/file", wrap(s.handleReadThreadFile))
	mux.HandleFunc("PUT /api/v1/threads/{id}/file", wrap(s.handleWriteThreadFile))
	mux.HandleFunc("POST /api/v1/threads/{id}/review-notes", wrap(s.handleUpsertReviewNote))
	mux.HandleFunc("DELETE /api/v1/threads/{id}/review-notes/{note}", wrap(s.handleDeleteReviewNote))
	mux.HandleFunc("GET /api/v1/threads/{id}/pr", wrap(s.handleGetThreadPR))
	mux.HandleFunc("POST /api/v1/threads/{id}/pr/refresh", wrap(s.handleRefreshThreadPR))
	mux.HandleFunc("GET /api/v1/threads/{id}/pr/runs/{run}/logs", wrap(s.handlePRRunLogs))
	mux.HandleFunc("POST /api/v1/threads/{id}/pr/runs/{run}/rerun", wrap(s.handlePRRunRerun))
	mux.HandleFunc("POST /api/v1/threads/{id}/messages", wrap(s.handleSendMessage))
	mux.HandleFunc("POST /api/v1/threads/{id}/messages/attachments", wrap(s.handleSendAttachmentMessage))
	mux.HandleFunc("POST /api/v1/threads/{id}/queue/{message}/{action}", wrap(s.handleQueueAction))
	mux.HandleFunc("POST /api/v1/threads/{id}/cancel", wrap(s.handleCancelThread))
	mux.HandleFunc("POST /api/v1/threads/{id}/git/commit", wrap(s.handleCommitAndPush))
	mux.HandleFunc("POST /api/v1/threads/{id}/git/pr", wrap(s.handleCreatePR))
	mux.HandleFunc("POST /api/v1/threads/{id}/questions/{question}", wrap(s.handleAnswerQuestion))
	mux.HandleFunc("POST /api/v1/approvals/{id}", wrap(s.handleResolveApproval))
	mux.HandleFunc("GET /api/v1/host/settings", wrap(s.handleGetHostSettings))
	mux.HandleFunc("PATCH /api/v1/host/settings", wrap(s.handleUpdateHostSettings))
	mux.HandleFunc("GET /api/v1/host/agents", wrap(s.handleGetHostAgents))
	mux.HandleFunc("POST /api/v1/host/agents/{id}/action", wrap(s.handleHostAgentAction))
	mux.HandleFunc("GET /api/v1/host/quota", wrap(s.handleGetHostQuota))
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

type authedHandler func(w http.ResponseWriter, r *http.Request, dev PairedDevice)

func (s *Server) requireAuth(next authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := extractBearerToken(r)
		dev, err := s.auth.Authenticate(token)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next(w, r, dev)
	}
}

func extractBearerToken(r *http.Request) string {
	hdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(hdr), "bearer ") {
		return strings.TrimSpace(hdr[7:])
	}
	// Restrict query-string tokens strictly to SSE and WebSocket upgrade routes
	// where custom Authorization headers are unavailable in browser/EventSource clients.
	if allowsQueryToken(r) {
		if q := strings.TrimSpace(r.URL.Query().Get("token")); q != "" {
			return q
		}
	}
	return ""
}

func allowsQueryToken(r *http.Request) bool {
	if r == nil || r.Method != http.MethodGet || r.URL == nil {
		return false
	}
	p := r.URL.Path
	if p == "/api/v1/events" || p == "/api/v1/bots/events" {
		return true
	}
	return strings.HasPrefix(p, "/api/v1/terminals/") && strings.HasSuffix(p, "/ws")
}

func (s *Server) identity() (core.HostInfo, uint64) {
	var host core.HostInfo
	var seq uint64
	if s.workspace != nil || s.engine == nil {
		host = s.host
		if s.eventSeq != nil {
			seq = s.eventSeq()
		}
	} else {
		snap := s.engine.Snapshot()
		host = snap.Host
		seq = snap.EventSeq
	}
	host.Capabilities = s.capabilities()
	return host, seq
}

func (s *Server) publishControlChanged(threadID string) {
	payload := map[string]string{"thread_id": threadID}
	if s.engine != nil && s.engine.Bus() != nil {
		s.engine.Bus().Publish("control.changed", payload)
		return
	}
	if s.publishEvent != nil {
		s.publishEvent("control.changed", payload)
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	host, seq := s.identity()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"host_name":      host.Name,
		"tailscale_host": host.TailscaleHost,
		"version":        host.Version,
		"event_seq":      seq,
		"capabilities":   host.Capabilities,
		"time":           time.Now().UTC(),
	})
}

func (s *Server) handlePair(w http.ResponseWriter, r *http.Request) {
	clientKey := pairClientKey(r)
	if s.pairLimiter != nil {
		if ok, retryAfter := s.pairLimiter.allow(clientKey); !ok {
			secs := max(1, int(retryAfter.Round(time.Second)/time.Second))
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			writeJSON(w, http.StatusTooManyRequests, map[string]any{
				"error":       "too many pairing attempts",
				"code":        "rate_limited",
				"retry_after": secs,
			})
			return
		}
	}
	var body struct {
		Code       string `json:"code"`
		DeviceName string `json:"device_name"`
		ClientID   string `json:"client_id"`
		Kind       string `json:"kind"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		if s.pairLimiter != nil {
			s.pairLimiter.recordFailure(clientKey)
		}
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	dev, token, err := s.auth.ExchangePairingCodeWithKind(body.Code, body.DeviceName, body.ClientID, body.Kind)
	if err == ErrInvalidPairCode {
		if s.pairLimiter != nil {
			s.pairLimiter.recordFailure(clientKey)
		}
		writeJSONError(w, http.StatusUnauthorized, err.Error())
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "could not save pairing")
		return
	}
	host, _ := s.identity()
	writeJSON(w, http.StatusOK, map[string]any{
		"device_id":   dev.ID,
		"device_name": dev.Name,
		"kind":        dev.Kind,
		"scopes":      dev.Scopes,
		"token":       token,
		"host":        host,
	})
}

func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	if r.URL.Query().Get("refresh") == "1" {
		s.engine.RefreshAllThreadDiffs(r.Context())
	}
	snap := s.engine.Snapshot()
	snap.Host.Capabilities = s.capabilities()
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleListDir(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	listing, err := s.engine.ListDirectory(r.URL.Query().Get("path"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, listing)
}

func (s *Server) handleRegisterRepo(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	var body struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(w, r, &body); err != nil || strings.TrimSpace(body.Path) == "" {
		writeJSONError(w, http.StatusBadRequest, "path is required")
		return
	}
	repo, err := s.engine.RegisterRepo(r.Context(), body.Path)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, repo)
}

func (s *Server) handleCreateThread(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	var in core.CreateThreadInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	th, err := s.engine.CreateThread(r.Context(), in)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, core.ErrRepoNotFound) {
			status = http.StatusNotFound
		}
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, th)
}

func (s *Server) handleGetThread(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	id := r.PathValue("id")
	th, err := s.engine.ThreadByID(id)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	th.Messages = slices.Clone(th.Messages)
	for i := range th.Messages {
		message := &th.Messages[i]
		message.Images = nil
		for _, image := range messageImages(th, *message) {
			populateImageDimensions(&image)
			message.Images = append(message.Images, image.MessageImage)
		}
		message.Files = nil
		for _, file := range messageFiles(th, *message) {
			message.Files = append(message.Files, file.MessageFile)
		}
	}
	writeJSON(w, http.StatusOK, th)
}

func (s *Server) handleUpdateThread(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	id := r.PathValue("id")
	var in core.UpdateThreadInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if r.Method == http.MethodPut && in.Unread == nil {
		writeJSONError(w, http.StatusBadRequest, "missing unread")
		return
	}
	th, err := s.engine.UpdateThread(r.Context(), id, in)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, core.ErrThreadNotFound) {
			status = http.StatusNotFound
		}
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, th)
}

func (s *Server) handleDeleteThread(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	id := r.PathValue("id")
	query := r.URL.Query()
	removeWT := query.Get("remove_worktree") == "1"
	discardIgnored := removeWT && query.Get("discard_ignored") == "1"
	if err := s.engine.DeleteThread(r.Context(), id, removeWT, discardIgnored); err != nil {
		var ignored *git.WorktreeIgnoredError
		if errors.As(err, &ignored) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "ignored_paths": ignored.Count})
			return
		}
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, core.ErrThreadNotFound):
			status = http.StatusNotFound
		case errors.Is(err, core.ErrWorktreeBusy), errors.Is(err, git.ErrWorktreeDirty), errors.Is(err, git.ErrDetachedWorktree):
			status = http.StatusConflict
		}
		writeJSONError(w, status, err.Error())
		return
	}
	if s.control != nil {
		s.control.ClearThread(id)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleGetThreadDiff(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	id := r.PathValue("id")
	file := strings.TrimSpace(r.URL.Query().Get("file"))
	if file == "" {
		diffs, err := s.engine.RefreshThreadDiffs(r.Context(), id)
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, core.ErrThreadNotFound) {
				status = http.StatusNotFound
			}
			writeJSONError(w, status, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"files": diffs})
		return
	}
	df, err := s.engine.ThreadFileDiff(r.Context(), id, file)
	if err != nil {
		status := http.StatusNotFound
		if errors.Is(err, core.ErrInvalidFilePath) {
			status = http.StatusBadRequest
		}
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, df)
}

func (s *Server) handleSendMessage(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	id := r.PathValue("id")
	var in core.SendMessageInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if len(in.Attachments) != 0 {
		writeJSONError(w, http.StatusBadRequest, "use the attachment message endpoint")
		return
	}
	s.sendMessage(w, r, id, in)
}

func (s *Server) handleSendAttachmentMessage(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	defer r.Body.Close()
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if strings.EqualFold(mediaType, "multipart/form-data") {
		in, err := decodeMultipartAttachmentMessage(w, r)
		if err != nil || len(in.Attachments) == 0 {
			writeJSONError(w, http.StatusBadRequest, "invalid attachment message")
			return
		}
		s.sendMessage(w, r, r.PathValue("id"), in)
		return
	}
	// Legacy JSON+Base64 path retained for older mobile clients.
	// Allow base64 overhead and room for JSON metadata while bounding allocation.
	body := http.MaxBytesReader(w, r.Body, 15<<20)
	var in core.SendMessageInput
	decoder := json.NewDecoder(body)
	if err := decoder.Decode(&in); err != nil || len(in.Attachments) == 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid attachment message")
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeJSONError(w, http.StatusBadRequest, "invalid attachment message")
		return
	}
	s.sendMessage(w, r, r.PathValue("id"), in)
}

const (
	maxMultipartBodyBytes = 12 << 20
	maxMetadataBytes      = 256 << 10
	maxAttachmentCount    = 10
	maxAttachmentBytes    = 10 << 20
)

func readMultipartAttachments(w http.ResponseWriter, r *http.Request) ([]byte, []core.AttachmentUpload, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxMultipartBodyBytes)
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, nil, err
	}
	var metadata []byte
	var uploads []core.AttachmentUpload
	var totalBytes int
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		switch part.FormName() {
		case "metadata":
			raw, readErr := io.ReadAll(io.LimitReader(part, maxMetadataBytes+1))
			_ = part.Close()
			if readErr != nil || len(raw) > maxMetadataBytes {
				return nil, nil, errors.New("metadata too large")
			}
			metadata = raw
		case "file":
			if len(uploads) >= maxAttachmentCount {
				_ = part.Close()
				return nil, nil, errors.New("too many attachments")
			}
			remaining := maxAttachmentBytes - totalBytes
			data, readErr := io.ReadAll(io.LimitReader(part, int64(remaining)+1))
			name := part.FileName()
			_ = part.Close()
			if readErr != nil {
				return nil, nil, readErr
			}
			if len(data) == 0 {
				return nil, nil, errors.New("attachment is empty")
			}
			if len(data) > remaining {
				return nil, nil, errAttachmentTooLarge
			}
			totalBytes += len(data)
			uploads = append(uploads, core.AttachmentUpload{
				Name: name,
				Data: data,
			})
		default:
			_ = part.Close()
		}
	}
	return metadata, uploads, nil
}

var errAttachmentTooLarge = errors.New("attachments exceed 10 MiB limit")

func decodeMultipartAttachmentMessage(w http.ResponseWriter, r *http.Request) (core.SendMessageInput, error) {
	raw, uploads, err := readMultipartAttachments(w, r)
	if err != nil {
		return core.SendMessageInput{}, err
	}
	var in core.SendMessageInput
	if len(raw) > 0 {
		var meta core.SendMessageInput
		if err := json.Unmarshal(raw, &meta); err != nil {
			return core.SendMessageInput{}, err
		}
		in.Text = meta.Text
		in.AttachedSummary = meta.AttachedSummary
		in.QuotedFiles = meta.QuotedFiles
		in.PermissionMode = meta.PermissionMode
	}
	in.Attachments = uploads
	return in, nil
}

func (s *Server) sendMessage(w http.ResponseWriter, r *http.Request, id string, in core.SendMessageInput) {
	msg, err := s.engine.SendMessage(r.Context(), id, in)
	// Once the turn exists, a runner startup error belongs in the transcript. Retrying would duplicate the turn.
	if err != nil && (len(in.Attachments) == 0 || msg.ID == "") {
		status := http.StatusBadRequest
		switch {
		case errors.Is(err, core.ErrThreadNotFound):
			status = http.StatusNotFound
		case errors.Is(err, core.ErrQuestionPending):
			status = http.StatusConflict
		}
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, msg)
}

func (s *Server) handleQueueAction(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	action := r.PathValue("action")
	switch action {
	case "promote", "send", "remove":
	default:
		writeJSONError(w, http.StatusBadRequest, "unknown queue action")
		return
	}

	backend, ok := s.engine.(queueBackend)
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "this host does not support queue actions")
		return
	}
	found, err := backend.UpdateQueue(r.Context(), r.PathValue("id"), r.PathValue("message"), action)
	switch {
	case err != nil:
		writeJSONError(w, http.StatusConflict, err.Error())
	case !found:
		writeJSONError(w, http.StatusNotFound, "queued message no longer exists")
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

func (s *Server) handleCancelThread(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	id := r.PathValue("id")
	if err := s.engine.CancelThread(id); err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAnswerQuestion(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	var in core.AnswerQuestionInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	err := s.engine.AnswerQuestion(r.Context(), r.PathValue("id"), r.PathValue("question"), in)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case errors.Is(err, core.ErrThreadNotFound):
		writeJSONError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, core.ErrQuestionAnswer):
		writeJSONError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, core.ErrQuestionClosed):
		writeJSONError(w, http.StatusConflict, err.Error())
	default:
		writeJSONError(w, http.StatusInternalServerError, err.Error())
	}
}

func (s *Server) handleResolveApproval(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	id := r.PathValue("id")
	var body struct {
		Decision string `json:"decision"` // "approved", "always_allowed", "denied"
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	ap, err := s.engine.ResolveApproval(id, body.Decision)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ap)
}

func (s *Server) handleCommitAndPush(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	id := r.PathValue("id")
	var body struct {
		Message string `json:"message"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	out, err := s.engine.CommitAndPush(r.Context(), id, body.Message)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, core.ErrThreadNotFound) {
			status = http.StatusNotFound
		}
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "output": out})
}

func (s *Server) handleCreatePR(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	id := r.PathValue("id")
	var body struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	pr, err := s.engine.CreatePR(r.Context(), id, body.Title, body.Body)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, core.ErrThreadNotFound) {
			status = http.StatusNotFound
		}
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, pr)
}

func (s *Server) handleRegisterPushTokens(w http.ResponseWriter, r *http.Request, dev PairedDevice) {
	var body struct {
		APNSDeviceToken       string `json:"apns_device_token"`
		LiveActivityPushToken string `json:"live_activity_push_token"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := s.auth.UpdatePushTokens(dev.ID, body.APNSDeviceToken, body.LiveActivityPushToken); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	writeJSON(w, http.StatusOK, map[string]any{"devices": s.auth.ListDevices()})
}

func (s *Server) handleRevokeDevice(w http.ResponseWriter, r *http.Request, dev PairedDevice) {
	id := r.PathValue("id")
	// A non-admin device may only revoke itself; revoking another device requires admin scope.
	if id != dev.ID && !dev.HasScope(ScopeAdmin) {
		writeScopeForbidden(w, ScopeAdmin)
		return
	}
	revoked, err := s.auth.revokeDevice(id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "could not save revocation")
		return
	}
	if !revoked {
		writeJSONError(w, http.StatusNotFound, "device not found")
		return
	}
	if s.terminals != nil {
		s.terminals.KickDevice(id)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleEventsSSE(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	var since uint64
	if raw := strings.TrimSpace(r.URL.Query().Get("since")); raw != "" {
		if v, err := strconv.ParseUint(raw, 10, 64); err == nil {
			since = v
		}
	} else if raw := strings.TrimSpace(r.Header.Get("Last-Event-ID")); raw != "" {
		if v, err := strconv.ParseUint(raw, 10, 64); err == nil {
			since = v
		}
	}

	replay, resync, ch, unsub := s.engine.Bus().Subscribe(since)
	defer unsub()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	// Flush an immediate comment frame so mobile URLSession.bytes resolves HTTP 200
	// headers right away instead of blocking until the first 15s heartbeat.
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	if resync {
		_, _ = fmt.Fprintf(w, "event: resync_required\ndata: {\"latest_seq\":%d}\n\n", s.engine.Bus().Seq())
		flusher.Flush()
	} else {
		for _, ev := range replay {
			writeSSEEvent(w, ev)
		}
		flusher.Flush()
	}

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, open := <-ch:
			if !open {
				return
			}
			writeSSEEvent(w, ev)
			flusher.Flush()
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func writeSSEEvent(w http.ResponseWriter, ev core.Event) {
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.Seq, ev.Kind, raw)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
	return dec.Decode(dst)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

// ServeWithGracefulShutdown runs srv until ctx is canceled, then drains in-flight
// HTTP requests cleanly within 3 seconds.
func ServeWithGracefulShutdown(ctx context.Context, srv *http.Server) error {
	return serveWithGracefulShutdown(ctx, srv, srv.ListenAndServe)
}

func serveWithGracefulShutdown(ctx context.Context, srv *http.Server, serve func() error) error {
	errCh := make(chan error, 1)
	go func() {
		if err := serve(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return nil
	case err := <-errCh:
		return err
	}
}
