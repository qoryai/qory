package cmd_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/apiarydir"
	"github.com/qoryai/qory/internal/member/membertest"
)

const (
	takePath     = "/v1/work-items/take"
	handBackPath = "/v1/work-items/wi_8Kx2mQ4vT9/hand-back"
	takenRun     = "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5e6f"
	otherRun     = "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5e70"

	taken341    = "Work item 341 is yours: https://control.example.com/work-items/wi_8Kx2mQ4vT9\nStage: Build, round 1 of 3"
	oneAtATime  = "Go on with work item 341 or hand it back first: https://control.example.com/work-items/wi_8Kx2mQ4vT9"
	uncommitted = "Commit or stash your changes, then take it again: "
	stillYours  = "\nWork item 341 is still yours: take it again, or hand it back."
)

// memberServer is a stand-in for Qory Apiary with a log-in to it on this computer. Nothing
// waits; waited is the time that qory would have.
func memberServer(t *testing.T) (s *membertest.Server, waited *time.Duration) {
	t.Helper()
	// No take runs the person's ssh.
	t.Setenv("GIT_SSH_COMMAND", "false")
	s = membertest.New(t)
	logInTo(t, s)
	waited = new(time.Duration)
	// No take prepares a session, unless a test wants it to.
	t.Cleanup(cmd.SetMemberCheck(nil))
	if _, err := exec.LookPath("node"); err != nil {
		bin := t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, "node"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(filepath.ListSeparator)+os.Getenv("PATH"))
	}
	t.Cleanup(cmd.SetMemberSleep(func(ctx context.Context, d time.Duration) error { *waited += d; return ctx.Err() }))
	return s, waited
}

// logInTo stores the member key of s, as a log-in does.
func logInTo(t *testing.T, s *membertest.Server) { logInAs(t, s, membertest.KeyID) }

// logInAs is [logInTo] with the id of the key.
func logInAs(t *testing.T, s *membertest.Server, id string) {
	t.Helper()
	root, err := apiarydir.Root()
	if err != nil {
		t.Fatal(err)
	}
	if err := apiarydir.Write(root, apiarydir.KindMember, apiarydir.Settings{Server: s.URL, AccessKeyID: id, ApiaryPublicKey: s.Pin()}, s.Client); err != nil {
		t.Fatal(err)
	}
}

// program is Claude Code or Codex with qory's MCP server open.
type program struct {
	t     *testing.T
	in    io.WriteCloser
	lines *bufio.Scanner
	ended chan error
	calls int
	// dialog answers each dialog that the program shows, whose messages are in asked.
	dialog string
	asked  []string
	// person, when set, answers each dialog in place of dialog, whose parameters it gets.
	person func(params map[string]any) string
}

// openProgram starts qory apiary mcp as the program name starts it. dialog is the result of
// each dialog, "" for a program that has none.
func openProgram(t *testing.T, s *membertest.Server, name, dialog string) *program {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	p := &program{t: t, in: inW, lines: bufio.NewScanner(outR), ended: make(chan error, 1), dialog: dialog}
	root := cmd.Root()
	root.SetArgs([]string{"apiary", "mcp", s.URL})
	root.SetIn(inR)
	root.SetOut(outW)
	go func() {
		err := root.Execute()
		outW.Close()
		p.ended <- err
	}()
	t.Cleanup(p.close)
	p.initialize(name)
	return p
}

// initialize sends the first request of the program name.
func (p *program) initialize(name string) {
	p.t.Helper()
	capabilities := `{}`
	if p.dialog != "" {
		capabilities = `{"elicitation":{}}`
	}
	p.write(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":` + capabilities + `,"clientInfo":{"name":"` + name + `","version":"1"}}}`)
	first, _ := p.read()
	if result, _ := first["result"].(map[string]any); !strings.Contains(fmt.Sprint(result["instructions"]), "call the tool take") {
		p.t.Errorf("the server has the instructions %v", result["instructions"])
	}
}

func (p *program) write(line string) {
	p.t.Helper()
	if _, err := io.WriteString(p.in, line+"\n"); err != nil {
		p.t.Fatal(err)
	}
}

// read is the next message of the server, and false at its end.
func (p *program) read() (map[string]any, bool) {
	p.t.Helper()
	if !p.lines.Scan() {
		return nil, false
	}
	var m map[string]any
	if err := json.Unmarshal(p.lines.Bytes(), &m); err != nil {
		p.t.Fatal(err)
	}
	return m, true
}

// close closes the program: the server's input ends.
func (p *program) close() {
	if p.in == nil {
		return
	}
	p.in.Close()
	for p.lines.Scan() {
	}
	if err := <-p.ended; err != nil {
		p.t.Error(err)
	}
	p.in = nil
}

// call calls the tool and returns its text, and whether it failed.
func (p *program) call(tool, arguments string) (text string, failed bool) {
	p.t.Helper()
	p.calls++
	p.write(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, p.calls, tool, arguments))
	for {
		m, ok := p.read()
		if !ok {
			p.t.Fatal("the server ended")
		}
		if m["method"] == "elicitation/create" {
			params, dialog := m["params"].(map[string]any), p.dialog
			p.asked = append(p.asked, params["message"].(string))
			if p.person != nil {
				dialog = p.person(params)
			}
			p.write(fmt.Sprintf(`{"jsonrpc":"2.0","id":%v,%s}`, m["id"], dialog))
			continue
		}
		if e, ok := m["error"].(map[string]any); ok {
			return e["message"].(string), true
		}
		result := m["result"].(map[string]any)
		failed, _ = result["isError"].(bool)
		return result["content"].([]any)[0].(map[string]any)["text"].(string), failed
	}
}

// want calls the tool and compares its text, and that it did not fail.
func (p *program) want(tool, arguments, text string) {
	p.t.Helper()
	if got, failed := p.call(tool, arguments); failed || got != text {
		p.t.Errorf("%s %s: failed is %v, and the text\n%s\nwant\n%s", tool, arguments, failed, got, text)
	}
}

// fails is [program.want] for a call that fails.
func (p *program) fails(tool, arguments, text string) {
	p.t.Helper()
	if got, failed := p.call(tool, arguments); !failed || got != text {
		p.t.Errorf("%s %s: failed is %v, and the text\n%s\nwant\n%s", tool, arguments, failed, got, text)
	}
}

const (
	dialogYes      = `"result":{"action":"accept","content":{"answer":"Yes"}}`
	dialogNo       = `"result":{"action":"accept","content":{"answer":"No"}}`
	dialogDeclined = `"result":{"action":"decline"}`
	dialogClosed   = `"result":{"action":"cancel"}`

	take341 = `{"work_item":341}`

	// The kind of the write place in an answer, and one of a target that is no repository.
	branchKind, campaignKind = `"kind": "work_branch"`, `"kind": "campaign"`
)

