package remote

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/pty"
)

func writeScopeForbidden(w http.ResponseWriter, scope string) {
	writeJSON(w, http.StatusForbidden, map[string]any{
		"error":          "missing required scope: " + scope,
		"required_scope": scope,
	})
}

func (s *Server) requireScope(scope string, next authedHandler) http.HandlerFunc {
	return s.requireAuth(func(w http.ResponseWriter, r *http.Request, dev PairedDevice) {
		if !dev.HasScope(scope) {
			writeScopeForbidden(w, scope)
			return
		}
		next(w, r, dev)
	})
}

func (s *Server) checkRouteScope(w http.ResponseWriter, r *http.Request, dev PairedDevice) bool {
	if r.Method == http.MethodPatch && r.URL.Path == "/api/v1/host/settings" {
		if !dev.HasScope(ScopeAdmin) {
			writeScopeForbidden(w, ScopeAdmin)
			return false
		}
	}
	if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/host/agents/") && strings.HasSuffix(r.URL.Path, "/action") {
		if !dev.HasScope(ScopeAdmin) {
			writeScopeForbidden(w, ScopeAdmin)
			return false
		}
	}
	return true
}

func (s *Server) threadIDForControlCheck(r *http.Request) string {
	path := r.URL.Path
	if strings.HasPrefix(path, "/api/v1/threads/") {
		threadID := r.PathValue("id")
		if threadID == "" {
			return ""
		}
		isThreadRoot := (r.Method == http.MethodDelete || r.Method == http.MethodPatch) &&
			(path == "/api/v1/threads/"+threadID || path == "/api/v1/threads/"+url.PathEscape(threadID))
		if isThreadRoot ||
			strings.HasSuffix(path, "/unread") ||
			strings.HasSuffix(path, "/messages") ||
			strings.HasSuffix(path, "/messages/attachments") ||
			strings.Contains(path, "/queue/") ||
			strings.HasSuffix(path, "/cancel") ||
			strings.Contains(path, "/questions/") ||
			strings.HasSuffix(path, "/review-notes") ||
			strings.Contains(path, "/review-notes/") ||
			strings.HasSuffix(path, "/git/commit") ||
			strings.HasSuffix(path, "/git/pr") ||
			strings.HasSuffix(path, "/file") {
			return threadID
		}
		return ""
	}
	if r.Method == http.MethodPost && strings.HasPrefix(path, "/api/v1/approvals/") {
		approvalID := r.PathValue("id")
		if approvalID != "" {
			return s.lookupApprovalThreadID(approvalID)
		}
	}
	return ""
}

func (s *Server) lookupApprovalThreadID(approvalID string) string {
	var approvals []core.Approval
	if s.engine != nil {
		approvals = s.engine.Snapshot().Approvals
	} else if s.workspace != nil {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/snapshot", nil)
		rec := httptest.NewRecorder()
		s.workspace.ServeHTTP(rec, req)
		if rec.Code == http.StatusOK {
			var snap core.Snapshot
			if json.Unmarshal(rec.Body.Bytes(), &snap) == nil {
				approvals = snap.Approvals
			}
		}
	}
	for _, ap := range approvals {
		if ap.ID == approvalID {
			return ap.ThreadID
		}
	}
	return ""
}

func (s *Server) checkThreadControl(w http.ResponseWriter, r *http.Request, dev PairedDevice) bool {
	if s.control == nil || r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	threadID := s.threadIDForControlCheck(r)
	if threadID == "" {
		return true
	}
	soft := strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Cove-Control-Mode")), "soft")
	force := strings.TrimSpace(r.Header.Get("X-Cove-Force-Control")) == "1"
	_, conflict, changed := s.control.CheckOrAcquire(threadID, dev.ID, dev.Name, soft, force)
	if conflict != nil {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":      fmt.Sprintf("thread is currently controlled by %s", conflict.Controller.DeviceName),
			"code":       "control_conflict",
			"controller": conflict.Controller,
		})
		return false
	}
	if changed {
		s.publishControlChanged(threadID)
	}
	return true
}

func (s *Server) lookupThreadForTerminal(threadID string) (core.Thread, error) {
	if threadID == "" {
		return core.Thread{}, nil
	}
	if s.engine != nil {
		return s.engine.ThreadByID(threadID)
	}
	if s.workspace != nil {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/threads/"+url.PathEscape(threadID), nil)
		rec := httptest.NewRecorder()
		s.workspace.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			return core.Thread{}, fmt.Errorf("thread lookup failed: %d", rec.Code)
		}
		var th core.Thread
		if err := json.Unmarshal(rec.Body.Bytes(), &th); err != nil {
			return core.Thread{}, err
		}
		return th, nil
	}
	return core.Thread{}, core.ErrThreadNotFound
}

