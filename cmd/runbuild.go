package cmd

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/server"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/sink"
	"github.com/qoryai/forager/wall"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/pool/explore"
	"github.com/qoryai/qory/internal/pool/prebuild"
	devimage "github.com/qoryai/qory/internal/prebuild"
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
)

// switchTries is how many times the switch to the built image is sent while the gateway
// answers 503 as it closes or reopens the run, and switchWait the wait between two.
const switchTries = 3

var switchWait = 2 * time.Second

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
// The fetch and the build join do not count in the setup's limit: each has its own,
// [prebuild.FetchLimit] and [devimage.Limit].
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
}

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
			Exec: append([]string{wall.HelperPath}, execArgs...), Limits: limits,
		},
	}
}

// part is the build of the run as the build parts take it.
func (b *runBuild) part() prebuild.Run {
	r := prebuild.Run{
		RunID: b.runID, Target: b.target, ImageDestination: b.build.ImageDestination,
		EnvironmentDestination: b.build.EnvironmentDestination, EnvironmentImage: b.build.EnvironmentImage,
	}
	if b.build.LargestPrebuiltImageBytes != nil {
		r.LargestImageBytes = *b.build.LargestPrebuiltImageBytes
	}
	return r
}

// checkOpen stops a run that cannot build, once it is open and before anything is
// fetched: its image is not the image of wall.prebuild_image with nested Docker, because
// its policy selected another, which closes it machine_setup_invalid; or its policy, in
// the record at record, is not the server's run configuration, see [prebuild.CheckPolicy].
func (b *runBuild) checkOpen(run openedRun, record string) error {
	if img := run.Image(); img.Name != b.startImage || !img.Docker {
		shown := img.Name
		if shown == "" {
			shown = img.Ref
		}
		return &runLineError{&reasonError{code: string(contracts.EndCodeMachineSetupInvalid), text: fmt.Sprintf(textBuildImage, accesskey.ShownName(shown, false))}}
	}
	if err := prebuild.CheckPolicy(record); err != nil {
		return &runLineError{err}
	}
	return nil
}

// buildPastLimit is the error of a part of the build that ran past its limit, step the
// part, [stepBuildFetch] or [stepBuild]: the run ends as a setup past its limit does.
type buildPastLimit struct {
	step prepStep
	err  error
}

func (e *buildPastLimit) Error() string { return e.err.Error() }
func (e *buildPastLimit) Unwrap() error { return e.err }

// errFetchLimit is the cause of the end of the fetch for the build at its limit.
var errFetchLimit = errors.New("the fetch for the build ran past its limit")

// fetch fetches the target's repository at the head of its default branch into a new
// build folder, through the run's host proxy h, under [prebuild.FetchLimit], with its
// lines and a line before it, [textBuildFetch], to w, the fetch step's writer. system is
// the host of the run's repositories. It reads the commit the build builds, before the
// build session can write the folder's .git. [runBuild.remove] removes the folder. A
// fetch at its limit is a [*buildPastLimit].
func (b *runBuild) fetch(ctx context.Context, h hostProxy, system string, w io.Writer) error {
	b.settings.Log = func(line string) { fmt.Fprintln(w, "qory run:", line) }
	if b.target != nil && b.target.Address != nil {
		b.settings.Log(fmt.Sprintf(textBuildFetch, integration.Printable(exports.Value(b.target.Address.System+"/"+b.target.Address.Path, false))))
	}
	fetchCtx, cancel := context.WithTimeoutCause(ctx, prebuild.FetchLimit, errFetchLimit)
	defer cancel()
	parent := explore.RunsDir(b.state)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return &runLineError{err}
	}
	dir, err := b.settings.MakeDir(fetchCtx, parent, b.runID)
	b.dir = dir
	if err == nil {
		work, state := filepath.Join(dir, "work"), filepath.Join(dir, "state")
		err = b.settings.FetchHead(fetchCtx, session.HostProxy{ProxyURL: h.proxy.URL, CABundle: h.proxy.CABundle}, system, b.part(), work, state)
		if err == nil {
			b.commit, err = prebuild.Commit(work)
		}
	}
	switch {
	case err == nil:
		return nil
	case ctx.Err() == nil && errors.Is(context.Cause(fetchCtx), errFetchLimit):
		return &buildPastLimit{step: stepBuildFetch, err: err}
	}
	return &runLineError{err}
}

