package cmd

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/gateway"
	"github.com/qoryai/forager/refusal"
	"github.com/qoryai/forager/server"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/membersession"
	"github.com/qoryai/qory/internal/parserfetch"
	devimage "github.com/qoryai/qory/internal/prebuild"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/runcopy"
	"github.com/qoryai/qory/internal/runtimeinstall"
	"github.com/qoryai/qory/internal/stack"
)

// SetWriteLabels makes qory run keep a checkout's labels with f, and returns what
// restores the default.
func SetWriteLabels(f func(d foragerdir.Dir, root string, l foragerdir.Labels) error) func() {
	writeLabels = f
	return func() { writeLabels = foragerdir.Dir.WriteLabels }
}

// SetAfterStep makes every enrolment stop after the steps that follow the server's
// answer as f says, and returns what restores the default.
func SetAfterStep(f func(step string) error) func() {
	afterStep = f
	return func() { afterStep = func(string) error { return nil } }
}

// SetResendSession makes qory run resend of a run behind a separate gateway hand the spec
// of its resend to f in place of sending, and end with what f returns; it returns what
// restores the default.
func SetResendSession(f func(session.ResendSpec) (session.ResendResult, error)) func() {
	resendSession = func(_ context.Context, spec session.ResendSpec) (session.ResendResult, error) { return f(spec) }
	return func() { resendSession = session.Resend }
}

// SetStartGateway makes qory gateway, and a qory run with no separate gateway, hand the
// configuration of the gateway to f in place of starting it, and end with what f returns;
// it returns what restores the default.
func SetStartGateway(f func(gateway.Config) error) func() {
	startGateway = func(_ context.Context, cfg gateway.Config) (*gateway.Gateway, error) { return nil, f(cfg) }
	return func() { startGateway = gateway.Start }
}

// SetBeforeStartGateway makes qory gateway, and a qory run with no separate gateway, call f
// before they start the gateway, and returns what restores the default.
func SetBeforeStartGateway(f func()) func() {
	startGateway = func(ctx context.Context, cfg gateway.Config) (*gateway.Gateway, error) {
		f()
		return gateway.Start(ctx, cfg)
	}
	return func() { startGateway = gateway.Start }
}

// ShortenSocketGrace has every run's socket keep accepting for d after the runtime
// exits, in place of Forager's 200 ms, and returns what restores the default.
func ShortenSocketGrace(d time.Duration) func() {
	before := socketGrace
	socketGrace = d
	return func() { socketGrace = before }
}

// SetPrepareSeed makes qory run prepare look for the image's copy of the run's
// repository at dir, and returns what restores the default.
func SetPrepareSeed(dir string) func() {
	before := prepareSeed
	prepareSeed = dir
	return func() { prepareSeed = before }
}

// SetJoinSession makes qory run hand the spec of each session to f before the session
// joins its run, and returns what restores the default.
func SetJoinSession(f func(session.SessionSpec)) func() {
	before := joinSession
	joinSession = func(r openedRun, ctx context.Context, spec session.SessionSpec) (*session.Result, error) {
		f(spec)
		return before(r, ctx, spec)
	}
	return func() { joinSession = before }
}

// SetJoinResult makes the join of each run return what f returns, with no session, as a
// session that ended that way does, and returns what restores the default.
func SetJoinResult(f func(session.SessionSpec) (*session.Result, error)) func() {
	before := joinSession
	joinSession = func(_ openedRun, _ context.Context, spec session.SessionSpec) (*session.Result, error) {
		return f(spec)
	}
	return func() { joinSession = before }
}

// afterOfRuns is what [nowhere.RunAfter] runs, nil for a step that ran no program, see
// [SetRunAfter].
var afterOfRuns func(context.Context, session.AfterSpec) (*session.AfterResult, error)

// SetRunAfter makes f the after step of each run with no Real, and returns what restores the
// default: a step that succeeded and ran no program.
func SetRunAfter(f func(context.Context, session.AfterSpec) (*session.AfterResult, error)) func() {
	before := afterOfRuns
	afterOfRuns = f
	return func() { afterOfRuns = before }
}

// SetLaterSessions makes the push step after a run's session stand in for a run of more
// sessions: after the step, each of sessions runs in turn, as the next session's agent,
// and the push step runs again after it. A step that fails ends the loop, and the run
// closes with what the last step returned. It returns what restores the default.
func SetLaterSessions(sessions ...func()) func() {
	before := pushAfterSession
	pushAfterSession = func(p *sessionPush, ending *pushEnding, out session.Outcome) (session.Outcome, error) {
		closed, err := before(p, ending, out)
		for _, agent := range sessions {
			// A run that ended at Qory Apiary or the gateway starts no later session.
			if err != nil || p.ended != "" {
				break
			}
			agent()
			// The suite and the hooks are session 1's.
			p.tests = nil
			closed, err = before(p, ending, out)
		}
		return closed, err
	}
	return func() { pushAfterSession = before }
}

// SetCheckedHeadOneBack has the check of the outputs before the push take each repository
// one commit back from the head that the push leaves, as when the head that lands differs
// from the local head. It returns what restores the default.
func SetCheckedHeadOneBack() func() {
	before := outputsBeforePush
	outputsBeforePush = func(o *runOutputs, ref string, version []preparation.Repository) error {
		for i := range version {
			if n := len(version[i].Commits); n > 1 {
				version[i].Commits = version[i].Commits[:n-1]
				version[i].Commit = version[i].Commits[n-2].Commit
			}
		}
		return before(o, ref, version)
	}
	return func() { outputsBeforePush = before }
}

// SetOnOutputsCheck calls f when the check of the outputs before the push starts. It returns
// what restores the default.
func SetOnOutputsCheck(f func()) func() {
	before := outputsBeforePush
	outputsBeforePush = func(o *runOutputs, ref string, version []preparation.Repository) error {
		f()
		return before(o, ref, version)
	}
	return func() { outputsBeforePush = before }
}

// SetStepAfterEnd makes the push step after a run's session stand in for a loop that calls
// the step again after the run ended: when a step leaves the run ended, agent runs as a
// later session would, and the step runs once more. again receives what that second call
// returned. It returns what restores the default.
func SetStepAfterEnd(agent func(), again func(session.Outcome, error)) func() {
	before := pushAfterSession
	pushAfterSession = func(p *sessionPush, ending *pushEnding, out session.Outcome) (session.Outcome, error) {
		closed, err := before(p, ending, out)
		if p.ended != "" {
			agent()
			again(before(p, ending, out))
		}
		return closed, err
	}
	return func() { pushAfterSession = before }
}

// hostGitFolder is the folder of this machine's git, for the PATH of a git session in a
// test: the run's image has its git in other folders. The session's first argument after
// the script file is that PATH, and for a script given with -c, the fourth argument.
func hostGitFolder(spec session.SessionSpec) (session.SessionSpec, error) {
	path, err := exec.LookPath("git")
	if err != nil {
		return spec, err
	}
	folders := filepath.Dir(path) + ":/usr/bin:/bin"
	spec.Args = slices.Clone(spec.Args)
	if spec.Args[0] == "-c" {
		spec.Args[3] = folders
	} else {
		spec.Args[1] = folders
	}
	spec.Env = slices.Clone(spec.Env)
	for i, e := range spec.Env {
		if strings.HasPrefix(e, "PATH=") {
			spec.Env[i] = "PATH=" + folders
		}
	}
	return spec, nil
}

// RunGitSessionsOnHost makes every git session of a test run as a process on this machine,
// since a test has no image with git and runs no docker. A test that wants another end of the
// session uses [SetGitSession].
func RunGitSessionsOnHost() {
	runGitContainer = containerOf(GitSessionOnHost)
}

// gitContainerSession is the git container c as the spec of a session, which a test of the git
// session reads: its program, its environment and its folder, the binds and the writer of its
// lines.
func gitContainerSession(c gitContainer) session.SessionSpec {
	return session.SessionSpec{
		Command: c.Session.Command, Args: c.Session.Args, Env: c.Session.Env, Dir: c.Session.Dir,
		Mounts: c.Mounts, Stdin: strings.NewReader(""), Stdout: c.Output, Stderr: c.Output,
	}
}

// containerOf is a [runGitContainer] that ends as f ends: an error is a container that did
// not start, a result that timed out one past its limit, and otherwise its exit code.
func containerOf(f func(context.Context, session.SessionSpec) (*session.Result, error)) func(context.Context, gitContainer) (int, error) {
	return func(ctx context.Context, c gitContainer) (int, error) {
		res, err := f(ctx, gitContainerSession(c))
		switch {
		case err != nil:
			return -1, err
		case res.TimedOut:
			return -1, context.DeadlineExceeded
		}
		return res.ExitCode, nil
	}
}

// GitSessionOnHost runs the git session spec as a process on this machine.
func GitSessionOnHost(ctx context.Context, spec session.SessionSpec) (*session.Result, error) {
	spec, err := hostGitFolder(spec)
	if err != nil {
		return nil, err
	}
	c := exec.CommandContext(ctx, spec.Command, spec.Args...)
	c.Dir, c.Env, c.Stdout, c.Stderr = spec.Dir, spec.Env, spec.Stdout, spec.Stderr
	res := &session.Result{}
	if err := c.Run(); err != nil {
		if ctx.Err() != nil {
			res.TimedOut = true
			return res, nil
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return nil, err
		}
		res.ExitCode = exit.ExitCode()
	}
	return res, nil
}

// SetReturnAfterSignal sets how long the return of a local run has after a signal, and returns
// what restores the default.
func SetReturnAfterSignal(d time.Duration) func() {
	before := returnAfterSignal
	returnAfterSignal = d
	return func() { returnAfterSignal = before }
}

// SetGitSession makes the git session's container end as f ends, see [containerOf], and returns
// what restores the default.
func SetGitSession(f func(context.Context, session.SessionSpec) (*session.Result, error)) func() {
	before := runGitContainer
	runGitContainer = containerOf(f)
	return func() { runGitContainer = before }
}

// GitSessionsInDocker makes the git session run in its container on this machine's engine, as
// outside a test, with the docker command and its arguments passed to seen first, and returns
// what restores the default.
func GitSessionsInDocker(seen func(argv []string)) func() {
	before := runGitContainer
	runGitContainer = func(ctx context.Context, c gitContainer) (int, error) {
		args, err := c.args()
		if err == nil {
			seen(append([]string{c.Docker}, args...))
		}
		return dockerGitContainer(ctx, c)
	}
	return func() { runGitContainer = before }
}

// SeeGitContainer makes the git session run as a process on this machine, as
// [RunGitSessionsOnHost] does, with the arguments of its docker run passed to seen first, and
// returns what restores the default.
func SeeGitContainer(seen func(args []string)) func() {
	before := runGitContainer
	onHost := containerOf(GitSessionOnHost)
	runGitContainer = func(ctx context.Context, c gitContainer) (int, error) {
		args, err := c.args()
		if err != nil {
			return -1, err
		}
		seen(args)
		return onHost(ctx, c)
	}
	return func() { runGitContainer = before }
}

