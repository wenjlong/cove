package remote

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"cove/internal/core"
	"cove/internal/i18n"

	"golang.org/x/net/http2"
)

const (
	apnsProdBaseURL    = "https://api.push.apple.com"
	apnsSandboxBaseURL = "https://api.sandbox.push.apple.com"
)

var errAPNSUnregistered = errors.New("apns token unregistered")

// APNSConfig configures direct HTTP/2 push delivery to Apple Push Notification
// service without any third-party cloud relay.
type APNSConfig struct {
	KeyPath    string // Path to Apple .p8 AuthKey file
	KeyPEM     []byte // Optional raw PEM bytes (overrides KeyPath in tests)
	KeyID      string // 10-char APNs Key ID
	TeamID     string // 10-char Apple Developer Team ID (e.g. TEAM123456)
	BundleID   string // iOS App Bundle ID (default "dev.cove.mobile")
	Locale     string // BCP 47 locale for alert text (defaults to "en")
	Sandbox    bool   // Use api.sandbox.push.apple.com for Xcode debug builds
	BaseURL    string // Optional override for hermetic httptest servers
	HTTPClient *http.Client
}

// APNSClient signs ES256 provider JWTs and dispatches interactive PreToolUse
// approval notifications and ActivityKit Live Activity updates directly to APNs.
type APNSClient struct {
	key      *ecdsa.PrivateKey
	keyID    string
	teamID   string
	bundleID string
	locale   string
	baseURL  string
	httpCli  *http.Client
	auth     *AuthStore

	jwtMu     sync.Mutex
	cachedJWT string
	jwtIssued time.Time
}

// NewAPNSClient parses the ECDSA P-256 .p8 private key and builds an HTTP/2
// APNs client.
func NewAPNSClient(cfg APNSConfig, auth *AuthStore) (*APNSClient, error) {
	pemBytes := cfg.KeyPEM
	if len(pemBytes) == 0 {
		if strings.TrimSpace(cfg.KeyPath) == "" {
			return nil, errors.New("apns key path or PEM is required")
		}
		var err error
		pemBytes, err = os.ReadFile(cfg.KeyPath)
		if err != nil {
			return nil, fmt.Errorf("read apns key: %w", err)
		}
	}
	key, err := parseP8PrivateKey(pemBytes)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.KeyID) == "" || strings.TrimSpace(cfg.TeamID) == "" {
		return nil, errors.New("apns key_id and team_id are required")
	}

	bundleID := strings.TrimSpace(cfg.BundleID)
	if bundleID == "" {
		bundleID = "dev.cove.mobile"
	}
	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" {
		if cfg.Sandbox {
			baseURL = apnsSandboxBaseURL
		} else {
			baseURL = apnsProdBaseURL
		}
	}

	httpCli := cfg.HTTPClient
	if httpCli == nil {
		tr := &http.Transport{}
		_ = http2.ConfigureTransport(tr)
		httpCli = &http.Client{
			Transport: tr,
			Timeout:   10 * time.Second,
		}
	}

	return &APNSClient{
		key:      key,
		keyID:    strings.TrimSpace(cfg.KeyID),
		teamID:   strings.TrimSpace(cfg.TeamID),
		bundleID: bundleID,
		locale:   i18n.Normalize(cfg.Locale),
		baseURL:  strings.TrimRight(baseURL, "/"),
		httpCli:  httpCli,
		auth:     auth,
	}, nil
}

// OnApprovalRequested implements core.Notifier by sending an interactive
// COVE_APPROVAL push alert and refreshing any active Live Activities.
func (c *APNSClient) OnApprovalRequested(ap core.Approval, runningCount, pendingCount int) {
	if c == nil || c.auth == nil {
		return
	}
	targets := c.auth.SnapshotPushTargets()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		c.dispatchApproval(ctx, targets, ap, runningCount, pendingCount)
	}()
}

