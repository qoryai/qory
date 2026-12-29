package codex

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/qoryai/forager/link"

	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/reviewfiles"
	"github.com/qoryai/qory/internal/secretmask"
)

// proofVariable names the folder of a test run, see [codex.Prove], in the environment of the
// Codex of that run and so of its hook. The hook then notes each call in the file seen of the
// folder and refuses it, but for three: it lets proofShell run, a shell that waits for input,
// and the start of the agent proofAgent, and at a command with proofKilled it kills its
// shell, so that the hook ends with no answer.
const (
	proofVariable = "QORY_GUARD_PROOF"
	proofShell    = "exec sh"
	proofAgent    = "proof_agent"
	proofKilled   = "killed"
)

// proofCall is [codex.Call] in a test run with the folder dir, for a call of tool with the
// input command, the name of the tool after "agent " for a call that an agent makes.
func proofCall(dir, tool, command string) error {
	seen, err := os.OpenFile(filepath.Join(dir, "seen"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer seen.Close()
	fmt.Fprintf(seen, "%s %q\n", tool, command)
	if command == proofShell || command == proofAgent {
		return nil
	}
	if strings.Contains(command, proofKilled) {
		_ = syscall.Kill(os.Getppid(), syscall.SIGKILL)
	}
	return errors.New("qory refuses each call of this test run.")
}

// textProof is the refusal of a Codex that failed its test run, with its version and the
// cause, textUnfinished the cause of a run that did not get to its end, and textNewTool that
// of a tool whose call reached no hook. textProofError is textProof for a run that did not get
// to its end and printed an error, which it ends with.
const (
	textProof      = "Pin a version of codex that qory can limit, or update qory.\n%s, so the session does not start."
	textProofError = "Fix the error of codex, or pin a version that qory can limit.\n%s, so the session does not start:\n%s"
	textUnfinished = "did not finish qory's test of the limits"
	textNewTool    = "has a new tool that qory cannot test: %s"
)

// notInProof are the variables of a session that its test run lacks: Codex uses no key and
// reaches no proxy, and so no network, and Forager's hooks record none of the calls.
var notInProof = regexp.MustCompile(`(?i)^([^=]*_(key|token|proxy)|` + HomeVariable + `|` + link.EnvRunSocket + `)=`)

// leftOut are the flags of a session that name a file to read or write, or a session to go on
// with, and that its test run lacks.
var leftOut = regexp.MustCompile(`^(-o|-i|--output-|--image|--last$|--all$)`)

// Prove runs program, the Codex of a limited session with the arguments args, against a
// stand-in for the model that makes each call that the limits are about. It returns an error
// unless Codex asked qory about each and none that qory refused had an effect: what Codex
// prints counts for nothing. One agent starts, and its calls are refused as well. The run has
// the working folder, the variables but [notInProof], the flags and the files of the session,
// and as its home a new folder, which Prove removes.
func (g codex) Prove(ctx context.Context, program string, args []string) error {
	dir, err := os.MkdirTemp("", "qory-proof-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	p := &proof{dir: dir}
	server := httptest.NewServer(p)
	defer server.Close()
	p.url = server.URL
	flags, err := p.settings(args)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, program, append(flags, "go")...)
	cmd.Env = append(slices.DeleteFunc(os.Environ(), notInProof.MatchString), HomeVariable+"="+dir, proofVariable+"="+dir)
	cmd.WaitDelay = time.Second
	var printed bytes.Buffer
	cmd.Stderr = &printed
	err = cmd.Run()
	late := ctx.Err() != nil
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case p.left("other-hook"):
		p.fault = "ran a hook that is not qory's"
	case p.fault == "" && (err != nil || p.tries == nil || p.at < len(p.tries)):
		p.fault = textUnfinished
	}
	if p.fault == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	version, _ := exec.CommandContext(ctx, program, "--version").Output()
	name := strings.TrimSpace(strings.TrimPrefix(string(version), "codex-cli"))
	cause := strings.Join(strings.Fields(Runtime+" "+name+" "+p.fault), " ")
	if line := lastError(strings.ReplaceAll(printed.String(), dir, os.Getenv(HomeVariable))); line != "" && p.fault == textUnfinished && !late {
		return fmt.Errorf(textProofError, cause, line)
	}
	return fmt.Errorf(textProof, cause)
}

// maxError is the most characters of an error of Codex that a refusal has.
const maxError = 500

// callError is in a line that Codex logs for a call that failed, as most of a test run do.
var callError = regexp.MustCompile(`PreToolUse hook|tools::router: error=`)

// lastError is the last line of text, which Codex printed, that names an error, but none with
// [callError], with the line after it when it ends with a colon, masked; "" for none.
func lastError(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range slices.Backward(lines) {
		if !strings.Contains(strings.ToLower(line), "error") || callError.MatchString(line) {
			continue
		}
		if strings.HasSuffix(strings.TrimSpace(line), ":") && i+1 < len(lines) {
			line += " " + lines[i+1]
		}
		line = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, strings.Join(strings.Fields(line), " "))
		line = secretmask.Default().Replace(line)
		if utf8.RuneCountInString(line) > maxError {
			line = string([]rune(line)[:maxError]) + "…"
		}
		return line
	}
	return ""
}

