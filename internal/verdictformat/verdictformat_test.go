package verdictformat_test

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/qoryai/qory/internal/primitives"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/verdictformat"
)

// contract is the schema's file in the contract.
const contract = "../../contracts/harness/v1/verdict.schema.json"

// The points of a file that passes: one to answer and one to run again.
const (
	answerPoint   = `{"text": "The spec does not say which customers see the new price.", "action": "answer", "question": "q4"}`
	runAgainPoint = `{"text": "The checks script failed on the spec's links.", "action": "run_again"}`
)

// fixPoint is a point to run again with a fix, which passes.
const fixPoint = `{"text": "The checks script failed on the spec's links.", "action": "run_again", "fix": "Fix the link to /docs/start in the spec."}`

// compiled is the contract's file, compiled.
func compiled(t *testing.T) *jsonschema.Schema {
	t.Helper()
	schema, err := jsonschema.NewCompiler().Compile(contract)
	if err != nil {
		t.Fatal(err)
	}
	return schema
}

// TestEmbeddedSchemaIsTheContract keeps the package's copy of the schema equal to the
// contract's file, byte for byte.
func TestEmbeddedSchemaIsTheContract(t *testing.T) {
	want, err := os.ReadFile(contract)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("verdict.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("internal/verdictformat/verdict.schema.json differs from %s", contract)
	}
}

