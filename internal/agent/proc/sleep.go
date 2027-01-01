package proc

import (
	"context"
	"log"
	"sync"
)

// SleepGuard prevents system sleep while enabled and at least one tracked turn
// is active. Track turns, not CLI processes: pooled agents stay alive while idle.
type SleepGuard struct {
	mu      sync.Mutex
	enabled bool
	active  int
	cancel  context.CancelFunc
	Inhibit func(context.Context) error
}

// SetEnabled enables or disables sleep prevention for current and future turns.
func (g *SleepGuard) SetEnabled(enabled bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.enabled = enabled
	g.update()
}

// Track keeps sleep prevention active until done is closed.
func (g *SleepGuard) Track(done <-chan struct{}) {
	g.mu.Lock()
	g.active++
	g.update()
	g.mu.Unlock()
	go func() {
		<-done
		g.mu.Lock()
		defer g.mu.Unlock()
		g.active--
		g.update()
	}()
}

func (g *SleepGuard) update() {
	if !g.enabled || g.active == 0 {
		if g.cancel != nil {
			g.cancel()
			g.cancel = nil
		}
		return
	}
	if g.cancel == nil {
		ctx, cancel := context.WithCancel(context.Background())
		g.cancel = cancel
		go func() {
			if err := g.Inhibit(ctx); err != nil && ctx.Err() == nil {
				log.Printf("prevent sleep: %v", err)
			}
		}()
	}
}
