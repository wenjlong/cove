package remote

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
)

var (
	errDesktopProtocol          = errors.New("incompatible Cove background service protocol")
	ErrDesktopRunMissing        = errors.New("background agent run is no longer available")
	ErrDesktopStartUnknown      = errors.New("background agent start was not confirmed")
	ErrDesktopActionUnavailable = errors.New("background agent action is no longer available")
)

// DesktopClient connects the native UI to the local background agent service.
type DesktopClient struct {
	root       string
	executable string
	http       *http.Client

	launchMu sync.Mutex
}

const coreSocketName = "core.sock"

// NewDesktopClient uses a private Unix socket separate from mobile sync.
func NewDesktopClient(prefsPath, executable string) *DesktopClient {
	root := filepath.Join(filepath.Dir(prefsPath), "background")
	return desktopClientAt(root, executable, filepath.Join(root, coreSocketName))
}

func desktopClientAt(root, executable, socket string) *DesktopClient {
	dialer := &net.Dialer{Timeout: time.Second}
	return &DesktopClient{
		root: root, executable: executable,
		http: &http.Client{
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return dialer.DialContext(ctx, "unix", socket)
				},
				ResponseHeaderTimeout: 12 * time.Second,
			},
		},
	}
}

// NewDesktopRunID identifies a start request across app and service restarts.
func NewDesktopRunID() string {
	var id [16]byte
	rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

func (c *DesktopClient) Start(ctx context.Context, id string, req DesktopRunRequest) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := c.ensure(ctx); err != nil {
		return err
	}
	// Inherit this desktop's CLI configuration without storing credentials
	// in the LaunchAgent plist or the replay journal.
	req.Environment = os.Environ()
	if req.SessionCacheGeneration != "" {
		// Earlier helpers already include the incoming environment in their ACP
		// cache signature, so a helper surviving an update sees the switch too.
		req.Environment = append(req.Environment, "COVE_SESSION_CACHE_GENERATION="+req.SessionCacheGeneration)
	}
	response, err := c.request(ctx, http.MethodPut, "/runs/"+id, req)
	if err != nil {
		// Resending is safe even if the service received the first request.
		response, err = c.request(ctx, http.MethodPut, "/runs/"+id, req)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrDesktopStartUnknown, err)
		}
	}
	return checkDesktopResponse(response, err)
}

// Watch resumes the same stream at the next event after a broken connection.
// Its cancellation only stops the reader. Action is the sole way to stop a run.
func (c *DesktopClient) Watch(ctx context.Context, id string, emit func(DesktopEvent)) error {
	// Provider approval IDs can restart at one in every process. Both
	// workspace readers need the same unique key, including on replay.
	return c.watch(ctx, id, func(ev DesktopEvent) {
		if ev.Agent != nil && ev.Agent.ApprovalID != "" {
			ev.Agent.ApprovalID = id + "-" + ev.Agent.ApprovalID
		}
		if ev.ApprovalID != "" {
			ev.ApprovalID = id + "-" + ev.ApprovalID
		}
		emit(ev)
	}, c.ensure)
}

func (c *DesktopClient) watch(ctx context.Context, id string, emit func(DesktopEvent), ensure func(context.Context) error) error {
	var offset int64
	for ctx.Err() == nil {
		ensureCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := ensure(ensureCtx)
		cancel()
		if errors.Is(err, ErrDesktopRunMissing) {
			return err
		}
		if err == nil {
			response, err := c.request(ctx, http.MethodGet, "/runs/"+id+"/events?after="+strconv.FormatInt(offset, 10), nil)
			if err == nil && response.StatusCode == http.StatusOK {
				dec := json.NewDecoder(response.Body)
				for {
					var ev DesktopEvent
					if err := dec.Decode(&ev); err != nil {
						break
					}
					offset++
					emit(ev)
					if ev.Agent != nil && ev.Agent.Kind == agent.EventDone {
						response.Body.Close()
						return nil
					}
				}
				response.Body.Close()
			} else if errors.Is(checkDesktopResponse(response, err), ErrDesktopRunMissing) {
				return ErrDesktopRunMissing
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return ctx.Err()
}

func (c *DesktopClient) Action(ctx context.Context, id string, action DesktopAction) error {
	if action.ApprovalID != "" {
		providerID, ok := strings.CutPrefix(action.ApprovalID, id+"-")
		if !ok || providerID == "" {
			return ErrDesktopActionUnavailable
		}
		action.ApprovalID = providerID
	}
	return c.sendAction(ctx, id, action)
}

// The private wire and journals retain the original provider ID so that
// actions can also be forwarded unchanged to a v0.30 helper.
func (c *DesktopClient) sendAction(ctx context.Context, id string, action DesktopAction) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	response, err := c.request(ctx, http.MethodPost, "/runs/"+id+"/action", action)
	if err == nil && response.StatusCode == http.StatusConflict {
		response.Body.Close()
		return ErrDesktopActionUnavailable
	}
	return checkDesktopResponse(response, err)
}

func (c *DesktopClient) Acknowledge(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	response, err := c.request(ctx, http.MethodDelete, "/runs/"+id, nil)
	_ = checkDesktopResponse(response, err)
}

func (c *DesktopClient) CloseThread(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	response, err := c.request(ctx, http.MethodDelete, "/threads/"+url.PathEscape(id), nil)
	_ = checkDesktopResponse(response, err)
}

// ResolveBotApproval notifies the resident daemon that the desktop UI resolved
// a Needs-You approval item whose blocking agent run lives in the resident.
func (c *DesktopClient) ResolveBotApproval(ctx context.Context, botID, itemID string, allow bool) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	body := struct {
		BotID  string `json:"bot_id"`
		ItemID string `json:"item_id"`
		Allow  bool   `json:"allow"`
	}{BotID: botID, ItemID: itemID, Allow: allow}
	response, err := c.request(ctx, http.MethodPost, "/bots/resolve-approval", body)
	return checkDesktopResponse(response, err)
}

func (c *DesktopClient) request(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://cove-background"+path, reader)
	if err != nil {
		return nil, err
	}
	if path == "/workspace" {
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "cove-workspace")
	}
	response, err := c.http.Do(req)
	if err == nil && response.Header.Get(desktopProtocolHeader) != desktopProtocolVersion {
		response.Body.Close()
		return nil, errDesktopProtocol
	}
	return response, err
}

