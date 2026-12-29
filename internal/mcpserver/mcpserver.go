// Package mcpserver serves tools over MCP on a pair of streams: JSON-RPC 2.0, one message
// per line. It responds to initialize, ping, tools/list and tools/call, and it keeps no
// state between messages.
package mcpserver

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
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

// message is one JSON-RPC message from the client: a request when it has an id, a
// notification when it has none.
type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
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
	// Refusal is the error of every request, so the client's start fails with it; "" for a
	// server that serves.
	Refusal string
	// Tools are the tools, in the order tools/list lists them.
	Tools []Tool
	// Call returns the result of tools/call for its parameters. A server with no tools
	// has none.
	Call func(params json.RawMessage) (any, *Error)
}

// Serve reads requests from in and writes responses to out until in ends. It returns nil at
// the end of in, and an error when a message is not JSON or a write to out fails.
func (s *Server) Serve(in io.Reader, out io.Writer) error {
	decoder := json.NewDecoder(in)
	w := bufio.NewWriter(out)
	for {
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			_ = send(w, response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &Error{codeParse, "Send each message as JSON: " + err.Error()}})
			return fmt.Errorf("Send %s JSON-RPC messages.\nA message is not JSON: %w", s.Command, err)
		}
		resp, ok := s.handle(raw)
		if !ok {
			continue
		}
		if err := send(w, resp); err != nil {
			return err
		}
	}
}

// send writes r as one line and flushes it.
func send(w *bufio.Writer, r response) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if _, err := w.Write(append(data, '\n')); err != nil {
		return err
	}
	return w.Flush()
}

// handle is the response to raw, and false for a notification, which gets none.
func (s *Server) handle(raw json.RawMessage) (response, bool) {
	var m message
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' || json.Unmarshal(raw, &m) != nil || m.JSONRPC != "2.0" || m.Method == "" {
		return response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &Error{codeInvalidRequest, "Send one JSON-RPC 2.0 request object with a method."}}, true
	}
	if len(m.ID) == 0 || string(m.ID) == "null" {
		return response{}, false
	}
	resp := response{JSONRPC: "2.0", ID: m.ID}
	if s.Refusal != "" {
		resp.Error = &Error{codeInvalidRequest, s.Refusal}
		return resp, true
	}
	switch m.Method {
	case "initialize":
		resp.Result = s.initialize(m.Params)
	case "ping":
		resp.Result = struct{}{}
	case "tools/list":
		// An empty list, never null.
		resp.Result = map[string]any{"tools": append([]Tool{}, s.Tools...)}
	case "tools/call":
		if s.Call == nil {
			resp.Error = InvalidParams("Call no tool: the server has none.")
			break
		}
		result, err := s.Call(m.Params)
		if err != nil {
			resp.Error = err
		} else {
			resp.Result = result
		}
	default:
		resp.Error = &Error{codeNoMethod, "Call initialize, ping, tools/list or tools/call: the server has no method " + strconv.Quote(m.Method) + "."}
	}
	return resp, true
}

// initialize is the result of initialize: the protocol version, the tools capability, the
// server's name and its instructions.
func (s *Server) initialize(params json.RawMessage) map[string]any {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &p)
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
