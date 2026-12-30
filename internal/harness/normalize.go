package harness

import "context"

// OptionSelection carries opaque option IDs supplied by callers or restored
// from persisted state. Adapters that support legacy stored values implement
// OptionNormalizer to map aliases and old encodings to canonical catalog IDs.
type OptionSelection struct {
	Model          ModelID
	Effort         EffortID
	PermissionMode PermissionModeID
	// LegacyMode is Cove's older 0/1/2 permission-mode integer encoding,
	// consulted only when PermissionMode is empty.
	LegacyMode    *int
	ServiceTier   ServiceTierID
	ContextWindow ContextWindowID
}

// OptionNormalizer is an optional interface implemented by adapters that can
// normalize and validate legacy stored option IDs/aliases against their own
// catalog. Unknown IDs must return ErrInvalidOption; never fall back silently.
type OptionNormalizer interface {
	NormalizeOptions(ctx context.Context, scope CatalogScope, in OptionSelection) (OptionSelection, error)
}
