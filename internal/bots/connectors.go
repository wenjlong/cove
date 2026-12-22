package bots

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

// InboundEvent represents a normalized external trigger from Webhook, Telegram,
// Feishu/Lark, or any future connector.
type InboundEvent struct {
	BotID        string
	Connector    ConnectorKind
	ChannelLabel string
	ExternalKey  string // external thread/chat ID for grouping replies
	SenderID     string
	SenderName   string
	Text         string
	ReplyFunc    func(ctx context.Context, reply string) error
}

// Connector is the lifecycle interface implemented by live external transports.
type Connector interface {
	Kind() ConnectorKind
	Start(ctx context.Context) error
	Stop() error
}

// ============================================================================
// 1. INBOUND WEBHOOKS (HTTP + HMAC-SHA256 + Key Rotation + 7-day Audit Log)
// ============================================================================

const (
	// WebhookSignatureHeader carries "sha256=<hex>" computed with HMAC-SHA256.
	WebhookSignatureHeader = "X-Cove-Signature-256"
	maxWebhookBodyBytes    = 1 << 20 // 1 MiB
)

// SignWebhookPayload computes the canonical "sha256=<hex>" header value.
func SignWebhookPayload(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// VerifyWebhookSignature performs constant-time HMAC-SHA256 verification.
func VerifyWebhookSignature(secret string, body []byte, sigHeader string) bool {
	secret = strings.TrimSpace(secret)
	sigHeader = strings.TrimSpace(sigHeader)
	if secret == "" || sigHeader == "" {
		return false
	}
	expected := SignWebhookPayload(secret, body)
	return hmac.Equal([]byte(expected), []byte(sigHeader))
}

// WebhookHandler serves POST /api/bots/{slug}/hooks/{hookID} for resident cove serve.
type WebhookHandler struct {
	manager *Manager
	mux     *http.ServeMux
}

// NewWebhookHandler constructs an http.Handler wired to Manager's bots & secrets.
func NewWebhookHandler(mgr *Manager) *WebhookHandler {
	wh := &WebhookHandler{manager: mgr, mux: http.NewServeMux()}
	wh.mux.HandleFunc("POST /api/bots/{slug}/hooks/{hookID}", wh.handleWebhook)
	wh.mux.HandleFunc("POST /api/bots/{slug}/feishu", wh.handleFeishuEvent)
	return wh
}

func (wh *WebhookHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	wh.mux.ServeHTTP(w, r)
}

func (wh *WebhookHandler) handleWebhook(w http.ResponseWriter, r *http.Request) {
	// Sync peer edits (Desktop/CLI) before lookup so newly created bots and rotated hooks are visible immediately.
	wh.manager.SyncWorkspace()
	slug := SanitizeSlug(r.PathValue("slug"))
	hookID := strings.TrimSpace(r.PathValue("hookID"))
	bot := wh.manager.BotBySlug(slug)
	if bot == nil {
		http.Error(w, "bot not found", http.StatusNotFound)
		return
	}
	if bot.Paused {
		http.Error(w, "bot is paused", http.StatusServiceUnavailable)
		return
	}
	conn, ok := findConnector(bot, ConnectorWebhook)
	if !ok || !conn.Enabled || conn.HookID != hookID {
		http.Error(w, "webhook not enabled", http.StatusNotFound)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBodyBytes+1))
	if err != nil {
		http.Error(w, "read body failed", http.StatusBadRequest)
		return
	}
	if len(body) > maxWebhookBodyBytes {
		http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
		return
	}
	if len(bytes.TrimSpace(body)) == 0 {
		http.Error(w, "empty webhook body", http.StatusBadRequest)
		return
	}
	secret, err := wh.manager.secrets.Get(conn.SecretRef)
	if err != nil || secret == "" {
		http.Error(w, "webhook secret not configured", http.StatusInternalServerError)
		return
	}
	if !VerifyWebhookSignature(secret, body, r.Header.Get(WebhookSignatureHeader)) {
		_ = wh.manager.recordActivity(bot.Slug, ActivityEntry{
			Trigger: "Webhook · " + hookID,
			Summary: "Rejected webhook request: invalid HMAC-SHA256 signature",
			Status:  "warn",
		})
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	}

	var payload struct {
		Text       string `json:"text"`
		Message    string `json:"message"`
		SenderID   string `json:"sender_id"`
		SenderName string `json:"sender_name"`
		Event      string `json:"event"`
	}
	text := string(body)
	senderID := "owner"
	senderName := "Webhook"
	if json.Unmarshal(body, &payload) == nil {
		if strings.TrimSpace(payload.Text) != "" {
			text = payload.Text
		} else if strings.TrimSpace(payload.Message) != "" {
			text = payload.Message
		}
		if strings.TrimSpace(payload.SenderID) != "" {
			senderID = payload.SenderID
		}
		if strings.TrimSpace(payload.SenderName) != "" {
			senderName = payload.SenderName
		}
	}

	res, err := wh.manager.HandleInbound(r.Context(), InboundEvent{
		BotID:        bot.ID,
		Connector:    ConnectorWebhook,
		ChannelLabel: "Webhook · " + hookID,
		ExternalKey:  "webhook:" + hookID,
		SenderID:     senderID,
		SenderName:   senderName,
		Text:         text,
	})
	if errors.Is(err, ErrUnauthorizedSender) {
		http.Error(w, "sender unauthorized", http.StatusForbidden)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":      true,
		"chat_id": res.ChatID,
		"bot_id":  bot.ID,
	})
}

