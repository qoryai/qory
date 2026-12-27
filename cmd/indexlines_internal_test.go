package cmd

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

// TestIndexLinesBreaksOnlyBeforeArtifactsAndVersions is an index as the run API sends it,
// with a line for each artifact's head and each version, and indexes whose texts have the
// brackets, the quotes and the commas of JSON: the result has the same JSON value, and
// without the line breaks the same bytes.
func TestIndexLinesBreaksOnlyBeforeArtifactsAndVersions(t *testing.T) {
	for name, c := range map[string]struct{ index, want string }{
		"no artifact": {`{"artifacts":[]}`, `{"artifacts":[]}`},
		"two artifacts": {
			`{"version":1,"artifacts":[{"type":"a","newest_version":2,"versions":[{"id":"1","writer":{"kind":"run"},"files":[{"filename":"f"},{"filename":"g"}]},{"id":"2","files":[]}]},{"type":"b","versions":[]}]}`,
			"{\"version\":1,\"artifacts\":[\n{\"type\":\"a\",\"newest_version\":2,\"versions\":[\n{\"id\":\"1\",\"writer\":{\"kind\":\"run\"},\"files\":[{\"filename\":\"f\"},{\"filename\":\"g\"}]},\n{\"id\":\"2\",\"files\":[]}]},\n{\"type\":\"b\",\"versions\":[]}]}",
		},
		"brackets and quotes in a text": {
			`{"artifacts":[{"name":"]}[{,{\"","versions":[{"note":"a\\","x":"\\\",{"}]}]}`,
			"{\"artifacts\":[\n{\"name\":\"]}[{,{\\\"\",\"versions\":[\n{\"note\":\"a\\\\\",\"x\":\"\\\\\\\",{\"}]}]}",
		},
		"an object as a member": {
			`{"artifacts":[{"gate":{"by":{"name":"Ana"}},"versions":[ {"id":"1"}]}]}`,
			"{\"artifacts\":[\n{\"gate\":{\"by\":{\"name\":\"Ana\"}},\"versions\":[ \n{\"id\":\"1\"}]}]}",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := indexLines([]byte(c.index))
			if string(got) != c.want {
				t.Errorf("got\n%s\nwant\n%s", got, c.want)
			}
			if without := bytes.ReplaceAll(got, []byte("\n"), nil); string(without) != c.index {
				t.Errorf("without its line breaks the index is\n%s\nwant\n%s", without, c.index)
			}
			var before, after any
			if err := json.Unmarshal([]byte(c.index), &before); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(got, &after); err != nil || !reflect.DeepEqual(before, after) {
				t.Errorf("the index has another value: %v", err)
			}
		})
	}
}