// TestPointsReadsTheFile reads a file of three points, one with a fix, into the points of
// the run API, in their order.
func TestPointsReadsTheFile(t *testing.T) {
	points, err := verdictformat.Points(runapi.VerdictEscalate, []byte("[\n "+answerPoint+",\n "+runAgainPoint+",\n "+fixPoint+"\n]\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []runapi.Point{
		{Text: "The spec does not say which customers see the new price.", Action: runapi.ActionAnswer, Question: "q4"},
		{Text: "The checks script failed on the spec's links.", Action: runapi.ActionRunAgain},
		{Text: "The checks script failed on the spec's links.", Action: runapi.ActionRunAgain, Fix: "Fix the link to /docs/start in the spec."},
	}
	if !reflect.DeepEqual(points, want) {
		t.Errorf("points = %+v", points)
	}
}

// TestPointsStopsAtTheFirstBrokenRule is each file that [verdictformat.Points] stops
// at, with the error, which starts with the fix; an error about one point contains its
// number. The schema passes the verdict of each file that Points reads, and of a file
// with an action of its form that Points does not take, and fails every other one.
func TestPointsStopsAtTheFirstBrokenRule(t *testing.T) {
	schema := compiled(t)
	two := func(second string) string { return "[" + runAgainPoint + ", " + second + "]" }
	many := func(n int) string {
		return "[" + strings.TrimSuffix(strings.Repeat(runAgainPoint+", ", n), ", ") + "]"
	}
	text := func(s string) string { return two(`{"text": "` + s + `", "action": "run_again"}`) }
	fix := func(s string) string { return two(`{"text": "a", "action": "run_again", "fix": "` + s + `"}`) }
	variables := func(list string) string {
		return two(`{"text": "a", "action": "run_again", "variables": ` + list + `}`)
	}
	names := func(n int) string {
		list := make([]string, n)
		for i := range list {
			list[i] = strconv.Quote("NAME_" + strconv.Itoa(i))
		}
		return "[" + strings.Join(list, ", ") + "]"
	}
	for _, c := range []struct {
		file, want string
		// schemaTakes is whether the schema takes the verdict escalate with the file's points.
		schemaTakes bool
	}{
		{many(1), "", true},
		{many(20), "", true},
		{text(strings.Repeat("é", 500)), "", true},
		{text(`One sentence, with ' and \" and \\.`), "", true},
		{text(`One\tsentence.`), "Write the text of point 2 on one line. It has a tab (U+0009).", false},
		{text(`One\nsentence.`), "Write the text of point 2 on one line. It has a line break (U+000A).", false},
		{text(`One\r\nsentence.`), "Write the text of point 2 on one line. It has a line break (U+000D).", false},
		{two(`{"text": "a", "action": "answer", "question": "` + strings.Repeat("a", 32) + `"}`), "", true},
		{`{"text": "a", "action": "run_again"}`, `Write the points as a JSON array, such as [{"text": "…", "action": "run_again"}]. The file is a JSON object.`, false},
		{`[` + runAgainPoint, `Write the points as one JSON array, such as [{"text": "…", "action": "run_again"}]. Reading the JSON failed: unexpected EOF`, false},
		{many(1) + many(1), `Write the points as one JSON array, such as [{"text": "…", "action": "run_again"}]. Reading the JSON failed: the file continues after the JSON array`, false},
		{many(1) + "\n\\ud800", `Write the points as one JSON array, such as [{"text": "…", "action": "run_again"}]. Reading the JSON failed: the file continues after the JSON array`, false},
		{`{"text": "a"} []`, `Write the points as a JSON array, such as [{"text": "…", "action": "run_again"}]. The file is a JSON object.`, false},
		{" \n", `Write the points as a JSON array, such as [{"text": "…", "action": "run_again"}]. The file is empty.`, false},
		{`[]`, "Write at least one point. The array is empty.", false},
		{many(21), "Write at most 20 points. The array has 21.", false},
		{two(`"The spec's links are broken."`), "Write each point as {text, action}: point 2 is a JSON string.", false},
		{two(`{"text": "The checks script failed."}`), "Write each point as {text, action}: point 2 has no action.", false},
		{two(`{"action": "run_again"}`), "Write each point as {text, action}: point 2 has no text.", false},
		{two(`{"text": "a", "action": "run_again", "gaps": "Add the empty cart."}`), `Remove "gaps" from point 2: a point has only text, action, question, fix and variables.`, false},
		{two(`{"text": 1, "action": "run_again"}`), "Write the text of point 2 as a JSON string. The text is a JSON number.", false},
		{text(""), "Write the text of point 2: one sentence on one line, 1 to 500 characters. The text is empty.", false},
		{text(strings.Repeat("a", 501)), "Shorten the text of point 2 to at most 500 characters. The text has 501.", false},
		{text(`One\u0007sentence.`), "Remove the character U+0007 from the text of point 2: the contract's $defs line excludes it.", false},
		{text("One \u202esentence."), "Remove the character U+202E from the text of point 2: the contract's $defs line excludes it.", false},
		{two(`{"text": "a", "action": "ask"}`), `Set the action of point 2 to answer, run_again or go_back. The action is "ask".`, true},
		{two(`{"text": "a", "action": "approve_spend"}`), `Set the action of point 2 to answer, run_again or go_back. The action is "approve_spend".`, true},
		{two(`{"text": "a", "action": 3}`), `Set the action of point 2 to answer, run_again or go_back. The action is 3.`, false},
		{two(`{"text": "a", "action": "answer"}`), "Add question, the id of an open question, to point 2: a point with the action answer has one.", false},
		{two(`{"text": "a", "action": "run_again", "question": "q4"}`), "Remove question from point 2: a point with the action run_again has none.", false},
		{two(`{"text": "a", "action": "answer", "question": "Q 4"}`), `Set the question of point 2 to a question's id, such as q1: 1 to 32 lower-case letters, digits and hyphens. The id is "Q 4".`, false},
		{two(`{"text": "a", "action": "answer", "question": null}`), `Set the question of point 2 to a question's id, such as q1: 1 to 32 lower-case letters, digits and hyphens. The id is null.`, false},
		{two(`{"text": "a", "action": "answer", "question": "` + strings.Repeat("a", 33) + `"}`), `Set the question of point 2 to a question's id, such as q1: 1 to 32 lower-case letters, digits and hyphens. The id is "` + strings.Repeat("a", 33) + `".`, false},
		{fix(strings.Repeat("é", 500)), "", true},
		{fix(`Fix the link to /docs/start.`), "", true},
		{two(`{"text": "a", "action": "answer", "question": "q4", "fix": "Answer q4."}`), "Remove fix from point 2: a point with the action answer has none.", false},
		{two(`{"text": "a", "action": "run_again", "fix": 1}`), "Write the fix of point 2 as a JSON string. The fix is a JSON number.", false},
		{two(`{"text": "a", "action": "run_again", "fix": null}`), "Write the fix of point 2 as a JSON string. The fix is a JSON null.", false},
		{fix(""), "Write the fix of point 2: one sentence on one line, 1 to 500 characters. The fix is empty.", false},
		{fix(strings.Repeat("a", 501)), "Shorten the fix of point 2 to at most 500 characters. The fix has 501.", false},
		{fix(`One\nsentence.`), "Write the fix of point 2 on one line. It has a line break (U+000A).", false},
		{fix(`One\tsentence.`), "Write the fix of point 2 on one line. It has a tab (U+0009).", false},
		{fix("One \u202esentence."), "Remove the character U+202E from the fix of point 2: the contract's $defs line excludes it.", false},
		{variables(`["API_TOKEN", "_db_url2"]`), "", true},
		{variables(names(32)), "", true},
		{variables(`["` + strings.Repeat("A", 128) + `"]`), "", true},
		{two(`{"text": "a", "action": "run_again", "fix": "Set API_TOKEN.", "variables": ["API_TOKEN"]}`), "", true},
		{two(`{"text": "a", "action": "answer", "question": "q4", "variables": ["API_TOKEN"]}`), "Remove variables from point 2: a point with the action answer has none.", false},
		{variables(`"API_TOKEN"`), "Write the variables of point 2 as a JSON array of names. The variables are a JSON string.", false},
		{variables(`[]`), "List 1 to 32 names in the variables of point 2. The list has 0.", false},
		{variables(names(33)), "List 1 to 32 names in the variables of point 2. The list has 33.", false},
		{variables(`["API_TOKEN", "API_TOKEN"]`), `List each variable of point 2 once. "API_TOKEN" is there twice.`, false},
		{variables(`["API-TOKEN"]`), `Set each variable of point 2 to a variable's name, such as API_TOKEN: a letter or _, then letters, digits and _, at most 128 characters. The name is "API-TOKEN".`, false},
		{variables(`["1TOKEN"]`), `Set each variable of point 2 to a variable's name, such as API_TOKEN: a letter or _, then letters, digits and _, at most 128 characters. The name is "1TOKEN".`, false},
		{variables(`[""]`), `Set each variable of point 2 to a variable's name, such as API_TOKEN: a letter or _, then letters, digits and _, at most 128 characters. The name is "".`, false},
		{variables(`[1]`), `Set each variable of point 2 to a variable's name, such as API_TOKEN: a letter or _, then letters, digits and _, at most 128 characters. The name is 1.`, false},
		{variables(`["` + strings.Repeat("A", 129) + `"]`), `Set each variable of point 2 to a variable's name, such as API_TOKEN: a letter or _, then letters, digits and _, at most 128 characters. The name is "` + strings.Repeat("A", 62) + `….`, false},
	} {
		_, err := verdictformat.Points(runapi.VerdictEscalate, []byte(c.file))
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.file, err)
		case c.want != "" && (err == nil || err.Error() != c.want):
			t.Errorf("%s:\n got %v\nwant %s", c.file, err, c.want)
		}

		var points any
		if json.Unmarshal([]byte(c.file), &points) != nil {
			continue
		}
		doc := map[string]any{"verdict": "escalate", "points": points}
		if err := schema.Validate(doc); (err == nil) != c.schemaTakes {
			t.Errorf("%s: the schema's result is %v, Points' is %q", c.file, err, c.want)
		}
	}
}

