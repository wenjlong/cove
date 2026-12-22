// Package remote exposes Cove's headless engine over a secure HTTP + SSE API
// designed for Tailscale (`tailscale serve`) and direct APNs push delivery.
package remote

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidPairCode = errors.New("invalid or expired pairing code")
	ErrUnauthorized    = errors.New("unauthorized")
	ErrDeviceNotFound  = errors.New("device not found")
)

const (
	ScopeWorkspace = "workspace"
	ScopeTerminal  = "terminal"
	ScopeAdmin     = "admin"

	DeviceKindMobile  = "mobile"
	DeviceKindDesktop = "desktop"
)

// NormalizeScopes canonicalizes device permission scopes. Workspace access is
// always included so legacy paired mobile clients keep working unchanged.
func NormalizeScopes(raw []string) []string {
	hasTerminal, hasAdmin := false, false
	for _, s := range raw {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case ScopeTerminal:
			hasTerminal = true
		case ScopeAdmin:
			hasAdmin = true
		}
	}
	out := []string{ScopeWorkspace}
	if hasTerminal {
		out = append(out, ScopeTerminal)
	}
	if hasAdmin {
		out = append(out, ScopeAdmin)
	}
	return out
}

// HasScope reports whether the paired device is granted the given scope.
func (d PairedDevice) HasScope(scope string) bool {
	target := strings.ToLower(strings.TrimSpace(scope))
	if target == "" || target == ScopeWorkspace {
		return true
	}
	for _, s := range d.Scopes {
		if strings.EqualFold(strings.TrimSpace(s), target) {
			return true
		}
	}
	return false
}

// PairedDevice records one authorized remote client (mobile or desktop).
// Only the SHA-256 hash of the issued bearer token is persisted on disk.
type PairedDevice struct {
	ID                    string    `json:"id"`
	ClientID              string    `json:"client_id,omitempty"`
	Kind                  string    `json:"kind,omitempty"`
	Name                  string    `json:"name"`
	Scopes                []string  `json:"scopes,omitempty"`
	TokenHash             string    `json:"token_hash"`
	APNSDeviceToken       string    `json:"apns_device_token,omitempty"`
	LiveActivityPushToken string    `json:"live_activity_push_token,omitempty"`
	PairedAt              time.Time `json:"paired_at"`
	LastSeenAt            time.Time `json:"last_seen_at"`
}

// PublicDevice is the redacted device view returned over the API.
type PublicDevice struct {
	ID           string    `json:"id"`
	Kind         string    `json:"kind,omitempty"`
	Name         string    `json:"name"`
	Scopes       []string  `json:"scopes"`
	HasAPNS      bool      `json:"has_apns"`
	HasLiveToken bool      `json:"has_live_token"`
	PairedAt     time.Time `json:"paired_at"`
	LastSeenAt   time.Time `json:"last_seen_at"`
}

type pairingTicket struct {
	code      string
	scopes    []string
	expiresAt time.Time
}

// AuthStore manages short-lived one-time pairing codes and persistent paired
// device tokens with atomic 0600 file storage.
type AuthStore struct {
	mu      sync.RWMutex
	path    string
	devices map[string]*PairedDevice
	tickets map[string]pairingTicket
}

// NewAuthStore loads paired devices from path (if it exists) and returns a
// ready AuthStore. Empty path keeps storage in memory (useful for unit tests).
func NewAuthStore(path string) (*AuthStore, error) {
	s := &AuthStore{
		path:    path,
		devices: map[string]*PairedDevice{},
		tickets: map[string]pairingTicket{},
	}
	if path != "" {
		raw, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if len(raw) > 0 {
			var list []*PairedDevice
			if err := json.Unmarshal(raw, &list); err != nil {
				return nil, err
			}
			// Re-pairing rotates credentials. A later request with an old token
			// must not make it win over a more recent pairing.
			latest := make(map[string]*PairedDevice)
			changed := false
			for _, d := range list {
				if d == nil || d.ID == "" || d.TokenHash == "" {
					continue
				}
				d.ClientID = strings.TrimSpace(d.ClientID)
				d.Scopes = NormalizeScopes(d.Scopes)
				if d.Kind == "" {
					if strings.HasPrefix(d.ClientID, "desktop-") {
						d.Kind = DeviceKindDesktop
					} else {
						d.Kind = DeviceKindMobile
					}
				}
				if d.ClientID != "" {
					if old := latest[d.ClientID]; old != nil {
						changed = true
						if old.PairedAt.After(d.PairedAt) {
							continue
						}
						delete(s.devices, old.ID)
					}
					latest[d.ClientID] = d
				}
				s.devices[d.ID] = d
			}
			if changed {
				if err := s.persistLocked(); err != nil {
					return nil, err
				}
			}
		}
	}
	return s, nil
}

// CreatePairingCode generates a single-use random pairing code valid for ttl
// with workspace scope.
func (s *AuthStore) CreatePairingCode(ttl time.Duration) string {
	return s.CreatePairingCodeWithScopes(ttl, nil)
}

