package compose_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// stepManifestSchema is the contract's schema of a step manifest.
const stepManifestSchema = "../../contracts/harness/v1/step-manifest.schema.json"

// TestStepManifestSchema validates each fixture under fixtures/step-manifest against
// step-manifest.schema.json: a file whose name ends in -fails.json fails the schema, and
// any other passes. Every fixture but not-an-object-fails.json is an object. The
// compile fails on a pattern that Go's RE2 cannot read, as
// TestStepManifestSchemaNeedsRE2Patterns shows.
func TestStepManifestSchema(t *testing.T) {
	schema, err := jsonschema.NewCompiler().Compile(stepManifestSchema)
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(fixtures, stepManifests, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	var passed, failed int
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		// Each fixture but one is an object, so that it fails for the rule its name has
		// and not for the type of the whole document.
		if _, object := doc.(map[string]any); !object && filepath.Base(f) != "not-an-object-fails.json" {
			t.Errorf("%s is no JSON object; want a manifest with one rule broken", f)
		}
		err = schema.Validate(doc)
		switch wantFail := strings.HasSuffix(f, "-fails.json"); {
		case wantFail && err == nil:
			t.Errorf("%s passed the schema; want a failure", f)
		case !wantFail && err != nil:
			t.Errorf("%s: %v", f, err)
		case wantFail:
			failed++
		default:
			passed++
		}
	}
	if passed == 0 || failed == 0 {
		t.Fatalf("%d fixtures pass and %d fail under %s; want at least one of each",
			passed, failed, filepath.Join(fixtures, stepManifests))
	}
}

// TestStepManifestSchemaNeedsRE2Patterns compiles the schema with its id pattern changed
// to one with a look-ahead, which RE2 cannot read: the compile fails, so a pattern of the
// contract that RE2 cannot read fails TestStepManifestSchema.
func TestStepManifestSchemaNeedsRE2Patterns(t *testing.T) {
	data, err := os.ReadFile(stepManifestSchema)
	if err != nil {
		t.Fatal(err)
	}
	const id = `"^[a-z0-9-]{1,64}$"`
	if !bytes.Contains(data, []byte(id)) {
		t.Fatalf("%s has no pattern %s", stepManifestSchema, id)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, []byte(id), []byte(`"^(?=a)[a-z0-9-]{1,64}$"`), 1)))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	const url = "https://example.com/step-manifest.schema.json"
	if err := c.AddResource(url, doc); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Compile(url); err == nil {
		t.Fatal("the schema with a look-ahead pattern compiled; want a failure")
	}
}
