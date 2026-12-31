package cmd_test

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/secretmask"
)

// anthropicKey is an invented key of the shape anthropic-key of Forager's masker.
const anthropicKey = "sk-ant-example0example0example0"

// lacksValue fails the test when the output or the push step's log of r has value.
func lacksValue(t *testing.T, r pushed, value string) {
	t.Helper()
	if strings.Contains(r.out, value) || strings.Contains(r.log(), value) {
		t.Errorf("a printed line has the value %q:\n%s\n%s", value, r.out, r.log())
	}
}

// TestAKeyInAnAddedLineStopsThePushOfEveryRepository is a run with the folder of a listed
// change request, whose session leaves an Anthropic-shaped key in a file of the working
// folder and a change in the folder: neither is pushed, and the run ends push_key_found
// with the kind, the file, the line and the commit, never the key.
func TestAKeyInAnAddedLineStopsThePushOfEveryRepository(t *testing.T) {
	p := newPushRepo(t, "write")
	second := personBranch(t, p, "main", "pr-35", "b.txt", "b\n")
	p.change = listing(map[string]any{"ref": "#35", "write_path": "pr-35", "why": "named"})
	r := p.run(t, func(dir string) {
		matches, _ := filepath.Glob(filepath.Join(dir, ".qory", "change-requests", "*"))
		if len(matches) != 1 {
			t.Fatalf("the change request folders are %v", matches)
		}
		writeFile(t, filepath.Join(matches[0], "page.md"), "two\n")
		writeFile(t, filepath.Join(dir, "src", "config.go"), "package src\n\nconst key = \""+anthropicKey+"\"\n")
	}, nil)
	head := gitOut(t, p.h.dir, "rev-parse", "HEAD")
	p.wantsNoPush(t, r, contracts.EndCodePushKeyFound,
		"qory run: Remove the Anthropic key from src/config.go, line 3, in commit "+head[:12]+". qory pushes no commit that contains a key.\n")
	if got := forgeHead(t, p, "pr-35"); got != second {
		t.Errorf("pr-35 moved to %s", got)
	}
	lacksValue(t, r, anthropicKey)
}

// TestARunValueInACommitMessageStopsThePush is a value of the run's secrets in the message
// of a commit of the session, as it is and percent-encoded: the run ends push_key_found.
func TestARunValueInACommitMessageStopsThePush(t *testing.T) {
	const value = "example run/value 4821"
	for name, message := range map[string]string{
		"as it is":        "Use " + value,
		"percent-encoded": "Use example%20run%2Fvalue%204821",
	} {
		t.Run(name, func(t *testing.T) {
			p := newPushRepo(t, "write")
			p.mask = value
			var commit string
			r := p.run(t, func(dir string) {
				writeFile(t, filepath.Join(dir, "notes.txt"), "notes\n")
				commitAll(t, dir, message)
				commit = gitHead(t, dir)
			}, nil)
			p.wantsNoPush(t, r, contracts.EndCodePushKeyFound,
				"qory run: Remove the secret of this run from the message of commit "+commit[:12]+". qory pushes no commit that contains a key.\n")
			lacksValue(t, r, value)
			lacksValue(t, r, "example%20run")
		})
	}
}

// TestAKeyTheStartHadPasses is a start commit with a key in config.txt, whose session
// changes another line of that file: the push lands.
func TestAKeyTheStartHadPasses(t *testing.T) {
	p := newPushRepoWith(t, "write", map[string]string{"config.txt": "name: site\nkey: " + anthropicKey + "\n"})
	r := p.run(t, func(dir string) {
		writeFile(t, filepath.Join(dir, "config.txt"), "name: shop\nkey: "+anthropicKey+"\n")
	}, nil)
	if p.branchHead(t) == "" {
		t.Errorf("the push did not land:\n%s", r.out)
	}
}

