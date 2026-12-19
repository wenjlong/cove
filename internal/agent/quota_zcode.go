package agent

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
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
				if errors.Is(err, ErrQuotaOSKeychain) || errors.Is(err, ErrQuotaNoPlan) {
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
	return Quota{}, ErrQuotaUnavailable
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
		return zcodeLogin{configured: true}, ErrQuotaNoPlan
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

func stripBearerPrefix(token string) string {
	token = strings.TrimSpace(token)
	if len(token) >= 7 && strings.EqualFold(token[:7], "bearer ") {
		return strings.TrimSpace(token[7:])
	}
	return token
}

func (s quotaSource) readZCodeOSKeychainKey(ctx context.Context, credPath string) []byte {
	if s.run == nil || credPath == "" || (runtime.GOOS != "darwin" && runtime.GOOS != "linux") {
		return nil
	}
	absPath, err := filepath.Abs(credPath)
	if err != nil {
		absPath = filepath.Clean(credPath)
	}
	candidates := []string{absPath}
	if resolved, err := filepath.EvalSymlinks(absPath); err == nil && resolved != "" && resolved != absPath {
		candidates = append(candidates, resolved)
	}
	for _, p := range candidates {
		sum := sha256.Sum256([]byte(filepath.Clean(p)))
		account := hex.EncodeToString(sum[:])
		keychainCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		var (
			raw []byte
			err error
		)
		if runtime.GOOS == "darwin" {
			raw, err = s.run(keychainCtx, "/usr/bin/security", nil, "find-generic-password", "-s", zcodeOSKeyringService, "-a", account, "-w")
		} else {
			raw, err = s.run(keychainCtx, "secret-tool", nil, "lookup", "service", zcodeOSKeyringService, "username", account)
		}
		cancel()
		if err != nil {
			continue
		}
		encoded := strings.TrimSpace(string(raw))
		if encoded == "" {
			continue
		}
		decoded, err := base64.RawURLEncoding.DecodeString(encoded)
		if err != nil {
			decoded, err = base64.URLEncoding.DecodeString(encoded)
		}
		if err == nil && len(decoded) == 32 {
			return decoded
		}
	}
	return nil
}

func (s quotaSource) zcodeCredentialSecrets(dir string) zcodeSecrets {
	rawEnvSecret := s.getenv("ZCODE_CREDENTIAL_SECRET")
	secretFileEnv := strings.TrimSpace(s.getenv("ZCODE_CREDENTIAL_SECRET_FILE"))
	v1 := strings.TrimSpace(rawEnvSecret)
	if v1 == "" {
		name := "unknown"
		if current, err := user.Current(); err == nil {
			name = current.Username
		}
		platform := runtime.GOOS
		if platform == "windows" {
			platform = "win32"
			if i := strings.LastIndexByte(name, '\\'); i >= 0 {
				name = name[i+1:]
			}
		}
		v1 = "zcode-credential-fallback:" + platform + ":" + s.home + ":" + name
	}
	var v2Env string
	switch {
	case rawEnvSecret != "" && secretFileEnv != "":
		// Reject conflicting env secret and secret-file configuration rather than guessing.
	case rawEnvSecret != "":
		// Keep exact raw UTF-8 bytes so SHA-256 fingerprint matches ZCode even with whitespace.
		v2Env = rawEnvSecret
	case secretFileEnv != "":
		v2Env, _ = readZCodeSecretFile(s.dir("ZCODE_CREDENTIAL_SECRET_FILE"), false)
	case dir != "":
		// Default credential-secret file must be a private regular file on non-Windows.
		v2Env, _ = readZCodeSecretFile(filepath.Join(dir, "v2", "credential-secret"), true)
	}
	return zcodeSecrets{v1: v1, v2Env: v2Env}
}

func readZCodeSecretFile(path string, checkPerms bool) (string, bool) {
	if path == "" {
		return "", false
	}
	var (
		info os.FileInfo
		err  error
	)
	if checkPerms {
		info, err = os.Lstat(path)
	} else {
		info, err = os.Stat(path)
	}
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	if checkPerms && runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return "", false
	}
	if info.Size() < minZCodeSecretBytes || info.Size() > maxZCodeSecretBytes {
		return "", false
	}
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxZCodeSecretBytes+1))
	if err != nil || len(raw) < minZCodeSecretBytes || len(raw) > maxZCodeSecretBytes {
		return "", false
	}
	// Preserve exact raw bytes (including any trailing newline) to match ZCode's SHA-256 key derivation.
	return string(raw), true
}

