package cmd

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/forager/link"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/pushcheck"
	"github.com/qoryai/qory/internal/runtemp"
)

// recordSocketDirs is the pattern of the folders of Forager's record sockets, which no
// walled run mounts. Forager keeps the pattern internal: see dirPrefix and Dirs in
// session/internal/socket/socket.go of the Forager module.
var recordSocketDirs = filepath.Join(os.TempDir(), "qory-run-*")

// TestARunCodesInputsFolderIsNoneOfForagersFolders checks the folder that the inputs of a
// run from a run code are written to: its path, as made and with links
// resolved, matches none of the patterns of the temporary folders Forager reserves,
// regardless of case, as Forager compares them, so the wall mounts the inputs.
func TestARunCodesInputsFolderIsNoneOfForagersFolders(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	in, remove, err := (&codeRun{}).inputsDir()
	t.Cleanup(remove)
	if err != nil {
		t.Fatal(err)
	}
	top := filepath.Dir(in)
	paths := []string{filepath.Join(os.TempDir(), filepath.Base(top)), top}
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	reserved := []string{
		wall.TempDirs(),
		filepath.Join(os.TempDir(), link.ToolDirPrefix+"*"),
		filepath.Join(os.TempDir(), link.LinkDirPrefix+"*"),
		recordSocketDirs,
	}
	for _, pattern := range reserved {
		patterns := []string{pattern, filepath.Join(tmp, strings.TrimPrefix(pattern, os.TempDir()))}
		for _, p := range patterns {
			for _, path := range paths {
				matched, err := filepath.Match(strings.ToLower(p), strings.ToLower(path))
				if err != nil {
					t.Fatal(err)
				}
				if matched {
					t.Errorf("the inputs folder %s matches %s, a pattern of Forager's folders", path, p)
				}
			}
		}
	}
}

// TestTheInputsFolderIsInTheCacheFolder makes the inputs folder with TMPDIR set to a new
// folder: in/ is in a qory-inputs- folder of [runtemp.Dir], with the step clones' folder
// beside it, TMPDIR stays empty, and the removal removes the qory-inputs- folder.
func TestTheInputsFolderIsInTheCacheFolder(t *testing.T) {
	home, tmp := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("TMPDIR", tmp)
	in, remove, err := (&codeRun{}).inputsDir()
	if err != nil {
		remove()
		t.Fatal(err)
	}
	dir, err := runtemp.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	top := filepath.Dir(in)
	if filepath.Dir(top) != dir || !strings.HasPrefix(filepath.Base(top), "qory-inputs-") {
		t.Errorf("in/ is %s, want it in a qory-inputs- folder of %s", in, dir)
	}
	if clones := stepClonesFolder(top); filepath.Dir(clones) != top {
		t.Errorf("the step clones' folder is %s, want it in %s", clones, top)
	}
	if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 {
		t.Errorf("TMPDIR has %v, %v, want nothing", entries, err)
	}
	remove()
	if _, err := os.Lstat(top); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s is still there after the removal: %v", top, err)
	}
}

