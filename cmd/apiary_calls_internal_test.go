package cmd

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/apiarydir"
	"github.com/qoryai/qory/internal/member"
	"github.com/qoryai/qory/internal/member/membertest"
	"github.com/qoryai/qory/internal/signedcall"
)

// TestTheEndOfAMembersRun has a 409 run_ended without from, as a member's run gets it: qory
// reads it as the end.
func TestTheEndOfAMembersRun(t *testing.T) {
	s := membertest.New(t)
	root := t.TempDir()
	if err := apiarydir.Write(root, apiarydir.KindMember, apiarydir.Settings{Server: s.URL, AccessKeyID: membertest.KeyID, ApiaryPublicKey: s.Pin()}, s.Client); err != nil {
		t.Fatal(err)
	}
	host, err := apiarydir.HostName(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	key, err := apiarydir.Read(root, host, kindMember)
	if err != nil {
		t.Fatal(err)
	}
	c := member.New(&signedcall.Caller{Key: key, Instance: "i", InstanceName: "n", UserAgent: "qory"})
	c.Sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	s.Reply(http.MethodPost, "/v1/runs/run-1/next-session", membertest.Reply{Status: http.StatusConflict, Body: `{"error":"run_ended"}`})
	_, err = c.Run("run-1").NextSession(t.Context(), []byte(`{}`))
	if line, ended := runEndedLine(err); !ended || line != textRunEndedLater {
		t.Errorf("%v is read as %q, %v", err, line, ended)
	}
}

// TestLeaveTheTempFolders: a program that an agent put into a folder for temporary files is not
// one of qory's, by none of the names of the folder.
func TestLeaveTheTempFolders(t *testing.T) {
	kept := tempFolders
	t.Cleanup(func() { tempFolders = kept })
	tempFolders = systemTempFolders
	temp, link := t.TempDir(), filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(temp, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", temp)
	t.Chdir(t.TempDir())
	list := func(entries ...string) string { return strings.Join(entries, string(filepath.ListSeparator)) }
	t.Setenv("PATH", list(filepath.Join(temp, "bin"), "/usr/bin", filepath.Join(link, "bin"), "/tmp/later/bin", "/tmp"))
	if err := leaveOwnPath(); err != nil {
		t.Fatal(err)
	}
	if got, want := os.Getenv("PATH"), "/usr/bin"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// TestLeaveOwnPath has the folders of a checkout in the PATH by each name that they can have,
// from a folder inside the checkout.
func TestLeaveOwnPath(t *testing.T) {
	outside, root := t.TempDir(), filepath.Join(t.TempDir(), "checkout")
	sub, link, tools := filepath.Join(root, "sub"), filepath.Join(outside, "link"), filepath.Join(outside, "tools")
	for _, dir := range []string{filepath.Join(root, ".git"), filepath.Join(root, "bin"), sub, tools} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{link: root, filepath.Join(outside, "sub"): sub, filepath.Join(root, "out"): tools} {
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
	}
	own := map[string]string{
		"beside the folder":           filepath.Join(root, "bin"),
		"not there yet":               filepath.Join(root, "later", "bin"),
		"not there yet, by a link":    filepath.Join(link, "later", "bin"),
		"not there, by a link inside": filepath.Join(outside, "sub", "later"),
		"a link of the checkout":      filepath.Join(root, "out"),
		"the folder":                  "",
		"by its relative name":        "bin",
	}
	// The other letter case names the same folder on most Macs.
	if upper := filepath.Join(filepath.Dir(root), strings.ToUpper(filepath.Base(root))); upper != root {
		if _, err := os.Stat(upper); err == nil {
			own["in other letter case"] = filepath.Join(upper, "later")
		}
	}
	other := filepath.Join(outside, "later")
	t.Chdir(sub)
	for name, entry := range own {
		t.Run(name, func(t *testing.T) {
			list := func(entries ...string) string { return strings.Join(entries, string(filepath.ListSeparator)) }
			t.Setenv("PATH", list(tools, entry, other))
			if err := leaveOwnPath(); err != nil {
				t.Fatal(err)
			}
			if got, want := os.Getenv("PATH"), list(tools, other); got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		})
	}
}
