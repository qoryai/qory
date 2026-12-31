package cmd

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/event"
	"github.com/qoryai/integrations/contracts"
	"github.com/spf13/cobra"

	"github.com/qoryai/qory/internal/again"
	"github.com/qoryai/qory/internal/apiarydir"
	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/filecall"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/job"
	"github.com/qoryai/qory/internal/mcpserver"
	"github.com/qoryai/qory/internal/member"
	"github.com/qoryai/qory/internal/membersession"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/signedcall"
)

// The tools of the MCP server.
const (
	toolTake      = "take"
	toolHandBack  = "hand_back"
	toolDone      = "done"
	toolRunChecks = "run_checks"
	toolGetResult = "get_result"
)

// The texts of the tools. The agent reads them and tells the member.
const (
	// textInstructions are the instructions of the server: with many servers, a program can
	// give its agent only the names of the tools.
	textInstructions = "Qory Apiary has the work items of the user. When the user names a work item, such as \"work on 341\" or a ticket, call the tool take. " +
		"Call it again when the user asks what is next."

	textTakeTool = "Take a work item of Qory Apiary, to work on it in this folder. No machine and no other member then works on it, until it is handed back. " +
		"A ticket that is not in Qory Apiary yet is taken in. When a machine is working on it, a dialog asks the user whether to stop the machine. " +
		"When its stage waits for the user, the result says what the user has to decide. An approval is on the work item's page. " +
		"When there is a choice to make here, the next call opens a dialog in which only the user decides. " +
		"Call it only when the user asks for a work item, and again with no arguments to go on with the one of this folder."
	textTakeNumber     = "The number of the work item, such as 341. Give this or ticket."
	textTakeTicket     = "The key or the address of the ticket, as the user typed it. Give this or work_item."
	textTakeWorkspace  = "The workspace that the user chose, such as example-org/example. Only when an earlier answer listed several."
	textHandBackTool   = "Give the work item of this folder back to Qory Apiary. A machine can then start its stage again. The files in this folder stay. Call it only when the user asks for it."
	textHandBackNumber = "The number of the work item that the user chose. Only when an earlier answer listed several."

	textTaken         = "Work item %d is yours: %s"
	textStage         = "Stage: %s"
	textStageRound    = "Stage: %s, round %d of %d"
	textNothingDue    = "Nothing to do now."
	textStageDone     = "Nothing to do now: the stage is done."
	textHandedBack    = "Work item %d is handed back."
	textNothingHere   = "Nothing to hand back: this folder has no work item."
	textNotHere       = "Nothing to hand back: this folder has no work item %d."
	textWhichWorkItem = "Ask the user which work item:"
	textNotYours      = "Nothing to hand back: work item %d is no longer yours."

	textMachineAsk    = "A machine is working on %s. Stop the machine and go on here?"
	textMachineTitle  = "Your answer"
	textMachineYes    = "Yes"
	textMachineNo     = "No"
	textTypeYes       = "Type yes to go on"
	textMachineStays  = "Not taken: the machine goes on with it."
	textMachineStop   = "Stop the machine in Qory Apiary, then take it again."
	textThatWorkItem  = "work item %d"
	textInWorkspace   = "%s in %s"
	textOneOfTwo      = "Give the number of the work item or its ticket, not both."
	textGiveNumber    = "Give the number of the work item or its ticket."
	textOtherProgram  = "Use Claude Code or Codex: other programs cannot take a work item."
	textOneAtATime    = "Go on with work item %d or hand it back first: %s"
	textUncommitted   = "Commit or stash your changes, then take it again: %s."
	textOtherCheckout = "Close this program and open it again: this folder is another checkout than at its start."
	textWrongFolder   = "Open a checkout of %s, then take it again: work item %d changes that repository."
	textGoOnThere     = "Go on in %s: you work on work item %d there."
	textTakenThere    = "Hand it back in %s: it was taken there."
	textSubmodules    = "Commit it or run git submodule update, then take it again: %s."
	textMoreFiles     = "%s and %d more"
	textFolderInUse   = "Close the other program first: it works on a work item in this folder."
	textWorkItemInUse = "Close the other program first: it works on this work item in %s."
	textStillYours    = "Work item %d is still yours: take it again, or hand it back."
	textStateFailed   = "Check that qory can write its files, then try again: %w"

	textLogIn        = "Log in first: qory apiary login %s"
	textLogInAgain   = "Log in again: qory apiary login %s"
	textClock        = "Check this computer's clock, then try again: your log-in was not accepted."
	textNoAnswer     = "Check that %s is reachable, then try again: %s."
	textOtherServer  = "Check the address %s, then log in again: another server answered."
	textUpdate       = "Update qory, then try again: it cannot read the answer of %s."
	textNotFound     = "Check the number or the ticket, and your access to its workspace: not found."
	textForbidden    = "Ask an admin: you may not take this work item."
	textMayNotStop   = "Ask an admin: you may not stop the machine."
	textWhichSpace   = "Ask the user which workspace:"
	textWhichTicket  = "Ask the user which ticket:"
	textTicketClosed = "Reopen the ticket first: it is closed."
	textCannotTakeIn = "Check the ticket in Qory Apiary: it cannot be taken in (%s)."
	textClosed       = "Nothing is left to do: this work item is closed."
	textEnforced     = "Leave this work item to a machine: %s allows no work on your computer."
	textItsWorkspace = "its workspace"
	textTakenBy      = "Ask %s to hand it back: they took it on %s."
	textUnavailable  = "Try again in %s: Qory Apiary is not ready."
	textTooMany      = "Try again in %s: too many requests."
	textOtherRefusal = "Update qory, then try again: Qory Apiary refused the request (%s)."
)

