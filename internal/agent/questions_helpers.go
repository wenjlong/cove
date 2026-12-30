package agent

import (
	"context"
	"strings"
	"sync/atomic"
)

type questionRequest struct {
	ctx     context.Context
	cancel  context.CancelFunc
	closed  atomic.Bool
	prepare func([]QuestionAnswer) (any, bool)
	out     chan any
}

func newQuestionRequest(ctx context.Context, prepare func([]QuestionAnswer) (any, bool), send func(any)) *questionRequest {
	ctx, cancel := context.WithCancel(ctx)
	q := &questionRequest{ctx: ctx, cancel: cancel, prepare: prepare, out: make(chan any, 1)}
	go func() {
		defer cancel()
		select {
		case response := <-q.out:
			send(response)
		case <-ctx.Done():
		}
	}()
	return q
}

func (q *questionRequest) Pending() bool {
	return q != nil && !q.closed.Load() && q.ctx.Err() == nil
}

func (q *questionRequest) Reply(answers []QuestionAnswer) bool {
	if !q.Pending() {
		return false
	}
	response, ok := q.prepare(answers)
	return ok && q.offer(response)
}

func (q *questionRequest) offer(response any) bool {
	if !q.Pending() || !q.closed.CompareAndSwap(false, true) {
		return false
	}
	q.out <- response
	return true
}

func buildQuestionOption(num int, raw string) QuestionOption {
	label, rec := stripRecommendedTag(raw)
	return QuestionOption{
		Number:      num,
		Label:       label,
		Recommended: rec,
	}
}

func stripRecommendedTag(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	prefixes := []string{
		"(Recommended)", "（Recommended）", "[Recommended]",
		"(recommended)", "（recommended）",
		"(推荐)", "【推荐】", "[推荐]",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			rest := strings.TrimSpace(strings.TrimPrefix(s, p))
			rest = strings.TrimLeft(rest, ":-–— ")
			return strings.TrimSpace(rest), true
		}
	}
	for _, p := range prefixes {
		if strings.HasSuffix(s, p) {
			rest := strings.TrimSpace(strings.TrimSuffix(s, p))
			rest = strings.TrimRight(rest, " -–—")
			return strings.TrimSpace(rest), true
		}
	}
	return s, false
}
