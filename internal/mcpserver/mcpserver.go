// Package mcpserver serves tools over MCP on a pair of streams: JSON-RPC 2.0, one message
// per line. It responds to initialize, ping, tools/list and tools/call. Calls of tools run
// one after the other, and a call can ask the person a question in a dialog of the client's
// program, see [Client.Form]; every other message is handled meanwhile.
package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"sync"
)

// protocolVersions are the MCP versions that the server's result of an initialize can have,
// newest first. An initialize that asks for one of them gets that one in its result, and
// any other gets the first.
var protocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// The JSON-RPC error codes the server returns.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeNoMethod       = -32601
	codeInvalidParams  = -32602
)

// message is one JSON-RPC message from the client: a request when it has an id and a
// method, a notification when it has no id, and an answer to a dialog when it has no method.
type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// response is one JSON-RPC response.
type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// Error is the error of a response.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// InvalidParams is the error of a request whose parameters are of the wrong form.
func InvalidParams(message string) *Error { return &Error{codeInvalidParams, message} }

// Tool is one tool as tools/list lists it.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations"`
}

// Server is one MCP server.
type Server struct {
	// Command is the command that serves, such as qory review-files, for the error of a
	// message that is not JSON.
	Command string
	// Name and Version are the server's in the result of initialize.
	Name, Version string
	// Instructions is the text for the client's model in the result of initialize; ""
	// leaves it out.
	Instructions string
	// Tools are the tools, in the order tools/list lists them.
	Tools []Tool
	// Call returns the result of tools/call of client for its parameters. ctx ends when
	// the client cancels the call or goes away. A server with no tools has none.
	Call func(ctx context.Context, client *Client, params json.RawMessage) (any, *Error)
}

// Serve reads requests from in and writes responses to out until in ends and the calls
// before the end are done. It returns nil at the end of in, and an error when a message is
// not JSON or a write to out fails.
func (s *Server) Serve(in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &connection{server: s, out: out, calls: map[string]context.CancelFunc{}, dialogs: map[string]chan message{}, last: closed()}
	decoder := json.NewDecoder(in)
	for {
		var raw json.RawMessage
		err := decoder.Decode(&raw)
		if err == nil {
			err = c.handle(ctx, raw)
			if err == nil {
				continue
			}
		} else if errors.Is(err, io.EOF) {
			err = nil
		} else {
			_ = c.send(response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &Error{codeParse, "Send each message as JSON: " + err.Error()}})
			err = fmt.Errorf("Send %s JSON-RPC messages.\nA message is not JSON: %w", s.Command, err)
		}
		cancel()
		<-c.last
		return errors.Join(err, c.failed())
	}
}

// closed is a channel that is closed.
func closed() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}

// connection is one client of a server.
type connection struct {
	server *Server
	// last is closed when the newest call of a tool is done. Only the reader uses it.
	last chan struct{}
	// client is what the client said of itself. Only the reader uses it.
	client Client

	mu  sync.Mutex
	out io.Writer
	// err is the first error of a write to out.
	err error
	// calls ends each call of a tool that is not done, by its id.
	calls map[string]context.CancelFunc
	// dialogs has the answer to each open dialog, by its id, and asked counts them all.
	dialogs map[string]chan message
	asked   int
}

// send writes v as one line.
func (c *connection) send(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err == nil {
		_, c.err = c.out.Write(append(data, '\n'))
	}
	return c.err
}

