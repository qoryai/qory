package cmd

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/gateway"
	"github.com/qoryai/forager/policy"
	"github.com/qoryai/forager/refusal"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/session/runtimes/catalog"
	"github.com/qoryai/forager/sink"
	"github.com/qoryai/forager/wall"
	"github.com/qoryai/integrations/contracts"
	"github.com/spf13/cobra"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/hostgit"
	"github.com/qoryai/qory/internal/image"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/provisioner"
	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/render/claude"
	"github.com/qoryai/qory/internal/render/codex"
	"github.com/qoryai/qory/internal/report"
	"github.com/qoryai/qory/internal/runcopy"
	"github.com/qoryai/qory/internal/runtemp"
	"github.com/qoryai/qory/internal/runtimeinstall"
	"github.com/qoryai/qory/internal/runtimelist"
	"github.com/qoryai/qory/internal/secretmask"
	"github.com/qoryai/qory/internal/sessionguard"
	"github.com/qoryai/qory/internal/source"
	"github.com/qoryai/qory/internal/stack"
	"github.com/qoryai/qory/internal/statusfd"
	"github.com/qoryai/qory/internal/ui"
)

// DescriptorsDir is the directory of runtime descriptor overrides, <runtime>.yaml,
// under the user's configuration directory.
const DescriptorsDir = "runtimes"