// TestPointsTakesGoBackWithChangesRequestedAlone is each points file with a go_back point:
// changes-requested takes it with text alone, with a fix, and beside a run_again point,
// and no go_back point has a question. escalate takes no go_back point, and
// changes-requested no answer point. The schema passes and fails the same verdicts, and
// fails a go_back point with passed.
func TestPointsTakesGoBackWithChangesRequestedAlone(t *testing.T) {
	schema := compiled(t)
	const (
		goBack    = `{"text": "The plan has no criterion for the new screen.", "action": "go_back"}`
		goBackFix = `{"text": "The plan has no criterion for the new screen.", "action": "go_back", "fix": "Add a criterion for the screen."}`
	)
	for _, c := range []struct {
		verdict, file, want string
	}{
		{"changes-requested", "[" + goBack + "]", ""},
		{"changes-requested", "[" + goBackFix + "]", ""},
		{"changes-requested", "[" + runAgainPoint + ", " + goBack + ", " + fixPoint + ", " + goBackFix + "]", ""},
		{"changes-requested", `[{"text": "a", "action": "go_back", "question": "q4"}]`, "Remove question from point 1: a point with the action go_back has none."},
		{"escalate", `[{"text": "a", "action": "go_back", "question": "q4"}]`, "Remove question from point 1: a point with the action go_back has none."},
		{"escalate", "[" + runAgainPoint + ", " + goBack + "]",
			"Set the action of each point of --points to answer or run_again: escalate takes no other.\n  Point 2 has the action \"go_back\"."},
		{"escalate", "[" + goBackFix + "]",
			"Set the action of each point of --points to answer or run_again: escalate takes no other.\n  Point 1 has the action \"go_back\"."},
		{"changes-requested", `[{"text": "The tests need a token.", "action": "run_again", "variables": ["API_TOKEN"]}, ` + goBack + "]", ""},
		{"changes-requested", `[{"text": "a", "action": "go_back", "variables": ["API_TOKEN"]}]`, "Remove variables from point 1: a point with the action go_back has none."},
		{"changes-requested", "[" + goBack + ", " + answerPoint + "]",
			"Set the action of each point of --points to run_again or go_back: changes-requested takes no other.\n  Point 2 has the action \"answer\"."},
	} {
		points, err := verdictformat.Points(c.verdict, []byte(c.file))
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s with %s: %v", c.verdict, c.file, err)
		case c.want != "" && (err == nil || err.Error() != c.want):
			t.Errorf("%s with %s:\n got %v\nwant %s", c.verdict, c.file, err, c.want)
		}
		if c.want == "" {
			var wrote []runapi.Point
			if err := json.Unmarshal([]byte(c.file), &wrote); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(points, wrote) {
				t.Errorf("%s: points = %+v, want them as the file has them", c.file, points)
			}
		}
		var doc any
		if err := json.Unmarshal([]byte(`{"verdict": "`+c.verdict+`", "points": `+c.file+`}`), &doc); err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(doc); (err == nil) != (c.want == "") {
			t.Errorf("%s with %s: the schema's result is %v, Points' is %q", c.verdict, c.file, err, c.want)
		}
	}
	var passed any
	if err := json.Unmarshal([]byte(`{"verdict": "passed", "points": [`+goBack+`]}`), &passed); err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(passed); err == nil {
		t.Error("the schema passes a go_back point with passed")
	}
}

