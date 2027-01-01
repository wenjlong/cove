package quota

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
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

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
				return "", ErrOSKeychain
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
		return Quota{}, ErrUnavailable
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
		return Quota{}, ErrUnavailable
	}

	fetchUsage := func(reqURL string, extra map[string]string) (Quota, error) {
		hdrs := zcodeHeaders(key)
		for k, v := range extra {
			hdrs[k] = v
		}
		q, err := s.fetch(ctx, reqURL, key, hdrs, parseZCodeQuota)
		// OAuth access tokens on some endpoints require a "Bearer " prefix, whereas
		// Coding Plan API keys expect the raw key in Authorization.
		shouldRetryBearer := errors.Is(err, errQuotaAuth) || (isOAuth && errors.Is(err, ErrUnavailable))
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
			var limited *RateLimit
			if errors.As(infoErr, &limited) {
				return Quota{}, limited
			}
			if errors.Is(infoErr, errQuotaAuth) {
				return Quota{}, errQuotaAuth
			}
			return Quota{}, ErrNoPlan
		}
		targets := parseZCodeTeamProjects(infoData)
		if len(targets) == 0 {
			return Quota{}, ErrNoPlan
		}
		var lastErr error = ErrNoPlan
		for _, target := range targets {
			tq, terr := fetchUsage("https://"+host+zcodeUsagePath+"?type=2", map[string]string{
				"bigmodel-organization": target.organizationID,
				"bigmodel-project":      target.projectID,
			})
			if terr == nil {
				return tq, nil
			}
			var limited *RateLimit
			if errors.As(terr, &limited) {
				return Quota{}, limited
			}
			if !errors.Is(terr, ErrNoPlan) && !errors.Is(terr, ErrUnavailable) {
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
		var limited *RateLimit
		if errors.As(terr, &limited) || errors.Is(terr, errQuotaAuth) {
			return Quota{}, terr
		}
		if pq, perr := fetchUsage("https://"+host+zcodeUsagePath, nil); perr == nil {
			return pq, nil
		}
		return Quota{}, terr
	}

	q, err := fetchUsage("https://"+host+zcodeUsagePath, nil)
	if !errors.Is(err, ErrNoPlan) && !errors.Is(err, ErrUnavailable) {
		return q, err
	}
	// When the personal endpoint returns "no coding plan" or empty limits, probe
	// Team Coding Plan projects via getCustomerInfo and query type=2.
	tq, terr := probeTeam()
	if terr == nil {
		return tq, nil
	}
	var limited *RateLimit
	if errors.As(terr, &limited) || errors.Is(terr, errQuotaAuth) {
		return Quota{}, terr
	}
	if errors.Is(err, ErrNoPlan) {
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
