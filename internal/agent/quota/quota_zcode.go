package quota

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
)

const (
	zcodeGlobalPlan       = "account:zai-individual-coding-plan"
	zcodeGlobalTeamPlan   = "account:zai-team-coding-plan"
	zcodeGlobalStartPlan  = "account:zai-start-plan"
	zcodeChinaPlan        = "account:bigmodel-individual-coding-plan"
	zcodeChinaTeamPlan    = "account:bigmodel-team-coding-plan"
	zcodeChinaStartPlan   = "account:bigmodel-start-plan"
	zcodeOSKeyringService = "ZCode Credential Encryption"
	zcodeStartBalanceURL  = "https://zcode.z.ai/api/v1/zcode-plan/billing/balance"
	minZCodeSecretBytes   = 32
	maxZCodeSecretBytes   = 4096
	maxZCodeTeamTargets   = 3
)

type zcodeSecrets struct {
	v1    string
	v2Env string
	osKey []byte
}

type zcodeLogin struct {
	host       string
	key        string
	startToken string
	preferTeam bool
	isOAuth    bool
	configured bool
}

type zcodeTeamTarget struct {
	organizationID string
	projectID      string
}

func (s quotaSource) zcode(ctx context.Context) (Quota, error) {
	dir := s.zcodeDataDir()
	if dir != "" {
		login, err := s.zcodeV2LoginCtx(ctx, dir)
		if login.configured {
			if err != nil {
				// Allow explicit API key env vars to override OS-keychain-locked or
				// non-Coding-Plan v2 selections before surfacing the specific status.
				if errors.Is(err, ErrOSKeychain) || errors.Is(err, ErrNoPlan) {
					if envHost, envKey, ok := s.zcodeEnvLogin(); ok {
						return s.zcodeWeb(ctx, envHost, envKey)
					}
				}
				return Quota{}, err
			}
			if login.startToken != "" {
				q, startErr := s.zcodeStartPlanWeb(ctx, login.startToken)
				if startErr == nil {
					return q, nil
				}
				if login.host != "" && login.key != "" {
					if cq, cerr := s.zcodeWebWithOptions(ctx, login.host, login.key, login.preferTeam, login.isOAuth); cerr == nil {
						return cq, nil
					}
				}
				return Quota{}, startErr
			}
			return s.zcodeWebWithOptions(ctx, login.host, login.key, login.preferTeam, login.isOAuth)
		}
		var config struct {
			Model     json.RawMessage `json:"model"`
			Providers map[string]struct {
				Options struct {
					Key string `json:"apiKey"`
					URL string `json:"baseURL"`
				} `json:"options"`
			} `json:"provider"`
		}
		if saved, ok := quotaJSON[json.RawMessage](filepath.Join(dir, "cli", "config.json")); ok && json.Unmarshal(saved, &config) == nil {
			var model string
			if json.Unmarshal(config.Model, &model) != nil {
				var selection struct {
					Main string `json:"main"`
				}
				_ = json.Unmarshal(config.Model, &selection)
				model = selection.Main
			}
			if provider, _, ok := strings.Cut(model, "/"); ok {
				options := config.Providers[provider].Options
				if options.Key != "" {
					return s.zcodeWeb(ctx, zcodeQuotaHost(options.URL), options.Key)
				}
			}
		}
	}
	if host, key, ok := s.zcodeEnvLogin(); ok {
		return s.zcodeWeb(ctx, host, key)
	}
	return Quota{}, ErrUnavailable
}

func (s quotaSource) zcodeDataDir() string {
	if base := strings.TrimSpace(s.getenv("ZCODE_DATA_BASE_DIR")); base != "" {
		return filepath.Join(s.dir("ZCODE_DATA_BASE_DIR"), ".zcode")
	}
	if strings.TrimSpace(s.getenv("ZCODE_HOME")) != "" {
		return s.dir("ZCODE_HOME", ".zcode")
	}
	dir := s.dir("ZCODE_HOME", ".zcode")
	if dir != "" {
		// Mirror ZCode's Desktop dataBaseDir setting in ~/.zcode/v2/setting.json.
		var desktop struct {
			DataBaseDir string `json:"dataBaseDir"`
		}
		if saved, ok := quotaJSON[json.RawMessage](filepath.Join(dir, "v2", "setting.json")); ok && json.Unmarshal(saved, &desktop) == nil {
			if base := strings.TrimSpace(desktop.DataBaseDir); base != "" {
				if base == "~" {
					base = s.home
				} else if rel, cut := strings.CutPrefix(base, "~/"); cut {
					base = filepath.Join(s.home, rel)
				}
				if base != "" {
					return filepath.Join(base, ".zcode")
				}
			}
		}
	}
	return dir
}

