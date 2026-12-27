package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/stack"
)

// The review after Verify is a review join in a run at write-no-push, see [joinsAsReview]:
// a session after the Verify session, at access read, that starts Verify's reviewers. It
// gets what a review join has: a read-only copy of the commit, the diff from the base of
// the change to that commit, and a new reports folder, which are in qory.review_session.
// The Verify session pushed nothing, so the commit is the one that the checkout's HEAD is
// at, and the join has no suite and no build report. In their place it reads the newest
// verification of the stage, qory.review_session.verification, and the results of the
// steps before the session, qory.step_results.

// textNoReviewBase is line 1 of the stop of a review after Verify with no base for its diff.
const textNoReviewBase = "The run has no base commit for the diff, so the review did not start"

// planVerifyReview makes the plan of the review join after Verify and its folders, and
// returns the first error. It stops as [planReviewJoin] does for a run that cannot join a
// review session and for a run that works in a copy, and also for a run that reads no
// findings and one whose steps before the session left no results: the round of the
// review and its verdict rest on both. With s.unlocked the run has no steps, and the
// verdict rests on the round alone. The base of the diff is the base that Qory Apiary
// stores for the target, else the base of the pull-request version that the stage's input
// has, see [pushedBaseOf]: the checkout's start is the commit itself, and a run never
// takes it as the base. For a change request with no acceptance criteria,
// s.unlocked.none, a person's commits are part of the change, and the base of a run's
// version can leave them out: the run's branch base takes the place of that version's, and
// a run with none stops. [reviewJoinPlan.fetchBase] then replaces a stored base with the
// newer of it and the run's branch base, the merge base of the commit and the run's target
// version. Every error is a [reviewStop].
func planVerifyReview(ctx context.Context, s reviewJoinSetup) (*reviewJoinPlan, error) {
	if _, err := readOnlyJoin(*s.spec, s.root, s.workflow, s.runtime); err != nil {
		return nil, err
	}
	rt, _ := render.Lookup(s.runtime)
	_, ok := render.ReviewGuard(rt)
	if !ok {
		return nil, noReviewGuard(s.runtime)
	}
	if s.copied {
		return nil, reviewStop("The run works in a copy of the checkout, so the review did not start", "The review reads the commit from the checkout's git folder")
	}
	if s.unlocked == nil && (s.steps == nil || s.stepResults == "") {
		return nil, errors.New(textReviewNoSteps)
	}
	p := &reviewJoinPlan{
		home: s.home, artifacts: filepath.Join(checkout.QoryDir(s.root), artifactsDir), res: s.res,
		workflow: s.workflow, verify: true, unlocked: s.unlocked,
		stepResults: s.stepResults, stepIDs: firstPassSteps(s.steps), steps: s.steps, notMet: s.notMet,
		types: s.types, target: s.target, protected: protectedFolders(s.descriptor),
	}
	var err error
	if p.commit, _, p.source, err = reviewTarget(s.branch, s.cwd); err != nil {
		return nil, err
	}
	if p.listed, err = listedReviews(s.branch, s.cwd); err != nil {
		return nil, err
	}
	p.cwd = s.cwd
	if p.client, err = reviewClient(s.run); err != nil {
		return nil, err
	}
	stage, err := readStage(ctx, p.client, "the review did not start")
	if err != nil {
		return nil, err
	}
	p.stage, p.round, p.outputs = stage.id, stage.round, stage.outputs
	if err := p.readLedger(ctx, s, s.run.System()); err != nil {
		return nil, err
	}
	if p.findings == nil {
		return nil, reviewStop("The run reads no findings of the work item, so the review did not start", "The review after Verify posts its round to the findings of the work item")
	}
	if !p.fromLedger {
		person := s.fromChangeRequest && s.unlocked != nil && s.unlocked.none
		switch {
		case person && s.branch.Base == nil:
			return nil, reviewStop(textNoReviewBase, "Qory Apiary stores no base for the target, and the run found none for the change request's branch")
		case person:
			p.base = s.branch.Base.Commit
		default:
			if p.base, err = pushedBaseOf(ctx, p.client, s.snapshot, s.types, s.target, reviewedPlace(s.branch), s.targetVersion, p.commit); err != nil {
				return nil, err
			}
		}
		p.pushedBase = true
	}
	if err := p.folders(s, true); err != nil {
		return nil, err
	}
	if err := p.planFurtherCopies(filepath.Dir(s.in), s.number); err != nil {
		p.remove()
		return nil, err
	}
	return p, nil
}

