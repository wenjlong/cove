package quota

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	providerCodex       = "codex"
	providerClaude      = "claude"
	providerAntigravity = "antigravity"
	providerOpenCode    = "opencode"
	providerHermes      = "hermes"
	providerZCode       = "zcode"
	providerPi          = "pi"
	providerGrok        = "grok"
	providerKimi        = "kimi"
	providerDSH         = "dsh"
	providerDroid       = "droid"

	maxQuotaResponse      = 1024 * 1024
	quotaHTTPTimeout      = 10 * time.Second
	codexUsageURL         = "https://chatgpt.com/backend-api/wham/usage"
	claudeUsageURL        = "https://api.anthropic.com/api/oauth/usage"
	openCodeUsageURL      = "https://opencode.ai/zen/go/v1/usage"
	grokUsageURL          = "https://cli-chat-proxy.grok.com/v1/billing"
	zcodeUsagePath        = "/api/monitor/usage/quota/limit"
	zcodeCustomerInfoPath = "/api/biz/customer/getCustomerInfo"
)

var (
	errQuotaRead = errors.New("could not read account usage")
	errQuotaSize = errors.New("account usage response too large")
	errQuotaAuth = fmt.Errorf("%w: sign-in required", ErrUnavailable)
)

// Target describes a CLI candidate without importing internal/agent.
type Target struct {
	Provider  string
	Path      string
	Installed bool
	InWSL     bool
}

// Deps supplies host process and version helpers owned by internal/agent.
type Deps struct {
	// StartProcess starts cmd with platform console hiding and process-group management.
	StartProcess func(cmd *exec.Cmd) (wait func() error, kill func() error, err error)
	// ExtractVersion and IsNewerVersion guard Antigravity's /usage probe.
	ExtractVersion func(raw string) string
	IsNewerVersion func(current, latest string) bool
}

// QuotaRateLimit reports when a provider allows another usage request.
type QuotaRateLimit struct{ RetryAt time.Time }

func (e *QuotaRateLimit) Error() string { return "account usage temporarily rate limited" }

type codexRPCMessage struct {
	JSONRPC string           `json:"jsonrpc,omitempty"`
	ID      json.RawMessage  `json:"id,omitempty"`
	Method  string           `json:"method,omitempty"`
	Params  json.RawMessage  `json:"params,omitempty"`
	Result  json.RawMessage  `json:"result,omitempty"`
	Error   *json.RawMessage `json:"error,omitempty"`
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

type quotaSource struct {
	home   string
	getenv func(string) string
	run    func(context.Context, string, []string, ...string) ([]byte, error)
	http   *http.Client
	deps   Deps
}

// Read returns account usage for target when supported and available on the host.
func Read(ctx context.Context, target Target, deps Deps) (Quota, error) {
	// The native quota sources can read credentials belonging to a different
	// account from the one used in the WSL distribution.
	if !target.Installed || target.InWSL {
		return Quota{}, ErrUnavailable
	}
	home, _ := os.UserHomeDir()
	source := quotaSource{
		home:   home,
		getenv: os.Getenv,
		run: func(ctx context.Context, bin string, env []string, args ...string) ([]byte, error) {
			return runQuotaCommand(ctx, deps, bin, env, args...)
		},
		http: http.DefaultClient,
		deps: deps,
	}
	return source.read(ctx, target)
}

func (s quotaSource) read(ctx context.Context, target Target) (Quota, error) {
	if read := s.quotaReader(target); read != nil {
		return read(ctx)
	}
	return Quota{}, ErrUnavailable
}

// Supports reports whether an account usage reader exists for the provider ID.
func Supports(provider string) bool {
	return (quotaSource{}).quotaReader(Target{Provider: provider}) != nil
}

func (s quotaSource) quotaReader(target Target) func(context.Context) (Quota, error) {
	switch target.Provider {
	case providerCodex:
		return func(ctx context.Context) (Quota, error) { return s.codex(ctx, target.Path) }
	case providerClaude:
		return s.claude
	case providerAntigravity:
		return func(ctx context.Context) (Quota, error) { return s.antigravity(ctx, target.Path) }
	case providerOpenCode:
		return s.openCode
	case providerHermes:
		return func(ctx context.Context) (Quota, error) { return s.hermes(ctx, target.Path) }
	case providerZCode:
		return s.zcode
	case providerPi:
		return s.pi
	case providerGrok:
		return s.grok
	case providerKimi:
		return s.kimi
	case providerDSH:
		return s.dsh
	case providerDroid:
		return s.droid
	default:
		return nil
	}
}

func (s quotaSource) dir(variable string, fallback ...string) string {
	dir := strings.TrimSpace(s.getenv(variable))
	if dir == "~" {
		return s.home
	}
	if rel, ok := strings.CutPrefix(dir, "~/"); ok {
		return filepath.Join(s.home, rel)
	}
	if dir != "" {
		return dir
	}
	if s.home == "" {
		return ""
	}
	return filepath.Join(append([]string{s.home}, fallback...)...)
}

func quotaJSON[T any](path string) (T, bool) {
	var value T
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxQuotaResponse {
		return value, false
	}
	file, err := os.Open(path)
	if err != nil {
		return value, false
	}
	defer file.Close()
	raw, err := readQuotaBytes(file)
	if err != nil || json.Unmarshal(raw, &value) != nil {
		var zero T
		return zero, false
	}
	return value, true
}

func readQuotaBytes(r io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxQuotaResponse+1))
	if len(raw) > maxQuotaResponse {
		return nil, errQuotaSize
	}
	return raw, err
}

