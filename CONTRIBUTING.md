# Contributing to Cove

Bug reports, translations, documentation, and code contributions are welcome. You can open issues and pull requests in English or Simplified Chinese. Use the [issue forms](https://github.com/murongg/cove/issues/new/choose) for bugs and feature requests, and follow the [security policy](SECURITY.md) for vulnerabilities. The [code of conduct](CODE_OF_CONDUCT.md) applies in project spaces.

## Build and verify locally

Fork and clone Cove, then create a branch for your change. Run the commands below from the repository root unless noted otherwise.

### Desktop and headless host

Install Git and the Go version specified in [go.mod](go.mod). Install and authenticate a supported agent CLI if you want to try a live session. On macOS or Linux, run:

```sh
CGO_ENABLED=0 go run .
CGO_ENABLED=0 go build ./...
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go test -count=1 ./...
```

On Windows PowerShell, set `$env:CGO_ENABLED = '0'` and run the same `go` commands without the `CGO_ENABLED=0` prefix. Format changed Go files with `gofmt`.

### Optional pre-commit hook (`gofmt`)

Cove includes an opt-in pre-commit hook at [scripts/hooks/pre-commit](scripts/hooks/pre-commit) that checks **only staged `.go` files** with `gofmt -l` (it does not run `go vet` or `go test`). It is never enabled automatically.

Enable it for your local clone (Windows PowerShell, Git Bash, macOS, or Linux):

```sh
git config core.hooksPath scripts/hooks
```

Disable it at any time:

```sh
git config --unset core.hooksPath
```

On Windows, Git runs the hook with the POSIX `sh` bundled in Git for Windows. If a commit is blocked, run `gofmt -w` on the reported files and re-stage them with `git add`.

### iOS

Open [CoveMobile.xcodeproj](mobile/ios/CoveMobile.xcodeproj) in Xcode on macOS. Select the **CoveMobile** scheme and an iOS 18 or newer simulator. Use **Product → Run** or **Product → Test**. A physical-device build requires a signing team.

### Android

Use JDK 21 and Android SDK Platform 36. Open [mobile/android](mobile/android) in Android Studio or run the Gradle wrapper from that directory:

```sh
./gradlew testDebugUnitTest assembleDebug
```

Use `gradlew.bat` on Windows. Run the debug app on an emulator or a device with Android 8.0 or later.

## Open a pull request

- Describe the user-visible change, link the relevant issue, and list the checks you ran. For visual changes, attach screenshots directly to the PR if helpful. Keep them out of the repository unless explicitly requested.
- Keep test fixtures synthetic. Remove credentials, private code, and identifying details from logs, screenshots, and sample repositories.
- Read [AGENTS.md](AGENTS.md) for package boundaries and test rules. Read [DESIGN.md](DESIGN.md) before changing the UI, and update the affected locale catalogs when UI strings change.
