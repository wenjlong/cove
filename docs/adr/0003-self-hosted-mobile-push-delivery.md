---
status: accepted
---

# Keep Mobile Push Delivery Self-Hosted Without a Centralized Relay

Cove's remote Workspace Host and Bot Host run as self-hosted `cove-serve` processes, so requiring a central Cove-operated push server would introduce operational lock-in, credential custody, and privacy exposure for user activity alerts. We decided to keep mobile background notifications free of mandatory centralized push infrastructure: on iOS, complete direct APNs registration and live push-to-update Live Activities (falling back gracefully to local notifications when the host has no APNs `.p8` key configured); on Android, add an optional `ForegroundService` (active when the user enables background keep-alive or a turn is running) to maintain the SSE connection and progress notifications without requiring Google FCM.

## Considered Options

- **Centralized push relay (APNs + FCM proxy hosted by Cove)**: Rejected because it breaks Cove's self-hosted zero-third-party model and requires routing alert metadata and device tokens through a central service.
- **FCM-only background delivery on Android**: Rejected because self-hosted `cove-serve` users cannot be expected to provision a Firebase project, and de-Googled Android builds would lose notifications.

## Consequences

- Hosts without an APNs `.p8` key still deliver alerts while the iOS app is active or in its background grace window, and `internal/remote/apns.go` must localize alert text, replace hardcoded Live Activity metrics with real state, and prune tokens on APNs `410 Unregistered`.
- Android users who want alerts after leaving the app opt into a visible ongoing foreground notification rather than silent wakeups.