// LoseLinkAfterJoin makes each join run as it does and then return lost, as a join whose link
// to the gateway was lost during the session does, and returns what restores the default.
func LoseLinkAfterJoin(lost error) func() {
	before := joinSession
	joinSession = func(r openedRun, ctx context.Context, spec session.SessionSpec) (*session.Result, error) {
		if _, err := before(r, ctx, spec); err != nil {
			return nil, err
		}
		return nil, lost
	}
	return func() { joinSession = before }
}

// SetGeneratedLimits sets the most files and bytes in the folders of builds and package
// managers that a copy back writes, and returns the function that restores both.
func SetGeneratedLimits(files int, bytes int64) func() {
	oldFiles, oldBytes := runcopy.MaxGeneratedFiles, runcopy.MaxGeneratedBytes
	runcopy.MaxGeneratedFiles, runcopy.MaxGeneratedBytes = files, bytes
	return func() { runcopy.MaxGeneratedFiles, runcopy.MaxGeneratedBytes = oldFiles, oldBytes }
}

// SetCopyStepLimit sets how long a check of a run's bundles or a copy back may take, and returns
// what restores the default.
func SetCopyStepLimit(limit time.Duration) func() {
	before := copyStepLimit
	copyStepLimit = limit
	return func() { copyStepLimit = before }
}

// SetSessionMinute makes a minute of the documents' time_limit_minutes last d, so a
// test gives a session a limit of seconds, and returns the function that undoes it.
func SetSessionMinute(d time.Duration) func() {
	before := sessionMinute
	sessionMinute = d
	return func() { sessionMinute = before }
}

// SetPushTimes sets the time the push step has past a run's limit and after a signal, and
// returns what restores the defaults.
func SetPushTimes(limit, signal time.Duration) func() {
	before := pushTimes
	pushTimes.limit, pushTimes.signal = limit, signal
	return func() { pushTimes = before }
}

// ArtifactsForCheck is the fetch of a push check through the run API at base.
func ArtifactsForCheck(base string) (func(ctx context.Context, dir string, types []string) error, error) {
	client, err := runapi.New(base, http.DefaultClient)
	if err != nil {
		return nil, err
	}
	return artifactsForCheck(client), nil
}

// SetWriteWalledHome makes a walled Codex run write the read-only parts of its Codex home
// with f, and returns what restores the writer.
func SetWriteWalledHome(f func(dir, files string, run render.WalledRun) ([]render.Bound, error)) func() {
	before := writeWalledHome
	writeWalledHome = func(_ render.WalledPreparer, dir, files string, run render.WalledRun) ([]render.Bound, error) {
		return f(dir, files, run)
	}
	return func() { writeWalledHome = before }
}

// SetQoryUID sets the uid that [oneUser] takes as qory's until the function it returns is
// called.
func SetQoryUID(uid int) func() {
	before := qoryUID
	qoryUID = func() int { return uid }
	return func() { qoryUID = before }
}

// SetCheckStage makes a check and a dry run take their temporary folder and stage from f,
// and returns what restores the function before.
func SetCheckStage(f func() (tmp, stage string, err error)) func() {
	before := checkStage
	checkStage = f
	return func() { checkStage = before }
}

// SetLoadPushChecks makes qory run read the push checks of a home with f, and returns
// what restores the reader.
func SetLoadPushChecks(f func(home string) ([]compose.PushCheck, error)) func() {
	before := loadPushChecks
	loadPushChecks = f
	return func() { loadPushChecks = before }
}

// RegisterPushCheck sets the push check with name for a local run, called with the repository's
// folder and the commit about to be pushed, as the real checks get it, and returns what restores
// the checks.
func RegisterPushCheck(name string, check func(ctx context.Context, dir, head string) error) func() {
	before := maps.Clone(localPushChecks)
	registerPushCheck(name, func(ctx context.Context, repo localRepository) error { return check(ctx, repo.Dir, repo.Head) })
	return func() { localPushChecks = before }
}

// PushChecksRequired is the names of the push checks that a local run needs.
func PushChecksRequired() []string { return slices.Clone(requiredPushChecks) }

// SetLocalPushAddress makes a local run's push of address go to route(address), a repository on
// disk, by a real url.<route>.insteadOf rule in the push's configuration, and returns what
// restores it. The checks and the program still get the address.
func SetLocalPushAddress(route func(address string) string) func() {
	before := localPushConfig
	localPushConfig = func(address string) []string {
		to := route(address)
		if to == address {
			return nil
		}
		return []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=url." + to + ".insteadOf", "GIT_CONFIG_VALUE_0=" + address}
	}
	return func() { localPushConfig = before }
}

// SetBranchWait makes the push step pass each wait to f in place of waiting, and returns
// what restores the default.
func SetBranchWait(f func(time.Duration)) func() {
	before := submissionWait
	submissionWait = func(_ context.Context, d time.Duration) error {
		f(d)
		return nil
	}
	return func() { submissionWait = before }
}

// WantsTwoMinutes fails the test unless sends and waits are those of a report of a push that
// no send of 2 minutes gets through: after 1 s, 2 s and 4 s, then every 8 s.
func WantsTwoMinutes(t *testing.T, sends int, waits []time.Duration) {
	t.Helper()
	var sum time.Duration
	for _, d := range waits {
		sum += d
	}
	first := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 8 * time.Second}
	if sends != len(waits)+1 || len(waits) < len(first) || !slices.Equal(waits[:len(first)], first) || sum > 2*time.Minute || sum < 110*time.Second {
		t.Errorf("%d sends after the waits %v, %s in all, want 1s, 2s, 4s, then 8s for 2 minutes", sends, waits, sum)
	}
}

// SetRecordAttemptLimit makes each send of the report of a push have d, and returns what
// restores the default.
func SetRecordAttemptLimit(d time.Duration) func() {
	before := recordAttemptLimit
	recordAttemptLimit = d
	return func() { recordAttemptLimit = before }
}

// SetNextSessionLimit makes the next-session request stop after d with no answer, and
// returns what restores the default.
func SetNextSessionLimit(d time.Duration) func() {
	before := nextSessionLimit
	nextSessionLimit = d
	return func() { nextSessionLimit = before }
}

// ErrJoinedNowhere is the error of the join of a run [OpenNowhere] opened.
var ErrJoinedNowhere = errors.New("the run was opened nowhere, so no session joins it")

// OpenNowhere makes qory run open each run without reaching a gateway: the open makes
// no run directory and no connection, the session's join fails with
// [ErrJoinedNowhere], and the close keeps the outcome qory closes the run with. The run
// lists no repositories, and its host proxy leads to a port of this machine that
// takes no connection. It returns the outcomes the closes got, in order, and what
// restores the default.
func OpenNowhere() (outcomes func() []session.Outcome, restore func()) {
	outcomes, _, restore = OpenNowhereWith(Nowhere{Proxy: "http://qory:nowhere@127.0.0.1:9"})
	return outcomes, restore
}