// TestTheInputsGetTheMemberQory is inputs.json as qory writes it: the inputs as they came,
// then the member qory with the run's id, harness_extensions, the report's extensions, or {}
// for none, commands, the commands that are set, or {} for none, fetch, the modules' fetch
// commands in their order, or [] for none, install, the install line, or "" for none,
// start_commits [] for none, and agent_variables [] for none;
// inputs that are no JSON object are an error.
func TestTheInputsGetTheMemberQory(t *testing.T) {
	const runID = "0192f0c1-7d4e-7a2b-8c3d-4e5f6a7b8c9d"
	ext := map[string]any{"software-factory": map[string]any{"command_limits_minutes": map[string]any{"test": 10}}}
	for _, c := range []struct {
		name, inputs string
		ext          map[string]any
		commands     config.Commands
		fetch        []string
		install      string
		want         string
	}{
		{"members and extensions", "{\"version\": 1,\n \"b\": [2]}\n", ext, config.Commands{}, nil, "", "{\"version\": 1,\n \"b\": [2]," + `"qory":{"run_id":"` + runID + `","harness_extensions":{"software-factory":{"command_limits_minutes":{"test":10}}},"commands":{},"fetch":[],"install":"","start_commits":[],"start_artifacts":"","agent_variables":[],"session_env":"","credential_variables":[],"runtime":"","agent_models":{},"parsers_path":"","code_grammars":""}}` + "\n"},
		{"no extensions", `{"version":1}`, nil, config.Commands{}, nil, "", `{"version":1,"qory":{"run_id":"` + runID + `","harness_extensions":{},"commands":{},"fetch":[],"install":"","start_commits":[],"start_artifacts":"","agent_variables":[],"session_env":"","credential_variables":[],"runtime":"","agent_models":{},"parsers_path":"","code_grammars":""}}` + "\n"},
		{"no member", " { } ", map[string]any{}, config.Commands{}, nil, "", `{ "qory":{"run_id":"` + runID + `","harness_extensions":{},"commands":{},"fetch":[],"install":"","start_commits":[],"start_artifacts":"","agent_variables":[],"session_env":"","credential_variables":[],"runtime":"","agent_models":{},"parsers_path":"","code_grammars":""}}` + "\n"},
		{"commands", `{}`, nil, config.Commands{Install: "npm ci", Test: "npm test"}, nil, "", `{"qory":{"run_id":"` + runID + `","harness_extensions":{},"commands":{"install":"npm ci","test":"npm test"},"fetch":[],"install":"","start_commits":[],"start_artifacts":"","agent_variables":[],"session_env":"","credential_variables":[],"runtime":"","agent_models":{},"parsers_path":"","code_grammars":""}}` + "\n"},
		{"fetch", `{}`, nil, config.Commands{}, []string{"pnpm exec playwright install chromium", "make tools"}, "", `{"qory":{"run_id":"` + runID + `","harness_extensions":{},"commands":{},"fetch":["pnpm exec playwright install chromium","make tools"],"install":"","start_commits":[],"start_artifacts":"","agent_variables":[],"session_env":"","credential_variables":[],"runtime":"","agent_models":{},"parsers_path":"","code_grammars":""}}` + "\n"},
		{"install", `{}`, nil, config.Commands{Install: "pip install -r requirements.txt"}, nil, "pip install -r requirements.txt", `{"qory":{"run_id":"` + runID + `","harness_extensions":{},"commands":{"install":"pip install -r requirements.txt"},"fetch":[],"install":"pip install -r requirements.txt","start_commits":[],"start_artifacts":"","agent_variables":[],"session_env":"","credential_variables":[],"runtime":"","agent_models":{},"parsers_path":"","code_grammars":""}}` + "\n"},
	} {
		got, err := withQoryMember([]byte(c.inputs), qoryInputs{RunID: runID, HarnessExtensions: c.ext, Commands: c.commands, Fetch: c.fetch, Install: c.install})
		if err != nil || string(got) != c.want {
			t.Errorf("%s: %q, %v, want %q", c.name, got, err, c.want)
		}
	}
	for _, inputs := range []string{`[1]`, `"a"`, `{`, ``} {
		if got, err := withQoryMember([]byte(inputs), qoryInputs{}); err == nil {
			t.Errorf("%q: %q, want an error", inputs, got)
		}
	}
}

