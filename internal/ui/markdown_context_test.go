package coveui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"cove/internal/bots"
	"cove/internal/updater"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

func TestDetailsBlockPreservesOriginatingRenderContext(t *testing.T) {
	t.Run("bot-chat", func(t *testing.T) {
		for _, dark := range []bool{false, true} {
			app, tester := newHeadlessApp(dark, "en")
			defer app.Close()
			app.ShowDiff = false
			activeWT := t.TempDir()
			app.activeThread().WorktreePath = activeWT

			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			app.InitBotsManager(mgr)
			bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "DetailsBot", Provider: "codex"})
			if err != nil {
				t.Fatal(err)
			}
			botHome := mgr.Store().BotDir(bot.Slug)

			if err := os.WriteFile(filepath.Join(activeWT, "report.txt"), []byte("workspace report\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(botHome, "report.txt"), []byte("bot home report\n"), 0o600); err != nil {
				t.Fatal(err)
			}

			msg := bots.BotMessage{
				ID:    "msg-details-bot",
				Kind:  "assistant",
				BotID: bot.ID,
				Text:  "<details><summary>Bot details</summary>[Report](report.txt) and `report.txt`</details>",
			}
			chatID := bot.Chats[0].ID
			if _, err := mgr.AppendChatMessage(bot.ID, chatID, msg); err != nil {
				t.Fatal(err)
			}

			var opened []string
			app.openURLFunc = func(path string) { opened = append(opened, path) }
			linkRect := trackMarkdownLink(app, "report.txt")

			app.openBotChat(bot.ID, chatID)
			tester.Frame()

			if err := tester.Click("Bot details"); err != nil {
				t.Fatalf("dark=%v: click Bot details summary: %v", dark, err)
			}
			*linkRect = ui.Rect{}
			tester.Frame()
			if linkRect.W == 0 {
				t.Fatalf("dark=%v: expected report.txt link inside expanded <details>", dark)
			}
			tester.ClickAt(markdownIconCenter(app, *linkRect))
			want := filepath.Join(botHome, "report.txt")
			if !slices.Equal(opened, []string{want}) || app.ShowDiff || app.PreviewFile != nil {
				t.Fatalf("dark=%v: expected <details> link to open %q externally, got opened=%v showDiff=%v preview=%v", dark, want, opened, app.ShowDiff, app.PreviewFile != nil)
			}
		}
	})

	t.Run("non-focused-split-pane", func(t *testing.T) {
		for _, dark := range []bool{false, true} {
			app, tester := newHeadlessApp(dark, "en")
			defer app.Close()
			app.ShowDiff = false
			first, second := app.threads()[0], app.threads()[1]
			first.WorktreePath, second.WorktreePath = t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(first.WorktreePath, "report.txt"), []byte("first pane report\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(second.WorktreePath, "report.txt"), []byte("second pane report\n"), 0o600); err != nil {
				t.Fatal(err)
			}

			linkRect := trackMarkdownLink(app, "report.txt")
			first.Messages = []*Message{{
				ID:   "m-details-pane",
				Text: "<details><summary>Pane details</summary>[Report](report.txt)</details>",
			}}
			second.Messages = nil

			left := app.focusedPane()
			app.openThreadInPane(left, first.ID)
			app.openThreadInPane(left, second.ID)
			app.moveTabToSplit(left, left.ActiveTab, SplitRight)
			tester.Frame()
			if app.activeThread() != second {
				t.Fatalf("dark=%v: expected right pane (second) focused, got %s", dark, app.activeThread().ID)
			}

			if err := tester.Click("Pane details"); err != nil {
				t.Fatalf("dark=%v: click Pane details in non-focused pane: %v", dark, err)
			}
			*linkRect = ui.Rect{}
			tester.Frame()
			if linkRect.W == 0 {
				t.Fatalf("dark=%v: expected report.txt link inside expanded <details>", dark)
			}
			tester.ClickAt(markdownIconCenter(app, *linkRect))
			pf := app.activePreviewFile()
			if app.focusedPane() != left || app.activeThread() != first || pf == nil || pf.PanelDiff.New.String() != "first pane report\n" {
				t.Fatalf("dark=%v: expected preview from non-focused pane thread %s, got thread=%s file=%+v", dark, first.ID, app.activeThread().ID, pf)
			}
		}
	})
}

