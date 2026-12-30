package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/contracts"
	"github.com/qoryai/forager/mask"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"gopkg.in/yaml.v3"

	"github.com/qoryai/qory/internal/exports"
)

// keyShapeMembers are the members of a key shape, in the order of Forager's
// key-shapes.schema.json, which requires each of them.
var keyShapeMembers = []string{"name", "prefix", "any_case", "blank", "word_start", "alphabet", "min", "max"}

// keyShapeMemberList is keyShapeMembers as a refusal lists them.
var keyShapeMemberList = strings.Join(keyShapeMembers[:len(keyShapeMembers)-1], ", ") + " and " + keyShapeMembers[len(keyShapeMembers)-1]

// keyShapesSchema is Forager's key-shapes.schema.json, compiled once. Its bounds are
// Forager's, so a key shape of mask.shapes is held to the bounds of the pinned Forager.
var keyShapesSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	return contracts.Compile("key-shapes.schema.json")
})

// keyShapeForms is the form of each member that the schema bounds by a pattern, as the
// cause of a refusal states it.
var keyShapeForms = map[string]string{
	"name":     "lower-case letters and digits in parts that single hyphens join, such as cloud-token",
	"prefix":   "printable ASCII without a space, such as ck_",
	"alphabet": "printable ASCII without a space, as ranges and single characters, such as A-Za-z0-9_-",
}

// keyShapesDocs is where a refusal of mask.shapes points a person for the members of a
// key shape.
const keyShapesDocs = `docs/run-settings.md, "Key shapes and credential names", lists the members.`

// keyShapeTypes is each type of the schema as the cause of a refusal states it.
var keyShapeTypes = map[string]string{"string": "a string", "boolean": "true or false", "integer": "a whole number"}

// readMaskShapes reads mask.shapes, the key shapes this machine adds to Forager's
// default ones, in the file's order: nil when the file writes none, null or an empty
// list. Each entry is read member by member, since decoding into a [mask.Shape] drops
// an unknown member and makes a missing boolean false. The list is then checked against
// Forager's key-shapes.schema.json and by [mask.Merge].
func readMaskShapes(path string, node *yaml.Node) ([]mask.Shape, error) {
	line, n := node.Line, unalias(node)
	if n.Kind == 0 {
		return nil, nil
	}
	if f := tagFault(n, line, "mask.shapes"); f != nil {
		return nil, f.error(path)
	}
	if null(n) {
		return nil, nil
	}
	if n.Kind != yaml.SequenceNode {
		return nil, keyFault(line, "mask.shapes", "is not a list").error(path)
	}
	if len(n.Content) == 0 {
		return nil, nil
	}
	place := "mask.shapes is in " + exports.HidePath(path) + "."
	var b bytes.Buffer
	b.WriteString(`{"shapes":[`)
	// shown is each member's value as a refusal shows it, by entry. A string is left
	// out, since it may be a key written by mistake, which the added shapes do not
	// mask yet.
	shown := make([]map[string]string, len(n.Content))
	for i, entry := range n.Content {
		at := fmt.Sprintf("mask.shapes[%d]", i)
		entryLine, entry := entry.Line, unalias(entry)
		if entry.Kind != yaml.MappingNode {
			return nil, keyFault(entryLine, at, "is not a mapping").error(path)
		}
		members := map[string]*yaml.Node{}
		for k := 0; k+1 < len(entry.Content); k += 2 {
			key := unalias(entry.Content[k])
			if key.Kind != yaml.ScalarNode {
				return nil, keyNotAName(entry.Content[k].Line, at).error(path)
			}
			if !slices.Contains(keyShapeMembers, key.Value) {
				return nil, exports.Refuse(fmt.Sprintf("Remove %s from %s.", accesskey.ShownName(key.Value, false), at), "A key shape has only "+keyShapeMemberList+".", place)
			}
			if members[key.Value] != nil {
				return nil, exports.Refuse(fmt.Sprintf("Write %s.%s once.", at, key.Value), fmt.Sprintf("%s.%s appears twice.", at, key.Value), place)
			}
			members[key.Value] = entry.Content[k+1]
		}
		for _, m := range keyShapeMembers {
			if members[m] == nil {
				return nil, exports.Refuse(fmt.Sprintf("Add %s to %s.", m, at), "A key shape needs "+keyShapeMemberList+".", place)
			}
		}
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('{')
		shown[i] = map[string]string{}
		for j, m := range keyShapeMembers {
			valueLine, value := members[m].Line, unalias(members[m])
			if f := tagFault(value, valueLine, at+"."+m); f != nil {
				return nil, f.error(path)
			}
			if j > 0 {
				b.WriteByte(',')
			}
			writeString(&b, m)
			b.WriteByte(':')
			if v, ok := writeShapeValue(&b, value); ok {
				shown[i][m] = v
			}
		}
		b.WriteByte('}')
	}
	b.WriteString("]}")
	schema, err := keyShapesSchema()
	if err != nil {
		return nil, err
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b.Bytes()))
	if err != nil {
		return nil, err
	}
	if err := schema.Validate(doc); err != nil {
		return nil, shapeRefusal(err, shown, place)
	}
	var list struct {
		Shapes []mask.Shape `json:"shapes"`
	}
	dec := json.NewDecoder(bytes.NewReader(b.Bytes()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&list); err != nil {
		return nil, err
	}
	if err := mergeRefusal(list.Shapes, place); err != nil {
		return nil, err
	}
	return list.Shapes, nil
}

