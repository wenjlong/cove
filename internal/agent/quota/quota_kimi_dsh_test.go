package quota

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDSHQuotaParsingAndCredentials(t *testing.T) {
	payload := `{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"100.00","granted_balance":"10.00","topped_up_balance":"90.00"}]}`
	q, err := parseDSHQuota([]byte(payload))
	if err != nil {
		t.Fatalf("parseDSHQuota: %v", err)
	}
	if len(q.Details) == 0 || !strings.Contains(q.Details[0], "100.00") || !strings.Contains(q.Details[0], "CNY") {
		t.Fatalf("Details = %+v", q.Details)
	}

	home := t.TempDir()
	dshDir := filepath.Join(home, ".dsh")
	if err := os.MkdirAll(dshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dshDir, ".credentials.yaml"), []byte("deepseek:\n  apiKey: sk-ds-synthetic\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var gotHost, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHost = r.Host
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()

	client := &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
		clone := r.Clone(r.Context())
		clone.URL.Scheme = "http"
		clone.URL.Host = strings.TrimPrefix(srv.URL, "http://")
		clone.Host = r.URL.Host
		return http.DefaultTransport.RoundTrip(clone)
	})}
	src := quotaSource{home: home, getenv: func(string) string { return "" }, http: client}
	got, err := src.read(context.Background(), Target{Provider: providerDSH, Installed: true})
	if err != nil {
		t.Fatalf("src.read(dsh): %v", err)
	}
	if gotHost != "api.deepseek.com" || gotAuth != "Bearer sk-ds-synthetic" {
		t.Fatalf("request host=%q auth=%q, want api.deepseek.com / Bearer sk-ds-synthetic", gotHost, gotAuth)
	}
	if len(got.Details) == 0 {
		t.Fatalf("got quota = %+v", got)
	}
}

func TestDSHQuotaCredentialPrecedence(t *testing.T) {
	dir := t.TempDir()
	managed := filepath.Join(dir, ".credentials.yaml")
	records := "version: 1\nrecords:\n  test-plugin/example:\n    kind: api-key\n    env:\n      DEEPSEEK_API_KEY: mock-plugin-key\n"
	if err := os.WriteFile(managed, []byte(records+"refs:\n  DEEPSEEK_API_KEY: mock-saved\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("OTHER_KEY=unused\nexport DEEPSEEK_API_KEY = 'mock-dotenv' # comment\n"), 0600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"DSH_HOME": dir, "DEEPSEEK_API_KEY": "mock-process"}
	source := quotaSource{getenv: func(name string) string { return env[name] }}
	if got := source.dshToken(); got != "mock-saved" {
		t.Errorf("expected managed credentials to take precedence")
	}
	if err := os.WriteFile(managed, []byte(records), 0600); err != nil {
		t.Fatal(err)
	}
	if got := source.dshToken(); got != "mock-process" {
		t.Errorf("expected the process environment before the harness .env, without using a plugin key")
	}
	delete(env, "DEEPSEEK_API_KEY")
	if got := source.dshToken(); got != "mock-dotenv" {
		t.Errorf("expected the harness .env fallback")
	}
}

func TestKimiQuotaParsingAndCredentials(t *testing.T) {
	payload := `{
		"user": {"membership": {"level": "LEVEL_ADVANCED"}},
		"usage": {"limit": "100", "used": "33", "remaining": "67", "resetTime": "2030-01-08T00:00:00Z"},
		"limits": [{
			"window": {"duration": 300, "timeUnit": "TIME_UNIT_MINUTE"},
			"detail": {"limit": "100", "used": "25", "remaining": "75", "resetTime": "2030-01-01T05:00:00Z"}
		}]
	}`
	q, err := parseKimiQuota([]byte(payload))
	if err != nil {
		t.Fatalf("parseKimiQuota: %v", err)
	}
	if q.Plan != "Advanced" {
		t.Fatalf("Plan = %q, want Advanced", q.Plan)
	}
	if len(q.Windows) != 2 {
		t.Fatalf("len(Windows) = %d, want 2: %+v", len(q.Windows), q.Windows)
	}
	if q.Windows[0].Minutes != 300 || q.Windows[0].UsedPercent != 25 {
		t.Fatalf("Windows[0] = %+v, want 300m @ 25%%", q.Windows[0])
	}
	if q.Windows[1].Minutes != quotaWeek || q.Windows[1].UsedPercent != 33 {
		t.Fatalf("Windows[1] = %+v, want weekly @ 33%%", q.Windows[1])
	}

	home := t.TempDir()
	cfgDir := filepath.Join(home, ".kimi-code")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte("[providers.\"managed:kimi-code\"]\nbase_url = \"https://api.kimi.ai/coding/v1\"\napi_key = \"sk-kimi-synthetic\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var gotHost, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHost = r.Host
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()

	client := &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
		clone := r.Clone(r.Context())
		clone.URL.Scheme = "http"
		clone.URL.Host = strings.TrimPrefix(srv.URL, "http://")
		clone.Host = r.URL.Host
		return http.DefaultTransport.RoundTrip(clone)
	})}
	src := quotaSource{home: home, getenv: func(string) string { return "" }, http: client}
	got, err := src.read(context.Background(), Target{Provider: providerKimi, Installed: true})
	if err != nil {
		t.Fatalf("src.read(kimi): %v", err)
	}
	if gotHost != "api.kimi.ai" || gotAuth != "Bearer sk-kimi-synthetic" {
		t.Fatalf("request host=%q auth=%q, want api.kimi.ai / Bearer sk-kimi-synthetic", gotHost, gotAuth)
	}
	if len(got.Windows) != 2 {
		t.Fatalf("got quota = %+v", got)
	}
}

