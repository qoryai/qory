package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/server"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/session/runtimes"
	"github.com/qoryai/forager/sink"
	"github.com/qoryai/forager/wall"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/pool/explore"
	"github.com/qoryai/qory/internal/pool/prebuild"
	devimage "github.com/qoryai/qory/internal/prebuild"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/runtimelist"
)

// A run whose documents have build builds the environment image of its target inside the
// run, once, before anything reads the run's image, see [runBuild]. It opens in the image
// of wall.prebuild_image, which has nested Docker, and switches to the image it built
// before the image's fetch, so session 1 starts in the built image.

// The words of a run that builds its target's image.
const (
	// textBuildFetch is the line in the fetch step before the fetch for the build, with the
	// repository: it tells this fetch apart from the fetch of the run's repositories.
	textBuildFetch = "fetching %s at its default branch's head to build the environment image"
	// textBuildImage stops a run that builds whose image at its open is not the image of
	// wall.prebuild_image with nested Docker, with the image the run opened in.
	textBuildImage = "ask Qory Apiary's instance admin: the run's policy selects the image %s, and a run that builds its target's image starts in wall.prebuild_image" + codeUsed
	// textBuildLastLine adds to the line of a build that wrote no cause the build's last
	// line of its errors, from the run's record.
	textBuildLastLine = "%s\n  the build's last line: %s"
	// textSwitchFailed ends a run that built its image and could not switch to it.
	textSwitchFailed = "The run built its image, and could not start in that image" + codeUsed
	// textSwitchKept ends a run that built its image and could not switch to it, with a
	// container of the run that may still run.
	textSwitchKept = "The run built its image, and could not start in that image. A container of the run may still run" + codeUsed
	// textBuildPushLimited is what the line of a build session past [prebuild.JoinLimit]
	// says may take that limit.
	textBuildPushLimited = "the build and its push"
	// textBuildAllow stops a run that builds whose wall.images_allow does not cover the
	// place of the built image, with that place.
	textBuildAllow = "add %s to wall.images_allow in forager.yaml: a run that builds its target's image starts in the image it pushes there" + codeUsed
	// textEnvironmentChanged is the line in the fetch step of a build whose environment
	// definition at the fetched commit is not build.environment_ref.
	textEnvironmentChanged = "no action needed: the target's development container configuration changed after Qory Apiary read it, so this build shares no environment image with other builds"
	// textEnvironmentOutside is the line in the fetch step of a build whose environment
	// image is built from a file outside the folder or file build.environment_ref is the
	// id of, see [devimage.ErrOutside].
	textEnvironmentOutside = "keep devcontainer.json, its Dockerfile, build context and local features in .devcontainer/ to share the environment image with other builds: this build reads files outside .devcontainer/, so it shares none"
	// textEnvironmentOnDisk is the line in the fetch step of a build whose folder or file
	// build.environment_ref is the id of is not that object on disk after the checkout,
	// see [devimage.ErrNotOnDisk].
	textEnvironmentOnDisk = "remove the .gitattributes rules, submodules and outward links that change .devcontainer/ or .devcontainer.json on checkout to share the environment image with other builds: the checked-out files differ from the commit, so this build shares none"
	// textRefFailed ends a build whose environment_ref could not be read from the fetched
	// commit, with git's error.
	textRefFailed = "The read of the environment definition in the fetched repository failed: %s" + codeUsed
)

// switchFor is how long the switch to the built image is sent again while the gateway is
// away or may take it later, see [switchAgain]; switchWait is the first wait
// between two sends, which doubles after each, up to switchWaitMost.
const switchWaitMost = 30 * time.Second

var (
	switchFor  = 2 * time.Minute
	switchWait = time.Second
)

// maxCauseLine is the most characters of the build's last line that a line quotes.
const maxCauseLine = 300