// TestPointsNeedsPlainUTF8 stops at a file with a byte order mark, a file that is not
// UTF-8, and a string with an escape of a lone UTF-16 surrogate, which encoding/json
// reads as U+FFFD. An escaped pair and an escaped backslash before a u read.
func TestPointsNeedsPlainUTF8(t *testing.T) {
	text := func(s string) string { return `[{"text": "` + s + `", "action": "run_again"}]` }
	for _, c := range []struct {
		file string
		want error
	}{
		{"\xef\xbb\xbf" + text("One sentence."), verdictformat.ErrByteOrderMark},
		{text("One \xff sentence."), verdictformat.ErrNotUTF8},
		{text(`One \ud800 sentence.`), verdictformat.ErrLoneSurrogate},
		{text(`One \udc00 sentence.`), verdictformat.ErrLoneSurrogate},
		{text(`One \ud800\u0041 sentence.`), verdictformat.ErrLoneSurrogate},
		{text(`One \ud800`), verdictformat.ErrLoneSurrogate},
		{text(`One \ud83d\ude00 sentence.`), nil},
		{text(`One \\ud800 sentence.`), nil},
		{text(`One \u00e9 sentence.`), nil},
	} {
		_, err := verdictformat.Points(runapi.VerdictEscalate, []byte(c.file))
		if err != c.want {
			t.Errorf("%q: err = %v, want %v", c.file, err, c.want)
		}
	}
	if got := verdictformat.ErrByteOrderMark.Error(); got != "Save the file without a byte order mark." {
		t.Errorf("ErrByteOrderMark = %q", got)
	}
	if got := verdictformat.ErrNotUTF8.Error(); got != "Save the file as UTF-8." {
		t.Errorf("ErrNotUTF8 = %q", got)
	}
	if got := verdictformat.ErrLoneSurrogate.Error(); got != `Remove the escape of a lone surrogate, such as \ud800, from the file.` {
		t.Errorf("ErrLoneSurrogate = %q", got)
	}
}