// TestTheAgentsInputsShowEachHiddenCharacter is inputs.json of a run whose ticket title has
// U+202E and whose comment has U+E0041 as a JSON escape: the file and its bytes have each
// written as <U+XXXX>, and the rest of the inputs and the member qory, whose extension has
// U+202E, as given. The raw bytes, for the push checks, have the inputs as they came.
func TestTheAgentsInputsShowEachHiddenCharacter(t *testing.T) {
	inputs := "{\"ticket\": {\"title\": \"Fix ‮the cart\"},\n \"comments\": [{\"body\": \"ok\\udb40\\udc41\", \"n\": 1.50}]}"
	q := qoryInputs{RunID: "run_1", HarnessExtensions: map[string]any{"x": "a‮b"}}
	qory := `"qory":{"run_id":"run_1","harness_extensions":{"x":"a` + "‮" + `b"},"commands":{},"fetch":[],"install":"","start_commits":[],"start_artifacts":"","agent_variables":[],"session_env":"","credential_variables":[],"runtime":"","agent_models":{},"parsers_path":"","code_grammars":""}}` + "\n"
	path, data, outputs, raw, err := (&codeRun{inputs: []byte(inputs)}).writeInputs(t.TempDir(), q, q)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\"ticket\": {\"title\": \"Fix <U+202E>the cart\"},\n \"comments\": [{\"body\": \"ok<U+E0041>\", \"n\": 1.50}]," + qory
	written, err := os.ReadFile(path)
	if err != nil || string(written) != want || string(data) != want {
		t.Errorf("inputs.json is %q and its bytes %q, want %q (%v)", written, data, want, err)
	}
	if wantRaw := strings.TrimSuffix(inputs, "}") + "," + qory; string(raw) != wantRaw {
		t.Errorf("the raw bytes are %q, want %q", raw, wantRaw)
	}
	home := t.TempDir()
	if _, err := copyInputs(home, data, outputs); err != nil {
		t.Fatal(err)
	}
	if copied, err := os.ReadFile(filepath.Join(home, inputsFile)); err != nil || string(copied) != want {
		t.Errorf("the copy in the home is %q, want %q (%v)", copied, want, err)
	}
}

// TestTheSessionsInputsHaveItsPaths is inputs.json of a session with an outbox and a
// target and a read target in /srv/work, as written by writeInputs with insideInputs of
// two mappings. With the path as it is, as in a run whose image the machine names, the
// file, its bytes and the raw bytes have the same paths. With the checkout at
// /workspace, as in a run whose image is by reference, the file and its bytes have the
// paths below /workspace and the raw bytes, for the push checks, the paths on this
// machine. A path outside the checkout, the folder of the launch snapshot and the file of
// the session's environment, which Forager gives as the session sees it, stay as they are.
func TestTheSessionsInputsHaveItsPaths(t *testing.T) {
	branch := &preparation.WorkBranch{Repositories: []preparation.WorkRepository{
		{Path: "acme/site", Dir: ".", Commit: "1111111111111111111111111111111111111111"},
		{Path: "acme/docs", Dir: ".qory/repositories/acme/docs", Commit: "2222222222222222222222222222222222222222", ReadOnly: true},
	}}
	q := qoryInputs{RunID: "run_1", Outbox: outboxPath("/srv/work"), StartCommits: startCommits(branch, "/srv/work"), StartArtifacts: "/tmp/in/start-artifacts", SessionEnv: "/srv/work/session-env.json"}
	qory := func(work string) string {
		return `"qory":{"run_id":"run_1","harness_extensions":{},"commands":{},"fetch":[],"install":"","outbox":"` + work + `/.qory/outbox",` +
			`"start_commits":[{"path":"` + work + `","commit":"1111111111111111111111111111111111111111"},` +
			`{"path":"` + work + `/.qory/repositories/acme/docs","commit":"2222222222222222222222222222222222222222","read_only":true}],` +
			`"start_artifacts":"/tmp/in/start-artifacts","agent_variables":[],"session_env":"/srv/work/session-env.json","credential_variables":[],"runtime":"","agent_models":{},"parsers_path":"","code_grammars":""}}` + "\n"
	}
	atWorkspace := func(p string) string {
		if p == "/srv/work" || strings.HasPrefix(p, "/srv/work/") {
			return "/workspace" + strings.TrimPrefix(p, "/srv/work")
		}
		return p
	}
	for _, c := range []struct {
		name   string
		inside func(string) string
		agent  string
	}{
		{"by name", func(p string) string { return p }, "/srv/work"},
		{"by reference", atWorkspace, "/workspace"},
	} {
		path, data, _, raw, err := (&codeRun{inputs: []byte(`{"version":1}`)}).writeInputs(t.TempDir(), insideInputs(q, c.inside), q)
		if err != nil {
			t.Fatal(err)
		}
		want := `{"version":1,` + qory(c.agent)
		if written, err := os.ReadFile(path); err != nil || string(written) != want || string(data) != want {
			t.Errorf("%s: inputs.json is %q and its bytes %q, want %q (%v)", c.name, written, data, want, err)
		}
		if wantRaw := `{"version":1,` + qory("/srv/work"); string(raw) != wantRaw {
			t.Errorf("%s: the raw bytes are %q, want %q", c.name, raw, wantRaw)
		}
	}
	if q.Outbox != "/srv/work/.qory/outbox" || q.StartCommits[0].Path != "/srv/work" || q.StartCommits[1].Path != "/srv/work/.qory/repositories/acme/docs" {
		t.Errorf("insideInputs changed its argument: %+v", q)
	}
	if got := insideInputs(qoryInputs{}, atWorkspace); got.Outbox != "" || got.StartCommits != nil {
		t.Errorf("a session with no outbox and no branch: %+v", got)
	}
}