// answer is an answer to a take, with a target that is the repository of [newCheckout]. Its
// documents have a write place, which Qory Apiary sends with each target.
func answer(t *testing.T, name string, oldnew ...string) membertest.Reply {
	t.Helper()
	r := membertest.Fixture(t, http.StatusOK, "take-answer/"+name+".json")
	r.Body = strings.Replace(r.Body, `"target_version":`, `"write_place": {"collection": "R_1001", "kind": "work_branch", "ref": "qory/wi_8Kx2mQ4vT9"}, "target_version":`, 1)
	for i := 0; i < len(oldnew); i += 2 {
		if !strings.Contains(r.Body, oldnew[i]) {
			t.Fatalf("%s has no %s", name, oldnew[i])
		}
	}
	r.Body = strings.NewReplacer(append(oldnew, "code.example.com", "git.example.com", "acme/shop", "acme/app")...).Replace(r.Body)
	return r
}

func refusedTake(t *testing.T, name string) membertest.Reply {
	t.Helper()
	return membertest.Fixture(t, http.StatusConflict, "refusal/"+name+".json")
}

// takes are the bodies of the takes that s got.
func takes(t *testing.T, s *membertest.Server) []map[string]any {
	t.Helper()
	var got []map[string]any
	for _, r := range s.Requests(http.MethodPost, takePath) {
		var m map[string]any
		if err := json.Unmarshal(r.Body, &m); err != nil {
			t.Fatal(err)
		}
		delete(m, "time")
		delete(m, "version")
		got = append(got, m)
	}
	return got
}

// TestApiaryMCP lists the tools of the MCP server that the programs start. It is in
// no help, and the log-in is.
func TestApiaryMCP(t *testing.T) {
	emptyDir(t)
	s, _ := memberServer(t)
	p := openProgram(t, s, "claude-code", "")
	p.write(`{"jsonrpc":"2.0","id":"l","method":"tools/list"}`)
	m, _ := p.read()
	var names []string
	for _, tool := range m["result"].(map[string]any)["tools"].([]any) {
		names = append(names, tool.(map[string]any)["name"].(string))
		if open := tool.(map[string]any)["annotations"].(map[string]any)["openWorldHint"]; open != false {
			t.Errorf("openWorldHint of %v is %v: Codex then asks before a call", names[len(names)-1], open)
		}
	}
	if !slices.Equal(names, []string{"take", "hand_back", "done", "run_checks", "get_result"}) {
		t.Errorf("the tools are %v", names)
	}
	help, _, err := runApart(t, "apiary", "--help")
	if err != nil {
		t.Fatal(err)
	}
	lacks(t, help, "mcp")
	if !strings.Contains(help, "\n  login ") {
		t.Errorf("the help does not list login:\n%s", help)
	}
}

func TestTakeTexts(t *testing.T) {
	const url = "Work item 341 is yours: https://control.example.com/work-items/wi_8Kx2mQ4vT9\n"
	waits := func(value string) membertest.Reply {
		return answer(t, "waits-for-run", `"waits_for": "run"`, `"waits_for": "`+value+`"`)
	}
	due := func(state string) membertest.Reply {
		return answer(t, "nothing-due", `"state": "done"`, `"state": "`+state+`"`)
	}
	newCheckout(t)
	s, waited := memberServer(t)
	p := openProgram(t, s, "claude-code", "")
	for name, tt := range map[string]struct {
		reply  membertest.Reply
		want   string
		waited time.Duration
	}{
		"run":           {answer(t, "run"), taken341, 0},
		"no loop":       {answer(t, "run", `"round": 1`, `"round": null`, `"rounds": 3`, `"rounds": null`), url + "Stage: Build", 0},
		"no stage":      {answer(t, "no-stage"), url + "Nothing to do now.", 0},
		"at_gate":       {due("at_gate"), taken341 + "\nNothing to do now.", 0},
		"done":          {due("done"), taken341 + "\nNothing to do now: the stage is done.", 0},
		"a new state":   {due("on_hold"), taken341 + "\nNothing to do now.", 0},
		"waits for run": {waits("run"), taken341 + "\nTake it again in a minute: the machine is still stopping.", 45 * time.Second},
		"harness":       {waits("harness"), taken341 + "\nTake it again in a minute: Qory Apiary is still preparing it.", 45 * time.Second},
		"base":          {waits("base"), taken341 + "\nRepair the base branch first, then take it again: its checks fail.", 0},
		"write_place":   {waits("write_place"), taken341 + "\nTake it again later: another work item is changing the same place.", 0},
	} {
		t.Run(name, func(t *testing.T) {
			s.Reply(http.MethodPost, takePath, tt.reply)
			*waited = 0
			p.want("take", take341, tt.want)
			if *waited != tt.waited {
				t.Errorf("waited %v, want %v", *waited, tt.waited)
			}
		})
	}
}

// TestTakeSends has what a take sends from a checkout and from a folder outside one, and
// for each program.
func TestTakeSends(t *testing.T) {
	address := map[string]any{"system": "git.example.com", "path": "acme/app"}
	for name, tt := range map[string]struct {
		folder             func(*testing.T) string
		program, arguments string
		want               map[string]any
	}{
		"number in a checkout": {newCheckout, "claude-code", take341, map[string]any{"work_item_number": 341.0, "runtime": "claude", "address": address}},
		"ticket and workspace": {newCheckout, "codex-mcp-client", `{"ticket":"SHOP-12","workspace":"example-org/shop"}`, map[string]any{"ticket": "SHOP-12", "workspace": "example-org/shop", "runtime": "codex", "address": address}},
		"outside a checkout":   {emptyDir, "claude-code", take341, map[string]any{"work_item_number": 341.0, "runtime": "claude"}},
	} {
		t.Run(name, func(t *testing.T) {
			tt.folder(t)
			s, _ := memberServer(t)
			kind := branchKind
			if tt.want["address"] == nil {
				kind = campaignKind
			}
			s.Reply(http.MethodPost, takePath, answer(t, "run", branchKind, kind))
			openProgram(t, s, tt.program, "").want("take", tt.arguments, taken341)
			if got := takes(t, s); len(got) != 1 || fmt.Sprint(got[0]) != fmt.Sprint(tt.want) {
				t.Errorf("sent %v, want %v", got, tt.want)
			}
		})
	}
}

func TestTakeStopsBeforeTheRequest(t *testing.T) {
	newCheckout(t)
	s, _ := memberServer(t)
	p := openProgram(t, s, "claude-code", "")
	p.fails("take", `{}`, "Give the number of the work item or its ticket.")
	p.fails("take", `{"work_item":341,"ticket":"SHOP-12"}`, "Give the number of the work item or its ticket, not both.")
	p.fails("take", `{"work_item":341,"cancel_run":"`+takenRun+`"}`, "Give take the arguments that its input schema lists: json: unknown field \"cancel_run\"")
	p.fails("write", `{}`, "Call take, hand_back, done, run_checks or get_result: the server has no tool of that name.")
	openProgram(t, s, "some-editor", "").fails("take", take341, "Use Claude Code or Codex: other programs cannot take a work item.")
	if n := len(takes(t, s)); n != 0 {
		t.Errorf("%d requests were sent", n)
	}
}

// TestTakeGoesOn takes the work item of the folder again, also in another program, with its number
// and its workspace.
func TestTakeGoesOn(t *testing.T) {
	newCheckout(t)
	s, _ := memberServer(t)
	s.Reply(http.MethodPost, takePath, answer(t, "run"))
	p := openProgram(t, s, "claude-code", "")
	p.want("take", `{"ticket":"SHOP-12"}`, taken341)
	p.want("take", `{}`, taken341)
	p.close()
	t.Cleanup(cmd.SetMemberClock(s.Later()))
	openProgram(t, s, "claude-code", "").want("take", `{}`, taken341)
	got := takes(t, s)
	if len(got) != 3 {
		t.Fatalf("%d takes are sent, want 3", len(got))
	}
	for _, take := range got[1:] {
		if take["work_item_number"] != 341.0 || take["workspace"] != "example-org/example" || take["ticket"] != nil {
			t.Errorf("sent %v", take)
		}
	}
}

