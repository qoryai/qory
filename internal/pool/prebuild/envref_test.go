package prebuild_test

import (
	"context"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/pool/prebuild"
	devimage "github.com/qoryai/qory/internal/prebuild"
)

// gitIn runs git in dir with no system or global configuration, and returns its output
// trimmed.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir}, args...)...)
	c.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
	}
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// envRepo is a new git working tree with one commit, of the object format format, made
// by fill in the tree before the commit; it returns the tree and the commit.
func envRepo(t *testing.T, format string, fill func(dir string)) (string, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "work")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "init", "--quiet", "--object-format="+format)
	writeIn(t, dir, "README.md", "acme/shop\n")
	fill(dir)
	gitIn(t, dir, "add", "--all")
	gitIn(t, dir, "commit", "--quiet", "-m", "first")
	return dir, gitIn(t, dir, "rev-parse", "HEAD")
}

// writeIn writes text to the file name under dir, with its folders.
func writeIn(t *testing.T, dir, name, text string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// linkIn makes the symbolic link name under dir, to target.
func linkIn(t *testing.T, dir, name, target string) {
	t.Helper()
	if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
}

// refSettings are the settings EnvironmentRef reads, in folders of the test.
func refSettings(t *testing.T) prebuild.Settings {
	base := t.TempDir()
	return prebuild.Settings{State: filepath.Join(base, "state"), RunConfig: filepath.Join(base, "config")}
}

// TestEnvironmentRefIsTheAdaptersRule reads the environment_ref of real repositories as
// the GitHub adapter reads it: the tree .devcontainer, else the blob .devcontainer.json,
// with a .devcontainer of another kind passed over, else none. Each ref is the id git
// rev-parse <commit>:<path> gives, of SHA-1 and SHA-256 repositories, with that path.
func TestEnvironmentRefIsTheAdaptersRule(t *testing.T) {
	const config = `{"image":"registry.example.com/base:1"}` + "\n"
	folder := func(dir string) { writeIn(t, dir, ".devcontainer/devcontainer.json", config) }
	file := func(dir string) { writeIn(t, dir, ".devcontainer.json", config) }
	for _, c := range []struct {
		name, format string
		fill         func(dir string)
		// path is the path whose id is the ref, "" for none.
		path string
	}{
		{"a folder", "sha1", folder, ".devcontainer"},
		{"a folder and a file", "sha1", func(dir string) { folder(dir); file(dir) }, ".devcontainer"},
		{"a file", "sha1", file, ".devcontainer.json"},
		{"a file that is a symbolic link", "sha1", func(dir string) {
			writeIn(t, dir, "config.json", config)
			linkIn(t, dir, ".devcontainer.json", "config.json")
		}, ".devcontainer.json"},
		{".devcontainer a symbolic link, and a file", "sha1", func(dir string) {
			writeIn(t, dir, "elsewhere/devcontainer.json", config)
			linkIn(t, dir, ".devcontainer", "elsewhere")
			file(dir)
		}, ".devcontainer.json"},
		{".devcontainer a symbolic link alone", "sha1", func(dir string) {
			writeIn(t, dir, "elsewhere/devcontainer.json", config)
			linkIn(t, dir, ".devcontainer", "elsewhere")
		}, ""},
		{".devcontainer a submodule, and a file", "sha1", func(dir string) {
			file(dir)
			gitIn(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("ab", 20)+",.devcontainer")
		}, ".devcontainer.json"},
		{".devcontainer.json a folder", "sha1", func(dir string) { writeIn(t, dir, ".devcontainer.json/devcontainer.json", config) }, ""},
		{"neither", "sha1", func(string) {}, ""},
		{"names that start alike", "sha1", func(dir string) {
			writeIn(t, dir, ".devcontainer2/devcontainer.json", config)
			writeIn(t, dir, ".devcontainer.json5", config)
			writeIn(t, dir, "sub/.devcontainer.json", config)
		}, ""},
		{"a folder, SHA-256", "sha256", folder, ".devcontainer"},
		{"a file, SHA-256", "sha256", file, ".devcontainer.json"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, commit := envRepo(t, c.format, c.fill)
			want := ""
			if c.path != "" {
				want = gitIn(t, dir, "rev-parse", commit+":"+c.path)
			}
			got, object, err := refSettings(t).EnvironmentRef(context.Background(), dir, t.TempDir(), commit)
			if err != nil || got != want || object != c.path {
				t.Errorf("%q of %q, %v; want %q of %q", got, object, err, want, c.path)
			}
		})
	}
}

