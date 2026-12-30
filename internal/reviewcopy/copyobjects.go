package reviewcopy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/qoryai/qory/internal/hostgit"
)

// maxLine is the most characters of git's line that an error of [CopyObjects] shows.
const maxLine = 200

// CopyObjects runs [FreshObjects] on this machine, with the git of [hostgit.IsolatedEnv]:
// it makes target, a git folder with no alternates, and copies into it each of ids, a
// commit, with every tree and blob of its tree, from the git folder gitDir, through
// pack-objects and index-pack, which hashes every object again. An object of gitDir whose
// bytes do not have its id stops the copy. gitDir and target are absolute, clean paths;
// target does not exist yet. ids are full commit ids of one length. The error is the
// cause alone. After a copy, target has no file of the script besides the git folder.
func CopyObjects(ctx context.Context, gitDir, target string, ids ...string) error {
	for _, p := range []string{gitDir, target} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return fmt.Errorf("the path %q is not an absolute, clean path", p)
		}
	}
	if len(ids) == 0 {
		return errors.New("no commit to copy")
	}
	for _, id := range ids {
		if !commitID.MatchString(id) || len(id) != len(ids[0]) {
			return fmt.Errorf("%q is not a full commit id of the length of %q", id, ids[0])
		}
	}
	env, err := hostgit.IsolatedEnv(ctx)
	if err != nil {
		return err
	}
	// The ids follow the script as its arguments, never in its text.
	args := slices.Concat([]string{"-c", "set -eu\n" + FreshObjects + `t=$1
shift
fresh_objects "$t" "$@"
`, "sh", target}, ids)
	c := exec.CommandContext(ctx, "/bin/sh", args...)
	c.Env = append(env, "GIT_DIR="+gitDir, "LC_ALL=C")
	c.Dir = filepath.Dir(target)
	var stderr bytes.Buffer
	c.Stderr = &stderr
	// A cancel of ctx stops each git that the script started too.
	c.WaitDelay = time.Second
	hostgit.Group(c)
	err = c.Run()
	hostgit.StopGroup(c)
	if err != nil {
		// The last line of git's output, which may show a path or a name of the source.
		line := strings.TrimSpace(stderr.String())
		if i := strings.LastIndexByte(line, '\n'); i >= 0 {
			line = line[i+1:]
		}
		if line == "" {
			return fmt.Errorf("the copy of the commits by their ids failed: %w", err)
		}
		if r := []rune(line); len(r) > maxLine {
			line = string(r[:maxLine]) + "…"
		}
		return fmt.Errorf("the copy of the commits by their ids failed: %w: %q", err, line)
	}
	for _, name := range FreshObjectsFiles {
		if err := os.Remove(filepath.Join(target, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("the removal of a file of the copy failed: %w", err)
		}
	}
	return nil
}

// RunHere runs the session on this machine, with the git of [hostgit.IsolatedEnv], in place of
// the copy container. Its lines go to out. [Folder.Result] has the reason of a session that
// stopped at a check. A cancel of ctx stops each git that the script started too.
func (s Session) RunHere(ctx context.Context, out io.Writer) error {
	env, err := hostgit.IsolatedEnv(ctx)
	if err != nil {
		return err
	}
	c := exec.CommandContext(ctx, s.Command, slices.Clone(s.Args)...)
	for _, kv := range env {
		if path, ok := strings.CutPrefix(kv, "PATH="); ok {
			// The script takes its PATH as its first argument.
			c.Args[2] = path
			c.Env = append(slices.Clone(s.Env), kv)
		}
	}
	c.Dir, c.Stdout, c.Stderr, c.WaitDelay = s.Dir, out, out, time.Second
	hostgit.Group(c)
	err = c.Run()
	hostgit.StopGroup(c)
	return err
}