// continuedReview is what the review that the run from the run code r starts at reads, see
// [startsAtReview]: the level of the run that ended in it, and steps, the workflow whose
// before_session has the steps of the review after Verify, whose level is the run's. The
// results of its steps were on the machine of the run that ended, so they run again.
//
// The review is one after Verify when the stage has a verification, or when its outputs
// have the type. steps is then the workflow that wrote the newest verification. With none
// stored, it is the first workflow of stage, the workflows of the run's stage, that has
// before_session, and the round raises the finding that Verify stored no verification. Any
// other review reads a pushed commit and no steps, at the documents' level. ok is false for
// a review after Verify with no such workflow, and for another review in a run that is not
// at write: it then starts as in a read run, and qory sends no verdict. The error is that of
// the launch snapshot, which reads the same index next.
func continuedReview(ctx context.Context, run openedRun, r *codeRun, workflows map[string]stack.Workflow, stage []string) (level, steps string, ok bool, err error) {
	var v *runapi.Version
	if hasRunAPI(run) && r.snapshot != nil && r.snapshot.Stage.ID != nil {
		client, err := reviewClient(run)
		if err != nil {
			return "", "", false, err
		}
		index, err := client.Artifacts(ctx)
		if err != nil && !featureOff(err) {
			return "", "", false, startArtifactsFailed(err)
		}
		if err == nil {
			v = newestOfType(index, verificationType, "", *r.snapshot.Stage.ID)
		}
	}
	switch {
	case v != nil && v.Writer.Workflow != nil:
		steps = *v.Writer.Workflow
	case v == nil && slices.Contains(r.writtenTypes(), verificationType):
		if i := slices.IndexFunc(stage, func(name string) bool { return workflows[name].BeforeSession != nil }); i >= 0 {
			steps = stage[i]
		}
	case v == nil:
		return r.access, "", r.access == stack.AccessWrite, nil
	}
	if workflows[steps].BeforeSession == nil {
		return "", "", false, nil
	}
	return stack.LowerAccess(r.access, (&stack.Stack{Workflows: workflows}).AccessOf(steps)), steps, true, nil
}

