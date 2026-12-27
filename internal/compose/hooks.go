package compose

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/stack"
	"golang.org/x/text/unicode/norm"
)

// Hook is one workflow hook of the composed harness, as hooks.json lists it: an entry of
// harness.hooks in the checkout's qory.yaml, checked against the hook points and the
// limits of the base stack.
type Hook struct {
	// Workflow is the workflow of the base stack that declares the point.
	Workflow string `json:"workflow"`
	// At is the hook point's name.
	At string `json:"at"`
	// PointAt is where the point sits in the workflow's session: end, start, or inside.
	PointAt string `json:"point_at"`
	// Kind is check, review, or enrich. An enrich hook writes notes for the agents that
	// start after it.
	Kind string `json:"kind"`
	// Name is the hook's name, unique at its point: name as written, else the agent's
	// name, else the file name of the program.
	Name string `json:"name"`
	// Run is the program and its arguments, the program by its path from the root of
	// the checkout that was composed, with forward slashes; nil for a hook that runs an
	// agent.
	Run []string `json:"run,omitempty"`
	// Agent is the composed agent the hook runs; "" for a hook that runs a program.
	Agent string `json:"agent,omitempty"`
	// Required reports whether a red result blocks.
	Required bool `json:"required"`
	// TimeoutSeconds is the longest the hook may run: its timeout, else the base stack's
	// extending.hooks.timeout, else 10 minutes.
	TimeoutSeconds int `json:"timeout_seconds"`
	// Index is the hook's place in harness.hooks, from 0.
	Index int `json:"index"`
}

// hookPoint is a point of the base stack with the workflow that declares it.
type hookPoint struct {
	workflow string
	point    stack.HookPoint
}