func openZCodeCredential(value string, secrets zcodeSecrets) (string, error) {
	if !strings.HasPrefix(value, "enc:") {
		return value, nil
	}
	if encoded, ok := strings.CutPrefix(value, "enc:v1:"); ok {
		key := sha256.Sum256([]byte(secrets.v1))
		plain, ok := decryptZCodeAESGCM(encoded, key[:])
		if !ok {
			return "", errQuotaRead
		}
		return plain, nil
	}
	if rest, ok := strings.CutPrefix(value, "enc:v2:"); ok {
		// ZCode v4 envelope: enc:v2:<mode>:<fingerprint24hex>:<nonce.tag.ciphertext>.
		parts := strings.Split(rest, ":")
		if len(parts) != 3 {
			return "", errQuotaRead
		}
		mode, fingerprint, payload := parts[0], parts[1], parts[2]
		fields := strings.Split(payload, ".")
		if !isHex24(fingerprint) || len(fields) != 3 || fields[0] == "" || fields[1] == "" || fields[2] == "" {
			return "", errQuotaRead
		}
		switch mode {
		case "os":
			if len(secrets.osKey) != 32 {
				return "", ErrQuotaOSKeychain
			}
			fpSum := sha256.Sum256(secrets.osKey)
			wantFP := hex.EncodeToString(fpSum[:12])
			if subtle.ConstantTimeCompare([]byte(strings.ToLower(fingerprint)), []byte(wantFP)) != 1 {
				return "", errQuotaRead
			}
			plain, ok := decryptZCodeAESGCM(payload, secrets.osKey)
			if !ok {
				return "", errQuotaRead
			}
			return plain, nil
		case "env":
			if secrets.v2Env == "" {
				return "", errQuotaRead
			}
			key := sha256.Sum256([]byte(secrets.v2Env))
			// Fingerprint is the first 24 hex chars of sha256(key) to reject mismatched secrets early.
			fpSum := sha256.Sum256(key[:])
			wantFP := hex.EncodeToString(fpSum[:12])
			if subtle.ConstantTimeCompare([]byte(strings.ToLower(fingerprint)), []byte(wantFP)) != 1 {
				return "", errQuotaRead
			}
			plain, ok := decryptZCodeAESGCM(payload, key[:])
			if !ok {
				return "", errQuotaRead
			}
			return plain, nil
		default:
			return "", errQuotaRead
		}
	}
	return "", errQuotaRead
}

func decryptZCodeAESGCM(encoded string, key []byte) (string, bool) {
	fields := strings.Split(encoded, ".")
	if len(fields) != 3 {
		return "", false
	}
	nonce, nonceErr := base64.RawURLEncoding.DecodeString(fields[0])
	tag, tagErr := base64.RawURLEncoding.DecodeString(fields[1])
	data, dataErr := base64.RawURLEncoding.DecodeString(fields[2])
	if nonceErr != nil || tagErr != nil || dataErr != nil || len(nonce) != 12 || len(tag) != 16 {
		return "", false
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", false
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", false
	}
	// ZCode stores the authentication tag before the ciphertext (nonce.tag.ciphertext).
	// Go's cipher.AEAD.Open expects ciphertext followed by the tag.
	sealed := make([]byte, 0, len(data)+len(tag))
	sealed = append(sealed, data...)
	sealed = append(sealed, tag...)
	plain, err := gcm.Open(nil, nonce, sealed, nil)
	if err != nil {
		return "", false
	}
	return string(plain), true
}

