# Versioning & Release Convention

Cove uses **Semantic Versioning 2.0.0** (`vMAJOR.MINOR.PATCH`) with Git tags as the single source of truth.

## Format & Channels

- **Stable releases:** `vMAJOR.MINOR.PATCH` (lowercase `v` prefix, three numeric segments, e.g. `v0.1.0`, `v1.2.3`).
- **Pre-releases:** `vMAJOR.MINOR.PATCH-<channel>.<n>` where `<channel>` is `alpha`, `beta`, or `rc` (e.g. `v0.2.0-beta.1`, `v0.2.0-rc.2`).
  - Tags containing `-` are automatically published as GitHub **Pre-releases** by `.github/workflows/release.yml` and are skipped by GitHub's `/releases/latest` endpoint, so stable users are never auto-prompted to install pre-releases.
  - `internal/updater.CompareVersions` orders pre-releases strictly before their final release (`v0.2.0-alpha.1 < v0.2.0-beta.1 < v0.2.0-rc.1 < v0.2.0`).
- **Mobile releases (iOS & Android, decoupled from desktop):** Desktop `v*.*.*` releases in `.github/workflows/release.yml` build **desktop only** (macOS, Linux, Windows) and never trigger iOS or Android builds. Both mobile apps ship on their own version tracks via `.github/workflows/release-mobile.yml` (`make_latest: false`, so desktop `/releases/latest` is never hijacked):
  - **iOS / TestFlight:**
    - **TestFlight beta iterations:** `ios-vMAJOR.MINOR.PATCH-beta.<n>` (e.g. `ios-v0.2.0-beta.1`, `ios-v0.2.0-beta.2`). All betas in a cycle share `CFBundleShortVersionString = MAJOR.MINOR.PATCH` (`0.2.0`), while CI queries App Store Connect (`scripts/testflight -next-build`) for the highest existing build number and sets `CFBundleVersion = max + 1`. CI automatically sets "What to Test", submits Beta App Review, and distributes to external TestFlight groups (all external groups by default, or `vars.TESTFLIGHT_GROUPS`).
    - **App Store submission candidate:** `ios-vMAJOR.MINOR.PATCH` (no `-beta` suffix, e.g. `ios-v0.2.0`). Select the uploaded build in App Store Connect to submit to the App Store, then bump the iOS marketing version for the next cycle (`ios-v0.2.1-beta.1` or `ios-v0.3.0-beta.1`).
  - **Android:**
    - **Stable APK releases:** `android-vMAJOR.MINOR.PATCH` (e.g. `android-v0.2.0`). Published as a non-latest GitHub Release with `Cove-<tag>-android.apk` + `SHA256SUMS.txt` and automatically discovered by Android's in-app `CoveAppUpdater` (which paginates past desktop-only releases).
    - **Pre-releases:** `android-vMAJOR.MINOR.PATCH-<channel>.<n>` (e.g. `android-v0.2.0-beta.1`). Published as a GitHub Pre-release (skipped by `CoveAppUpdater` for stable users); `scripts/package-android.sh` encodes channel ordering (`alpha < beta < rc < final`) into `versionCode` so in-place upgrades and Play Store uploads never collide.
    - **Release signing:** Configure `ANDROID_KEYSTORE_BASE64`, `ANDROID_KEYSTORE_PASSWORD`, `ANDROID_KEY_ALIAS`, and `ANDROID_KEY_PASSWORD` secrets so every CI APK shares one signing certificate (required for in-place Android upgrades without uninstalling).
  - **Combined mobile tag (optional):** `mobile-vMAJOR.MINOR.PATCH` builds both Android and iOS together in `.github/workflows/release-mobile.yml`.
  - **Version independence:** Do not try to keep iOS or Android version numbers aligned with frequent desktop `v*.*.*` releases; compatibility is negotiated via runtime API metadata (`host.version`).
- **Local development builds:** Leave `main.version = "dev"`. Never hardcode a release version into Go files, `Info.plist`, or a separate `VERSION` file (updating `CHANGELOG.md` in release commits records human-readable release history and does not change build version injection). Background auto-update checks are disabled automatically on `dev` builds.

## Increment Rules

- **Pre-`1.0.0` (`v0.MINOR.PATCH`):**
  - Bump **`PATCH`** (`v0.1.0` -> `v0.1.1`) for bug fixes, copy/i18n fixes, test/CI fixes, and minor UI polish.
  - Bump **`MINOR`** (`v0.1.0` -> `v0.2.0`) for new user-facing features, new Agent providers, or preference/config changes.
  - Promote to **`v1.0.0`** once core workspace workflows, preferences schema, and auto-updates are stable.
- **Post-`1.0.0` (`vMAJOR.MINOR.PATCH`):**
  - Bump **`MAJOR`** for breaking preference/config migrations or dropped OS support.
  - Bump **`MINOR`** for backward-compatible features.
  - Bump **`PATCH`** for backward-compatible bug fixes and security patches.

## Build Injection & Updater Asset Contract

