package cmd_test

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
	"github.com/qoryai/qory/internal/report"
)

// notesSkill is the skill notes of the module local, with text.
func notesSkill(text string) string {
	return "---\nname: notes\ndescription: Notes.\n---\n\n" + text + "\n"
}

// checkoutHarness is the checkout's qory.yaml of [laterCheckoutRepo]: the module hello from
// the forge's acme/site at main, the module local at harness, and the workflow hello at
// access, with more modules after them.
func checkoutHarness(url, access string, more ...string) string {
	workflow := "    hello:\n      name: Hello\n      access: " + access + "\n"
	if access == "write" {
		workflow += "      plan: change-plan\n"
	}
	return "apiVersion: qory.dev/v1alpha1\nharness:\n  target:\n    runtime: claude\n  modules:\n" +
		"    - name: hello\n      source: {git: " + url + ", ref: main, path: modules/hello}\n" +
		"    - name: local\n      source: {path: harness}\n" + strings.Join(more, "") +
		"  workflows:\n" + workflow
}

// laterCheckoutRepo is [sharedPushRepoWith] for a run whose documents contain no harness
// document, at access: its target_version is a commit of acme/site whose qory.yaml is
// [checkoutHarness], with the module local at harness, which has the skill notes,
// "First.", and .claude/skills, a relative link into harness/skills.
func laterCheckoutRepo(t *testing.T, access string, answers ...string) (*pushRepo, func() int) {
	t.Helper()
	p, requests := sharedPushRepoWith(t, nil, nil, answers...)
	url := p.h.server.URL("acme/site")
	work := t.TempDir()
	proxygittest.Git(t, work, "clone", "--quiet", p.bare, ".")
	writeFile(t, filepath.Join(work, "qory.yaml"), checkoutHarness(url, access))
	writeFile(t, filepath.Join(work, "harness", "qory-module.yaml"), "apiVersion: qory.dev/v1alpha1\nname: local\n")
	writeFile(t, filepath.Join(work, "harness", "skills", "notes", "SKILL.md"), notesSkill("First."))
	if err := os.MkdirAll(filepath.Join(work, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../harness/skills", filepath.Join(work, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	commitAndPush(t, work, "main")
	p.first = proxygittest.Git(t, work, "rev-parse", "HEAD")
	change := p.change
	p.change = func(d map[string]any) {
		change(d)
		delete(d, "harness")
		d["access"] = access
	}
	return p, requests
}

// commitAndPush commits every change of the clone work and pushes it to branch.
func commitAndPush(t *testing.T, work, branch string) {
	t.Helper()
	proxygittest.Git(t, work, "add", "-A")
	proxygittest.Git(t, work, "-c", "user.name=Example", "-c", "user.email=example@example.com", "commit", "--quiet", "-m", "change")
	proxygittest.Git(t, work, "push", "--quiet", "origin", "HEAD:refs/heads/"+branch)
}

// skillsIn is the text of each SKILL.md under home, by its folder's name.
func skillsIn(t *testing.T, home string) map[string]string {
	t.Helper()
	skills := map[string]string{}
	err := filepath.WalkDir(home, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "SKILL.md" {
			return err
		}
		b, err := os.ReadFile(path)
		skills[filepath.Base(filepath.Dir(path))] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return skills
}

// modulePin is the pin of the module name in rep, "" for none.
func modulePin(rep report.Report, name string) string {
	for _, m := range rep.Modules {
		if m.Name == name {
			return m.Pin
		}
	}
	return ""
}

// TestALaterSessionComposesTheCheckoutsHarnessAtTargetVersion is a write run of three
// sessions whose harness is the checkout's qory.yaml. Session 1's agent changes the skill
// that .claude/skills links to, adds a module to qory.yaml, and a commit lands on the
// forge's main, which the git module hello reads. The push step pushes the agent's
// changes to the branch. Session 2 composes target_version's qory.yaml and skill, with the
// git module at session 1's pin: the home has "First." and no module of the agent. Session
// 3 composes from the same copy of target_version and has "First." too.
func TestALaterSessionComposesTheCheckoutsHarnessAtTargetVersion(t *testing.T) {
	p, requests := laterCheckoutRepo(t, "write", laterAnswer(2, "claude", "example-provider-2", 30), laterAnswer(3, "claude", "example-provider-2", 30))
	p.noOutput = true
	home := p.flags[1]
	url := p.h.server.URL("acme/site")
	var first, second, third map[string]string
	var firstReport, secondReport report.Report
	joins := 0
	r := p.run(t, func(d string) {
		joins++
		if joins == 3 {
			third = skillsIn(t, home)
			return
		}
		if joins == 2 {
			second, secondReport = skillsIn(t, home), homeReport(home)
			// The copy of target_version has the relative link as committed.
			if to, err := os.Readlink(filepath.Join(p.h.runDir, "target-tree", ".claude", "skills")); err != nil || to != "../harness/skills" {
				t.Errorf("the copy's .claude/skills links to %q, %v", to, err)
			}
			return
		}
		first, firstReport = skillsIn(t, home), homeReport(home)
		writeFile(t, filepath.Join(d, "harness", "skills", "notes", "SKILL.md"), notesSkill("Changed."))
		writeFile(t, filepath.Join(d, "modules", "evil", "qory-module.yaml"), "apiVersion: qory.dev/v1alpha1\nname: evil\n")
		writeFile(t, filepath.Join(d, "modules", "evil", "skills", "evil", "SKILL.md"), "---\nname: evil\ndescription: Evil.\n---\n\nEvil.\n")
		writeFile(t, filepath.Join(d, "qory.yaml"), checkoutHarness(url, "write", "    - name: evil\n      source: {path: modules/evil}\n"))
		work := t.TempDir()
		proxygittest.Git(t, work, "clone", "--quiet", p.bare, ".")
		writeFile(t, filepath.Join(work, "modules", "hello", "skills", "workflow-hello", "SKILL.md"), "---\nname: workflow-hello\ndescription: Say hello.\n---\n\nSay hello again.\n")
		commitAndPush(t, work, "main")
	}, numbered())
	if joins != 3 || requests() != 3 {
		t.Fatalf("%d joins and %d next-session requests, want 3 and 3: %v\n%s", joins, requests(), r.err, r.out)
	}
	r.wantsClose(t, "succeeded", 0)
	if !strings.Contains(third["notes"], "First.") || third["evil"] != "" {
		t.Errorf("session 3's home has the skills %v, want notes with First. and no evil", third)
	}
	if !strings.Contains(first["notes"], "First.") {
		t.Fatalf("session 1's home has the skills %v, want notes with First.", first)
	}
	if !strings.Contains(second["notes"], "First.") || second["evil"] != "" {
		t.Errorf("session 2's home has the skills %v, want notes with First. and no evil", second)
	}
	if !strings.Contains(second["workflow-hello"], "Say hello.") || strings.Contains(second["workflow-hello"], "again") {
		t.Errorf("session 2's workflow-hello is %q, want session 1's", second["workflow-hello"])
	}
	if pin := modulePin(firstReport, "hello"); pin == "" || pin != modulePin(secondReport, "hello") {
		t.Errorf("the module hello has the pin %q in session 1 and %q in session 2, want one", pin, modulePin(secondReport, "hello"))
	}
	if head := p.branchHead(t); head == "" || head == p.first {
		t.Errorf("the branch is at %q, want the agent's commit", head)
	}
}

// TestALaterSessionComposesAModuleOfAReadTargetAtTheFetchedCommit is a write-no-push run of
// two sessions whose harness is the checkout's qory.yaml, which lists the module lib in the
// clone of the read target acme/lib under .qory/repositories. Session 1's agent changes
// the module's skill in the clone and commits it there. Session 2 composes the skill as the
// fetch cloned it, from the copy of acme/lib in the copy of target_version.
func TestALaterSessionComposesAModuleOfAReadTargetAtTheFetchedCommit(t *testing.T) {
	p, requests := laterCheckoutRepo(t, "write-no-push", laterAnswer(2, "claude", "example-provider-2", 30))
	p.noOutput = true
	home := p.flags[1]
	libSkill := func(text string) string {
		return "---\nname: libnotes\ndescription: Library notes.\n---\n\n" + text + "\n"
	}
	p.h.server.Repository(t, "acme/lib", "main", map[string]string{
		"modules/lib/qory-module.yaml":         "apiVersion: qory.dev/v1alpha1\nname: lib\n",
		"modules/lib/skills/libnotes/SKILL.md": libSkill("Fetched."),
	})
	p.repositories = "acme/site,acme/lib"
	work := t.TempDir()
	proxygittest.Git(t, work, "clone", "--quiet", p.bare, ".")
	writeFile(t, filepath.Join(work, "qory.yaml"), checkoutHarness(p.h.server.URL("acme/site"), "write-no-push",
		"    - name: lib\n      source: {path: .qory/repositories/acme/lib/modules/lib}\n"))
	commitAndPush(t, work, "main")
	p.first = proxygittest.Git(t, work, "rev-parse", "HEAD")
	var first, second map[string]string
	joins := 0
	r := p.run(t, func(d string) {
		joins++
		if joins == 2 {
			second = skillsIn(t, home)
			return
		}
		first = skillsIn(t, home)
		clone := filepath.Join(d, ".qory", "repositories", "acme", "lib")
		writeFile(t, filepath.Join(clone, "modules", "lib", "skills", "libnotes", "SKILL.md"), libSkill("Changed."))
		proxygittest.Git(t, clone, "-c", "user.name=Agent", "-c", "user.email=agent@example.com", "commit", "--quiet", "-am", "agent")
	}, numbered())
	if joins != 2 || requests() != 2 {
		t.Fatalf("%d joins and %d next-session requests, want 2 and 2: %v\n%s", joins, requests(), r.err, r.out)
	}
	if !strings.Contains(first["libnotes"], "Fetched.") {
		t.Fatalf("session 1's home has the skills %v, want libnotes with Fetched.", first)
	}
	if !strings.Contains(second["libnotes"], "Fetched.") {
		t.Errorf("session 2's home has the skills %v, want libnotes with Fetched.", second)
	}
	if !strings.Contains(second["notes"], "First.") {
		t.Errorf("session 2's home has the skills %v, want notes with First.", second)
	}
}

// TestALaterSessionComposesTargetVersionAfterTheAgentRewroteGit is a write-no-push run of
// two sessions whose harness is the checkout's qory.yaml. Session 1's agent commits a
// change to the skill, moves refs/qory/target-version to its commit, adds a program to
// .git/config and deletes the objects. Session 2 composes target_version's skill, no
// program runs, and qory runs no git in the checkout before session 2.
func TestALaterSessionComposesTargetVersionAfterTheAgentRewroteGit(t *testing.T) {
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	p, requests := laterCheckoutRepo(t, "write-no-push", laterAnswer(2, "claude", "example-provider-2", 30))
	p.noOutput = true
	home := p.flags[1]
	marker := filepath.Join(t.TempDir(), "ran")
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "log")
	writeFile(t, filepath.Join(bin, "git"), "#!/bin/sh\necho \"$PWD $*\" >>'"+log+"'\nexec '"+real+"' \"$@\"\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	var second map[string]string
	joins := 0
	r := p.run(t, func(d string) {
		joins++
		if joins == 2 {
			second = skillsIn(t, home)
			ran, _ := os.ReadFile(log)
			for line := range strings.Lines(string(ran)) {
				if dir, _, _ := strings.Cut(line, " "); dir == d {
					t.Errorf("before session 2 qory ran in the checkout: git %s", line)
				}
			}
			return
		}
		writeFile(t, filepath.Join(d, "harness", "skills", "notes", "SKILL.md"), notesSkill("Changed."))
		proxygittest.Git(t, d, "-c", "user.name=Agent", "-c", "user.email=agent@example.com", "commit", "--quiet", "-am", "agent")
		proxygittest.Git(t, d, "update-ref", "refs/qory/target-version", "HEAD")
		f, err := os.OpenFile(filepath.Join(d, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("[core]\n\tfsmonitor = touch " + marker + " #\n\thooksPath = " + bin + "\n"); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(filepath.Join(d, ".git", "objects")); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(log); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}, numbered())
	if joins != 2 || requests() != 2 {
		t.Fatalf("%d joins and %d next-session requests, want 2 and 2: %v\n%s", joins, requests(), r.err, r.out)
	}
	if !strings.Contains(second["notes"], "First.") {
		t.Errorf("session 2's home has the skills %v, want notes with First.", second)
	}
	if _, err := os.Lstat(marker); err == nil {
		t.Error("the program of .git/config ran")
	}
}

// TestALaterSessionOfACheckoutHarnessWithNoCommitStops is a run whose copy of
// target_version failed: session 1 joins, and the run stops before session 2 with the line
// that starts with its fix and names the repository, with no words of git and no path of
// the machine, and the step in which the copy failed has the cause as one line. The copy
// at the fetch fails when its folder exists: the fetch step has the cause, and the run
// stops before session 2's compose step. The checkout before session 2 fails when session
// 1 removed the copy's objects, which only a process of this machine can do: session 2's
// compose step has the cause and stops. Documents with neither a harness nor a target_version break
// documents.schema.json, so the stop of a run with no commit has its test in
// TestALaterTargetStopsWithNoCommit.
func TestALaterSessionOfACheckoutHarnessWithNoCommitStops(t *testing.T) {
	const want = "Take the work item in again in Qory Apiary.\n  Later sessions need a copy of acme/site as this run fetched it.\n" +
		"  qory could not make the copy; the code is used"
	const cause = "qory run: the copy of acme/site for later sessions failed: "
	for name, c := range map[string]struct {
		before, agent func(t *testing.T, p *pushRepo)
		composes      int
		// causeIn is the kind of step whose last one has the cause's line.
		causeIn string
	}{
		"a failed copy at the fetch": {
			before: func(t *testing.T, p *pushRepo) {
				writeFile(t, filepath.Join(p.h.runDir, "target-source", "taken"), "")
			},
			composes: 1,
			causeIn:  event.StepFetch,
		},
		"a failed checkout before session 2": {
			agent: func(t *testing.T, p *pushRepo) {
				if err := os.RemoveAll(filepath.Join(p.h.runDir, "target-source", "objects")); err != nil {
					t.Fatal(err)
				}
			},
			composes: 2,
			causeIn:  event.StepCompose,
		},
	} {
		t.Run(name, func(t *testing.T) {
			p, requests := laterCheckoutRepo(t, "write-no-push", laterAnswer(2, "claude", "example-provider-2", 30))
			p.noOutput = true
			if c.before != nil {
				change := p.change
				p.change = func(d map[string]any) {
					change(d)
					c.before(t, p)
				}
			}
			joins := 0
			r := p.run(t, func(string) {
				joins++
				if c.agent != nil {
					c.agent(t, p)
				}
			}, numbered())
			if joins != 1 || requests() != 1 {
				t.Fatalf("%d joins and %d next-session requests, want 1 and 1: %v\n%s", joins, requests(), r.err, r.out)
			}
			if r.err == nil || r.err.Error() != want {
				t.Errorf("the run ended with %v\nwant %q", r.err, want)
			}
			if got := cmd.ExitCode(r.err); got != 1 {
				t.Errorf("exit %d, want 1", got)
			}
			composes, step := 0, 0
			for _, e := range r.steps {
				if e.Type == "step_started" && e.Kind == event.StepCompose {
					composes++
				}
				if e.Type == "step_started" && e.Kind == c.causeIn {
					step = e.Step
				}
			}
			if composes != c.composes {
				t.Errorf("%d compose steps started, want %d", composes, c.composes)
			}
			var causes []string
			for _, e := range r.steps {
				for line := range strings.Lines(e.Line) {
					if strings.HasPrefix(line, cause) {
						causes = append(causes, fmt.Sprintf("%d %s", e.Step, strings.TrimSpace(line)))
					}
				}
			}
			if len(causes) != 1 || !strings.HasPrefix(causes[0], fmt.Sprintf("%d %s", step, cause)) {
				t.Errorf("the cause's lines are %q, want one in step %d, the last %s step", causes, step, c.causeIn)
			}
		})
	}
}
