package config_test

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/contracts"
	"github.com/qoryai/forager/mask"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"github.com/qoryai/qory/internal/config"
)

// keyShape is a key shape of mask.shapes in flow form, with the name name and min min.
func keyShape(name string, minimum int) string {
	return fmt.Sprintf("{name: %s, prefix: ck_, any_case: false, blank: false, word_start: true, alphabet: A-Za-z0-9, min: %d, max: 64}", name, minimum)
}

// TestForagerReadsTheMaskShapes reads mask.shapes in the file's order, every member of
// each, and lists their names in one row with the file as origin. Absent, null or empty,
// it is none and has no row.
func TestForagerReadsTheMaskShapes(t *testing.T) {
	hermetic(t)
	path := foragerFile(t, "mask:\n  shapes:\n    - "+keyShape("cloud-token", 20)+"\n    - {name: cloud-session, prefix: \"Session:\", any_case: true, blank: true, word_start: false, alphabet: a-f0-9, min: 32, max: 32}\n")
	r, err := config.LoadForager()
	if err != nil {
		t.Fatal(err)
	}
	want := []mask.Shape{
		{Name: "cloud-token", Prefix: "ck_", WordStart: true, Alphabet: "A-Za-z0-9", Min: 20, Max: 64},
		{Name: "cloud-session", Prefix: "Session:", AnyCase: true, Blank: true, Alphabet: "a-f0-9", Min: 32, Max: 32},
	}
	if !reflect.DeepEqual(r.MaskShapes, want) {
		t.Errorf("mask.shapes read as %+v, want %+v", r.MaskShapes, want)
	}
	if !slices.Contains(r.Rows(), config.Row{Key: "mask.shapes", Value: "cloud-token, cloud-session", Origin: path}) {
		t.Errorf("no row mask.shapes in %+v", r.Rows())
	}
	for _, body := range []string{"machine: none\n", "mask: {}\n", "mask:\n  shapes:\n", "mask:\n  shapes: []\n"} {
		foragerFile(t, body)
		if r, err = config.LoadForager(); err != nil {
			t.Fatalf("%q: %v", body, err)
		}
		if r.MaskShapes != nil {
			t.Errorf("%q: mask.shapes read as %+v, want none", body, r.MaskShapes)
		}
		for _, row := range r.Rows() {
			if row.Key == "mask.shapes" {
				t.Errorf("%q: a row %+v for no mask.shapes", body, row)
			}
		}
	}
}

