package config_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"github.com/qoryai/qory/internal/config"
)

// TestSessionRunInactivityIsReadAndListed reads session.run.inactivity as a duration and
// lists it with the file as origin. With no key there is no limit, listed as (none) by
// default, and a value that is no duration above zero is refused: quoted when it is at
// most 32 characters of digits, '.', '-', '+' and the units' letters, and not shown
// otherwise, so that a pasted token never prints.
func TestSessionRunInactivityIsReadAndListed(t *testing.T) {
	hermetic(t)
	path := foragerFile(t, "session:\n  run:\n    inactivity: 1h30m\n")
	r, err := config.LoadForager()
	if err != nil || r.Inactivity != 90*time.Minute {
		t.Fatalf("read as %+v, %v; want 1h30m", r, err)
	}
	if row := rowOf(r.Rows(), "session.run.inactivity"); row.Value != "1h30m0s" || row.Origin != path {
		t.Errorf("listed as %+v, want 1h30m0s from %s", row, path)
	}
	foragerFile(t, "session:\n  run:\n    timeout: 5h\n")
	if r, err = config.LoadForager(); err != nil || r.Inactivity != 0 {
		t.Fatalf("no key: %+v, %v; want no limit", r, err)
	}
	if row := rowOf(r.Rows(), "session.run.inactivity"); row.Value != "(none)" || row.Origin != config.Default {
		t.Errorf("no key: listed as %+v, want (none) by default", row)
	}
	long := strings.Repeat("1", 32) + "m"
	for _, c := range []struct{ value, line string }{
		{"0s", `"0s" is not a duration above zero.`},
		{"-5m", `"-5m" is not a duration above zero.`},
		{"90", `"90" is not a duration above zero.`},
		{"5hs", `"5hs" is not a duration above zero.`},
		{"soon", "The value is not one."},
		{"test-key-123-unshaped", "The value is not one."},
		{long, "The value is not one."},
	} {
		path := foragerFile(t, "session:\n  run:\n    inactivity: "+c.value+"\n")
		want := "Set session.run.inactivity to a duration above zero, such as 5h30m or 30s.\n  " + c.line + "\n  session.run.inactivity is in " + path + "."
		if _, err := config.LoadForager(); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", c.value, err, want)
		}
	}
}

// TestTheForagerSchemaTakesTheInactivity holds forager.schema.json to
// session.run.inactivity as a duration.
func TestTheForagerSchemaTakesTheInactivity(t *testing.T) {
	schema, err := jsonschema.NewCompiler().Compile(filepath.Join("..", "..", "contracts", "harness", "v1", "forager.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		body  string
		valid bool
	}{
		{"session: {run: {inactivity: 1h30m}}\n", true},
		{"session: {run: {inactivity: soon}}\n", false},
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

// rowOf is the row of rows with key, the zero row when none has it.
func rowOf(rows []config.Row, key string) config.Row {
	for _, row := range rows {
		if row.Key == key {
			return row
		}
	}
	return config.Row{}
}
