package harness

import (
	"errors"
	"fmt"
	"strings"
)

// ResolveAdapter resolves raw against registry with trimmed, case-insensitive
// fallback and a canonical ErrUnknownHarness error. Hosts share this helper so
// core and UI resolve Harness IDs and aliases identically.
func ResolveAdapter(registry Registry, raw string) (Adapter, error) {
	if registry == nil {
		return nil, fmt.Errorf("%w: %q", ErrUnknownHarness, raw)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: %q", ErrUnknownHarness, raw)
	}
	adapter, err := registry.Resolve(trimmed)
	if err != nil && strings.ToLower(trimmed) != trimmed {
		if lower, lowerErr := registry.Resolve(strings.ToLower(trimmed)); lowerErr == nil {
			adapter, err = lower, nil
		}
	}
	if err != nil {
		if errors.Is(err, ErrUnknownHarness) {
			return nil, fmt.Errorf("%w: %q", ErrUnknownHarness, trimmed)
		}
		return nil, err
	}
	if adapter == nil {
		return nil, fmt.Errorf("%w: %q", ErrUnknownHarness, trimmed)
	}
	return adapter, nil
}
