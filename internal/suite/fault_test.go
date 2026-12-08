package suite_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/qoryai/qory/internal/suite"
)

// TestAWorkspaceWithAFaultFileRunsNoSuite is a session that moved HEAD and left
// .qory/outbox/fault.json as a file, a folder or a link that leads nowhere. When qory reads
// the session's fault file, the script exits 0, the status file is "skipped", and the
// command does not run. When qory does not read it, the command runs as with no fault file.
func TestAWorkspaceWithAFaultFileRunsNoSuite(t *testing.T) {
	for name, leave := range map[string]func(t *testing.T, path string){
		"a file":   func(t *testing.T, path string) { write(t, path, `{"reason": "x"}`) },
		"a folder": func(t *testing.T, path string) { mkdir(t, path) },
		"a link": func(t *testing.T, path string) {
			if err := os.Symlink(filepath.Join(t.TempDir(), "none"), path); err != nil {
				t.Fatal(err)
			}
		},
		"no fault file": func(*testing.T, string) {},
	} {
		for _, read := range []bool{true, false} {
			ran := name == "no fault file" || !read
			t.Run(name+map[bool]string{true: ", read", false: ", not read"}[read], func(t *testing.T) {
				dir, first := workspace(t)
				commit(t, dir, "second.txt", "second\n")
				mkdir(t, filepath.Join(dir, ".qory", "outbox"))
				leave(t, filepath.Join(dir, ".qory", "outbox", "fault.json"))
				marker := filepath.Join(t.TempDir(), "ran")
				cmd := scriptCommandOf(t, dir, first, first, suite.Full{Command: "touch " + marker}, true, read)
				var out bytes.Buffer
				cmd.Stdout, cmd.Stderr = &out, &out
				if err := cmd.Run(); err != nil {
					t.Fatalf("%v\n%s", err, out.String())
				}
				if got := exists(marker); got != ran {
					t.Errorf("the command ran: %v, want %v\n%s", got, ran, out.String())
				}
				if ran {
					return
				}
				if got := readAll(t, filepath.Join(dir, suite.StateFolder, "status")); got != "skipped\n" {
					t.Errorf("status %q, want skipped", got)
				}
			})
		}
	}
}

// mkdir makes the folder path with its parents.
func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

// TestAFaultFileBehindALinkRunsTheSuite is a fault file below a .qory or an outbox that is a
// link, which qory does not read as the session's fault file: the command runs, also when
// qory reads the session's fault file.
func TestAFaultFileBehindALinkRunsTheSuite(t *testing.T) {
	for name, link := range map[string]string{".qory": ".qory", "the outbox": filepath.Join(".qory", "outbox")} {
		t.Run(name, func(t *testing.T) {
			dir, first := workspace(t)
			commit(t, dir, "second.txt", "second\n")
			elsewhere := t.TempDir()
			write(t, filepath.Join(elsewhere, "outbox", "fault.json"), `{"reason": "x"}`)
			write(t, filepath.Join(elsewhere, "fault.json"), `{"reason": "x"}`)
			mkdir(t, filepath.Join(dir, filepath.Dir(link)))
			if err := os.Symlink(elsewhere, filepath.Join(dir, link)); err != nil {
				t.Fatal(err)
			}
			if !exists(filepath.Join(dir, ".qory", "outbox", "fault.json")) {
				t.Fatal("the fault file is not there through the link")
			}
			marker := filepath.Join(t.TempDir(), "ran")
			cmd := scriptCommandOf(t, dir, first, first, suite.Full{Command: "touch " + marker}, true, true)
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			if err := cmd.Run(); err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}
			if !exists(marker) {
				t.Errorf("the command did not run\n%s", out.String())
			}
		})
	}
}