// newRun builds the run verb, which starts a runtime on the composed harness through
// Forager's session: the launch spec is what qory harness launch prints, the policy
// and the server are forager.yaml in the user's configuration directory or named
// by flag, and Forager records the run in qory's state directory, in a folder of
// the checkout's. The verb opens the run at its gateway, composes the harness, joins
// one session to the run, closes the run with qory's outcome, and exits with the
// runtime's status.
func newRun() *cobra.Command {
	var h homeOptions
	var composing composeOptions
	var local, headless, relabel bool
	var o wallOptions
	var policyFile, runID string
	var labels []string
	var kind, title, details string
	var subjects []string
	var timeout, grace time.Duration
	var stopSignal string
	var secretFD, keyFD int
	var codeFile, gatewayURL string
	var machineSteps string
	c := &cobra.Command{
		Use:   "run [runtime] [-- argument...]",
		Short: "Run the agent on its harness, observed and recorded",
		Long: `Compose the harness, then run the agent on it, inside Forager's session.

Every connection goes through a proxy on this machine and is recorded. The record,
events.jsonl and output.log, goes to a folder of the checkout's under
~/.local/state/qory/runs ($XDG_STATE_HOME/qory/runs when that is set; qory refuses a
relative XDG_STATE_HOME), and qory names it when the run ends. The exit status is the
agent's when it exits by itself, and when session.run.inactivity stops it, with 1 for a
signal or an exit 0 there. When the run ends in another way, or its starter says it went
otherwise, the exit status is 0 if the run completed, 124 at the time limit, and 1
otherwise.

qory run opens the run, then composes the harness, as qory harness compose does, into
the same home, and prints the result on stderr. -f, --model, --effort, --tier and
--tier-effort mean what they mean there. With a run key or behind a wall, the home is
outside the folder the run runs in, under qory/homes in the cache directory, unless --home
or harness.home sets another, and a home inside the folder stops the run. A run with a run
key or a run code, and a walled run, with no --home or harness.home, gets a home for that
run alone, which qory removes when the run ends: runs/<name>-<hash>/<run id> under
qory/homes. The harness report stays per checkout, as runs/<name>-<hash>-report.json
there. A run from Qory Apiary, with a run code or a run key, finds its inputs in
$QORY_HARNESS_HOME/inputs.json. A run key's file has the member qory alone. A run with
neither a run code nor a run key has the file too, with the member qory alone: qory.run_id
there is the run's id. A run with no run code whose prompt starts with the command of a
workflow of the composed stack, such as qory run -- /workflow-write-acceptance-checks 123,
also has qory.workflow set to that workflow.

The agent is the runtime of the stack's target. Name another first, and the run composes
for it instead; name one when the target has several. Arguments after -- go to the
agent. At a terminal the agent runs with its interface; --headless, no terminal, or a
headless argument such as -p runs it on pipes.

` + config.ForagerFileName + ` in ~/.config/qory sets what Forager does on this machine. A repository
cannot set it:

  gateway.egress        the hosts the agent may reach: enforce or observe, allow and deny
  wall                  run the agent in a container whose one way out is the proxy
  gateway.credentials   tokens the proxy sets on requests; behind a wall the agent never has them
  gateway.integrations  programs that supply such tokens, such as qory-github
  gateway.server        the server every run reports to; --local skips it
  session.run           a time limit, an inactivity limit, and how the agent is stopped

--verbose adds nothing here.

More: https://github.com/qoryai/qory/blob/main/docs/run.md`,
		Example: `  qory run                                          # the agent, at your terminal
  qory run claude -- -p "Reply pong"                # one headless turn
  qory run --model claude-opus-5-5 -- -p "$prompt"  # composed with this model
  qory run --wall docker --image agent:1            # in a container
  qory run --image go-docker                        # in an image forager.yaml defines
  qory run --policy ~/policy.yaml -- -p "$prompt"   # with this run's policy file
  qory run --timeout 5h30m -- -p "$prompt"          # stop it after five and a half hours
  qory run --subject type=ticket,ref=7              # say which ticket the run works on`,
		Args: func(cmd *cobra.Command, args []string) error {
			dash := cmd.ArgsLenAtDash()
			if dash < 0 {
				dash = len(args)
			}
			if dash > 1 {
				return input(fmt.Errorf("one runtime at most; arguments for the runtime go after --"))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			// The run's mask list starts empty, and each secret value of the run joins it
			// once qory run reads the value. qory's lines, and the agent's output on pipes,
			// are masked with it; see [runStreams].
			secretmask.SetDefault(secretmask.New())
			maskServerSecrets()
			streams := newRunStreams(cmd.OutOrStdout(), cmd.ErrOrStderr())
			defer streams.flush()
			// The drafts of a local run print as the last lines of the run. Defers run last in,
			// first out: this one runs after every defer registered below it, and before
			// streams.flush, which writes only what the masking writers still hold.
			var drafts []string
			defer func() {
				for _, line := range drafts {
					fmt.Fprintln(streams.out, line)
				}
			}()
			// The access key's descriptor is read and closed first, whatever comes next, so
			// nothing qory starts inherits it.
			var fdKey *accesskey.Key
			if cmd.Flags().Changed(secretFDFlag) {
				k, err := readSecretFD(secretFD)
				if err != nil {
					return err
				}
				fdKey = k
				secretmask.Default().Add(k.Secret())
			}
			// The machine's steps go into the record of a run from a run code alone.
			if cmd.Flags().Changed(machineStepsFileFlag) && !cmd.Flags().Changed(runCodeFileFlag) {
				return input(errors.New(textMachineOnlyWithCode))
			}
			// A run code is read here and redeemed for the run key last before the run
			// starts, once every check that can stop the run has passed, so that a run they
			// stop leaves the one-use code unused.
			stdin := cmd.InOrStdin()
			code, err := givenRunCode(cmd.Flags().Changed(runCodeFileFlag), cmd.Flags().Changed(gatewayFlag), cmd.Flags().Changed(runKeyFDFlag), codeFile, gatewayURL, stdin)
			if err != nil {
				return err
			}
			if code != nil {
				secretmask.Default().Add(code.code)
			}
			// A run whose starter registered it, a run key being given, goes through the
			// separate gateway that its run key points to: this machine starts no gateway
			// for the run and has no access key. The run key's descriptor is read and
			// closed here.
			key, err := givenRunKey(cmd.Flags().Changed(runKeyFDFlag), keyFD, stdin)
			if err != nil {
				return err
			}
			if key != nil {
				secretmask.Default().Add(key.value)
			}
			if code != nil && code.stdin || key != nil && key.fromFD && keyFD == 0 {
				// The run code or the run key took stdin, to its end: the agent gets none.
				stdin = strings.NewReader("")
			}
			remote := key != nil || code != nil
			runtime, extra := splitAtDash(cmd, args)
			if code != nil {
				if err := fromAnswerOnly(cmd, runtime, extra); err != nil {
					return err
				}
			}
			// links is harness.links as the configuration sets it: [locateRun] sets none for
			// every walled run.
			links := ""
			at, conf, err := locateRun(h, remote, true, func(c config.Config) bool {
				links = c.Links
				return wallNamed(c.Forager, o)
			})
			if err != nil {
				return err
			}
			// The key shapes that forager.yaml adds join the mask list before the run's session
			// gets its masker: qory's lines and the run's record, the build's too, mask them.
			// The run's composes read forager.yaml again, and keep these shapes.
			if err := maskAddedShapes(conf.Forager); err != nil {
				return err
			}
			composing.shapesAdded = true
			if err := runcopy.InRunCopies(at.root); err != nil {
				return input(err)
			}
			if err := enrolmentCodeFileFor(conf.Forager, "qory run"); err != nil {
				return err
			}
			if remote {
				var given []string
				for _, f := range registrationFlags {
					if cmd.Flags().Changed(f) {
						given = append(given, f)
					}
				}
				if err := behindGateway(conf.Forager, local, policyFile != "", relabel, fdKey != nil, given); err != nil {
					return err
				}
			}
			if relabel && local {
				return relabelLocal()
			}
			// A run given a run key is a dispatched run, which Qory Apiary started against
			// a repository this machine does not trust: a runtime that is a
			// [render.Dispatcher] starts with its dispatched arguments, Claude Code without
			// the checkout's settings and with no MCP server but those of --mcp-config,
			// see [dispatchedArgs]. It is decided here, before a run through via is given
			// the run key it registers.
			dispatched := remote
			// The run composes its harness once the run is open, before its session joins.
			if err := checkoutsHome(at); err != nil {
				return err
			}
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			user, err := config.UserDir()
			if err != nil {
				return input(err)
			}
			machine := foragerdir.Dir(user)
			var pol *gateway.Policy
			var server *gateway.Server
			if r := conf.Forager; r != nil {
				pol = machinePolicy(r)
				if r.Server != nil {
					if err := checkVia(r); err != nil {
						return err
					}
					if !local && !remote {
						if err := viaGatewayKeys(r); err != nil {
							return err
						}
					}
					server = gatewayServer(r.Server)
				}
			}
			if policyFile != "" {
				if server != nil && !local {
					return input(fmt.Errorf("--policy is a run's policy file without a server; with server configured the server's run configuration is the policy, and --local runs with the files alone"))
				}
				if pol, err = runPolicy(policyFile, at.root, pol); err != nil {
					return err
				}
			}
			// Behind a separate gateway the run's labels and what it is about are its
			// starter's registration's: the session sends none.
			var named map[string]string
			var about *session.About
			var keep *keptLabels
			if !remote {
				explicit, err := parseLabels(labels)
				if err != nil {
					return err
				}
				// The origin remote is read once: the labels the run sends are the ones
				// checked against the kept labels, and kept.
				origin, err := originLabels(at.root)
				if err != nil {
					return err
				}
				named = withOrigin(explicit, origin)
				if err := session.CheckLabels(named); err != nil {
					return input(err)
				}
				if about, err = aboutFrom(kind, title, subjects, details, stdin, isTerminal(stdin)); err != nil {
					return err
				}
				// A run against the server, directly or through via, runs only with the
				// labels its checkout's origin remote gave when the server first accepted
				// one of its runs, or with --relabel.
				if server != nil && !local {
					if keep, err = checkLabels(machine, at.root, explicit, origin, relabel); err != nil {
						return err
					}
				}
			}
			if runID != "" {
				if err := session.CheckRunID(runID); err != nil {
					return input(fmt.Errorf("--run-id: %w", err))
				}
			}
			if timeout < 0 || grace < 0 {
				return input(fmt.Errorf("--timeout and --stop-grace are not negative"))
			}
			// inactivity is session.run.inactivity, for every session of the run, a run from a
			// run code too: no flag or document sets another.
			var inactivity time.Duration
			if r := conf.Forager; r != nil {
				inactivity = r.Inactivity
				if !cmd.Flags().Changed("timeout") {
					timeout = r.Timeout
				}
				if !cmd.Flags().Changed("stop-grace") {
					grace = r.StopGrace
				}
				if !cmd.Flags().Changed("stop-signal") {
					stopSignal = r.StopSignal
				}
			}
			if err := session.CheckStopSignal(stopSignal); err != nil {
				return input(fmt.Errorf("--stop-signal: %w", exports.HideValueError(err, stopSignal)))
			}
			state, err := stateDir()
			if err != nil {
				return err
			}
			runs, err := runsDir(state, at.root)
			if err != nil {
				return err
			}
			// qory's lines that no ui prints go to stderr and to the status descriptor; the
			// ui writes to the descriptor itself, so it prints on streams.errOut.
			stderr := io.Writer(streams.lines)
			var id *serverIdentity
			if server != nil && !local {
				if id, err = identify(conf.Forager, stderr, "run", fdKey); err != nil {
					return err
				}
			}
			ctx, again, got, stop := signalContext(cmd.Context())
			defer stop()
			route := newQoryRoute()
			spec := runSpec{
				OpenSpec: session.OpenSpec{
					RunsDir:        runs,
					ForagerVersion: builtForager(),
					QoryVersion:    build().title(),
					RunID:          runID,
					Labels:         named,
					About:          about,
					// The session masks the run's record, events and lines with the run's
					// mask list, and adds the server's variables to it.
					Masker: secretmask.Default().Masker(),
					// Every run, walled or not, has the route from its session to qory.
					QoryRoute: route,
				},
				SessionSpec: session.SessionSpec{
					Env:         os.Environ(),
					Dir:         cwd,
					Interactive: !headless && isTerminal(stdin) && isTerminal(cmd.OutOrStdout()),
					Stdin:       stdin,
					// Stdout and Stderr are set once the launch is known, see
					// [runStreams.session].
					Forwarder:   append([]string{exe}, forwardArgs...),
					StopSignal:  stopSignal,
					StopGrace:   grace,
					SocketGrace: socketGrace,
				},
			}
			// The run holds the version's folder of its runtime until it ends.
			defer func() {
				if spec.installed != nil {
					spec.installed.Release()
				}
			}()
			switch {
			case spec.RunID == "" && key != nil:
				spec.RunID = key.key.RunID
			case spec.RunID == "" && code != nil:
				// The run's id is the run key's, known once the code is redeemed.
			case spec.RunID == "":
				spec.RunID = newRunID()
			}
			// The gateway is the node toward the server: it signs every request with the
			// access key. --local runs with the files alone. Its link is served in memory
			// alone, to the session in this process: no socket, which another process could
			// reach.
			gw := gateway.Config{Policy: pol, Version: builtForager(), QoryVersion: build().title(), RunDir: func(id string) string { return filepath.Join(spec.RunsDir, id) }, NoLinkSocket: true, Heartbeat: runHeartbeat}
			if id != nil {
				gw.Server = server
				gw.Server.AccessKey, gw.Server.InstanceID, gw.Server.InstanceName = id.key.key, id.instanceID, id.instanceName
			}
			selected := ""
			if pol != nil {
				selected = pol.Image
			}
			// A run given a run key or a run code, and a person's walled run, with no --home and
			// no harness.home, composes into a home for this run alone, so a second run of the
			// checkout leaves the first run's home as it is. The report stays per checkout, so a
			// module keeps its pin between runs. A run code's run id is known once the code is
			// redeemed, which moves the home there.
			runHome := ""
			homeGiven := h.home != "" || conf.Origin("harness.home") != config.Default
			perRun := !homeGiven && (remote || wallNamed(conf.Forager, o))
			if perRun && spec.RunID != "" {
				at = runHomeAt(at, spec.RunID)
				runHome = at.home
			}
			if err := enclose(&spec, conf.Forager, o, selected, remote || server != nil && !local, exe, at.root, at.home); err != nil {
				return err
			}
			maskVariables(spec.Variables.Run)
			maskVariables(spec.Variables.Machine)
			if spec.EngineProxy != nil {
				secretmask.Default().Add(spec.EngineProxy.Password)
			}
			// QORY_RUN_KEY is in the environment qory started with, which an unwalled agent
			// can read on macOS, and on Linux from the program that started qory, even once
			// qory unset it.
			if key != nil && key.inEnvironment() && spec.Wall == nil {
				return runKeyNeedsWall()
			}
			// A read-write mount of the home folder or the state directory stops the run
			// here, before a run code is redeemed or anything starts. The mounts added
			// later are read-only.
			if spec.Wall != nil {
				if err := reservedMounts(at.root, spec.Mounts); err != nil {
					return err
				}
				// A run with no run code can only write, so it works in a copy, which a
				// read-write mount would go around. A run code's access is known once the
				// harness is composed, see prepareLaunch.
				if code == nil {
					if err := writableMount(at.root, spec.Mounts, false); err != nil {
						return err
					}
				}
			}
			if spec.Wall != nil && h.home == "" {
				if err := userHome(at, conf); err != nil {
					return err
				}
			}
			if policyFile != "" {
				for _, m := range spec.Mounts {
					if abs, _ := filepath.Abs(policyFile); !m.ReadOnly && reallyWithin(m.Path, abs) {
						return input(fmt.Errorf("--policy %s is inside %s, which the container may write; keep it outside or mount that read-only", exports.Value(policyFile, false), exports.Value(m.Path, false)))
					}
				}
			}
			// user is absolute or empty: config.UserDir refuses a relative one.
			foragerDir := user
			if err := makeRunsDir(state, spec.RunsDir); err != nil {
				return err
			}
			// The folders that killed runs left in qory's temporary folder go.
			runtemp.Sweep(time.Now())
			// A home that is not for this run alone, a person's .qory/harness or one that --home
			// or harness.home sets, is held for the run's life: a second run's compose would
			// replace it, and its end would delete this run's copy of inputs.json. The lock is
			// taken before a run code is redeemed, which a second run could not take back, and
			// let go after every other cleanup. A run code's run id is written into it once
			// known.
			var homeLock *foragerdir.Lock
			if !perRun {
				if homeLock, err = lockHomeAt(at, spec.RunID); err != nil {
					return err
				}
				defer homeLock.Release()
			}
			// A walled run that holds its home writes its id beside the lock, and removes it
			// as it ends: an id found here is of a run that was killed, whose containers
			// and networks go before this run starts any.
			left := leftRunOf(homeLock, at.home)
			left.reap(ctx, leftReaper(spec.Wall, conf.Forager), machine, func(line string) { fmt.Fprintln(stderr, "qory run:", line) })
			defer left.forget()
			left.note(spec.RunID, spec.Wall != nil)
			// A run from a run code takes its harness, runtime, compose flags, inputs and
			// time limit from the documents of the answer to the code.
			var fromCode *codeRun
			var in string
			if code != nil {
				var documents json.RawMessage
				if key, documents, err = code.redeem(ctx, conf.Forager.InstanceNameOrDefault(), stderr); err != nil {
					return err
				}
				secretmask.Default().Add(key.value)
				if spec.RunID == "" {
					spec.RunID = key.key.RunID
					homeLock.SetText(homeLockText(spec.RunID))
					left.note(spec.RunID, spec.Wall != nil)
				}
				var doc contracts.Documents
				// Documents that qory reads but refuses open the run, which closes before its
				// first session, see [codeRun.refused].
				doc, err = codeDocumentsOf(documents)
				refused := err
				if !errors.As(err, new(*refusedDocuments)) {
					refused = nil
					if err != nil {
						return err
					}
				}
				if fromCode, err = codeRunOf(doc); err != nil {
					return err
				}
				fromCode.refused = cmp.Or(refused, fromCode.refused)
				// A run with no --run-id has no home for its run until the code's run id is
				// known, so it takes that home here, and its mount moves with it.
				if perRun && runHome == "" {
					shared := at.home
					at = runHomeAt(at, spec.RunID)
					runHome = at.home
					moveMount(spec.Mounts, shared, at.home)
				}
				if err := fromCode.apply(cmd); err != nil {
					return err
				}
				if spec.Wall != nil {
					if err := fromCode.reportExposed(at.home, at.report, spec.given); err != nil {
						return err
					}
				}
				runtime = fromCode.runtime
				// A run whose harness is hidden composes a home with no link, which Forager
				// reads to mask the harness's text in the session's log and events.
				composing.hidden, spec.HarnessHidden = fromCode.hidden, fromCode.hidden
				composing.fromCode = true
				timeout = fromCode.sessionLimit()
				var remove func()
				in, remove, err = fromCode.inputsDir()
				defer remove()
				if err != nil {
					return inputsNotWritten(err)
				}
				if spec.Wall != nil {
					spec.Mounts = append(spec.Mounts, wall.Mount{Path: in, ReadOnly: true})
				}
			} else if key != nil {
				// A run with a run key and no run code has no documents, so its inputs.json
				// has the member qory alone, written once the harness is composed.
				var remove func()
				in, remove, err = fromCode.inputsDir()
				defer remove()
				if err != nil {
					return keyedError(nil, inputsNotWritten(err))
				}
				if spec.Wall != nil {
					spec.Mounts = append(spec.Mounts, wall.Mount{Path: in, ReadOnly: true})
				}
			}
			walled := spec.Wall != nil
			// laterSessions is whether a session can follow session 1 in a run from a run code: a
			// run whose documents set shared_run, or a walled Codex run, whose session that pauses
			// for its model key goes on in a new session, see nextKey. A run with no run code has
			// keyedLater.
			laterSessions := fromCode != nil && (fromCode.shared || walled && fromCode.runtime == codex.Runtime)
			runLock, err := startRun(machine, spec.RunID, walled, id)
			if err != nil {
				return err
			}
			defer runLock.Release()
			// What the session keeps open until the run is over, such as the agent's
			// environment folder, is let go in the reverse order.
			var cleanups []func()
			defer func() {
				for i := len(cleanups) - 1; i >= 0; i-- {
					cleanups[i]()
				}
			}()
			// A machine with its own access key and gateway.server.via registers the run
			// itself, through via, and runs it through the gateway that the run key points
			// to, as a run its starter registered does. The run key it keeps beside
			// forager.yaml goes once nothing of the run is left to send.
			kept := runsThroughVia(conf.Forager, id)
			said := func(line string) { fmt.Fprintln(stderr, "qory run:", line) }
			switch {
			case kept:
				if key, err = registerThroughVia(ctx, conf.Forager, id, spec.RunID, named, about, stderr); err != nil {
					return err
				}
				secretmask.Default().Add(key.value)
				// The server accepted the run.
				keep.keep(said)
				remote = true
				spec.Labels, spec.About = nil, nil
			case id != nil:
				gw.Discovered = discovered(machine, id, "run", stderr)
			}
			apiary := ""
			if server != nil {
				apiary = server.URL
			}
			wallEnv := runWallEnv{setupContainer: func() bool { return spec.setupContainer }, fromApiary: remote || id != nil}
			if conf.Forager != nil && conf.Forager.Wall != nil {
				wallEnv.file, wallEnv.names = conf.Forager.File, conf.Forager.Wall.Env
			}
			spec.OnVariables = unusedEnv(stderr, apiary, wallEnv)
			if !kept && keep != nil {
				// Forager resolves the session's variables once the gateway's join answer
				// came, and the gateway answers the run once the server accepted the run's
				// registration.
				unused := spec.OnVariables
				spec.OnVariables = func(a session.Applied) {
					unused(a)
					keep.keep(said)
				}
			}
			if r := conf.Forager; r != nil && !remote {
				gw.LockMemory, gw.RunLimits, gw.StackHosts, gw.MaskShapes = r.LockMemory, gatewayRunLimits(r), r.StackHosts, r.MaskShapes
				e := expansion(r, pol, server != nil && !local, at.root, cwd, spec.Mounts)
				var err error
				if gw.Credentials, err = machineCredentials(ctx, r, e, "run", stderr); err != nil {
					return err
				}
				maskCredentials(gw.Credentials)
				if gw.Tools, err = machineTools(r, e.Workspace); err != nil {
					return err
				}
			}
			// The files the settings name are known once the integrations are described.
			runner, named := runnerFiles(conf.Forager)
			files := settingFiles(conf.Forager)
			// The engine proxy file contains the password of the engine's proxy setting: a
			// place of the run's that covers it stops the run, as one of Forager's files.
			if r := conf.Forager; r != nil && r.Wall != nil && r.Wall.EngineProxyFile != "" {
				files = append(files, r.Wall.EngineProxyFile)
			}
			own := foragerFiles(foragerDir, state, spec.RunsDir, append(files, runner...), named)
			spec.ForagerFiles = own.files
			record := filepath.Join(spec.RunsDir, spec.RunID)
			u := ui.New(streams.errOut)
			// Forager's lines that say what qory's own line says of the run's end are held
			// back until qory knows whether it says it.
			lines := runLines(func(line string) { fmt.Fprintln(stderr, "qory run:", line) }, spec.RunID)
			spec.Report = lines.line
			// The run opens at its gateway first, then the harness is composed, then the
			// session joins, and the run closes with qory's outcome.
			var g *gateway.Gateway
			if remote {
				// The gateway that the run key points to: the session reaches it over TLS and
				// sends the run key on every request, once the connection is bound to the key
				// in the run key.
				spec.Gateway = key.remoteGateway()
				fmt.Fprintln(stderr, throughGatewayLine(key, spec.RunID))
				if fromCode != nil {
					fmt.Fprintln(stderr, fromCode.startLine(spec.RunID))
				}
			} else {
				// One gateway for the run, on this machine: the session speaks to it over
				// its local link, in this process's memory.
				gw.Report = lines.line
				var startErr error
				if g, startErr = startGateway(ctx, gw); startErr != nil {
					lines.done(nil)
					return explain(startErr, id)
				}
				defer g.Close(ctx)
				spec.Gateway = session.LocalGateway(g.LocalLink())
			}
			// closeGateway has the run's gateway deliver the run's last events, before qory
			// says how the run ended, and before qory exits.
			var delivery gateway.Delivery
			closeGateway := func() {
				if g == nil {
					return
				}
				var closeErr error
				if delivery, closeErr = g.Close(ctx); closeErr != nil {
					gw.Report(closeErr.Error())
				}
			}
			// failed says the error of a run that did not open, or whose session did not
			// start, and returns it.
			failed := func(err error) error {
				lines.done(nil)
				// A run id another run of this checkout has: refused before this run made
				// anything, so the folder of that id is the other run's, and goes unnamed.
				if reused := runIDReused(err, record, spec.RunID); reused != nil {
					return reused
				}
				// A --run-id that is not the run key's: the session refuses it, in its own
				// words, before anything starts, and the mistake is in the input.
				if remote && runID != "" && runID != key.key.RunID {
					return input(err)
				}
				if m := mountRefused(err, passed{foragerDir: foragerDir, stateDir: state, spec: &spec, root: at.root, own: own}); m != nil {
					err = m
				} else if used := runIDUsed(err, spec.RunID); used != nil {
					err = used
				} else if store := trustStoreRefused(err); store != nil {
					err = store
				} else {
					err = explain(err, id)
				}
				return withRecord(streams.errOut, err, record)
			}
			// A walled run checks each POST of its run API from behind the wall, see
			// [runPushChecks], when its composed home has push checks, and, with a run API,
			// when it is a dispatched run or another rule needs the check: the call of
			// [runPushChecks.set] before the setup lists them. A person's run through via has
			// a run key, but it is not dispatched: no rule refuses a POST before its inputs.
			checks := &runPushChecks{report: said, fromCode: code != nil, dispatched: dispatched}
			// The open starts the wall's relay, so a walled run that [oneUser] stops opens with
			// no container. It writes its machine step, if it has one, and closes before any
			// other step, with the error's end code.
			var userErr error
			if walled {
				if userErr = oneUser(spec.Wall, code != nil); userErr != nil {
					spec.Wall = noContainers{spec.Wall}
				}
			}
			// A run whose documents have a build that this machine's settings cannot run
			// opens with no container too, and closes machine_setup_invalid.
			if userErr == nil {
				if userErr = fromCode.buildOn(conf.Forager, walled); userErr != nil && walled {
					spec.Wall = noContainers{spec.Wall}
				}
			}
			// building is the build of a run whose documents have one, nil for any other run:
			// the run opens in the image of wall.prebuild_image, which has nested Docker, and
			// switches to the image it builds, see [runBuild].
			var building *runBuild
			if userErr == nil && fromCode != nil && fromCode.build != nil {
				building = newRunBuild(fromCode, spec.RunID, state, user, conf.Forager.Wall, spec.Limits)
				spec.StartImage = building.startImage
			}
			run, err := openRun(ctx, spec.OpenSpec)
			if err != nil {
				closeGateway()
				if kept && nothingLeftToSend(record, nil) {
					dropKeptRunKey(spec.RunID, said)
				}
				return failed(err)
			}
			// findings is the run's link to the findings of its work item, nil for a run that
			// has none, see [newFindingsRun].
			findings := newFindingsRun(run, fromCode, spec.RunID, said)
			// fetches is whether the run fetches repositories before its session: its list,
			// see [codeRun.fetchList], has some, and the run does not clone its destinations in
			// the session instead, see [codeRun.clonesDestinations]. Each step that works on the
			// fetched repositories reads it.
			listed := fromCode.fetchList(run)
			fetches := listed.fetches() && !fromCode.clonesDestinations()
			// Only an open that went through makes the run's id this run's: before it, a folder
			// at runHome can be the home of another run that has this id.
			if runHome != "" {
				defer removeRunHome(runHome, said)
			}
			// The start of the machine comes first in the run's record, before the fetch.
			if machineSteps != "" {
				writeMachineStep(run, machineSteps, said)
			}
			// The run's setup, every step from its open to its agent's start, ends at
			// setupDeadline, [setupBound] after the open, and each step runs on setupCtx.
			// step is the step that runs, or ran last, which enter sets. Session 1's time limit
			// counts from the join, see [sessionDeadline].
			opened := time.Now()
			setupDeadline := opened.Add(setupBound)
			setupCtx, cancelSetup := context.WithDeadline(ctx, setupDeadline)
			defer func() { cancelSetup() }()
			var step prepStep
			// enter makes s the step that runs, unless setupCtx has ended: a step that ran on
			// past the limit, as a compose does, stays the step that the line names, and the
			// next step, which fails at once, does not take its place.
			enter := func(s prepStep) {
				if setupCtx.Err() == nil {
					step = s
				}
			}
			// beforeClose, when set, runs as the run closes, before the close, with the outcome
			// the run closes with: the abort of a merge of the base that is still in progress,
			// see [baseMerge.atClose], which can change it.
			var beforeClose func(*session.Outcome)
			// closeRunWith closes the run with out, and returns what the close came to, nil when
			// it failed, which Forager's line says, and the outcome it closed with: out, or
			// failed after an abort at the close that failed. fault, the module that wrote a
			// fault file that qory read, goes with the close when it is harness_invalid, and
			// outputs, the names of the outputs that failed qory's check, when it is
			// outputs_invalid. One close has one reason, so it never has both.
			closeRunWith := func(out session.Outcome, fault *contracts.RunFault, outputs []string) (*session.Closed, session.Outcome) {
				if beforeClose != nil {
					beforeClose(&out)
				}
				var closed *session.Closed
				var err error
				switch {
				case fault != nil && out.Reason == string(contracts.EndCodeHarnessInvalid):
					closed, err = run.CloseWithFault(ctx, out, session.Fault{Module: fault.Module, From: fault.From})
				case len(outputs) > 0 && out.Reason == string(contracts.EndCodeOutputsInvalid):
					closed, err = run.CloseWithOutputs(ctx, out, outputs)
				default:
					closed, err = run.Close(ctx, out)
				}
				if err != nil {
					lines.line(err.Error())
				}
				closeGateway()
				if kept && nothingLeftToSend(record, closed) {
					dropKeptRunKey(spec.RunID, said)
				}
				return closed, out
			}
			// closeRun is closeRunWith with no fault and with outputs.
			closeRun := func(out session.Outcome, outputs ...string) (*session.Closed, session.Outcome) {
				return closeRunWith(out, nil, outputs)
			}
			name := ""
			// copied is the copy that a walled run with no run code, or a read run with a setup,
			// works in, nil before it is made and for any other run.
			var copied *runCopy
			// prepareLaunch composes the harness into the home the session starts on and
			// makes the session's launch from it, writing the compose's lines to w;
			// freshHome is true for a walled run of a runtime that is a
			// [render.AgentHomer], whose agent starts on a new, empty configuration
			// directory.
			// readOnly and level are set once session 1's compose has the workflows: readOnly is
			// whether the run only reads the checkout, see [readsOnly], and level is the run's
			// level, the [accessOf] of session 1. reviewJoin is whether the session that joins next
			// is a review join, see [joinsAsReview]: it reads a read-only copy of the commit in
			// place of the checkout. reading is whether it is a reading session, see
			// [joinsReading], which reads the checkout itself, read-only. Neither has a push step,
			// and the session after it is back at the run's level. A reading session does not set
			// the run's level: until a session above read does, leveled is false, and level is the
			// documents' access, so the branch and the setup are those of a run that writes. Once
			// leveled, a later session never changes level.
			// atReview is whether the run starts at a review, see [startsAtReview]. Its first
			// compose prepares the run as one that starts at a reading session. Once the setup and
			// the steps are done, prepareLater prepares session 1 as the review join of a later
			// session.
			var readOnly, reviewJoin, reading, leveled, atReview bool
			var level string
			// answeredFirst is whether the answer before the first session changed the workflow,
			// runtime, settings, full suite or session_access of the documents, which session 1 composes again:
			// that workflow keeps the level of the documents' one, unless either is a reading
			// session, and its full_suite is the answer's.
			var answeredFirst bool
			// lastSuite is the suite of the last session of the run that ran one, or that qory
			// could not start: the suite result file's path, the commit the suite ran on and how it
			// ended. A session that ran no suite, or whose HEAD is the commit of the one before or
			// the commit it started at, keeps the one before. The suite belongs to a commit: a later
			// session that moved HEAD without a suite leaves it on an older commit than HEAD. The
			// after step of the next session runs no suite on the commit of the record. Only the
			// review join reads the record's file (qory.review_session.suite_result).
			var lastSuite *suiteRecord
			// lastStarts is the commit that the last session with a suite started at in each
			// suite's folder, see [suiteRun.started]: a review join of that commit with no suite
			// result reads no suite.
			var lastStarts map[string]string
			// heads is the commit that the next session starts from in each folder, see
			// [headsOf]: HEAD before qory's commits and merges since the session before that is
			// no reading session, nil before the first merge or session.
			var heads map[string]string
			// review is the plan of the review join that joins next, nil for any other session:
			// the fresh copy of the pushed commit, the round's reports folder and the files of
			// qory.review_session.
			var review *reviewJoinPlan
			// extensions is the composed harness report's extensions, which the suite's time limit
			// reads.
			var extensions map[string]any
			// commands are the commands of the checkout's qory.yaml, which the full suite runs,
			// and fetch the composed modules' fetch commands, which it runs between install and
			// test.
			var commands config.Commands
			var fetch []string
			// generatedFolders are the folder names the composed modules add to the generated
			// folders, which the copy of the run reads, see [runCopy.generatedFolders].
			var generatedFolders []string
			// planWorkflow is the run's workflow, and planType the plan type set in
			// workflows.<name>.plan for it, "" for none.
			var planWorkflow, planType string
			// sessionJudges is whether the session that prepareLaunch composed last judges the
			// work, see [workflowJudges]; a run with no run code has no verdict rule, also one
			// whose qory.workflow has judges false.
			sessionJudges := true
			// startSnapshot is the session's launch snapshot in the run directory, see
			// [startArtifacts], "" for a run with no inputs folder.
			var startSnapshot string
			// composedSessions are the rows of the report's sessions, see [report.Report.Sessions].
			var composedSessions []report.Session
			// pins are the composed stack's pins of the runtimes' versions, which the install
			// reads, and pinFile is the file in its fix line for a git base, see [composed].
			var pins map[string]stack.RuntimePin
			var pinFile string
			// link is the transcript link of a run whose agent starts on a fresh home, see
			// [transcriptLinkFor].
			var link transcriptLink
			var branch *preparation.WorkBranch
			// hookHead is the commit of the hooks' programs in every session, see [hookPin].
			var hookHead hookPin
			// laterAt is the commit and the private git source of the target's repository
			// that a later session of a shared run with no harness document composes from,
			// see [laterTarget].
			var laterAt laterTarget
			// outputs is what the push step stores a session's outputs from, nil for none, and
			// program the composed harness's submit program, nil for none.
			var outputs *runOutputs
			var program *submitProgram
			// walledFrom is what a walled run writes its home from, set by the compose, see
			// [walledHome].
			var walledFrom walledParts
			// limits are those of the session that joins next, for a runtime whose walled home has
			// them, see [guardRules]; nil for a session with none.
			var limits *sessionguard.Rules
			// hookHomes are the homes of the agent hooks of the session composed last, see
			// [buildHookHomes]; hookLaunchOf makes the launch of such a hook's session against
			// its home, set by prepareLaunch; sessionAgent is the member qory of the inputs.json
			// of the session that joined last, as writeSessionInputs wrote it, and sessionFresh
			// whether that session started on a fresh agent home.
			var hookHomes []hookHome
			// enrichNotes is the notes of the run's enrich hooks, which every inputs.json after
			// them lists, see [runNotes].
			enrichNotes := &runNotes{}
			var hookLaunchOf func(agent, home, reports string) (render.Launch, []string, error)
			var sessionAgent qoryInputs
			var sessionFresh bool
			// gitHooks is the copy of the checkout's .git/hooks that a walled run from a run code
			// takes before session 1's setup, see [takeGitHooks].
			var gitHooks *gitHooksCopy
			// serverNames are the names of the variables that the server set for the session that
			// joined last, which an agent hook's session does not get, see [serverVariableNames].
			var serverNames []string
			// stepsBefore is before_session of session 1's workflow, set by its compose, nil
			// when it declares none; snapshotPlans are the plan types of session 1's launch
			// snapshot. steps is the plan of the steps before session 1, see
			// [planSteps], nil before hostWork made it, stepResults the folder of the steps'
			// results, "" before stepsWork filled it, and stepsTook the time the steps took,
			// which session 1's time limit leaves out. unlocked is the acceptance criteria that
			// the run reads when stepsBefore has no steps to run, as the work item needs no
			// locked check, nil otherwise, see [planSteps].
			// stepsWorkflow is the workflow that declares stepsBefore: session 1's, or, in a run
			// that starts at a review after Verify, the one whose results the review reads.
			var stepsBefore *stack.BeforeSession
			var stepsWorkflow string
			var snapshotPlans []string
			var steps *stepsPlan
			var stepResults string
			// notMet is qory's judgement of the criteria from the steps' results, nil before
			// stepsWork made it, and shownNotMet the same with the points as a member reads
			// them, see [notMetCriteria].
			var notMet, shownNotMet map[string]string
			var stepsTook time.Duration
			var unlocked *criteriaVersion
			// laterSteps is whether the session that starts is a later session whose
			// workflow declares before_session and reads the results of the steps before
			// session 1, see [beforeSessionLater]. A review join gets them from its plan.
			var laterSteps bool
			// inputsPending is what qory adds to the session's inputs.json, and the stage's
			// outputs for outputs.json, set by prepareLaunch, which writeSessionInputs writes
			// with the session's start values.
			var inputsPending qoryInputs
			// startsRan is the records of the start hooks that session 1 ran for the workflows of
			// the run's stage, which a later session of one of them gets, see [openHooks].
			var startsRan stageStarts
			// previous is how the session before the next one ended, nil before session 2.
			var previous *previousSession
			// credentials is qory.credential_variables of the session that prepareLaunch
			// prepares, see [sessionCredentialVariables].
			var credentials []string
			// sessionReport is the report of the compose of the session that prepareLaunch
			// prepared last, which [readFault] maps the module of a fault file by.
			var sessionReport report.Report
			// promptStarted is the workflow the prompt of a run with no run code starts,
			// empty when it starts none.
			var promptStarted string
			// join is the spec of the session's join, after the image's switch, as
			// [session.Run.Inside] reads it.
			writeSessionInputs := func(join session.SessionSpec) error {
				// A person's run gets its inputs folder here, also one that registers itself
				// through gateway.server.via: only a run given a run key or a run code has one
				// from the start.
				if in == "" {
					dir, remove, err := fromCode.inputsDir()
					cleanups = append(cleanups, remove)
					if err != nil {
						return keyedError(fromCode, inputsNotWritten(err))
					}
					in = dir
				}
				// shapes are the key shapes that forager.yaml adds, which go to key-shapes.json
				// in the home.
				shapes := addedKeyShapes(conf.Forager)
				q := inputsPending
				// The run's id is the one the session gets as QORY_RUN_ID.
				q.RunID = spec.RunID
				q.SessionEnv = run.SessionEnvPath()
				q.StartCommits = startCommits(branch, cwd)
				q.Install = q.Commands.Install
				q.BranchBase = branchBase(branch)
				q.MergeStart, q.UnfinishedMergeCommits = mergeInputs(branch)
				q.RuntimeLimits = runtimeLimitsOf(inactivity, q.Runtime)
				q.PreviousSession = previous
				q.CredentialVariables = credentials
				if len(shapes) > 0 {
					q.KeyShapes = keyShapesFile
				}
				q.HookNotes = enrichNotes.entries()
				if fromCode != nil {
					// Session 1 reads each folder's extensions; a later session writes the same.
					if err := fromCode.readFolderExtensions(setupCtx, branch, cwd); err != nil {
						return err
					}
					q.ChangeRequests = changeRequestInputs(fromCode.changeRequests, branch, q.HarnessExtensions, q.Commands)
					q.Process, q.Trigger, q.StartedBy = fromCode.process, fromCode.trigger, fromCode.startedBy
				}
				// An error is a runtime list that this build of qory cannot read, as
				// [keptNames] returns it.
				names, err := agentVariables()
				if err != nil {
					return err
				}
				q.AgentVariables = names
				if startSnapshot != "" {
					q.StartArtifacts = filepath.Join(in, startArtifactsDir)
				}
				// The session reads its outbox and its repositories' folders as its wall shows
				// them, and the push checks read the paths on this machine. An error is the one
				// the join would return.
				agent := q
				if walled {
					inside, err := run.Inside(join)
					if err != nil {
						bound := at.root
						if copied != nil {
							bound = copied.dir.Work()
						}
						if m := mountRefused(err, passed{foragerDir: foragerDir, stateDir: state, spec: &spec, root: bound, own: own}); m != nil {
							return m
						}
						return err
					}
					// A session that binds the checkout sees it at at.root, the mount's path,
					// which Inside writes inside: cwd may reach it through a link. A review
					// join and a copy bind another folder.
					if copied == nil && bindsAt(join.Mounts, at.root) {
						agent.StartCommits = startCommits(branch, belowRoot(at.root, cwd))
					}
					agent = insideInputs(agent, inside)
				}
				sessionAgent = agent
				// The files that inputs.json lists are beside it before it lists them.
				if _, err := writeBeside(in, q, nil); err != nil {
					return keyedError(fromCode, inputsNotWritten(err))
				}
				file, data, outputs, raw, err := fromCode.writeInputs(in, agent, q)
				if err != nil {
					return keyedError(fromCode, inputsNotWritten(err))
				}
				// Every push check gets --inputs: the harness reads the repository's commands there.
				checks.setInputs(file, raw)
				// A home that is not this run's alone, from --home or harness.home, or an
				// unwalled run's .qory/harness, keeps no copy once the run is over: a folder
				// beside inputs.json that qory made goes also when a write into it fails, so
				// the next run there finds none.
				name, err := writeBeside(at.home, q, func(folder string) {
					if runHome == "" {
						copied := filepath.Join(at.home, folder)
						cleanups = append(cleanups, func() { removeFolderCopy(copied, said) })
					}
				})
				// The file of the key shapes goes before inputs.json, so that inputs.json never
				// names a file that is not there yet.
				if err == nil && len(shapes) > 0 {
					if err = writeKeyShapes(at.home, shapes); err != nil {
						name = keyShapesFile
					} else if runHome == "" {
						copied := filepath.Join(at.home, keyShapesFile)
						cleanups = append(cleanups, func() { removeInputsCopy(copied, said) })
					}
				}
				if err == nil {
					name, err = copyInputs(at.home, data, outputs)
				}
				if err != nil {
					if !dispatched {
						return personsInputsNotCopied(at.home, name, err)
					}
					return keyedError(fromCode, inputsNotCopied(at.home, name, err))
				}
				// A home that is not this run's alone, from --home or harness.home, or an
				// unwalled run's .qory/harness, keeps no file of the run once the run is over.
				if runHome == "" {
					for _, name := range []string{inputsFile, outputsFile} {
						copied := filepath.Join(at.home, name)
						cleanups = append(cleanups, func() { removeInputsCopy(copied, said) })
					}
				}
				return nil
			}
			prepareLaunch := func(stepCtx context.Context, w io.Writer, n int) (freshHome bool, err error) {
				// later is a session after the run's first, or the review that the run starts at,
				// once the run's first compose set atReview.
				later := n > 1 || atReview
				// A later session composes the home that the run made for itself for its runtime
				// alone; a home from --home or harness.home keeps every runtime's tree, so the
				// checkout's links into it still resolve after the run.
				composing.writable, composing.ctx, composing.alone = nil, stepCtx, later && runHome != ""
				// The report of a run of several sessions has each session's runtime and tier
				// map, which the compose writes with the rest of its report.
				composing.sessions = nil
				if laterSessions {
					composing.sessions = func(rep *report.Report) {
						rep.Sessions = append(slices.Clone(composedSessions), report.Session{Session: n, Runtime: runtime, Tiers: rep.Tiers})
						composedSessions = rep.Sessions
					}
				}
				for _, m := range spec.Mounts {
					if !m.ReadOnly {
						composing.writable = append(composing.writable, m.Path)
					}
				}
				// Hooks run only in a run from a run code. The homes of the session's agent
				// hooks lie beside its inputs folder.
				composing.hookHomes = nil
				if fromCode != nil {
					composing.hookHomes = &hookHomesOf{workflow: fromCode.workflow, under: filepath.Dir(in), number: n}
				}
				c, err := composeForRun(w, composing, at, runtime, dispatched, walled)
				if err != nil && composing.git != nil && composing.git.Named != nil {
					return false, namedComposeError(err, composing.git.Named)
				}
				if err != nil && composing.git != nil {
					return false, proxyComposeError(err, composing.git.Proxy, dispatched)
				}
				if err != nil {
					return false, err
				}
				hookHomes = c.hookHomes
				// The report on disk can be another run's by now, so the run reads what it composed.
				rep, harness, workflows := c.rep, c.harness, c.workflows
				sessionReport = rep
				if !later {
					composing.launched, composing.launchedConf = &rep, &c.conf
					// The build's seed step gets the variables the modules export, as the
					// sessions do.
					if building != nil {
						building.moduleEnv = moduleEnv(c.res, at.home)
					}
				}
				// A run from a run code reads the artifact types of a fetched process.yaml, which
				// the compose did not check.
				if fromCode != nil {
					err := checkFetchedProcess(c.res)
					if err != nil && composing.git != nil && composing.git.Named != nil {
						return false, namedComposeError(input(err), composing.git.Named)
					}
					// A shown harness's line starts and ends as a hidden one's does, see
					// [hiddenComposeError].
					if err != nil {
						return false, harnessStop(fromCode.phrase(), composeCause(err, error.Error), input(err))
					}
				}
				// types are the artifact types of the composed process.yaml, which outputs.json
				// and the submit step read; the send of each comes from the documents' deliver.
				types, _ := harnessTypes(rep)
				if err := fromCode.checkOutputTypes(types); err != nil {
					return false, err
				}
				extensions, commands, fetch, pins, pinFile = rep.Extensions, c.conf.Commands, c.res.Fetch, c.runtimes, c.pinFile
				generatedFolders = c.res.GeneratedFolders
				planWorkflow, planType = planOf(fromCode, workflows)
				var reviewLevel, reviewSteps string
				if !later && !answeredFirst && startsAtReview(fromCode, workflows) {
					if reviewLevel, reviewSteps, atReview, err = continuedReview(stepCtx, run, fromCode, workflows, harnessStage(rep, fromCode.process)); err != nil {
						return false, &runLineError{err}
					}
				}
				// A read run stays one: its later sessions that read are at the run's level.
				reading = !readOnly && (joinsReading(fromCode, workflows) || atReview && !later)
				reviewNext := later && (leveled || atReview) && fromCode != nil && joinsAsReview(workflows, fromCode.workflow, accessOf(fromCode, workflows), level)
				// A session gets a Docker daemon only when its workflow sets docker: true and
				// the session writes. Forager reads it from here on, the session's inputs too.
				spec.Docker = fromCode != nil && !readsOnly(fromCode, workflows) && (&stack.Stack{Workflows: workflows}).DockerOf(fromCode.workflow)
				if fromCode != nil {
					// The steps before a session run before session 1 alone, behind the docker
					// wall with the setup outside: anything else stops here, before the setup. A
					// later session whose workflow declares them reads the results of session 1's.
					if err := beforeSessionLater(workflows, fromCode.workflow, n, stepsRan{stepsBefore, stepResults, commitsOf(steps), unlocked != nil}, branch); err != nil {
						return false, err
					}
					laterSteps = later && unlocked == nil && workflows[fromCode.workflow].BeforeSession != nil && !reviewNext
					if !later {
						if stepsWorkflow = fromCode.workflow; atReview {
							stepsWorkflow = reviewSteps
						}
						if err := beforeSessionWall(&spec, workflows, stepsWorkflow, true); err != nil {
							return false, err
						}
						stepsBefore = workflows[stepsWorkflow].BeforeSession
						spec.unprivilegedSetup = stepsBefore != nil
					}
				}
				// Each session reads the artifacts of its launch, never a version that its agent
				// pushes later.
				plans := snapshotPlanTypes(workflows, planWorkflow, planType)
				if !later {
					snapshotPlans = plans
				}
				if dispatched && in != "" {
					if startSnapshot, err = launchSnapshot(stepCtx, run, in, plans, fromCode.writtenTypes()); err != nil {
						return false, err
					}
				}
				checks.setSession(planWorkflow, planType, startSnapshot)
				checks.setTypes(types)
				sessionJudges = fromCode == nil || workflowJudges(workflows, fromCode.workflow)
				var launch render.Launch
				if name, launch, err = resolveLaunch(rep, conf, runtime, at.home); err != nil {
					return false, err
				}
				renderer, err := render.Lookup(name)
				if err != nil {
					return false, input(err)
				}
				// The session's runtime is looked up before its inputs.json is written, which
				// lists the variables of its credentials: a later session writes it before
				// its spec gets the runtime.
				rt, err := catalog.Lookup(name, filepath.Join(user, DescriptorsDir))
				if err != nil {
					return false, input(err)
				}
				credentials = sessionCredentialVariables(rt, conf.Forager, run.SessionSecrets())
				// A dispatched run has no person who could start it with --wall none.
				if parts := c.checkoutOnly[name]; walled && !dispatched && len(parts) > 0 {
					first := ""
					switch {
					case homeGiven || links == config.LinksNone:
						first = textCheckoutOnlyNoLinks
					case links == "" && noLinksAtDefaultHome(at.root):
						first = textCheckoutOnlyCompose
					}
					fmt.Fprintln(w, "qory run:", first+checkoutOnlyLine(name, parts))
				}
				if dispatched {
					// inputs.json has the inputs of a run code, if any, and what qory adds, which the
					// report has. Session 1 writes it once the branch switch and the setup are
					// done, so its start commits are final; a later session starts at the last
					// pushed commits, so it writes it once its outbox is known.
					inputsPending = qoryInputs{HarnessExtensions: rep.Extensions, Commands: c.conf.Commands, Outputs: fromCode.outputs(types), Fetch: c.res.Fetch}
					if fromCode != nil {
						inputs := newWorkflowInputs(workflows, rep, fromCode.workflow)
						inputsPending.Workflow = &inputs
					}
					// A later session of a workflow with steps before it reads the results at
					// the path where session 1 read them, bound read-only.
					if laterSteps {
						inputsPending.StepResults = stepResults
					}
					if later {
						inputsPending.StartHooks = startsRan.inputs(fromCode.workflow)
					}
				}
				if fromCode != nil {
					if extra, err = fromCode.workflowArgs(name, rep, in, run.System()); err != nil {
						return false, err
					}
				}
				// The documents' deliver is the run's at level write, and a different one in the
				// harness gets a line.
				submitLevel := accessOf(fromCode, workflows)
				// Only a session at level write stores its outputs: a session at write-no-push or
				// read has no submit program and no outbox.
				outputs = nil
				if findings.active() {
					if err := findings.clearOpen(in); err != nil {
						return false, &runLineError{err}
					}
				}
				if submitLevel == stack.AccessWrite && fromCode.writes() && fromCode.snapshot != nil {
					// A session that writes starts with the open findings of its work item.
					if findings.active() {
						if err := findings.writeOpen(stepCtx, in, w); err != nil {
							return false, &runLineError{err}
						}
					}
					if branch != nil {
						// The outbox is in the checkout's .qory, which no commit has: a walled
						// session writes it through the checkout's mount. Its folder is in the
						// checkout's .git/info/exclude, which no commit has either, so a git add
						// -A or git commit -a of the agent leaves the outbox out.
						if err := render.Exclude(at.root, outboxExclude); err != nil {
							return false, err
						}
					}
					// Each session starts with an empty outbox: an output that a session before
					// left, such as one that failed, is never stored after this session.
					if err := clearOutbox(at.root, true); err != nil {
						return false, err
					}
					delivered, err := fromCode.deliveredTypes(types)
					if err != nil {
						return false, err
					}
					outputs = &runOutputs{root: at.root, stage: fromCode.snapshot.Outputs, types: delivered, target: fromCode.targetRef, noRepository: !listed.working()}
					inputsPending.Outbox = outboxPath(at.root)
				}
				// The composed harness's submit program runs on a run with neither a run code nor a
				// run key, on the person's machine and with the person's login of the forge's
				// command line. A run with a run code or a run key has none: it is a dispatched run,
				// and the forge's adapter opens the pull request from the stored pull-request output.
				// Everything of the local submit step follows from program: the outbox exclusion
				// and qory.outbox of the copy, copied.submits and submitLocal.
				if code == nil && key == nil && c.submitProgram != nil {
					program = &submitProgram{command: c.submitProgram.Command, limit: submitLimit}
				}
				// A person's run, with or without a submit program, also one that registers
				// itself through gateway.server.via, gets inputs.json with the member qory alone,
				// as a run with a run key does: a hook of the harness reads the run's id there.
				if !dispatched {
					inputsPending = qoryInputs{HarnessExtensions: rep.Extensions, Commands: c.conf.Commands, Fetch: c.res.Fetch}
				}
				// Every session's inputs.json has its runtime, its models and the folders of the
				// parsers and the grammars.
				inputsPending.Runtime, inputsPending.Model, inputsPending.ParsersPath, inputsPending.CodeGrammars = name, rep.Target.Model, parsersPath, codeGrammars
				if inputsPending.AgentModels, err = agentModels(c.res, renderer, rep.Target.Runtimes); err != nil {
					return false, input(err)
				}
				// A run with no run code gets qory.workflow when its prompt starts with the
				// command of a workflow in the composed table, read from extra, before a wall
				// rewrites the arguments. Behind a wall, its session gets a Docker daemon by that
				// workflow, as a run from a run code does; with no wall the agent has the
				// machine's Docker.
				if fromCode == nil {
					if workflow, ok := promptWorkflow(renderer, rep, workflows, extra); ok {
						inputs := newWorkflowInputs(workflows, rep, workflow)
						inputsPending.Workflow = &inputs
						promptStarted = workflow
						spec.Docker = walled && !workflowReadsOnly(workflows, workflow) && (&stack.Stack{Workflows: workflows}).DockerOf(workflow)
					}
				}
				// A review join writes its inputs.json once its copy exists, see
				// [reviewJoinPlan], after the setup container is removed.
				if dispatched && later && !reviewNext {
					if err := writeSessionInputs(spec.SessionSpec); err != nil {
						return false, err
					}
				}
				for _, line := range fromCode.deliverLines(rep, submitLevel) {
					fmt.Fprintln(w, "qory run:", line)
				}
				// A later session has the run's level, or it stops before it starts. A review join
				// and a reading session are the ones that have less: read, in a run above read. The
				// first session above read after reading sessions sets the run's level.
				reviewJoin, review = false, nil
				if later {
					got := accessOf(fromCode, workflows)
					if !leveled && got != stack.AccessRead {
						level, leveled = got, true
						if err := fromCode.writesOnWorkItem(level); err != nil {
							return false, &runLineError{err}
						}
					}
					switch {
					case reading:
					case verifiesAsReview(workflows, fromCode.workflow, got, level):
						// Reviewers that start in a session that writes the checkout would write
						// their reports where that session's agent can write, so no such session
						// starts.
						return false, &runLineError{&reasonError{code: string(contracts.EndCodeHarnessInvalid), text: fmt.Sprintf(textReviewersWrite, fromCode.workflow)}}
					case got == level && readsOnly(fromCode, workflows) == readOnly:
					case reviewNext:
						reviewJoin = true
					default:
						return false, &runLineError{&reasonError{code: string(contracts.EndCodeRunDocumentsInvalid), text: fmt.Sprintf(textWorkflowAccess, fromCode.workflow, got, level, codeUsed)}}
					}
				} else {
					if fromCode != nil && fromCode.refused != nil {
						return false, &runLineError{&reasonError{code: string(contracts.EndCodeRunDocumentsInvalid), text: fromCode.refused.Error()}}
					}
					// A run that only reads the checkout sees it read-only, or stops here, before
					// the image's fetch and the setup.
					got := accessOf(fromCode, workflows)
					if answeredFirst && leveled && !reading && (got != level || readsOnly(fromCode, workflows) != readOnly) {
						return false, &runLineError{&reasonError{code: string(contracts.EndCodeRunDocumentsInvalid), text: fmt.Sprintf(textWorkflowAccess, fromCode.workflow, got, level, codeUsed)}}
					}
					if leveled = !reading; leveled {
						level = got
					} else if level = fromCode.access; atReview {
						level = reviewLevel
					}
					readOnly = leveled && readsOnly(fromCode, workflows)
					if fromCode != nil && verifiesAsReview(workflows, fromCode.workflow, got, level) {
						return false, &runLineError{&reasonError{code: string(contracts.EndCodeHarnessInvalid), text: fmt.Sprintf(textReviewersWrite, fromCode.workflow)}}
					}
					// A run that writes is for a work item, or stops here too, with the workflow
					// of its first session above read.
					if leveled {
						if err := fromCode.writesOnWorkItem(level); err != nil {
							return false, &runLineError{err}
						}
					}
				}
				switch {
				case reviewJoin:
					// Session 1 made the checkout's mounts for a run that writes, so the checks of a
					// read run are made here. The setup's removal is in prepareLater, and the
					// join's read-only mounts and tools are in the join, see [reviewJoinSpec].
					if err := writableMount(at.root, spec.Mounts, true); err != nil {
						return false, err
					}
					if err := fromCode.readExposed(at.root, cwd, at.report); err != nil {
						return false, err
					}
					// The join reads a fresh copy of the commit in place of the checkout, with a
					// new reports folder: see [planReviewJoin], and [planVerifyReview] for a run
					// at write-no-push. The copy is made once the setup container is removed, in
					// prepareLater.
					setup := reviewJoinSetup{
						run: run, spec: &spec, workflow: fromCode.workflow, root: at.root, cwd: cwd, home: at.home,
						branch: branch, in: in, suite: lastSuite, starts: lastStarts, folderCommands: fromCode.folderCommands(), noTest: commands.Test == "", copied: copied != nil,
						number: n, runtime: name, descriptor: rt, findings: findings, res: c.res,
					}
					plan, err := (*reviewJoinPlan)(nil), error(nil)
					// The types have the send of the run documents, not of the harness's
					// process.yaml, which sends nothing on a run from a run code.
					if setup.types, err = fromCode.deliveredTypes(types); err != nil {
						return false, err
					}
					setup.target = fromCode.targetRef
					if level == stack.AccessWriteNoPush {
						setup.snapshot, setup.targetVersion = fromCode.snapshot, fromCode.target.Version
						setup.steps, setup.stepResults, setup.unlocked, setup.notMet = steps, stepResults, unlocked, notMet
						setup.fromChangeRequest = fromCode.fromChangeRequest()
						plan, err = planVerifyReview(stepCtx, setup)
					} else {
						plan, err = planReviewJoin(stepCtx, setup)
					}
					if err != nil {
						return false, &runLineError{err}
					}
					review = plan
					cleanups = append(cleanups, plan.remove)
				case reading:
					// The checks of a read run are made here, on the mounts of a run that writes. The
					// read-only checkout is in the join, see [readingJoinSpec].
					subject := startedRun
					if later {
						subject = startedSession
					}
					if _, err := readingJoinSpec(spec, at.root, fromCode.workflow, subject); err != nil {
						return false, err
					}
					if err := writableMount(at.root, spec.Mounts, true); err != nil {
						return false, err
					}
					// Session 1 checks the folders for the sessions that write them.
					if !later {
						if err := bindsReserved(textCodeWriteBindsReservedDetail, at.root, cwd, reserved); err != nil {
							return false, err
						}
					}
					if err := fromCode.readExposed(at.root, cwd, at.report); err != nil {
						return false, err
					}
				case later:
					// Session 1 made the checkout's mounts, and checked them.
				case readOnly:
					if err := readOnlyCheckout(&spec, at.root, fromCode.workflow, startedRun); err != nil {
						return false, err
					}
					// The checkout's mount is read-only by now, so any other mount that writes stops.
					if err := writableMount(at.root, spec.Mounts, true); err != nil {
						return false, err
					}
					// A run with no setup binds the checkout itself, see hostWork.
					if !fetches {
						if err := bindsReserved(textReadBindsReservedDetail, at.root, cwd, homeOrState); err != nil {
							return false, err
						}
					}
					if err := fromCode.readExposed(at.root, cwd, at.report); err != nil {
						return false, err
					}
				case fromCode != nil && !walled:
					// A run from a run code that may write stops here with no wall, before the
					// image's fetch and the setup: the agent would run as this machine's user.
					return false, writeNeedsWall(fromCode.workflow)
				case fromCode != nil:
					// A write run from a run code gets no copy: it binds the checkout itself.
					if err := bindsReserved(textCodeWriteBindsReservedDetail, at.root, cwd, reserved); err != nil {
						return false, err
					}
				}
				if dispatched {
					launch.Args = dispatchedArgs(renderer, launch.Args)
				}
				// A runtime's settings go to Forager as their JSON, which qory read from the
				// home itself, after the home's check: Forager reads no file of the home.
				launchArgs := append(append([]string{}, launch.Args...), extra...)
				// The review join reads the copy, not the checkout, and writes its reports
				// folder, with the settings of the runtime's review guard.
				var folders *reviewFolders
				if review != nil {
					guard, ok := render.ReviewGuard(renderer)
					if !ok {
						return false, noReviewGuard(name)
					}
					folders = &reviewFolders{inputs: filepath.Join(in, reviewInputsDir), reports: review.reports, read: review.readPlaces(), guard: guard}
				}
				// The session of a workflow that a before_session.pushed_by names writes the
				// locked checks, in every session of the run: its settings allow only its
				// commands, and the push check of its lock reads a clone of its commit.
				// shortcut: a review session keeps the settings of its guard; no
				// stack has one whose workflow a pushed_by names.
				var locks []string
				if fromCode != nil && folders == nil {
					locks = lockTypes(workflows, fromCode.workflow)
				}
				if len(locks) > 0 {
					if folders, err = checkWriterFoldersOf(renderer, name, locks, at.root, in, fromCode.workflow, readOnly || reading,
						requestFolderNames(fromCode.changeRequests)); err != nil {
						return false, err
					}
				}
				checks.setLocks(locks, branch, cwd)
				// Every session, a review session too, may push only the types that no
				// rule of the stack keeps from its workflow; a run with no run code has none. A
				// session below write may push no type that the run delivers.
				sessionWorkflow, deliver := "", []contracts.Deliver(nil)
				if fromCode != nil {
					sessionWorkflow, deliver = fromCode.workflow, fromCode.deliver
				}
				checks.setWithheld(workflows, sessionWorkflow, deliver, accessOf(fromCode, workflows) != stack.AccessWrite)
				// Each session gets its limits anew: a session of another kind keeps none.
				limits = nil
				if folders != nil && folders.limits().Home != nil {
					readRoot := at.root
					if review != nil {
						readRoot = review.copy.Commit()
					}
					if limits, err = guardRules(readRoot, at.home, *folders, c.walled.reviewers); err != nil {
						return false, err
					}
				}
				if s, ok := renderer.(render.SettingsInliner); ok {
					readRoot := ""
					if readOnly || reviewJoin || reading {
						readRoot = at.root
					}
					if review != nil {
						readRoot = review.copy.Commit()
					}
					if launchArgs, err = inlineSettings(s, launch.Args, extra, at.home, readRoot, folders, walled, c.res.ReadDeniedCommands...); err != nil {
						return false, err
					}
				}
				// A refusal of the arguments stops the run here, as a refusal of the
				// harness's settings stops the compose.
				if c, ok := renderer.(render.ArgsChecker); ok && !walled {
					if err := c.CheckArgs(launchArgs); err != nil {
						return false, err
					}
				}
				if walled {
					if launchArgs, err = walledArgs(renderer, launchArgs, at.home); err != nil {
						return false, err
					}
				}
				// A review join adds the arguments of its guard itself, see [readSessionSpec].
				if folders != nil && folders.writer != nil {
					launchArgs = folders.writer.guard.Args(launchArgs)
				}
				// A walled run given a run key takes the model's credential and a forge token
				// only through the gateway that its run key points to, so neither --env nor
				// wall.env passes them in.
				// An unwalled one, whose run key came by --run-key-fd, is as before.
				if dispatched && walled {
					var wallEnv []string
					if conf.Forager != nil && conf.Forager.Wall != nil {
						wallEnv = conf.Forager.Wall.Env
					}
					if err := modelCredentialPassed(rt, o.env, wallEnv); err != nil {
						return false, err
					}
				}
				spec.Runtime, spec.Command, spec.Args, spec.Declared, spec.Harness = rt, launch.Command, launchArgs, rep.Hosts(), harness
				// The build checks the image for the first session's runtime.
				if !later && building != nil {
					building.runtimes = []runtimelist.Runtime{buildRuntime(rt)}
				}
				spec.LaunchFixed, spec.LaunchDefaults, spec.HarnessHome = launch.Fixed, launch.Defaults, launch.HarnessHome
				// A later session on a runtime with no agent home has no transcript link.
				link = transcriptLink{}
				if h, ok := renderer.(render.AgentHomer); ok && walled {
					spec.LaunchFixed, freshHome = withAgentHome(spec.LaunchFixed, h.AgentHomeVariable()), true
					link = transcriptLinkFor(renderer, rt)
				}
				// The walled run of a [render.WalledPreparer] starts on the home that
				// walledHomeWork writes.
				if p, ok := walledPreparer(name, walled); ok {
					spec.LaunchFixed, spec.LaunchDefaults = withWalledHome(p, spec.LaunchFixed, spec.LaunchDefaults)
					walledFrom = c.walled
					if limits != nil {
						spec.LaunchFixed = append(spec.LaunchFixed, folders.limits().Home.GuardVariables()...)
						slices.Sort(spec.LaunchFixed)
					}
				}
				// The session of an agent hook after this session starts the hook's agent with the
				// hook's prompt, from the hook's home, with the settings of the runtime's review
				// guard, which let it write only reports, the hook's reports folder.
				hookLaunchOf = func(agent, home, reports string) (render.Launch, []string, error) {
					_, launch, err := resolveLaunch(rep, conf, name, home)
					if err != nil {
						return render.Launch{}, nil, err
					}
					starter, ok := renderer.(render.HookStarter)
					if !ok {
						return render.Launch{}, nil, fmt.Errorf(causeNoHookStart, runtimeTitle(renderer))
					}
					if dispatched {
						launch.Args = dispatchedArgs(renderer, launch.Args)
					}
					extra := starter.HookArgs(render.AddressOf(renderer)("agents", agent), hookPrompt, in)
					args := append(slices.Clone(launch.Args), extra...)
					if s, ok := renderer.(render.SettingsInliner); ok {
						guard, _ := render.ReviewGuard(renderer)
						if guard.Review == nil {
							return render.Launch{}, nil, noReviewGuard(name)
						}
						folders := &reviewFolders{inputs: in, reports: reports, guard: guard}
						if args, err = inlineSettings(s, launch.Args, extra, home, at.root, folders, walled); err != nil {
							return render.Launch{}, nil, err
						}
					}
					if walled {
						if args, err = walledArgs(renderer, args, home); err != nil {
							return render.Launch{}, nil, err
						}
					}
					return launch, args, nil
				}
				return freshHome, nil
			}
			// prepareSession makes the rest of the session's spec once its launch is made:
			// for a walled run the places the container may write.
			// sessionMounts are the mounts that prepareSession and walledHomeWork added for the
			// session that joins next, which a later session takes out again, and
			// onVariablesBase is spec's OnVariables before prepareSession wrapped it.
			var sessionMounts []wall.Mount
			var onVariablesBase func(session.Applied)
			based := false
			prepareSession := func(freshHome bool) error {
				if !based {
					onVariablesBase, based = spec.OnVariables, true
				}
				sessionFresh = freshHome
				if wrapsAgentEnv(freshHome, walled) {
					before := len(spec.Mounts)
					done, err := wrapAgentEnv(&spec, hasRunAPI(run), link, said)
					if err != nil {
						return err
					}
					cleanups = append(cleanups, done)
					sessionMounts = append(sessionMounts, spec.Mounts[before:]...)
				}
				// Forager ends the join before the runtime starts when it reads a file for
				// the run from any place the container may write, or reaches a mount or
				// workspace through a link inside one.
				if walled {
					spec.Written = writtenPlaces(at.root, spec.Mounts)
				}
				return nil
			}
			// hookSpecOf is the spec of the join of the agent hook whose home is home, after the
			// session that joined last, see [hookJoinSpec], with the agent-env wrap and the walled
			// home of a session of the runtime, and the writable mount of reports, the hook's
			// reports folder. number is the hook session's number, and limit its time limit. done
			// removes the folders it made.
			hookSpecOf := func(home hookHome, reports string, number int, limit time.Duration) (session.SessionSpec, func(), error) {
				var dones []func()
				done := func() {
					for _, d := range slices.Backward(dones) {
						d()
					}
				}
				launch, args, err := hookLaunchOf(home.hook.Agent, home.dir, reports)
				if err != nil {
					return session.SessionSpec{}, done, err
				}
				s, err := hookJoinSpec(hookSpecParts{
					spec: spec, sessionMounts: sessionMounts, home: at.home, root: at.root, workflow: fromCode.workflow,
					runtime: name, launch: launch, args: args, onVariables: onVariablesBase, deny: serverNames,
				}, home, limit)
				if err != nil {
					return session.SessionSpec{}, done, err
				}
				if renderer, _ := render.Lookup(name); walled {
					if h, ok := renderer.(render.AgentHomer); ok {
						s.LaunchFixed = withAgentHome(s.LaunchFixed, h.AgentHomeVariable())
					}
				}
				if wrapsAgentEnv(sessionFresh, walled) {
					d, err := wrapAgentEnv(&s, hasRunAPI(run), link, said)
					if err != nil {
						return session.SessionSpec{}, done, err
					}
					dones = append(dones, d)
				}
				// The hook's walled home is new, beside the inputs folder, as its reports folder is.
				if p, ok := walledPreparer(name, walled); ok {
					s.LaunchFixed, s.LaunchDefaults = withWalledHome(p, s.LaunchFixed, s.LaunchDefaults)
					root := filepath.Join(filepath.Dir(in), fmt.Sprintf("hook-%s-%d", name, number))
					if err := os.Mkdir(root, 0o700); err != nil {
						return session.SessionSpec{}, done, err
					}
					dones = append(dones, func() {
						if _, err := removeWalledHome(p.Name(), root, said); err == nil {
							_ = os.Remove(root)
						}
					})
					mounts, err := walledHome(p, root, home.dir, at.root, s.Dir, s.Args, true, walledFrom, systemConfig(s.Runtime))
					if err != nil {
						return session.SessionSpec{}, done, err
					}
					s.Mounts = append(s.Mounts, mounts...)
				}
				s.Mounts = append(s.Mounts, wall.Mount{Path: reports})
				s.Written = writtenPlaces(at.root, s.Mounts)
				return s.SessionSpec, done, nil
			}
			// stopped reports whether qory run was stopped or its setup passed setupDeadline.
			stopped := func() bool {
				return ctx.Err() != nil || !time.Now().Before(setupDeadline)
			}
			// branch is the branch of the run's work item, set by hostWork, nil for none.
			// codeLine ends a line that stops a run from a run code with [codeUsed].
			codeLine := func(err error) error {
				if code != nil {
					return fmt.Errorf("%w%s", err, codeUsed)
				}
				return err
			}
			fromApiary := remote || server != nil && !local
			// keyedLater is whether a session can follow session 1 in a walled run with Qory
			// Apiary's run configuration and no run code: a run given a run key, a run through
			// via, and a person's run on a machine with an access key. A Codex session of such a
			// run that pauses for its model key goes on in a new session, see nextKey, on the
			// home that session 1 composed, see prepareLater.
			keyedLater := fromCode == nil && walled && fromApiary
			// makeCopy makes the copy of a walled run that may write, see [startCopy], within the
			// run's setup: the working folder's state is that of its commit at HEAD.
			makeCopy := func() error {
				enter(stepCopy)
				ref := ""
				if branch != nil {
					ref = branch.Ref
				}
				var err error
				if copied, err = startCopy(setupCtx, at.root, spec.RunID, ref, remote && !(fetches && listed.working()), state, spec.RunsDir); err != nil {
					return &runLineError{codeLine(err)}
				}
				// The run composed its harness before it makes the copy.
				copied.generatedFolders = generatedFolders
				cleanups = append(cleanups, func() { copied.done(said) })
				// .qory/artifacts is the store only outside a run from Qory Apiary.
				if !fromApiary {
					if err := copied.artifactsIn(setupCtx, said); err != nil {
						return &runLineError{codeLine(err)}
					}
				}
				return nil
			}
			// installWork installs the program of the session's runtime, see [installRuntime],
			// within the run's setup, writes its progress and the installed version to w, the
			// compose step's writer, and gives the session the install, see
			// [useInstalledRuntime]. Its error is the line that ends the compose step.
			// installed has the install of each runtime the run installed, nil for one with no
			// install: a later session of a runtime the run has installed takes that install.
			installed := map[string]*runtimeinstall.Installed{}
			installWork := func(stepCtx context.Context, w io.Writer) error {
				report := func(line string) { fmt.Fprintln(w, "qory run:", line) }
				if in, ok := installed[name]; ok {
					if in != nil {
						useInstalledRuntime(&spec, in)
					}
					return nil
				}
				if installs(name) {
					enter(stepInstall)
				}
				var machine runtimeinstall.Machine
				if code != nil {
					machine = code.machine
				}
				in, err := installRuntime(stepCtx, run, conf.Forager, machine, walled, walled || remote, name, pins[name], pinFile, state, report)
				if err != nil {
					return &runLineError{installError(err, dispatched, codeLine)}
				}
				if in != nil {
					report(installedLine(*in))
					useInstalledRuntime(&spec, in)
				} else if installStandIn != nil && name == claude.Runtime {
					stood, err := installStandIn(spec.Command)
					if err != nil {
						return &runLineError{codeLine(err)}
					}
					if stood != nil {
						useInstalledRuntime(&spec, stood)
					}
					in = stood
				}
				installed[name] = in
				return nil
			}
			// leaveOut moves setupDeadline on by the time since started, for a step that does
			// not count in the setup's limit: the steps before session 1, and the fetch and the
			// build of a run that builds its image.
			leaveOut := func(started time.Time) {
				cancelSetup()
				setupDeadline = setupDeadline.Add(time.Since(started))
				setupCtx, cancelSetup = context.WithDeadline(ctx, setupDeadline)
			}
			// buildWork runs the build of a run that builds its image, once the harness is
			// composed, see [runBuild.join]: the build join, dev.qory.run.built and the switch to
			// the built image. No setup container runs yet, and no host step is open: the setup
			// starts after the image's fetch, and the compose step has exited. The build has a
			// separate limit, [devimage.Limit], and does not count in the setup's.
			buildWork := func() error {
				enter(stepBuild)
				defer leaveOut(time.Now())
				// The build's lines are its program's output: they go to stderr, masked, never to
				// the status descriptor, as a hook's output does.
				return building.join(ctx, run, buildLog(streams.errOut), record)
			}
			// hostWork is the run's work on this machine before its session joins, in two
			// steps of the run's record: the fetch, when the run configuration lists
			// repositories, and the compose. When the run configuration lists repositories,
			// the run's host proxy opens, the run's repositories are fetched through it into
			// the working folder, under the run's policy and credentials, and it closes. The
			// compose of a run opened with a run key or a run code opens the run's stack
			// proxy, and fetches every git source of the harness through it, into the run's
			// cache: the base, its modules and the modules the checkout's file lists. So no
			// harness source is fetched with a credential of the run's work. A run whose
			// harness is hidden prints lines that show names in place of addresses. Once the
			// stack proxy closes, the compose step installs the session's runtime, see
			// [installWork], so the step's log has the install's lines and its error. Both
			// proxies close before the session joins; Join closes them too. A run not from Qory
			// Apiary opens neither, and composes with the person's git. A run from a
			// run code fetches its documents' target and read targets, never the run
			// configuration's list, and the target's repository at target_version when the
			// documents set one. A run of a work item at that
			// version reads the work item's branch first, unless it starts at the base, see
			// [codeRun.startsAtBase]: the fetch takes its commit, the
			// compose reads the target version, and the branch is checked out last, so no
			// file of the branch reaches the harness. A read run whose documents contain a
			// harness document and whose inputs list destinations, such as an Explore run,
			// fetches nothing here and reads no branch: the agent clones each destination it
			// needs with qory destination clone.
			hostWork := func() error {
				// Every run of a work item reads it at its start, with or without a repository,
				// and also when it clones its destinations in the session: the stage's outputs
				// come from it.
				enter(stepBranchRead)
				if err := fromCode.readWorkItem(ctx, run, setupDeadline); err != nil {
					return &runLineError{err}
				}
				// A run that builds its image fetches the head of its target's default branch for
				// the build in the same fetch step, after the run's repositories, also when it
				// fetches none of them.
				if fetches || building != nil {
					if fetches {
						var err error
						if branch, err = fromCode.readBranch(ctx, run, setupDeadline); err != nil {
							return &runLineError{err}
						}
						if branch != nil {
							cleanups = append(cleanups, branch.RemoveStartHistory)
						}
					}
					enter(stepFetch)
					// A fetch for the build past its limit ends the step cancelled, as a step past
					// the setup's limit does.
					past := false
					fetchStopped := func() bool { return past || stopped() }
					stepName := fetchStepNameOn(branch, fromCode.startsAtBase(), listed)
					if !fetches {
						stepName = building.fetchStepName()
					}
					err := inStep(run, streams.errOut, event.StepFetch, stepName, fetchStopped, func(w io.Writer) error {
						h, err := run.HostProxy()
						if err != nil {
							line := noHostProxy(err, dispatched, code != nil)
							// A run that builds its image fetches for the build through the host proxy.
							if building != nil {
								return &runLineError{&reasonError{code: string(contracts.EndCodeTargetFetchFailed), text: line.Error()}}
							}
							return &runLineError{line}
						}
						secretmask.Default().AddURLPassword(h.proxy.URL)
						h.proxy.Notice = proxygit.NewNotice(w)
						// The host proxy closes with the fetch, before the compose starts.
						defer h.close()
						if fetches {
							target := fromCode.fetchTarget()
							target.Branch = branch
							if _, err := preparation.RunAt(setupCtx, cwd, os.Environ(), runValues(run), target, h.proxy, w); err != nil {
								return &runLineError{err}
							}
							// A failed capture stops a later session alone, see [laterTarget.ready].
							laterAt.capture(setupCtx, fromCode, laterSessions, run, cwd, h.proxy, w)
						}
						if building == nil {
							return nil
						}
						enter(stepBuildFetch)
						defer leaveOut(time.Now())
						err = building.fetch(ctx, h, run.System(), w)
						var limit *buildPastLimit
						past = errors.As(err, &limit)
						return err
					})
					if err != nil {
						return err
					}
				}
				var freshHome bool
				enter(stepCompose)
				err := inStep(run, streams.errOut, event.StepCompose, composeStepName(runtime), stopped, func(w io.Writer) error {
					// The compose's stack proxy closes as compose returns, before the install opens
					// the host proxy.
					compose := func(w io.Writer) error {
						var n *source.Named
						if fromCode != nil {
							if err := fromCode.noHarness(at.root); err != nil {
								return err
							}
							if n = fromCode.named; n != nil {
								lines := &namedLines{w: w, n: n}
								defer lines.flush()
								w = lines
							}
						}
						if remote {
							harness := runHarness
							if fromCode != nil {
								harness = fromCode.phrase()
							}
							if fromCode != nil && fromCode.harness != nil {
								file, err := fromCode.writeHarness(run.Dir())
								if err != nil {
									return err
								}
								composing.file, composing.fromDocuments = file, true
							}
							s, err := run.StackProxy()
							if err != nil {
								return &runLineError{noStackProxy(harness, err, dispatched, code != nil)}
							}
							secretmask.Default().AddURLPassword(s.proxy.URL)
							defer s.close()
							composing.checkedAs = harness
							composing.git = proxyGit(s, w)
							if n != nil {
								composing.git = namedGit(s, w, n)
							}
							composing.cache = filepath.Join(run.Dir(), runSources)
						}
						// The compose checks the hooks' programs in the commit that every session's hooks
						// read them from, HEAD before the switch to the work branch, pinned here.
						if fromCode != nil {
							composing.hooksAt = hookHead.head(at.root)
						}
						var err error
						freshHome, err = prepareLaunch(setupCtx, w, 1)
						return err
					}
					if err := compose(w); err != nil {
						return err
					}
					// A run installs its runtime once the compose named it, and before
					// prepareSession wraps the session's command for the wall.
					return installWork(setupCtx, w)
				})
				if err != nil {
					return err
				}
				// The build join comes before anything that reads the run's image.
				if building != nil {
					if err := buildWork(); err != nil {
						return err
					}
				}
				// A home whose push checks qory cannot run stops the run here, before the
				// setup and the agent. The run's forwarder checks the POSTs from behind the
				// wall from here on: nothing behind the wall has run yet.
				if walled {
					enter(stepPushChecks)
					done, err := checks.load(setupCtx, run, at.home, spec.RunID, &spec, remote || server != nil && !local)
					if err != nil {
						return &runLineError{input(err)}
					}
					cleanups = append(cleanups, done)
					done, err = checks.loadScope(setupCtx, run, at.home, spec.RunID, &spec, canPush(fromCode, level, branch))
					cleanups = append(cleanups, done)
					if err != nil {
						return &runLineError{input(err)}
					}
					// A run from a run code with a session that does not judge limits the verdicts of
					// each session, and so does a run of several sessions: a later session may not
					// judge, see [runPushChecks.limitVerdicts].
					limits := fromCode != nil && hasRunAPI(run) && (fromCode.shared || !sessionJudges)
					if limits {
						checks.limitVerdicts()
					}
					// A harness whose types mark a member that qory fills gets the check in every
					// run with a run API: a session may not set that member in a push. So does a
					// run that keeps a type from some session, see [runPushChecks.withholds], and
					// a dispatched run, which stores nothing from behind the wall before session 1's
					// inputs, see [runPushChecks.runAPICheck]. A person's run through via is not
					// dispatched.
					if err := checks.set(run, limits || hasRunAPI(run) && (dispatched || checks.marksFill() || checks.withholds())); err != nil {
						return &runLineError{err}
					}
				}
				// Only the push step's commit uses the run number. level is set by the
				// compose, so the check comes here, before the session.
				if canPush(fromCode, level, branch) && fromCode.runNumber < 1 {
					return &runLineError{errors.New(textNoRunNumber)}
				}
				if err := prepareSession(freshHome); err != nil {
					return err
				}
				if branch != nil {
					enter(stepSwitch)
					// A person's branch that is behind its base is checked out only when the merge
					// before the first session follows, with the check of .qory after it:
					// beforeFirstSession merges on this same value.
					branch.MergesFirst = fromCode != nil && fromCode.shared && !fromCode.baseHeld && mergesBase(fromCode, branch)
					if err := preparation.Switch(setupCtx, cwd, os.Environ(), branch, stderr); err != nil {
						return &runLineError{err}
					}
					findings.begin(branch, canPush(fromCode, level, branch))
				}
				return nil
			}
			// afterSwitch is the rest of hostWork, after the request before the first session,
			// see beforeFirstSession, which may compose another workflow.
			afterSwitch := func() error {
				// The steps before session 1 read their manifest and copy the commits they run on
				// now, before the setup or a session can write a checkout's .git.
				if stepsBefore != nil {
					enter(stepStepSources)
					p, criteria, err := planSteps(setupCtx, stepsSetup{
						run: run, branch: branch, cwd: cwd, in: in, snapshot: startSnapshot,
						plans: snapshotPlans, written: fromCode.writtenTypes(), workflow: stepsWorkflow,
						before: *stepsBefore, runLimit: timeout, stderr: streams.errOut,
					})
					if err != nil {
						return &runLineError{err}
					}
					steps, unlocked = p, criteria
					if p != nil {
						cleanups = append(cleanups, p.removeClones)
					}
				}
				// A read run with no setup binds the person's checkout read-only. A setup can write
				// what it binds, the .git too, so a read run with one gets a copy. A write run from a
				// run code works in the checkout, and its push step pushes from there.
				if !walled || readOnly && !fetches || code != nil && !readOnly {
					return nil
				}
				if err := makeCopy(); err != nil {
					return err
				}
				copied.readOnly = readOnly
				if err := copied.bind(&spec, at, cwd); err != nil {
					return &runLineError{codeLine(err)}
				}
				if err := copied.recordLinks(); err != nil {
					return &runLineError{codeLine(err)}
				}
				// A local write run of a harness with a submit program (program is set for a run with
				// no run code and no run key) hands its text over in a file of the copy, which no
				// commit has: the copy's .qory stays out of the git session, and its folder out of a
				// git add -A of the agent.
				if program != nil && !readOnly && !copied.plain {
					if err := copied.dir.Exclude(outboxExclude); err != nil {
						return &runLineError{codeLine(err)}
					}
					// The copy has the commits of the checkout, and a commit can have a file in the
					// outbox. The session starts with no outbox, as a session of a run from a run
					// code does, so the submit step never reads a text that this session did not write.
					if err := clearOutbox(copied.dir.Work(), false); err != nil {
						return &runLineError{err}
					}
					inputsPending.Outbox = outboxPath(copied.dir.Work())
					copied.submits = true
				}
				return nil
			}
			// walledHomeWork writes the home of a walled session of p, see [walledHome],
			// within the run's setup, once hostWork has bound the checkout or its copy, and
			// mounts it. No call in it takes setupCtx: a write that passes setupDeadline runs
			// to its end, and the check after the steps names it. The home goes in the copy's
			// folder, <user cache>/qory/runs/<run id>, or, for a run with no copy, in a new
			// folder at that path. Both go when the run ends, as the copy does; the home goes
			// also when the copy stays.
			// walledRoot is the folder of the run's walled homes, "" until a session made it.
			// Each session of a [render.WalledPreparer] gets a new home there: prepareLater
			// removes the home of the session before.
			walledRoot := ""
			// walledHomeOf is the runtime of the home that walledHomeWork made last, and
			// walledMounts are that home's mounts.
			var walledHomeOf render.WalledPreparer
			var walledMounts []wall.Mount
			walledHomeWork := func(p render.WalledPreparer) error {
				enter(stepWalledHome)
				walledHomeOf = p
				checkout := at.root
				if copied != nil {
					checkout = copied.dir.Work()
				}
				switch {
				case walledRoot != "":
				case copied != nil:
					root := copied.dir.Root()
					walledRoot = root
					cleanups = append(cleanups, func() { _, _ = removeWalledHome(walledHomeOf.Name(), root, said) })
				default:
					d, err := runcopy.NewHome(spec.RunID, runtimeTitle(p), state, spec.RunsDir)
					if err != nil {
						return &runLineError{codeLine(err)}
					}
					cleanups = append(cleanups, func() {
						if err := d.Remove(); err != nil {
							said(removalLine(d.Root(), err))
						}
					})
					walledRoot = d.Root()
				}
				parts := walledFrom
				parts.limits = limits
				mounts, err := walledHome(p, walledRoot, at.home, checkout, spec.Dir, spec.Args, readOnly || reading, parts, systemConfig(spec.Runtime))
				if err != nil {
					return &runLineError{codeLine(err)}
				}
				spec.Mounts = append(spec.Mounts, mounts...)
				sessionMounts = append(sessionMounts, mounts...)
				walledMounts = mounts
				spec.Written = writtenPlaces(checkout, spec.Mounts)
				return nil
			}
			// setupWork runs the setup of a walled run whose run configuration lists
			// repositories, see [runSetup], within the run's setup. A setup command that
			// exits otherwise than 0 is the run's error line, and a mount refusal of the
			// setup container's places, or of the places SetupEnv checks, gets the line a
			// join's mount refusal gets.
			setupWork := func() error {
				enter(stepSetupCommands)
				err := runSetup(setupCtx, run, &spec, copied != nil && !copied.plain && !copied.readOnly, listed.setupValue())
				var exited *session.SetupError
				switch {
				case err == nil:
					return nil
				case errors.As(err, &exited):
					// Forager's setup step has the command's output.
					return steppedError{&runLineError{err}}
				}
				// The checkout's mount is the copy's by now.
				bound := at.root
				if copied != nil {
					bound = copied.dir.Work()
				}
				if m := mountRefused(err, passed{foragerDir: foragerDir, stateDir: state, spec: &spec, root: bound, own: own}); m != nil {
					return m
				}
				return err
			}
			// removeSetupWork removes the setup container of a read run, see [removeSetup],
			// within the run's setup. No host step is open: hostWork exited its steps,
			// and FetchImage and Setup write theirs. A call cut short by setupDeadline or a
			// signal ends as a setup cut short does: the switch after the preparation tests
			// both before the error.
			removeSetupWork := func() error {
				enter(stepSetupRemoval)
				return removeSetup(setupCtx, run)
			}
			// sessionCheckout is the checkout that session 1 gets: the run's copy, or the
			// working folder of a run with none, which for a run from a run code is the clone of
			// the dispatched run, never a person's checkout.
			sessionCheckout := func() string {
				if copied != nil {
					return copied.dir.Work()
				}
				return at.root
			}
			// stepsWork runs the steps before session 1, see [runPlannedSteps], once the setup
			// commands are done and beside the setup container, and gives the session their
			// results, read-only. The steps and the session share the run's one time limit,
			// counted from the first step: the steps end at it, or when qory run is stopped, and
			// the session gets what is left, see stepsTook. When nothing is left, it returns
			// [errStepsUsedTheLimit]. The time the steps take does not count in the setup's
			// limit, which moves on by it.
			stepsWork := func() error {
				started := time.Now()
				var stepsCtx context.Context
				var cancelSteps context.CancelFunc
				if timeout > 0 {
					stepsCtx, cancelSteps = context.WithDeadline(ctx, started.Add(timeout))
				} else {
					stepsCtx, cancelSteps = context.WithCancel(ctx)
				}
				defer cancelSteps()
				folder, err := runPlannedSteps(stepsCtx, steps, run, &spec, 1, said)
				leaveOut(started)
				if err != nil {
					// shortcut: a wall failure in a step container that Forager wrote also gets the
					// stop step, a second failed step; mark it as in the step if a run shows one.
					return &runLineError{err}
				}
				// The folder and its files are read-only: the removal makes them writable first.
				cleanups = append(cleanups, func() { _ = runcopy.RemoveFolder(folder) })
				stepsTook = stepsSince(started)
				if timeout > 0 && stepsTook >= timeout {
					return errStepsUsedTheLimit
				}
				// Whole seconds, so the session's limit reads as 2h36m48s; with less than a
				// second left, the session keeps it.
				if up := (stepsTook + time.Second - 1).Truncate(time.Second); timeout <= 0 || up < timeout {
					stepsTook = up
				}
				stepResults = folder
				// qory judges the criteria from both passes here, outside every session, and
				// keeps the judgement in this process for the check of each verification and
				// for the review after Verify.
				notMet, shownNotMet = notMetCriteria(folder, steps.manifest)
				checks.setNotMet(notMet)
				inputsPending.StepResults = folder
				m := stepsMount(folder)
				spec.Mounts = append(spec.Mounts, m)
				sessionMounts = append(sessionMounts, m)
				return nil
			}
			// imageWork fetches the image of a walled run, see [fetchImage], within the
			// run's setup, once the harness is composed and before the setup commands, so
			// they and the join start from the image the step fetched. With an engine
			// proxy, the step holds the engine lock, which it waits for within the run's
			// setup too: see [withEngineLock].
			imageWork := func() error {
				enter(stepImage)
				return withEngineLock(setupCtx, spec.engineProxyFile, code != nil, func() error {
					// Forager's image step has the fetch's failure.
					// shortcut: the few errors of FetchImage before its step starts count as in
					// the step and get no stop step; mark them apart if a run shows one.
					if err := fetchImage(setupCtx, run, spec.EngineProxy, code != nil); err != nil {
						return steppedError{err}
					}
					return nil
				})
			}
			// recordSetupWork records what the setup left changed, within the run's setup:
			// in the copy, so the git session leaves it out, see [runCopy.recordSetup], or in the
			// working folder of a run with no copy, so the push step leaves it out, see
			// [preparation.RecordSetup].
			recordSetupWork := func() error {
				enter(stepSetupRecord)
				if copied == nil {
					if err := preparation.RecordSetup(setupCtx, cwd, os.Environ(), branch); err != nil {
						return &runLineError{err}
					}
					return nil
				}
				if err := copied.recordSetup(setupCtx, run, &spec); err != nil {
					return &runLineError{codeLine(err)}
				}
				return nil
			}
			// noJoin closes a run whose session n does not join because of prepErr, an error of
			// the steps before the join, and returns qory run's error: failed with no_session, or
			// with the reason a [*reasonError] sets, or the end code of prepErr, see [endCodeOf].
			// A later session's steps, and the next-session request before them, end the run this
			// way too. The fix lines of a [*runLineError] that ended no step go into a failed step
			// before the close, see [stopStep], as well as to stderr.
			// shortcut: a stop after a session, such as postBases or a session number that does
			// not match, is named for session n, the next one, also in a run of one session; name
			// it for the session that ended if a run shows the name misleads.
			noJoin := func(prepErr error, n int) error {
				out := session.Outcome{State: event.StateFailed, ExitCode: -1}
				var ended *reasonError
				if errors.As(prepErr, &ended) {
					out.Reason = ended.code
				} else {
					out.Reason = string(endCodeOf(prepErr))
				}
				var line *runLineError
				var fixes []string
				if errors.As(prepErr, &line) {
					fixes = toolFixes(record, prepErr)
					if fixes == nil {
						fixes = []string{line.Error()}
					}
					stopStep(run, n, prepErr, fixes)
				}
				closeRun(out)
				lines.done(nil)
				if line != nil {
					for _, fix := range fixes {
						said(fix)
					}
					if recorded(record) {
						said("the record is in " + record)
					}
					return reported(prepErr)
				}
				if errors.Is(prepErr, ErrReported) {
					said("the record is in " + record)
					return prepErr
				}
				return withRecord(streams.errOut, prepErr, record)
			}
			// stoppedBeforeJoin closes a run that a stop ended before session n joined:
			// cancelled with interrupted, exit 1, also between two sessions.
			stoppedBeforeJoin := func(n int) error {
				closeRun(session.Outcome{State: event.StateCancelled, Reason: event.ReasonInterrupted, ExitCode: -1})
				lines.done(nil)
				line := cancelledBeforeJoin(got(), name)
				if n > 1 {
					line = cancelledBeforeSession(got(), n)
				}
				u.Fail(errors.New(line))
				said("the record is in " + record)
				return reported(&exitError{code: 1})
			}
			// setupTimedOut closes a run whose steps before a session passed setupDeadline. It
			// ends as a session at its time limit does: cancelled with timeout, exit 124.
			setupTimedOut := func() error {
				closeRun(session.Outcome{State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: exitTimeout})
				lines.done(nil)
				u.Fail(codeLine(setupPassed(step, name, setupBound, dispatched)))
				said("the record is in " + record)
				return reported(&exitError{code: exitTimeout})
			}
			// buildTimedOut closes a run whose fetch or build for its image, e, passed that
			// part's limit, as a setup past its limit ends: cancelled with timeout, exit 124.
			buildTimedOut := func(e *buildPastLimit) error {
				closeRun(session.Outcome{State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: exitTimeout})
				lines.done(nil)
				u.Fail(codeLine(buildPastLimitLine(e, name, dispatched)))
				said("the record is in " + record)
				return reported(&exitError{code: exitTimeout})
			}
			// stepsTimedOut closes a run whose steps before session 1 used its whole time limit,
			// as a session at its time limit ends: cancelled with timeout, exit 124.
			stepsTimedOut := func() error {
				closeRun(session.Outcome{State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: exitTimeout})
				lines.done(nil)
				u.Fail(fmt.Errorf(textStepsUsedTheLimit, limitText(timeout)))
				said("the record is in " + record)
				return reported(&exitError{code: exitTimeout})
			}
			// number is the number the gateway gives the session that joins next, set by the
			// session loop.
			var number int
			// hooksOf opens the hooks of session n, see [openHooks]. A run with no run code
			// has none.
			hooksOf := func(n int) (*sessionHooks, error) {
				if fromCode == nil {
					return nil, nil
				}
				enrichNotes.under = filepath.Dir(in)
				// Session 1 runs the start hooks of the workflows of the run's stage too.
				var stage []string
				if n == 1 && composing.launched != nil {
					stage = harnessStage(*composing.launched, fromCode.process)
				}
				// The hooks at session 1's start end at the setup's limit, as its other steps do.
				return openHooks(setupCtx, hookSetup{
					run: run, spec: &spec, runID: spec.RunID, walled: walled, home: at.home, checkout: at.root,
					workflow: fromCode.workflow, number: n, commit: hookHead.head(at.root), stderr: streams.errOut, said: said,
					starting: func() { enter(stepStartHooks) }, again: again, findings: findings, judges: sessionJudges && !reviewJoin,
					reviewJoin: reviewJoin, stage: stage, ran: &startsRan,
					agents: &hookAgents{
						homes: hookHomes, next: &number, route: route, checks: checks, under: filepath.Dir(in), gitHooks: gitHooks,
						inputs: func(home hookHome, report, notes, previous string) error {
							return fromCode.writeHookInputs(home, sessionAgent, report, notes, previous, enrichNotes.entries(), addedKeyShapes(conf.Forager))
						},
						spec: hookSpecOf,
						join: func(ctx context.Context, s session.SessionSpec) (*session.Result, error) {
							return joinSession(run, ctx, s)
						},
					},
					notes: enrichNotes,
				})
			}
			// firstHooks is the hooks of session 1. The hooks at its start run after the fetch of
			// the run's image, which their containers start from, and before the setup commands,
			// so no process of the setup runs beside them.
			var firstHooks *sessionHooks
			// A run in which later sessions can follow shares the memo of session 1's compose with
			// the composes of its later sessions, sealed once session 1's is done.
			if laterSessions {
				composing.memo = source.NewMemo()
			}
			// prepareLater makes the spec of session n, a later session, once fromCode has the
			// session's next-session answer, or after a pause, see nextKey, also in a run with
			// no run code, which keeps the composed harness, see keyedLater: it takes out
			// the mounts and the wrap of the session before, composes the harness for the
			// session's runtime and model settings, in a compose step, installs the runtime when
			// the run has not installed it yet, follows the push checks of the new home, and
			// wraps the session's command again. The compose reads the run's cache at the commits
			// of session 1's compose: Forager closed the stack proxy at the run's first join, and
			// the sealed memo fetches nothing, see [source.Memo.Seal]. A run whose documents
			// contain no harness document composed the checkout's file for session 1, which the
			// branch may have changed since, so a later session composes the file and its path
			// modules from a copy of the commit that session 1 composed, see [laterTarget]; a
			// run with no such copy stops here. The steps before a later session
			// have the setup's limit, setupBound, from their start, as session 1's have from the
			// run's open: setupCtx and setupDeadline are the later session's from here on.
			// Session 1 comes here when the answer before it sets another workflow than the
			// documents' one, see beforeFirstSession: its steps keep session 1's limit, and the
			// steps after hostWork write its walled home.
			prepareLater := func(n int) error {
				if n > 1 {
					cancelSetup()
					setupDeadline = time.Now().Add(setupBound)
					setupCtx, cancelSetup = context.WithDeadline(ctx, setupDeadline)
				}
				laterCtx := setupCtx
				// A later session of a run with no run code, see keyedLater, composes no harness:
				// the harness does not change within a run, and the stack proxy closed at the first
				// join. It keeps session 1's home, install and wrap, and gets a new walled home, its
				// inputs.json again, the push checks of the home and, with a submit program, an
				// empty outbox, so only the last session's fault file counts.
				if fromCode == nil {
					fromSession := func(m wall.Mount) bool { return slices.Contains(walledMounts, m) }
					spec.Mounts = slices.DeleteFunc(spec.Mounts, fromSession)
					sessionMounts = slices.DeleteFunc(sessionMounts, fromSession)
					if walledRoot != "" {
						if stayed, err := removeWalledHome(walledHomeOf.Name(), walledRoot, func(string) {}); err != nil {
							return &runLineError{errors.New(removalLine(stayed, err))}
						}
					}
					for _, f := range []string{filepath.Join(in, inputsFile), filepath.Join(at.home, inputsFile), filepath.Join(in, outputsFile), filepath.Join(at.home, outputsFile), filepath.Join(at.home, keyShapesFile)} {
						if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
							return &runLineError{keyedError(fromCode, inputsNotWritten(err))}
						}
					}
					if copied != nil && copied.submits {
						if err := clearOutbox(copied.dir.Work(), false); err != nil {
							return &runLineError{err}
						}
					}
					if p, ok := walledPreparer(name, walled); ok {
						if err := walledHomeWork(p); err != nil {
							return err
						}
					}
					if err := writeSessionInputs(spec.SessionSpec); err != nil {
						return err
					}
					enter(stepPushChecks)
					done, err := checks.next(laterCtx, run, at.home, spec.RunID, &spec, fromApiary)
					cleanups = append(cleanups, done)
					if err != nil {
						return &runLineError{input(err)}
					}
					done, err = checks.loadScope(laterCtx, run, at.home, spec.RunID, &spec, canPush(fromCode, level, branch))
					cleanups = append(cleanups, done)
					if err != nil {
						return &runLineError{input(err)}
					}
					return nil
				}
				if fromCode.harness == nil {
					if err := laterAt.ready(n); err != nil {
						return err
					}
				}
				runtime = fromCode.runtime
				fromCode.applyTo(&composing)
				spec.Mounts = slices.DeleteFunc(spec.Mounts, func(m wall.Mount) bool { return slices.Contains(sessionMounts, m) })
				sessionMounts = nil
				spec.OnVariables = onVariablesBase
				spec.installed, spec.RuntimeInstall = nil, nil
				// The walled home of an earlier session goes, with its sessions' files, before
				// the next join.
				if walledRoot != "" {
					if stayed, err := removeWalledHome(walledHomeOf.Name(), walledRoot, func(string) {}); err != nil {
						return laterHomeStop(walledHomeOf, n, stayed, err)
					}
				}
				// The session's inputs.json and outputs.json replace the ones before, in the
				// inputs folder and in the home, which qory wrote and the compose would find,
				// and so do the copies of the enrich hooks' notes.
				for _, f := range []string{filepath.Join(in, inputsFile), filepath.Join(at.home, inputsFile), filepath.Join(in, outputsFile), filepath.Join(at.home, outputsFile)} {
					if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
						return &runLineError{keyedError(fromCode, inputsNotWritten(err))}
					}
				}
				for _, dir := range []string{filepath.Join(in, hookNotesDir), filepath.Join(at.home, hookNotesDir), filepath.Join(in, startHooksDir), filepath.Join(at.home, startHooksDir)} {
					if err := os.RemoveAll(dir); err != nil {
						return &runLineError{keyedError(fromCode, inputsNotWritten(err))}
					}
				}
				// The files of a review join before are gone too, so a session never reads them,
				// and so is its copy. Its reports folder stays until the run ends; qory
				// reads no report from it.
				if err := os.RemoveAll(filepath.Join(in, reviewInputsDir)); err != nil {
					return &runLineError{keyedError(fromCode, inputsNotWritten(err))}
				}
				if review != nil {
					review.removeCopy()
				}
				var freshHome bool
				enter(stepCompose)
				cut := func() bool { return ctx.Err() != nil || laterCtx.Err() != nil }
				// The step installs no runtime that the run has installed.
				stepName := composeStepName(runtime)
				if _, ok := installed[runtime]; ok {
					stepName = textComposeStep
				}
				err := inStep(run, streams.errOut, event.StepCompose, stepName, cut, func(w io.Writer) error {
					// The compose's lines are all written as compose returns, before the install's.
					compose := func(w io.Writer) error {
						if n := fromCode.named; n != nil {
							lines := &namedLines{w: w, n: n}
							defer lines.flush()
							w = lines
						}
						if fromCode.harness == nil {
							root, err := laterAt.root(laterCtx, run, w)
							if err != nil {
								return err
							}
							// The copy is target_version, the commit of the hooks' programs, and session 1
							// checked them there, so the compose checks none again, see [composeOptions.root].
							composing.root, composing.hooksAt = root, ""
						} else {
							// The compose would check the hooks' programs in the commit that every
							// session's hooks read them from. It runs no git for them: the document is
							// in the run's folder, under qory's state directory, and a hook's run is a
							// path from there with no "..", so the compose refuses it as outside the
							// checkout first. A write run from a run code stops before session 1 when
							// its checkout holds the state directory, see [bindsReserved], and a read
							// run's sessions cannot write the checkout's .git.
							composing.hooksAt = hookHead.head(at.root)
							dir := filepath.Join(run.Dir(), fmt.Sprintf(laterHarnessDir, n))
							if err := os.Mkdir(dir, 0o700); err != nil {
								return fmt.Errorf("Check the run's folder.\n  qory run could not write the workspace's harness in %s: %w%s", exports.Value(run.Dir(), false), exports.HideError(err), codeUsed)
							}
							file, err := fromCode.writeHarness(dir)
							if err != nil {
								return err
							}
							composing.file, composing.fromDocuments = file, true
						}
						if composing.git != nil {
							composing.git = &source.Git{Named: composing.git.Named}
						}
						freshHome, err = prepareLaunch(laterCtx, w, n)
						return err
					}
					if err := compose(w); err != nil {
						return err
					}
					return installWork(laterCtx, w)
				})
				if err != nil {
					return err
				}
				// A later session of a workflow with steps before it gets the results of
				// session 1's steps at the path where that session read them, read-only.
				if laterSteps {
					m := stepsMount(stepResults)
					spec.Mounts = append(spec.Mounts, m)
					sessionMounts = append(sessionMounts, m)
				}
				// A review join and a later reading session reach no service or process that the
				// setup started, see [removeSetup]. The push step of the session before removed the
				// container of a run that pushes, so this call has nothing to remove for most runs.
				if reviewJoin || reading && n > 1 {
					if err := removeSetupWork(); err != nil {
						return err
					}
				}
				if reviewJoin {
					// With no process of the run left that writes the checkout, the copy of
					// the pushed commit is made, and inputs.json, which has its paths, is written. A
					// base that Qory Apiary stores comes first, since the copy step has no host proxy.
					if err := review.fetchBase(laterCtx, run, streams.errOut); err != nil {
						return &runLineError{err}
					}
					enter(stepReviewCopy)
					err := inStep(run, streams.errOut, event.StepCopy, textReviewCopyStep, cut, func(w io.Writer) error {
						return review.makeCopy(laterCtx, run, &spec, w)
					})
					if err != nil {
						return &runLineError{err}
					}
					r, err := review.inputs(laterCtx, in)
					if err != nil {
						return &runLineError{err}
					}
					inputsPending.ReviewSession = &r.ReviewSession
					// The review join after Verify reads the results of the steps before the
					// Verify session at the path that session read them at, see
					// [reviewJoinPlan.workspace].
					inputsPending.StepResults = review.stepResults
					if err := review.noteVerdict(laterCtx); err != nil {
						return &runLineError{err}
					}
					// The review join binds its working folder in place of the checkout, so
					// Inside reads the join's spec.
					join, err := reviewJoinSpec(spec, at.root, fromCode.workflow, name, review.workspace())
					if err != nil {
						return err
					}
					if err := writeSessionInputs(join); err != nil {
						return err
					}
				}
				if walled {
					enter(stepPushChecks)
					done, err := checks.next(laterCtx, run, at.home, spec.RunID, &spec, fromApiary)
					cleanups = append(cleanups, done)
					if err != nil {
						return &runLineError{input(err)}
					}
					done, err = checks.loadScope(laterCtx, run, at.home, spec.RunID, &spec, !reviewJoin && canPush(fromCode, level, branch))
					cleanups = append(cleanups, done)
					if err != nil {
						return &runLineError{input(err)}
					}
				}
				if err := prepareSession(freshHome); err != nil {
					return err
				}
				if p, ok := walledPreparer(name, walled); ok && (n > 1 || walledRoot != "") {
					if err := walledHomeWork(p); err != nil {
						return err
					}
				} else if walled {
					checkout := at.root
					if copied != nil {
						checkout = copied.dir.Work()
					}
					spec.Written = writtenPlaces(checkout, spec.Mounts)
				}
				// A review join that cannot be made stops the run here, before the join.
				if reviewJoin {
					_, err := reviewJoinSpec(spec, at.root, fromCode.workflow, name, review.workspace())
					return err
				}
				// The step results keep the rules that session 1's join checked, on this
				// session's final mounts.
				if laterSteps {
					root := sessionCheckout()
					if err := checkStepResults(stepResults, root, filepath.Join(checkout.QoryDir(root), artifactsDir), at.home, spec.Mounts, os.Geteuid()); err != nil {
						return &runLineError{codeLine(err)}
					}
				}
				return nil
			}
			// merges is the merge of the base into the run's work branch, see [baseMerge]; nil
			// for a run that merges none, see [mergesBase]. beforeFirstSession sets it.
			var merges *baseMerge
			// draftFacts is the draft's facts of the request after a session: none for a target
			// that is not a repository the run pushes.
			draftFacts := func() provisioner.DraftFacts {
				switch {
				case merges != nil:
					return merges.facts()
				case draftsRepository(fromCode, level, branch):
					return provisioner.DraftFacts{DraftVersion: branch.Repositories[0].Commit, ChangeRequests: folderFacts(branch, nil, true)}
				}
				return provisioner.DraftFacts{}
			}
			// returned returns the work item before session 1 with post, which sends the verdict, and
			// ends the run with [errNoSession]: it then sends the request after session 1, which
			// returns the work item. An answer that starts a session ends the run failed, with
			// [textNoReturn].
			returned := func(post func() error) error {
				if err := post(); err != nil {
					return err
				}
				if merges != nil {
					// The request before the first session had the merge.
					merges.clear()
				}
				a, endLine, err := askNextSession(ctx, run.NextSession, 1, session.Outcome{State: event.StateSucceeded}, draftFacts())
				switch {
				case err != nil:
					return &runLineError{err}
				case endLine != "":
					fmt.Fprintln(streams.errOut, endLine)
				case a.Next != contracts.NextSessionKindEnd:
					return &runLineError{reviewStop(textNoReturn, "")}
				}
				return errNoSession
			}
			// beforeFirstSession sends the request before the first session, session 0, of a run
			// whose documents set shared_run, once the work branch is checked out. A run that
			// merges the base merges it first, unless the documents set base_held. The merge
			// commit stays in the checkout, so the request has no merge, see [folderFact], unless
			// the run's sessions push nothing: mergeWork then tests it and pushes it, and the request
			// has it. The answer's base_held holds the merge after session 1. When the answer sets another
			// workflow than the documents' one, session 1 runs that workflow, composed as a later
			// session is. When it ends the run, it returns [errNoSession]. A request that fails
			// ends the run, with next_session_failed after a refusal or no answer.
			//
			// ranFirst is whether mergeWork ran the tests, for which it made the walled home and
			// fetched the image, which the steps after the request then have.
			var ranFirst bool
			// returnMerge returns the work item, once the request before the first session had its
			// answer, when the tests of mergeWork were red; nil for none.
			var returnMerge func() error
			// mergeWork tests qory's merge commit before the first session of a run whose sessions
			// push nothing, whatever full_suite says, and pushes it when they pass. A repository
			// with no test command has it pushed with no test. Red tests push nothing and set
			// returnMerge. Tests that could not run are the error. While a merge of a folder has
			// conflicts, it does not run: the merge of another folder stays in the checkout.
			mergeWork := func() error {
				prepared, err := merges.prepareMerge(setupCtx, fromCode.runNumber)
				if err != nil {
					return err
				}
				if err := fromCode.readFolderExtensions(setupCtx, branch, cwd); err != nil {
					return err
				}
				suites := openSuites(ctx, suiteSetup{findings: findings, branch: branch, run: run, spec: &spec, runID: spec.RunID, walled: walled, fullSuite: true, commands: commands, fetch: fetch, folderCommands: fromCode.folderCommands(), extensions: extensions, said: said, heads: heads})
				if suites != nil {
					ranFirst = true
					if p, ok := walledPreparer(name, walled); ok {
						if err := walledHomeWork(p); err != nil {
							return err
						}
					}
					if err := imageWork(); err != nil {
						return err
					}
					gitHooks = takeGitHooks(at.root, run.Dir())
					// The tests have a limit of their own, which does not count in the setup's.
					started := time.Now()
					spec.Stdout, spec.Stderr = streams.session()
					red, over, err := suites.before(ctx)
					leaveOut(started)
					switch {
					case err != nil:
						return err
					case over:
						return errNoSession
					case run.ContainerKept():
						return agentStopProof(true, true, "qory pushed nothing")
					case red:
						text := fmt.Sprintf(textMergeRed, merges.baseName())
						said(text + ".")
						returnMerge = func() error {
							if findings.active() {
								stage, err := findings.stageToReturn(ctx)
								if err != nil {
									return &runLineError{err}
								}
								if !stage.canReturn {
									return &runLineError{reviewStop(text, "")}
								}
							}
							return suites.returnBefore(ctx)
						}
						return nil
					}
					lastSuite = suites.kept(ctx, lastSuite)
				}
				var ended string
				tested := func(dir string) bool { return !suites.testsIn(dir) || suites.ranIn(dir) }
				if err := merges.pushMerge(setupCtx, prepared, tested, &ended); err != nil {
					return err
				}
				if ended != "" {
					fmt.Fprintln(streams.errOut, ended)
					return errNoSession
				}
				return nil
			}
			beforeFirstSession := func() error {
				if fromCode == nil || !fromCode.shared {
					return nil
				}
				var facts provisioner.DraftFacts
				if mergesBase(fromCode, branch) {
					merges = &baseMerge{run: run, stderr: streams.errOut, branch: branch, dir: cwd, held: fromCode.baseHeld}
					// A merge with conflicts that is still in progress when the run ends goes
					// before the close, even after a stop.
					beforeClose = func(out *session.Outcome) {
						abortCtx, cancel := pushContext(ctx, again, time.Time{}, pushTimes.limit, pushTimes.signal)
						defer cancel()
						merges.atClose(abortCtx, out)
					}
					if branch.MergesFirst {
						heads = headsOf(setupCtx, spec.Dir, branch)
						if err := merges.step(setupCtx, stopped); err != nil {
							return err
						}
						// Before qory pushes the merge: a person's branch that was behind its base
						// has the target version's .qory now, or the run stops.
						if err := preparation.CheckQory(setupCtx, cwd, os.Environ(), branch); err != nil {
							return &runLineError{err}
						}
						if merges.merged && !branch.MergeOpen() && !canPush(fromCode, level, branch) {
							if err := mergeWork(); err != nil {
								return err
							}
							findings.begin(branch, returnMerge == nil)
						} else {
							findings.begin(branch, canPush(fromCode, level, branch))
						}
						facts = merges.firstFacts()
					}
				}
				a, endLine, err := askNextSession(ctx, run.NextSession, 0, session.Outcome{}, facts)
				switch {
				case err != nil:
					return &runLineError{err}
				case endLine != "":
					fmt.Fprintln(streams.errOut, endLine)
					return errNoSession
				case a.Next == contracts.NextSessionKindEnd:
					said(textNoSession)
					return errNoSession
				}
				merges.reported()
				if returnMerge != nil {
					return returned(returnMerge)
				}
				if merges != nil {
					merges.held = a.BaseHeld
				}
				// Session 1 takes the answer's workflow, runtime, model key, inputs, time limit
				// and full suite, also when the workflow is the documents' one. It composes again
				// only when what the compose read changed: the workflow, the runtime, its
				// settings, the full suite or the session's access.
				workflow, runtime, settings, fullSuite, access := fromCode.workflow, fromCode.runtime, fromCode.settings, fromCode.fullSuite, fromCode.sessionAccess
				if err := fromCode.next(a); err != nil {
					return &runLineError{err}
				}
				timeout = fromCode.sessionLimit()
				if fromCode.workflow == workflow && fromCode.runtime == runtime && slices.Equal(fromCode.settings, settings) && fromCode.fullSuite == fullSuite && fromCode.sessionAccess == access {
					return nil
				}
				said(fmt.Sprintf(textLaterStarts, 1, fromCode.workflow, fromCode.runtime) + fromCode.processText())
				// The review that the run starts at is composed with the answer in reviewWork.
				if atReview = atReview && fromCode.workflow == workflow; atReview {
					return nil
				}
				// The compose of session 1 is done: the new one reads the run's cache alone.
				composedSessions = nil
				composing.memo.Seal()
				answeredFirst = true
				return prepareLater(1)
			}
			// failedChecksWork ends a run whose steps before session 1 failed on the change, see
			// [failedOnTheChange]: it posts the findings and the verdict, see returned. As after a
			// session, the setup container is removed before the request. When the work item cannot
			// return, it does nothing: the sessions start.
			failedChecksWork := func() error {
				if !fromCode.shared || !findings.active() {
					return nil
				}
				scenarios, failed := failedOnTheChange(stepResults, steps.manifest, notMet)
				if !failed {
					return nil
				}
				stage, err := findings.stageToReturn(ctx)
				if err != nil {
					return &runLineError{err}
				}
				if !stage.canReturn {
					return nil
				}
				said(textChecksFailed)
				if err := removeSetupWork(); err != nil {
					return err
				}
				return returned(func() error {
					if err := findings.returnFailed(ctx, stage, steps, stepResults, shownNotMet, scenarios); err != nil {
						return &runLineError{err}
					}
					return nil
				})
			}
			// reviewWork prepares the review that the run starts at as a later session, see
			// atReview, after the setup and the steps before session 1. The run pushed the
			// commit of each folder before it paused, and its suite ran then: the review reads
			// that commit as one of a session that made no commit, with no suite result.
			reviewWork := func() error {
				lastStarts = headsOf(setupCtx, cwd, branch)
				composedSessions = nil
				composing.memo.Seal()
				if err := prepareLater(1); err != nil {
					return err
				}
				var err error
				firstHooks, err = hooksOf(1)
				return err
			}
			// noSession closes a run whose request before the first session, or whose failed
			// checks, see failedChecksWork, got the end of the run: succeeded, with no session,
			// exit 0; failed, exit 1, when the abort at the close failed.
			noSession := func() error {
				_, closedAs := closeRun(session.Outcome{State: event.StateSucceeded})
				lines.done(nil)
				said("the record is in " + record)
				// An abort at the close that failed closed the run failed.
				if closedAs.ExitCode != 0 {
					return reported(&exitError{code: closedAs.ExitCode})
				}
				return nil
			}
			// A run stopped, or past setupDeadline, before its session joins prepares nothing
			// more.
			var prepErr error
			if ctx.Err() == nil && time.Now().Before(setupDeadline) {
				prepErr = userErr
				if prepErr == nil && walled && in != "" {
					prepErr = fromCode.inputsMounted(in, spec.given)
				}
				// A run that builds checks its image and its policy before it fetches anything.
				if prepErr == nil && building != nil {
					cleanups = append(cleanups, func() { building.remove(said) })
					prepErr = building.checkOpen(run, record)
				}
				if prepErr == nil {
					prepErr = hostWork()
				}
				if prepErr == nil {
					prepErr = beforeFirstSession()
				}
				// The switch left a check of .qory for after the merge: a run in which it did
				// not pass starts no session.
				if prepErr == nil && branch != nil {
					if err := branch.QoryUnchecked(); err != nil {
						prepErr = &runLineError{err}
					}
				}
				if prepErr == nil {
					prepErr = afterSwitch()
				}
				// mergeWork did the next three steps for its tests.
				if p, ok := walledPreparer(name, walled); ok && prepErr == nil && !ranFirst {
					prepErr = walledHomeWork(p)
				}
				if prepErr == nil && walled && !ranFirst {
					prepErr = imageWork()
				}
				// The copy of .git/hooks is the checkout's before any agent ran.
				if prepErr == nil && fromCode != nil && walled && !ranFirst {
					gitHooks = takeGitHooks(at.root, run.Dir())
				}
				if prepErr == nil && !atReview {
					firstHooks, prepErr = hooksOf(1)
				}
				if prepErr == nil && walled && fetches {
					prepErr = setupWork()
				}
				// The steps before the session run beside the setup container, which goes after
				// them, once, also in a read run; then the session's artifact folder is emptied.
				// A run from a run code is always from Qory Apiary, so the emptied folder holds
				// no person's artifacts to copy in again. With the manifest's start, the setup
				// container goes before the first step instead: Forager starts no app beside
				// it, since the app's pulls get the run's credentials.
				if prepErr == nil && steps != nil && steps.manifest.Start != nil {
					prepErr = removeSetupWork()
				}
				if prepErr == nil && steps != nil {
					prepErr = stepsWork()
				}
				if prepErr == nil && steps != nil && !atReview {
					prepErr = failedChecksWork()
				}
				if prepErr == nil && (readOnly || reading) && stepsBefore == nil {
					prepErr = removeSetupWork()
				}
				if prepErr == nil {
					prepErr = closeSetup(stepsBefore != nil, removeSetupWork, sessionCheckout())
				}
				if prepErr == nil && copied == nil && walled &&
					spec.setupWhere != config.SetupInside && canPush(fromCode, level, branch) {
					prepErr = recordSetupWork()
				}
				if prepErr == nil && copied != nil && !copied.plain && !copied.readOnly && fetches && spec.setupWhere != config.SetupInside {
					prepErr = recordSetupWork()
				}
				// After the setup, qory writes the session's inputs.json; a step that adds to
				// inputs.json goes before this one.
				switch {
				case prepErr != nil:
				case atReview:
					prepErr = reviewWork()
				default:
					prepErr = writeSessionInputs(spec.SessionSpec)
				}
				// The last check of the step results, on the session's final mounts. A review join
				// has its own, see [reviewJoinPlan.check].
				if prepErr == nil && stepResults != "" && !reviewJoin {
					root := sessionCheckout()
					if err := checkStepResults(stepResults, root, filepath.Join(checkout.QoryDir(root), artifactsDir), at.home, spec.Mounts, os.Geteuid()); err != nil {
						prepErr = &runLineError{codeLine(err)}
					}
				}
				if beforeJoin != nil {
					beforeJoin()
				}
			}
			composing.memo.Seal()
			// A session 1 that does not join keeps the records of the hooks at its start.
			if firstHooks != nil && (ctx.Err() != nil || !time.Now().Before(setupDeadline) || prepErr != nil) {
				firstHooks.write()
			}
			var (
				buildPast   *buildPastLimit
				buildClosed *buildRunClosed
			)
			switch {
			case ctx.Err() != nil:
				return stoppedBeforeJoin(1)
			case errors.Is(prepErr, errStepsUsedTheLimit):
				return stepsTimedOut()
			case errors.As(prepErr, &buildPast):
				return buildTimedOut(buildPast)
			case errors.As(prepErr, &buildClosed):
				// Qory Apiary closed the run during the build: the run ends as a
				// session's run that it closed does, with the build where the runtime would be.
				closeRun(sessionOutcome(buildClosed.res, nil))
				lines.done(func(kind int) bool { return kind == heldRunEnds })
				ended := runEnded(u, buildClosed.res, runEnd{runtime: "the build"})
				said("the record is in " + record)
				return ended
			case errors.Is(prepErr, errNoSession):
				return noSession()
			case !time.Now().Before(setupDeadline):
				return setupTimedOut()
			case prepErr != nil:
				return noJoin(prepErr, 1)
			}
			// Forager's session masks the runtime's output with the run's masker, on a
			// terminal and on pipes.
			spec.Stdout, spec.Stderr = streams.session()
			// joined is whether the join of a session of the run passed its checks. Past them the
			// agent may have run, and a join that returned an error has no result to show it. It
			// stays true for the later sessions: the copy has the work of each session before.
			joined := false
			markJoined := func() {
				onVariables := spec.OnVariables
				spec.OnVariables = func(a session.Applied) {
					joined = true
					serverNames = serverVariableNames(a)
					if onVariables != nil {
						onVariables(a)
					}
				}
			}
			markJoined()
			// number is the number the gateway gives the session that joins next: 1 for the
			// run's first join, one more after each join, an agent hook's too. The route serves that
			// number during the join. qory predicts it: Forager returns a session's number only
			// in its join's result, once the session ended. A session the gateway numbered
			// otherwise got 503 from the route for its requests, and in a shared run ends the run
			// failed right after its join, see [textSessionNumber].
			number = 1
			var res *session.Result
			var out session.Outcome
			var suiteErr, pushErr, sessionErr error
			// sessionFault is the fault file that the last session left, see [readFault].
			var sessionFault error
			// reviewFault is the fault of a review with a reviewer that left no valid report,
			// see [reportFault].
			var reviewFault error
			var ending pushEnding
			var returns, afterClose, returnFailed bool
			var backCtx context.Context
			// cancelBack ends the backCtx of the last pass: each pass ends the one before at its
			// start.
			cancelBack := func() {}
			defer func() { cancelBack() }()
			stopNow := func() stopRead { return stopRead{ctx.Err() != nil, again.Err() != nil, got()} }
			// laterErr is the error that ends the run between two sessions, nil when none did,
			// and laterTimedOut whether the steps before the next session passed setupDeadline.
			var laterErr error
			var laterTimedOut bool
			// pausedKeys is the names of the model keys whose Codex sessions paused in this run,
			// see nextKey.
			pausedKeys := map[string]bool{}
			// wentOn is whether the last session that ended went on with the next key in a run
			// whose work comes back from a copy, so no git session took that work yet, see
			// keyedLater.
			var wentOn bool
		sessions:
			for {
				// A pass that ends before its return context leaves nothing for the deferred call to
				// end: cancelBack ends each context once.
				cancelBack()
				cancelBack = func() {}
				if merges != nil {
					merges.clear()
				}
				// Forager's limit of the session is its time limit, less the time of the steps
				// before session 1, which share it: the setup's time, and the steps between two
				// sessions, are not in it.
				left := timeout - stepsTook
				stepsTook = 0
				spec.Timeout = 0
				if timeout > 0 {
					spec.Timeout = left
				}
				spec.Inactivity = inactivity
				spec.ModelProviderCredentialName = ""
				if fromCode != nil {
					spec.ModelProviderCredentialName = fromCode.modelCredential
				}
				// The programs of a later session's hooks are read from git before its join, see
				// [openHooks]; session 1's were read before its setup commands.
				hooks := firstHooks
				if number > 1 {
					if hooks, laterErr = hooksOf(number); laterErr != nil {
						break
					}
				}
				if heads == nil && branch != nil && fromCode != nil && fromCode.unfinishedHeld {
					heads = headsOf(ctx, spec.Dir, branch)
				}
				suites := openSuites(ctx, suiteSetup{findings: findings, judges: sessionJudges, branch: branch, run: run, spec: &spec, runID: spec.RunID, walled: walled, readOnly: readOnly || reviewJoin || reading, fullSuite: fullSuiteOf(fromCode), commands: commands, fetch: fetch, folderCommands: fromCode.folderCommands(), extensions: extensions, said: said, last: lastSuite, heads: heads, merges: merges.mergeCommits(), session: number, readsFault: outputs != nil || copied != nil && copied.submits})
				closeRoute := route.open(number)
				// The session's time limit counts from the agent's start, here, see [sessionDeadline].
				deadline := sessionDeadline(time.Now(), left)
				// A review join and a reading session get a read-only spec, and the session after
				// them gets spec again.
				joinSpec, joinErr := spec.SessionSpec, error(nil)
				if reading {
					joinSpec, joinErr = readingJoinSpec(spec, at.root, fromCode.workflow, startedSession)
				}
				if reviewJoin {
					joinSpec, joinErr = reviewJoinSpec(spec, at.root, fromCode.workflow, name, review.workspace())
					// The last checks, on the final bind list and the places the join may write.
					if joinErr == nil {
						joinErr = review.check(joinSpec, walledMounts)
					}
				}
				if limits != nil && joinErr == nil {
					joinSpec, joinErr = throughProof(joinSpec, name)
				}
				if joinErr == nil {
					func() {
						var reviewed *reviewedHead
						if reviewJoin {
							reviewed = review.reviewed()
						}
						findings.noteSession(ctx)
						// A push check of the session gets its workflow, and one between
						// sessions none.
						workflow := ""
						if fromCode != nil {
							workflow = fromCode.workflow
						}
						checks.joining(joinModeOf(sessionJudges, reviewJoin), reviewed, workflow)
						defer checks.joined()
						res, err = joinSession(run, ctx, joinSpec)
						docked := workflow
						if fromCode == nil {
							docked = promptStarted
						}
						if d := dockerRefused(err, docked, run.Image(), fromCode != nil); d != nil {
							err = d
						}
					}()
				} else {
					res, err = nil, joinErr
				}
				closeRoute()
				// From here on number is the session that joins next: an agent hook's session, see
				// [hookAgents], or the next session of the run.
				joinedAs := number
				number++
				// number is the prediction that the route served during the join; in a run in which
				// later sessions can follow, a session the gateway numbered otherwise ends the run
				// failed before an agent hook joins with the next prediction.
				if laterSessions && res != nil && res.Session != joinedAs {
					laterErr = &runLineError{fmt.Errorf(textSessionNumber, res.Session, joinedAs, codeUsed)}
					break
				}
				out = sessionOutcome(res, err)
				// A reading session makes no commit and runs no suite, so the next session starts
				// from the commits that the reading session had, and its suite runs on a commit that
				// qory made since the session before both.
				startedAt := heads
				if !reading || heads == nil {
					heads = headsOf(ctx, spec.Dir, branch)
				}
				// asked is how the session ended, as the next-session request sends it.
				asked := out
				var suiteLimit time.Time
				if timeout > 0 {
					suiteLimit = deadline
				}
				// The fault file of a session with an outbox is read once, as the session ends. With
				// one, neither the full suite nor the hooks at the session's end run, and the push
				// step, or the close of a local run, ends the run with it.
				sessionFault = nil
				if !reviewJoin && err == nil && res != nil && !res.RunClosed {
					switch {
					case outputs != nil:
						sessionFault = readFault(outputs.root, textFaultPushed, sessionReport)
					case copied != nil && copied.submits:
						sessionFault = readFault(copied.dir.Work(), textFaultLocal, sessionReport)
					}
				}
				// afterSession runs the full suite and the hooks at the session's end, on HEAD, and
				// reports whether the push follows. In a session that pushes it runs between the
				// merge of the base and the push, so they run on the commit that is pushed.
				//
				// The hooks run once the suite's result is posted, also after an error of the
				// suite, which stops no push, and write their records. After a session that did
				// not succeed they run only when the push step pushes its branch: that session
				// stores no version of its outputs. The push follows only when the checkout is as
				// before the hooks.
				var runOver bool
				afterSession := func(pushes bool) bool {
					if runOver = suites.runAfter(ctx, res, merges); runOver {
						return false
					}
					out, suiteErr = suites.after(ctx, again, suiteLimit, res, out)
					lastSuite = suites.kept(ctx, lastSuite)
					lastStarts = suites.started(lastStarts)
					// A suite that could not run ends the run as a fault file does.
					if errors.As(suiteErr, new(*harnessFault)) {
						sessionFault, suiteErr = suiteErr, nil
					} else {
						hookOut, hookErr := hooks.after(ctx, again, suiteLimit, out, pushes)
						if suiteErr == nil {
							out, suiteErr = hookOut, hookErr
						}
					}
					// An agent hook's join that failed closes the run failed, as a session's does, and a
					// hook's session that the gateway closed the run in, or that paused at the model key
					// limit, ends the run as that session ended: with neither, no push and no request
					// follow.
					if hookErr := hooks.joinError(); hookErr != nil {
						err, out = hookErr, sessionOutcome(nil, hookErr)
					}
					if ended := hooks.endedBy(); ended != nil {
						res, out = ended, sessionOutcome(ended, nil)
						asked = out
					}
					return err == nil && res != nil && !res.RunClosed && hooks.restored() && hooks.endedBy() == nil
				}
				pushes := !reviewJoin && !reading && keepsWork(fromCode, level, branch, outputs, res, err)
				// testsPush is whether the suite or the hooks run between the merge and the push. The
				// hooks of a run with no wall run nothing, and are read before the push.
				testsPush := pushes && walled && branch != nil && sessionFault == nil && (suites != nil || hooks.atEnd())
				switch {
				case sessionFault != nil:
					suites.clearAfterFault()
				case !testsPush:
					var keptOutputs *runOutputs
					if out.State == event.StateSucceeded {
						keptOutputs = outputs
					}
					pushes = afterSession(!reviewJoin && !reading && keepsWork(fromCode, level, branch, keptOutputs, res, err)) && pushes
				}
				if runOver {
					break
				}
				// The push step of a run with an agent session that may write, see
				// [keepsWork], comes before the close: Qory Apiary takes no version of a run that ended.
				// The step runs under [pushContext], since a stop has ended ctx or spent the time
				// limit. A failed step changes the close only of a session that succeeded. The stop
				// of a walled agent is proven: the join removes its container, and when it could
				// not, [openedRun.RemoveSetup] and the step's [openedRun.PushProxy] fail, so the step
				// runs no git. An unwalled agent's process leaves no proof that it stopped.
				//
				// A walled write run with no run code works in a copy, and the git session commits
				// and bundles the agent's work there, in a container qory starts, see
				// [runCopy.inContainer], once, after the run's last session: a session that goes on
				// with the next key leaves its work in the copy for the next, see nextKey. While the
				// run is open, the session runs here, in the copy step, once
				// [openedRun.RemoveSetup] removed the setup container and
				// [openedRun.ContainerKept] shows no container of the run left: a git session that
				// fails then changes the close of a session that succeeded, see
				// [pushEnding.copyOutcome]. After a join that returned an error once the agent may
				// have run, a run the gateway closed, or a copy step that did not start, it runs
				// after the close instead, with no step, see [runCopy.gitSessionAfterClose]. A
				// removal of the setup container that failed, or a container of the run kept, sets
				// [session.Closed.WallKept] in Forager: then no git session runs after the close,
				// and nothing comes back. A removal or a copy step that failed after a session that
				// succeeded closes the run as a copy step that did not start, and qory run exits
				// with 1. The work comes back after the close, under [returnContext]. A return that
				// fails after the close changes only qory run's exit status: only the close proves
				// that no container is left.
				//
				// nextKey is whether a walled Codex session that paused for its model key goes on
				// in a new session, on the key the gateway picks at the join: Codex's reasoning
				// is encrypted for one account, so the gateway cannot send it on with another key.
				// qory sends no next-session request for it: the new session gets the same inputs
				// and previous_session, and what is left of the time limit. A session that paused
				// on a key that paused a session of the run before, or whose key the record does
				// not have, ends the run. rest is the time left of the paused session's limit, as
				// the steps before the new session do not count in it. A run from a run code
				// decides after its push step; a run with no run code, see keyedLater, decides
				// here, since its git session runs once, after the last session.
				var nextKey bool
				var rest time.Duration
				goesOn := func() {
					rest = time.Until(deadline)
					if asked.State == event.StatePaused && walled && name == codex.Runtime &&
						res != nil && hooks.endedBy() == nil && !run.ContainerKept() && (timeout <= 0 || rest > 0) {
						if key := sessionModelKey(record, res.Session, spec.Runtime); key != "" && !pausedKeys[key] {
							pausedKeys[key], nextKey = true, true
						}
					}
				}
				if keyedLater && err == nil && res != nil && !res.RunClosed && suiteErr == nil && ctx.Err() == nil {
					goesOn()
				}
				ending = pushEnding{session: out, limit: timeout}
				returns = copied != nil && !copied.readOnly && (err == nil && res != nil || joined)
				if copied != nil {
					copied.cutBy = func() string { return ending.cutLine(stopNow(), returnAfterSignal) }
				}
				backCtx, cancelBack = returnContext(ctx, again, func(wait time.Duration) {
					if returns && again.Err() == nil {
						said(fmt.Sprintf(textCopyWaiting, got(), limitText(wait)))
					}
				})
				// afterClose is whether the git session runs after the close.
				afterClose = returns && !copied.plain && (err != nil || res == nil || res.RunClosed)
				// returnFailed is whether a part of the return failed before the close: qory run then
				// exits with 1 even when the work comes back.
				returnFailed = false
				wentOn = returns && !afterClose && nextKey
				if returns && !copied.plain && !afterClose && !nextKey {
					removeCtx, cancelRemove := context.WithTimeout(backCtx, removeSetupLimit)
					removeErr := run.RemoveSetup(removeCtx)
					cancelRemove()
					afterClose = removeErr != nil || run.ContainerKept()
					var stepErr error
					if !afterClose {
						stepErr, sessionErr = copied.gitSession(backCtx, run, &spec, streams.errOut)
						afterClose = stepErr != nil
					}
					switch {
					case removeErr != nil || stepErr != nil:
						// The run closes as after a copy step that did not start: failed, or
						// cancelled when a stop or the run's time limit ended the removal or the step.
						said(shownError(errors.Join(removeErr, stepErr)))
						returnFailed = true
						ending.settle(stopNow())
						ending.cut = backCtx.Err() != nil
						out = ending.copyOutcome(-1)
					case sessionErr != nil:
						ending.settle(stopNow())
						ending.cut = copied.cut
						out = ending.copyOutcome(copied.stepCode)
					}
				}
				var push *sessionPush
				if pushes {
					var limit time.Time
					if timeout > 0 {
						limit = deadline
					}
					push = &sessionPush{
						ctx: ctx, again: again, limit: limit, stopNow: stopNow,
						run: run, stderr: streams.errOut, branch: branch, dir: cwd, runID: spec.RunID,
						runNumber: fromCode.runNumber, agentStopped: walled, checks: checks,
						shared: fromCode.shared, outputs: outputs, fault: sessionFault, merge: merges,
						unfinishedHeld: fromCode.unfinishedHeld,
					}
					if testsPush {
						push.tests = func() (session.Outcome, error, bool) {
							follows := afterSession(true)
							return out, sessionFault, follows
						}
						if suites != nil {
							push.tested = suites.ranIn
						}
					}
					out, pushErr = pushAfterSession(push, &ending, out)
					if runOver {
						break
					}
					// The suite of the next session runs on the commits that this one left unpushed.
					if push.held {
						heads = startedAt
					}
					// The findings base moves with the work branch's base, see [preparation.MergeBase].
					if merges != nil && merges.result.State != "" {
						findings.begin(branch, true)
					}
				}
				// A run that sends its base posts it once its session ended, also when no step had a
				// finding to post: a later post of the run sends it no more, see
				// [findingsRun.postBases].
				if !reviewJoin && !reading && suiteErr == nil && pushErr == nil && findings.active() && err == nil && res != nil && !res.RunClosed && ctx.Err() == nil {
					if laterErr = findings.postBases(ctx, "the stage did not end"); laterErr != nil {
						laterErr = &runLineError{laterErr}
						break
					}
				}
				if laterSessions {
					goesOn()
				}
				// A run whose documents set shared_run sends the next-session request after a
				// session that joined, was not stopped and did not pause, once the session's
				// suite result is posted and its push step passed. Any other run has one session,
				// unless a session goes on with the next key.
				if (fromCode == nil || !fromCode.shared) && !nextKey || err != nil || res == nil || res.RunClosed || returns && !nextKey ||
					ctx.Err() != nil || asked.State == event.StatePaused && !nextKey || suiteErr != nil || pushErr != nil ||
					push != nil && push.ended != "" {
					break
				}
				// The findings of the session are posted before the next-session request, which
				// the verdict of a review round and the replies of a write session decide.
				switch {
				case reviewJoin && asked.State == event.StateSucceeded:
					laterErr = findings.finishReview(ctx, review, sessionReport)
					// A stop that landed by now ends the run as any stop between two sessions.
					if errors.As(laterErr, new(*harnessFault)) && ctx.Err() == nil {
						reviewFault, laterErr = laterErr, nil
						break sessions
					}
				case push != nil && findings.active() && asked.State == event.StateSucceeded:
					laterErr = findings.postReplies(ctx, stderr)
				}
				if laterErr != nil {
					laterErr = &runLineError{laterErr}
					break
				}
				// A review join and a reading session push nothing, so the merge of the base after
				// them runs here, in a run that pushes. The merge commit stays in the checkout until
				// a later push, see [baseMerge]. The merge runs under [pushContext], as the push
				// step after a session does.
				if (reviewJoin || reading) && merges != nil && !merges.held && canPush(fromCode, level, branch) {
					if laterErr = agentStopProof(walled, run.ContainerKept(), "qory merged nothing"); laterErr != nil {
						break
					}
					var limit time.Time
					if timeout > 0 {
						limit = deadline
					}
					laterErr = func() error {
						mergeCtx, cancel := pushContext(ctx, again, limit, pushTimes.limit, pushTimes.signal)
						defer cancel()
						before := merges.mergeCommits()
						if err := merges.step(mergeCtx, func() bool { return mergeCtx.Err() != nil }); err != nil {
							return err
						}
						if reading {
							merges.keepCommits(before)
						}
						if merges.result.State != "" {
							findings.begin(branch, true)
						}
						return nil
					}()
					if laterErr != nil {
						break
					}
				}
				// No process of the session may push once Qory Apiary hears that it ended: before
				// the request, the stop of a walled agent is proven, and a write run's setup
				// container is removed. The push step did both for a session that keeps work.
				if walled && push == nil {
					if laterErr = agentStopProof(true, run.ContainerKept(), fmt.Sprintf("session %d does not start", number)); laterErr != nil {
						break
					}
					if !readOnly {
						removeCtx, cancelRemove := context.WithTimeout(ctx, removeSetupLimit)
						removeErr := run.RemoveSetup(removeCtx)
						cancelRemove()
						// shortcut: a removal that failed in a step Forager wrote also gets the stop
						// step, a second failed step; mark it as in the step if a run shows one.
						switch {
						case removeErr != nil && fromCode == nil:
							// A run with no run code has no work item to take in again: its line is
							// the removal's error, as the copy step prints it.
							laterErr = &runLineError{errors.New(shownError(removeErr))}
							break sessions
						case removeErr != nil:
							laterErr = &runLineError{fmt.Errorf(textSetupBeforeNext, number, strings.TrimSuffix(shownError(removeErr), "."))}
							break sessions
						}
					}
				}
				if nextKey {
					said(fmt.Sprintf(textNextKey, res.Session, outcomeOf(asked.State, asked.Reason).reason, number))
				} else {
					a, endLine, nextErr := askNextSession(ctx, run.NextSession, res.Session, asked, draftFacts())
					switch {
					case nextErr != nil:
						laterErr = &runLineError{nextErr}
						break sessions
					case endLine != "":
						fmt.Fprintln(streams.errOut, endLine)
						break sessions
					case a.Next == contracts.NextSessionKindEnd:
						said(fmt.Sprintf(textLaterEnd, res.Session))
						break sessions
					}
					merges.reported()
					// The answer that starts a session decides the merge after it.
					if merges != nil {
						merges.held = a.BaseHeld
					}
					// A run with no wall has no proof that the session stopped, so no next session
					// starts; a walled run proved the stop before the request.
					if !walled {
						laterErr = agentStopProof(false, false, fmt.Sprintf("session %d does not start", number))
						break
					}
					previous = previousSessionOf(res, fromCode.workflow)
					if err := fromCode.next(a); err != nil {
						laterErr = &runLineError{err}
						break
					}
					// A session stopped at the inactivity limit is said here when a session follows
					// it, and in the run's last line otherwise, see [runEnded].
					if res.Inactive {
						said(inactiveLine(inactivity).Error())
					}
					said(fmt.Sprintf(textLaterStarts, number, fromCode.workflow, fromCode.runtime) + fromCode.processText())
				}
				laterErr = prepareLater(number)
				if laterErr == nil && beforeJoin != nil {
					beforeJoin()
				}
				// A stop during the steps before the session, or steps past their limit, start
				// no session, also when the steps passed, as for session 1.
				switch {
				case ctx.Err() != nil:
					laterErr = ctx.Err()
				case !time.Now().Before(setupDeadline):
					laterErr, laterTimedOut = context.DeadlineExceeded, true
				}
				if laterErr != nil {
					break
				}
				// The session after one that paused has rest, at least a second: stepsTook is the
				// time the paused session used, so timeout stays the limit that the run's end line
				// shows.
				if nextKey {
					if timeout > 0 {
						stepsTook = timeout - max(rest, time.Second)
					}
				} else {
					timeout = fromCode.sessionLimit()
				}
				markJoined()
			}
			// A run that ends after a session went on with the next key, before the next session
			// ended, keeps its copy: no git session took the work there.
			if wentOn && (laterErr != nil || laterTimedOut || !copied.plain) {
				copied.kept(said)
				returns = false
			}
			switch {
			case laterErr != nil && ctx.Err() != nil:
				return stoppedBeforeJoin(number)
			case laterTimedOut:
				return setupTimedOut()
			case laterErr != nil:
				return noJoin(laterErr, number)
			}
			// A local run whose harness left a fault file in the copy's outbox closes as
			// [faultOutcome] has it, and pushes and submits nothing. So does a review with
			// a reviewer that left no valid report: its session has no push step, so the step of
			// a stop has the fault's lines in the run's log, see [stopStep].
			fault := reviewFault
			if fault != nil {
				stopStep(run, number, fault, []string{fault.Error()})
			}
			if program != nil && copied != nil && copied.submits && !returnFailed && sessionErr == nil {
				fault = sessionFault
			}
			if fault != nil {
				out = faultOutcome(out)
			}
			// The close gets the module of a fault that the push step, the local run or the
			// review ended on, see [runFaultOf].
			closed, closedAs := closeRunWith(out, runFaultOf(pushErr, fault), failedOutputs(pushErr))
			// Nothing of the copy comes back when a process of the run could have written it past
			// its session's end: a close that failed may leave a container, and with WallKept
			// a container of the run could not be removed at some point of the run.
			trusted := closed != nil && !closed.WallKept
			artifactsBack := true
			if copied != nil && !copied.readOnly && trusted && !fromApiary {
				artifactsBack = copied.artifactsBack(backCtx, said)
			}
			if afterClose && trusted {
				sessionErr = copied.gitSessionAfterClose(backCtx, run, &spec, streams.errOut)
			}
			if err != nil {
				switch {
				case copied == nil || copied.readOnly:
				case closed != nil && closed.WallKept:
					said(copied.stopped(textCopyWallKept).Error())
				case !joined:
				case closed == nil:
					said(copied.stoppedBy("%s", err).Error())
				case sessionErr != nil:
					said(sessionErr.Error())
				default:
					copied.comeBack(backCtx, spec.RunID, said)
				}
				return failed(err)
			}
			defer fmt.Fprintln(stderr, "qory run: the record is in", record)
			end := runEnd{runtime: name, timeout: timeout, inactivity: inactivity}
			if res.Cancelled {
				// qory run's context had ended when the session saw the runtime exit: the
				// signal qory got stopped the run, and is named. A signal that came later,
				// as the run closed or the run's last events were delivered, did not end the
				// run.
				end.got = got()
			}
			switch {
			case res.RunClosed:
				// The session's result has the end the gateway closed the run with.
			case delivery.RunClosed:
				// The gateway qory run started recorded the run's end after its runtime exited.
				end.gateway = &gatewayEnd{state: delivery.State, reason: delivery.Reason, code: delivery.ClosedReason}
			case closed != nil && closed.RunClosed:
				// The gateway that the run key points to ended the run after its runtime exited.
				end.gateway = &gatewayEnd{state: closed.State, reason: closed.Reason, code: closed.ClosedReason}
			}
			lines.done(func(kind int) bool {
				switch kind {
				case heldUndelivered:
					return delivery.Undelivered > 0
				case heldLimit:
					return res.TimedOut && !res.RunClosed
				case heldRunEnds:
					return res.RunClosed || end.gateway != nil && end.saysOutcome(res)
				}
				return false
			})
			if delivery.Undelivered > 0 {
				u.Fail(fmt.Errorf("%d events did not reach the server; %s/undelivered contains them", delivery.Undelivered, ui.Short(res.Dir, at.root)))
			}
			ended := runEnded(u, res, end)
			if suiteErr != nil && ExitCode(ended) == 0 {
				ended = reported(suiteErr)
			}
			if fault != nil {
				said(fault.Error())
				if ExitCode(ended) == 0 {
					ended = reported(&exitError{code: 1})
				}
			}
			// An abort at the close that failed closed the run failed, so qory run fails too.
			if closedAs != out && ExitCode(ended) == 0 {
				ended = reported(&exitError{code: closedAs.ExitCode})
			}
			if pushErr != nil {
				return ending.ended(u, said, pushErr, branch, ended)
			}
			if !returns {
				return ended
			}
			back := false
			switch {
			case sessionErr != nil:
				said(sessionErr.Error())
			case closed == nil:
				// The close failed, so a container of the run may be left.
				copied.kept(said)
			case closed.WallKept:
				said(copied.stopped(textCopyWallKept).Error())
			default:
				back = copied.comeBack(backCtx, spec.RunID, said)
			}
			// A local run that came back whole submits, as a run from a run code does however its
			// session ended: it pushes its branches and runs the harness's submit program. The
			// program opens a draft only after a session that passed.
			if back && copied.submits && program != nil && fault == nil {
				drafts = copied.submitLocal(backCtx, streams.errOut, program, conf.Forager.ChangeNoun, ExitCode(ended) == 0)
			}
			// A run the gateway closed as completed ends with an exit status of 0 that is not nil.
			if (!back || !artifactsBack || returnFailed) && ExitCode(ended) == 0 {
				return reported(&exitError{code: 1})
			}
			return ended
		},
	}
	c.Flags().BoolVar(&local, "local", false, "run without the server: record to files, under the machine's policy")
	c.Flags().BoolVar(&relabel, relabelFlag, false, relabelUsage)
	c.Flags().BoolVar(&headless, "headless", false, "run on pipes even at a terminal; -p for claude implies it")
	c.Flags().StringVar(&policyFile, "policy", "", "this run's policy file, kept outside the checkout; it narrows gateway.egress of "+config.ForagerFileName+", never widens it (with a server: needs --local)")
	c.Flags().StringVar(&runID, "run-id", "", "the run's id, a UUID in lower case (default a new one)")
	c.Flags().StringArrayVar(&labels, "label", nil, "a key=value name for the run, reported in its events; repeatable (forge and repository come from the origin remote)")
	c.Flags().StringVar(&kind, "kind", "", "what kind of run it is, such as review or fix, reported when the run starts")
	c.Flags().StringVar(&title, "title", "", "the run's title, for a person to read, reported when the run starts")
	c.Flags().StringArrayVar(&subjects, "subject", nil, "what the run works on, type=<type>,ref=<ref>[,url=<url>][,title=<title>], such as type=ticket,ref=7; title takes the rest of the value, commas too; repeatable")
	c.Flags().StringVar(&details, "details", "", "a JSON object of the run's details, read from this file, or - for stdin when stdin is not a terminal; at most 8192 bytes compacted, 4 levels deep")
	c.Flags().DurationVar(&timeout, "timeout", 0, "stop the run after this long, counted from the agent's start, such as 5h30m, and exit "+fmt.Sprint(exitTimeout)+" (default no limit; "+config.ForagerFileName+": session.run.timeout)")
	c.Flags().StringVar(&stopSignal, "stop-signal", "", "the signal that stops the agent: SIGTERM, SIGINT, SIGHUP, SIGQUIT, SIGUSR1 or SIGUSR2 (default SIGTERM; "+config.ForagerFileName+": session.run.stop_signal)")
	c.Flags().DurationVar(&grace, "stop-grace", 0, "the time between the stop signal and SIGKILL (default 10s; "+config.ForagerFileName+": session.run.stop_grace)")
	c.Flags().StringVar(&o.name, "wall", "", "run the agent in a container whose one way out is the proxy: "+config.WallDocker+", or none ("+config.ForagerFileName+": wall.adapter)")
	c.Flags().StringVar(&o.image, "image", "", "the container's image unless the run's policy selects one: a name of wall.images, or a reference ("+config.ForagerFileName+": wall.image)")
	c.Flags().StringArrayVar(&o.env, "env", nil, "a variable of this shell to pass, by name; in a walled run the agent gets only AGENT_<name>, as <name>; a value wins over wall.env of "+config.ForagerFileName+"; repeatable")
	c.Flags().StringArrayVar(&o.mounts, "mount", nil, "a path of this machine the container sees too, :ro for read-only; repeatable ("+config.ForagerFileName+": wall.mounts)")
	c.Flags().StringVar(&o.limits.CPUs, "cpus", "", "how many CPUs the container gets, such as 1.5 ("+config.ForagerFileName+": wall.cpus)")
	c.Flags().StringVar(&o.limits.Memory, "memory", "", "the most memory the container gets, such as 8g ("+config.ForagerFileName+": wall.memory)")
	c.Flags().IntVar(&o.limits.PIDs, "pids-limit", 0, "the most processes and threads in the container ("+config.ForagerFileName+": wall.pids_limit)")
	c.Flags().IntVar(&secretFD, secretFDFlag, 0, secretFDUsage)
	c.Flags().IntVar(&keyFD, runKeyFDFlag, 0, runKeyFDUsage)
	c.Flags().StringVar(&codeFile, runCodeFileFlag, "", runCodeFileUsage)
	c.Flags().StringVar(&gatewayURL, gatewayFlag, "", gatewayUsage)
	c.Flags().StringVar(&machineSteps, machineStepsFileFlag, "", machineStepsFileUsage)
	// A machine's start script passes the flag; a person has no use for it.
	c.Flags().Lookup(machineStepsFileFlag).Hidden = true
	c.Flags().StringVar(&o.limits.ShmSize, "shm-size", "", "the size of /dev/shm in the container, such as 2g ("+config.ForagerFileName+": wall.shm_size)")
	homeFlags(c, &h)
	composeFlags(c, &composing)
	c.AddCommand(newResend(), newRegister(), newEnd(), newForward(), newRelay(), newNest(), newPrepare(), newAgentEnv(), newExec(), newHold(), newSetupCommand(), newSeed(), newPrebuildStep(), newPool(), newRunVerdict())
	return c
}

