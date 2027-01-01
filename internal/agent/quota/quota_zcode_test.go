package quota

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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

func encryptZCodeV2(t *testing.T, mode, secret, plaintext string, seed byte) string {
	t.Helper()
	key := sha256.Sum256([]byte(secret))
	fpSum := sha256.Sum256(key[:])
	fp := hex.EncodeToString(fpSum[:])[:24]
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, gcm.NonceSize())
	nonce[0] = seed
	sealed := gcm.Seal(nil, nonce, []byte(plaintext), nil)
	ciphertext, tag := sealed[:len(plaintext)], sealed[len(plaintext):]
	encode := base64.RawURLEncoding.EncodeToString
	return "enc:v2:" + mode + ":" + fp + ":" + encode(nonce) + "." + encode(tag) + "." + encode(ciphertext)
}

func TestZCodeV2EnvAndOSCredentials(t *testing.T) {
	const id = zcodeChinaPlan
	secret32 := strings.Repeat("s", 32)
	setup := func(t *testing.T, creds map[string]string) string {
		t.Helper()
		dir := t.TempDir()
		v2 := filepath.Join(dir, "v2")
		if err := os.Mkdir(v2, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(v2, "provider_config.json"),
			[]byte(`{"schemaVersion":1,"config":{"defaultModelSelection":{"providerId":"`+id+`"}}}`), 0600); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(creds)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(v2, "credentials.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	makeCreds := func(mode, secret string) map[string]string {
		return map[string]string{
			"account-provider:" + id + ":identity":                                        encryptZCodeV2(t, mode, secret, "test@example.test", 1),
			"account-provider:coding-plan:" + id + ":account:test%40example.test:api-key": encryptZCodeV2(t, mode, secret, "mock-v2-key", 2),
		}
	}

	t.Run("enc:v2:env via ZCODE_CREDENTIAL_SECRET", func(t *testing.T) {
		dir := setup(t, makeCreds("env", secret32))
		s := quotaSource{getenv: func(k string) string {
			if k == "ZCODE_CREDENTIAL_SECRET" {
				return secret32
			}
			return ""
		}}
		host, key, configured, err := s.zcodeV2Login(dir)
		if err != nil || !configured || host != "open.bigmodel.cn" || key != "mock-v2-key" {
			t.Fatalf("got host=%q key=%q configured=%t err=%v", host, key, configured, err)
		}
	})

	t.Run("enc:v2:env via ZCODE_CREDENTIAL_SECRET_FILE preserves raw trailing newline", func(t *testing.T) {
		secretWithNewline := secret32 + "\n"
		dir := setup(t, makeCreds("env", secretWithNewline))
		secretFile := filepath.Join(t.TempDir(), "custom-secret")
		if err := os.WriteFile(secretFile, []byte(secretWithNewline), 0644); err != nil {
			t.Fatal(err)
		}
		s := quotaSource{getenv: func(k string) string {
			if k == "ZCODE_CREDENTIAL_SECRET_FILE" {
				return secretFile
			}
			return ""
		}}
		_, key, configured, err := s.zcodeV2Login(dir)
		if err != nil || !configured || key != "mock-v2-key" {
			t.Fatalf("got key=%q configured=%t err=%v", key, configured, err)
		}
		// Credentials encrypted without the trailing newline must not match the file with a newline.
		trimmedDir := setup(t, makeCreds("env", secret32))
		if _, _, _, err := s.zcodeV2Login(trimmedDir); !errors.Is(err, errQuotaRead) {
			t.Fatalf("mismatched newline err = %v, want errQuotaRead", err)
		}
	})

	t.Run("enc:v2:env rejects conflicting secret env and file, and preserves raw env secret", func(t *testing.T) {
		secretWithSpace := secret32 + " \n"
		dir := setup(t, makeCreds("env", secretWithSpace))
		sRaw := quotaSource{getenv: func(k string) string {
			if k == "ZCODE_CREDENTIAL_SECRET" {
				return secretWithSpace
			}
			return ""
		}}
		_, key, configured, err := sRaw.zcodeV2Login(dir)
		if err != nil || !configured || key != "mock-v2-key" {
			t.Fatalf("raw env secret failed: key=%q configured=%t err=%v", key, configured, err)
		}

		secretFile := filepath.Join(t.TempDir(), "conflict-secret")
		if err := os.WriteFile(secretFile, []byte(secretWithSpace), 0600); err != nil {
			t.Fatal(err)
		}
		sConflict := quotaSource{getenv: func(k string) string {
			switch k {
			case "ZCODE_CREDENTIAL_SECRET":
				return secretWithSpace
			case "ZCODE_CREDENTIAL_SECRET_FILE":
				return secretFile
			}
			return ""
		}}
		if _, _, _, err := sConflict.zcodeV2Login(dir); !errors.Is(err, errQuotaRead) {
			t.Fatalf("conflicting secret env + file err = %v, want errQuotaRead", err)
		}
	})

	t.Run("enc:v2:env via default credential-secret file and permission/size checks", func(t *testing.T) {
		dir := setup(t, makeCreds("env", secret32))
		secretPath := filepath.Join(dir, "v2", "credential-secret")
		if err := os.WriteFile(secretPath, []byte(secret32), 0600); err != nil {
			t.Fatal(err)
		}
		s := quotaSource{getenv: func(string) string { return "" }}
		_, key, configured, err := s.zcodeV2Login(dir)
		if err != nil || !configured || key != "mock-v2-key" {
			t.Fatalf("valid default secret file failed: key=%q configured=%t err=%v", key, configured, err)
		}

		// Too short (<32 bytes) must be rejected.
		if err := os.WriteFile(secretPath, []byte("short-secret"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := s.zcodeV2Login(dir); !errors.Is(err, errQuotaRead) {
			t.Fatalf("short secret file err = %v, want errQuotaRead", err)
		}

		// Too long (>4096 bytes) must be rejected.
		if err := os.WriteFile(secretPath, []byte(strings.Repeat("x", 4097)), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := s.zcodeV2Login(dir); !errors.Is(err, errQuotaRead) {
			t.Fatalf("oversized secret file err = %v, want errQuotaRead", err)
		}

		// Group/world-readable default file on non-Windows must be rejected.
		if runtime.GOOS != "windows" {
			if err := os.WriteFile(secretPath, []byte(secret32), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(secretPath, 0644); err != nil {
				t.Fatal(err)
			}
			if _, _, _, err := s.zcodeV2Login(dir); !errors.Is(err, errQuotaRead) {
				t.Fatalf("world-readable default secret file err = %v, want errQuotaRead", err)
			}
		}
	})

	t.Run("enc:v2:env wrong fingerprint or malformed enc returns errQuotaRead", func(t *testing.T) {
		dir := setup(t, makeCreds("env", secret32))
		s := quotaSource{getenv: func(k string) string {
			if k == "ZCODE_CREDENTIAL_SECRET" {
				return strings.Repeat("w", 32)
			}
			return ""
		}}
		if _, _, _, err := s.zcodeV2Login(dir); !errors.Is(err, errQuotaRead) {
			t.Fatalf("wrong secret err = %v, want errQuotaRead", err)
		}

		badDir := setup(t, map[string]string{
			"account-provider:" + id + ":identity": "enc:v9:corrupt",
		})
		if _, _, _, err := s.zcodeV2Login(badDir); !errors.Is(err, errQuotaRead) {
			t.Fatalf("malformed enc err = %v, want errQuotaRead", err)
		}
	})

	t.Run("enc:v2:os returns ErrOSKeychain", func(t *testing.T) {
		dir := setup(t, makeCreds("os", secret32))
		s := quotaSource{getenv: func(string) string { return "" }}
		_, key, configured, err := s.zcodeV2Login(dir)
		if !configured || key != "" || !errors.Is(err, ErrOSKeychain) {
			t.Fatalf("got key=%q configured=%t err=%v, want ErrOSKeychain", key, configured, err)
		}
	})

	t.Run("env var overrides work when v2 returns ErrOSKeychain or ErrNoPlan", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			setupDir func(t *testing.T) string
			envName  string
			wantHost string
			wantErr  error
		}{
			{
				name:     "os keychain",
				setupDir: func(t *testing.T) string { return setup(t, makeCreds("os", secret32)) },
				envName:  "BIGMODEL_API_KEY",
				wantHost: "open.bigmodel.cn",
				wantErr:  ErrOSKeychain,
			},
			{
				name: "no plan provider",
				setupDir: func(t *testing.T) string {
					dir := t.TempDir()
					v2 := filepath.Join(dir, "v2")
					if err := os.Mkdir(v2, 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(v2, "provider_config.json"),
						[]byte(`{"schemaVersion":1,"config":{"defaultModelSelection":{"providerId":"custom-provider"}}}`), 0600); err != nil {
						t.Fatal(err)
					}
					return dir
				},
				envName:  "ZAI_CODING_PLAN_API_KEY",
				wantHost: "api.z.ai",
				wantErr:  ErrNoPlan,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir := tc.setupDir(t)
				// Without env var override, returns the specific sentinel error.
				noEnv := quotaSource{
					getenv: func(k string) string {
						if k == "ZCODE_HOME" {
							return dir
						}
						return ""
					},
				}
				if _, err := noEnv.zcode(t.Context()); !errors.Is(err, tc.wantErr) {
					t.Fatalf("without env override err = %v, want %v", err, tc.wantErr)
				}

				// With explicit env var override, fetches quota using the env key.
				var gotHost string
				withEnv := quotaSource{
					getenv: func(k string) string {
						switch k {
						case "ZCODE_HOME":
							return dir
						case tc.envName:
							return "override-key"
						}
						return ""
					},
					http: &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
						gotHost = r.URL.Host
						w := httptest.NewRecorder()
						w.WriteString(`{"success":true,"data":{"level":"pro","limits":[{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":33}]}}`)
						return w.Result(), nil
					})},
				}
				q, err := withEnv.zcode(t.Context())
				if err != nil || gotHost != tc.wantHost || len(q.Windows) != 1 || q.Windows[0].UsedPercent != 33 {
					t.Fatalf("with env override: host=%q q=%+v err=%v", gotHost, q, err)
				}
			})
		}
	})
}