func TestMarkdownLinkOptionsBindsPreviewResolveAndEmptyWorktree(t *testing.T) {
	t.Run("hover-preview-and-resolve-after-render", func(t *testing.T) {
		for _, dark := range []bool{false, true} {
			app, tester := newHeadlessApp(dark, "en")
			defer app.Close()
			app.ShowDiff = false

			activeWT := t.TempDir()
			app.activeThread().WorktreePath = activeWT
			if repo := app.repoByID(app.activeThread().RepoID); repo != nil {
				repo.RemoteHost = "github.com"
				repo.RemoteSlug = "acme/active-repo"
			}

			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			app.InitBotsManager(mgr)
			bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "HoverBot", Provider: "codex"})
			if err != nil {
				t.Fatal(err)
			}
			botHome := mgr.Store().BotDir(bot.Slug)
			if err := os.WriteFile(filepath.Join(botHome, "bot-only.go"), []byte("package bot\n"), 0o600); err != nil {
				t.Fatal(err)
			}

			msg := bots.BotMessage{
				ID:    "msg-hover-bot",
				Kind:  "assistant",
				BotID: bot.ID,
				Text:  "[Bot file](bot-only.go#L4) and #99",
			}
			chatID := bot.Chats[0].ID
			if _, err := mgr.AppendChatMessage(bot.ID, chatID, msg); err != nil {
				t.Fatal(err)
			}

			linkRect := trackMarkdownLink(app, "bot-only.go#L4")
			app.openBotChat(bot.ID, chatID)
			tester.Frame()
			if linkRect.W == 0 {
				t.Fatalf("dark=%v: missing bot-only.go link", dark)
			}

			// Hover after render has returned (a.renderingThread == nil).
			tester.MoveTo(markdownIconCenter(app, *linkRect))
			tester.Advance(time.Second)
			tester.Frame()
			if !tester.HasText("bot-only.go#L4") {
				t.Fatalf("dark=%v: expected hover tooltip to resolve bot-only.go against bot home, got texts=%q", dark, tester.Texts())
			}

			// Verify Resolve and LinkIcon bound by markdownLinkOptions stay scoped after render returns.
			doc := parser.New(parser.Default)
			doc.Set("See #99")
			var ref parser.Inline
			for _, in := range doc.Inlines(1) {
				if in.Kind == parser.Reference {
					ref = in
					break
				}
			}
			if ref.Kind != parser.Reference {
				t.Fatalf("expected reference inline for #99")
			}

			botSource := &Thread{WorktreePath: botHome}
			botOpts := app.markdownLinkOptions(&app.MarkdownOpts, nil, botSource)
			if dest, ok := botOpts.Resolve(ref); ok {
				t.Fatalf("dark=%v: expected bot Resolve(#99) to return false instead of leaking active repo, got %q", dark, dest)
			}
			if _, ok := botOpts.LinkIcon("bot-only.go", 12); !ok {
				t.Fatalf("dark=%v: expected bot LinkIcon(bot-only.go) to resolve against bot home", dark)
			}

			// Non-focused thread with its own repo must resolve #99 to its own repo, not activeThread's repo.
			otherRepo := Repo{
				ID:         "repo-other",
				Name:       "other/project",
				Path:       t.TempDir(),
				RemoteHost: "github.com",
				RemoteSlug: "other/project",
			}
			appendTestRepos(t, app, otherRepo)
			otherThread := &Thread{ID: "th-other", RepoID: otherRepo.ID, WorktreePath: otherRepo.Path}
			otherOpts := app.markdownLinkOptions(&app.MarkdownOpts, nil, otherThread)
			if dest, ok := otherOpts.Resolve(ref); !ok || dest != "https://github.com/other/project/issues/99" {
				t.Fatalf("dark=%v: expected other thread Resolve(#99) to target other/project, got (%q, %v)", dark, dest, ok)
			}
		}
	})

	t.Run("empty-worktree-does-not-leak-active-thread", func(t *testing.T) {
		app := NewApp()
		app.DisableLiveTerminal()
		defer app.Close()

		activeWT := t.TempDir()
		app.activeThread().WorktreePath = activeWT

		emptyThread := &Thread{WorktreePath: ""}
		restore := app.bindRenderMarkdownContext(nil, emptyThread, &app.MarkdownOpts)
		got := app.currentRenderWorktreePath()
		restore()
		if got != "" {
			t.Fatalf("expected currentRenderWorktreePath() == \"\" for bound empty-worktree thread, got %q", got)
		}
	})
}