// handleFeishuEvent supports Feishu URL verification challenges and direct HTTP
// event callbacks (e.g. via Tailscale Funnel or Relay) in addition to local WebSocket.
func (wh *WebhookHandler) handleFeishuEvent(w http.ResponseWriter, r *http.Request) {
	// Sync peer edits (Desktop/CLI) before lookup so newly configured Feishu connectors are visible immediately.
	wh.manager.SyncWorkspace()
	slug := SanitizeSlug(r.PathValue("slug"))
	bot := wh.manager.BotBySlug(slug)
	if bot == nil {
		http.Error(w, "bot not found", http.StatusNotFound)
		return
	}
	if bot.Paused {
		http.Error(w, "bot is paused", http.StatusServiceUnavailable)
		return
	}
	conn, ok := findConnector(bot, ConnectorFeishu)
	if !ok || !conn.Enabled {
		http.Error(w, "feishu connector not enabled", http.StatusNotFound)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBodyBytes+1))
	if err != nil || len(body) > maxWebhookBodyBytes {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	var env struct {
		Challenge string `json:"challenge"`
		Header    struct {
			EventID   string `json:"event_id"`
			EventType string `json:"event_type"`
		} `json:"header"`
		Event json.RawMessage `json:"event"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if env.Challenge != "" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"challenge": env.Challenge})
		return
	}
	if env.Header.EventType == "im.message.receive_v1" && len(env.Event) > 0 {
		appID := conn.Settings["app_id"]
		// Unlike the authenticated WebSocket, an HTTP forwarder must prove
		// the event came from a trusted source before we can grant sender IDs.
		appSecret, err := wh.manager.secrets.Get(conn.SecretRef)
		if err != nil || !VerifyWebhookSignature(appSecret, body, r.Header.Get(WebhookSignatureHeader)) {
			http.Error(w, "invalid signature", http.StatusForbidden)
			return
		}
		fc := NewFeishuConnector(wh.manager, bot.ID, appID, appSecret, conn.Settings["api_base"])
		if _, err := fc.handleEventPayload(r.Context(), env.Header.EventID, env.Event, "", false); err != nil {
			if errors.Is(err, ErrUnauthorizedSender) {
				http.Error(w, "sender unauthorized", http.StatusForbidden)
				return
			}
			log.Printf("bots: feishu webhook event failed for %s: %v", bot.Slug, err)
			if !errors.Is(err, ErrReplyDelivery) {
				_ = wh.manager.recordActivity(bot.Slug, ActivityEntry{
					Trigger: "Feishu Webhook",
					Summary: fmt.Sprintf("Failed to process Feishu webhook event: %v", err),
					Status:  "error",
				})
			}
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
}

// ============================================================================
// 2. TELEGRAM LONG POLLING CONNECTOR (Pure Go net/http, zero relay)
// ============================================================================

// TelegramConnector polls Telegram Bot API getUpdates and dispatches authorized
// messages into Manager.HandleInbound, replying via sendMessage.
type TelegramConnector struct {
	mu           sync.Mutex
	botID        string
	token        string
	apiBase      string
	client       *http.Client
	manager      *Manager
	pollInterval time.Duration
	offset       int64
	cancel       context.CancelFunc
	done         chan struct{}
}

// NewTelegramConnector creates a pure-Go Telegram Long Polling client.
// apiBase defaults to "https://api.telegram.org" when empty (overridable for httptest).
func NewTelegramConnector(mgr *Manager, botID, token, apiBase string) *TelegramConnector {
	if strings.TrimSpace(apiBase) == "" {
		apiBase = "https://api.telegram.org"
	}
	return &TelegramConnector{
		botID:        botID,
		token:        strings.TrimSpace(token),
		apiBase:      strings.TrimRight(apiBase, "/"),
		client:       &http.Client{Timeout: 35 * time.Second},
		manager:      mgr,
		pollInterval: 2 * time.Second,
	}
}

func (tc *TelegramConnector) Kind() ConnectorKind { return ConnectorTelegram }

func (tc *TelegramConnector) Start(ctx context.Context) error {
	if tc.token == "" {
		return errors.New("telegram bot token is required")
	}
	tc.mu.Lock()
	if tc.cancel != nil {
		tc.mu.Unlock()
		return nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	tc.cancel = cancel
	tc.done = done
	tc.mu.Unlock()

	go func() {
		defer close(done)
		for {
			if runCtx.Err() != nil {
				return
			}
			_, err := tc.PollOnce(runCtx)
			if runCtx.Err() == nil {
				tc.manager.Connectors().report(tc, err)
			}
			select {
			case <-runCtx.Done():
				return
			case <-time.After(tc.pollInterval):
			}
		}
	}()
	return nil
}

func (tc *TelegramConnector) Stop() error {
	tc.mu.Lock()
	cancel := tc.cancel
	done := tc.done
	tc.cancel = nil
	tc.done = nil
	tc.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
	return nil
}

type telegramUpdatesResp struct {
	OK     bool `json:"ok"`
	Result []struct {
		UpdateID int64 `json:"update_id"`
		Message  *struct {
			MessageID int64  `json:"message_id"`
			Text      string `json:"text"`
			Chat      struct {
				ID    int64  `json:"id"`
				Title string `json:"title"`
				Type  string `json:"type"`
			} `json:"chat"`
			From struct {
				ID        int64  `json:"id"`
				Username  string `json:"username"`
				FirstName string `json:"first_name"`
			} `json:"from"`
		} `json:"message"`
	} `json:"result"`
}

func redactToken(err error, token string) error {
	if err == nil || token == "" {
		return err
	}
	msg := err.Error()
	if !strings.Contains(msg, token) {
		return err
	}
	return errors.New(strings.ReplaceAll(msg, token, "[REDACTED]"))
}

// PollOnce executes one getUpdates round-trip and processes all returned text messages.
func (tc *TelegramConnector) PollOnce(ctx context.Context) (int, error) {
	url := fmt.Sprintf("%s/bot%s/getUpdates?timeout=1&offset=%d", tc.apiBase, tc.token, tc.offset)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, redactToken(err, tc.token)
	}
	resp, err := tc.client.Do(req)
	if err != nil {
		return 0, redactToken(err, tc.token)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("telegram getUpdates status %d", resp.StatusCode)
	}
	var parsed telegramUpdatesResp
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return 0, err
	}
	if !parsed.OK {
		return 0, errors.New("telegram getUpdates rejected")
	}
	advance := func(updateID int64) {
		if updateID >= tc.offset {
			tc.offset = updateID + 1
		}
	}
	processed := 0
	var deliveryErr error
	for _, upd := range parsed.Result {
		if upd.Message == nil || upd.Message.From.ID <= 0 || strings.TrimSpace(upd.Message.Text) == "" {
			advance(upd.UpdateID)
			continue
		}
		chatID := upd.Message.Chat.ID
		senderID := fmt.Sprintf("tg:%d", upd.Message.From.ID)
		senderName := upd.Message.From.Username
		if senderName == "" {
			senderName = upd.Message.From.FirstName
		}
		chLabel := "Telegram DM"
		if upd.Message.Chat.Title != "" {
			chLabel = "Telegram · " + upd.Message.Chat.Title
		}
		_, err := tc.manager.HandleInbound(ctx, InboundEvent{
			BotID:        tc.botID,
			Connector:    ConnectorTelegram,
			ChannelLabel: chLabel,
			ExternalKey:  fmt.Sprintf("tg:%d", chatID),
			SenderID:     senderID,
			SenderName:   senderName,
			Text:         upd.Message.Text,
			ReplyFunc: func(rCtx context.Context, reply string) error {
				return tc.SendMessage(rCtx, chatID, reply)
			},
		})
		switch {
		case err == nil:
			advance(upd.UpdateID)
			processed++
		case errors.Is(err, ErrUnauthorizedSender):
			// Advance past blocked senders so unauthorized messages never loop infinitely.
			advance(upd.UpdateID)
			processed++
		case errors.Is(err, ErrBotPaused), errors.Is(err, ErrConnectorDisabled):
			advance(upd.UpdateID)
			log.Printf("bots: telegram update skipped for %s: %v", tc.botID, err)
		case errors.Is(err, ErrReplyDelivery):
			// Message was already accepted and saved in Cove; advance offset to avoid duplicate runs,
			// while still surfacing the delivery error to the supervisor.
			advance(upd.UpdateID)
			processed++
			deliveryErr = redactToken(err, tc.token)
		default:
			// Hold tc.offset on unexpected transient failures before persistence so Telegram
			// redelivers this update on the next poll.
			safeErr := redactToken(err, tc.token)
			log.Printf("bots: telegram update %d failed for %s: %v", upd.UpdateID, tc.botID, safeErr)
			_ = tc.manager.recordActivityByBotID(tc.botID, ActivityEntry{
				Trigger: chLabel,
				Summary: fmt.Sprintf("Failed to process Telegram update %d: %v", upd.UpdateID, safeErr),
				Status:  "error",
			})
			return processed, safeErr
		}
	}
	return processed, deliveryErr
}

// SendMessage posts a reply back to a Telegram chat.
func (tc *TelegramConnector) SendMessage(ctx context.Context, chatID int64, text string) error {
	payload, _ := json.Marshal(map[string]any{
		"chat_id": chatID,
		"text":    text,
	})
	url := fmt.Sprintf("%s/bot%s/sendMessage", tc.apiBase, tc.token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return redactToken(err, tc.token)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := tc.client.Do(req)
	if err != nil {
		return redactToken(err, tc.token)
	}
	defer resp.Body.Close()
	respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 300 {
		var parsed struct {
			Description string `json:"description"`
		}
		if json.Unmarshal(respBody, &parsed) == nil && strings.TrimSpace(parsed.Description) != "" {
			return fmt.Errorf("telegram sendMessage status %d: %s", resp.StatusCode, parsed.Description)
		}
		return fmt.Errorf("telegram sendMessage status %d", resp.StatusCode)
	}
	if readErr != nil {
		return fmt.Errorf("telegram sendMessage read response: %w", readErr)
	}
	if len(bytes.TrimSpace(respBody)) > 0 {
		var parsed struct {
			OK          bool   `json:"ok"`
			Description string `json:"description"`
		}
		if err := json.Unmarshal(respBody, &parsed); err != nil {
			return fmt.Errorf("telegram sendMessage invalid json: %w", err)
		}
		if !parsed.OK {
			if strings.TrimSpace(parsed.Description) != "" {
				return fmt.Errorf("telegram sendMessage failed: %s", parsed.Description)
			}
			return errors.New("telegram sendMessage rejected")
		}
	}
	return nil
}

// ============================================================================
// 3. FEISHU / LARK CONNECTOR (Pure Go Open API + Long-Connection Bootstrap)
// ============================================================================

// FeishuConnector authenticates via Feishu/Lark tenant_access_token, bootstraps
// the local WebSocket endpoint, handles incoming im.message.receive_v1 events,
// and replies directly via im/v1/messages.
type FeishuConnector struct {
	mu          sync.Mutex
	botID       string
	appID       string
	appSecret   string
	apiBase     string
	client      *http.Client
	manager     *Manager
	tenantToken string
	tokenExpiry time.Time
	wsEndpoint  string
	cancel      context.CancelFunc
}

// NewFeishuConnector creates a pure-Go Feishu/Lark connector.
// apiBase defaults to "https://open.feishu.cn" (use "https://open.larksuite.com" for Lark).
func NewFeishuConnector(mgr *Manager, botID, appID, appSecret, apiBase string) *FeishuConnector {
	if strings.TrimSpace(apiBase) == "" {
		apiBase = "https://open.feishu.cn"
	}
	return &FeishuConnector{
		botID:     botID,
		appID:     strings.TrimSpace(appID),
		appSecret: strings.TrimSpace(appSecret),
		apiBase:   strings.TrimRight(apiBase, "/"),
		client:    &http.Client{Timeout: 15 * time.Second},
		manager:   mgr,
	}
}

func (fc *FeishuConnector) Kind() ConnectorKind { return ConnectorFeishu }

// FetchTenantToken obtains and caches a Feishu tenant_access_token.
func (fc *FeishuConnector) FetchTenantToken(ctx context.Context) (string, error) {
	fc.mu.Lock()
	if fc.tenantToken != "" && time.Now().Before(fc.tokenExpiry) {
		tok := fc.tenantToken
		fc.mu.Unlock()
		return tok, nil
	}
	fc.mu.Unlock()

	if fc.appID == "" || fc.appSecret == "" {
		return "", errors.New("feishu app_id and app_secret are required")
	}
	body, _ := json.Marshal(map[string]string{
		"app_id":     fc.appID,
		"app_secret": fc.appSecret,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fc.apiBase+"/open-apis/auth/v3/tenant_access_token/internal", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := fc.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var parsed struct {
		Code              int    `json:"code"`
		Msg               string `json:"msg"`
		TenantAccessToken string `json:"tenant_access_token"`
		Expire            int    `json:"expire"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return "", err
	}
	if parsed.Code != 0 || parsed.TenantAccessToken == "" {
		return "", fmt.Errorf("feishu auth failed (%d): %s", parsed.Code, parsed.Msg)
	}
	ttl := time.Duration(max(parsed.Expire-60, 60)) * time.Second
	fc.mu.Lock()
	fc.tenantToken = parsed.TenantAccessToken
	fc.tokenExpiry = time.Now().Add(ttl)
	fc.mu.Unlock()
	return parsed.TenantAccessToken, nil
}