// TestForagerStopsAtAMaskShapeItCannotTake is each key shape that mask.shapes may not
// add: every command that reads forager.yaml stops, with an error that starts with the
// fix and has the file's path.
func TestForagerStopsAtAMaskShapeItCannotTake(t *testing.T) {
	hermetic(t)
	defaults := mask.Shapes()
	if len(defaults) != 21 {
		t.Fatalf("the pinned Forager has %d default key shapes, want 21", len(defaults))
	}
	room := mask.MaxShapes - len(defaults)
	tooMany := make([]string, room+1)
	for i := range tooMany {
		tooMany[i] = "    - " + keyShape(fmt.Sprintf("cloud-%d", i), 20) + "\n"
	}
	members := "name, prefix, any_case, blank, word_start, alphabet, min and max"
	for _, c := range []struct{ shapes, want string }{
		{"    - {name: cloud-token, prefix: ck_, any_case: false, blank: false, word_start: true, alphabet: A-Z, min: 20, max: 64, colour: red}\n",
			"Remove colour from mask.shapes[0].\n  A key shape has only " + members + ".\n  mask.shapes is in {path}."},
		{"    - " + keyShape("cloud-token", 20) + "\n    - {name: cloud-session, prefix: cs_, any_case: false, blank: false, alphabet: A-Z, min: 20, max: 64}\n",
			"Add word_start to mask.shapes[1].\n  A key shape needs " + members + ".\n  mask.shapes is in {path}."},
		{"    - {}\n", "Add name to mask.shapes[0].\n  A key shape needs " + members + ".\n  mask.shapes is in {path}."},
		{"    - " + keyShape("cloud-token", 4) + "\n", "Fix mask.shapes[0].min.\n  min is 4; a key shape's min is at least 8.\n  mask.shapes is in {path}."},
		{"    - " + keyShape("cloud-token", 20) + "\n    - " + keyShape("cloud-session", 4) + "\n", "Fix mask.shapes[1].min.\n  min is 4; a key shape's min is at least 8.\n  mask.shapes is in {path}."},
		{"    - " + strings.Replace(keyShape("cloud-token", 20), "min: 20", "min: 8.5", 1) + "\n", "Fix mask.shapes[0].min.\n  min is 8.5; a key shape's min is a whole number.\n  mask.shapes is in {path}."},
		{"    - " + strings.Replace(keyShape("cloud-token", 20), "max: 64", "max: 5000", 1) + "\n", "Fix mask.shapes[0].max.\n  max is 5000; a key shape's max is at most 4096.\n  mask.shapes is in {path}."},
		{"    - " + strings.Replace(keyShape("cloud-token", 20), "any_case: false", "any_case: \"yes\"", 1) + "\n", "Fix mask.shapes[0].any_case.\n  any_case is a string; a key shape's any_case is true or false.\n  mask.shapes is in {path}."},
		{"    - " + strings.Replace(keyShape("cloud-token", 20), "blank: false", "blank: ~", 1) + "\n", "Fix mask.shapes[0].blank.\n  blank is empty; a key shape's blank is true or false.\n  mask.shapes is in {path}."},
		{"    - " + strings.Replace(keyShape("cloud-token", 20), "alphabet: A-Za-z0-9", "alphabet: [A-Z]", 1) + "\n", "Fix mask.shapes[0].alphabet.\n  alphabet is a list; a key shape's alphabet is a string.\n  mask.shapes is in {path}."},
		{"    - " + keyShape("Cloud", 20) + "\n", "Fix mask.shapes[0].name.\n  A key shape's name is lower-case letters and digits in parts that single hyphens join, such as cloud-token.\n  mask.shapes is in {path}."},
		{"    - " + strings.Replace(keyShape("cloud-token", 20), "prefix: ck_", "prefix: \"\"", 1) + "\n", "Fix mask.shapes[0].prefix.\n  A key shape's prefix has at least 1 character.\n  mask.shapes is in {path}."},
		{"    - " + strings.Replace(keyShape("cloud-token", 20), "prefix: ck_", "prefix: \"c k\"", 1) + "\n", "Fix mask.shapes[0].prefix.\n  A key shape's prefix is printable ASCII without a space, such as ck_.\n  mask.shapes is in {path}."},
		{"    - " + keyShape(defaults[0].Name, 20) + "\n", "Rename mask.shapes[0]: a default shape has that name.\n  mask.shapes is in {path}."},
		{"    - " + keyShape("cloud-token", 20) + "\n    - " + keyShape("cloud-token", 30) + "\n", "Rename mask.shapes[1]: mask.shapes[0] has that name.\n  mask.shapes is in {path}."},
		{"    - " + strings.Replace(keyShape("cloud-token", 20), "max: 64", "max: 10", 1) + "\n", "Fix mask.shapes[0].max.\n  max is 10; a key shape's max is at least its min, 20.\n  mask.shapes is in {path}."},
		{strings.Join(tooMany, ""), fmt.Sprintf("Remove key shapes from mask.shapes, so it has at most %d.\n  mask.shapes has %d; at most %d can be added to the %d default shapes.\n  mask.shapes is in {path}.", room, room+1, room, len(defaults))},
	} {
		path := foragerFile(t, "mask:\n  shapes:\n"+c.shapes)
		_, err := config.LoadForager()
		if want := strings.ReplaceAll(c.want, "{path}", path); err == nil || err.Error() != want {
			t.Errorf("%q: %v\nwant %q", c.shapes, err, want)
		}
	}
	for _, c := range []struct{ body, want string }{
		{"mask:\n  shapes: " + keyShape("cloud-token", 20) + "\n", "Set mask.shapes to a list.\n  mask.shapes is not a list."},
		{"mask:\n  shapes: [cloud-token]\n", "Set mask.shapes[0] to a mapping.\n  mask.shapes[0] is not a mapping."},
		{"mask:\n  shape: [" + keyShape("cloud-token", 20) + "]\n", "Key \"shape\" is not one"},
		{"mask:\n  shapes: [" + strings.Replace(keyShape("cloud-token", 20), "max: 64", "max: 64, max: 32", 1) + "]\n", "Write mask.shapes[0].max once.\n  mask.shapes[0].max appears twice.\n  mask.shapes is in "},
	} {
		path := foragerFile(t, c.body)
		_, err := config.LoadForager()
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), path) {
			t.Errorf("%q: %v, want one with %q and the path", c.body, err, c.want)
		}
	}
}