// TestAKeyStopsThePushWhateverTheScopeCheck is a key in a file under a plan type whose scope
// check passes every commit, and under one whose scope check finds a file outside the plan:
// both runs end push_key_found, and no scope check runs.
func TestAKeyStopsThePushWhateverTheScopeCheck(t *testing.T) {
	for _, start := range []string{"exit 0", "exit 1"} {
		t.Run(start, func(t *testing.T) {
			docker, log := scopeDocker(t, start, "src/app.go: outside the plan\n")
			p := scopedRepo(t, docker)
			r := p.run(t, func(dir string) {
				leavesApp(t)(dir)
				writeFile(t, filepath.Join(dir, "key.txt"), anthropicKey+"\n")
			}, nil)
			p.wantsNoPush(t, r, contracts.EndCodePushKeyFound, "qory run: Remove the Anthropic key from key.txt, line 1, in commit ")
			if got := checkLog(t, log); got != "" {
				t.Errorf("a scope check ran:\n%s", got)
			}
			lacksValue(t, r, anthropicKey)
		})
	}
}

// TestAKeyInTheNameOfAFileStopsThePush is an empty file whose name has a key: the run ends
// push_key_found, and the line names the file with the key masked.
func TestAKeyInTheNameOfAFileStopsThePush(t *testing.T) {
	p := newPushRepo(t, "write")
	r := p.run(t, func(dir string) {
		writeFile(t, filepath.Join(dir, anthropicKey+".txt"), "")
	}, nil)
	head := gitOut(t, p.h.dir, "rev-parse", "HEAD")
	p.wantsNoPush(t, r, contracts.EndCodePushKeyFound,
		"qory run: Remove the Anthropic key from the name of ***.txt, in commit "+head[:12]+". qory pushes no commit that contains a key.\n")
	lacksValue(t, r, anthropicKey)
}

// TestAPrivateKeyStopsThePush is the first line of a PEM private key in an added file: the
// run ends push_key_found.
func TestAPrivateKeyStopsThePush(t *testing.T) {
	p := newPushRepo(t, "write")
	r := p.run(t, func(dir string) {
		writeFile(t, filepath.Join(dir, "id_example"), "-----BEGIN OPENSSH PRIVATE KEY-----\nexample\n-----END OPENSSH PRIVATE KEY-----\n")
	}, nil)
	p.wantsNoPush(t, r, contracts.EndCodePushKeyFound, "qory run: Remove the private key from id_example, line 1, in commit ")
}

// TestMoreCommitsThanTheKeyCheckReadsStopThePush is a session that makes 501 commits: the
// run ends push_key_found, since qory checks at most 500.
func TestMoreCommitsThanTheKeyCheckReadsStopThePush(t *testing.T) {
	p := newPushRepo(t, "write")
	r := p.run(t, func(dir string) {
		var stream strings.Builder
		ref := gitOut(t, dir, "symbolic-ref", "HEAD")
		for i := range 501 {
			fmt.Fprintf(&stream, "commit %s\ncommitter Agent <agent@example.com> 0 +0000\ndata 1\nn\n", ref)
			if i == 0 {
				fmt.Fprintf(&stream, "from %s\n", gitHead(t, dir))
			}
			fmt.Fprintf(&stream, "M 644 inline n.txt\ndata %d\n%d\n\n", len(fmt.Sprint(i))+1, i)
		}
		c := exec.Command("git", "fast-import", "--quiet")
		c.Dir, c.Stdin = dir, strings.NewReader(stream.String())
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git fast-import: %v\n%s", err, out)
		}
		gitOut(t, dir, "reset", "--quiet", "--hard")
	}, nil)
	p.wantsNoPush(t, r, contracts.EndCodePushKeyFound,
		"qory run: Make at most 500 commits since commit "+p.first[:12]+". qory pushes no commit it cannot check for keys.\n")
}

