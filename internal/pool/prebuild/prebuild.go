// Package prebuild has the parts of the build of a run's environment image, for qory run
// once it redeemed a run code whose documents have build: they build the environment of
// the run's target into images behind the wall of the run, push them to the places the
// documents set, and write the run's dev.qory.run.built. The caller opens and closes the
// run. The parts, in the order a caller runs them:
//
//  1. The checks before anything is made: [CheckPlaces], [CheckRegistry] and
//     [CheckEnvironmentRef] take the documents' values and the machine's registry, and
//     [CheckPolicy] reads the run's record once the run is open: a run whose policy is
//     not the one of the server's run configuration does not build.
//  2. The build folder: [Settings.MakeDir] makes <parent>/<run_id>, mode 0700, with
//     state/, the XDG_STATE_HOME of every command, and work/, an empty git working tree.
//  3. The fetch, in qory run's process: through the run's host proxy,
//     [Settings.FetchHead] fetches the repository of the documents' target into work,
//     at the head of its default branch, with [preparation.RunPrebuild]. Every git of the
//     fetch starts from the environment of [child.Env], so git is found on its PATH.
//  4. The commit: [Commit] reads it from work/.git, with no git run, and
//     [Settings.EnvironmentRef] the environment_ref of its environment definition.
//  5. The step, behind the wall: [Settings.JoinBuild] joins the run's build join, a
//     session with [session.SessionSpec.Build], with the qory helper's [StepArgs] and
//     the [Step] as its command, work as its working
//     folder and out mounted writable. [RunStep] builds work on the wall's nested
//     Docker and pushes the images through the run's proxy, with no login: the target
//     image as <image_destination>:<run_id>, and the environment image the build keeps
//     apart as <environment_destination>:<run_id>. A run with environment_image builds
//     the target image from it, and builds no environment image. A run whose
//     environment definition at the fetched commit, [Settings.EnvironmentRef], is not
//     its environment_ref gets neither place, and pushes the target image alone. The
//     session gets no variable of this machine's, none of the run's and no model key.
//     Its lines go to the log.
//  6. The report: [ReadBuild] reads out/result.json and checks each image's name
//     against the run's destinations, then [Report] writes dev.qory.run.built with the
//     target image, its size, the commit and the build's environment_ref; the
//     environment image, by its digest, when the build kept one apart and it was
//     pushed, or the build started from environment_image; and the base image, by its
//     digest, when the build resolved the image its target step starts from.
//
// The nested Docker's images and build cache go with the wall when the run closes; this
// machine's Docker has none of them, and the registry keeps the images pushed.
package prebuild

import (
	"bufio"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/policy"
	"github.com/qoryai/forager/server"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/sink"
	"github.com/qoryai/forager/wall"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/pool/child"
	"github.com/qoryai/qory/internal/pool/explore"
	devimage "github.com/qoryai/qory/internal/prebuild"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/proxygit"
	"github.com/qoryai/qory/internal/runtimelist"
	"github.com/qoryai/qory/internal/secretmask"
)

// FetchLimit is the time limit of the fetch, [Settings.FetchHead], which the caller sets.
const FetchLimit = 15 * time.Minute

// JoinLimit is the time limit of the build's session, [Settings.JoinBuild]: the build's
// limit, [devimage.Limit], and 10 minutes for the push of its images and the read of
// their digests.
const JoinLimit = devimage.Limit + 10*time.Minute

// fetchPrefix starts each line and error of [preparation.RunPrebuild].
const fetchPrefix = "qory run: "

// The words of a build stopped by the end of its context: the fix, the step, then the
// cause.
const (
	textStoppedBuild = "start the run again with a new run code: the run was cancelled during the build: %v"
	textStoppedPush  = "start the run again with a new run code: the run was cancelled during the push: %v"
)