func (s *Server) resolveTerminalCommand(threadID, kind string) (pty.Options, error) {
	var th core.Thread
	if threadID != "" {
		var err error
		th, err = s.lookupThreadForTerminal(threadID)
		if err != nil {
			return pty.Options{}, err
		}
	}
	if kind == "tui" {
		if threadID == "" || th.Provider == "" {
			return pty.Options{}, errors.New("tui terminal requires a valid thread_id")
		}
		prov := core.NormalizeProvider(th.Provider)
		req := agent.RunRequest{
			Provider:     prov,
			WorktreePath: th.WorktreePath,
			SessionID:    th.SessionID,
			Model:        th.ModelID,
			Effort:       th.Effort,
			Mode:         th.PermissionMode,
		}
		cliMap := agent.DetectCLIs()
		var spec agent.InteractiveSpec
		var err error
		if cli, ok := cliMap[prov]; ok && cli.Installed {
			spec, err = cli.BuildInteractiveCommand(req)
		} else {
			spec, err = agent.BuildInteractiveCommand(req, true)
		}
		if err != nil {
			return pty.Options{}, err
		}
		if len(spec.Command) == 0 {
			return pty.Options{}, errors.New("empty interactive command")
		}
		return pty.Options{
			Path: spec.Command[0],
			Args: spec.Command,
			Dir:  th.WorktreePath,
			Env:  pty.DefaultEnv(spec.Env),
		}, nil
	}
	path, args := pty.DefaultShell()
	return pty.Options{
		Path: path,
		Args: args,
		Dir:  th.WorktreePath,
		Env:  pty.DefaultEnv(nil),
	}, nil
}

func (s *Server) handleAuthMe(w http.ResponseWriter, _ *http.Request, dev PairedDevice) {
	host, _ := s.identity()
	writeJSON(w, http.StatusOK, map[string]any{
		"device": dev.Public(),
		"host":   host,
	})
}