// runBuild is the build of the environment image of a run's target, inside the run, as
// the documents' build sets it. Its parts run in this order, each once per run:
//
//  1. [runBuild.checkOpen], after the open: the run's image is wall.prebuild_image's,
//     and its policy is the server's run configuration.
//  2. [runBuild.fetch], in the run's fetch step: the default branch's head of the
//     target, into a build folder in qory's state directory, outside the run's
//     checkout, through the run's host proxy.
//  3. [runBuild.join], once the harness is composed: the build join, the build's result,
//     dev.qory.run.built, and the switch of the run's image to the built image.
//
// The fetch and the build join do not count in the setup's limit: each has a separate
// limit, [prebuild.FetchLimit] and [devimage.Limit].
type runBuild struct {
	build  *contracts.Build
	target *contracts.Target
	runID  string
	// state is qory's state directory, the build folder's parent's.
	state string
	// settings are the build parts' settings; Log is set for each part.
	settings prebuild.Settings
	// startImage is wall.prebuild_image, the name of the image the run opens in.
	startImage string
	// dir is the build folder, "" before [runBuild.fetch] made it, and commit the commit
	// of its fetch.
	dir, commit string
	// noShare is true for a build that shares no environment image: its
	// build.environment_ref is not a git object id, the environment definition at commit
	// is not build.environment_ref, it is not that definition on disk, or the
	// environment image is built from a file outside it. The build then gets neither
	// environment place, see [runBuild.part]. noShareLine is the line that says why,
	// [textEnvironmentChanged], [textEnvironmentOnDisk] or [textEnvironmentOutside], ""
	// for none.
	noShare     bool
	noShareLine string
	// moduleEnv is what the harness's modules export, as [moduleEnv] has it: the seed
	// step's commands get it, see [prebuild.Run.ModuleEnv].
	moduleEnv []string
	// runtimes are the run's runtimes, see [prebuild.Run.Runtimes].
	runtimes []runtimelist.Runtime
}

// buildFetchLimit is the time limit of the build's fetch, [prebuild.FetchLimit], and
// buildFetch, when not nil, the build's fetch, as [prebuild.Settings.Fetch]: a test sets
// them.
var (
	buildFetchLimit = prebuild.FetchLimit
	buildFetch      func(ctx context.Context, dir string, base []string, getenv func(string) string, at preparation.Target, p proxygit.Proxy, report io.Writer) (bool, error)
)

// newRunBuild is the build of the run runID from the run code r, nil when its documents
// have no build. state is qory's state directory, user the configuration directory of
// forager.yaml, as [config.UserDir] returns it, w the wall section of forager.yaml and
// limits the run's wall limits.
func newRunBuild(r *codeRun, runID, state, user string, w *config.ForagerWall, limits wall.Limits) *runBuild {
	if r == nil || r.build == nil || w == nil {
		return nil
	}
	return &runBuild{
		build: r.build, target: r.targetRef, runID: runID, state: state, startImage: w.PrebuildImage,
		settings: prebuild.Settings{
			State: state, RunConfig: filepath.Dir(user), User: w.User,
			Exec: append([]string{wall.HelperPath}, execArgs...), Limits: limits, Fetch: buildFetch,
		},
	}
}

// part is the build of the run as the build parts take it. A build that shares no
// environment image, see [runBuild.noShare], gets neither environment_destination nor
// environment_image: an image built from files the environment_ref does not stand for
// is never pushed to the environment image's place, and the build never starts from an
// image of another definition.
func (b *runBuild) part() prebuild.Run {
	r := prebuild.Run{RunID: b.runID, Target: b.target, ImageDestination: b.build.ImageDestination, ModuleEnv: b.moduleEnv, Runtimes: b.runtimes}
	if !b.noShare {
		r.EnvironmentDestination, r.EnvironmentImage = b.build.EnvironmentDestination, b.build.EnvironmentImage
	}
	if b.build.LargestPrebuiltImageBytes != nil {
		r.LargestImageBytes = *b.build.LargestPrebuiltImageBytes
	}
	return r
}