// Nowhere is what a run [OpenNowhereWith] opens has: the server's values of the run's
// system and repositories, its host proxy's URL and CA bundle, its stack proxy's URL
// and CA bundle, a port that takes no connection for StackProxy "", its run directory,
// "" for a new temporary folder, the error of HostProxy and of StackProxy, nil for
// none, OnStep, which,
// when not nil, gets each event of the run's host steps, as Forager writes them,
// Setup, which, when not nil, gets the spec of the run's Setup and returns its error,
// OnOpen, which, when not nil, gets the spec of each open, FetchImage, which, when not
// nil, is the run's FetchImage, RemoveSetup, which, when not nil, is the run's
// RemoveSetup, and SetupEnv, which, when
// not nil, gets the spec of the run's SetupEnv and returns its result. With SetupEnv
// nil, SetupEnv returns System and Repositories, each when set, as QORY_RUN_SYSTEM and
// QORY_RUN_REPOSITORIES, sorted by name. With AtGateway set, each open also opens the
// run at a gateway of Forager's that starts in this process for it, over the
// gateway's local link, and Close closes the run there with qory's outcome and then
// ends that gateway: the gateway writes its record, events.jsonl, and the session
// writes session.jsonl, in the folder of the run's id under the open's RunsDir.
// PolicyImage is the image the run's policy selects, "" for none: the gateway of
// AtGateway runs under a policy that selects it, and a run with no gateway resolves it
// against the open's images, as that gateway does. Image returns what the gateway
// answered, and OnImage, when not nil, gets each value Image returns. With Real set,
// which needs AtGateway, the run's Dir, Setup, RemoveSetup and Join are those of the
// run at that gateway, so they use a real wall, RunAPI refuses when that run refuses, and
// every other call is the fake's.
type Nowhere struct {
	System, Repositories string
	// SessionSecrets are the names SessionSecrets returns, as the run configuration's
	// session_secrets.
	SessionSecrets  []string
	Proxy, CABundle string
	StackProxy      string
	StackCABundle   string
	Dir             string
	ProxyErr        error
	StackProxyErr   error
	OnStep          func(StepEvent)
	Setup           func(session.SetupSpec) error
	SetupEnv        func(session.SessionSpec) ([]string, error)
	OnOpen          func(session.OpenSpec)
	FetchImage      func(context.Context) error
	RemoveSetup     func(context.Context) error
	// HostProxyErr, when not nil, is called by each HostProxy, which returns its error, as
	// Forager's returns one once a wall could not be removed.
	HostProxyErr func() error
	// PushProxy and PushCABundle are the URL and CA bundle of the run's push proxy, as
	// Proxy and CABundle are the host proxy's; each is the host proxy's value when "".
	// NoPushProxy makes PushProxy return Forager's error for a run with no push
	// credential. PushProxyErr, when not nil, is called by each PushProxy, which returns
	// its error. Like Forager's, PushProxy also returns an error during a join or a copy
	// step, while ContainerKept is true or the setup container is up, and after Close.
	PushProxy, PushCABundle string
	NoPushProxy             bool
	PushProxyErr            func() error
	// OnCall, when not nil, gets each call [OpenNowhereWith] lists, as the call is made.
	OnCall func(call string)
	// OnClose, when not nil, gets the outcome of each Close, as the close is made.
	OnClose func(session.Outcome)
	// OnCloseOutputs, when not nil, gets the outputs of each close, nil for a Close.
	OnCloseOutputs func([]string)
	// OnCloseFault, when not nil, gets the fault of each close, nil for a Close or a
	// CloseWithOutputs.
	OnCloseFault func(*session.Fault)
	AtGateway    bool
	// GatewayServer, when not nil, is the fake Qory Apiary that the gateway of AtGateway reports
	// each run to and takes each run's configuration from; nil starts it with none.
	GatewayServer *gateway.Server
	// GatewayAllow, when not empty, is the allow list of the policy of the machine the
	// gateway of AtGateway starts with, under enforce, or under observe with
	// GatewayObserve: the gateway's proxy dials a private network address only when an
	// entry of that list allows it.
	GatewayAllow   []string
	GatewayObserve bool
	Real           bool
	// RealEnv, which needs AtGateway, makes SetupEnv the run's at that gateway, and
	// OnAgentEnv, when not nil, gets what that run's AgentEnv returns for the same spec.
	RealEnv     bool
	OnAgentEnv  func([]string, error)
	PolicyImage string
	OnImage     func(session.Image)
	// JoinImage, when not nil, gets the run's image at each join of a run without Real:
	// the image the session starts in.
	JoinImage func(session.Image)
	// CloseErr, when not nil, is the error of the run's Close, which then returns no result.
	CloseErr error
	// WallKept is [session.Closed.WallKept] of the run's Close. A RemoveSetup that returns
	// an error sets it, as Forager's does.
	WallKept bool
	// ContainerKept is the run's ContainerKept before the close; after it, WallKept is. A
	// RemoveSetup that returns an error sets it too.
	ContainerKept bool
	// AfterKept has ContainerKept true from the first after step on, which returns no error.
	AfterKept bool
	// RunAPI is the base URL of the run's run API, "" for a server that returns 404 with
	// no error code to every request, as Qory Apiary does with its feature workflow_model
	// off.
	RunAPI string
	// RunAPIErr, when not nil, is called by each RunAPI, which returns its error when it
	// returns one, as Forager's RunAPI of a closed run.
	RunAPIErr func() error
	// StepErr, when not nil, is called by each StartStep with the step's kind, and a
	// StartStep whose call returns an error writes no step and returns it.
	StepErr func(kind string) error
	// StepExitErr, when not nil, is called by each Step.Exit with the step's kind, and an
	// Exit whose call returns an error writes nothing and returns it.
	StepExitErr func(kind string) error
	// SetRunAPICheck, when not nil, gets the check of each SetRunAPICheck, and its error
	// is the call's; nil takes the check. A run at a gateway sets it on the run too.
	SetRunAPICheck func(check func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)) error
	// PushedCommits, when not nil, is each PushedCommits of the run, as Forager's
	// [session.Run.PushedCommits] sends the report over the link; nil sends it to RunAPI
	// as [PushedThroughLink] does.
	PushedCommits func(ctx context.Context, body []byte) ([]byte, error)
	// NextSession, when not nil, is each NextSession of the run, as Forager's
	// [session.Run.NextSession] sends the request over the link; nil returns Forager's
	// error of a run not from Qory Apiary.
	NextSession func(ctx context.Context, body []byte) ([]byte, error)
	// Findings and PostFindings, when not nil, are each Findings and PostFindings of the run,
	// as Forager's methods of the same names send the requests over the link. nil returns a
	// work item with no findings, and an answer that numbers each raise f1, f2 and so on and
	// has no open blocking finding.
	Findings     func(ctx context.Context) ([]byte, error)
	PostFindings func(ctx context.Context, body []byte) ([]byte, error)
	// RunStep, when not nil, is each RunStep of a run without Real, called after the
	// refusals that Forager makes: an open host step, a join, a closed run, and a setup
	// container that is up and started without Unprivileged.
	RunStep func(ctx context.Context, spec session.StepSpec) (*session.StepResult, error)
	// StartApp, when not nil, is each StartApp of a run without Real, called after the
	// refusals that Forager makes: an open host step, a closed run, an app container that
	// is up and a setup container that is up. With StartApp nil, StartApp returns an
	// error. A start that returns no error leaves the app container up until RemoveApp,
	// and Join refuses while it is up, as Forager does.
	StartApp func(ctx context.Context, spec session.AppSpec) (*session.AppResult, error)
	// BuildJoin, when not nil, is the build join of a run without Real, a Join with
	// SessionSpec.Build, called after the refusals Forager makes; nil returns
	// [ErrJoinedNowhere]. With RealEnv and OnAgentEnv, OnAgentEnv gets the AgentEnv of the
	// run at the gateway for the build join's spec first.
	BuildJoin func(ctx context.Context, spec session.SessionSpec) (*session.Result, error)
	// Built, when not nil, gets each dev.qory.run.built of a run without AtGateway, and its
	// error is the call's.
	Built func(session.Built) error
	// SwitchImage, when not nil, is each SwitchImage of a run without AtGateway, called
	// after the refusals Forager makes; its image is the run's from then on. nil switches
	// to the ref by reference, under the default's runtime, with no nested Docker.
	SwitchImage func(ctx context.Context, ref string) (session.Image, error)
	// InsideErr, when not nil, is the error of each Inside of a run without AtGateway,
	// returned after the refusals Forager makes.
	InsideErr error
	// PolicySource, when not "", is the source of the dev.qory.run.policy_applied that the
	// open of a run without AtGateway writes to the run's record, session.jsonl in
	// <RunsDir>/<RunID>: "fetched" for the server's run configuration.
	PolicySource string
}

// StepEvent is one event of a host step of a run [OpenNowhereWith] opened: Type is
// "step_started", with Name and Kind, "log", with Line, the text of one Log, or
// "step_exited", with State and ExitCode, as Forager's dev.qory.run.step_started,
// dev.qory.run.log and dev.qory.run.step_exited have them. Step is the step's number.
type StepEvent struct {
	Type, Name, Kind, Line, State string
	Step, ExitCode                int
}

// OpenNowhereWith is [OpenNowhere] for runs that have what n says. Without Real, each
// run's directory is n.Dir, or a new temporary folder, which restore removes. Besides the
// outcomes, it returns the calls the runs got, in order: "host proxy" for each HostProxy,
// "host proxy closed" for each close of one, "push proxy" and "push proxy closed" for each
// PushProxy and close of one, "stack proxy" and "stack proxy closed" for each
// StackProxy and close of one, "set run API check", "fetch image", "switch image",
// "setup", "remove setup" and "join".
func OpenNowhereWith(n Nowhere) (outcomes func() []session.Outcome, calls func() []string, restore func()) {
	before := openRun
	var mu sync.Mutex
	var got []session.Outcome
	var made []string
	var did []string
	note := func(call string) {
		mu.Lock()
		did = append(did, call)
		mu.Unlock()
		if n.OnCall != nil {
			n.OnCall(call)
		}
	}
	openRun = func(ctx context.Context, spec session.OpenSpec) (openedRun, error) {
		if n.OnOpen != nil {
			n.OnOpen(spec)
		}
		var at *gatewayRun
		if n.AtGateway {
			var err error
			if at, err = openAtGateway(ctx, spec, n.PolicyImage, n.GatewayAllow, n.GatewayObserve, n.GatewayServer); err != nil {
				return nil, err
			}
		}
		dir := n.Dir
		if dir == "" {
			var err error
			if dir, err = os.MkdirTemp("", "qory-nowhere-"); err != nil {
				return nil, err
			}
			mu.Lock()
			made = append(made, dir)
			mu.Unlock()
		}
		if n.PolicySource != "" && at == nil {
			if err := writePolicyApplied(filepath.Join(spec.RunsDir, spec.RunID), n.PolicySource); err != nil {
				return nil, err
			}
		}
		return &nowhere{id: spec.RunID, dir: dir, values: n, image: answeredImage(spec, n.PolicyImage), images: spec.Images, defaultImage: spec.Image, walled: spec.Wall != nil, note: note, at: at, closed: func(o session.Outcome) {
			mu.Lock()
			got = append(got, o)
			mu.Unlock()
			if n.OnClose != nil {
				n.OnClose(o)
			}
		}}, nil
	}
	outcomes = func() []session.Outcome {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(got)
	}
	calls = func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(did)
	}
	return outcomes, calls, func() {
		openRun = before
		mu.Lock()
		defer mu.Unlock()
		for _, d := range made {
			os.RemoveAll(d)
		}
	}
}

// nowhere is a run [OpenNowhere] opened. Its steps are numbered as Forager numbers
// them, one open at a time, and Close ends an open one cancelled with -1. It keeps
// Forager's rules of a copy step: only a session with no runtime joins during one, and
// the step's Log and Exit, and HostProxy, return an error during that join. HostProxy
// also returns an error all through the step.
type nowhere struct {
	id      string
	dir     string
	values  Nowhere
	image   session.Image
	note    func(string)
	closed  func(session.Outcome)
	at      *gatewayRun
	steps   int
	open    *nowhereStep
	ended   bool
	joining bool
	// setupUp is whether the setup container is up: Setup starts it, RemoveSetup removes it.
	// unprivileged is whether the last Setup had Unprivileged. appUp is whether the app
	// container is up: StartApp starts it, RemoveApp removes it.
	setupUp, unprivileged, appUp bool
	// images and defaultImage are the open's Images and Image, which a switch reads.
	images       []session.Image
	defaultImage string
	// buildJoined is whether the run had its build join, joined whether a session joined,
	// switched the image the run switched to, "" for none, and built whether Built wrote.
	// maybeBuilt is whether the build join got no answer, so the gateway may have taken
	// it, and walled whether the run opened with a wall.
	buildJoined, joined, built, maybeBuilt, walled bool
	switched                                       string
	// checkShut is Forager's error of SetRunAPICheck once the setup, a step container or a
	// numbered join started, the first of them; nil before.
	checkShut error
}

// shutCheck makes every later SetRunAPICheck return err, unless an earlier call shut it,
// as Forager's run does.
func (n *nowhere) shutCheck(err error) {
	if n.checkShut == nil {
		n.checkShut = err
	}
}

// errMaybeBuilt is Forager's error of every call but Close after a build join that got
// no answer.
var errMaybeBuilt = errors.New("Open a new run: the gateway may have taken the build join, which got no answer.")

// waitsForSwitch is Forager's error of a call that must wait for the switch of the run's
// image after its build join, what the call, nil when it need not; after a build join
// with no answer, it is [errMaybeBuilt].
func (n *nowhere) waitsForSwitch(what string) error {
	if n.maybeBuilt {
		return errMaybeBuilt
	}
	if n.buildJoined && n.switched == "" {
		return fmt.Errorf("Call SwitchImage before %s: the run had its build join, and runs nothing else until it switches to the image the build made.", what)
	}
	return nil
}

// writePolicyApplied writes a record at record with one dev.qory.run.policy_applied of
// source, as the open of a run writes one.
func writePolicyApplied(record, source string) error {
	if err := os.MkdirAll(record, 0o700); err != nil {
		return err
	}
	line, err := json.Marshal(map[string]any{"type": event.PolicyApplied, "data": map[string]any{"source": source}})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(record, "session.jsonl"), append(line, '\n'), 0o600)
}