// lacksObject fails the test when the forge's acme/site has the object id.
func lacksObject(t *testing.T, p *pushRepo, id string) {
	t.Helper()
	c := exec.Command("git", "cat-file", "-e", id)
	c.Dir = p.bare
	if c.Run() == nil {
		t.Errorf("the forge has the object %s", id)
	}
}

// commitsKeyThird is a session that makes two commits, a third that adds key.txt with a key, and
// a fourth that removes it. It sets clean to the second commit, and refused to the third and the
// blob of key.txt.
func commitsKeyThird(t *testing.T, clean *string, refused *[2]string) func(string) {
	return func(dir string) {
		for _, name := range []string{"one.txt", "two.txt"} {
			writeFile(t, filepath.Join(dir, name), name+"\n")
			commitAll(t, dir, "Add "+name)
		}
		*clean = gitHead(t, dir)
		writeFile(t, filepath.Join(dir, "key.txt"), anthropicKey+"\n")
		commitAll(t, dir, "Add a key")
		*refused = [2]string{gitHead(t, dir), gitOut(t, dir, "rev-parse", "HEAD:key.txt")}
		writeFile(t, filepath.Join(dir, "key.txt"), "none\n")
		commitAll(t, dir, "Remove the key")
	}
}

// TestTheCommitsBeforeAKeyArePushed is a session whose third commit has a key: the branch and
// the report of the push are at the second commit, and the forge has no object of the third. The
// run ends push_key_found, or timeout after a session that hit the run's time limit.
func TestTheCommitsBeforeAKeyArePushed(t *testing.T) {
	timedOut := func() (*session.Result, error) {
		return &session.Result{State: event.StateCancelled, TimedOut: true, ExitCode: 124}, nil
	}
	for name, c := range map[string]struct {
		result     func() (*session.Result, error)
		state, why string
		code       int
	}{
		"succeeded": {nil, event.StateFailed, string(contracts.EndCodePushKeyFound), 1},
		"timed out": {timedOut, event.StateCancelled, event.ReasonTimeout, 124},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPushRepo(t, "write")
			var clean string
			var refused [2]string
			r := p.run(t, commitsKeyThird(t, &clean, &refused), c.result)
			r.wantsClose(t, c.state, c.code)
			r.wantsReason(t, c.why)
			wants(t, r.out, "qory run: Remove the Anthropic key from key.txt, line 1, in commit "+refused[0][:12]+". qory pushes no commit that contains a key.\n")
			if got := p.branchHead(t); got != clean {
				t.Errorf("the branch is at %q, want %s\n%s", got, clean, r.log())
			}
			if len(p.api.recorded) != 1 || !strings.Contains(p.api.recorded[0], clean) {
				t.Errorf("the reports of the push are %q, want one with %s", p.api.recorded, clean)
			}
			lacksObject(t, p, refused[0])
			lacksObject(t, p, refused[1])
			lacksValue(t, r, anthropicKey)
		})
	}
}

// TestACommitThatChangesQoryBeforeAKeyPushesNothing is a session whose first commit adds a file
// under .qory/ and whose second has a key: nothing is pushed, since the first commit on the
// branch would stop each later run of the work item.
func TestACommitThatChangesQoryBeforeAKeyPushesNothing(t *testing.T) {
	p := newPushRepo(t, "write")
	r := p.run(t, func(dir string) {
		writeFile(t, filepath.Join(dir, ".qory", "note.md"), "note\n")
		gitOut(t, dir, "add", "-f", ".qory/note.md")
		commitAll(t, dir, "Add a note")
		if gitOut(t, dir, "ls-tree", "HEAD", "--", ".qory") == "" {
			t.Error("the first commit has no .qory")
		}
		writeFile(t, filepath.Join(dir, "key.txt"), anthropicKey+"\n")
		commitAll(t, dir, "Add a key")
	}, nil)
	p.wantsNoPush(t, r, contracts.EndCodePushKeyFound, "qory run: Remove the Anthropic key from key.txt, line 1, in commit ")
}