func TestKimiQuotaReadsCLIFileLoginsAndManagedUsage(t *testing.T) {
	for _, tc := range []struct {
		name, override, dir, credentials, config, wantHost string
	}{
		{name: "current CLI", dir: ".kimi-code", credentials: "kimi-code.json", wantHost: "api.kimi.com"},
		{name: "legacy with custom home", override: "KIMI_SHARE_DIR", dir: "legacy-kimi", credentials: "kimi-code.json", wantHost: "api.kimi.com"},
		{
			name: "scoped current login", override: "KIMI_CODE_HOME", dir: "custom-kimi",
			credentials: "kimi-code-env-0123456789abcdef.json", wantHost: "api.kimi.ai",
			config: "[providers.\"managed:kimi-code\"]\nbase_url = \"https://api.kimi.ai/coding/v1\"\n" +
				"[providers.\"managed:kimi-code\".oauth]\nstorage = \"file\"\nkey = \"oauth/kimi-code-env-0123456789abcdef\"\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			dir := filepath.Join(home, tc.dir)
			credentials := filepath.Join(dir, "credentials")
			if err := os.MkdirAll(credentials, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(credentials, tc.credentials), []byte(`{"access_token":"mock-kimi-login"}`), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.config != "" {
				if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(tc.config), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(credentials, "kimi-code.json"), []byte(`{"access_token":"mock-other-login"}`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			source := quotaSource{
				home: home,
				getenv: func(name string) string {
					if name == tc.override {
						return dir
					}
					return ""
				},
				http: &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
					if r.URL.Host != tc.wantHost || r.URL.Path != "/coding/v1/usages" || r.Header.Get("Authorization") != "Bearer mock-kimi-login" {
						t.Errorf("wrong quota endpoint or credentials: %s", r.URL)
					}
					w := httptest.NewRecorder()
					w.WriteString(`{"usages":{"limit_5h":{"used_ratio":0,"reset_time":"2030-01-01T00:00:00Z"},"limit_7d":{"used_ratio":"0.4"},"limit_month_total":{"used_ratio":0.5},"limit_month_code":{"used_ratio":0.25}}}`)
					return w.Result(), nil
				})},
			}
			got, err := source.read(t.Context(), Target{Provider: providerKimi, Installed: true})
			want := []QuotaWindow{
				{Minutes: quotaFiveHours, ResetsAt: quotaTime("2030-01-01T00:00:00Z")},
				{Minutes: quotaWeek, UsedPercent: 40},
				{Name: "Kimi", Minutes: quotaMonth, UsedPercent: 50},
				{Name: "Kimi Code", Minutes: quotaMonth, UsedPercent: 25},
			}
			if err != nil || !slices.Equal(got.Windows, want) {
				t.Fatalf("quota = %+v, err = %v", got, err)
			}
		})
	}
}
