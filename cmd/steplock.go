package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/stack"
	"github.com/qoryai/qory/internal/stepmanifest"
)

// maxLockFileBytes is the most bytes of a version file of the before_session artifact that
// qory reads: the step manifest in it has at most 8 MiB.
const maxLockFileBytes = 16 << 20

// The stops of a run whose step manifest qory cannot read, see [readStepManifest]. Each
// starts with its fix. Only a run from a run code has a workflow, so each ends with
// [codeUsed].
const (
	textLockNoArtifacts = "Run this workflow from a Qory Apiary that serves the work item's artifacts, then take the work item in again.\n" +
		"  The workflow %s runs the steps of a version of %s before its session, and this run cannot read the work item's artifacts" + codeUsed
	textLockNone = "Run the workflow %s so that it pushes %s for version %d of %s, then take the work item in again.\n" +
		"  The workflow %s runs the steps of that version before its session, and the work item has no such version" + codeUsed
	textLockSeveral = "Have the workflow %s push %s under the name main, then take the work item in again.\n" +
		"  The work item has %d artifacts of %s and none is named main, so qory cannot tell which one has the steps of %s" + codeUsed
	textLockBroken = "Have the workflow %s push a version of %s that has its steps, then take the work item in again.\n" +
		"  Version %d of %s %s, so the steps of %s did not run" + codeUsed
	textLockManifest = "%s\n  The steps are in version %d of %s, which the workflow %s pushed, so none of them ran" + codeUsed
	textLockRead     = "Take the work item in again in Qory Apiary: reading the versions of %s failed, so the steps of %s did not run.\n  Cause: %s"
)

// readStepManifest reads the step manifest of the session of the workflow name, whose
// entry declares before, with snapshot the session's launch snapshot in the run folder,
// see [startArtifacts], and plans and written as startArtifacts took them. runLimit is the
// run's time limit, which no step's minutes may pass, 0 for none.
//
// The version of before.PinnedBy.Artifact is the one that the snapshot has, by
// [beforeSessionVersion]: the version that the session reads. The step manifest is that of
// [pinnedLock], read through the run API, since the snapshot has no version of
// before.Artifact that no gate approved. It returns the manifest, checked by
// [stepmanifest.Parse], with the version it came from and criteria, the version of
// before.PinnedBy.Artifact that the session reads and the lock is pinned to.
//
// A run with no run API, no snapshot, or a server with the feature workflow_model off
// stops with [textLockNoArtifacts]. A manifest that Parse refuses stops with
// [textLockManifest], harness_invalid: the harness's workflow wrote it.
func readStepManifest(ctx context.Context, client *runapi.Client, snapshot string, plans, written []string, name string,
	before stack.BeforeSession, runLimit time.Duration) (*stepmanifest.Manifest, stepSource, runapi.Version, error) {
	noArtifacts := fmt.Errorf(textLockNoArtifacts, name, before.Artifact)
	if client == nil || snapshot == "" {
		return nil, stepSource{}, runapi.Version{}, noArtifacts
	}
	index, err := client.Artifacts(ctx)
	if featureOff(err) {
		return nil, stepSource{}, runapi.Version{}, noArtifacts
	}
	if err != nil {
		return nil, stepSource{}, runapi.Version{}, lockReadFailed(before, name, err)
	}
	launched, err := snapshotIndexOf(snapshot)
	if err != nil {
		return nil, stepSource{}, runapi.Version{}, startArtifactsCopyFailed("reading the index of the session's start artifacts", err)
	}
	_, criteria, err := beforeSessionVersion(launched.Artifacts, plans, written, name, before, true)
	if err != nil {
		return nil, stepSource{}, runapi.Version{}, err
	}
	src, raw, err := pinnedLock(ctx, client, index, before, criteria.Number, name)
	if err != nil {
		return nil, stepSource{}, runapi.Version{}, err
	}
	m, err := stepmanifest.Parse(raw, runLimit)
	if err != nil {
		first, rest, _ := strings.Cut(err.Error(), "\n")
		if rest != "" {
			first += "\n  " + strings.ReplaceAll(rest, "\n", "\n  ")
		}
		return nil, stepSource{}, runapi.Version{}, &reasonError{code: string(contracts.EndCodeHarnessInvalid),
			text: fmt.Sprintf(textLockManifest, first, src.Version, src.Artifact, before.PushedBy)}
	}
	return m, src, criteria, nil
}