// startJoin checks a join of spec against Forager's rules of an open host step, and marks
// the run as joining until [nowhere.endJoin].
func (n *nowhere) startJoin(spec session.SessionSpec) error {
	if n.open != nil {
		if n.open.kind != event.StepCopy {
			return fmt.Errorf("exit step %d before the join", n.open.n)
		}
		if spec.Runtime != nil {
			return fmt.Errorf("exit step %d before the join: only a session with no runtime joins during a copy step", n.open.n)
		}
	}
	n.joining = true
	return nil
}

// endJoin marks the run's join as ended.
func (n *nowhere) endJoin() { n.joining = false }

// errNowhereClosed is what [Run.HostProxy] and [Run.RunAPI] of Forager return after Close.
var errNowhereClosed = errors.New("the run is closed")

// gatewayRun is a run [Nowhere.AtGateway] opened at a gateway of Forager's in this
// process, and that gateway.
type gatewayRun struct {
	run *session.Run
	g   *gateway.Gateway
}

// answeredImage is the image a gateway's run answer sets for the run of spec under a
// policy that selects selected, "" for none: the entry of spec.Images of that name, or
// of the start image's, or of the default's, or the name as a reference; the zero Image
// with no wall.
func answeredImage(spec session.OpenSpec, selected string) session.Image {
	if spec.Wall == nil {
		return session.Image{}
	}
	if selected == "" {
		selected = cmp.Or(spec.StartImage, spec.Image)
	}
	if i := slices.IndexFunc(spec.Images, func(d session.Image) bool { return d.Name == selected }); i >= 0 {
		return spec.Images[i]
	}
	return session.Image{Ref: selected}
}

// openAtGateway starts a gateway in this process with the fake Qory Apiary srv, nil for
// none, which keeps the record of each run in the folder of its id under spec.RunsDir
// and runs each under a policy that selects image and, under enforce, allows the hosts
// of allow; with neither, under no policy. It opens the run of spec there, over the
// gateway's local link.
func openAtGateway(ctx context.Context, spec session.OpenSpec, image string, allow []string, observe bool, srv *gateway.Server) (*gatewayRun, error) {
	var pol *gateway.Policy
	if image != "" || len(allow) > 0 {
		egress := gateway.PolicyEgress{Mode: "observe"}
		switch {
		case len(allow) > 0 && observe:
			egress.Allow = allow
		case len(allow) > 0:
			egress = gateway.PolicyEgress{Mode: "enforce", Allow: allow}
		}
		pol = &gateway.Policy{Version: 1, Image: image, Egress: egress}
	}
	g, err := gateway.Start(ctx, gateway.Config{
		RunDir:       func(id string) string { return filepath.Join(spec.RunsDir, id) },
		NoLinkSocket: true,
		Report:       func(string) {},
		Policy:       pol,
		Server:       srv,
	})
	if err != nil {
		return nil, err
	}
	spec.Gateway = session.LocalGateway(g.LocalLink())
	r, err := session.Open(ctx, spec)
	if err != nil {
		g.Close(ctx)
		return nil, err
	}
	return &gatewayRun{run: r, g: g}, nil
}

// RunAPI is the client and base URL of [Nowhere.RunAPI]. With Real it refuses when the
// run at the gateway refuses, so a run whose gateway reaches no Qory Apiary has no run API.
// It keeps the fake's client and base: the fake Qory Apiary servers answer no run API path.
func (n *nowhere) RunAPI() (*http.Client, string, error) {
	if n.ended {
		return nil, "", errNowhereClosed
	}
	if n.values.RunAPIErr != nil {
		if err := n.values.RunAPIErr(); err != nil {
			return nil, "", err
		}
	}
	if n.values.Real {
		if _, _, err := n.at.run.RunAPI(); err != nil {
			return nil, "", err
		}
	}
	if n.values.RunAPI != "" {
		return http.DefaultClient, n.values.RunAPI, nil
	}
	return &http.Client{Transport: noRunAPI{}}, "http://run-api.qory.invalid/v1/runs/" + n.id, nil
}

// PushedCommits is [session.Run.PushedCommits] of the run: Nowhere.PushedCommits, else the
// report goes to Nowhere.RunAPI as [PushedThroughLink] has it.
func (n *nowhere) PushedCommits(ctx context.Context, body []byte) ([]byte, error) {
	if n.ended {
		return nil, errNowhereClosed
	}
	if n.values.PushedCommits != nil {
		return n.values.PushedCommits(ctx, body)
	}
	if n.values.RunAPI == "" {
		return nil, errors.New("Open the run with Qory Apiary to send the pushed-commits request: this run was opened without Qory Apiary.")
	}
	return PushedThroughLink(ctx, n.values.RunAPI, body)
}

// Findings is [session.Run.Findings] of the run: Nowhere.Findings, else a work item with
// no findings. After Close it returns an error that wraps [session.ErrRunClosed].
func (n *nowhere) Findings(ctx context.Context) ([]byte, error) {
	if n.ended {
		return nil, fmt.Errorf("Open another run to read the findings: %w.", session.ErrRunClosed)
	}
	if n.values.Findings != nil {
		return n.values.Findings(ctx)
	}
	return []byte(`{"bases":[],"findings":[]}`), nil
}

// PostFindings is [session.Run.PostFindings] of the run: Nowhere.PostFindings, else an
// answer that numbers each raise of the body f1, f2 and so on, and counts each blocking
// raise as open on its stage. After Close it returns an error that wraps
// [session.ErrRunClosed].
func (n *nowhere) PostFindings(ctx context.Context, body []byte) ([]byte, error) {
	if n.ended {
		return nil, fmt.Errorf("Open another run to post the findings: %w.", session.ErrRunClosed)
	}
	if n.values.PostFindings != nil {
		return n.values.PostFindings(ctx, body)
	}
	var post contracts.FindingsPost
	if err := json.Unmarshal(body, &post); err != nil {
		return nil, err
	}
	var answer contracts.FindingsPostAnswer
	open := map[string]int{}
	for _, e := range post.Events {
		if e.Kind == "raise" {
			answer.Created = append(answer.Created, contracts.FindingCreated{Ref: e.Ref, ID: fmt.Sprintf("f%d", len(answer.Created)+1)})
			if e.Severity == "blocking" {
				open[e.Stage]++
			}
		}
	}
	for _, stage := range slices.Sorted(maps.Keys(open)) {
		answer.OpenBlocking = append(answer.OpenBlocking, contracts.FindingsOpenBlocking{Stage: stage, Count: open[stage]})
	}
	return json.Marshal(answer)
}

// NextSession is [session.Run.NextSession] of the run: Nowhere.NextSession, else Forager's
// error of a run not from Qory Apiary. After Close it returns an error that wraps
// [session.ErrRunClosed], as Forager's does.
func (n *nowhere) NextSession(ctx context.Context, body []byte) ([]byte, error) {
	if n.ended {
		return nil, fmt.Errorf("Open another run to send the next-session request: %w.", session.ErrRunClosed)
	}
	if n.values.NextSession != nil {
		return n.values.NextSession(ctx, body)
	}
	return nil, errors.New("Open the run with Qory Apiary to send the next-session request: this run was opened without Qory Apiary.")
}

// codeShape is the form of a code that the gateway passes on from Qory Apiary.
var codeShape = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// PushedThroughLink is the report over the link of a gateway, as Forager's gateway and
// [session.Run.PushedCommits] do it, with the run API at runAPI as Qory Apiary: POST body to
// <runAPI>/pushed-commits, and then
//   - a body over [server.MaxPushedCommitsRequest] returns the gateway's 413 payload_too_large,
//     and sends nothing;
//   - a 2xx returns its body;
//   - a 5xx with the code internal is a [*server.StatusError] with the status, the code and the
//     message, as Forager's link returns it;
//   - a 4xx or 5xx with another code of Qory Apiary's, but 401 and 410, is a [*accesskey.Refusal]
//     with the status, the code, From apiary and the message as Text;
//   - any other response, Qory Apiary's 401 and 410 and a 5xx with no code among them, is the
//     gateway's 502 apiary_unavailable, From gateway.
//
// A request that fails returns its error. No response has a Retry-After.
func PushedThroughLink(ctx context.Context, runAPI string, body []byte) ([]byte, error) {
	if len(body) > server.MaxPushedCommitsRequest {
		return nil, GatewayRefusal(http.StatusRequestEntityTooLarge, "payload_too_large")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, runAPI+"/pushed-commits", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	if response.StatusCode >= 200 && response.StatusCode <= 299 {
		return raw, nil
	}
	var doc struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if response.StatusCode >= 400 && response.StatusCode != http.StatusUnauthorized && response.StatusCode != http.StatusGone &&
		json.Unmarshal(raw, &doc) == nil && codeShape.MatchString(doc.Error) {
		if response.StatusCode >= http.StatusInternalServerError && doc.Error == server.CodeInternal {
			return nil, &server.StatusError{What: "the pushed-commits request", Status: response.StatusCode, Message: doc.Message, Code: doc.Error}
		}
		return nil, &accesskey.Refusal{Code: doc.Error, Status: response.StatusCode, From: accesskey.FromApiary, Text: doc.Message}
	}
	return nil, GatewayRefusal(http.StatusBadGateway, "apiary_unavailable")
}

// GatewayRefusal is a refusal that the gateway returns itself, with status and code, as the link
// gives it to [session.Run.PushedCommits]: From gateway, with the text of Forager's gateway
// where it has one for the code. A 410 is the end of the run at the gateway, which
// [server.Ended] reports.
func GatewayRefusal(status int, code string) error {
	text := map[string]string{
		"apiary_unavailable": "Send the pushed-commits request again: the gateway got no valid answer from Qory Apiary.",
		"payload_too_large":  "Send a pushed-commits body of at most 65536 bytes: this one is longer, so the gateway sent nothing.",
		"not_found":          "Open the run with Qory Apiary to send the pushed-commits request: this run was opened without Qory Apiary.",
	}[code]
	if text == "" {
		text = fmt.Sprintf("the gateway returned %d: %s", status, code)
	}
	return &accesskey.Refusal{Code: code, Status: status, From: accesskey.FromGateway, Text: text}
}

// GatewayBusy is the gateway's 503 with no code, while it closes or reopens the run: a
// [*server.StatusError].
func GatewayBusy() error {
	return &server.StatusError{What: "the pushed-commits request", Status: http.StatusServiceUnavailable, Message: "Send the pushed-commits request again."}
}

// noRunAPI is a transport that returns 404 with an error page to every request.
type noRunAPI struct{}

// RoundTrip returns the response.
func (noRunAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusNotFound, Header: http.Header{}, Request: r,
		Body: io.NopCloser(strings.NewReader("<html>Not found</html>")),
	}, nil
}

