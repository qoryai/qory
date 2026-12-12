package stack

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"
)

// TestLoadReadsTheWorkflowName reads each workflow's name as written, of 60 characters
// at most, counted as characters and not bytes.
func TestLoadReadsTheWorkflowName(t *testing.T) {
	isolate(t)
	long := strings.Repeat("é", 60)
	p, err := Load(write(t, valid+"workflows:\n  fix:\n    name: Fix the change\n    access: write\n"+
		"  review: {name: \""+long+"\"}\n  check: {name: Check the change}\n"))
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"fix": "Fix the change", "review": long, "check": "Check the change"} {
		if got := p.Workflows[id].Name; got != want {
			t.Errorf("%s: name %q, want %q", id, got, want)
		}
	}
}

// TestLoadRefusesABrokenWorkflowName refuses, in a stack file, a workflow with no name,
// an empty, blank or null one, one that is not one line, and one of 61 characters, each
// with the fix first, the workflow's id, and the file last. A name that is no string is
// the decoder's refusal. The error is compared whole.
func TestLoadRefusesABrokenWorkflowName(t *testing.T) {
	isolate(t)
	const (
		missing  = "Add workflows.fix.name, at most 60 characters.\n  The workflow has no name, which a person reads in place of its id.\n"
		oneLine  = "Set workflows.fix.name to one line of text.\n"
		place    = "  workflows.fix is in {path}."
		shortenL = "Shorten workflows.fix.name to 60 characters.\n  The name has 61 characters, and a name has at most 60.\n"
	)
	for _, c := range []struct{ entry, want string }{
		{"  fix:\n    access: write\n", missing + place},
		{"  fix: {}\n", missing + place},
		{"  fix: {name: \"\"}\n", missing + place},
		{"  fix: {name: \"   \"}\n", missing + place},
		{"  fix: {name: \"\u00a0\"}\n", missing + place},
		{"  fix: {name: \"\u3000 \u3000\"}\n", missing + place},
		{"  fix:\n    name:\n", missing + place},
		{"  fix: {name: \"Fix\\nthe change\"}\n", oneLine + "  The name has a line break.\n" + place},
		{"  fix: {name: \"Fix\\tthe change\"}\n", oneLine + "  The name has a control character.\n" + place},
		{"  fix: {name: \"Fix\\u2028the change\"}\n", oneLine + "  The name has the character U+2028, which a line of text does not have.\n" + place},
		{"  fix: {name: \"" + strings.Repeat("é", 61) + "\"}\n", shortenL + place},
	} {
		path := write(t, valid+"workflows:\n"+c.entry)
		_, err := Load(path)
		want := strings.ReplaceAll(c.want, "{path}", path)
		if err == nil || err.Error() != want {
			t.Errorf("%q:\n%v\nwant:\n%s", c.entry, err, want)
		}
	}
	for _, entry := range []string{"  fix: {name: 5}\n", "  fix: {name: true}\n", "  fix: {name: [a]}\n", "  fix: {name: {a: b}}\n"} {
		if _, err := Load(write(t, valid+"workflows:\n"+entry)); err == nil || !strings.Contains(err.Error(), "into string") {
			t.Errorf("%q: %v, want the decoder's refusal", entry, err)
		}
	}
}