// waitTexts are what the member does while the work cannot start, by waits_for.
var waitTexts = map[string]string{
	contracts.MemberWaitsForRun:        "Take it again in a minute: the machine is still stopping.",
	contracts.MemberWaitsForHarness:    "Take it again in a minute: Qory Apiary is still preparing it.",
	contracts.MemberWaitsForBase:       "Repair the base branch first, then take it again: its checks fail.",
	contracts.MemberWaitsForWritePlace: "Take it again later: another work item is changing the same place.",
}

// memberRuntimes is the runtime of each of [agentPrograms], by the name that the program
// gives an MCP server.
var memberRuntimes = map[string]string{"claude-code": "claude", "codex-mcp-client": "codex"}

// takePause is the time between two takes while the run cannot start yet but soon can, and
// takeWait the most time that one call of the tool waits so. Codex ends a call after 300
// seconds.
const (
	takePause = 5 * time.Second
	takeWait  = 45 * time.Second
)

// memberSleep waits between two requests, and memberNow is the clock that gives them their times. A
// test replaces them.
var (
	memberSleep = again.Sleep
	memberNow   = time.Now
)

// newApiaryMCP builds the hidden qory apiary mcp: the MCP server that Claude Code and
// Codex start after a log-in, for the Qory Apiary at its address.
func newApiaryMCP() *cobra.Command {
	return &cobra.Command{
		Use:    "mcp <address>",
		Short:  "Serve Qory Apiary to Claude Code and Codex over MCP",
		Hidden: true,
		Args:   oneAddress("qory apiary mcp"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := apiarydir.HostName(args[0]); err != nil {
				return input(err)
			}
			env := os.Environ()
			maskMemberVariables(env)
			err := leaveOwnPath()
			if err != nil {
				return err
			}
			if env, err = withOwnFolder(env); err != nil {
				return err
			}
			// An error here is one of each call too.
			place, _ := checkout.PlaceOf(".")
			m := &memberServer{address: args[0], place: place, env: env}
			defer m.leave()
			defer m.closeApart()
			// A signal ends the input, so the server ends as when the program closes it.
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
			defer stop()
			in, w := io.Pipe()
			go func() {
				_, err := io.Copy(w, cmd.InOrStdin())
				w.CloseWithError(err)
			}()
			context.AfterFunc(ctx, func() { w.Close() })
			s := &mcpserver.Server{Command: "qory apiary mcp", Name: serverEntry, Version: build().title(), Instructions: textInstructions, Tools: memberTools(), Call: m.call}
			return s.Serve(in, cmd.OutOrStdout())
		},
	}
}

// withOwnFolder is env with the folder of this qory at the end of PATH. The programs of a harness
// run qory, which the member's program can have started by its full path. At the end, the folder
// changes no other program that PATH finds.
func withOwnFolder(env []string) ([]string, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	path := filepath.Dir(self)
	if found, _ := lookupIn(env, "PATH"); found != "" {
		path = found + string(filepath.ListSeparator) + path
	}
	return append(env, "PATH="+path), nil
}

// tempFolders are the folders for temporary files, where the commands of an agent can write
// under the limits of its program too. A test has its programs in one.
var tempFolders = systemTempFolders

func systemTempFolders() []string { return []string{os.TempDir(), "/tmp", "/private/tmp"} }

// leaveOwnPath takes the entries inside the working directory and [tempFolders] out of this
// process's PATH, such as the bin of a Python environment: the agent can write there, and could
// put a git there, which would run without the limits of the agent's commands.
//
// The working directory can be below the root of its checkout, whose other folders are of the
// checkout too.
func leaveOwnPath() error {
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	var homes []os.FileInfo
	for at := dir; ; at = filepath.Dir(at) {
		_, err := os.Lstat(filepath.Join(at, ".git"))
		if info, statErr := os.Stat(at); statErr == nil && (at == dir || err == nil) {
			homes = append(homes, info)
		}
		if err == nil || at == filepath.Dir(at) {
			break
		}
	}
	for _, dir := range tempFolders() {
		if info, err := os.Stat(dir); err == nil {
			homes = append(homes, info)
		}
	}
	inside := func(path string) bool {
		for ; ; path = filepath.Dir(path) {
			if info, err := os.Stat(path); err == nil && slices.ContainsFunc(homes, func(h os.FileInfo) bool { return os.SameFile(h, info) }) {
				return true
			}
			if path == filepath.Dir(path) {
				return false
			}
		}
	}
	entries := filepath.SplitList(os.Getenv("PATH"))
	kept := slices.DeleteFunc(slices.Clone(entries), func(entry string) bool {
		path, err := filepath.Abs(entry)
		return err != nil || inside(path) || inside(existing(path))
	})
	if len(kept) == len(entries) {
		return nil
	}
	return os.Setenv("PATH", strings.Join(kept, string(filepath.ListSeparator)))
}