// TestAKeyInTheFirstCommitPushesNothing is a session whose first commit has a key and whose
// second has none: nothing is pushed.
func TestAKeyInTheFirstCommitPushesNothing(t *testing.T) {
	p := newPushRepo(t, "write")
	r := p.run(t, func(dir string) {
		writeFile(t, filepath.Join(dir, "key.txt"), anthropicKey+"\n")
		commitAll(t, dir, "Add a key")
		writeFile(t, filepath.Join(dir, "one.txt"), "one\n")
		commitAll(t, dir, "Add one.txt")
	}, nil)
	p.wantsNoPush(t, r, contracts.EndCodePushKeyFound, "qory run: Remove the Anthropic key from key.txt, line 1, in commit ")
}

// TestTheCommitsBeforeAKeyPassTheScopeCheck is a session whose third commit has a key, under a
// scope check that fails the commits before it: the check runs once, at the second commit,
// nothing is pushed, and the step's log has why.
func TestTheCommitsBeforeAKeyPassTheScopeCheck(t *testing.T) {
	docker, log := scopeDocker(t, "exit 1", "one.txt: outside the plan\n")
	p := scopedRepo(t, docker)
	var clean string
	var refused [2]string
	r := p.run(t, commitsKeyThird(t, &clean, &refused), nil)
	p.wantsNoPush(t, r, contracts.EndCodePushKeyFound, "qory run: Remove the Anthropic key from key.txt, line 1, in commit ")
	if got := strings.Count(checkLog(t, log), " --base "+p.first+" "); got != 1 {
		t.Errorf("%d scope checks ran, want 1", got)
	}
	wants(t, r.log(), "qory run: The commits do not pass the scope check of the session's plan, so qory pushed nothing.")
	wants(t, r.log(), " to "+clean[:12]+".")
}

// TestTheCommitsBeforeAKeyArePushedInEveryRepository is a run with the folder of a listed change
// request: the third commit of the working folder and the second of the folder have a key. Each
// branch gets the commits before its key.
func TestTheCommitsBeforeAKeyArePushedInEveryRepository(t *testing.T) {
	p := newPushRepo(t, "write")
	personBranch(t, p, "main", "pr-35", "b.txt", "b\n")
	p.change = listing(map[string]any{"ref": "#35", "write_path": "pr-35", "why": "named"})
	var clean, second string
	var refused [2]string
	r := p.run(t, func(dir string) {
		matches, _ := filepath.Glob(filepath.Join(dir, ".qory", "change-requests", "*"))
		if len(matches) != 1 {
			t.Fatalf("the change request folders are %v", matches)
		}
		writeFile(t, filepath.Join(matches[0], "page.md"), "two\n")
		commitAll(t, matches[0], "Add a page")
		second = gitHead(t, matches[0])
		writeFile(t, filepath.Join(matches[0], "key.txt"), anthropicKey+"\n")
		commitsKeyThird(t, &clean, &refused)(dir)
	}, nil)
	r.wantsReason(t, string(contracts.EndCodePushKeyFound))
	if got := p.branchHead(t); got != clean {
		t.Errorf("the branch is at %q, want %s\n%s", got, clean, r.log())
	}
	if got := forgeHead(t, p, "pr-35"); got != second {
		t.Errorf("pr-35 is at %s, want %s\n%s", got, second, r.log())
	}
	lacksObject(t, p, refused[1])
}