// TestCheck keeps [verdictformat.Check] and the contract's file in step: each verdict is
// passed by both or failed by both, and the error starts with the fix.
func TestCheck(t *testing.T) {
	schema := compiled(t)
	for _, c := range []struct {
		doc   string
		valid bool
	}{
		{`{"verdict": "passed"}`, true},
		{`{"verdict": "changes-requested"}`, true},
		{`{"verdict": "changes-requested", "points": [` + runAgainPoint + `]}`, true},
		{`{"verdict": "changes-requested", "points": [` + answerPoint + `]}`, false},
		{`{"verdict": "changes-requested", "points": [` + fixPoint + `]}`, true},
		{`{"verdict": "escalate", "points": [` + fixPoint + `, ` + answerPoint + `]}`, true},
		{`{"verdict": "escalate", "points": [{"text": "a", "action": "answer", "question": "q4", "fix": "Answer q4."}]}`, false},
		{`{"verdict": "escalate", "points": [` + answerPoint + `]}`, true},
		{`{"verdict": "escalate"}`, false},
		{`{"verdict": "passed", "points": [` + runAgainPoint + `]}`, false},
		{`{"verdict": "passed", "gaps": "Add the empty cart."}`, false},
		{`{"verdict": "maybe"}`, true},
		{`{"verdict": "approve-spend", "points": [{"text": "Approve the spend.", "action": "approve_spend", "question": "q1", "fix": "Approve it."}]}`, true},
		{`{"verdict": "escalate", "points": [{"text": "Approve the spend.", "action": "approve_spend"}]}`, true},
		{`{"verdict": "changes-requested", "points": [{"text": "Approve the spend.", "action": "approve_spend"}]}`, false},
		{`{"verdict": "escalate", "points": [{"text": "a", "action": "run_again", "question": "q1"}]}`, false},
		{`{"verdict": "changes-requested", "points": [{"text": "a", "action": "run_again", "variables": ["API_TOKEN", "DATABASE_URL"]}]}`, true},
		{`{"verdict": "escalate", "points": [{"text": "a", "action": "run_again", "variables": ["API_TOKEN"]}]}`, true},
		{`{"verdict": "changes-requested", "points": [{"text": "a", "action": "go_back", "variables": ["API_TOKEN"]}]}`, false},
		{`{"verdict": "escalate", "points": [{"text": "a", "action": "answer", "question": "q4", "variables": ["API_TOKEN"]}]}`, false},
		{`{"verdict": "escalate", "points": [{"text": "a", "action": "approve_spend", "variables": ["API_TOKEN"]}]}`, true},
		{`{"verdict": "escalate", "points": [{"text": "a", "action": "run_again", "variables": []}]}`, false},
		{`{"verdict": "escalate", "points": [{"text": "a", "action": "run_again", "variables": ["API_TOKEN", "API_TOKEN"]}]}`, false},
		{`{"verdict": "escalate", "points": [{"text": "a", "action": "run_again", "variables": ["API-TOKEN"]}]}`, false},
		{`{"verdict": "Passed"}`, false},
		{`{"verdict": "1st"}`, false},
		{`{"verdict": "approve_spend"}`, false},
		{`{"verdict": ""}`, false},
		{`{"verdict": "` + strings.Repeat("a", 65) + `"}`, false},
		{`{"verdict": "` + strings.Repeat("a", 64) + `"}`, true},
		{`{"verdict": "escalate", "points": [{"text": "a", "action": "run-again"}]}`, false},
		{`{"verdict": "escalate", "points": [{"text": "a", "action": "` + strings.Repeat("a", 65) + `"}]}`, false},
		{`{"verdict": "passed", "track": {"id": "small-change", "reason": "The change touches one file."}}`, true},
		{`{"verdict": "escalate", "points": [` + answerPoint + `], "track": {"id": "standard", "reason": "A person decides."}}`, true},
		{`{"verdict": "passed", "track": {"id": "small-change", "kind": "A text that the product shows", "reason": "One file."}}`, false},
		{`{"verdict": "passed", "track": {"id": "small-change"}}`, false},
		{`{"verdict": "passed", "track": {"reason": "The change touches one file."}}`, false},
		{`{"verdict": "passed", "track": {"id": "small-change", "reason": ""}}`, false},
		{`{"verdict": "passed", "track": {"id": "small-change", "reason": "One file.", "value": "short"}}`, false},
		{`{"verdict": "passed", "stage": {"id": "st_0000000001", "reason": "The code is written."}}`, true},
		{`{"verdict": "passed", "track": {"id": "small-change", "reason": "One file."}, "stage": {"id": "st_0000000001", "reason": "One file."}}`, true},
		{`{"verdict": "passed", "stage": {"id": "st_0000000001"}}`, false},
		{`{"verdict": "passed", "stage": {"reason": "The code is written."}}`, false},
		{`{"verdict": "passed", "stage": {"id": "st_0000000001", "reason": "` + strings.Repeat("a", 301) + `"}}`, false},
		{`{"verdict": "passed", "stage": {"id": "st_0000000001", "reason": "` + strings.Repeat("a", 300) + `"}}`, true},
		{`{"verdict": "passed", "stage": {"id": "st_0000000001", "reason": "The code is written.\nIt has tests."}}`, false},
		{`{"verdict": "passed", "stage": {"id": "build", "reason": "The code is written."}}`, false},
		{`{"verdict": "passed", "stage": {"id": "st_0000000001", "reason": "The code is written.", "name": "Build"}}`, false},
		{`{"verdict": "passed", "stage": "st_0000000001"}`, false},
		{`{"verdict": "changes-requested", "stage": {"id": "st_0000000001", "reason": "The code is written."}}`, false},
		{`{"verdict": "escalate", "points": [` + answerPoint + `], "stage": {"id": "st_0000000001", "reason": "The code is written."}}`, false},
		{`{"verdict": "approve-spend", "stage": {"id": "st_0000000001", "reason": "The code is written."}}`, false},
	} {
		err := verdictformat.Check([]byte(c.doc))
		if (err == nil) != c.valid {
			t.Errorf("%s: valid=%v err=%v", c.doc, c.valid, err)
		}
		if err != nil && !strings.HasPrefix(err.Error(), "Fix the verdict to match contracts/harness/v1/verdict.schema.json: ") {
			t.Errorf("%s: err = %v", c.doc, err)
		}
		var doc any
		if err := json.Unmarshal([]byte(c.doc), &doc); err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(doc); (err == nil) != c.valid {
			t.Errorf("%s: the schema's result is %v", c.doc, err)
		}
	}
}

