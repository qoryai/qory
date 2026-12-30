package cmd_test

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/hookrun"
)

// reviewServer calls the MCP server qory_review of a limited Codex session with the
// arguments that the session's config.toml has.
type reviewServer struct{ args []string }

// reviewServerOf is the server of the config.toml that spec mounts.
func reviewServerOf(t *testing.T, spec session.SessionSpec) reviewServer {
	t.Helper()
	var config struct {
		Servers map[string]struct {
			Command string
			Args    []string
		} `toml:"mcp_servers"`
	}
	if _, err := toml.Decode(sawGuard(t, spec).config, &config); err != nil {
		t.Fatal(err)
	}
	s := config.Servers["qory_review"]
	if s.Command != wall.HelperPath || len(s.Args) == 0 {
		t.Fatalf("the server qory_review is %+v", s)
	}
	return reviewServer{s.Args}
}

// call is the text of the tool on path, and whether the server refused it.
func (s reviewServer) call(t *testing.T, tool, path string) (string, bool) {
	t.Helper()
	return s.callWith(t, tool, map[string]any{"path": path})
}

// readsOn is the note of a read that is cut, with the arguments of the next one.
var readsOn = regexp.MustCompile(`(?m)^\[(?:cut|line \d+ is cut) at \d+ bytes: read on with start_line (\d+)(?: and start_character (\d+))?\]\n\z`)

// readWhole is the text of the file at path, read to its end as the note of each read says,
// with a line break at its end, and whether the server refused it.
func (s reviewServer) readWhole(t *testing.T, path string) (string, bool) {
	t.Helper()
	var whole strings.Builder
	for args := (map[string]any{"path": path}); args != nil; {
		text, refused := s.callWith(t, "read_file", args)
		if refused {
			return text, true
		}
		args = nil
		note := readsOn.FindStringSubmatch(text)
		inLine := note != nil && note[2] != ""
		if note != nil {
			text = strings.TrimSuffix(text, note[0])
			line, _ := strconv.Atoi(note[1])
			args = map[string]any{"path": path, "start_line": line}
		}
		if inLine {
			args["start_character"], _ = strconv.Atoi(note[2])
			text = strings.TrimSuffix(text, "\n")
		}
		for row := range strings.Lines(text) {
			_, row, _ = strings.Cut(row, "\t")
			whole.WriteString(row)
		}
	}
	return whole.String(), false
}

// callWith is [reviewServer.call] with the arguments args.
func (s reviewServer) callWith(t *testing.T, tool string, args map[string]any) (string, bool) {
	t.Helper()
	message, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
	out, err := runIn(t, string(message)+"\n", s.args...)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Result struct {
			Content []struct{ Text string }
			IsError bool
		}
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Result.Content) != 1 {
		t.Fatalf("%s with %v: %v\n%s", tool, args, err, out)
	}
	return got.Result.Content[0].Text, got.Result.IsError
}

// promptedInputs is the path of inputs.json in the prompt of spec.
func promptedInputs(t *testing.T, spec session.SessionSpec) string {
	t.Helper()
	path := regexp.MustCompile(`/\S+/inputs\.json`).FindString(strings.Join(spec.Args, " "))
	if path == "" {
		t.Fatalf("the prompt names no inputs.json: %q", spec.Args)
	}
	return path
}

// namedPaths is every file and folder on this disk that a field of the inputs.json at path
// names, absolute or beside inputs.json, sorted. A field that is a path in the container alone,
// such as one of its home, names none here.
func namedPaths(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var paths []string
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for _, e := range v {
				walk(e)
			}
		case []any:
			for _, e := range v {
				walk(e)
			}
		case string:
			if !strings.Contains(v, "/") {
				return
			}
			if !filepath.IsAbs(v) {
				v = filepath.Join(filepath.Dir(path), v)
			}
			if _, err := os.Lstat(v); err == nil {
				paths = append(paths, v)
			}
		}
	}
	walk(doc)
	slices.Sort(paths)
	return slices.Compact(paths)
}

