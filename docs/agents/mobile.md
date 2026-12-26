# Mobile CI & Platform Reference

Read this doc when modifying `mobile/android/` or `mobile/ios/`. Source of truth for CI commands is [`.github/workflows/ci.yml`](../../.github/workflows/ci.yml); release tracks live in [release.md](release.md).

## CI Commands

Mobile jobs run in `.github/workflows/ci.yml` only when matching paths change (`mobile/android/*`, `scripts/package-android.sh`, `mobile/ios/*`, `scripts/package-ios.sh`, or `.github/workflows/ci.yml`).

### Android (`ubuntu-latest`, JDK 21 temurin, `compileSdk = 36`, `targetSdk = 35`, `minSdk = 26`)

Run from `mobile/android` (use `gradlew.bat` on Windows):

```sh
./gradlew testDebugUnitTest lintDebug --no-configuration-cache
```

### iOS (`xcode-27`, Swift 6.0, `IPHONEOS_DEPLOYMENT_TARGET = 18.0`)

Run from `mobile/ios` with an available iPhone simulator UDID (`SIM_ID`):

```sh
xcodebuild test \
  -project CoveMobile.xcodeproj \
  -scheme CoveMobile \
  -destination "id=${SIM_ID}" \
  -only-testing:CoveMobileTests \
  CODE_SIGNING_ALLOWED=NO
```

### 8-Locale Catalog Parity (Automated Go Test)

Mobile JSON catalogs live at `mobile/android/app/src/main/assets/locales/` and `mobile/ios/CoveMobile/Resources/Locales/` (`cove-locale-<tag>.json` for all 8 locales). Do not rely on manual validation scripts; run [`internal/i18n/mobile_parity_test.go`](../../internal/i18n/mobile_parity_test.go) (`TestMobileCatalogKeyAndPlaceholderParity`):

```sh
CGO_ENABLED=0 go test -count=1 ./internal/i18n
```

On Windows PowerShell 5.1, set `$env:CGO_ENABLED = '0'` and omit the prefix (see [CONTRIBUTING.md](../../CONTRIBUTING.md#desktop-and-headless-host)). The test verifies exact locale file sets, key parity against `en`, non-blank values, and matching placeholder sets.

## Known CI Pitfalls

### Android (Kotlin / Jetpack Compose)

- **Explicit imports for extensions and helpers.** Importing `CoveStore` / `CoveUiState` does not pull in extension symbols from `dev.cove.mobile.store` or top-level data helpers. Import each symbol explicitly (e.g., `dev.cove.mobile.data.CoveSSEFrame`, `dev.cove.mobile.store.openTerminals`, `dev.cove.mobile.store.closeThreadFileEditor`, `dev.cove.mobile.data.downloadBotAttachment`, `kotlinx.serialization.json.JsonObject`). See commits `1656b65`, `a1255c0`, `60b1861`.
- **Explicit type arguments on `mutableStateOf<T>`.** Under Kotlin K2 / Compose inference, nullable source expressions combined with `emptyList()` or `.orEmpty()` can fail type inference. Annotate explicitly, e.g. `mutableStateOf<List<Pair<String, String>>>(existing?.settings?.entries?.map { it.key to it.value }.orEmpty())` (commit `efb19cb`).
- **Android Lint `MissingPermission`.** Wrapping `NotificationManagerCompat.from(context).notify(...)` in `runCatching { ... }` fails `lintDebug` even after a `hasPermission()` guard. Use an explicit `try { ... } catch (_: SecurityException) { ... }` block (commit `55f4f97`).
- **Interface delegation (`by backend`) trap in test fakes.** On `object : CoveBackendClient by backend`, default methods like `sendBot*MessageWithAttachments` forward straight to `backend` instead of dispatching to the anonymous object's override of `sendBot*Message`. Override the `*WithAttachments` methods directly on the delegating fake (commit `fd8d5f5`).
- **Synthetic fixture consistency.** Keep expected formatted values (such as `formattedSize()`) aligned with the byte sizes in test JSON fixtures (commit `fd8d5f5`).

### iOS (Swift 6 / Xcode)

- **Swift 6 strict concurrency / `Sendable`.** Never capture non-`Sendable` `Activity<CoveLiveActivityAttributes>` instances across escaping `Task` boundaries. Capture `let requestedID = requested.id` (a `Sendable` `String`), use `Task.detached`, and re-resolve via `Activity<CoveLiveActivityAttributes>.activities.first(where: { $0.id == requestedID })`. Perform async `ActivityKit` mutations inside a nonisolated `Sendable` driver rather than crossing `MainActor` (commit `1656b65`).
- **`Hashable` propagation.** Stored properties of `Hashable` structs (such as `SavedHost.credentials: PairedHostCredentials`) must themselves conform to `Hashable`, not just `Equatable` (commit `80db733`).
- **Xcode project & `.strings` files.** Keep `SWIFT_VERSION = 6.0` and `IPHONEOS_DEPLOYMENT_TARGET = 18.0` aligned when editing `mobile/ios/CoveMobile.xcodeproj/project.pbxproj`. Localized `InfoPlist.strings` (`CoveMobile/*.lproj/`) and `Localizable.strings` (`CoveLiveActivity/*.lproj/`) cover all 8 locales and must remain valid property-list strings syntax (`"key" = "value";` with escaped quotes and trailing semicolons).
