//go:build unix

package commitcopy_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/commitcopy"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/testenv"
)

// TestOfAClone: a clone that the caller made has the environment of a copy and a project in
// Docker, and stays when that is removed.
func TestOfAClone(t *testing.T) {
	p := newProject(t)
	clone := filepath.Join(p.top, "clone")
	p.write("clone/app.txt", "one\n")
	c, err := commitcopy.Of(p.run, clone, p.dir, append(os.Environ(), "BIN="+p.dir+"/bin"))
	if err != nil {
		t.Fatal(err)
	}
	project := p.left()
	if c.Dir != clone || !slices.Contains(c.Env, "BIN="+clone+"/bin") || len(project) != 1 || !slices.Contains(c.Env, "COMPOSE_PROJECT_NAME="+project[0]) {
		t.Fatalf("the copy is at %s with the project %q", c.Dir, project)
	}
	p.docker("")
	if err := c.Remove(); err != nil {
		t.Fatal(err)
	}
	if asked := strings.Join(p.commands(), "\n"); !strings.Contains(asked, project[0]) || len(p.left()) != 0 {
		t.Errorf("Docker got\n%s\nand the run has %q", asked, p.left())
	}
	if got := read(t, clone, "app.txt"); got != "one\n" {
		t.Errorf("app.txt is %q", got)
	}
}

// TestTheMainCheckoutIsReadFromTheRootFolder is a copy of a further repository with a path, and
// the clone of a step: git starts in neither checkout.
func TestTheMainCheckoutIsReadFromTheRootFolder(t *testing.T) {
	p := newProject(t)
	further := filepath.Join(p.dir, "api")
	p.git("clone", "--quiet", p.dir, further)
	testenv.Shim(t, "git", p.dir, further)
	source := commitcopy.Source{Checkout: further, Root: p.dir, Commit: p.commit, Paths: same(".tool-versions")}
	c, err := commitcopy.Make(hostgit.FromRoot(t.Context()), p.run, source)
	if err != nil || !slices.Equal(c.Copied, source.Paths) {
		t.Errorf("got %+v, %v", c, err)
	}
	if _, err := commitcopy.Of(p.run, filepath.Join(p.top, "step"), p.dir, nil); err != nil {
		t.Error(err)
	}
}

// TestDockerStartsInTheRootFolder removes a copy while the working folder is the checkout.
func TestDockerStartsInTheRootFolder(t *testing.T) {
	p := newProject(t)
	c := p.make(nil)
	p.docker("")
	testenv.Shim(t, "docker", p.dir)
	t.Chdir(p.dir)
	if err := c.Remove(); err != nil {
		t.Fatal(err)
	}
	if len(p.commands()) == 0 || len(p.left()) != 0 {
		t.Errorf("the run has %q", p.left())
	}
}
