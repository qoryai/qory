package stack

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"github.com/qoryai/qory/internal/exports"
)

// withWorkflows is a valid stack with workflows set to body, each entry of body, a line
// "  <id>:" at an indent of two spaces before a key at no indent, with the name <id>
// added: as the first key of a flow mapping, else on the line after it.
func withWorkflows(body string) string {
	return valid + "workflows:\n" + named(body)
}

// entryLine is a workflow entry of a body of [withWorkflows]: its id and what follows
// the colon.
var entryLine = regexp.MustCompile(`^  ([^\s:#][^:]*):(.*)$`)

// named is body with the name <id> added to each workflow entry, see [withWorkflows].
func named(body string) string {
	lines := strings.Split(body, "\n")
	var out []string
	inside := true
	for _, l := range lines {
		// A key at no indent, such as extending, ends workflows.
		if l != "" && !strings.HasPrefix(l, " ") {
			inside = false
		}
		m := entryLine.FindStringSubmatch(l)
		if !inside || m == nil {
			out = append(out, l)
			continue
		}
		id, rest := m[1], strings.TrimSpace(m[2])
		switch {
		case strings.HasPrefix(rest, "{}"):
			out = append(out, "  "+id+": {name: "+id+"}"+rest[2:])
		case strings.HasPrefix(rest, "{"):
			out = append(out, "  "+id+": {name: "+id+", "+rest[1:])
		case rest == "":
			out = append(out, l, "    name: "+id)
		default:
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// TestLoadReadsTheWorkflows reads each workflow listed by its name, and a stack with
// none listed as no workflows.
func TestLoadReadsTheWorkflows(t *testing.T) {
	isolate(t)
	p, err := Load(write(t, withWorkflows("  hello:\n    access: write\n  review-pr: {}\n  plain: {}\n")))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := slices.Sorted(maps.Keys(p.Workflows)), []string{"hello", "plain", "review-pr"}; !slices.Equal(got, want) {
		t.Errorf("workflows %q, want %q", got, want)
	}
	p, err = Load(write(t, valid))
	if err != nil || p.Workflows != nil {
		t.Errorf("no workflows: %+v, %v", p, err)
	}
}

// TestLoadReadsTheAccess reads each workflow's access as written, and a workflow with
// no access, or none listed, as read.
func TestLoadReadsTheAccess(t *testing.T) {
	isolate(t)
	p, err := Load(write(t, withWorkflows("  fix:\n    access: write\n"+
		"  stage:\n    access: write-no-push\n  review:\n    access: read\n"+
		"  plain: {}\n")))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"fix": AccessWrite, "review": AccessRead, "plain": AccessRead, "none": AccessRead,
		"stage": AccessWriteNoPush,
	} {
		if got := p.AccessOf(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if p.Workflows["plain"].Access != "" {
		t.Errorf("plain: access %q as written, want none", p.Workflows["plain"].Access)
	}
	p, err = Load(write(t, valid))
	if err != nil || p.AccessOf("fix") != AccessRead {
		t.Errorf("no workflows: %+v, %v", p, err)
	}
}

// TestLowerAccessTakesTheLowerOfTwoLevels is every pair of the three levels in the order
// read, write-no-push, write. The empty level does not lower the other, and any other
// value, such as Read or bogus, counts as read.
func TestLowerAccessTakesTheLowerOfTwoLevels(t *testing.T) {
	for _, c := range []struct{ a, b, want string }{
		{AccessRead, AccessRead, AccessRead},
		{AccessRead, AccessWriteNoPush, AccessRead},
		{AccessRead, AccessWrite, AccessRead},
		{AccessWriteNoPush, AccessRead, AccessRead},
		{AccessWriteNoPush, AccessWriteNoPush, AccessWriteNoPush},
		{AccessWriteNoPush, AccessWrite, AccessWriteNoPush},
		{AccessWrite, AccessRead, AccessRead},
		{AccessWrite, AccessWriteNoPush, AccessWriteNoPush},
		{AccessWrite, AccessWrite, AccessWrite},
		{AccessWrite, "", AccessWrite},
		{AccessWriteNoPush, "", AccessWriteNoPush},
		{"", AccessRead, AccessRead},
		{"", "", ""},
		{AccessWrite, "Read", AccessRead},
		{"Read", AccessWrite, AccessRead},
		{AccessWriteNoPush, "bogus", AccessRead},
		{"bogus", "Write", AccessRead},
		{"", "bogus", AccessRead},
		{"bogus", "", AccessRead},
	} {
		if got := LowerAccess(c.a, c.b); got != c.want {
			t.Errorf("LowerAccess(%q, %q) is %q, want %q", c.a, c.b, got, c.want)
		}
	}
}

// TestLoadReadsJudges reads judges as written: false, true, and nil for a workflow that
// leaves it out; a value that is no boolean is refused, and a key that is not read is
// still refused.
func TestLoadReadsJudges(t *testing.T) {
	isolate(t)
	p, err := Load(write(t, withWorkflows("  a:\n    judges: false\n  b:\n    judges: true\n  c: {}\n")))
	if err != nil {
		t.Fatal(err)
	}
	if j := p.Workflows["a"].Judges; j == nil || *j {
		t.Errorf("a: judges %v, want false", j)
	}
	if j := p.Workflows["b"].Judges; j == nil || !*j {
		t.Errorf("b: judges %v, want true", j)
	}
	if j := p.Workflows["c"].Judges; j != nil {
		t.Errorf("c: judges %v, want nil", *j)
	}
	for _, body := range []string{"  a:\n    judges: \"no\"\n", "  a:\n    judges: 0\n", "  a:\n    judges: []\n", "  a:\n    judges:\n"} {
		if _, err := Load(write(t, withWorkflows(body))); err == nil {
			t.Errorf("%q: no error", body)
		}
	}
	if _, err := Load(write(t, withWorkflows("  a:\n    judge: false\n"))); err == nil || !strings.Contains(err.Error(), `Key "judge" is not one qory-stack.yaml reads.`) {
		t.Errorf("unknown key: %v", err)
	}
	_, err = Load(write(t, withWorkflows("  a:\n    judges: \"no\"\n")))
	if err == nil || !strings.Contains(err.Error(), "cannot unmarshal !!str into bool") {
		t.Errorf("a quoted no: %v", err)
	}
}

// TestLoadReadsReviewGroup reads review_group as written, and a workflow that leaves it
// out as none; a value that is no string or no group role name is refused, and a key
// that is not read is still refused.
func TestLoadReadsReviewGroup(t *testing.T) {
	isolate(t)
	p, err := Load(write(t, withWorkflows("  a:\n    review_group: reviewers\n  b:\n    review_group: \"no\"\n  c: {}\n")))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"a": "reviewers", "b": "no", "c": ""} {
		if got := p.Workflows[name].ReviewGroup; got != want {
			t.Errorf("%s: review_group %q, want %q", name, got, want)
		}
	}
	for _, value := range []string{"5", "true", "[reviewers]", "{a: b}", "", "\"\"", "a/b", "a@b", "\".hidden\"", "\"a b\""} {
		if _, err := Load(write(t, withWorkflows("  a:\n    review_group: "+value+"\n"))); err == nil {
			t.Errorf("%q: no error", value)
		}
	}
	_, err = Load(write(t, withWorkflows("  a:\n    review_group: 5\n")))
	if err == nil || !strings.Contains(err.Error(), "cannot unmarshal !!int into string") {
		t.Errorf("a number: %v", err)
	}
	_, err = Load(write(t, withWorkflows("  a:\n    review_group: a/b\n")))
	if err == nil || !strings.Contains(err.Error(), "Set workflows.a.review_group to a group role.") {
		t.Errorf("a name with a slash: %v", err)
	}
	if _, err := Load(write(t, withWorkflows("  a:\n    review_groups: reviewers\n"))); err == nil || !strings.Contains(err.Error(), `Key "review_groups" is not one qory-stack.yaml reads.`) {
		t.Errorf("unknown key: %v", err)
	}
}

// TestLoadReadsReviewers reads reviewers as written, and a workflow that leaves it out as
// none. A value that is no list of names, an empty list, a name listed twice, and
// reviewers beside a review_group are refused, each first line within 100 characters with
// the longest workflow id.
func TestLoadReadsReviewers(t *testing.T) {
	isolate(t)
	p, err := Load(write(t, withWorkflows("  a:\n    reviewers: [proposal-reviewer, coder]\n  b: {}\n")))
	if err != nil {
		t.Fatal(err)
	}
	if a, b := p.Workflows["a"].Reviewers, p.Workflows["b"].Reviewers; !slices.Equal(a, []string{"proposal-reviewer", "coder"}) || b != nil {
		t.Errorf("reviewers %q and %q", a, b)
	}
	id := "a" + strings.Repeat("b", 54)
	for _, c := range []struct{ body, want string }{
		{"reviewers: coder", "cannot unmarshal !!str into a list"},
		{"reviewers:", "cannot unmarshal !!null into a list"},
		{"reviewers: [5]", "cannot unmarshal !!int into string"},
		{"reviewers: [\"\"]", "cannot unmarshal !!str into string"},
		{"reviewers: []", "Add an agent to workflows." + id + ".reviewers.\n  The list is empty.\n  workflows." + id + " is in "},
		{"reviewers: [coder, tester, coder]", "Remove the repeat in workflows." + id + ".reviewers.\n  The list has \"coder\" twice.\n  workflows." + id + " is in "},
		{"reviewers: [coder]\n    review_group: reviewers", "Remove reviewers or review_group from " + id + ".\n  A workflow has one of the two.\n  workflows." + id + " is in "},
	} {
		_, err := Load(write(t, withWorkflows("  "+id+":\n    "+c.body+"\n")))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.body, err, c.want)
			continue
		}
		if first, _, _ := strings.Cut(err.Error(), "\n"); len("✗ "+first) > 102 {
			t.Errorf("%q: the first line is too long: %s", c.body, first)
		}
	}
}

// TestLoadReadsTheTier reads each workflow's tier as written, and a workflow with no
// tier, or none listed, as none.
func TestLoadReadsTheTier(t *testing.T) {
	isolate(t)
	p, err := Load(write(t, withWorkflows("  deep:\n    tier: thinking\n"+
		"  quick:\n    tier: balanced\n  small:\n    tier: light\n"+
		"  plain:\n    access: write\n")))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"deep": "thinking", "quick": "balanced", "small": "light", "plain": "", "none": "",
	} {
		if got := p.Workflows[name].Tier; got != want {
			t.Errorf("%s: tier %q, want %q", name, got, want)
		}
	}
	if p.AccessOf("plain") != AccessWrite {
		t.Errorf("plain: %+v", p.Workflows["plain"])
	}
	p, err = Load(write(t, valid))
	if err != nil || p.Workflows != nil {
		t.Errorf("no workflows: %+v, %v", p, err)
	}
}