func TestUpdateModalReleaseNotesIsolatedFromActiveWorkspace(t *testing.T) {
	for _, dark := range []bool{false, true} {
		app, tester := newHeadlessApp(dark, "en")
		defer app.Close()
		app.ShowDiff = false

		wt := t.TempDir()
		app.activeThread().WorktreePath = wt
		if repo := app.repoByID(app.activeThread().RepoID); repo != nil {
			repo.RemoteHost = "github.com"
			repo.RemoteSlug = "acme/unrelated-workspace"
		}
		if err := os.WriteFile(filepath.Join(wt, "main.go"), []byte("package main\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wt, "notes.txt"), []byte("secret workspace notes\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Capture any link destination drawn with an icon inside the update modal.
		var drawnDests []string
		var opened []string
		app.openURLFunc = func(dest string) { opened = append(opened, dest) }

		origReasoningIcon := app.ReasoningMDOpts.LinkIcon
		app.ReasoningMDOpts.LinkIcon = func(dest string, size float32) (markdown.InlineObject, bool) {
			obj, ok := origReasoningIcon(dest, size)
			if ok {
				drawnDests = append(drawnDests, dest)
			}
			return obj, ok
		}

		app.Updater = &updater.Client{Repo: updater.DefaultRepo}
		app.Update.ModalOpen = true
		app.Update.Phase = UpdateAvailable
		app.Update.Release = &updater.Release{
			Version: "v0.99.0",
			Notes: "Fixes #240 in `main.go` and [Local notes](notes.txt) plus [Site](https://example.com/release).\n\n" +
				"<details><summary>Release details</summary>Also touches `main.go` and #240.</details>",
		}
		app.markOverlays()
		tester.Frame()

		// While the Software Update modal is open, file links must not be previewable in the right panel.
		if app.canPreviewFileLink(app.activeThread()) {
			t.Fatalf("dark=%v: expected canPreviewFileLink to return false while Update.ModalOpen is true", dark)
		}

		// None of the active workspace files or unrelated repo URLs should leak into release notes.
		for _, dest := range drawnDests {
			if strings.Contains(dest, "acme/unrelated-workspace") || strings.Contains(dest, "main.go") || strings.Contains(dest, "notes.txt") {
				t.Fatalf("dark=%v: release notes leaked active workspace destination %q (all=%v)", dark, dest, drawnDests)
			}
		}

		// Expand <details> inside release notes and verify it stays isolated too.
		if err := tester.Click("Release details"); err != nil {
			t.Fatalf("dark=%v: click Release details in update modal: %v", dark, err)
		}
		tester.Frame()
		for _, dest := range drawnDests {
			if strings.Contains(dest, "acme/unrelated-workspace") || strings.Contains(dest, "main.go") || strings.Contains(dest, "notes.txt") {
				t.Fatalf("dark=%v: expanded release notes <details> leaked active workspace destination %q", dark, dest)
			}
		}

		// Verify releaseNotesMarkdownOptions directly: no CodeLink, #240 resolves to
		// Cove's repo (not the active workspace), local files are ignored, external URLs open.
		rnOpts := app.releaseNotesMarkdownOptions()
		if rnOpts.CodeLink != nil {
			t.Fatalf("dark=%v: expected releaseNotesMarkdownOptions().CodeLink == nil", dark)
		}
		doc := parser.New(parser.Default)
		doc.Set("Fixes #240")
		var ref parser.Inline
		for _, in := range doc.Inlines(1) {
			if in.Kind == parser.Reference {
				ref = in
				break
			}
		}
		if dest, ok := rnOpts.Resolve(ref); !ok || dest != "https://github.com/murongg/cove/issues/240" {
			t.Fatalf("dark=%v: releaseNotes Resolve(#240) = (%q, %v), want murongg/cove#240", dark, dest, ok)
		}
		if _, ok := rnOpts.LinkIcon("notes.txt", 12); ok {
			t.Fatalf("dark=%v: expected releaseNotes LinkIcon to reject local file notes.txt", dark)
		}
		if _, ok := rnOpts.LinkIcon("https://github.com/murongg/cove/issues/240", 12); !ok {
			t.Fatalf("dark=%v: expected releaseNotes LinkIcon to render GitHub icon", dark)
		}
		if _, err := rnOpts.LoadImage("notes.txt"); err == nil {
			t.Fatalf("dark=%v: expected releaseNotes LoadImage to reject local paths", dark)
		}
		rnOpts.OnLink("notes.txt")
		rnOpts.OnLink(testFileURL(filepath.Join(wt, "notes.txt")))
		if len(opened) != 0 || app.ShowDiff || app.PreviewFile != nil {
			t.Fatalf("dark=%v: releaseNotes OnLink leaked local file open: opened=%v showDiff=%v preview=%v", dark, opened, app.ShowDiff, app.PreviewFile != nil)
		}
		rnOpts.OnLink("https://example.com/release")
		if !slices.Equal(opened, []string{"https://example.com/release"}) {
			t.Fatalf("dark=%v: expected releaseNotes OnLink to open external URL, got %v", dark, opened)
		}

		// Close modal -> canPreviewFileLink should work again.
		app.Update.ModalOpen = false
		if !app.canPreviewFileLink(app.activeThread()) {
			t.Fatalf("dark=%v: expected canPreviewFileLink to return true after closing Update modal", dark)
		}
	}
}

func TestBotAttachmentLightboxAndSplitGalleryIsolation(t *testing.T) {
	t.Run("bot-attachment-lightbox-isolation", func(t *testing.T) {
		for _, dark := range []bool{false, true} {
			app, tester := newHeadlessApp(dark, "en")
			defer app.Close()
			app.ShowDiff = false

			imgDir := t.TempDir()
			wsImg := filepath.Join(imgDir, "workspace-secret.png")
			botImg1 := filepath.Join(imgDir, "bot-one.png")
			botImg2 := filepath.Join(imgDir, "bot-two.png")
			pngData := writeSyntheticPNGBytes(t, 12, 12)
			for _, p := range []string{wsImg, botImg1, botImg2} {
				if err := os.WriteFile(p, pngData, 0o600); err != nil {
					t.Fatal(err)
				}
			}

			app.activeThread().Messages = []*Message{{
				ID:     "ws-user",
				IsUser: true,
				Attachments: []Attachment{{
					ID:      "att-ws",
					Name:    "workspace-secret.png",
					Path:    wsImg,
					IsImage: true,
				}},
			}}

			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			app.InitBotsManager(mgr)
			bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "ImgBot", Provider: "codex"})
			if err != nil {
				t.Fatal(err)
			}
			chatID := bot.Chats[0].ID
			if _, err := mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{
				ID:          "bot-user-imgs",
				Kind:        "user",
				Text:        "Check these bot images",
				Attachments: []string{botImg1, botImg2},
			}); err != nil {
				t.Fatal(err)
			}

			app.openBotChat(bot.ID, chatID)
			tester.Frame()

			if err := tester.Click("bot-one.png"); err != nil {
				t.Fatalf("dark=%v: click bot attachment: %v", dark, err)
			}
			tester.Frame()

			want := []string{filepath.Clean(botImg1), filepath.Clean(botImg2)}
			if app.LightboxImagePath != filepath.Clean(botImg1) {
				t.Fatalf("dark=%v: LightboxImagePath = %q, want %q", dark, app.LightboxImagePath, filepath.Clean(botImg1))
			}
			if !slices.Equal(app.LightboxImages, want) {
				t.Fatalf("dark=%v: LightboxImages = %v, want %v (must not leak workspace images)", dark, app.LightboxImages, want)
			}
		}
	})

	t.Run("non-focused-split-pane-gallery-and-attachment", func(t *testing.T) {
		app, tester := newHeadlessApp(false, "en")
		defer app.Close()
		app.ShowDiff = false

		first, second := app.threads()[0], app.threads()[1]
		first.WorktreePath, second.WorktreePath = t.TempDir(), t.TempDir()
		pngData := writeSyntheticPNGBytes(t, 16, 16)

		leftImg := filepath.Join(first.WorktreePath, "left-shot.png")
		rightImg := filepath.Join(second.WorktreePath, "right-shot.png")
		for _, p := range []string{leftImg, rightImg} {
			if err := os.WriteFile(p, pngData, 0o600); err != nil {
				t.Fatal(err)
			}
		}

		first.Messages = []*Message{
			{
				ID:     "m-left-att",
				IsUser: true,
				Attachments: []Attachment{{
					ID:      "att-left",
					Name:    "left-att.png",
					Path:    leftImg,
					IsImage: true,
				}},
			},
			{
				ID:   "m-left-gallery",
				Text: "See [Left shot](left-shot.png)",
			},
		}
		second.Messages = []*Message{{
			ID:   "m-right-gallery",
			Text: "See [Right shot](right-shot.png)",
		}}

		left := app.focusedPane()
		app.openThreadInPane(left, first.ID)
		app.openThreadInPane(left, second.ID)
		app.moveTabToSplit(left, left.ActiveTab, SplitRight)
		tester.Frame()
		if app.activeThread() != second {
			t.Fatalf("expected right pane focused, got %s", app.activeThread().ID)
		}

		if err := tester.Click("left-shot.png"); err != nil {
			t.Fatalf("click left-shot.png in non-focused split pane: %v", err)
		}
		tester.Frame()

		want := []string{filepath.Clean(leftImg)}
		if !slices.Equal(app.LightboxImages, want) {
			t.Fatalf("non-focused split pane gallery LightboxImages = %v, want %v", app.LightboxImages, want)
		}

		app.closeImageLightbox()
		app.markOverlays()
		tester.Frame()
		if err := tester.Click("left-att.png"); err != nil {
			t.Fatalf("click left-att.png in non-focused split pane: %v", err)
		}
		tester.Frame()
		if !slices.Equal(app.LightboxImages, want) {
			t.Fatalf("non-focused split pane attachment LightboxImages = %v, want %v", app.LightboxImages, want)
		}
	})

	t.Run("bot-async-thumbnail-refresh", func(t *testing.T) {
		app, tester := newHeadlessApp(false, "en")
		defer app.Close()
		app.ShowDiff = false

		imgDir := t.TempDir()
		thumbPath := filepath.Join(imgDir, "async-thumb.png")
		pngData := writeSyntheticPNGBytes(t, 26, 26)
		if err := os.WriteFile(thumbPath, pngData, 0o600); err != nil {
			t.Fatal(err)
		}

		mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
		if err != nil {
			t.Fatal(err)
		}
		app.InitBotsManager(mgr)
		bot, err := mgr.CreateBot(bots.CreateBotInput{Name: "ThumbBot", Provider: "codex"})
		if err != nil {
			t.Fatal(err)
		}
		chatID := bot.Chats[0].ID
		if _, err := mgr.AppendChatMessage(bot.ID, chatID, bots.BotMessage{
			ID:          "bot-async-att",
			Kind:        "user",
			Text:        "Persisted attachment",
			Attachments: []string{thumbPath},
		}); err != nil {
			t.Fatal(err)
		}

		// Simulate an in-flight async decode before opening the Bot chat.
		key := imageCacheKey(thumbPath)
		entry := app.imageCache.get(key)
		entry.loading = true
		entry.done = false
		entry.src = nil

		app.openBotChat(bot.ID, chatID)
		tester.Frame()
		if !entry.usedInBots {
			t.Fatalf("expected cachedImage entry loaded on Bots page to mark usedInBots=true")
		}
		attRect, ok := tester.Find("async-thumb.png")
		if !ok {
			t.Fatalf("expected async-thumb.png attachment chip to render")
		}
		beforeImg := tester.Image()

		beforeBotsRev := app.sig.botsRev.Peek()
		decoded := readLocalImage(thumbPath, imagePreviewSide, time.Time{}, 0)
		if decoded.src == nil || decoded.err != nil {
			t.Fatalf("readLocalImage failed: %v", decoded.err)
		}
		app.applyCachedImageResult(thumbPath, key, &app.imageCache, entry, false, decoded, true)
		if app.sig.botsRev.Peek() <= beforeBotsRev {
			t.Fatalf("expected async image decode completion on Bots page to bump botsRev (before=%d after=%d)", beforeBotsRev, app.sig.botsRev.Peek())
		}

		tester.Frame()
		afterImg := tester.Image()
		// Verify pixels in the attachment chip actually changed from placeholder icon to decoded thumbnail.
		changedPixels := 0
		for y := int(attRect.Y); y < int(attRect.Y+attRect.H); y++ {
			for x := int(attRect.X); x < int(attRect.X+attRect.W); x++ {
				if beforeImg.RGBAAt(x, y) != afterImg.RGBAAt(x, y) {
					changedPixels++
				}
			}
		}
		if changedPixels == 0 {
			t.Fatalf("expected Bot attachment chip pixels to repaint after async thumbnail decode")
		}
	})
}

