package config_test

import (
	"path/filepath"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"github.com/qoryai/qory/internal/config"
)

// TestACredentialsStepsIsRead reads gateway.credentials.<name>.steps as written, and
// leaves it empty when the entry has none. Which values Forager takes is Forager's check.
func TestACredentialsStepsIsRead(t *testing.T) {
	hermetic(t)
	foragerFile(t, "gateway:\n  credentials:\n    packages:\n      env: PACKAGES_TOKEN\n      hosts: [npm.example.com]\n      paths: [/npm/*]\n      auth: {scheme: bearer}\n      steps: read\n    tracker:\n      env: TRACKER_TOKEN\n      hosts: [api.example.com]\n      auth: {scheme: bearer}\n")
	r, err := config.LoadForager()
	if err != nil || len(r.Credentials) != 2 {
		t.Fatalf("read as %+v, %v", r, err)
	}
	if got := r.Credentials[0].Steps; got != "read" {
		t.Errorf("packages: steps %q, want read", got)
	}
	if got := r.Credentials[1].Steps; got != "" {
		t.Errorf("tracker: steps %q, want none", got)
	}
}

// TestTheForagerSchemaTakesTheSteps holds forager.schema.json to steps: read on a
// credential, and to no other value.
func TestTheForagerSchemaTakesTheSteps(t *testing.T) {
	schema, err := jsonschema.NewCompiler().Compile(filepath.Join("..", "..", "contracts", "harness", "v1", "forager.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	const packages = "{env: PACKAGES_TOKEN, hosts: [npm.example.com], paths: [/npm/*], auth: {scheme: bearer}"
	for _, c := range []struct {
		body  string
		valid bool
	}{
		{"gateway: {credentials: {packages: " + packages + ", steps: read}}}\n", true},
		{"gateway: {credentials: {packages: " + packages + ", steps: write}}}\n", false},
		{"gateway: {credentials: {packages: " + packages + ", steps: true}}}\n", false},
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