// TestTheCommitsBeforeAKeyGoBesideABranchThatMoved is a session on a person's branch that moved
// while it ran, with a key in its third commit: qory merges nothing, since HEAD has the key, and
// pushes the commits before it to the fallback branch.
func TestTheCommitsBeforeAKeyGoBesideABranchThatMoved(t *testing.T) {
	p := newPushRepo(t, "write")
	personBranch(t, p, "main", "pr-34", "person.txt", "one\n")
	p.change = listing(map[string]any{"ref": "#34", "write_path": "pr-34", "why": "source"})
	var clean, moved string
	var refused [2]string
	r := p.run(t, func(dir string) {
		moved = personBranch(t, p, "pr-34", "pr-34", "person.txt", "two\n")
		commitsKeyThird(t, &clean, &refused)(dir)
	}, nil)
	r.wantsReason(t, string(contracts.EndCodePushKeyFound))
	wants(t, r.log(), "qory run: Merge pr-34 by hand: it has new commits.\n  The run's commits before the refused one are on qory/"+workItem+".")
	if got := forgeHead(t, p, "pr-34"); got != moved {
		t.Errorf("pr-34 is at %s, want the person's %s", got, moved)
	}
	if got := p.branchHead(t); got != clean {
		t.Errorf("the fallback is at %q, want %s\n%s", got, clean, r.log())
	}
	lacksObject(t, p, refused[0])
	lacksObject(t, p, refused[1])
}

// TestTheCommitsBeforeAKeyArePushedWithNoMerge is a shared run whose base moved before its
// session, whose third commit has a key: the commit step pushes the commits before it and
// fails, and no merge or push step follows.
func TestTheCommitsBeforeAKeyArePushedWithNoMerge(t *testing.T) {
	p, _ := mergeRepo(t)
	var clean string
	var refused [2]string
	r := p.run(t, func(dir string) {
		moveMain(t, p, map[string]string{"base.txt": "base\n"})
		commitsKeyThird(t, &clean, &refused)(dir)
	}, numbered())
	r.wantsReason(t, string(contracts.EndCodePushKeyFound))
	if got := hostSteps(r); len(got) == 0 || got[len(got)-1] != "commit failed 1" {
		t.Errorf("the steps are %q, want a failed commit step last", got)
	}
	wants(t, stepLog(r, event.StepCommit, ""), "qory run: pushed qory/"+workItem+" to acme/site at "+clean[:12]+"\n")
	if got := p.branchHead(t); got != clean {
		t.Errorf("the branch is at %q, want %s\n%s", got, clean, r.out)
	}
	lacksObject(t, p, refused[1])
}

// siteURL is the value of an ordinary variable of a run.
const siteURL = "https://shop.example.com"

// fromEnv gives the next run of p the variable name with --env.
func fromEnv(t *testing.T, p *pushRepo, name, value string) {
	t.Helper()
	t.Setenv(name, value)
	p.flags = append(p.flags, "--env", name)
}

// fromTheServer adds the variable name to the masker of the next run of p, as Forager's
// session adds the variables of the run answer.
func fromTheServer(_ *testing.T, p *pushRepo, name, value string) {
	p.onOpen = func(spec session.OpenSpec) { spec.Masker.AddVariable(name, []byte(value)) }
}

// TestAnOrdinaryVariableInAFileIsPushed is a test file with the address of
// NEXT_PUBLIC_SITE_URL, a variable of --env and one of the run's server: the push lands, and
// the address in a line that qory prints is ***.
func TestAnOrdinaryVariableInAFileIsPushed(t *testing.T) {
	for name, set := range map[string]func(t *testing.T, p *pushRepo, name, value string){"--env": fromEnv, "the server": fromTheServer} {
		t.Run(name, func(t *testing.T) {
			p := newPushRepo(t, "write")
			set(t, p, "NEXT_PUBLIC_SITE_URL", siteURL)
			r := p.run(t, func(dir string) {
				writeFile(t, filepath.Join(dir, "site.test.js"), "expect(url).toBe('"+siteURL+"')\n")
			}, nil)
			r.wantsClose(t, event.StateSucceeded, 0)
			if p.branchHead(t) == "" {
				t.Errorf("the push did not land:\n%s", r.out)
			}
			if got := secretmask.Default().Replace("see " + siteURL); got != "see ***" {
				t.Errorf("a line with the address prints as %q", got)
			}
			lacksValue(t, r, siteURL)
		})
	}
}

