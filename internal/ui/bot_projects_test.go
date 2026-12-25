package coveui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cove/internal/bots"

	"github.com/egoist/mygo/ui"
)

func TestCreateBotDuplicateProjectNames(t *testing.T) {
	for _, tc := range []struct {
		locale string
		dark   bool
	}{{"en", true}, {"zh-Hans", false}} {
		t.Run(tc.locale, func(t *testing.T) {
			a, tt := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()
			mgr, err := bots.NewManager(t.TempDir(), bots.NewMemorySecretStore())
			if err != nil {
				t.Fatal(err)
			}
			a.InitBotsManager(mgr)
			first := filepath.Join(t.TempDir(), "one", "sample")
			second := filepath.Join(t.TempDir(), "two", "sample")
			setTestRepos(t, a,
				Repo{ID: "two", Name: "sample", Path: second},
				Repo{ID: "one", Name: "sample", Path: first},
			)
			a.setActivePage("bots")
			a.openCreateBotModal()
			tt.Advance(250 * time.Millisecond)
			if err := tt.Click(a.t("bots.modal.linkProject")); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if err := tt.Click("@" + second); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if label := botProjectLabel(second); !strings.HasSuffix(label, filepath.Join("two", "sample")) || len([]rune(label)) > 32 {
				t.Errorf("long path label hides parent or overflows chip: %q", label)
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "bots-project-collision-"+tc.locale+".png"), tt.Image())
			}
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			a.bots.createName.Set("Sample Bot")
			tt.Frame()
			if err := tt.Click(a.t("bots.modal.createBtn")); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			b := mgr.BotByID("sample-bot")
			if b == nil || len(b.AllowedRepos) != 1 || b.AllowedRepos[0] != second {
				t.Fatal("expected only the second path to be linked")
			}
			if bots.CheckRepoAllowed(b, first) == nil || bots.CheckRepoAllowed(b, second) != nil {
				t.Fatalf("wrong repository grant for %v", b.AllowedRepos)
			}
			wk, err := a.dispatchBotWorkerForRepo(b, b.Chats[0].ID, "", "synthetic task")
			if err != nil || wk.RepoPath != second {
				t.Errorf("expected the selected path, got %q, err=%v", wk.RepoPath, err)
			}
			if err := tt.Click(a.t("bots.insp.security")); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if err := tt.Click("@" + second); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if len(b.AllowedRepos) != 0 {
				t.Fatalf("could not revoke path grant: %v", b.AllowedRepos)
			}
			if err := mgr.SetAllowedRepos(b.ID, []string{"sample"}); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if err := tt.Click("@" + first); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if len(b.AllowedRepos) != 1 || b.AllowedRepos[0] != first {
				t.Fatalf("explicit path left ambiguous legacy grant: %v", b.AllowedRepos)
			}
		})
	}
}