func (s quotaSource) zcodeEnvLogin() (host, key string, ok bool) {
	if key := strings.TrimSpace(s.getenv("ZAI_CODING_PLAN_API_KEY")); key != "" {
		return "api.z.ai", key, true
	}
	if key := strings.TrimSpace(firstNonEmpty(
		s.getenv("ZAI_CODING_CN_API_KEY"),
		s.getenv("ZHIPU_API_KEY"),
		s.getenv("BIGMODEL_API_KEY"),
		s.getenv("GLM_API_KEY"),
	)); key != "" {
		return "open.bigmodel.cn", key, true
	}
	return "", "", false
}

func (s quotaSource) zcodeV2Login(dir string) (host, key string, configured bool, err error) {
	login, err := s.zcodeV2LoginCtx(context.Background(), dir)
	return login.host, login.key, login.configured, err
}

type zcodeV2ProviderRule struct {
	ProviderID string `json:"providerId"`
	TemplateID string `json:"templateId"`
	Enabled    *bool  `json:"enabled"`
	Config     struct {
		Visibility string `json:"visibility"`
		Access     struct {
			Type   string `json:"type"`
			APIKey string `json:"apiKey"`
		} `json:"access"`
		API struct {
			BaseURL string `json:"baseUrl"`
		} `json:"api"`
	} `json:"config"`
}

func zcodeRuleHost(rule zcodeV2ProviderRule) string {
	if h := zcodeQuotaHost(rule.Config.API.BaseURL); h != "" {
		return h
	}
	for _, id := range []string{strings.TrimSpace(rule.TemplateID), strings.TrimSpace(rule.ProviderID)} {
		switch id {
		case "bigmodel-api", "bigmodel-standard-api", "builtin:bigmodel":
			return "open.bigmodel.cn"
		case "zai-api", "zai-standard-api", "builtin:zai":
			return "api.z.ai"
		}
	}
	return ""
}

func zcodeRuleIsCodingPlan(rule zcodeV2ProviderRule) bool {
	if strings.EqualFold(strings.TrimSpace(rule.Config.Access.Type), "zhipu-coding-plan-api-key") {
		return true
	}
	switch strings.TrimSpace(rule.TemplateID) {
	case "bigmodel-api", "zai-api":
		return true
	}
	switch strings.TrimSpace(rule.ProviderID) {
	case "bigmodel-api", "zai-api", "builtin:bigmodel", "builtin:zai":
		return true
	}
	return false
}

func zcodeAccountProviderInfo(id string) (host, family string, preferTeam, isStart, ok bool) {
	switch id {
	case zcodeGlobalPlan, "builtin:zai-coding-plan":
		return "api.z.ai", "zai", false, false, true
	case zcodeGlobalTeamPlan:
		return "api.z.ai", "zai", true, false, true
	case zcodeGlobalStartPlan, "builtin:zai-start-plan":
		return "api.z.ai", "zai", false, true, true
	case zcodeChinaPlan, "builtin:bigmodel-coding-plan":
		return "open.bigmodel.cn", "bigmodel", false, false, true
	case zcodeChinaTeamPlan:
		return "open.bigmodel.cn", "bigmodel", true, false, true
	case zcodeChinaStartPlan, "builtin:bigmodel-start-plan":
		return "open.bigmodel.cn", "bigmodel", false, true, true
	default:
		return "", "", false, false, false
	}
}

