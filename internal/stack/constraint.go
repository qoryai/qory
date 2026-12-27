package stack

import (
	"slices"
	"strings"

	"golang.org/x/mod/semver"
	"gopkg.in/yaml.v3"

	"github.com/qoryai/qory/internal/exports"
)

// Constraint is the range of qory versions a document accepts, from its qory key:
//
//	qory: ">=0.3.0"
//	qory: ">=0.3.0 <0.4.0"
//
// One or more comparators separated by spaces, each an operator, >=, >, <=, < or =,
// followed by a version with or without a leading v. An allowed version satisfies every
// comparator. A bare version is refused, because one reader takes it for a minimum and
// another for an exact pin. The zero Constraint accepts every version and prints as "".
type Constraint struct {
	comparators []comparator
}

// comparator is one operator and the version it compares against, the version in the
// canonical form semver reads.
type comparator struct {
	op      string
	version string
}

// operators are the comparator operators, the two-character ones first so that a prefix
// match finds >= before >.
var operators = []string{">=", "<=", ">", "<", "="}

// ParseConstraint reads the value of a qory key. The error describes what a value looks
// like.
func ParseConstraint(s string) (Constraint, error) {
	var c Constraint
	if strings.TrimSpace(s) == "" {
		return c, exports.Refuse("Set qory to one or more comparators, such as >=0.3.0.", "qory is empty.", "qory is in "+exports.FilePlace+".")
	}
	for _, field := range strings.Fields(s) {
		var op string
		for _, o := range operators {
			if strings.HasPrefix(field, o) {
				op = o
				break
			}
		}
		if op == "" {
			return Constraint{}, exports.Refuse("Set qory to one or more comparators, such as >=0.3.0.", "The value is "+exports.Value(s, true)+".", "qory is in "+exports.FilePlace+".")
		}
		v := withV(strings.TrimPrefix(field, op))
		// A comparator names all three numbers and no build metadata, so that two
		// people read the same range: "0.3" is refused, "0.3.0-rc.1" is read.
		if !semver.IsValid(v) || semver.Canonical(v) != v {
			return Constraint{}, exports.Refuse("Write each version in qory as three numbers, such as 0.3.0.", "The value is "+exports.Value(s, true)+", and "+exports.Value(strings.TrimPrefix(field, op), true)+" is not a version.", "qory is in "+exports.FilePlace+".")
		}
		c.comparators = append(c.comparators, comparator{op, v})
	}
	return c, nil
}

// withV returns v with the leading v semver wants.
func withV(v string) string {
	if strings.HasPrefix(v, "v") {
		return v
	}
	return "v" + v
}

// Allows reports whether version, with or without a leading v, is inside the range. Build
// metadata on the version, such as +dirty, does not count. A version that does not parse
// is outside every non-empty range.
func (c Constraint) Allows(version string) bool {
	if len(c.comparators) == 0 {
		return true
	}
	v := withV(version)
	if !semver.IsValid(v) {
		return false
	}
	for _, cmp := range c.comparators {
		d := semver.Compare(v, cmp.version)
		var ok bool
		switch cmp.op {
		case ">=":
			ok = d >= 0
		case ">":
			ok = d > 0
		case "<=":
			ok = d <= 0
		case "<":
			ok = d < 0
		case "=":
			ok = d == 0
		}
		if !ok {
			return false
		}
	}
	return true
}

// Empty reports whether the constraint accepts every version: no qory key was set.
func (c Constraint) Empty() bool { return len(c.comparators) == 0 }

// String writes the range as a qory key contains it, the versions without the leading v.
func (c Constraint) String() string {
	parts := make([]string, 0, len(c.comparators))
	for _, cmp := range c.comparators {
		parts = append(parts, cmp.op+strings.TrimPrefix(cmp.version, "v"))
	}
	return strings.Join(parts, " ")
}

// Join returns a constraint that a version satisfies when it satisfies both. A comparator
// both contain is kept once, so a stack repeating its repository's range prints it once.
func (c Constraint) Join(other Constraint) Constraint {
	out := Constraint{comparators: append([]comparator{}, c.comparators...)}
	for _, cmp := range other.comparators {
		if !slices.Contains(out.comparators, cmp) {
			out.comparators = append(out.comparators, cmp)
		}
	}
	return out
}

// UnmarshalYAML reads the qory key. A value that is not a string, or that
// [ParseConstraint] refuses, is the error the document's reader prefixes with the path.
func (c *Constraint) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return exports.Refuse("Set qory to one or more comparators, such as >=0.3.0, as a string.", "The value of qory is not a string.", "qory is in "+exports.FilePlace+".")
	}
	parsed, err := ParseConstraint(s)
	if err != nil {
		return err
	}
	*c = parsed
	return nil
}

// MarshalYAML writes the range as [Constraint.String] does.
func (c Constraint) MarshalYAML() (any, error) { return c.String(), nil }

// IsZero reports whether the key is left out when the document is written.
func (c Constraint) IsZero() bool { return c.Empty() }