func TestZCodeQuotaHostAndHeaders(t *testing.T) {
	for _, tc := range []struct {
		url  string
		want string
	}{
		{"https://api.z.ai/api/paas/v4", "api.z.ai"},
		{"https://open.bigmodel.cn/api/paas/v4", "open.bigmodel.cn"},
		{"https://dev.bigmodel.cn/api/paas/v4", "dev.bigmodel.cn"},
		{"https://evil.example.test/api", ""},
		{"http://dev.bigmodel.cn/api", ""},
		{"https://dev.bigmodel.cn:8443/api", ""},
	} {
		if got := zcodeQuotaHost(tc.url); got != tc.want {
			t.Errorf("zcodeQuotaHost(%q) = %q, want %q", tc.url, got, tc.want)
		}
	}

	var gotAcceptLang, gotContentType, gotAuth string
	s := quotaSource{
		http: &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
			gotAcceptLang = r.Header.Get("Accept-Language")
			gotContentType = r.Header.Get("Content-Type")
			gotAuth = r.Header.Get("Authorization")
			w := httptest.NewRecorder()
			w.WriteString(`{"success":true,"data":{"limits":[{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":15}]}}`)
			return w.Result(), nil
		})},
	}
	if _, err := s.zcodeWeb(t.Context(), "dev.bigmodel.cn", "mock-key"); err != nil {
		t.Fatalf("zcodeWeb err = %v", err)
	}
	if gotAcceptLang != "en-US,en" || gotContentType != "application/json" || gotAuth != "mock-key" {
		t.Fatalf("headers = Accept-Language:%q Content-Type:%q Authorization:%q", gotAcceptLang, gotContentType, gotAuth)
	}
}

