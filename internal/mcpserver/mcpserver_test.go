package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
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

// conversation is a client that writes one message and reads one, in turn.
type conversation struct {
	t     *testing.T
	in    *io.PipeWriter
	lines *bufio.Scanner
	ended chan error
}

// converse starts a server with one tool, call, for a client with the capabilities.
func converse(t *testing.T, capabilities string, call func(context.Context, *Client) (any, *Error)) *conversation {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &conversation{t: t, in: inW, lines: bufio.NewScanner(outR), ended: make(chan error, 1)}
	s := &Server{Command: "qory test", Name: "qory", Version: "1", Call: func(ctx context.Context, client *Client, _ json.RawMessage) (any, *Error) {
		return call(ctx, client)
	}}
	go func() {
		c.ended <- s.Serve(inR, outW)
		outW.Close()
	}()
	c.write(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":` + capabilities + `,"clientInfo":{"name":"claude-code","version":"1"}}}`)
	c.read()
	return c
}

func (c *conversation) write(line string) {
	c.t.Helper()
	if _, err := io.WriteString(c.in, line+"\n"); err != nil {
		c.t.Fatal(err)
	}
}

func (c *conversation) read() string {
	c.t.Helper()
	if !c.lines.Scan() {
		c.t.Fatalf("no line: %v", c.lines.Err())
	}
	return c.lines.Text()
}

// end closes the server's input, drops what it still writes and returns what Serve returned.
func (c *conversation) end() error {
	c.in.Close()
	for c.lines.Scan() {
	}
	return <-c.ended
}

const callOne = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"x"}}`

// ask is a tool that asks one question and returns the answer.
func ask(ctx context.Context, c *Client) (any, *Error) {
	answer, err := c.Ask(ctx, "Go on?", "Your answer", []string{"Yes", "No"})
	if err != nil {
		return map[string]any{"none": errors.Is(err, ErrNoDialog)}, nil
	}
	return map[string]any{"name": c.Name, "answer": answer}, nil
}

func TestADialog(t *testing.T) {
	for name, tt := range map[string]struct{ answer, want string }{
		"yes":        {`"result":{"action":"accept","content":{"answer":"Yes"}}`, `{"answer":"Yes","name":"claude-code"}`},
		"no":         {`"result":{"action":"accept","content":{"answer":"No"}}`, `{"answer":"No","name":"claude-code"}`},
		"declined":   {`"result":{"action":"decline"}`, `{"answer":"","name":"claude-code"}`},
		"closed":     {`"result":{"action":"cancel","content":{"answer":"Yes"}}`, `{"answer":"","name":"claude-code"}`},
		"other text": {`"result":{"action":"accept","content":{"answer":"Sure"}}`, `{"answer":"","name":"claude-code"}`},
		"empty":      {`"result":{"action":"accept"}`, `{"answer":"","name":"claude-code"}`},
		"error":      {`"error":{"code":-32601,"message":"no such method"}`, `{"none":true}`},
	} {
		t.Run(name, func(t *testing.T) {
			c := converse(t, `{"elicitation":{}}`, ask)
			c.write(callOne)
			want := `{"id":1,"jsonrpc":"2.0","method":"elicitation/create","params":{"message":"Go on?","requestedSchema":{"properties":{"answer":{"enum":["Yes","No"],"title":"Your answer","type":"string"}},"required":["answer"],"type":"object"}}}`
			if got := c.read(); got != want {
				t.Fatalf("the dialog is %s", got)
			}
			// A ping has its response while the dialog is open, and an answer to no dialog none.
			c.write(`{"jsonrpc":"2.0","id":7,"result":{"action":"accept","content":{"answer":"Yes"}}}`)
			c.write(`{"jsonrpc":"2.0","id":"p","method":"ping"}`)
			if got := c.read(); got != `{"jsonrpc":"2.0","id":"p","result":{}}` {
				t.Fatalf("the ping got %s", got)
			}
			c.write(`{"jsonrpc":"2.0","id":1,` + tt.answer + `}`)
			if got := c.read(); got != `{"jsonrpc":"2.0","id":1,"result":`+tt.want+`}` {
				t.Errorf("got %s", got)
			}
			if err := c.end(); err != nil {
				t.Error(err)
			}
		})
	}
}

// TestAForm has a dialog with a choice that has titles and with a text, neither required.
func TestAForm(t *testing.T) {
	form := func(ctx context.Context, c *Client) (any, *Error) {
		got, err := c.Form(ctx, "Which price?", []Field{
			{Key: "a_answer", Title: "Your answer", Choices: []Choice{{Value: "1", Title: "None (recommended)"}, {Value: "2", Title: "Zero"}}},
			{Key: "b_note", Title: "Note", MaxLength: 20},
		})
		if err != nil {
			return nil, InvalidParams(err.Error())
		}
		return map[string]any{"got": got}, nil
	}
	for name, tt := range map[string]struct{ answer, want string }{
		"both":              {`{"action":"accept","content":{"a_answer":"2","b_note":"in bold"}}`, `{"got":{"a_answer":"2","b_note":"in bold"}}`},
		"a text alone":      {`{"action":"accept","content":{"b_note":"in bold"}}`, `{"got":{"b_note":"in bold"}}`},
		"null and no field": {`{"action":"accept","content":{"a_answer":null,"other":"x"}}`, `{"got":{}}`},
		"the title":         {`{"action":"accept","content":{"a_answer":"Zero"}}`, `{"got":null}`},
		"a number":          {`{"action":"accept","content":{"a_answer":2}}`, `{"got":null}`},
		"declined":          {`{"action":"decline","content":{"a_answer":"2"}}`, `{"got":null}`},
	} {
		t.Run(name, func(t *testing.T) {
			c := converse(t, `{"elicitation":{}}`, form)
			c.write(callOne)
			want := `{"id":1,"jsonrpc":"2.0","method":"elicitation/create","params":{"message":"Which price?","requestedSchema":{"properties":{` +
				`"a_answer":{"oneOf":[{"const":"1","title":"None (recommended)"},{"const":"2","title":"Zero"}],"title":"Your answer","type":"string"},` +
				`"b_note":{"maxLength":20,"title":"Note","type":"string"}},"type":"object"}}}`
			if got := c.read(); got != want {
				t.Fatalf("the dialog is %s", got)
			}
			c.write(`{"jsonrpc":"2.0","id":1,"result":` + tt.answer + `}`)
			if got := c.read(); got != `{"jsonrpc":"2.0","id":1,"result":`+tt.want+`}` {
				t.Errorf("got %s", got)
			}
			if err := c.end(); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestAProgramWithoutADialog(t *testing.T) {
	for _, capabilities := range []string{`{}`, `{"elicitation":{"url":{}}}`} {
		c := converse(t, capabilities, ask)
		c.write(callOne)
		if got := c.read(); got != `{"jsonrpc":"2.0","id":1,"result":{"none":true}}` {
			t.Errorf("%s: got %s", capabilities, got)
		}
		c.end()
	}
}

func TestAProgramWithForms(t *testing.T) {
	c := converse(t, `{"elicitation":{"form":{},"url":{}}}`, ask)
	c.write(callOne)
	if got := c.read(); !strings.Contains(got, "elicitation/create") {
		t.Errorf("got %s", got)
	}
	c.end()
}

// TestACancelledCall has a call that the client cancels in its dialog: it gets no response,
// and the next call runs.
func TestACancelledCall(t *testing.T) {
	c := converse(t, `{"elicitation":{}}`, ask)
	c.write(callOne)
	c.read()
	c.write(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
	c.write(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"x"}}`)
	if got := c.read(); !strings.Contains(got, "elicitation/create") {
		t.Fatalf("got %s", got)
	}
	c.write(`{"jsonrpc":"2.0","id":2,"result":{"action":"decline"}}`)
	if got := c.read(); !strings.HasPrefix(got, `{"jsonrpc":"2.0","id":2,`) {
		t.Errorf("got %s", got)
	}
	c.end()
}

// TestTheInputEndsInADialog closes the program while its dialog is open: the call ends.
func TestTheInputEndsInADialog(t *testing.T) {
	ended := make(chan error, 1)
	c := converse(t, `{"elicitation":{}}`, func(ctx context.Context, c *Client) (any, *Error) {
		_, err := c.Ask(ctx, "Go on?", "Your answer", []string{"Yes"})
		ended <- err
		return nil, nil
	})
	c.write(callOne)
	c.read()
	c.in.Close()
	if err := <-ended; !errors.Is(err, context.Canceled) {
		t.Errorf("the dialog ended with %v", err)
	}
	if err := c.end(); err != nil {
		t.Error(err)
	}
}
