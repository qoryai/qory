package report_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/report"
	"github.com/qoryai/qory/internal/source"
	"github.com/qoryai/qory/internal/stack"
)

// result is the composed stack every test here reports on: two modules, one of them dirty
// with a variant, two entries from different modules, and one exclude. The paths are fixed so the golden file does not move with the test directory.
func result() *compose.Result {
	return &compose.Result{
		Stack: &stack.Stack{
			File:   "/work/app/qory-stack.yaml",
			Target: stack.Target{Runtimes: []string{"claude"}, Model: "opus"},
		},
		Modules: []compose.Module{
			{
				Name:   "core",
				Dir:    "/work/modules/core",
				Source: "../modules/core",
				Pin:    source.WorkingTree,
				Egress: []string{"*.github.com", "api.example.com"},
			},
			{
				Name:    "review",
				Dir:     "/work/modules/review",
				Source:  "../modules/review",
				Pin:     source.WorkingTree,
				Dirty:   true,
				Variant: "claude",
				Egress:  []string{"api.example.com"},
			},
		},
		Entries: []compose.Entry{
			{Kind: "agents", Name: "reviewer", Module: "review", Path: "/work/modules/review/agents/reviewer.md"},
			{Kind: "skills", Name: "ship", Module: "core", Path: "/work/modules/core/skills/ship"},
		},
		Excludes: []compose.Exclude{
			{Module: "core", Kind: "skills", Name: "old"},
		},
	}
}

// want is the report result() composes into.
func want() report.Report {
	return report.Report{
		Version:  report.Version,
		Stack:    "app",
		File:     "/work/app/qory-stack.yaml",
		Target:   report.Target{Runtimes: []string{"claude"}, Model: "opus"},
		Checkout: "/work/app",
		Home:     "/work/app/.qory/harness",
		Modules: []report.Module{
			{Name: "core", Source: "../modules/core", Pin: "working-tree"},
			{Name: "review", Source: "../modules/review", Pin: "working-tree", Dirty: true, Variant: "claude"},
		},
		Entries: []report.Entry{
			{Kind: "agents", Name: "reviewer", Module: "review"},
			{Kind: "skills", Name: "ship", Module: "core"},
		},
		Excludes: []report.Exclude{
			{Module: "core", Kind: "skills", Name: "old"},
		},
		ExcludeLines: []string{},
		Egress: []report.Egress{
			{Host: "*.github.com", Modules: []string{"core"}},
			{Host: "api.example.com", Modules: []string{"core", "review"}},
		},
	}
}

// TestEgressTellsNoDeclarationFromAnEmptyOne is the difference Forager reads: a
// result whose modules declare nothing has no egress key and nil hosts, one whose
// module declares an empty list has an empty egress array and empty hosts, and a
// runtime added to a declaration joins the union under its name, in host order.
func TestEgressTellsNoDeclarationFromAnEmptyOne(t *testing.T) {
	none := report.New(&compose.Result{Stack: &stack.Stack{}, Modules: []compose.Module{{Name: "core"}}}, "app", "/work/app", "/work/app/.qory/harness")
	if none.Egress != nil || none.Hosts() != nil {
		t.Errorf("no declaration gave %v", none.Egress)
	}
	if data, _ := json.Marshal(none); strings.Contains(string(data), `"egress"`) {
		t.Errorf("no declaration is written:\n%s", data)
	}
	empty := report.New(&compose.Result{Stack: &stack.Stack{}, Modules: []compose.Module{{Name: "core", Egress: []string{}}}}, "app", "/work/app", "/work/app/.qory/harness")
	if empty.Egress == nil || len(empty.Egress) != 0 || empty.Hosts() == nil || len(empty.Hosts()) != 0 {
		t.Errorf("an empty declaration gave %v", empty.Egress)
	}
	if data, _ := json.Marshal(empty); !strings.Contains(string(data), `"egress":[]`) {
		t.Errorf("an empty declaration is not written as []:\n%s", data)
	}
	r := report.New(result(), "app", "/work/app", "/work/app/.qory/harness")
	r.AddEgress("claude", []string{"api.anthropic.com", "api.example.com"})
	if got, want := strings.Join(r.Hosts(), " "), "*.github.com api.anthropic.com api.example.com"; got != want {
		t.Errorf("hosts %q, want %q", got, want)
	}
	if got := strings.Join(r.Egress[2].Modules, " "); got != "core review claude" {
		t.Errorf("api.example.com is declared by %q", got)
	}
	back, err := readBack(r)
	if err != nil || !reflect.DeepEqual(back.Egress, r.Egress) {
		t.Errorf("read back %v, %v", back.Egress, err)
	}
}