// TestLoadRefusesATierThatIsNoTier refuses a tier that is not light, balanced or thinking,
// with the fix first and the file last.
func TestLoadRefusesATierThatIsNoTier(t *testing.T) {
	isolate(t)
	for _, value := range []string{"fast", "fastest", "Thinking", "${qory:light}"} {
		path := write(t, withWorkflows("  hello:\n    tier: \""+value+"\"\n"))
		_, err := Load(path)
		want := "Set workflows.hello.tier to a valid tier.\n" +
			"  The tiers are light, balanced, and thinking.\n  The value is \"" + value + "\".\n" +
			"  workflows.hello is in " + path + "."
		if err == nil || err.Error() != want {
			t.Errorf("%q:\n%v\nwant:\n%s", value, err, want)
		}
	}
}

// TestLoadReadsThePlan reads the plan of a write workflow as written, and a workflow with
// no plan, or none listed, as none.
func TestLoadReadsThePlan(t *testing.T) {
	isolate(t)
	p, err := Load(write(t, withWorkflows("  build:\n    access: write\n    plan: change-plan\n"+
		"  fix:\n    access: write\n    plan: a1\n    tier: thinking\n"+
		"  plain:\n    access: write\n  review:\n    access: read\n")))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"build": "change-plan", "fix": "a1", "plain": "", "review": "", "none": "",
	} {
		if got := p.Workflows[name].Plan; got != want {
			t.Errorf("%s: plan %q, want %q", name, got, want)
		}
	}
}

