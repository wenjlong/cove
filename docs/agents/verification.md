# Runtime Verification Lever & Non-Author Review

Passing unit tests proves individual seams work; it does not prove real user flows still work across `cove-serve`, the Workspace Engine, Remote Relay, Bots, desktop rendering, and mobile companions. Cove treats runnable verification commands and observable runtime evidence as part of every change.

> **Evidence before confidence.** Never write "tests pass" or "verified locally" without citing the exact commands run, their exit status, and the concrete output or state observed.

## Verification Tiers

| Tier | Scope | When Required |
| --- | --- | --- |
| **Tier 1 — Build & Unit Tests** | `gofmt`, `go vet`, `go build`, `go test -count=1 ./...` | Every Go PR |
| **Tier 2 — Runtime Smoke Lever** | `cmd/cove-smoke` (real `cove-serve` + `cove-serve relay` subprocesses with `-tags smoke` fake runtime) | Changes touching `cmd/cove-serve`, `internal/core`, `internal/remote`, `internal/bots`, `internal/agent`, `internal/harness`, or whenever CI runs |
| **Tier 3 — Surface / Device Checks** | Desktop PNG snapshots, real PTY interaction, mobile unit/lint tests, QR pairing & APNs sandbox | Changes touching desktop UI layout, terminal/PTY handling, `mobile/`, pairing UX, or push delivery |

## Tier 2: One-Command Smoke Lever (`cmd/cove-smoke`)

`cmd/cove-smoke` compiles `cmd/cove-serve` with `-tags smoke` into a temporary directory, spawns isolated local subprocesses (`COVE_PREFS_PATH`, `COVE_BOTS_DIR`, `COVE_DISABLE_KEYCHAIN=1`, `COVE_SMOKE_FAKE_HARNESS=1`), and exercises real HTTP, SSE, WebSocket+yamux relay tunnels, and CLI paths without touching user data, real AI CLIs, or the public internet.

Why `-tags smoke`? Production release binaries never compile `internal/remote/serve_runtime_smoke.go` (and never import `agenttest` or `harnesstest`). Only `-tags smoke` builds enable the `COVE_SMOKE_FAKE_HARNESS=1` switch, giving us zero production backdoor surface while still testing real `cove-serve` process startup, CLI parsing, lock files, isolated persistence, and shutdown.

### Run Commands

POSIX (macOS / Linux):

```sh
# All 3 core flows (text summary)
CGO_ENABLED=0 go run ./cmd/cove-smoke --flow all

# Paste-ready Markdown table for a PR's Verification section
CGO_ENABLED=0 go run ./cmd/cove-smoke --flow all --format markdown

# Run a single flow and keep the temp dir for log inspection
CGO_ENABLED=0 go run ./cmd/cove-smoke --flow relay --keep
```

Windows PowerShell 5.1:

```powershell
$env:CGO_ENABLED = '0'
go run ./cmd/cove-smoke --flow all --format markdown
```

### Flags

| Flag | Values | Purpose |
| --- | --- | --- |
| `--flow` | `all` (default), `local-turn`, `relay`, `bot-trigger` | Select which core flow(s) to execute |
| `--format` | `text` (default), `markdown` | Emit human-readable lines or a PR-ready Markdown table |
| `--keep` | `bool` | Preserve the temporary directory after exit for debugging |
| `--timeout` | `duration` (default `45s`) | Per-flow deadline |

### Core Flows Covered

1. **`local-turn` (Workspace Host + multi-agent switch)**: Initializes an isolated temp Git repo, starts `cove-serve`, pairs over loopback, opens an SSE watcher, runs a Turn on fake provider `claude` and a second Turn on fake provider `codex` (exercising the real headless `runJournal` -> `desktopRuns` -> `agent.Runner` dispatch path), and verifies SSE delivery, provider-labeled echo replies for both providers, and settled thread status.
2. **`relay` (Remote Relay + reconnect)**: Starts a real `cove-serve relay`, confirms `503` while host is offline, connects `cove-serve --relay` over WebSocket+yamux, pairs through `/h/<hostID>/...`, verifies simultaneous SSE (`: connected`) and REST multiplexing, stops the host (asserts `503`), restarts the host with the same state dir and host ID, and confirms the previously paired device token succeeds again with `200`.
3. **`bot-trigger` (Unattended Bot Turn + self-management CLI)**: Creates a Bot with `PermissionMode: "ask"` and an Automation whose prompt triggers a non-auto-allowed approval (`[smoke:approve]`). Triggers `RunBotAutomation`, asserts the unattended turn completes with `[smoke-bot] approval=deny` (failing immediately if auto-allowed), and verifies `cove-serve bot list` exits `0` and lists the Bot against the isolated `COVE_BOTS_DIR`.

## Tier 3: Manual / Device Checklists

Use these when your change touches surfaces outside `cmd/cove-smoke`:

- **Desktop UI layout / overlays / typography**
  - Render Light and Dark snapshots to a temp dir outside the repo:
    - POSIX: `COVE_SCREENSHOT_DIR=/tmp/cove-shots CGO_ENABLED=0 go test -v ./internal/ui`
    - PowerShell: `$env:COVE_SCREENSHOT_DIR = "$env:TEMP\cove-shots"; $env:CGO_ENABLED = '0'; go test -v ./internal/ui`
  - Visually inspect the generated PNGs and attach relevant captures directly to the PR (never commit them).
- **Real PTY & embedded terminal**
  - Launch `CGO_ENABLED=0 go run .`, open a thread terminal, run an interactive command (e.g. shell prompt, resize pane, Ctrl+C), and confirm clean exit with no orphan process or UI stall.
- **Mobile companions (`mobile/`)**
  - Follow [docs/agents/mobile.md](mobile.md) for Android (`./gradlew testDebugUnitTest lintDebug`) and iOS (`xcodebuild test`) checks.
- **QR pairing & APNs push (device / sandbox)**
  - Start `cove-serve` with LAN/Tailscale or `--relay` (and APNs flags when testing push), scan the pairing URI from Cove Mobile, verify snapshot/SSE sync, trigger an approval or completion notification, and confirm delivery on device. Note clearly in the PR when physical hardware or APNs credentials are unavailable.

## Non-Author Verification

Authors naturally test the happy path they just wrote. Verification should stand up to someone who did **not** write the diff:

1. **Concrete evidence in PR descriptions.** Include the exact commands run, exit statuses, key observed lines (for example the `--format markdown` table from `cmd/cove-smoke`), and an explicit list of any Tier 3 flows **not** exercised.
2. **Independent-context review for complex changes.** For changes touching `internal/core`, `internal/remote`, `internal/bots`, concurrency/locking, build tags, or cross-package contracts, run a review in a fresh context (such as a Review Subagent) with no memory of the implementation chat. Ask it to check both:
   - **Standards**: `AGENTS.md`, `CODING_STANDARDS.md`, and this file.
   - **Evidence**: whether the stated verification actually proves the changed behavior and guards against regressions.
3. **Skip ceremony on trivial docs/typos.** A one-line typo or comment fix only needs proportional verification — do not spin up a Review Subagent or device test without cause.

## CI Integration

`.github/workflows/ci.yml` runs `go run ./cmd/cove-smoke --flow all` inside the `test` job across `macos-15-intel`, `ubuntu-latest`, and `windows-latest` so the smoke lever itself stays working on every supported desktop platform.
