package agent

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// Match an account rule plus a custom direct API rule and no saved default.
func TestZCodeQuotaProviderPriority(t *testing.T) {
	const (
		oauthFixture  = "synthetic-bigmodel-oauth"
		directFixture = "synthetic-direct-api"
		codingFixture = "synthetic-explicit-plan"
		accountRule   = `{"providerId":"account:bigmodel-individual-coding-plan","enabled":true,"config":{}}`
		directRule    = `{"providerId":"custom-direct","enabled":true,"config":{"access":{"type":"api-key","apiKey":"synthetic-direct-api"},"api":{"baseUrl":"https://open.bigmodel.cn/api/coding/paas/v4"}}}`
		explicitRule  = `{"providerId":"explicit-plan","enabled":true,"config":{"access":{"type":"zhipu-coding-plan-api-key","apiKey":"synthetic-explicit-plan"},"api":{"baseUrl":"https://open.bigmodel.cn/api/coding/paas/v4"}}}`
		oauthCreds    = `{"oauth:active_provider":"bigmodel","oauth:bigmodel:access_token":"synthetic-bigmodel-oauth"}`
	)
	for _, tt := range []struct {
		name        string
		rules       string
		selected    string
		credentials string
		want        string
	}{
		{"account before generic API rule with no default", accountRule + "," + directRule, "", oauthCreds, oauthFixture},
		{"legacy direct API fallback with no account", accountRule + "," + directRule, "", `{}`, directFixture},
		{"explicit Coding Plan rule stays preferred", accountRule + "," + directRule + "," + explicitRule, "", oauthCreds, codingFixture},
		{"selected direct provider remains authoritative", accountRule + "," + directRule, "custom-direct", oauthCreds, directFixture},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			v2 := filepath.Join(dir, "v2")
			if err := os.MkdirAll(v2, 0o700); err != nil {
				t.Fatal(err)
			}
			selected := ""
			if tt.selected != "" {
				selected = fmt.Sprintf(`"defaultModelSelection":{"providerId":%q},`, tt.selected)
			}
			config := fmt.Sprintf(`{"schemaVersion":1,"config":{%s"providerConfigRules":{"providerRules":[%s]}}}`, selected, tt.rules)
			for name, payload := range map[string]string{"provider_config.json": config, "credentials.json": tt.credentials} {
				if err := os.WriteFile(filepath.Join(v2, name), []byte(payload), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			s := quotaSource{
				getenv: func(name string) string {
					if name == "ZCODE_HOME" {
						return dir
					}
					return ""
				},
				http: &http.Client{Transport: quotaTestTransport(func(req *http.Request) (*http.Response, error) {
					calls++
					if req.URL.Host != "open.bigmodel.cn" || req.URL.Path != zcodeUsagePath {
						t.Fatalf("unexpected quota request: %s", req.URL)
					}
					if got := req.Header.Get("Authorization"); got != tt.want {
						t.Fatalf("quota used synthetic %q, want %q", got, tt.want)
					}
					w := httptest.NewRecorder()
					w.WriteString(`{"code":200,"data":{"level":"fixture","limits":[{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":18}]}}`)
					return w.Result(), nil
				})},
			}
			q, err := s.read(t.Context(), CLIStatus{Provider: ProviderZCode, Installed: true})
			if err != nil || q.Plan != "fixture" || len(q.Windows) != 1 || calls != 1 {
				t.Fatalf("quota read = %+v, err = %v, requests = %d", q, err, calls)
			}
		})
	}

	t.Run("zcodejwttoken tries start plan first then falls back to generic API rule", func(t *testing.T) {
		dir := t.TempDir()
		v2 := filepath.Join(dir, "v2")
		if err := os.MkdirAll(v2, 0o700); err != nil {
			t.Fatal(err)
		}
		config := fmt.Sprintf(`{"schemaVersion":1,"config":{"providerConfigRules":{"providerRules":[%s]}}}`, directRule)
		creds := `{"zcodejwttoken":"synthetic-start-jwt"}`
		for name, payload := range map[string]string{"provider_config.json": config, "credentials.json": creds} {
			if err := os.WriteFile(filepath.Join(v2, name), []byte(payload), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		var gotURLs []string
		s := quotaSource{
			getenv: func(name string) string {
				if name == "ZCODE_HOME" {
					return dir
				}
				return ""
			},
			http: &http.Client{Transport: quotaTestTransport(func(req *http.Request) (*http.Response, error) {
				gotURLs = append(gotURLs, req.URL.String())
				w := httptest.NewRecorder()
				switch req.URL.String() {
				case zcodeStartBalanceURL:
					if got := req.Header.Get("Authorization"); got != "Bearer synthetic-start-jwt" {
						t.Fatalf("start plan auth = %q, want %q", got, "Bearer synthetic-start-jwt")
					}
					w.WriteString(`{"code":0,"data":{"plans":[],"balances":[]}}`)
				case "https://open.bigmodel.cn" + zcodeUsagePath:
					if got := req.Header.Get("Authorization"); got != directFixture {
						t.Fatalf("fallback quota auth = %q, want %q", got, directFixture)
					}
					w.WriteString(`{"code":200,"data":{"level":"fixture","limits":[{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":18}]}}`)
				default:
					t.Fatalf("unexpected quota request: %s", req.URL)
				}
				return w.Result(), nil
			})},
		}

		q, err := s.read(t.Context(), CLIStatus{Provider: ProviderZCode, Installed: true})
		if err != nil || q.Plan != "fixture" || len(q.Windows) != 1 {
			t.Fatalf("quota read = %+v, err = %v", q, err)
		}
		if len(gotURLs) != 2 || gotURLs[0] != zcodeStartBalanceURL || gotURLs[1] != "https://open.bigmodel.cn"+zcodeUsagePath {
			t.Fatalf("request order = %v, want Start Plan then generic API fallback", gotURLs)
		}
	})
}
