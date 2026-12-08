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

// valid are fault files that the contract accepts, with their reasons.
var valid = map[string]string{
	`{"reason": "The checks script exited 2: install the test runner in the stack's image."}`: "The checks script exited 2: install the test runner in the stack's image.",
	`{"reason": "x"}`: "x",
	`{"reason": "` + strings.Repeat("é", faultfile.MaxReason) + `"}`: strings.Repeat("é", faultfile.MaxReason),
}

// invalid are fault files that the contract refuses, each with the cause that [faultfile.Reason]
// gives.
var invalid = map[string]string{
	`{}`:                      "the file has no reason",
	`{"reason": ""}`:          "the reason is empty",
	`{"reason": 7}`:           "the reason is not a string",
	`{"reason": "a", "b": 1}`: "the file has a member other than reason",
	`{"reason": "` + strings.Repeat("a", faultfile.MaxReason+1) + `"}`: "the reason has more than 500 characters",
	`{"reason": "line one\nline two"}`:                                 "the reason is more than one line, or has a control character",
	`{"reason": "line one\r"}`:                                         "the reason is more than one line, or has a control character",
	`{"reason": "line one\u2028line two"}`:                             "the reason is more than one line, or has a control character",
	`{"reason": "red \u001b[31mtext"}`:                                 "the reason is more than one line, or has a control character",
	`{"reason": "a\u0085b"}`:                                           "the reason is more than one line, or has a control character",
	`["reason"]`:                                                       "the file is not one JSON object",
	`"reason"`:                                                         "the file is not one JSON object",
}

// notJSON are fault files that are not one JSON value.
var notJSON = []string{``, `reason: x`, `{"reason": "a"} {}`, `{"reason": "a"`}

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

// TestReasonReadsTheFile gives the reason of each valid file, and the cause of each invalid
// one.
func TestReasonReadsTheFile(t *testing.T) {
	for text, want := range valid {
		if got, err := faultfile.Reason([]byte(text)); err != nil || got != want {
			t.Errorf("%q: the reason is %q, %v, want %q", text, got, err, want)
		}
	}
	for text, want := range invalid {
		if _, err := faultfile.Reason([]byte(text)); err == nil || err.Error() != want {
			t.Errorf("%q: the error is %v, want %q", text, err, want)
		}
	}
	for _, text := range notJSON {
		if _, err := faultfile.Reason([]byte(text)); err == nil || err.Error() != "the file is not JSON" {
			t.Errorf("%q: the error is %v, want the file is not JSON", text, err)
		}
	}
}