// TestTheForagerSchemaTakesTheMaskShapes holds forager.schema.json to what the reader
// takes of mask.shapes, and its key shape to the entry of Forager's key-shapes.json. The
// rules that mask.Merge checks, such as a default shape's name, are the reader's alone.
func TestTheForagerSchemaTakesTheMaskShapes(t *testing.T) {
	file := filepath.Join("..", "..", "contracts", "harness", "v1", "forager.schema.json")
	schema, err := jsonschema.NewCompiler().Compile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		body  string
		valid bool
	}{
		{"mask: {shapes: [" + keyShape("cloud-token", 20) + "]}\n", true},
		{"mask: {shapes: []}\n", true},
		{"mask: {}\n", true},
		{"mask: {shapes: [" + keyShape("cloud-token", 4) + "]}\n", false},
		{"mask: {shapes: [{name: cloud-token}]}\n", false},
		{"mask: {shapes: [" + strings.Replace(keyShape("cloud-token", 20), "}", ", colour: red}", 1) + "]}\n", false},
		{"mask: {shapes: " + keyShape("cloud-token", 20) + "}\n", false},
		{"mask: {shape: []}\n", false},
	} {
		var doc any
		if err := yaml.Unmarshal([]byte("apiVersion: qory.dev/v1alpha1\n"+c.body), &doc); err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(doc); (err == nil) != c.valid {
			t.Errorf("%q: %v, want valid %v", c.body, err, c.valid)
		}
	}
	var ours struct {
		Properties map[string]struct {
			Properties map[string]struct {
				Items any `json:"items"`
			} `json:"properties"`
		} `json:"properties"`
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &ours); err != nil {
		t.Fatal(err)
	}
	theirs, err := fs.ReadFile(contracts.FS, "key-shapes.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	if got := ours.Properties["mask"].Properties["shapes"].Items; !reflect.DeepEqual(got, keyShapeItem(t, theirs)) {
		t.Errorf("mask.shapes.items of forager.schema.json is %v, want the items of Forager's key-shapes.schema.json", got)
	}
}