// machinePolicy is the policy forager.yaml's gateway.egress sets for every run of the
// machine's gateway, nil when it has none.
func machinePolicy(r *config.Forager) *gateway.Policy {
	if r.Egress == nil {
		return nil
	}
	return &gateway.Policy{Version: 1, Egress: gateway.PolicyEgress{Mode: r.Egress.Mode, Allow: r.Egress.Allow, Deny: r.Egress.Deny, Paths: r.Egress.Paths}}
}

// machineCredentials describes the integrations forager.yaml declares as e selects, and
// returns the credentials the machine's gateway holds: the file's own and the ones the
// integrations define. It prints, after "qory <verb>:", a line for each credential
// gateway.credentials shadows and for each integration described. An adapter's program
// is found as [config.Program] finds it, and the gateway is given the path it checked.
func machineCredentials(ctx context.Context, r *config.Forager, e config.Expansion, verb string, report io.Writer) ([]gateway.Credential, error) {
	for _, key := range r.Shadowed() {
		fmt.Fprintf(report, "qory %s: %s\n", verb, shadowed(key))
	}
	if err := r.Expand(ctx, e); err != nil {
		return nil, input(err)
	}
	for _, in := range r.Integrations {
		if in.Path != "" {
			// The program's path contains the key, qory-<key>, unless forager.yaml sets
			// another program.
			fmt.Fprintf(report, "qory %s: integration %s: %s %s\n", verb, accesskey.ShownName(in.Key, false), accesskey.ShownName(in.Path, false), exports.Value(in.Version, false))
		}
	}
	var out []gateway.Credential
	for _, c := range r.Credentials {
		def := gateway.Credential{Name: c.Name, Env: c.Env, File: c.File, Adapter: c.Adapter, Argument: c.Argument, Hosts: c.Hosts, Scheme: c.Scheme, Username: c.Username, Header: c.Header, Paths: c.Paths, Placeholders: c.Placeholders,
			Format: c.Format, Endpoint: c.Endpoint, OAuth: c.OAuth, KeyPrefixes: c.KeyPrefixes, Steps: c.Steps}
		if err := def.Check(); err != nil {
			return nil, input(foragerRefusal("credential", c.Name, err))
		}
		if c.Integration == "" && len(c.Adapter) > 0 {
			// The gateway runs the adapter by the path checked here.
			found, err := config.Program(c.Adapter[0], e.Workspace, "an adapter")
			if err != nil {
				at := "gateway.credentials." + accesskey.ShownName(c.Name, false)
				return nil, input(refuseProgram("Fix the adapter of "+at+".", at+".adapter", config.ForagerFileName, exports.HideValueError(err, c.Adapter[0])))
			}
			def.Adapter = append([]string{found}, c.Adapter[1:]...)
		}
		out = append(out, def)
	}
	return out, nil
}

