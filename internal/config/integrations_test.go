package config_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/integrations/contracts"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/integration"
)

// fixture is one of the integration contract's fixtures, read from contracts.FS of the
// github.com/qoryai/integrations module this one requires: github.json is what
// qory-github describe prints, and acme-tracker.json the least a description of a
// program on the machine contains.
func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := fs.ReadFile(contracts.FS, path.Join("fixtures", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// dollar is JSON's escape for $, the six characters an adapter's settings word holds in
// place of each $.
var dollar = string([]byte{'\\', 'u', '0', '0', '2', '4'})

// declared and expanded are the example of step 4 of "Declaring an integration" in
// contracts/integration/v1/README.md of qoryai/integrations: a declaration of
// qory-github and of a machine's own program, and the gateway's definitions it expands
// to.
const (
	declared = `gateway:
  integrations:
    github: {settings: {app_id: 123456, private_key_file: /etc/qory/github-app.pem}}
    tracker: {program: /opt/acme/bin/acme-tracker, settings: {project: "it's $X"}}
`
	expanded = `gateway:
  credentials:
    github:
      adapter: [qory-github, credential, --settings, '{"app_id":123456,"private_key_file":"/etc/qory/github-app.pem"}', --, "${argument}"]
      argument: '[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100}(,[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100})*'
      hosts: [github.com, api.github.com]
    tracker:
      adapter: [/opt/acme/bin/acme-tracker, credential, --settings, '{"project":"it''s \u0024X"}', --, "${argument}"]
      argument: '[A-Z]+'
      hosts: [tracker.acme.example]
`
)

// fakeIntegration writes a program named name into dir, which only its owner may
// write, that prints doc for describe and exits 64 for anything else, and returns its
// path with its links resolved.
func fakeIntegration(t *testing.T, dir, name, doc string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := "#!/bin/sh\ntest \"$1\" = describe || exit 64\ncat <<'EOF'\n" + doc + "\nEOF\n"
	if err := os.WriteFile(path, []byte(write), 0o755); err != nil {
		t.Fatal(err)
	}
	return resolved(t, path)
}

// resolved is path with its symbolic links resolved, the path Expand starts a program by.
func resolved(t *testing.T, path string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// onPath puts a new directory at the head of the PATH and returns it.
func onPath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

// expand loads forager.yaml and expands its integrations.
func expand(t *testing.T) (*config.Forager, error) {
	t.Helper()
	c, err := config.Load(t.TempDir(), true)
	if err != nil {
		return nil, err
	}
	return c.Forager, c.Forager.Expand(context.Background(), config.Expansion{})
}

// TestADeclarationExpandsAsTheIntegrationContractDefines declares qory-github with no
// program, found on the PATH, and a program of the machine's own by its path, and
// expands them to the definitions of the contract's example, each program by the path it
// was found at; config lists both.
func TestADeclarationExpandsAsTheIntegrationContractDefines(t *testing.T) {
	hermetic(t)
	program := fakeIntegration(t, onPath(t), "qory-github", fixture(t, "github.json"))
	tracker := fakeIntegration(t, t.TempDir(), "acme-tracker", fixture(t, "acme-tracker.json"))
	path := foragerFile(t, strings.ReplaceAll(declared, "/opt/acme/bin/acme-tracker", tracker))
	r, err := expand(t)
	if err != nil {
		t.Fatal(err)
	}
	var want struct {
		Gateway struct {
			Credentials map[string]struct {
				Adapter  []string
				Argument string
				Hosts    []string
			}
		}
	}
	if err := yaml.Unmarshal([]byte(expanded), &want); err != nil {
		t.Fatal(err)
	}
	if len(r.Credentials) != 2 {
		t.Fatalf("credentials %+v", r.Credentials)
	}
	for i, key := range []string{"github", "tracker"} {
		w := want.Gateway.Credentials[key]
		w.Adapter[0] = map[string]string{"github": program, "tracker": tracker}[key]
		got := r.Credentials[i]
		if got.Name != key || strings.Join(got.Adapter, "\n") != strings.Join(w.Adapter, "\n") || got.Argument != w.Argument || strings.Join(got.Hosts, " ") != strings.Join(w.Hosts, " ") || got.Integration != key {
			t.Errorf("expanded to %+v\nwant %+v", got, w)
		}
	}
	rows := map[string]config.Row{}
	c, _ := config.Load(t.TempDir(), true)
	if err := c.Forager.Expand(context.Background(), config.Expansion{}); err != nil {
		t.Fatal(err)
	}
	for _, row := range c.Rows() {
		rows[row.Key] = row
	}
	for key, want := range map[string]string{"gateway.credentials.github": "integration github", "gateway.integrations.github": program + " dev"} {
		if rows[key].Value != want || rows[key].Origin != path {
			t.Errorf("%s: %+v, want %q from %s", key, rows[key], want, path)
		}
	}
}

// TestAnIntegrationOfYourOwnIsNamedByItsPath declares a machine's own program by its
// path, under a key other than its name, with no settings, and keeps the settings'
// order as written, every $ in them written as JSON's six-character escape for it.
func TestAnIntegrationOfYourOwnIsNamedByItsPath(t *testing.T) {
	hermetic(t)
	program := fakeIntegration(t, t.TempDir(), "acme-tracker", fixture(t, "acme-tracker.json"))
	foragerFile(t, "gateway:\n  integrations:\n    tracker:\n      program: "+program+"\n    board:\n      program: "+program+"\n      settings:\n        url: https://tracker.acme.example/$team\n        depth: 2\n        labels: [a, b]\n        nested: {on: true, none: null, ratio: 1.5}\n")
	r, err := expand(t)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Credentials) != 2 {
		t.Fatalf("credentials %+v", r.Credentials)
	}
	for i, want := range []struct{ name, settings string }{
		{"tracker", `{}`},
		{"board", `{"url":"https://tracker.acme.example/` + dollar + `team","depth":2,"labels":["a","b"],"nested":{"on":true,"none":null,"ratio":1.5}}`},
	} {
		c := r.Credentials[i]
		if strings.Contains(c.Adapter[3], "$") {
			t.Errorf("%s: the settings word %q contains a $", want.name, c.Adapter[3])
		}
		adapter := []string{program, "credential", "--settings", want.settings, "--", "${argument}"}
		if c.Name != want.name || strings.Join(c.Adapter, "\n") != strings.Join(adapter, "\n") || c.Argument != "[A-Z]+" || strings.Join(c.Hosts, " ") != "tracker.acme.example" {
			t.Errorf("%s expanded to %+v, want the adapter %q", want.name, c, adapter)
		}
	}
}

// TestTheFilesOwnCredentialWins declares an integration under a name the credentials
// section defines too: the file's definition stands, Shadowed names the key, config
// lists the integration as shadowed, and the integration is still described and its
// settings checked.
func TestTheFilesOwnCredentialWins(t *testing.T) {
	hermetic(t)
	program := fakeIntegration(t, onPath(t), "qory-github", fixture(t, "github.json"))
	foragerFile(t, "gateway:\n  credentials:\n    github:\n      env: GH_TOKEN\n      hosts: [api.github.com]\n      auth: {scheme: bearer}\n  integrations:\n    github: {settings: {app_id: 1, private_key_file: /k.pem}}\n")
	r, err := expand(t)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Credentials) != 1 || r.Credentials[0].Env != "GH_TOKEN" || r.Credentials[0].Integration != "" {
		t.Errorf("credentials %+v", r.Credentials)
	}
	if got := r.Shadowed(); len(got) != 1 || got[0] != "github" {
		t.Errorf("shadowed %v", got)
	}
	for _, row := range r.Rows() {
		if row.Key == "gateway.integrations.github" && row.Value != program+" dev, shadowed by gateway.credentials.github" {
			t.Errorf("row %+v", row)
		}
	}
	foragerFile(t, "gateway:\n  credentials:\n    github:\n      env: GH_TOKEN\n      hosts: [api.github.com]\n      auth: {scheme: bearer}\n  integrations:\n    github: {settings: {app_id: 1}}\n")
	if _, err := expand(t); err == nil || !strings.Contains(err.Error(), "settings.private_key_file is required") {
		t.Errorf("settings of a shadowed integration: %v", err)
	}
	foragerFile(t, "gateway:\n  integrations:\n    github: {settings: {app_id: 1, private_key_file: /k.pem}}\n")
	if r, err := expand(t); err != nil || len(r.Shadowed()) != 0 {
		t.Errorf("an integration alone is shadowed: %v, %v", r.Shadowed(), err)
	}
}

// TestTheSettingsWordIsCompactJSONWithEveryDollarEscaped writes settings with $, &, <,
// > and the two Unicode line separators and expands them to the word step 4 of the
// integration contract's "Declaring an integration" defines: compact JSON as
// encoding/json writes it, its escapes included, then every $ written \u0024.
func TestTheSettingsWordIsCompactJSONWithEveryDollarEscaped(t *testing.T) {
	hermetic(t)
	fakeIntegration(t, onPath(t), "qory-github", fixture(t, "github.json"))
	key := "/k/a&b<c>$d" + string(rune(0x2028)) + string(rune(0x2029)) + ".pem"
	foragerFile(t, "gateway:\n  integrations:\n    github:\n      settings: {app_id: 123456, private_key_file: \"/k/a&b<c>$d\\L\\P.pem\"}\n")
	r, err := expand(t)
	if err != nil {
		t.Fatal(err)
	}
	u := func(hex string) string { return string([]byte{'\\', 'u'}) + hex }
	golden := `{"app_id":123456,"private_key_file":"/k/a` + u("0026") + `b` + u("003c") + `c` + u("003e") + dollar + `d` + u("2028") + u("2029") + `.pem"}`
	settings, err := json.Marshal(struct {
		AppID          int64  `json:"app_id"`
		PrivateKeyFile string `json:"private_key_file"`
	}{123456, key})
	if err != nil {
		t.Fatal(err)
	}
	marshalled := bytes.ReplaceAll(settings, []byte("$"), []byte(dollar))
	word := []byte(r.Credentials[0].Adapter[3])
	if !bytes.Equal(word, []byte(golden)) || !bytes.Equal(word, marshalled) {
		t.Errorf("settings word %s\nwant       %s\nmarshalled %s", word, golden, marshalled)
	}
}

// TestAProgramIsFoundWhereOnlyItsOwnerCanChangeIt refuses a program in or under the
// workspace, found there directly or through a link, and named through a path that
// differs from the workspace's; a program every user may write, found through a link;
// one in a directory every user may write; and one found through a relative entry of
// the PATH, which the error names. The rule itself is TestTheRuleOfWhoMayChangeAProgram.
func TestAProgramIsFoundWhereOnlyItsOwnerCanChangeIt(t *testing.T) {
	hermetic(t)
	doc := fixture(t, "acme-tracker.json")
	workspace := t.TempDir()
	inside := fakeIntegration(t, filepath.Join(workspace, "bin"), "acme-tracker", doc)
	linked := onPath(t)
	if err := os.Symlink(inside, filepath.Join(linked, "qory-linked")); err != nil {
		t.Fatal(err)
	}
	// The workspace by its resolved name, the program by the name the test was given.
	realWorkspace := resolved(t, workspace)
	writable := t.TempDir()
	fakeIntegration(t, writable, "acme-tracker", doc)
	if err := os.Chmod(writable, 0o777); err != nil {
		t.Fatal(err)
	}
	everyone := fakeIntegration(t, t.TempDir(), "acme-tracker", doc)
	if err := os.Chmod(everyone, 0o757); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(everyone, filepath.Join(linked, "qory-everyone")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ body, ws, want string }{
		{"gateway: {integrations: {tracker: {program: " + filepath.Join(workspace, "bin", "acme-tracker") + "}}}\n", workspace, inside + ", inside " + workspace + ", which a run may write"},
		{"gateway: {integrations: {tracker: {program: " + filepath.Join(workspace, "bin", "acme-tracker") + "}}}\n", realWorkspace, "inside " + realWorkspace + ", which a run may write"},
		{"gateway: {integrations: {linked: {}}}\n", workspace, "qory-linked is " + inside + ", inside " + workspace + ", which a run may write"},
		{"gateway: {integrations: {tracker: {program: " + filepath.Join(writable, "acme-tracker") + "}}}\n", workspace, resolved(t, writable) + " may be written by every user"},
		{"gateway: {integrations: {everyone: {}}}\n", workspace, "qory-everyone is " + everyone + ", and " + everyone + " may be written by every user"},
	} {
		foragerFile(t, c.body)
		conf, err := config.Load(t.TempDir(), true)
		if err != nil {
			t.Fatal(err)
		}
		if err := conf.Forager.Expand(context.Background(), config.Expansion{Workspace: []string{c.ws}}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.body, err, c.want)
		}
	}
	dir := t.TempDir()
	fakeIntegration(t, filepath.Join(dir, "rel"), "qory-rel", doc)
	fakeIntegration(t, dir, "qory-dot", doc)
	t.Chdir(dir)
	t.Setenv("PATH", "rel"+string(os.PathListSeparator)+"."+string(os.PathListSeparator)+os.Getenv("PATH"))
	for key, want := range map[string]string{
		"rel": `qory-rel is found as rel/qory-rel through the PATH entry "rel", which is relative`,
		"dot": `qory-dot is found as ./qory-dot through the PATH entry ".", which is relative`,
	} {
		foragerFile(t, "gateway: {integrations: {"+key+": {}}}\n")
		if _, err := expand(t); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("a relative entry of the PATH: %v, want %q", err, want)
		}
	}
}