func (s quotaSource) fetchBytes(ctx context.Context, url, token string, headers map[string]string) ([]byte, error) {
	if strings.TrimSpace(token) == "" || strings.ContainsAny(token, "\r\n") {
		return nil, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, quotaHTTPTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, errQuotaRead
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	// The local login is scoped to the provider's fixed endpoint, including on redirects.
	client := *s.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return nil, errQuotaRead
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, errQuotaAuth
	case http.StatusTooManyRequests:
		return nil, &QuotaRateLimit{RetryAt: quotaRetryAt(res.Header.Get("Retry-After"), time.Now())}
	case http.StatusOK:
	default:
		return nil, errQuotaRead
	}
	data, err := readQuotaBytes(res.Body)
	if err != nil {
		return nil, errQuotaRead
	}
	return data, nil
}

func (s quotaSource) fetch(ctx context.Context, url, token string, headers map[string]string, parse func([]byte) (Quota, error)) (Quota, error) {
	data, err := s.fetchBytes(ctx, url, token, headers)
	if err != nil {
		return Quota{}, err
	}
	q, err := parse(data)
	if err != nil && !errors.Is(err, ErrUnavailable) && !errors.Is(err, ErrNoPlan) && !errors.Is(err, ErrOSKeychain) {
		return Quota{}, errQuotaRead
	}
	return q, err
}

func quotaRetryAt(value string, now time.Time) time.Time {
	if seconds, err := strconv.ParseInt(value, 10, 32); err == nil && seconds > 0 {
		return now.Add(time.Duration(seconds) * time.Second)
	}
	if date, err := http.ParseTime(value); err == nil && date.After(now) {
		return date
	}
	return now.Add(5 * time.Minute)
}

func prepareQuotaCommand(ctx context.Context, bin string, env []string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(cmd.Environ(), env...)
	// Read-time probes should not inherit repository-specific agent configuration.
	cmd.Dir, _ = os.UserHomeDir()
	cmd.WaitDelay = time.Second
	return cmd
}