// readsItsInputs fails the test unless the server of spec's session reads whole inputs.json,
// as the prompt names it, outputs.json beside it, and every file of the session's mounts that
// inputs.json names or that a folder of it has, and refuses what a review does not read. It
// returns the names, below the run's folder, of the files that it read.
func readsItsInputs(t *testing.T, spec session.SessionSpec) []string {
	t.Helper()
	server, inputs := reviewServerOf(t, spec), promptedInputs(t, spec)
	in := filepath.Dir(inputs)
	var read []string
	readFile := func(p string) {
		text, refused := server.readWhole(t, p)
		if refused {
			t.Errorf("a review on Codex does not read %s: %s", p, text)
		} else if data, err := os.ReadFile(p); err != nil || strings.TrimSuffix(text, "\n") != strings.TrimSuffix(string(data), "\n") {
			t.Errorf("a review on Codex reads %d bytes of %s, want its %d: %v", len(text), p, len(data), err)
		}
		rel, _ := filepath.Rel(filepath.Dir(in), p)
		read = append(read, rel)
	}
	readFile(inputs)
	readFile(filepath.Join(in, "outputs.json"))
	mounted := func(p string) bool {
		return slices.ContainsFunc(spec.Mounts, func(m wall.Mount) bool {
			return (m.Target == "" || m.Target == m.Path) && (p == m.Path || strings.HasPrefix(p, m.Path+"/"))
		})
	}
	var unmounted []string
	for _, p := range namedPaths(t, inputs) {
		if !mounted(p) {
			unmounted = append(unmounted, p)
			continue
		}
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if !info.IsDir() {
			readFile(p)
			continue
		}
		if text, refused := server.call(t, "list_directory", p); refused {
			t.Errorf("a review on Codex does not list %s: %s", p, text)
		}
		err = filepath.WalkDir(p, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				readFile(p)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	// The findings of every source are the writing session's. The link is in a folder that the
	// review reads.
	closed, beside := filepath.Join(in, "open-findings.json"), filepath.Join(filepath.Dir(in), "beside.txt")
	link := filepath.Join(in, "start-artifacts", "link")
	for _, p := range []string{closed, beside} {
		if err := os.WriteFile(p, []byte("closed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		defer os.Remove(p)
	}
	if err := os.Symlink(closed, link); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(link)
	for _, p := range []string{closed, beside, link, filepath.Dir(link) + "/../open-findings.json", inputs + "/../open-findings.json"} {
		if text, refused := server.call(t, "read_file", p); !refused {
			t.Errorf("a review on Codex reads %s: %s", p, text)
		}
	}
	// The checkout of the writing session, which start_commits names, is not in the container.
	for _, p := range append(unmounted, in) {
		if text, refused := server.call(t, "list_directory", p); !refused {
			t.Errorf("a review on Codex lists %s: %s", p, text)
		}
	}
	return read
}

// wantsRead fails the test unless read has a file whose path has each of want.
func wantsRead(t *testing.T, read []string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !slices.ContainsFunc(read, func(p string) bool { return strings.Contains(p, w) }) {
			t.Errorf("the inputs name no %s, only %q", w, read)
		}
	}
}

// longInputs is answer, a next session, whose inputs have a text of over 30 KB with characters
// of several bytes, on one line.
func longInputs(answer string) string {
	return strings.Replace(answer, `"work_item":{`, `"work_item":{"description":"`+strings.Repeat("aé€", 6<<10)+`",`, 1)
}

// TestAReviewOnCodexReadsTheFilesOfItsInputs: the review after a writing session reads through
// qory_review what its prompt and its inputs name.
func TestAReviewOnCodexReadsTheFilesOfItsInputs(t *testing.T) {
	t.Cleanup(cmd.SetReadHooks(func(string) ([]compose.Hook, error) { return []compose.Hook{enrichPushHook}, nil }))
	t.Cleanup(cmd.SetHookEnv(func(env []string) int {
		for _, e := range env {
			if path, ok := strings.CutPrefix(e, "QORY_HOOK_NOTES="); ok {
				writeFile(t, path, "Notes.\n")
			}
		}
		return 0
	}))
	var read []string
	joins := 0
	l := &ledger{got: contracts.Findings{Findings: []contracts.Finding{reviewerFinding("f1")}}}
	r, _, _ := reviewRunWith(t, reviewCfg{setup: startsOnCodex, findings: l.get, postFindings: l.post, build: "# Report\n", files: map[string]string{"scripts/notes.sh": "#!/bin/sh\n"},
		joined: func(spec session.SessionSpec) {
			if joins++; joins == 2 {
				if info, err := os.Stat(promptedInputs(t, spec)); err != nil || info.Size() < 30<<10 {
					t.Errorf("inputs.json is no long file: %v, %v", info, err)
				}
				read = readsItsInputs(t, spec)
			}
		}}, longInputs(onCodex(answerFor(2, "review-changes"))))
	r.wantsClose(t, event.StateSucceeded, 0)
	wantsRead(t, read, "in/start-artifacts/index.json", "in/review-session/open-findings.json", "in/hook-notes/", "in/review-session/commit.diff", "in/review-session/suite-result.json", "in/review-session/build-report", "/commit/")
}

// TestAReviewAfterVerifyOnCodexReadsTheFilesOfItsInputs is the same for the review after
// Verify, which also reads the verification, the results of the steps and the record of a hook
// at its start.
func TestAReviewAfterVerifyOnCodexReadsTheFilesOfItsInputs(t *testing.T) {
	// Codex starts a workflow by its skill.
	was := reviewFiles
	t.Cleanup(func() { reviewFiles = was })
	reviewFiles = maps.Clone(was)
	reviewFiles["scripts/start.sh"] = "#!/bin/sh\n"
	start := enrichPushHook
	start.Workflow, start.At, start.PointAt, start.Kind, start.Name, start.Run = "review-changes", "before-review-changes", hookrun.PointStart, "check", "start.sh", []string{"loop/scripts/start.sh"}
	t.Cleanup(cmd.SetReadHooks(func(string) ([]compose.Hook, error) { return []compose.Hook{start}, nil }))
	t.Cleanup(cmd.SetHookEnv(func([]string) int { return 0 }))
	reviewFiles["modules/hello/skills/workflow-hello/SKILL.md"] = "---\nname: workflow-hello\ndescription: Say hello.\n---\n\nSay hello.\n"
	var read []string
	joins := 0
	r, _, _, _, _ := verifyReviewRun(t, &liveLedger{}, verifyReview{
		verification: allMet,
		work: func(p *pushRepo) string {
			startsOnCodex(p)
			// Session 1 runs the start hooks of the workflows of its stage.
			change := p.change
			p.change = func(d map[string]any) {
				change(d)
				d["process"] = verifyProcess
			}
			return verifyWork(t, p, true)
		},
		answers: []string{onCodex(answerFor(2, "review-changes"))},
		joined: func(spec session.SessionSpec) {
			if joins++; joins == 2 {
				read = readsItsInputs(t, spec)
			}
		},
	})
	r.wantsClose(t, event.StateSucceeded, 0)
	wantsRead(t, read, "in/start-artifacts/index.json", "in/start-artifacts/check-criteria", "in/start-hooks/0.json", "in/review-session/verification", "in/review-session/commit.diff", "step-results", "/commit/")
}

// TestAReviewOfTwoChangeRequestsOnCodexReadsTheFilesOfItsInputs is the same for the review of
// two change requests, which also reads the copy and the diff of the second one's folder.
func TestAReviewOfTwoChangeRequestsOnCodexReadsTheFilesOfItsInputs(t *testing.T) {
	withSetsid(t)
	var read []string
	joins := 0
	r, _, _ := reviewRunWith(t, reviewCfg{writes: []int{1}, setup: func(q *pushRepo) {
		personBranch(t, q, "main", "pr-34", "a.txt", "a\n")
		personBranch(t, q, "main", "pr-35", "b.txt", "b\n")
		change := q.change
		q.change = func(d map[string]any) {
			if change != nil {
				change(d)
			}
			listing(map[string]any{"ref": "#34", "write_path": "pr-34", "why": "source"},
				map[string]any{"ref": "#35", "write_path": "pr-35", "why": "named"})(d)
			// A run with a next session is a shared one.
			d["shared_run"] = true
		}
		startsOnCodex(q)
	}, joined: func(spec session.SessionSpec) {
		if joins++; joins == 2 {
			read = readsItsInputs(t, spec)
		}
	}}, onCodex(answerFor(2, "review-changes")))
	r.wantsClose(t, event.StateSucceeded, 0)
	wantsRead(t, read, "commit/a.txt", "commit/b.txt", "in/review-session/commit.diff", "in/review-session/commit-"+cmd.ChangeRequestName("R_1001", "#35"))
}