// TestTheProgramsVersionIsPrintable describes a program whose version holds a
// terminal's escape: the version config lists has ? in its place.
func TestTheProgramsVersionIsPrintable(t *testing.T) {
	hermetic(t)
	escape := string([]byte{0x5c}) + "u001b"
	program := fakeIntegration(t, onPath(t), "qory-tracker", strings.Replace(fixture(t, "acme-tracker.json"), `"0.1.0"`, `"0.1.0`+escape+`[2J"`, 1))
	foragerFile(t, "gateway: {integrations: {tracker: {}}}\n")
	r, err := expand(t)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range r.Rows() {
		if row.Key == "gateway.integrations.tracker" && row.Value != program+" 0.1.0?[2J" {
			t.Errorf("row %q", row.Value)
		}
	}
}

// TestARelativeLinkIsFollowedFromWhereItStands finds qory-rel in a PATH directory that
// is itself a link, pbin to real/bin, where qory-rel links to ../lib/qory-rel: the
// target is taken from real/bin, so the program is real/lib/qory-rel, and that
// directory is the one checked. A program as many links away as the most followed, 40
// and 3 here, is found, and one more is refused.
func TestARelativeLinkIsFollowedFromWhereItStands(t *testing.T) {
	hermetic(t)
	base := t.TempDir()
	program := fakeIntegration(t, filepath.Join(base, "real", "lib"), "qory-rel", fixture(t, "acme-tracker.json"))
	if err := os.MkdirAll(filepath.Join(base, "real", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		filepath.Join(base, "real", "bin", "qory-rel"): filepath.Join("..", "lib", "qory-rel"),
		filepath.Join(base, "pbin"):                    filepath.Join("real", "bin"),
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", filepath.Join(base, "pbin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	foragerFile(t, "gateway: {integrations: {rel: {}}}\n")
	if r, err := expand(t); err != nil || r.Integrations[0].Path != program {
		t.Fatalf("found %+v, %v; want %s", r, err, program)
	}
	if err := os.Chmod(filepath.Dir(program), 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := expand(t); err == nil || !strings.Contains(err.Error(), "and "+filepath.Dir(program)+" may be written by every user") {
		t.Errorf("the link's own directory: %v", err)
	}
	if err := os.Chmod(filepath.Dir(program), 0o755); err != nil {
		t.Fatal(err)
	}
	config.LowerMaxLinks(t, 3)
	chain := t.TempDir()
	next := program
	for i := range 4 {
		link := filepath.Join(chain, fmt.Sprintf("l%d", i))
		if err := os.Symlink(next, link); err != nil {
			t.Fatal(err)
		}
		next = link
		foragerFile(t, "gateway: {integrations: {far: {program: "+next+"}}}\n")
		_, err := expand(t)
		switch links := i + 1; {
		case links <= 3 && err != nil:
			t.Errorf("%d links, the most followed: %v", links, err)
		case links > 3 && (err == nil || !strings.HasPrefix(err.Error(), "Fix the program of gateway.integrations.far.\n  "+next+" leads through more than 3 links.")):
			t.Errorf("%d links, more than the most: %v", links, err)
		}
	}
	// A program that is itself a file a run may write is named once, by what it is.
	foragerFile(t, "gateway: {integrations: {rel: {program: "+program+"}}}\n")
	conf, err := config.Load(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := conf.Forager.Expand(context.Background(), config.Expansion{Workspace: []string{program}}); err == nil || !strings.HasPrefix(err.Error(), "Fix the program of gateway.integrations.rel.\n  "+program+", which a run may write; qory runs an integration from outside the checkout and the container's read-write mounts.") {
		t.Errorf("a program that is a mounted file: %v", err)
	}
}

// TestAFailedExpandRunsAgain expands a file whose program fails, then, the program
// mended, expands the same file again: the second call describes and defines.
func TestAFailedExpandRunsAgain(t *testing.T) {
	hermetic(t)
	dir := onPath(t)
	if err := os.WriteFile(filepath.Join(dir, "qory-tracker"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	foragerFile(t, "gateway: {integrations: {tracker: {}}}\n")
	c, err := config.Load(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Forager.Expand(context.Background(), config.Expansion{}); err == nil {
		t.Fatal("a program that fails expanded")
	}
	fakeIntegration(t, dir, "qory-tracker", fixture(t, "acme-tracker.json"))
	if err := c.Forager.Expand(context.Background(), config.Expansion{}); err != nil || len(c.Forager.Credentials) != 1 || c.Forager.Credentials[0].Name != "tracker" {
		t.Errorf("the second call: %+v, %v", c.Forager.Credentials, err)
	}
}

// TestOnlyTheSelectedIntegrationsAreDescribed declares a broken integration beside one
// that describes: selecting the second alone expands it and leaves the first alone,
// selecting none describes neither, and selecting the first is refused.
func TestOnlyTheSelectedIntegrationsAreDescribed(t *testing.T) {
	hermetic(t)
	dir := onPath(t)
	fakeIntegration(t, dir, "qory-tracker", fixture(t, "acme-tracker.json"))
	if err := os.WriteFile(filepath.Join(dir, "qory-broken"), []byte("#!/bin/sh\necho 'the settings file is missing' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	foragerFile(t, "gateway: {integrations: {tracker: {}, broken: {}}}\n")
	for _, c := range []struct {
		only    string
		ok      bool
		defines int
	}{{"tracker", true, 1}, {"broken", false, 0}, {"", true, 0}} {
		conf, err := config.Load(t.TempDir(), true)
		if err != nil {
			t.Fatal(err)
		}
		err = conf.Forager.Expand(context.Background(), config.Expansion{Only: func(key string) bool { return key == c.only }})
		if (err == nil) != c.ok {
			t.Errorf("only %q: %v", c.only, err)
		}
		if c.ok && len(conf.Forager.Credentials) != c.defines {
			t.Errorf("only %q defined %+v", c.only, conf.Forager.Credentials)
		}
	}
}

// TestChangeNounIsTheWordOfTheIntegrationOfTheHost expands an integration whose
// credential hosts are tracker.acme.example and whose source role has words for the
// kind pull-request: ChangeNoun returns them for that host and kind. It returns nil for
// another host, for a kind with no words, for an integration that Only skipped, before
// Expand, and for a nil Forager.
func TestChangeNounIsTheWordOfTheIntegrationOfTheHost(t *testing.T) {
	hermetic(t)
	var doc, source map[string]any
	if err := json.Unmarshal([]byte(fixture(t, "acme-tracker.json")), &doc); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(fixture(t, "example-source-change-kinds.json")), &source); err != nil {
		t.Fatal(err)
	}
	doc["roles"].(map[string]any)["source"] = source["roles"].(map[string]any)["source"]
	both, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	fakeIntegration(t, onPath(t), "qory-tracker", string(both))
	foragerFile(t, "gateway: {integrations: {tracker: {}}}\n")
	load := func() *config.Forager {
		conf, err := config.Load(t.TempDir(), true)
		if err != nil {
			t.Fatal(err)
		}
		return conf.Forager
	}
	r := load()
	if got := r.ChangeNoun("tracker.acme.example", "pull-request"); got != nil {
		t.Errorf("before Expand: %+v", got)
	}
	if err := r.Expand(context.Background(), config.Expansion{}); err != nil {
		t.Fatal(err)
	}
	want := integration.Noun{One: "pull request", Other: "pull requests"}
	for _, system := range []string{"tracker.acme.example", "Tracker.Acme.Example"} {
		if got := r.ChangeNoun(system, "pull-request"); got == nil || *got != want {
			t.Errorf("ChangeNoun(%q, pull-request) = %+v, want %+v", system, got, want)
		}
	}
	for _, c := range [][2]string{{"other.acme.example", "pull-request"}, {"tracker.acme.example", "reply"}, {"tracker.acme.example", ""}} {
		if got := r.ChangeNoun(c[0], c[1]); got != nil {
			t.Errorf("ChangeNoun(%q, %q) = %+v, want nil", c[0], c[1], got)
		}
	}
	skipped := load()
	if err := skipped.Expand(context.Background(), config.Expansion{Only: func(string) bool { return false }}); err != nil {
		t.Fatal(err)
	}
	if got := skipped.ChangeNoun("tracker.acme.example", "pull-request"); got != nil {
		t.Errorf("an integration that Only skipped: %+v", got)
	}
	if got := (*config.Forager)(nil).ChangeNoun("tracker.acme.example", "pull-request"); got != nil {
		t.Errorf("a nil Forager: %+v", got)
	}
}

// forgeDescription is a description with the credential hosts tracker.acme.example and,
// for the kind pull-request, the word one and its plural with an s.
func forgeDescription(t *testing.T, one string) string {
	t.Helper()
	var doc, source map[string]any
	if err := json.Unmarshal([]byte(fixture(t, "acme-tracker.json")), &doc); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(fixture(t, "example-source-change-kinds.json")), &source); err != nil {
		t.Fatal(err)
	}
	role := source["roles"].(map[string]any)["source"].(map[string]any)
	role["change_nouns"] = map[string]any{"pull-request": map[string]any{"one": one, "other": one + "s"}}
	doc["roles"].(map[string]any)["source"] = role
	both, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(both)
}

// TestChangeNounTakesTheFirstIntegrationOfTheFile declares two integrations with the same
// credential host and other words: ChangeNoun returns the words of the one that
// forager.yaml lists first, in both orders.
func TestChangeNounTakesTheFirstIntegrationOfTheFile(t *testing.T) {
	hermetic(t)
	dir := onPath(t)
	fakeIntegration(t, dir, "qory-alpha", forgeDescription(t, "merge request"))
	fakeIntegration(t, dir, "qory-beta", forgeDescription(t, "patch"))
	for _, c := range []struct{ file, want string }{
		{"gateway: {integrations: {alpha: {}, beta: {}}}\n", "merge request"},
		{"gateway: {integrations: {beta: {}, alpha: {}}}\n", "patch"},
	} {
		foragerFile(t, c.file)
		conf, err := config.Load(t.TempDir(), true)
		if err != nil {
			t.Fatal(err)
		}
		if err := conf.Forager.Expand(context.Background(), config.Expansion{}); err != nil {
			t.Fatal(err)
		}
		if got := conf.Forager.ChangeNoun("tracker.acme.example", "pull-request"); got == nil || got.One != c.want {
			t.Errorf("%s: ChangeNoun = %+v, want %q", c.file, got, c.want)
		}
	}
}

// TestChangeNounCountsAnIntegrationWhoseCredentialTheFileDefines declares an integration
// whose name the credentials section defines too: Expand describes it and defines no
// credential for it, and ChangeNoun still returns its words for its host.
func TestChangeNounCountsAnIntegrationWhoseCredentialTheFileDefines(t *testing.T) {
	hermetic(t)
	fakeIntegration(t, onPath(t), "qory-tracker", forgeDescription(t, "merge request"))
	foragerFile(t, "gateway:\n  credentials:\n    tracker:\n      env: TRACKER_TOKEN\n      hosts: [other.acme.example]\n      auth: {scheme: bearer}\n  integrations:\n    tracker: {}\n")
	conf, err := config.Load(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	r := conf.Forager
	if err := r.Expand(context.Background(), config.Expansion{}); err != nil {
		t.Fatal(err)
	}
	if len(r.Credentials) != 1 || len(r.Shadowed()) != 1 {
		t.Fatalf("the credentials are %+v and the shadowed keys %v, want the file's credential alone", r.Credentials, r.Shadowed())
	}
	if got := r.ChangeNoun("tracker.acme.example", "pull-request"); got == nil || got.One != "merge request" {
		t.Errorf("ChangeNoun at the integration's host = %+v, want merge request", got)
	}
	if got := r.ChangeNoun("other.acme.example", "pull-request"); got != nil {
		t.Errorf("ChangeNoun at the host of the file's credential = %+v, want nil", got)
	}
}

// TestAnUnknownRoleIsLeftAlone expands the credential role of a program that plays
// another as well, and refuses a program that plays none qory knows, since it would
// define nothing.
func TestAnUnknownRoleIsLeftAlone(t *testing.T) {
	hermetic(t)
	dir := onPath(t)
	fakeIntegration(t, dir, "qory-tracker", strings.Replace(fixture(t, "acme-tracker.json"), `"roles": {`, `"roles": {"example_role": {},`, 1))
	foragerFile(t, "gateway:\n  integrations:\n    tracker: {}\n")
	if r, err := expand(t); err != nil || len(r.Credentials) != 1 || r.Credentials[0].Name != "tracker" {
		t.Errorf("a role beside the credential: %+v, %v", r, err)
	}
	fakeIntegration(t, dir, "qory-queue", `{"version": 1, "name": "queue", "title": "Queue", "program_version": "1", "settings": {"type": "object"}, "roles": {"example_role": {}, "another_role": {}}}`)
	path := foragerFile(t, "gateway:\n  integrations:\n    queue:\n")
	if _, err := expand(t); err == nil || err.Error() != "Remove gateway.integrations.queue, or give it a program that defines a credential.\n  qory-queue plays the roles another_role and example_role, none of which qory expands, and defines nothing.\n  gateway.integrations.queue is in "+path+"." {
		t.Errorf("no known role: %v", err)
	}
}

// TestExpandRefusesWhatDoesNotDescribe is every program that gives no description:
// one not found, one that fails with its line on standard error, one that prints what
// is not JSON, one whose description the contract refuses, and settings the description
// refuses, a secret among them, named without its value.
func TestExpandRefusesWhatDoesNotDescribe(t *testing.T) {
	hermetic(t)
	dir := onPath(t)
	failing := filepath.Join(dir, "qory-failing")
	if err := os.WriteFile(failing, []byte("#!/bin/sh\necho 'the key file /k.pem is readable by others' >&2\necho 'a second line' >&2\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeIntegration(t, dir, "qory-garbled", "{\"version\": 1,")
	fakeIntegration(t, dir, "qory-v2", strings.Replace(fixture(t, "acme-tracker.json"), `"version": 1,`, `"version": 2,`, 1))
	fakeIntegration(t, dir, "qory-github", fixture(t, "github.json"))
	for _, c := range []struct{ body, want string }{
		{"gateway:\n  integrations:\n    absent: {}\n", "Fix the program of gateway.integrations.absent.\n  qory-absent is not on the PATH; install it there, or set program to its path."},
		{"gateway:\n  integrations:\n    x: {program: /nonexistent/acme-x}\n", "Fix the program of gateway.integrations.x.\n  /nonexistent/acme-x is not a program this user may run."},
		{"gateway:\n  integrations:\n    failing: {}\n", "Fix the program of gateway.integrations.failing.\n  " + resolved(t, failing) + " describe: exit status 3: the key file /k.pem is readable by others."},
		{"gateway:\n  integrations:\n    garbled: {}\n", "describe did not print one JSON document: unexpected EOF."},
		{"gateway:\n  integrations:\n    v2: {}\n", "describe printed a description the integration contract refuses: at '/version': value must be 1."},
		{"gateway:\n  integrations:\n    github: {settings: {app_id: 1, private_key_file: /k.pem, private_key: NOT-A-REAL-KEY}}\n", "Set the settings of gateway.integrations.github as its program describes them.\n  Settings.private_key is a secret, and the settings go on a command line; set private_key_file, the path of a file that contains it, in its place."},
		{"gateway:\n  integrations:\n    github: {settings: {app_id: NOT A VALID ID, private_key_file: /k.pem}}\n", "Set the settings of gateway.integrations.github as its program describes them.\n  The settings are not what github takes: settings.app_id breaks the schema's pattern."},
		{"gateway:\n  integrations:\n    github: {settings: {app_id: 1, private_key_file: /k.pem, permissions: {contents: NOT-A-LEVEL}}}\n", "Set the settings of gateway.integrations.github as its program describes them.\n  The settings are not what github takes: settings.permissions.contents breaks the schema's enum."},
	} {
		path := foragerFile(t, c.body)
		_, err := expand(t)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), path) {
			t.Errorf("%q: error %v, want one naming the file and %q", c.body, err, c.want)
			continue
		}
		if strings.Contains(err.Error(), "NOT") || strings.Contains(err.Error(), "a second line") {
			t.Errorf("%q: the error carries more than it should: %v", c.body, err)
		}
	}
}

// TestIntegrationsSectionRefusesAMistake is every refusal of the section as written,
// before any program runs.
func TestIntegrationsSectionRefusesAMistake(t *testing.T) {
	hermetic(t)
	for _, c := range []struct{ body, want string }{
		{"gateway: {integrations: [github]}\n", "Set gateway.integrations to a mapping from a name to an integration.\n  It is not a mapping."},
		{"gateway: {integrations: {acme.tracker: {}}}\n", "Rename each integration of gateway.integrations to 1 to 64 of a-z, 0-9, underscore, and dash.\n  \"acme.tracker\" is not one. A name starts with a letter or a digit."},
		{"gateway: {integrations: {GitHub: {}}}\n", "Rename each integration of gateway.integrations to 1 to 64 of a-z, 0-9, underscore, and dash.\n  \"GitHub\" is not one. A name starts with a letter or a digit."},
		{"gateway:\n  integrations:\n    github: {}\n    github: {}\n", "Declare gateway.integrations.github once.\n  gateway.integrations.github is declared twice."},
		{"gateway: {integrations: {github: qory-github}}\n", "Set gateway.integrations.github to a mapping of program and settings.\n  It is not a mapping."},
		{"gateway: {integrations: {github: {command: /x}}}\n", "Remove the key, or rename it to one forager.yaml reads.\n  gateway.integrations.github: key \"command\" is not one."},
		{"gateway: {integrations: {github: {program: bin/qory-github}}}\n", "Set gateway.integrations.github.program to an absolute path or a name on the PATH.\n  The value is a relative path."},
		{"gateway: {integrations: {github: {program: 7}}}\n", "Set gateway.integrations.github.program to a path or a name on the PATH.\n  The value is not one."},
		{"gateway: {integrations: {github: {settings: [a]}}}\n", "Set gateway.integrations.github.settings to a mapping, the settings document.\n  It is not a mapping."},
		{"gateway: {integrations: {github: {settings: {a: 1, a: 2}}}}\n", "Remove one of the two gateway.integrations.github.settings.a keys.\n  The key appears twice."},
		{"gateway: {integrations: {github: {settings: {1: x}}}}\n", "Make each key of gateway.integrations.github.settings a string.\n  The key at line 1 is not a string."},
		{"gateway: {integrations: {github: {settings: {!!merge team: 1}}}}\n", "Make each key of gateway.integrations.github.settings a string.\n  The key at line 1 is not a string."},
		{"gateway: {integrations: {github: {settings: {ratio: .nan}}}}\n", "Set gateway.integrations.github.settings.ratio to a number that JSON can represent.\n  The value is not one."},
		{"gateway: {integrations: {github: {settings: {a: &b {x: 1}, c: *b}}}}\n", "Write the value of gateway.integrations.github.settings.c out in full.\n  *b at line 1 is a YAML alias, which the settings may not contain."},
		{"gateway: {integrations: {github: {settings: {<<: {app_id: 1}}}}}\n", "Write the keys of gateway.integrations.github.settings out in full.\n  The key at line 1 is a YAML alias or merge, which the settings may not contain."},
	} {
		path := foragerFile(t, c.body)
		_, err := config.Load(t.TempDir(), true)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), path) {
			t.Errorf("%q: error %v, want one naming the file and %q", c.body, err, c.want)
		}
	}
}

// TestTheForagerSchemaTakesTheIntegrationsSection holds forager.schema.json to what the
// reader takes: the declarations of the docs pass it, and a key or an entry the reader
// refuses fails it.
func TestTheForagerSchemaTakesTheIntegrationsSection(t *testing.T) {
	schema, err := jsonschema.NewCompiler().Compile(filepath.Join("..", "..", "contracts", "harness", "v1", "forager.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		body  string
		valid bool
	}{
		{"gateway:\n  integrations:\n    github:\n      settings: {app_id: 123456, private_key_file: /etc/qory/github-app.pem, permissions: {contents: write}}\n    tracker:\n      program: /opt/acme/bin/acme-tracker\n    board:\n", true},
		{"gateway: {integrations: {tracker: {program: acme-tracker, settings: {}}}}\n", true},
		{"gateway: {integrations: {acme.tracker: {}}}\n", false},
		{"gateway: {integrations: {github: {command: /x}}}\n", false},
		{"gateway: {integrations: {github: {program: bin/qory-github}}}\n", false},
		{"gateway: {integrations: {github: {settings: [a]}}}\n", false},
	} {
		var doc any
		if err := yaml.Unmarshal([]byte(c.body), &doc); err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(doc); (err == nil) != c.valid {
			t.Errorf("%q: %v, want valid %v", c.body, err, c.valid)
		}
	}
}

// TestProgramFindsTheProgramWhereItRuns is a tool's program named in the checkout's
// folder of programs, which is a run's to write: by a bare name the PATH finds there,
// and by a relative name through a link in the working folder that leads there, each
// refused though neither names the checkout as written. One outside it is returned by
// the path it resolves to, the one the gateway runs, and one the PATH does not find is
// refused. No file is ever run.
func TestProgramFindsTheProgramWhereItRuns(t *testing.T) {
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(workspace, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "a-tool"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	want := "a-tool, inside " + workspace + ", which a run may write; qory runs a tool from outside the checkout and the container's read-write mounts"
	if _, err := config.Program("a-tool", []string{workspace}, "a tool"); err == nil || err.Error() != want {
		t.Errorf("a bare name on the PATH: %v, want %q", err, want)
	}
	t.Setenv("PATH", "")
	cwd := t.TempDir()
	if err := os.Symlink(bin, filepath.Join(cwd, "tools")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)
	want = "tools/a-tool, inside " + workspace + ", which a run may write; qory runs a tool from outside the checkout and the container's read-write mounts"
	if _, err := config.Program("tools/a-tool", []string{workspace}, "a tool"); err == nil || err.Error() != want {
		t.Errorf("a relative name through a link: %v, want %q", err, want)
	}
	want = "not-a-program is not on the PATH; install it there, or give its absolute path"
	if _, err := config.Program("not-a-program", []string{workspace}, "a tool"); err == nil || err.Error() != want {
		t.Errorf("a name the PATH does not find: %v, want %q", err, want)
	}
	// Outside the workspace, through a link on the PATH: the path returned is the file
	// itself, so a link the PATH leads through can change and the gateway still runs it.
	elsewhere, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(elsewhere, "real-tool")
	if err := os.WriteFile(program, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	onPath := t.TempDir()
	if err := os.Symlink(program, filepath.Join(onPath, "b-tool")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", onPath)
	if got, err := config.Program("b-tool", []string{workspace}, "a tool"); err != nil || got != program {
		t.Errorf("a program outside: %q, %v, want %q", got, err, program)
	}
}