// TestLoadRefusesAPlanOnAWorkflowThatDoesNotWrite refuses a plan on a workflow whose
// access is read, write-no-push, or left out, with the fix first, the access, and the file
// last. The error is compared whole.
func TestLoadRefusesAPlanOnAWorkflowThatDoesNotWrite(t *testing.T) {
	isolate(t)
	for _, c := range []struct{ access, level string }{{"", "read"}, {"    access: read\n", "read"}, {"    access: write-no-push\n", "write-no-push"}} {
		path := write(t, withWorkflows("  hello:\n"+c.access+"    plan: change-plan\n"))
		_, err := Load(path)
		want := "Remove `plan` from hello, or set its access to write.\n" +
			"  Only a workflow with access write has a plan, and the access of hello is " + c.level + ".\n" +
			"  workflows.hello is in " + path + "."
		if err == nil || err.Error() != want {
			t.Errorf("access %q:\n%v\nwant:\n%s", c.access, err, want)
		}
	}
}

// TestLoadRefusesAPlanThatIsNoArtifactType refuses a plan that has not the form of an
// artifact type, with the fix first and the file last.
func TestLoadRefusesAPlanThatIsNoArtifactType(t *testing.T) {
	isolate(t)
	for _, value := range []string{"Change-Plan", "change_plan", "-plan", "plan-", "a--b", strings.Repeat("a", 65), "${qory:light}"} {
		path := write(t, withWorkflows("  hello:\n    access: write\n    plan: \""+value+"\"\n"))
		_, err := Load(path)
		want := "Set workflows.hello.plan to an artifact type.\n" +
			"  An artifact type is lowercase letters and digits in groups joined by single hyphens, starting with a letter, at most 64 bytes.\n" +
			"  The value is \"" + value + "\".\n  workflows.hello is in " + path + "."
		if err == nil || err.Error() != want {
			t.Errorf("%q:\n%v\nwant:\n%s", value, err, want)
		}
	}
}

// TestLoadReadsDocker reads docker as written, and a workflow that leaves it out as
// false; a value that is no boolean, a quoted "yes" included, is refused.
func TestLoadReadsDocker(t *testing.T) {
	isolate(t)
	p, err := Load(write(t, withWorkflows("  a:\n    access: write\n    docker: true\n"+
		"  b:\n    access: write-no-push\n    docker: true\n"+
		"  c:\n    access: write\n    docker: false\n  d:\n    access: write\n  e:\n    access: read\n")))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"a": true, "b": true, "c": false, "d": false, "e": false, "none": false} {
		if got := p.DockerOf(name); got != want {
			t.Errorf("%s: DockerOf %v, want %v", name, got, want)
		}
	}
	for _, value := range []string{`"yes"`, `"true"`, "1", "[]", ""} {
		_, err := Load(write(t, withWorkflows("  a:\n    access: write\n    docker: "+value+"\n")))
		if err == nil || !strings.Contains(err.Error(), "Set each value in the file to the type its key takes.") {
			t.Errorf("docker: %s: %v", value, err)
		}
	}
}