// maxShapeText is how many characters a key shape's name and prefix have at most, a
// rule of [mask.Merge] that key-shapes.schema.json states in its description alone.
const maxShapeText = 64

// mergeRefusal is the refusal of added, the key shapes of mask.shapes that the schema
// took, for a rule that [mask.Merge] checks; nil when Merge takes them. Forager's
// errors count the shapes from 1 and print a shape's name or prefix, which may be a key
// written by mistake that no added shape masks yet: each line here names the entry as
// mask.shapes[<i>], as the schema's refusals do, and prints no string of the file.
func mergeRefusal(added []mask.Shape, place string) error {
	defaults := mask.Shapes()
	if room := mask.MaxShapes - len(defaults); len(added) > room {
		return exports.Refuse(fmt.Sprintf("Remove key shapes from mask.shapes, so it has at most %d.", room),
			fmt.Sprintf("mask.shapes has %d; at most %d can be added to the %d default shapes.", len(added), room, len(defaults)), place)
	}
	for i, s := range added {
		at := fmt.Sprintf("mask.shapes[%d]", i)
		named := func(o mask.Shape) bool { return o.Name == s.Name }
		// alphabet is s with a max that no rule of Merge refuses, so Merge refuses it for
		// its alphabet alone, once its name and prefix are checked.
		alphabet := s
		alphabet.Max, alphabet.Blank = s.Min, true
		_, alphabetErr := mask.Merge([]mask.Shape{alphabet})
		switch {
		case len(s.Name) > maxShapeText:
			return exports.Refuse(fmt.Sprintf("Fix %s.name.", at), fmt.Sprintf("name has %d characters; a key shape's name has at most %d.", len(s.Name), maxShapeText), place)
		case len(s.Prefix) > maxShapeText:
			return exports.Refuse(fmt.Sprintf("Fix %s.prefix.", at), fmt.Sprintf("prefix has %d characters; a key shape's prefix has at most %d.", len(s.Prefix), maxShapeText), place)
		case slices.ContainsFunc(defaults, named):
			return exports.Refuse(fmt.Sprintf("Rename %s: a default shape has that name.", at), place)
		case slices.ContainsFunc(added[:i], named):
			return exports.Refuse(fmt.Sprintf("Rename %s: mask.shapes[%d] has that name.", at, slices.IndexFunc(added, named)), place)
		case alphabetErr != nil:
			return exports.Refuse(fmt.Sprintf("Fix %s.alphabet.", at), "A key shape's alphabet is ranges and single characters, such as A-Za-z0-9_-: a range goes from a character up to a later one, and a - that joins no range ends the alphabet.", place)
		case s.Max < s.Min:
			return exports.Refuse(fmt.Sprintf("Fix %s.max.", at), fmt.Sprintf("max is %d; a key shape's max is at least its min, %d.", s.Max, s.Min), place)
		}
		if _, err := mask.Merge([]mask.Shape{s}); err != nil {
			// What is left is a max too long for a prefix that its token can contain.
			// Forager's first line states the fix, with no string of the shape.
			fix, _, _ := strings.Cut(err.Error(), "\n")
			// A rule of a later Forager has another first line, and the refusal below.
			if after, ok := strings.CutPrefix(fix, "Set the max of key shape 1 to at most "); ok && !s.Blank {
				after = strings.Replace(after, "a prefix byte", "a prefix character", 1)
				return exports.Refuse("Set the max of "+at+" to at most "+after,
					fmt.Sprintf("max is %d, and each character of the prefix is in the alphabet, so a long key of the shape is slow to mask.", s.Max), place)
			}
			return exports.Refuse(fmt.Sprintf("Fix %s.", at), "The entry is not a key shape; "+keyShapesDocs, place)
		}
	}
	if _, err := mask.Merge(added); err != nil {
		return exports.Refuse("Fix mask.shapes.", "An entry is not a key shape; "+keyShapesDocs, place)
	}
	return nil
}