// TestBelowRootSpellsTheFolderFromTheRoot is [belowRoot]: a working folder reached through
// a link is spelled from the checkout's root, a folder below the root keeps its names below
// it, and a folder outside the root stays as it is.
func TestBelowRootSpellsTheFolderFromTheRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "checkout")
	if err := os.MkdirAll(filepath.Join(root, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	for _, c := range []struct{ cwd, want string }{
		{root, root},
		{link, root},
		{filepath.Join(link, "pkg"), filepath.Join(root, "pkg")},
		{outside, outside},
	} {
		if got := belowRoot(root, c.cwd); got != c.want {
			t.Errorf("belowRoot(%s, %s) = %s, want %s", root, c.cwd, got, c.want)
		}
	}
}

// TestInputsHaveNoBranchBaseForARunWithNoBranch is the member branch_base of qory: a run with no
// branch, and a branch with no base, have none; a branch with a base has it as {"commit", "tree"}.
func TestInputsHaveNoBranchBaseForARunWithNoBranch(t *testing.T) {
	for _, c := range []struct {
		name   string
		branch *preparation.WorkBranch
		want   string
	}{
		{"no branch", nil, ``},
		{"no base", &preparation.WorkBranch{}, ``},
		{"a base", &preparation.WorkBranch{Base: &preparation.BranchBase{Commit: "c1", Tree: "t1"}}, `,"branch_base":{"commit":"c1","tree":"t1"}`},
	} {
		got, err := withQoryMember([]byte(`{}`), qoryInputs{StartArtifacts: "a", BranchBase: branchBase(c.branch)})
		if err != nil || !strings.HasSuffix(string(got), `"start_artifacts":"a","agent_variables":[],"session_env":"","credential_variables":[],"runtime":"","agent_models":{},"parsers_path":"","code_grammars":""`+c.want+"}}\n") {
			t.Errorf("%s: %q, %v", c.name, got, err)
		}
	}
}

// TestInputsHaveTheMergeStartOnlyWithOne is the members merge_start and
// unfinished_merge_commits of qory: a run with no branch, and a branch with no merge start, have
// neither; a merge start comes alone or with its list of commits, oldest first.
func TestInputsHaveTheMergeStartOnlyWithOne(t *testing.T) {
	for _, branch := range []*preparation.WorkBranch{nil, {}, {Repositories: []preparation.WorkRepository{{Dir: "."}}}} {
		if start, unfinished := mergeInputs(branch); start != "" || unfinished != nil {
			t.Errorf("%+v: %q, %v, want none", branch, start, unfinished)
		}
	}
	for _, c := range []struct {
		name       string
		start      string
		unfinished []string
		want       string
	}{
		{"none", "", nil, ``},
		{"a start", "s1", nil, `,"merge_start":"s1"`},
		{"a start and its commits", "s1", []string{"c1", "c2"}, `,"merge_start":"s1","unfinished_merge_commits":["c1","c2"]`},
	} {
		got, err := withQoryMember([]byte(`{}`), qoryInputs{StartArtifacts: "a", MergeStart: c.start, UnfinishedMergeCommits: c.unfinished})
		if err != nil || !strings.HasSuffix(string(got), `"start_artifacts":"a","agent_variables":[],"session_env":"","credential_variables":[],"runtime":"","agent_models":{},"parsers_path":"","code_grammars":""`+c.want+"}}\n") {
			t.Errorf("%s: %q, %v", c.name, got, err)
		}
	}
}

// TestTheScopeChecksCheckerGetsTheSessionsInputs is the inputs.json that a session writes after its
// scope checker loaded: the push checks' checker and the scope check's checker both get its path
// and bytes.
func TestTheScopeChecksCheckerGetsTheSessionsInputs(t *testing.T) {
	p := &runPushChecks{checker: &pushcheck.Checker{}}
	p.scope.checker = &pushcheck.Checker{}
	p.setInputs("/in/inputs.json", []byte("{}"))
	for name, c := range map[string]*pushcheck.Checker{"push": p.checker, "scope": p.scope.checker} {
		if c.Inputs != "/in/inputs.json" || string(c.InputsData) != "{}" {
			t.Errorf("the %s checker has %q and %q", name, c.Inputs, c.InputsData)
		}
	}
	none := &runPushChecks{}
	none.setInputs("/in/inputs.json", []byte("{}"))
}

// TestTheInputsAreCheckedBeforeTheRunOpens is the check of a run code's inputs: a member
// qory at the top level stops the run with its line, and so do inputs that are not a JSON
// object, with theirs; a member qory deeper down, or in another case, does not. Each line
// has at most 100 characters.
func TestTheInputsAreCheckedBeforeTheRunOpens(t *testing.T) {
	haveQory, notAnObject := textInputsHaveQory+codeUsed, textInputsNotAnObject+codeUsed
	for inputs, want := range map[string]string{
		`{"version":1,"qory":{}}`: haveQory,
		`{"qory":null}`:           haveQory,
		`{"version":1}`:           "",
		`{"a":{"qory":1}}`:        "",
		`{"Qory":1}`:              "",
		`["qory"]`:                notAnObject,
		`null`:                    notAnObject,
		`"a"`:                     notAnObject,
		``:                        notAnObject,
	} {
		got := ""
		if err := checkInputs([]byte(inputs)); err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("%q: %q, want %q", inputs, got, want)
		}
	}
	for _, line := range []string{haveQory, notAnObject} {
		if len(line) > 100 {
			t.Errorf("%q has %d characters, want at most 100", line, len(line))
		}
	}
}