// TestLoadRefusesDockerOnAWorkflowThatOnlyReads refuses docker: true on a workflow whose
// access is read or left out, with the fix first, the cause, and the file last. The error
// is compared whole. docker: false stays valid beside read.
func TestLoadRefusesDockerOnAWorkflowThatOnlyReads(t *testing.T) {
	isolate(t)
	for _, access := range []string{"", "    access: read\n"} {
		path := write(t, withWorkflows("  hello:\n"+access+"    docker: true\n"))
		_, err := Load(path)
		want := "Remove docker: true from the workflow hello, or give it write access.\n" +
			"  A read session gets no Docker daemon, and the access of hello is read.\n" +
			"  workflows.hello is in " + path + "."
		if err == nil || err.Error() != want {
			t.Errorf("access %q:\n%v\nwant:\n%s", access, err, want)
		}
	}
	if _, err := Load(write(t, withWorkflows("  hello:\n    access: read\n    docker: false\n"))); err != nil {
		t.Errorf("docker: false beside read: %v", err)
	}
}

// TestTheDockerRefusalFirstLineFitsWithTheLongestName is a workflow named with 55
// characters and docker: true beside read: the first line of the refusal has at most
// 98 characters, so it has at most 100 after the "✗ " that qory prints, and it starts
// with the fix.
func TestTheDockerRefusalFirstLineFitsWithTheLongestName(t *testing.T) {
	isolate(t)
	name := "a" + strings.Repeat("b", 54)
	_, err := Load(write(t, withWorkflows("  "+name+":\n    docker: true\n")))
	if err == nil {
		t.Fatal("no refusal")
	}
	first, _, _ := strings.Cut(err.Error(), "\n")
	if !strings.HasPrefix(first, "Remove docker: true from the workflow ") || len([]rune(first)) > exports.LineMax {
		t.Errorf("first line %q (%d characters), want the fix within %d", first, len([]rune(first)), exports.LineMax)
	}
}

// TestLoadRefusesABrokenWorkflow is Load ending with an error for a workflow name outside
// the contract's form, an access other than read, write-no-push or write, and a key a
// workflow does not have, time_limit among them: a dispatched run's time limit comes only
// from Qory Apiary.
func TestLoadRefusesABrokenWorkflow(t *testing.T) {
	isolate(t)
	for _, c := range []struct {
		body, want string
	}{
		{"  Hello: {}\n", "Change the workflow id \"Hello\".\n  A workflow id is a lower-case letter, then up to 54 lower-case letters, digits, and hyphens, 55 characters at most.\n  workflows is in {path}."},
		{"  hello_there: {}\n", "Change the workflow id \"hello_there\".\n  A workflow id is a lower-case letter, then up to 54 lower-case letters, digits, and hyphens, 55 characters at most.\n  workflows is in {path}."},
		{"  hello:\n    access: admin\n", "Set workflows.hello.access to a valid level.\n" +
			"  The levels are read, write-no-push, and write.\n  The value is \"admin\".\n" +
			"  workflows.hello is in {path}."},
		{"  hello:\n    access: Write\n", "Set workflows.hello.access to a valid level.\n" +
			"  The levels are read, write-no-push, and write.\n  The value is \"Write\".\n" +
			"  workflows.hello is in {path}."},
		{"  hello:\n    access: write\n    time_limit: 45m\n", `Key "time_limit" is not one qory-stack.yaml reads.`},
		{"  hello:\n    tier: fastest\n", "Set workflows.hello.tier to a valid tier.\n" +
			"  The tiers are light, balanced, and thinking.\n  The value is \"fastest\".\n" +
			"  workflows.hello is in {path}."},
		{"  hello:\n    prompt: x\n", `Key "prompt" is not one qory-stack.yaml reads.`},
	} {
		path := write(t, withWorkflows(c.body))
		_, err := Load(path)
		if err == nil || !strings.Contains(err.Error(), strings.ReplaceAll(c.want, "{path}", path)) {
			t.Errorf("%q: %v, want %q", c.body, err, c.want)
		}
	}
}

// TestExtendTakesTheBaseWorkflows is a checkout's qory.yaml extending a stack: the
// stack that composes has the base's workflows, with their names.
func TestExtendTakesTheBaseWorkflows(t *testing.T) {
	base := &Stack{Modules: []Module{{Name: "core", Source: Source{Path: "modules/core"}}}, Extending: &Extending{},
		Workflows: map[string]Workflow{"hello": {Name: "Say hello", Access: AccessWrite, Docker: true}}, Root: "/repo", File: "/repo/qory-stack.yaml"}
	p := &Stack{Extends: Source{Path: "../base"}, File: "/app/qory-stack.yaml"}
	out, err := Extend(base, p)
	if err != nil {
		t.Fatal(err)
	}
	if out.AccessOf("hello") != AccessWrite || out.Workflows["hello"].Name != "Say hello" || !out.DockerOf("hello") {
		t.Errorf("workflows %+v", out.Workflows)
	}
}

