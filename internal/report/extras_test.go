package report_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/report"
)

// TestNewCarriesLinksEnvAndExtensions is a result with a linked module, an exported
// variable and an extension: the report carries all three, and Print shows them.
func TestNewCarriesLinksEnvAndExtensions(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("HOME", t.TempDir())
	res := result()
	res.Modules[0].Link = "harness"
	res.Env = map[string]string{"HARNESS_HOME": "$QORY_HARNESS_HOME/modules/core"}
	res.Stack.Extensions = map[string]any{"acme": map[string]any{"sweep_floor": 160, "roots": []any{"scripts"}}, "required_check": "Self-tests", "branches": []any{"main"}, "empty": map[string]any{}}
	r := report.New(res, "app", "/work/app", "/work/app/.qory/harness")
	if r.Modules[0].Link != "harness" || r.Env["HARNESS_HOME"] != "$QORY_HARNESS_HOME/modules/core" || r.Extensions["required_check"] != "Self-tests" {
		t.Errorf("report: %+v", r)
	}
	var buf bytes.Buffer
	if err := r.Print(&buf); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"linked as harness", "Env", "HARNESS_HOME  $QORY_HARNESS_HOME/modules/core", "Extensions", "acme.roots        [\"scripts\"]", "acme.sweep_floor  160", "branches          [\"main\"]", "empty             {}", "required_check    \"Self-tests\""} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("print lacks %q:\n%s", want, buf.String())
		}
	}
	plain := want()
	buf.Reset()
	if err := plain.Print(&buf); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "Env") || strings.Contains(buf.String(), "Extensions") {
		t.Errorf("a report without them prints the sections:\n%s", buf.String())
	}
}

// TestPrintNamesALinklessCompose is a report of a compose that wrote nothing into the
// checkout: the links row says so, and a report of a linked compose has no such row.
func TestPrintNamesALinklessCompose(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("HOME", t.TempDir())
	r := want()
	var buf bytes.Buffer
	if err := r.Print(&buf); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "links") {
		t.Errorf("a linked compose prints a links row:\n%s", buf.String())
	}
	r.Links = report.NoLinks
	buf.Reset()
	if err := r.Print(&buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "  links     none\n") {
		t.Errorf("the links row is missing:\n%s", buf.String())
	}
}

// TestNewCarriesBindingsAndReferences is a result with a role a module provides and a
// role the checkout binds, and a skill that references one: the report carries the
// roles in bind and, with where each name comes from, in roles; Print shows them with a
// from column; and a report without them prints no Bind section.
func TestNewCarriesBindingsAndReferences(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("HOME", t.TempDir())
	res := result()
	res.Bind = map[string]string{"agents/coder": "rails-coder", "agents/developer": "typescript-developer"}
	res.Roles = []compose.Role{
		{Role: "agents/coder", Name: "rails-coder", From: "bind"},
		{Role: "agents/developer", Name: "typescript-developer", From: "provides typescript", Module: "typescript"},
	}
	res.Entries[0].References = []string{"agents/coder", "skills/test"}
	r := report.New(res, "app", "/work/app", "/work/app/.qory/harness")
	if r.Bind["agents/coder"] != "rails-coder" || r.Bind["agents/developer"] != "typescript-developer" || len(r.Entries[0].References) != 2 {
		t.Errorf("report: %+v", r)
	}
	data, err := json.Marshal(r.Roles)
	if err != nil {
		t.Fatal(err)
	}
	if want := `[{"role":"agents/coder","agent":"rails-coder","from":"bind"},{"role":"agents/developer","agent":"typescript-developer","from":"provides typescript"}]`; string(data) != want {
		t.Errorf("roles = %s, want %s", data, want)
	}
	var buf bytes.Buffer
	if err := r.Print(&buf); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"references agents/coder, skills/test", "Bind", "agents/coder      rails-coder           bind", "agents/developer  typescript-developer  provides typescript"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("print lacks %q:\n%s", want, buf.String())
		}
	}
	buf.Reset()
	if err := want().Print(&buf); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "Bind") {
		t.Errorf("a report without bindings prints the section:\n%s", buf.String())
	}
}