// failed is the error of the first write that failed.
func (c *connection) failed() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// handle responds to raw, and to nothing for a notification and for an answer to a dialog.
// It starts a call of a tool, which responds when it is done.
func (c *connection) handle(ctx context.Context, raw json.RawMessage) error {
	var m message
	trimmed := bytes.TrimSpace(raw)
	valid := len(trimmed) > 0 && trimmed[0] == '{' && json.Unmarshal(raw, &m) == nil && m.JSONRPC == "2.0"
	if valid && m.Method == "" && (m.Result != nil || m.Error != nil) {
		c.answered(m)
		return nil
	}
	if !valid || m.Method == "" {
		return c.send(response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &Error{codeInvalidRequest, "Send one JSON-RPC 2.0 request object with a method."}})
	}
	if len(m.ID) == 0 || string(m.ID) == "null" {
		if m.Method == "notifications/cancelled" {
			c.cancel(m.Params)
		}
		return nil
	}
	resp := response{JSONRPC: "2.0", ID: m.ID}
	switch m.Method {
	case "initialize":
		resp.Result = c.initialize(m.Params)
	case "ping":
		resp.Result = struct{}{}
	case "tools/list":
		// An empty list, never null.
		resp.Result = map[string]any{"tools": append([]Tool{}, c.server.Tools...)}
	case "tools/call":
		if c.server.Call != nil {
			c.start(ctx, m)
			return nil
		}
		resp.Error = InvalidParams("Call no tool: the server has none.")
	default:
		resp.Error = &Error{codeNoMethod, "Call initialize, ping, tools/list or tools/call: the server has no method " + strconv.Quote(m.Method) + "."}
	}
	return c.send(resp)
}

// start runs the call m of a tool once the call before it is done, and responds to it. A
// call that the client cancelled gets no response, as MCP has it.
func (c *connection) start(ctx context.Context, m message) {
	ctx, cancel := context.WithCancelCause(ctx)
	id := string(m.ID)
	c.mu.Lock()
	c.calls[id] = func() { cancel(errCancelled) }
	c.mu.Unlock()
	before, done := c.last, make(chan struct{})
	c.last = done
	client := c.client
	client.connection = c
	go func() {
		defer close(done)
		defer cancel(nil)
		<-before
		resp := response{JSONRPC: "2.0", ID: m.ID}
		if context.Cause(ctx) != errCancelled {
			if result, err := c.server.Call(ctx, &client, m.Params); err != nil {
				resp.Error = err
			} else {
				resp.Result = result
			}
		}
		c.mu.Lock()
		delete(c.calls, id)
		c.mu.Unlock()
		if context.Cause(ctx) != errCancelled {
			_ = c.send(resp)
		}
	}()
}

// errCancelled is the cause of the end of a call that the client cancelled.
var errCancelled = errors.New("the client cancelled the call")

// cancel ends the call that params, those of notifications/cancelled, name.
func (c *connection) cancel(params json.RawMessage) {
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	_ = json.Unmarshal(params, &p)
	c.mu.Lock()
	defer c.mu.Unlock()
	if end := c.calls[string(p.RequestID)]; end != nil {
		end()
	}
}

// answered gives m to the dialog that it answers. An answer to no open dialog, such as one
// of a call that ended, is dropped.
func (c *connection) answered(m message) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if dialog := c.dialogs[string(m.ID)]; dialog != nil {
		delete(c.dialogs, string(m.ID))
		dialog <- m
	}
}

// Client is the client of a call, as its initialize said it.
type Client struct {
	// Name is the name of the client's program, such as claude-code.
	Name string
	// Dialogs is whether the program can show a dialog, see [Client.Form].
	Dialogs bool

	connection *connection
}

// ErrNoDialog is the error of a dialog that the client's program cannot show.
var ErrNoDialog = errors.New("the program shows no dialog")

// Ask shows the person message and a choice of answers in a dialog of the client's program,
// and returns the answer that the person sent, and "" when they declined or closed the
// dialog. See [Client.Form].
func (c *Client) Ask(ctx context.Context, message, title string, answers []string) (string, error) {
	field := Field{Key: "answer", Title: title, Required: true}
	for _, a := range answers {
		field.Choices = append(field.Choices, Choice{Value: a})
	}
	got, err := c.Form(ctx, message, []Field{field})
	return got["answer"], err
}

// Field is a field of a dialog: a choice, or a text when it has no Choices.
type Field struct {
	// Key names the field in the answer. A program can show the fields in the order of their
	// keys, so the keys are in the order of the fields.
	Key, Title string
	Choices    []Choice
	// MaxLength is the most characters of a text. Not every program checks it.
	MaxLength int
	Required  bool
}