func isHex24(s string) bool {
	if len(s) != 24 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func zcodeHeaders(key string) map[string]string {
	return map[string]string{
		"Authorization":   key,
		"Accept-Language": "en-US,en",
		"Content-Type":    "application/json",
	}
}

func (s quotaSource) zcodeStartPlanWeb(ctx context.Context, jwt string) (Quota, error) {
	jwt = stripBearerPrefix(jwt)
	if jwt == "" {
		return Quota{}, ErrQuotaUnavailable
	}
	headers := map[string]string{
		"Authorization": "Bearer " + jwt,
		"User-Agent":    "ZCode/4.0.0",
		"HTTP-Referer":  "https://zcode.z.ai",
		"X-Title":       "Z Code@electron",
	}
	return s.fetch(ctx, zcodeStartBalanceURL, jwt, headers, parseZCodeStartPlanQuota)
}

func (s quotaSource) zcodeWeb(ctx context.Context, host, key string) (Quota, error) {
	return s.zcodeWebWithOptions(ctx, host, key, false, false)
}

func (s quotaSource) zcodeWebWithOptions(ctx context.Context, host, key string, preferTeam, isOAuth bool) (Quota, error) {
	key = strings.TrimSpace(key)
	if host == "" || key == "" || strings.HasPrefix(key, "!") {
		return Quota{}, ErrQuotaUnavailable
	}

	fetchUsage := func(reqURL string, extra map[string]string) (Quota, error) {
		hdrs := zcodeHeaders(key)
		for k, v := range extra {
			hdrs[k] = v
		}
		q, err := s.fetch(ctx, reqURL, key, hdrs, parseZCodeQuota)
		// OAuth access tokens on some endpoints require a "Bearer " prefix, whereas
		// Coding Plan API keys expect the raw key in Authorization.
		shouldRetryBearer := errors.Is(err, errQuotaAuth) || (isOAuth && errors.Is(err, ErrQuotaUnavailable))
		if shouldRetryBearer && !strings.HasPrefix(strings.ToLower(key), "bearer ") {
			bearerHdrs := zcodeHeaders("Bearer " + key)
			for k, v := range extra {
				bearerHdrs[k] = v
			}
			if bq, berr := s.fetch(ctx, reqURL, key, bearerHdrs, parseZCodeQuota); berr == nil || !errors.Is(berr, errQuotaAuth) {
				return bq, berr
			}
		}
		return q, err
	}

	probeTeam := func() (Quota, error) {
		headers := zcodeHeaders(key)
		infoData, infoErr := s.fetchBytes(ctx, "https://"+host+zcodeCustomerInfoPath, key, headers)
		if errors.Is(infoErr, errQuotaAuth) && !strings.HasPrefix(strings.ToLower(key), "bearer ") {
			infoData, infoErr = s.fetchBytes(ctx, "https://"+host+zcodeCustomerInfoPath, key, zcodeHeaders("Bearer "+key))
		}
		if infoErr != nil {
			var limited *QuotaRateLimit
			if errors.As(infoErr, &limited) {
				return Quota{}, limited
			}
			if errors.Is(infoErr, errQuotaAuth) {
				return Quota{}, errQuotaAuth
			}
			return Quota{}, ErrQuotaNoPlan
		}
		targets := parseZCodeTeamProjects(infoData)
		if len(targets) == 0 {
			return Quota{}, ErrQuotaNoPlan
		}
		var lastErr error = ErrQuotaNoPlan
		for _, target := range targets {
			tq, terr := fetchUsage("https://"+host+zcodeUsagePath+"?type=2", map[string]string{
				"bigmodel-organization": target.organizationID,
				"bigmodel-project":      target.projectID,
			})
			if terr == nil {
				return tq, nil
			}
			var limited *QuotaRateLimit
			if errors.As(terr, &limited) {
				return Quota{}, limited
			}
			if !errors.Is(terr, ErrQuotaNoPlan) && !errors.Is(terr, ErrQuotaUnavailable) {
				lastErr = terr
			}
		}
		return Quota{}, lastErr
	}

	if preferTeam {
		tq, terr := probeTeam()
		if terr == nil {
			return tq, nil
		}
		var limited *QuotaRateLimit
		if errors.As(terr, &limited) || errors.Is(terr, errQuotaAuth) {
			return Quota{}, terr
		}
		if pq, perr := fetchUsage("https://"+host+zcodeUsagePath, nil); perr == nil {
			return pq, nil
		}
		return Quota{}, terr
	}

	q, err := fetchUsage("https://"+host+zcodeUsagePath, nil)
	if !errors.Is(err, ErrQuotaNoPlan) && !errors.Is(err, ErrQuotaUnavailable) {
		return q, err
	}
	// When the personal endpoint returns "no coding plan" or empty limits, probe
	// Team Coding Plan projects via getCustomerInfo and query type=2.
	tq, terr := probeTeam()
	if terr == nil {
		return tq, nil
	}
	var limited *QuotaRateLimit
	if errors.As(terr, &limited) || errors.Is(terr, errQuotaAuth) {
		return Quota{}, terr
	}
	if errors.Is(err, ErrQuotaNoPlan) {
		return Quota{}, terr
	}
	return Quota{}, err
}

func parseZCodeTeamProjects(data []byte) []zcodeTeamTarget {
	var reply struct {
		Success *bool `json:"success"`
		Code    int   `json:"code"`
		Data    struct {
			Organizations []struct {
				OrganizationID json.RawMessage `json:"organizationId"`
				Projects       []struct {
					ProjectID   json.RawMessage `json:"projectId"`
					ProjectType json.RawMessage `json:"projectType"`
				} `json:"projects"`
			} `json:"organizations"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &reply) != nil {
		return nil
	}
	if (reply.Success != nil && !*reply.Success) || (reply.Code != 0 && reply.Code != 200) {
		return nil
	}
	seen := make(map[zcodeTeamTarget]bool)
	var targets []zcodeTeamTarget
	for _, org := range reply.Data.Organizations {
		orgID := zcodeHeaderID(org.OrganizationID)
		if !isPrintableASCII(orgID) {
			continue
		}
		for _, proj := range org.Projects {
			if !isZCodeTeamProjectType(proj.ProjectType) {
				continue
			}
			projID := zcodeHeaderID(proj.ProjectID)
			if !isPrintableASCII(projID) {
				continue
			}
			target := zcodeTeamTarget{organizationID: orgID, projectID: projID}
			if seen[target] {
				continue
			}
			seen[target] = true
			targets = append(targets, target)
			if len(targets) >= maxZCodeTeamTargets {
				return targets
			}
		}
	}
	return targets
}

func zcodeHeaderID(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var n json.Number
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&n) == nil {
		return strings.TrimSpace(n.String())
	}
	return ""
}

func isZCodeTeamProjectType(raw json.RawMessage) bool {
	var n int
	if json.Unmarshal(raw, &n) == nil {
		return n == 2
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s) == "2"
	}
	return false
}

func isPrintableASCII(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}