// TestTheSchemaTakesTheWorkflows validates stacks with workflows against
// stack.schema.json: a workflow name or an access that Load stops on fails, and so does
// a time_limit, which a workflow does not have.
func TestTheSchemaTakesTheWorkflows(t *testing.T) {
	s, err := jsonschema.NewCompiler().Compile("../../contracts/harness/v1/stack.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		body  string
		valid bool
	}{
		{"  hello: {}\n", true},
		{"  Hello: {}\n", false},
		{"  hello:\n    time_limit: 7h\n", false},
		{"  hello:\n    access: read\n", true},
		{"  hello:\n    access: write\n    time_limit: 7h\n", false},
		{"  hello:\n    access: write-no-push\n", true},
		{"  hello:\n    access: admin\n", false},
		{"  hello:\n    access: Write\n", false},
		{"  hello:\n    reviewers: [coder, tester]\n", true},
		{"  hello:\n    reviewers: []\n", false},
		{"  hello:\n    reviewers: [coder, coder]\n", false},
		{"  hello:\n    reviewers: coder\n", false},
		{"  hello:\n    reviewers: [coder]\n    review_group: reviewers\n", false},
		{"  hello:\n    tier: light\n", true},
		{"  hello:\n    tier: balanced\n", true},
		{"  hello:\n    tier: thinking\n    access: read\n", true},
		{"  hello:\n    tier: fastest\n", false},
		{"  hello:\n    tier: Thinking\n", false},
		{"  hello:\n    access: write\n    plan: change-plan\n", true},
		{"  hello:\n    access: write\n    plan: " + strings.Repeat("a", 64) + "\n", true},
		{"  hello:\n    access: write\n    plan: Change-Plan\n", false},
		{"  hello:\n    access: write\n    plan: a--b\n", false},
		{"  hello:\n    access: write\n    plan: " + strings.Repeat("a", 65) + "\n", false},
		{"  hello:\n    access: write\n    plan: \"\"\n", false},
		{"  hello:\n    access: write\n    plan: 3\n", false},
		{"  hello:\n    plan: change-plan\n", false},
		{"  hello:\n    access: read\n    plan: change-plan\n", false},
		{"  hello:\n    access: write-no-push\n    plan: change-plan\n", false},
		{"  hello:\n    access: write\n    docker: true\n", true},
		{"  hello:\n    access: write-no-push\n    docker: false\n", true},
		{"  hello:\n    docker: \"yes\"\n", false},
		{"  hello:\n    docker: 1\n", false},
		{"  hello:\n    prompt: x\n", false},
		{"  hello:\n    before_session: {artifact: check-lock, member: step_manifest, pinned_by: {artifact: check-criteria, member: criteria.version}, pushed_by: write-checks}\n", true},
		{"  hello:\n    before_session: {artifact: check-lock, member: step_manifest}\n", false},
		{"  hello:\n    before_session: {artifact: check-lock, member: step_manifest, pushed_by: write-checks}\n", false},
		{"  hello:\n    before_session: {artifact: check-lock, member: step_manifest, pinned_by: {artifact: check-criteria, member: criteria.version}}\n", false},
		{"  hello:\n    before_session: {artifact: Check-Lock, member: m, pinned_by: {artifact: check-criteria, member: criteria.version}, pushed_by: write-checks}\n", false},
		{"  hello:\n    before_session: {artifact: check-lock, member: a.b, pinned_by: {artifact: check-criteria, member: criteria.version}, pushed_by: write-checks}\n", false},
		{"  hello:\n    before_session: {artifact: check-lock, member: m, pinned_by: {artifact: c, member: a-b}, pushed_by: w}\n", false},
		{"  hello:\n    before_session: {artifact: check-lock, member: m, pinned_by: {artifact: c}, pushed_by: w}\n", false},
		{"  hello:\n    before_session: {artifact: check-lock, member: m, pinned_by: {artifact: c, member: m, x: y}, pushed_by: w}\n", false},
		{"  hello:\n    before_session: {artifact: check-lock, member: m, pinned_by: {artifact: c, member: m}, pushed_by: Write}\n", false},
		{"  hello:\n    before_session: {artifact: check-lock, member: m, pinned_by: {artifact: check-criteria, member: criteria.version}, pushed_by: write-checks, pin: x}\n", false},
		{"  hello:\n    before_session:\n", false},
	} {
		var doc any
		if err := yaml.Unmarshal([]byte(withWorkflows(c.body)), &doc); err != nil {
			t.Fatal(err)
		}
		if err := s.Validate(doc); (err == nil) != c.valid {
			t.Errorf("%q: %v, want valid %t", c.body, err, c.valid)
		}
	}
}