// TestACopyOfTheInputsOverAFileInTheHomeStops is a home that has inputs.json, or
// outputs.json, when qory writes the copies of the run's inputs: the file stays as it was,
// the other file is not in the home, and the error's first line, at most 100 characters,
// is the fix that names the file, with the home's path and the file on the next line. Any
// other failure of the write has a first line of at most 100 characters too.
func TestACopyOfTheInputsOverAFileInTheHomeStops(t *testing.T) {
	for _, c := range []struct{ there, other string }{{inputsFile, outputsFile}, {outputsFile, inputsFile}} {
		home := t.TempDir()
		path := filepath.Join(home, c.there)
		if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		name, err := copyInputs(home, []byte(`{"qory":{"harness_extensions":{}}}`+"\n"), []byte("[]\n"))
		if err == nil || name != c.there {
			t.Fatalf("the copy over %s in the home returned %q, %v", c.there, name, err)
		}
		if data, _ := os.ReadFile(path); string(data) != "{}\n" {
			t.Errorf("%s in the home is %q, want it as it was", c.there, data)
		}
		if _, err := os.Lstat(filepath.Join(home, c.other)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("with %s in the home, the copy left %s there: %v", c.there, c.other, err)
		}
		lines := strings.Split(inputsNotCopied(home, name, err).Error(), "\n")
		want := "Remove " + c.there + " from the home or omit --home and harness.home, then take the work item in again."
		if len(lines) != 2 || lines[0] != want || !strings.Contains(lines[1], home+" has "+c.there+",") || !strings.HasSuffix(lines[1], codeUsed) {
			t.Errorf("the error's lines are %q, want %q, then a line with %s", lines, want, home)
		}
		other := strings.Split(inputsNotCopied(home, name, os.ErrPermission).Error(), "\n")
		for _, first := range []string{lines[0], other[0]} {
			if len(first) > 100 {
				t.Errorf("the first line %q has %d characters, want at most 100", first, len(first))
			}
		}
		if len(other) != 2 || !strings.Contains(other[1], path) {
			t.Errorf("the lines of another failure are %q, want a second line with %s", other, path)
		}
	}
}