// existing is path without links, or the nearest folder above it that exists.
func existing(path string) string {
	for {
		real, err := filepath.EvalSymlinks(path)
		if err == nil {
			return real
		}
		if path == filepath.Dir(path) {
			return path
		}
		path = filepath.Dir(path)
	}
}

// memberTools are the tools of qory apiary mcp.
func memberTools() []mcpserver.Tool {
	property := func(kind, description string) map[string]any {
		return map[string]any{"type": kind, "description": description}
	}
	// Codex asks the user before a call of a tool that does not say that it stays in one
	// place.
	hints := map[string]any{"readOnlyHint": false, "destructiveHint": false, "openWorldHint": false}
	return []mcpserver.Tool{
		{
			Name: toolTake, Description: textTakeTool, Annotations: hints,
			InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
				"work_item": property("integer", textTakeNumber),
				"ticket":    property("string", textTakeTicket),
				"workspace": property("string", textTakeWorkspace),
			}},
		},
		{
			Name: toolHandBack, Description: textHandBackTool, Annotations: hints,
			InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
				"work_item": property("integer", textHandBackNumber),
			}},
		},
		{
			Name: toolDone, Description: textDoneTool, Annotations: hints,
			InputSchema: map[string]any{"type": "object", "additionalProperties": false},
		},
		{
			Name: toolRunChecks, Description: textRunChecksTool, Annotations: hints,
			InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []string{"args"}, "properties": map[string]any{
				"args": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": textChecksArgs},
			}},
		},
		{
			Name: toolGetResult, Description: textGetResultTool, Annotations: map[string]any{"readOnlyHint": true, "openWorldHint": false},
			InputSchema: map[string]any{"type": "object", "additionalProperties": false},
		},
	}
}

// memberServer is the state of one qory apiary mcp.
type memberServer struct {
	// address is the address of the Qory Apiary to take work items from.
	address string
	// place is the checkout that the program started in, or the folder outside one. An agent
	// can put another one there later.
	place checkout.Place
	// env is the environment that the program gave this one, before [leaveOwnPath]. The programs
	// of the member's project get it: their tools can be in the checkout.
	env []string
	// folder is the folder with the work items that this program works on, nil for none.
	folder *membersession.Folder
	// client sends the calls to clientServer with the key clientKey. It is kept because it
	// knows the time of the last request. clientMu guards the three: a command of the run uses
	// them during a call of a tool.
	clientMu                sync.Mutex
	client                  *member.Client
	clientServer, clientKey string
	// calls answers the commands of the run that the agent works on, nil while there is none.
	calls *memberCalls
	// shown is the work item and the state of the decision that the last text of a decision had,
	// "" for none, see [memberServer.decide].
	shown string
	// shownFile is the path of that decision for the agent.
	shownFile string
	// apart has the jobs of this program for the run in apartRun, a directory in the cache,
	// which another process has, see [memberServer.jobs].
	apart    *job.Engine
	apartRun foragerdir.Dir
}

// takeArguments are the arguments of the tool take.
type takeArguments struct {
	WorkItem  int64  `json:"work_item"`
	Ticket    string `json:"ticket"`
	Workspace string `json:"workspace"`
}

// call runs the tool whose name is in params. A tool's failure is a result with isError; an
// unknown tool or arguments of the wrong form are an error of the request.
func (m *memberServer) call(ctx context.Context, client *mcpserver.Client, params json.RawMessage) (any, *mcpserver.Error) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, mcpserver.InvalidParams("Give tools/call a name and arguments.")
	}
	args := func(v any) *mcpserver.Error {
		decoder := json.NewDecoder(bytes.NewReader(p.Arguments))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(v); err != nil {
			return mcpserver.InvalidParams("Give " + p.Name + " the arguments that its input schema lists: " + err.Error())
		}
		return nil
	}
	if len(p.Arguments) == 0 || string(p.Arguments) == "null" {
		p.Arguments = json.RawMessage("{}")
	}
	var text string
	var err error
	switch p.Name {
	case toolTake:
		var a takeArguments
		if e := args(&a); e != nil {
			return nil, e
		}
		text, err = m.take(ctx, client, a)
	case toolHandBack:
		var a struct {
			WorkItem int64 `json:"work_item"`
		}
		if e := args(&a); e != nil {
			return nil, e
		}
		text, err = m.handBack(ctx, a.WorkItem)
	case toolDone:
		if e := args(&struct{}{}); e != nil {
			return nil, e
		}
		text, err = m.done()
	case toolRunChecks:
		var a struct {
			Args []string `json:"args"`
		}
		if e := args(&a); e != nil {
			return nil, e
		}
		text, err = m.runChecks(a.Args)
	case toolGetResult:
		if e := args(&struct{}{}); e != nil {
			return nil, e
		}
		text, err = m.getResult(ctx)
	default:
		return nil, mcpserver.InvalidParams("Call " + toolTake + ", " + toolHandBack + ", " + toolDone + ", " + toolRunChecks + " or " + toolGetResult + ": the server has no tool of that name.")
	}
	if err != nil {
		text = err.Error()
	}
	result := map[string]any{"content": []map[string]string{{"type": "text", "text": text}}}
	if err != nil {
		result["isError"] = true
	}
	return result, nil
}