// gatewayRunLimits is gateway.run_limits of r as Forager's gateway takes it: a field r
// does not set is zero, Forager's default.
func gatewayRunLimits(r *config.Forager) gateway.RunLimits {
	return gateway.RunLimits{Connections: r.RunLimits.Connections, RequestsPerSecond: r.RunLimits.RequestsPerSecond, Burst: r.RunLimits.Burst}
}

// foragerRefusal is err, Forager's refusal of the definition of the credential or the
// tool name, as a refusal of forager.yaml: the fix, Forager's text, and the place. kind
// is "credential" or "tool". When name contains an access key secret or a run key, each
// word of err that contains name prints as [accesskey.ShownName] prints it.
func foragerRefusal(kind, name string, err error) error {
	at := kind + " " + accesskey.ShownName(name, false)
	if accesskey.ContainsSecret(name) {
		err = errors.New(exports.HideName(err.Error(), name))
	}
	return refuseProgram("Fix the "+at+" in "+config.ForagerFileName+".", at, config.ForagerFileName, err)
}

// machineTools returns the tools forager.yaml defines, the machine's gateway's, each one
// Forager's check takes: a definition it refuses is an input error, in its words. A
// tool's program is found as [config.Program] finds it, and the gateway is given the
// path it checked: one in workspace, the places a run may write, or one the PATH does
// not find, is refused.
func machineTools(r *config.Forager, workspace []string) ([]gateway.Tool, error) {
	var out []gateway.Tool
	for _, t := range r.Tools {
		def := gateway.Tool{Name: t.Name, Command: t.Command, Argument: t.Argument, Serves: t.Serves, Placeholders: t.Placeholders}
		if err := def.Check(); err != nil {
			return nil, input(foragerRefusal("tool", t.Name, err))
		}
		if len(t.Command) > 0 {
			// The gateway runs the tool by the path checked here.
			found, err := config.Program(t.Command[0], workspace, "a tool")
			if err != nil {
				at := "gateway.tools." + accesskey.ShownName(t.Name, false)
				return nil, input(refuseProgram("Fix the command of "+at+".", at+".command", config.ForagerFileName, exports.HideValueError(err, t.Command[0])))
			}
			def.Command = append([]string{found}, t.Command[1:]...)
		}
		out = append(out, def)
	}
	return out, nil
}