// checkOpen stops a run that cannot build, once it is open and before anything is
// fetched: its image is not the image of wall.prebuild_image with nested Docker, because
// its policy selected another, which closes it machine_setup_invalid; or its policy, in
// the record at record, is not the server's run configuration, see [prebuild.CheckPolicy],
// which closes it machine_setup_invalid too.
func (b *runBuild) checkOpen(run openedRun, record string) error {
	if img := run.Image(); img.Name != b.startImage || !img.Docker {
		shown := img.Name
		if shown == "" {
			shown = img.Ref
		}
		return &runLineError{&reasonError{code: string(contracts.EndCodeMachineSetupInvalid), text: fmt.Sprintf(textBuildImage, accesskey.ShownName(shown, false))}}
	}
	if err := prebuild.CheckPolicy(record); err != nil {
		return &runLineError{&reasonError{code: string(contracts.EndCodeMachineSetupInvalid), text: err.Error() + codeUsed}}
	}
	return nil
}

// buildPastLimit is the error of a part of the build that ran past its limit, step the
// part, [stepBuildFetch] or [stepBuild], limit the limit it ran past, and limited what
// the line says may take it, "" for the step's: the run ends as a setup past its limit
// does.
type buildPastLimit struct {
	step    prepStep
	limit   time.Duration
	limited string
	err     error
}

func (e *buildPastLimit) Error() string { return e.err.Error() }
func (e *buildPastLimit) Unwrap() error { return e.err }

// errFetchLimit is the cause of the end of the fetch for the build at its limit.
var errFetchLimit = errors.New("the fetch for the build ran past its limit")

// fetch fetches the target's repository at the head of its default branch into a new
// build folder, through the run's host proxy h, under [prebuild.FetchLimit], with its
// lines and a line before it, [textBuildFetch], to w, the fetch step's writer. system is
// the host of the run's repositories. It reads the commit the build builds, and the
// environment_ref of that commit, before the build session can write the folder's .git;
// when the build may not share its environment image, it sets noShare and writes
// noShareLine, if any, see [runBuild.checkShare]. [runBuild.remove] removes the folder. A
// fetch at its limit is a [*buildPastLimit]. A target that is not a repository on system
// ends the run with build_platform_failed, and any other failure of the folder, the
// fetch, the commit's read or the ref's read with target_fetch_failed, the ref's with
// [textRefFailed].
func (b *runBuild) fetch(ctx context.Context, h hostProxy, system string, w io.Writer) error {
	b.settings.Log = func(line string) { fmt.Fprintln(w, "qory run:", line) }
	if b.target != nil && b.target.Address != nil {
		b.settings.Log(fmt.Sprintf(textBuildFetch, integration.Printable(exports.Value(b.target.Address.System+"/"+b.target.Address.Path, false))))
	}
	fetchCtx, cancel := context.WithTimeoutCause(ctx, buildFetchLimit, errFetchLimit)
	defer cancel()
	parent := explore.RunsDir(b.state)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return &runLineError{&reasonError{code: string(contracts.EndCodeTargetFetchFailed), text: err.Error()}}
	}
	dir, err := b.settings.MakeDir(fetchCtx, parent, b.runID)
	b.dir = dir
	if err == nil {
		work, state := filepath.Join(dir, "work"), filepath.Join(dir, "state")
		err = b.settings.FetchHead(fetchCtx, session.HostProxy{ProxyURL: h.proxy.URL, CABundle: h.proxy.CABundle}, system, b.part(), work, state)
		if err == nil {
			b.commit, err = prebuild.Commit(work)
		}
		if err == nil {
			err = b.checkShare(fetchCtx, work, state)
		}
	}
	switch {
	case err == nil:
		if b.noShareLine != "" {
			b.settings.Log(b.noShareLine)
		}
		return nil
	case ctx.Err() == nil && errors.Is(context.Cause(fetchCtx), errFetchLimit):
		return &buildPastLimit{step: stepBuildFetch, limit: prebuild.FetchLimit, err: err}
	case ctx.Err() != nil:
		return &runLineError{err}
	case prebuild.NotRepository(err):
		return &runLineError{&reasonError{code: string(contracts.EndCodeBuildPlatformFailed), text: err.Error()}}
	}
	return &runLineError{&reasonError{code: string(contracts.EndCodeTargetFetchFailed), text: err.Error()}}
}