// leave closes the folder of this program, if it has one, for another program.
func (m *memberServer) leave() {
	m.closeCalls()
	if m.folder != nil {
		m.folder.Close()
		m.folder = nil
	}
}

// enter opens the folder that the program works in, the root of its checkout or the working
// directory outside one, unless this program has it already.
func (m *memberServer) enter() error {
	place, err := checkout.PlaceOf(".")
	if err != nil {
		return err
	}
	if place != m.place {
		return errors.New(textOtherCheckout)
	}
	if m.folder != nil {
		if err := m.folder.Reload(); err != nil {
			return stateFailed(err)
		}
		return nil
	}
	m.folder, err = membersession.Open(place.Root)
	var inUse *membersession.InUseError
	if errors.As(err, &inUse) {
		return errors.New(textFolderInUse)
	}
	if err != nil {
		return stateFailed(err)
	}
	return nil
}

// stateFailed is the error of a file of qory that cannot be read or written.
func stateFailed(err error) error { return fmt.Errorf(textStateFailed, err) }

// take takes the work item of a for the member and prepares the folder for it. With no number and
// no ticket it is the one that the folder has. A call that fails leaves the folder to other
// programs, unless this one had it before.
func (m *memberServer) take(ctx context.Context, program *mcpserver.Client, a takeArguments) (text string, err error) {
	if a.WorkItem > 0 && a.Ticket != "" {
		return "", errors.New(textOneOfTwo)
	}
	runtime := memberRuntimes[program.Name]
	if runtime == "" {
		return "", errors.New(textOtherProgram)
	}
	if err := missingPrograms(); err != nil {
		return "", err
	}
	client, server, err := m.clientOf(m.address)
	if err != nil {
		return "", err
	}
	had := m.folder != nil
	defer func() {
		if !had && (err != nil || m.folder != nil && len(m.folder.WorkItems()) == 0) {
			m.leave()
		}
	}()
	if err := m.enter(); err != nil {
		return "", err
	}
	if m.calls != nil {
		// What is next is known once the work after the session is over.
		if job, _ := m.calls.jobs.Ask(ctx, 0); job.Running && job.Kind == jobDone {
			return "", errors.New(textOneJob)
		}
	}
	code := m.place.GitDir != ""
	live := m.folder.WorkItems()
	if a.WorkItem <= 0 && a.Ticket == "" {
		if len(live) != 1 || live[0].Server != server {
			return "", errors.New(textGiveNumber)
		}
		a.WorkItem = live[0].Number
	}
	same := slices.IndexFunc(live, func(w membersession.WorkItem) bool {
		return w.Server == server && (a.Workspace == "" || a.Workspace == w.Workspace) &&
			(a.WorkItem > 0 && a.WorkItem == w.Number || a.Ticket != "" && (a.Ticket == w.Ticket || slices.Contains(w.Tickets, a.Ticket)))
	})
	take := contracts.MemberTake{WorkItemNumber: a.WorkItem, Ticket: a.Ticket, Workspace: a.Workspace, Runtime: runtime}
	switch {
	case same >= 0:
		take.Workspace, take.CancelRun = live[same].Workspace, live[same].CancelRun
	case code && len(live) > 0:
		return "", fmt.Errorf(textOneAtATime, live[0].Number, live[0].URL)
	case code:
		if err := committed(m.place); err != nil {
			return "", err
		}
	}
	var remotes []preparation.MemberRemote
	if code {
		if remotes, err = preparation.MemberRemotes(ctx, m.place); err != nil {
			return "", err
		}
		take.Address = targetAddress(remotes)
	}

	answer, taken, stays, err := m.takeUntilReady(ctx, program, client, take, server)
	if stays {
		return textMachineStays, nil
	}
	// refused is the error of each return after the first answer that leaves the member the work item.
	refused := func(err error) (string, error) {
		return "", stillYours(err, refusedCall(err, server), taken.Number)
	}
	if err != nil {
		if same >= 0 && lostWorkItem(err) {
			if err := m.remove(live[same]); err != nil {
				return "", err
			}
		}
		if taken.Number > 0 {
			return refused(err)
		}
		return "", refusedCall(err, server)
	}
	if answer.Run != nil {
		if repository := otherRepository(&answer.Run.Documents, remotes); repository != "" {
			right, err := m.folder.LiveIn(taken)
			if err != nil {
				return refused(stateFailed(err))
			}
			if err := m.end(taken, m.folder.Refuse); err != nil {
				return refused(err)
			}
			if right != "" {
				return "", fmt.Errorf(textGoOnThere, shortText(right), taken.Number)
			}
			return "", fmt.Errorf(textWrongFolder, shortText(repository), taken.Number)
		}
		// A new run starts from a commit: the changes here are not its work.
		if code && !m.folder.ReadyFor(answer.Run.RunID) {
			if err := committed(m.place); err != nil {
				return refused(err)
			}
		}
		if m.calls != nil && m.calls.id != answer.Run.RunID {
			// Start unlocks the run of before.
			old := m.folder.RunDir(m.calls.id)
			m.closeCalls()
			removeLeft(old)
		}
		if m.calls != nil {
			// A job of the session needs its home, so nothing is prepared under it.
			now := m.calls.now.Load()
			switch job, _ := m.calls.jobs.Ask(ctx, 0); {
			case job.Running && job.Kind == jobTake:
				return m.result(ctx, startWait)
			case job.Running && now.session == answer.Run.Session:
				return now.text, nil
			case job.Running:
				return "", errors.New(textOneJob)
			}
		}
		state, err := m.folder.Start(taken, answer.Run.RunID, answer.Run.Session)
		var inUse *membersession.InUseError
		if errors.As(err, &inUse) {
			return "", fmt.Errorf(textWorkItemInUse, shortText(inUse.Folder))
		}
		if err == nil {
			err = m.serveCalls(client, server, answer.Run)
		}
		if err != nil {
			return refused(stateFailed(err))
		}
		dir, err := os.Getwd()
		if err != nil {
			return refused(err)
		}
		return m.startSession(ctx, &memberStart{
			answer: answer, runtime: runtime, server: server, folder: m.folder, state: *state, calls: m.calls,
			place: m.place, remotes: remotes, dir: dir, env: m.env,
		})
	}
	// A take without a run changes nothing for the folder that has the work item.
	other, err := m.folder.LiveIn(taken)
	if err != nil {
		return refused(stateFailed(err))
	}
	switch {
	case answer.Decision == nil && other != "":
		return takenText(answer) + "\n" + fmt.Sprintf(textTakenThere, shortText(other)), nil
	case answer.Decision == nil:
		return takenText(answer), nil
	case other != "":
		return "", fmt.Errorf(textGoOnThere, shortText(other), taken.Number)
	}
	return m.decide(ctx, program, client, a, answer, taken)
}

