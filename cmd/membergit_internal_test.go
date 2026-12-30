//go:build unix

package cmd

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/internal/filecall"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/job"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/testenv"
	"github.com/qoryai/qory/internal/worktree"
)

// inJob runs f as a job of a member's run.
func inJob(t *testing.T, f func(ctx context.Context) error) {
	t.Helper()
	jobs, err := job.Open(foragerdir.Dir(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.Close()
	err = jobs.Start("work", func(ctx context.Context, _ io.Writer) (any, error) { return nil, f(ctx) })
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := jobs.Ask(t.Context(), 2*time.Minute); s.Running || s.Error != "" {
		t.Errorf("the job is %+v", s)
	}
}

// TestTheGitOfAMembersSessionStartsInTheRootFolder: git starts in no checkout of the member for
// the full suite, the steps, the check of a lock and the files that qory masks.
func TestTheGitOfAMembersSessionStartsInTheRootFolder(t *testing.T) {
	t.Run("suite", func(t *testing.T) {
		p := newMemberProject(t, "exit 0")
		testenv.Shim(t, "git", p.checkout)
		inJob(t, func(ctx context.Context) error {
			end, err := p.runAfter(ctx)
			if end == nil && err == nil {
				t.Error("no suite ran")
			}
			return err
		})
	})
	t.Run("steps", func(t *testing.T) {
		s, _, _ := newMemberSteps(t, memberManifest("exit 0"))
		testenv.Shim(t, "git", s.checkout, filepath.Join(s.checkout, "docs"))
		inJob(t, func(ctx context.Context) error {
			_, err := s.runBefore(ctx)
			return err
		})
	})
	t.Run("lock", func(t *testing.T) {
		repo := filepath.Join(t.TempDir(), "repo")
		r := preparation.WorkRepository{Path: "acme/shop", Dir: ".", Commit: newRepo(t, repo, "page", "page\n")}
		testenv.Shim(t, "git", repo)
		p := &runPushChecks{byMember: true}
		p.setLocks([]string{"check-lock"}, &preparation.WorkBranch{Repositories: []preparation.WorkRepository{r}}, repo)
		c := &memberCalls{}
		c.now.Store(&takenRun{check: func(ctx context.Context, _ session.RunAPIRequest) (*session.RunAPIRefusal, error) {
			if folder, err := p.lockClone(ctx, "check-lock", filepath.Join(t.TempDir(), "clone")); err != nil || folder != repo {
				t.Errorf("the clone is of %q, %v", folder, err)
			}
			return &session.RunAPIRefusal{Status: http.StatusConflict}, nil
		}})
		if a := c.answer(t.Context(), filecall.Request{Method: http.MethodPost, Path: "/artifacts"}); a.Status != http.StatusConflict {
			t.Errorf("the answer has the status %d", a.Status)
		}
	})
	t.Run("files", func(t *testing.T) {
		repo := filepath.Join(t.TempDir(), "repo")
		newRepo(t, repo, "page", "page\n")
		testenv.Shim(t, "git", repo)
		maskMemberFiles(repo, []worktree.Path{{From: "page", To: "page"}})
	})
}
