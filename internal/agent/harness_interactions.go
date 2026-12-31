package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"cove/internal/harness"
)

// interactionHub owns pending approvals/questions for one adapter. Pending
// interactions are addressable by InteractionRef alone and resolution is
// idempotent across in-turn and out-of-band requests.
type interactionHub struct {
	id        harness.ID
	approvals bool
	questions bool

	mu           sync.Mutex
	pending      map[harness.InteractionRef]*pendingInteraction
	observers    map[int]func(harness.InteractionRequest)
	nextObserver int
	nextFallback uint64
}

type pendingInteraction struct {
	request       harness.InteractionRequest
	runToken      string
	resolved      bool
	deliver       func(harness.InteractionResponse) bool
	notifyClosed  func(harness.InteractionRef)
	afterResolved func()
}

func newInteractionHub(id harness.ID, caps harness.Capabilities) *interactionHub {
	return &interactionHub{
		id:        id,
		approvals: caps.Interactions.Approvals,
		questions: caps.Interactions.Questions,
		pending:   make(map[harness.InteractionRef]*pendingInteraction),
		observers: make(map[int]func(harness.InteractionRequest)),
	}
}

func (h *interactionHub) setCapabilities(caps harness.Capabilities) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.approvals = caps.Interactions.Approvals
	h.questions = caps.Interactions.Questions
	h.mu.Unlock()
}

func (h *interactionHub) fallbackIDLocked() string {
	h.nextFallback++
	return fmt.Sprintf("interaction-%d", h.nextFallback)
}

func normalizeInteractionRequest(req harness.InteractionRequest) (harness.InteractionRequest, error) {
	if req.Ref.ID == "" {
		return req, harness.ErrInvalidInteraction
	}
	switch {
	case req.Kind == "" && req.Approval != nil:
		req.Kind = harness.InteractionApproval
	case req.Kind == "" && req.Question != nil:
		req.Kind = harness.InteractionQuestion
	}
	if req.Kind == harness.InteractionApproval && req.Approval == nil {
		return req, harness.ErrInvalidInteraction
	}
	if req.Kind == harness.InteractionQuestion && req.Question == nil {
		return req, harness.ErrInvalidInteraction
	}
	return req, nil
}

func (h *interactionHub) registerInTurn(runToken string, req harness.InteractionRequest, deliver func(harness.InteractionResponse) bool, notifyClosed func(harness.InteractionRef), afterResolved func()) error {
	if h == nil {
		return harness.ErrInvalidInteraction
	}
	var err error
	req, err = normalizeInteractionRequest(req)
	if err != nil {
		return err
	}
	if req.Ref.Harness == "" {
		req.Ref.Harness = h.id
	}
	h.mu.Lock()
	h.pending[req.Ref] = &pendingInteraction{
		request:       req,
		runToken:      runToken,
		deliver:       deliver,
		notifyClosed:  notifyClosed,
		afterResolved: afterResolved,
	}
	h.mu.Unlock()
	return nil
}

func (h *interactionHub) publishOutOfBand(req harness.InteractionRequest, deliver func(harness.InteractionResponse) bool) error {
	if h == nil {
		return harness.ErrInvalidInteraction
	}
	if req.Ref.Harness == "" {
		req.Ref.Harness = h.id
	}
	normalized, err := normalizeInteractionRequest(req)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.pending[normalized.Ref] = &pendingInteraction{
		request: normalized,
		deliver: deliver,
	}
	observers := make([]func(harness.InteractionRequest), 0, len(h.observers))
	for _, observer := range h.observers {
		observers = append(observers, observer)
	}
	h.mu.Unlock()
	for _, observer := range observers {
		observer(normalized)
	}
	return nil
}

func (h *interactionHub) subscribe(observer func(harness.InteractionRequest)) func() {
	if h == nil || observer == nil {
		return func() {}
	}
	h.mu.Lock()
	id := h.nextObserver
	h.nextObserver++
	h.observers[id] = observer
	h.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.observers, id)
			h.mu.Unlock()
		})
	}
}