// TestNewCarriesAGroupRole is a result with a group role of two members and one the
// checkout's bind replaced: the report has one row per member, marked group, the
// replaced one marked replaced, no bind entry for the group, and Print shows each row.
func TestNewCarriesAGroupRole(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("HOME", t.TempDir())
	res := result()
	res.Groups = map[string][]string{"agents/reviewers": {"python-reviewer", "code-reviewer"}}
	res.Roles = []compose.Role{
		{Role: "agents/reviewers", Name: "python-reviewer", From: "bind", Group: true},
		{Role: "agents/reviewers", Name: "code-reviewer", From: "bind", Group: true},
		{Role: "agents/reviewers", Name: "test-reviewer", From: "provides factory", Module: "factory", Group: true, Replaced: true},
	}
	r := report.New(res, "app", "/work/app", "/work/app/.qory/harness")
	if r.Bind != nil {
		t.Errorf("bind = %v, want none", r.Bind)
	}
	data, err := json.Marshal(r.Roles)
	if err != nil {
		t.Fatal(err)
	}
	if want := `[{"role":"agents/reviewers","agent":"python-reviewer","from":"bind","group":true},{"role":"agents/reviewers","agent":"code-reviewer","from":"bind","group":true},{"role":"agents/reviewers","agent":"test-reviewer","from":"provides factory","group":true,"replaced":true}]`; string(data) != want {
		t.Errorf("roles = %s, want %s", data, want)
	}
	var buf bytes.Buffer
	if err := r.Print(&buf); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Bind", "agents/reviewers  python-reviewer  bind              group", "agents/reviewers  code-reviewer    bind              group", "agents/reviewers  test-reviewer    provides factory  replaced by bind"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("print lacks %q:\n%s", want, buf.String())
		}
	}
}

// TestPrintHidesAKeyInAPath is a report whose stack file, checkout, home and base
// branch source contain an invented run key: each of those lines prints the phrase in
// place of the path. Plain paths print as before.
func TestPrintHidesAKeyInAPath(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("HOME", t.TempDir())
	const phrase = "(a value that contains a run key)"
	for _, c := range []struct {
		name                                         string
		file, checkout, home, source                 string
		wantFile, wantCheckout, wantHome, wantSource string
	}{
		{
			name: "key outside the checkout", file: "/work/qrk_zyxwvutsrqponmlkjihg/qory-stack.yaml", checkout: "/work/app", home: "/work/qrk_zyxwvutsrqponmlkjihg/.qory/harness", source: "/work/qrk_zyxwvutsrqponmlkjihg/qory.yaml",
			wantFile: phrase, wantCheckout: "/work/app", wantHome: phrase, wantSource: phrase,
		},
		{
			name: "key in the checkout", file: "/work/qrk_zyxwvutsrqponmlkjihg/qory-stack.yaml", checkout: "/work/qrk_zyxwvutsrqponmlkjihg", home: "/work/qrk_zyxwvutsrqponmlkjihg/.qory/harness", source: "/work/qrk_zyxwvutsrqponmlkjihg/qory.yaml",
			wantFile: "qory-stack.yaml", wantCheckout: phrase, wantHome: ".qory/harness", wantSource: "qory.yaml",
		},
		{
			name: "plain", file: "/work/plain/qory-stack.yaml", checkout: "/work/app", home: "/work/plain/.qory/harness", source: "/work/plain/qory.yaml",
			wantFile: "/work/plain/qory-stack.yaml", wantCheckout: "/work/app", wantHome: "/work/plain/.qory/harness", wantSource: "/work/plain/qory.yaml",
		},
	} {
		r := want()
		r.File, r.Checkout, r.Home = c.file, c.checkout, c.home
		r.Worktree = &report.Worktree{Base: &report.WorktreeBase{Ref: "origin/main", Source: c.source}}
		var buf bytes.Buffer
		if err := r.Print(&buf); err != nil {
			t.Fatal(err)
		}
		for _, line := range []string{"file         " + c.wantFile + "\n", "checkout     " + c.wantCheckout + "\n", "home         " + c.wantHome + "\n", "base branch  origin/main  (" + c.wantSource + ")\n"} {
			if !strings.Contains(buf.String(), line) {
				t.Errorf("%s: print lacks %q:\n%s", c.name, line, buf.String())
			}
		}
		if strings.Contains(buf.String(), "qrk_") {
			t.Errorf("%s: print has the key:\n%s", c.name, buf.String())
		}
	}
}