func TestZCodeTeamCodingPlanFallback(t *testing.T) {
	t.Run("falls back to team coding plan and caps at 3 unique printable-ASCII targets", func(t *testing.T) {
		var attempts []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "team-key" ||
				r.Header.Get("Accept-Language") != "en-US,en" ||
				r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("missing required ZCode headers on %s: %v", r.URL.RequestURI(), r.Header)
			}
			switch r.URL.Path {
			case zcodeUsagePath:
				if r.URL.Query().Get("type") == "" {
					_, _ = w.Write([]byte(`{"success":false,"code":500,"msg":"当前用户不存在Coding Plan"}`))
					return
				}
				if r.URL.Query().Get("type") != "2" {
					t.Errorf("unexpected type query: %q", r.URL.Query().Get("type"))
				}
				org := r.Header.Get("bigmodel-organization")
				proj := r.Header.Get("bigmodel-project")
				attempts = append(attempts, org+"/"+proj)
				if org == "org-2" && proj == "proj-2" {
					_, _ = w.Write([]byte(`{"success":true,"code":200,"data":{"level":"team-pro","limits":[{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":42}]}}`))
					return
				}
				_, _ = w.Write([]byte(`{"success":false,"code":500,"msg":"User has no coding plan"}`))
			case zcodeCustomerInfoPath:
				_, _ = w.Write([]byte(`{
					"success": true,
					"code": 200,
					"data": {
						"organizations": [
							{
								"organizationId": "org-1",
								"projects": [
									{"projectId": "proj-personal", "projectType": 1},
									{"projectId": "proj-1", "projectType": 2},
									{"projectId": "proj-1", "projectType": "2"},
									{"projectId": "bad\nproj", "projectType": 2},
									{"projectId": "非ASCII", "projectType": 2}
								]
							},
							{
								"organizationId": "org-2",
								"projects": [
									{"projectId": "proj-2", "projectType": "2"}
								]
							}
						]
					}
				}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()

		netClient := server.Client()
		s := quotaSource{
			http: &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
				local, err := http.NewRequestWithContext(r.Context(), r.Method, server.URL+r.URL.RequestURI(), nil)
				if err != nil {
					return nil, err
				}
				local.Header = r.Header.Clone()
				return netClient.Transport.RoundTrip(local)
			})},
		}
		q, err := s.zcodeWeb(t.Context(), "open.bigmodel.cn", "team-key")
		if err != nil || q.Plan != "team-pro" || len(q.Windows) != 1 || q.Windows[0].UsedPercent != 42 {
			t.Fatalf("team quota = %+v, err = %v", q, err)
		}
		if !slices.Equal(attempts, []string{"org-1/proj-1", "org-2/proj-2"}) {
			t.Fatalf("team attempts = %v, want [org-1/proj-1 org-2/proj-2]", attempts)
		}
	})

	t.Run("caps team probes at 3 and returns ErrNoPlan when none succeed", func(t *testing.T) {
		var attempts []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case zcodeUsagePath:
				if r.URL.Query().Get("type") == "2" {
					attempts = append(attempts, r.Header.Get("bigmodel-organization")+"/"+r.Header.Get("bigmodel-project"))
				}
				_, _ = w.Write([]byte(`{"success":false,"code":500,"msg":"No Coding Plan found"}`))
			case zcodeCustomerInfoPath:
				_, _ = w.Write([]byte(`{
					"success": true,
					"code": 200,
					"data": {
						"organizations": [{
							"organizationId": "org-a",
							"projects": [
								{"projectId": "p1", "projectType": 2},
								{"projectId": "p2", "projectType": "2"},
								{"projectId": "p3", "projectType": 2},
								{"projectId": "p4", "projectType": 2}
							]
						}]
					}
				}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()

		netClient := server.Client()
		s := quotaSource{
			http: &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
				local, err := http.NewRequestWithContext(r.Context(), r.Method, server.URL+r.URL.RequestURI(), nil)
				if err != nil {
					return nil, err
				}
				local.Header = r.Header.Clone()
				return netClient.Transport.RoundTrip(local)
			})},
		}
		if _, err := s.zcodeWeb(t.Context(), "open.bigmodel.cn", "team-key"); !errors.Is(err, ErrNoPlan) {
			t.Fatalf("err = %v, want ErrNoPlan", err)
		}
		if len(attempts) != 3 {
			t.Fatalf("team attempts = %v, want 3 capped attempts", attempts)
		}
	})
}