func (s *Server) handleUpdateDeviceScopes(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	id := r.PathValue("id")
	var body struct {
		Scopes []string `json:"scopes"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	dev, err := s.auth.UpdateDeviceScopes(id, body.Scopes)
	if errors.Is(err, ErrDeviceNotFound) {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.terminals != nil && !slices.Contains(dev.Scopes, ScopeTerminal) {
		s.terminals.KickDevice(id)
	}
	writeJSON(w, http.StatusOK, dev)
}

func (s *Server) handleListControls(w http.ResponseWriter, _ *http.Request, _ PairedDevice) {
	if s.control == nil {
		writeJSON(w, http.StatusOK, map[string]any{"controllers": map[string]ThreadController{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"controllers": s.control.Snapshot(),
	})
}

func (s *Server) handleTakeThreadControl(w http.ResponseWriter, r *http.Request, dev PairedDevice) {
	id := r.PathValue("id")
	if s.control == nil {
		writeJSON(w, http.StatusOK, ThreadController{ThreadID: id, DeviceID: dev.ID, DeviceName: dev.Name})
		return
	}
	ctrl, changed := s.control.TakeControl(id, dev.ID, dev.Name)
	if changed {
		s.publishControlChanged(id)
	}
	writeJSON(w, http.StatusOK, ctrl)
}

func (s *Server) handleReleaseThreadControl(w http.ResponseWriter, r *http.Request, dev PairedDevice) {
	id := r.PathValue("id")
	if s.control != nil && s.control.Release(id, dev.ID) {
		s.publishControlChanged(id)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) extBackend() (extendedWorkspaceBackend, bool) {
	ext, ok := s.engine.(extendedWorkspaceBackend)
	return ext, ok
}

func (s *Server) adminBackend() (hostAdminBackend, bool) {
	adm, ok := s.engine.(hostAdminBackend)
	return adm, ok
}

func (s *Server) handleRemoveRepo(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	ext, ok := s.extBackend()
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "repo removal unsupported")
		return
	}
	if err := ext.RemoveRepo(r.Context(), r.PathValue("id")); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, core.ErrRepoNotFound) {
			status = http.StatusNotFound
		}
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListWorktrees(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	ext, ok := s.extBackend()
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "worktree listing unsupported")
		return
	}
	list, err := ext.ListWorktrees(r.Context(), r.PathValue("id"))
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, core.ErrRepoNotFound) {
			status = http.StatusNotFound
		}
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"worktrees": list})
}

func (s *Server) handleInspectWorktreeRemoval(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	ext, ok := s.extBackend()
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "worktree inspection unsupported")
		return
	}
	info, err := ext.InspectWorktreeRemoval(r.Context(), r.PathValue("id"))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, core.ErrThreadNotFound) {
			status = http.StatusNotFound
		}
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleListThreadFiles(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	ext, ok := s.extBackend()
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "file browsing unsupported")
		return
	}
	entries, err := ext.ListThreadFiles(r.Context(), r.PathValue("id"), r.URL.Query().Get("path"))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, core.ErrThreadNotFound) {
			status = http.StatusNotFound
		}
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func (s *Server) handleReadThreadFile(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	ext, ok := s.extBackend()
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "file reading unsupported")
		return
	}
	fc, err := ext.ReadThreadFile(r.Context(), r.PathValue("id"), r.URL.Query().Get("path"))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, core.ErrThreadNotFound) {
			status = http.StatusNotFound
		}
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, fc)
}

func (s *Server) handleWriteThreadFile(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	ext, ok := s.extBackend()
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "file writing unsupported")
		return
	}
	var body struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := decodeJSON(w, r, &body); err != nil || strings.TrimSpace(body.Path) == "" {
		writeJSONError(w, http.StatusBadRequest, "path and content required")
		return
	}
	if err := ext.WriteThreadFile(r.Context(), r.PathValue("id"), body.Path, body.Content); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, core.ErrThreadNotFound) {
			status = http.StatusNotFound
		}
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleUpsertReviewNote(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	ext, ok := s.extBackend()
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "review notes unsupported")
		return
	}
	var note config.SavedReviewNote
	if err := decodeJSON(w, r, &note); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	notes, err := ext.UpsertReviewNote(r.Context(), r.PathValue("id"), note)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, core.ErrThreadNotFound) {
			status = http.StatusNotFound
		}
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"notes": notes})
}

func (s *Server) handleDeleteReviewNote(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	ext, ok := s.extBackend()
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "review notes unsupported")
		return
	}
	notes, err := ext.DeleteReviewNote(r.Context(), r.PathValue("id"), r.PathValue("note"))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, core.ErrThreadNotFound) {
			status = http.StatusNotFound
		}
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"notes": notes})
}

func (s *Server) handleGetThreadPR(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	ext, ok := s.extBackend()
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "pr tracking unsupported")
		return
	}
	pr, err := ext.ThreadPR(r.Context(), r.PathValue("id"), false)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, core.ErrThreadNotFound) {
			status = http.StatusNotFound
		}
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, pr)
}

func (s *Server) handleRefreshThreadPR(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	ext, ok := s.extBackend()
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "pr tracking unsupported")
		return
	}
	pr, err := ext.ThreadPR(r.Context(), r.PathValue("id"), true)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, core.ErrThreadNotFound) {
			status = http.StatusNotFound
		}
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, pr)
}

func (s *Server) handlePRRunLogs(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	ext, ok := s.extBackend()
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "pr runs unsupported")
		return
	}
	logs, err := ext.PRFailedRun(r.Context(), r.PathValue("id"), r.PathValue("run"), false)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": logs})
}

func (s *Server) handlePRRunRerun(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	ext, ok := s.extBackend()
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "pr runs unsupported")
		return
	}
	out, err := ext.PRFailedRun(r.Context(), r.PathValue("id"), r.PathValue("run"), true)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "output": out})
}

func (s *Server) handleGetHostSettings(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	adm, ok := s.adminBackend()
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "host settings unsupported")
		return
	}
	st, err := adm.HostSettings(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleUpdateHostSettings(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	adm, ok := s.adminBackend()
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "host settings unsupported")
		return
	}
	var in core.HostSettingsUpdate
	if err := decodeJSON(w, r, &in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	st, err := adm.UpdateHostSettings(r.Context(), in)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleGetHostAgents(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	adm, ok := s.adminBackend()
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "host agents unsupported")
		return
	}
	agents, err := adm.HostAgents(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": agents})
}

func (s *Server) handleHostAgentAction(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	adm, ok := s.adminBackend()
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "host agent actions unsupported")
		return
	}
	var body struct {
		Action string `json:"action"` // "install" or "update"
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	logs, err := adm.HostAgentAction(r.Context(), r.PathValue("id"), body.Action)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "logs": logs})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "logs": logs})
}

func (s *Server) handleGetHostQuota(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	adm, ok := s.adminBackend()
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "host quota unsupported")
		return
	}
	entries, err := adm.HostQuota(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"quotas": entries})
}
