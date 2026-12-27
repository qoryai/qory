package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"syscall"
	"testing"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/source"
	"github.com/qoryai/qory/internal/stack"
)

// TestAComposeLineOfAHiddenHarnessEndsWithTheUsedCode is each kind of a compose's error
// in a run from a run code whose harness is hidden, with the status it exits with. Each
// line is the cause alone, after the harness for any other exit 2, and has one end, in place
// of a full stop. A cause that has the end and a collision that was printed stay as they are.
func TestAComposeLineOfAHiddenHarnessEndsWithTheUsedCode(t *testing.T) {
	const (
		harness = "the workspace's harness"
		used    = "; the code is used"
	)
	n := source.NewNamed(harness)
	withUser := &stack.Stack{Extends: stack.Source{Git: "https://reader:pw@git.example/acme/stack.git", Ref: "main"}}
	fix := compose.CheckBase(withUser, harness)
	printed := reported(&compose.CollisionError{})
	denied := &fs.PathError{Op: "open", Path: "/run/sources", Err: fs.ErrPermission}
	for _, c := range []struct {
		name string
		err  error
		want string
		exit int
	}{
		{"https", input(&source.SchemeError{URL: "http://git.example/x", Name: "the module tools"}),
			"The URL of the module tools is not an https URL; qory fetches git sources only over https" + used, ExitInput},
		{"a gone ref", input(&source.GoneError{URL: "https://git.example/x", Ref: "r", Name: "the module tools"}),
			"The repository of the module tools has no branch or tag by the ref it is set to" + used, ExitInput},
		{"an export, under a module", input(fmt.Errorf("module tools: %w", &source.ExportGoneError{Where: "the module tools", Export: "module tools"})),
			"The module tools exports module tools at a folder that is not there" + used, ExitInput},
		{"an export, under check", input(fmt.Errorf("check the base of the workspace's harness: %w", &source.ExportGoneError{Where: "the base of the workspace's harness", Export: "stack web"})),
			"The base of the workspace's harness exports stack web at a folder that is not there" + used, ExitInput},
		{"a module's path", input(fmt.Errorf("module more: %w", &stack.SourcePathError{Path: "../x", Module: "more"})),
			"The path of the module more is absolute, the repository's root, or leads out of the repository" + used, ExitInput},
		{"the path of a module with no name", input(fmt.Errorf("modules[1]: %w", &stack.SourcePathError{Path: "../x", Module: "modules[1]"})),
			"The path of the module modules[1] is absolute, the repository's root, or leads out of the repository" + used, ExitInput},
		{"the path of extends", input(fmt.Errorf("extends: %w", &stack.SourcePathError{Path: "../x"})),
			"The path of the base of the workspace's harness is absolute, the repository's root, or leads out of the repository" + used, ExitInput},
		{"exit 2, a refusal", input(fix),
			harness + ": The URL of the base of the workspace's harness has a user name or a password, and it needs none: the run's stack proxy sets the harness credentials" + used, ExitInput},
		{"exit 2, a line with only a cause", input(errors.New("module world: qory-module.yaml in the module world: yaml: bad")),
			harness + ": module world: qory-module.yaml in the module world: yaml: bad" + used, ExitInput},
		{"exit 2, a cause with a full stop", input(errors.New("the file is bad.")),
			harness + ": the file is bad" + used, ExitInput},
		{"exit 1, an error of the machine", denied, denied.Error() + used, 1},
		{"exit 1, a git that is too old", fmt.Errorf("module tools: %w", &hostgit.GitVersionError{Version: "2.34.1"}),
			"module tools: Install git 2.38 or later. This machine has git 2.34.1" + used, 1},
		{"a cause that has the end", input(errors.New("the file is bad" + used)), "the file is bad" + used, ExitInput},
		{"a later session's link out of the copy", laterOutside(t, true),
			"Later sessions read the harness from the commit that session 1 used, and the link x points outside it, to /repo/x" + used, 1},
		{"a collision that was printed", printed, printed.Error(), ExitCollision},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := namedComposeError(c.err, n)
			if got.Error() != c.want {
				t.Errorf("the line is\n %q\nwant\n %q", got.Error(), c.want)
			}
			if code := ExitCode(got); code != c.exit {
				t.Errorf("exit %d, want %d", code, c.exit)
			}
		})
	}
	if !errors.Is(namedComposeError(printed, n), ErrReported) {
		t.Error("the collision is not marked as printed")
	}
}

