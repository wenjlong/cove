<div align="center">
  <img src="assets/logo.svg" alt="Cove Logo" width="88" height="88" />
  <h1>Cove</h1>
  <p><strong>A lightweight, pure-Go native desktop workspace for running and reviewing multiple AI coding agents in parallel across isolated Git worktrees.</strong></p>

  <p>
    <strong>English</strong> · <a href="README.zh-CN.md">简体中文</a>
  </p>

  <p>
    <a href="https://github.com/murongg/cove/releases/latest"><img src="https://img.shields.io/github/v/release/murongg/cove?sort=semver&label=Release" alt="Latest Release" /></a>
    <img src="https://img.shields.io/badge/Go-Pure%20Go%20%7C%20CGO__ENABLED%3D0-00ADD8?logo=go&logoColor=white" alt="Pure Go Zero CGO" />
    <a href="https://github.com/murongg/cove/releases/latest"><img src="https://img.shields.io/badge/Desktop-macOS%20%7C%20Linux%20%7C%20Windows-11131A" alt="Desktop Platforms" /></a>
    <a href="https://testflight.apple.com/join/egc2MqMT"><img src="https://img.shields.io/badge/iOS-TestFlight-0A84FF?logo=apple&logoColor=white" alt="iOS TestFlight" /></a>
    <a href="https://github.com/murongg/cove/releases?q=%22Cove+Mobile+android%22"><img src="https://img.shields.io/badge/Android-APK-3DDC84?logo=android&logoColor=white" alt="Android APK" /></a>
  </p>

  <br />

  <img src="assets/banner-v2.png" alt="Cove shows a code diff on desktop and the same test approval request on desktop and mobile" width="100%" />
</div>

---

## Overview

