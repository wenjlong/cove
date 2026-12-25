package coveui

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/git"
)

var (
	pushCommand = regexp.MustCompile(`^(?:(?:/[^\s'"]*/)?(?:sh|bash|zsh)[\t ]+-(?:l)?c[\t ]+['"])?(?:/[^\s'"]*/)?git[\t ]+push(?:[\t ]|['"]?$)`)
	pushPreview = regexp.MustCompile(`[\t ]-[a-zA-Z]*n[a-zA-Z]*(?:[\t ]|['"]?$)`)
	pushUpdate  = regexp.MustCompile(`^[+*]?\s*(?:[0-9a-f]{4,64}\.{2,3}([0-9a-f]{4,64})|\[new branch\])\s+\S+\s+->\s+(\S+)(?:\s+\(forced update\))?$`)
)

// Require Git's ref update, not just a successful command. A no-op push, a
// preview or output quoting another repository must not claim a CI result.
func pushedBranch(command, output, slug string) (branch, oid string) {
	command = strings.TrimSpace(command)
	if !pushCommand.MatchString(command) || prPreviewFlagRe.MatchString(command) || pushPreview.MatchString(command) {
		return "", ""
	}
	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimSpace(line)
		if remote, ok := strings.CutPrefix(line, "To "); ok {
			if strings.HasPrefix(remote, "github.com:") {
				remote = "git@" + remote
			}
			host, dest := git.ParseGitRemote(remote)
			if host != "github.com" || !strings.EqualFold(dest, slug) {
				return "", ""
			}
		}
		if match := pushUpdate.FindStringSubmatch(line); match != nil {
			if branch != "" {
				return "", ""
			}
			branch, oid = strings.TrimPrefix(match[2], "refs/heads/"), match[1]
		}
	}
	return branch, oid
}

func (th *Thread) latestReply() *Message {
	for _, msg := range slices.Backward(th.Messages) {
		if !msg.IsUser {
			return msg
		}
	}
	return nil
}

func (a *App) watchCI(th *Thread, msg *Message, created *PRBadge, pushed, oid string) {
	repo := a.repoByID(th.RepoID)
	if a.prs.closed || !th.hasWorkspaceDir() || repo == nil || !repo.isGitRepo() || !strings.EqualFold(repo.RemoteHost, "github.com") || repo.RemoteSlug == "" || (a.Win == nil && a.prs.find == nil) {
		if created != nil {
			a.refreshPR(created.URL)
		}
		return
	}
	slug, dir := repo.RemoteSlug, th.WorktreePath
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		branch, head, err := git.CheckoutHead(ctx, dir)
		a.postOnUI(func() {
			if a.prs.closed || a.threadByID(th.ID) != th || th.WorktreePath != dir || err != nil || branch == "" || (pushed != "" && pushed != branch) || !strings.HasPrefix(head, oid) {
				return
			}
			badge := created
			if badge == nil && th.Branch == branch {
				badge = a.currentPR(th)
				if badge != nil {
					if entry := a.prs.entries[badge.URL]; entry != nil && (entry.pr.State == "CLOSED" || entry.pr.State == "MERGED") {
						badge = nil
					}
				}
			}
			link := a.linkWorktreePR(th, slug, badge)
			link.branch, link.head = branch, head
			if _, changed := a.setCheckoutBranch(threadWorktreeKey(th), branch); changed {
				a.Sync()
			} else {
				a.markPR("")
			}
			watch := config.SavedCI{Branch: branch, Head: head, Started: time.Now().Unix()}
			// Until GitHub confirms the source branch, a newly created PR may
			// target a different checkout (for example gh pr create --head).
			if badge != nil {
				if entry := a.prs.entries[badge.URL]; entry != nil && a.prMatchesWorkspace(th, badge.URL, entry.pr) {
					watch.URL = badge.URL
				}
			}
			if msg != nil {
				if cur := threadMessageByID(th, msg.ID); cur != nil {
					a.recordMessageCIWatchCanonical(th, cur, watch)
				}
			}
			a.savePreferences()
			if badge != nil {
				a.refreshPR(badge.URL)
			} else {
				a.findBranchPR(threadWorktreeKey(th), link)
			}
		})
	}()
}