func TestParseZCodeQuotaIgnoresAnomalousFiveHourReset(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	validReset := now.Add(301 * time.Minute)
	anomalousReset := now.Add(301*time.Minute + time.Second)
	weeklyReset := now.Add(72 * time.Hour)

	payload := fmt.Sprintf(`{"success":true,"data":{"level":"pro","limits":[
		{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":20,"nextResetTime":%d},
		{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":30,"nextResetTime":%d},
		{"type":"TOKENS_LIMIT","unit":6,"number":1,"percentage":40,"nextResetTime":%d}
	]}}`, validReset.UnixMilli(), anomalousReset.UnixMilli(), weeklyReset.UnixMilli())

	q, err := parseZCodeQuotaAt([]byte(payload), now)
	if err != nil || len(q.Windows) != 3 {
		t.Fatalf("quota = %+v, err = %v", q, err)
	}
	if !q.Windows[0].ResetsAt.Equal(validReset) {
		t.Errorf("valid 5h reset = %v, want %v", q.Windows[0].ResetsAt, validReset)
	}
	if !q.Windows[1].ResetsAt.IsZero() {
		t.Errorf("anomalous 5h reset = %v, want zero time", q.Windows[1].ResetsAt)
	}
	if !q.Windows[2].ResetsAt.Equal(weeklyReset) {
		t.Errorf("weekly reset = %v, want %v", q.Windows[2].ResetsAt, weeklyReset)
	}
}