func validApprovalDecision(decision harness.ApprovalDecision) bool {
	switch decision {
	case harness.ApprovalAllowOnce, harness.ApprovalAllowAlways, harness.ApprovalDeny:
		return true
	default:
		return false
	}
}

func containsApprovalDecision(options []harness.ApprovalDecision, decision harness.ApprovalDecision) bool {
	return slices.Contains(options, decision)
}

func (h *interactionHub) resolve(ctx context.Context, ref harness.InteractionRef, response harness.InteractionResponse) (harness.ResolutionStatus, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
	if h == nil {
		return "", harness.ErrInvalidInteraction
	}
	if ref.Harness != h.id || strings.TrimSpace(ref.ID) == "" {
		return "", harness.ErrInvalidInteraction
	}
	if (response.Approval == nil) == (response.Question == nil) {
		return "", harness.ErrInvalidInteraction
	}
	if response.Approval != nil && !validApprovalDecision(response.Approval.Decision) {
		return "", harness.ErrInvalidInteraction
	}
	if response.Question != nil && response.Question.Cancel && len(response.Question.Answers) > 0 {
		return "", harness.ErrInvalidInteraction
	}

	h.mu.Lock()
	approvals, questions := h.approvals, h.questions
	pending := h.pending[ref]
	h.mu.Unlock()
	if response.Approval != nil && !approvals {
		return "", harness.ErrUnsupported
	}
	if response.Question != nil && !questions {
		return "", harness.ErrUnsupported
	}
	if pending == nil {
		return harness.ResolutionNotFound, nil
	}

	h.mu.Lock()
	if pending.resolved {
		h.mu.Unlock()
		return harness.ResolutionAlreadyResolved, nil
	}
	if pending.request.Kind == harness.InteractionApproval && response.Approval == nil {
		h.mu.Unlock()
		return "", harness.ErrInvalidInteraction
	}
	if pending.request.Kind == harness.InteractionQuestion {
		if response.Question == nil {
			h.mu.Unlock()
			return "", harness.ErrInvalidInteraction
		}
		if response.Question.Cancel && (pending.request.Question == nil || !pending.request.Question.CanCancel) {
			h.mu.Unlock()
			return "", harness.ErrInvalidInteraction
		}
	}
	if pending.request.Kind == harness.InteractionApproval && pending.request.Approval != nil {
		if opts := pending.request.Approval.Options; len(opts) > 0 && !containsApprovalDecision(opts, response.Approval.Decision) {
			h.mu.Unlock()
			return "", harness.ErrInvalidInteraction
		}
	}
	pending.resolved = true
	deliver := pending.deliver
	notifyClosed := pending.notifyClosed
	afterResolved := pending.afterResolved
	h.mu.Unlock()

	// Emit InteractionClosed before delivering the decision/answer so a
	// provider that completes synchronously cannot close Done first.
	if notifyClosed != nil {
		notifyClosed(ref)
	}
	delivered := true
	if deliver != nil {
		delivered = deliver(response)
	}
	if !delivered {
		return harness.ResolutionNotFound, nil
	}
	if afterResolved != nil {
		afterResolved()
	}
	return harness.ResolutionAccepted, nil
}

// detachRun marks every unresolved in-turn interaction for runToken resolved
// and returns their refs so the run can emit InteractionClosed before Done.
func (h *interactionHub) detachRun(runToken string) []harness.InteractionRef {
	return h.detachRunKind(runToken, "")
}

func (h *interactionHub) detachRunKind(runToken string, kind harness.InteractionKind) []harness.InteractionRef {
	if h == nil || runToken == "" {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var refs []harness.InteractionRef
	for ref, pending := range h.pending {
		if pending.runToken != runToken || pending.resolved {
			continue
		}
		if kind != "" && pending.request.Kind != kind {
			continue
		}
		pending.resolved = true
		refs = append(refs, ref)
	}
	return refs
}