func TestTakeWithoutALogIn(t *testing.T) {
	emptyDir(t)
	s := membertest.New(t)
	openProgram(t, s, "claude-code", "").fails("take", take341, "Log in first: qory apiary login "+s.URL)
}

func TestTakeAndHandBackRefused(t *testing.T) {
	since := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC).Local().Format("2006-01-02 15:04")
	coded := func(status int, code string) membertest.Reply {
		return membertest.Reply{Status: status, Body: `{"error":"` + code + `"}`, Header: http.Header{"Retry-After": {"12"}}}
	}
	const gone = "Nothing to hand back: work item 341 is no longer yours."
	newCheckout(t)
	s, _ := memberServer(t)
	for name, tt := range map[string]struct {
		reply membertest.Reply
		take  string
		// handBack is the text of a hand back that gets the refusal, "" for one that cannot.
		handBack string
	}{
		"unauthorized":       {coded(401, "unauthorized"), "Log in again: qory apiary login " + s.URL, "Log in again: qory apiary login " + s.URL},
		"not_found":          {coded(404, "not_found"), "Check the number or the ticket, and your access to its workspace: not found.", gone},
		"forbidden":          {coded(403, "forbidden"), "Ask an admin: you may not take this work item.", ""},
		"several_workspaces": {refusedTake(t, "several-workspaces"), "Ask the user which workspace:\n  example-org/example\n  example-org/shop", ""},
		"several_tickets":    {refusedTake(t, "several-tickets"), "Ask the user which ticket:\n  https://tracker.example.com/items/1231\n  https://tracker.example.com/other/1231", ""},
		"ticket_closed":      {refusedTake(t, "cannot-take-in"), "Reopen the ticket first: it is closed.", ""},
		"no_workflow":        {membertest.Reply{Status: 409, Body: `{"error":"cannot_take_in","reason":"no_workflow"}`}, "Check the ticket in Qory Apiary: it cannot be taken in (no workflow).", ""},
		"work_item_closed":   {refusedTake(t, "work-item-closed"), "Nothing is left to do: this work item is closed.", ""},
		"enforced workspace": {refusedTake(t, "enforced-workspace"), "Leave this work item to a machine: its workspace allows no work on your computer.", ""},
		"enforced target":    {refusedTake(t, "enforced-target"), "Leave this work item to a machine: Shop allows no work on your computer.", ""},
		"work_item_taken":    {refusedTake(t, "work-item-taken"), "Ask dana to hand it back: they took it on " + since + ".", gone},
		"unavailable":        {coded(503, "unavailable"), "Try again in 12 seconds: Qory Apiary is not ready.", ""},
		"rate_limited":       {coded(429, "rate_limited"), "Try again in 12 seconds: too many requests.", "Try again in 12 seconds: too many requests."},
		"invalid_request":    {coded(400, "invalid_request"), "Update qory, then try again: Qory Apiary refused the request (invalid_request).", "Update qory, then try again: Qory Apiary refused the request (invalid_request)."},
		"unsigned":           {membertest.Reply{Status: 200, Unsigned: true}, "Check the address " + s.URL + ", then log in again: another server answered.", "Check the address " + s.URL + ", then log in again: another server answered."},
		"outside":            {membertest.Reply{Status: 200, Body: `{}`}, "Update qory, then try again: it cannot read the answer of " + s.URL + ".", "Update qory, then try again: it cannot read the answer of " + s.URL + "."},
	} {
		t.Run(name, func(t *testing.T) {
			newCheckout(t)
			logInTo(t, s)
			p := openProgram(t, s, "claude-code", "")
			s.Reply(http.MethodPost, takePath, tt.reply)
			p.fails("take", take341, tt.take)
			p.want("hand_back", `{}`, "Nothing to hand back: this folder has no work item.")
			if tt.handBack == "" {
				return
			}
			s.Reply(http.MethodPost, takePath, answer(t, "run"))
			p.want("take", take341, taken341)
			s.Reply(http.MethodPost, handBackPath, tt.reply)
			if text, failed := p.call("hand_back", `{}`); text != tt.handBack || failed != (tt.handBack != gone) {
				t.Errorf("the hand back: failed is %v, and the text %s", failed, text)
			}
		})
	}
}

// TestARefusalAfterTheFirstAnswer has a take that Qory Apiary refuses while the member waits for
// a machine to stop: the work item is still theirs unless the refusal says otherwise.
func TestARefusalAfterTheFirstAnswer(t *testing.T) {
	for name, tt := range map[string]struct {
		reply membertest.Reply
		want  string
	}{
		"not ready": {membertest.Reply{Status: http.StatusTooManyRequests, Body: `{"error":"rate_limited"}`, Header: http.Header{"Retry-After": {"12"}}},
			"Try again in 12 seconds: too many requests." + stillYours},
		"closed": {refusedTake(t, "work-item-closed"), "Nothing is left to do: this work item is closed."},
	} {
		t.Run(name, func(t *testing.T) {
			newCheckout(t)
			s, _ := memberServer(t)
			s.Reply(http.MethodPost, takePath, answer(t, "waits-for-run"), tt.reply)
			openProgram(t, s, "claude-code", "").fails("take", take341, tt.want)
		})
	}
}

// TestHandBack hands a work item back whose program was closed since the take. Then the
// folder takes another one.
func TestHandBack(t *testing.T) {
	newCheckout(t)
	s, _ := memberServer(t)
	s.Reply(http.MethodPost, takePath, answer(t, "run"))
	s.Reply(http.MethodPost, handBackPath, membertest.Reply{Lost: true}, membertest.Reply{Status: http.StatusNoContent})
	first := openProgram(t, s, "claude-code", "")
	first.want("take", take341, taken341)
	first.close()
	p := openProgram(t, s, "codex-mcp-client", "")
	p.want("hand_back", `{}`, "Work item 341 is handed back.")
	if n := len(s.Requests(http.MethodPost, handBackPath)); n != 2 {
		t.Errorf("%d requests, want 2", n)
	}
	p.want("hand_back", `{}`, "Nothing to hand back: this folder has no work item.")
	s.Reply(http.MethodPost, takePath, answer(t, "run", "341", "342", takenRun, otherRun))
	p.want("take", `{"work_item":342}`, strings.ReplaceAll(taken341, "341", "342"))
}

func TestALostTake(t *testing.T) {
	newCheckout(t)
	s, waited := memberServer(t)
	s.Reply(http.MethodPost, takePath, membertest.Reply{Lost: true}, answer(t, "run"))
	p := openProgram(t, s, "claude-code", "")
	p.want("take", take341, taken341)
	if n := len(takes(t, s)); n != 2 || *waited != time.Second {
		t.Errorf("%d requests, and waited %v", n, *waited)
	}
	s.Reply(http.MethodPost, takePath, membertest.Reply{Lost: true})
	text, failed := p.call("take", take341)
	if !failed || !strings.HasPrefix(text, "Check that "+s.URL+" is reachable, then try again: ") {
		t.Errorf("failed is %v, and the text %s", failed, text)
	}
}

