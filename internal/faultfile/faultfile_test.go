package faultfile_test

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/qoryai/qory/internal/faultfile"
)

// contract is the schema's file in the contract.
const contract = "../../contracts/harness/v1/fault.schema.json"

// TestEmbeddedSchemaIsTheContract keeps the package's copy of the schema equal to the
// contract's file, byte for byte.
func TestEmbeddedSchemaIsTheContract(t *testing.T) {
	want, err := os.ReadFile(contract)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("fault.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("internal/faultfile/fault.schema.json differs from %s", contract)
	}
}

// valid are fault files that the contract accepts, with their faults.
var valid = map[string]faultfile.Fault{
	`{"reason": "The checks script exited 2: install the test runner in the stack's image.", "module": "core"}`: {Reason: "The checks script exited 2: install the test runner in the stack's image.", Module: "core"},
	`{"module": "m", "reason": "x"}`: {Reason: "x", Module: "m"},
	`{"reason": "` + strings.Repeat("é", faultfile.MaxReason) + `", "module": "` + strings.Repeat("é", faultfile.MaxModule) + `"}`: {Reason: strings.Repeat("é", faultfile.MaxReason), Module: strings.Repeat("é", faultfile.MaxModule)},
}

// invalid are fault files that the contract refuses, each with the cause that [faultfile.Read]
// gives.
var invalid = map[string]string{
	`{}`:                                     "the file has no reason",
	`{"module": "core"}`:                     "the file has no reason",
	`{"reason": "", "module": "core"}`:       "the reason is empty",
	`{"reason": 7, "module": "core"}`:        "the reason is not a string",
	`{"reason": "a", "module": "c", "b": 1}`: "the file has a member other than reason and module",
	`{"reason": "a"}`:                        "the file has no module",
	`{"reason": "a", "module": 7}`:           "the module is not a string",
	`{"reason": "a", "module": ""}`:          "the module is empty",
	`{"reason": "a", "module": "` + strings.Repeat("a", faultfile.MaxModule+1) + `"}`:    "the module has more than 64 characters",
	`{"reason": "` + strings.Repeat("a", faultfile.MaxReason+1) + `", "module": "core"}`: "the reason has more than 500 characters",
	`{"reason": "line one\nline two", "module": "core"}`:                                 "the reason is more than one line, or has a control character",
	`{"reason": "line one\r", "module": "core"}`:                                         "the reason is more than one line, or has a control character",
	`{"reason": "line one\u2028line two", "module": "core"}`:                             "the reason is more than one line, or has a control character",
	`{"reason": "red \u001b[31mtext", "module": "core"}`:                                 "the reason is more than one line, or has a control character",
	`{"reason": "a\u0085b", "module": "core"}`:                                           "the reason is more than one line, or has a control character",
	`["reason"]`: "the file is not one JSON object",
	`"reason"`:   "the file is not one JSON object",
}

// notJSON are fault files that are not one JSON value.
var notJSON = []string{``, `reason: x`, `{"reason": "a", "module": "core"} {}`, `{"reason": "a"`}

// TestTheContractChecksTheExamples checks each example against the contract's file itself.
func TestTheContractChecksTheExamples(t *testing.T) {
	schema, err := jsonschema.NewCompiler().Compile(contract)
	if err != nil {
		t.Fatal(err)
	}
	check := func(text string) error {
		doc, err := jsonschema.UnmarshalJSON(strings.NewReader(text))
		if err != nil {
			t.Fatalf("%q is not JSON: %v", text, err)
		}
		return schema.Validate(doc)
	}
	for text := range valid {
		if err := check(text); err != nil {
			t.Errorf("the contract refuses %q: %v", text, err)
		}
	}
	for text := range invalid {
		if check(text) == nil {
			t.Errorf("the contract accepts %q", text)
		}
	}
}

// TestReadReadsTheFile gives the reason and the module of each valid file, and the cause of
// each invalid one.
func TestReadReadsTheFile(t *testing.T) {
	for text, want := range valid {
		if got, err := faultfile.Read([]byte(text)); err != nil || got != want {
			t.Errorf("%q: the fault is %+v, %v, want %+v", text, got, err, want)
		}
	}
	for text, want := range invalid {
		if _, err := faultfile.Read([]byte(text)); err == nil || err.Error() != want {
			t.Errorf("%q: the error is %v, want %q", text, err, want)
		}
	}
	for _, text := range notJSON {
		if _, err := faultfile.Read([]byte(text)); err == nil || err.Error() != "the file is not JSON" {
			t.Errorf("%q: the error is %v, want the file is not JSON", text, err)
		}
	}
}