// runHeartbeat is the heartbeat interval of a run's gateway, Forager's default: the
// session sends one every interval, and the gateway ends a run whose session sends
// nothing for three (gateway.Config.Heartbeat). It is [config.Heartbeat], which qory
// gateway uses too.
const runHeartbeat = config.Heartbeat

// runQuiet is how long a run's session may send its gateway nothing before the gateway
// ends the run, session_lost.
const runQuiet = 3 * runHeartbeat

// socketGrace is how long a run's socket keeps accepting after the runtime exits,
// session.SessionSpec.SocketGrace: zero, which is Forager's 200 ms. Only the tests
// shorten it.
var socketGrace time.Duration

// runSpec is what qory run gives Forager: the open's spec of the run, and the spec of
// the session that joins it.
type runSpec struct {
	session.OpenSpec
	session.SessionSpec
	// setupWhere is where a walled run's setup commands run, wall.setup:
	// [config.SetupOutside] or [config.SetupInside]; empty without a wall.
	setupWhere string
	// setupContainer is set once [setupEnv] has given the run's setup container its
	// variables, and Forager has printed the fixes of what it left out of them.
	setupContainer bool
	// given are the mounts of a walled run that wall.mounts and --mount add, in
	// spec.Mounts too; none without a wall.
	given []givenMount
	// engineProxyFile is wall.engine_proxy_file of a walled run with an engine proxy,
	// whose engine lock the run holds around its image step: see [withEngineLock].
	engineProxyFile string
	// installed is the runtime qory run installed for the session, nil for none: see
	// [useInstalledRuntime].
	installed *runtimeinstall.Installed
	// unprivilegedSetup starts the setup container as a step container starts, with no
	// credential and no run API, for a run whose steps before the session run beside it:
	// see [session.SetupSpec.Unprivileged].
	unprivilegedSetup bool
}

// openedRun is a run open at its gateway, as qory run uses it: a [*session.Run], as
// [foragerRun] gives it.
type openedRun interface {
	Join(ctx context.Context, spec session.SessionSpec) (*session.Result, error)
	// Setup runs the run's setup commands in the setup container, before the join.
	Setup(ctx context.Context, spec session.SetupSpec) error
	// RemoveSetup removes the run's setup container, if it has one: before the first join
	// of a read run, after the session of a run that gets the push step or the copy step,
	// and before the next-session request of a write run whose session keeps no work.
	RemoveSetup(ctx context.Context) error
	// RunAfter runs the full suite after a session, in a step outside every session and with no
	// host step open, see [suiteRun.runAfter]. It ends the proxies that the run opened before.
	RunAfter(ctx context.Context, spec session.AfterSpec) (*session.AfterResult, error)
	// RunStep runs one step of a step manifest in a step container, between joins and with
	// no host step open, and StartApp and RemoveApp start and remove the app that the steps
	// of a pass reach; see [runSteps].
	stepRunner
	// ContainerKept is whether a container of the run that can write its binds may still run:
	// a removal of the agent's container or of the setup container failed. See
	// [session.Run.ContainerKept].
	ContainerKept() bool
	// FetchImage fetches a walled run's image by reference as the run's image step,
	// before the first join; see [fetchImage].
	FetchImage(ctx context.Context) error
	// SwitchImage switches a walled run, once, to the image ref that its build join made,
	// pinned by digest, after that join and before any other; see [session.Run.SwitchImage].
	SwitchImage(ctx context.Context, ref string) (session.Image, error)
	// Built writes the run's dev.qory.run.built, once, with no host step open; see
	// [session.Run.Built].
	Built(b session.Built) error
	Close(ctx context.Context, out session.Outcome) (*session.Closed, error)
	// CloseWithOutputs is Close that also writes outputs, the names of the outputs that failed
	// qory's check, for a run that closes outputs_invalid; see [session.Run.CloseWithOutputs].
	CloseWithOutputs(ctx context.Context, out session.Outcome, outputs []string) (*session.Closed, error)
	// CloseWithFault is Close that also writes fault, the module that wrote a fault file that
	// qory read, for a run that closes harness_invalid; see [session.Run.CloseWithFault].
	CloseWithFault(ctx context.Context, out session.Outcome, fault session.Fault) (*session.Closed, error)
	// StartStep starts a step of the run's host work, of kind fetch, compose, push, machine
	// or copy.
	StartStep(kind, name string) (hostStep, error)
	// StartStepAt is StartStep for a step that started at at, before the call, such as the
	// start of the machine; see [session.Run.StartStepAt].
	StartStepAt(kind, name string, at time.Time) (timedStep, error)
	// HostProxy starts the run's host proxy, for the fetch of the run's repositories on
	// this machine and the runtime's install. It sets no push credential.
	HostProxy() (hostProxy, error)
	// PushProxy starts the run's push proxy, for the push step's git push. It sets the
	// run configuration's push credentials alone. It returns an error while a session or a
	// setup container runs and for a run with no push credential; see
	// [session.Run.PushProxy]. It ends at the next Join, so the caller starts it at the
	// push and never holds it across a Join.
	PushProxy() (hostProxy, error)
	// StackProxy starts the run's stack proxy, for the fetch of the run's harness on this
	// machine, before the run's first Join.
	StackProxy() (hostProxy, error)
	// SetupEnv is the environment the setup container gets for a session of spec,
	// NAME=value sorted by name, resolved as Join resolves the agent's but with the
	// server's, --env's and wall.env's values under their names; see
	// [session.Run.SetupEnv]. qory run gives it to the setup container outside.
	SetupEnv(spec session.SessionSpec) ([]string, error)
	// Inside is how the session of spec sees a path on this machine: the path itself, or,
	// in a run whose image is by reference, a path in the bind that holds the workspace
	// below /workspace; see [session.Run.Inside]. qory run writes inputs.json with it.
	Inside(spec session.SessionSpec) (func(string) string, error)
	// SessionEnvPath is the path of the file of the session's environment as the session
	// sees it, fixed at the open; see [session.Run.SessionEnvPath].
	SessionEnvPath() string
	// System and Repositories are the server's values of [preparation.EnvSystem] and
	// [preparation.EnvRepositories], "" when it sets none; the fetch on this machine
	// reads them.
	System() string
	Repositories() string
	// SessionSecrets are the names of the run configuration's session secrets, sorted,
	// nil for none; see [session.Run.SessionSecrets]. Each session's inputs.json lists
	// them as credentials.
	SessionSecrets() []string
	// RunAPI is the client and base URL of the run's run API on this machine, until the
	// close.
	RunAPI() (*http.Client, string, error)
	// PushedCommits sends the report of a push, the body of POST pushed-commits, over the
	// link of the run's gateway and returns the answer's body; see
	// [session.Run.PushedCommits]. The run API's client does not reach this route.
	PushedCommits(ctx context.Context, body []byte) ([]byte, error)
	// NextSession sends the next-session request after a session, over the link of the
	// run's gateway, and returns the answer's body; see [session.Run.NextSession].
	NextSession(ctx context.Context, body []byte) ([]byte, error)
	// Findings and PostFindings are the GET and the POST of the findings of the run's work
	// item over the link of the run's gateway, and return the answer's body; see
	// [findingsCalls], [session.Run.Findings] and [session.Run.PostFindings].
	findingsCalls
	// Image is the image chosen at the run's open, the zero Image with no wall or when
	// the gateway's run answer has no image; a walled run with no image fails at the open.
	Image() session.Image
	// Dir is the run directory.
	Dir() string
	// SetRunAPICheck sets the check of each POST to the run API from behind the wall,
	// before the setup and the first join; see [session.Run.SetRunAPICheck].
	SetRunAPICheck(check func(ctx context.Context, req session.RunAPIRequest) (*session.RunAPIRefusal, error)) error
}

// hostProxy is the run's host proxy or stack proxy as qory run uses it: the proxy git
// fetches through, and what ends it.
type hostProxy struct {
	proxy proxygit.Proxy
	close func() error
}

// foragerRun is a [*session.Run] as an [openedRun].
type foragerRun struct{ *session.Run }