// The words of the parts. Each is one format string. Those a run prints during its build
// start with [buildPrefix], as the build's lines do.
const (
	// textNoTarget and textNoSystem are the cause alone, since a build runs in a
	// dispatched run.
	textNoTarget    = buildPrefix + "The run's target is not a repository, so the build did not start\n  The target has no address on %s, the host of the run's repositories, and the build builds a repository."
	textNoSystem    = buildPrefix + "The run's target is not a repository, so the build did not start\n  The run has no host for its repositories, and the build builds a repository."
	textNotReported = "update qory: the build's result could not be written to the run: %v"
	textPlaceSecret = "ask Qory Apiary's instance admin: the run's %s contains qak_, qrk_, qecr_, qecn_, qecp_, qecg_, qeci_, qecd_ or qecm_, which start a secret, and qory writes no image with them to dev.qory.run.built"
	textPlaceCase   = "ask Qory Apiary's instance admin: the run's %s has upper-case letters, and qory writes images to dev.qory.run.built by lower-case references alone"
	textNotServer   = buildPrefix + "set a run configuration for the run's workspace in Qory Apiary: the build runs under its policy alone, and the run's policy is %s"
	textNotRegistry = "set pool.registry to the registry of Qory Apiary's QORY_REGISTRY, or ask its instance admin: the run's %s is not under %s"
	textNotJoined   = buildPrefix + "check the wall and wall.prebuild_image in the run configuration's forager.yaml: the build's session behind the wall did not start: %s"
	textRefused     = buildPrefix + "take the work item in again in Qory Apiary: the gateway returned an error for the start of the build: %s"
	textNoAnswer    = buildPrefix + "take the work item in again in Qory Apiary: the start of the build got no response from the gateway, so qory cannot tell whether the build ran"
	textGatewayKey  = buildPrefix + "ask Qory Apiary's instance admin to check the run's gateway: %s, so qory cannot tell whether the build ran"
	textNoResult    = buildPrefix + "check the build's lines behind the wall: its result, out/" + ResultFile + ", could not be read: %s"
	textStepExited  = buildPrefix + "check the build's lines behind the wall: the step %s and wrote no error"
	textResultPlace = buildPrefix + "check the build's lines behind the wall: its result has the image %s for the run's %s, which is %s"
)

// buildPrefix starts the words of the parts a run prints during its build: [devimage.Prefix].
const buildPrefix = devimage.Prefix

// maxInspect is the most bytes read of docker image inspect's answer.
const maxInspect = 1 << 20

// inspectFormat is what docker image inspect prints of the image: one JSON object.
const inspectFormat = `{"repo_digests":{{json .RepoDigests}},"os":{{json .Os}},"architecture":{{json .Architecture}},"variant":{{json .Variant}}}`