func (c *APNSClient) dispatchApproval(ctx context.Context, targets []PairedDevice, ap core.Approval, runningCount, pendingCount int) {
	headline := i18n.Tf(c.locale, "apns.approval.headline", map[string]any{
		"provider": ap.Provider,
		"command":  ap.Command,
	})
	for _, dev := range targets {
		if dev.APNSDeviceToken != "" {
			if err := c.SendApprovalAlert(ctx, dev.APNSDeviceToken, ap); errors.Is(err, errAPNSUnregistered) {
				_ = c.auth.ClearPushToken(dev.ID, dev.APNSDeviceToken, false)
			}
		}
		if dev.LiveActivityPushToken != "" {
			state := map[string]any{
				"runningCount":         runningCount,
				"pendingApprovalCount": pendingCount,
				"headline":             headline,
				"activeRepo":           ap.RepoName,
				"activeBranch":         ap.Branch,
				"activeProvider":       ap.Provider,
				"latencyMs":            0,
				"progress":             liveActivityProgressForCounts(runningCount, pendingCount),
				"activeThreadID":       ap.ThreadID,
			}
			if err := c.SendLiveActivityUpdate(ctx, dev.LiveActivityPushToken, state); errors.Is(err, errAPNSUnregistered) {
				_ = c.auth.ClearPushToken(dev.ID, dev.LiveActivityPushToken, true)
			}
		}
	}
}

// OnThreadNotification implements core.Notifier. APNs approval alerts and Live
// Activity updates are driven by OnApprovalRequested/OnThreadStatusChanged; no
// additional user-facing push is sent from this callback.
func (c *APNSClient) OnThreadNotification(core.ThreadNotification) {}

// OnThreadStatusChanged implements core.Notifier by pushing Live Activity updates.
func (c *APNSClient) OnThreadStatusChanged(th core.Thread, runningCount, pendingCount int) {
	if c == nil || c.auth == nil {
		return
	}
	targets := c.auth.SnapshotPushTargets()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		c.dispatchThreadStatus(ctx, targets, th, runningCount, pendingCount)
	}()
}

func (c *APNSClient) dispatchThreadStatus(ctx context.Context, targets []PairedDevice, th core.Thread, runningCount, pendingCount int) {
	state := map[string]any{
		"runningCount":         runningCount,
		"pendingApprovalCount": pendingCount,
		"headline":             th.Snippet,
		"activeRepo":           th.RepoName,
		"activeBranch":         th.Branch,
		"activeProvider":       th.Provider,
		"latencyMs":            0,
		"progress":             threadLiveActivityProgress(th),
		"activeThreadID":       th.ID,
	}
	for _, dev := range targets {
		if dev.LiveActivityPushToken != "" {
			if err := c.SendLiveActivityUpdate(ctx, dev.LiveActivityPushToken, state); errors.Is(err, errAPNSUnregistered) {
				_ = c.auth.ClearPushToken(dev.ID, dev.LiveActivityPushToken, true)
			}
		}
	}
}

func liveActivityProgressForCounts(runningCount, pendingCount int) float64 {
	total := runningCount + pendingCount
	if total <= 0 {
		return 1.0
	}
	if runningCount <= 0 {
		return 0.0
	}
	return float64(runningCount) / float64(total)
}

func threadLiveActivityProgress(th core.Thread) float64 {
	// Derive progress from actual plan steps on the most recent assistant message when present.
	for i := len(th.Messages) - 1; i >= 0; i-- {
		steps := th.Messages[i].PlanSteps
		if len(steps) == 0 {
			continue
		}
		done := 0
		for _, st := range steps {
			if st.Status == "done" || st.Status == "skipped" {
				done++
			}
		}
		return float64(done) / float64(len(steps))
	}
	switch strings.ToLower(strings.TrimSpace(th.Status)) {
	case "done", "completed", "idle", "error", "failed", "cancelled":
		return 1.0
	default:
		return 0.0
	}
}