// checkHooks checks the checkout's workflow hooks against the base stack, the checkout
// at checkout and the composed agents, and sets [Result.Hooks]. It refuses a hook on a
// base that allows none or declares no point, at a point the base does not declare, of a
// kind the point does not take, that runs an agent at a start point, with a timeout over
// the base's, that runs an agent no module ships or a program that is no file in the
// checkout, with the name of another hook at its point, and more hooks at a point or in a
// workflow than the base allows. Each message is a line with the fix, of at most 100
// characters, and a line with the cause. opts.Checkout "" is the directory of the
// document; git reads the programs with opts.Timeout.
func checkHooks(res *Result, p *stack.Stack, opts Options) error {
	base := opts.Base
	if len(p.Hooks) == 0 {
		return nil
	}
	file := exports.FileName
	if p.File != "" {
		file = filepath.Base(p.File)
	}
	if base == nil {
		return exports.Errorf("Remove hooks from %s, or extend a stack that allows them.\n  %[1]s has hooks, and it extends no base stack.", file)
	}
	if base.Extending == nil || base.Extending.Hooks == nil {
		return exports.Errorf("Remove hooks from %s, or extend a stack that allows them.\n  The base stack %s has no extending.hooks.", file, base)
	}
	limits := base.Extending.Hooks
	points := map[string]hookPoint{}
	for name, w := range p.Workflows {
		for point, hp := range w.HookPoints {
			points[point] = hookPoint{workflow: name, point: hp}
		}
	}
	if len(points) == 0 {
		return exports.Errorf("Remove hooks from %s, or extend a stack that declares hook points.\n  The base stack %s declares no hook points.", file, base)
	}
	timeout := limits.Timeout
	if timeout == 0 {
		timeout = stack.DefaultHookTimeout
	}
	agents := map[string]bool{}
	for _, e := range res.Entries {
		if e.Kind == "agents" {
			agents[e.Name] = true
		}
	}
	programs := &programs{doc: p.Dir(), checkout: opts.Checkout, file: file, timeout: opts.Timeout, at: opts.HooksAt, checked: opts.HooksChecked}
	named := map[string]int{}
	perPoint := map[string]int{}
	perWorkflow := map[string]int{}
	hooks := make([]Hook, 0, len(p.Hooks))
	for i, h := range p.Hooks {
		hp, ok := points[h.At]
		if !ok {
			return exports.Errorf("Set hooks[%d].at to a hook point of the base stack.\n  The base stack %s declares %s; %s is not one.", i, base, strings.Join(slices.Sorted(maps.Keys(points)), ", "), shown(h.At))
		}
		if !slices.Contains(hp.point.Kinds, h.Kind) {
			if len(hp.point.Kinds) == 1 {
				return exports.Errorf("Set hooks[%d].kind to %s.\n  %s allows only the kind %[2]s, and hooks[%[1]d].kind is %[4]s.", i, hp.point.Kinds[0], h.At, shown(h.Kind))
			}
			return exports.Errorf("Set hooks[%d].kind to %s.\n  %s allows only %s, and hooks[%d].kind is %s.", i, orList(hp.point.Kinds), h.At, andList(hp.point.Kinds), i, shown(h.Kind))
		}
		if h.Agent != "" && hp.point.At == stack.HookAtStart {
			return exports.Errorf("Move the agent hook %s to an end point.\n  An agent hook runs only at the end of a session, and %s is a start point.", shown(h.Name()), h.At)
		}
		limit := timeout
		if h.Timeout > 0 {
			if h.Timeout > timeout {
				// The timeout as written; it is set whenever Timeout is.
				written := h.Timeout.String()
				if h.TimeoutText != nil {
					written = exports.Value(*h.TimeoutText, false)
				}
				return exports.Errorf("Set hooks[%d].timeout to %s or less, or leave it out.\n  The base stack %s allows at most %s, and hooks[%d].timeout is %s.", i, limits.TimeoutShown(), base, limits.TimeoutShown(), i, written)
			}
			limit = h.Timeout
		}
		if h.Agent != "" && !agents[h.Agent] {
			return exports.Errorf("Ship the agent in a module of %s, or fix hooks[%d].agent.\n  No module ships the agent %s.", file, i, shown(h.Agent))
		}
		var run []string
		if len(h.Command) > 0 {
			program, err := programs.find(i, h.Command[0])
			if err != nil {
				return err
			}
			run = append([]string{program}, h.Command[1:]...)
		}
		key := h.At + "/" + h.Name()
		if j, ok := named[key]; ok {
			return exports.Errorf("Set hooks[%d].name to a name that no other hook at its point has.\n  hooks[%d] at %s has the name %s too.", i, j, h.At, shown(h.Name()))
		}
		named[key] = i
		perPoint[h.At]++
		perWorkflow[hp.workflow]++
		hooks = append(hooks, Hook{Workflow: hp.workflow, At: h.At, PointAt: hp.point.At, Kind: h.Kind, Name: h.Name(), Run: run, Agent: h.Agent, Required: h.Required(), TimeoutSeconds: int(limit / time.Second), Index: i})
	}
	for _, point := range slices.Sorted(maps.Keys(perPoint)) {
		if n := perPoint[point]; n > limits.PerPoint() {
			return exports.Errorf("Remove %s at %s.\n  The base stack allows %d, and %s has %d.", over(n-limits.PerPoint()), point, limits.PerPoint(), file, n)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(perWorkflow)) {
		if n := perWorkflow[name]; n > limits.PerWorkflow() {
			return exports.Errorf("Remove %s at the points of workflow %s.\n  The base stack allows %d, and %s has %d.", over(n-limits.PerWorkflow()), name, limits.PerWorkflow(), file, n)
		}
	}
	res.Hooks = hooks
	return nil
}

// programs finds the program of a hook in the commit at of the checkout, "" for HEAD: doc
// is the directory of the document, which a program's path is from, checkout the root of
// the checkout that is composed, and file the document's name. Each git command runs at
// most timeout, 0 for no limit.
type programs struct {
	doc, checkout, file, at string
	timeout                 time.Duration
	// real is the checkout's path with every link resolved, "" until find sets it.
	real string
	// prefix is the checkout's path from the root of its git repository, "" or ending in
	// a slash, set once read is true.
	prefix string
	read   bool
	// checked is [Options.HooksChecked]: find runs no git.
	checked bool
}

// commit is the commit the programs are found in, as git takes it: at, or HEAD.
func (f *programs) commit() string {
	if f.at != "" {
		return f.at
	}
	return "HEAD"
}

// inCommit is the commit the programs are found in, for a message.
func (f *programs) inCommit() string {
	if f.at != "" {
		return "the commit " + exports.Value(f.at[:min(len(f.at), 12)], false) + ", which the run reads the hooks' programs from"
	}
	return "the commit at HEAD of the checkout"
}

// find returns the path of program in the commit of [programs.commit], from the root
// of the checkout, as git has it, or the refusal of hook i: a program outside the
// checkout, the checkout itself, a checkout with no commit, a path with no entry in that
// commit or one that git has in another letter case or Unicode form, a link or a path
// through a linked folder, and an entry that is no file. The hook runner runs the file
// as committed in git at the commit that a run reads the programs from, which a run gives
// as at, so each of these would fail every run.
func (f *programs) find(i int, program string) (string, error) {
	if f.real == "" {
		checkout := f.checkout
		if checkout == "" {
			checkout = f.doc
		}
		real, err := filepath.EvalSymlinks(checkout)
		if err != nil {
			return "", exports.HideError(err)
		}
		f.real = real
	}
	doc, err := filepath.EvalSymlinks(f.doc)
	if err != nil {
		return "", exports.HideError(err)
	}
	abs := filepath.Join(doc, filepath.FromSlash(program))
	rel, err := filepath.Rel(f.real, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", exports.Errorf("Move the program into the checkout, or fix hooks[%d].run.\n  %s, from the directory of %s, is outside the checkout %s.", i, exports.Value(program, false), exports.HidePath(filepath.Join(f.doc, f.file)), exports.HidePath(f.real))
	}
	// fromDoc is a path from the checkout's root as the hook's run writes it, from doc.
	fromDoc := func(path string) string {
		if r, err := filepath.Rel(doc, filepath.Join(f.real, filepath.FromSlash(path))); err == nil {
			return exports.Value(filepath.ToSlash(r), false)
		}
		return exports.Value(path, false)
	}
	rel = filepath.ToSlash(rel)
	if rel == "." {
		return "", exports.Errorf("Set hooks[%d].run to a program file in the checkout.\n  hooks[%d].run, %s, is the checkout itself.", i, i, fromDoc(rel))
	}
	if f.checked {
		return rel, nil
	}
	if !f.read {
		if err := f.head(); err != nil {
			return "", err
		}
		f.read = true
	}
	entries, err := f.tree(rel)
	if err != nil {
		return "", err
	}
	depth := strings.Count(rel, "/") + 1
	for _, e := range entries {
		if e.mode == "120000" && strings.Count(e.path, "/")+1 < depth {
			return "", exports.Errorf("Point run at the file itself, not a link.\n  hooks[%d].run passes through the link %s.", i, fromDoc(e.path))
		}
	}
	for _, e := range entries {
		if strings.Count(e.path, "/")+1 != depth {
			continue
		}
		switch e.mode {
		case "100644", "100755":
			return e.path, nil
		case "120000":
			return "", exports.Errorf("Point run at the file itself, not a link.\n  hooks[%d].run, %s, is a link.", i, fromDoc(e.path))
		case "040000":
			return "", exports.Errorf("Point run at a file.\n  hooks[%d].run, %s, is a folder in git.", i, fromDoc(e.path))
		case "160000":
			return "", exports.Errorf("Point run at a file.\n  hooks[%d].run, %s, is a submodule in git.", i, fromDoc(e.path))
		default:
			return "", exports.Errorf("Point run at a file.\n  hooks[%d].run, %s, has the mode %s in git.", i, fromDoc(e.path), e.mode)
		}
	}
	committed, err := f.near(rel)
	if err != nil {
		return "", err
	}
	if committed != "" {
		// Two names that differ in Unicode form alone print the same.
		form := ""
		if !strings.EqualFold(rel, committed) {
			form = " The names differ in Unicode form (NFC and NFD)."
		}
		return "", exports.Errorf("Write hooks[%d].run as committed in git.\n  hooks[%d].run is %s, and git has %s.%s", i, i, fromDoc(rel), fromDoc(committed), form)
	}
	return "", exports.Errorf("Commit the program of hooks[%d].run: a hook runs the file as committed in git.\n  hooks[%d].run, %s, has no file in %s.", i, i, fromDoc(rel), f.inCommit())
}

// treeEntry is one entry of the commit, as git ls-tree prints it: its mode and
// its path, from the checkout's root or, in a listing of one folder, its name.
type treeEntry struct{ mode, path string }

// tree is the entries of the commit of [programs.commit] at the path rel, with
// forward slashes, and at each folder on its way.
func (f *programs) tree(rel string) ([]treeEntry, error) {
	// Each folder on the way is a pathspec too: git ls-tree lists a link and stops there,
	// so a linked folder is an entry of its own path and the paths below it have none.
	// The paths are from the root of the repository, which the checkout may be a folder
	// of.
	parts := strings.Split(f.prefix+rel, "/")
	args := []string{"ls-tree", "-t", "-z", "--full-tree", f.commit(), "--"}
	asked := map[string]bool{}
	for n := range parts {
		path := strings.Join(parts[:n+1], "/")
		args = append(args, path)
		asked[path] = true
	}
	listed, err := f.list(args...)
	if err != nil {
		return nil, err
	}
	var entries []treeEntry
	for _, e := range listed {
		// A folder that is a pathspec also lists its files, so only the paths asked for
		// count.
		if !asked[e.path] {
			continue
		}
		if path, inside := strings.CutPrefix(e.path, f.prefix); inside && path != "" {
			entries = append(entries, treeEntry{mode: e.mode, path: path})
		}
	}
	return entries, nil
}

// near is the path from the checkout's root of the entry in the commit of
// [programs.commit] that rel, which has no entry in that commit, differs from in letter
// case or Unicode form alone, or "" when there is none. A file system that ignores case or
// Unicode form finds the file by rel, and git does not.
func (f *programs) near(rel string) (string, error) {
	var found []string
	mode := "040000"
	for _, part := range strings.Split(rel, "/") {
		if mode != "040000" {
			return "", nil
		}
		// --full-tree lists the whole folder: in a checkout that is a folder of its
		// repository, git ls-tree lists only the entries under that folder without it.
		listed, err := f.list("ls-tree", "-z", "--full-tree", f.commit()+":"+strings.TrimSuffix(f.prefix+strings.Join(found, "/"), "/"))
		if err != nil {
			return "", err
		}
		name := ""
		for _, e := range listed {
			if e.path == part {
				name, mode = part, e.mode
				break
			}
			if name == "" && strings.EqualFold(norm.NFC.String(e.path), norm.NFC.String(part)) {
				name, mode = e.path, e.mode
			}
		}
		if name == "" {
			return "", nil
		}
		found = append(found, name)
	}
	if committed := strings.Join(found, "/"); committed != rel {
		return committed, nil
	}
	return "", nil
}

// list is the entries git ls-tree prints with args, which include -z.
func (f *programs) list(args ...string) ([]treeEntry, error) {
	out, err := f.git(args...)
	if err != nil {
		return nil, f.failed(err)
	}
	var entries []treeEntry
	for _, line := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		about, path, ok := strings.Cut(line, "\t")
		if fields := strings.Fields(about); ok && len(fields) == 3 {
			entries = append(entries, treeEntry{mode: fields[0], path: path})
		}
	}
	return entries, nil
}