// TestNewComposeReadsTheWorkflowsOfADefinedStack is the harness section of a checkout's
// qory.yaml that defines a stack, with a target and modules: it may list workflows,
// read and checked as a stack file's are, with the same errors.
func TestNewComposeReadsTheWorkflowsOfADefinedStack(t *testing.T) {
	defined := func(w map[string]Workflow) *Stack {
		return &Stack{Target: Target{Runtimes: Runtimes{"claude"}}, Modules: []Module{{Name: "app"}}, Workflows: w}
	}
	p, err := compose(t, defined(map[string]Workflow{"fix": {Name: "Fix", Access: AccessWrite}, "review": {Name: "Review"}}))
	if err != nil {
		t.Fatal(err)
	}
	if p.AccessOf("fix") != AccessWrite || p.AccessOf("review") != AccessRead {
		t.Errorf("workflows %+v", p.Workflows)
	}
	for _, c := range []struct {
		w    Workflow
		want string
	}{
		{Workflow{Name: "Fix", Access: "admin"}, "to a valid level.\n" +
			"  The levels are read, write-no-push, and write.\n" +
			"  The value is \"admin\".\n  workflows.fix is in "},
	} {
		if _, err := compose(t, defined(map[string]Workflow{"fix": c.w})); err == nil || !strings.HasPrefix(err.Error(), "Set workflows.fix.") || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.w, err, c.want)
		}
	}
}

// TestNewComposeRefusesWorkflowsBesideExtends is the harness section of a checkout's
// qory.yaml that extends a stack and lists workflows: it is refused, since the section
// takes the workflows of its base.
func TestNewComposeRefusesWorkflowsBesideExtends(t *testing.T) {
	const want = "\n  A harness section that extends a stack takes the workflows of its base.\n  Both keys are in "
	_, err := compose(t, &Stack{Extends: Source{Path: "../base"}, Modules: []Module{{Name: "app"}}, Workflows: map[string]Workflow{"fix": {Access: AccessWrite}}})
	if err == nil || !strings.HasPrefix(err.Error(), "Remove workflows or extends.") || !strings.Contains(err.Error(), want) {
		t.Errorf("%v, want %q", err, want)
	}
}

// TestAWorkflowNameHasAtMost55Characters is the stack check at the limit: a name of 55
// characters loads and [WorkflowEntry] makes one of 64, and a name of 56 stops, with the
// limit and the name in the line.
func TestAWorkflowNameHasAtMost55Characters(t *testing.T) {
	isolate(t)
	limit := strings.Repeat("a", 55)
	if _, err := Load(write(t, withWorkflows("  "+limit+": {}\n"))); err != nil {
		t.Errorf("55 characters: %v", err)
	}
	if got := len(WorkflowEntry(limit)); got != 64 {
		t.Errorf("the prefixed name has %d characters, want 64", got)
	}
	over := limit + "a"
	want := `Change the workflow id "` + over + "\".\n  A workflow id is a lower-case letter, then up to 54 lower-case letters, digits, and hyphens, 55 characters at most."
	if _, err := Load(write(t, withWorkflows("  "+over+": {}\n"))); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("56 characters: %v\nwant %s", err, want)
	}
}

// TestWorkflowEntriesListThePrefixedNameFirst is the one rule the run's lookup and the
// compose's check read.
func TestWorkflowEntriesListThePrefixedNameFirst(t *testing.T) {
	if got := WorkflowEntries("deploy"); !slices.Equal(got, []string{"workflow-deploy", "deploy"}) {
		t.Errorf("got %q", got)
	}
}

// TestTheAccessRefusalFirstLineFitsWithTheLongestName is a workflow named with 55
// characters, the longest name, and an access that is no level: the first line of the
// refusal has at most 100 characters and starts with the fix.
func TestTheAccessRefusalFirstLineFitsWithTheLongestName(t *testing.T) {
	isolate(t)
	name := "a" + strings.Repeat("b", 54)
	_, err := Load(write(t, withWorkflows("  "+name+":\n    access: admin\n")))
	if err == nil {
		t.Fatal("no refusal")
	}
	first, _, _ := strings.Cut(err.Error(), "\n")
	want := "Set workflows." + name + ".access to a valid level."
	if first != want || len(first) > 100 {
		t.Errorf("first line %q (%d characters), want %q within 100", first, len(first), want)
	}
	if len(WorkflowEntry(name)) != 64 {
		t.Errorf("the entry name has %d characters, want 64", len(WorkflowEntry(name)))
	}
}

// TestTheTierRefusalFirstLineFitsWithTheLongestName is a workflow named with 55
// characters and a tier that is no tier: the first line of the refusal has at most 100
// characters and starts with the fix.
func TestTheTierRefusalFirstLineFitsWithTheLongestName(t *testing.T) {
	isolate(t)
	name := "a" + strings.Repeat("b", 54)
	_, err := Load(write(t, withWorkflows("  "+name+":\n    tier: fastest\n")))
	if err == nil {
		t.Fatal("no refusal")
	}
	first, _, _ := strings.Cut(err.Error(), "\n")
	want := "Set workflows." + name + ".tier to a valid tier."
	if first != want || len(first) > 100 {
		t.Errorf("first line %q (%d characters), want %q within 100", first, len(first), want)
	}
}