// TestAComposeStopShowsNoFix is the cause of a compose's error: a refusal alone, under a
// prefix, under another refusal and with others, with a second fix line and with the line of
// a name that its fix line shortens; a line with no refusal stays as it is.
func TestAComposeStopShowsNoFix(t *testing.T) {
	refusal := exports.Refuse("Remove the key.", "The file has the key twice.", "The file is qory.yaml.")
	long := "a-name-of-more-than-twenty-four-characters"
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"alone", refusal, "The file has the key twice.\n  The file is qory.yaml."},
		{"marked as input", input(refusal), "The file has the key twice.\n  The file is qory.yaml."},
		{"under a prefix", fmt.Errorf("module tools: %w", refusal), "module tools: The file has the key twice.\n  The file is qory.yaml."},
		{"under a refusal", fmt.Errorf("Check the source.\n  %w\n  extends is x.", refusal), "The file has the key twice.\n  The file is qory.yaml.\n  extends is x."},
		{"two refusals", errors.New("Ship a.\n  No module ships a.\nShip b.\n  No module ships b.\n  The list is empty."),
			"No module ships a.\nNo module ships b.\n  The list is empty."},
		{"a module's edits", errors.New("Add these parts to the exclude of module core.\n  Module core has the parts {agents: [a]}.\n" +
			"  Or, if you maintain the module, edit them:\n    agents/a: Set name to a.\n  The stack is s."),
			"Module core has the parts {agents: [a]}.\n  The stack is s."},
		{"another folder", exports.Refuse("Rename the folder.", "The folder is a$b.", "For a worktree, use another folder name: git worktree move <folder> <new folder>."),
			"The folder is a$b."},
		{"an international name", exports.Refuse("Write the host in ASCII.", "Use the xn-- form for an international name.", "The host is not ASCII."), "The host is not ASCII."},
		{"a second fix", errors.New("Ship a.\n  You can also remove b.\n  No module ships a."), "No module ships a."},
		{"a short name", exports.Refuse("Remove the key "+long+" from the exclude of the module "+long+"-too, or ship it.", "The key selects nothing."), "The key selects nothing."},
		{"a detail of a cause", fmt.Errorf("%w\n  The module is tools.", fs.ErrPermission), "permission denied\n  The module is tools."},
		{"one line", errors.New("the file is bad"), "the file is bad"},
	} {
		if got := composeCause(c.err, error.Error); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// laterOutside is the error of a later session's compose whose link x leads out of the copy
// of the commit into the checkout /repo, for a run from a run code when fromCode is set.
func laterOutside(t *testing.T, fromCode bool) error {
	t.Helper()
	err := composeOptions{root: "/copy", fromCode: fromCode}.outsideOf(&outsideError{what: "the link x", at: "/repo/x", err: errors.New("out")}, "/repo")
	if !errors.As(err, new(*runLineError)) {
		t.Fatalf("the error is %v, want the line of a link out of the copy", err)
	}
	return err
}

// TestAStopOfALineIsTheLineOnStderr is a compose's error that has a line for stderr in it,
// for a harness whose addresses show and for a hidden one: the line that a run prints is the
// cause that its step's log has, not the line with the fix.
func TestAStopOfALineIsTheLineOnStderr(t *testing.T) {
	err := laterOutside(t, true)
	for as, got := range map[string]error{
		"hidden": namedComposeError(err, source.NewNamed("the workspace's harness")),
		"shown":  proxyComposeError(err, proxygit.Proxy{}, true),
	} {
		var line *runLineError
		if !errors.As(got, &line) || line.Error() != got.Error() || strings.Contains(got.Error(), "Change an absolute link") {
			t.Errorf("%s: stderr has %q, and the step's log %q", as, line, got)
		}
	}
}

// TestAPersonsComposeStopHasTheFix is a compose's error in a run that is not dispatched, a
// person's through via: each line has the fix and the cause.
func TestAPersonsComposeStopHasTheFix(t *testing.T) {
	refusal := exports.Refuse("Remove the key.", "The file has the key twice.")
	const check = "check that https://git.example/x has the branch, tag or commit r and that gateway.stack_hosts in the gateway's forager.yaml or the run configuration's stack_hosts lists git.example, and, for a private repository, that the run configuration has a harness credential whose hosts and paths include the repository. The fetch through the run's stack proxy failed: "
	scheme := &source.SchemeError{URL: "git@github.com:example-org/harness.git", File: "qory.yaml"}
	for _, c := range []struct {
		name string
		err  error
		want string
		exit int
	}{
		{"a refusal", input(refusal), refusal.Error(), ExitInput},
		{"https", input(scheme), "use an https URL for git@github.com:example-org/harness.git in qory.yaml.\n  For example: https://github.com/example-org/harness.\n" +
			"  A run from Qory Apiary fetches git sources only over https, through the run's gateway; ssh would sign in with your private keys in ~/.ssh, outside the gateway.", ExitInput},
		{"a gone ref", &source.GoneError{URL: "https://git.example/x", Ref: "r"}, check + "https://git.example/x has no branch or tag r", ExitInput},
		{"a failed fetch", &source.FetchError{URL: "https://git.example/x", Ref: "r", Output: "\nfatal: no answer\n", Err: errors.New("exit status 128")}, check + "fatal: no answer", 1},
	} {
		got := proxyComposeError(c.err, proxygit.Proxy{}, false)
		if got.Error() != c.want || ExitCode(got) != c.exit {
			t.Errorf("%s: %q (exit %d), want %q (exit %d)", c.name, got, ExitCode(got), c.want, c.exit)
		}
	}
}

// TestAComposeStopHasTheCodeOfItsCause is the end code of each kind of a compose's stop, for
// a harness whose addresses show and for a hidden one: harness_invalid for a mistake in the
// harness and for a fetch that got an answer, the code that an error has already, and none
// for a remote that did not answer, a 407 of the run's proxy and an error of the machine.
func TestAComposeStopHasTheCodeOfItsCause(t *testing.T) {
	n := source.NewNamed("the workspace's harness")
	fetch := func(output string) error {
		return fmt.Errorf("module tools: %w", &source.FetchError{Source: "https://git.example/x#main", URL: "https://git.example/x", Ref: "main",
			Name: "the module tools", Output: "fatal: unable to access 'https://git.example/x/': " + output, Err: errors.New("exit status 128")})
	}
	for _, c := range []struct {
		name string
		err  error
		want contracts.EndCode
	}{
		{"a mistake in the harness", input(exports.Refuse("Remove the key.", "The file has the key twice.")), contracts.EndCodeHarnessInvalid},
		{"a collision", reported(&compose.CollisionError{}), contracts.EndCodeHarnessInvalid},
		{"a source that is not https", input(&source.SchemeError{URL: "http://git.example/x", Name: "the module tools"}), contracts.EndCodeHarnessInvalid},
		{"no such ref", input(&source.GoneError{URL: "https://git.example/x", Ref: "r", Name: "the module tools"}), contracts.EndCodeHarnessInvalid},
		{"no such folder", input(&source.ExportGoneError{Where: "the module tools", Export: "module tools"}), contracts.EndCodeHarnessInvalid},
		{"no access", fetch("The requested URL returned error: 403"), contracts.EndCodeHarnessInvalid},
		{"no such repository", fetch("The requested URL returned error: 404"), contracts.EndCodeHarnessInvalid},
		{"no answer", fetch("Could not resolve host: git.example"), ""},
		{"a 502", fetch("The requested URL returned error: 502"), ""},
		{"a 407 of the run's proxy", fetch("CONNECT tunnel failed, response 407"), ""},
		{"a 407 in an earlier curl's words", fetch("Received HTTP code 407 from proxy after CONNECT"), ""},
		{"a full disk", &fs.PathError{Op: "write", Path: "/run/sources/x", Err: syscall.ENOSPC}, ""},
		{"a failed call to the run API", input(withCause(errors.New("reading failed"), &runapi.CallError{})), contracts.EndCodeRunAPIFailed},
		{"a code of its error", input(&reasonError{code: string(contracts.EndCodeMachineSetupInvalid), text: "no space"}), contracts.EndCodeMachineSetupInvalid},
	} {
		for as, got := range map[string]error{"hidden": namedComposeError(c.err, n), "shown": proxyComposeError(c.err, proxygit.Proxy{}, true),
			"a person's": proxyComposeError(c.err, proxygit.Proxy{}, false)} {
			if code := endCodeOf(got); code != c.want {
				t.Errorf("%s, %s: the code %q, want %q: %v", c.name, as, code, c.want, got)
			}
			if ExitCode(got) != ExitCode(c.err) {
				t.Errorf("%s, %s: exit %d, want %d", c.name, as, ExitCode(got), ExitCode(c.err))
			}
		}
	}
}
