//go:build unix

package cmd

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/stack"
)

// TestAMembersLockIsCheckedInAClone has a checkout with a remote, as each of a member, and a
// push of the lock type of its session: the check reads the commit in a clone.
func TestAMembersLockIsCheckedInAClone(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	repo := filepath.Join(t.TempDir(), "repo")
	start := newRepo(t, repo, "a.check.cjs", "start\n")
	gitIn(t, repo, "config", "remote.upstream.url", "https://git.example.com/org/repo")
	writeTestFile(t, filepath.Join(repo, "a.check.cjs"), "locked\n")
	gitIn(t, repo, "commit", "--quiet", "-am", "freeze")
	writeTestFile(t, filepath.Join(repo, "a.check.cjs"), "not committed\n")

	home := t.TempDir()
	program := filepath.Join(home, "check")
	if err := os.WriteFile(program, []byte("#!/bin/sh\ncat \"$4/a.check.cjs\"\ngrep -o \"$4\" \"$2\" | sed 's/.*/its clone/'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(home, "push-checks.json"), `{"push_checks":[{"type":"check-lock","module":"core","command":["`+program+`"]}]}`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/artifacts") {
			io.WriteString(w, `{"version":1,"artifacts":[]}`)
			return
		}
		io.WriteString(w, `{"version":1,"work_item":{"id":"wi_1","number":1},"inputs":[],"outputs":[]}`)
	}))
	defer server.Close()
	api, err := runapi.New(server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "push-checks")
	check, err := memberRules{
		home: home, workflow: "plan", access: stack.AccessWrite, folder: repo, inputs: filepath.Join(repo, ".qory", "inputs.json"),
		workflows:  map[string]stack.Workflow{"plan": {}, "build": {BeforeSession: &stack.BeforeSession{Artifact: "check-lock", PushedBy: "plan"}}},
		inputsData: []byte(`{"qory":{"start_commits":[{"path":"` + repo + `","commit":"` + start + `"}]}}`),
		branch:     &preparation.WorkBranch{Repositories: []preparation.WorkRepository{{Path: "org/repo", Dir: ".", Commit: start}}},
	}.check(api, dir)
	if err != nil {
		t.Fatal(err)
	}
	refusal, err := check(t.Context(), session.RunAPIRequest{Path: "/artifacts",
		Body: []byte(`{"type":"check-lock","name":"main","files":[{"filename":"check-lock.json","content_type":"application/json","content_base64":"e30="}]}`)})
	if err != nil || refusal == nil || strings.Join(refusal.Findings, "\n") != "locked\nits clone" {
		t.Errorf("got %+v, %v", refusal, err)
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Errorf("the check leaves %v, %v", left, err)
	}
}
