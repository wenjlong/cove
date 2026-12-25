package coveui

import (
	"context"
	"reflect"
	"slices"
	"sync"
	"time"

	"cove/internal/core"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// RepoSidecar stores ephemeral desktop state attached to one repository ID.
// It is never persisted, synced, or treated as domain truth.
type RepoSidecar struct {
	ScanSeq            uint64
	Collapsed          bool
	WorktreeNames      map[string]string
	CollapsedWorktrees map[string]bool
	Selected           bool
}

// ThreadSidecar stores ephemeral desktop state attached to one canonical
// thread ID. Canonical fields (title, status, queue, goal, metadata) live only
// in the Workspace Engine read value, never here.
type ThreadSidecar struct {
	// ManualUnread records that the user explicitly marked this thread unread so
	// foreground auto-clear leaves it alone. The visible unread badge itself
	// still derives exclusively from the canonical workspace read.
	ManualUnread bool

	// ComposerDraft is the thread's unsent composer text. It survives canonical
	// stream updates and tab remounts without becoming persisted domain state.
	ComposerDraft string

	// RunningMessageID points at the currently streaming message in this
	// thread's transcript when one exists. It is an ephemeral runtime pointer.
	RunningMessageID string

	// ChatScroll and TrayScroll keep per-thread scroll positions stable across
	// canonical invalidations and tab moves.
	ChatScroll *ui.ScrollState
	TrayScroll *ui.ScrollState

	// Terminal sessions, logs, and TUI capture/cancellation state. These are
	// ephemeral OS/UI resources owned by the thread Sidecar and closed when the
	// canonical thread ID vanishes.
	TerminalLogs   []string
	Term           *terminal.Terminal
	TermErr        string
	termOpening    bool
	AgentTerm      *terminal.Terminal
	AgentTermErr   string
	AgentTermCmd   string
	agentTermToken string
	cancelTUIStart context.CancelFunc
	tuiUsed        bool
	tuiStartedAt   time.Time
	tuiSyncSeq     uint64
	cancelTUISync  context.CancelFunc
	sessionRelease <-chan struct{}

	// Diff editor buffers, diff list scroll, and per-thread preview buffer.
	// Canonical diff metadata is pulled from the Workspace Engine; the rich
	// editor state stays session-memory only in this Sidecar.
	Files       []*DiffFile
	diffScroll  *ui.ScrollState
	PreviewFile *DiffFile
	// MDPreviewMode overrides per relative path (true = rendered markdown).
	MDPreviewMode map[string]bool

	// Mirror fields track the last converged values so direct view and Sidecar
	// mutations converge in both directions without clobbering each other.
	mirrorTerminalLogs   []string
	mirrorTerm           *terminal.Terminal
	mirrorTermErr        string
	mirrorTermOpening    bool
	mirrorAgentTerm      *terminal.Terminal
	mirrorAgentTermErr   string
	mirrorAgentTermCmd   string
	mirrorAgentTermToken string
	mirrorCancelTUIStart uintptr
	mirrorTUIUsed        bool
	mirrorTUIStartedAt   time.Time
	mirrorTUISyncSeq     uint64
	mirrorCancelTUISync  uintptr
	mirrorSessionRelease <-chan struct{}
	mirrorFiles          []*DiffFile
	mirrorDiffScroll     *ui.ScrollState
	mirrorPreviewFile    *DiffFile

	// view is the ephemeral UI runtime projection (messages rendering caches,
	// terminals, diff editors, signals) for this thread ID. Canonical fields on
	// it are refreshed from per-ID workspace reads whenever revision changes,
	// and it is never the source of truth for canonical message content.
	view     *Thread
	revision uint64
}

// navigationSidecar owns ephemeral desktop navigation state: the open panes,
// tabs, focus, active thread selection, and navigation history. It is never
// persisted by the Sidecar store (Engine presentation keeps its own saved layout
// conversion) and is pruned whenever its referenced thread IDs vanish.
type navigationSidecar struct {
	ActiveThreadID    string
	NavHistory        []string
	NavIdx            int
	navigatingHistory bool
	Panes             []*ChatPane
	FocusedPane       int
	chatLayout        *paneLayout
}

func newNavigationSidecar() *navigationSidecar {
	return &navigationSidecar{}
}

// MessageSidecar stores ephemeral desktop state attached to one message ID.
// It owns composer/message drafts, expand-collapse flags, tool disclosure
// state, and markdown caches for that message. Canonical transcript fields are
// always read from the Workspace Engine by message ID.
type MessageSidecar struct {
	ComposerDraft string

	// loaded/revision record the last canonical message revision reflected by
	// the transient view; unchanged revisions skip re-pulling the message.
	loaded   bool
	revision uint64

	// Expand/collapse flags.
	WorkOpen            bool
	WorkLiveCollapsed   bool
	PlanOpen            bool
	PlanSeen            bool
	ReasoningOpen       bool
	ReasoningID         string
	ToolsOpen           bool
	InlineDiffCollapsed bool

	// Per-tool disclosure flags keyed by tool item ID.
	ToolOpen      map[string]bool
	GroupOpen     map[string]bool
	HookGroupOpen map[string]bool

	// Last view values observed for bidirectional reconciliation, so external
	// Sidecar updates and direct view interactions both converge without
	// clobbering each other.
	mirrorInit                bool
	mirrorWorkOpen            bool
	mirrorWorkLiveCollapsed   bool
	mirrorPlanOpen            bool
	mirrorPlanSeen            bool
	mirrorReasoningOpen       bool
	mirrorToolsOpen           bool
	mirrorInlineDiffCollapsed bool
	mirrorToolOpen            map[string]bool
	mirrorGroupOpen           map[string]bool
	mirrorHookGroupOpen       map[string]bool

	// Markdown rendering cache for this message.
	mdDisplayIn        string
	mdDisplayWorktree  string
	mdDisplayStreaming bool
	mdDisplayOut       string

	// InlineDiff owns the message's rich changed-files card (editor buffers and
	// turn snapshots). Canonical ChangedFiles metadata is refreshed from the
	// Workspace Engine while rich buffers survive updates.
	InlineDiff       *InlineDiffBlock
	mirrorInlineDiff *InlineDiffBlock

	// Rich tool-row rendering cache keyed by tool item ID.
	toolDisplays map[string]cachedToolDisplay
}

type cachedToolDisplay struct {
	key     toolDisplayCacheKey
	display resolvedToolDisplay
}

func (s *MessageSidecar) toolDisplay(id string) (cachedToolDisplay, bool) {
	if s == nil || id == "" || s.toolDisplays == nil {
		return cachedToolDisplay{}, false
	}
	entry, ok := s.toolDisplays[id]
	return entry, ok
}

func (s *MessageSidecar) setToolDisplay(id string, key toolDisplayCacheKey, display resolvedToolDisplay) {
	if s == nil || id == "" {
		return
	}
	if s.toolDisplays == nil {
		s.toolDisplays = make(map[string]cachedToolDisplay)
	}
	s.toolDisplays[id] = cachedToolDisplay{key: key, display: display}
}

func reconcileBool(sidecar, view, mirror *bool) {
	v, s, m := *view, *sidecar, *mirror
	viewChanged := v != m
	sideChanged := s != m
	switch {
	case viewChanged:
		*sidecar = v
		*mirror = v
		*view = v
	case sideChanged:
		*view = s
		*mirror = s
	default:
		*view = s
	}
}

func reconcileBoolMap(sidecar, mirror map[string]bool, viewValue func(key string) (bool, bool), setView func(key string, present, value bool), keys map[string]bool) {
	for key := range keys {
		viewV, viewPresent := viewValue(key)
		if !viewPresent {
			viewV = false
		}
		sideV, sidePresent := sidecar[key]
		if !sidePresent {
			sideV = false
		}
		mirrorV, mirrorPresent := mirror[key]
		if !mirrorPresent {
			mirrorV = false
		}
		viewChanged := viewPresent != mirrorPresent || viewV != mirrorV
		sideChanged := sidePresent != mirrorPresent || sideV != mirrorV
		switch {
		case viewChanged:
			if viewPresent {
				sidecar[key] = viewV
				mirror[key] = viewV
			} else {
				delete(sidecar, key)
				delete(mirror, key)
			}
		case sideChanged:
			if sidePresent {
				mirror[key] = sideV
			} else {
				delete(mirror, key)
			}
			setView(key, sidePresent && sideV, sideV)
		default:
		}
	}
}

func (s *MessageSidecar) ensureMaps() {
	if s.ToolOpen == nil {
		s.ToolOpen = make(map[string]bool)
	}
	if s.GroupOpen == nil {
		s.GroupOpen = make(map[string]bool)
	}
	if s.HookGroupOpen == nil {
		s.HookGroupOpen = make(map[string]bool)
	}
	if s.mirrorToolOpen == nil {
		s.mirrorToolOpen = make(map[string]bool)
	}
	if s.mirrorGroupOpen == nil {
		s.mirrorGroupOpen = make(map[string]bool)
	}
	if s.mirrorHookGroupOpen == nil {
		s.mirrorHookGroupOpen = make(map[string]bool)
	}
}

// syncFromView reconciles ephemeral Sidecar state with the attached transient
// Message view before canonical fields are refreshed.
func (s *MessageSidecar) syncFromView(m *Message) {
	if s == nil || m == nil {
		return
	}
	s.ensureMaps()
	workOpen := m.WorkOpen
	workLive := m.WorkLiveCollapsed
	planOpen := m.PlanOpen
	planSeen := m.planSeen
	reasoningOpen := m.Reasoning != nil && m.Reasoning.Open
	toolsOpen := m.Tools != nil && m.Tools.Open
	inlineCollapsed := m.InlineDiff != nil && m.InlineDiff.Collapsed

	reconcileBool(&s.WorkOpen, &workOpen, &s.mirrorWorkOpen)
	reconcileBool(&s.WorkLiveCollapsed, &workLive, &s.mirrorWorkLiveCollapsed)
	reconcileBool(&s.PlanOpen, &planOpen, &s.mirrorPlanOpen)
	reconcileBool(&s.PlanSeen, &planSeen, &s.mirrorPlanSeen)
	reconcileBool(&s.ReasoningOpen, &reasoningOpen, &s.mirrorReasoningOpen)
	reconcileBool(&s.ToolsOpen, &toolsOpen, &s.mirrorToolsOpen)
	reconcileBool(&s.InlineDiffCollapsed, &inlineCollapsed, &s.mirrorInlineDiffCollapsed)

	viewInlineChanged := m.InlineDiff != s.mirrorInlineDiff
	sideInlineChanged := s.InlineDiff != s.mirrorInlineDiff
	switch {
	case viewInlineChanged:
		s.InlineDiff = m.InlineDiff
		s.mirrorInlineDiff = m.InlineDiff
	case sideInlineChanged:
		m.InlineDiff = s.InlineDiff
		s.mirrorInlineDiff = s.InlineDiff
	default:
		if s.InlineDiff != nil {
			m.InlineDiff = s.InlineDiff
		}
	}

	m.WorkOpen = workOpen
	m.WorkLiveCollapsed = workLive
	m.PlanOpen = planOpen
	m.planSeen = planSeen
	if m.Reasoning != nil {
		m.Reasoning.Open = reasoningOpen
	}
	if m.Tools != nil {
		m.Tools.Open = toolsOpen
	}
	if m.InlineDiff != nil {
		m.InlineDiff.Collapsed = inlineCollapsed
	}
	if m.Reasoning != nil && m.Reasoning.ID != "" && s.ReasoningID == "" {
		s.ReasoningID = m.Reasoning.ID
	}

	itemsByID := make(map[string]*ToolCallItem)
	keys := make(map[string]bool)
	if m.Tools != nil {
		for _, it := range m.Tools.Items {
			if it == nil || it.ID == "" {
				continue
			}
			itemsByID[it.ID] = it
			keys[it.ID] = true
		}
	}
	for key := range s.ToolOpen {
		keys[key] = true
	}
	for key := range s.mirrorToolOpen {
		keys[key] = true
	}
	for key := range s.GroupOpen {
		keys[key] = true
	}
	for key := range s.mirrorGroupOpen {
		keys[key] = true
	}
	for key := range s.HookGroupOpen {
		keys[key] = true
	}
	for key := range s.mirrorHookGroupOpen {
		keys[key] = true
	}
	reconcileBoolMap(s.ToolOpen, s.mirrorToolOpen, func(key string) (bool, bool) {
		if it := itemsByID[key]; it != nil {
			return it.Open, true
		}
		return false, false
	}, func(key string, present, value bool) {
		if it := itemsByID[key]; it != nil {
			it.Open = present && value
		}
	}, keys)
	reconcileBoolMap(s.GroupOpen, s.mirrorGroupOpen, func(key string) (bool, bool) {
		if it := itemsByID[key]; it != nil && it.groupOpen != nil {
			return *it.groupOpen, true
		}
		return false, false
	}, func(key string, present, value bool) {
		if it := itemsByID[key]; it != nil {
			if present {
				v := value
				it.groupOpen = &v
			} else {
				it.groupOpen = nil
			}
		}
	}, keys)
	reconcileBoolMap(s.HookGroupOpen, s.mirrorHookGroupOpen, func(key string) (bool, bool) {
		if it := itemsByID[key]; it != nil {
			return it.hookGroupOpen, true
		}
		return false, false
	}, func(key string, present, value bool) {
		if it := itemsByID[key]; it != nil {
			it.hookGroupOpen = present && value
		}
	}, keys)

	// Carry an in-progress legacy markdown cache into the Sidecar once.
	if s.mdDisplayIn == "" && m.mdDisplayIn != "" {
		s.mdDisplayIn = m.mdDisplayIn
		s.mdDisplayWorktree = m.mdDisplayWorktree
		s.mdDisplayStreaming = m.mdDisplayStreaming
		s.mdDisplayOut = m.mdDisplayOut
	}
	s.mirrorInit = true
}

// applyToView overlays Sidecar-owned ephemeral state onto a freshly composed
// transient Message view.
func (s *MessageSidecar) applyToView(m *Message) {
	if s == nil || m == nil {
		return
	}
	s.ensureMaps()
	m.WorkOpen = s.WorkOpen
	m.WorkLiveCollapsed = s.WorkLiveCollapsed
	m.PlanOpen = s.PlanOpen
	m.planSeen = s.PlanSeen
	if m.Reasoning != nil {
		m.Reasoning.Open = s.ReasoningOpen
		if s.ReasoningID != "" && m.Reasoning.ID == "" {
			m.Reasoning.ID = s.ReasoningID
		}
	}
	if m.Tools != nil {
		m.Tools.Open = s.ToolsOpen
		for _, it := range m.Tools.Items {
			if it == nil || it.ID == "" {
				continue
			}
			it.Open = s.ToolOpen[it.ID]
			it.hookGroupOpen = s.HookGroupOpen[it.ID]
			if value, ok := s.GroupOpen[it.ID]; ok {
				v := value
				it.groupOpen = &v
			}
		}
	}
	if m.InlineDiff != nil {
		m.InlineDiff.Collapsed = s.InlineDiffCollapsed
	}
	if s.InlineDiff != nil {
		m.InlineDiff = s.InlineDiff
		if m.InlineDiff != nil {
			m.InlineDiff.Collapsed = s.InlineDiffCollapsed
		}
	}
}

func reconcileString(sidecar, view, mirror *string) {
	v, s, m := *view, *sidecar, *mirror
	viewChanged := v != m
	sideChanged := s != m
	switch {
	case viewChanged:
		*sidecar, *mirror, *view = v, v, v
	case sideChanged:
		*view, *mirror = s, s
	default:
		*view = s
	}
}

func reconcileUint64(sidecar, view, mirror *uint64) {
	v, s, m := *view, *sidecar, *mirror
	viewChanged := v != m
	sideChanged := s != m
	switch {
	case viewChanged:
		*sidecar, *mirror, *view = v, v, v
	case sideChanged:
		*view, *mirror = s, s
	default:
		*view = s
	}
}

func reconcileTime(sidecar, view, mirror *time.Time) {
	v, s, m := *view, *sidecar, *mirror
	viewChanged := !v.Equal(m)
	sideChanged := !s.Equal(m)
	switch {
	case viewChanged:
		*sidecar, *mirror, *view = v, v, v
	case sideChanged:
		*view, *mirror = s, s
	default:
		*view = s
	}
}

func reconcilePointer[T any](sidecar, view, mirror **T) {
	v, s, m := *view, *sidecar, *mirror
	viewChanged := v != m
	sideChanged := s != m
	switch {
	case viewChanged:
		*sidecar, *mirror = v, v
	case sideChanged:
		*view, *mirror = s, s
	default:
		*view = s
	}
}

func cancelFuncRef(fn context.CancelFunc) uintptr {
	if fn == nil {
		return 0
	}
	return reflect.ValueOf(fn).Pointer()
}

func reconcileCancelFunc(sidecar, view *context.CancelFunc, mirror *uintptr) {
	s, v, m := *sidecar, *view, *mirror
	vr, sr := cancelFuncRef(v), cancelFuncRef(s)
	viewChanged := vr != m
	sideChanged := sr != m
	switch {
	case viewChanged:
		*sidecar, *mirror = v, vr
	case sideChanged:
		*view, *mirror = s, sr
	default:
		*view = s
	}
}

func reconcileChannel(sidecar, view, mirror *<-chan struct{}) {
	v, s, m := *view, *sidecar, *mirror
	viewChanged := v != m
	sideChanged := s != m
	switch {
	case viewChanged:
		*sidecar, *mirror = v, v
	case sideChanged:
		*view, *mirror = s, s
	default:
		*view = s
	}
}

func reconcileStringSlice(sidecar, view, mirror *[]string) {
	viewChanged := !slices.Equal(*view, *mirror)
	sideChanged := !slices.Equal(*sidecar, *mirror)
	switch {
	case viewChanged:
		*sidecar = slices.Clone(*view)
		*mirror = slices.Clone(*view)
	case sideChanged:
		*view = slices.Clone(*sidecar)
		*mirror = slices.Clone(*sidecar)
	}
}

func reconcileFilesSlice(sidecar, view, mirror *[]*DiffFile) {
	viewChanged := !slices.Equal(*view, *mirror)
	sideChanged := !slices.Equal(*sidecar, *mirror)
	switch {
	case viewChanged:
		*sidecar = slices.Clone(*view)
		*mirror = slices.Clone(*view)
	case sideChanged:
		*view = slices.Clone(*sidecar)
		*mirror = slices.Clone(*sidecar)
	}
}

// syncFromView reconciles Sidecar-owned terminal, TUI, and diff state with
// the transient thread view in both directions. Direct view interactions and
// external Sidecar mutations both converge without resetting the user's view.
func (s *ThreadSidecar) syncFromView(t *Thread) {
	if s == nil || t == nil {
		return
	}
	s.view = t
	t.sidecar = s
	reconcileStringSlice(&s.TerminalLogs, &t.TerminalLogs, &s.mirrorTerminalLogs)
	reconcilePointer(&s.Term, &t.Term, &s.mirrorTerm)
	reconcileString(&s.TermErr, &t.TermErr, &s.mirrorTermErr)
	reconcileBool(&s.termOpening, &t.termOpening, &s.mirrorTermOpening)
	reconcilePointer(&s.AgentTerm, &t.AgentTerm, &s.mirrorAgentTerm)
	reconcileString(&s.AgentTermErr, &t.AgentTermErr, &s.mirrorAgentTermErr)
	reconcileString(&s.AgentTermCmd, &t.AgentTermCmd, &s.mirrorAgentTermCmd)
	reconcileString(&s.agentTermToken, &t.agentTermToken, &s.mirrorAgentTermToken)
	reconcileCancelFunc(&s.cancelTUIStart, &t.cancelTUIStart, &s.mirrorCancelTUIStart)
	reconcileBool(&s.tuiUsed, &t.tuiUsed, &s.mirrorTUIUsed)
	reconcileTime(&s.tuiStartedAt, &t.tuiStartedAt, &s.mirrorTUIStartedAt)
	reconcileUint64(&s.tuiSyncSeq, &t.tuiSyncSeq, &s.mirrorTUISyncSeq)
	reconcileCancelFunc(&s.cancelTUISync, &t.cancelTUISync, &s.mirrorCancelTUISync)
	reconcileChannel(&s.sessionRelease, &t.sessionRelease, &s.mirrorSessionRelease)
	reconcileFilesSlice(&s.Files, &t.Files, &s.mirrorFiles)
	reconcilePointer(&s.diffScroll, &t.diffScroll, &s.mirrorDiffScroll)
}

// applyToView projects all Sidecar-owned ephemeral state onto a transient view.
func (s *ThreadSidecar) applyToView(t *Thread) {
	if s == nil || t == nil {
		return
	}
	s.view = t
	t.sidecar = s
	t.TerminalLogs = s.TerminalLogs
	t.Term = s.Term
	t.TermErr = s.TermErr
	t.termOpening = s.termOpening
	t.AgentTerm = s.AgentTerm
	t.AgentTermErr = s.AgentTermErr
	t.AgentTermCmd = s.AgentTermCmd
	t.agentTermToken = s.agentTermToken
	t.cancelTUIStart = s.cancelTUIStart
	t.tuiUsed = s.tuiUsed
	t.tuiStartedAt = s.tuiStartedAt
	t.tuiSyncSeq = s.tuiSyncSeq
	t.cancelTUISync = s.cancelTUISync
	t.sessionRelease = s.sessionRelease
	t.Files = s.Files
	t.diffScroll = s.diffScroll
}

// closeResources cancels TUI launches/syncs and closes live PTY sessions before
// a vanished thread Sidecar is pruned.
func (s *ThreadSidecar) closeResources() {
	if s == nil {
		return
	}
	if s.view != nil {
		s.syncFromView(s.view)
	}
	s.tuiSyncSeq++
	if s.cancelTUISync != nil {
		s.cancelTUISync()
		s.cancelTUISync = nil
	}
	if s.cancelTUIStart != nil {
		s.cancelTUIStart()
		s.cancelTUIStart = nil
	}
	if s.AgentTerm != nil {
		s.AgentTerm.Close()
		s.AgentTerm = nil
	}
	if s.Term != nil {
		s.Term.Close()
		s.Term = nil
	}
	s.agentTermToken = ""
	s.TermErr = ""
	s.AgentTermErr = ""
	s.AgentTermCmd = ""
	s.termOpening = false
	s.sessionRelease = nil
	s.tuiUsed = false
	s.tuiStartedAt = time.Time{}
	s.TerminalLogs = nil
	s.Files = nil
	s.diffScroll = nil
	s.PreviewFile = nil
	s.MDPreviewMode = nil
	s.mirrorCancelTUIStart = 0
	s.mirrorCancelTUISync = 0
	s.mirrorAgentTerm = nil
	s.mirrorTerm = nil
	s.mirrorAgentTermToken = ""
	s.mirrorSessionRelease = nil
	s.mirrorTUISyncSeq = s.tuiSyncSeq
	s.mirrorTUIUsed = false
	s.mirrorTUIStartedAt = time.Time{}
	s.mirrorTerminalLogs = nil
	s.mirrorFiles = nil
	s.mirrorDiffScroll = nil
	s.mirrorPreviewFile = nil
	if t := s.view; t != nil {
		t.Term = nil
		t.AgentTerm = nil
		t.TermErr = ""
		t.AgentTermErr = ""
		t.AgentTermCmd = ""
		t.termOpening = false
		t.cancelTUIStart = nil
		t.cancelTUISync = nil
		t.agentTermToken = ""
		t.sessionRelease = nil
		t.tuiSyncSeq = s.tuiSyncSeq
		t.tuiUsed = false
		t.tuiStartedAt = time.Time{}
		t.TerminalLogs = nil
		t.Files = nil
		t.diffScroll = nil
	}
}

func (t *Thread) syncEphemeralSidecar() {
	if t == nil || t.sidecar == nil {
		return
	}
	t.sidecar.syncFromView(t)
}

func (t *Thread) applyEphemeralSidecar() {
	if t == nil || t.sidecar == nil {
		return
	}
	t.sidecar.applyToView(t)
}

// syncFromView delegates canonical message reconciliation to the attached
// Sidecar when present and otherwise keeps the Message-own fallback fields.
func (m *Message) syncEphemeralSidecar() {
	if m == nil || m.sidecar == nil {
		return
	}
	m.sidecar.syncFromView(m)
}

func (m *Message) applyEphemeralSidecar() {
	if m == nil || m.sidecar == nil {
		return
	}
	m.sidecar.applyToView(m)
}

func (m *Message) setInlineDiff(block *InlineDiffBlock) {
	if m == nil {
		return
	}
	m.InlineDiff = block
	if sc := m.sidecar; sc != nil {
		sc.InlineDiff = block
		sc.mirrorInlineDiff = block
		sc.InlineDiffCollapsed = block != nil && block.Collapsed
	}
}

type sidecarPruneResult struct {
	Repos   []string
	Threads []string
}

// sidecarStore is the single UI-thread-confined store for ephemeral Sidecars.
// It lazily creates entries keyed by repository, thread, and message IDs and
// prunes orphans whenever the workspace index invalidates.
type sidecarStore struct {
	mu         sync.RWMutex
	repos      map[string]*RepoSidecar
	threads    map[string]*ThreadSidecar
	messages   map[string]map[string]*MessageSidecar
	navigation *navigationSidecar
}

func newSidecarStore() *sidecarStore {
	return &sidecarStore{
		repos:      make(map[string]*RepoSidecar),
		threads:    make(map[string]*ThreadSidecar),
		messages:   make(map[string]map[string]*MessageSidecar),
		navigation: newNavigationSidecar(),
	}
}

// nav returns the single ephemeral navigation Sidecar for the desktop session.
func (s *sidecarStore) nav() *navigationSidecar {
	if s == nil {
		return newNavigationSidecar()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.navigation == nil {
		s.navigation = newNavigationSidecar()
	}
	return s.navigation
}

func (s *sidecarStore) repo(id string) *RepoSidecar {
	if s == nil || id == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.repos == nil {
		s.repos = make(map[string]*RepoSidecar)
	}
	if sc := s.repos[id]; sc != nil {
		return sc
	}
	sc := &RepoSidecar{}
	s.repos[id] = sc
	return sc
}

func (s *sidecarStore) thread(id string) *ThreadSidecar {
	if s == nil || id == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.threads == nil {
		s.threads = make(map[string]*ThreadSidecar)
	}
	if sc := s.threads[id]; sc != nil {
		return sc
	}
	sc := &ThreadSidecar{}
	s.threads[id] = sc
	return sc
}

// lookupThread returns an existing ThreadSidecar without creating one. It is
// safe for Engine-thread read-only lookups in headless fallbacks.
func (s *sidecarStore) lookupThread(id string) *ThreadSidecar {
	if s == nil || id == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.threads[id]
}

func (s *sidecarStore) message(threadID, messageID string) *MessageSidecar {
	if s == nil || threadID == "" || messageID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.messages == nil {
		s.messages = make(map[string]map[string]*MessageSidecar)
	}
	threadMsgs := s.messages[threadID]
	if threadMsgs == nil {
		threadMsgs = make(map[string]*MessageSidecar)
		s.messages[threadID] = threadMsgs
	}
	if sc := threadMsgs[messageID]; sc != nil {
		return sc
	}
	sc := &MessageSidecar{}
	threadMsgs[messageID] = sc
	return sc
}

func (s *sidecarStore) deleteRepo(id string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.repos, id)
}

func (s *sidecarStore) deleteThread(id string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.threads, id)
	delete(s.messages, id)
}

