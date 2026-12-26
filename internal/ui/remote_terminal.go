package coveui

import (
	"errors"
	"os"
	"strings"

	"cove/internal/components"
	"cove/internal/remote"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type remoteTerminalHandle struct {
	key         string
	sessionID   string
	threadID    string
	kind        string // "shell" or "tui"
	conn        *remote.RemoteTerminalConn
	term        *terminal.Terminal
	state       remote.TerminalControlState
	connecting  bool
	scopeDenied bool
	errMsg      string
	fallbackLog string
}

func (h *remoteTerminalHandle) closeLocal() {
	if h == nil {
		return
	}
	if h.term != nil {
		_ = h.term.Close()
		h.term = nil
	}
	if h.conn != nil {
		_ = h.conn.Close()
		h.conn = nil
	}
}

func remoteTerminalKey(threadID, kind string) string {
	return threadID + ":" + kind
}

func (r *remoteWorkspace) closeAllTerminals() {
	for k, h := range r.terminals {
		h.closeLocal()
		delete(r.terminals, k)
	}
}

func (r *remoteWorkspace) closeThreadTerminals(threadID string) {
	for k, h := range r.terminals {
		if h.threadID == threadID {
			h.closeLocal()
			delete(r.terminals, k)
		}
	}
}

func (r *remoteWorkspace) ensureTerminal(threadID, kind string, forceNew bool) *remoteTerminalHandle {
	if kind == "" {
		kind = "shell"
	}
	key := remoteTerminalKey(threadID, kind)
	existing := r.terminals[key]
	if !forceNew && existing != nil && (existing.connecting || existing.conn != nil || existing.scopeDenied) {
		return existing
	}
	if existing != nil {
		existing.closeLocal()
	}
	handle := &remoteTerminalHandle{
		key:        key,
		threadID:   threadID,
		kind:       kind,
		connecting: true,
	}
	r.terminals[key] = handle
	bumpSig(r.terminalRev)

	if !r.online || r.ctx == nil || r.ctx.Err() != nil {
		handle.connecting = false
		handle.errMsg = r.app.t("hosts.reconnecting")
		bumpSig(r.terminalRev)
		return handle
	}

	h, ctx := r.host, r.ctx
	useLiveVT := r.app.openTerminal != nil
	monoFont := r.app.EffectiveMonoFont()
	go func() {
		info, err := h.CreateTerminal(ctx, remote.TerminalCreateInput{
			ThreadID: threadID,
			Kind:     kind,
			Cols:     100,
			Rows:     26,
			Reuse:    !forceNew,
		})
		if err != nil {
			r.post(ctx, func() {
				if r.terminals[key] != handle {
					return
				}
				handle.connecting = false
				var se *remote.ScopeError
				if errors.As(err, &se) {
					handle.scopeDenied = true
					handle.errMsg = r.app.t("remote.terminalScopeDenied")
				} else {
					handle.errMsg = err.Error()
				}
				bumpSig(r.terminalRev)
			})
			return
		}
		conn, err := h.DialTerminal(ctx, info.ID, func(st remote.TerminalControlState) {
			r.post(ctx, func() {
				if r.terminals[key] != handle {
					return
				}
				handle.state = st
				if st.Error != "" {
					handle.errMsg = st.Error
				} else {
					handle.errMsg = ""
				}
				bumpSig(r.terminalRev)
			})
		})
		if err != nil {
			r.post(ctx, func() {
				if r.terminals[key] != handle {
					return
				}
				handle.connecting = false
				handle.errMsg = err.Error()
				bumpSig(r.terminalRev)
			})
			return
		}

		var vt *terminal.Terminal
		if useLiveVT {
			vt, err = terminal.New(terminal.Options{
				Conn:          conn,
				NoExitMessage: true,
				Font:          terminal.Font{Family: monoFont, Size: 12},
			})
			if err != nil {
				_ = conn.Close()
				r.post(ctx, func() {
					if r.terminals[key] != handle {
						return
					}
					handle.connecting = false
					handle.errMsg = err.Error()
					bumpSig(r.terminalRev)
				})
				return
			}
		} else {
			// Deterministic headless fallback: drainConn into fallbackLog without libghostty-vt.
			go func() {
				buf := make([]byte, 4096)
				for {
					n, rerr := conn.Read(buf)
					if n > 0 {
						chunk := string(buf[:n])
						r.post(ctx, func() {
							if r.terminals[key] == handle {
								handle.fallbackLog += chunk
								if len(handle.fallbackLog) > 64*1024 {
									handle.fallbackLog = handle.fallbackLog[len(handle.fallbackLog)-64*1024:]
								}
								bumpSig(r.terminalRev)
							}
						})
					}
					if rerr != nil {
						return
					}
				}
			}()
		}

		r.post(ctx, func() {
			if r.terminals[key] != handle {
				if vt != nil {
					_ = vt.Close()
				}
				_ = conn.Close()
				return
			}
			handle.sessionID = info.ID
			handle.conn = conn
			handle.term = vt
			handle.connecting = false
			handle.state = conn.State()
			bumpSig(r.terminalRev)
		})
	}()
	return handle
}

func (r *remoteWorkspace) renderTerminalControlBar(pal components.Palette, keyPrefix string, handle *remoteTerminalHandle, onRestart, onClose func()) {
	a := r.app
	ui.Row().Key(keyPrefix+"-ctrl-bar").Style(
		s.Width(s.Fill), s.Align(s.Center), s.Gap(8),
		s.Padding(5, 12), s.Background(pal.Stage),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle),
	).Children(func() {
		ui.Icon(icons.terminal).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
		title := a.t("chat.terminal")
		if handle != nil && handle.kind == "tui" {
			title = a.t("chat.modeTUI")
		}
		ui.Text(title+" · "+r.host.Name).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.SingleLine(true))
		if handle != nil {
			switch {
			case handle.scopeDenied:
				components.Badge(pal.WarningBg, pal.Warning, a.t("remote.terminalUnauthorized"))
			case handle.connecting:
				components.Badge(pal.SurfaceMuted, pal.TextMuted, a.t("hosts.loading"))
			case handle.state.Reconnecting:
				components.Badge(pal.WarningBg, pal.Warning, a.t("hosts.reconnecting"))
			case !handle.state.Running && handle.sessionID != "":
				components.Badge(pal.SurfaceMuted, pal.TextMuted, a.t("remote.terminalExited"))
			case handle.state.Connected && handle.state.IsController:
				components.Badge(pal.SuccessBg, pal.Success, a.t("remote.terminalControlling"))
			case handle.state.Connected && !handle.state.IsController:
				lbl := a.t("remote.terminalViewOnly")
				if handle.state.ControllerName != "" {
					lbl = a.tf("remote.terminalControlledBy", map[string]any{"name": handle.state.ControllerName})
				}
				components.Badge(pal.WarningBg, pal.Warning, lbl)
			}
		}
		ui.Box().Style(s.Grow(1))
		if handle != nil && handle.conn != nil && handle.state.Connected && !handle.state.IsController {
			components.PrimaryButton(pal, a.t("remote.takeControl"), nil).Key(keyPrefix + "-take-ctrl").OnClick(func() {
				_ = handle.conn.TakeControl()
			})
		}
		if onRestart != nil {
			components.IconButton(pal, a.t("remote.terminalRestart"), icons.refresh, false).Key(keyPrefix + "-restart").OnClick(onRestart)
		}
		if onClose != nil {
			components.IconButton(pal, a.t("menu.close"), icons.closeX, false).Key(keyPrefix + "-close").OnClick(onClose)
		}
	})
}