// FetchWSEndpoint queries Feishu's official callback/ws/endpoint for local long connection.
func (fc *FeishuConnector) FetchWSEndpoint(ctx context.Context) (string, error) {
	body, _ := json.Marshal(map[string]string{
		"AppID":     fc.appID,
		"AppSecret": fc.appSecret,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fc.apiBase+"/callback/ws/endpoint", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := fc.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var parsed struct {
		Code int `json:"code"`
		Data struct {
			URL string `json:"URL"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return "", err
	}
	if parsed.Code != 0 || parsed.Data.URL == "" {
		return "", fmt.Errorf("feishu ws endpoint error code=%d", parsed.Code)
	}
	fc.mu.Lock()
	fc.wsEndpoint = parsed.Data.URL
	fc.mu.Unlock()
	return parsed.Data.URL, nil
}

func (fc *FeishuConnector) Start(ctx context.Context) error {
	if fc.appID == "" || fc.appSecret == "" {
		return errors.New("feishu app_id and app_secret are required")
	}
	fc.mu.Lock()
	if fc.cancel != nil {
		fc.mu.Unlock()
		return nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	fc.cancel = cancel
	fc.mu.Unlock()

	go fc.runWSLoop(runCtx)
	return nil
}

func (fc *FeishuConnector) runWSLoop(ctx context.Context) {
	backoff := 2 * time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		wsURL, err := fc.FetchWSEndpoint(ctx)
		if err != nil {
			if ctx.Err() == nil {
				fc.manager.Connectors().report(fc, err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
				backoff = min(backoff*2, 30*time.Second)
				continue
			}
		}
		backoff = 2 * time.Second
		if err := fc.serveWSConn(ctx, wsURL); err != nil && ctx.Err() == nil {
			fc.manager.Connectors().report(fc, err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
		}
	}
}

func (fc *FeishuConnector) serveWSConn(ctx context.Context, wsURL string) error {
	cfg, err := websocket.NewConfig(wsURL, fc.apiBase)
	if err != nil {
		return err
	}
	ws, err := cfg.DialContext(ctx)
	if err != nil {
		return err
	}
	defer ws.Close()
	fc.manager.Connectors().report(fc, nil)

	stopClose := context.AfterFunc(ctx, func() { _ = ws.Close() })
	defer stopClose()

	for {
		var raw []byte
		if err := websocket.Message.Receive(ws, &raw); err != nil {
			return err
		}
		frame := decodeFeishuFrame(raw)
		switch frame.Method {
		case 0: // Control frame (ping -> echo pong)
			_ = websocket.Message.Send(ws, encodeFeishuPongFrame(frame))
		case 1: // Data frame (event payload)
			start := time.Now()
			ack := encodeFeishuAckFrameWithRT(frame, `{"code":200}`, time.Since(start))
			_ = websocket.Message.Send(ws, ack)
			if len(frame.Payload) > 0 {
				fc.handleWSDataPayload(ctx, frame.Payload)
			}
		}
	}
}

const (
	feishuDedupTTL        = 24 * time.Hour
	feishuDedupMaxEntries = 4096
)

// claimFeishuEvent records non-empty eventID/messageID keys for a bot and
// returns false if either key was already processed within feishuDedupTTL.
// Storing dedup state on Manager (rather than FeishuConnector) ensures retries
// across WS reconnects or stateless HTTP webhook requests never trigger extra runs.
func (m *Manager) claimFeishuEvent(botID, eventID, messageID string) bool {
	if m == nil {
		return true
	}
	eventID = strings.TrimSpace(eventID)
	messageID = strings.TrimSpace(messageID)
	if eventID == "" && messageID == "" {
		return true
	}
	now := time.Now()
	evKey := ""
	if eventID != "" {
		evKey = botID + "\x00ev\x00" + eventID
	}
	msgKey := ""
	if messageID != "" {
		msgKey = botID + "\x00msg\x00" + messageID
	}

	m.feishuDedupMu.Lock()
	defer m.feishuDedupMu.Unlock()
	if m.feishuSeenEvents == nil {
		m.feishuSeenEvents = make(map[string]time.Time)
	}
	if len(m.feishuSeenEvents) >= feishuDedupMaxEntries {
		for k, ts := range m.feishuSeenEvents {
			if now.Sub(ts) >= feishuDedupTTL {
				delete(m.feishuSeenEvents, k)
			}
		}
		// If still at capacity after TTL sweep, evict the oldest half.
		if len(m.feishuSeenEvents) >= feishuDedupMaxEntries {
			type entry struct {
				k  string
				ts time.Time
			}
			all := make([]entry, 0, len(m.feishuSeenEvents))
			for k, ts := range m.feishuSeenEvents {
				all = append(all, entry{k: k, ts: ts})
			}
			slices.SortFunc(all, func(a, b entry) int { return a.ts.Compare(b.ts) })
			for _, e := range all[:len(all)/2] {
				delete(m.feishuSeenEvents, e.k)
			}
		}
	}
	dup := false
	if evKey != "" {
		if ts, ok := m.feishuSeenEvents[evKey]; ok && now.Sub(ts) < feishuDedupTTL {
			dup = true
		}
	}
	if msgKey != "" {
		if ts, ok := m.feishuSeenEvents[msgKey]; ok && now.Sub(ts) < feishuDedupTTL {
			dup = true
		}
	}
	if evKey != "" {
		m.feishuSeenEvents[evKey] = now
	}
	if msgKey != "" {
		m.feishuSeenEvents[msgKey] = now
	}
	return !dup
}

func (fc *FeishuConnector) handleWSDataPayload(ctx context.Context, payload []byte) {
	var env struct {
		Header struct {
			EventID   string `json:"event_id"`
			EventType string `json:"event_type"`
		} `json:"header"`
		Event json.RawMessage `json:"event"`
	}
	if err := json.Unmarshal(payload, &env); err != nil {
		log.Printf("bots: feishu ws payload decode failed for %s: %v", fc.botID, err)
		_ = fc.manager.recordActivityByBotID(fc.botID, ActivityEntry{
			Trigger: "Feishu WebSocket",
			Summary: fmt.Sprintf("Failed to decode Feishu WebSocket payload: %v", err),
			Status:  "error",
		})
		return
	}
	if env.Header.EventType == "im.message.receive_v1" && len(env.Event) > 0 {
		// Claim event_id + message_id synchronously on the WS read loop before
		// spawning a goroutine so rapid retries during an in-flight turn cannot race.
		var msgPeek struct {
			Message struct {
				MessageID string `json:"message_id"`
			} `json:"message"`
		}
		_ = json.Unmarshal(env.Event, &msgPeek)
		if !fc.manager.claimFeishuEvent(fc.botID, env.Header.EventID, msgPeek.Message.MessageID) {
			return
		}
		go func(eventID string, raw json.RawMessage) {
			runCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			if _, err := fc.handleEventPayload(runCtx, eventID, raw, "", true); err != nil {
				log.Printf("bots: feishu ws event failed for %s: %v", fc.botID, err)
				// ErrUnauthorizedSender and ErrReplyDelivery already record Activity entries.
				if !errors.Is(err, ErrUnauthorizedSender) && !errors.Is(err, ErrReplyDelivery) {
					_ = fc.manager.recordActivityByBotID(fc.botID, ActivityEntry{
						Trigger: "Feishu WebSocket",
						Summary: fmt.Sprintf("Failed to handle Feishu event: %v", err),
						Status:  "error",
					})
				}
			}
		}(env.Header.EventID, env.Event)
	}
}

// Minimal pure-Go protobuf wire codec for Feishu pbbp2.Frame (zero external protobuf dependency).
type feishuPBHeader struct {
	Key   string
	Value string
}

type feishuPBFrame struct {
	SeqID           uint64
	LogID           uint64
	Service         int32
	Method          int32
	Headers         map[string]string
	HeaderList      []feishuPBHeader
	PayloadEncoding string
	PayloadType     string
	Payload         []byte
	LogIDNew        string
}

func decodeFeishuFrame(b []byte) feishuPBFrame {
	f := feishuPBFrame{Headers: map[string]string{}}
	for len(b) > 0 {
		tag, n := binary.Uvarint(b)
		if n <= 0 {
			break
		}
		b = b[n:]
		fieldNum := tag >> 3
		wireType := tag & 0x7
		switch wireType {
		case 0: // varint
			v, m := binary.Uvarint(b)
			if m <= 0 {
				return f
			}
			b = b[m:]
			switch fieldNum {
			case 1:
				f.SeqID = v
			case 2:
				f.LogID = v
			case 3:
				f.Service = int32(v)
			case 4:
				f.Method = int32(v)
			}
		case 1: // 64-bit
			if len(b) < 8 {
				return f
			}
			b = b[8:]
		case 2: // length-delimited
			l, m := binary.Uvarint(b)
			if m <= 0 || uint64(len(b[m:])) < l {
				return f
			}
			chunk := b[m : m+int(l)]
			b = b[m+int(l):]
			switch fieldNum {
			case 5:
				k, v := decodeFeishuHeader(chunk)
				if k != "" {
					f.Headers[k] = v
					f.HeaderList = append(f.HeaderList, feishuPBHeader{Key: k, Value: v})
				}
			case 6:
				f.PayloadEncoding = string(chunk)
			case 7:
				f.PayloadType = string(chunk)
			case 8:
				f.Payload = append([]byte(nil), chunk...)
			case 9:
				f.LogIDNew = string(chunk)
			}
		case 5: // 32-bit
			if len(b) < 4 {
				return f
			}
			b = b[4:]
		default:
			return f
		}
	}
	return f
}

func decodeFeishuHeader(b []byte) (string, string) {
	var k, v string
	for len(b) > 0 {
		tag, n := binary.Uvarint(b)
		if n <= 0 {
			break
		}
		b = b[n:]
		fieldNum := tag >> 3
		if tag&0x7 != 2 {
			break
		}
		l, m := binary.Uvarint(b)
		if m <= 0 || uint64(len(b[m:])) < l {
			break
		}
		s := string(b[m : m+int(l)])
		b = b[m+int(l):]
		if fieldNum == 1 {
			k = s
		} else if fieldNum == 2 {
			v = s
		}
	}
	return k, v
}

func appendPBVarintField(dst []byte, fieldNum uint64, val uint64) []byte {
	dst = binary.AppendUvarint(dst, fieldNum<<3)
	return binary.AppendUvarint(dst, val)
}

func appendPBBytesField(dst []byte, fieldNum uint64, val []byte) []byte {
	dst = binary.AppendUvarint(dst, (fieldNum<<3)|2)
	dst = binary.AppendUvarint(dst, uint64(len(val)))
	return append(dst, val...)
}

func appendFeishuPBHeader(dst []byte, key, value string) []byte {
	var hdr []byte
	hdr = appendPBBytesField(hdr, 1, []byte(key))
	hdr = appendPBBytesField(hdr, 2, []byte(value))
	return appendPBBytesField(dst, 5, hdr)
}

func feishuFrameHeaders(in feishuPBFrame) []feishuPBHeader {
	if len(in.HeaderList) > 0 {
		return in.HeaderList
	}
	if len(in.Headers) == 0 {
		return nil
	}
	keys := make([]string, 0, len(in.Headers))
	for k := range in.Headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]feishuPBHeader, 0, len(keys))
	for _, k := range keys {
		out = append(out, feishuPBHeader{Key: k, Value: in.Headers[k]})
	}
	return out
}

func encodeFeishuPongFrame(in feishuPBFrame) []byte {
	var out []byte
	out = appendPBVarintField(out, 1, in.SeqID)
	out = appendPBVarintField(out, 2, in.LogID)
	out = appendPBVarintField(out, 3, uint64(in.Service))
	out = appendPBVarintField(out, 4, 0)
	wroteType := false
	for _, h := range feishuFrameHeaders(in) {
		if h.Key == "type" {
			out = appendFeishuPBHeader(out, "type", "pong")
			wroteType = true
			continue
		}
		out = appendFeishuPBHeader(out, h.Key, h.Value)
	}
	if !wroteType {
		out = appendFeishuPBHeader(out, "type", "pong")
	}
	if in.LogIDNew != "" {
		out = appendPBBytesField(out, 9, []byte(in.LogIDNew))
	}
	return out
}

func encodeFeishuAckFrame(in feishuPBFrame, jsonResp string) []byte {
	return encodeFeishuAckFrameWithRT(in, jsonResp, 0)
}

// encodeFeishuAckFrameWithRT mirrors larksuite/oapi-sdk-go's handleDataFrame:
// Feishu's WS gateway requires ACKs to echo the incoming frame headers (such as
// instance_id, trace_id, message_id, type, sum, seq), LogIDNew, and a biz_rt
// header; dropping headers causes the gateway to time out (~3.75s) and retry.
func encodeFeishuAckFrameWithRT(in feishuPBFrame, jsonResp string, rt time.Duration) []byte {
	var out []byte
	out = appendPBVarintField(out, 1, in.SeqID)
	out = appendPBVarintField(out, 2, in.LogID)
	out = appendPBVarintField(out, 3, uint64(in.Service))
	out = appendPBVarintField(out, 4, 1)
	rtMS := strconv.FormatInt(max(rt.Milliseconds(), 0), 10)
	wroteRT := false
	for _, h := range feishuFrameHeaders(in) {
		if h.Key == "biz_rt" {
			out = appendFeishuPBHeader(out, "biz_rt", rtMS)
			wroteRT = true
			continue
		}
		out = appendFeishuPBHeader(out, h.Key, h.Value)
	}
	if !wroteRT {
		out = appendFeishuPBHeader(out, "biz_rt", rtMS)
	}
	if in.PayloadEncoding != "" {
		out = appendPBBytesField(out, 6, []byte(in.PayloadEncoding))
	}
	if in.PayloadType != "" {
		out = appendPBBytesField(out, 7, []byte(in.PayloadType))
	}
	out = appendPBBytesField(out, 8, []byte(jsonResp))
	if in.LogIDNew != "" {
		out = appendPBBytesField(out, 9, []byte(in.LogIDNew))
	}
	return out
}

func (fc *FeishuConnector) Stop() error {
	fc.mu.Lock()
	if fc.cancel != nil {
		fc.cancel()
		fc.cancel = nil
	}
	fc.mu.Unlock()
	return nil
}

// FeishuMessageEvent models a Feishu im.message.receive_v1 event payload.
type FeishuMessageEvent struct {
	Sender struct {
		SenderID struct {
			OpenID string `json:"open_id"`
			UserID string `json:"user_id"`
		} `json:"sender_id"`
	} `json:"sender"`
	Message struct {
		MessageID string `json:"message_id"`
		ChatID    string `json:"chat_id"`
		ChatType  string `json:"chat_type"`
		Content   string `json:"content"` // JSON string e.g. {"text":"@Scout check CI"}
	} `json:"message"`
}

// HandleEventPayload parses a Feishu im.message.receive_v1 JSON event and routes it
// through Manager.HandleInbound with an authenticated reply callback.
func (fc *FeishuConnector) HandleEventPayload(ctx context.Context, raw []byte, senderDisplayName string) (InboundResult, error) {
	return fc.handleEventPayload(ctx, "", raw, senderDisplayName, false)
}

func (fc *FeishuConnector) handleEventPayload(ctx context.Context, eventID string, raw []byte, senderDisplayName string, alreadyClaimed bool) (InboundResult, error) {
	var ev FeishuMessageEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		return InboundResult{}, err
	}
	if !alreadyClaimed && !fc.manager.claimFeishuEvent(fc.botID, eventID, ev.Message.MessageID) {
		return InboundResult{}, nil
	}
	text := ev.Message.Content
	var contentObj struct {
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(ev.Message.Content), &contentObj) == nil && strings.TrimSpace(contentObj.Text) != "" {
		text = contentObj.Text
	}
	senderID := ev.Sender.SenderID.OpenID
	if senderID == "" {
		senderID = ev.Sender.SenderID.UserID
	}
	if strings.TrimSpace(senderID) == "" || senderID == "owner" {
		log.Printf("bots: rejected feishu event for %s with invalid sender_id %q", fc.botID, senderID)
		_ = fc.manager.recordActivityByBotID(fc.botID, ActivityEntry{
			Trigger: "Feishu",
			Summary: fmt.Sprintf("Rejected Feishu event with missing or reserved sender_id %q", senderID),
			Status:  "warn",
		})
		return InboundResult{}, ErrUnauthorizedSender
	}
	if senderDisplayName == "" {
		senderDisplayName = senderID
	}
	chatID := ev.Message.ChatID
	return fc.manager.HandleInbound(ctx, InboundEvent{
		BotID:        fc.botID,
		Connector:    ConnectorFeishu,
		ChannelLabel: "Feishu · " + chatID,
		ExternalKey:  "feishu:" + chatID,
		SenderID:     senderID,
		SenderName:   senderDisplayName,
		Text:         text,
		ReplyFunc: func(rCtx context.Context, reply string) error {
			return fc.SendTextMessage(rCtx, chatID, reply)
		},
	})
}

// SendTextMessage sends a text message back to a Feishu chat via im/v1/messages.
func (fc *FeishuConnector) SendTextMessage(ctx context.Context, chatID, text string) error {
	tok, err := fc.FetchTenantToken(ctx)
	if err != nil {
		return err
	}
	contentJSON, _ := json.Marshal(map[string]string{"text": text})
	body, _ := json.Marshal(map[string]any{
		"receive_id": chatID,
		"msg_type":   "text",
		"content":    string(contentJSON),
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fc.apiBase+"/open-apis/im/v1/messages?receive_id_type=chat_id", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := fc.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 300 {
		var parsed struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
		}
		if json.Unmarshal(respBody, &parsed) == nil && parsed.Code != 0 {
			return fmt.Errorf("feishu send message status %d (%d): %s", resp.StatusCode, parsed.Code, parsed.Msg)
		}
		return fmt.Errorf("feishu send message status %d", resp.StatusCode)
	}
	if readErr != nil {
		return fmt.Errorf("feishu send message read response: %w", readErr)
	}
	if len(bytes.TrimSpace(respBody)) > 0 {
		var parsed struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
		}
		if err := json.Unmarshal(respBody, &parsed); err != nil {
			return fmt.Errorf("feishu send message invalid json: %w", err)
		}
		// Feishu Open API frequently returns HTTP 200 with a non-zero JSON code for
		// permission, rate-limit, or invalid chat_id errors; fail explicitly when code != 0.
		if parsed.Code != 0 {
			return fmt.Errorf("feishu send message failed (%d): %s", parsed.Code, parsed.Msg)
		}
	}
	return nil
}

func findConnector(bot *Bot, kind ConnectorKind) (ConnectorConfig, bool) {
	if bot == nil {
		return ConnectorConfig{}, false
	}
	for _, c := range bot.Connectors {
		if c.Kind == kind {
			return c, true
		}
	}
	return ConnectorConfig{}, false
}

// ============================================================================
// 4. RESIDENT CONNECTOR SUPERVISOR (Auto-manages live Telegram & Feishu loops)
// ============================================================================

type runningConnector struct {
	sig  string
	conn Connector
}

// ConnectorSupervisor reconciles active Telegram Long-Polling and Feishu local
// WebSocket clients against Manager's enabled connectors and SecretStore.
type ConnectorSupervisor struct {
	reconcile sync.Mutex
	status    map[string]string
	mu        sync.Mutex
	manager   *Manager
	ctx       context.Context
	cancel    context.CancelFunc
	active    map[string]runningConnector // key: ConnectorStatusKey (botID:connector Key)
}

// NewConnectorSupervisor constructs a supervisor bound to Manager.
func NewConnectorSupervisor(mgr *Manager) *ConnectorSupervisor {
	return &ConnectorSupervisor{
		manager: mgr,
		active:  make(map[string]runningConnector),
		status:  make(map[string]string),
	}
}

// Start begins supervising enabled connectors until Stop or ctx cancellation.
func (cs *ConnectorSupervisor) Start(ctx context.Context) {
	cs.mu.Lock()
	if cs.cancel != nil {
		cs.mu.Unlock()
		return
	}
	cs.ctx, cs.cancel = context.WithCancel(ctx)
	cs.mu.Unlock()
	cs.Reconcile()
}

// Stop terminates all running Telegram and Feishu connector loops cleanly.
func (cs *ConnectorSupervisor) Stop() {
	cs.reconcile.Lock()
	defer cs.reconcile.Unlock()
	cs.mu.Lock()
	cancel := cs.cancel
	cs.cancel = nil
	cs.ctx = nil
	old := cs.active
	cs.active = make(map[string]runningConnector)
	clear(cs.status)
	cs.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	for _, rc := range old {
		_ = rc.conn.Stop()
	}
}

// ActiveCount reports how many live connector loops are currently running.
func (cs *ConnectorSupervisor) ActiveCount() int {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return len(cs.active)
}

// Status contains transport state only. Never send signatures or raw errors (which can contain tokens).
func (cs *ConnectorSupervisor) Status() map[string]string {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return maps.Clone(cs.status)
}

// ApplyResidentStatus shares the resident's transport state with the desktop
// and its loopback CLI. A local supervisor always owns its own state.
func (cs *ConnectorSupervisor) ApplyResidentStatus(status map[string]string) bool {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.ctx != nil || maps.Equal(cs.status, status) {
		return false
	}
	cs.status = maps.Clone(status)
	return true
}

func liveChannel(kind ConnectorKind) bool {
	return kind == ConnectorTelegram || kind == ConnectorFeishu
}

// State returns an empty string for services without a persistent transport.
func (cs *ConnectorSupervisor) State(b *Bot, c ConnectorConfig) string {
	if !liveChannel(c.Kind) {
		return ""
	}
	if b.Paused || !c.Enabled {
		return "paused"
	}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if state := cs.status[ConnectorStatusKey(b.ID, c)]; state != "" {
		return state
	}
	if c.Key() != string(c.Kind) {
		if state := cs.status[LegacyConnectorStatusKey(b.ID, c.Kind)]; state != "" {
			return state
		}
	}
	return "offline"
}

func (cs *ConnectorSupervisor) ConnectedConfig(b *Bot, c ConnectorConfig) bool {
	return b != nil && c.Enabled && (!liveChannel(c.Kind) || cs.State(b, c) == "connected")
}

func (cs *ConnectorSupervisor) Connected(b *Bot, kind ConnectorKind) bool {
	if b == nil {
		return false
	}
	for _, c := range b.Connectors {
		if c.Kind == kind && cs.ConnectedConfig(b, c) {
			return true
		}
	}
	return false
}

func (cs *ConnectorSupervisor) report(conn Connector, err error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	key := ""
	for k, rc := range cs.active {
		if rc.conn == conn {
			key = k
			break
		}
	}
	if key == "" {
		return
	}
	state := "connected"
	if err != nil {
		state = "retrying"
	}
	if cs.status[key] != state {
		log.Printf("bots: connector %s %s", key, state)
		cs.status[key] = state
	}
}

// Reconcile starts newly enabled connectors and stops paused, deleted, or changed ones.
func (cs *ConnectorSupervisor) Reconcile() {
	cs.reconcile.Lock()
	defer cs.reconcile.Unlock()
	cs.mu.Lock()
	runCtx := cs.ctx
	if runCtx == nil || cs.manager == nil {
		cs.mu.Unlock()
		return
	}
	cs.mu.Unlock()

	desired := map[string]struct {
		sig   string
		build func() Connector
	}{}

	status := map[string]string{}
	cs.manager.mu.RLock()
	var configs []Bot
	for _, b := range cs.manager.bots {
		if !b.Paused {
			configs = append(configs, Bot{ID: b.ID, Connectors: slices.Clone(b.Connectors)})
		}
	}
	cs.manager.mu.RUnlock()
	for _, b := range configs {
		for _, c := range b.Connectors {
			if !c.Enabled {
				continue
			}
			key := ConnectorStatusKey(b.ID, c)
			switch c.Kind {
			case ConnectorTelegram:
				tok, err := cs.manager.secrets.Get(c.SecretRef)
				if err != nil || strings.TrimSpace(tok) == "" {
					status[key] = "missingSecret"
					continue
				}
				apiBase := c.Settings["api_base"]
				botID := b.ID
				desired[key] = struct {
					sig   string
					build func() Connector
				}{
					sig: "tg:" + tok + ":" + apiBase,
					build: func() Connector {
						return NewTelegramConnector(cs.manager, botID, tok, apiBase)
					},
				}
			case ConnectorFeishu:
				sec, err := cs.manager.secrets.Get(c.SecretRef)
				appID := strings.TrimSpace(c.Settings["app_id"])
				if err != nil || strings.TrimSpace(sec) == "" {
					status[key] = "missingSecret"
					continue
				}
				if appID == "" {
					status[key] = "missingAppID"
					continue
				}
				apiBase := c.Settings["api_base"]
				botID := b.ID
				desired[key] = struct {
					sig   string
					build func() Connector
				}{
					sig: "fs:" + appID + ":" + sec + ":" + apiBase,
					build: func() Connector {
						return NewFeishuConnector(cs.manager, botID, appID, sec, apiBase)
					},
				}
			}
		}
	}

	var toStop []Connector
	var toStart []struct {
		key  string
		sig  string
		conn Connector
	}

	cs.mu.Lock()
	if cs.ctx == nil {
		cs.mu.Unlock()
		return
	}
	for k, cur := range cs.active {
		want, ok := desired[k]
		if !ok || want.sig != cur.sig {
			toStop = append(toStop, cur.conn)
			delete(cs.active, k)
		}
	}
	for k, state := range status {
		if cs.status[k] != state {
			log.Printf("bots: connector %s %s", k, state)
		}
	}
	for k, want := range desired {
		status[k] = cs.status[k]
		if _, ok := cs.active[k]; !ok {
			status[k] = "connecting"
			conn := want.build()
			cs.active[k] = runningConnector{sig: want.sig, conn: conn}
			toStart = append(toStart, struct {
				key  string
				sig  string
				conn Connector
			}{key: k, sig: want.sig, conn: conn})
		}
	}
	cs.status = status
	cs.mu.Unlock()

	for _, c := range toStop {
		_ = c.Stop()
	}
	for _, s := range toStart {
		if err := s.conn.Start(runCtx); err != nil {
			log.Printf("bots: connector %s failed to start", s.key)
			cs.mu.Lock()
			delete(cs.active, s.key)
			cs.status[s.key] = "failed"
			cs.mu.Unlock()
		}
	}
}