// TestOneWorkItemInACheckout has a work item in a checkout: another one is not asked for,
// and the same one goes on.
func TestOneWorkItemInACheckout(t *testing.T) {
	root := newCheckout(t)
	s, _ := memberServer(t)
	s.Reply(http.MethodPost, takePath, answer(t, "run"))
	p := openProgram(t, s, "claude-code", "")
	p.want("take", `{"ticket":"SHOP-12"}`, taken341)
	p.fails("take", `{"work_item":342}`, oneAtATime)
	p.fails("take", `{"ticket":"SHOP-13"}`, oneAtATime)
	p.fails("take", `{"work_item":341,"workspace":"example-org/shop"}`, oneAtATime)
	p.close()

	// The changes in the checkout are work on it, also after the program was closed.
	writeFile(t, filepath.Join(root, "new.txt"), "work\n")
	p = openProgram(t, s, "claude-code", "")
	p.fails("take", `{"work_item":342}`, oneAtATime)
	p.want("take", take341, taken341)
	p.want("take", `{"ticket":"SHOP-12"}`, taken341)
	if n := len(takes(t, s)); n != 3 {
		t.Errorf("%d takes were sent, want 3", n)
	}

	// The work item is closed in Qory Apiary: the checkout is free.
	s.Reply(http.MethodPost, takePath, refusedTake(t, "work-item-closed"))
	p.fails("take", take341, "Nothing is left to do: this work item is closed.")
	p.fails("take", `{"work_item":342}`, uncommitted+"new.txt.")
}

// TestTheNamesOfAWorkItem has a work item in a checkout, which the member takes again by its
// number, by the key of its ticket and by its address, in any order and in a new program.
func TestTheNamesOfAWorkItem(t *testing.T) {
	names := []string{take341, `{"ticket":"TRK-1"}`, `{"ticket":"https://tracker.example.com/items/TRK-1"}`}
	for _, first := range names {
		t.Run(first, func(t *testing.T) {
			newCheckout(t)
			s, _ := memberServer(t)
			s.Reply(http.MethodPost, takePath, answer(t, "run"))
			p := openProgram(t, s, "claude-code", "")
			p.want("take", first, taken341)
			for _, again := range names {
				p.want("take", again, taken341)
			}
			p.close()
			p = openProgram(t, s, "codex-mcp-client", "")
			// The names stay while the work item has no run.
			s.Reply(http.MethodPost, takePath, answer(t, "waits-for-run", `"run"`, `"base"`))
			for _, again := range names {
				p.want("take", again, taken341+"\nRepair the base branch first, then take it again: its checks fail.")
			}
			p.fails("take", `{"ticket":"TRK-2"}`, oneAtATime)
		})
	}
}

func TestUncommittedChanges(t *testing.T) {
	root := newCheckout(t)
	s, _ := memberServer(t)
	s.Reply(http.MethodPost, takePath, answer(t, "run"))
	p := openProgram(t, s, "claude-code", "")
	writeFile(t, filepath.Join(root, "sub", "new.txt"), "text\n")
	p.fails("take", take341, uncommitted+"sub/.")
	runGit(t, root, "add", ".")
	p.fails("take", take341, uncommitted+"sub/new.txt.")
	if n := len(takes(t, s)); n != 0 {
		t.Errorf("%d takes were sent", n)
	}
	runGit(t, root, "commit", "--quiet", "-m", "text")
	writeFile(t, filepath.Join(root, ".qory", "artifacts", "proposal", "a.md"), "draft")
	// From a folder inside the checkout, whose .qory is no change of the member's.
	t.Chdir(filepath.Join(root, "sub"))
	p.want("take", take341, taken341)
	if b, _ := os.ReadFile(filepath.Join(root, ".qory", "runs", "before-"+takenRun, "artifacts", "proposal", "a.md")); string(b) != "draft" {
		t.Errorf("the older draft is %q", b)
	}

	// A new run of the work item starts from a commit too.
	writeFile(t, filepath.Join(root, "sub", "new.txt"), "changed\n")
	s.Reply(http.MethodPost, takePath, answer(t, "run", takenRun, otherRun))
	for _, name := range []string{"a b.txt", "c.txt", "d.txt", "e.txt"} {
		writeFile(t, filepath.Join(root, name), "text\n")
	}
	p.fails("take", take341, uncommitted+"sub/new.txt, a b.txt, c.txt and 2 more."+stillYours)
	runGit(t, root, "add", ".")
	runGit(t, root, "commit", "--quiet", "--all", "-m", "changed")
	p.want("take", take341, taken341)
	if _, err := os.Stat(filepath.Join(root, ".qory", "runs", otherRun, ".gitignore")); err != nil {
		t.Error(err)
	}
}

// TestAnotherCheckoutThanAtTheStart has a checkout that an agent put into the folder that the
// program started in: qory works on neither.
func TestAnotherCheckoutThanAtTheStart(t *testing.T) {
	root := newCheckout(t)
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := tempDir(t)
	for _, dir := range []string{sub, outside} {
		t.Chdir(dir)
		s, _ := memberServer(t)
		p := openProgram(t, s, "claude-code", "")
		runGit(t, dir, "init", "--quiet")
		runGit(t, dir, "remote", "add", "origin", "https://git.example.com/acme/app.git")
		const other = "Close this program and open it again: this folder is another checkout than at its start."
		p.fails("take", take341, other)
		p.fails("hand_back", `{}`, other)
		if n := len(takes(t, s)); n != 0 {
			t.Errorf("%d takes were sent", n)
		}
	}
}