Cove brings your local CLI coding agents together in a fast, GPU-rendered native desktop application built on [MyGo](https://github.com/egoist/mygo) — with **zero WebView**, **zero Electron**, and **`CGO_ENABLED=0`**.

Instead of juggling terminal tabs or risking branch conflicts when delegating tasks, Cove isolates each conversation in its own **Git worktree**, streams structured agent output and tool approvals inline, lets you review diffs side-by-side, and syncs live to native **iOS** and **Android** companion apps over LAN or Tailscale.

## Highlights

- **Parallel Git Worktree Isolation** — Spin up a fresh Git worktree and branch per task without stashing. Inspect changes, commit, push, and create pull requests (via `git` and `gh`) directly from the workspace.
- **GitHub PRs and CI** — Sign in with `gh` to discover open GitHub.com PRs by worktree branch, including PRs created outside Cove. Click the PR number to open GitHub or its status icon for checks, failed Actions logs, unresolved reviews, agent fixes, reruns and post-merge cleanup. After a recognized push or PR creation, the initiating chat shows the CI result and commit SHA. Older linked pushes are checked for up to 24 hours.
- **Local CLI Coding Agents** — Auto-detects installed CLIs on your `PATH`, streams thinking/tool/plan/usage updates, supports session resume, model & thinking-effort pickers, image/file attachments, inline tool approval cards, and built-in CLI update checks.
- **Session titles** — Cove starts with the first prompt and uses the title your CLI reports when available. No extra model request is made. Press `Cmd/Ctrl+R` to name a session across tabs and the sidebar. Clear the name to follow the agent’s title again.
- **Multi-Tab & Split-Pane Workflow** — Organize active worktrees across tabs (pin, color-tag, rename, drag-reorder), open side-by-side split panes (`Cmd/Ctrl+\`), and jump anywhere with the `Cmd/Ctrl+K` Command Palette.
- **Built-in Diff Inspector & Embedded Terminal** — Review changes in a collapsible Unified/Split diff inspector (`Cmd/Ctrl+D`) and pop up a worktree-scoped native `libghostty-vt` terminal tray (`Ctrl+\``) whenever you need a shell.
- **Native Mobile Companion & Headless Daemon** — Pair **Cove Mobile** (native SwiftUI for iOS 18+ with Live Activities & Face ID, native Kotlin Jetpack Compose for Android 8.0+) via QR code over LAN, [Tailscale](docs/en/tailscale-setup.md), or a [self-hosted relay](docs/en/relay-setup.md) (`cove-serve relay`, no VPN required), or run `cove serve` headless on an always-on host.
- **Polished Native UX & 8 Languages** — Light/Dark OKLCH themes, customizable UI/monospace fonts & zoom, SHA-256 verified in-app auto-updates, and full localization in **English**, **简体中文**, **繁體中文**, **日本語**, **한국어**, **Español**, **Français**, and **Deutsch**.

## Supported Coding Agents

Cove wraps your existing local agent CLIs — bring your own accounts, keys, and subscriptions:

| Agent | CLI Binary | Description |
| :--- | :---: | :--- |
| **Claude Code** | `claude` | Anthropic Claude Code CLI for multi-file edits & terminal runs |
| **Codex CLI** | `codex` | OpenAI Codex CLI for autonomous coding & patch generation |
| **Antigravity** | `agy` | Antigravity agentic coding & multi-agent orchestration CLI |
| **OpenCode** | `opencode` | Open-source multi-provider coding CLI with ACP & BYOK model support |
| **MiMo Code** | `mimo` | Xiaomi's coding CLI with ACP support. Sign in with `mimo auth login`. |
| **Hermes** | `hermes` | Nous Research autonomous coding agent with ACP, persistent memory & skills |
| **ZCode** | `zcode` | Z.ai open-source coding agent harness for GLM models with app-server streaming |
| **Pi** | `pi` | Extensible coding agent with local sessions and configurable models |
| **Grok Build** | `grok` | Grok Build coding agent CLI |
| **Oh My Pi** | `omp` | Extensible coding agent with configurable models and tool permissions over ACP |
| **CodeBuddy** | `codebuddy` | Tencent coding CLI with session resume and tool approvals over ACP |
| **Cursor Agent** | `cursor-agent` | Legacy Cursor CLI with Agent, Ask and Plan modes over ACP |
| **GitHub Copilot CLI** | `copilot` | [Copilot ACP](https://docs.github.com/en/copilot/reference/copilot-cli-reference/acp-server) with session commands and skills |
| **Qwen Code** | `qwen` | [Qwen Code](https://github.com/QwenLM/qwen-code) with workspace models and commands over ACP |
| **Kiro** | `kiro-cli` | [Kiro ACP](https://kiro.dev/docs/cli/acp/) with session loading and command discovery |
| **Cline** | `cline` | [Cline CLI](https://github.com/cline/cline/blob/main/docs/cli/cli-reference.mdx) with local sessions and Plan and Act modes |

For the [unified Grok Build CLI](https://docs.grok.com/build/whats-new) (`grok` 2.x), choose **Grok Build**. If both names point to the same executable, Cove detects it as Grok Build.

For the standalone legacy CLI, run `cursor-agent login`, then re-detect agents in **Settings → Agents** and select **Cursor Agent**. After a session starts or resumes, type `/` to see commands advertised by that session. Cove forwards the command and arguments together. Use the CLI terminal for interactive commands that ACP does not list. The legacy CLI supports session resume but does not advertise session forking.

For Copilot, Qwen Code, Kiro and Cline, install and sign in to the CLI first, then re-detect it in **Settings → Agents**. Cove starts `copilot --acp`, `qwen --acp`, `kiro-cli acp` or `cline --acp` in the worktree. Each CLI controls its own permissions. Session resume depends on the installed CLI. Cove does not offer session forks for these four agents.

After starting or loading a chat, type `/` to see the session’s commands. Cove forwards standard ACP commands with their arguments. Kiro’s extension also accepts commands with a single value, such as `/effort high`. Use the terminal for interactive pickers, sign-in, Kiro commands requiring structured arguments, and CLI-only commands. Cline uses the local session backend. When it advertises the corresponding modes, `/plan` and `/act` switch modes and send any following text as the prompt.

### Goal mode

Click the target beside the attachment button or type `/goal`. The **Goal mode** chip appears below the text, and the editor shows only the objective. Click × to keep the draft as a regular message without changing a saved goal. The agent decides when to continue and when to stop.

**Codex** reports the objective and status above the composer. Use `/goal` to check a saved goal, `/goal pause` to pause, `/goal resume` to continue or `/goal clear` to remove it. Use Stop to interrupt the current turn immediately.

Grok Build and OpenCode (2.4.6+ with goal metadata) can also report live goal state. Claude Code reports goal changes through CLI acknowledgments. Cove labels completion as an estimate after a successful model turn with no pending background tasks. A later goal check can reopen it. Expand the status bar for the full objective, reported token usage and latest check when available. Cove restores the last snapshot on reopen. An idle goal is not running.

For Codex, enable usage tracking and click the refresh icon on a usage-limited goal to request one automatic resume. Cove waits for a successful quota poll with capacity in every reported window, then checks the goal again with Codex. A new turn, session switch or app restart cancels this request. Budget limits require manual action.

For other agents, click the **Goal mode** label to see this session’s goal commands. Press Esc to close the menu and keep your draft. Commands queue while the agent is busy. The CLI version, configuration and installed plugins determine what works.

| Agent | Goal shortcuts |
| --- | --- |
| Claude Code, CodeBuddy | Check status and clear |
| OpenCode, Hermes, Qwen Code, DeepSeek Harness, Oh My Pi, Pi (with goal extension) | Check status, pause, resume and clear |
| Kimi | Check status, pause, resume and cancel with `/goal cancel` |
| Grok Build | Check status, pause and resume. The live goal bar also offers clear. |
| Kiro, MiMo Code | Clear |
| ZCode | Resume |
| GitHub Copilot CLI | Use `/goal` or the advertised `/autopilot` alias and turn it off with `off` |
| Cline (with goal plugin) | Check status with `/goal status` and turn off with `/goal off` |
| Antigravity, Cursor Agent | Send a goal when the session offers `/goal` |
| Factory Droid | Start Missions with `/missions`, then provide the objective separately |

When a command is unavailable in chat, choose **Open in TUI**. The target in the terminal toolbar lets you insert a command for review. Press Enter to submit it yourself. Multiline goals are copied instead. Check the CLI’s command list first, especially for plugins and older versions.

### Long-term Bot goals

Open a Claude Code or Codex bot and choose **Home → Long-term goals → + Goal**. Try “Track changes to the libraries we use. Flag breaking changes with links to release notes.” Keep Cove or `cove serve` running on the host. Web research depends on the CLI and account.

Background research with Codex requires a CLI supporting `exec --ignore-user-config`. It uses CLI credentials and skips user `config.toml` settings, including MCP servers and custom model providers. Regular chats are unaffected.

**Goal settings** applies to all goals for that bot. **Suggest** checks sources and recommends next steps. **Autonomous** also researches, drafts and adjusts the plan. You can pick a second bot to answer research questions. **Off** pauses background goals while existing automations keep running.

The daily limit defaults to six agent turns shared across goals, including requests to the selected helper. A turn can use multiple model calls. The **Journal** shows the last 12 reports. If the bot asks for a decision or fails three times in a row, edit the objective as needed and resume. Review proposed goals and skills before saving. To delegate work, add the next step to your draft, review it and choose **Dispatch Worker**.

## Download & Installation

### Desktop ([Latest Release](https://github.com/murongg/cove/releases/latest))

Open **Assets** on the latest release and choose the file for your system. The release includes `SHA256SUMS.txt` for verification.

| Platform | Architecture | Asset suffix |
| :--- | :--- | :--- |
| **macOS** | Apple Silicon (`arm64`) | `-macos-arm64.dmg` or `-macos-arm64.zip` |
| **macOS** | Intel (`amd64`) | `-macos-amd64.dmg` or `-macos-amd64.zip` |
| **Windows** | `amd64` | `-windows-amd64-setup.exe`, `-windows-amd64.msi`, or portable `-windows-amd64.zip` |
| **Linux** | `amd64` | `-linux-amd64.tar.gz` |
| **Linux** | `arm64` | `-linux-arm64.tar.gz` |

### Mobile Companion

| Platform | Requirement | Download |
| :--- | :--- | :--- |
| **iOS** | iOS 18.0+ | [**Join TestFlight** (Recommended)](https://testflight.apple.com/join/egc2MqMT) · [GitHub Releases (`.ipa`)](https://github.com/murongg/cove/releases?q=%22Cove+Mobile+ios%22) |
| **Android** | Android 8.0+ | [Android Releases (`.apk`)](https://github.com/murongg/cove/releases?q=%22Cove+Mobile+android%22) |

> Desktop releases (`v*.*.*`) and mobile companion releases (`ios-v*`, `android-v*`) are versioned independently and negotiate compatibility at runtime. Both desktop and Android apps support in-app auto-updates.

### Build from Source

**Prerequisites:**
- [Go](https://go.dev/dl/) (matching `go.mod`)
- `git` installed and available on `PATH` (and optionally [`gh`](https://cli.github.com/) for creating pull requests)
- At least one supported CLI coding agent installed locally

```sh
git clone https://github.com/murongg/cove.git
cd cove

# Launch Cove directly
CGO_ENABLED=0 go run .

# Or compile a standalone binary
CGO_ENABLED=0 go build -o cove .
```

### Agent CLIs in WSL

On Windows, Cove looks for each supported agent CLI in your default WSL distribution when its Windows executable is unavailable. Install and sign in to the CLI inside WSL, then choose **Settings → Agents → Re-detect** in Cove. Use `wsl.exe --set-default <Distribution>` if you installed the CLI in a different distribution. Update WSL installations from within that distribution.

When sharing a linked worktree between Windows Git and Linux Git, both need to be able to resolve its Git metadata paths. Recent Git versions support relative links for this setup.

## Connect from another desktop

1. On the host, enable sync under **Settings → Remote & Mobile**. Open the pairing QR dialog to see the address and one-time code. For a headless host, use the address and code printed by `cove serve`.
2. On the second computer, open **Settings → Remote & Mobile → Add device**, enter the full address and code, and choose **Pair and connect**. Keep the `/h/…` path for a relay. Use a trusted LAN, Tailscale, or HTTPS.
3. Check the host name at the bottom of the sidebar. Continue chats, handle approvals and questions, review diffs, commit and push, or create a PR. Enter paths on the host when adding folders. Worktrees and agents run there.

Open **Settings → Remote & Mobile** to add, rename, switch between, or forget devices. Choose **Switch back** next to **This computer** to return to your local workspace. Cove keeps separate tabs, split views, and drafts for each host while the app runs. Pairing credentials persist in `remote-hosts.json` in the configuration directory. Forgetting a host removes the local record only. The client resyncs after a disconnect. Check the host before retrying an action whose outcome is unclear.

Remote terminals, TUI mode, attachments, opening a local editor, inline review comments, and worktree deletion are disabled in the usual workspace layout. Hover over a disabled control for details. Queue controls depend on host support.

## Mobile Sync & Headless Mode (`cove serve`)

Desktop starts or connects to one resident `cove serve` process per user configuration directory. The standalone `cove-serve` binary can host the same workspace. Only one local desktop can edit it at a time. Closing the window leaves background turns, queued follow-ups and enabled mobile sync running. Reopen Cove to reconnect. Interactive terminals and turns started with background runs turned off still close with the window.

Run `cove serve --status` to check the service and its mobile listen address. Use `cove serve --stop` after closing the desktop and finishing active turns. If a system service manager owns the process, stop it there to prevent automatic restart. To change CLI launch options, stop the existing service first. Turning off mobile sync closes network access while keeping local desktop access available.

During an upgrade from v0.30.0, the old helper finishes its active turns and exits when idle. The new core relays approvals and cancellations to it and runs new turns itself. On later upgrades, the desktop replaces an older desktop-managed core at the next launch with no attached desktop or active turns. A busy core keeps serving compatible clients. Upgrade a manually started service through its original launcher.

Cove can stream live agent sessions, tool approvals, and diffs to **Cove Mobile** on your phone:

1. **From Desktop:** Open **Settings → Remote & Mobile → Mobile LAN sync**, toggle it on, and scan the QR code from Cove Mobile.
2. **Over Tailscale (anywhere, 4G/5G):** Cove automatically detects your local Tailscale tailnet and advertises your Tailscale IP or `tailscale serve` HTTPS URL in the pairing QR code. See [docs/en/tailscale-setup.md](docs/en/tailscale-setup.md) for the step-by-step setup guide.
3. **Via Custom Address / Port Forwarding (`frp`, SSH, Cloudflare Tunnel, reverse proxy):** Already forwarding local port `8420` via `frp`, `ssh -R`, Cloudflare Tunnel, or Nginx/Caddy? Enter your external URL (e.g. `https://home.example.com` or `1.2.3.4:18420`) under **Settings → Remote & Mobile → Custom address / Port forwarding** (or pass `--public-host` to `cove-serve`) to generate a direct pairing QR code.
4. **Via Self-Hosted Relay (anywhere, no VPN):** Keep Cove running on your local computer and route mobile traffic through a lightweight stateless `cove-serve relay` server on your own VPS (`cove-serve relay` + outbound WebSocket/`yamux` reverse tunnel — no Tailscale or mobile VPN needed). Configure it in **Settings → Remote & Mobile → Self-hosted relay** or pass `--relay` / `--relay-secret` to `cove-serve`. See [docs/en/relay-setup.md](docs/en/relay-setup.md) for Caddy, Nginx, and systemd setup examples.
5. **Headless Daemon:** Run Cove on an always-on Mac mini, Linux box, or Windows host without a GUI. The one-click installers download the lightweight headless `cove-serve` binary (built from `cmd/cove-serve` with zero GUI dependencies, falling back to the full archive on older releases) and configure auto-start (`systemd` on Linux, `launchd` on macOS, Scheduled Task on Windows):

```sh
# macOS & Linux — one-click install & start background service
curl -fsSL https://raw.githubusercontent.com/murongg/cove/main/scripts/install-serve.sh | sh

# Pass flags to register repos, customize the listen address, or uninstall
curl -fsSL https://raw.githubusercontent.com/murongg/cove/main/scripts/install-serve.sh | sh -s -- --addr 0.0.0.0:8420 --repo ~/code/my-project
curl -fsSL https://raw.githubusercontent.com/murongg/cove/main/scripts/install-serve.sh | sh -s -- --uninstall
```

```powershell
# Windows (PowerShell 5.1+ / pwsh) — one-click install & start Scheduled Task
irm https://raw.githubusercontent.com/murongg/cove/main/scripts/install-serve.ps1 | iex

# Pass flags to register repos, customize the listen address, or uninstall
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/murongg/cove/main/scripts/install-serve.ps1))) -Addr 0.0.0.0:8420 -Repo C:\code\my-project
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/murongg/cove/main/scripts/install-serve.ps1))) -Uninstall
```

Or run `cove serve` manually:

```sh
# Start the headless remote server and print a one-time pairing code
cove serve --addr 0.0.0.0:8420 --repo /path/to/your/repo

# Generate a macOS LaunchAgent plist for auto-start on boot
cove serve --print-launchd
```

Use `--no-tailscale` to restrict pairing advertisements to LAN only, or configure `--apns-key`, `--apns-key-id`, and `--apns-team-id` for direct iOS APNs push notifications.

## Keyboard Shortcuts

| Shortcut | Action |
| :--- | :--- |
| `CmdOrCtrl+K` | Open or close the Command Palette |
| `CmdOrCtrl+T` / `CmdOrCtrl+N` | Open a new blank worktree chat tab in the focused pane |
| `CmdOrCtrl+W` | Close the active tab in the focused pane |
| `CmdOrCtrl+R` | Rename the active tab |
| `CmdOrCtrl+1` … `CmdOrCtrl+9` | Switch to tab 1–8 (or last tab with `9`) |
| `CmdOrCtrl+[` / `CmdOrCtrl+]` | Navigate back / forward through thread history |
| `CmdOrCtrl+\` | Toggle side-by-side split panes |
| `CmdOrCtrl+B` | Toggle the left sidebar |
| `CmdOrCtrl+D` | Toggle the right Changes & Diff inspector |
| `Ctrl+\`` | Toggle the slide-up `libghostty-vt` terminal tray |
| `CmdOrCtrl+=` / `-` / `0` | Increase, decrease, or reset font size |
| `CmdOrCtrl+,` | Open or close Settings |
| `Enter` / `CmdOrCtrl+Enter` | Submit prompt / insert a newline in the composer |
| `Escape` | Dismiss open overlays, pickers, or modals |

## Architecture

```text
cove/
├── main.go                 # Desktop entry point, native menus, CLI dispatch (`--version`, `serve`)
├── assets/                 # App icon and SVG branding assets
├── docs/                   # Guides (Tailscale, self-hosted relay, privacy)
├── internal/
│   ├── agent/              # Streaming runners for local CLI agents, ACP sessions, hook server, slash commands
│   ├── bots/               # Resident Bots domain: connectors, scheduler, memory, goals, MCP OAuth
│   ├── components/         # Reusable, domain-agnostic native UI kit (MyGo)
│   ├── config/             # Atomic local JSON preferences
│   ├── core/               # Canonical Workspace Engine shared by desktop and `cove serve`: state, turns, queues, approvals/questions, persistence, hooks, events (ADR-0002)
│   ├── diagram/            # Mermaid, ASCII, and SVG diagram parsing/rendering
│   ├── extsync/            # One-way import of Orca and T3 Code workspace data
│   ├── git/                # Pure-Go wrappers around system `git` and `gh` CLIs
│   ├── i18n/               # Embedded ARB/ICU catalogs for 8 languages
│   ├── process/            # Cross-platform subprocess management
│   ├── pty/                # Cross-platform PTY plumbing
│   ├── remote/             # Mobile HTTP/SSE sync server, QR pairing, Tailscale detection, APNs
│   ├── ui/                 # Native desktop UI: Workspace Seam, Sidecar store, views, tabs, diff panel, settings, onboarding
│   └── updater/            # SemVer GitHub Releases auto-updater with SHA-256 verification
├── mobile/
│   ├── ios/                # Native SwiftUI iOS companion app & Live Activity widget
│   └── android/            # Native Kotlin Jetpack Compose Android companion app
└── scripts/                # macOS, Windows, iOS, and Android packaging scripts
```

Desktop and `cove serve` share one canonical `core.Engine` (ADR-0002). The desktop reads and mutates workspace state through the Workspace Seam in `internal/ui/workspace.go`; ephemeral UI state lives only in the UI-thread-confined Sidecar store; Demo Fixtures live only in the UI-local adapter; background-client turns execute through the Engine journal adapter.

## Development & Verification

```sh
# Static checks
CGO_ENABLED=0 go build ./...
CGO_ENABLED=0 go vet ./...

# Run deterministic headless unit & UI tests
CGO_ENABLED=0 go test -v ./...

# Render Light & Dark workspace PNG snapshots for visual inspection
COVE_SCREENSHOT_DIR=/tmp/cove-shots CGO_ENABLED=0 go test -v ./internal/ui
```

For design tokens, engineering conventions, and the final workspace ownership architecture, see [DESIGN.md](DESIGN.md), [AGENTS.md](AGENTS.md), [docs/agents/architecture.md](docs/agents/architecture.md), [GLOSSARY.md](GLOSSARY.md), and [ADR-0002](docs/adr/0002-collapse-workspace-backend-onto-core-engine.md).

## Project information

Cove is distributed under the [MIT License](LICENSE). Third-party components retain their own licenses.

- [Contributing](CONTRIBUTING.md) and [Code of Conduct](CODE_OF_CONDUCT.md)
- [Private vulnerability reporting](SECURITY.md)
- [Privacy and data flow](docs/en/privacy.md)