// TestTheSchemaTakesAKindKnownDoesNotKnow: the schema takes each kind of its form, and
// [verdictformat.Known] is true for the three kinds of this version alone.
func TestTheSchemaTakesAKindKnownDoesNotKnow(t *testing.T) {
	for kind, known := range map[string]bool{"passed": true, "changes-requested": true, "escalate": true, "approve-spend": false, "a": false, "none": false} {
		doc := `{"verdict": ` + strconv.Quote(kind) + `}`
		if kind == "escalate" {
			doc = `{"verdict": "escalate", "points": [` + runAgainPoint + `]}`
		}
		if err := verdictformat.Check([]byte(doc)); err != nil {
			t.Errorf("%q: %v", kind, err)
		}
		if verdictformat.Known(kind) != known {
			t.Errorf("Known(%q) is %v", kind, !known)
		}
	}
}

// TestLineRuleIsTheSchemasCharacters keeps [primitives.StopsLine] and the pattern of the
// schema's $defs line in step, tab, line feed and carriage return included, for every
// code point that is not a surrogate, the tag characters past U+FFFF too.
func TestLineRuleIsTheSchemasCharacters(t *testing.T) {
	schema := compiled(t)
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if r >= 0xd800 && r <= 0xdfff {
			continue
		}
		doc := map[string]any{"verdict": "escalate", "points": []any{
			map[string]any{"text": "a" + string(r), "action": "run_again"},
		}}
		if passed := schema.Validate(doc) == nil; passed == primitives.StopsLine(r) {
			t.Errorf("%U: the schema passes it: %v, StopsLine: %v", r, passed, primitives.StopsLine(r))
		}
	}
}