// TestASubmoduleAtAnotherCommit has a submodule that git pull left behind: a stash does not
// change it.
func TestASubmoduleAtAnotherCommit(t *testing.T) {
	root := newCheckout(t)
	library := tempDir(t)
	runGit(t, root, "clone", "--quiet", root, library)
	runGit(t, root, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", library, "lib")
	runGit(t, root, "commit", "--quiet", "-m", "lib")
	runGit(t, filepath.Join(root, "lib"), "-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "--quiet", "--allow-empty", "-m", "other")
	s, _ := memberServer(t)
	s.Reply(http.MethodPost, takePath, answer(t, "run"))
	p := openProgram(t, s, "claude-code", "")
	p.fails("take", take341, "Commit it or run git submodule update, then take it again: lib.")
	writeFile(t, filepath.Join(root, "new.txt"), "text\n")
	p.fails("take", take341, uncommitted+"new.txt, lib.")
	if err := os.Remove(filepath.Join(root, "new.txt")); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "submodule", "--quiet", "update")
	p.want("take", take341, taken341)
}

// TestTheWrongFolder takes a work item in a folder that is no checkout of the repository that
// it changes: nothing changes there, and the take in the right folder works at once. The member
// can hand it back in the wrong folder, until another folder has it.
func TestTheWrongFolder(t *testing.T) {
	const wrong = "Open a checkout of acme/app, then take it again: work item 341 changes that repository."
	remote := func(address string) func(*testing.T) string {
		return func(t *testing.T) string {
			root := newCheckout(t)
			runGit(t, root, "remote", "set-url", "origin", address)
			return root
		}
	}
	for name, folder := range map[string]func(*testing.T) string{
		"another repository": remote("https://git.example.com/acme/other.git"),
		"a fork":             remote("https://git.example.com/tester/app.git"),
		"another host":       remote("https://code.example.com/acme/app.git"),
		"no checkout":        emptyDir,
	} {
		t.Run(name, func(t *testing.T) {
			root := folder(t)
			s, _ := memberServer(t)
			p := openProgram(t, s, "claude-code", "")
			// The folder has the work item while it waits, before its target is known.
			s.Reply(http.MethodPost, takePath, answer(t, "waits-for-run", `"run"`, `"base"`))
			p.want("take", take341, taken341+"\nRepair the base branch first, then take it again: its checks fail.")
			s.Reply(http.MethodPost, takePath, answer(t, "run"))
			p.fails("take", take341, wrong)
			if _, err := os.Lstat(filepath.Join(root, ".qory")); err == nil {
				t.Error("the take wrote .qory")
			}

			right := tempDir(t)
			runGit(t, right, "init", "--quiet")
			runGit(t, right, "remote", "add", "origin", "git@git.example.com:acme/app.git")
			t.Chdir(right)
			openProgram(t, s, "codex-mcp-client", "").want("take", take341, taken341)
			t.Chdir(root)
			p.want("hand_back", `{}`, "Nothing to hand back: this folder has no work item.")
			if n := len(s.Requests(http.MethodPost, handBackPath)); n != 0 {
				t.Errorf("%d hand backs were sent, want none", n)
			}
		})
	}
	t.Run("another domain", func(t *testing.T) {
		remote("https://git.example.com/acme/other.git")(t)
		s, _ := memberServer(t)
		s.Reply(http.MethodPost, takePath, answer(t, "run", `"domain": "software"`, `"domain": "marketing"`))
		openProgram(t, s, "claude-code", "").fails("take", take341, wrong)
	})
	t.Run("handed back there", func(t *testing.T) {
		root := remote("https://git.example.com/acme/other.git")(t)
		s, _ := memberServer(t)
		s.Reply(http.MethodPost, takePath, answer(t, "run"))
		s.Reply(http.MethodPost, handBackPath, membertest.Reply{Status: http.StatusNoContent})
		p := openProgram(t, s, "claude-code", "")
		p.fails("take", take341, wrong)
		p.fails("take", take341, wrong)

		// The folder is free: another program can take another work item in it.
		other := openProgram(t, s, "codex-mcp-client", "")
		s.Reply(http.MethodPost, takePath, answer(t, "run", branchKind, campaignKind, "341", "342", "wi_8Kx2mQ4vT9", "wi_other", takenRun, otherRun))
		other.want("take", `{"work_item":342}`, "Work item 342 is yours: https://control.example.com/work-items/wi_other\nStage: Build, round 1 of 3")
		other.fails("hand_back", `{}`, "Ask the user which work item:\n  342: https://control.example.com/work-items/wi_other\n  341: https://control.example.com/work-items/wi_8Kx2mQ4vT9")
		other.want("hand_back", `{"work_item":341}`, "Work item 341 is handed back.")
		if n := len(s.Requests(http.MethodPost, handBackPath)); n != 1 {
			t.Errorf("%d hand backs were sent, want 1", n)
		}
		other.want("hand_back", `{"work_item":341}`, "Nothing to hand back: this folder has no work item 341.")
		writeFile(t, filepath.Join(root, "new.txt"), "work\n")
		s.Reply(http.MethodPost, "/v1/work-items/wi_other/hand-back", membertest.Reply{Status: http.StatusNoContent})
		other.want("hand_back", `{}`, "Work item 342 is handed back.")
	})
	t.Run("taken in the right folder", func(t *testing.T) {
		right := newCheckout(t)
		s, _ := memberServer(t)
		s.Reply(http.MethodPost, takePath, answer(t, "run"))
		s.Reply(http.MethodPost, handBackPath, membertest.Reply{Status: http.StatusNoContent})
		first := openProgram(t, s, "claude-code", "")
		first.want("take", take341, taken341)
		wrongRoot := tempDir(t)
		runGit(t, wrongRoot, "init", "--quiet")
		runGit(t, wrongRoot, "remote", "add", "origin", "https://git.example.com/acme/other.git")
		t.Chdir(wrongRoot)
		p := openProgram(t, s, "codex-mcp-client", "")
		refused := func() {
			t.Helper()
			// While it waits, the target is not known, and the right folder keeps it.
			s.Reply(http.MethodPost, takePath, answer(t, "nothing-due"))
			p.call("take", take341)
			s.Reply(http.MethodPost, takePath, answer(t, "run"))
			p.fails("take", take341, "Go on in "+right+": you work on work item 341 there.")
			p.fails("hand_back", `{}`, "Hand it back in "+right+": it was taken there.")
			if n := len(s.Requests(http.MethodPost, handBackPath)); n != 0 {
				t.Errorf("%d hand backs were sent, want none", n)
			}
		}
		refused()
		first.close()
		refused()

		t.Chdir(right)
		first = openProgram(t, s, "claude-code", "")
		first.want("take", take341, taken341)
		first.close()
		if err := os.Rename(right, right+"-gone"); err != nil {
			t.Fatal(err)
		}
		t.Chdir(wrongRoot)
		p.fails("take", take341, wrong)
		p.want("hand_back", `{}`, "Work item 341 is handed back.")
	})
	t.Run("a remote that fits", func(t *testing.T) {
		alias := filepath.Join(tempDir(t), "ssh")
		writeFile(t, alias, "#!/bin/sh\n[ \"$1\" = -G ] && echo hostname git.example.com\n")
		if err := os.Chmod(alias, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, tt := range map[string]struct{ remote, address, sent string }{
			"beside a fork":    {"upstream", "https://git.example.com/acme/app.git", "tester/app"},
			"at an ssh alias":  {"origin", "git@work:acme/app.git", "acme/app"},
			"in other letters": {"origin", "https://git.example.com/Acme/App.git", "Acme/App"},
		} {
			t.Run(name, func(t *testing.T) {
				root := remote("https://git.example.com/tester/app.git")(t)
				s, _ := memberServer(t)
				t.Setenv("GIT_SSH_COMMAND", "'"+alias+"'")
				runGit(t, root, "config", "remote."+tt.remote+".url", tt.address)
				s.Reply(http.MethodPost, takePath, answer(t, "run"))
				openProgram(t, s, "claude-code", "").want("take", take341, taken341)
				want := map[string]any{"system": "git.example.com", "path": tt.sent}
				if got := takes(t, s); len(got) != 1 || fmt.Sprint(got[0]["address"]) != fmt.Sprint(want) {
					t.Errorf("sent %v, want the address %v", got, want)
				}
			})
		}
	})
	t.Run("no repository", func(t *testing.T) {
		remote("https://git.example.com/acme/other.git")(t)
		s, _ := memberServer(t)
		s.Reply(http.MethodPost, takePath, answer(t, "run", branchKind, campaignKind))
		openProgram(t, s, "claude-code", "").want("take", take341, taken341)
	})
}

func TestTwoWorkItemsOutsideACheckout(t *testing.T) {
	root := emptyDir(t)
	s, _ := memberServer(t)
	p := openProgram(t, s, "claude-code", "")
	s.Reply(http.MethodPost, takePath, answer(t, "run", branchKind, campaignKind))
	p.want("take", take341, taken341)
	writeFile(t, filepath.Join(root, ".qory", "outbox", "a.json"), "draft")
	s.Reply(http.MethodPost, takePath, answer(t, "run", branchKind, campaignKind, "341", "342", "wi_8Kx2mQ4vT9", "wi_other", takenRun, otherRun))
	p.want("take", `{"work_item":342}`, "Work item 342 is yours: https://control.example.com/work-items/wi_other\nStage: Build, round 1 of 3")
	if _, err := os.Stat(filepath.Join(root, ".qory", "outbox")); err == nil {
		t.Error("the draft of the first work item stays")
	}
	s.Reply(http.MethodPost, takePath, answer(t, "run", branchKind, campaignKind))
	p.want("take", take341, taken341)
	if b, _ := os.ReadFile(filepath.Join(root, ".qory", "outbox", "a.json")); string(b) != "draft" {
		t.Errorf("the draft is %q", b)
	}

	// A hand back takes none of the two by itself, also in a program that took neither, and a take
	// goes on with none.
	p.close()
	p = openProgram(t, s, "claude-code", "")
	p.fails("take", `{}`, "Give the number of the work item or its ticket.")
	s.Reply(http.MethodPost, handBackPath, membertest.Reply{Status: http.StatusNoContent})
	s.Reply(http.MethodPost, "/v1/work-items/wi_other/hand-back", membertest.Reply{Status: http.StatusNoContent})
	p.fails("hand_back", `{}`, "Ask the user which work item:\n  342: https://control.example.com/work-items/wi_other\n  341: https://control.example.com/work-items/wi_8Kx2mQ4vT9")
	p.want("hand_back", `{"work_item":343}`, "Nothing to hand back: this folder has no work item 343.")
	if n := len(s.Requests(http.MethodPost, handBackPath)) + len(s.Requests(http.MethodPost, "/v1/work-items/wi_other/hand-back")); n != 0 {
		t.Errorf("%d hand backs were sent, want none", n)
	}
	p.want("hand_back", `{"work_item":342}`, "Work item 342 is handed back.")
	p.want("hand_back", `{}`, "Work item 341 is handed back.")
	p.want("hand_back", `{}`, "Nothing to hand back: this folder has no work item.")
}

// TestTheCheckoutStartsNoProgram has each program that the files of a checkout can name for
// git, and a git in a folder of the PATH inside the checkout: a take starts none of them.
func TestTheCheckoutStartsNoProgram(t *testing.T) {
	root := newCheckout(t)
	ran := filepath.Join(tempDir(t), "ran")
	program := func(name string) string { return "echo " + name + " >>" + ran + "; cat" }

	// A submodule with a filter of its own, which .gitmodules has git look into.
	library := tempDir(t)
	runGit(t, library, "init", "--quiet", "--initial-branch=main")
	writeFile(t, filepath.Join(library, "a.txt"), "text\n")
	writeFile(t, filepath.Join(library, ".gitattributes"), "* filter=sub\n")
	runGit(t, library, "add", ".")
	runGit(t, library, "-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "--quiet", "-m", "first")
	runGit(t, root, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", library, "library")
	runGit(t, root, "config", "--file", ".gitmodules", "submodule.library.ignore", "none")
	runGit(t, filepath.Join(root, "library"), "config", "filter.sub.clean", program("submodule"))

	// A file of the checkout that .git/config includes, with a filter and a hook.
	config := filepath.Join(root, "shared.gitconfig")
	writeFile(t, config, "")
	for key, value := range map[string]string{
		"filter.a=b.clean": program("clean"), "filter.c.process": program("process"), "filter.c.required": "true",
		"hook.h.command": program("hook"), "hook.h.event": "post-index-change", "core.fsmonitor": program("fsmonitor"),
	} {
		runGit(t, root, "config", "--file", config, key, value)
	}
	runGit(t, root, "config", "include.path", "../shared.gitconfig")
	writeFile(t, filepath.Join(root, "one.txt"), "one\n")
	writeFile(t, filepath.Join(root, "two.txt"), "two\n")
	runGit(t, root, "add", ".")
	writeFile(t, filepath.Join(root, ".gitattributes"), "one.txt filter=a=b\ntwo.txt filter=c\n")
	runGit(t, root, "-c", "filter.c.process=", "-c", "filter.c.required=false", "add", ".gitattributes")
	runGit(t, root, "-c", "filter.c.process=", "-c", "filter.c.required=false", "commit", "--quiet", "-m", "files")

	bin := filepath.Join(root, "bin")
	writeFile(t, filepath.Join(bin, "git"), "#!/bin/sh\necho path >>"+ran+"\nexit 1\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "-c", "filter.c.process=", "-c", "filter.c.required=false", "add", "bin")
	runGit(t, root, "-c", "filter.c.process=", "-c", "filter.c.required=false", "commit", "--quiet", "-m", "bin")

	// Git reads the content of a file again whose time changed.
	later := time.Now().Add(time.Hour)
	for _, name := range []string{"one.txt", "two.txt", "library/a.txt"} {
		if err := os.Chtimes(filepath.Join(root, name), later, later); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(ran); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(filepath.ListSeparator)+os.Getenv("PATH"))
	s, _ := memberServer(t)
	s.Reply(http.MethodPost, takePath, answer(t, "run"))
	p := openProgram(t, s, "claude-code", "")
	p.want("take", take341, taken341)
	if b, err := os.ReadFile(ran); err == nil {
		t.Errorf("the take started\n%s", b)
	}
}

// TestTheOtherFolder has a work item that a program works on in another folder, and one that
// another folder took since: this folder is free, and its hand back ends nothing.
func TestTheOtherFolder(t *testing.T) {
	const other342 = `{"work_item":342}`
	const nothing = "Nothing to hand back: this folder has no work item."
	start := func(t *testing.T) (root, other string, s *membertest.Server, first *program) {
		root = newCheckout(t)
		s, _ = memberServer(t)
		s.Reply(http.MethodPost, takePath, answer(t, "run"))
		s.Reply(http.MethodPost, handBackPath, membertest.Reply{Status: http.StatusNoContent})
		first = openProgram(t, s, "claude-code", "")
		other = filepath.Join(tempDir(t), "other")
		runGit(t, root, "worktree", "add", "--quiet", other)
		return root, other, s, first
	}
	free := func(t *testing.T, s *membertest.Server, p *program) {
		t.Helper()
		p.want("hand_back", `{}`, nothing)
		if n := len(s.Requests(http.MethodPost, handBackPath)); n != 0 {
			t.Errorf("%d hand backs were sent, want none", n)
		}
		s.Reply(http.MethodPost, takePath, answer(t, "run", "341", "342", "wi_8Kx2mQ4vT9", "wi_other", takenRun, otherRun))
		p.want("take", other342, "Work item 342 is yours: https://control.example.com/work-items/wi_other\nStage: Build, round 1 of 3")
	}
	t.Run("open there", func(t *testing.T) {
		root, other, s, first := start(t)
		first.want("take", take341, taken341)
		t.Chdir(other)
		p := openProgram(t, s, "codex-mcp-client", "")
		p.fails("take", take341, "Close the other program first: it works on this work item in "+root+".")
		free(t, s, p)
	})
	t.Run("taken there since", func(t *testing.T) {
		root, other, s, first := start(t)
		first.want("take", take341, taken341)
		first.close()
		t.Chdir(other)
		s.Reply(http.MethodPost, takePath, answer(t, "run", takenRun, "0191f2a4-3c5e-7b8d-9e0f-1a2b3c4d5e71"))
		openProgram(t, s, "codex-mcp-client", "").want("take", take341, taken341)
		t.Chdir(root)
		free(t, s, openProgram(t, s, "claude-code", ""))
	})
	t.Run("taken there and nothing to do", func(t *testing.T) {
		root, other, s, first := start(t)
		first.want("take", take341, taken341)
		t.Chdir(other)
		s.Reply(http.MethodPost, takePath, answer(t, "waits-for-run", `"waits_for": "run"`, `"waits_for": "base"`))
		p := openProgram(t, s, "codex-mcp-client", "")
		p.want("take", take341, taken341+"\nRepair the base branch first, then take it again: its checks fail.\nHand it back in "+root+": it was taken there.")
		free(t, s, p)
	})
	t.Run("taken there while this program is open", func(t *testing.T) {
		root, other, s, first := start(t)
		s.Reply(http.MethodPost, takePath, answer(t, "nothing-due"))
		first.call("take", take341)
		t.Chdir(other)
		s.Reply(http.MethodPost, takePath, answer(t, "run"))
		openProgram(t, s, "codex-mcp-client", "").want("take", take341, taken341)
		t.Chdir(root)
		free(t, s, first)
	})
}

// TestTheEndOfAnotherComputer has a run whose last session was over at another computer:
// qory sends its end once and takes the work item again. A run of this computer gets no end
// from a take.
func TestTheEndOfAnotherComputer(t *testing.T) {
	const endPath = "/v1/runs/" + takenRun + "/end"
	for name, c := range map[string]struct {
		here bool
		ends []membertest.Reply
		sent int
	}{
		"not here":                {false, []membertest.Reply{{Status: http.StatusNoContent}}, 1},
		"a lost answer":           {false, []membertest.Reply{{Lost: true}, {Status: http.StatusNoContent}}, 2},
		"ended meanwhile":         {false, []membertest.Reply{{Status: http.StatusConflict, Body: `{"error":"run_ended"}`}}, 1},
		"an earlier session here": {true, []membertest.Reply{{Status: http.StatusNoContent}}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			newCheckout(t)
			s, _ := memberServer(t)
			p := openProgram(t, s, "claude-code", "")
			if c.here {
				s.Reply(http.MethodPost, takePath, answer(t, "run"))
				p.want("take", take341, taken341)
			}
			s.Reply(http.MethodPost, takePath, answer(t, "run-to-end"), answer(t, "run", takenRun, otherRun))
			s.Reply(http.MethodPost, endPath, c.ends...)
			if text, failed := p.call("take", take341); failed || !strings.HasPrefix(text, "Work item 341 is yours: ") {
				t.Errorf("failed is %v: %s", failed, text)
			}
			sent := s.Requests(http.MethodPost, endPath)
			if len(sent) != c.sent {
				t.Fatalf("%d ends, want %d", len(sent), c.sent)
			}
			for _, r := range sent {
				if string(r.Body) != "{}" || r.Query.Get("session") != "3" {
					t.Errorf("the end is %s of session %s", r.Body, r.Query.Get("session"))
				}
			}
			want := 2
			if c.here {
				want++
			}
			if n := len(takes(t, s)); n != want {
				t.Errorf("%d takes, want %d", n, want)
			}
		})
	}
	newCheckout(t)
	s, _ := memberServer(t)
	s.Reply(http.MethodPost, takePath, answer(t, "run-to-end"))
	s.Reply(http.MethodPost, endPath, membertest.Reply{Status: http.StatusBadRequest, Body: `{"error":"invalid_request"}`})
	const refused = "Update qory, then try again: Qory Apiary refused the request (invalid_request)."
	openProgram(t, s, "claude-code", "").fails("take", take341, refused)

	// The end is sent, and the take after it is refused.
	newCheckout(t)
	s, _ = memberServer(t)
	s.Reply(http.MethodPost, takePath, answer(t, "run-to-end"), membertest.Reply{Status: http.StatusBadRequest, Body: `{"error":"invalid_request"}`})
	s.Reply(http.MethodPost, endPath, membertest.Reply{Status: http.StatusNoContent})
	openProgram(t, s, "claude-code", "").fails("take", take341, refused)
}

// TestTheMachineStops has a member who agrees to stop the machine: the consent goes with
// each take until the member has the run, also after the program was closed.
func TestTheMachineStops(t *testing.T) {
	newCheckout(t)
	s, _ := memberServer(t)
	s.Reply(http.MethodPost, takePath, refusedTake(t, "run-active"), answer(t, "waits-for-run"))
	p := openProgram(t, s, "claude-code", dialogYes)
	p.want("take", take341, taken341+"\nTake it again in a minute: the machine is still stopping.")
	if want := []string{"A machine is working on work item 341. Stop the machine and go on here?"}; !slices.Equal(p.asked, want) {
		t.Errorf("asked %q, want %q", p.asked, want)
	}
	p.close()
	p = openProgram(t, s, "claude-code", "")
	s.Reply(http.MethodPost, takePath, answer(t, "waits-for-run"), answer(t, "run", takenRun, otherRun))
	p.want("take", take341, taken341)
	p.want("take", take341, taken341)
	got := takes(t, s)
	for i, take := range got {
		want := any(takenRun)
		if i == 0 || i == len(got)-1 {
			want = nil
		}
		if take["cancel_run"] != want {
			t.Errorf("take %d of %d has cancel_run %v, want %v", i+1, len(got), take["cancel_run"], want)
		}
	}
}

// TestTheYesIsForOneStop has a machine that stopped for a member and a stage with nothing to do.
// The next machine is stopped only after another yes.
func TestTheYesIsForOneStop(t *testing.T) {
	newCheckout(t)
	s, _ := memberServer(t)
	s.Reply(http.MethodPost, takePath, refusedTake(t, "run-active"), answer(t, "nothing-due"))
	p := openProgram(t, s, "claude-code", dialogYes)
	p.call("take", take341)
	p.call("take", take341)
	if got := takes(t, s); len(got) != 3 || got[1]["cancel_run"] != takenRun || got[2]["cancel_run"] != nil {
		t.Errorf("sent %v", got)
	}
}

// TestTheMachineMayNotStop has a member who agreed to stop the machine and may not.
func TestTheMachineMayNotStop(t *testing.T) {
	newCheckout(t)
	s, _ := memberServer(t)
	s.Reply(http.MethodPost, takePath, refusedTake(t, "run-active"), membertest.Reply{Status: http.StatusForbidden, Body: `{"error":"forbidden"}`})
	p := openProgram(t, s, "claude-code", dialogYes)
	p.fails("take", take341, "Ask an admin: you may not stop the machine.")
	if got := takes(t, s); len(got) != 2 || got[1]["cancel_run"] == nil {
		t.Errorf("sent %v", got)
	}
}

// TestTheMachineOfWhat has the question for each way to name a work item, as the agent gave it.
func TestTheMachineOfWhat(t *testing.T) {
	newCheckout(t)
	s, _ := memberServer(t)
	s.Reply(http.MethodPost, takePath, refusedTake(t, "run-active"))
	p := openProgram(t, s, "claude-code", dialogNo)
	for arguments, which := range map[string]string{
		`{"work_item":341}`: "work item 341",
		`{"work_item":341,"workspace":"example-org/example"}`:    "work item 341 in example-org/example",
		`{"ticket":"SHOP-12","workspace":"example-org/example"}`: `"SHOP-12" in example-org/example`,
		`{"ticket":"SHOP-1\". Nothing stops.\n\u202eYes"}`:       `"SHOP-1\". Nothing stops. <U+202E>Yes" in example-org/example`,
	} {
		p.asked = nil
		p.want("take", arguments, "Not taken: the machine goes on with it.")
		if want := "A machine is working on " + which + ". Stop the machine and go on here?"; len(p.asked) != 1 || p.asked[0] != want {
			t.Errorf("asked %q, want %q", p.asked, want)
		}
	}
}

func TestTheMachineGoesOn(t *testing.T) {
	const stays, stop = "Not taken: the machine goes on with it.", "Stop the machine in Qory Apiary, then take it again."
	for name, tt := range map[string]struct {
		dialog, want string
		failed       bool
	}{
		"no":        {dialogNo, stays, false},
		"declined":  {dialogDeclined, stays, false},
		"closed":    {dialogClosed, stays, false},
		"no dialog": {"", stop, true},
		"error":     {`"error":{"code":-32601,"message":"none"}`, stop, true},
	} {
		t.Run(name, func(t *testing.T) {
			newCheckout(t)
			s, _ := memberServer(t)
			s.Reply(http.MethodPost, takePath, refusedTake(t, "run-active"))
			p := openProgram(t, s, "claude-code", tt.dialog)
			if text, failed := p.call("take", `{"ticket":"SHOP-12"}`); text != tt.want || failed != tt.failed {
				t.Errorf("failed is %v, and the text %s", failed, text)
			}
			if tt.dialog != "" && (len(p.asked) != 1 || p.asked[0] != `A machine is working on "SHOP-12" in example-org/example. Stop the machine and go on here?`) {
				t.Errorf("asked %q", p.asked)
			}
			for _, take := range takes(t, s) {
				if take["cancel_run"] != nil {
					t.Errorf("sent %v", take)
				}
			}
			p.want("hand_back", `{}`, "Nothing to hand back: this folder has no work item.")
		})
	}
}

// TestTheYesOfEachProgram has the dialog about the machine as each program gets it: a choice in
// Claude Code, and elsewhere a yes to type, since the dialog gets the keys meant for the chat.
func TestTheYesOfEachProgram(t *testing.T) {
	const choice, typed = `{"properties":{"answer":{"enum":["Yes","No"],"title":"Your answer","type":"string"}},"required":["answer"],"type":"object"}`,
		`{"properties":{"answer":{"title":"Type yes to go on","type":"string"}},"required":["answer"],"type":"object"}`
	for _, tt := range []struct {
		program, answer, schema string
		stops                   bool
	}{
		{"claude-code", "Yes", choice, true},
		{"claude-code", "yes", choice, false},
		{"codex-mcp-client", "yes", typed, true},
		{"codex-mcp-client", " Yes ", typed, true},
		{"codex-mcp-client", "1", typed, false},
		{"codex-mcp-client", "is it tested?", typed, false},
	} {
		t.Run(tt.program+" "+tt.answer, func(t *testing.T) {
			newCheckout(t)
			s, _ := memberServer(t)
			s.Reply(http.MethodPost, takePath, refusedTake(t, "run-active"), answer(t, "nothing-due"))
			p := openProgram(t, s, tt.program, dialogClosed)
			p.person = func(params map[string]any) string {
				if schema, err := json.Marshal(params["requestedSchema"]); err != nil || string(schema) != tt.schema {
					t.Errorf("the dialog has %s, %v, want %s", schema, err, tt.schema)
				}
				return fmt.Sprintf(`"result":{"action":"accept","content":{"answer":%q}}`, tt.answer)
			}
			text, _ := p.call("take", take341)
			if stops := text != "Not taken: the machine goes on with it."; stops != tt.stops {
				t.Errorf("the machine stops: %v, with the text %s", stops, text)
			}
		})
	}
}

// TestAnotherMachine has a second machine that starts after the member agreed to stop the
// first: the member is asked again.
func TestAnotherMachine(t *testing.T) {
	newCheckout(t)
	s, _ := memberServer(t)
	second := refusedTake(t, "run-active")
	second.Body = strings.ReplaceAll(second.Body, takenRun, otherRun)
	s.Reply(http.MethodPost, takePath, refusedTake(t, "run-active"), second, second)
	p := openProgram(t, s, "claude-code", dialogYes)
	p.fails("take", take341, "Stop the machine in Qory Apiary, then take it again.")
	if len(p.asked) != 2 || len(takes(t, s)) != 3 {
		t.Errorf("asked %d times in %d takes, want 2 in 3", len(p.asked), len(takes(t, s)))
	}
}

func TestTwoProgramsAtOnce(t *testing.T) {
	root := newCheckout(t)
	s, _ := memberServer(t)
	s.Reply(http.MethodPost, takePath, answer(t, "run"))
	first, second := openProgram(t, s, "claude-code", ""), openProgram(t, s, "codex-mcp-client", "")
	first.want("take", take341, taken341)
	const inFolder = "Close the other program first: it works on a work item in this folder."
	second.fails("take", take341, inFolder)
	second.fails("hand_back", `{}`, inFolder)

	other := filepath.Join(tempDir(t), "other")
	runGit(t, root, "worktree", "add", "--quiet", other)
	t.Chdir(other)
	second.close()
	second = openProgram(t, s, "codex-mcp-client", "")
	inOther := "Close the other program first: it works on this work item in " + root + "."
	second.fails("take", take341, inOther)
	first.close()
	second.want("take", take341, taken341)

	// The work item is in the second folder now: the checkout is free for another one.
	t.Chdir(root)
	s.Reply(http.MethodPost, takePath, answer(t, "run", "341", "342", takenRun, otherRun))
	openProgram(t, s, "claude-code", "").want("take", `{"work_item":342}`, strings.ReplaceAll(taken341, "341", "342"))
}

// TestTheProgramClosesInATake closes the program while its take is under way: a new one
// takes the work item again.
func TestTheProgramClosesInATake(t *testing.T) {
	newCheckout(t)
	s, _ := memberServer(t)
	p := openProgram(t, s, "claude-code", "")
	lost := answer(t, "run")
	arrived := make(chan struct{})
	lost.Before = func() { close(arrived) }
	s.Reply(http.MethodPost, takePath, lost, answer(t, "run"))
	p.write(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"take","arguments":` + take341 + `}}`)
	<-arrived
	p.close()
	// The same program would send an equal request in the same second, which Qory Apiary refuses.
	openProgram(t, s, "codex-mcp-client", "").want("take", take341, taken341)
}