func encryptZCodeV2RawKey(t *testing.T, mode string, rawKey []byte, plaintext string, seed byte) string {
	t.Helper()
	fpSum := sha256.Sum256(rawKey)
	fp := hex.EncodeToString(fpSum[:12])
	block, err := aes.NewCipher(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, gcm.NonceSize())
	nonce[0] = seed
	sealed := gcm.Seal(nil, nonce, []byte(plaintext), nil)
	ciphertext, tag := sealed[:len(plaintext)], sealed[len(plaintext):]
	encode := base64.RawURLEncoding.EncodeToString
	return "enc:v2:" + mode + ":" + fp + ":" + encode(nonce) + "." + encode(tag) + "." + encode(ciphertext)
}

func TestZCodeV2OSKeychainOAuthTeamAndProviderRules(t *testing.T) {
	t.Run("decrypts enc:v2:os via OS keychain reader", func(t *testing.T) {
		if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
			t.Skip("OS keyring CLI lookup only applies on darwin/linux")
		}
		dir := t.TempDir()
		v2 := filepath.Join(dir, "v2")
		if err := os.Mkdir(v2, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(v2, "provider_config.json"),
			[]byte(`{"schemaVersion":1,"config":{"defaultModelSelection":{"providerId":"account:bigmodel-individual-coding-plan"}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		rawKey := bytes.Repeat([]byte{0x42}, 32)
		creds, _ := json.Marshal(map[string]string{
			"oauth:bigmodel:access_token": encryptZCodeV2RawKey(t, "os", rawKey, "synthetic-oauth-tok", 3),
		})
		credPath := filepath.Join(v2, "credentials.json")
		if err := os.WriteFile(credPath, creds, 0o600); err != nil {
			t.Fatal(err)
		}
		absCred, _ := filepath.Abs(credPath)
		wantAccountSum := sha256.Sum256([]byte(filepath.Clean(absCred)))
		wantAccount := hex.EncodeToString(wantAccountSum[:])

		var gotAccount string
		s := quotaSource{
			getenv: func(string) string { return "" },
			run: func(_ context.Context, _ string, _ []string, args ...string) ([]byte, error) {
				for i, a := range args {
					if (a == "-a" || a == "username") && i+1 < len(args) {
						gotAccount = args[i+1]
					}
				}
				return []byte(base64.RawURLEncoding.EncodeToString(rawKey) + "\n"), nil
			},
		}
		login, err := s.zcodeV2LoginCtx(t.Context(), dir)
		if err != nil || !login.configured || login.host != "open.bigmodel.cn" || login.key != "synthetic-oauth-tok" || !login.isOAuth {
			t.Fatalf("OS keychain OAuth login = %+v, err = %v", login, err)
		}
		if gotAccount != wantAccount {
			t.Fatalf("keychain account = %q, want %q", gotAccount, wantAccount)
		}
	})

	t.Run("supports team coding plan providerId and probes team first", func(t *testing.T) {
		dir := t.TempDir()
		v2 := filepath.Join(dir, "v2")
		if err := os.Mkdir(v2, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(v2, "provider_config.json"),
			[]byte(`{"schemaVersion":1,"config":{"defaultModelSelection":{"providerId":"account:bigmodel-team-coding-plan"}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		creds, _ := json.Marshal(map[string]string{
			"oauth:bigmodel:access_token": "Bearer team-oauth-token",
		})
		if err := os.WriteFile(filepath.Join(v2, "credentials.json"), creds, 0o600); err != nil {
			t.Fatal(err)
		}

		var paths []string
		s := quotaSource{
			getenv: func(k string) string {
				if k == "ZCODE_HOME" {
					return dir
				}
				return ""
			},
			http: &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
				paths = append(paths, r.URL.RequestURI())
				w := httptest.NewRecorder()
				switch r.URL.Path {
				case zcodeCustomerInfoPath:
					w.WriteString(`{"code":200,"data":{"organizations":[{"organizationId":"org-t","projects":[{"projectId":"proj-t","projectType":2}]}]}}`)
				case zcodeUsagePath:
					if r.URL.Query().Get("type") == "2" && r.Header.Get("bigmodel-organization") == "org-t" {
						w.WriteString(`{"code":200,"data":{"level":"team-pro","limits":[{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":27}]}}`)
						return w.Result(), nil
					}
					w.WriteHeader(http.StatusNotFound)
				}
				return w.Result(), nil
			})},
		}
		q, err := s.zcode(t.Context())
		if err != nil || q.Plan != "team-pro" || len(q.Windows) != 1 || q.Windows[0].UsedPercent != 27 {
			t.Fatalf("team plan quota = %+v, err = %v", q, err)
		}
		if len(paths) < 2 || paths[0] != zcodeCustomerInfoPath {
			t.Fatalf("expected team probe first, got paths=%v", paths)
		}
	})

	t.Run("supports bigmodel-api providerRule with or without defaultModelSelection", func(t *testing.T) {
		for _, withDefault := range []bool{true, false} {
			dir := t.TempDir()
			v2 := filepath.Join(dir, "v2")
			if err := os.Mkdir(v2, 0o700); err != nil {
				t.Fatal(err)
			}
			cfg := `{"schemaVersion":1,"config":{"providerConfigRules":{"providerRules":[{"providerId":"my-bm","templateId":"bigmodel-api","enabled":true,"config":{"access":{"type":"zhipu-coding-plan-api-key","apiKey":"rule-plan-key"}}}]}}}`
			if withDefault {
				cfg = `{"schemaVersion":1,"config":{"defaultModelSelection":{"providerId":"my-bm"},"providerConfigRules":{"providerRules":[{"providerId":"my-bm","templateId":"bigmodel-api","enabled":true,"config":{"access":{"type":"zhipu-coding-plan-api-key","apiKey":"rule-plan-key"}}}]}}}`
			}
			if err := os.WriteFile(filepath.Join(v2, "provider_config.json"), []byte(cfg), 0o600); err != nil {
				t.Fatal(err)
			}
			s := quotaSource{getenv: func(string) string { return "" }}
			host, key, configured, err := s.zcodeV2Login(dir)
			if err != nil || !configured || host != "open.bigmodel.cn" || key != "rule-plan-key" {
				t.Fatalf("withDefault=%t: host=%q key=%q configured=%t err=%v", withDefault, host, key, configured, err)
			}
		}
	})

	t.Run("supports oauth-only credentials without defaultModelSelection and desktop dataBaseDir", func(t *testing.T) {
		base := t.TempDir()
		defaultHome := t.TempDir()
		if err := os.MkdirAll(filepath.Join(defaultHome, ".zcode", "v2"), 0o700); err != nil {
			t.Fatal(err)
		}
		settingRaw, _ := json.Marshal(map[string]string{"dataBaseDir": base})
		if err := os.WriteFile(filepath.Join(defaultHome, ".zcode", "v2", "setting.json"), settingRaw, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(base, ".zcode", "v2"), 0o700); err != nil {
			t.Fatal(err)
		}
		creds, _ := json.Marshal(map[string]string{
			"oauth:active_provider":       "bigmodel",
			"oauth:bigmodel:access_token": "oauth-only-tok",
		})
		if err := os.WriteFile(filepath.Join(base, ".zcode", "v2", "credentials.json"), creds, 0o600); err != nil {
			t.Fatal(err)
		}
		var sawBearer bool
		s := quotaSource{
			home:   defaultHome,
			getenv: func(string) string { return "" },
			http: &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
				w := httptest.NewRecorder()
				if r.Header.Get("Authorization") == "oauth-only-tok" {
					w.WriteHeader(http.StatusUnauthorized)
					return w.Result(), nil
				}
				if r.Header.Get("Authorization") == "Bearer oauth-only-tok" {
					sawBearer = true
					// Omit "success" field to verify code=200 responses without success parse cleanly.
					w.WriteString(`{"code":200,"msg":"操作成功","data":{"level":"pro","limits":[{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":18}]}}`)
					return w.Result(), nil
				}
				w.WriteHeader(http.StatusForbidden)
				return w.Result(), nil
			})},
		}
		q, err := s.zcode(t.Context())
		if err != nil || !sawBearer || q.Plan != "pro" || len(q.Windows) != 1 || q.Windows[0].UsedPercent != 18 {
			t.Fatalf("oauth-only + dataBaseDir quota = %+v, sawBearer=%t, err=%v", q, sawBearer, err)
		}
	})

	t.Run("supports Start Plan billing balance endpoint via zcodejwttoken", func(t *testing.T) {
		dir := t.TempDir()
		v2 := filepath.Join(dir, "v2")
		if err := os.Mkdir(v2, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(v2, "provider_config.json"),
			[]byte(`{"schemaVersion":1,"config":{"defaultModelSelection":{"providerId":"account:bigmodel-start-plan"}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		creds, _ := json.Marshal(map[string]string{
			"zcodejwttoken": "synthetic-start-jwt",
		})
		if err := os.WriteFile(filepath.Join(v2, "credentials.json"), creds, 0o600); err != nil {
			t.Fatal(err)
		}
		s := quotaSource{
			getenv: func(k string) string {
				if k == "ZCODE_HOME" {
					return dir
				}
				return ""
			},
			http: &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != zcodeStartBalanceURL || r.Header.Get("Authorization") != "Bearer synthetic-start-jwt" {
					t.Errorf("unexpected Start Plan request: %s auth=%q", r.URL.String(), r.Header.Get("Authorization"))
				}
				w := httptest.NewRecorder()
				w.WriteString(`{"code":0,"data":{"plans":[{"name":"Start Plan"}],"balances":[{"show_name":"GLM-5.4","total_units":1000,"remaining_units":750,"expires_at":1800000000}]}}`)
				return w.Result(), nil
			})},
		}
		q, err := s.zcode(t.Context())
		if err != nil || q.Plan != "Start Plan" || len(q.Windows) != 1 || q.Windows[0].Name != "GLM-5.4" || q.Windows[0].UsedPercent != 25 {
			t.Fatalf("start plan quota = %+v, err = %v", q, err)
		}
	})

	t.Run("parses BigModel quota without success field and falls back to label on unknown unit", func(t *testing.T) {
		payload := `{"code":200,"msg":"操作成功","data":{"level":"pro","limits":[{"type":"TOKENS_LIMIT","unit":99,"number":1,"percentage":44}]}}`
		q, err := parseZCodeQuota([]byte(payload))
		if err != nil || q.Plan != "pro" || len(q.Windows) != 1 || q.Windows[0].Name != "Tokens" || q.Windows[0].UsedPercent != 44 {
			t.Fatalf("parsed = %+v, err = %v", q, err)
		}
	})
}