func TestDiffPanelMarkdownPreviewResolvesRelativeToFileDir(t *testing.T) {
	for _, dark := range []bool{false, true} {
		app, tester := newHeadlessApp(dark, "en")
		defer app.Close()

		wt := t.TempDir()
		th := app.activeThread()
		th.WorktreePath = wt
		setTestRepoRemote(t, app, th.RepoID, "github.com", "acme/docs-repo")

		docsDir := filepath.Join(wt, "docs")
		if err := os.MkdirAll(docsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		guideContent := "# Guide\n\nRead [Setup](./setup.md), check #42, and see ![Arch](./arch.png).\n"
		setupContent := "# Setup Guide\n\nBack to [Root](../README.md).\n"
		if err := os.WriteFile(filepath.Join(docsDir, "guide.md"), []byte(guideContent), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(docsDir, "setup.md"), []byte(setupContent), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(docsDir, "arch.png"), writeSyntheticPNGBytes(t, 12, 12), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wt, "setup.md"), []byte("# Wrong Root Setup\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wt, "README.md"), []byte("# Root Readme\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		setupLink := trackMarkdownLink(app, "./setup.md")
		rootLink := trackMarkdownLink(app, "../README.md")
		var resolvedRefs []string
		origResolve := app.MarkdownOpts.Resolve
		app.MarkdownOpts.Resolve = func(in parser.Inline) (string, bool) {
			dest, ok := origResolve(in)
			if ok {
				resolvedRefs = append(resolvedRefs, dest)
			}
			return dest, ok
		}

		pf := newPreviewFile("guide.md", "docs/guide.md", guideContent)
		app.setPreviewFile(th.ID, pf)
		app.ShowDiff = true
		app.markDiff()
		tester.Frame()

		if setupLink.W == 0 {
			t.Fatalf("dark=%v: expected ./setup.md link in docs/guide.md preview", dark)
		}
		if !slices.Contains(resolvedRefs, "https://github.com/acme/docs-repo/issues/42") {
			t.Fatalf("dark=%v: expected #42 to still resolve against acme/docs-repo in docs/guide.md preview, got %v", dark, resolvedRefs)
		}
		if _, ok := app.imageCache.Load(filepath.Join(docsDir, "arch.png")); !ok {
			t.Fatalf("dark=%v: expected ./arch.png to load from docs/arch.png", dark)
		}

		tester.ClickAt(markdownIconCenter(app, *setupLink))
		tester.Frame()
		got := app.activePreviewFile()
		if got == nil || got.Path != "docs/setup.md" || got.PanelDiff.New.String() != setupContent {
			t.Fatalf("dark=%v: expected docs/setup.md preview, got %+v", dark, got)
		}

		if rootLink.W == 0 {
			t.Fatalf("dark=%v: expected ../README.md link in docs/setup.md preview", dark)
		}
		tester.ClickAt(markdownIconCenter(app, *rootLink))
		tester.Frame()
		gotRoot := app.activePreviewFile()
		if gotRoot == nil || gotRoot.Path != "README.md" || gotRoot.PanelDiff.New.String() != "# Root Readme\n" {
			t.Fatalf("dark=%v: expected README.md preview from ../README.md, got %+v", dark, gotRoot)
		}
	}
}