func checkDesktopResponse(resp *http.Response, err error) error {
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	if resp.StatusCode == http.StatusNotFound {
		return ErrDesktopRunMissing
	}
	message, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return fmt.Errorf("background agent service: %s", strings.TrimSpace(string(message)))
}

func (c *DesktopClient) ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	response, err := c.request(ctx, http.MethodGet, "/health", nil)
	return checkDesktopResponse(response, err)
}

func (c *DesktopClient) ensure(ctx context.Context) error {
	if err := c.ping(ctx); err == nil || errors.Is(err, errDesktopProtocol) {
		return err
	}
	c.launchMu.Lock()
	defer c.launchMu.Unlock()
	if err := c.ping(ctx); err == nil || errors.Is(err, errDesktopProtocol) {
		return err
	}
	if err := c.launch(ctx); err != nil {
		return err
	}
	for {
		if c.ping(ctx) == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for Cove background service: %w", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// runJournal uses the same private protocol as a desktop reader.
type runJournal struct{ *DesktopClient }

func (j runJournal) Submit(ctx context.Context, id string, req core.JournalRunRequest) error {
	err := j.Start(ctx, id, DesktopRunRequest{RunRequest: legacyRunRequestFromJournal(req)})
	if errors.Is(err, ErrDesktopStartUnknown) {
		return nil
	}
	return err
}

// legacyRunRequestFromJournal converts the neutral Engine journal request into
// the historical agent.RunRequest wire DTO sent to detached desktop clients.
func legacyRunRequestFromJournal(req core.JournalRunRequest) agent.RunRequest {
	out := agent.RunRequest{
		GoalResearch:           req.GoalResearch,
		SessionGoal:            req.SessionGoal,
		MonitorTasks:           req.MonitorTasks,
		Provider:               agent.Provider(req.Provider),
		WorktreePath:           req.WorktreePath,
		Prompt:                 req.Prompt,
		Images:                 req.Images,
		Files:                  req.Files,
		SessionID:              req.SessionID,
		ForkSession:            req.ForkSession,
		Model:                  req.Model,
		ServiceTier:            req.ServiceTier,
		Effort:                 req.Effort,
		Mode:                   agent.PermissionMode(req.Mode),
		AddDirs:                req.AddDirs,
		WebSearch:              req.WebSearch,
		HookURL:                req.HookURL,
		ThreadID:               req.ThreadID,
		MCPServers:             req.MCPServers,
		AuthMode:               req.AuthMode,
		Environment:            req.Environment,
		HandoffSnapshot:        req.HandoffSnapshot,
		RequireResume:          req.RequireResume,
		SessionCacheGeneration: req.SessionCacheGeneration,
		ContextWindow:          req.ContextWindow,
	}
	return out
}

func (j runJournal) ReadRun(ctx context.Context, threadID string, pending *config.SavedAgentRun, emit func(DesktopEvent)) error {
	err := j.Watch(ctx, pending.ID, emit)
	if !errors.Is(err, ErrDesktopRunMissing) || ctx.Err() != nil {
		return err
	}
	// The UI can quit after saving the prompt but before dispatch. PUT is
	// idempotent for this ID even if the original submission arrives late.
	var req agent.RunRequest
	if json.Unmarshal(pending.Request, &req) != nil || req.ThreadID != threadID {
		return err
	}
	if err := j.Start(ctx, pending.ID, DesktopRunRequest{RunRequest: req}); err != nil && !errors.Is(err, ErrDesktopStartUnknown) {
		return err
	}
	return j.Watch(ctx, pending.ID, emit)
}