// beforeKeys are pinned_by and pushed_by of a valid before_session, as YAML flow keys.
const beforeKeys = "pinned_by: {artifact: check-criteria, member: criteria.version}, pushed_by: write-checks"

// TestLoadReadsBeforeSession reads before_session as written, in either YAML form, an
// alias of a string and of pinned_by as the value its anchor names, and a workflow with
// none as nil.
func TestLoadReadsBeforeSession(t *testing.T) {
	isolate(t)
	p, err := Load(write(t, withWorkflows("  verify:\n    before_session: {artifact: check-lock, member: step_manifest, "+beforeKeys+"}\n"+
		"  replay:\n    before_session:\n      artifact: &l a1\n      member: replay_2\n"+
		"      pinned_by: &p\n        artifact: b2\n        member: c\n      pushed_by: verify\n"+
		"  again:\n    before_session: {artifact: *l, member: step_manifest, pinned_by: *p, pushed_by: replay}\n  plain: {}\n")))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]*BeforeSession{
		"verify": {Artifact: "check-lock", Member: "step_manifest", PinnedBy: PinnedBy{Artifact: "check-criteria", Member: "criteria.version"}, PushedBy: "write-checks"},
		"replay": {Artifact: "a1", Member: "replay_2", PinnedBy: PinnedBy{Artifact: "b2", Member: "c"}, PushedBy: "verify"},
		"again":  {Artifact: "a1", Member: "step_manifest", PinnedBy: PinnedBy{Artifact: "b2", Member: "c"}, PushedBy: "replay"},
		"plain":  nil,
		"none":   nil,
	} {
		got := p.Workflows[name].BeforeSession
		if (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Errorf("%s: before_session %+v, want %+v", name, got, want)
		}
	}
}

// TestLoadRefusesABeforeSessionValueOutsideItsForm refuses each key of before_session with a
// value outside its form, a missing key included, with the fix first and the file last:
// artifact and pinned_by.artifact take an artifact type, member one name, pinned_by.member
// a dotted path, and pushed_by a workflow name. The error is compared whole.
func TestLoadRefusesABeforeSessionValueOutsideItsForm(t *testing.T) {
	isolate(t)
	artifactForm := "  An artifact type is lowercase letters and digits in groups joined by single hyphens, starting with a letter, at most 64 bytes.\n"
	artifact := "Set before_session.artifact to an artifact type.\n" + artifactForm
	member := "Set before_session.member to the member that has the step manifest, such as step_manifest.\n" +
		"  A member is one name of lowercase letters, digits, and underscores, starting with a letter.\n"
	pinArtifact := "Set before_session.pinned_by.artifact to an artifact type.\n" + artifactForm
	pinMember := "Set before_session.pinned_by.member to a member path, such as criteria.version.\n" +
		"  A member path is one name, or names joined by dots, each of lowercase letters, digits, and underscores, starting with a letter.\n"
	pushedBy := "Set before_session.pushed_by to a workflow id.\n" +
		"  A workflow id is a lower-case letter, then up to 54 lower-case letters, digits, and hyphens, 55 characters at most.\n"
	value := func(v string) string { return "  The value is \"" + v + "\".\n" }
	for _, c := range []struct{ body, want string }{
		{"artifact: Check-Lock, member: m, " + beforeKeys, artifact + value("Check-Lock")},
		{"artifact: check_lock, member: m, " + beforeKeys, artifact + value("check_lock")},
		{"artifact: a--b, member: m, " + beforeKeys, artifact + value("a--b")},
		{"artifact: " + strings.Repeat("a", 65) + ", member: m, " + beforeKeys, artifact + value(strings.Repeat("a", 65))},
		{"member: m, " + beforeKeys, artifact + value("")},
		{"artifact: check-lock, " + beforeKeys, member + value("")},
		{"artifact: check-lock, member: step-manifest, " + beforeKeys, member + value("step-manifest")},
		{"artifact: check-lock, member: steps.m, " + beforeKeys, member + value("steps.m")},
		{"artifact: check-lock, member: Step, " + beforeKeys, member + value("Step")},
		{"artifact: check-lock, member: _a, " + beforeKeys, member + value("_a")},
		{"artifact: check-lock, member: m, pushed_by: w", pinArtifact + value("")},
		{"artifact: check-lock, member: m, pinned_by: {artifact: C, member: v}, pushed_by: w", pinArtifact + value("C")},
		{"artifact: check-lock, member: m, pinned_by: {artifact: c}, pushed_by: w", pinMember + value("")},
		{"artifact: check-lock, member: m, pinned_by: {artifact: c, member: a..b}, pushed_by: w", pinMember + value("a..b")},
		{"artifact: check-lock, member: m, pinned_by: {artifact: c, member: a.}, pushed_by: w", pinMember + value("a.")},
		{"artifact: check-lock, member: m, pinned_by: {artifact: c, member: .a}, pushed_by: w", pinMember + value(".a")},
		{"artifact: check-lock, member: m, pinned_by: {artifact: c, member: A.b}, pushed_by: w", pinMember + value("A.b")},
		{"artifact: check-lock, member: m, pinned_by: {artifact: c, member: v}", pushedBy + value("")},
		{"artifact: check-lock, member: m, pinned_by: {artifact: c, member: v}, pushed_by: Write", pushedBy + value("Write")},
		{"artifact: check-lock, member: m, pinned_by: {artifact: c, member: v}, pushed_by: a" + strings.Repeat("b", 55), pushedBy + value("a"+strings.Repeat("b", 55))},
	} {
		path := write(t, withWorkflows("  verify:\n    before_session: {"+c.body+"}\n"))
		_, err := Load(path)
		want := c.want + "  workflows.verify is in " + path + "."
		if err == nil || err.Error() != want {
			t.Errorf("%s:\n%v\nwant:\n%s", c.body, err, want)
		}
	}
}