// checkShare sets noShare and noShareLine from the fetched commit in work. A
// build.environment_ref that is not a git object id is the id of a place that is not a
// git repository, which qory cannot check: the build shares no environment image, with
// no line. Otherwise the line is [textEnvironmentChanged] when the commit's
// environment_ref is not build.environment_ref, [textEnvironmentOnDisk] when the object
// that ref is the id of is not that object on disk, and [textEnvironmentOutside] when its
// environment image is built from a file outside that object. A ref git could not read
// is an error with [textRefFailed].
func (b *runBuild) checkShare(ctx context.Context, work, state string) error {
	if !prebuild.GitObjectID(b.build.EnvironmentRef) {
		b.noShare = true
		return nil
	}
	ref, object, err := b.settings.EnvironmentRef(ctx, work, state, b.commit)
	switch {
	case err != nil:
		return fmt.Errorf(textRefFailed, integration.Printable(err.Error()))
	case ref != b.build.EnvironmentRef:
		b.noShare, b.noShareLine = true, textEnvironmentChanged
	default:
		switch err := devimage.BuiltWithin(work, object, ref); {
		case errors.Is(err, devimage.ErrNotOnDisk):
			b.noShare, b.noShareLine = true, textEnvironmentOnDisk
		case err != nil:
			b.noShare, b.noShareLine = true, textEnvironmentOutside
		}
	}
	return nil
}

// join runs the build in the run's build join, behind its wall, with the build's lines
// to log; then reads its result, writes dev.qory.run.built, and switches the run's image
// to the built image: image_destination, pinned by the digest of the checked result,
// see [switchImage]. A build that failed is the run's failure, with the build's end code,
// see [prebuild.ReadBuild]; a build past its limit is a [*buildPastLimit], and a run that
// Qory Apiary closed during the build, or ended before the build join or the switch,
// a [*buildRunClosed]. A stop at ctx's end returns ctx's error. record is the run's
// record, which [buildCause] reads.
func (b *runBuild) join(ctx context.Context, run openedRun, log func(string), record string) error {
	b.settings.Log = log
	r := b.part()
	joined, err := b.settings.JoinBuild(ctx, run, r, b.dir)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		if closed := endedAtGateway(err); closed != nil {
			return closed
		}
		return &runLineError{&reasonError{code: string(contracts.EndCodeBuildPlatformFailed), text: err.Error()}}
	case joined.RunClosed:
		return &buildRunClosed{res: closedBuild(joined)}
	case joined.TimedOut:
		return &buildPastLimit{step: stepBuild, limit: prebuild.JoinLimit, limited: textBuildPushLimited, err: errors.New("the build's session ran past its limit")}
	}
	built, code, err := prebuild.ReadBuild(ctx, r, b.dir, joined)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case prebuild.PastLimit(err):
		return &buildPastLimit{step: stepBuild, limit: devimage.Limit, err: err}
	case err != nil:
		text := err.Error()
		// The error the build wrote is the line; the record's last line says more only when
		// the build wrote none.
		if !prebuild.WroteError(err) {
			if last := buildCause(record); last != "" {
				text = fmt.Sprintf(textBuildLastLine, text, last)
			}
		}
		return &runLineError{&reasonError{code: string(code), text: text}}
	}
	built.Commit, built.EnvironmentRef = b.commit, b.build.EnvironmentRef
	if err := prebuild.Report(run, built); err != nil {
		return &runLineError{&reasonError{code: string(contracts.EndCodeBuildPlatformFailed), text: err.Error()}}
	}
	if err := switchImage(ctx, run, built.Image); err != nil {
		var refusal *accesskey.Refusal
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case endedAtGateway(err) != nil:
			return endedAtGateway(err)
		case errors.As(err, &refusal) && refusal.Code == codeImageNotAllowed:
			return &runLineError{&reasonError{code: string(contracts.EndCodeMachineSetupInvalid), text: fmt.Sprintf(textBuildAllow, integration.Printable(exports.Value(b.build.ImageDestination, false)))}}
		case errors.Is(err, wall.ErrContainerKept):
			// Forager's words of the kept container are for its caller, not the person.
			return &runLineError{&reasonError{code: string(contracts.EndCodeBuildPlatformFailed), text: textSwitchKept}}
		}
		return &runLineError{&reasonError{code: string(contracts.EndCodeBuildPlatformFailed), text: textSwitchFailed}}
	}
	return nil
}