// Join is Forager's of a run with Real. Any other run keeps Forager's rules of a build
// join: it comes first, once, with no setup container up, and no other join comes before
// the switch; then it is [Nowhere.BuildJoin] for a build join. It also refuses Docker in a
// run whose image has none, image_without_docker, as Forager does.
func (n *nowhere) Join(ctx context.Context, spec session.SessionSpec) (*session.Result, error) {
	if !n.values.Real {
		img := n.image
		if n.at != nil {
			img = n.at.run.Image()
		}
		if n.values.JoinImage != nil {
			n.values.JoinImage(img)
		}
		switch {
		case n.appUp:
			return nil, errors.New("Call RemoveApp before the join: the app container runs.")
		case spec.Docker && !img.Docker:
			return nil, refusal.New(refusal.ImageWithoutDocker, refusal.Shown(img.Ref), "Leave SessionSpec.Docker false, or open the run in an image with Docker: the run's image has no Docker")
		case n.maybeBuilt:
			return nil, errMaybeBuilt
		case slices.Contains(spec.Variables.Deny, "*"):
			return nil, errors.New(`variables.deny: "*" is neither a variable's name nor a pattern of letters, digits, underscores and *`)
		case spec.Build && !n.walled:
			return nil, errors.New("Open the run with a wall for the build join: a run without a wall cannot switch to the image the build makes.")
		case spec.Build && spec.Runtime != nil:
			return nil, errors.New("Leave SessionSpec.Runtime nil for the build join: the build session starts a command, with no runtime and no model key.")
		case spec.Build && (len(spec.Setup) > 0 || len(spec.After) > 0):
			return nil, errors.New("Leave SessionSpec.Setup and SessionSpec.After empty for the build join: the build join writes one step, build_join, around the whole build session.")
		case spec.Build && n.buildJoined:
			return nil, errors.New("Open a new run to build again: the run had its build join, and takes one.")
		case spec.Build && n.joined:
			return nil, errors.New("Send the build join before any other join: a session joined the run already.")
		case spec.Build && n.setupUp:
			return nil, errors.New("Call RemoveSetup before the build join.")
		case !spec.Build:
			if err := n.waitsForSwitch("the join"); err != nil {
				return nil, err
			}
		}
	}
	if err := n.startJoin(spec); err != nil {
		return nil, err
	}
	defer n.endJoin()
	if spec.Build {
		n.note("build join")
		n.buildJoined = true
		if n.values.RealEnv && n.values.OnAgentEnv != nil {
			n.values.OnAgentEnv(n.at.run.AgentEnv(spec))
		}
	} else {
		n.note("join")
		n.joined = true
		n.shutCheck(errors.New("Call SetRunAPICheck before the first numbered Join: a session joined the run."))
	}
	if n.values.Real {
		return n.at.run.Join(ctx, spec)
	}
	if spec.Build && n.values.BuildJoin != nil {
		res, err := n.values.BuildJoin(ctx, spec)
		// A join with no answer, or with an answer that does not read, leaves the run to
		// Close alone, as Forager has it; a status, a refusal or a session that did not
		// start after the answer do not.
		var (
			link     *url.Error
			document *server.DocumentError
			key      *server.GatewayKeyError
		)
		n.maybeBuilt = errors.As(err, &link) || errors.As(err, &document) || errors.As(err, &key)
		return res, err
	}
	return nil, ErrJoinedNowhere
}

// Built is Forager's of a run at a gateway. Any other run refuses it while a host step is
// open and after one Built, as Forager does, and then it is [Nowhere.Built].
func (n *nowhere) Built(b session.Built) error {
	n.note("built")
	if n.at != nil {
		return n.at.run.Built(b)
	}
	switch {
	case n.open != nil:
		return fmt.Errorf("exit step %d before you write the build's result", n.open.n)
	case n.built:
		return errors.New("write the build's result once per run")
	}
	n.built = true
	if n.values.Built != nil {
		return n.values.Built(b)
	}
	return nil
}

// SetRunAPICheck is [Nowhere.SetRunAPICheck], and Forager's of a run at a gateway. Any
// other run refuses it, as Forager does, after a session's join; it takes it after the
// build join and the switch, as Forager does once the build join no longer shuts the
// check.
func (n *nowhere) SetRunAPICheck(check func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)) error {
	n.note("set run API check")
	if !n.values.Real && n.checkShut != nil {
		return n.checkShut
	}
	if n.values.SetRunAPICheck != nil {
		if err := n.values.SetRunAPICheck(check); err != nil {
			return err
		}
	}
	if n.values.Real {
		return n.at.run.SetRunAPICheck(check)
	}
	return nil
}

func (n *nowhere) Setup(ctx context.Context, spec session.SetupSpec) error {
	if n.open != nil {
		return fmt.Errorf("exit step %d before the setup", n.open.n)
	}
	if err := n.waitsForSwitch("the setup"); err != nil && !n.values.Real {
		return err
	}
	n.note("setup")
	n.setupUp, n.unprivileged = true, spec.Unprivileged
	n.shutCheck(errors.New("Call SetRunAPICheck before Setup: the setup started."))
	if n.values.Real {
		return n.at.run.Setup(ctx, spec)
	}
	if n.values.Setup != nil {
		return n.values.Setup(spec)
	}
	return nil
}

func (n *nowhere) RemoveSetup(ctx context.Context) error {
	if n.open != nil {
		return fmt.Errorf("exit step %d before the setup container's removal", n.open.n)
	}
	n.note("remove setup")
	if n.values.Real {
		err := n.at.run.RemoveSetup(ctx)
		n.setupUp = n.setupUp && err != nil
		return err
	}
	if n.values.RemoveSetup != nil {
		if err := n.values.RemoveSetup(ctx); err != nil {
			// Forager marks the wall kept on a failed removal of the setup container: it
			// may still run.
			n.values.WallKept, n.values.ContainerKept = true, true
			return err
		}
	}
	n.setupUp = false
	return nil
}

// RunStep is Forager's for a run with Real. Any other run refuses a step as Forager does:
// while a host step is open, during a join, after Close, and beside a setup container
// started without Unprivileged. Then it is [Nowhere.RunStep], or, with none, an error.
func (n *nowhere) RunStep(ctx context.Context, spec session.StepSpec) (*session.StepResult, error) {
	if n.values.Real {
		return n.at.run.RunStep(ctx, spec)
	}
	switch {
	case n.open != nil:
		return nil, fmt.Errorf("exit step %d before the step", n.open.n)
	case n.waitsForSwitch("the step") != nil:
		return nil, n.waitsForSwitch("the step")
	case n.joining:
		return nil, errors.New("run the step between joins")
	case n.ended:
		return nil, errNowhereClosed
	case n.setupUp && !n.unprivileged:
		return nil, errors.New("Start the setup with Unprivileged to run steps beside it.")
	}
	n.note("run " + spec.Name)
	n.shutCheck(errors.New("Call SetRunAPICheck before the first step: a step container ran."))
	if n.values.RunStep != nil {
		return n.values.RunStep(ctx, spec)
	}
	return nil, errors.New("this test run runs no step")
}

// RunAfter is Forager's for a run with Real. Any other run refuses the step as Forager does:
// while a host step is open, during a join, after Close, and beside an unprivileged setup or an
// app container. It notes "after" and is one step of kind after, which runs [SetRunAfter]'s.
func (n *nowhere) RunAfter(ctx context.Context, spec session.AfterSpec) (*session.AfterResult, error) {
	if n.values.Real {
		return n.at.run.RunAfter(ctx, spec)
	}
	switch {
	case n.open != nil:
		return nil, fmt.Errorf("Exit step %d before the step: one host step is open at a time.", n.open.n)
	case n.joining:
		return nil, errors.New("run the after step between joins")
	case n.ended:
		return nil, errNowhereClosed
	case !n.walled:
		return nil, errors.New("Open the run with a wall to run the after step: it runs in a container of the run's image.")
	case n.setupUp && n.unprivileged:
		return nil, errors.New("Call RemoveSetup before the after step: the setup container runs with Unprivileged.")
	case n.appUp:
		return nil, errors.New("Call RemoveApp before the after step: the app container runs without credentials.")
	}
	n.note("after")
	n.setupUp = false
	n.steps++
	step := n.steps
	n.event(StepEvent{Type: "step_started", Step: step, Name: "after", Kind: event.StepAfter})
	res := &session.AfterResult{Step: step, State: event.StateSucceeded}
	if afterOfRuns != nil {
		var err error
		if res, err = afterOfRuns(ctx, spec); err != nil {
			return nil, err
		}
	}
	n.event(StepEvent{Type: "step_exited", Step: step, State: res.State, ExitCode: res.ExitCode})
	n.values.ContainerKept = n.values.ContainerKept || n.values.AfterKept
	return res, nil
}

// StartApp is Forager's for a run with Real. Any other run refuses the start as Forager
// does: while a host step is open, after Close, while the app container or a setup
// container is up. Then it is [Nowhere.StartApp], or, with none, an error.
func (n *nowhere) StartApp(ctx context.Context, spec session.AppSpec) (*session.AppResult, error) {
	if n.values.Real {
		return n.at.run.StartApp(ctx, spec)
	}
	switch {
	case n.open != nil:
		return nil, fmt.Errorf("exit step %d before the app's start", n.open.n)
	case n.ended:
		return nil, errNowhereClosed
	case n.appUp:
		return nil, errors.New("Call RemoveApp before you start the app again: the app container runs.")
	case n.setupUp:
		return nil, errors.New("Call RemoveSetup before you start the app: the setup container would get credentials while the app's images are pulled.")
	}
	n.note("start " + spec.Name)
	if n.values.StartApp == nil {
		return nil, errors.New("this test run starts no app")
	}
	res, err := n.values.StartApp(ctx, spec)
	n.appUp = err == nil
	return res, err
}

// AppEnded is Forager's for a run with Real. In any other run the app never ends.
func (n *nowhere) AppEnded(ctx context.Context) (*session.AppEnd, error) {
	if n.values.Real {
		return n.at.run.AppEnded(ctx)
	}
	return nil, nil
}

// RemoveApp is Forager's for a run with Real. Any other run removes the app container
// that StartApp left up, and does nothing with none.
func (n *nowhere) RemoveApp(ctx context.Context) error {
	if n.values.Real {
		return n.at.run.RemoveApp(ctx)
	}
	if n.appUp {
		n.note("remove app")
		n.appUp = false
	}
	return nil
}

// ContainerKept is [Nowhere.ContainerKept] until the close and [Nowhere.WallKept] after it, and
// Forager's of a run with Real.
func (n *nowhere) ContainerKept() bool {
	if n.values.Real {
		return n.at.run.ContainerKept()
	}
	if n.ended {
		return n.values.WallKept
	}
	return n.values.ContainerKept
}