// takeUntilReady sends take, and again while its run cannot start yet but soon can, for
// [takeWait]. It writes each answer without a run to the state of the folder, unless another
// folder has the work item. When a machine works on the work item, it asks the member in a
// dialog of the program. stays is true when the member did not agree to stop the machine. From the
// first answer on, w has the work item, also with an error, but not with one after the end of a
// run from another computer.
func (m *memberServer) takeUntilReady(ctx context.Context, program *mcpserver.Client, client *member.Client, take contracts.MemberTake, server string) (answer *contracts.MemberTakeAnswer, w membersession.WorkItem, stays bool, err error) {
	waited, ended := time.Duration(0), false
	for {
		answer, err = client.Take(ctx, take)
		var refusal *member.Refusal
		if errors.As(err, &refusal) && refusal.Body.Error == contracts.MemberRunActive && refusal.Body.RunID != take.CancelRun {
			yes, err := askToStopTheMachine(ctx, program, take, refusal.Body.Workspace)
			if err != nil || !yes {
				return nil, w, err == nil, err
			}
			take.CancelRun = refusal.Body.RunID
			continue
		}
		if refusal != nil && refusal.Body.Error == member.CodeForbidden && take.CancelRun != "" {
			err = errors.New(textMayNotStop)
		}
		if err != nil {
			return nil, w, false, err
		}
		w = membersession.WorkItem{
			Server: server, Workspace: answer.Workspace, ID: answer.WorkItem.ID, Number: answer.WorkItem.Number, URL: answer.WorkItem.URL,
			Ticket: take.Ticket, Named: take.Workspace != "" || take.Ticket != "",
		}
		if run := answer.Run; run != nil && run.NextSession != nil && run.NextSession.Next == contracts.NextSessionKindEnd && !ended {
			// The run ended, and the program closed before the end was sent, here or at another
			// computer.
			state, err := m.folder.State(run.RunID)
			if err != nil {
				return nil, w, false, stateFailed(err)
			}
			here := state.Step != "" && state.Session == run.Session
			err = endRun(ctx, client, run, here)
			if !here {
				// The folder may not have the work item, so it cannot be handed back here.
				w = membersession.WorkItem{}
			}
			if err != nil {
				return nil, w, false, err
			}
			ended = true
			continue
		}
		if answer.WaitsFor != "" {
			w.CancelRun = take.CancelRun
		}
		for _, live := range m.folder.WorkItems() {
			if live.Server == w.Server && live.ID == w.ID {
				// take has the workspace of a live work item also when the member named none.
				w.Run, w.Ticket, w.Tickets, w.Named = live.Run, cmp.Or(w.Ticket, live.Ticket), live.Tickets, live.Named
				if live.Run != "" && (answer.Run == nil || answer.Run.RunID != live.Run) {
					// Its run is over.
					m.clearRun(live.Run)
					if err := m.folder.EndRun(live); err != nil {
						return nil, w, false, stateFailed(err)
					}
					w.Run = ""
				}
			}
		}
		if answer.Run != nil {
			w.Tickets = ticketNames(answer.Run.Documents.Inputs)
			// The folder has the work item once it has the run, which another program can have.
			return answer, w, false, nil
		}
		// Whether this folder is the right one is known only with the run: until then, a work
		// item of another folder stays there.
		other, err := m.folder.LiveIn(w)
		if err == nil && other == "" {
			err = m.folder.Put(w)
		}
		if err != nil {
			return nil, w, false, stateFailed(err)
		}
		soon := answer.WaitsFor == contracts.MemberWaitsForRun || answer.WaitsFor == contracts.MemberWaitsForHarness
		if !soon || waited >= takeWait {
			return answer, w, false, nil
		}
		if err := memberSleep(ctx, takePause); err != nil {
			return nil, w, false, err
		}
		waited += takePause
	}
}

