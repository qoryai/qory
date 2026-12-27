package module

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/qoryai/qory/internal/stack"
)

// TestReadManifestReadsRolesAndProvides is a manifest with roles and provides by kind,
// then by role: both are read as written, and a manifest with neither has nil for both.
func TestReadManifestReadsRolesAndProvides(t *testing.T) {
	dir := tree(t, map[string]string{ManifestName: "apiVersion: qory.dev/v1alpha1\nname: typescript\nroles:\n  agents:\n    reviewer: one\n    reviewers: many\nprovides:\n  agents:\n    developer: typescript-developer\n    reviewers: [typescript-reviewer]\n  skills:\n    lint: eslint\n"})
	m, err := ReadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := (stack.Roles{"agents": {"reviewer": "one", "reviewers": "many"}}); !reflect.DeepEqual(m.Roles, want) {
		t.Errorf("roles = %v, want %v", m.Roles, want)
	}
	if want := (stack.Fills{One: stack.Roles{"agents": {"developer": "typescript-developer"}, "skills": {"lint": "eslint"}}, Many: stack.Groups{"agents": {"reviewers": {"typescript-reviewer"}}}}); !reflect.DeepEqual(m.Provides, want) {
		t.Errorf("provides = %v, want %v", m.Provides, want)
	}
	m, err = ReadManifest(tree(t, map[string]string{ManifestName: "apiVersion: qory.dev/v1alpha1\nname: core\n"}))
	if err != nil || m.Roles != nil || m.Provides.Len() != 0 {
		t.Errorf("a manifest without either: %+v, %v", m, err)
	}
}

// TestReadManifestRefusesRolesItDoesNotRead is each roles and provides value qory does
// not read: many for a kind other than agents, a list in roles, a list in provides for a
// kind other than agents, a flat <kind>/<role> key and an unknown kind. Each refusal
// starts with its fix and contains the manifest's path, with no path in front, and a
// name with an access key secret is printed as Forager's phrase. Read without a
// compose, the many refusal has "the module" for the module's name.
func TestReadManifestRefusesRolesItDoesNotRead(t *testing.T) {
	const head = "apiVersion: qory.dev/v1alpha1\nname: typescript\n"
	for _, c := range []struct{ body, want string }{
		{"roles:\n  skills:\n    x: many\n", "Set roles.skills.x of the module to one.\n  Only an agents role can be a group. The map is in {path}."},
		{"roles:\n  agents:\n    developer: [one, one]\n", "Set roles.agents.developer to one or many.\n  One entry fills a role and several fill a group, and roles.agents.developer is a list.\n  roles is in {path}."},
		{"provides:\n  skills:\n    lint: [a, b]\n", "Write one name for provides.skills.lint.\n  Only an agents role can be a group, and provides.skills.lint is a list.\n  provides is in {path}."},
		{"provides:\n  agents/developer: typescript-developer\n", "Write provides as provides.agents.developer: typescript-developer.\n  The keys of provides are kinds, and agents/developer is a kind and a role.\n  provides is in {path}."},
		{"provides:\n  mcp:\n    a: b\n", "Use agents, commands, or skills as a kind under provides.\n  provides has the kind \"mcp\", which is none of them.\n  provides is in {path}."},
		{"provides:\n  agents:\n    developer: qak_/x\n", "Set provides.agents.developer to an entry's name"},
		{"provides:\n  skills:\n    qak_x: [a, b]\n", "Write one name for provides.skills.(a name that contains an access key secret).\n"},
		{"roles:\n  skills:\n    qak_x: many\n", "Set roles.skills.(a name that contains an access key secret) of the module to one.\n  Only an agents role can be a group. The map is in {path}."},
		{"provides:\n  agents:\n    qak_x: a\n    qak_x: b\n", "Correct provides in the manifest.\n  "},
	} {
		dir := tree(t, map[string]string{ManifestName: head + c.body})
		_, err := ReadManifest(dir)
		want := strings.ReplaceAll(c.want, "{path}", filepath.Join(dir, ManifestName))
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%q: %v\nwant %q", c.body, err, want)
		}
		if err != nil && strings.Contains(err.Error(), "qak_") {
			t.Errorf("%q: the refusal contains the secret: %v", c.body, err)
		}
	}
}

// TestRolesRefusalsKeepTheFixLineShortUnderALongPath is a manifest under a directory of
// 150 characters with a roles or provides value qory does not read: the first line is
// the fix, at most 100 characters and with no path, and the last line has the path.
func TestRolesRefusalsKeepTheFixLineShortUnderALongPath(t *testing.T) {
	const head = "apiVersion: qory.dev/v1alpha1\nname: typescript\n"
	for _, body := range []string{
		"roles:\n  agents:\n    developer: [one, one]\n",
		"provides:\n  skills:\n    lint: [a, b]\n",
		"provides:\n  mcp:\n    a: b\n",
		"provides:\n  agents/developer: typescript-developer\n",
	} {
		dir := filepath.Join(t.TempDir(), strings.Repeat("d", 150))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, ManifestName)
		if err := os.WriteFile(path, []byte(head+body), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := ReadManifest(dir)
		if err == nil {
			t.Errorf("%q: no refusal", body)
			continue
		}
		lines := strings.Split(err.Error(), "\n")
		if n := utf8.RuneCountInString(lines[0]); n > 100 || strings.Contains(lines[0], dir) {
			t.Errorf("%q: the first line has %d characters, or the path: %s", body, n, lines[0])
		}
		if last := lines[len(lines)-1]; !strings.HasSuffix(last, " is in "+path+".") {
			t.Errorf("%q: the last line is %q, want it to end with the path", body, last)
		}
	}
}