// keyShapeItem is properties.shapes.items of Forager's key-shapes.schema.json, data.
func keyShapeItem(t *testing.T, data []byte) any {
	t.Helper()
	var doc struct {
		Properties struct {
			Shapes struct {
				Items any `json:"items"`
			} `json:"shapes"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Properties.Shapes.Items == nil {
		t.Fatal("Forager's key-shapes.schema.json has no properties.shapes.items")
	}
	return doc.Properties.Shapes.Items
}

// TestAMaskShapeRefusalLeavesOutASecret is a refusal of mask.shapes that shows a member's
// name or value from the file: a name or a value that contains an access key secret is
// the phrase in its place, and the secret is not printed.
func TestAMaskShapeRefusalLeavesOutASecret(t *testing.T) {
	hermetic(t)
	for _, c := range []struct{ shapes, want string }{
		{"    - " + strings.Replace(keyShape("cloud-token", 20), "}", ", "+secret+": x}", 1) + "\n",
			"Remove (a name that contains an access key secret) from mask.shapes[0]."},
		{"    - " + strings.Replace(keyShape("cloud-token", 20), "prefix: ck_", "prefix: \""+secret+" x\"", 1) + "\n",
			"Fix mask.shapes[0].prefix.\n  A key shape's prefix is printable ASCII without a space, such as ck_."},
		{"    - " + strings.Replace(keyShape(mask.Shapes()[0].Name, 20), "prefix: ck_", "prefix: "+secret, 1) + "\n",
			"Rename mask.shapes[0]: a default shape has that name."},
	} {
		path := foragerFile(t, "mask:\n  shapes:\n"+c.shapes)
		_, err := config.LoadForager()
		if err == nil || !strings.HasPrefix(err.Error(), c.want) || !strings.HasSuffix(err.Error(), "mask.shapes is in "+path+".") {
			t.Errorf("%q: %v, want one that starts with %q and ends with the path", c.shapes, err, c.want)
		}
		if err != nil && (strings.Contains(err.Error(), marker) || strings.Contains(err.Error(), "qak_")) {
			t.Errorf("%q: the refusal contains the secret: %v", c.shapes, err)
		}
	}
}

// madeUpKey is a key typed by mistake in place of a member of a key shape, made up, of a
// form that no default shape matches.
const madeUpKey = "Zk9Fake4Key7Abc2Def0123456789"

// TestAMaskShapeRefusalPrintsNoString is a key typed by mistake into a string of a key
// shape that the schema refuses: the refusal names the entry and the member, and prints
// no string from the file, since no added shape masks the key yet.
func TestAMaskShapeRefusalPrintsNoString(t *testing.T) {
	hermetic(t)
	for _, c := range []struct{ from, to, want string }{
		{"name: cloud-token", "name: " + madeUpKey, "Fix mask.shapes[0].name.\n  A key shape's name is lower-case letters and digits in parts that single hyphens join, such as cloud-token."},
		{"prefix: ck_", "prefix: \"ck " + madeUpKey + "\"", "Fix mask.shapes[0].prefix.\n  A key shape's prefix is printable ASCII without a space, such as ck_."},
		{"alphabet: A-Za-z0-9", "alphabet: \"" + madeUpKey + " \"", "Fix mask.shapes[0].alphabet.\n  A key shape's alphabet is printable ASCII without a space, as ranges and single characters, such as A-Za-z0-9_-."},
		{"min: 20", "min: " + madeUpKey, "Fix mask.shapes[0].min.\n  min is a string; a key shape's min is a whole number."},
		{"any_case: false", "any_case: " + madeUpKey, "Fix mask.shapes[0].any_case.\n  any_case is a string; a key shape's any_case is true or false."},
	} {
		path := foragerFile(t, "mask:\n  shapes:\n    - "+strings.Replace(keyShape("cloud-token", 20), c.from, c.to, 1)+"\n")
		_, err := config.LoadForager()
		if want := c.want + "\n  mask.shapes is in " + path + "."; err == nil || err.Error() != want {
			t.Errorf("%s: %v\nwant %q", c.to, err, want)
		}
		if err != nil && strings.Contains(err.Error(), madeUpKey[:8]) {
			t.Errorf("%s: the refusal prints the key: %v", c.to, err)
		}
	}
}

// TestAMaskShapeRefusalOfAMergeRulePrintsNoString is a key typed by mistake into a
// string of a key shape that the schema takes and a rule of Forager's mask.Merge refuses,
// a lower-case key as a name among them: the refusal names the entry as mask.shapes[<i>]
// and the member, and prints no string from the file. A name and a prefix of 64
// characters are taken, as Merge takes them.
func TestAMaskShapeRefusalOfAMergeRulePrintsNoString(t *testing.T) {
	hermetic(t)
	lower := strings.ToLower(madeUpKey)
	long := strings.Repeat("k", 64)
	for _, c := range []struct{ shapes, want string }{
		{"    - " + strings.Replace(keyShape(lower, 20), "max: 64", "max: 10", 1) + "\n",
			"Fix mask.shapes[0].max.\n  max is 10; a key shape's max is at least its min, 20."},
		{"    - " + keyShape("cloud-token", 20) + "\n    - " + keyShape(lower, 20) + "\n    - " + keyShape(lower, 30) + "\n",
			"Rename mask.shapes[2]: mask.shapes[1] has that name."},
		{"    - " + keyShape(lower+long, 20) + "\n",
			fmt.Sprintf("Fix mask.shapes[0].name.\n  name has %d characters; a key shape's name has at most 64.", len(lower)+64)},
		{"    - " + strings.Replace(keyShape("cloud-token", 20), "prefix: ck_", "prefix: ck_"+madeUpKey+long, 1) + "\n",
			fmt.Sprintf("Fix mask.shapes[0].prefix.\n  prefix has %d characters; a key shape's prefix has at most 64.", len(madeUpKey)+67)},
		{"    - " + strings.Replace(keyShape("cloud-token", 20), "alphabet: A-Za-z0-9", "alphabet: "+madeUpKey+"z-a", 1) + "\n",
			"Fix mask.shapes[0].alphabet.\n  A key shape's alphabet is ranges and single characters, such as A-Za-z0-9_-: a range goes from a character up to a later one, and a - that joins no range ends the alphabet."},
		{"    - " + strings.Replace(strings.Replace(keyShape("cloud-token", 20), "prefix: ck_", "prefix: "+madeUpKey[:8], 1), "max: 64", "max: 300", 1) + "\n",
			"Set the max of mask.shapes[0] to at most 256, set blank, or use a prefix character outside the alphabet.\n  max is 300, and each character of the prefix is in the alphabet, so a long key of the shape is slow to mask."},
	} {
		path := foragerFile(t, "mask:\n  shapes:\n"+c.shapes)
		_, err := config.LoadForager()
		if want := c.want + "\n  mask.shapes is in " + path + "."; err == nil || err.Error() != want {
			t.Errorf("%q: %v\nwant %q", c.shapes, err, want)
		}
		if err != nil && strings.Contains(strings.ToLower(err.Error()), lower[:8]) {
			t.Errorf("%q: the refusal prints the key: %v", c.shapes, err)
		}
	}
	foragerFile(t, "mask:\n  shapes:\n    - "+strings.Replace(keyShape(long, 20), "prefix: ck_", "prefix: "+long, 1)+"\n")
	if _, err := config.LoadForager(); err != nil {
		t.Errorf("a name and a prefix of 64 characters: %v", err)
	}
}
