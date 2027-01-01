package quota

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDroidWindowsKey(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	for _, tc := range []struct {
		name        string
		account     string
		blob        []byte
		want        []byte
		wantLookups int
	}{
		{name: "keyring", account: "auth-encryption-key", blob: []byte(base64.StdEncoding.EncodeToString(key)), want: key, wantLookups: 1},
		{name: "missing", account: "auth-encryption-key", wantLookups: 1},
		{name: "invalid", account: "auth-encryption-key", blob: []byte("invalid key"), wantLookups: 1},
		{name: "macOS account", account: "auth-encryption-key-security-cli"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			got := readDroidWindowsKey(tc.account, func(target string) []byte {
				calls++
				if target != "Factory CLI/auth-encryption-key" {
					t.Fatalf("unexpected Credential Manager target %q", target)
				}
				return tc.blob
			})
			if !bytes.Equal(got, tc.want) || calls != tc.wantLookups {
				t.Fatalf("key match = %v, credential lookups = %d, want %d", bytes.Equal(got, tc.want), calls, tc.wantLookups)
			}
		})
	}
}

func TestDroidQuotaEncryptedLogin(t *testing.T) {
	for _, tc := range []struct {
		file    string
		account string
	}{
		{file: "auth.v2.file"},
		{file: "auth.v2.loginkeychain", account: "auth-encryption-key-security-cli"},
		{file: "auth.v2.keyring", account: "auth-encryption-key"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			if tc.account != "" && runtime.GOOS != "darwin" {
				t.Skip("macOS Keychain backend")
			}
			home := t.TempDir()
			dir := filepath.Join(home, ".factory")
			if tc.account == "" {
				dir = filepath.Join(home, "factory-override")
			}
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			key := []byte("0123456789abcdef0123456789abcdef")
			nonce := []byte("0123456789abcdef")
			block, err := aes.NewCipher(key)
			if err != nil {
				t.Fatal(err)
			}
			gcm, err := cipher.NewGCMWithNonceSize(block, len(nonce))
			if err != nil {
				t.Fatal(err)
			}
			sealed := gcm.Seal(nil, nonce, []byte(`{"access_token":"synthetic-login","active_organization_id":"org-test"}`), nil)
			encode := base64.StdEncoding.EncodeToString
			tagStart := len(sealed) - gcm.Overhead()
			encrypted := encode(nonce) + ":" + encode(sealed[tagStart:]) + ":" + encode(sealed[:tagStart])
			if err := os.WriteFile(filepath.Join(dir, tc.file), []byte(encrypted), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.account == "" {
				if err := os.WriteFile(filepath.Join(dir, "auth.v2.key"), []byte(encode(key)), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			source := quotaSource{
				home: home,
				getenv: func(name string) string {
					if tc.account == "" && name == "FACTORY_HOME_OVERRIDE" {
						return dir
					}
					return ""
				},
				run: func(_ context.Context, bin string, _ []string, args ...string) ([]byte, error) {
					want := []string{"find-generic-password", "-s", "Factory CLI", "-a", tc.account, "-w"}
					if tc.account == "" || bin != "/usr/bin/security" || !slices.Equal(args, want) {
						t.Fatalf("unexpected Keychain command %s %v", bin, args)
					}
					return []byte(encode(key) + "\n"), nil
				},
				http: &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
					if r.Header.Get("Authorization") != "Bearer synthetic-login" {
						t.Error("missing OAuth authorization")
					}
					w := httptest.NewRecorder()
					switch r.URL.Path {
					case "/api/app/auth/me":
						w.WriteString(`{"organization":{"subscription":{"factoryTier":"test-plan"}}}`)
					case "/api/billing/limits":
						if r.Header.Get("X-Factory-Client") != "cli" || r.Header.Get("X-Factory-Org-Id") != "org-test" {
							t.Error("billing request did not carry the Droid client and active organization")
						}
						w.WriteString(`{"usesTokenRateLimitsBilling":true,"limits":{"standard":{"weekly":{"usedPercent":25}}}}`)
					default:
						t.Fatalf("unexpected path %s", r.URL.Path)
					}
					return w.Result(), nil
				})},
			}
			q, err := source.read(context.Background(), Target{Provider: providerDroid, Installed: true})
			if err != nil || q.Plan != "test-plan" || len(q.Windows) != 3 || q.Windows[1].UsedPercent != 25 {
				t.Fatalf("quota = %+v, err = %v", q, err)
			}
		})
	}
}