// ticketNames are the key and the address of the ticket in inputs, the inputs of a run's
// documents, without one that is not there.
func ticketNames(inputs json.RawMessage) []string {
	var doc struct {
		Ticket struct {
			ExternalRef string `json:"external_ref"`
			URL         string `json:"url"`
		} `json:"ticket"`
	}
	_ = json.Unmarshal(inputs, &doc)
	return slices.DeleteFunc([]string{doc.Ticket.ExternalRef, doc.Ticket.URL}, func(s string) bool { return s == "" })
}

// endRun ends run, whose last session is over: here with the outcome of that session on this
// computer, and otherwise as Qory Apiary asked. A run that ended meanwhile is no error.
func endRun(ctx context.Context, client *member.Client, run *contracts.MemberRun, here bool) error {
	r := client.Run(run.RunID)
	r.SetSession(run.Session)
	end := r.EndAsAsked
	if here {
		end = func(ctx context.Context) error { return r.End(ctx, contracts.RunOutcome{State: event.StateSucceeded}) }
	}
	err := end(ctx)
	if _, over := runEndedLine(err); over {
		return nil
	}
	return err
}

// askToStopTheMachine asks the member, in a dialog of the program, whether the machine that
// works on the work item of take stops. The agent cannot answer it. The question has the number, or
// the ticket when the agent gave no number. When the agent gave a workspace or a ticket, it also
// has workspace, the one that Qory Apiary names.
func askToStopTheMachine(ctx context.Context, program *mcpserver.Client, take contracts.MemberTake, workspace string) (bool, error) {
	which := strconv.Quote(shortText(take.Ticket))
	if take.WorkItemNumber > 0 {
		which = fmt.Sprintf(textThatWorkItem, take.WorkItemNumber)
	}
	if take.Workspace != "" || take.Ticket != "" {
		which = fmt.Sprintf(textInWorkspace, which, shortText(workspace))
	}
	yes, err := confirm(ctx, program, fmt.Sprintf(textMachineAsk, which))
	if errors.Is(err, mcpserver.ErrNoDialog) {
		return false, errors.New(textMachineStop)
	}
	return yes, err
}

// dialogTakesKeys reports whether a dialog of the program gets the keys that the user types for
// the chat while it opens: an Enter or a digit then picks a choice and sends it. Claude Code
// leaves them in the chat, and any other program counts as Codex, which does not.
func dialogTakesKeys(program *mcpserver.Client) bool {
	return memberRuntimes[program.Name] != "claude"
}

// confirm asks the user message in a dialog of the program, and reports whether they said yes.
// Where [dialogTakesKeys], they type it.
func confirm(ctx context.Context, program *mcpserver.Client, message string) (bool, error) {
	if !dialogTakesKeys(program) {
		answer, err := program.Ask(ctx, message, textMachineTitle, []string{textMachineYes, textMachineNo})
		return answer == textMachineYes, err
	}
	got, err := program.Form(ctx, message, []mcpserver.Field{{Key: "answer", Title: textTypeYes, Required: true}})
	return strings.EqualFold(strings.TrimSpace(got["answer"]), textMachineYes), err
}

// handBack gives the work item number of the folder back, and with the number 0 the one
// that the folder has. One that the member took here and that changes another repository
// counts too, but not while another folder has it.
func (m *memberServer) handBack(ctx context.Context, number int64) (text string, err error) {
	had := m.folder != nil
	defer func() {
		if !had {
			m.leave()
		}
	}()
	if err := m.enter(); err != nil {
		return "", err
	}
	live := append(m.folder.WorkItems(), m.folder.Elsewhere()...)
	if len(live) == 0 {
		// Another folder can have taken the last one.
		err := filecall.Forget(m.folder.Root())
		m.leave()
		if err != nil {
			return "", stateFailed(err)
		}
		return textNothingHere, nil
	}
	if number != 0 {
		live = slices.DeleteFunc(live, func(w membersession.WorkItem) bool { return w.Number != number })
	}
	switch len(live) {
	case 0:
		return fmt.Sprintf(textNotHere, number), nil
	case 1:
	default:
		text = textWhichWorkItem
		for _, w := range live {
			text += fmt.Sprintf("\n  %d: %s", w.Number, w.URL)
		}
		return "", errors.New(text)
	}
	switch right, err := m.folder.LiveIn(live[0]); {
	case err != nil:
		return "", stateFailed(err)
	case right != "":
		return "", fmt.Errorf(textTakenThere, shortText(right))
	}
	client, server, err := m.clientOf(live[0].Server)
	if err != nil {
		return "", err
	}
	freed, err := m.freed(ctx, client, live[0])
	if err != nil {
		return "", refusedCall(err, server)
	}
	if !freed {
		// A hand back of a freed one would end the run of the member on another computer.
		switch err := client.HandBack(ctx, live[0].ID); {
		case err == nil:
			return fmt.Sprintf(textHandedBack, live[0].Number), m.remove(live[0])
		case !lostWorkItem(err):
			return "", refusedCall(err, server)
		}
	}
	return fmt.Sprintf(textNotYours, live[0].Number), m.remove(live[0])
}

