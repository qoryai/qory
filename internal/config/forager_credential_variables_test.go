package config_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"github.com/qoryai/qory/internal/config"
)

// TestForagerReadsTheCredentialVariables reads credential_variables, names and prefixes
// that end in *, in the file's order, and lists them in one row with the file as origin;
// absent, it is none and has no row.
func TestForagerReadsTheCredentialVariables(t *testing.T) {
	hermetic(t)
	path := foragerFile(t, "credential_variables: [CLOUD_TOKEN, CLOUD_*, _cloud_key, c*]\n")
	r, err := config.LoadForager()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"CLOUD_TOKEN", "CLOUD_*", "_cloud_key", "c*"}; !slices.Equal(r.CredentialVariables, want) {
		t.Errorf("credential_variables read as %q, want %q", r.CredentialVariables, want)
	}
	if !slices.Contains(r.Rows(), config.Row{Key: "credential_variables", Value: "CLOUD_TOKEN, CLOUD_*, _cloud_key, c*", Origin: path}) {
		t.Errorf("no row credential_variables in %+v", r.Rows())
	}
	for _, body := range []string{"machine: none\n", "credential_variables:\n", "credential_variables: []\n"} {
		foragerFile(t, body)
		if r, err = config.LoadForager(); err != nil {
			t.Fatalf("%q: %v", body, err)
		}
		if len(r.CredentialVariables) != 0 {
			t.Errorf("%q: credential_variables read as %q, want none", body, r.CredentialVariables)
		}
		for _, row := range r.Rows() {
			if row.Key == "credential_variables" {
				t.Errorf("%q: a row %+v for no credential_variables", body, row)
			}
		}
	}
}

// TestForagerStopsAtACredentialVariableThatIsNeither is an entry of credential_variables
// that is neither a variable's name nor a prefix that ends in *: every command that
// reads forager.yaml stops, with an error that starts with the fix, shows the entry and
// has the file's path.
func TestForagerStopsAtACredentialVariableThatIsNeither(t *testing.T) {
	hermetic(t)
	for _, entry := range []string{"", "*", "1CLOUD", "CLOUD-KEY", "CLOUD_**", "CLOUD*_KEY", "$CLOUD_KEY", "CLOUD KEY", "*_KEY"} {
		path := foragerFile(t, "credential_variables: [CLOUD_TOKEN, \""+entry+"\"]\n")
		_, err := config.LoadForager()
		want := "Set credential_variables[1] to a variable's name, or a prefix that ends in *, such as CLOUD_*.\n  \"" + entry + "\" is neither.\n  credential_variables is in " + path + "."
		if err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %q", entry, err, want)
		}
	}
	for _, c := range []struct{ body, want string }{
		{"credential_variables: [CLOUD_TOKEN, 7]\n", "Set credential_variables[1] to a string.\n  credential_variables[1] is not a string."},
		{"credential_variables: CLOUD_TOKEN\n", "Set credential_variables to a list of strings.\n  credential_variables is not a list of strings."},
	} {
		path := foragerFile(t, c.body)
		_, err := config.LoadForager()
		if err == nil || !strings.HasPrefix(err.Error(), c.want) || !strings.Contains(err.Error(), path) {
			t.Errorf("%q: %v, want one that starts with %q and has the path", c.body, err, c.want)
		}
	}
}