func (n *nowhere) FetchImage(ctx context.Context) error {
	if n.open != nil {
		return fmt.Errorf("exit step %d before the image's fetch", n.open.n)
	}
	if err := n.waitsForSwitch("the image's fetch"); err != nil {
		return err
	}
	n.note("fetch image")
	if n.values.FetchImage != nil {
		return n.values.FetchImage(ctx)
	}
	return nil
}

// SwitchImage is Forager's of a run opened at a gateway. Any other run refuses it as
// Forager does: with a host step open, before the build join, and to another ref once
// switched; then it is [Nowhere.SwitchImage], and the image it returns is the run's.
func (n *nowhere) SwitchImage(ctx context.Context, ref string) (session.Image, error) {
	if n.open != nil {
		return session.Image{}, fmt.Errorf("exit step %d before the image's switch", n.open.n)
	}
	n.note("switch image")
	if n.at != nil {
		// The run at the gateway switches; n keeps the image, so the fake's rules of the
		// calls that wait for the switch pass after it.
		img, err := n.at.run.SwitchImage(ctx, ref)
		if err == nil {
			n.switched = ref
		}
		return img, err
	}
	switch {
	case n.maybeBuilt:
		return session.Image{}, errMaybeBuilt
	case !n.buildJoined:
		return session.Image{}, errors.New("Join the build session first, with SessionSpec.Build, then switch the image: the run had no build join.")
	case !strings.Contains(ref, "@sha256:"):
		return session.Image{}, &accesskey.Refusal{Code: "image_not_pinned", Status: http.StatusForbidden, From: accesskey.FromGateway}
	case n.switched != "" && ref != n.switched:
		return session.Image{}, errors.New("Open a new run to switch to another image: the run switches once.")
	case n.setupUp:
		return session.Image{}, errors.New("Call RemoveSetup before the switch.")
	}
	img := session.Image{Ref: ref}
	if i := slices.IndexFunc(n.images, func(d session.Image) bool { return d.Name == n.defaultImage }); i >= 0 {
		img.Runtime = n.images[i].Runtime
	}
	if n.values.SwitchImage != nil {
		var err error
		if img, err = n.values.SwitchImage(ctx, ref); err != nil {
			return session.Image{}, err
		}
	}
	n.switched, n.image = ref, img
	return img, nil
}

// SessionEnvPath is Forager's of a run at a gateway. Any other run's is Forager's path for
// a run with a wall, or the file in its run directory without one.
func (n *nowhere) SessionEnvPath() string {
	switch {
	case n.at != nil:
		return n.at.run.SessionEnvPath()
	case n.walled:
		return wall.SessionEnvPath
	}
	return filepath.Join(n.dir, session.SessionEnvFile)
}

// Inside is Forager's of a run at a gateway. Any other run refuses it before the switch
// after a build join, as Forager does; after the switch, the run's image is by reference,
// so the function writes each path in the outermost mount with no Target that holds
// spec.Dir, or in spec.Dir with none, below /workspace, at whole components. Before any
// switch it returns its argument.
func (n *nowhere) Inside(spec session.SessionSpec) (func(string) string, error) {
	if n.at != nil {
		return n.at.run.Inside(spec)
	}
	if err := n.waitsForSwitch("Inside"); err != nil {
		return nil, err
	}
	if n.values.InsideErr != nil {
		return nil, n.values.InsideErr
	}
	if n.switched == "" {
		return func(p string) string { return p }, nil
	}
	root := spec.Dir
	for _, m := range spec.Mounts {
		if m.Target == "" && len(m.Path) < len(root) && within(m.Path, spec.Dir) {
			root = m.Path
		}
	}
	return func(p string) string {
		if within(root, p) {
			return "/workspace" + strings.TrimPrefix(p, root)
		}
		return p
	}, nil
}

func (n *nowhere) SetupEnv(spec session.SessionSpec) ([]string, error) {
	if n.open != nil {
		return nil, fmt.Errorf("exit step %d before the setup's environment", n.open.n)
	}
	n.note("setup env")
	if err := n.waitsForSwitch("the setup's environment"); err != nil {
		return nil, err
	}
	if n.values.RealEnv {
		if n.values.OnAgentEnv != nil {
			n.values.OnAgentEnv(n.at.run.AgentEnv(spec))
		}
		return n.at.run.SetupEnv(spec)
	}
	if n.values.SetupEnv != nil {
		return n.values.SetupEnv(spec)
	}
	var env []string
	if n.values.Repositories != "" {
		env = append(env, preparation.EnvRepositories+"="+n.values.Repositories)
	}
	if n.values.System != "" {
		env = append(env, preparation.EnvSystem+"="+n.values.System)
	}
	return env, nil
}

func (n *nowhere) Close(ctx context.Context, out session.Outcome) (*session.Closed, error) {
	return n.CloseWithOutputs(ctx, out, nil)
}

func (n *nowhere) CloseWithOutputs(ctx context.Context, out session.Outcome, outputs []string) (*session.Closed, error) {
	return n.closeWith(ctx, out, outputs, nil)
}

func (n *nowhere) CloseWithFault(ctx context.Context, out session.Outcome, fault session.Fault) (*session.Closed, error) {
	return n.closeWith(ctx, out, nil, &fault)
}

// closeWith is CloseWithOutputs and CloseWithFault: a nil fault is none.
func (n *nowhere) closeWith(ctx context.Context, out session.Outcome, outputs []string, fault *session.Fault) (*session.Closed, error) {
	if n.values.OnCloseOutputs != nil {
		n.values.OnCloseOutputs(outputs)
	}
	if n.values.OnCloseFault != nil {
		n.values.OnCloseFault(fault)
	}
	if n.open != nil {
		n.open.Exit("cancelled", -1)
	}
	n.ended = true
	n.closed(out)
	if n.values.CloseErr != nil {
		return nil, n.values.CloseErr
	}
	if n.at != nil {
		var closed *session.Closed
		var err error
		if fault != nil {
			closed, err = n.at.run.CloseWithFault(ctx, out, *fault)
		} else {
			closed, err = n.at.run.CloseWithOutputs(ctx, out, outputs)
		}
		_, endErr := n.at.g.Close(ctx)
		return closed, errors.Join(err, endErr)
	}
	return &session.Closed{RunID: n.id, State: out.State, Reason: out.Reason, ExitCode: out.ExitCode, WallKept: n.values.WallKept}, nil
}

func (n *nowhere) HostProxy() (hostProxy, error) {
	n.note("host proxy")
	if n.ended {
		return hostProxy{}, errNowhereClosed
	}
	if n.joining {
		return hostProxy{}, errors.New("start the host proxy after Join returns")
	}
	if n.open != nil && n.open.kind == event.StepCopy {
		return hostProxy{}, fmt.Errorf("exit step %d before you start the host proxy", n.open.n)
	}
	if n.values.ProxyErr != nil {
		return hostProxy{}, n.values.ProxyErr
	}
	if n.values.HostProxyErr != nil {
		if err := n.values.HostProxyErr(); err != nil {
			return hostProxy{}, err
		}
	}
	var once sync.Once
	return hostProxy{proxy: proxygit.Proxy{URL: n.values.Proxy, CABundle: n.values.CABundle}, close: func() error {
		once.Do(func() { n.note("host proxy closed") })
		return nil
	}}, nil
}

// Forager's errors of [session.Run.PushProxy] that the fake keeps.
const (
	errNowhereNoPush         = "Add a push credential to the run configuration: this run has no push proxy."
	errNowhereJoining        = "Call PushProxy after Join returns: a session of the run is still running."
	errNowhereKept           = "Push only while ContainerKept is false: a container of the run may still write the run's binds."
	errNowhereSetupUp        = "Call RemoveSetup before PushProxy: the setup container can still write the run's binds."
	errNowhereClosedPushText = "Open another run: this run is closed."
)

// PushProxy is [Nowhere.PushProxy], with Forager's order of checks.
func (n *nowhere) PushProxy() (hostProxy, error) {
	n.note("push proxy")
	switch {
	case n.joining:
		return hostProxy{}, errors.New(errNowhereJoining)
	case n.ended:
		return hostProxy{}, errors.New(errNowhereClosedPushText)
	case n.values.NoPushProxy:
		return hostProxy{}, errors.New(errNowhereNoPush)
	case n.open != nil && n.open.kind == event.StepCopy:
		return hostProxy{}, fmt.Errorf("Exit the copy step before you start the push proxy: a join during it closes the push proxy.\nThe copy step is step %d.", n.open.n)
	case n.ContainerKept():
		return hostProxy{}, errors.New(errNowhereKept)
	case n.setupUp:
		return hostProxy{}, errors.New(errNowhereSetupUp)
	}
	if n.values.PushProxyErr != nil {
		if err := n.values.PushProxyErr(); err != nil {
			return hostProxy{}, err
		}
	}
	url, bundle := n.values.PushProxy, n.values.PushCABundle
	if url == "" {
		url, bundle = n.values.Proxy, n.values.CABundle
	}
	var once sync.Once
	return hostProxy{proxy: proxygit.Proxy{URL: url, CABundle: bundle}, close: func() error {
		once.Do(func() { n.note("push proxy closed") })
		return nil
	}}, nil
}

func (n *nowhere) StackProxy() (hostProxy, error) {
	n.note("stack proxy")
	if n.values.StackProxyErr != nil {
		return hostProxy{}, n.values.StackProxyErr
	}
	url := n.values.StackProxy
	if url == "" {
		url = "http://qory:nowhere@127.0.0.1:9"
	}
	var once sync.Once
	return hostProxy{proxy: proxygit.Proxy{URL: url, CABundle: n.values.StackCABundle}, close: func() error {
		once.Do(func() { n.note("stack proxy closed") })
		return nil
	}}, nil
}

func (n *nowhere) StartStep(kind, name string) (hostStep, error) {
	if n.joining {
		return nil, errors.New("start the host step after Join returns")
	}
	if n.open != nil {
		return nil, fmt.Errorf("exit step %d before the next host step starts", n.open.n)
	}
	if n.values.StepErr != nil {
		if err := n.values.StepErr(kind); err != nil {
			return nil, err
		}
	}
	n.steps++
	n.open = &nowhereStep{r: n, n: n.steps, kind: kind}
	n.event(StepEvent{Type: "step_started", Step: n.steps, Name: name, Kind: kind})
	return n.open, nil
}

// StartStepAt is StartStep: the fake keeps no step times.
func (n *nowhere) StartStepAt(kind, name string, _ time.Time) (timedStep, error) {
	step, err := n.StartStep(kind, name)
	if err != nil {
		return nil, err
	}
	return step.(*nowhereStep), nil
}

// event passes e to OnStep, when the run has one.
func (n *nowhere) event(e StepEvent) {
	if n.values.OnStep != nil {
		n.values.OnStep(e)
	}
}

// nowhereStep is a host step of a run [OpenNowhere] opened.
type nowhereStep struct {
	r      *nowhere
	n      int
	kind   string
	exited bool
}