// CreatePairingCodeWithScopes generates a single-use pairing code granting
// the specified scopes (always including ScopeWorkspace).
func (s *AuthStore) CreatePairingCodeWithScopes(ttl time.Duration, scopes []string) string {
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	code := strings.ToUpper(randomTokenHex(4)) // 8 hex chars, easy to scan or type
	s.mu.Lock()
	s.pruneExpiredTicketsLocked(time.Now())
	s.tickets[code] = pairingTicket{
		code:      code,
		scopes:    NormalizeScopes(scopes),
		expiresAt: time.Now().Add(ttl),
	}
	s.mu.Unlock()
	return code
}

// ExchangePairingCode validates and consumes code, issuing a new long-lived
// bearer token and persisting the hashed device record.
func (s *AuthStore) ExchangePairingCode(code, deviceName string) (PairedDevice, string, error) {
	return s.ExchangePairingCodeForClient(code, deviceName, "")
}

// ExchangePairingCodeForClient validates code and replaces any previous paired
// record matching clientID so re-pairing the same physical device never creates
// duplicate ghost entries.
func (s *AuthStore) ExchangePairingCodeForClient(code, deviceName, clientID string) (PairedDevice, string, error) {
	return s.ExchangePairingCodeWithKind(code, deviceName, clientID, "")
}

// ExchangePairingCodeWithKind exchanges a pairing code while recording device kind
// ("mobile" or "desktop") and applying the pairing ticket's granted scopes.
func (s *AuthStore) ExchangePairingCodeWithKind(code, deviceName, clientID, kind string) (PairedDevice, string, error) {
	norm := strings.ToUpper(strings.TrimSpace(code))
	now := time.Now().UTC()

	s.mu.Lock()
	defer s.mu.Unlock()

	s.pruneExpiredTicketsLocked(now)
	tk, ok := s.tickets[norm]
	if !ok || now.After(tk.expiresAt) {
		return PairedDevice{}, "", ErrInvalidPairCode
	}
	delete(s.tickets, norm)

	rawToken := "cove_" + randomTokenBase64(32)
	name := strings.TrimSpace(deviceName)
	cid := strings.TrimSpace(clientID)
	k := strings.ToLower(strings.TrimSpace(kind))
	if k != DeviceKindDesktop && k != DeviceKindMobile {
		if strings.HasPrefix(cid, "desktop-") {
			k = DeviceKindDesktop
		} else {
			k = DeviceKindMobile
		}
	}
	if name == "" {
		if k == DeviceKindDesktop {
			name = "Cove Desktop"
		} else {
			name = "iPhone"
		}
	}
	previous := maps.Clone(s.devices)
	if cid != "" {
		for id, existing := range s.devices {
			if existing.ClientID == cid {
				delete(s.devices, id)
			}
		}
	}
	dev := &PairedDevice{
		ID:         "dev-" + randomTokenHex(4),
		ClientID:   cid,
		Kind:       k,
		Name:       name,
		Scopes:     NormalizeScopes(tk.scopes),
		TokenHash:  hashToken(rawToken),
		PairedAt:   now,
		LastSeenAt: now,
	}
	s.devices[dev.ID] = dev
	if err := s.persistLocked(); err != nil {
		s.devices = previous
		return PairedDevice{}, "", err
	}
	return *dev, rawToken, nil
}

// Authenticate verifies a bearer token in constant time and returns the device.
func (s *AuthStore) Authenticate(rawToken string) (PairedDevice, error) {
	tok := strings.TrimSpace(rawToken)
	if tok == "" {
		return PairedDevice{}, ErrUnauthorized
	}
	sum := hashToken(tok)

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, dev := range s.devices {
		if subtle.ConstantTimeCompare([]byte(dev.TokenHash), []byte(sum)) == 1 {
			dev.LastSeenAt = time.Now().UTC()
			return *dev, nil
		}
	}
	return PairedDevice{}, ErrUnauthorized
}

// UpdatePushTokens stores the device's APNs device token and/or ActivityKit
// Live Activity remote push token.
func (s *AuthStore) UpdatePushTokens(deviceID, apnsToken, liveActivityToken string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	dev, ok := s.devices[deviceID]
	if !ok {
		return ErrUnauthorized
	}
	if t := strings.TrimSpace(apnsToken); t != "" {
		dev.APNSDeviceToken = t
	}
	if t := strings.TrimSpace(liveActivityToken); t != "" {
		dev.LiveActivityPushToken = t
	}
	dev.LastSeenAt = time.Now().UTC()
	return s.persistLocked()
}

// ClearPushToken removes token from deviceID only if it still matches the stored
// token (so a concurrent re-registration is never clobbered by a stale APNs 410).
func (s *AuthStore) ClearPushToken(deviceID, token string, isLiveActivity bool) error {
	target := strings.TrimSpace(token)
	if deviceID == "" || target == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dev, ok := s.devices[deviceID]
	if !ok {
		return nil
	}
	changed := false
	if isLiveActivity {
		if dev.LiveActivityPushToken == target {
			dev.LiveActivityPushToken = ""
			changed = true
		}
	} else {
		if dev.APNSDeviceToken == target {
			dev.APNSDeviceToken = ""
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return s.persistLocked()
}

// ListDevices returns all paired devices with token hashes redacted.
func (s *AuthStore) ListDevices() []PublicDevice {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]PublicDevice, 0, len(s.devices))
	for _, d := range s.devices {
		out = append(out, d.Public())
	}
	return out
}

