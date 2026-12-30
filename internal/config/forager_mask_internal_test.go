package config

import (
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

// TestShapeRefusalOfARuleItDoesNotName is the refusal of mask.shapes for a broken rule
// of the schema that no member's bound covers, such as a maximum length, and for one
// that no member is at, such as a required member: each starts with its fix and points
// to the docs, in words a person knows.
func TestShapeRefusalOfARuleItDoesNotName(t *testing.T) {
	const place = "mask.shapes is in forager.yaml."
	// A string is never in shown: the refusal leaves it out.
	shown := []map[string]string{{"min": "4"}}
	for _, c := range []struct {
		name string
		e    *jsonschema.ValidationError
		want string
	}{
		{"a member's rule", &jsonschema.ValidationError{InstanceLocation: []string{"shapes", "0", "min"}, ErrorKind: &kind.MaxLength{Got: 4, Want: 3}},
			"Fix mask.shapes[0].min.\n  min is 4, which a key shape does not allow; docs/run-settings.md, \"Key shapes and credential names\", lists the members.\n  " + place},
		{"a rule of a string", &jsonschema.ValidationError{InstanceLocation: []string{"shapes", "0", "prefix"}, ErrorKind: &kind.MaxLength{Got: 3, Want: 2}},
			"Fix mask.shapes[0].prefix.\n  prefix is a value, which a key shape does not allow; docs/run-settings.md, \"Key shapes and credential names\", lists the members.\n  " + place},
		{"an entry's rule", &jsonschema.ValidationError{InstanceLocation: []string{"shapes", "0"}, ErrorKind: &kind.Required{Missing: []string{"name"}}},
			"Fix mask.shapes.\n  An entry is not a key shape; docs/run-settings.md, \"Key shapes and credential names\", lists the members.\n  " + place},
	} {
		if got := shapeRefusal(c.e, shown, place); got == nil || got.Error() != c.want {
			t.Errorf("%s: %v, want %q", c.name, got, c.want)
		}
	}
}