// TestAPersonsRunsInputsErrorsAreForThePerson is the errors of a person's run whose home
// has inputs.json or outputs.json or takes no file: the fix is for the person, and no line
// is about a work item or a run code.
func TestAPersonsRunsInputsErrorsAreForThePerson(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, inputsFile)
	for name, c := range map[string]struct {
		file string
		err  error
		want string
	}{
		"the home has inputs.json": {inputsFile, os.ErrExist,
			"Remove inputs.json from the harness home, then run the command again.\nThe home " + home + " has inputs.json, where qory writes the run's files."},
		"the home has outputs.json": {outputsFile, os.ErrExist,
			"Remove outputs.json from the harness home, then run the command again.\nThe home " + home + " has outputs.json, where qory writes the run's files."},
		"the write failed": {inputsFile, os.ErrPermission,
			"Make the harness home writable for you, then run the command again.\nWriting the run's files to " + path + " failed: permission denied"},
	} {
		if got := personsInputsNotCopied(home, c.file, c.err).Error(); got != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", name, got, c.want)
		}
	}
}

// TestACopyOfTheInputsThatFailsAfterItsCreationLeavesNoFile is a copy whose mode or write
// fails once qory created outputs.json or inputs.json in the home: neither file stays, so
// the next run in a given home does not stop at one. A file that was in the home before
// stays as it was.
func TestACopyOfTheInputsThatFailsAfterItsCreationLeavesNoFile(t *testing.T) {
	data := []byte(`{"qory":{"harness_extensions":{}}}` + "\n")
	outputs := []byte("[]\n")
	failing := errors.New("the disk is full")
	for _, failed := range []string{outputsFile, inputsFile} {
		for name, fail := range map[string]func(*os.File, []byte) error{
			"the mode fails":  func(*os.File, []byte) error { return failing },
			"the write fails": func(f *os.File, d []byte) error { f.Write(d[:2]); return failing },
		} {
			t.Run(failed+", "+name, func(t *testing.T) {
				home := t.TempDir()
				fill := func(f *os.File, d []byte) error {
					if filepath.Base(f.Name()) == failed {
						return fail(f, d)
					}
					return fillCopy(f, d)
				}
				got, err := copyInputsVia(home, data, outputs, fill)
				if !errors.Is(err, failing) || got != failed {
					t.Fatalf("the copy returned %q, %v, want %q, %v", got, err, failed, failing)
				}
				for _, file := range []string{inputsFile, outputsFile} {
					if _, err := os.Lstat(filepath.Join(home, file)); !errors.Is(err, os.ErrNotExist) {
						t.Errorf("%s stays in the home: %v", file, err)
					}
				}
			})
		}
	}
	home := t.TempDir()
	path := filepath.Join(home, inputsFile)
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	called := false
	_, err := copyInputsVia(home, data, outputs, func(f *os.File, d []byte) error {
		if filepath.Base(f.Name()) == inputsFile {
			called = true
			return failing
		}
		return fillCopy(f, d)
	})
	if !errors.Is(err, fs.ErrExist) || called {
		t.Errorf("the copy over a file returned %v (fill called: %v), want %v", err, called, fs.ErrExist)
	}
	if got, _ := os.ReadFile(path); string(got) != "{}\n" {
		t.Errorf("the file that was in the home is %q, want it as it was", got)
	}
}
