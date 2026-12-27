package cmd

import (
	"fmt"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/stack"
	"github.com/qoryai/qory/internal/ui"
)

// versionError is the refusal of a document whose qory key excludes the running qory. It
// names the file, what in it wants the range, the range and the version, so the person
// knows which qory to install or whom to ask. [ExitCode] gives it [ExitVersion].
type versionError struct {
	file    string
	what    string
	want    stack.Constraint
	version string
}

// Error is the fix, then on an indented line the file, the version and the range.
func (e *versionError) Error() string {
	return fmt.Sprintf("Install qory %[4]s, or contact the owner of %[3]s.\n  %[1]s: this qory is %[2]s, and %[3]s wants %[4]s", e.file, e.version, e.what, e.want)
}

// qoryChecks checks the documents a command reads against the running qory, one call
// per document, and collects the row a compose prints for a build the check skips.
type qoryChecks struct {
	version string
	root    string // the checkout root a row shortens the file against
	rows    [][2]string
	seen    map[string]bool
}

// newQoryChecks starts the checks for the running build, in the checkout at root.
func newQoryChecks(root string) *qoryChecks {
	return &qoryChecks{version: checkedVersion(), root: root, seen: map[string]bool{}}
}

// check refuses a document whose range excludes the running qory. what names the range's
// owner in the message, "the stack" or "the base stack core@a1b2c3". A build without a
// definite version, one from source between tags, passes with a row saying the range
// was not checked; one row per file, since a checkout's qory.yaml is read as the
// configuration and as the stack.
func (c *qoryChecks) check(file, what string, want stack.Constraint) error {
	if want.Empty() {
		return nil
	}
	if c.version == "" {
		if !c.seen[file] {
			c.seen[file] = true
			c.rows = append(c.rows, [2]string{"qory", build().title() + "  (a build from source; not checked against " + want.String() + " in " + exports.Value(ui.Short(file, c.root), false) + ")"})
		}
		return nil
	}
	if !want.Allows(c.version) {
		return &versionError{file: file, what: what, want: want, version: c.version}
	}
	return nil
}

// checkedVersion is the version a qory key is checked against: the release version, or
// the tag Go stamped into a source build made at a clean tagged commit, as [build]
// reads them. It is "" for a build with no definite version: a source build between
// tags, which Go stamps with a pseudo-version, or one with no version at all.
func checkedVersion() string {
	b := build()
	if b.Source == "source" && pseudo(b.Version) {
		return ""
	}
	return b.Version
}

// retiredRows collects the documents a compose read under a retired apiVersion, one of
// [exports.RetiredAPIVersions], one row per document in the order they were read: the
// stack or the checkout's document, the configuration files, the base, the modules. The
// compose reads each as the current format all the same, and the row says so and names
// the line to write, so the person who owns the document learns it before a release
// stops reading the spelling. A checkout's qory.yaml is read as the configuration and as
// the document, and gets one row.
type retiredRows struct {
	root string
	seen map[string]bool
	rows [][2]string
}

func newRetiredRows(root string) *retiredRows {
	return &retiredRows{root: root, seen: map[string]bool{}}
}

// add records what, a file path or the name of a base or a module, as read under the
// retired spelling declared; "" is a document naming the current version and adds
// nothing.
func (r *retiredRows) add(what, declared string) {
	if declared == "" || r.seen[what] {
		return
	}
	r.seen[what] = true
	r.rows = append(r.rows, [2]string{"retired", exports.Value(ui.Short(what, r.root), false) + "  (apiVersion " + declared + "; read as " + stack.APIVersion + ", the line to write)"})
}