// writeShapeValue writes the scalar v, the value of a key shape's member, to b as the
// JSON value the schema checks, and returns v as a refusal shows it, with false for a
// string, which a refusal does not show. A list and a mapping are written empty, and a
// number JSON cannot represent as 0.5: the schema refuses each by its type, and the
// refusal shows what the file writes.
func writeShapeValue(b *bytes.Buffer, v *yaml.Node) (string, bool) {
	switch v.Kind {
	case yaml.MappingNode:
		b.WriteString("{}")
		return "a mapping", true
	case yaml.SequenceNode:
		b.WriteString("[]")
		return "a list", true
	}
	switch v.ShortTag() {
	case "!!null":
		b.WriteString("null")
		return "empty", true
	case "!!bool", "!!int", "!!float":
		var x any
		_ = v.Decode(&x)
		switch x := x.(type) {
		case bool:
			b.WriteString(strconv.FormatBool(x))
		case int, int64, uint64:
			fmt.Fprint(b, x)
		case float64:
			if math.IsInf(x, 0) || math.IsNaN(x) {
				b.WriteString("0.5")
			} else {
				b.WriteString(strconv.FormatFloat(x, 'g', -1, 64))
			}
		default:
			b.WriteString("0.5")
		}
		return v.Value, true
	}
	// A string, and a timestamp or anything else tagged, as it was written.
	writeString(b, v.Value)
	return "", false
}

// shapeRefusal is the refusal of mask.shapes for err, the schema's error: of the rules
// broken, the one of the first entry and the first member in [keyShapeMembers] order,
// a broken type before any other rule of that member.
func shapeRefusal(err error, shown []map[string]string, place string) error {
	var broken *jsonschema.ValidationError
	if !errors.As(err, &broken) {
		return err
	}
	type leaf struct {
		entry, member, rank int
		e                   *jsonschema.ValidationError
	}
	var leaves []leaf
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		for _, c := range e.Causes {
			walk(c)
		}
		loc := e.InstanceLocation
		if len(e.Causes) > 0 || len(loc) != 3 || loc[0] != "shapes" {
			return
		}
		i, err := strconv.Atoi(loc[1])
		m := slices.Index(keyShapeMembers, loc[2])
		if err != nil || i < 0 || i >= len(shown) || m < 0 {
			return
		}
		rank := 1
		if _, ok := e.ErrorKind.(*kind.Type); ok {
			rank = 0
		}
		leaves = append(leaves, leaf{i, m, rank, e})
	}
	walk(broken)
	if len(leaves) == 0 {
		return exports.Refuse("Fix mask.shapes.", "An entry is not a key shape; "+keyShapesDocs, place)
	}
	first := slices.MinFunc(leaves, func(a, b leaf) int {
		if a.entry != b.entry {
			return a.entry - b.entry
		}
		if a.member != b.member {
			return a.member - b.member
		}
		return a.rank - b.rank
	})
	member := keyShapeMembers[first.member]
	fix := fmt.Sprintf("Fix mask.shapes[%d].%s.", first.entry, member)
	// A string is not shown: the cause states its type, or the bound alone.
	value, ok := shown[first.entry][member]
	var bound string
	switch k := first.e.ErrorKind.(type) {
	case *kind.Type:
		bound = "is " + keyShapeTypes[k.Want[0]]
		if _, known := keyShapeTypes[k.Want[0]]; !known {
			bound = "is of type " + strings.Join(k.Want, " or ")
		}
		if !ok {
			value, ok = keyShapeTypes["string"], true
		}
	case *kind.Minimum:
		bound = "is at least " + k.Want.RatString()
	case *kind.Maximum:
		bound = "is at most " + k.Want.RatString()
	case *kind.MinLength:
		bound = fmt.Sprintf("has at least %d characters", k.Want)
		if k.Want == 1 {
			bound = "has at least 1 character"
		}
	case *kind.Pattern:
		bound = "is " + keyShapeForms[member]
		if keyShapeForms[member] == "" {
			bound = "is of the form " + strconv.Quote(k.Want)
		}
	default:
		// A rule that the schema of the pinned Forager does not use on a member.
		if !ok {
			value = "a value"
		}
		return exports.Refuse(fix, fmt.Sprintf("%s is %s, which a key shape does not allow; %s", member, value, keyShapesDocs), place)
	}
	if !ok {
		return exports.Refuse(fix, fmt.Sprintf("A key shape's %s %s.", member, bound), place)
	}
	return exports.Refuse(fix, fmt.Sprintf("%s is %s; a key shape's %s %s.", member, value, member, bound), place)
}