// head sets prefix to the checkout's path from the root of its git repository, or
// returns the refusal of a folder that is in no git checkout, a checkout with no commit,
// or a checkout git fails to read.
func (f *programs) head() error {
	fix := "Run qory in a git checkout: a hook runs the file as committed in git."
	out, err := f.git("rev-parse", "--show-prefix")
	if exit, ok := errors.AsType[*gitExit](err); ok && strings.Contains(exit.line, "not a git repository") {
		return fmt.Errorf("%s\n  The folder %s is in no git checkout.", fix, exports.HidePath(f.real))
	}
	if err != nil {
		return f.failed(err)
	}
	f.prefix = strings.TrimSuffix(out, "\n")
	_, err = f.git("rev-parse", "--verify", "--quiet", f.commit()+"^{commit}")
	if exit, ok := errors.AsType[*gitExit](err); ok && exit.code == 1 && f.at != "" {
		return fmt.Errorf("Take the work item in again: a hook runs the file as committed in git.\n  The checkout %s does not have %s.", exports.HidePath(f.real), f.inCommit())
	}
	if exit, ok := errors.AsType[*gitExit](err); ok && exit.code == 1 {
		return fmt.Errorf("%s\n  The checkout %s has no commit yet.", fix, exports.HidePath(f.real))
	}
	if err != nil {
		return f.failed(err)
	}
	return nil
}