// TestLoadRefusesTwoWorkflowsWithOneName refuses two workflows of a stack file with the
// same name, also when the two differ only in case or spaces: the fix has the later id,
// the cause the earlier one and both names as written. A name with spaces at either end
// passes, and so do names that differ in a letter.
func TestLoadRefusesTwoWorkflowsWithOneName(t *testing.T) {
	isolate(t)
	path := write(t, valid+"workflows:\n  review: {name: Review}\n  fix: {name: Fix}\n  check: {name: Review}\n")
	_, err := Load(path)
	want := "Change the name of workflows.review.\n  workflows.check has the same name, \"Review\".\n  Both workflows are in " + path + "."
	if err == nil || err.Error() != want {
		t.Errorf("%v\nwant:\n%s", err, want)
	}
	for _, c := range []struct{ check, review string }{
		{"review", "Review"},
		{"\" Review the  change\"", "review the change "},
		{"\"REVIEW\\u3000THE  CHANGE\"", "Review the change"},
	} {
		path := write(t, valid+"workflows:\n  review: {name: "+c.review+"}\n  check: {name: "+c.check+"}\n")
		_, err := Load(path)
		if err == nil || !strings.HasPrefix(err.Error(), "Change the name of workflows.review.\n  The name of workflows.check is ") ||
			!strings.HasSuffix(err.Error(), "\n  Two names that differ only in case or spaces are the same.\n  Both workflows are in "+path+".") {
			t.Errorf("%q and %q: %v", c.check, c.review, err)
		}
	}
	path = write(t, valid+"workflows:\n  review: {name: Review}\n  check: {name: \" review \"}\n")
	want = "Change the name of workflows.review.\n  The name of workflows.check is \" review \", and the name of workflows.review is \"Review\".\n" +
		"  Two names that differ only in case or spaces are the same.\n  Both workflows are in " + path + "."
	if _, err := Load(path); err == nil || err.Error() != want {
		t.Errorf("%v\nwant:\n%s", err, want)
	}
	if _, err := Load(write(t, valid+"workflows:\n  review: {name: \" Review \"}\n  check: {name: Reviews}\n  fix: {name: Re view}\n")); err != nil {
		t.Errorf("names that differ: %v", err)
	}
}

// TestTheNameRefusalFirstLinesFitWithTheLongestID is each name refusal of a workflow
// whose id has 55 characters, the longest: the first line has at most 98 characters,
// which are 100 under the "✗ " that qory prints before it.
func TestTheNameRefusalFirstLinesFitWithTheLongestID(t *testing.T) {
	isolate(t)
	id, other := "a"+strings.Repeat("b", 54), "a"+strings.Repeat("c", 54)
	for _, c := range []struct{ body, want string }{
		{"  " + id + ": {}\n", "Add workflows." + id + ".name, at most 60 characters."},
		{"  " + id + ": {name: \"a\\nb\"}\n", "Set workflows." + id + ".name to one line of text."},
		{"  " + id + ": {name: " + strings.Repeat("x", 61) + "}\n", "Shorten workflows." + id + ".name to 60 characters."},
		{"  " + id + ": {name: X}\n  " + other + ": {name: X}\n", "Change the name of workflows." + other + "."},
	} {
		_, err := Load(write(t, valid+"workflows:\n"+c.body))
		if err == nil {
			t.Fatalf("%q: no refusal", c.body)
		}
		first, _, _ := strings.Cut(err.Error(), "\n")
		if first != c.want || len([]rune(first)) > 98 {
			t.Errorf("first line %q (%d characters), want %q within 98", first, len([]rune(first)), c.want)
		}
	}
}