// noCriteria reports whether the work item has no acceptance criteria: its artifact index,
// read through client, has no version of the type before.PinnedBy.Artifact but versions of
// runs that a member cancelled, and none that a gate approved. A version that no gate
// approved counts as criteria, and so does a withdrawn one: a run may withdraw a version
// that no gate approved, and the locked checks must not go with it. An approved version of
// a cancelled run counts too. name is the workflow of the session. A failed read is an
// error, but not a run with no run API or a server with the feature workflow_model off:
// [readStepManifest] stops those.
func noCriteria(ctx context.Context, client *runapi.Client, before stack.BeforeSession, name string) (bool, error) {
	if client == nil {
		return false, nil
	}
	index, err := client.Artifacts(ctx)
	if featureOff(err) {
		return false, nil
	}
	if err != nil {
		return false, lockReadFailed(before, name, err)
	}
	return !slices.ContainsFunc(index.Artifacts, func(a runapi.Artifact) bool {
		return a.Type == before.PinnedBy.Artifact && (a.ApprovedVersion != nil ||
			slices.ContainsFunc(a.Versions, func(v runapi.Version) bool { return !v.Cancelled }))
	}), nil
}

// untestedCriteria is the version of before.PinnedBy.Artifact that the launch snapshot in
// the folder snapshot has, see [beforeSessionVersion], when a person or a demo checks each
// of its criteria that are not removed, see [untestedCheck]: none has the check Tests, so
// the session runs no steps. plans and written are as [startArtifacts] took them, and name
// is the workflow of the session. It is nil when a criterion has another check, and when
// qory cannot read the snapshot or the version's one file <type>.json in it:
// [readStepManifest] then reads the lock as for any other work item.
func untestedCriteria(snapshot string, plans, written []string, name string, before stack.BeforeSession) *criteriaVersion {
	if snapshot == "" {
		return nil
	}
	launched, err := snapshotIndexOf(snapshot)
	if err != nil {
		return nil
	}
	artifact, v, err := beforeSessionVersion(launched.Artifacts, plans, written, name, before, true)
	file := before.PinnedBy.Artifact + ".json"
	if err != nil || len(v.Files) != 1 || v.Files[0].Filename != file {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(snapshot, artifact.Type, artifact.Name, "v"+strconv.Itoa(v.Number), file))
	if err != nil {
		return nil
	}
	ids, untested, ok := liveCriterionIDs(data)
	if !ok || !untested {
		return nil
	}
	return &criteriaVersion{number: v.Number, ids: ids}
}

// snapshotIndexOf reads index.json of the launch snapshot in the folder snapshot.
func snapshotIndexOf(snapshot string) (*runapi.Index, error) {
	data, err := os.ReadFile(filepath.Join(snapshot, indexFile))
	if err != nil {
		return nil, err
	}
	var index runapi.Index
	if err := json.Unmarshal(data, &index); err != nil {
		return nil, fmt.Errorf("the index does not read: %w", err)
	}
	return &index, nil
}

// lockReadFailed is [textLockRead] for err, a failed read through the run API, with err
// kept for [endCodeOf]: a failed call ends run_api_failed.
func lockReadFailed(before stack.BeforeSession, name string, err error) error {
	return withCause(fmt.Errorf(textLockRead, before.Artifact, name, strings.TrimSuffix(shownError(err), ".")), err)
}