func (s quotaSource) zcodeV2LoginCtx(ctx context.Context, dir string) (zcodeLogin, error) {
	path := filepath.Join(dir, "v2", "provider_config.json")
	if s.getenv("ZCODE_PERSONAL_PROVIDER_CONFIG_FILE") != "" {
		path = s.dir("ZCODE_PERSONAL_PROVIDER_CONFIG_FILE")
	}
	var config struct {
		Schema int `json:"schemaVersion"`
		Config struct {
			Model struct {
				Provider string `json:"providerId"`
			} `json:"defaultModelSelection"`
			ProviderConfigRules struct {
				ProviderRules []zcodeV2ProviderRule `json:"providerRules"`
			} `json:"providerConfigRules"`
		} `json:"config"`
	}
	hasConfig := false
	if saved, ok := quotaJSON[json.RawMessage](path); ok {
		if json.Unmarshal(saved, &config) != nil || config.Schema < 0 || config.Schema > 1 {
			return zcodeLogin{}, nil
		}
		hasConfig = true
	}

	credPath := filepath.Join(dir, "v2", "credentials.json")
	credentials, _ := quotaJSON[map[string]string](credPath)
	secrets := s.zcodeCredentialSecrets(dir)
	osKeyLoaded := false
	decrypt := func(raw string) (string, error) {
		if strings.HasPrefix(raw, "enc:v2:os:") && !osKeyLoaded {
			osKeyLoaded = true
			secrets.osKey = s.readZCodeOSKeychainKey(ctx, credPath)
		}
		return openZCodeCredential(raw, secrets)
	}

	readManualKey := func(providerID string) (string, error) {
		identityRaw := credentials["account-provider:"+providerID+":identity"]
		identity, err := decrypt(identityRaw)
		if err != nil {
			return "", err
		}
		identity = strings.TrimSpace(identity)
		if identity != "" {
			escaped := strings.NewReplacer("+", "%20", "%21", "!", "%27", "'", "%28", "(", "%29", ")", "%2A", "*").Replace(url.QueryEscape(identity))
			if rawKey := credentials["account-provider:coding-plan:"+providerID+":account:"+escaped+":api-key"]; rawKey != "" {
				apiKey, err := decrypt(rawKey)
				if err != nil {
					return "", err
				}
				return strings.TrimSpace(apiKey), nil
			}
		}
		// Fallback scan matches ZCode's accountProviderConfigured prefix/suffix lookup
		// in case identity encoding differs or identity record is absent.
		prefix := "account-provider:coding-plan:" + providerID + ":account:"
		for _, k := range slices.Sorted(maps.Keys(credentials)) {
			if strings.HasPrefix(k, prefix) && strings.HasSuffix(k, ":api-key") && credentials[k] != "" {
				apiKey, err := decrypt(credentials[k])
				if err != nil {
					return "", err
				}
				if trimmed := strings.TrimSpace(apiKey); trimmed != "" {
					return trimmed, nil
				}
			}
		}
		return "", nil
	}

	readOAuthToken := func(family string) (string, error) {
		var keys []string
		switch family {
		case "bigmodel":
			keys = []string{"oauth:bigmodel:access_token", "oauth:zai_cn:access_token"}
		case "zai":
			keys = []string{"oauth:zai:access_token"}
		default:
			return "", nil
		}
		var firstErr error
		for _, k := range keys {
			raw := credentials[k]
			if raw == "" {
				continue
			}
			plain, err := decrypt(raw)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			if tok := stripBearerPrefix(plain); tok != "" {
				return tok, nil
			}
		}
		return "", firstErr
	}

	resolveAccountCred := func(providerID, family string) (string, bool, error) {
		authSource, err := decrypt(credentials["account-provider:"+providerID+":auth-source"])
		if err != nil {
			return "", false, err
		}
		if strings.EqualFold(strings.TrimSpace(authSource), "manual") {
			key, err := readManualKey(providerID)
			if err != nil || key != "" {
				return key, false, err
			}
			tok, err := readOAuthToken(family)
			return tok, tok != "", err
		}
		// Default: prefer manual Coding Plan API key if present (older manual logins
		// may not write auth-source), then fall back to the shared OAuth session token.
		key, err := readManualKey(providerID)
		if err != nil || key != "" {
			return key, false, err
		}
		tok, err := readOAuthToken(family)
		return tok, tok != "", err
	}

	id := strings.TrimSpace(config.Config.Model.Provider)
	if hasConfig && id != "" {
		if host, family, preferTeam, isStart, ok := zcodeAccountProviderInfo(id); ok {
			if isStart {
				var startTok string
				if rawJWT := credentials["zcodejwttoken"]; rawJWT != "" {
					jwt, err := decrypt(rawJWT)
					if err != nil {
						return zcodeLogin{host: host, configured: true}, err
					}
					startTok = stripBearerPrefix(jwt)
				}
				oauthTok, oauthErr := readOAuthToken(family)
				if startTok == "" && oauthErr != nil {
					return zcodeLogin{host: host, configured: true}, oauthErr
				}
				return zcodeLogin{host: host, key: oauthTok, startToken: startTok, isOAuth: oauthTok != "", configured: true}, nil
			}
			key, isOAuth, err := resolveAccountCred(id, family)
			if err != nil {
				return zcodeLogin{host: host, preferTeam: preferTeam, configured: true}, err
			}
			return zcodeLogin{host: host, key: key, preferTeam: preferTeam, isOAuth: isOAuth, configured: true}, nil
		}

		// Check if defaultModelSelection points to a BigModel/Z.AI provider rule in provider_config.json.
		for _, rule := range config.Config.ProviderConfigRules.ProviderRules {
			if strings.TrimSpace(rule.ProviderID) != id || (rule.Enabled != nil && !*rule.Enabled) {
				continue
			}
			if ruleHost := zcodeRuleHost(rule); ruleHost != "" {
				apiKey, err := decrypt(rule.Config.Access.APIKey)
				if err != nil {
					return zcodeLogin{host: ruleHost, configured: true}, err
				}
				return zcodeLogin{host: ruleHost, key: strings.TrimSpace(apiKey), configured: true}, nil
			}
		}

		// A legacy login may belong to a different provider than the selected account.
		return zcodeLogin{configured: true}, ErrNoPlan
	}

	// Without a saved default, keep explicit Coding Plan rules first.
	// A generic BigModel/Z.AI API rule can authenticate without carrying plan
	// quota; do not let it mask the stored account session.
	readRuleLogin := func(codingPlan bool) (zcodeLogin, error) {
		if !hasConfig {
			return zcodeLogin{}, nil
		}
		for _, rule := range config.Config.ProviderConfigRules.ProviderRules {
			if (rule.Enabled != nil && !*rule.Enabled) || strings.EqualFold(rule.Config.Visibility, "hidden") {
				continue
			}
			if zcodeRuleIsCodingPlan(rule) != codingPlan {
				continue
			}
			ruleHost := zcodeRuleHost(rule)
			if ruleHost == "" || strings.TrimSpace(rule.Config.Access.APIKey) == "" {
				continue
			}
			apiKey, err := decrypt(rule.Config.Access.APIKey)
			if err != nil {
				return zcodeLogin{host: ruleHost, configured: true}, err
			}
			if trimmed := strings.TrimSpace(apiKey); trimmed != "" {
				return zcodeLogin{host: ruleHost, key: trimmed, configured: true}, nil
			}
		}
		return zcodeLogin{}, nil
	}
	if login, err := readRuleLogin(true); login.configured || err != nil {
		return login, err
	}

	if len(credentials) > 0 {
		// Check explicit manual coding-plan keys stored in credentials.json.
		for _, pid := range []string{zcodeChinaPlan, zcodeChinaTeamPlan, zcodeGlobalPlan, zcodeGlobalTeamPlan} {
			host, _, preferTeam, _, _ := zcodeAccountProviderInfo(pid)
			key, err := readManualKey(pid)
			if err != nil {
				return zcodeLogin{host: host, preferTeam: preferTeam, configured: true}, err
			}
			if key != "" {
				return zcodeLogin{host: host, key: key, preferTeam: preferTeam, configured: true}, nil
			}
		}
		// Check shared OAuth session in credentials.json.
		activeRaw := credentials["oauth:active_provider"]
		activeProvider, err := decrypt(activeRaw)
		if err != nil {
			return zcodeLogin{configured: true}, err
		}
		var families []string
		switch strings.TrimSpace(activeProvider) {
		case "bigmodel", "zai_cn":
			families = []string{"bigmodel", "zai"}
		case "zai":
			families = []string{"zai", "bigmodel"}
		default:
			families = []string{"bigmodel", "zai"}
		}
		for _, fam := range families {
			host := "open.bigmodel.cn"
			if fam == "zai" {
				host = "api.z.ai"
			}
			tok, err := readOAuthToken(fam)
			if err != nil {
				return zcodeLogin{host: host, configured: true}, err
			}
			if tok != "" {
				return zcodeLogin{host: host, key: tok, isOAuth: true, configured: true}, nil
			}
		}
		if rawJWT := credentials["zcodejwttoken"]; rawJWT != "" {
			jwt, err := decrypt(rawJWT)
			if err != nil {
				return zcodeLogin{configured: true}, err
			}
			if tok := stripBearerPrefix(jwt); tok != "" {
				// Attach any generic API rule as a fallback so a ZCode session JWT
				// without an active Start Plan balance does not block direct rule quota.
				login := zcodeLogin{startToken: tok, configured: true}
				if fallback, err := readRuleLogin(false); err == nil {
					login.host = fallback.host
					login.key = fallback.key
				}
				return login, nil
			}
		}
	}

	// Keep the generic API rule as a fallback when there is no stored plan login.
	return readRuleLogin(false)
}