// moduleEnv is what the modules of the compose res export, NAME=value sorted by name,
// rendered for home as a session's launch has them. It takes nothing a person writes in
// a configuration: neither its env, which may hold a credential and replaces a module's
// value, nor harness.launch's, nor a settings fragment's.
func moduleEnv(res *compose.Result, home string) []string {
	env := res.EnvFor(home)
	out := make([]string, 0, len(res.Exported))
	for name := range res.Exported {
		out = append(out, name+"="+env[name])
	}
	slices.Sort(out)
	return out
}

// codeImageNotAllowed is the gateway's code of a switch to an image under none of the
// machine's wall.images_allow.
const codeImageNotAllowed = "image_not_allowed"

// buildRunClosed is the error of a build during which Qory Apiary closed the run,
// with the build session's result: the run ends as a session's run Qory Apiary
// closed does.
type buildRunClosed struct{ res *session.Result }

func (e *buildRunClosed) Error() string { return "the run was closed during the build" }

// closedBuild is res, the result of a build session Qory Apiary closed, with the
// reason of the run's end: Forager's build session has Qory Apiary's code in
// ClosedReason alone, and run_closed stands for a code qory has no outcome for, as
// [gatewayEndedResend] reads it.
func closedBuild(res *session.Result) *session.Result {
	r := *res
	if r.Reason == "" {
		r.Reason = r.ClosedReason
		if !outcomeOf("", r.Reason).known {
			r.Reason = event.ReasonRunClosed
		}
	}
	return &r
}

// endedAtGateway is the [*buildRunClosed] of err, the error of the build join or of the
// switch, when it is the gateway's 410: the run ended at Qory Apiary, with the
// 410's code. It is nil for any other error.
func endedAtGateway(err error) *buildRunClosed {
	var refusal *accesskey.Refusal
	if !errors.As(err, &refusal) || refusal.Status != http.StatusGone {
		return nil
	}
	return &buildRunClosed{res: closedBuild(&session.Result{RunClosed: true, State: event.StateCancelled, ClosedReason: refusal.Code, ExitCode: -1})}
}

// fetchStepName is the name of the fetch step of a run that fetches none of its
// repositories and fetches its target for the build alone, as [fetchStepName] names the
// fetch of one repository.
func (b *runBuild) fetchStepName() string {
	if b.target == nil || b.target.Address == nil {
		return textFetchStepUnnamed
	}
	return fmt.Sprintf(textFetchStep, integration.Printable(exports.Value(b.target.Address.System+"/"+b.target.Address.Path, false)))
}

// buildLog is the Log of the build's session: each line of its output to w, stderr
// masked with the run's mask list, and never the status descriptor.
func buildLog(w io.Writer) func(string) {
	return func(line string) { fmt.Fprintln(w, line) }
}

// remove removes the build folder, if [runBuild.fetch] made one, and says what it could
// not remove.
func (b *runBuild) remove(said func(string)) {
	if b == nil || b.dir == "" {
		return
	}
	if err := os.RemoveAll(b.dir); err != nil {
		said(removalLine(b.dir, err))
	}
}