var (
	// runIDShape is a run id: a UUID in the canonical lower-case form.
	runIDShape = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	// pinnedShape is an image pinned by digest, as the result's base image is.
	pinnedShape = regexp.MustCompile(`^[^@\s]+@sha256:[0-9a-f]{64}$`)
	// destinationShape is a place at a registry, as image_destination and
	// environment_destination are: image_place of the run contract's
	// documents.schema.json, in lower case. The host is DNS labels joined by dots, with
	// hyphens inside a label, and an optional port; or one label and a port; or
	// localhost. The path has no tag and no digest.
	destinationShape = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)+(?::[0-9]{1,5})?|[a-z0-9](?:[a-z0-9-]*[a-z0-9])?:[0-9]{1,5}|localhost)(?:/[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*)+$`)
)

// Settings are what the parts of a build take from qory run's settings.
type Settings struct {
	// State is qory run's state directory, an absolute path. Every command's PATH leaves
	// out <State>/pool/runs, as [explore.RunsDir] has it.
	State string
	// RunConfig is the XDG_CONFIG_HOME of every command, an absolute directory: the
	// configuration directory whose qory/forager.yaml sets the wall.
	RunConfig string
	// User is wall.user of RunConfig's forager.yaml: the wall user the image runs as.
	User string
	// Exec is the helper's exec verb behind the wall, and Limits the wall's limits,
	// wall.cpus, wall.memory, wall.pids_limit and wall.shm_size.
	Exec   []string
	Limits wall.Limits
	// Fetch fetches the target's repository, as [preparation.RunPrebuild]; nil is
	// preparation.RunPrebuild. A test replaces it.
	Fetch func(ctx context.Context, dir string, base []string, getenv func(string) string, at preparation.Target, p proxygit.Proxy, report io.Writer) (bool, error)
	// Git is the git binary that makes work an empty working tree; empty is git. A name
	// with no path separator is found on the PATH every command gets, as
	// [child.Program] has it.
	Git string
	// Log takes each line the commands write, and each failure.
	Log func(line string)
}

// Run is the build of one run, as the build member of the documents of its run code
// sets it.
type Run struct {
	// RunID is the run's id.
	RunID string
	// Target is the documents' target, nil for none: the build fetches the repository
	// at its address, on the run's system.
	Target *contracts.Target
	// ImageDestination is the build's image_destination: where the target image is
	// pushed, as <ImageDestination>:<RunID>.
	ImageDestination string
	// EnvironmentDestination is the build's environment_destination: where the
	// environment image the build keeps apart is pushed, as
	// <EnvironmentDestination>:<RunID>. It is "" when EnvironmentImage is set.
	EnvironmentDestination string
	// EnvironmentImage is the build's environment_image: the image the build's target
	// step starts from, by digest, as [devimage.Options.EnvironmentImage]; "" builds the
	// environment step. A build whose environment image is not in its registry ends
	// with environment_image_missing, see [ReadBuild]. Both EnvironmentDestination and
	// EnvironmentImage are "" for a build whose environment definition at the fetched
	// commit is not the build's environment_ref, see [Settings.EnvironmentRef]: it
	// pushes the target image alone and reports no environment image.
	EnvironmentImage string
	// LargestImageBytes is the build's largest_prebuilt_image_bytes: the largest size
	// of the repository's image, before qory adds its tools, in decimal bytes, as docker
	// image inspect reports it. A larger image stops the build. 0 is no limit.
	LargestImageBytes int64
	// ModuleEnv are the variables the harness's modules export, NAME=value, as
	// [devimage.Options.ModuleEnv]: the seed step's commands get them. nil is none.
	ModuleEnv []string
	// Runtimes are the run's runtimes, as [devimage.Options.Runtimes] has them.
	Runtimes []runtimelist.Runtime
}

// Joiner runs a session behind the wall of an open run, as [session.Run.Join].
type Joiner interface {
	Join(ctx context.Context, spec session.SessionSpec) (*session.Result, error)
}

// JoinBuild runs the build of r behind the wall of the run j joins, in one session: the
// qory helper's [StepArgs] and [Step.Args], in dir/work, with dir/out, which it makes
// with r's Runtimes in [devimage.RuntimesFile] alone, mounted writable, as places a
// walled run writes. dir is the build folder, as [Settings.MakeDir] makes it, with the
// build's code fetched into work. The session gets no variable of this machine's, none
// of the run's and no model key: the wall gives it the run's proxy and bundle, and
// nothing else. It may take [JoinLimit]: past it, the result has TimedOut. Its output
// goes to the log. It reads r's RunID, places, LargestImageBytes, ModuleEnv and
// Runtimes alone, and of s, RunConfig, User, Exec, Limits and Log; the caller checks
// that User is set. It returns the session's result, and the error of a session that
// did not start or that ctx's end stopped, a failure of
// [contracts.EndCodeBuildPlatformFailed], see [joinError]: [textRefused] for a join the
// gateway returned an error for, [textNoAnswer] for one that got no response, which the
// gateway may have taken, [textGatewayKey] for one whose gateway did not prove the key
// the run key names, and [textNotJoined] for a session that did not start. [ReadBuild]
// then reads what the build wrote.
func (s Settings) JoinBuild(ctx context.Context, j Joiner, r Run, dir string) (*session.Result, error) {
	work, out := filepath.Join(dir, "work"), filepath.Join(dir, "out")
	if err := os.Mkdir(out, 0o700); err != nil {
		return nil, err
	}
	list, err := runtimelist.Encode(r.Runtimes)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(out, devimage.RuntimesFile), list, 0o600); err != nil {
		return nil, err
	}
	st := Step{
		Out: out, RunID: r.RunID, ImageDestination: r.ImageDestination, EnvironmentDestination: r.EnvironmentDestination,
		EnvironmentImage: r.EnvironmentImage, User: s.User,
	}
	if r.LargestImageBytes > 0 {
		st.LargestImageBytes = strconv.FormatInt(r.LargestImageBytes, 10)
	}
	if len(r.ModuleEnv) > 0 {
		env, err := jsonv2.Marshal(r.ModuleEnv)
		if err != nil {
			return nil, err
		}
		st.ModuleEnv = string(env)
	}
	// The session masks its output with the run's mask list, so lines gets it as it is: a
	// second pass would mask inside a placeholder, such as qory-proxy-password.
	lines := s.lines()
	// A build session takes none of the server's variables by Forager's rule; it sets no
	// Run, Machine, LaunchDefaults or LaunchFixed, and Env has nothing. The wall's and
	// Forager's names stay: the proxy, with no password in a build session, NO_PROXY,
	// the bundle's variables and QORY_RUN_ID. The build runs on the session's Docker
	// daemon, so the join asks for one.
	joined, err := j.Join(ctx, session.SessionSpec{
		Command: wall.HelperPath, Args: append(slices.Clone(StepArgs), st.Args()...), Dir: work,
		Mounts: []wall.Mount{{Path: out}}, Written: []string{work, out},
		ForagerFiles: []string{filepath.Join(s.RunConfig, "qory")},
		Exec:         s.Exec, Limits: s.Limits, Build: true, Docker: true, Timeout: JoinLimit,
		Env:   []string{},
		Stdin: strings.NewReader(""), Stdout: lines, Stderr: lines,
	})
	lines.Flush()
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf(textStoppedBuild, context.Cause(ctx))
		}
		return nil, joinError(err)
	}
	return joined, nil
}

// joinError is the error of a build join that failed with err, which it wraps: the
// gateway returned a status or a coded refusal, [textRefused]; the gateway at the run
// key's address did not prove its key, [textGatewayKey]; it got no response, or one that
// could not be read, so the gateway may have taken it, as Forager has it,
// [textNoAnswer]; or the session did not start behind the wall, after the gateway's
// answer or before the request, [textNotJoined]. A refusal with no status is the
// session's, from before any request: a session that did not start.
func joinError(err error) error {
	var (
		status   *server.StatusError
		refusal  *accesskey.Refusal
		document *server.DocumentError
		key      *server.GatewayKeyError
		link     *url.Error
		network  net.Error
	)
	shown := func() string { return integration.Printable(exports.HideError(err).Error()) }
	switch {
	case errors.As(err, &status) || errors.As(err, &refusal) && refusal.Status != 0:
		return &joinFailed{text: fmt.Sprintf(textRefused, shown()), err: err}
	case errors.As(err, &key):
		return &joinFailed{text: fmt.Sprintf(textGatewayKey, integration.Printable(key.Error())), err: err}
	case errors.As(err, &document) || errors.As(err, &link) || errors.As(err, &network) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF):
		return &joinFailed{text: textNoAnswer, err: err}
	}
	return &joinFailed{text: fmt.Sprintf(textNotJoined, shown()), err: err}
}

// joinFailed is the error of a build join that failed: its line, and the join's error,
// which a caller reads with errors.As, a 410 of a run that ended say.
type joinFailed struct {
	text string
	err  error
}

func (e *joinFailed) Error() string { return e.text }
func (e *joinFailed) Unwrap() error { return e.err }

// ReadBuild reads the result the build of r wrote in dir/out, after [Settings.JoinBuild]
// joined its session with the result joined, and checks it against r's places. It
// returns the images for dev.qory.run.built: Image, the target image by its digest, and
// Size; EnvironmentImage, the environment image the build kept apart by its digest, or
// r's environment_image; and Base, the base image by its digest, when the build resolved
// it. It reads r's places, EnvironmentImage and LargestImageBytes alone. With an
// error, it returns the end code of the failure:
// [contracts.EndCodeEnvironmentImageMissing] when the environment image is not in its
// registry, [contracts.EndCodePrebuiltImageTooLarge] when the repository's image is over
// the limit, the code of the cause the build wrote, [causeCode], for any other failure
// it wrote, and [contracts.EndCodeBuildPlatformFailed] for a result it cannot read or
// check. The result is written where the repository's code runs, so a flag counts only
// where r backs it: image_missing with an EnvironmentImage, and image_too_large with a
// LargestImageBytes that the size in the result, if any, is over. A flag r does not
// back is [contracts.EndCodeBuildPlatformFailed]. A build that ran past its limit returns an error for which [PastLimit] is true,
// and a stop at ctx's end its error, with that code too: the caller ends such a run as a
// time-out or a stop. A failure the build wrote to its result, the error it read there,
// returns an error for which [WroteError] is true. It reads the result as readResult
// does, never a file that is not regular or is too large.
func ReadBuild(ctx context.Context, r Run, dir string, joined *session.Result) (session.Built, contracts.EndCode, error) {
	failed := contracts.EndCodeBuildPlatformFailed
	got, readErr := readResult(filepath.Join(dir, "out"))
	switch {
	case ctx.Err() != nil && got.Stopped == stoppedPush:
		return session.Built{}, failed, fmt.Errorf(textStoppedPush, context.Cause(ctx))
	case ctx.Err() != nil:
		return session.Built{}, failed, fmt.Errorf(textStoppedBuild, context.Cause(ctx))
	case readErr != nil:
		return session.Built{}, failed, readErr
	case got.Error != "" && got.TimedOut:
		return session.Built{}, failed, &pastLimit{text: shownError(got.Error)}
	case got.Error != "":
		// The flags count only where the run's documents back them: a run with an
		// environment image, or with a largest size the reported size is over.
		switch {
		case got.ImageMissing && r.EnvironmentImage != "":
			failed = contracts.EndCodeEnvironmentImageMissing
		case got.ImageTooLarge && r.LargestImageBytes > 0 && (got.Target == nil || got.Target.Size == 0 || got.Target.Size > r.LargestImageBytes):
			failed = contracts.EndCodePrebuiltImageTooLarge
		case got.ImageMissing, got.ImageTooLarge:
			failed = contracts.EndCodeBuildPlatformFailed
		default:
			failed = causeCode(got.Cause)
		}
		return session.Built{}, failed, &wroteError{text: shownError(got.Error)}
	case joined != nil && joined.ExitCode != 0:
		return session.Built{}, failed, fmt.Errorf(textStepExited, ended(child.Result{ExitCode: joined.ExitCode}))
	}
	if err := checkResult(got, r); err != nil {
		return session.Built{}, failed, err
	}
	b := session.Built{Image: r.ImageDestination + "@" + got.Target.Digest, Size: got.Target.Size, EnvironmentImage: r.EnvironmentImage, Base: got.Base}
	if got.Environment != nil {
		b.EnvironmentImage = r.EnvironmentDestination + "@" + got.Environment.Digest
	}
	return b, "", nil
}

// causeCodes are the end codes of the causes a build writes to its result.
var causeCodes = map[devimage.Cause]contracts.EndCode{
	devimage.CauseConfigMissing:  contracts.EndCodeBuildConfigMissing,
	devimage.CauseConfigRefused:  contracts.EndCodeBuildConfigRefused,
	devimage.CauseCommandsFailed: contracts.EndCodeBuildCommandsFailed,
	devimage.CausePlatformFailed: contracts.EndCodeBuildPlatformFailed,
}

// causeCode is the end code of cause, the cause a build wrote to its result: the code of
// one of the causes [causeCodes] has, and [contracts.EndCodeBuildPlatformFailed] for none
// and for any other value. The result is written behind the wall, where the repository's
// code runs, so qory takes no other value from it.
func causeCode(cause string) contracts.EndCode {
	if code, ok := causeCodes[devimage.Cause(cause)]; ok {
		return code
	}
	return contracts.EndCodeBuildPlatformFailed
}

// pastLimit is the error of a build that ran past its limit, with the step's words.
type pastLimit struct{ text string }

func (e *pastLimit) Error() string { return e.text }

// Is matches [devimage.ErrLimit].
func (e *pastLimit) Is(target error) bool { return target == devimage.ErrLimit }

// wroteError is the error of a build that wrote its failure to its result.
type wroteError struct{ text string }

func (e *wroteError) Error() string { return e.text }

// WroteError reports whether err, an error of [ReadBuild], is the failure the build wrote
// to its result: the cause from the build, which needs no other line.
func WroteError(err error) bool {
	var w *wroteError
	return errors.As(err, &w)
}

// PastLimit reports whether err is of a build that ran past its limit, [devimage.Limit],
// as the step's result says.
func PastLimit(err error) bool { return errors.Is(err, devimage.ErrLimit) }

// Reporter writes a run's dev.qory.run.built, as [session.Run.Built].
type Reporter interface {
	Built(b session.Built) error
}

// Report writes dev.qory.run.built with b to the run of to: the error says that the
// build's result could not be written to the run.
func Report(to Reporter, b session.Built) error {
	if err := to.Built(b); err != nil {
		return fmt.Errorf(textNotReported, err)
	}
	return nil
}

// checkResult returns an error for a result of the step that is not one of r: a target image that is
// not under image_destination, an environment image that is not under
// environment_destination, or one for a run that has environment_image, and a digest,
// size or base image that dev.qory.run.built does not take.
func checkResult(got stepResult, r Run) error {
	if got.Target == nil {
		return fmt.Errorf(textNoResult, "it has no target image")
	}
	images := []struct {
		member, want string
		image        *stepImage
	}{{"image_destination", r.ImageDestination, got.Target}}
	if got.Environment != nil {
		images = append(images, struct {
			member, want string
			image        *stepImage
		}{"environment_destination", r.EnvironmentDestination, got.Environment})
	}
	for _, i := range images {
		switch {
		case i.want == "":
			return fmt.Errorf(textResultPlace, "an environment image", i.member, "not set")
		case i.image.Name != i.want:
			return fmt.Errorf(textResultPlace, integration.Printable(exports.Value(i.image.Name, true)), i.member, exports.Value(i.want, true))
		case !digestShape.MatchString(i.image.Digest):
			return fmt.Errorf(textNoResult, "a digest is not sha256: and 64 lower-case hexadecimal digits")
		}
	}
	if got.Target.Size < 1 || got.Target.Size > maxSize {
		return fmt.Errorf(textNoResult, "the target image's size is out of range")
	}
	if got.Environment != nil && got.Environment.Size != 0 {
		return fmt.Errorf(textNoResult, "it has a size for the environment image")
	}
	if b := got.Base; b != "" && (!pinnedShape.MatchString(b) || !policy.ImageReference(b) || strings.ToLower(b) != b || accesskey.ContainsSecret(b)) {
		return fmt.Errorf(textNoResult, "the base image is not pinned by digest")
	}
	return nil
}

// FetchHead fetches the repository of r's target, at the head of its default branch,
// into work through the run's host proxy h, as [Settings.Fetch] does, with a line for
// what it fetched, and git started from the environment of [child.Env] with
// XDG_STATE_HOME at state. system is the host of the run's repositories, the server's
// value of [preparation.EnvSystem], "" when it sets none. It reads r's Target alone,
// and of s, State, RunConfig, Fetch and Log. It sets no time limit: ctx carries
// the caller's. h stays open: the caller closes it. A target that is not a repository
// on system is an error: a build builds a repository. No line and no error contains h's
// password. The caller gives the fetch its time limit, [FetchLimit]. The error of a target
// that is not a repository on system is one for which [NotRepository] is true.
func (s Settings) FetchHead(ctx context.Context, h session.HostProxy, system string, r Run, work, state string) error {
	fetch := s.Fetch
	if fetch == nil {
		fetch = preparation.RunPrebuild
	}
	values := func(name string) string {
		if name == preparation.EnvSystem {
			return system
		}
		return ""
	}
	var at preparation.Target
	if r.Target != nil && r.Target.Address != nil {
		at.System, at.Path = r.Target.Address.System, r.Target.Address.Path
	}
	// The fetch's lines and errors start with qory run's prefix, which Log adds.
	log := s.logf()
	lines, flush := maskedLines(child.NewLineWriter("", func(line string) { log(strings.TrimPrefix(line, fetchPrefix)) }))
	p := proxygit.Proxy{URL: h.ProxyURL, CABundle: h.CABundle, Notice: proxygit.NewNotice(lines)}
	fetched, err := fetch(ctx, work, child.Env(s.RunConfig, state, explore.RunsDir(s.State)), values, at, p, lines)
	flush()
	switch {
	case err != nil:
		return errors.New(proxygit.Hide(strings.TrimPrefix(err.Error(), fetchPrefix), &p))
	case !fetched && system == "":
		return &notRepository{errors.New(textNoSystem)}
	case !fetched:
		return &notRepository{fmt.Errorf(textNoTarget, integration.Printable(exports.Value(system, false)))}
	}
	return nil
}

// notRepository is the error of a fetch whose target is not a repository on the run's
// host of repositories, or whose run has no such host: the run's documents, not the
// fetch, stop the build.
type notRepository struct{ err error }

func (e *notRepository) Error() string { return e.err.Error() }
func (e *notRepository) Unwrap() error { return e.err }

// NotRepository reports whether err, an error of [Settings.FetchHead], is of a target
// that is not a repository on the run's host of repositories, or of a run with no such
// host, rather than of the fetch.
func NotRepository(err error) bool {
	var n *notRepository
	return errors.As(err, &n)
}

// Places are the places of a build's images, as the documents set them:
// image_destination, where the target image is pushed; environment_destination, where
// the environment image the build keeps apart is pushed; and environment_image, the
// image the build's target step starts from, by digest. A build has exactly one of
// environment_destination and environment_image.
type Places struct {
	ImageDestination       string
	EnvironmentDestination string
	EnvironmentImage       string
}

// members are the places p sets, each with the name of its documents' member, in the
// order the checks take them.
func (p Places) members() []struct{ member, value string } {
	places := []struct{ member, value string }{{"image_destination", p.ImageDestination}}
	if p.EnvironmentDestination != "" {
		places = append(places, struct{ member, value string }{"environment_destination", p.EnvironmentDestination})
	}
	if p.EnvironmentImage != "" {
		places = append(places, struct{ member, value string }{"environment_image", p.EnvironmentImage})
	}
	return places
}

// CheckPlaces checks the places p of a build before anything is built or pushed: it has
// exactly one of environment_destination and environment_image, each destination is a
// place at a registry, and environment_image is pinned by digest.
func CheckPlaces(p Places) error {
	if (p.EnvironmentDestination == "") == (p.EnvironmentImage == "") {
		return errors.New("ask Qory Apiary's instance admin: the run has both or neither of environment_destination and environment_image, and a build takes one")
	}
	return checkPlaceValues(p)
}

// checkPlaceValues checks each place p sets, as [CheckPlaces] does, whichever of
// environment_destination and environment_image p sets.
func checkPlaceValues(p Places) error {
	// Each image the run reports goes into dev.qory.run.built, which takes a lower-case
	// reference pinned by digest, of at most 255 characters before the digest, with no
	// qak_, qrk_, qecr_, qecn_, qecp_, qecg_, qeci_, qecd_ or qecm_ in it: a value that
	// the event cannot take stops the run here, before anything is built or pushed.
	for _, d := range p.members() {
		image, place := d.value, d.member != "environment_image"
		if place {
			image += "@sha256:" + strings.Repeat("0", 64)
		}
		_, noRegistry := registryOf(d.value)
		switch {
		case accesskey.ContainsSecret(d.value):
			return fmt.Errorf(textPlaceSecret, d.member)
		case strings.ToLower(d.value) != d.value:
			return fmt.Errorf(textPlaceCase, d.member)
		case !place && !policy.ImageReference(image):
			return errors.New("ask Qory Apiary's instance admin: the run's environment_image is not an image pinned by digest, NAME@sha256: and 64 hexadecimal digits with no tag, NAME at most 255 characters")
		case place && (noRegistry != nil || !destinationShape.MatchString(d.value) || !policy.ImageReference(image)):
			return fmt.Errorf("ask Qory Apiary's instance admin: the run's %s is not a place at a registry, a host and a path of at most 255 characters with no tag and no digest", d.member)
		}
	}
	return nil
}

// CheckRegistry checks that the places p pushes to, image_destination and
// environment_destination, are registry or under it, before anything is built or pushed.
// An empty registry checks none. environment_image is not checked: the build pulls it.
func CheckRegistry(p Places, registry string) error {
	if registry == "" {
		return nil
	}
	for _, d := range p.members() {
		if d.member != "environment_image" && d.value != registry && !strings.HasPrefix(d.value, registry+"/") {
			return fmt.Errorf(textNotRegistry, d.member, exports.Value(registry, true))
		}
	}
	return nil
}

// policyFetched is the source of dev.qory.run.policy_applied of a run whose policy is
// the server's run configuration.
const policyFetched = "fetched"

// maxRecordLine is the most bytes of a line of the run's record [policySource] reads.
const maxRecordLine = 4 << 20

// policySource is the source of the last dev.qory.run.policy_applied in the run's
// record, session.jsonl in record, which the open wrote: "fetched" for the server's run
// configuration, "config" for a policy the gateway's machine sets, "none" for none, and
// "" when the record has none that reads.
func policySource(record string) string {
	f, err := os.Open(filepath.Join(record, sink.SessionFile))
	if err != nil {
		return ""
	}
	defer f.Close()
	source := ""
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), maxRecordLine)
	for sc.Scan() {
		var e struct {
			Type string `json:"type"`
			Data struct {
				Source string `json:"source"`
			} `json:"data"`
		}
		if jsonv2.Unmarshal(sc.Bytes(), &e) == nil && e.Type == event.PolicyApplied {
			source = e.Data.Source
		}
	}
	return source
}

// CheckPolicy checks that the policy of the run whose record is at record, as the open
// wrote it, is the server's run configuration's: the machine's policy has none of its
// rules for the registry, so a run under another policy builds nothing. The error says
// which policy the record has.
func CheckPolicy(record string) error {
	if source := policySource(record); source != policyFetched {
		return fmt.Errorf(textNotServer, policyShown(source))
	}
	return nil
}

// policyShown is a policy's source as [textNotServer] says it.
func policyShown(source string) string {
	switch source {
	case "config":
		return "the gateway's machine's"
	case "none":
		return "none"
	}
	return "not recorded"
}

// CheckEnvironmentRef checks a build's environment_ref, ref: a string of 1 to 200
// characters, as dev.qory.run.built takes it.
func CheckEnvironmentRef(ref string) error {
	if ref == "" || utf8.RuneCountInString(ref) > 200 {
		return errors.New("build.environment_ref is not 1 to 200 characters")
	}
	return nil
}

// MakeDir makes the build folder of the run runID, <parent>/<runID>, mode 0700, in
// parent, a folder that exists; and in it state/, mode 0700, the XDG_STATE_HOME of
// every command, and work/, an empty git working tree, into which the build's code is
// fetched. The git of [Settings.Git] makes work/ with the environment of [child.Env].
// It reads State, RunConfig, Git and Log of s; the caller checks that State and
// RunConfig are absolute paths. It returns the folder, links
// resolved, or "" when it was not made; with an error, the folder when it was made, for
// the caller to remove.
func (s Settings) MakeDir(ctx context.Context, parent, runID string) (string, error) {
	if !runIDShape.MatchString(runID) {
		return "", errors.New("the run id is not a UUID in the canonical lower-case form")
	}
	made := filepath.Join(parent, runID)
	if err := os.Mkdir(made, 0o700); err != nil {
		return "", err
	}
	dir, err := filepath.EvalSymlinks(made)
	if err != nil {
		return made, err
	}
	state := filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0o700); err != nil {
		return dir, err
	}
	git := s.Git
	if git == "" {
		git = "git"
	}
	if git, err = child.Program(git, explore.RunsDir(s.State)); err != nil {
		return dir, fmt.Errorf("git init: %w", err)
	}
	cmd := exec.CommandContext(ctx, git, "init", "--quiet", filepath.Join(dir, "work"))
	cmd.Env = append(child.Env(s.RunConfig, state, explore.RunsDir(s.State)), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	out, flush := maskedLines(s.lines())
	cmd.Stdout, cmd.Stderr = out, out
	err = cmd.Run()
	flush()
	if err != nil {
		return dir, fmt.Errorf("git init: %w", err)
	}
	return dir, nil
}

// maskedLines returns a writer that masks what it gets with the process's mask list,
// [secretmask.Default], as a stream, and then writes it to w, and what flushes both. The
// masking comes before w cuts a long line, so a value across the cut is masked whole.
func maskedLines(w *child.LineWriter) (io.Writer, func()) {
	m := secretmask.Default().Writer(w)
	return m, func() {
		m.Flush()
		w.Flush()
	}
}

// lines is the writer of a command's output, a line at a time.
func (s Settings) lines() *child.LineWriter {
	return child.NewLineWriter("", s.logf())
}

// logf is the Log, or one that drops every line.
func (s Settings) logf() func(string) {
	if s.Log == nil {
		return func(string) {}
	}
	return s.Log
}

// ended says how a command ended, for an error.
func ended(r child.Result) string {
	if r.Signal != 0 {
		return "ended on the signal " + r.Signal.String()
	}
	return "exited " + strconv.Itoa(r.ExitCode)
}

// limited writes to w up to n bytes, and drops the rest.
type limited struct {
	w io.Writer
	n int
}

func (l *limited) Write(p []byte) (int, error) {
	k := len(p)
	if k > l.n {
		p = p[:l.n]
	}
	l.n -= len(p)
	if _, err := l.w.Write(p); err != nil {
		return 0, err
	}
	return k, nil
}
