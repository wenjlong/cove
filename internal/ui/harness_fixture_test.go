package coveui

import (
	"cove/internal/harness"
	"cove/internal/harnessfixture"
)

func init() {
	headlessHarnessRegistry = func() harness.Registry {
		return harnessfixture.NewRegistry()
	}
}