// TestADefinedStackNeedsNamesAndARunDocumentDoesNot is the harness section of a
// checkout's qory.yaml that defines a stack: each workflow needs a name, as in a stack
// file. The harness document of a run's documents, read with [NewRunDocument], composes
// with no name, and a name it sets is checked as everywhere.
func TestADefinedStackNeedsNamesAndARunDocumentDoesNot(t *testing.T) {
	defined := func(w map[string]Workflow) *Stack {
		return &Stack{APIVersion: APIVersion, Target: Target{Runtimes: Runtimes{"claude"}}, Modules: []Module{{Name: "app"}}, Workflows: w}
	}
	runDocument := func(w map[string]Workflow) (*Stack, error) {
		return NewRunDocument(filepath.Join(t.TempDir(), "harness.yaml"), defined(w))
	}
	read := func(entry string) map[string]Workflow {
		t.Helper()
		var w map[string]Workflow
		if err := yaml.Unmarshal([]byte("fix: "+entry+"\n"), &w); err != nil {
			t.Fatal(err)
		}
		return w
	}
	const missing = "Add workflows.fix.name, at most 60 characters."
	for _, entry := range []string{"{access: write}", "{}", "{name: \"\"}", "{name: }", "{name: ~, access: write}", "{name: \"\u3000\"}"} {
		_, err := compose(t, defined(read(entry)))
		if err == nil || !strings.HasPrefix(err.Error(), missing+"\n") {
			t.Errorf("qory.yaml, %s: %v", entry, err)
		}
	}
	if _, err := compose(t, defined(map[string]Workflow{"fix": {Name: "Fix"}, "review": {Name: "Review"}})); err != nil {
		t.Errorf("qory.yaml, names: %v", err)
	}
	if _, err := runDocument(map[string]Workflow{"fix": {Access: AccessWrite}, "review": {}}); err != nil {
		t.Errorf("run document, no names: %v", err)
	}
	if _, err := runDocument(read("{access: write}")); err != nil {
		t.Errorf("run document, no key name: %v", err)
	}
	for _, c := range []struct {
		w    map[string]Workflow
		want string
	}{
		{read("{name: \"\"}"), missing},
		{map[string]Workflow{"fix": {Name: " "}}, missing},
		{map[string]Workflow{"fix": {Name: "a\nb"}}, "Set workflows.fix.name to one line of text."},
		{map[string]Workflow{"fix": {Name: strings.Repeat("x", 61)}}, "Shorten workflows.fix.name to 60 characters."},
		{map[string]Workflow{"fix": {Name: "X"}, "review": {Name: "x"}}, "Change the name of workflows.review."},
	} {
		_, err := runDocument(c.w)
		if err == nil || !strings.HasPrefix(err.Error(), c.want+"\n") {
			t.Errorf("run document, %+v: %v, want %q", c.w, err, c.want)
		}
	}
}

// TestTheSchemasTakeTheWorkflowName validates workflows against stack.schema.json and
// config.schema.json, which both require a name of one line of 1 to 60 characters.
func TestTheSchemasTakeTheWorkflowName(t *testing.T) {
	c := jsonschema.NewCompiler()
	stackSchema, err := c.Compile("../../contracts/harness/v1/stack.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	configSchema, err := c.Compile("../../contracts/harness/v1/config.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		entry string
		valid bool
	}{
		{"{name: Fix}", true},
		{"{name: \"" + strings.Repeat("é", 60) + "\"}", true},
		{"{access: write}", false},
		{"{}", false},
		{"{name: \"\"}", false},
		{"{name: \"   \"}", false},
		{"{name: \"\u00a0\"}", false},
		{"{name: \"\u3000\"}", false},
		{"{name: \"\u00a0x\u3000\"}", true},
		{"{name: \" Fix \"}", true},
		{"{name: }", false},
		{"{name: \"a\\nb\"}", false},
		{"{name: \"a\\u2028b\"}", false},
		{"{name: \"" + strings.Repeat("é", 61) + "\"}", false},
		{"{name: 5}", false},
	} {
		for _, s := range []struct {
			schema *jsonschema.Schema
			doc    string
			valid  bool
		}{
			{stackSchema, valid + "workflows:\n  fix: " + c.entry + "\n", c.valid},
			{configSchema, "harness:\n  target: {runtime: claude}\n  modules: [{name: app}]\n  workflows:\n    fix: " + c.entry + "\n", c.valid},
		} {
			var doc any
			if err := yaml.Unmarshal([]byte(s.doc), &doc); err != nil {
				t.Fatal(err)
			}
			if err := s.schema.Validate(doc); (err == nil) != s.valid {
				t.Errorf("%s in %q: %v, want valid %v", c.entry, s.doc, err, s.valid)
			}
		}
	}
}
