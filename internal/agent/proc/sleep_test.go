package proc

import (
	"context"
	"testing"
	"testing/synctest"
)

func TestPreventSleepDuringRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var holds []context.Context
		guard := SleepGuard{
			Inhibit: func(ctx context.Context) error {
				holds = append(holds, ctx)
				<-ctx.Done()
				return nil
			},
		}
		check := func(count int, active bool) {
			t.Helper()
			synctest.Wait()
			if len(holds) != count || (count > 0 && holds[count-1].Err() == nil) != active {
				t.Fatalf("expected %d sleep requests, active=%v, got %v", count, active, holds)
			}
		}
		first, second := make(chan struct{}), make(chan struct{})
		guard.Track(first)
		check(0, false)
		guard.SetEnabled(true)
		check(1, true)
		guard.Track(second)
		guard.SetEnabled(true)
		close(first)
		check(1, true)
		guard.SetEnabled(false)
		check(1, false)
		guard.SetEnabled(true)
		check(2, true)
		close(second)
		check(2, false)
		third := make(chan struct{})
		guard.Track(third)
		check(3, true)
		guard.SetEnabled(false)
		check(3, false)
		close(third)
	})
}