// join runs the build in the run's build join, behind its wall, with the build's lines
// to log; then reads its result, writes dev.qory.run.built, and switches the run's image
// to the built image: image_destination, pinned by the digest of the checked result,
// see [switchImage]. A build that failed is the run's failure, with the build's end code,
// see [prebuild.ReadBuild], and a build past its limit a [*buildPastLimit]. A stop at
// ctx's end returns ctx's error. record is the run's record, which [buildCause] reads.
func (b *runBuild) join(ctx context.Context, run openedRun, log func(string), record string) error {
	b.settings.Log = log
	r := b.part()
	joined, err := b.settings.JoinBuild(ctx, run, r, b.dir)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return &runLineError{&reasonError{code: string(contracts.EndCodePrebuildFailed), text: err.Error()}}
	}
	built, code, err := prebuild.ReadBuild(ctx, r, b.dir, joined)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case prebuild.PastLimit(err):
		return &buildPastLimit{step: stepBuild, err: err}
	case err != nil:
		text := err.Error()
		if joined == nil || joined.ExitCode != 0 || !hasResult(b.dir) {
			if last := buildCause(record); last != "" {
				text = fmt.Sprintf(textBuildLastLine, text, last)
			}
		}
		return &runLineError{&reasonError{code: string(code), text: text}}
	}
	built.Commit, built.EnvironmentRef = b.commit, b.build.EnvironmentRef
	if err := prebuild.Report(run, built); err != nil {
		return &runLineError{&reasonError{code: string(contracts.EndCodePrebuildFailed), text: err.Error()}}
	}
	if err := switchImage(ctx, run, built.Image); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &runLineError{err}
	}
	return nil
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

// hasResult reports whether the build folder dir has the build's result file.
func hasResult(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, "out", prebuild.ResultFile))
	return err == nil
}

// switchImage switches the run's image to ref, the built image pinned by its digest.
// While the gateway answers 503, as it does when it closes or reopens the run, it sends
// the same ref again, [switchTries] times in all; never another ref.
func switchImage(ctx context.Context, run openedRun, ref string) error {
	for try := 1; ; try++ {
		_, err := run.SwitchImage(ctx, ref)
		var busy *server.StatusError
		if err == nil || !errors.As(err, &busy) || busy.Status != http.StatusServiceUnavailable || try == switchTries {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(switchWait):
		}
	}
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
	var text []byte
	for line := range bytes.Lines(data) {
		var ev struct {
			Type string `json:"type"`
			Data struct {
				Kind   string `json:"kind"`
				Stream string `json:"stream"`
				Bytes  string `json:"bytes"`
				Step   int    `json:"step"`
			} `json:"data"`
		}
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		switch {
		case ev.Type == event.StepStarted && ev.Data.Kind == event.StepBuildJoin:
			step, text = ev.Data.Step, nil
		case ev.Type == event.RunLog && step > 0 && ev.Data.Step == step && ev.Data.Stream == "stderr":
			if chunk, err := base64.StdEncoding.DecodeString(ev.Data.Bytes); err == nil {
				text = append(text, chunk...)
			}
		}
	}
	last := ""
	for l := range strings.Lines(string(text)) {
		if l = strings.TrimSpace(l); l != "" {
			last = l
		}
	}
	last = integration.Printable(last)
	if r := []rune(last); len(r) > maxCauseLine {
		last = string(r[:maxCauseLine]) + "..."
	}
	return last
}

// buildPastLimitLine is the error of a run whose build ran past the limit of step, see
// [setupPassed].
func buildPastLimitLine(step prepStep, runtime string, dispatched bool) error {
	limit := prebuild.FetchLimit
	if step == stepBuild {
		limit = devimage.Limit
	}
	return setupPassed(step, runtime, limit, dispatched)
}
