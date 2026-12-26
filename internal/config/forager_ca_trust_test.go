package config_test

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/qoryai/forager/wall"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"github.com/qoryai/qory/internal/config"
)

// TestForagerReadsTheTrustStores reads wall.ca_trust in the file's order and lists it in
// one row with the file as origin. An entry the wall refuses is read too: the wall checks
// it as a run starts.
func TestForagerReadsTheTrustStores(t *testing.T) {
	hermetic(t)
	path := foragerFile(t, "wall:\n  adapter: docker\n  ca_trust:\n    - {encoding: pem, path: /opt/tool/certs.pem}\n    - {encoding: pem, variable: TOOL_CA_FILE}\n    - {encoding: jks, path: etc/cacerts}\n")
	r, err := config.LoadForager()
	if err != nil {
		t.Fatal(err)
	}
	want := []wall.TrustStore{{Encoding: "pem", Path: "/opt/tool/certs.pem"}, {Encoding: "pem", Variable: "TOOL_CA_FILE"}, {Encoding: "jks", Path: "etc/cacerts"}}
	if !slices.Equal(r.Wall.CATrust, want) {
		t.Errorf("wall.ca_trust read as %+v, want %+v", r.Wall.CATrust, want)
	}
	if !slices.Contains(r.Rows(), config.Row{Key: "wall.ca_trust", Value: "pem /opt/tool/certs.pem, pem TOOL_CA_FILE, jks etc/cacerts", Origin: path}) {
		t.Errorf("no row wall.ca_trust in %+v", r.Rows())
	}
}

// TestTheForagerSchemaDescribesTheTrustStores checks that forager.schema.json describes an
// entry of wall.ca_trust as the wall takes it.
func TestTheForagerSchemaDescribesTheTrustStores(t *testing.T) {
	schema, err := jsonschema.NewCompiler().Compile(filepath.Join("..", "..", "contracts", "harness", "v1", "forager.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	for entry, valid := range map[string]bool{
		"{encoding: pem, path: /opt/tool/certs.pem}": true,
		"{encoding: pem, variable: TOOL_CA_FILE}":    true,
		"{encoding: pem}": false,
		"{encoding: pem, path: /a.pem, variable: TOOL_CA_FILE}": false,
		"{path: /a.pem}":                     false,
		"{encoding: jks, path: /a.jks}":      false,
		"{encoding: pem, path: a.pem}":       false,
		"{encoding: pem, variable: TOOL-CA}": false,
		"{encoding: pem, file: /a.pem}":      false,
		"/a.pem":                             false,
	} {
		var doc any
		if err := yaml.Unmarshal([]byte("apiVersion: qory.dev/v1alpha1\nwall: {adapter: docker, ca_trust: ["+entry+"]}\n"), &doc); err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(doc); (err == nil) != valid {
			t.Errorf("%s: %v, want valid %v", entry, err, valid)
		}
	}
}