func startQuotaProcess(cmd *exec.Cmd, deps Deps) (wait func() error, kill func() error, err error) {
	if deps.StartProcess != nil {
		return deps.StartProcess(cmd)
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	return cmd.Wait, func() error {
		if cmd.Process == nil {
			return nil
		}
		return cmd.Process.Kill()
	}, nil
}

type quotaOutput struct{ bytes.Buffer }

func (w *quotaOutput) Write(p []byte) (int, error) {
	if len(p) > maxQuotaResponse-w.Len() {
		return 0, errQuotaSize
	}
	return w.Buffer.Write(p)
}

func runQuotaCommand(ctx context.Context, deps Deps, bin string, env []string, args ...string) ([]byte, error) {
	cmd := prepareQuotaCommand(ctx, bin, env, args...)
	var out quotaOutput
	cmd.Stdout = &out
	wait, _, err := startQuotaProcess(cmd, deps)
	if err != nil {
		return nil, errQuotaRead
	}
	if err := wait(); err != nil {
		return nil, errQuotaRead
	}
	return out.Bytes(), nil
}

func (s quotaSource) codex(ctx context.Context, bin string) (Quota, error) {
	dir := s.dir("CODEX_HOME", ".codex")
	if dir == "" {
		return Quota{}, ErrUnavailable
	}
	type credentials struct {
		Mode   string `json:"auth_mode"`
		APIKey string `json:"OPENAI_API_KEY"`
		Tokens struct {
			Access  string `json:"access_token"`
			Account string `json:"account_id"`
		} `json:"tokens"`
	}
	auth, _ := quotaJSON[credentials](filepath.Join(dir, "auth.json"))
	if auth.Mode == "apikey" || (auth.Tokens.Access == "" && (auth.APIKey != "" || s.getenv("OPENAI_API_KEY") != "")) {
		return Quota{}, ErrUnavailable
	}
	if bin != "" {
		q, err := probeCodexQuota(ctx, bin, s.deps)
		if err == nil {
			return q, nil
		}
		if auth.Tokens.Access == "" {
			return Quota{}, err
		}
	}
	return s.codexWeb(ctx, auth.Tokens.Access, auth.Tokens.Account)
}

func (s quotaSource) codexWeb(ctx context.Context, token, account string) (Quota, error) {
	headers := map[string]string{"User-Agent": "codex_cli_rs"}
	if account != "" {
		headers["ChatGPT-Account-Id"] = account
	}
	return s.fetch(ctx, codexUsageURL, token, headers, parseCodexWebQuota)
}

func probeCodexQuota(ctx context.Context, bin string, deps Deps) (Quota, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := prepareQuotaCommand(ctx, bin, nil, "-c", "approval_policy=never", "-c", "features.plugins=false", "app-server", "--stdio")
	in, err := cmd.StdinPipe()
	if err != nil {
		return Quota{}, errQuotaRead
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return Quota{}, errQuotaRead
	}
	wait, kill, err := startQuotaProcess(cmd, deps)
	if err != nil {
		in.Close()
		out.Close()
		return Quota{}, errQuotaRead
	}
	defer func() {
		in.Close()
		if kill != nil {
			_ = kill()
		}
		_ = wait()
	}()
	return readCodexQuotaRPC(out, in)
}

func readCodexQuotaRPC(out io.Reader, in io.Writer) (Quota, error) {
	enc := json.NewEncoder(in)
	scan := bufio.NewScanner(out)
	scan.Buffer(make([]byte, 4096), maxQuotaResponse)
	send := func(method, id string, params json.RawMessage) error {
		return enc.Encode(codexRPCMessage{JSONRPC: "2.0", Method: method, ID: json.RawMessage(id), Params: params})
	}
	read := func(id string) (json.RawMessage, error) {
		for scan.Scan() {
			var msg codexRPCMessage
			if json.Unmarshal(scan.Bytes(), &msg) != nil || msg.Method != "" || string(msg.ID) != id {
				continue
			}
			if msg.Error != nil {
				return nil, ErrUnavailable
			}
			return msg.Result, nil
		}
		return nil, errQuotaRead
	}
	const initialize = `{"clientInfo":{"name":"cove","version":"1.0.0"},"capabilities":{"experimentalApi":true}}`
	if err := send("initialize", "1", json.RawMessage(initialize)); err != nil {
		return Quota{}, errQuotaRead
	}
	if _, err := read("1"); err != nil {
		return Quota{}, err
	}
	if send("initialized", "", json.RawMessage("{}")) != nil || send("account/rateLimits/read", "2", json.RawMessage("{}")) != nil {
		return Quota{}, errQuotaRead
	}
	result, err := read("2")
	if err != nil {
		return Quota{}, err
	}
	q, err := parseCodexQuota(result)
	if err != nil && !errors.Is(err, ErrUnavailable) {
		return Quota{}, errQuotaRead
	}
	return q, err
}

func (s quotaSource) antigravity(ctx context.Context, bin string) (Quota, error) {
	if bin == "" || s.deps.ExtractVersion == nil || s.deps.IsNewerVersion == nil {
		return Quota{}, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	versionCtx, cancelVersion := context.WithTimeout(ctx, 5*time.Second)
	defer cancelVersion()
	env := []string{"AGY_CLI_DISABLE_AUTO_UPDATE=true"}
	version, err := s.run(versionCtx, bin, env, "--version")
	if err != nil {
		return Quota{}, err
	}
	// Older agy versions send /usage as a model prompt.
	if v := s.deps.ExtractVersion(string(version)); v == "" || s.deps.IsNewerVersion(v, "1.1.11") {
		return Quota{}, ErrUnavailable
	}
	out, err := s.run(ctx, bin, env, "-p", "/usage", "--output-format", "json", "--print-timeout", "20s")
	if err != nil {
		return Quota{}, ErrUnavailable
	}
	return parseAntigravityQuota(out)
}

func (s quotaSource) hermes(ctx context.Context, bin string) (Quota, error) {
	if bin == "" {
		return Quota{}, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := s.run(ctx, bin, nil, "usage", "--json")
	if err != nil {
		return Quota{}, ErrUnavailable
	}
	q, err := parseHermesQuota(out)
	if err != nil && !errors.Is(err, ErrUnavailable) {
		return Quota{}, errQuotaRead
	}
	return q, err
}