// readBack writes a report and reads it again.
func readBack(r report.Report) (report.Report, error) {
	path := filepath.Join(os.TempDir(), "qory-report-egress-test.json")
	defer os.Remove(path)
	if err := report.Write(path, r); err != nil {
		return report.Report{}, err
	}
	return report.Read(path)
}

// TestNewNamesEveryModuleEntryAndExclude checks that the report carries the whole result: the
// target, the paths, and every module, entry and exclude with all of its fields.
func TestNewNamesEveryModuleEntryAndExclude(t *testing.T) {
	got := report.New(result(), "app", "/work/app", "/work/app/.qory/harness")
	if !reflect.DeepEqual(got, want()) {
		t.Errorf("got %+v, want %+v", got, want())
	}
	if got.Version != 1 {
		t.Errorf("Version is %d, want 1", got.Version)
	}
}

// TestNewOnAnEmptyResultKeepsTheListsEmptyNotNull matters for the stored JSON: a caller
// reading it finds [] and not null.
func TestNewOnAnEmptyResultKeepsTheListsEmptyNotNull(t *testing.T) {
	res := &compose.Result{Stack: &stack.Stack{Target: stack.Target{Runtimes: []string{"codex"}}}}
	r := report.New(res, "app", "/work/app", "/work/app/.qory/harness")
	if r.Modules == nil || r.Entries == nil || r.Excludes == nil || r.ExcludeLines == nil {
		t.Fatalf("a list is nil: %+v", r)
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"modules":[]`, `"entries":[]`, `"excludes":[]`, `"exclude_lines":[]`} {
		if !strings.Contains(string(data), key) {
			t.Errorf("the JSON lacks %s:\n%s", key, data)
		}
	}
	if strings.Contains(string(data), `"model"`) {
		t.Errorf("an empty model is written:\n%s", data)
	}
}

// TestWriteAndReadRoundTripTheReport writes into a directory that does not exist yet, which
// Write creates, and reads the same report back.
func TestWriteAndReadRoundTripTheReport(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".qory", "harness-report.json")
	r := want()
	if err := report.Write(path, r); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasSuffix(data, []byte("\n")) {
		t.Error("the file does not end with a newline")
	}
	if !bytes.Contains(data, []byte("\n  \"version\": 1,")) {
		t.Errorf("the JSON is not indented:\n%s", data)
	}
	got, err := report.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, r) {
		t.Errorf("got %+v, want %+v", got, r)
	}
}

// TestReadAMissingFileIsNotExist keeps the error a caller can match with errors.Is and
// os.ErrNotExist.
func TestReadAMissingFileIsNotExist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "harness-report.json")
	got, err := report.Read(path)
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("got %v, want an os.ErrNotExist", err)
	}
	if !reflect.DeepEqual(got, report.Report{}) {
		t.Errorf("got %+v, want the zero report", got)
	}
}

// TestReadMalformedJSONNamesTheFile checks the error a person sees for a truncated report.
func TestReadMalformedJSONNamesTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "harness-report.json")
	if err := os.WriteFile(path, []byte(`{"version": 1, "modules": [`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := report.Read(path)
	if err == nil {
		t.Fatal("read a truncated report without an error")
	}
	if !strings.HasPrefix(err.Error(), path+": ") {
		t.Errorf("the error does not name the file: %v", err)
	}
	if errors.Is(err, os.ErrNotExist) {
		t.Errorf("a malformed report reads as a missing one: %v", err)
	}
}

// TestPrintRendersTheReport compares the whole rendered report against the golden file.
func TestPrintRendersTheReport(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	// A home directory no path in the report is under keeps Short from writing a tilde.
	t.Setenv("HOME", t.TempDir())
	var buf bytes.Buffer
	if err := want().Print(&buf); err != nil {
		t.Fatal(err)
	}
	golden := filepath.Join("testdata", "print.golden")
	data, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if buf.String() != string(data) {
		t.Errorf("Print wrote\n%s\nwant\n%s", buf.String(), data)
	}
}

// TestPrintWithoutExcludesLeavesOutTheSection covers the one conditional section.
func TestPrintWithoutExcludesLeavesOutTheSection(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("HOME", t.TempDir())
	r := want()
	r.Excludes = nil
	var buf bytes.Buffer
	if err := r.Print(&buf); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "Excludes") {
		t.Errorf("a report with no excludes prints the section:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "Entries") {
		t.Errorf("the Entries section is missing:\n%s", buf.String())
	}
}

// TestWriteReportsAPathItCannotCreate covers Write failing to make the directory, here
// because a file stands where the directory would go.
func TestWriteReportsAPathItCannotCreate(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocked, []byte("a file, not a directory\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := report.Write(filepath.Join(blocked, ".qory", "harness-report.json"), want()); err == nil {
		t.Error("wrote a report under a file")
	}
}

// TestPrintEnvSaysWhereEachVariableComesFrom is a report composed for claude and codex
// with launch variables: the Env section lists each once, a variable both runtimes share
// on one row, as a default and where its value comes from. A module's export is a default
// too, and so is a variable an older report marks fixed.
func TestPrintEnvSaysWhereEachVariableComesFrom(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("HOME", t.TempDir())
	r := want()
	r.Target.Runtimes = []string{"claude", "codex"}
	tools := report.Var{Name: "TOOLS", Value: "$QORY_HARNESS_HOME/modules/core/tools", From: "module core", Fixed: true}
	r.LaunchEnv = map[string][]report.Var{
		"claude": {{Name: "LOG_LEVEL", Value: "debug", From: "module core, settings/claude/settings.json"}, tools},
		"codex":  {{Name: "PROFILE", Value: "nextjs", From: "configuration"}, tools},
	}
	var buf bytes.Buffer
	if err := r.Print(&buf); err != nil {
		t.Fatal(err)
	}
	_, env, _ := strings.Cut(buf.String(), "Env\n")
	var rows []string
	for _, line := range strings.Split(strings.TrimSpace(env), "\n") {
		if strings.TrimSpace(line) == "" {
			break
		}
		rows = append(rows, strings.Join(strings.Fields(line), " "))
	}
	wantRows := []string{
		"LOG_LEVEL debug default, module core, settings/claude/settings.json",
		"PROFILE nextjs default, configuration",
		"TOOLS $QORY_HARNESS_HOME/modules/core/tools default, module core",
	}
	if !reflect.DeepEqual(rows, wantRows) {
		t.Errorf("env rows %q, want %q\n%s", rows, wantRows, buf.String())
	}
}

// TestWriteReplacesALinkAtThePath writes a report where a link stands at its path: the
// link is replaced by the report, and the file it pointed at is left as it was.
func TestWriteReplacesALinkAtThePath(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(target, []byte("left alone\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "harness-report.json")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if err := report.Write(path, report.Report{Version: report.Version}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "left alone\n" {
		t.Errorf("the link's target is now %q, %v", data, err)
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o644 {
		t.Errorf("the report is %v, %v", info, err)
	}
	if r, err := report.Read(path); err != nil || r.Version != report.Version {
		t.Errorf("read back %+v, %v", r, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("the write left %v", entries)
	}
}

// secret is an access key secret's shape for the tests, not a real key.
const secret = "qak_AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA"

// printedRows prints r and returns each line with its spaces cut to one, and fails t
// when the printed report contains qak_ or qrk_ in any letter case.
func printedRows(t *testing.T, r report.Report) []string {
	t.Helper()
	var buf bytes.Buffer
	if err := r.Print(&buf); err != nil {
		t.Fatal(err)
	}
	if lower := strings.ToLower(buf.String()); strings.Contains(lower, "qak_") || strings.Contains(lower, "qrk_") {
		t.Errorf("the report prints a secret:\n%s", buf.String())
	}
	var rows []string
	for _, line := range strings.Split(buf.String(), "\n") {
		rows = append(rows, strings.Join(strings.Fields(line), " "))
	}
	return rows
}

// hasRows fails t for each of want that is not one of rows.
func hasRows(t *testing.T, rows []string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !slices.Contains(rows, w) {
			t.Errorf("the report has no row %q:\n%s", w, strings.Join(rows, "\n"))
		}
	}
}

// TestPrintHidesASecretInEnvAndExtensions is a report whose Env and Extensions tables
// hold a name and a value that contain an access key secret or a run key: each prints
// as Forager's phrase, and the printed report contains no qak_ or qrk_.
func TestPrintHidesASecretInEnvAndExtensions(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("HOME", t.TempDir())
	r := want()
	r.Env = map[string]string{"API_TOKEN": "token-" + secret, "QAK_m": "plain"}
	r.Extensions = map[string]any{
		"team":    map[string]any{"deploy": secret, "qak_m": "plain"},
		"release": "token-" + secret,
	}
	hasRows(t, printedRows(t, r),
		"API_TOKEN (a value that contains an access key secret)",
		"(a name that contains an access key secret) plain",
		"release (a value that contains an access key secret)",
		"team.deploy (a value that contains an access key secret)",
		`(a name that contains an access key secret) "plain"`,
	)

	r = want()
	r.LaunchEnv = map[string][]report.Var{"claude": {
		{Name: "API_TOKEN", Value: "token-qrk_m", From: "configuration"},
		{Name: "qrk_m", Value: "plain", From: "module qak_m, settings/claude/settings.json"},
	}}
	hasRows(t, printedRows(t, r),
		"API_TOKEN (a value that contains a run key) default, configuration",
		"(a name that contains a run key) plain default, module (a name that contains an access key secret), settings/claude/settings.json",
	)
}

// TestPrintHidesASecretInNamesAndSources is a report whose stack, base, modules,
// entries, bindings and excludes have names, values and sources that contain an access
// key secret or a run key, and a module from a git URL with a password: each prints as
// Forager's phrase, the password as (hidden).
func TestPrintHidesASecretInNamesAndSources(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("HOME", t.TempDir())
	r := want()
	r.Stack = "qrk_app"
	r.Description = "token-qak_d"
	r.Target.Model = "qak_model"
	r.Base = &report.Base{Name: "qak_base", Source: "https://u:qak_p@git.example/base.git#main", Pin: "abc1234"}
	r.Modules = []report.Module{
		{Name: "qak_m", Source: "https://u:token-123@git.example/h.git#main", Pin: "abc1234", Variant: "qak_v", Link: "qak_link", Description: "qak_d"},
		{Name: "core", Source: "../modules/qak_core", Pin: "working-tree"},
	}
	r.Entries = []report.Entry{{Kind: "skills", Name: "qak_s", Module: "qak_m", For: "agents/qak_a", References: []string{"skills/qak_r", "skills/ship"}}}
	r.Bind = map[string]string{"agents/qak_role": "qak_agent"}
	r.Roles = []report.Role{{Role: "agents/qak_role", Agent: "qak_agent", From: "provides qak_m"}}
	r.Excludes = []report.Exclude{{Module: "qak_m", Kind: "skills", Name: "qak_old"}}
	r.Egress = []report.Egress{{Host: "api.example.com", Modules: []string{"qak_m"}}}
	name := "(a name that contains an access key secret)"
	value := "(a value that contains an access key secret)"
	hasRows(t, printedRows(t, r),
		"🐝 (a name that contains a run key) · claude "+value,
		"about "+value,
		"extends "+name+" "+value+" abc1234",
		name+" https://u:(hidden)@git.example/h.git#main abc1234 variant "+name+" linked as "+name+" "+value,
		"core "+value+" working-tree",
		name+" "+name+" required by "+name+" references "+name+", skills/ship",
		name+" "+name+" provides "+name,
		"api.example.com "+name,
	)
}

// TestCopiedModule is a module whose files the home contains copies of: the report
// marks it copied, the JSON as "copied": true, the table with copied after its pin, and a
// module the home links to has neither.
func TestCopiedModule(t *testing.T) {
	res := &compose.Result{Stack: &stack.Stack{}, Modules: []compose.Module{
		{Name: "app", Source: "./harness", Pin: source.WorkingTree, Copy: true},
		{Name: "lib", Source: "../lib", Pin: source.WorkingTree},
	}}
	r := report.New(res, "app", "/work/app", "/work/homes/app-0123abcd")
	if !r.Modules[0].Copied || r.Modules[1].Copied {
		t.Errorf("copied = %v, %v; want true, false", r.Modules[0].Copied, r.Modules[1].Copied)
	}
	data, err := json.Marshal(r.Modules)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(data), `"copied":true`); got != 1 || strings.Contains(string(data), `"copied":false`) {
		t.Errorf("modules as JSON: %s", data)
	}
	var b bytes.Buffer
	if err := r.PrintBody(&b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "app  ./harness  working-tree  copied\n") {
		t.Errorf("the table lacks the copied module:\n%s", b.String())
	}
	lib := ""
	for _, line := range strings.Split(b.String(), "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "lib ") {
			lib = line
		}
	}
	if fields := strings.Fields(lib); len(fields) != 3 || fields[2] != "working-tree" {
		t.Errorf("the linked module's row is %q, want lib, ../lib and working-tree alone:\n%s", lib, b.String())
	}
}