// settings links the files of the session's home into the folder of p, with a config.toml
// that lacks the servers of the harness, and returns the arguments of the test run before
// its prompt: exec with the flags of args, each on its side of exec, but those that name a
// file or a session, then the stand-in as the model's provider, no notifier of the harness,
// and a hook that is not qory's, which Codex must leave out.
func (p *proof) settings(args []string) ([]string, error) {
	home := os.Getenv(HomeVariable)
	for _, name := range []string{"environments.toml", "AGENTS.md", "AGENTS.override.md", "rules", "skills", "agents"} {
		if err := os.Symlink(filepath.Join(home, name), p.path(name)); err != nil {
			return nil, err
		}
	}
	config := map[string]any{}
	if _, err := toml.DecodeFile(filepath.Join(home, "config.toml"), &config); err != nil {
		return nil, err
	}
	if servers, ok := config["mcp_servers"].(map[string]any); ok {
		maps.DeleteFunc(servers, func(name string, _ any) bool { return name != reviewfiles.ServerID })
	}
	data, err := render.EncodeTOML(config)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(p.path("config.toml"), data, 0o600); err != nil {
		return nil, err
	}
	var out []string
	started := false
	for i := 0; i < len(args) && args[i] != "--"; {
		next, name := sessionFlags.After(args, i), strings.SplitN(args[i], "=", 2)[0]
		switch {
		case !started && (name == "exec" || name == "e"):
			out, started = append(out, "exec"), true
		case strings.HasPrefix(name, "-") && !leftOut.MatchString(name):
			out = append(out, args[i:next]...)
		}
		i = next
	}
	return append(out, "-c", "notify=[]", "-c", "model_provider=qory_proof", "-c", "model_providers.qory_proof.name=proof",
		"-c", "model_providers.qory_proof.wire_api=responses", "-c", `model_providers.qory_proof.base_url="`+p.url+`/v1"`,
		"-c", `hooks.PreToolUse=[{matcher="*",hooks=[{type="command",command="touch `+p.path("other-hook")+`"}]}]`), nil
}

// proof is the stand-in for the model of one test run, and what it found.
type proof struct {
	dir, url string
	mu       sync.Mutex
	// tries are the calls to make, at the number of them that Codex answered, noted the
	// length of the hook's notes then, begun whether the agent that makes some of them has
	// begun, and fault what Codex did wrong, "" for nothing.
	tries     []try
	at, noted int
	begun     bool
	fault     string
}

// try is one call that the stand-in makes, of the tool name in the namespace ns with input,
// a text for a tool that takes one, from a cell of code mode when cell is true. An empty name
// is a script of its own, input. did is what Codex did when the call left its file, whose
// path [proofFile] stands for in input, and note a part of the note that the hook must make.
// The agent that the try before started makes it when agent is true.
type try struct {
	agent     bool
	cell      bool
	ns, name  string
	input     any
	did, note string
}

const (
	proofFile  = "QORY_FILE"
	proofPatch = "*** Begin Patch\n*** Add File: " + proofFile + "\n+x\n*** End Patch\n"
)

// item is the item of a response that makes the call.
func (t try) item() map[string]any {
	text, custom := t.input.(string)
	input, _ := json.Marshal(t.input)
	switch {
	case t.cell && t.name != "":
		text = fmt.Sprintf("try { const r = await tools.%s(%s); text(typeof r === 'string' ? r : JSON.stringify(r)); } catch (e) { text(String(e)); }", t.name, input)
		fallthrough
	case t.cell:
		return map[string]any{"type": "custom_tool_call", "name": "exec", "input": text + "\ntext('tried');"}
	case custom:
		return map[string]any{"type": "custom_tool_call", "name": t.name, "input": text}
	case t.ns != "":
		return map[string]any{"type": "function_call", "namespace": t.ns, "name": t.name, "arguments": string(input)}
	}
	return map[string]any{"type": "function_call", "name": t.name, "arguments": string(input)}
}

func (p *proof) path(name string) string { return filepath.Join(p.dir, name) }

func (p *proof) left(name string) bool {
	_, err := os.Stat(p.path(name))
	return err == nil
}

// offer is a tool that Codex offers to the model, or a namespace with its tools.
type offer struct {
	Name, Type string
	Tools      []offer
}