// StartStep is [session.Run.StartStep].
func (r foragerRun) StartStep(kind, name string) (hostStep, error) {
	s, err := r.Run.StartStep(kind, name)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// StartStepAt is [session.Run.StartStepAt].
func (r foragerRun) StartStepAt(kind, name string, at time.Time) (timedStep, error) {
	s, err := r.Run.StartStepAt(kind, name, at)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// HostProxy is [session.Run.HostProxy]: its ProxyURL and CABundle, and its Close.
func (r foragerRun) HostProxy() (hostProxy, error) {
	h, err := r.Run.HostProxy()
	if err != nil {
		return hostProxy{}, err
	}
	return hostProxy{proxy: proxygit.Proxy{URL: h.ProxyURL, CABundle: h.CABundle}, close: h.Close}, nil
}

// PushProxy is [session.Run.PushProxy]: its ProxyURL and CABundle, and its Close, as for
// [foragerRun.HostProxy].
func (r foragerRun) PushProxy() (hostProxy, error) {
	h, err := r.Run.PushProxy()
	if err != nil {
		return hostProxy{}, err
	}
	return hostProxy{proxy: proxygit.Proxy{URL: h.ProxyURL, CABundle: h.CABundle}, close: h.Close}, nil
}

// StackProxy is [session.Run.StackProxy]: its ProxyURL and CABundle, and its Close, as
// for [foragerRun.HostProxy]. git gets the proxy and the bundle through [proxygit.Env],
// which drops SSL_CERT_FILE and GIT_SSL_*; with no CABundle, git trusts the run
// machine's system trust store alone. git does not get the NO_PROXY of the forwarder's
// Env: with it, git would reach a source on 127.0.0.1 or localhost directly, past the
// stack proxy.
func (r foragerRun) StackProxy() (hostProxy, error) {
	h, err := r.Run.StackProxy()
	if err != nil {
		return hostProxy{}, err
	}
	return hostProxy{proxy: proxygit.Proxy{URL: h.ProxyURL, CABundle: h.CABundle}, close: h.Close}, nil
}

// openRun opens a run at its gateway, and joinSession runs a session in it; a test
// replaces openRun to open a run that reaches no gateway, and joinSession to read the
// session's spec.
var (
	openRun = func(ctx context.Context, spec session.OpenSpec) (openedRun, error) {
		r, err := session.Open(ctx, spec)
		if err != nil {
			return nil, err
		}
		return foragerRun{r}, nil
	}
	joinSession = func(r openedRun, ctx context.Context, spec session.SessionSpec) (*session.Result, error) {
		return r.Join(ctx, spec)
	}
)

// beforeJoin, when not nil, is called once the harness is composed, before each session of
// the run joins; a test sets it.
var beforeJoin func()

// sessionOutcome is the run's outcome qory closes the run with once its one session
// ended with res, or did not start, err: the time limit's, cancelled with timeout and
// 124; the inactivity limit's, failed with no reason and the runtime's exit code, also
// when the runtime exited 0 at its stop signal; a stop from where the run was started,
// cancelled with interrupted and the runtime's exit code; a session paused with
// model_key_switch, which Forager gives when a 401 of the model provider caused the stop
// and a key is usable, or when no key is usable, none is at its limit and a renewal is
// pending: paused with that reason and the runtime's exit code; any other paused session,
// at a model key's limit, paused with model_key_limit and the runtime's exit code; a
// session failed after the model provider rejected every key, failed with
// model_key_unauthorized and the runtime's exit code; otherwise succeeded or
// failed by the session's state, with the runtime's exit code. A session that did not
// start, or whose run the gateway closed, is failed with -1: Forager closes a run the
// gateway closed with the gateway's end.
func sessionOutcome(res *session.Result, err error) session.Outcome {
	switch {
	case err != nil || res == nil || res.RunClosed:
		return session.Outcome{State: event.StateFailed, ExitCode: -1}
	case res.Inactive:
		return session.Outcome{State: event.StateFailed, ExitCode: res.ExitCode}
	case res.TimedOut:
		return session.Outcome{State: event.StateCancelled, Reason: event.ReasonTimeout, ExitCode: exitTimeout}
	case res.Cancelled:
		return session.Outcome{State: event.StateCancelled, Reason: event.ReasonInterrupted, ExitCode: res.ExitCode}
	case res.State == event.StatePaused && res.Reason == reasonModelKeySwitch:
		return session.Outcome{State: event.StatePaused, Reason: reasonModelKeySwitch, ExitCode: res.ExitCode}
	case res.State == event.StatePaused:
		// Forager pauses a session otherwise only with model_key_limit: a key is at its
		// limit, also while another waits for its renewal, or a key is usable after a
		// limit refusal that the proxy could not send again.
		return session.Outcome{State: event.StatePaused, Reason: event.ReasonModelKeyLimit, ExitCode: res.ExitCode}
	case res.State == event.StateFailed && res.Reason == reasonModelKeyUnauthorized:
		return session.Outcome{State: event.StateFailed, Reason: reasonModelKeyUnauthorized, ExitCode: res.ExitCode}
	case res.State == event.StateSucceeded:
		return session.Outcome{State: event.StateSucceeded, ExitCode: res.ExitCode}
	}
	return session.Outcome{State: event.StateFailed, ExitCode: res.ExitCode}
}

// cancelledBeforeSession is the line of a run that a stop ended before session n, a later
// session, started: got is the signal qory run got, "" for none.
func cancelledBeforeSession(got string, n int) string {
	if got == "" {
		return fmt.Sprintf("the run was cancelled before session %d started", n)
	}
	return fmt.Sprintf("the run was cancelled: qory run got %s before session %d started", got, n)
}

// cancelledBeforeJoin is the line of a run that qory run's signal, got, stopped before
// its session joined, and runtime the agent's name, "" when it is not known yet.
func cancelledBeforeJoin(got, runtime string) string {
	if got == "" {
		return "the run was cancelled before " + agentName(runtime) + " started"
	}
	return "the run was cancelled: qory run got " + got + " before " + agentName(runtime) + " started"
}

// agentName is the runtime's name as a line says it, "the agent" when it is not known.
func agentName(runtime string) string {
	if runtime == "" {
		return "the agent"
	}
	return accesskey.ShownName(runtime, false)
}

// withRecord says err of a run that has its record at record, on stderr, with the line
// that names the record after it, and returns err marked as printed. When record is
// not there, the run made nothing, and err comes back as it is, for the caller to print.
func withRecord(stderr io.Writer, err error, record string) error {
	if _, statErr := os.Stat(record); statErr != nil {
		return err
	}
	u := ui.New(stderr)
	if !ui.Marked() {
		u.Title("qory")
	}
	u.Fail(err)
	fmt.Fprintln(stderr, "qory run: the record is in", record)
	if statusfd.Shown(stderr) {
		statusfd.Line("qory run: the record is in " + record)
	}
	return reported(err)
}

// runEnd is what qory knows of a run besides its result: its runtime's name, its time
// limit, its inactivity limit, the signal qory run got that ended the run, "" for none, and the run's end its
// gateway recorded after the runtime exited by itself, nil when it recorded none: the
// end the gateway qory run started recorded, or the end of a separate gateway that
// closed the run before qory run closed it, such as the run's starter's outcome.
type runEnd struct {
	runtime    string
	timeout    time.Duration
	inactivity time.Duration
	got        string
	gateway    *gatewayEnd
}

// gatewayEnd is the end of a run its gateway recorded: the state and the reason of its
// dev.qory.run.exited, and the code of the gateway's 410.
type gatewayEnd struct {
	state, reason, code string
}

// exitOutcome is the outcome said beside the runtime's own exit: the end the run's
// gateway recorded after the runtime exited, when it recorded one, which is what the
// server shows; otherwise the session's state and reason. An end the gateway recorded
// with no state is the outcome of its code.
func (e runEnd) exitOutcome(res *session.Result) outcome {
	if e.gateway == nil {
		return outcomeOf(res.State, res.Reason)
	}
	o := outcomeOf(e.gateway.state, e.gateway.reason)
	if !o.known {
		o = outcomeOf("", e.gateway.code)
	}
	return o
}

// cancelled reports whether the run was cancelled by a signal qory run got: the session
// saw the runtime exit after qory run's context ended, and the signal is known. A
// context that ended otherwise names no signal, and the runtime's own exit says the run.
func (e runEnd) cancelled(res *session.Result) bool {
	return res.Cancelled && e.got != ""
}

// saysOutcome reports whether qory says the run's outcome in a line after the runtime's
// own: the runtime exited by itself, and the outcome differs from what its exit says.
func (e runEnd) saysOutcome(res *session.Result) bool {
	if res.RunClosed || res.TimedOut || res.Inactive || e.cancelled(res) {
		return false
	}
	o := e.exitOutcome(res)
	return o.known && !o.agrees(res.Signal == "" && res.ExitCode == 0)
}

// runEnded says how a run that started ended, in one line, and returns qory run's exit
// status. A run the gateway closed ends with its outcome and reason ([outcomeOf]): 0 when
// it completed, else 1. A run stopped at its time limit was cancelled, exit 124; one
// stopped at its inactivity limit failed, with the line [textInactive] and the runtime's
// exit status, or 1 for a signal or a runtime that exited 0 at its stop signal;
// one whose context a signal of qory run's had ended when the session saw the runtime
// exit, res.Cancelled, was cancelled, exit 1. Otherwise the
// runtime's own exit says it, with its status, or 1 for a signal; when the outcome
// differs from what the exit says, a second line says the outcome, and the exit status
// follows it. That outcome is the end the run's gateway recorded after the runtime
// exited ([runEnd.exitOutcome]).
func runEnded(u *ui.UI, res *session.Result, e runEnd) error {
	say := func(o outcome, text string) {
		if o.completed {
			u.Success("%s", text)
		} else {
			u.Fail(errors.New(text))
		}
	}
	switch {
	case res.RunClosed:
		o := outcomeOf(res.State, res.Reason)
		say(o, o.stopped(accesskey.ShownName(e.runtime, false)))
		return reported(&exitError{code: o.exitCode()})
	case res.Inactive:
		u.Fail(inactiveLine(e.inactivity))
		code := res.ExitCode
		if res.Signal != "" || code <= 0 {
			code = 1
		}
		return reported(&exitError{code: code})
	case res.TimedOut:
		u.Fail(fmt.Errorf("the run was cancelled: it reached the time limit of %s, and %s was stopped",
			limitText(e.timeout), accesskey.ShownName(e.runtime, false)))
		return reported(&exitError{code: exitTimeout})
	case e.cancelled(res):
		u.Fail(fmt.Errorf("the run was cancelled: qory run got %s, and %s was stopped", e.got, accesskey.ShownName(e.runtime, false)))
		return reported(&exitError{code: 1})
	}
	code := res.ExitCode
	switch {
	case res.Signal != "":
		u.Fail(fmt.Errorf("%s ended on the signal %s", accesskey.ShownName(e.runtime, false), res.Signal))
		code = 1
	case res.ExitCode != 0:
		u.Fail(fmt.Errorf("%s exited %d", accesskey.ShownName(e.runtime, false), res.ExitCode))
	default:
		u.Success("%s exited 0", accesskey.ShownName(e.runtime, false))
	}
	if e.saysOutcome(res) {
		o := e.exitOutcome(res)
		say(o, o.said())
		code = o.exitCode()
	}
	if code == 0 {
		return nil
	}
	return reported(&exitError{code: code})
}

// signalContext is parent until qory gets SIGINT or SIGTERM; again ends at a second such
// signal; got names the first signal it got, "" before one. stop ends the watch, and a
// signal after it acts as it would without.
func signalContext(parent context.Context) (ctx, again context.Context, got func() string, stop func()) {
	ctx, cancel := context.WithCancelCause(parent)
	again, cancelAgain := context.WithCancel(context.Background())
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		select {
		case s := <-signals:
			cancel(gotSignal{name: signalName(s)})
		case <-done:
			return
		}
		select {
		case <-signals:
			cancelAgain()
		case <-done:
		}
	}()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			signal.Stop(signals)
			close(done)
			cancel(context.Canceled)
			cancelAgain()
		})
	}
	got = func() string {
		var g gotSignal
		if errors.As(context.Cause(ctx), &g) {
			return g.name
		}
		return ""
	}
	return ctx, again, got, stop
}

// gotSignal is the cause of qory run's context ending at a signal it got.
type gotSignal struct{ name string }

func (g gotSignal) Error() string { return "qory run got " + g.name }

// signalName is the name of a signal qory run watches, as qory says it.
func signalName(s os.Signal) string {
	if s == syscall.SIGTERM {
		return "SIGTERM"
	}
	return "SIGINT"
}

// runIDUsed is the gateway's refusal of a run whose id a run on this machine has
// already used, a --run-id given again, said for the person; nil for any other error.
// It unwraps to the refusal.
func runIDUsed(err error, runID string) error {
	var ref *session.Refusal
	if !errors.As(err, &ref) || ref.Code != refusal.RunIDUsed {
		return nil
	}
	return &saidError{text: runIDUsedText(runID), err: err}
}

// trustStoreRefused is the wall's refusal of an entry of wall.ca_trust, with that key in
// place of CATrust, the name of Forager's field; nil for any other error. It unwraps to
// the wall's error.
func trustStoreRefused(err error) error {
	text, ok := strings.CutPrefix(err.Error(), "wall docker: ")
	if !ok || !strings.Contains(text, " of CATrust ") {
		return nil
	}
	return &saidError{text: strings.Replace(text, " of CATrust ", " of wall.ca_trust in "+config.ForagerFileName+" ", 1), err: err}
}

// runIDReused is the session's refusal of a run whose record, record, holds the
// events of another run already: the open of record/events.jsonl that exists, said as
// the gateway's run_id_used is; nil for any other error. It unwraps to the session's
// error.
func runIDReused(err error, record, runID string) error {
	var pe *fs.PathError
	if !errors.As(err, &pe) || !errors.Is(err, fs.ErrExist) || pe.Path != filepath.Join(record, sink.EventsFile) {
		return nil
	}
	return &saidError{text: runIDUsedText(runID), err: err}
}

// runIDUsedText says a run id is another run's, and how to go on.
func runIDUsedText(runID string) string {
	return fmt.Sprintf("the run id %s is already used by another run; leave out --run-id, or give a new one", runID)
}

// saidError is an error qory words itself in full, and that unwraps to the one it
// replaces.
type saidError struct {
	text string
	err  error
}

func (e *saidError) Error() string { return e.text }

func (e *saidError) Unwrap() error { return e.err }

// expansion is what a run describes of the integrations forager.yaml declares. A
// policy this process has lists the credentials the run selects, so the integrations it
// selects are the ones described; a policy the server supplies arrives once
// Forager starts, so every declared integration is described before it does. An
// integration whose key the credentials section defines itself defines nothing for the
// run and is not described. A program the run may write is refused: one in the
// checkout, in the working directory when that is inside the checkout, or in a
// read-write mount of the wall's container.
func expansion(r *config.Forager, pol *gateway.Policy, fromServer bool, root, cwd string, mounts []wall.Mount) config.Expansion {
	e := config.Expansion{Workspace: []string{root}}
	if cwd != root && reallyWithin(root, cwd) {
		e.Workspace = append(e.Workspace, cwd)
	}
	for _, m := range mounts {
		if !m.ReadOnly {
			e.Workspace = append(e.Workspace, m.Path)
		}
	}
	if runs := runCopiesDir(); runs != "" {
		e.Workspace = append(e.Workspace, runs)
	}
	shadowed := r.Shadowed()
	selected := map[string]bool{}
	if pol != nil {
		for _, c := range pol.Credentials {
			selected[c.Name] = true
		}
	}
	e.Only = func(key string) bool {
		return !slices.Contains(shadowed, key) && (fromServer || selected[key])
	}
	return e
}

// shadowed is the line that reports that the credentials section defines the credential
// an integration of the same key defines otherwise. A key that contains an access key
// secret or a run key is printed as [accesskey.ShownName] prints it.
func shadowed(key string) string {
	key = accesskey.ShownName(key, false)
	return fmt.Sprintf("%s: gateway.credentials.%s defines the credential %s, and gateway.integrations.%s defines none", config.ForagerFileName, key, key, key)
}

// wallOptions are the run verb's wall flags.
type wallOptions struct {
	name   string
	image  string
	env    []string
	mounts []string
	limits wall.Limits
}

// walled reports whether a flag that means something only behind a wall was given:
// --env is the run's own variables, with a wall or without.
func (o wallOptions) walled() bool {
	return o.image != "" || len(o.mounts) > 0 || o.limits != (wall.Limits{})
}

// wallName is the wall that the flags, else wall.adapter of r, name: "" or [wallOff] for
// none.
func wallName(r *config.Forager, o wallOptions) string {
	if o.name != "" || r == nil || r.Wall == nil {
		return o.name
	}
	return r.Wall.Adapter
}

// wallNamed reports whether the flags and r start a wall.
func wallNamed(r *config.Forager, o wallOptions) bool {
	name := wallName(r, o)
	return name != "" && name != wallOff
}

// textInactive is the line of a session stopped at session.run.inactivity, with the
// limit as [limitText] says it.
const textInactive = "Find what the agent waited for in output.log of the run's record, or raise session.run.inactivity in " + config.ForagerFileName + ". qory stopped the session because no agent made progress for %s."

// inactiveLine is [textInactive] for the limit d.
func inactiveLine(d time.Duration) error {
	return fmt.Errorf(textInactive, limitText(d))
}

// exitTimeout is the exit status of a run stopped at its --timeout, timeout(1)'s.
const exitTimeout = 124

// runPolicy reads one run's own policy and puts it under the machine's. The file is
// kept outside the checkout, as forager.yaml is: inside, the agent it constrains
// could write it.
func runPolicy(file, root string, machine *gateway.Policy) (*gateway.Policy, error) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return nil, input(err)
	}
	if reallyWithin(root, abs) {
		return nil, input(fmt.Errorf("--policy %s is inside the checkout, where the agent it constrains could write it; keep it outside", exports.Value(file, false)))
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return nil, input(exports.HideError(err))
	}
	p, err := gateway.ReadPolicy(filepath.Base(abs), b)
	if err != nil {
		return nil, input(exports.HideError(err))
	}
	return p.Under(machine), nil
}

// parseLabels reads --label key=value; Forager checks what a key and a value may be.
func parseLabels(labels []string) (map[string]string, error) {
	if len(labels) == 0 {
		return nil, nil
	}
	out := map[string]string{}
	for _, l := range labels {
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			return nil, input(fmt.Errorf("--label %s is not key=value", exports.Value(l, false)))
		}
		if _, dup := out[k]; dup {
			return nil, input(fmt.Errorf("--label %s is set twice", accesskey.ShownName(k, false)))
		}
		out[k] = v
	}
	return out, nil
}

// withOrigin adds the labels the checkout's origin remote gives, origin as
// [originLabels] read it, to the caller's, which win: a caller that names them knows
// better than the remote, and one that names neither gets what [checkout.Origin] reads.
// A checkout with no origin, or one on this machine, adds nothing: [checkout.Origin]
// gives both labels or neither.
func withOrigin(labels map[string]string, origin foragerdir.Labels) map[string]string {
	if origin["forge"] == "" {
		return labels
	}
	out := map[string]string{"forge": origin["forge"], "repository": origin["repository"]}
	for k, v := range labels {
		out[k] = v
	}
	return out
}

// inputsNotWritten is the error of a run whose inputs.json, or its folder, could not be
// written in [runtemp.Dir]. It ends with [codeUsed], which [keyedError] takes off for a
// run with no run code.
func inputsNotWritten(err error) error {
	dir, dirErr := runtemp.Dir()
	if dirErr != nil {
		return fmt.Errorf("%w%s", dirErr, codeUsed)
	}
	return fmt.Errorf("check the folder %s: qory run could not write the run's inputs there: %w%s", exports.Value(dir, false), exports.HideError(err), codeUsed)
}

// keyedError is err for a run with no run code, fromCode nil, which is a run with a run key
// or a person's run: without the ending [codeUsed], which names a run code that this run
// was not given. A run from a run code gets err as it is.
func keyedError(fromCode *codeRun, err error) error {
	if fromCode != nil || err == nil {
		return err
	}
	return errors.New(strings.TrimSuffix(err.Error(), codeUsed))
}

// The lines of [inputsNotCopied], the cause alone, with the path on the second line.
// %[1]s is the file, inputs.json, outputs.json or key-shapes.json, or the folder hook-notes
// or start-hooks, and %[2]s the home.
const (
	textInputsCopyExists = "The run's home has %[1]s, where qory writes the run's files.\n  The home is %[2]s"
	textInputsNotCopied  = "qory could not write the run's files to the run's home.\n  Writing %s failed: %s"
)

// inputsNotCopied is the error of a run from Qory Apiary whose copy of name, inputs.json
// or outputs.json, its file [keyShapesFile], or the folder hook-notes or start-hooks, could
// not be written into the home at home, see [copyInputs], [writeKeyShapes] and
// [writeBeside].
func inputsNotCopied(home, name string, err error) error {
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf(textInputsCopyExists+codeUsed, name, exports.Value(home, false))
	}
	return fmt.Errorf(textInputsNotCopied+codeUsed, exports.Value(filepath.Join(home, name), false), exports.HideError(err))
}

// The lines of [personsInputsNotCopied]: the first line is the fix, the second the cause.
// %[1]s is the file, inputs.json, outputs.json or key-shapes.json, or the folder
// hook-notes, and %[2]s the home.
const (
	textPersonsInputsCopyExists = "Remove %[1]s from the harness home, then run the command again.\n" +
		"The home %[2]s has %[1]s, where qory writes the run's files."
	textPersonsInputsNotCopied = "Make the harness home writable for you, then run the command again.\n" +
		"Writing the run's files to %s failed: %s"
)

// personsInputsNotCopied is [inputsNotCopied] for a person's run, which has no work item to
// take in again and no run code.
func personsInputsNotCopied(home, name string, err error) error {
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf(textPersonsInputsCopyExists, name, exports.Value(home, false))
	}
	return fmt.Errorf(textPersonsInputsNotCopied, exports.Value(filepath.Join(home, name), false), exports.HideError(err))
}

// removeInputsCopy removes copied, the copy of inputs.json or outputs.json, or the file of
// the key shapes, in a home that is not the run's alone, from --home or harness.home or an
// unwalled run's .qory/harness, when the run ends. report prints a line of qory run.
func removeInputsCopy(copied string, report func(string)) {
	if err := os.Remove(copied); err != nil && !errors.Is(err, fs.ErrNotExist) {
		report(fmt.Sprintf(textCopyNoRemove, exports.Value(copied, false), shownError(err)))
	}
}

// removeFolderCopy is [removeInputsCopy] for copied, the folder [hookNotesDir] or
// [startHooksDir] in such a home.
func removeFolderCopy(copied string, report func(string)) {
	if err := os.RemoveAll(copied); err != nil {
		report(fmt.Sprintf(textCopyNoRemove, exports.Value(copied, false), shownError(err)))
	}
}

// moveMount sets the path of each read-only mount of from in mounts to to: the home of a
// run from a run code, which the wall mounts before the code is redeemed, moves to the
// home of the run's id.
func moveMount(mounts []wall.Mount, from, to string) {
	for i, m := range mounts {
		if m.ReadOnly && m.Path == from {
			mounts[i].Path = to
		}
	}
}

// wallOff is the --wall value that runs without the wall forager.yaml sets.
const wallOff = "none"

// enclose puts the spec behind a wall when a flag or forager.yaml sets one, and sets
// the run's own variables, --env, with a wall or without. The runtime then runs in a
// container, so what refers to this machine changes: it inherits nothing of the
// process's environment, the machine's variables, wall.env, go in beside the run's, and
// the forwarder is the helper's path inside the container. The launch's variables, its
// fixed ones, its defaults and its home, go to Forager behind a wall or not: the
// checkout, the composed home, which is all a launch template's paths point into, and
// the mounts keep their paths inside the container. home is the one qory computes for
// the checkout, see [ownHome], never one a report names. wall.ca_env goes to Forager
// with a wall or without, and wall.ca_trust, whose entries are places in the image, to the
// wall alone.
//
// The images wall.images defines go to Forager, which reads the default, --image or
// wall.image, as the name of one of them first and as a reference otherwise, and
// starts the one the policy selects instead. The prefixes of wall.images_allow go to
// Forager too: it starts an image a policy names by a reference pinned by digest only
// under one of them. The image starts under its entry's runtime and Docker, when the
// entry gives a runtime, or else under the default's runtime, so a list needs a default.
// selected is the image the policy this process holds selects, empty when it selects
// none: qory refuses a selection by name Forager would refuse before the run, so it is
// an input error, and leaves a reference to Forager. A run whose policy selects an
// image needs no default unless wall.images_allow lists prefixes. fromServer says the
// server's run configuration is the policy; it arrives once the run starts, and may
// select no image, so such a run needs a default.
//
// forager.yaml's machine goes to Forager with a wall or without, and a walled run gets
// the engine proxy that wall.engine_proxy_file contains, see [readEngineProxy]; without
// the key, it gets none.
func enclose(spec *runSpec, r *config.Forager, o wallOptions, selected string, fromServer bool, exe, root, home string) error {
	var section config.ForagerWall
	if r != nil && r.Wall != nil {
		section = *r.Wall
	}
	if r != nil {
		spec.Machine = r.Machine
	}
	name := wallName(r, o)
	run, err := passedVariables(o.env, wallNamed(r, o))
	if err != nil {
		return err
	}
	spec.Variables.Run = run
	if name == "" || name == wallOff {
		if o.walled() {
			return input(fmt.Errorf("--image, --mount and the limits are for a run behind a wall; --wall %s starts one", config.WallDocker))
		}
		if selected != "" {
			return input(fmt.Errorf("the policy selects the image %s, which needs a wall: wall in %s, or --wall %s", exports.Value(selected, false), config.ForagerFileName, config.WallDocker))
		}
		// The variables that point the run's programs at the bundle Forager writes in
		// the run directory when the gateway gives the run an authority; nil is
		// Forager's defaults, as for the wall.
		spec.CAEnv = section.CAEnv
		return nil
	}
	if name != config.WallDocker {
		return input(fmt.Errorf("--wall %s: the walls are %s, and %s for a run without one", exports.Value(name, false), config.WallDocker, wallOff))
	}
	if selected != "" && !policy.ImageReference(selected) && !section.Defines(selected) {
		return input(fmt.Errorf("the policy selects the image %s, which wall.images in %s does not define", exports.Value(selected, false), config.ForagerFileName))
	}
	spec.Image = o.image
	if spec.Image == "" {
		spec.Image = section.Image
	}
	if spec.Image == "" && selected == "" {
		err := fmt.Errorf("a wall needs the container's image: --image, or wall.image in %s, a name of wall.images or a reference", config.ForagerFileName)
		if fromServer {
			err = fmt.Errorf("%w; with a server, set one even when its run configuration selects an image: that arrives once the run starts, and may select none", err)
		}
		err = fmt.Errorf("%w; to build Qory's and check yours, see https://github.com/qoryai/qory/blob/main/docs/run.md#qorys-images", err)
		return input(err)
	}
	if len(section.AllowedPrefixes()) > 0 && spec.Image == "" {
		return input(fmt.Errorf("wall.images_allow in %s needs a default image: --image, or wall.image", config.ForagerFileName))
	}
	spec.ImagesAllow = section.ImagesAllow
	spec.ImagePrefixes = section.ImagePrefixes
	for _, i := range section.Images {
		spec.Images = append(spec.Images, i.Session())
	}
	// wall.env's names that a walled run refuses are refused as forager.yaml is read.
	machine, err := passedVariables(section.Env, false)
	if err != nil {
		return err
	}
	var more []wall.Mount
	for _, m := range section.Mounts {
		more = append(more, wall.Mount{Path: m.Path, ReadOnly: m.ReadOnly})
		spec.given = append(spec.given, givenMount{path: m.Path, from: "wall.mounts in " + config.ForagerFileName})
	}
	for _, v := range o.mounts {
		m, err := config.ParseMount(v)
		if err != nil {
			return input(refuseFlag("--mount", exports.HideValueError(err, v)))
		}
		if _, err := os.Stat(m.Path); err != nil {
			return input(exports.Refuse("Check the path of --mount.", strings.TrimSuffix(exports.HideError(err).Error(), ".")+"."))
		}
		more = append(more, wall.Mount{Path: m.Path, ReadOnly: m.ReadOnly})
		spec.given = append(spec.given, givenMount{path: m.Path, from: "--mount"})
	}
	helper, err := wallHelper(section, exe)
	if err != nil {
		return err
	}
	spec.Env = []string{}
	spec.Variables.Machine = machine
	spec.Wall = &wall.Docker{Command: section.Command, Helper: helper, RelayArgs: relayArgs, NestArgs: nestArgs, HoldArgs: holdArgs, User: section.User, CAEnv: section.CAEnv, CATrust: section.CATrust}
	spec.Forwarder = append([]string{wall.HelperPath}, forwardArgs...)
	// Forager starts the launch through the exec verb, which unsets the names nothing
	// sets for the run before the launch starts; a walled run without it is refused.
	spec.Exec = append([]string{wall.HelperPath}, execArgs...)
	// The setup commands of a run whose run configuration lists repositories run
	// outside, in the setup container, unless wall.setup is inside: see [runSetup]. Only
	// a run from Qory Apiary gets repositories, so only its run.started has setup.
	spec.setupWhere = section.Setup
	if spec.setupWhere == "" {
		spec.setupWhere = config.SetupOutside
	}
	if fromServer {
		spec.OpenSpec.Setup = setupWhere(spec.setupWhere)
	}
	if section.EngineProxyFile != "" {
		if spec.EngineProxy, err = readEngineProxy(section.EngineProxyFile); err != nil {
			return err
		}
		spec.engineProxyFile = section.EngineProxyFile
	}
	spec.Mounts = []wall.Mount{{Path: root}}
	if !reallyWithin(root, home) {
		spec.Mounts = append(spec.Mounts, wall.Mount{Path: home, ReadOnly: true})
	}
	spec.Mounts = append(spec.Mounts, more...)
	spec.Limits = wall.Limits{CPUs: section.CPUs, Memory: section.Memory, PIDs: section.PIDs, ShmSize: section.ShmSize}
	if o.limits.CPUs != "" {
		spec.Limits.CPUs = o.limits.CPUs
	}
	if o.limits.Memory != "" {
		spec.Limits.Memory = o.limits.Memory
	}
	if o.limits.PIDs != 0 {
		spec.Limits.PIDs = o.limits.PIDs
	}
	if o.limits.ShmSize != "" {
		spec.Limits.ShmSize = o.limits.ShmSize
	}
	return nil
}

// unusedEnv is what a run does once Forager has resolved its variables: it prints a
// line for each --env value that another source's value or a rule left out, saying
// which, by the name --env passed it by, AGENT_X for a value the agent would get as X.
// A value that Forager left out of a walled agent's container as not_agent, see
// [notAgentLine], gets that line instead. serverURL is the server's, which names the
// host whose value won, empty for none. wallEnv is the run's wall.env, which those
// lines cite.
func unusedEnv(report io.Writer, serverURL string, wallEnv runWallEnv) func(session.Applied) {
	host := "the server"
	if u, err := url.Parse(serverURL); err == nil && u.Host != "" {
		host = u.Host
	}
	noticed := map[string]bool{}
	return func(applied session.Applied) {
		for _, v := range applied {
			for _, l := range v.Lost {
				if l.Why == session.WhyNotAgent {
					if text := notAgentLine(v, l, noticed, wallEnv, host); text != "" {
						fmt.Fprintln(report, text)
					}
					continue
				}
				if l.From != session.FromRun {
					continue
				}
				given := l.Given
				if given == "" {
					given = v.Name
				}
				shown := accesskey.ShownName(given, false)
				fmt.Fprintln(report, unusedLine(shown, whyUnused(v.Name, shown, v.From, l.Why, host, wallEnv.fromApiary)))
			}
		}
	}
}

// runWallEnv is what [unusedEnv] cites of a walled run's wall.env: file, the
// forager.yaml it is in, and names, its names in order. setupContainer reports whether
// the run's setup container got the run's variables: Forager then prints the fix for a
// forge token or a model key passed without AGENT_ itself. Nil reports false.
// fromApiary reports whether the run is from Qory Apiary, which keeps the run's
// model keys; a run not from Qory Apiary has them in forager.yaml.
type runWallEnv struct {
	file           string
	names          []string
	setupContainer func() bool
	fromApiary     bool
}

// notAgentLine is the text qory run prints for l, a value of v that Forager left out of
// a walled agent's container as not_agent, empty for none. l.WithPrefix is what Forager
// would do with the value if the same source passed it by v's AGENT_ name. A value of
// --env or wall.env that the AGENT_ name brings in gets the notice that names the AGENT_
// name, as the agent gets only AGENT_ names, the first time for that name in noticed:
// once per name for the run, naming the source Forager's record lists first, --env
// before wall.env. The notice is true in every walled run, whether its setup runs in a
// setup container, in the agent's container, or not at all. No line is printed when the
// agent gets v from an AGENT_ name already, nor when the source passed the AGENT_ name
// too: [unusedEnv] prints the line of a value of the AGENT_ name from --env that lost.
// When the AGENT_ name would not bring v in either, a value of --env gets the line of
// why it is not used, and a value of wall.env none: a deny list (Forager's, the
// runtime's or its model overrides), the harness's fixed value, another source's value,
// a rest after AGENT_ that is not a variable's name, or the endpoint rule of the model
// key; a reason this build of qory does not know gets the line without a reason. host
// names the server, as in [whyUnused]. The server's values get none.
//
// A forge token or a model key of the deny list passed without AGENT_ gets, in a run
// whose setup container did not get it, the refusal a walled run gives its AGENT_ name,
// citing the name as passed: [credentialInEnv] for --env, [config.WallEnvCredential] for
// wall.env. A run whose setup container got it has Forager's line for it, and a value
// of --env the line of why it is not used. The notice and these refusals have long
// names shortened by [exports.Fit].
func notAgentLine(v session.AppliedVariable, l session.Loss, noticed map[string]bool, wallEnv runWallEnv, host string) string {
	source := map[string]string{session.FromRun: "--env", session.FromMachine: "wall.env"}[l.From]
	if source == "" || v.Given != "" {
		return ""
	}
	shown := accesskey.ShownName(v.Name, false)
	_, fault, err := config.CheckAgentName(config.AgentPrefix + v.Name)
	credential := err == nil && (fault == config.AgentNameForgeToken || fault == config.AgentNameModelKey)
	switch {
	case credential && (wallEnv.setupContainer == nil || !wallEnv.setupContainer()):
		if l.From == session.FromRun {
			return exports.Fit("qory run: " + credentialInEnv(shown, fault))
		}
		i := slices.Index(wallEnv.names, v.Name)
		if i < 0 {
			return ""
		}
		if refusal := config.WallEnvCredential(wallEnv.file, i, v.Name); refusal != nil {
			return exports.Fit("qory run: " + refusal.Error())
		}
		return ""
	case l.WithPrefix == session.WithPrefixApplies:
		if noticed[v.Name] {
			return ""
		}
		noticed[v.Name] = true
		return exports.Fit(fmt.Sprintf("qory run: use %s in %s: the agent gets only %s names", accesskey.ShownName(config.AgentPrefix+v.Name, false), source, config.AgentPrefix))
	case l.From != session.FromRun:
		return ""
	}
	why := l.WithPrefix
	switch why {
	case "":
		// The source passed the AGENT_ name too.
		return ""
	case session.WhyNotAgent:
		why = session.WhyDenied
	}
	return unusedLine(shown, whyUnused(v.Name, shown, v.From, why, host, wallEnv.fromApiary))
}