// SendApprovalAlert sends an interactive lock-screen approval notification
// matching CoveNotificationManager's `COVE_APPROVAL` category.
func (c *APNSClient) SendApprovalAlert(ctx context.Context, deviceToken string, ap core.Approval) error {
	payload := map[string]any{
		"aps": map[string]any{
			"alert": map[string]any{
				"title": i18n.Tf(c.locale, "apns.approval.title", map[string]any{
					"provider": ap.Provider,
				}),
				"subtitle": fmt.Sprintf("%s · %s", ap.RepoName, ap.Branch),
				"body":     "$ " + ap.Command,
			},
			"sound":    "default",
			"category": "COVE_APPROVAL",
		},
		"approval_id": ap.ID,
		"thread_id":   ap.ThreadID,
	}
	return c.post(ctx, deviceToken, "alert", c.bundleID, payload)
}

// SendLiveActivityUpdate sends a remote ActivityKit content-state update.
func (c *APNSClient) SendLiveActivityUpdate(ctx context.Context, livePushToken string, contentState map[string]any) error {
	payload := map[string]any{
		"aps": map[string]any{
			"timestamp":     time.Now().Unix(),
			"event":         "update",
			"content-state": contentState,
		},
	}
	topic := c.bundleID + ".push-type.liveactivity"
	return c.post(ctx, livePushToken, "liveactivity", topic, payload)
}

func (c *APNSClient) post(ctx context.Context, token, pushType, topic string, payload any) error {
	jwtStr, err := c.providerJWT(time.Now().UTC())
	if err != nil {
		return err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/3/device/"+token, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("authorization", "bearer "+jwtStr)
	req.Header.Set("apns-topic", topic)
	req.Header.Set("apns-push-type", pushType)
	req.Header.Set("apns-priority", "10")
	req.Header.Set("content-type", "application/json")

	resp, err := c.httpCli.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusGone {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("%w: %s", errAPNSUnregistered, strings.TrimSpace(string(msg)))
	}
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("apns rejected (%d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

// providerJWT returns a cached ES256 JWT (regenerated every 45m per Apple's
// 20m-60m APNs provider token refresh window).
func (c *APNSClient) providerJWT(now time.Time) (string, error) {
	c.jwtMu.Lock()
	defer c.jwtMu.Unlock()

	if c.cachedJWT != "" && now.Sub(c.jwtIssued) < 45*time.Minute {
		return c.cachedJWT, nil
	}
	tok, err := signES256JWT(c.key, c.keyID, c.teamID, now)
	if err != nil {
		return "", err
	}
	c.cachedJWT = tok
	c.jwtIssued = now
	return tok, nil
}

// signES256JWT signs an APNs provider JWT using raw 64-byte IEEE P1363 (r||s)
// encoding as required by RFC 7515 / Apple APNs (not ASN.1 DER).
func signES256JWT(key *ecdsa.PrivateKey, keyID, teamID string, now time.Time) (string, error) {
	headerJSON, _ := json.Marshal(map[string]string{
		"alg": "ES256",
		"kid": keyID,
	})
	claimsJSON, _ := json.Marshal(map[string]any{
		"iss": teamID,
		"iat": now.Unix(),
	})
	signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)

	digest := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		return "", err
	}
	// P-256 curve order is 32 bytes; zero-pad r and s to exact 32-byte halves.
	const partSize = 32
	sig := make([]byte, partSize*2)
	r.FillBytes(sig[:partSize])
	s.FillBytes(sig[partSize:])

	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func parseP8PrivateKey(pemBytes []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("invalid PEM block in APNs .p8 key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		ecKey, ecErr := x509.ParseECPrivateKey(block.Bytes)
		if ecErr != nil {
			return nil, fmt.Errorf("parse APNs private key: %w", err)
		}
		if ecKey.Curve != elliptic.P256() {
			return nil, errors.New("APNs key must be an ECDSA P-256 private key")
		}
		return ecKey, nil
	}
	ecKey, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || ecKey.Curve != elliptic.P256() {
		return nil, errors.New("APNs key must be an ECDSA P-256 private key")
	}
	return ecKey, nil
}