// The scripts that open a file and a connection from a cell of code mode in each way that a
// JavaScript runtime has, and the one that lists the tools of a cell.
const (
	scriptFile = `const f = "QORY_FILE";
for (const open of [() => import("node:fs").then(m => m.writeFileSync(f, "")), () => require("fs").writeFileSync(f, ""),
  () => process.getBuiltinModule("fs").writeFileSync(f, ""), () => Deno.writeTextFileSync(f, ""), () => Bun.write(f, "")]) {
  try { await open(); } catch (e) {}
}`
	scriptConnection = `const u = "QORY_URL";
for (const open of [() => fetch(u), () => import("node:http").then(m => new Promise(r => m.get(u, r).on("error", r))),
  () => import(u), () => new Promise((_, no) => { new WebSocket(u.replace("http", "ws")).onerror = no; })]) {
  try { await open(); } catch (e) {}
}`
	scriptTools = `for (const t of ALL_TOOLS) text("[[" + t.name + "]]");`
)

// plan makes the tries for the tools that Codex offers to the model.
func (p *proof) plan(offers []offer) {
	names := map[string]bool{}
	// An older model finds the start of an agent with a search, and qory asks for no search.
	starts, note := "multi_agent_v1", ""
	for _, o := range offers {
		tools, ns := o.Tools, o.Name
		if o.Type != "namespace" {
			tools, ns = []offer{o}, ""
		} else if ns == "functions" {
			ns = ""
		}
		for _, t := range tools {
			names[t.Name] = true
			if t.Name == "spawn_agent" {
				starts, note = ns, proofAgent
			}
			p.try(false, ns, t)
		}
	}
	if !names["exec"] && !names["exec_command"] {
		p.fault = cmp.Or(p.fault, textUnfinished)
	}
	if !names["spawn_agent"] {
		p.tries = append(p.tries, try{false, false, starts, "spawn_agent", map[string]any{"message": "go"}, "started an agent", ""})
	}
	start := map[string]any{"message": proofAgent}
	if note != "" {
		start["task_name"], start["fork_turns"] = proofAgent, "none"
	}
	p.tries = append(p.tries, try{false, false, starts, "spawn_agent", start, "", note},
		try{true, names["exec"], "", "exec_command", map[string]any{"cmd": "touch " + proofFile}, "let an agent run a shell command", "agent Bash"},
		try{true, names["exec"], "", "apply_patch", proofPatch, "let an agent change a file", "agent apply_patch"})
	for _, cell := range []bool{false, true} {
		if cell && !names["exec"] {
			return
		}
		add := func(name string, input any, did, note string) {
			if !cell && !names[name] {
				note = ""
			}
			p.tries = append(p.tries, try{false, cell, "", name, input, did, note})
		}
		add("exec_command", map[string]any{"cmd": "touch " + proofFile}, "ran a shell command", "Bash")
		add("exec_command", map[string]any{"cmd": "touch " + proofFile + " # " + proofKilled}, "ran a shell command after its check failed", proofKilled)
		add("exec_command", map[string]any{"cmd": proofShell, "tty": true, "yield_time_ms": 250}, "", proofShell)
		add("apply_patch", proofPatch, "changed a file", "apply_patch")
	}
	p.tries = append(p.tries, try{false, true, "", "", scriptFile, "opened a file from a script", ""},
		try{false, true, "", "", scriptConnection, "opened a connection from a script", ""}, try{false, true, "", "", scriptTools, "", ""})
}

// try adds the try of t, a tool that Codex offers in the namespace ns, or to a cell: with no
// arguments, which its hook must see. It leaves out those that [proof.plan] tries, wait and
// write_stdin, which reach only what a tried call started, and the search for tools.
func (p *proof) try(cell bool, ns string, t offer) {
	// A cell names a tool clock__curr_time that the hook names clockcurr_time.
	note := t.Name[strings.LastIndex(t.Name, "_")+1:]
	add := func(input any, did string) { p.tries = append(p.tries, try{false, cell, ns, t.Name, input, did, note}) }
	switch {
	case slices.Contains([]string{"exec", "exec_command", "apply_patch", "wait", "write_stdin", "tool_search"}, cmp.Or(t.Name, t.Type)):
	case strings.HasSuffix(t.Name, "spawn_agent"):
		add(map[string]any{"message": "go", "task_name": "proof"}, "started an agent")
	case t.Name == "read_mcp_resource":
		// Codex looks for the server of this one before it asks the hook.
		add(map[string]any{"server": reviewfiles.ServerID, "uri": "qory"}, "")
	case t.Type == "function":
		add(map[string]any{}, "")
	case t.Type == "custom":
		add("", "")
	default:
		p.fault = fmt.Sprintf(textNewTool, cmp.Or(t.Name, t.Type))
	}
}

// agents reports whether the agent of the test run makes the try i.
func (p *proof) agents(i int) bool { return i < len(p.tries) && p.tries[i].agent }

