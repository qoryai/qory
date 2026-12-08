// Package faultfile is version 1 of the fault file: the file fault.json that a session writes
// to its outbox when it stopped on a fault of the harness's setup. The contract is
// contracts/harness/v1/fault.schema.json.
package faultfile

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"sync"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Name is the file's name in the outbox.
const Name = "fault.json"

// MaxReason is the most characters of the reason.
const MaxReason = 500

// schemaURL is the schema's $id, which it is compiled under.
const schemaURL = "https://qory.dev/contracts/harness/v1/fault.schema.json"

// faultSchema is a copy of contracts/harness/v1/fault.schema.json, byte for byte, which a
// test checks: go:embed does not reach a file above the package.
//
//go:embed fault.schema.json
var faultSchema []byte

// contract is the schema, compiled once.
var contract = sync.OnceValues(func() (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(faultSchema))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(jsonschema.SchemeURLLoader{})
	if err := c.AddResource(schemaURL, doc); err != nil {
		return nil, err
	}
	return c.Compile(schemaURL)
})

// Reason is the reason of data, a fault file that the schema accepts. The error of a file
// that the schema refuses is the cause, in words, with no full stop at its end.
func Reason(data []byte) (string, error) {
	schema, err := contract()
	if err != nil {
		return "", err
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return "", errors.New("the file is not JSON")
	}
	if schema.Validate(doc) == nil {
		return doc.(map[string]any)["reason"].(string), nil
	}
	return "", brokenBy(doc)
}

// brokenBy is the cause of doc, a document that the schema refuses.
func brokenBy(doc any) error {
	members, ok := doc.(map[string]any)
	if !ok {
		return errors.New("the file is not one JSON object")
	}
	for name := range members {
		if name != "reason" {
			return errors.New("the file has a member other than reason")
		}
	}
	value, ok := members["reason"]
	if !ok {
		return errors.New("the file has no reason")
	}
	reason, ok := value.(string)
	switch {
	case !ok:
		return errors.New("the reason is not a string")
	case reason == "":
		return errors.New("the reason is empty")
	case utf8.RuneCountInString(reason) > MaxReason:
		return fmt.Errorf("the reason has more than %d characters", MaxReason)
	}
	return errors.New("the reason is more than one line, or has a control character")
}