// markedMember is the member of t whose x-qory-fill mark is mark, "" for none.
func markedMember(t exports.ProcessType, mark string) string {
	names := []string{}
	for name, m := range t.Marks {
		if m == mark {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

// commitOfReference is the commit that raw, a member of a version's file, references in
// the collection and on the system of target: a primitive reference whose path is the
// commit's full id in lower case. ok is false for any other member.
func commitOfReference(raw json.RawMessage, target contracts.Target) (commit string, ok bool) {
	var ref struct {
		Collection string `json:"collection,case:strict"`
		Address    *struct {
			System string `json:"system,case:strict"`
			Path   string `json:"path,case:strict"`
		} `json:"address,case:strict"`
	}
	if json.Unmarshal(raw, &ref) != nil || ref.Address == nil || target.Address == nil ||
		ref.Collection != target.Collection || ref.Address.System != target.Address.System || !lowerCommitID(ref.Address.Path) {
		return "", false
	}
	return ref.Address.Path, true
}

// pushedBaseOf is the base commit that the version of an input of the stage records for
// head, the commit that the review reads. It reads the inputs of snapshot, the work item
// as the run read it at its start. An input counts when its version is in the index, is
// neither cancelled nor withdrawn, was written by a run, and has one JSON file whose
// members marked pushed-head and pushed-base reference a commit of target's repository,
// with head as the head. The members are found by the marks of the type in types, not by
// their names. The base of the counted versions is the result. Zero such versions, or
// two with other bases, are an error: the base then is not known. The versions of the
// stage are never read, since the run reads them before its session writes any. The error
// is a [reviewStop].
//
// A session of an earlier run may set a member that qory fills in a direct push, so the
// base counts only when it is a start that the run which wrote the version had, see
// [startsOfRun]; any other base is an error. The check reads the snapshot, the index and
// the files that [startsOfRun] reads, targetVersion is the target version of the run's
// documents, and place the collection and branch of the working folder: a commit counts as
// a start only when it was pushed there.
//
// The push check of a session's POST of /artifacts stops a session from setting a member
// that qory fills, see [pushcheck.FilledMember], so a run's version has the base that qory
// filled.
func pushedBaseOf(ctx context.Context, client *runapi.Client, snapshot *runapi.Snapshot, types []exports.ProcessType, target *contracts.Target, place contracts.WritePlace, targetVersion, head string) (string, error) {
	none := func(why string) error {
		return reviewStop(textNoReviewBase,
			"Qory Apiary stores no base for the target, and "+why)
	}
	if snapshot == nil || target == nil || target.Address == nil {
		return "", none("the run has no target or no work item to read an input from")
	}
	index, err := client.Artifacts(ctx)
	if err != nil {
		return "", withCause(reviewStop("Reading the artifacts of the work item failed, so the review did not start", shownError(err)), err)
	}
	var bases []string
	for _, in := range snapshot.Inputs {
		t := typeOf(types, in.Type)
		headName, baseName := markedMember(t, fillHead), markedMember(t, fillBase)
		if in.Version == nil || headName == "" || baseName == "" {
			continue
		}
		var version *runapi.Version
		for _, a := range index.Artifacts {
			for i := range a.Versions {
				if a.Type == in.Type && a.Versions[i].ID == in.Version.ID {
					version = &a.Versions[i]
				}
			}
		}
		if version == nil || version.Cancelled || version.Withdrawn || len(version.Files) != 1 || version.Files[0].Size > maxStartFile {
			continue
		}
		// A person writes any member by hand, and qory fills them only at the push of a run.
		if version.Writer.Kind != "run" || version.Writer.RunID == "" {
			continue
		}
		var content bytes.Buffer
		if err := client.Download(ctx, version.ID, version.Files[0], &content); err != nil {
			return "", withCause(reviewStop("Fetching the change request version failed, so the review did not start", shownError(err)), err)
		}
		var members map[string]json.RawMessage
		if json.Unmarshal(content.Bytes(), &members) != nil {
			continue
		}
		if h, ok := commitOfReference(members[headName], *target); !ok || h != head {
			continue
		}
		base, ok := commitOfReference(members[baseName], *target)
		if !ok {
			continue
		}
		fromTarget, earlier, err := startsOfRun(ctx, client, snapshot, index, target, types, place, targetVersion, version)
		if err != nil {
			return "", withCause(reviewStop("Reading a version of an earlier run failed, so the review did not start", shownError(err)), err)
		}
		if base != fromTarget && base != earlier {
			return "", reviewStop("The base of the change request is not the start of its run, so the review did not start",
				fmt.Sprintf("Version %d of %s, written by run %s, has the base %s, and the run started at %s",
					version.Number, shownText(in.Type), shownText(version.Writer.RunID), base, startsText(fromTarget, earlier)))
		}
		if !slices.Contains(bases, base) {
			bases = append(bases, base)
		}
	}
	switch len(bases) {
	case 1:
		return bases[0], nil
	case 0:
		return "", none("no input of the stage has a version with a base and the head " + head)
	}
	return "", none("the inputs of the stage have " + strconv.Itoa(len(bases)) + " versions with the head " + head + " and different bases")
}

// startsOfRun are the two commits of target's repository at which the run that wrote
// written may have started: fromTarget, the target version in lower case, and earlier, the
// start that a write run would have taken from the versions before written, "" for none.
// earlier is worked out as a write run works out its start, with [startVersion] and
// [startCommit], on the versions that a run before the writer wrote and a person did not
// cancel: the commit that one of those versions confirms. A pushed commit that no such
// version confirms is no start. The snapshot's pushed commits are ordered by run number
// and then by push order, so the runs before the writer are those with an entry before the
// first entry of the writer; a cancelled entry does not count. With no entry of the writer
// its place in the order is unknown, and earlier is "". The stage that startVersion reads
// is the stage of written. index is the work item's artifacts, as the run read them, and
// types the artifact types of the run's process: only a version of a type that has a
// delivery and a required member that qory fills with the pushed commits, see
// [exports.ProcessType] and [requiresCommits], confirms an earlier start. Only an entry of
// place, the collection and branch the run works on, is a start: a run's push to another
// branch of the same repository, such as a person's, is none. An error is that of a read,
// and ends with [codeUsed].
//
// fromTarget is the target version that the writer run had, written.Writer.TargetVersion,
// when the run API serves it. A server that does not serve it yet leaves the target
// version of this run's documents, targetVersion.
//
// shortcut: with no writer.target_version, a target version that moves between Build and
// Verify stops Verify; the fallback goes once Qory Apiary serves the member.
// cancelled is read when the work item is read, not when the writer started, so a cancel
// after the start moves earlier to an older commit; replace it when the run API lists
// each run's start.
func startsOfRun(ctx context.Context, client *runapi.Client, snapshot *runapi.Snapshot, index *runapi.Index, target *contracts.Target, types []exports.ProcessType, place contracts.WritePlace, targetVersion string, written *runapi.Version) (fromTarget, earlier string, err error) {
	fromTarget = strings.ToLower(targetVersion)
	if v := written.Writer.TargetVersion; v != nil {
		fromTarget = strings.ToLower(*v)
	}
	writer := written.Writer.RunID
	first := slices.IndexFunc(snapshot.PushedCommits, func(e runapi.PushedEntry) bool { return e.RunID == writer })
	if first < 0 {
		return fromTarget, "", nil
	}
	pushed := slices.DeleteFunc(slices.Clone(snapshot.PushedCommits[:first]), func(e runapi.PushedEntry) bool { return e.Cancelled })
	before := map[string]bool{}
	for _, e := range pushed {
		before[e.RunID] = true
	}
	// The versions that existed before the writer started: those of the runs before it, of a
	// type that the process delivers and that has a required member that qory fills with the
	// pushed commits. A session may store a version of any other type under the name of the
	// delivered artifact with --name, or one that has no such member, and it can leave out a
	// member that is optional: such a version confirms no start.
	earlierIndex := &runapi.Index{}
	for _, a := range index.Artifacts {
		if t := typeOf(types, a.Type); t.Send == "" || !requiresCommits(t) {
			continue
		}
		a.Versions = slices.DeleteFunc(slices.Clone(a.Versions), func(v runapi.Version) bool {
			return v.Writer.Kind != "run" || !before[v.Writer.RunID]
		})
		earlierIndex.Artifacts = append(earlierIndex.Artifacts, a)
	}
	atStart := *snapshot
	atStart.Stage.ID = written.StageID
	version, artifact, _ := startVersion(&atStart, earlierIndex, target)
	if version == nil {
		return fromTarget, "", nil
	}
	placed, _ := onPlace(pushed, place)
	earlier, _, err = startCommit(ctx, client, version, artifact, sameRunVersions(earlierIndex, target, version), placed, target)
	// A version that confirms no commit means the run has no start before the writer; any
	// other error is a failed read.
	if errors.As(err, new(noStart)) {
		return fromTarget, "", nil
	}
	return fromTarget, earlier, err
}

// reviewedPlace is the place of the working folder of branch, under which its pushes are
// reported, see [preparation.WorkBranch.PlaceOf]: the change request's collection and branch
// when the working folder is one, else the write place. A branch with no working folder has
// no place.
func reviewedPlace(branch *preparation.WorkBranch) contracts.WritePlace {
	for _, r := range branch.Repositories {
		if r.Dir == "." {
			collection, ref := branch.PlaceOf(r)
			return contracts.WritePlace{Collection: collection, Ref: ref}
		}
	}
	return contracts.WritePlace{}
}

// startsText is the starts of [startsOfRun] as a phrase of a stop.
func startsText(fromTarget, earlier string) string {
	text := "no commit"
	if fromTarget != "" {
		text = "the target version " + shownText(fromTarget)
	}
	if earlier == "" {
		return text
	}
	if fromTarget == "" {
		return "the commit " + shownText(earlier) + " of an earlier run"
	}
	return text + " or the commit " + shownText(earlier) + " of an earlier run"
}
