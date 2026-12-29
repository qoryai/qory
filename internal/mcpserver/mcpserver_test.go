package mcpserver

import (
	"bytes"
	"strings"
	"testing"
)

// TestAServerWithNoTools is one connection to a server with no tools, from initialize to
// the end of its input: one line per request, none for a notification, and an empty list.
func TestAServerWithNoTools(t *testing.T) {
	var out bytes.Buffer
	err := (&Server{Command: "qory test", Name: "qory", Version: "1"}).Serve(strings.NewReader(strings.Join([]string{
		`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":"a","method":"ping"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"x"}}`,
	}, "\n")), &out)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"jsonrpc":"2.0","id":0,"result":{"capabilities":{"tools":{"listChanged":false}},"protocolVersion":"2025-06-18","serverInfo":{"name":"qory","version":"1"}}}
{"jsonrpc":"2.0","id":"a","result":{}}
{"jsonrpc":"2.0","id":2,"result":{"tools":[]}}
{"jsonrpc":"2.0","id":3,"error":{"code":-32602,"message":"Call no tool: the server has none."}}
`
	if out.String() != want {
		t.Errorf("the responses are\n%s\nwant\n%s", out.String(), want)
	}
}

// TestARefusalAnswersEveryRequest: a server with a refusal gives it as the error of the first
// request, so a client that requires the server does not start.
func TestARefusalAnswersEveryRequest(t *testing.T) {
	var out bytes.Buffer
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n" + `{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n"
	if err := (&Server{Name: "x", Version: "1", Refusal: "Not here."}).Serve(strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); strings.Count(got, `"message":"Not here."`) != 2 || strings.Contains(got, `"result"`) {
		t.Errorf("got %s", got)
	}
}