// TestATellingVariableInAFileStopsThePush is a test file with the value of SHOP_API_KEY, a
// variable of --env and one of the run's server: the run ends push_key_found with the file
// and the line, never the value.
func TestATellingVariableInAFileStopsThePush(t *testing.T) {
	const value = "example-shop-value-4821"
	for name, set := range map[string]func(t *testing.T, p *pushRepo, name, value string){"--env": fromEnv, "the server": fromTheServer} {
		t.Run(name, func(t *testing.T) {
			p := newPushRepo(t, "write")
			set(t, p, "SHOP_API_KEY", value)
			r := p.run(t, func(dir string) {
				writeFile(t, filepath.Join(dir, "shop.test.js"), "\nconst key = '"+value+"'\n")
			}, nil)
			head := gitOut(t, p.h.dir, "rev-parse", "HEAD")
			p.wantsNoPush(t, r, contracts.EndCodePushKeyFound,
				"qory run: Remove the secret of this run from shop.test.js, line 2, in commit "+head[:12]+". qory pushes no commit that contains a key.\n")
			lacksValue(t, r, value)
		})
	}
}

// TestASecretWithAnOrdinaryVariablesValueStopsThePush is an address that is the value of
// NEXT_PUBLIC_SITE_URL and a secret of the run: the run ends push_key_found with the file and
// the line, never the address.
func TestASecretWithAnOrdinaryVariablesValueStopsThePush(t *testing.T) {
	p := newPushRepo(t, "write")
	fromEnv(t, p, "NEXT_PUBLIC_SITE_URL", siteURL)
	p.mask = siteURL
	r := p.run(t, func(dir string) {
		writeFile(t, filepath.Join(dir, "site.test.js"), "expect(url).toBe('"+siteURL+"')\n")
	}, nil)
	head := gitOut(t, p.h.dir, "rev-parse", "HEAD")
	p.wantsNoPush(t, r, contracts.EndCodePushKeyFound,
		"qory run: Remove the secret of this run from site.test.js, line 1, in commit "+head[:12]+". qory pushes no commit that contains a key.\n")
	lacksValue(t, r, siteURL)
}

// TestALineOfASessionSecretStopsThePush is a session secret of several lines, in the run's
// masker as Forager adds it, that the session writes into a file: whole, or one line of it,
// indented or with CRLF. The run ends push_key_found. A line that other files have too passes.
func TestALineOfASessionSecretStopsThePush(t *testing.T) {
	const first, second = "ExampleLine1ExampleLine1ExampleLine1", "ExampleLine2ExampleLine2ExampleLine2"
	const secret = "# The example codes\n" + first + "\n" + second + "\n"
	for name, c := range map[string]struct {
		text string
		line int
	}{
		"whole":      {secret, 2},
		"one line":   {"codes:\n  - " + second + "\n", 2},
		"with CRLF":  {"codes\r\n" + first + "\r\n", 2},
		"other text": {"# The example codes\n", 0},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPushRepo(t, "write")
			p.onOpen = func(spec session.OpenSpec) {
				for _, v := range []string{secret, strings.TrimRight(secret, "\r\n")} {
					if err := spec.Masker.AddSecret([]byte(v)); err != nil {
						t.Error(err)
					}
				}
			}
			r := p.run(t, func(dir string) { writeFile(t, filepath.Join(dir, "notes.txt"), c.text) }, nil)
			if c.line == 0 {
				if p.branchHead(t) == "" {
					t.Errorf("the push did not land:\n%s", r.out)
				}
				return
			}
			p.wantsNoPush(t, r, contracts.EndCodePushKeyFound, fmt.Sprintf("qory run: Remove the secret of this run from notes.txt, line %d, in commit ", c.line))
			lacksValue(t, r, first)
			lacksValue(t, r, second)
		})
	}
}