// TestTheForagerSchemaTakesTheCredentialVariables holds forager.schema.json to what the
// reader takes of credential_variables: a list of names and prefixes that end in *.
func TestTheForagerSchemaTakesTheCredentialVariables(t *testing.T) {
	schema, err := jsonschema.NewCompiler().Compile(filepath.Join("..", "..", "contracts", "harness", "v1", "forager.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		body  string
		valid bool
	}{
		{"credential_variables: [CLOUD_TOKEN, CLOUD_*, _cloud_key]\n", true},
		{"credential_variables: []\n", true},
		{"credential_variables: [CLOUD-KEY]\n", false},
		{"credential_variables: [\"*\"]\n", false},
		{"credential_variables: [CLOUD_**]\n", false},
		{"credential_variables: CLOUD_TOKEN\n", false},
		{"credential_variables: [7]\n", false},
	} {
		var doc any
		if err := yaml.Unmarshal([]byte("apiVersion: qory.dev/v1alpha1\n"+c.body), &doc); err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(doc); (err == nil) != c.valid {
			t.Errorf("%q: %v, want valid %v", c.body, err, c.valid)
		}
	}
}

// TestACredentialVariableRefusalLeavesOutASecret is an entry of credential_variables
// that contains an access key secret: the refusal shows the phrase in its place.
func TestACredentialVariableRefusalLeavesOutASecret(t *testing.T) {
	hermetic(t)
	path := foragerFile(t, "credential_variables: [CLOUD_TOKEN, \""+secret+"-X\"]\n")
	_, err := config.LoadForager()
	want := "Set credential_variables[1] to a variable's name, or a prefix that ends in *, such as CLOUD_*.\n  (a name that contains an access key secret) is neither.\n  credential_variables is in " + path + "."
	if err == nil || err.Error() != want {
		t.Errorf("%v, want %q", err, want)
	}
}

// cloudToken is a key shape of mask.shapes, and cloudKey a made-up key of it, which no
// default shape matches.
const (
	cloudToken = "mask:\n  shapes:\n    - {name: cloud-token, prefix: ck_, any_case: false, blank: false, word_start: true, alphabet: A-Za-z0-9, min: 20, max: 64}\n"
	cloudKey   = "ck_A1b2C3d4E5f6G7h8I9j0K1l2"
)

// TestACredentialVariableRefusalMasksAKey is an entry of credential_variables that is
// neither a name nor a prefix and contains a key: the refusal prints the entry with *** in
// place of a key of a shape that mask.shapes adds, which the process does not mask in a
// refusal of forager.yaml, and of a default shape. When mask.shapes is refused, the
// refusal is of mask.shapes and prints no entry.
func TestACredentialVariableRefusalMasksAKey(t *testing.T) {
	hermetic(t)
	path := foragerFile(t, cloudToken+"credential_variables: [\"CLOUD_TOKEN="+cloudKey+"\"]\n")
	_, err := config.LoadForager()
	want := "Set credential_variables[0] to a variable's name, or a prefix that ends in *, such as CLOUD_*.\n  \"CLOUD_TOKEN=***\" is neither.\n  credential_variables is in " + path + "."
	if err == nil || err.Error() != want {
		t.Errorf("%v, want %q", err, want)
	}
	const githubKey = "ghp_0123456789abcdefghijABCDEFGHIJklmnop"
	foragerFile(t, "credential_variables: [\"GH_TOKEN="+githubKey+"\"]\n")
	if _, err := config.LoadForager(); err == nil || !strings.Contains(err.Error(), "\"GH_TOKEN=***\" is neither.") {
		t.Errorf("%v, want the entry with *** for the key", err)
	}
	foragerFile(t, strings.Replace(cloudToken, "min: 20", "min: 4", 1)+"credential_variables: [\"CLOUD_TOKEN="+cloudKey+"\"]\n")
	if _, err := config.LoadForager(); err == nil || !strings.HasPrefix(err.Error(), "Fix mask.shapes[0].min.") || strings.Contains(err.Error(), "CLOUD_TOKEN") {
		t.Errorf("%v, want the refusal of mask.shapes, with no entry", err)
	}
}

// TestForagerStopsAtACredentialVariableThatIsAKey is a key of letters, digits and _ in
// credential_variables, which has the form of a name: every command that reads
// forager.yaml stops, with an error that starts with the fix, prints no entry, and has
// the file's path. A key of a shape that mask.shapes adds stops it as one of a default
// shape does; names such as ACME_API_KEY match no shape.
func TestForagerStopsAtACredentialVariableThatIsAKey(t *testing.T) {
	hermetic(t)
	const githubKey = "ghp_0123456789abcdefghijABCDEFGHIJklmnop"
	for _, c := range []struct{ body, key string }{
		{cloudToken + "credential_variables: [CLOUD_TOKEN, " + cloudKey + "]\n", cloudKey},
		{"credential_variables: [CLOUD_TOKEN, " + githubKey + "]\n", githubKey},
	} {
		path := foragerFile(t, c.body)
		_, err := config.LoadForager()
		want := "Remove credential_variables[1]: it looks like a key, and the list takes variable names only.\n  A key shape matches the entry.\n  credential_variables is in " + path + "."
		if err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %q", c.key, err, want)
		}
	}
	foragerFile(t, cloudToken+"credential_variables: [ACME_API_KEY, ANTHROPIC_API_KEY, OPENAI_API_KEY, GITHUB_TOKEN, CLOUD_*, _cloud_key, c*]\n")
	if _, err := config.LoadForager(); err != nil {
		t.Errorf("names: %v", err)
	}
}