// TestEnvironmentRefReadsTheCommitItIsGiven reads the ref at the commit it is given, not
// at HEAD, and returns an error for a commit that is not an id or not in the repository.
func TestEnvironmentRefReadsTheCommitItIsGiven(t *testing.T) {
	dir, first := envRepo(t, "sha1", func(dir string) { writeIn(t, dir, ".devcontainer.json", "{}\n") })
	want := gitIn(t, dir, "rev-parse", first+":.devcontainer.json")
	writeIn(t, dir, ".devcontainer.json", `{"image":"registry.example.com/other:1"}`+"\n")
	gitIn(t, dir, "commit", "--quiet", "--all", "-m", "second")
	s := refSettings(t)
	if got, _, err := s.EnvironmentRef(context.Background(), dir, t.TempDir(), first); err != nil || got != want {
		t.Errorf("%q, %v; want %q", got, err, want)
	}
	for _, commit := range []string{"HEAD", "--output=x", strings.Repeat("0", 40)} {
		if got, _, err := s.EnvironmentRef(context.Background(), dir, t.TempDir(), commit); err == nil || !strings.HasPrefix(err.Error(), "git ls-tree: ") {
			t.Errorf("%s: %q, %v", commit, got, err)
		}
	}
}

// crafted is a git working tree checked out, detached, at a commit whose root tree fill
// writes with the git of the tree, from objects hashed from stdin, so no attribute
// changes their bytes; it returns the folder and the commit.
func crafted(t *testing.T, fill func(g func(stdin string, args ...string) string) string) (string, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "work")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	g := func(stdin string, args ...string) string {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", dir}, args...)...)
		c.Env = []string{
			"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		}
		c.Stdin = strings.NewReader(stdin)
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("git %q: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	g("", "init", "--quiet")
	commit := g("", "commit-tree", fill(g), "-m", "first")
	g("", "checkout", "--quiet", "--detach", commit)
	return dir, commit
}

// rawTree is the bytes of a git tree with the entries given, mode, name and id each, in
// the order given, as no git command writes a tree with a name twice.
func rawTree(t *testing.T, entries ...[3]string) string {
	t.Helper()
	var b strings.Builder
	for _, e := range entries {
		id, err := hex.DecodeString(e[2])
		if err != nil {
			t.Fatal(err)
		}
		b.WriteString(e[0] + " " + e[1] + "\x00" + string(id))
	}
	return b.String()
}

// folds reports whether the file system of a test's folders takes name and other as one
// file.
func folds(t *testing.T, name, other string) bool {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := os.Lstat(filepath.Join(dir, other))
	return err == nil
}

// TestAFetchWhoseFilesAreNotItsRefSharesNothing is a commit whose environment_ref is the
// listed one, as git ls-tree reads it, but whose files on disk after the checkout are not
// that object: a .devcontainer entry twice, a folder .DEVCONTAINER beside .devcontainer
// on a disk that folds case, a .gitattributes that changes the bytes of a file in
// .devcontainer, a name that folds onto .devcontainer.json, a submodule in .devcontainer,
// a link out of it, an empty folder a submodule from outside it leaves in it, and a link
// whose text leads out of it and back in through a link at the root. Each has no ref, or
// one that [devimage.BuiltWithin] does not take. The same trees with nothing beside them
// are taken. A case that needs a disk that folds case is skipped on one that does not.
func TestAFetchWhoseFilesAreNotItsRefSharesNothing(t *testing.T) {
	const config = `{"image":"registry.example.com/base:1"}` + "\n"
	// victim is the listed .devcontainer, with a configuration and a Dockerfile; other
	// has the same names, another Dockerfile and one more file.
	victim := func(g func(string, ...string) string) string {
		cfg, df := g(config, "hash-object", "-w", "--stdin"), g("FROM registry.example.com/base:1\nRUN echo listed\n", "hash-object", "-w", "--stdin")
		return g("100644 blob "+cfg+"\tdevcontainer.json\n100644 blob "+df+"\tDockerfile\n", "mktree")
	}
	other := func(g func(string, ...string) string) string {
		cfg, df := g(config, "hash-object", "-w", "--stdin"), g("FROM registry.example.com/base:1\nRUN echo other\n", "hash-object", "-w", "--stdin")
		return g("100644 blob "+cfg+"\tdevcontainer.json\n100644 blob "+df+"\tDockerfile\n100644 blob "+df+"\tDockerfile.dockerignore\n", "mktree")
	}
	withAttributes := func(attributes string) func(g func(string, ...string) string) string {
		return func(g func(string, ...string) string) string {
			a := g(attributes, "hash-object", "-w", "--stdin")
			return g("100644 blob "+a+"\t.gitattributes\n040000 tree "+victim(g)+"\t.devcontainer\n", "mktree")
		}
	}
	// l3 is .devcontainer with a/x -> .. and a/l -> x/../o/f, which the system resolves
	// as .devcontainer/../o/f, beside a root o: a link with the text back, or a folder
	// with another f when back is "".
	l3 := func(back string) func(g func(string, ...string) string) string {
		return func(g func(string, ...string) string) string {
			cfg, f := g(config, "hash-object", "-w", "--stdin"), g("f\n", "hash-object", "-w", "--stdin")
			up, l := g("..", "hash-object", "-w", "--stdin"), g("x/../o/f", "hash-object", "-w", "--stdin")
			a := g("120000 blob "+l+"\tl\n120000 blob "+up+"\tx\n", "mktree")
			inner := g("100644 blob "+cfg+"\tdevcontainer.json\n100644 blob "+f+"\tf\n040000 tree "+a+"\ta\n", "mktree")
			o := "120000 blob " + g(back, "hash-object", "-w", "--stdin") + "\to\n"
			if back == "" {
				o = "040000 tree " + g("100644 blob "+g("outside\n", "hash-object", "-w", "--stdin")+"\tf\n", "mktree") + "\to\n"
			}
			return g("040000 tree "+inner+"\t.devcontainer\n"+o, "mktree")
		}
	}
	for _, c := range []struct {
		name string
		// fold is a pair of names the disk must take as one for the case to run.
		fold [2]string
		fill func(g func(string, ...string) string) string
		// noRef is true when ls-tree's entries give no ref.
		noRef bool
		want  bool
	}{
		{"the listed folder alone", [2]string{}, func(g func(string, ...string) string) string {
			return g("040000 tree "+victim(g)+"\t.devcontainer\n", "mktree")
		}, false, true},
		{".devcontainer twice, the listed one last", [2]string{}, func(g func(string, ...string) string) string {
			return g(rawTree(t, [3]string{"40000", ".devcontainer", other(g)}, [3]string{"40000", ".devcontainer", victim(g)}), "hash-object", "-t", "tree", "-w", "--literally", "--stdin")
		}, true, false},
		{".devcontainer twice, the listed one first", [2]string{}, func(g func(string, ...string) string) string {
			return g(rawTree(t, [3]string{"40000", ".devcontainer", victim(g)}, [3]string{"40000", ".devcontainer", other(g)}), "hash-object", "-t", "tree", "-w", "--literally", "--stdin")
		}, true, false},
		{".DEVCONTAINER beside .devcontainer", [2]string{"Probe", "probe"}, func(g func(string, ...string) string) string {
			return g("040000 tree "+other(g)+"\t.DEVCONTAINER\n040000 tree "+victim(g)+"\t.devcontainer\n", "mktree")
		}, false, false},
		{"line ends and ident by .gitattributes", [2]string{}, withAttributes(".devcontainer/Dockerfile text eol=crlf ident\n"), false, false},
		{"another encoding by .gitattributes", [2]string{}, withAttributes(".devcontainer/Dockerfile working-tree-encoding=UTF-16\n"), false, false},
		{"a .gitattributes that changes nothing", [2]string{}, withAttributes("*.md text\n"), false, true},
		{"the listed file alone", [2]string{}, func(g func(string, ...string) string) string {
			return g("100644 blob "+g(config, "hash-object", "-w", "--stdin")+"\t.devcontainer.json\n", "mktree")
		}, false, true},
		{"a name that folds onto .devcontainer.json", [2]string{"probe.jſon", "probe.json"}, func(g func(string, ...string) string) string {
			listed, other := g(config, "hash-object", "-w", "--stdin"), g(`{"image":"registry.example.com/other:1"}`+"\n", "hash-object", "-w", "--stdin")
			return g("100644 blob "+listed+"\t.devcontainer.json\n100644 blob "+other+"\t.devcontainer.jſon\n", "mktree")
		}, false, false},
		{"a submodule in .devcontainer", [2]string{}, func(g func(string, ...string) string) string {
			cfg := g(config, "hash-object", "-w", "--stdin")
			inner := g("100644 blob "+cfg+"\tdevcontainer.json\n160000 commit "+strings.Repeat("ab", 20)+"\tsub\n", "mktree")
			return g("040000 tree "+inner+"\t.devcontainer\n", "mktree")
		}, false, false},
		{"a feature file that links out of .devcontainer", [2]string{}, func(g func(string, ...string) string) string {
			cfg := g(`{"image":"registry.example.com/base:1","features":{"./feature":{}}}`+"\n", "hash-object", "-w", "--stdin")
			link, x := g("../../x", "hash-object", "-w", "--stdin"), g("true\n", "hash-object", "-w", "--stdin")
			feature := g("120000 blob "+link+"\tinstall.sh\n", "mktree")
			inner := g("100644 blob "+cfg+"\tdevcontainer.json\n040000 tree "+feature+"\tfeature\n", "mktree")
			return g("040000 tree "+inner+"\t.devcontainer\n100644 blob "+x+"\tx\n", "mktree")
		}, false, false},
		{"an empty folder from a submodule in .DEVCONTAINER", [2]string{"Probe", "probe"}, func(g func(string, ...string) string) string {
			sub := g("160000 commit "+strings.Repeat("11", 20)+"\tcache\n", "mktree")
			return g("040000 tree "+sub+"\t.DEVCONTAINER\n040000 tree "+victim(g)+"\t.devcontainer\n", "mktree")
		}, false, false},
		{"an empty folder from a submodule named .devcontainer/cache at the root", [2]string{}, func(g func(string, ...string) string) string {
			return g(rawTree(t, [3]string{"40000", ".devcontainer", victim(g)}, [3]string{"160000", ".devcontainer/cache", strings.Repeat("11", 20)}), "hash-object", "-t", "tree", "-w", "--literally", "--stdin")
		}, false, false},
		{"a link out of .devcontainer and back in through a link at the root", [2]string{}, func(g func(string, ...string) string) string {
			cfg, df := g(config, "hash-object", "-w", "--stdin"), g("FROM registry.example.com/base:1\n", "hash-object", "-w", "--stdin")
			link, back := g("../o/Dockerfile", "hash-object", "-w", "--stdin"), g(".devcontainer", "hash-object", "-w", "--stdin")
			inner := g("100644 blob "+cfg+"\tdevcontainer.json\n100644 blob "+df+"\tDockerfile\n120000 blob "+link+"\tlink\n", "mktree")
			return g("040000 tree "+inner+"\t.devcontainer\n120000 blob "+back+"\to\n", "mktree")
		}, false, false},
		{"a link up through a link to a folder and out to a link at the root", [2]string{}, l3(".devcontainer"), false, false},
		{"a link up through a link to a folder and out to a folder at the root", [2]string{}, l3(""), false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.fold[0] != "" && !folds(t, c.fold[0], c.fold[1]) {
				t.Skipf("the file system takes %q and %q as two files", c.fold[0], c.fold[1])
			}
			dir, commit := crafted(t, c.fill)
			ref, object, err := refSettings(t).EnvironmentRef(context.Background(), dir, t.TempDir(), commit)
			if err != nil || (ref == "") != c.noRef {
				t.Fatalf("ref %q of %q, %v", ref, object, err)
			}
			if got := ref != "" && devimage.BuiltWithin(dir, object, ref) == nil; got != c.want {
				t.Errorf("shared %v, want %v (ref %q of %q)", got, c.want, ref, object)
			}
		})
	}
}