// pinnedLock is the version of the artifact type before.Artifact whose step manifest the
// session of the workflow name runs, of the artifacts that index lists, and the bytes of
// the manifest, the member before.Member of the version's document. Of the artifacts of
// the type, it reads the one named main, or else the only one. The version is the newest
// one, by number, that:
//   - is neither a withdrawal nor a version of a run that a member cancelled;
//   - a run of the workflow before.PushedBy pushed: writer.workflow is that name, so a
//     version of a run with no workflow, of a person, or of another workflow never counts;
//   - has the member before.PinnedBy.Member, a whole number, equal to criteria, the number
//     of the version of before.PinnedBy.Artifact that the session reads.
//
// The version's document is its file <type>.json, the one file of a structured type, read
// through client and checked against the index. The newest runs because a lock made again
// replaces the earlier one for the same criteria: when the agents lock the checks again,
// the steps run the new lock. Only a session of before.PushedBy may push the type, see
// [withheldByPushedBy], and every changed check shows on the gate card where a member
// approves. A version that another workflow pushed never runs.
//
// It stops with [textLockNone] when no version qualifies, [textLockSeveral] for several
// artifacts of the type and none named main, and [textLockBroken], harness_invalid, for a
// version of the workflow whose document cannot be read: a document that is not read
// cannot be compared, and skipping it could run an earlier version that it replaces.
func pinnedLock(ctx context.Context, client *runapi.Client, index *runapi.Index, before stack.BeforeSession, criteria int, name string) (stepSource, []byte, error) {
	none := fmt.Errorf(textLockNone, before.PushedBy, before.Artifact, criteria, before.PinnedBy.Artifact, name)
	var all []runapi.Artifact
	for _, a := range index.Artifacts {
		if a.Type == before.Artifact {
			all = append(all, a)
		}
	}
	if len(all) == 0 {
		return stepSource{}, nil, none
	}
	chosen := slices.IndexFunc(all, func(a runapi.Artifact) bool { return a.Name == defaultName || len(all) == 1 })
	if chosen < 0 {
		return stepSource{}, nil, fmt.Errorf(textLockSeveral, before.PushedBy, before.Artifact, len(all), before.Artifact, name)
	}
	versions := slices.Clone(all[chosen].Versions)
	slices.SortStableFunc(versions, func(a, b runapi.Version) int { return b.Number - a.Number })
	file := before.Artifact + ".json"
	for _, v := range versions {
		if v.Withdrawn || v.Cancelled || v.Writer.Kind != "run" || v.Writer.Workflow == nil || *v.Writer.Workflow != before.PushedBy {
			continue
		}
		broken := func(what string) error {
			return &reasonError{code: string(contracts.EndCodeHarnessInvalid),
				text: fmt.Sprintf(textLockBroken, before.PushedBy, before.Artifact, v.Number, before.Artifact, what, name)}
		}
		at := slices.IndexFunc(v.Files, func(f runapi.File) bool { return f.Filename == file })
		switch {
		case at < 0 || len(v.Files) != 1:
			return stepSource{}, nil, broken(fmt.Sprintf("has %d files, and qory reads only the file %s", len(v.Files), file))
		case v.Files[at].Size > maxLockFileBytes:
			return stepSource{}, nil, broken(fmt.Sprintf("has %d bytes in %s, more than qory reads", v.Files[at].Size, file))
		}
		var buf bytes.Buffer
		if err := client.Download(ctx, v.ID, v.Files[at], &buf); err != nil {
			return stepSource{}, nil, lockReadFailed(before, name, err)
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(buf.Bytes(), &doc); err != nil || doc == nil {
			return stepSource{}, nil, broken("is not one JSON object in " + file)
		}
		if !pinnedTo(doc, before.PinnedBy.Member, criteria) {
			continue
		}
		raw, ok := doc[before.Member]
		if !ok {
			return stepSource{}, nil, broken("has no member " + before.Member)
		}
		return stepSource{Artifact: before.Artifact, Version: v.Number, File: file, Data: buf.Bytes()}, raw, nil
	}
	return stepSource{}, nil, none
}

// pinnedTo reports whether the member at member, names joined by dots, of doc, a JSON
// object, is the whole number want, written in JSON as its digits with no sign, fraction
// or exponent. A member that is missing, or a name on the way that is no object, is not.
func pinnedTo(doc map[string]json.RawMessage, member string, want int) bool {
	names := strings.Split(member, ".")
	for _, name := range names[:len(names)-1] {
		raw, ok := doc[name]
		if !ok {
			return false
		}
		doc = nil
		if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
			return false
		}
	}
	raw, ok := doc[names[len(names)-1]]
	return ok && string(bytes.TrimSpace(raw)) == strconv.Itoa(want)
}