func (s *sidecarStore) len() (repos, threads, messages int) {
	if s == nil {
		return 0, 0, 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, msgs := range s.messages {
		messages += len(msgs)
	}
	return len(s.repos), len(s.threads), messages
}

// threadViews returns the current thread Sidecar views for UI-thread cleanup.
func (s *sidecarStore) threadViews() []*ThreadSidecar {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*ThreadSidecar, 0, len(s.threads))
	for _, sc := range s.threads {
		if sc != nil {
			out = append(out, sc)
		}
	}
	return out
}

// pruneThreadMessages removes message Sidecars that no longer exist in the
// canonical transcript for threadID.
func (s *sidecarStore) pruneThreadMessages(threadID string, msgs []core.Message) {
	if s == nil || threadID == "" {
		return
	}
	ids := make([]string, 0, len(msgs))
	for _, msg := range msgs {
		if msg.ID != "" {
			ids = append(ids, msg.ID)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneThreadMessageIDsLocked(threadID, ids)
}

// pruneThreadMessageIDs removes message Sidecars whose IDs are no longer in the
// canonical transcript index for threadID.
func (s *sidecarStore) pruneThreadMessageIDs(threadID string, ids []string) {
	if s == nil || threadID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneThreadMessageIDsLocked(threadID, ids)
}

func (s *sidecarStore) pruneThreadMessageIDsLocked(threadID string, ids []string) {
	threadMsgs := s.messages[threadID]
	if len(threadMsgs) == 0 {
		return
	}
	alive := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id != "" {
			alive[id] = true
		}
	}
	for messageID := range threadMsgs {
		if !alive[messageID] {
			delete(threadMsgs, messageID)
		}
	}
	if len(threadMsgs) == 0 {
		delete(s.messages, threadID)
	}
}

// reconcile prunes sidecars whose canonical IDs vanished from the workspace
// reader and also prunes message sidecars missing from their canonical thread.
// Callers invoke it on the UI thread whenever the workspace index invalidates.
func (s *sidecarStore) reconcile(reader workspaceReader) sidecarPruneResult {
	var result sidecarPruneResult
	if s == nil || reader == nil {
		return result
	}
	aliveRepos := make(map[string]bool)
	for _, repo := range reader.Repos() {
		if repo.ID != "" {
			aliveRepos[repo.ID] = true
		}
	}
	aliveThreads := make(map[string]bool)
	for _, id := range reader.ThreadIDs() {
		if id != "" {
			aliveThreads[id] = true
		}
	}
	var toClose []*ThreadSidecar

	s.mu.Lock()
	for id := range s.repos {
		if !aliveRepos[id] {
			delete(s.repos, id)
			result.Repos = append(result.Repos, id)
		}
	}
	for id, sc := range s.threads {
		if !aliveThreads[id] {
			if sc != nil {
				toClose = append(toClose, sc)
			}
			delete(s.threads, id)
			delete(s.messages, id)
			result.Threads = append(result.Threads, id)
		}
	}
	for threadID, msgs := range s.messages {
		if !aliveThreads[threadID] {
			delete(s.messages, threadID)
			continue
		}
		th, err := reader.ThreadByID(threadID)
		if err != nil {
			if sc := s.threads[threadID]; sc != nil {
				toClose = append(toClose, sc)
			}
			delete(s.messages, threadID)
			delete(s.threads, threadID)
			if !slices.Contains(result.Threads, threadID) {
				result.Threads = append(result.Threads, threadID)
			}
			continue
		}
		aliveMessages := make(map[string]bool, len(th.Messages))
		for _, msg := range th.Messages {
			if msg.ID != "" {
				aliveMessages[msg.ID] = true
			}
		}
		for messageID := range msgs {
			if !aliveMessages[messageID] {
				delete(msgs, messageID)
			}
		}
		if len(msgs) == 0 {
			delete(s.messages, threadID)
		}
	}
	s.mu.Unlock()

	// Close ephemeral OS/UI resources outside the store lock so terminal
	// close callbacks cannot re-enter the Sidecar store.
	for _, sc := range toClose {
		sc.closeResources()
	}
	return result
}

// reconcileTabComposer mirrors the tab's composer text with the thread
// Sidecar draft. Direct edits to either side converge without clobbering the
// other, and drafts stay attached to the canonical thread ID.
func (a *App) reconcileTabComposer(tab *ChatTab) {
	if a == nil || tab == nil || tab.ThreadID == "" {
		return
	}
	if !a.workspaceReader().HasThread(tab.ThreadID) {
		return
	}
	sc := a.sidecarStore().thread(tab.ThreadID)
	if sc == nil {
		return
	}
	mirror := tab.composerDraftMirror
	current := tab.ComposerInput
	fieldChanged := current != mirror
	if tab.composerSig != nil {
		if v := tab.composerSig.Peek(); v != mirror && !fieldChanged {
			// A retained composer signal changed (typing/menu insertion) while
			// the tab field still holds the previous sync point.
			current = v
		}
	}
	sideChanged := sc.ComposerDraft != mirror
	tabChanged := current != mirror
	switch {
	case sideChanged && !tabChanged:
		tab.ComposerInput = sc.ComposerDraft
		if tab.composerSig != nil && tab.composerSig.Peek() != sc.ComposerDraft {
			tab.composerSig.Set(sc.ComposerDraft)
		}
		tab.composerDraftMirror = sc.ComposerDraft
	case tabChanged:
		tab.ComposerInput = current
		sc.ComposerDraft = current
		tab.composerDraftMirror = current
		if tab.composerSig != nil && tab.composerSig.Peek() != current {
			tab.composerSig.Set(current)
		}
	}
}

func (a *App) chatScrollForTab(tab *ChatTab, t *Thread) *ui.ScrollState {
	if tab == nil {
		return ui.NewScrollState()
	}
	if t != nil && t.ID != "" {
		sc := a.sidecarStore().thread(t.ID)
		if sc != nil {
			if sc.ChatScroll == nil {
				sc.ChatScroll = ui.NewScrollState()
			}
			tab.ChatScroll = sc.ChatScroll
			return sc.ChatScroll
		}
	}
	return tab.chatScroll()
}

func (a *App) trayScrollForTab(tab *ChatTab, t *Thread) *ui.ScrollState {
	if tab == nil {
		return ui.NewScrollState()
	}
	if t != nil && t.ID != "" {
		sc := a.sidecarStore().thread(t.ID)
		if sc != nil {
			if sc.TrayScroll == nil {
				sc.TrayScroll = ui.NewScrollState()
			}
			tab.TrayScroll = sc.TrayScroll
			return sc.TrayScroll
		}
	}
	return tab.trayScroll()
}

// bindMessageSidecar attaches one lazy message Sidecar to a transient view and
// reconciles ephemeral state in both directions.
func (a *App) bindMessageSidecar(t *Thread, m *Message) *MessageSidecar {
	if a == nil || t == nil || m == nil || m.ID == "" {
		return nil
	}
	sc := m.sidecar
	if sc == nil {
		sc = a.sidecarStore().message(t.ID, m.ID)
		m.sidecar = sc
	}
	if sc != nil {
		sc.syncFromView(m)
		sc.applyToView(m)
	}
	return sc
}

// fallbackSelection returns preferred when it still exists in ids, otherwise
// the first surviving ID (or "" when empty).
func fallbackSelection(preferred string, ids []string) string {
	if preferred != "" && slices.Contains(ids, preferred) {
		return preferred
	}
	if len(ids) > 0 {
		return ids[0]
	}
	return ""
}