// switchImage switches the run's image to ref, the built image pinned by its digest.
// While the gateway is away or may take the switch later, see [switchAgain], it
// sends the same ref again for up to [switchFor], waiting longer each time; never
// another ref. Each send ends at the end of switchFor, so a send that hangs does not
// keep the run past it. The error is the last send's.
func switchImage(ctx context.Context, run openedRun, ref string) error {
	deadline := time.Now().Add(switchFor)
	wait := switchWait
	for {
		sendCtx, cancel := context.WithDeadline(ctx, deadline)
		_, err := run.SwitchImage(sendCtx, ref)
		cancel()
		if err == nil || !switchAgain(err) || time.Now().Add(wait).After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		wait = min(2*wait, switchWaitMost)
	}
}

// switchAgain reports whether err, a switch's error, says the same switch may pass if
// sent again: one of Forager's errors that asks for the same switch again, whose fix
// starts its text, whatever cause it wraps; a 503 from the gateway, as while it closes or
// reopens the run; or a request with no answer, as while the gateway restarts, after which
// the same switch changes nothing. A connection cut while the gateway proves its key has
// the error of a wrong key, so a wrong key ends the switch after [switchFor]. A container
// that may still run ends the switch at once, though its cause can be a timeout.
func switchAgain(err error) bool {
	text := err.Error()
	if strings.HasPrefix(text, "Call SwitchImage again with the same reference") || strings.HasPrefix(text, "Switch the image again once the gateway is back") {
		return true
	}
	var (
		status  *server.StatusError
		refusal *accesskey.Refusal
		key     *server.GatewayKeyError
	)
	switch {
	case errors.Is(err, wall.ErrContainerKept):
		return false
	case errors.As(err, &status):
		return status.Status == http.StatusServiceUnavailable
	case errors.As(err, &refusal):
		return refusal.Status == http.StatusServiceUnavailable
	case errors.As(err, &key):
		return key.Unproven
	}
	return transportFailed(err)
}

// buildCause is the last line the run's build join wrote to stderr, as the record at
// record has it, printable and cut at [maxCauseLine] characters; "" for none. Forager
// masks the record's lines with the run's mask list.
func buildCause(record string) string {
	data, err := os.ReadFile(filepath.Join(record, sink.SessionFile))
	if err != nil {
		return ""
	}
	step := 0
	for line := range bytes.Lines(data) {
		var ev struct {
			Type string `json:"type"`
			Data struct {
				Kind string `json:"kind"`
				Step int    `json:"step"`
			} `json:"data"`
		}
		if json.Unmarshal(line, &ev) == nil && ev.Type == event.StepStarted && ev.Data.Kind == event.StepBuildJoin {
			step = ev.Data.Step
		}
	}
	if step == 0 {
		return ""
	}
	text, _ := stepStderr(record, step)
	last := ""
	for l := range strings.Lines(string(text)) {
		if l = strings.TrimSpace(l); l != "" {
			last = l
		}
	}
	return integration.PrintableWithin(last, maxCauseLine)
}

// buildPastLimitLine is the error of a run whose part of the build, e, ran past its
// limit, see [setupPassed].
func buildPastLimitLine(e *buildPastLimit, runtime string, dispatched bool) error {
	limited := e.limited
	if limited == "" {
		limited = setupSteps[e.step].limited
	}
	return setupPassedAs(e.step, limited, runtime, e.limit, dispatched)
}

// buildRuntime is rt as the build checks an image for it, from its descriptor: its name,
// its title, its system_config, its env_prefixes and its secrets.denies, as
// [agentEnvRuntime] reads them.
func buildRuntime(rt runtimes.Runtime) runtimelist.Runtime {
	a := agentEnvRuntime(rt)
	return runtimelist.Runtime{Name: rt.Name(), Title: a.Title, SystemConfig: a.SystemConfig, EnvPrefixes: a.Env.Prefixes, Denies: a.Env.Denies}
}