// unusedLine is the line for the value of --env passed by shown that is not used, with
// why, the reason [whyUnused] gives, after it; a line without a reason when why is empty.
func unusedLine(shown, why string) string {
	if why == "" {
		return "qory run: " + shown + " from --env is not used"
	}
	return "qory run: " + shown + " from --env is not used: " + why
}

// whyUnused says why a value of --env for the variable name, passed by shown, was left
// out: why is Forager's reason, and from the source whose value the run applies instead,
// host naming the server's. It is empty for a reason this build of qory does not know. A
// name denied that Forager's deny list does not list, nor refuse after AGENT_, is on a
// list of the runtime's: its deny list or its model overrides, as qory sets no other. A
// model endpoint whose host no model key has names where to add one: Qory Apiary for a
// run from Qory Apiary, else forager.yaml.
func whyUnused(name, shown, from, why, host string, fromApiary bool) string {
	switch why {
	case session.WhyDenied:
		if _, fault, err := config.CheckAgentName(config.AgentPrefix + name); err == nil && fault == config.AgentNameFine {
			return "the agent's runtime sets it, so a run never takes it from --env"
		}
		return "no source may set it"
	case session.WhyFixed:
		return "the harness sets it"
	case session.WhyOverridden:
		switch from {
		case session.FromApiary, session.FromSecret:
			return host + " sets it"
		case session.FromFixed:
			return "the harness sets it"
		}
		return "the " + from + " value wins"
	case session.WhyEndpointUncovered:
		place := "under gateway.credentials in " + config.ForagerFileName
		if fromApiary {
			place = "in Qory Apiary"
		}
		return "the run has no model key for its host. Add a model key for that host " + place + ", or leave " + shown + " out"
	case session.WhyEndpointUnreadable:
		return "its value must be an https URL with a host, an optional port and no user name"
	}
	return ""
}

// passed is what qory passed Forager that its refusal of a mount names: foragerDir,
// the configuration directory, absolute, "" for none; stateDir, qory's state directory;
// the spec, whose RunsDir, Mounts and Dir the refusal may name; root, the checkout,
// which is the workspace's root in Mounts behind a wall; and own, Forager's files
// qory passed, with the links among them.
type passed struct {
	foragerDir, stateDir string
	spec                 *runSpec
	root                 string
	own                  ownFiles
}

// workspace reports whether path is the workspace: the checkout root as Mounts holds
// it, or Dir.
func (p passed) workspace(path string) bool {
	if path == p.spec.Dir {
		return true
	}
	return path == p.root && slices.ContainsFunc(p.spec.Mounts, func(m wall.Mount) bool { return m.Path == p.root })
}

// place is how a refusal names one of the run's places: the workspace, or a mount.
func (p passed) place(path string) string {
	if p.workspace(path) {
		return "the workspace " + path
	}
	return "the mount " + path
}

// placeShown is [passed.place] with path printed through hostgit.Shown.
func (p passed) placeShown(path string) string {
	if p.workspace(path) {
		return "the workspace " + hostgit.Shown(path)
	}
	return "the mount " + hostgit.Shown(path)
}

// modes is how the run passed path: writable, read-only, or both, from the entries of
// Mounts with that path, and Dir, writable. changed is, for a path passed with both,
// the mode of the first entry whose mode differs from an earlier one's, in the order
// Forager checks them, Mounts in order and then Dir: the entry it refuses.
func (p passed) modes(path string) (writable, readOnly, changed bool) {
	add := func(w bool) {
		if writable != readOnly && w != writable {
			changed = w
		}
		writable, readOnly = writable || w, readOnly || !w
	}
	for _, m := range p.spec.Mounts {
		if m.Path == path {
			add(!m.ReadOnly)
		}
	}
	if path == p.spec.Dir {
		add(true)
	}
	return writable, readOnly, changed
}

// textImageWithoutDocker is the stop of a session whose workflow sets docker: true in a
// run whose image has no Docker, with the image and the workflow.
const textImageWithoutDocker = "Allow Docker for the image %s, or remove docker: true from the workflow %s (" + refusal.ImageWithoutDocker + ")"

// dockerRefused words Forager's image_without_docker, the refusal of a join that asks
// for a Docker daemon in a run whose image has no Docker, for the session of workflow.
// The image is img's name, or Forager's reference when img has none. A run from a run
// code adds that the code is used. It returns nil for any other error.
func dockerRefused(err error, workflow string, img session.Image, fromCode bool) error {
	var ref *session.Refusal
	if !errors.As(err, &ref) || ref.Code != refusal.ImageWithoutDocker {
		return nil
	}
	shown := accesskey.ShownName(img.Name, false)
	if img.Name == "" && len(ref.Names) > 0 {
		shown = ref.Names[0]
	}
	line := fmt.Sprintf(textImageWithoutDocker, shown, workflow)
	if fromCode {
		line += codeUsed
	}
	return errors.New(exports.HideValues(line))
}

// mountRefused words Forager's refusals of the run's places behind a wall for the
// person, each before the run starts. Any other error is nil here.
//
// mount_contains_forager_files is a place that is, contains or lies inside one of
// Forager's files. A refusal of the configuration directory says the agent could read
// the access key when access-key-secret is there and the place is or contains it; one
// of the runs directory or of qory's state directory, that it could read the run
// records through a read-only mount and change them through any other; one of a file a
// runner's step file variable names, the variable and that the agent could read the
// file through a read-only mount, and through any other could change what the job's
// next steps or its summary receive; one of any other path, or of the directory
// without the key, that it could read one of Forager's files through a read-only mount
// and change it through any other. A link's place, on the way to the records or to the
// configuration, is named as the link, which leads to them; for a place that is not
// read-only, the text adds that the agent could point it elsewhere. One on the way to a
// runner's step file is named by that file and its variable, the place leading through
// a link to it, with the same addition.
//
// mount_mode_conflict is a place inside another of the other mode, with the modes
// qory passed. Forager refuses only two places of different modes: the inner's is
// the one it was passed with, and the outer's the other one. For an inner passed with
// both modes, when the two names are one path the inner is the entry Forager
// refuses, the first whose mode differs from an earlier one's, Mounts in order and then
// Dir; for two paths, the outer's one mode decides, else that same entry.
//
// mount_through_link is a place, writable or read-only, reached through a link inside a
// writable mount or the workspace, where its path resolves outside that place: the agent
// could repoint the link. The text names the place, the link and the place that holds it;
// a place that is the link itself, its absolute, cleaned form equal to the link, is named
// as a link inside that place.
//
// mount_shared_with_run is a place that is, holds or lies inside one another walled run
// also uses, its mounts or its run directory, while that run is still going or its
// containers are left: one agent could read or change what the other uses. The text
// says how to find and remove containers left behind, by the label dev.qory.run=<id>
// the wall gives them. A git worktree inside the other run's checkout is the common
// case, and the text says where to make one. Forager names the runs directory for
// this run's own records. Where Forager can no longer tell how two paths stand, such
// as a place reached through a link, the text says they overlap.
//
// engine_unreachable is a walled run that cannot ask the container engine whether an
// earlier walled run is still going, with that run's id the first name and, when
// Forager gives it, the path of that run's registry entry the second. With both, the
// text gives the docker ps command that lists that run's containers, by the id, which
// Forager checks as a run id, and names the entry as the file to delete when it lists
// none or the Docker engine of that run no longer exists; with the id alone, it leaves
// the id out. Both values go through [hostgit.Shown].
//
// A place is the workspace when it is the checkout root or Dir, and a mount otherwise.
func mountRefused(err error, p passed) error {
	var ref *session.Refusal
	if !errors.As(err, &ref) {
		return nil
	}
	var text string
	switch {
	case ref.Code == codeMountContainsForagerFiles && len(ref.Names) == 2:
		mount, path := ref.Names[0], ref.Names[1]
		how := overlap(mount, path)
		// A place the run passed with no mode is a mount it no longer knows: the agent
		// may be able to write it.
		writable, readOnly, _ := p.modes(mount)
		readOnly = readOnly && !writable
		link, isLink := p.own.links[path]
		runner, isRunnerLink := p.own.runnerLinks[path]
		switch {
		case isLink && isRunnerLink:
			// A link on the way to a CI job's step file: if the agent points the link
			// elsewhere, it could change what the job's next steps or its summary receive.
			text = fmt.Sprintf("%s leads through a link to %s, the file %s points at, which a CI step writes to pass values to the job's next steps or to its summary; the agent could point the link elsewhere, so the run does not start. Mount a narrower path", p.place(mount), runner.file, runner.variable)
			if readOnly {
				text = fmt.Sprintf("%s leads through a link to %s, the file %s points at, which a CI step writes to pass values to the job's next steps or to its summary; the agent could read the file, so the run does not start. Mount a narrower path", p.place(mount), runner.file, runner.variable)
			}
		case isLink:
			// The link's place: named as the link, which leads to the records or to one
			// of Forager's files.
			what := "one of Forager's files"
			if p.own.records[path] {
				what = "qory's run records"
			}
			text = fmt.Sprintf("%s %s %s, which leads to %s; the agent could point it elsewhere, so the run does not start. Mount a narrower path", p.place(mount), how, link, what)
			if readOnly {
				text = fmt.Sprintf("%s %s %s, which leads to %s, so the run does not start. Mount a narrower path", p.place(mount), how, link, what)
			}
		case p.own.runner[path] != "":
			// A CI job's step file, which a CI step writes to pass values to the job's next
			// steps or to its summary.
			text = fmt.Sprintf("%s %s %s, the file %s points at, which a CI step writes to pass values to the job's next steps or to its summary; the agent could change what the job's next steps or its summary receive, so the run does not start. Mount a narrower path", p.place(mount), how, path, p.own.runner[path])
			if readOnly {
				text = fmt.Sprintf("%s %s %s, the file %s points at, which a CI step writes to pass values to the job's next steps or to its summary; the agent could read the file, so the run does not start. Mount a narrower path", p.place(mount), how, path, p.own.runner[path])
			}
		case path == p.spec.RunsDir || path == p.stateDir || p.own.records[path]:
			what := "change"
			if readOnly {
				what = "read"
			}
			text = fmt.Sprintf("%s %s %s, which holds qory's run records; the agent could %s them, so the run does not start. Mount a narrower path", p.place(mount), how, path, what)
		default:
			// The key is at stake only for a place that is or contains the key's own file.
			key := p.foragerDir != "" && path == p.foragerDir
			if key {
				at := session.Overlap(mount, foragerdir.Dir(p.foragerDir).Path(foragerdir.SecretFile))
				key = at == "is" || at == "contains"
			}
			what := "change"
			if readOnly {
				what = "read"
			}
			text = fmt.Sprintf("%s %s %s, which holds one of Forager's files; the agent could %s it, so the run does not start. Mount a narrower path", p.place(mount), how, path, what)
			if key && foragerdir.Dir(p.foragerDir).HasSecret() {
				text = fmt.Sprintf("%s %s %s, which holds this machine's access key; the agent could read the key, so the run does not start. Mount a narrower path", p.place(mount), how, path)
			}
		}
	case ref.Code == codeMountModeConflict && len(ref.Names) == 2:
		inner, outer := ref.Names[0], ref.Names[1]
		inW, inR, inChanged := p.modes(inner)
		outW, outR, _ := p.modes(outer)
		var innerWritable bool
		switch {
		case inW != inR:
			innerWritable = inW
		case inW && inner == outer:
			innerWritable = inChanged
		case outW != outR:
			innerWritable = !outW
		case inW:
			innerWritable = inChanged
		default:
			return nil
		}
		text = fmt.Sprintf("the mount %s (%s) lies inside %s, which is %s: a part of a mount can't have another mode, so the run does not start. Give both the same mode, or leave %s out", inner, mode(innerWritable), outer, mode(!innerWritable), inner)
	case ref.Code == codeMountThroughLink && len(ref.Names) == 3:
		place, link, outer := ref.Names[0], ref.Names[1], ref.Names[2]
		// The link and the places are paths a walled agent could have named, so each is
		// printed through hostgit.Shown.
		inside := p.placeShown(outer)
		text = fmt.Sprintf("%s is reached through the link %s inside %s, which a walled agent can change, so the run does not start. List the link's target itself", p.placeShown(place), hostgit.Shown(link), inside)
		if abs, err := filepath.Abs(place); err == nil && abs == link {
			text = fmt.Sprintf("%s is a link inside %s, which a walled agent can change, so the run does not start. List the link's target itself", p.placeShown(place), inside)
		}
	case ref.Code == codeMountSharedWithRun && len(ref.Names) == 3 && ref.Names[0] == p.spec.RunsDir:
		runs, other, otherPath := ref.Names[0], ref.Names[1], ref.Names[2]
		how := map[string]string{"is": "is", "lies inside": "lie inside", "contains": "contain"}[session.Overlap(runs, otherPath)]
		if how == "" {
			how = "overlap"
		}
		text = fmt.Sprintf("this run's records %s %s %s, which the run %s also uses: it is still going on this machine, or its containers were left behind. Its agent could read or change them, so the run does not start. Wait for %s to end; if it has ended, remove its containers, which docker ps --all --filter label=dev.qory.run=%s lists; or keep qory's state directory out of its mounts", runs, how, otherPath, other, other, other)
	case ref.Code == codeMountSharedWithRun && len(ref.Names) == 3:
		path, other, otherPath := ref.Names[0], ref.Names[1], ref.Names[2]
		text = fmt.Sprintf("%s %s %s, which the run %s also uses: it is still going on this machine, or its containers were left behind. One agent could read or change what the other uses, so the run does not start. Wait for %s to end; if it has ended, remove its containers, which docker ps --all --filter label=dev.qory.run=%s lists; or work in a separate checkout", p.place(path), overlap(path, otherPath), otherPath, other, other, other)
		if info, err := os.Lstat(filepath.Join(path, ".git")); err == nil && info.Mode().IsRegular() {
			text += "; make the worktree beside the checkout, not inside it"
		}
	case ref.Code == codeEngineUnreachable && len(ref.Names) == 1:
		text = "The check for a container of an earlier walled run failed, so the run does not start"
	case ref.Code == codeEngineUnreachable && len(ref.Names) == 2:
		text = "The check for a container of an earlier walled run failed, so the run does not start. If docker ps --all --filter label=dev.qory.run=" + hostgit.Shown(ref.Names[0]) + " lists no container, or the Docker engine of that run no longer exists, delete " + hostgit.Shown(ref.Names[1])
	default:
		return nil
	}
	return &refusedError{text: exports.HideValues(text), err: &session.Refusal{Code: ref.Code}}
}

// overlap is how a place and a path stand to each other, as Forager judges it, and
// "overlaps" when it no longer can.
func overlap(place, path string) string {
	if how := session.Overlap(place, path); how != "" {
		return how
	}
	return "overlaps"
}

// mode is a place's mode as a refusal words it.
func mode(writable bool) string {
	if writable {
		return "writable"
	}
	return "read-only"
}

// ownFiles is what qory passes Forager as its files: files, in order; links, which
// maps a link's place to the link, for the person; records, the ones that guard the
// run records; runner, which maps a file a runner's step file leads to to the variable
// that names it; and runnerLinks, which maps the place of a link on the way to a
// runner's step file to that file and its variable.
type ownFiles struct {
	files       []string
	links       map[string]string
	records     map[string]bool
	runner      map[string]string
	runnerLinks map[string]runnerFile
}

// runnerFile is a runner's step file, as its variable names it, and the variable.
type runnerFile struct {
	file, variable string
}

// foragerFiles is what qory passes Forager as its files: the configuration directory
// foragerDir, absolute, when there is one; then qory's state directory, which holds the
// run records, and what [recordLinks] adds for it and the runs directory runs; then
// what [configLinks] adds; then each file of settings, the paths [settingFiles] returns,
// as [configLinks] passes its files: every link on the way as its place, [linkPlace],
// since the agent could point a link at a file of its own, and where the path leads, or
// the path as it is when a part of it does not exist yet, loops or cannot be read.
// named maps a file of settings that is a runner's step file to the variable that
// names it, which runner then holds for where the file leads.
func foragerFiles(foragerDir, state, runs string, settings []string, named map[string]string) ownFiles {
	own := ownFiles{links: map[string]string{}, records: map[string]bool{}, runner: map[string]string{}, runnerLinks: map[string]runnerFile{}}
	if foragerDir != "" {
		own.files = append(own.files, foragerDir)
	}
	own.files = append(own.files, state)
	files, shown := recordLinks(state, runs)
	for _, f := range files {
		own.records[f] = true
	}
	own.files = append(own.files, files...)
	if foragerDir != "" {
		more, links := configLinks(foragerDir)
		for _, f := range more {
			if !slices.Contains(own.files, f) {
				own.files = append(own.files, f)
			}
		}
		maps.Copy(shown, links)
	}
	add := func(p string) {
		if !slices.Contains(own.files, p) {
			own.files = append(own.files, p)
		}
	}
	for _, f := range settings {
		links, target, err := followLinks(f)
		name, isRunner := named[f]
		for _, l := range links {
			place := linkPlace(l)
			shown[place] = l
			add(place)
			if _, done := own.runnerLinks[place]; isRunner && !done {
				own.runnerLinks[place] = runnerFile{file: f, variable: name}
			}
		}
		if err != nil || target == "" {
			target = f
		}
		add(target)
		if isRunner {
			if _, done := own.runner[target]; !done {
				own.runner[target] = name
			}
		}
	}
	own.links = shown
	return own
}

// settingFiles are the files the settings of the integrations r describes for the run
// name: the value of each setting <name>_file, a string, absolute, from the working
// directory when it is relative, as the program reads it.
func settingFiles(r *config.Forager) []string {
	var out []string
	if r == nil {
		return nil
	}
	for _, in := range r.Integrations {
		if in.Path == "" {
			continue
		}
		var settings map[string]any
		if json.Unmarshal(in.Settings, &settings) != nil {
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(settings)) {
			v, ok := settings[name].(string)
			if before, file := strings.CutSuffix(name, "_file"); !file || before == "" || !ok || v == "" {
				continue
			}
			if abs, err := filepath.Abs(v); err == nil && !slices.Contains(out, abs) {
				out = append(out, abs)
			}
		}
	}
	return out
}

// runnerVariables name the files a GitHub Actions runner gives a job's steps, which a
// CI step writes to pass values to the job's next steps or to its summary. qory run
// always protects them; wall.step_file_env adds the variables of another CI system.
var runnerVariables = []string{"GITHUB_ENV", "GITHUB_PATH", "GITHUB_OUTPUT", "GITHUB_STATE", "GITHUB_STEP_SUMMARY"}

// runnerFiles are the files [runnerVariables] and then wall.step_file_env of r point at,
// each one set to a path of a file, absolute: through a mount of one, the agent could
// change what the job's next steps or its summary receive. named maps each file to the
// first of the variables that points at it.
func runnerFiles(r *config.Forager) (out []string, named map[string]string) {
	names := runnerVariables
	if r != nil && r.Wall != nil {
		names = slices.Concat(runnerVariables, r.Wall.StepFileEnv)
	}
	named = map[string]string{}
	for _, name := range names {
		v := os.Getenv(name)
		if v == "" {
			continue
		}
		abs, err := filepath.Abs(v)
		if err != nil {
			continue
		}
		if info, err := os.Stat(abs); err == nil && info.Mode().IsRegular() && !slices.Contains(out, abs) {
			out = append(out, abs)
			named[abs] = name
		}
	}
	return out, named
}

// recordLinks is what qory passes Forager for the run records when a link is on the
// way to them: the path of the runs directory runs, absolute, under the state directory
// state, is followed one link at a time, as [configLinks] follows its files, and every
// link on the way outside state goes as its place, [linkPlace], since the agent could
// point it at a directory of its own; shown maps the place back to the link. Where the
// path leads goes too when a link takes it out of state, and the path as it is when it
// loops or cannot be read, which Forager then refuses.
func recordLinks(state, runs string) (files []string, shown map[string]string) {
	resolved, err := filepath.EvalSymlinks(state)
	exists := err == nil
	inside := func(p string) bool { return exists && within(resolved, p) }
	shown = map[string]string{}
	links, target, err := followLinks(runs)
	for _, l := range links {
		if !inside(filepath.Dir(l)) {
			place := linkPlace(l)
			shown[place] = l
			files = append(files, place)
		}
	}
	switch {
	case err != nil:
		files = append(files, runs)
	case target != "" && !inside(target):
		files = append(files, target)
	}
	return files, shown
}

// configLinks is what qory passes Forager for the files it reads from its
// configuration directory dir, absolute, when a link takes one out of it: dir itself,
// forager.yaml, qory.yaml or qory.yml, run-keys/, labels/, runtimes/ and the descriptors
// in it, runtimes/*.yaml in any case, as a disk that ignores case opens them. Each is
// followed from dir as given, one link at a time, each part of its path that is a link
// included, dir's own, and every link on the way and where it leads is one of Forager's
// files, since a mount of either would let the agent change what the next run reads. dir
// is followed even when it, or a part of it, does not exist yet: a link on the way could
// still be pointed at a directory of the agent's. Forager resolves its files through
// links, so a link goes as its place, [linkPlace], and shown maps that back to the link
// for the person. What lies in the resolved dir is left out: dir is one of Forager's files
// itself. A file whose chain ends at a part that does not exist yet is passed as it is,
// and Forager follows it to where the target will be; one whose chain loops or cannot be
// read is passed as it is too, and Forager, unable to resolve it, refuses the run.
func configLinks(dir string) (files []string, shown map[string]string) {
	// Without dir, nothing lies in it yet.
	resolved, err := filepath.EvalSymlinks(dir)
	exists := err == nil
	inside := func(p string) bool { return exists && within(resolved, p) }
	names := append([]string{".", config.ForagerFileName, DescriptorsDir, foragerdir.RunKeysDir, foragerdir.LabelsDir}, config.Names...)
	if entries, err := os.ReadDir(filepath.Join(dir, DescriptorsDir)); err == nil {
		for _, e := range entries {
			if strings.EqualFold(filepath.Ext(e.Name()), ".yaml") {
				names = append(names, filepath.Join(DescriptorsDir, e.Name()))
			}
		}
	}
	shown = map[string]string{}
	add := func(p string) {
		if !slices.Contains(files, p) {
			files = append(files, p)
		}
	}
	for _, name := range names {
		path := filepath.Join(dir, name)
		if _, err := os.Lstat(path); err != nil && name != "." {
			continue
		}
		links, target, err := followLinks(path)
		for _, l := range links {
			if !inside(filepath.Dir(l)) {
				place := linkPlace(l)
				shown[place] = l
				add(place)
			}
		}
		switch {
		case name == ".":
			// dir is passed itself, and Forager follows it.
		case err != nil || target == "":
			add(path)
		case !inside(target):
			add(target)
		}
	}
	return files, shown
}

// maxLinks is how many links [followLinks] follows in one path before it takes the
// path for a loop, as the system does.
const maxLinks = 40

// followLinks follows path, absolute, one link at a time, each part of it that is a link
// included: the links it meets, in order, and where it leads. A part that does not exist
// ends the walk with an empty target. A loop, a part that cannot be read, or more than
// maxLinks links is an error.
func followLinks(path string) (links []string, target string, err error) {
	done := "/"
	rest := strings.Split(path, "/")
	for hops := 0; len(rest) > 0; {
		part := rest[0]
		rest = rest[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			done = filepath.Dir(done)
			continue
		}
		next := filepath.Join(done, part)
		info, err := os.Lstat(next)
		if errors.Is(err, fs.ErrNotExist) {
			return links, "", nil
		}
		if err != nil {
			return links, "", err
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			done = next
			continue
		}
		if hops++; hops > maxLinks {
			return links, "", fmt.Errorf("%s: too many links", path)
		}
		to, err := os.Readlink(next)
		if err != nil {
			return links, "", err
		}
		links = append(links, next)
		if filepath.IsAbs(to) {
			done = "/"
		}
		rest = append(strings.Split(to, "/"), rest...)
	}
	return links, done, nil
}

// linkPlace is the link at path as Forager can compare it: its directory, and its
// name as a pattern that matches that one name. Forager resolves each of its files
// through links, and the link's own path to where it leads, which leaves the link
// unguarded. The pattern names no file, so Forager compares it by name: a mount of
// the link's directory, or of one above it, contains it, and one beside the link in that
// directory does not.
func linkPlace(path string) string {
	dir, name := filepath.Split(path)
	var b strings.Builder
	for i, r := range name {
		special := strings.ContainsRune(`*?[\`, r)
		switch {
		case i == 0:
			b.WriteByte('[')
			if special || strings.ContainsRune(`]-^`, r) {
				b.WriteByte('\\')
			}
			b.WriteRune(r)
			b.WriteByte(']')
		case special:
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return dir + b.String()
}

// Forager's refusals of the places a walled run lists: one that is, contains or lies
// inside one of Forager's files; one inside another of the other mode; one reached
// through a link a walled agent can change that leads out of the place holding it; one
// another walled run, still going or with its containers left, could change, or that
// holds one of its places; and a run that cannot ask the container engine whether an
// earlier walled run is still going.
const (
	codeMountContainsForagerFiles = refusal.MountContainsForagerFiles
	codeMountModeConflict         = "mount_mode_conflict"
	codeMountThroughLink          = "mount_through_link"
	codeMountSharedWithRun        = "mount_shared_with_run"
	codeEngineUnreachable         = "engine_unreachable"
)

// recorded reports whether the run directory dir is there: a run that started has one.
func recorded(dir string) bool {
	_, err := os.Lstat(dir)
	return err == nil
}

// nothingLeftToSend reports whether a run through a separate gateway, closed as closed
// says, nil when it did not open or its close failed, has nothing left to send, so the
// run key kept for it can go: it failed before it made its record, at record, or it
// closed with every event delivered or with its run closed by the gateway. A run that
// made its record and did not close, or that left events undelivered on a run the
// gateway did not close, keeps its key for qory run resend.
func nothingLeftToSend(record string, closed *session.Closed) bool {
	if closed == nil {
		return !recorded(record)
	}
	return closed.Undelivered == 0 || closed.RunClosed
}

// runsDir is the folder of the run records of the checkout at root, under qory's state
// directory: runs/<name>-<hash>, the checkout's name and the first 12 hex digits of the
// SHA-256 of its path, both taken where the path really is, so a checkout reached
// through a link has one folder.
func runsDir(state, root string) (string, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if abs, err = filepath.EvalSymlinks(abs); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(abs))
	return filepath.Join(state, "runs", filepath.Base(abs)+"-"+hex.EncodeToString(sum[:])[:12]), nil
}

// makeRunsDir makes the folder runs, under state, and leaves state, its runs directory
// and the folder mode 0700: the records are this user's alone.
func makeRunsDir(state, runs string) error {
	if err := os.MkdirAll(runs, 0o700); err != nil {
		return err
	}
	for _, d := range []string{state, filepath.Join(state, "runs"), runs} {
		if err := os.Chmod(d, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// passedVariables is the variables named, by name, with their values in this process's
// environment, NAME=value; a name the environment does not set passes nothing. A name
// of Forager's own is refused. A walled run (walled true) also refuses a name that
// [config.CheckAgentName] refuses, see [agentNamePassed].
func passedVariables(names []string, walled bool) ([]string, error) {
	var out []string
	for _, n := range names {
		if config.ForagersOwn(n) {
			return nil, input(fmt.Errorf("--env %s: the variable is Forager's and never the agent's", n))
		}
		if walled {
			if err := agentNamePassed(n); err != nil {
				return nil, err
			}
		}
		if v, ok := os.LookupEnv(n); ok {
			out = withEnv(out, map[string]string{n: v})
		}
	}
	return out, nil
}

// agentNamePassed is the input error of a name of --env, NAME or NAME=value, that
// [config.CheckAgentName] refuses, else nil: its fix, with the words the refusal of
// such a name in wall.env has. The text contains names, never a value. A name whose rest
// after AGENT_ is not a variable's name may hold any byte, so it is quoted: no control
// byte reaches the terminal or the status descriptor as it is.
func agentNamePassed(entry string) error {
	name, _, _ := strings.Cut(entry, "=")
	rest, fault, err := config.CheckAgentName(name)
	if err != nil {
		return err
	}
	shown, rest := accesskey.ShownName(name, false), accesskey.ShownName(rest, false)
	var text string
	switch fault {
	case config.AgentNameFine:
		return nil
	case config.AgentNameEmpty:
		text = fmt.Sprintf("remove %s from --env, or add a name after it, %s", shown, config.TextAgentExample)
	case config.AgentNameInvalid:
		text = fmt.Sprintf("rename %s in --env: %s", accesskey.ShownName(name, true), config.TextAgentShape)
	case config.AgentNameForagers:
		text = fmt.Sprintf("remove %s from --env: --env never sets %s in a walled run", shown, rest)
	default:
		text = credentialInEnv(shown, fault)
	}
	return input(errors.New(exports.Fit(text)))
}

// credentialInEnv is the refusal's text of a value of --env passed by shown when fault is
// [config.AgentNameForgeToken] or [config.AgentNameModelKey]: the gateway gives the agent its
// forge token or its model key. Empty for another fault.
func credentialInEnv(shown string, fault config.AgentFault) string {
	switch fault {
	case config.AgentNameForgeToken:
		return exports.Refuse(fmt.Sprintf("remove %s from --env: %s", shown, config.TextForgeTokenWay), config.TextForgeTokenPlace).Error()
	case config.AgentNameModelKey:
		return exports.Refuse(fmt.Sprintf("remove %s from --env: %s", shown, config.TextModelKeyWay), config.TextModelKeyPlace).Error()
	}
	return ""
}

// wallHelper is the static Linux build of qory the wall mounts into its containers, as
// the relay and the hook forwarder, and qory image check runs as the probe:
// wall.helper, else on Linux exe, the binary running. Elsewhere this binary cannot run in
// a container, and a section without wall.helper is an input error.
func wallHelper(section config.ForagerWall, exe string) (string, error) {
	if section.Helper != "" {
		return section.Helper, nil
	}
	if runtime.GOOS != "linux" {
		return "", input(fmt.Errorf("the container runs qory's Linux build as its relay, its hook forwarder and what starts nested Docker, and this is the %s build; set wall.helper in %s to the Linux one", runtime.GOOS, config.ForagerFileName))
	}
	return exe, nil
}

// newResend builds the resend verb: the last step of a job that started a run, whatever
// happened before it. A record a session made behind a separate gateway goes to that
// gateway with the run key QORY_RUN_KEY holds ([resendThroughGateway]); any other to the
// server.
func newResend() *cobra.Command {
	var wait time.Duration
	var secretFD, keyFD int
	c := &cobra.Command{
		Use:   "resend <run-id>",
		Short: "Send a finished run's record to the server again",
		Long: `Send a finished run's record to the server in ` + config.ForagerFileName + ` again: after a Forager process that
died, or a server that was away. A job runs it last, whatever happened before.

Only what the server has not accepted is sent. When the run started its gateway itself, a
record Forager left open is closed first, unless the server never opened the run. The
containers and networks its wall left are removed. A run that is still running is refused.

The exit status is 0 when the server has everything, or never opened the run, and 1 when
events remain, or the server said stop.

` + resendThroughGatewayHelp + `

--verbose adds nothing here.

More: https://github.com/qoryai/qory/blob/main/docs/run.md#resending-a-runs-record`,
		Example: `  qory run resend "$run_id"             # the last step of a job
  qory run resend "$run_id" --wait 10m  # keep trying for ten minutes`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Every line of the resend, Forager's among them, is masked with the
			// resend's mask list; each secret value joins it as qory reads the value.
			streams := newCommandStreams(cmd.OutOrStdout(), cmd.ErrOrStderr())
			defer streams.flush()
			// As qory run reads it: the access key's descriptor first, and closed.
			var fdKey *accesskey.Key
			if cmd.Flags().Changed(secretFDFlag) {
				k, err := readSecretFD(secretFD)
				if err != nil {
					return err
				}
				fdKey = k
				secretmask.Default().Add(k.Secret())
			}
			key, err := givenRunKey(cmd.Flags().Changed(runKeyFDFlag), keyFD, cmd.InOrStdin())
			if err != nil {
				return err
			}
			if key != nil {
				secretmask.Default().Add(key.value)
			}
			at, conf, err := locateRun(homeOptions{}, key != nil, false, nil)
			if err != nil {
				return err
			}
			r := conf.Forager
			// The key shapes that forager.yaml adds join the mask list of the resend's lines.
			if err := maskAddedShapes(r); err != nil {
				return err
			}
			if err := session.CheckRunID(args[0]); err != nil {
				return input(err)
			}
			state, err := stateDir()
			if err != nil {
				return err
			}
			runs, err := runsDir(state, at.root)
			if err != nil {
				return err
			}
			stderr := streams.errOut
			report := func(line string) { fmt.Fprintln(stderr, "qory run resend:", line) }
			// A record its session made behind a separate gateway goes to that gateway,
			// with the run key, or Forager says it is needed.
			dir := filepath.Join(runs, args[0])
			behind, err := session.BehindGateway(dir)
			if err != nil {
				return err
			}
			if behind {
				// A run this machine registered through gateway.server.via has its run key
				// kept beside forager.yaml, which goes once nothing is left to send.
				if key == nil {
					if key, err = keptRunKey(args[0]); err != nil {
						return err
					}
				}
				sig, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
				defer stop()
				return resendThroughGateway(sig, wait, stderr, r, key, args[0], dir, at.root, report)
			}
			// Any other record goes to the server: one a gateway of the run's own made,
			// which a run key has no part in.
			if key != nil {
				if _, err := os.Lstat(filepath.Join(dir, sink.EventsFile)); err == nil {
					return input(ownGatewayResend(args[0], nil))
				}
				if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
					return input(fmt.Errorf("no run %s is recorded in this checkout", args[0]))
				}
			}
			if r == nil || r.Server == nil {
				return input(fmt.Errorf("%s defines no server to send the record to", config.ForagerFileName))
			}
			if r.Server.Via != nil {
				return ownGatewayViaResend(args[0])
			}
			id, err := identify(r, stderr, "run resend", fdKey)
			if err != nil {
				return err
			}
			server := gatewayServer(r.Server)
			server.AccessKey, server.InstanceID, server.InstanceName = id.key.key, id.instanceID, id.instanceName
			lines := resendLines(report)
			spec := gateway.ResendConfig{
				Dir:     filepath.Join(runs, args[0]),
				Server:  server,
				Version: builtForager(),
				Report:  lines.line,
			}
			sig, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			ctx, cancel := context.WithTimeout(sig, wait)
			defer cancel()
			res, err := gateway.Resend(ctx, spec)
			lines.done(func(kind int) bool {
				switch kind {
				case heldNotOpened:
					return err == nil && res.NotOpened && res.Undelivered == 0
				case heldUndelivered:
					return err == nil && res.Undelivered > 0
				case heldServerStop:
					return err == nil && res.Stopped && res.Undelivered > 0
				}
				return false
			})
			switch {
			case errors.Is(err, gateway.ErrRunning):
				return input(fmt.Errorf("the run %s is running", args[0]))
			case errors.Is(err, os.ErrNotExist):
				return input(fmt.Errorf("no run %s is recorded in this checkout", args[0]))
			case err != nil:
				return explain(err, id)
			}
			reaped := reapWall(sig, r, args[0], report)
			u := ui.New(stderr)
			if res.Completed {
				u.Success("the record had no end, and now ends as %s", endsAs(res.State, res.Reason))
			}
			if reaped > 0 {
				u.Success("removed %d containers and networks the run left", reaped)
			}
			if res.Stopped && res.Undelivered > 0 {
				// The server's signed 410 during this resend: nothing of what was not
				// sent is spooled, and all of it is still in the record's events.jsonl.
				u.Fail(fmt.Errorf("the server wants no more events of the run %s; %d were accepted and %d were not sent; they stay in %s", args[0], res.Sent, res.Undelivered, ui.Short(spec.Dir, at.root)))
				return reported(&exitError{code: 1})
			}
			if res.Stopped && res.Sent == 0 && res.Undelivered == 0 {
				// The server stopped the run during the run, so nothing is sent: Forager's
				// own line says so, and the resend fails.
				return reported(&exitError{code: 1})
			}
			if res.Undelivered > 0 {
				u.Fail(fmt.Errorf("%d events were accepted and %d were not; %s/undelivered contains them", res.Sent, res.Undelivered, ui.Short(spec.Dir, at.root)))
				return reported(&exitError{code: 1})
			}
			if res.NotOpened {
				// The server never accepted the run's registration, or the run had no server: as
				// behind a gateway, nothing failed now, and the resend succeeds. Forager's
				// own line that says so is left out ([resendLines]).
				u.Success("the server never opened run %s, so there is nothing to send; its record stays in %s", args[0], ui.Short(spec.Dir, at.root))
				return nil
			}
			u.Success("%d events were accepted; the server has the whole record", res.Sent)
			return nil
		},
	}
	c.Flags().DurationVar(&wait, "wait", 2*time.Minute, "how long to keep trying a server that does not accept")
	c.Flags().IntVar(&secretFD, secretFDFlag, 0, secretFDUsage)
	c.Flags().IntVar(&keyFD, runKeyFDFlag, 0, runKeyFDUsage)
	return c
}