func (a *App) recordCI(raw string, pr git.PullRequest) {
	a.applyCI(raw, pr.HeadRefOID, pr.CI, &pr)
}

// A nil current PR means this is a late commit-only response. It can finish
// an existing watch but must never claim a new one or replace a newer result.
func (a *App) applyCI(raw, head string, result git.CheckState, current *git.PullRequest) {
	if head == "" {
		return
	}
	changed := false
	for _, th := range a.threads() {
		if current != nil && !a.prMatchesWorkspace(th, raw, *current) {
			continue
		}
		if th == nil {
			continue
		}
		if err := a.ensureSeamThread(th); err != nil {
			a.reportMutationFailure(th, err)
			continue
		}
		in := core.CIResult{URL: raw, Head: head, Result: string(result), HasPR: current != nil}
		if current != nil {
			in.Branch = current.HeadRefName
		}
		var engineChanged bool
		var err error
		a.muteEngineEcho(func() {
			engineChanged, err = a.workspaceMutator().ApplyCIResult(th.ID, in)
		})
		if err != nil {
			a.reportMutationFailure(th, err)
			continue
		}
		if engineChanged {
			a.applyCIResultToView(th)
			if cur := a.threadByID(th.ID); cur != nil && a.canSyncSignals() {
				bumpSig(cur.turnRev)
			}
			changed = true
		}
	}
	if changed {
		a.savePreferences()
	}
}

// applyCIResultToView copies the committed unread/CI result onto the composited
// thread view without replacing ephemeral transcript presentation fields.
func (a *App) applyCIResultToView(th *Thread) {
	if th == nil {
		return
	}
	canonical, err := a.workspaceReader().ThreadByID(th.ID)
	if err != nil {
		return
	}
	apply := func(view *Thread) {
		if view == nil {
			return
		}
		view.Unread = canonical.Unread
		for _, msg := range view.Messages {
			if msg == nil || msg.ID == "" {
				continue
			}
			cm, err := a.workspaceReader().ThreadMessageByID(th.ID, msg.ID)
			if err != nil {
				continue
			}
			msg.CI = slices.Clone(cm.CI)
		}
	}
	apply(th)
	if cur := a.threadByID(th.ID); cur != nil && cur != th {
		apply(cur)
	}
	a.markThreadViewSynced(th.ID)
}

// The PR rollup follows only the latest commit. Keep checking earlier pushes
// separately for up to a day, without changing the PR panel's current head.
func (a *App) pollPriorCI(active map[string]bool) {
	read := a.prs.readCI
	if a.prs.closed || a.prs.priorCancel != nil || (read == nil && a.Win == nil) {
		return
	}
	if read == nil {
		read = git.ReadCommitCI
	}
	type commit struct{ url, head string }
	var due []commit
	seen := make(map[commit]bool)
	cutoff := time.Now().Add(-24 * time.Hour).Unix()
	for _, th := range a.threads() {
		for _, msg := range th.Messages {
			for _, w := range msg.CI {
				k := commit{w.URL, w.Head}
				if w.URL == "" || w.Result != "" || w.Started < cutoff || seen[k] {
					continue
				}
				entry := a.prs.entries[w.URL]
				if active[w.URL] && (entry == nil || entry.pr.HeadRefOID == "" || (entry.pr.HeadRefOID == w.Head && entry.pr.State == "OPEN")) {
					continue
				}
				seen[k] = true
				due = append(due, k)
			}
		}
	}
	if len(due) == 0 {
		return
	}
	key := due[a.prs.priorIndex%len(due)]
	a.prs.priorIndex++
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	a.prs.priorCancel = cancel
	go func() {
		defer cancel()
		result, err := read(ctx, key.url, key.head)
		a.postOnUI(func() {
			a.prs.priorCancel = nil
			if a.prs.closed || err != nil || (result != git.CheckFailed && result != git.CheckPassed) {
				return
			}
			a.applyCI(key.url, key.head, result, nil)
		})
	}()
}