// Choice is one choice of a [Field]: the person sees Title, or Value when no choice of the
// field has a Title, and the answer has Value.
type Choice struct{ Value, Title string }

// schema is the JSON Schema of the field.
func (f Field) schema() map[string]any {
	property := map[string]any{"type": "string", "title": f.Title}
	if f.MaxLength > 0 {
		property["maxLength"] = f.MaxLength
	}
	var values []string
	var titled []map[string]string
	for _, c := range f.Choices {
		values = append(values, c.Value)
		if c.Title != "" {
			titled = append(titled, map[string]string{"const": c.Value, "title": c.Title})
		}
	}
	switch {
	case titled != nil:
		property["oneOf"] = titled
	case values != nil:
		property["enum"] = values
	}
	return property
}

// Form shows the person message and fields in a dialog of the client's program, MCP's
// elicitation, and returns what the person sent by the keys of the fields: a field that they
// left out is not in it. It returns nil when they declined or closed the dialog, and for an
// answer that the dialog did not offer. Neither the agent nor the call's arguments have a part
// in it.
func (c *Client) Form(ctx context.Context, message string, fields []Field) (map[string]string, error) {
	if !c.Dialogs {
		return nil, ErrNoDialog
	}
	properties, required := map[string]any{}, []string(nil)
	for _, f := range fields {
		properties[f.Key] = f.schema()
		if f.Required {
			required = append(required, f.Key)
		}
	}
	schema := map[string]any{"type": "object", "properties": properties}
	if required != nil {
		schema["required"] = required
	}
	m, err := c.connection.request(ctx, "elicitation/create", map[string]any{"message": message, "requestedSchema": schema})
	if err != nil {
		return nil, err
	}
	if m.Error != nil {
		return nil, fmt.Errorf("%w: %s", ErrNoDialog, m.Error.Message)
	}
	var result struct {
		Action  string             `json:"action"`
		Content map[string]*string `json:"content"`
	}
	if err := json.Unmarshal(m.Result, &result); err != nil || result.Action != "accept" {
		return nil, nil
	}
	got := map[string]string{}
	for _, f := range fields {
		value := result.Content[f.Key]
		switch {
		case value == nil && f.Required:
			return nil, nil
		case value == nil:
			continue
		case len(f.Choices) > 0 && !slices.ContainsFunc(f.Choices, func(c Choice) bool { return c.Value == *value }):
			return nil, nil
		}
		got[f.Key] = *value
	}
	return got, nil
}

// request sends the client a request and waits for the answer.
func (c *connection) request(ctx context.Context, method string, params any) (message, error) {
	answer := make(chan message, 1)
	c.mu.Lock()
	c.asked++
	id := strconv.Itoa(c.asked)
	c.dialogs[id] = answer
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.dialogs, id)
	}()
	if err := c.send(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "method": method, "params": params}); err != nil {
		return message{}, err
	}
	select {
	case m := <-answer:
		return m, nil
	case <-ctx.Done():
		return message{}, context.Cause(ctx)
	}
}

// initialize is the result of initialize: the protocol version, the tools capability, the
// server's name and its instructions. It keeps what the client says of itself.
func (c *connection) initialize(params json.RawMessage) map[string]any {
	s := c.server
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    struct {
			// Elicitation is an object: empty, or with a member for each form of a dialog.
			Elicitation map[string]json.RawMessage `json:"elicitation"`
		} `json:"capabilities"`
		ClientInfo struct {
			Name string `json:"name"`
		} `json:"clientInfo"`
	}
	_ = json.Unmarshal(params, &p)
	dialogs := p.Capabilities.Elicitation
	c.client = Client{Name: p.ClientInfo.Name, Dialogs: dialogs != nil && (len(dialogs) == 0 || dialogs["form"] != nil)}
	version := protocolVersions[0]
	if slices.Contains(protocolVersions, p.ProtocolVersion) {
		version = p.ProtocolVersion
	}
	result := map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		"serverInfo":      map[string]any{"name": s.Name, "version": s.Version},
	}
	if s.Instructions != "" {
		result["instructions"] = s.Instructions
	}
	return result
}
