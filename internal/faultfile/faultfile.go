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

// MaxModule is the most characters of the module.
const MaxModule = 64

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

// Fault is a fault file that the schema accepts.
type Fault struct {
	// Reason is the line for the person who reads the run's log.
	Reason string
	// Module is the name of the module whose code wrote the file.
	Module string
}

// Read is the fault of data, a fault file that the schema accepts. The error of a file that
// the schema refuses is the cause, in words, with no full stop at its end.
func Read(data []byte) (Fault, error) {
	schema, err := contract()
	if err != nil {
		return Fault{}, err
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return Fault{}, errors.New("the file is not JSON")
	}
	if schema.Validate(doc) == nil {
		members := doc.(map[string]any)
		return Fault{Reason: members["reason"].(string), Module: members["module"].(string)}, nil
	}
	return Fault{}, brokenBy(doc)
}

// brokenBy is the cause of doc, a document that the schema refuses.
func brokenBy(doc any) error {
	members, ok := doc.(map[string]any)
	if !ok {
		return errors.New("the file is not one JSON object")
	}
	for name := range members {
		if name != "reason" && name != "module" {
			return errors.New("the file has a member other than reason and module")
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
	value, ok = members["module"]
	if !ok {
		return errors.New("the file has no module")
	}
	module, ok := value.(string)
	switch {
	case !ok:
		return errors.New("the module is not a string")
	case module == "":
		return errors.New("the module is empty")
	case utf8.RuneCountInString(module) > MaxModule:
		return fmt.Errorf("the module has more than %d characters", MaxModule)
	}
	return errors.New("the reason is more than one line, or has a control character")
}