func (s *nowhereStep) Log(b []byte) error {
	if s.r.joining {
		return fmt.Errorf("write step %d's lines after Join returns", s.n)
	}
	if s.exited {
		return fmt.Errorf("step %d exited", s.n)
	}
	s.r.event(StepEvent{Type: "log", Step: s.n, Line: string(b)})
	return nil
}

func (s *nowhereStep) Exit(state string, exitCode int) error {
	if s.r.joining {
		return fmt.Errorf("exit step %d after Join returns", s.n)
	}
	if s.exited {
		return fmt.Errorf("step %d exited already", s.n)
	}
	if s.r.values.StepExitErr != nil {
		if err := s.r.values.StepExitErr(s.kind); err != nil {
			return err
		}
	}
	s.exited = true
	s.r.open = nil
	s.r.event(StepEvent{Type: "step_exited", Step: s.n, State: state, ExitCode: exitCode})
	return nil
}

// ExitAt is Exit: the fake keeps no step times.
func (s *nowhereStep) ExitAt(state string, exitCode int, _ time.Time) error {
	return s.Exit(state, exitCode)
}

// Image is the image of the gateway's run answer: with AtGateway, the answer of the
// gateway in this process; otherwise [answeredImage].
func (n *nowhere) Image() session.Image {
	img := n.image
	if n.at != nil {
		img = n.at.run.Image()
	}
	if n.values.OnImage != nil {
		n.values.OnImage(img)
	}
	return img
}

func (n *nowhere) System() string       { return n.values.System }
func (n *nowhere) Repositories() string { return n.values.Repositories }
func (n *nowhere) SessionSecrets() []string {
	return slices.Clone(n.values.SessionSecrets)
}

// Dir is the folder of the run's record: with Real, that of the run at the gateway in this
// process, whose events qory reads the full suite's commit from.
func (n *nowhere) Dir() string {
	if n.values.Real {
		return n.at.run.Dir()
	}
	return n.dir
}

// SetSetupLimit makes d the limit of a run's setup in place of 30 minutes, and returns
// what restores it.
func SetSetupLimit(d time.Duration) func() {
	setupBound = d
	return func() { setupBound = setupLimit }
}

// SetBeforeJoin makes qory run call f once the harness is composed, before each session of
// the run joins, and returns what restores the default.
func SetBeforeJoin(f func()) func() {
	beforeJoin = f
	return func() { beforeJoin = nil }
}

// CopiedModules reads and composes the checkout the process stands in the way qory
// harness compose --home home does, "" for the configuration's home, writes nothing, and
// returns each module's name with whether the home contains copies of its files.
func CopiedModules(home string) (map[string]bool, error) {
	pr, err := prepare(io.Discard, io.Discard, composeOptions{homeOptions: homeOptions{home: home}})
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, m := range pr.res.Modules {
		out[m.Name] = m.Copy
	}
	return out, nil
}

// SetRunCodeCAFile makes qory run redeem a run code over TLS checked against the
// authorities in caFile, in place of the system's roots, and returns what restores the
// default.
func SetRunCodeCAFile(caFile string) func() {
	before := runCodeVia
	runCodeVia = func(gatewayURL string) server.Via { return server.Via{URL: gatewayURL, CAFile: caFile} }
	return func() { runCodeVia = before }
}

// RedeemRunCode redeems the run code in file through the gateway at gatewayURL with the
// key pair k, its proof made at now, as qory run redeems one, and returns the run's id
// and its run key.
func RedeemRunCode(ctx context.Context, k *accesskey.Key, file, gatewayURL string, now time.Time) (runID, key string, err error) {
	code, _, _, _, err := readRunCode(file, nil)
	if err != nil {
		return "", "", err
	}
	got, _, err := redeemRunCode(ctx, k, &runCode{code: code, gateway: gatewayURL}, "run-01", func() time.Time { return now }, io.Discard)
	if err != nil {
		return "", "", err
	}
	return got.key.RunID, got.value, nil
}

// GiveRunCode reads the run code of --run-code-file file as qory run does, with the
// process's stdin and the gateway https://gateway.example:8443, and returns whether
// the code came from stdin, and the error.
func GiveRunCode(file string) (bool, error) {
	c, err := givenRunCode(true, true, false, file, "https://gateway.example:8443", os.Stdin)
	return c != nil && c.stdin, err
}

// SetRunCodeWait makes qory run wait for first, in place of a second, before it sends a
// redemption without an answer again, and send it for limit in place of 15 minutes. It
// returns what restores the defaults.
func SetRunCodeWait(first, limit time.Duration) func() {
	beforeWait, beforeLimit := runCodeWait, runCodeLimit
	runCodeWait, runCodeLimit = first, limit
	return func() { runCodeWait, runCodeLimit = beforeWait, beforeLimit }
}

// SetBuildPrebuildStep makes qory run prebuild-step build its image with f, in place of
// the build of internal/prebuild, and returns what restores the default.
func SetBuildPrebuildStep(f func(ctx context.Context, o devimage.Options) (devimage.Result, error)) func() {
	before := buildPrebuildStep
	buildPrebuildStep = f
	return func() { buildPrebuildStep = before }
}

// ReservedMounts is the check of a walled run's read-write mounts, other than its
// checkout at root, against the home folder and the state directory, which qory run
// makes before the run starts anything.
func ReservedMounts(root string, mounts []wall.Mount) error {
	return reservedMounts(root, mounts)
}

// KeepRunHomes keeps the home of each run of [runHomeAt] once the run is over, for a test
// that reads it then, and returns a function that removes them again at a run's end.
func KeepRunHomes() func() {
	runHomesKept = true
	return func() { runHomesKept = false }
}

// SetTempStoreDir sets the store of a run whose checkout is read-only to dir, and returns
// a function that restores it.
func SetTempStoreDir(dir string) func() {
	before := tempStoreDir
	tempStoreDir = dir
	return func() { tempStoreDir = before }
}

// SetDestinationsDir sets the folder qory destination clone clones into to dir, and
// returns what restores it.
func SetDestinationsDir(dir string) func() {
	before := destinationsDir
	destinationsDir = dir
	return func() { destinationsDir = before }
}

// SetRunStartFolder sets the folder that a run in a wall started in, and returns a
// function that restores the check.
func SetRunStartFolder(dir string) func() {
	before := runStartFolder
	runStartFolder = func() string { return dir }
	return func() { runStartFolder = before }
}

// SetCheckoutUnwritable makes a run read every checkout as one it cannot write, as a
// read-only mount does for root too, and returns a function that restores the check.
func SetCheckoutUnwritable() func() {
	checkoutWritable = func(string) bool { return false }
	return func() { checkoutWritable = canWrite }
}

// SetInstallRuntimes sets whether qory run installs its runtime's program, and returns
// what restores the setting before. TestMain turns it off for the tests of other parts.
func SetInstallRuntimes(on bool) func() {
	before := installRuntimes
	installRuntimes = on
	return func() { installRuntimes = before }
}

// SetInstallStandIn makes a run of Claude Code that installs nothing start a copy of its
// launch's program, from a new folder under root that others can read, as an install
// makes one, and returns what restores the default. A launch whose Command is a name, such
// as sh, or an absolute path that is no file on this machine, such as the agent of a test's
// image, gets a program that runs that Command where the session runs, inside its container
// behind a wall. A launch whose Command is claude, or a file that cannot be read, gets a
// program that exits 0, so no test starts Claude Code.
func SetInstallStandIn(root string) func() {
	before := installStandIn
	installStandIn = func(command string) (*runtimeinstall.Installed, error) {
		data, err := os.ReadFile(command)
		switch {
		case command == "claude":
			data = []byte("#!/bin/sh\nexit 0\n")
		case !filepath.IsAbs(command) || errors.Is(err, fs.ErrNotExist):
			data = []byte("#!/bin/sh\nexec '" + command + "' \"$@\"\n")
		case err != nil:
			data = []byte("#!/bin/sh\nexit 0\n")
		}
		folder, err := os.MkdirTemp(root, "claude-")
		if err != nil {
			return nil, err
		}
		if err := os.Chmod(folder, 0o755); err != nil {
			return nil, err
		}
		if err := os.Mkdir(filepath.Join(folder, "bin"), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(folder, "bin", "claude"), data, 0o755); err != nil {
			return nil, err
		}
		standInMu.Lock()
		lastStandIn = filepath.Join(folder, "bin", "claude")
		standInMu.Unlock()
		return &runtimeinstall.Installed{Runtime: "claude", Version: "0", Dir: folder}, nil
	}
	return func() { installStandIn = before }
}

// BeforeInstallStandIn makes a run of Claude Code call f before the stand-in install of
// [SetInstallStandIn], after the compose and before inputs.json, and returns what restores
// the default.
func BeforeInstallStandIn(f func()) func() {
	before := installStandIn
	installStandIn = func(command string) (*runtimeinstall.Installed, error) {
		f()
		return before(command)
	}
	return func() { installStandIn = before }
}

var (
	standInMu   sync.Mutex
	lastStandIn string
)

// LastStandIn is the program of the stand-in install that the last run of Claude Code
// got, from [SetInstallStandIn].
func LastStandIn() string {
	standInMu.Lock()
	defer standInMu.Unlock()
	return lastStandIn
}

// The tests run as on a Linux machine, whatever machine runs them: a run with no wall
// installs the Linux build. A test of another machine sets [SetMachinePlatform].
func init() { machinePlatform = wallPlatform }

// MachinePlatformOutsideTests is this machine's platform as qory run reads it outside the
// tests: a package's variables get their values before its init functions run.
var MachinePlatformOutsideTests = machinePlatform

// SetMachinePlatform makes this machine's platform platform, <os>/<arch>, and returns
// what restores the default of the tests.
func SetMachinePlatform(platform string) func() {
	machinePlatform = platform
	return func() { machinePlatform = wallPlatform }
}

// SetNpmRegistry makes qory run install from the npm registry at url, and returns what
// restores the default.
func SetNpmRegistry(url string) func() {
	before := npmRegistry
	npmRegistry = url
	return func() { npmRegistry = before }
}

// SetAgentVariablesFrom makes runtimes, a runtimes.json, the runtime list whose agent
// variables a run writes into its inputs.json, in place of Forager's, and returns what
// restores the default.
func SetAgentVariablesFrom(runtimes string) func() {
	before := agentVariables
	agentVariables = func() ([]string, error) {
		return agentVariablesFrom(func() ([]foragerRuntime, error) {
			return readRuntimeList(func() ([]byte, error) { return []byte(runtimes), nil })
		})
	}
	return func() { agentVariables = before }
}

// SetRunRuntimes makes names the runtimes that a run from a run code runs on, and
// returns what restores the default.
func SetRunRuntimes(names ...string) func() {
	before := runRuntimes
	runRuntimes = func() []string { return names }
	return func() { runRuntimes = before }
}

