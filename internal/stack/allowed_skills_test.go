package stack

import (
	"reflect"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"
)

// TestLoadReadsTheAllowedSkills reads allowed_skills as names, as "*" alone, and as an
// empty list, which allows no skill; a stack that leaves the key out has nil, so a run
// takes the Claude Code rules.
func TestLoadReadsTheAllowedSkills(t *testing.T) {
	isolate(t)
	for _, c := range []struct {
		body string
		want []string
	}{
		{"allowed_skills: [review, visuals]\n", []string{"review", "visuals"}},
		{"allowed_skills: [\"*\"]\n", []string{AllSkills}},
		{"allowed_skills: []\n", []string{}},
		{"", nil},
	} {
		p, err := Load(write(t, valid+c.body))
		if err != nil {
			t.Fatalf("%q: %v", c.body, err)
		}
		if !reflect.DeepEqual(p.AllowedSkills, c.want) {
			t.Errorf("%q: the allowed skills are %#v, want %#v", c.body, p.AllowedSkills, c.want)
		}
	}
}

// TestLoadRefusesAPatternInTheAllowedSkills refuses "*" beside a name, in either order,
// and a name with * in it, with the fix first and the file last. The error is compared
// whole.
func TestLoadRefusesAPatternInTheAllowedSkills(t *testing.T) {
	isolate(t)
	for _, body := range []string{
		"allowed_skills: [\"*\", review]\n",
		"allowed_skills: [review, \"*\"]\n",
		"allowed_skills: [review-*]\n",
		"allowed_skills: [\"*review\"]\n",
	} {
		path := write(t, valid+body)
		_, err := Load(path)
		if want := "Set allowed_skills to skill names without *, or to \"*\" alone.\n  allowed_skills has * inside a name or beside other names.\n  allowed_skills is in " + path + "."; err == nil || err.Error() != want {
			t.Errorf("%q:\n%v\nwant:\n%s", body, err, want)
		}
	}
}

// TestTheSchemaTakesTheAllowedSkills validates stacks with allowed_skills against
// stack.schema.json: what Load reads passes, and what it refuses fails.
func TestTheSchemaTakesTheAllowedSkills(t *testing.T) {
	s, err := jsonschema.NewCompiler().Compile("../../contracts/harness/v1/stack.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		body  string
		valid bool
	}{
		{"[review, visuals]", true},
		{"[\"*\"]", true},
		{"[]", true},
		{"[\"*\", review]", false},
		{"[review-*]", false},
		{"review", false},
	} {
		var doc any
		if err := yaml.Unmarshal([]byte(valid+"allowed_skills: "+c.body+"\n"), &doc); err != nil {
			t.Fatal(err)
		}
		if err := s.Validate(doc); (err == nil) != c.valid {
			t.Errorf("%q: %v, want valid %t", c.body, err, c.valid)
		}
	}
}