- Release builds inject the Git tag via `-ldflags "-s -w -X main.version=${TAG}"` (exposed by `cove --version`, Settings -> General -> Software updates, and `internal/updater`).
- `scripts/package-macos.sh` derives macOS `CFBundleShortVersionString` and `CFBundleVersion` by stripping the leading `v` and any `-prerelease` suffix so `Info.plist` always stays numeric (`X.Y.Z`) for Apple codesigning and notarization.
- `scripts/package-windows.ps1` normalizes Windows installer versions to numeric `X.Y.Z` (MSI) / `X.Y.Z.0` (PE `VERSIONINFO` & Inno Setup), generates a multi-resolution `.ico` from `assets/icon.png` via `scripts/windows/makeico.go`, optionally embeds PE resources via `go-winres`, and builds the portable `.zip`, Inno Setup `-setup.exe`, and WiX v5 `.msi` installers targeting per-user `%LocalAppData%\Programs\Cove`.
- **Do not rename release artifacts** without updating `.github/workflows/release.yml`, `scripts/package-macos.sh`, `scripts/package-windows.ps1`, and `internal/updater.ExpectedAssetName`:
  - macOS: `Cove-<tag>-macos-<arm64|amd64>.zip` (in-app updater target, stapled when notarized) and `Cove-<tag>-macos-<arm64|amd64>.dmg` (manual installer)
  - Linux: `Cove-<tag>-linux-<amd64|arm64>.tar.gz`
  - Windows: `Cove-<tag>-windows-amd64.zip` (portable archive & in-app updater target), `Cove-<tag>-windows-amd64-setup.exe` (Inno Setup installer), and `Cove-<tag>-windows-amd64.msi` (WiX v5 MSI installer)
  - Headless daemon (`cmd/cove-serve`, zero GUI dependencies): `cove-serve-<tag>-<linux|macos>-<amd64|arm64>.tar.gz` and `cove-serve-<tag>-windows-<amd64|arm64>.zip` (preferred by `scripts/install-serve.sh` and `scripts/install-serve.ps1`, with automatic fallback to desktop archives on older releases)
  - Android: `Cove-<tag>-android.apk` (Kotlin Jetpack Compose companion app built by `scripts/package-android.sh`, scanned by Android's in-app `CoveAppUpdater`)
  - iOS: `Cove-<tag>-ios.ipa` (signed via App Store Connect API cloud-managed distribution cert + automatic TestFlight upload & external group distribution when `APPLE_TEAM_ID` and `APPLE_API_KEY_*` secrets are configured) or `Cove-<tag>-ios-unsigned.ipa` (sideload fallback), built by `scripts/package-ios.sh`
  - Mobile-only releases: `.github/workflows/release-mobile.yml` (`ios-v*.*.*`, `android-v*.*.*`, `mobile-v*.*.*`, or manual dispatch) publishes with `make_latest: false` so desktop `/releases/latest` is never hijacked; desktop `v*.*.*` releases in `.github/workflows/release.yml` build desktop targets only.
  - Checksums: `SHA256SUMS.txt` (required; desktop and Android in-app updaters verify SHA-256 before staging)

## Cutting a Release

Before every release, compare the candidate with the previous published version for each platform being released. Review the changes and run regression checks on existing workflows affected by them before creating or pushing release tags.

If a regression is found, pause the release immediately and try to fix it in a new pull request. Resume the release only after the fix is merged and the regression checks pass on the updated candidate.

Every release across all tracks (`v*.*.*`, `ios-v*.*.*`, `android-v*.*.*`, and `mobile-v*.*.*`) **must** have its own dedicated release commit (`chore(release): <tag>`) that prepends the release notes to `CHANGELOG.md` before tagging. Never attach a release tag directly to a feature, fix, or docs commit.

Use `./scripts/release.sh <tag>` to run verification checks (`gofmt`, `go vet`, `go test`), prepend the release section to `CHANGELOG.md`, create the `chore(release): <tag>` commit, and create the annotated release tag:

```sh
# Preview the CHANGELOG.md entry and release plan without modifying files or git state
./scripts/release.sh --dry-run v0.25.0

# 1. Desktop release (.github/workflows/release.yml)
./scripts/release.sh v0.25.0
git push origin HEAD v0.25.0

# 2. iOS TestFlight beta or App Store release (.github/workflows/release-mobile.yml)
#    Multiple -beta.N tags share one marketing version with auto-incremented ASC build numbers.
./scripts/release.sh ios-v0.6.0-beta.1
git push origin HEAD ios-v0.6.0-beta.1

# 3. Android APK release (.github/workflows/release-mobile.yml)
./scripts/release.sh android-v0.6.0
git push origin HEAD android-v0.6.0

# 4. Combined mobile release (.github/workflows/release-mobile.yml)
./scripts/release.sh mobile-v0.6.0
git push origin HEAD mobile-v0.6.0
```

When `main` requires pull requests, run `./scripts/release.sh --no-tag <tag>` on a release branch, merge the `chore(release): <tag>` PR into `main`, and then create and push the annotated tag on the merged release commit.
