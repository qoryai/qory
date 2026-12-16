package cmd

import (
	"encoding/json"

	"github.com/qoryai/integrations/contracts"
)

// DeliverOf is the deliver that a run from a run code takes from documents, the documents
// of the answer to the code, as [codeRunOf] reads them: nil for none.
func DeliverOf(documents json.RawMessage) ([]contracts.Deliver, error) {
	doc, err := codeDocumentsOf(documents)
	if err != nil {
		return nil, err
	}
	r, err := codeRunOf(doc)
	if err != nil {
		return nil, err
	}
	return r.deliver, nil
}

// WithWritePlace adds to doc, run documents as a map, the write place that Qory Apiary sets
// on a run of a work item with a target, qory/<work item id> in the target's collection,
// when doc has none. A write_place of nil leaves doc with none.
func WithWritePlace(doc map[string]any) {
	subject, _ := doc["subject"].(map[string]any)
	target, _ := doc["target"].(map[string]any)
	id, _ := subject["id"].(string)
	if place, ok := doc["write_place"]; ok && place == nil {
		delete(doc, "write_place")
		return
	}
	if _, ok := doc["write_place"]; ok || subject["kind"] != "work_item" || target == nil {
		return
	}
	doc["write_place"] = map[string]any{"collection": target["collection"], "kind": "work_branch", "ref": "qory/" + id}
}