// TestLoadAcceptsADottedPinnedByMember reads pinned_by.member with one name and with names
// joined by dots.
func TestLoadAcceptsADottedPinnedByMember(t *testing.T) {
	isolate(t)
	for _, m := range []string{"version", "criteria.version", "a.b_2.c3"} {
		p, err := Load(write(t, withWorkflows("  verify:\n    before_session: {artifact: l, member: m, pinned_by: {artifact: c, member: "+m+"}, pushed_by: w}\n")))
		if err != nil || p.Workflows["verify"].BeforeSession.PinnedBy.Member != m {
			t.Errorf("%s: %+v, %v", m, p, err)
		}
	}
}

// TestLoadRefusesABrokenBeforeSession refuses a before_session or pinned_by with a key it
// does not have, with a value that is not a string, and one that is not a mapping, null
// included, as the schema does.
func TestLoadRefusesABrokenBeforeSession(t *testing.T) {
	isolate(t)
	for _, c := range []struct{ body, want string }{
		{"{artifact: check-lock, member: m, " + beforeKeys + ", pin: x}", `Key "pin" is not one qory-stack.yaml reads.`},
		{"{artifact: check-lock, member: m, pinned_by: {artifact: c, member: v, x: y}, pushed_by: w}", `Key "x" is not one qory-stack.yaml reads.`},
		{"{artifact: check-lock, member: 3, " + beforeKeys + "}", "cannot unmarshal !!int into string"},
		{"{artifact: check-lock, member: true, " + beforeKeys + "}", "cannot unmarshal !!bool into string"},
		{"{artifact: [a], member: m, " + beforeKeys + "}", "cannot unmarshal !!seq into string"},
		{"{artifact: check-lock, member: m, pinned_by: {artifact: c, member: 2}, pushed_by: w}", "cannot unmarshal !!int into string"},
		{"{artifact: check-lock, member: m, pinned_by: {artifact: c, member: v}, pushed_by: 7}", "cannot unmarshal !!int into string"},
		{"{artifact: check-lock, member: m, pinned_by: null, pushed_by: w}", "cannot unmarshal !!null into a mapping"},
		{"{artifact: check-lock, member: m, pinned_by: c, pushed_by: w}", "cannot unmarshal !!str into a mapping"},
		{"null", "cannot unmarshal !!null into a mapping"},
		{"", "cannot unmarshal !!null into a mapping"},
		{"check-lock", "cannot unmarshal !!str into a mapping"},
	} {
		_, err := Load(write(t, withWorkflows("  verify:\n    before_session: "+c.body+"\n")))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.body, err, c.want)
		}
	}
}

// TestTheBeforeSessionRefusalFirstLinesFitWithTheLongestName is a workflow named with 55
// characters: the first line of each before_session refusal has at most 100 characters.
func TestTheBeforeSessionRefusalFirstLinesFitWithTheLongestName(t *testing.T) {
	isolate(t)
	name := "a" + strings.Repeat("b", 54)
	for _, body := range []string{
		"{artifact: X, member: m, " + beforeKeys + "}",
		"{artifact: a, member: M, " + beforeKeys + "}",
		"{artifact: a, member: m, pinned_by: {artifact: X, member: v}, pushed_by: w}",
		"{artifact: a, member: m, pinned_by: {artifact: c, member: V}, pushed_by: w}",
		"{artifact: a, member: m, pinned_by: {artifact: c, member: v}, pushed_by: W}",
	} {
		_, err := Load(write(t, withWorkflows("  "+name+":\n    before_session: "+body+"\n")))
		if err == nil {
			t.Fatalf("%s: no refusal", body)
		}
		if first, _, _ := strings.Cut(err.Error(), "\n"); len(first) > 100 || !strings.HasPrefix(first, "Set before_session.") {
			t.Errorf("%s: first line %q (%d characters)", body, first, len(first))
		}
	}
}