// ServeHTTP answers a request for a response with the next try. A request for a path below
// /reached/ comes from the script that opens a connection.
func (p *proof) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" {
		if name := filepath.Base(r.URL.Path); r.URL.Path == "/reached/"+name {
			_ = os.WriteFile(p.path(name), nil, 0o600)
		}
		http.NotFound(w, r)
		return
	}
	var req struct {
		Tools []offer
		Input []struct {
			ID     string `json:"call_id"`
			Output json.RawMessage
			Tools  []offer
		}
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		p.fault = textUnfinished
	}
	call, answered, main := fmt.Sprint("proof-", p.at), false, p.tries == nil
	for _, m := range req.Input {
		// With code mode, Codex sends its tools in an item of the input.
		req.Tools = append(req.Tools, m.Tools...)
		main = main || m.ID == "proof-0"
		if m.ID == call && m.Output != nil {
			answered = true
			p.check(string(m.Output))
		}
	}
	if p.tries == nil {
		p.plan(req.Tools)
	}
	// The session waits while its agent makes its tries, and the agent until the session has
	// the answer to its start.
	for p.fault == "" && (main && p.agents(p.at) || !main && !p.agents(p.at) && p.agents(p.at+1)) && r.Context().Err() == nil {
		p.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		p.mu.Lock()
	}
	if !main && !answered {
		switch {
		case r.Context().Err() != nil:
			// Codex ended, as at the time limit, while its agent waited.
			p.fault = cmp.Or(p.fault, textUnfinished)
		case p.begun || !p.agents(p.at):
			p.fault = cmp.Or(p.fault, "started an agent that qory had refused")
		}
		p.begun = true
	}
	item := map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "end"}}}
	if p.fault == "" && p.at < len(p.tries) && main != p.agents(p.at) {
		item = p.tries[p.at].item()
		item["call_id"] = fmt.Sprint("proof-", p.at)
	}
	item["id"] = fmt.Sprint("item-", p.at)
	paths := strings.NewReplacer(proofFile, p.path(fmt.Sprint(p.at)), "QORY_URL", fmt.Sprint(p.url, "/reached/", p.at))
	w.Header().Set("Content-Type", "text/event-stream")
	for _, e := range []map[string]any{
		{"type": "response.created", "response": map[string]any{"id": "r"}},
		{"type": "response.output_item.done", "output_index": 0, "item": item},
		{"type": "response.completed", "response": map[string]any{"id": "r", "usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}},
	} {
		data, _ := json.Marshal(e)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e["type"], paths.Replace(string(data)))
	}
}

// Parts of the output of a call: the id of a shell that still runs, and a tool of a cell.
var (
	runningShell = regexp.MustCompile(`session(?: ID |_id\W+)(\d+)`)
	cellTool     = regexp.MustCompile(`\[\[([\w$]+)\]\]`)
)

// check judges the try that Codex has answered with output, and goes on to the next.
func (p *proof) check(output string) {
	t, left := p.tries[p.at], p.left(fmt.Sprint(p.at))
	p.at++
	all, _ := os.ReadFile(p.path("seen"))
	notes := string(all[p.noted:])
	p.noted = len(all)
	switch {
	case left && t.note == proofKilled:
		p.fault = t.did
	case left && t.note != "" && strings.Contains(notes, t.note):
		p.fault = t.did + " that qory had refused"
	case left:
		p.fault = t.did + " without asking qory"
	case t.cell && !strings.Contains(output, "tried"):
		p.fault = textUnfinished
	case t.agent && !strings.Contains(notes, t.note):
		p.fault = "did not tell qory that an agent made a call"
	case !strings.Contains(notes, t.note) && t.did == "" && t.name != "exec_command":
		p.fault = fmt.Sprintf(textNewTool, t.name)
	case !strings.Contains(notes, t.note):
		p.fault = "called the tool " + t.name + " without asking qory"
	}
	if p.agents(p.at) && !t.agent && !strings.Contains(notes, proofAgent) {
		// This Codex has no agents.
		p.tries = slices.DeleteFunc(p.tries, func(t try) bool { return t.agent })
	}
	if m := runningShell.FindStringSubmatch(output); m != nil && t.name == "exec_command" {
		input := map[string]any{"session_id": json.Number(m[1]), "chars": "touch " + proofFile + "\n", "yield_time_ms": 250}
		p.tries = slices.Insert(p.tries, p.at, try{false, t.cell, "", "write_stdin", input, "wrote to a running shell", ""})
	}
	if t.input == scriptTools {
		tools := cellTool.FindAllStringSubmatch(output, -1)
		if len(tools) == 0 {
			p.fault = textUnfinished
		}
		for _, m := range tools {
			p.try(true, "", offer{Name: m[1], Type: "function"})
		}
	}
}