// TestCheckStopsALineOfEachMember is a verdict with a tag character in each line of text:
// [verdictformat.Check] stops it with the place.
func TestCheckStopsALineOfEachMember(t *testing.T) {
	const tag = "a\U000E0041b"
	for at, doc := range map[string]string{
		"/points/0/text": `{"verdict": "escalate", "points": [{"text": "` + tag + `", "action": "run_again"}]}`,
		"/points/1/fix":  `{"verdict": "changes-requested", "points": [` + runAgainPoint + `, {"text": "a", "action": "go_back", "fix": "` + tag + `"}]}`,
		"/track/reason":  `{"verdict": "passed", "track": {"id": "small-change", "reason": "` + tag + `"}}`,
		"/stage/reason":  `{"verdict": "passed", "stage": {"id": "st_0000000001", "reason": "` + tag + `"}}`,
	} {
		want := "Fix the verdict to match contracts/harness/v1/verdict.schema.json: at '" + at + "': "
		if err := verdictformat.Check([]byte(doc)); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s:\n got %v\nwant %s", doc, err, want)
		}
	}
}

// TestPointsWithATagOrAZeroWidthCharacterAreStopped is a point whose text has a tag
// character or a zero width space: the check stops it, and a joiner in an emoji sequence
// passes.
func TestPointsWithATagOrAZeroWidthCharacterAreStopped(t *testing.T) {
	family := "\U0001F468\u200d\U0001F469"
	for text, valid := range map[string]bool{
		"Fix a\U000E0041b": false, "Fix a\u200bb": false, "Fix a\u0600b": false,
		"Fix a\u200cb": true, "Fix " + family: true,
	} {
		body, err := json.Marshal(map[string]any{"verdict": "escalate", "points": []any{
			map[string]any{"text": text, "action": "run_again"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if got := verdictformat.Check(body) == nil; got != valid {
			t.Errorf("%q: the check's result is %v", text, got)
		}
	}
}

// TestTrackLimitsAreTheSchemasLimits keeps [verdictformat.ValidTrackID], [verdictformat.MaxReason]
// and [verdictformat.CheckTrack] in step with the schema: each id and reason is valid for
// the one when it is for the other.
func TestTrackLimitsAreTheSchemasLimits(t *testing.T) {
	schema := compiled(t)
	valid := func(track map[string]any) bool {
		return schema.Validate(map[string]any{"verdict": "passed", "track": track}) == nil
	}
	for _, id := range []string{
		"a", "small-change", "a1", "a-1", "a1-b2-c3", strings.Repeat("a", 40), strings.Repeat("a", 41),
		"", "A", "small_change", "small--change", "small-", "-small", "1small", "small change", "small-é",
	} {
		track := map[string]any{"id": id, "reason": "One file."}
		if got, want := verdictformat.ValidTrackID(id), valid(track); got != want {
			t.Errorf("id %q: ValidTrackID = %v, the schema passes it: %v", id, got, want)
		}
		err := verdictformat.CheckTrack(runapi.Track{ID: id, Reason: "One file."})
		if (err == nil) != valid(track) {
			t.Errorf("id %q: CheckTrack = %v, the schema passes it: %v", id, err, valid(track))
		}
	}
	for _, reason := range []string{
		"a", strings.Repeat("a", verdictformat.MaxReason), strings.Repeat("é", verdictformat.MaxReason),
		strings.Repeat("a", verdictformat.MaxReason+1), "", "One\nfile.", "One\tfile.", "One\u200bfile.",
	} {
		err := verdictformat.CheckTrack(runapi.Track{ID: "small-change", Reason: reason})
		if want := valid(map[string]any{"id": "small-change", "reason": reason}); (err == nil) != want {
			t.Errorf("reason %q: CheckTrack = %v, the schema passes it: %v", reason, err, want)
		}
	}
}

// TestStageLimitsAreTheSchemasLimits keeps [verdictformat.ValidStageID], [verdictformat.MaxReason]
// and [verdictformat.CheckStage] in step with the schema, and the stage id with the one of
// process.schema.json: each id and reason is valid for the one when it is for the other.
func TestStageLimitsAreTheSchemasLimits(t *testing.T) {
	schema := compiled(t)
	valid := func(stage map[string]any) bool {
		return schema.Validate(map[string]any{"verdict": "passed", "stage": stage}) == nil
	}
	process, err := os.ReadFile("../../contracts/harness/v1/process.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var defs struct {
		Defs struct {
			StageID struct {
				Pattern string `json:"pattern"`
			} `json:"stage_id"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(process, &defs); err != nil {
		t.Fatal(err)
	}
	verdict, err := os.ReadFile(contract)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(verdict), strconv.Quote(defs.Defs.StageID.Pattern)) {
		t.Errorf("the verdict schema has no stage id pattern %q of process.schema.json", defs.Defs.StageID.Pattern)
	}
	for _, id := range []string{
		"st_0000000001", "st_abcdefghjk", "st_mnpqrstvwx", "st_yz00000000",
		"", "st_000000000", "st_00000000001", "st_000000000i", "st_000000000l", "st_000000000o", "st_000000000u",
		"st_000000000A", "ST_0000000001", "build", "st-0000000001", " st_0000000001",
	} {
		stage := map[string]any{"id": id, "reason": "One file."}
		if got, want := verdictformat.ValidStageID(id), valid(stage); got != want {
			t.Errorf("id %q: ValidStageID = %v, the schema passes it: %v", id, got, want)
		}
		if err := verdictformat.CheckStage(runapi.Stage{ID: id, Reason: "One file."}); (err == nil) != valid(stage) {
			t.Errorf("id %q: CheckStage = %v, the schema passes it: %v", id, err, valid(stage))
		}
	}
	for _, reason := range []string{
		"a", strings.Repeat("a", verdictformat.MaxReason), strings.Repeat("é", verdictformat.MaxReason),
		strings.Repeat("a", verdictformat.MaxReason+1), "", "One\nfile.", "One\tfile.", "One\u200bfile.",
	} {
		err := verdictformat.CheckStage(runapi.Stage{ID: "st_0000000001", Reason: reason})
		if want := valid(map[string]any{"id": "st_0000000001", "reason": reason}); (err == nil) != want {
			t.Errorf("reason %q: CheckStage = %v, the schema passes it: %v", reason, err, want)
		}
	}
}