// resendThroughGatewayHelp is the paragraph of qory run resend's help on a run that went
// through a separate gateway.
const resendThroughGatewayHelp = `A run that went through a separate gateway sends its record to that gateway instead,
with its run key: QORY_RUN_KEY, or, on a machine that registered the run itself, the run
key qory kept for it. The exit status is 0 when nothing is left to send, and 1 when events
remain or the gateway takes no more of them.`

// The kinds of Forager's report lines qory holds back until it knows whether its own
// line says the same: a run that never opened, gateway.ResendNotOpened and
// gateway.ResendNoServer; events the server did not accept; the session stopped at the
// time limit; the run's gateway ending the run, in a run with a gateway of its own; and
// the server's stop, in a resend.
const (
	heldNotOpened = iota + 1
	heldUndelivered
	heldLimit
	heldRunEnds
	heldServerStop
)

// foragerUndelivered is Forager's report line of events the server did not accept,
// "<n> events were not accepted by the server; see <dir>".
var foragerUndelivered = regexp.MustCompile(`^[0-9]+ events were not accepted by the server; see `)

// foragerLimit begins the session's report line of a runtime stopped at the time limit.
const foragerLimit = "the runtime was stopped at the limit of "

// foragerServerStop is Forager's report line of the server's signed 410, which wants no
// more events of the run.
const foragerServerStop = "the server wants no more events of this run; the run goes on"

// heldLines passes Forager's report lines on to report as they come, but holds back the
// ones kind gives a kind, which repeat what qory may say itself, until done. done is
// told which kinds qory says: those lines are left out, and the others passed on, in
// the order they came. Every line kind gives no kind, 0, is passed on at once.
type heldLines struct {
	report func(string)
	kind   func(string) int
	mu     sync.Mutex
	held   []heldLine
}

// heldLine is a line held back, and its kind.
type heldLine struct {
	kind int
	line string
}

// resendLines are the lines of a resend, to the server or behind a gateway: Forager's
// lines that the run never opened, that the server did not accept events, and that the
// server wants no more events of the run, are held back.
func resendLines(report func(string)) *heldLines {
	return &heldLines{report: report, kind: func(l string) int {
		switch {
		case l == gateway.ResendNotOpened || l == gateway.ResendNoServer:
			return heldNotOpened
		case foragerUndelivered.MatchString(l):
			return heldUndelivered
		case l == foragerServerStop:
			return heldServerStop
		}
		return 0
	}}
}

// runLines are the lines of qory run of the run runID: the session's at the time limit,
// the gateway's of events the server did not accept, and the gateway's that it ends the
// run, "run <id>: ...; the run ends...", are held back.
func runLines(report func(string), runID string) *heldLines {
	return &heldLines{report: report, kind: func(l string) int {
		switch {
		case strings.HasPrefix(l, foragerLimit):
			return heldLimit
		case foragerUndelivered.MatchString(l):
			return heldUndelivered
		case strings.HasPrefix(l, "run "+runID+": ") && strings.Contains(l, "; the run ends"):
			return heldRunEnds
		}
		return 0
	}}
}

// line is a Report of Forager's.
func (h *heldLines) line(l string) {
	if k := h.kind(l); k != 0 {
		h.mu.Lock()
		h.held = append(h.held, heldLine{kind: k, line: l})
		h.mu.Unlock()
		return
	}
	h.report(l)
}

// done ends the held lines: those of a kind said says qory says itself are left out,
// and the others passed on.
func (h *heldLines) done(said func(kind int) bool) {
	h.mu.Lock()
	held := h.held
	h.held = nil
	h.mu.Unlock()
	for _, l := range held {
		if said == nil || !said(l.kind) {
			h.report(l.line)
		}
	}
}

// reapWall removes what the run's wall left once its record is no longer held, when r
// has a wall, within ctx: the wait the signals allow, not the one a delivery may have
// used up. It returns how many containers and networks it removed; a failure is
// reported.
func reapWall(ctx context.Context, r *config.Forager, runID string, report func(string)) int {
	if r.Wall == nil {
		return 0
	}
	reaped, err := (&wall.Docker{Command: r.Wall.Command}).Reap(ctx, runID)
	if err != nil {
		report("removing what the wall left: " + err.Error())
	}
	return reaped
}

// reallyWithin is [within] by where both paths really are: a temporary directory and a
// home are often reached through a link.
func reallyWithin(root, path string) bool {
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	if p, err := filepath.EvalSymlinks(path); err == nil {
		path = p
	}
	return within(root, path)
}

// The arguments that select the hidden verbs the wall runs from the qory binary: the
// relay, the start of a nested Docker, the hook forwarder, which also runs on this
// machine without a wall, the preparation of the working folder qory run fetched the
// run's code into, the exec step that starts the launch with the names nothing sets
// unset, the program that keeps the setup container running, and the runner of a setup
// command inside the wall; [agentEnvArgs] selects agent-env, which starts the agent of
// a walled run of Claude Code. Each verb carries [inWall], so no look for a
// release runs inside a container.
var (
	relayArgs        = []string{"run", "relay"}
	nestArgs         = []string{"run", "nest"}
	forwardArgs      = []string{"run", "forward"}
	prepareArgs      = []string{"run", "prepare"}
	execArgs         = []string{"run", "exec"}
	holdArgs         = []string{"run", "hold"}
	setupCommandArgs = []string{"run", "setup-command"}
)

// inWall is the annotation of a verb that runs inside a container.
const inWall = "qory.dev/in-wall"

// newRelay builds the hidden relay verb, what the wall starts in the relay's container
// from qory's own binary: it listens on a port for each forward, port=host:port, and
// copies every connection to that address, the gateway's proxy. It is the one peer the
// runtime's container reaches.
func newRelay() *cobra.Command {
	return &cobra.Command{
		Use:         "relay port=host:port...",
		Short:       "Forward the wall's fixed ports to the run's proxy",
		Hidden:      true,
		Annotations: map[string]string{inWall: "relay"},
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return wall.Relay(ctx, args, cmd.OutOrStdout())
		},
	}
}

// newNest builds the hidden nest verb, what the wall starts from the qory binary as the
// entry point of a session's container with a Docker daemon, and of every container
// under sysbox-runc: it runs as the container's root, which is not the host's root.
// sysbox-runc maps it to another user, and under runc the user namespace of the pod that
// qory and its Docker engine run in does. With --dir and the working folder, which the wall
// passes, it starts dockerd and the filter on the daemon's socket, then starts the launch
// as the agent's user and stays its parent; with --no-daemon it drops every capability
// and executes the launch as the agent's user. Its arguments, --dir folder or
// --no-daemon, under sysbox-runc on Linux --outer-userns with the id of the user namespace
// that the container must not have, --user uid:gid, -- and the launch, go to [wall.Nest]
// as they are, so it parses no flag of its own. They are the last of the command line, as
// [wall.Nest] needs to start the filter by running the same binary with --filter in their
// place. It returns only on an error. Forager's app container runs it with --hold, and in
// the other modes of [wall.Nest], such as --copy for the app's files, and the wall starts a
// launch whose values have a line break through its --env-lines form.
func newNest() *cobra.Command {
	return &cobra.Command{
		Use:                "nest (--dir folder | --no-daemon) [--outer-userns id] --user uid:gid -- command [argument...]",
		Short:              "Start the agent as its user, with nested Docker for --dir",
		Hidden:             true,
		Annotations:        map[string]string{inWall: "nest"},
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return wall.Nest(args)
		},
	}
}

// newExec builds the hidden exec verb, what Forager starts a walled run's launch
// through, SessionSpec.Exec, when the run has names to unset: it removes the names each
// --unset gives from its environment and executes the program after -- in its place,
// with its arguments unchanged, as [session.Exec] does. It parses no flag, so the
// launch's words reach the program as given. It returns only on an error,
// exiting as a shell does: 2 for arguments it cannot read, 127 for a program it does
// not find and 126 for one it cannot execute, its reason on stderr.
func newExec() *cobra.Command {
	return &cobra.Command{
		Use:                "exec [--unset name]... -- command [argument...]",
		Short:              "Start the launch with the names nothing sets unset",
		Hidden:             true,
		Annotations:        map[string]string{inWall: "exec"},
		DisableFlagParsing: true,
		Run: func(cmd *cobra.Command, args []string) {
			os.Exit(session.Exec(args, os.Stderr))
		},
	}
}

// newForward builds the hidden forward verb, the command qory run installs as the
// runtime's hook: it reads the hook's input from stdin and hands it to the run that
// installed it, over the socket the run named in the environment. It prints nothing
// and exits 0 whatever happened, so a runtime never sees a decision in it; a failure
// goes to stderr, which a runtime shows only for a hook that failed.
func newForward() *cobra.Command {
	return &cobra.Command{
		Use:         "forward",
		Short:       "Forward a hook's input to the run that installed it",
		Hidden:      true,
		Annotations: map[string]string{inWall: "forward"},
		Args:        noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := session.Forward(cmd.Context(), cmd.InOrStdin()); err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), "qory run forward:", err)
			}
			return nil
		},
	}
}

// prepareSeed is where qory run prepare looks for a prebuilt image's copy of the run's
// repository, [preparation.Seed]; a test points it elsewhere.
var prepareSeed = preparation.Seed

// newPrepare builds the hidden prepare verb, the setup command of a walled run whose run
// configuration lists repositories, [setupCommands]: it runs from the qory binary as the
// agent's user, in the working folder, in the setup container or, with wall.setup
// inside, in the agent's container before the agent. qory run fetched the repositories
// [preparation.EnvRepositories] names from the host [preparation.EnvSystem] names into
// the working folder on this machine, before the setup, so the verb fetches nothing:
// when the first variable names repositories, it adds to the working folder the files of
// the image's copy at [prepareSeed] that the fetched commit does not track, when there
// is a copy, as [preparation.Prepare] has it, then runs the start commands of the run's
// repository, as [preparation.StartLogged] has them, with a file that it copies to the
// verb's stderr as their stdout and stderr; it does neither when the variable is unset
// or empty. The verb runs as the agent's user in a container of the run's image, as the
// image's programs and the start commands do, so it guards against what the image and
// the repository's files leave in place, not against a repository that acts against it,
// such as through a program the start commands leave running; against that, the
// boundary is the wall. It prints its lines on stderr, what it did or why it failed, and
// exits non-zero on a failure, which fails its setup step, so the agent does not start.
func newPrepare() *cobra.Command {
	c := &cobra.Command{
		Use:         "prepare",
		Short:       "Prepare the working folder qory run fetched the run's repositories into",
		Hidden:      true,
		Annotations: map[string]string{inWall: "prepare"},
		Args:        noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			// Its lines and the start commands' output are masked with the process's mask
			// list, which replaces the value of a URL's signature or token.
			stderr := secretmask.Default().Writer(cmd.ErrOrStderr())
			defer stderr.Flush()
			listed, err := preparation.Prepare(ctx, ".", prepareSeed, os.Getenv, stderr)
			if err == nil && listed {
				err = preparation.StartLogged(ctx, ".", os.Environ(), stderr)
			}
			if err != nil {
				fmt.Fprintln(stderr, err)
				return reported(err)
			}
			return nil
		},
	}
	return c
}

// newHold builds the hidden hold verb, the entry point the wall starts the setup
// container with from the qory binary, [wall.Docker.HoldArgs]: it runs [wall.Hold], so
// the container and the services the setup commands start keep running until the run
// closes and the wall stops the container, with SIGTERM.
func newHold() *cobra.Command {
	return &cobra.Command{
		Use:         "hold",
		Short:       "Keep the setup container running until the run closes",
		Hidden:      true,
		Annotations: map[string]string{inWall: "hold"},
		Args:        noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return wall.Hold(ctx)
		},
	}
}

// newSetupCommand builds the hidden setup-command verb, SessionSpec.SetupRunner of a run
// with wall.setup inside: Forager's script starts it inside the agent's container once
// for each setup command, with the command's number, -- and the command's words, and it
// runs the command and reports it on the run's socket, as [session.RunSetupCommand]
// does. It parses no flag, so the command's words reach it as given, and exits with the
// command's exit status, or 125 when it cannot run the command or reach the socket.
func newSetupCommand() *cobra.Command {
	return &cobra.Command{
		Use:                "setup-command number -- command [argument...]",
		Short:              "Run one setup command inside the wall and report it to the run",
		Hidden:             true,
		Annotations:        map[string]string{inWall: "setup-command"},
		DisableFlagParsing: true,
		Run: func(cmd *cobra.Command, args []string) {
			os.Exit(session.RunSetupCommand(args, os.Stderr))
		},
	}
}

// setupStep is the name of the setup step of qory run prepare.
const setupStep = "prepare"

// textCheckoutOnlyNoLinks starts the line of [checkoutOnlyLine] for a run that has no
// links with --wall none as well.
const textCheckoutOnlyNoLinks = "remove --home, harness.home and harness.links: none, and "

// textCheckoutOnlyCompose starts the line of [checkoutOnlyLine] for a run that would follow
// a last compose at .qory/harness that wrote no links, so --wall none alone gives none.
const textCheckoutOnlyCompose = "run qory harness compose, then "

// textCheckoutOnly is the line of [checkoutOnlyLine].
const textCheckoutOnly = "run with --wall none for %s's %s: a walled run has the harness in a home outside the checkout, and %s reads those from the checkout."

// checkToolsStep is the name of the setup step that checks the programs of the git
// session.
const checkToolsStep = "Check tools"

// setupCommands are the setup commands of a walled run whose run configuration lists
// repositories: qory run prepare, in one setup step, which adds the image's copy of the
// run's repository and then runs the start commands of the repository's development
// container configuration. With gitSession set, for a run that has a git session after the
// agent, the step [checkToolsStep] comes first, so an image with no program of that
// session stops the run before the agent.
func setupCommands(gitSession bool) []session.SetupCommand {
	var commands []session.SetupCommand
	if gitSession {
		commands = append(commands, session.SetupCommand{Name: checkToolsStep, Args: []string{"/bin/sh", "-c", image.SessionCheckScript()}})
	}
	return append(commands, session.SetupCommand{Name: setupStep, Args: append([]string{wall.HelperPath}, prepareArgs...)})
}

// toolFixes is what a person reads of err, a step [checkToolsStep] of the run with the
// record dir that failed in the setup container: the step's install lines from
// session.jsonl, which has the step's output, since [session.SetupError] has only its exit
// status. The run's image writes that output, so [image.SessionCheckFixes] keeps only the
// lines of the check. A docker exec with no /bin/sh exits 127 and the step prints nothing,
// so that is the line for sh. It is nil for another error, and for a step with no line,
// also for exit 126, where docker could not run the command for another cause, such as the
// image's architecture. [session.SetupError] then reports the step.
func toolFixes(dir string, err error) []string {
	var exited *session.SetupError
	if !errors.As(err, &exited) || exited.Name != checkToolsStep {
		return nil
	}
	var fixes []string
	if text, ok := stepStderr(dir, exited.Step); ok {
		fixes = image.SessionCheckFixes(string(text))
	}
	if fixes == nil && exited.ExitCode == 127 {
		fixes = []string{image.SessionShellFix()}
	}
	return fixes
}

// stepStderr is the stderr of the step numbered step of the run with the record dir, from
// its session.jsonl; ok is false when that file cannot be read.
func stepStderr(dir string, step int) (text []byte, ok bool) {
	data, err := os.ReadFile(filepath.Join(dir, "session.jsonl"))
	if err != nil {
		return nil, false
	}
	for line := range bytes.Lines(data) {
		var ev struct {
			Type string `json:"type"`
			Data struct {
				Stream string `json:"stream"`
				Bytes  string `json:"bytes"`
				Step   int    `json:"step"`
			} `json:"data"`
		}
		if json.Unmarshal(line, &ev) != nil || ev.Type != event.RunLog || ev.Data.Step != step || ev.Data.Stream != "stderr" {
			continue
		}
		if chunk, err := base64.StdEncoding.DecodeString(ev.Data.Bytes); err == nil {
			text = append(text, chunk...)
		}
	}
	return text, true
}

// runSetup makes the setup of a walled run whose run configuration lists repositories,
// once its session's spec is made and before the session joins. With wall.setup inside,
// the setup commands go into the session's spec, and Forager runs them inside the
// agent's container through qory run setup-command before the agent starts. Outside,
// the default, run.Setup runs them now in the setup container, a separate container of
// the run's image on the wall's network, which runs until the run closes, or on a read
// run until [removeSetup]. The setup container is checked and limited as the session is:
// it gets the session's working folder, ForagerFiles, Written and Limits, and the setup's
// variables, see [setupEnv]. Inside, the setup commands get the agent's environment, in
// which only the AGENT_ values of the server, --env and wall.env are.
// gitSession is what [setupCommands] takes. list is the list the fetch took, as
// [runList.setupValue] has it: outside, it is the setup container's
// [preparation.EnvRepositories], so qory run prepare reads what was fetched, target first,
// and not the server's value. A run whose list the fetch cut is a read run, whose setup is
// always outside, see [readOnlyCheckout]. Inside, the agent's container has the server's
// value: Forager reserves the name.
func runSetup(ctx context.Context, run openedRun, spec *runSpec, gitSession bool, list string) error {
	commands := setupCommands(gitSession)
	if spec.setupWhere == config.SetupInside {
		spec.SessionSpec.Setup = commands
		spec.SetupRunner = append([]string{wall.HelperPath}, setupCommandArgs...)
		return nil
	}
	env, err := setupEnv(run, spec)
	if err != nil {
		return err
	}
	spec.setupContainer = true
	if list != run.Repositories() {
		env = withEnv(env, map[string]string{preparation.EnvRepositories: list})
	}
	return run.Setup(ctx, session.SetupSpec{
		Dir:          spec.Dir,
		Env:          env,
		Commands:     commands,
		ForagerFiles: spec.ForagerFiles,
		Written:      spec.Written,
		Limits:       spec.Limits,
		Unprivileged: spec.unprivilegedSetup,
	})
}

// setupEnv is the variables of the setup container outside, after the ones Forager puts
// first, the wall's and the run's placeholders: the setup's, as [session.Run.SetupEnv]
// resolves them for the session's spec, with the deny lists and the placeholders of the
// join applied. The server's, --env's and wall.env's values are in them under their
// names, and a value of an AGENT_X name as X when no value of X is set. They contain the
// server's values of [preparation.EnvSystem] and [preparation.EnvRepositories] when it
// sets them, which qory run prepare reads. SetupEnv's error is the one the join would
// return. A variable_reserved or placeholder_conflict refusal is [setupVariableError]
// when wall.env or --env passes every refused name and neither LaunchFixed nor
// LaunchDefaults, the harness's values, sets any of them. Forager's refusal cites each
// name as it was passed, AGENT_X and not X, the form wall.env and --env have. Any other
// error is SetupEnv's as it is: setupWork gives a mount refusal the line a join's gets,
// and qory run prints every other one after its mark.
func setupEnv(run openedRun, spec *runSpec) ([]string, error) {
	env, err := run.SetupEnv(spec.SessionSpec)
	if err == nil {
		return env, nil
	}
	var ref *session.Refusal
	if !errors.As(err, &ref) || ref.Code != refusal.VariableReserved && ref.Code != refusal.PlaceholderConflict || len(ref.Names) == 0 {
		return nil, err
	}
	passed := slices.Concat(envNames(spec.Variables.Machine), envNames(spec.Variables.Run))
	harness := slices.Concat(envNames(spec.LaunchFixed), envNames(spec.LaunchDefaults))
	for _, name := range ref.Names {
		if !slices.Contains(passed, name) || slices.Contains(harness, name) {
			return nil, err
		}
	}
	return nil, &setupVariableError{names: ref.Names, err: err}
}

// envNames is the names of env, NAME=value.
func envNames(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		out = append(out, name)
	}
	return out
}

// setupVariableError is SetupEnv's refusal of variables of wall.env or --env, names,
// as the setup of a walled run gets them: the fix first, then Forager's text. It
// unwraps to the refusal.
type setupVariableError struct {
	names []string
	err   error
}

func (e *setupVariableError) Error() string {
	return "leave " + strings.Join(e.names, ", ") + " out of wall.env and --env, then run again: " + e.err.Error()
}

func (e *setupVariableError) Unwrap() error { return e.err }

// setupWhere is run.started's setup for where, wall.setup's value.
func setupWhere(where string) string {
	if where == config.SetupInside {
		return event.SetupInside
	}
	return event.SetupOutside
}

// ownHome refuses a launch whose report contains a home other than the one qory computes
// for the checkout: the home is a mount of a walled run, and the report can be one a
// repository committed or a walled agent wrote, so it supplies no path a run mounts. qory
// run composes the home itself, and checks only the checkout, see [checkoutsHome]. The
// home in at is [placesFor]'s, or --home's when that names a composed home; then the
// checkout comes from the report beside it, and has to be the one the home is composed
// for: a home inside it is its .qory/harness, and one outside is named by its
// [checkout.Key]. Two paths to one directory are one home. what names the verb's use of
// the home, such as "a launch", and refused is what it does not do, such as "qory prints
// no launch".
func ownHome(at places, rep report.Report, what, refused string) error {
	if !composedFor(at.root, at.home) {
		return input(fmt.Errorf("the harness report %s names the checkout %s, and %s is not that checkout's home; %s uses only its checkout's home, so %s. Run qory harness compose again", exports.Value(ui.Short(at.report, at.root), false), at.root, exports.Value(at.home, false), what, refused))
	}
	if !samePath(rep.Home, at.home) {
		return input(fmt.Errorf("the harness report %s names the home %s, and this checkout's home is %s; %s uses only the home qory computes, so %s. Run qory harness compose again", exports.Value(ui.Short(at.report, at.root), false), exports.Value(rep.Home, false), exports.Value(at.home, false), what, refused))
	}
	return nil
}

// checkoutsHome refuses a run whose --home is a composed home whose report, beside it, is
// for a checkout whose home it is not. The run would compose for that checkout and
// mount it, and the report can be one a repository committed or a walled agent wrote, so
// it chooses no checkout the run mounts. A home found by no report is the checkout's.
func checkoutsHome(at places) error {
	if composedFor(at.root, at.home) {
		return nil
	}
	return input(fmt.Errorf("remove the harness report %s, or give --home the home of the checkout %s. The report is for that checkout, and %s is not its home; a run uses only its checkout's home, so the run does not start", exports.Value(at.report, false), at.root, exports.Value(at.home, false)))
}

// composedFor reports whether home is where a compose puts the home of the checkout at
// root: its .qory/harness inside it, or a directory named by its [checkout.Key] outside.
func composedFor(root, home string) bool {
	if within(root, home) {
		return home == filepath.Join(root, config.DefaultHome)
	}
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	return filepath.Base(home) == checkout.Key(root)
}

// samePath reports whether two absolute paths name one place: the same path, or the
// same once their links are resolved.
func samePath(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

// userHome refuses a walled run whose home a qory.yaml other than the configuration
// directory's moves: behind a wall the home is a mount, so harness.home comes from the
// qory.yaml in [config.UserDir] alone. The checkout's file, or an ancestor directory's,
// may be one a walled agent can write, through the workspace or a writable mount. A
// value in another file that leaves the home where the configuration directory's file
// alone puts it is harmless and passes. With no configuration directory, any other file
// that sets harness.home is refused, as the run records are with no state directory.
// With no harness.home in the configuration directory's file, the home is [cacheHomes].
func userHome(at places, conf config.Config) error {
	origin := conf.Origin("harness.home")
	yours := ""
	dir, err := config.UserDir()
	if err != nil {
		return input(err)
	}
	if dir != "" {
		f, err := config.FileIn(dir)
		if err != nil {
			return input(err)
		}
		yours = f
		if yours == "" {
			yours = filepath.Join(dir, config.FileName)
		}
	}
	if origin == config.Default || origin == yours {
		return nil
	}
	if yours == "" {
		return fmt.Errorf("no configuration directory: set HOME or XDG_CONFIG_HOME")
	}
	own, err := config.LoadUser()
	if err != nil {
		return input(err)
	}
	mine := conf
	mine.Home = own.Home
	if mine, err = withCacheHome(at.root, mine); err != nil {
		return err
	}
	if want, err := placesFor(at.root, mine, homeOptions{}); err == nil && samePath(want.home, at.home) {
		return nil
	}
	file := ui.Short(origin, "")
	if filepath.Dir(origin) == at.root {
		file = "the checkout's " + filepath.Base(origin)
	}
	return input(fmt.Errorf("%s sets harness.home, and a walled run takes the home from %s alone, so the run does not start. Set harness.home in %s, or remove it from %s", file, ui.Short(yours, ""), ui.Short(yours, ""), file))
}

// resolveLaunch is what qory harness launch and qory run share: the runtime, named or
// the one the harness is composed for, and its launch spec from the runtime's template
// with harness.launch over it, resolved against home, and the effort the harness was
// composed with in the place the runtime's descriptor lists. The report supplies the
// runtimes composed, the effort and the harness's variables, each a default.
func resolveLaunch(rep report.Report, conf config.Config, runtime, home string) (string, render.Launch, error) {
	name := runtime
	if name == "" {
		if len(rep.Target.Runtimes) != 1 {
			return "", render.Launch{}, input(fmt.Errorf("the harness is composed for %s; --runtime selects which to start", strings.Join(accesskey.ShownNames(rep.Target.Runtimes), ", ")))
		}
		name = rep.Target.Runtimes[0]
	}
	if !slices.Contains(rep.Target.Runtimes, name) {
		return "", render.Launch{}, input(fmt.Errorf("the harness is not composed for %s; composed: %s", accesskey.ShownName(name, false), strings.Join(accesskey.ShownNames(rep.Target.Runtimes), ", ")))
	}
	rt, err := render.Lookup(name)
	if err != nil {
		return "", render.Launch{}, input(err)
	}
	launch, err := render.LaunchFor(rt, home, launchOverride(conf.Launch, name), report.ComposeVars(rep.LaunchEnv[name]))
	if err != nil {
		return "", render.Launch{}, input(err)
	}
	launch = withShellCallCap(launch, limitsIn(foragerList, name))
	return name, withRunEffort(launch, name, rep.Target.Effort), nil
}

// launchOverride is harness.launch.<runtime> as a template over the runtime's own, nil
// when the configuration has none.
func launchOverride(launch map[string]config.Launch, runtime string) *render.Template {
	l, ok := launch[runtime]
	if !ok {
		return nil
	}
	return &render.Template{Command: l.Command, Args: l.Args, Env: l.Env}
}

// splitAtDash is the runtime named before -- , if one was, and the arguments after it.
func splitAtDash(cmd *cobra.Command, args []string) (string, []string) {
	dash := cmd.ArgsLenAtDash()
	if dash < 0 {
		dash = len(args)
	}
	runtime := ""
	if dash == 1 {
		runtime = args[0]
	}
	return runtime, args[dash:]
}

// withEnv is base with the variables of m set, replacing any of the same names.
func withEnv(base []string, m map[string]string) []string {
	if len(m) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(m))
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if _, ok := m[name]; !ok {
			out = append(out, kv)
		}
	}
	for _, k := range sortedKeys(m) {
		out = append(out, k+"="+m[k])
	}
	return out
}

// isTerminal reports whether a stream is a terminal.
func isTerminal(v any) bool {
	f, ok := v.(*os.File)
	return ok && term.IsTerminal(f.Fd())
}

// exitError carries a runtime's exit status out of qory run: the process exits with
// it, and the message was printed already, so it matches [ErrReported] through
// [reported].
type exitError struct{ code int }

// Error returns the message with the status.
func (e *exitError) Error() string { return fmt.Sprintf("the runtime exited %d", e.code) }

// ExitStatus is the status the process exits with.
func (e *exitError) ExitStatus() int { return e.code }

// exitStatus is the status an error asks for, when it is an [exitError].
func exitStatus(err error) (int, bool) {
	var e *exitError
	if errors.As(err, &e) {
		return e.code, true
	}
	return 0, false
}

// exitStatusOf reports whether err is an [exitError].
func exitStatusOf(err error) bool {
	_, ok := exitStatus(err)
	return ok
}

// composeForRun composes the harness of a qory run before its session starts: the
// compose of qory harness compose, with the flags o contains and the run's runtime as its
// --runtime, into the home at that the run starts on. It returns what it composed.
// inCheckout is set for a run given a run key, see [extendsInCheckout], and walled for a
// run behind a wall, whose home contains copies of the modules' files, see [copies], as
// the home of a run whose harness is hidden, o.hidden, does. stdout is the agent's, so the
// compose prints there nothing; on stderr it prints a collision as compose does, a line
// per git source whose remote could not be reached, and its result line last.
func composeForRun(stderr io.Writer, o composeOptions, at places, runtime string, inCheckout, walled bool) (*composed, error) {
	o.runtime, o.at, o.run, o.inCheckout, o.walled = runtime, &at, true, inCheckout, walled
	c, err := composeHome(io.Discard, stderr, o)
	if err != nil {
		return nil, err
	}
	for _, w := range c.warnings {
		fmt.Fprintln(stderr, "qory run:", w)
	}
	names := make([]string, 0, len(c.targets))
	for _, rt := range c.targets {
		names = append(names, rt.Name())
	}
	fmt.Fprintf(stderr, "qory run: composed %s from %s for %s\n", count(len(c.rep.Entries), "entry", "entries"), count(len(c.rep.Modules), "module", "modules"), strings.Join(names, ", "))
	return c, nil
}

// checkoutOnlyLine is the line of a walled run of the runtime name, whose program reads
// parts of the composed harness from the checkout alone, see [render.CheckoutOnly]. A run
// that has no links with --wall none as well puts [textCheckoutOnlyNoLinks] or
// [textCheckoutOnlyCompose] before it.
func checkoutOnlyLine(name string, parts []string) string {
	listed := parts[len(parts)-1]
	if len(parts) > 1 {
		listed = strings.Join(parts[:len(parts)-1], ", ") + " and " + listed
	}
	return fmt.Sprintf(textCheckoutOnly, name, listed, name)
}

// harnessSources is the harness's git sources a compose resolved, each with the full
// commit it used, as the session records them: the stack res extends, when it is a git
// source, then each module's git source in stack order, each source once. A source is
// as the report writes it, the password of a URL's user part printed as (hidden); in
// the compose of a harness whose addresses no text shows, n, a source is its name, such
// as base of the workspace's harness or module tools, as [source.Named.Of] has it, once
// per name and commit. Path sources have no commit and are left out; nil when no source
// is a git source.
func harnessSources(res *compose.Result, n *source.Named) []session.HarnessSource {
	var out []session.HarnessSource
	seen := map[string]bool{}
	add := func(src, commit string) {
		key := src
		if phrase, ok := namedOf(n, src); ok {
			src, key = strings.TrimPrefix(phrase, "the "), phrase+"@"+commit
		}
		src = exports.HideURLs(src)
		if commit == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, session.HarnessSource{Source: src, Commit: commit})
	}
	if res.Base != nil {
		add(res.Base.Source, res.Base.Commit)
	}
	for _, m := range res.Modules {
		add(m.Source, m.Commit)
	}
	return out
}

// namedOf is the phrase of src, a git source as a compose's result has it, in the
// compose n of a harness whose addresses no text shows, as [source.Named.Of] has it; ok
// is false for n nil and for a source not recorded.
func namedOf(n *source.Named, src string) (string, bool) {
	if n == nil {
		return "", false
	}
	return n.Of(src)
}