// Public returns the redacted API view of this paired device.
func (d PairedDevice) Public() PublicDevice {
	kind := d.Kind
	if kind == "" {
		if strings.HasPrefix(d.ClientID, "desktop-") {
			kind = DeviceKindDesktop
		} else {
			kind = DeviceKindMobile
		}
	}
	return PublicDevice{
		ID:           d.ID,
		Kind:         kind,
		Name:         d.Name,
		Scopes:       NormalizeScopes(d.Scopes),
		HasAPNS:      d.APNSDeviceToken != "",
		HasLiveToken: d.LiveActivityPushToken != "",
		PairedAt:     d.PairedAt,
		LastSeenAt:   d.LastSeenAt,
	}
}

// UpdateDeviceScopes updates the granted scopes for deviceID and persists atomically.
func (s *AuthStore) UpdateDeviceScopes(deviceID string, scopes []string) (PublicDevice, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	dev, ok := s.devices[deviceID]
	if !ok {
		return PublicDevice{}, ErrDeviceNotFound
	}
	prev := dev.Scopes
	dev.Scopes = NormalizeScopes(scopes)
	if err := s.persistLocked(); err != nil {
		dev.Scopes = prev
		return PublicDevice{}, err
	}
	return dev.Public(), nil
}

// SnapshotPushTargets returns a copy of all paired devices for push dispatch.
func (s *AuthStore) SnapshotPushTargets() []PairedDevice {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]PairedDevice, 0, len(s.devices))
	for _, d := range s.devices {
		out = append(out, *d)
	}
	return out
}

// RevokeDevice removes deviceID immediately so its bearer token is rejected.
func (s *AuthStore) RevokeDevice(deviceID string) bool {
	revoked, _ := s.revokeDevice(deviceID)
	return revoked
}

func (s *AuthStore) revokeDevice(deviceID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	dev, ok := s.devices[deviceID]
	if !ok {
		return false, nil
	}
	delete(s.devices, deviceID)
	if err := s.persistLocked(); err != nil {
		s.devices[deviceID] = dev
		return false, err
	}
	return true, nil
}

func (s *AuthStore) pruneExpiredTicketsLocked(now time.Time) {
	for k, tk := range s.tickets {
		if now.After(tk.expiresAt) {
			delete(s.tickets, k)
		}
	}
}

func (s *AuthStore) persistLocked() error {
	if s.path == "" {
		return nil
	}
	list := make([]*PairedDevice, 0, len(s.devices))
	for _, d := range s.devices {
		list = append(list, d)
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func randomTokenHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randomTokenBase64(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

const (
	defaultPairMaxFailures = 10
	defaultPairMaxTotal    = 60
	defaultPairWindow      = time.Minute
	pairRateLimiterMaxKeys = 1024
)

type pairAttemptBucket struct {
	windowStart time.Time
	failures    int
	total       int
}

// pairRateLimiter enforces a bounded per-client-IP window on POST /api/v1/pair
// to deter brute-force pairing code guessing while allowing legitimate retries.
type pairRateLimiter struct {
	mu          sync.Mutex
	maxFailures int
	maxTotal    int
	window      time.Duration
	now         func() time.Time
	buckets     map[string]*pairAttemptBucket
}

func newPairRateLimiter() *pairRateLimiter {
	return &pairRateLimiter{
		maxFailures: defaultPairMaxFailures,
		maxTotal:    defaultPairMaxTotal,
		window:      defaultPairWindow,
		now:         func() time.Time { return time.Now().UTC() },
		buckets:     make(map[string]*pairAttemptBucket),
	}
}

func pairClientKey(r *http.Request) string {
	if r == nil {
		return "unknown"
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	if addr := strings.TrimSpace(r.RemoteAddr); addr != "" {
		return addr
	}
	return "unknown"
}

func (l *pairRateLimiter) bucketLocked(key string, now time.Time) *pairAttemptBucket {
	if len(l.buckets) >= pairRateLimiterMaxKeys {
		for k, b := range l.buckets {
			if now.Sub(b.windowStart) >= l.window {
				delete(l.buckets, k)
			}
		}
	}
	b, ok := l.buckets[key]
	if !ok || now.Sub(b.windowStart) >= l.window {
		b = &pairAttemptBucket{windowStart: now}
		l.buckets[key] = b
	}
	return b
}

func (l *pairRateLimiter) allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b := l.bucketLocked(key, now)
	if b.failures >= l.maxFailures || b.total >= l.maxTotal {
		rem := l.window - now.Sub(b.windowStart)
		if rem <= 0 {
			return true, 0
		}
		return false, time.Duration(math.Ceil(rem.Seconds())) * time.Second
	}
	b.total++
	return true, 0
}

func (l *pairRateLimiter) recordFailure(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.bucketLocked(key, l.now())
	b.failures++
}