// failed is the refusal of err, an error of [programs.git]: git's first line for a git
// that exited with an error.
func (f *programs) failed(err error) error {
	if exit, ok := errors.AsType[*gitExit](err); ok {
		return exports.Errorf("Fix what git reports for the checkout: a hook runs the file as committed in git.\n  git %s in %s failed: %s", exit.command, exports.HidePath(f.real), exports.HidePath(exit.line))
	}
	return err
}

// gitExit is a git command that exited with an error: its subcommand, its exit code and
// the first line it wrote to its error output.
type gitExit struct {
	command, line string
	code          int
}

func (e *gitExit) Error() string { return "git " + e.command + ": " + e.line }

// git runs git with args in the checkout, with literal pathspecs, and returns its
// output. An error of a git that ran and exited with one is a [*gitExit]. git writes its
// messages in English, which [programs.head] matches.
func (f *programs) git(args ...string) (string, error) {
	ctx, cancel := context.Background(), func() {}
	if f.timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, f.timeout)
	}
	defer cancel()
	cmd, err := hostgit.Command(ctx, f.real, args...)
	if err != nil {
		return "", err
	}
	cmd.Env = append(cmd.Env, "GIT_LITERAL_PATHSPECS=1", "LC_ALL=C", "LANGUAGE=")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", exports.Errorf("Run the compose again, or raise `git.timeout` in `%s`.\n  git %s in %s ran past %s and was stopped.", configName(f.file), args[0], exports.HidePath(f.real), f.timeout)
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
		if line == "" {
			line = "exit " + strconv.Itoa(exit.ExitCode())
		}
		return "", &gitExit{command: args[0], line: line, code: exit.ExitCode()}
	}
	if err != nil {
		return "", exports.HideError(err)
	}
	return string(out), nil
}

// over is how many hooks to remove, for a message: "a hook" or "<n> hooks".
func over(n int) string {
	if n == 1 {
		return "a hook"
	}
	return fmt.Sprintf("%d hooks", n)
}

// orList joins names for a message: "a", "a or b", "a, b, or c".
func orList(names []string) string { return joinList(names, "or") }

// configName is the name of the configuration file for a refusal about a setting of
// qory.yaml, when the compose read the document file: harness.yaml when it read that,
// else qory.yaml, as [stack.Stack.ConfigFile] says.
func configName(file string) string {
	if file == exports.AltFileName {
		return file
	}
	return exports.FileName
}
