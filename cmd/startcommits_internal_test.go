package cmd

import (
	"encoding/json"
	"testing"

	"github.com/qoryai/qory/internal/preparation"
)

// TestStartCommitsMarkEachReadTarget is qory.start_commits of a branch with the target and a
// read target: each has its folder in the working folder and the commit the run fetched,
// and the read target alone has read_only true. A run with no branch has none.
func TestStartCommitsMarkEachReadTarget(t *testing.T) {
	branch := &preparation.WorkBranch{Repositories: []preparation.WorkRepository{
		{Path: "acme/site", Dir: ".", Commit: "1111111111111111111111111111111111111111"},
		{Path: "acme/docs", Dir: "acme/docs", Commit: "2222222222222222222222222222222222222222", ReadOnly: true},
	}}
	data, err := json.Marshal(startCommits(branch, "/work"))
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"path":"/work","commit":"1111111111111111111111111111111111111111"},` +
		`{"path":"/work/acme/docs","commit":"2222222222222222222222222222222222222222","read_only":true}]`
	if string(data) != want {
		t.Errorf("got  %s\nwant %s", data, want)
	}
	if got := startCommits(nil, "/work"); got != nil {
		t.Errorf("no branch: %v", got)
	}
}
