package agent

import "cove/internal/harness"

// SessionTurn is the neutral exported transcript turn shape. Legacy session
// readers populate Reasoning; host migration treats it as neutral data.
type SessionTurn = harness.SessionTurn
