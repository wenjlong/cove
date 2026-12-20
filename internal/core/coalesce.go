package core

import (
	"sync"
	"time"
)

const defaultDeltaCoalesceWindow = 80 * time.Millisecond

type pendingDelta struct {
	threadID  string
	messageID string
	delta     string
}

type deltaCoalescer struct {
	mu      sync.Mutex
	window  time.Duration
	pending map[string]*pendingDelta
	timer   *time.Timer
	flushFn func(threadID, messageID, delta string)
}

func newDeltaCoalescer(window time.Duration, flushFn func(threadID, messageID, delta string)) *deltaCoalescer {
	if window <= 0 {
		window = defaultDeltaCoalesceWindow
	}
	return &deltaCoalescer{
		window:  window,
		pending: map[string]*pendingDelta{},
		flushFn: flushFn,
	}
}

func (c *deltaCoalescer) add(threadID, messageID, delta string) {
	if c == nil || delta == "" {
		return
	}
	key := threadID + "\x00" + messageID
	c.mu.Lock()
	if item, ok := c.pending[key]; ok {
		item.delta += delta
	} else {
		c.pending[key] = &pendingDelta{
			threadID:  threadID,
			messageID: messageID,
			delta:     delta,
		}
	}
	if c.timer == nil {
		c.timer = time.AfterFunc(c.window, c.flushAll)
	}
	c.mu.Unlock()
}

func (c *deltaCoalescer) flushThread(threadID string) {
	if c == nil {
		return
	}
	var batch []*pendingDelta
	c.mu.Lock()
	for key, item := range c.pending {
		if threadID == "" || item.threadID == threadID {
			batch = append(batch, item)
			delete(c.pending, key)
		}
	}
	if len(c.pending) == 0 && c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	c.mu.Unlock()
	for _, item := range batch {
		if c.flushFn != nil {
			c.flushFn(item.threadID, item.messageID, item.delta)
		}
	}
}

func (c *deltaCoalescer) flushAll() {
	c.flushThread("")
}

func (c *deltaCoalescer) stop() {
	c.flushAll()
}