// SetRuntimeKeys makes qory run check npm's signatures with keys, and returns what
// restores the default.
func SetRuntimeKeys(keys []runtimeinstall.SigningKey) func() {
	before := runtimeKeys
	runtimeKeys = keys
	return func() { runtimeKeys = before }
}

// SetInstanceAddress makes qory run read the address of its Qory Apiary instance with
// f, and returns what restores the default.
func SetInstanceAddress(f func(*config.Forager) string) func() {
	before := instanceOf
	instanceOf = f
	return func() { instanceOf = before }
}

// InstanceAddress is instanceAddress.
var InstanceAddress = instanceAddress

// SetFullSuite makes every run's session run the full suite as full_suite of the run documents'
// type_settings does, and returns what restores the default.
func SetFullSuite(yes bool) func() {
	before := fullSuiteOf
	fullSuiteOf = func(*codeRun) bool { return yes }
	return func() { fullSuiteOf = before }
}

// SetPlan makes qory take workflow for the workflow of the run and plan for the plan type set in
// workflows.<name>.plan for it, as a run with a run code and that stack has them, and returns what restores
// the default.
func SetPlan(workflow, plan string) func() {
	before := planOf
	planOf = func(*codeRun, map[string]stack.Workflow) (string, string) { return workflow, plan }
	return func() { planOf = before }
}

// ChangeRequestName is the name of the folder of the change request ref of collection.
func ChangeRequestName(collection, ref string) string { return changeRequestName(collection, ref) }

// SetGOOS makes qory take goos for the operating system that it runs on, as the point for a suite
// whose container did not start reads it, and returns what restores the default.
func SetGOOS(name string) func() {
	before := goos
	goos = name
	return func() { goos = before }
}

// SetScopeCheckLimit makes d the limit of a scope check in place of 30 seconds, and returns
// what restores it.
func SetScopeCheckLimit(d time.Duration) func() {
	before := scopeCheckLimit
	scopeCheckLimit = d
	return func() { scopeCheckLimit = before }
}

// SetScopeClone makes err the error of each clone of a scope check, and returns what
// restores the clone.
func SetScopeClone(err error) func() {
	before := scopeClone
	scopeClone = func(context.Context, []string, string, string, preparation.WorkRepository, string) error { return err }
	return func() { scopeClone = before }
}

// SetNoScopeChecks has each home read as one with no scope-checks.json, and returns what
// restores the read.
func SetNoScopeChecks() func() {
	before := loadScopeChecks
	loadScopeChecks = func(string) (map[string]compose.ScopeCheck, error) { return nil, nil }
	return func() { loadScopeChecks = before }
}

// SetScopeChecksFromSession2 has the homes of session 1 read as ones with no scope-checks.json,
// and each later home read as it is, and returns what restores the read.
func SetScopeChecksFromSession2() func() {
	before := loadScopeChecks
	var mu sync.Mutex
	reads := 0
	loadScopeChecks = func(home string) (map[string]compose.ScopeCheck, error) {
		mu.Lock()
		reads++
		first := reads == 1
		mu.Unlock()
		if first {
			return nil, nil
		}
		return before(home)
	}
	return func() { loadScopeChecks = before }
}

// SetSeedPaths sets the seed verb's paths, and returns what restores the container's.
func SetSeedPaths(p devimage.SeedPaths) func() {
	before := seedPaths
	seedPaths = p
	return func() { seedPaths = before }
}

// SetBuildFetch sets the time limit of the build's fetch, and the fetch itself, as
// prebuild.Settings.Fetch, and returns what restores the defaults.
func SetBuildFetch(limit time.Duration, fetch func(ctx context.Context, dir string, base []string, getenv func(string) string, at preparation.Target, p proxygit.Proxy, report io.Writer) (bool, error)) func() {
	beforeLimit, beforeFetch := buildFetchLimit, buildFetch
	buildFetchLimit, buildFetch = limit, fetch
	return func() { buildFetchLimit, buildFetch = beforeLimit, beforeFetch }
}

// LaunchSnapshot is [launchSnapshot] for a session of run whose plan type its stage writes
// too, with the inputs folder in.
func LaunchSnapshot(ctx context.Context, run *session.Run, in, plan string) (string, error) {
	return launchSnapshot(ctx, foragerRun{run}, in, []string{plan}, []string{plan})
}

// SwitchAgain is [switchAgain].
func SwitchAgain(err error) bool { return switchAgain(err) }

// SetSwitchWait sets the first wait between two sends of the switch to the built image,
// and how long the switch is sent again, and returns what restores the defaults.
func SetSwitchWait(wait, total time.Duration) func() {
	beforeWait, beforeTotal := switchWait, switchFor
	switchWait, switchFor = wait, total
	return func() { switchWait, switchFor = beforeWait, beforeTotal }
}

// ForagerVersion is the forager_version this qory reports, [builtForager].
func ForagerVersion() string { return builtForager() }

// QoryVersion is the qory_version this qory reports, its version's title.
func QoryVersion() string { return build().title() }

// SetMemberSleep replaces the waits of qory apiary mcp between two requests, and returns
// what puts them back.
func SetMemberSleep(sleep func(context.Context, time.Duration) error) (restore func()) {
	old := memberSleep
	memberSleep = sleep
	return func() { memberSleep = old }
}

// SetMemberClock replaces the clock of the requests of a qory apiary mcp that starts, and returns
// what puts it back.
func SetMemberClock(now func() time.Time) (restore func()) {
	old := memberNow
	memberNow = now
	return func() { memberNow = old }
}

// SetMemberCheck sets the check of qory apiary mcp for the artifacts and the verdicts that
// the commands of a member's session send, and returns what puts the one of before back.
func SetMemberCheck(check func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)) (restore func()) {
	return setMemberReady(func(s *memberStart) (memberReady, error) { return memberReady{check: check}, nil })
}

// setMemberReady has each take of qory apiary mcp prepare its session with ready, which knows no
// harness, and answer as a take without a run does. It returns what puts the one of before back.
func setMemberReady(ready func(*memberStart) (memberReady, error)) (restore func()) {
	old := memberPrepare
	memberPrepare = func(s *memberStart, _ context.Context) (memberReady, error) {
		r, err := ready(s)
		r.text = takenText(s.answer)
		return r, err
	}
	return func() { memberPrepare = old }
}

// SetMemberPrepare has each take prepare its session as outside a test, after another of these
// functions, and returns what puts the one of before back.
func SetMemberPrepare() (restore func()) {
	old := memberPrepare
	memberPrepare = (*memberStart).prepare
	return func() { memberPrepare = old }
}

// SetMemberParsers has the sessions of a member get the parsers with fetch, and returns what puts
// the one of before back.
func SetMemberParsers(fetch func(context.Context, io.Writer) (parserfetch.Folder, error)) (restore func()) {
	old := fetchParsers
	fetchParsers = fetch
	return func() { fetchParsers = old }
}

// SetMemberStop has stop called after each step of the preparation of a session, and returns what
// puts the one of before back.
func SetMemberStop(stop func(membersession.Step) error) (restore func()) {
	old := memberStop
	memberStop = stop
	return func() { memberStop = old }
}

// SetBringInBase has merge bring the base into the checkout at root, on the branch ref, and
// returns what puts the one of before back.
func SetBringInBase(merge func(root, ref string) error) (restore func()) {
	return SetMemberPusher(TestPusher{Merge: merge})
}

// TestPusher is the push of a member's session in a test: each function gets the root of the
// checkout and the branch.
type TestPusher struct {
	CommitLeft func(root, ref string) error
	Merge      func(root, ref string) error
	Push       func(root, ref string) (string, error)
	OpenMerge  func(root, ref string) (bool, error)
	MergeStart func() string
}

// SetMemberPusher has the sessions of a member push with p, and returns what puts the push of
// before back.
func SetMemberPusher(p TestPusher) (restore func()) {
	old := memberPusherOf
	memberPusherOf = func(s *memberStart) (memberPusher, error) { return testPusher{p, s}, nil }
	return func() { memberPusherOf = old }
}

type testPusher struct {
	p TestPusher
	s *memberStart
}

func (t testPusher) commitLeft(context.Context, int64) error {
	return t.p.CommitLeft(t.s.place.Root, t.s.branch.Ref)
}

func (t testPusher) merge(ctx context.Context, _ string) (string, error) {
	if t.p.Merge != nil {
		if err := t.p.Merge(t.s.place.Root, t.s.branch.Ref); err != nil {
			return "", err
		}
	}
	head := headCommit(ctx, t.s.place.Root)
	t.s.state.Done.Head = head
	return head, nil
}

func (testPusher) base(bool, bool) (state, version string) { return "", "" }

func (testPusher) told() {}

func (t testPusher) push(ctx context.Context, _ string, _ bool) (membersession.Pushed, error) {
	text, err := t.p.Push(t.s.place.Root, t.s.branch.Ref)
	return membersession.Pushed{At: time.Now(), Text: text, Commit: headCommit(ctx, t.s.place.Root)}, err
}

func (t testPusher) openMerge(context.Context) (bool, error) {
	return t.p.OpenMerge(t.s.place.Root, t.s.branch.Ref)
}

func (t testPusher) ready(*workflowHarness, string, string, writtenInputs) {}

func (t testPusher) mergeStart() string { return t.p.MergeStart() }

// SetStartWait has a take wait for its preparation for at most wait, and returns what puts the
// limit of before back.
func SetStartWait(wait time.Duration) (restore func()) {
	old := startWait
	startWait = wait
	return func() { startWait = old }
}

// SetMemberHome has the takes of qory apiary mcp give the composed home, waits wait in a call
// of get_result, and returns what puts both of before back.
func SetMemberHome(home string, wait time.Duration) (restore func()) {
	before := jobWait
	jobWait = wait
	prepare := setMemberReady(func(*memberStart) (memberReady, error) { return memberReady{home: home}, nil })
	return func() { prepare(); jobWait = before }
}

// KeepTempFolders keeps the entries of the PATH in folders for temporary files, where the tests
// have their programs, for this process.
func KeepTempFolders() { tempFolders = func() []string { return nil } }

// SetMemberRules has qory apiary mcp check what a session of workflow, one of workflows,
// sends with the push checks of home, and returns what puts the check of before back.
func SetMemberRules(home, inputs, workflow string, workflows map[string]stack.Workflow) (restore func()) {
	return setMemberReady(func(s *memberStart) (memberReady, error) {
		now := s.calls.now.Load()
		api, err := s.calls.runAPI(now)
		if err != nil {
			return memberReady{}, err
		}
		r := memberRules{home: home, workflows: workflows, workflow: workflow, access: stack.AccessWrite, inputs: inputs, inputsData: now.inputs}
		check, err := r.check(api, filepath.Join(s.Dir(), pushChecksDir))
		return memberReady{home: home, check: check}, err
	})
}
