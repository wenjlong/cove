# Coding Standards

Review-time standards for Cove. The `code-review` Standards axis reads this file alongside the hard rules in `AGENTS.md`.

## UI tests: wait on observable state

Desktop turns, remote sync, and hook delivery are asynchronous. A UI test that asserts on the result of a turn, an SSE event, or any other background work must wait for the observable state to settle before asserting.

- **Wait with `frameUntil`** (`internal/ui/app_test.go`) for mounted apps, or `waitUntil` when no tester is mounted. Poll the observable result itself: the scripted runner received its request (`len(runner.reqs) == 1`), the thread reached the expected status, or the expected message/tool text exists.
- **`RunHandle` is not a turn-completion signal.** Desktop turns are owned by the Engine, including detached background-client turns routed through the Engine journal adapter. `<-th.RunHandle.Done()` and `if th.RunHandle != nil { <-… }` wait on the wrong lifecycle or silently skip the wait. Prefer waiting on observable state.
- **A single `tester.Frame()` is not a wait.** Use it after the observable condition is already true, to render the settled state before asserting on UI structure.
- **Prefer the specific signal.** Waiting on `len(runner.reqs) == 1 && th.Status == StatusReady` makes a regression in turn dispatch fail for the right reason; a generic "eventually ready" check can pass for the wrong reason.
- **Never sleep** (`time.Sleep` or wall-clock retry loops).