func TestDroidQuotaWithForbiddenAccountLookup(t *testing.T) {
	var paths []string
	source := quotaSource{
		getenv: func(name string) string {
			if name == "FACTORY_API_KEY" {
				return "fk-synthetic"
			}
			return ""
		},
		http: &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
			paths = append(paths, r.URL.Path)
			w := httptest.NewRecorder()
			switch r.URL.Path {
			case "/api/app/auth/me":
				w.WriteHeader(http.StatusForbidden)
			case "/api/billing/limits":
				if r.Header.Get("X-Factory-Client") != "web-app" {
					t.Error("billing request with an API key did not keep its existing client")
				}
				w.WriteString(`{"usesTokenRateLimitsBilling":true,"limits":{"standard":{"monthly":{"usedPercent":42}}}}`)
			default:
				t.Fatalf("unexpected path %s", r.URL.Path)
			}
			return w.Result(), nil
		})},
	}
	q, err := source.read(context.Background(), Target{Provider: providerDroid, Installed: true})
	if err != nil || len(q.Windows) != 3 || q.Windows[2].UsedPercent != 42 {
		t.Fatalf("quota = %+v, err = %v, requests = %v", q, err, paths)
	}
}

func TestDroidQuotaBillingLimitsAndSubscriptionFallback(t *testing.T) {
	now := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)

	// 1. Billing limits parser: active windows + expired 5h reset + Core pool + extra balance.
	limitsJSON := `{
		"usesTokenRateLimitsBilling": true,
		"extraUsageBalanceCents": 1550,
		"limits": {
			"standard": {
				"fiveHour": {"usedPercent": 88, "windowEnd": "2030-01-01T11:00:00Z"},
				"weekly": {"usedPercent": 42.5, "windowEnd": "2030-01-05T00:00:00Z"},
				"monthly": {"usedPercent": 15, "secondsRemaining": 86400}
			},
			"core": {
				"fiveHour": {"usedPercent": 10, "windowEnd": "2030-01-01T15:00:00Z"},
				"weekly": {"usedPercent": 5, "windowEnd": "2030-01-05T00:00:00Z"},
				"monthly": {"usedPercent": 2, "windowEnd": "2030-01-30T00:00:00Z"}
			}
		}
	}`
	q, ok, err := parseDroidBillingLimits([]byte(limitsJSON), now)
	if err != nil || !ok {
		t.Fatalf("parseDroidBillingLimits = %+v, ok=%v, err=%v", q, ok, err)
	}
	if len(q.Windows) != 6 {
		t.Fatalf("expected 6 windows (3 standard + 3 core), got %d: %+v", len(q.Windows), q.Windows)
	}
	// Expired 5h window without secondsRemaining resets to 0%.
	if q.Windows[0].Minutes != quotaFiveHours || q.Windows[0].UsedPercent != 0 || !q.Windows[0].ResetsAt.IsZero() {
		t.Fatalf("expired 5h window = %+v, want 0%% and zero reset", q.Windows[0])
	}
	if q.Windows[1].Minutes != quotaWeek || q.Windows[1].UsedPercent != 42.5 {
		t.Fatalf("weekly window = %+v", q.Windows[1])
	}
	if q.Windows[2].Minutes != quotaMonth || q.Windows[2].UsedPercent != 15 || !q.Windows[2].ResetsAt.Equal(now.Add(24*time.Hour)) {
		t.Fatalf("monthly window = %+v", q.Windows[2])
	}
	if q.Windows[3].Name != "Core" || q.Windows[3].UsedPercent != 10 {
		t.Fatalf("core 5h window = %+v", q.Windows[3])
	}
	if len(q.Details) != 1 || q.Details[0] != "Extra usage $15.50" {
		t.Fatalf("details = %v", q.Details)
	}

	// 2. Legacy subscription usage parser.
	subJSON := `{
		"usage": {
			"endDate": 1893456000000,
			"standard": {"userTokens": 250, "totalAllowance": 1000, "usedRatio": 0.25},
			"premium": {"userTokens": 40, "totalAllowance": 100}
		}
	}`
	subQ, err := parseDroidSubscriptionUsage([]byte(subJSON))
	if err != nil || len(subQ.Windows) != 2 {
		t.Fatalf("parseDroidSubscriptionUsage = %+v, %v", subQ, err)
	}
	if subQ.Windows[0].Name != "Standard" || subQ.Windows[0].UsedPercent != 25 || subQ.Windows[0].ResetsAt.Unix() != 1893456000 {
		t.Fatalf("standard window = %+v", subQ.Windows[0])
	}
	if subQ.Windows[1].Name != "Premium" || subQ.Windows[1].UsedPercent != 40 {
		t.Fatalf("premium window = %+v", subQ.Windows[1])
	}

	// 3. End-to-end quotaSource.droid with FACTORY_API_KEY hitting billing/limits.
	mkResp := func(status int, body string) *http.Response {
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
	}
	var seenAuthHeader string
	src := quotaSource{
		home: t.TempDir(),
		getenv: func(k string) string {
			if k == "FACTORY_API_KEY" {
				return "fk-synthetic-quota-key"
			}
			return ""
		},
		http: &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
			seenAuthHeader = r.Header.Get("Authorization")
			switch r.URL.Path {
			case droidAuthMePath:
				return mkResp(http.StatusOK, `{"userProfile":{"id":"usr-1"},"organization":{"subscription":{"factoryTier":"pro","orbSubscription":{"plan":{"name":"Factory Pro"}}}}}`), nil
			case droidBillingLimitsPath:
				return mkResp(http.StatusOK, `{"usesTokenRateLimitsBilling":true,"limits":{"standard":{"fiveHour":{"usedPercent":30,"secondsRemaining":3600},"weekly":{"usedPercent":20,"secondsRemaining":86400},"monthly":{"usedPercent":10,"secondsRemaining":172800}}}}`), nil
			default:
				return mkResp(http.StatusNotFound, `{}`), nil
			}
		})},
	}
	got, err := src.read(context.Background(), Target{Provider: providerDroid, Installed: true})
	if err != nil {
		t.Fatalf("quotaSource.read(droid billing limits): %v", err)
	}
	if seenAuthHeader != "Bearer fk-synthetic-quota-key" {
		t.Fatalf("Authorization = %q", seenAuthHeader)
	}
	if got.Plan != "Factory Pro" || len(got.Windows) != 3 || got.Windows[0].UsedPercent != 30 {
		t.Fatalf("unexpected billing limits quota: %+v", got)
	}

	// 4. End-to-end fallback to /api/organization/subscription/usage using encrypted auth.v2.file + auth.v2.key.
	home := t.TempDir()
	factoryDir := filepath.Join(home, ".factory")
	if err := os.MkdirAll(factoryDir, 0o700); err != nil {
		t.Fatal(err)
	}
	aesKey := []byte("0123456789abcdef0123456789abcdef")
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	iv := []byte("123456789012")
	sealed := gcm.Seal(nil, iv, []byte(`{"access_token":"jwt-synthetic-v2"}`), nil)
	tagStart := len(sealed) - gcm.Overhead()
	envBytes, err := json.Marshal(map[string]string{
		"iv":         base64.StdEncoding.EncodeToString(iv),
		"ciphertext": base64.StdEncoding.EncodeToString(sealed[:tagStart]),
		"tag":        base64.StdEncoding.EncodeToString(sealed[tagStart:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(factoryDir, "auth.v2.file"), envBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(factoryDir, "auth.v2.key"), []byte(base64.StdEncoding.EncodeToString(aesKey)), 0o600); err != nil {
		t.Fatal(err)
	}

	var seenUsageQuery string
	srcFallback := quotaSource{
		home:   home,
		getenv: func(string) string { return "" },
		http: &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Authorization") != "Bearer jwt-synthetic-v2" {
				return mkResp(http.StatusUnauthorized, `{}`), nil
			}
			switch r.URL.Path {
			case droidAuthMePath:
				return mkResp(http.StatusOK, `{"userProfile":{"id":"usr-99"},"organization":{"subscription":{"factoryTier":"team"}}}`), nil
			case droidBillingLimitsPath:
				if r.Header.Get("X-Factory-Client") != "web-app" {
					t.Error("legacy credential envelope did not keep its existing billing client")
				}
				return mkResp(http.StatusOK, `{"usesTokenRateLimitsBilling":false}`), nil
			case droidSubscriptionPath:
				seenUsageQuery = r.URL.RawQuery
				return mkResp(http.StatusOK, subJSON), nil
			default:
				return mkResp(http.StatusNotFound, `{}`), nil
			}
		})},
	}
	gotFallback, err := srcFallback.read(context.Background(), Target{Provider: providerDroid, Installed: true})
	if err != nil {
		t.Fatalf("quotaSource.read(droid fallback): %v", err)
	}
	if !strings.Contains(seenUsageQuery, "useCache=true") || !strings.Contains(seenUsageQuery, "userId=usr-99") {
		t.Fatalf("unexpected usage query: %q", seenUsageQuery)
	}
	if gotFallback.Plan != "team" || len(gotFallback.Windows) != 2 || gotFallback.Windows[0].UsedPercent != 25 {
		t.Fatalf("unexpected fallback quota: %+v", gotFallback)
	}

	// 5. Missing credentials returns ErrUnavailable.
	emptySrc := quotaSource{home: t.TempDir(), getenv: func(string) string { return "" }, http: &http.Client{}}
	if _, err := emptySrc.read(context.Background(), Target{Provider: providerDroid, Installed: true}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("empty creds err = %v, want ErrUnavailable", err)
	}
}