// freed reports whether somebody freed w while the member had a run of it: the run ended at Qory
// Apiary, and not by qory. The answer to a hand back does not say so. An error is one of no answer.
func (m *memberServer) freed(ctx context.Context, client *member.Client, w membersession.WorkItem) (bool, error) {
	if w.Run == "" {
		return false, nil
	}
	if run, err := m.folder.State(w.Run); err != nil || run.Done.End != nil {
		return false, nil
	}
	err := client.Run(w.Run).Live(ctx)
	if errors.As(err, new(*signedcall.NoAnswer)) {
		return false, err
	}
	var refusal *accesskey.Refusal
	return errors.As(err, &refusal) && refusal.Code == runapi.CodeRunEnded, nil
}

// remove ends w as a work item of the folder, see [memberServer.end].
func (m *memberServer) remove(w membersession.WorkItem) error { return m.end(w, m.folder.Remove) }

// end ends w as a live work item of the folder with change, and leaves the folder when it was
// the last.
//
// The marks of the runs stay while the folder has another work item: a command then says to
// take one, and stores nothing on this computer.
func (m *memberServer) end(w membersession.WorkItem, change func(membersession.WorkItem) error) error {
	m.clearRun(w.Run)
	// The folder no longer has what was shown of a decision.
	m.shown = ""
	if err := change(w); err != nil {
		return stateFailed(err)
	}
	if len(m.folder.WorkItems()) > 0 {
		return nil
	}
	err := filecall.Forget(m.folder.Root())
	m.leave()
	if err != nil {
		return stateFailed(err)
	}
	return nil
}

// clearRun ends the commands and the jobs of the run id, "" for none, and removes what they left.
func (m *memberServer) clearRun(id string) {
	if m.calls != nil && m.calls.id == id {
		m.closeCalls()
		removeLeft(m.folder.RunDir(id))
	} else if id != "" {
		// What stays stops no end, as with a state file that cannot be read.
		_ = m.folder.ClearRun(id, clearJobs)
	}
}

// clientOf is the client for the Qory Apiary at address, with the key of the log-in, and the
// server's URL as the key has it.
func (m *memberServer) clientOf(address string) (*member.Client, string, error) {
	root, err := apiarydir.Root()
	if err != nil {
		return nil, "", err
	}
	host, err := apiarydir.HostName(address)
	if err != nil {
		return nil, "", err
	}
	key, err := apiarydir.Read(root, host, kindMember)
	if errors.Is(err, apiarydir.ErrNoKey) {
		return nil, "", fmt.Errorf(textLogIn, address)
	}
	if err != nil {
		return nil, "", err
	}
	m.clientMu.Lock()
	defer m.clientMu.Unlock()
	if m.client == nil || m.clientServer != key.Server || m.clientKey != key.AccessKeyID {
		instance, _, err := key.Dir.InstanceID(foragerdir.MachineID())
		if err != nil {
			return nil, "", stateFailed(err)
		}
		m.client = member.New(&signedcall.Caller{Key: key, Instance: instance, InstanceName: config.DefaultInstanceName(), UserAgent: userAgent()})
		m.client.Sleep, m.client.Now = memberSleep, memberNow
		m.clientServer, m.clientKey = key.Server, key.AccessKeyID
	}
	return m.client, key.Server, nil
}

// shownFiles is the most files that [fileList] names.
const shownFiles = 3

// committed is the error of a checkout with changes that no commit has.
func committed(place checkout.Place) error {
	files, submodules, err := place.Uncommitted()
	if err != nil {
		return err
	}
	text := textUncommitted
	if len(files) == 0 {
		text = textSubmodules
	}
	files = append(files, submodules...)
	if len(files) == 0 {
		return nil
	}
	return fmt.Errorf(text, fileList(files))
}

// fileList is at most [shownFiles] of files as a text names them.
func fileList(files []string) string {
	shown := make([]string, 0, shownFiles)
	for _, f := range files[:min(len(files), shownFiles)] {
		shown = append(shown, shortText(f))
	}
	list := strings.Join(shown, ", ")
	if more := len(files) - len(shown); more > 0 {
		list = fmt.Sprintf(textMoreFiles, list, more)
	}
	return list
}

// targetAddress is the host and the path of the first of remotes that is one of a forge, nil
// for none.
func targetAddress(remotes []preparation.MemberRemote) *contracts.TargetAddress {
	for _, r := range remotes {
		if system, path, ok := remoteSystemPath("https://" + r.System + "/" + r.Path); ok {
			return &contracts.TargetAddress{System: system, Path: path}
		}
	}
	return nil
}

// kindWorkBranch is the kind of a write place that is a branch of a repository.
const kindWorkBranch = "work_branch"

// changesRepository reports whether the run of doc has a repository as its target: Qory
// Apiary sends the write place of each run with a target, at any access.
func changesRepository(doc *contracts.Documents) bool {
	return doc.WritePlace != nil && doc.WritePlace.Kind == kindWorkBranch
}

// otherRepository is the path of the repository that the run of doc changes when none of
// remotes, those of the folder, is that repository. It is "" for the right checkout, and for a
// target that is no repository.
func otherRepository(doc *contracts.Documents, remotes []preparation.MemberRemote) string {
	if !changesRepository(doc) || doc.Target == nil || doc.Target.Address == nil {
		return ""
	}
	target := doc.Target.Address
	if _, ok := preparation.FittingRemote(remotes, target.System, target.Path); ok {
		return ""
	}
	return target.Path
}

