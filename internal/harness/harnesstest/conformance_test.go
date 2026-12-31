package harnesstest_test

import (
	"testing"

	"cove/internal/harness/harnesstest"
)

func TestFakePassesConformance(t *testing.T) {
	fixture := harnesstest.NewFixture(t)
	harnesstest.RunConformance(t, fixture)
}

func TestFakePassesConformanceWithoutOptionalCapabilities(t *testing.T) {
	fixture := harnesstest.NewFixture(t)
	fixture.Adapter.(*harnesstest.Fake).Caps = harnessZeroCaps()
	harnesstest.RunConformance(t, fixture)
}
