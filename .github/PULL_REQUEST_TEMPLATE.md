## Summary

<!-- Describe what changed and why. Link any related issue. -->

## Verification

<!-- Evidence before confidence: paste actual commands, exit status, and key observed output (not just "tests pass"). Attach any review screenshots directly to this PR and keep them out of the repository. See docs/agents/verification.md. -->

- **Commands & observed evidence:**
  - `CGO_ENABLED=0 go test -count=1 ./...` ->
  - `CGO_ENABLED=0 go run ./cmd/cove-smoke --flow all --format markdown` -> (or N/A with reason)
- **Not exercised / manual follow-up:**
  - <!-- e.g. physical iOS APNs sandbox, real PTY resize, or "none" -->

### Non-Author Verification Checklist

- [ ] Concrete commands and observed output are pasted above (not just "tests pass").
- [ ] Tier 2 smoke lever (`cmd/cove-smoke`) was run if touching `cmd/cove-serve`, `internal/core`, `internal/remote`, `internal/bots`, `internal/agent`, or `internal/harness`.
- [ ] Tier 3 checks (UI PNG snapshots, PTY, mobile, QR/APNs) were run or explicitly listed under "Not exercised".
- [ ] Complex/high-risk changes received an independent-context review (e.g. Review Subagent) verifying Standards, Spec, and evidence.