// takenText is the result of a take: the work item, its stage and what it waits for.
func takenText(a *contracts.MemberTakeAnswer) string {
	lines := []string{fmt.Sprintf(textTaken, a.WorkItem.Number, cleanLine(a.WorkItem.URL, maxCause))}
	stage := a.Stage
	if stage.Name == nil {
		if a.Decision != nil {
			return lines[0]
		}
		return lines[0] + "\n" + textNothingDue
	}
	name := shortText(*stage.Name)
	if stage.Round != nil && stage.Rounds != nil {
		lines = append(lines, fmt.Sprintf(textStageRound, name, *stage.Round, *stage.Rounds))
	} else {
		lines = append(lines, fmt.Sprintf(textStage, name))
	}
	switch {
	case a.WaitsFor != "":
		lines = append(lines, waitTexts[a.WaitsFor])
	case a.Run == nil && a.Decision == nil:
		due := textNothingDue
		if stage.State != nil && *stage.State == "done" {
			due = textStageDone
		}
		lines = append(lines, due)
	}
	return strings.Join(lines, "\n")
}

// lostWorkItem reports whether err says that the member does not have the work item any
// more.
func lostWorkItem(err error) bool {
	var refusal *member.Refusal
	if !errors.As(err, &refusal) {
		return false
	}
	switch refusal.Body.Error {
	case member.CodeNotFound, contracts.MemberWorkItemTaken, contracts.MemberWorkItemClosed:
		return true
	}
	return false
}

// stillYours is refused, the text of err, with the line that the member still has the work item
// number. It is refused alone where err says that they do not, or that a job still runs, and where
// refused already says to hand the work item back.
func stillYours(err, refused error, number int64) error {
	var ofRun *accesskey.Refusal
	var api *runapi.Error
	var running *job.RunningError
	switch {
	case lostWorkItem(err), errors.As(err, &running), errors.Is(err, job.ErrOver),
		errors.As(err, &ofRun) && ofRun.Code == runapi.CodeRunEnded,
		errors.As(err, &api) && api.Code == runapi.CodeRunEnded,
		strings.HasPrefix(refused.Error(), "Hand it back"):
		return refused
	}
	return fmt.Errorf("%w\n"+textStillYours, refused, number)
}

// refusedCall is err, that of a take or a hand back to server, as the member reads it. An
// error that is not of the call stays as it is.
func refusedCall(err error, server string) error {
	var none *signedcall.NoAnswer
	var unread *member.UnreadError
	var refusal *member.Refusal
	var ofRun *accesskey.Refusal
	switch {
	case errors.As(err, &none):
		return fmt.Errorf(textNoAnswer, server, cleanCause(none.Err))
	case errors.Is(err, signedcall.ErrUnverified):
		return fmt.Errorf(textOtherServer, server)
	case errors.As(err, &unread):
		return fmt.Errorf(textUpdate, server)
	case errors.As(err, &refusal):
		return errors.New(refusalText(refusal, server))
	case errors.As(err, &ofRun):
		return errors.New(refusalText(&member.Refusal{Status: ofRun.Status, Body: contracts.MemberRefusal{Error: ofRun.Code}}, server))
	}
	return err
}

func refusalText(r *member.Refusal, server string) string {
	list := func(text string, entries []string) string {
		for _, e := range entries {
			text += "\n  " + cleanLine(e, maxCause)
		}
		return text
	}
	switch b := r.Body; b.Error {
	case member.CodeUnauthorized:
		if r.ClockOff {
			return textClock
		}
		return fmt.Sprintf(textLogInAgain, server)
	case member.CodeNotFound:
		return textNotFound
	case member.CodeForbidden:
		return textForbidden
	case contracts.MemberSeveralWorkspaces:
		return list(textWhichSpace, b.Workspaces)
	case contracts.MemberSeveralTickets:
		return list(textWhichTicket, b.Tickets)
	case contracts.MemberCannotTakeIn:
		if b.Reason == "ticket_closed" {
			return textTicketClosed
		}
		return fmt.Sprintf(textCannotTakeIn, strings.ReplaceAll(b.Reason, "_", " "))
	case contracts.MemberWorkItemClosed:
		return textClosed
	case contracts.MemberEnforced:
		if b.Target != "" {
			return fmt.Sprintf(textEnforced, shortText(b.Target))
		}
		return fmt.Sprintf(textEnforced, textItsWorkspace)
	case contracts.MemberWorkItemTaken:
		since := b.Since
		if at, err := time.Parse(time.RFC3339, since); err == nil {
			since = at.Local().Format("2006-01-02 15:04")
		}
		return fmt.Sprintf(textTakenBy, shortText(b.Member), since)
	case contracts.MemberRunActive:
		return textMachineStop
	case member.CodeUnavailable:
		return fmt.Sprintf(textUnavailable, waitFor(r.RetryAfter))
	case member.CodeRateLimited:
		return fmt.Sprintf(textTooMany, waitFor(r.RetryAfter))
	default:
		return fmt.Sprintf(textOtherRefusal, b.Error)
	}
}