func (r *remoteWorkspace) renderTerminalBody(pal components.Palette, keyPrefix, threadID, kind string, handle *remoteTerminalHandle) {
	a := r.app
	if handle == nil || handle.scopeDenied {
		ui.Column().Key(keyPrefix+"-denied").Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(16), s.Gap(8)).Children(func() {
			ui.Text(a.t("remote.terminalScopeDenied")).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
			components.SecondaryButton(pal, a.t("chat.retryResponse"), icons.refresh).Key(keyPrefix + "-retry").OnClick(func() {
				r.ensureTerminal(threadID, kind, true)
			})
		})
		return
	}
	if handle.errMsg != "" && handle.term == nil && handle.conn == nil {
		ui.Column().Key(keyPrefix+"-err").Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(16), s.Gap(8)).Children(func() {
			ui.Text(handle.errMsg).Style(s.FontSize(12), s.TextColor(pal.Danger))
			components.SecondaryButton(pal, a.t("chat.retryResponse"), icons.refresh).Key(keyPrefix + "-retry-err").OnClick(func() {
				r.ensureTerminal(threadID, kind, true)
			})
		})
		return
	}
	if handle.term != nil {
		terminal.View(handle.term).Key(keyPrefix+"-vt-"+handle.sessionID).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
		return
	}
	// Headless / fallback terminal text preview + command input.
	ui.Column().Key(keyPrefix+"-fallback").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(pal.Background), s.Padding(8, 12), s.Gap(6)).Children(func() {
		ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			txt := handle.fallbackLog
			if strings.TrimSpace(txt) == "" {
				txt = a.t("remote.terminalReady")
			}
			ui.Text(txt).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.Text))
		})
	})
}

func (r *remoteWorkspace) renderTerminalTray(pal components.Palette, pane *ChatPane, tab *ChatTab) {
	if tab == nil || tab.ThreadID == "" {
		return
	}
	keyPrefix := "remote-tray-" + pane.ID + "-" + tab.ID
	threadID := tab.ThreadID
	ui.Column().Key(keyPrefix).Style(
		s.Width(s.Fill), s.Height(210), s.NoShrink(true),
		s.Background(pal.Background),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.Border),
	).Children(func() {
		ui.Dynamic(func() {
			r.terminalRev.Get()
			handle := r.terminals[remoteTerminalKey(threadID, "shell")]
			if handle == nil {
				handle = r.ensureTerminal(threadID, "shell", false)
			}
			r.renderTerminalControlBar(pal, keyPrefix, handle, func() {
				r.ensureTerminal(threadID, "shell", true)
			}, func() {
				tab.ShowTray = false
				tab.ensureShowTraySig().Set(false)
				r.app.markChat()
			})
			r.renderTerminalBody(pal, keyPrefix, threadID, "shell", handle)
		})
	})
}

func (r *remoteWorkspace) renderAgentTUI(pal components.Palette, pane *ChatPane, tab *ChatTab) {
	if tab == nil || tab.ThreadID == "" {
		return
	}
	keyPrefix := "remote-tui-" + pane.ID + "-" + tab.ID
	threadID := tab.ThreadID
	ui.Column().Key(keyPrefix).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(pal.Background)).Children(func() {
		ui.Dynamic(func() {
			r.terminalRev.Get()
			handle := r.terminals[remoteTerminalKey(threadID, "tui")]
			if handle == nil {
				handle = r.ensureTerminal(threadID, "tui", false)
			}
			r.renderTerminalControlBar(pal, keyPrefix, handle, func() {
				r.ensureTerminal(threadID, "tui", true)
			}, func() {
				tab.ViewMode = 0
				tab.ensureViewModeSig().Set(0)
				r.app.markTabs()
			})
			r.renderTerminalBody(pal, keyPrefix, threadID, "tui", handle)
		})
	})
}

func readAttachmentBytes(path string) ([]byte, error) {
	return os.ReadFile(path)
}
