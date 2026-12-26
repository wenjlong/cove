package coveui

import (
	"path/filepath"
	"regexp"
	"strings"

	"cove/internal/components"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type repoMenuState struct {
	id     string
	anchor ui.Rect
}

var githubAvatarOwner = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`)

func (a *App) repoAvatar(repo Repo) ui.ImageSource {
	paths := []string{repo.AvatarPath}
	if repo.Path != "" && a.engineBackedRepo(repo) {
		paths = append(paths, filepath.Join(expandHome(repo.Path), ".cove", "icon.png"))
	}
	localPending := false
	for _, path := range paths {
		if path == "" {
			continue
		}
		entry := a.loadLocalImage(path, true)
		entry.mu.Lock()
		src, done := entry.src, entry.done
		entry.mu.Unlock()
		if src != nil {
			return src
		}
		localPending = localPending || !done
	}
	// Wait for disk results before sending an owner lookup for a repo with a local icon.
	if localPending || (a.Win == nil && a.remoteImageClient == nil) {
		return nil
	}
	avatarURL := a.githubAvatarURL(repo)
	if avatarURL == "" {
		return nil
	}
	entry := a.loadRemoteImage(avatarURL, true)
	entry.mu.Lock()
	defer entry.mu.Unlock()
	return entry.src
}

func (a *App) githubAvatarURL(repo Repo) string {
	if !a.engineBackedRepo(repo) || repo.RemoteHost != "github.com" {
		return ""
	}
	owner, name, ok := strings.Cut(repo.RemoteSlug, "/")
	if !ok || name == "" || strings.Contains(name, "/") || !githubAvatarOwner.MatchString(owner) {
		return ""
	}
	return "https://github.com/" + strings.ToLower(owner) + ".png?size=64"
}

func (a *App) renderRepoAvatar(repo Repo, folderColor s.Color) {
	const size = 18
	ui.Box().Key("repo-avatar-"+repo.ID).Style(
		s.Width(size), s.Height(size), s.Radius(4), s.Overflow(s.Clip),
		s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
	).Children(func() {
		// Subscribe to sidebarRev so async local/GitHub avatar loads swap out
		// the folder fallback even when ui.List reuses an unchanged sidebarRow.
		ui.Dynamic(func() {
			a.sig.sidebarRev.Get()
			if src := a.repoAvatar(repo); src != nil {
				ui.Image(func() ui.ImageSource { return src }).Fit(ui.Contain).Style(s.Width(s.Fill), s.Height(s.Fill))
				return
			}
			ui.Icon(icons.folder).Style(s.FontSize(12), s.TextColor(folderColor))
		})
	})
}

func (a *App) renderRepoMenuButton(pal components.Palette, repo Repo, header ui.Element) {
	btn := ui.ButtonBase().Key("repo-options-"+repo.ID).
		Label(a.tf("sidebar.repoOptions", map[string]any{"name": repo.Name})).
		Style(s.Width(18), s.Height(18), s.Radius(5), s.Align(s.Center), s.Justify(s.Center),
			s.Cursor(s.CursorPointer), s.Opacity(0), s.GroupHover(s.Opacity(1)), s.Focused(s.Opacity(1)),
			s.Hover(s.Opacity(1), s.Background(pal.SurfaceActive)), components.HoverTransition).
		OnClick(func() { a.openRepoMenu(repo.ID, header.Bounds()) })
	btn.Children(func() { ui.Icon(icons.ellipsis).Style(s.FontSize(13), s.TextColor(pal.TextMuted)) })
}

func (a *App) openRepoMenu(id string, anchor ui.Rect) {
	a.closeTabContextMenu()
	a.closeSessionMenu()
	a.repoMenu = repoMenuState{id: id, anchor: anchor}
	a.markOverlays()
}

func (a *App) closeRepoMenu() {
	if a.repoMenu.id != "" {
		a.repoMenu = repoMenuState{}
		a.markOverlays()
	}
}

func (a *App) renderRepoMenu(pal components.Palette) {
	ui.Dynamic(func() {
		a.sig.overlayRev.Get()
		menu := a.repoMenu
		if menu.id == "" {
			return
		}
		repo := a.repoByID(menu.id)
		if repo == nil {
			return
		}
		const width = 224
		height := float32(180)
		if repo.AvatarPath != "" {
			height += 32
		}
		x, y := components.ClampPosition(menu.anchor.X, menu.anchor.Y+menu.anchor.H+4, width, height, 12, a.currentWinBounds())
		components.MenuBackdrop("repo-menu-backdrop", 90, a.closeRepoMenu)
		components.MenuCard(pal, "repo-menu-card", x, y, width, 100).Children(func() {
			pinLabel := a.t("sidebar.pinRepo")
			if repo.Pinned {
				pinLabel = a.t("sidebar.unpinRepo")
			}
			components.MenuItem(pal, "repo-pin-"+menu.id, icons.pin, pinLabel, "", nil).
				OnClick(func() {
					a.closeRepoMenu()
					a.togglePinRepo(menu.id)
				})
			components.MenuItem(pal, "repo-rename-"+menu.id, icons.edit, a.t("menu.rename"), "", nil).OnClick(func() {
				a.closeRepoMenu()
				a.RenameTab = RenameTabState{Open: true, Draft: repo.Name, Apply: func(name string) {
					a.renameRepo(menu.id, name)
				}}
				a.markOverlays()
			})
			upLabel := a.t("sidebar.moveRepoUp")
			downLabel := a.t("sidebar.moveRepoDown")
			components.MenuItem(pal, "repo-move-up-"+menu.id, icons.arrowUp, upLabel, "", nil).
				OnClick(func() {
					a.closeRepoMenu()
					a.reorderRepo(menu.id, -1)
				})
			components.MenuItem(pal, "repo-move-down-"+menu.id, icons.arrowDown, downLabel, "", nil).
				OnClick(func() {
					a.closeRepoMenu()
					a.reorderRepo(menu.id, 1)
				})
			components.MenuItem(pal, "repo-avatar-change-"+menu.id, icons.edit, a.t("sidebar.repoAvatarChange"), "", nil).
				OnClick(func() {
					a.closeRepoMenu()
					a.chooseRepoAvatar(menu.id)
				})
			if repo.AvatarPath != "" {
				components.MenuItem(pal, "repo-avatar-reset-"+menu.id, icons.refresh, a.t("sidebar.repoAvatarReset"), "", nil).
					OnClick(func() {
						a.closeRepoMenu()
						a.setRepoAvatar(menu.id, "")
					})
			}
		})
	})
}

func (a *App) chooseRepoAvatar(id string) {
	win := a.Win
	pick := a.pickFilesFunc
	if pick == nil {
		if win == nil {
			return
		}
		title := a.t("sidebar.repoAvatarChange")
		pick = func() ([]string, error) {
			return mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:  win,
				Title:   title,
				Filters: []mygo.FileFilter{{Name: title, Extensions: []string{"png", "jpg", "jpeg", "gif", "svg"}}},
			})
		}
	}
	choose := func() {
		paths, err := pick()
		if err == nil && len(paths) == 0 {
			return
		}
		var path string
		if err == nil {
			path = paths[0]
			_, err = decodeLocalImageFile(path)
		}
		apply := func() {
			if err != nil {
				a.toast(a.t("sidebar.repoAvatarInvalid"))
				return
			}
			a.setRepoAvatar(id, path)
		}
		if win == nil {
			apply()
			return
		}
		a.runOnUI(apply)
	}
	if win == nil {
		choose()
		return
	}
	go choose()
}

func (a *App) setRepoAvatar(id, path string) {
	cr, err := a.workspaceReader().RepoByID(id)
	if err != nil || cr.AvatarPath == path {
		return
	}
	cr.AvatarPath = path
	if _, err := a.upsertRepoCanonical(cr); err != nil {
		return
	}
	if a.engineBackedRepoID(id) {
		a.savePreferences()
	}
	a.markSidebar()
}
