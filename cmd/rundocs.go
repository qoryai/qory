package cmd

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/qoryai/forager/accesskey"
	"github.com/qoryai/forager/mask"
	"github.com/qoryai/forager/policy"
	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/wall"
	"github.com/qoryai/integrations/contracts"
	"github.com/spf13/cobra"

	"github.com/qoryai/qory/internal/compose"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/forge"
	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/pool/prebuild"
	devimage "github.com/qoryai/qory/internal/prebuild"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/provisioner"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/report"
	"github.com/qoryai/qory/internal/runapi"
	"github.com/qoryai/qory/internal/runtemp"
	"github.com/qoryai/qory/internal/runtimeinstall"
	"github.com/qoryai/qory/internal/source"
	"github.com/qoryai/qory/internal/sourcetext"
	"github.com/qoryai/qory/internal/stack"
)

// A run from a run code takes everything but the run key from the documents of Qory
// Apiary's signed answer to the code: the harness it composes, the workflow it starts,
// the runtime and the compose flags, the inputs and the time limit. The harness is the
// workspace's harness document when the documents contain one, and otherwise the
// checkout's qory.yaml or harness.yaml. The documents are run/v1 documents.schema.json,
// checked as [provisioner.ReadDocuments] describes. So the person who starts the run
// gives none of them.

// codeUsed ends each line of a run from a run code that stops after the redemption: the
// one-use code cannot be redeemed again.
const codeUsed = "; the code is used"

// codeUsedStartStage is [codeUsed] for a line of a run from a run code whose fix is
// Forager's detail at the start of the line: the one-use code cannot be redeemed again,
// so the stage starts again only from the work item in Qory Apiary.
const codeUsedStartStage = codeUsed + ", so start the stage again from the work item in Qory Apiary"

// inputsFile is the file of a run code's inputs, in the run's inputs folder.
const inputsFile = "inputs.json"

// keyShapesFile is the file of the key shapes that forager.yaml adds, mask.shapes, which
// qory writes beside the copy of inputs.json in the home and names in qory.key_shapes, see
// [writeKeyShapes].
const keyShapesFile = "key-shapes.json"

// outputsFile is the file of the outputs of the run's stage, beside each [inputsFile]
// that qory writes, see [codeRun.writeInputs] and [copyInputs].
const outputsFile = "outputs.json"

// The lines of [checkInputs]: inputs that have the member [inputsMember], which qory
// adds, and inputs that are not a JSON object, which qory cannot add it to.
const (
	textInputsHaveQory    = "remove the input " + inputsMember + ": qory adds that member to inputs.json"
	textInputsNotAnObject = "ask Qory Apiary's instance admin: the run code's inputs are not a JSON object"
)

// runAnswerDocuments is the documents of the verified run answer ans, the bytes as the
// server signed them.
func runAnswerDocuments(ans *accesskey.RunAnswer) json.RawMessage {
	return ans.Documents
}

// fromAnswerOnly refuses, as input, what a run from a run code takes from the answer to
// the code: -f, a runtime, the compose flags, arguments after -- and --timeout. It is
// checked before the redemption, so a run it stops leaves the code unused.
func fromAnswerOnly(cmd *cobra.Command, runtime string, extra []string) error {
	changed := func(names ...string) bool {
		for _, n := range names {
			if cmd.Flags().Changed(n) {
				return true
			}
		}
		return false
	}
	switch {
	case changed("file"):
		return input(errors.New("leave out -f: a run from a run code composes the harness in Qory Apiary's response to the code, or the checkout's qory.yaml or harness.yaml"))
	case runtime != "":
		return input(fmt.Errorf("leave out the runtime %s: a run from a run code takes its runtime from Qory Apiary's response to the code", accesskey.ShownName(runtime, false)))
	case changed("model", "effort", "tier", "tier-effort"):
		return input(errors.New("leave out --model, --effort, --tier and --tier-effort: a run from a run code takes them from Qory Apiary's response to the code"))
	case len(extra) > 0:
		return input(errors.New("leave out the arguments after --: a run from a run code starts its workflow with the arguments qory sets"))
	case changed("timeout"):
		return input(errors.New("leave out --timeout: a run from a run code takes its time limit from Qory Apiary"))
	}
	return nil
}

// codeRun is what a run from a run code takes from the documents of the answer to the
// code, checked: the runtime and the compose flags its run settings map to, the
// harness document, the workflow, the inputs as the documents have them, the
// documents' time_limit_minutes, the limit of session 1, 0 for none, and
// harness_hidden. named is set when harness_hidden is true: no text of the run shows
// the address of a harness source.
// target is the address of the documents' target and target_version, which the fetch
// uses for the target's repository, and empty for a target with no address, with the
// address of each read target that has one, see [preparation.Target.Reads]. workItem is
// the id of the documents' subject when the subject is a work item, and "" for a subject
// of another kind or none; subjectKind is the subject's kind.
type codeRun struct {
	// byMember is a run on a member's computer, set for the reads of [codeRun.folderExtensions].
	byMember    bool
	subjectKind string
	runtime     string
	settings    []provisioner.Setting
	// harness is the documents' harness document as JSON, which qory composes in place of
	// the checkout's file; nil when the documents contain none, and the run composes the
	// checkout's qory.yaml or harness.yaml.
	harness  []byte
	named    *source.Named
	workflow string
	inputs   []byte
	// fullSuite is full_suite of the documents' type_settings, see [fullSuiteIn]: whether
	// session 1 runs the full suite, and for a later session, full_suite of the
	// type_settings of its next-session answer.
	fullSuite bool
	// harnessDoc is the documents' harness document, which [codeRun.next] writes again
	// for the runtime of a later session; nil for none.
	harnessDoc *contracts.HarnessDocument
	// runSettings is the documents' run_settings, whose runtime a later session runs on
	// when its model choice has no runtime.
	runSettings *contracts.RunSettings
	// shared is the documents' shared_run: qory sends the next-session request after each
	// session and runs the session that the answer sets.
	shared bool
	// baseHeld is the documents' base_held: qory makes no merge of the base before session 1.
	baseHeld bool
	// unfinishedHeld is the documents' unfinished_held: qory pushes no unfinished work, see
	// [sessionPush.unfinishedHeld].
	unfinishedHeld bool
	// modelCredential is the model key the session joins with, the
	// model_provider_credential_name of a later session's next-session answer; "" for the
	// run's default model provider credential, as session 1 has.
	modelCredential string
	minutes         int
	hidden          bool
	target          preparation.Target
	// access is what the run may do on its target, from the documents' access: read,
	// write, or write-no-push (a writable checkout with no push step). It is empty when
	// the documents have no target.
	access string
	// sessionAccess is the most that the session may do on the target, the session_access of
	// the documents for session 1 and of the next-session answer for a later one: read or
	// write-no-push, "" for no such limit. It only lowers the session, see [accessOf].
	sessionAccess string
	workItem      string
	// deliver is the documents' deliver, the type and the send of each artifact the run
	// delivers: the one place qory takes them from, never the composed harness's
	// process.yaml, see [codeRun.deliveredTypes] and [codeRun.deliverLines]. nil when the
	// documents have none.
	deliver []contracts.Deliver
	// changeRequests is the entry of each change request of the documents, which the run
	// writes to, as the agents read it, see [changeRequestFolders]; nil for none. The fetch
	// takes their folders from target.Listed.
	changeRequests []changeRequestEntry
	// refused is the refusal of documents that the run opens for and then closes failed with
	// run_documents_invalid before its first session, so Qory Apiary shows why: a change
	// request or a write place that the run cannot write to. nil for none.
	refused error
	// writePlace is the documents' write_place, nil for none: its ref is the branch of the
	// run's work item, see [codeRun.readBranch].
	writePlace *contracts.WritePlace
	// process, trigger and startedBy are the documents' process, trigger and started_by, which
	// the run's start line and the line of each later session show, see [codeRun.processText].
	process   *contracts.RunProcess
	trigger   string
	startedBy *contracts.StartedBy

	// runNumber is the run's number on the server, and snapshot the work item snapshot
	// that the run read at its start, nil for none: [codeRun.readWorkItem] sets both.
	runNumber int
	snapshot  *runapi.Snapshot
	// targetRef is the documents' target, nil for none: the target of a delivered output.
	targetRef *contracts.Target
	// build is the documents' build, nil for none: the run builds the environment image of
	// its target, see [codeRun.buildOn].
	build *contracts.Build
}

// The harness of a run from a run code as a text shows it: the documents' harness
// document, from the workspace's settings in Qory Apiary, or the checkout's qory.yaml or
// harness.yaml.
const (
	workspaceHarness = "the workspace's harness"
	checkoutHarness  = "the checkout's harness"
)

// inSettings is where the harness document of the documents is set.
const inSettings = "of the harness in the workspace's settings in Qory Apiary"

// harnessFile is the file in the run directory that qory writes the documents' harness
// document to, mode 0600, and composes as -f does.
const harnessFile = "harness.yaml"

// textDocumentsBroken is the line of documents that do not pass qory's checks: the fix on
// line 1, then the cause and [codeUsed] on line 2; a [*provisioner.BrokenRule] adds its
// detail on line 3.
const textDocumentsBroken = "update qory, or ask an instance admin of Qory Apiary:\n  the response to the run code does not pass qory's checks: %v%s"

// codeDocumentsOf reads documents, the documents of the answer to a run code, for the
// step qory runs, workflow, which [codeRunOf] reads further. The schema allows this step
// alone, so the check of the step is a guard. Each error is exit 1. Each ends with [codeUsed], except
// [textNoRuntime] and the error of another step, whose first lines end with it. Workflow
// documents start an agent session, so they require run settings with a runtime.
// Documents with no run settings, or with run settings whose runtime is missing, empty or
// null, get that refusal before the schema check, see [lacksRuntime].
func codeDocumentsOf(documents json.RawMessage) (contracts.Documents, error) {
	if lacksRuntime(documents) {
		return contracts.Documents{}, noRuntime()
	}
	var refused error
	if ref, ok := lacksWritePath(documents); ok {
		refused = &refusedDocuments{fmt.Sprintf(textChangeRequestOutside, ref)}
		documents = withWritePaths(documents)
	}
	doc, err := provisioner.ReadDocuments(documents)
	if err == nil && refused != nil && doc.Step == provisioner.StepWorkflow {
		return doc, refused
	}
	var broken *provisioner.BrokenRule
	switch {
	case errors.As(err, &broken):
		return doc, fmt.Errorf(textDocumentsBroken+"\n  %s", err, codeUsed, broken.Detail)
	case err != nil:
		return doc, fmt.Errorf(textDocumentsBroken, err, codeUsed)
	case doc.Step != provisioner.StepWorkflow:
		return doc, fmt.Errorf("update qory: the run code's response has a step qory does not run%s.\n  qory runs a run code's run for the step workflow only, and the step is %s.", codeUsed, integration.Printable(exports.Value(doc.Step, false)))
	}
	return doc, nil
}

// codeRunOf reads doc, the documents of the answer to a run code for the step workflow.
// Each error ends with [codeUsed], [textNoRuntime] on its first line: a source of the
// harness document that qory does not fetch is an input error, see [harnessChecked], and
// every other error is exit 1.
func codeRunOf(doc contracts.Documents) (*codeRun, error) {
	if doc.Workflow == "" {
		return nil, errors.New("The response to the run code has no workflow" + codeUsed)
	}
	if err := checkInputs(doc.Inputs); err != nil {
		return nil, err
	}
	forges := forgesOf(doc.RunSettings)
	for _, host := range slices.Sorted(maps.Keys(forges)) {
		if kind := forges[host].Kind; !forge.Handles(kind) {
			return nil, fmt.Errorf(textForgeKind, integration.Printable(exports.Value(host, false)), integration.Printable(exports.Value(kind, false)))
		}
	}
	// The run's forges apply to every session of the run, and the process runs one run,
	// so nothing restores the forges before them.
	forge.Use(forges)
	hidden := doc.HarnessHidden != nil && *doc.HarnessHidden
	runtime, settings := provisioner.Settings(doc.RunSettings)
	// A workflow runs on the runtime of the workspace or of its workflow settings, which
	// Qory Apiary sends in run_settings, required in workflow documents; qory sets no
	// default runtime. codeDocumentsOf refuses such documents first; this check covers
	// documents that reach codeRunOf another way.
	if runtime == "" {
		return nil, noRuntime()
	}
	if !slices.Contains(runRuntimes(), runtime) {
		return nil, notRunRuntime(runtime)
	}
	if doc.Harness != nil {
		if err := harnessChecked(doc.Harness, hidden); err != nil {
			return nil, err
		}
	}
	harness, err := harnessFor(doc.Harness, runtime)
	if err != nil {
		return nil, err
	}
	// The fetch reads the addresses alone: a target with no address, such as a place that
	// is not on a host, is not fetched, and its target_version is not used; a read target
	// with no address is not fetched, and the run goes on.
	target := preparation.Target{FromCode: true}
	if doc.Target != nil && doc.Target.Address != nil {
		target.System, target.Path, target.Version = doc.Target.Address.System, doc.Target.Address.Path, doc.TargetVersion
	}
	listed, entries, reads, refused := changeRequestFolders(doc)
	target.Reads, target.Listed = reads, listed
	r := &codeRun{refused: refused, targetRef: doc.Target, runtime: runtime, settings: settings, harness: harness, harnessDoc: doc.Harness, runSettings: doc.RunSettings, shared: doc.SharedRun, baseHeld: doc.BaseHeld, unfinishedHeld: doc.UnfinishedHeld, workflow: doc.Workflow, inputs: doc.Inputs, minutes: doc.TimeLimitMinutes, fullSuite: fullSuiteIn(doc.TypeSettings), hidden: hidden, target: target, access: doc.Access, sessionAccess: doc.SessionAccess}
	if doc.Subject != nil {
		r.subjectKind = doc.Subject.Kind
	}
	if doc.Subject != nil && doc.Subject.Kind == provisioner.SubjectWorkItem {
		r.workItem = doc.Subject.ID
	}
	if hidden {
		r.named = source.NewNamed(r.phrase())
	}
	r.deliver = doc.Deliver
	r.writePlace, r.process, r.trigger, r.startedBy = doc.WritePlace, doc.Process, doc.Trigger, doc.StartedBy
	r.changeRequests = entries
	if doc.Build != nil {
		if err := buildChecked(doc.Build); err != nil {
			return nil, err
		}
		r.build = doc.Build
	}
	return r, nil
}

// buildChecked checks b, the documents' build, before anything is fetched: its places, as
// [prebuild.CheckPlaces] checks them, and its environment_ref, as
// [prebuild.CheckEnvironmentRef] checks it. Each error is exit 1 and ends with [codeUsed].
func buildChecked(b *contracts.Build) error {
	if err := prebuild.CheckPlaces(buildPlaces(b)); err != nil {
		return errors.New(err.Error() + codeUsed)
	}
	if err := prebuild.CheckEnvironmentRef(b.EnvironmentRef); err != nil {
		return fmt.Errorf(textDocumentsBroken, err, codeUsed)
	}
	return nil
}

// buildPlaces are the places of b, the documents' build.
func buildPlaces(b *contracts.Build) prebuild.Places {
	return prebuild.Places{ImageDestination: b.ImageDestination, EnvironmentDestination: b.EnvironmentDestination, EnvironmentImage: b.EnvironmentImage}
}

// textBuildWall is the line of a run whose documents have a build, on a machine whose
// forager.yaml does not set the wall settings the build takes, and textBuildNoWall the
// line of one whose run has no wall.
const (
	textBuildWall   = "set wall.image, wall.user and wall.prebuild_image in forager.yaml: qory needs them to build the target's image" + codeUsed
	textBuildNoWall = "set wall.adapter to docker in forager.yaml, with no --wall none: a run that builds its target's image runs behind a wall" + codeUsed
)

// sampleDigest stands in for the digest of a built image, for the check of
// wall.images_allow before the build.
const sampleDigest = "@sha256:0000000000000000000000000000000000000000000000000000000000000000"

// buildOn stops a run whose documents have a build that the machine of f cannot run, nil
// for a run with no build: the run has no wall, walled is false, [textBuildNoWall]; f sets
// no wall.image, no wall.user or no wall.prebuild_image, [textBuildWall]; the build's
// image_destination or environment_destination is not under pool.registry, as
// [prebuild.CheckRegistry] checks it; or wall.images_allow does not cover
// image_destination, [textBuildAllow], so the run could not switch to the built image.
// The run opens in wall.prebuild_image's image, and wall.image is its default: the
// image it switches to takes the runtime and Docker of its entry of wall.images_allow
// when the entry gives a runtime, or else the default's runtime, and wall.images_allow
// needs a default, which need not be pinned by its digest. It is checked before the open, which
// then starts no container, and the error closes the run machine_setup_invalid.
func (r *codeRun) buildOn(f *config.Forager, walled bool) error {
	if r == nil || r.build == nil {
		return nil
	}
	stop := func(text string) error {
		return &runLineError{&reasonError{code: string(contracts.EndCodeMachineSetupInvalid), text: text}}
	}
	var w *config.ForagerWall
	if f != nil {
		w = f.Wall
	}
	switch {
	case !walled:
		return stop(textBuildNoWall)
	case w == nil || w.Image == "" || w.User == "" || w.PrebuildImage == "":
		return stop(textBuildWall)
	}
	if f.Pool != nil {
		if err := prebuild.CheckRegistry(buildPlaces(r.build), f.Pool.Registry); err != nil {
			return stop(err.Error() + codeUsed)
		}
	}
	if _, ok := policy.ImageAllowed(w.AllowedPrefixes(), r.build.ImageDestination+sampleDigest); !ok {
		return stop(fmt.Sprintf(textBuildAllow, integration.Printable(exports.Value(r.build.ImageDestination, false))))
	}
	return nil
}

// fullSuiteIn is full_suite of settings, the type_settings of the documents or of a
// next-session answer: false when settings is empty, has no full_suite, or has one that
// is not a boolean. qory checks type_settings against no schema: Qory Apiary checks it
// against the schema of the workspace type's process when it writes it, and qory checks
// that the schema compiles when a command reads the configuration.
func fullSuiteIn(settings json.RawMessage) bool {
	var members map[string]any
	if json.Unmarshal(settings, &members) != nil {
		return false
	}
	full, _ := members["full_suite"].(bool)
	return full
}

// harnessFor is h, the documents' harness document, as qory writes it for a session of
// runtime, nil for no document: each workflow as the documents have it, and, for a
// section that defines a stack, target.runtime set to runtime.
func harnessFor(h *contracts.HarnessDocument, runtime string) ([]byte, error) {
	if h == nil {
		return nil, nil
	}
	var written any = h
	if h.Harness.Extends == nil {
		written = definedHarness{Harness: definedSection{HarnessSection: h.Harness, Target: definedTarget{Runtime: runtime}}}
	}
	harness, err := json.MarshalIndent(written, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("update qory: qory could not write the harness of the response to the run code: %v%s", err, codeUsed)
	}
	return append(harness, '\n'), nil
}

// next makes r the run of the session that a, a next-session answer of Qory Apiary's,
// starts: its runtime and compose flags, from a's model choice, else the runtime of the
// documents' run settings, see [provisioner.SettingsOf]; its model key, workflow,
// inputs, time limit, session_access, "" when a has none, and the full_suite of its
// type_settings; its process, trigger and
// started_by, when a has them, else those of the session before; and the harness document
// written for its runtime. A runtime that a run code does not run on, inputs that
// [checkInputs] stops, and inputs for another work item, see [codeRun.sameWorkItem], stop
// the session before anything of it starts.
func (r *codeRun) next(a contracts.NextSessionAnswer) error {
	runtime, settings := provisioner.SettingsOf(a.ModelChoice, r.runSettings)
	if !slices.Contains(runRuntimes(), runtime) {
		return notRunRuntime(runtime)
	}
	if err := checkInputs(a.Inputs); err != nil {
		return err
	}
	if err := r.sameWorkItem(a.Inputs); err != nil {
		return err
	}
	harness, err := harnessFor(r.harnessDoc, runtime)
	if err != nil {
		return err
	}
	r.runtime, r.settings, r.harness, r.modelCredential = runtime, settings, harness, a.ModelProviderCredentialName
	r.workflow, r.inputs, r.minutes, r.fullSuite = a.Workflow, a.Inputs, a.TimeLimitMinutes, fullSuiteIn(a.TypeSettings)
	r.sessionAccess = a.SessionAccess
	if a.Process != nil {
		r.process = a.Process
	}
	r.trigger = cmp.Or(a.Trigger, r.trigger)
	if a.StartedBy != nil {
		r.startedBy = a.StartedBy
	}
	return nil
}

// textNextWorkItem is the line of a next-session answer whose inputs are for another work
// item than the run's: the answer's work item, or [textNoWorkItem], the run's, and [codeUsed].
const (
	textNextWorkItem = "Report this run to your Qory Apiary admin: its next step belongs to a different work item.\n  The answer to the next-session request has %s in inputs.work_item.id, and the run is for the work item %s%s"
	textNoWorkItem   = "no work item"
)

// sameWorkItem stops a later session whose inputs, those of a next-session answer, are for
// another work item than r's run: inputs.work_item.id is not the id of the documents'
// subject, the rule that [provisioner.ReadDocuments] checks for session 1. Every session of
// a run works on the run's branch and stores to the run's work item, so inputs for another
// one would have the agent work on one item under the other's name. nil for a run whose
// subject is not a work item. The error has no end code, as for an answer that qory cannot
// read: Qory Apiary answered the request.
func (r *codeRun) sameWorkItem(inputs json.RawMessage) error {
	if r.workItem == "" {
		return nil
	}
	// case:strict: inputs may contain members beside these, so a decode that ignores letter
	// case would read a later WORK_ITEM in place of work_item.
	var in struct {
		WorkItem *struct {
			ID string `json:"id,case:strict"`
		} `json:"work_item,case:strict"`
	}
	got := textNoWorkItem
	if json.Unmarshal(inputs, &in) == nil && in.WorkItem != nil {
		if in.WorkItem.ID == r.workItem {
			return nil
		}
		got = "the work item " + shownText(in.WorkItem.ID)
	}
	return fmt.Errorf(textNextWorkItem, got, shownText(r.workItem), codeUsed)
}

// writes reports whether the documents of the run r give it the access to write and push
// to its target: its access is [stack.AccessWrite]. The workflow's access can lower it,
// see [accessOf]. A run not from a run code has no access, and neither does a run
// whose documents have no target.
func (r *codeRun) writes() bool {
	return r != nil && r.access == stack.AccessWrite
}

// textWritesOnWorkItem is the stop of a run at the level write whose subject is no work
// item, with the workflow and the subject's kind.
const textWritesOnWorkItem = "Start the workflow %s from a work item in Qory Apiary.\n  This run is for a %s, and the workflow writes only for a work item."

// writesOnWorkItem is nil unless the run r is at the level write, [accessOf] as level,
// with documents that give write access, and its subject is no work item. Only a work item
// has a branch and stored outputs, so such a run would push and store nothing of what its
// agent wrote. A run at read or write-no-push goes on for any subject, and so does a run
// with no target, whose documents have no access.
func (r *codeRun) writesOnWorkItem(level string) error {
	if !r.writes() || level != stack.AccessWrite || r.workItem != "" {
		return nil
	}
	return input(fmt.Errorf(textWritesOnWorkItem, r.workflow, r.subjectKind))
}

// definedHarness is a harness document whose section defines a stack, as qory writes it
// to [harnessFile]: the section with target.runtime set to the run's runtime. The
// documents' section has no target, and the compose of a stack that a section defines
// requires one; the run's runtime is the one the compose takes, as --runtime sets it.
type definedHarness struct {
	Harness definedSection `json:"harness"`
}

// definedSection is the section of a [definedHarness].
type definedSection struct {
	contracts.HarnessSection
	Target definedTarget `json:"target"`
}

// definedTarget is the target of a [definedSection].
type definedTarget struct {
	Runtime string `json:"runtime"`
}

// harnessChecked stops h, the documents' harness document, before anything is fetched,
// when a source of it is one that qory does not fetch: a folder, {path}; a URL with a
// scheme that has a user part, a user name or a password, or an @ between :// and the
// first / after it; one that url.Parse cannot read; one whose host has a character
// outside ASCII; one that is not https; and a path that is absolute, the repository's
// root, or leads out of the repository. A module with no source and an exclude, beside
// extends, is the form that excludes from a base module in a checkout's qory.yaml, and is
// stopped with an error that does not call it a folder. The schema of the documents
// allows no folder; this check does not depend on it. Each error is an input error and starts with the
// fix in the workspace's settings in Qory Apiary. No error shows a path. Only the error
// of a URL that is not https shows the URL, and only when the harness is not hidden:
// then an scp form such as git@host:path shows with its user.
func harnessChecked(h *contracts.HarnessDocument, hidden bool) error {
	if b := h.Harness.Extends; b != nil {
		if err := sourceChecked("extends", b.Git, b.Path, hidden); err != nil {
			return err
		}
	}
	for i, m := range h.Harness.Modules {
		what := fmt.Sprintf("modules[%d]", i)
		if m.Name != "" {
			what = "the module " + accesskey.ShownName(m.Name, false)
		}
		if h.Harness.Extends != nil && m.Source == (contracts.HarnessSource{}) && m.Exclude != nil {
			// The form of a checkout's qory.yaml that excludes from a module of the base;
			// a module of a harness document has a source.
			return input(fmt.Errorf("give %s %s an https source: a module of a harness document has a source, so the document cannot exclude entries from a module of the stack it extends%s", what, inSettings, codeUsed))
		}
		if err := sourceChecked(what, m.Source.Git, m.Source.Path, hidden); err != nil {
			return err
		}
	}
	return nil
}

// sourceChecked is [harnessChecked] for one source, what, such as extends or the module
// tools, whose git URL is git and whose path in its repository is folder.
func sourceChecked(what, git, folder string, hidden bool) error {
	what += " " + inSettings
	if git == "" {
		return input(fmt.Errorf("set %s to an https source: it is a folder, and a run from a run code reads no folder of this machine%s", what, codeUsed))
	}
	if strings.Contains(git, "://") {
		u, err := url.Parse(git)
		switch {
		case stack.AtBeforePath(git) || err == nil && u.User != nil:
			return input(fmt.Errorf("remove the user name and password from the URL of %s: the run's stack proxy sets the harness credentials of the run configuration, so a source's URL needs none%s", what, codeUsed))
		case err != nil:
			return input(fmt.Errorf("correct the URL of %s: qory could not read it as a URL%s", what, codeUsed))
		case stack.NonASCIIHost(git):
			return input(fmt.Errorf("write the host in the URL of %s in ASCII, with the xn-- form for an international name: the host has a character outside ASCII, which git may map to another, such as a fullwidth @ to @%s", what, codeUsed))
		}
	}
	if source.HTTPSFix(git, "") != "" {
		cause := "its URL is not an https URL with a host"
		if !hidden {
			cause = exports.URL(git) + " is not an https URL with a host"
		}
		return input(fmt.Errorf("set %s to an https source: %s, and qory fetches a harness only over https%s", what, cause, codeUsed))
	}
	if clean := filepath.Clean(folder); folder != "" && (filepath.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator))) {
		return input(fmt.Errorf("set the path of %s to a folder inside its repository: the path is absolute, the repository's root, or leads out of the repository%s", what, codeUsed))
	}
	return nil
}

// phrase is r's harness as a text shows it: [workspaceHarness] for a harness document,
// [checkoutHarness] for the checkout's file.
func (r *codeRun) phrase() string {
	if r.harness != nil {
		return workspaceHarness
	}
	return checkoutHarness
}

// writeHarness writes r's harness document to [harnessFile], mode 0600, in dir, the run
// directory, and returns the file's path.
func (r *codeRun) writeHarness(dir string) (string, error) {
	file := filepath.Join(dir, harnessFile)
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		_, err = f.Write(r.harness)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
	}
	if err != nil {
		return "", fmt.Errorf("qory run could not write the workspace's harness in the run's folder %s: %w%s", exports.Value(dir, false), exports.HideError(err), codeUsed)
	}
	return file, nil
}

// noHarness stops r, a run whose documents contain no harness document, in a checkout at
// root that has no qory.yaml or harness.yaml, before anything is fetched. Qory Apiary
// sends a run that composes a harness either a harness document or the version of a
// target whose harness file it read, so this stop is a guard.
func (r *codeRun) noHarness(root string) error {
	if r.harness != nil {
		return nil
	}
	if file, err := config.FileIn(root); err != nil || file != "" {
		// A checkout with both names gets the compose's error.
		return nil
	}
	return &runLineError{errors.New("The run's documents contain no harness and the checkout has no qory.yaml or harness.yaml" + codeUsed)}
}

// apply sets the compose flags of r on cmd, as a person sets them on qory run.
func (r *codeRun) apply(cmd *cobra.Command) error {
	for _, s := range r.settings {
		if err := cmd.Flags().Set(s.Flag, s.Value); err != nil {
			return fmt.Errorf("update qory, or ask Qory Apiary's instance admin: the response to the run code sets --%s to a value that qory run does not take: %w%s", s.Flag, exports.HideValueError(err, s.Value), codeUsed)
		}
	}
	return nil
}

// applyTo sets the compose flags of r on o for a later session of the run, as [codeRun.apply]
// sets them on the command for session 1: each flag that r's settings do not set is
// cleared, so no model, effort or tier of an earlier session carries over.
func (r *codeRun) applyTo(o *composeOptions) {
	o.model, o.effort, o.tiers, o.tierEfforts = "", "", nil, nil
	for _, s := range r.settings {
		switch s.Flag {
		case "model":
			o.model = s.Value
		case "effort":
			o.effort = s.Value
		case "tier":
			o.tiers = append(o.tiers, s.Value)
		case "tier-effort":
			o.tierEfforts = append(o.tierEfforts, s.Value)
		}
	}
}

// givenMount is a mount of a walled run that wall.mounts in forager.yaml or --mount
// adds; from is which of the two adds it, as an error prints it.
type givenMount struct {
	path string
	from string
}

// reportExposed stops, as input, a walled run from a run code whose agent's container
// would get a harness report, which contains the address of each harness source. It
// stops a run whose harness is shown as well: through <cache>/qory, such a run would
// read the reports of the runs on this machine whose harness is hidden. The container
// gets each mount of given and the home, read-only; [codeRun.readExposed] checks the
// checkout and the working folder of a read run. The run stops when a mount of given is,
// contains or lies inside qory's folder in the cache directory, <cache>/qory, where qory
// writes the home and harness report of each run with a run key or a run code and no
// --home or harness.home; when one of them is or contains report, this run's harness
// report, beside its home; and when the home is or contains <cache>/qory. A home that lies inside it, as the default one under
// <cache>/qory/homes does, passes: report is beside it, and the other runs' reports are
// not inside it. The paths are compared as Forager compares a mount, by
// [session.Overlap]: by file through links and in any letter case on a disk that
// ignores case. The cache folder passes when the lookup of the cache directory fails,
// as qory then writes no home under it. It runs before the harness is fetched and
// before the run writes its inputs, home or report; each error ends with [codeUsed].
func (r *codeRun) reportExposed(home, report string, given []givenMount) error {
	cache := ""
	if base, err := os.UserCacheDir(); err == nil {
		cache = filepath.Join(base, "qory")
	}
	shown := func(p string) string { return exports.Value(p, false) }
	overlap := func(mount, path string) string {
		if path == "" {
			return ""
		}
		return session.Overlap(mount, path)
	}
	for _, m := range given {
		if how := overlap(m.path, cache); how != "" {
			return input(fmt.Errorf("remove %s from %s: it %s %s, where qory writes the harness report of each run with a run key or a run code that has no --home or harness.home, and the agent's container has every mount%s", shown(m.path), m.from, how, shown(cache), codeUsed))
		}
		if how := overlap(m.path, report); how == "is" || how == "contains" {
			return input(fmt.Errorf("remove %s from %s: it %s %s, the harness report of this run, and the agent's container has every mount%s", shown(m.path), m.from, how, shown(report), codeUsed))
		}
	}
	if how := overlap(home, cache); how == "is" || how == "contains" {
		where := "other than"
		if how == "contains" {
			where = "that does not contain"
		}
		return input(fmt.Errorf("set --home or harness.home to a folder %s %s: the home %s is mounted read-only into the agent's container, and qory writes the harness report of each run with a run key or a run code that has no --home or harness.home under %s%s", where, shown(cache), shown(home), shown(cache), codeUsed))
	}
	return nil
}

// The texts of a walled session that a configured mount is at or inside the read-only
// inputs folder of: the cause alone for a run from a run code, the fix first for a
// person's run with a run key and no run code.
const (
	textInputsMounted    = "A wall mount is at or inside the read-only inputs folder, so the session did not start.\n  Mount %s.\n  Inputs folder %s."
	textInputsMountedFix = "Remove the mount at or inside the read-only inputs folder from wall.mounts or --mount.\n  Mount %s.\n  Inputs folder %s."
)

// inputsMounted stops a walled session of r when a mount of given is in, the run's inputs
// folder, or lies inside it, as [session.Overlap] compares them: the agent's container
// would see that mount in place of part of the read-only folder, such as the session's
// start artifacts. A mount that contains in passes, as the read-only mount of in lies
// over it. For a run from a run code the error closes the run machine_setup_invalid; a
// run with a run key and no run code, r nil, gets the fix and no end code.
func (r *codeRun) inputsMounted(in string, given []givenMount) error {
	for _, m := range given {
		if how := session.Overlap(m.path, in); how != "is" && how != "lies inside" {
			continue
		}
		mount, folder := exports.Value(m.path, false), exports.Value(in, false)
		if r == nil {
			return &runLineError{fmt.Errorf(textInputsMountedFix, mount, folder)}
		}
		return &runLineError{&reasonError{code: string(contracts.EndCodeMachineSetupInvalid), text: fmt.Sprintf(textInputsMounted, mount, folder)}}
	}
	return nil
}

// The stops of [codeRun.readExposed], in the form of [reviewStop], each with the folder's
// kind, "checkout" or "working folder", and its path. The cache stop has how the folder
// overlaps the cache folder, which [session.Overlap] returns: "is", "contains" or "lies
// inside", and line 2 shows the cache folder. The report stop has the harness report that
// the folder contains, and its line 2 is the same for every folder.
const (
	textReadExposedCache        = "The %s %s %s %s, so the run did not start"
	textReadExposedCacheDetail  = "qory writes harness reports in %s"
	textReadExposedReport       = "The %s %s contains %s, so the run did not start"
	textReadExposedReportDetail = "That file is the harness report of this run, which qory writes"
)

// readExposed stops a run from the run code r that only reads the checkout, when the
// checkout at root or the working folder cwd, which the agent's container binds read-only,
// overlaps qory's cache folder or the harness report of the run. A run that may write works
// in a copy, and binds neither.
func (r *codeRun) readExposed(root, cwd, report string) error {
	cache := ""
	if base, err := os.UserCacheDir(); err == nil {
		cache = filepath.Join(base, "qory")
	}
	shown := func(p string) string { return exports.Value(p, false) }
	overlap := func(mount, path string) string {
		if path == "" {
			return ""
		}
		return session.Overlap(mount, path)
	}
	if how := overlap(root, cache); how != "" {
		return input(reviewStop(fmt.Sprintf(textReadExposedCache, "checkout", shown(root), how, shown(cache)), fmt.Sprintf(textReadExposedCacheDetail, shown(cache))))
	}
	if how := overlap(root, report); how == "is" || how == "contains" {
		return input(reviewStop(fmt.Sprintf(textReadExposedReport, "checkout", shown(root), shown(report)), textReadExposedReportDetail))
	}
	if how := overlap(cwd, cache); how != "" {
		return input(reviewStop(fmt.Sprintf(textReadExposedCache, "working folder", shown(cwd), how, shown(cache)), fmt.Sprintf(textReadExposedCacheDetail, shown(cache))))
	}
	if how := overlap(cwd, report); how == "is" || how == "contains" {
		return input(reviewStop(fmt.Sprintf(textReadExposedReport, "working folder", shown(cwd), shown(report)), textReadExposedReportDetail))
	}
	return nil
}

// clonesDestinations reports whether the run from the run code r skips the fetch before
// its session, and its agent clones what it needs with qory destination clone: the
// documents' access is read, the documents contain a harness document, and the inputs list
// destinations. A run whose documents contain no harness document fetches its target, whose
// harness it composes; a run that may write fetches its target, works on its branch and
// pushes. False for a run with no run code. It reads the documents' access, not the level
// that the composed harness's workflow lowers it to, since the fetch comes before the
// compose.
func (r *codeRun) clonesDestinations() bool {
	return r != nil && r.access == stack.AccessRead && r.harness != nil && hasDestinations(r.inputs)
}

// fetchesTargetAlone reports whether the run from the run code r fetches its target and no
// read target: a read run whose inputs list destinations and whose documents contain no
// harness document, which fetches its target only for the harness of the target's
// repository, see [codeRun.clonesDestinations]. The agent clones any other destination with
// qory destination clone.
func (r *codeRun) fetchesTargetAlone() bool {
	return r != nil && r.access == stack.AccessRead && r.harness == nil && hasDestinations(r.inputs)
}

// fetchTarget is the target the fetch of the run's repositories takes, as
// [preparation.RunAt] uses it: r's target and target_version, and its read targets but with
// [codeRun.fetchesTargetAlone]; none for a nil r, a run not from a run code.
func (r *codeRun) fetchTarget() preparation.Target {
	if r == nil {
		return preparation.Target{}
	}
	t := r.target
	if r.fetchesTargetAlone() {
		t.Reads = nil
	}
	return t
}

// runList is the list of repositories that the fetch of run takes on its system, see
// [preparation.RunAt]: for a run from the run code r, the documents' target and read
// targets, as [preparation.Target.Repositories] lists them; for a run from no run code, the
// run configuration's [preparation.EnvRepositories], as [preparation.Check] reads it.
type runList struct {
	system string
	paths  []string
	// target is whether paths[0] is the run's repository, which goes into the working
	// folder: false for a list of read targets alone.
	target bool
	// err is the stop of the list's check, which the fetch stops on too.
	err error
	// code is whether the list is of a run code's documents, whose entries after the
	// target are read targets.
	code bool
}

// fetchList is the [runList] of run, from the run code r or from none.
func (r *codeRun) fetchList(run openedRun) runList {
	l := runList{system: run.System()}
	switch {
	case r != nil:
		l.code = true
		l.paths, l.target, l.err = r.fetchTarget().Repositories(l.system)
	case run.Repositories() != "":
		l.paths, l.err = preparation.Check(l.system, run.Repositories())
		l.target = l.err == nil
	}
	return l
}

// fetches reports whether the list has a repository to fetch, or a stop that the fetch
// reports.
func (l runList) fetches() bool { return len(l.paths) > 0 || l.err != nil }

// working reports whether the fetch of the list puts a repository into the working folder.
func (l runList) working() bool { return l.err == nil && l.target }

// setupValue is the value of [preparation.EnvRepositories] in the setup container: the
// list, target first, which qory run prepare reads, and "" for a list with no target's
// repository, since qory run prepare takes the first entry for the working folder's.
func (l runList) setupValue() string {
	if !l.working() {
		return ""
	}
	return strings.Join(l.paths, ",")
}

// sessionDeadline is the time at which a session whose clock starts at start reaches its
// time limit, limit, and the zero time for a limit of 0 or below, no limit. Each session's
// clock starts when its agent starts: qory run passes the time of session 1's join, so
// the steps before it, which [setupLimit] bounds, do not count. A caller for a later
// session passes that session's start.
func sessionDeadline(start time.Time, limit time.Duration) time.Time {
	if limit <= 0 {
		return time.Time{}
	}
	return start.Add(limit)
}

// sessionMinute is a minute of the documents' time_limit_minutes; a test sets a shorter one.
var sessionMinute = time.Minute

// sessionLimit is the time limit of the current session of the run r: time_limit_minutes
// of the documents for session 1, or of the next-session answer for a later session, see
// [codeRun.next], and 0, no limit, when they set none. qory sets no
// default: Qory Apiary writes a limit for each workflow, 180 minutes when the workspace
// stores none. The limit counts from the agent's start, see [sessionDeadline].
func (r *codeRun) sessionLimit() time.Duration {
	return time.Duration(r.minutes) * sessionMinute
}

// startLine is the line qory run prints once the answer to the run code is read.
func (r *codeRun) startLine(runID string) string {
	return fmt.Sprintf("qory run: the run %s starts the workflow %s of %s on %s", runID, r.workflow, r.phrase(), r.runtime) + r.processText()
}

// processText is the process of r and what started it, as the end of a line that names the
// workflow of a session shows them: ", process <id> at stage <id>", then ", trigger
// <trigger>" with the event, or the run and its process, that started the process; "" for
// documents with none of them. A later session's line shows that session's values, see
// [codeRun.next].
func (r *codeRun) processText() string {
	var b strings.Builder
	if r.process != nil {
		fmt.Fprintf(&b, ", process %s at stage %s", shownText(r.process.ID), shownText(r.process.Stage))
	}
	if r.trigger != "" {
		fmt.Fprintf(&b, ", trigger %s", shownText(r.trigger))
	}
	if s := r.startedBy; s != nil && s.Event != "" {
		fmt.Fprintf(&b, " %s", shownText(s.Event))
	}
	if s := r.startedBy; s != nil && s.Run != "" {
		fmt.Fprintf(&b, " from run %s of process %s", shownText(s.Run), shownText(s.Process))
	}
	return b.String()
}

// inputsDir makes a new folder in/, mode 0700, in a new folder qory-inputs-<n> of
// [runtemp.Dir], for r's inputs.json, which [codeRun.writeInputs] writes once the harness
// is composed, and returns in/, links resolved, and what removes qory-inputs-<n>. The step
// clones and the review copies go beside in/, so they are on the disk of the cache folder
// and not in the system's temporary folder, which may be in memory. in/ is outside the
// state directory, which holds the run records that no mount may reach. A nil r, a run
// with no run code, gets the same folder.
func (r *codeRun) inputsDir() (string, func(), error) {
	top, err := runtemp.MkdirTemp("qory-inputs-")
	if err != nil {
		return "", func() {}, err
	}
	remove := func() { os.RemoveAll(top) }
	if top, err = filepath.EvalSymlinks(top); err != nil {
		return "", remove, err
	}
	in := filepath.Join(top, "in")
	if err := os.Mkdir(in, 0o700); err != nil {
		return "", remove, err
	}
	return in, remove, nil
}

// inputsMember is the member of inputs.json that qory adds to a run's inputs, with
// [qoryInputs] as its value. Inputs that have it stop the run, see [codeRunOf].
const inputsMember = "qory"

// qoryInputs is the value of [inputsMember]: what qory adds to the inputs of a run from
// a run code, and all that inputs.json has for a run with a run key and no run code, or
// for a person's run. Each field is one member, always written, except BranchBase,
// MergeStart, UnfinishedMergeCommits, Workflow, ReviewSession, HookSession, HookNotes,
// StepResults, StartHooks, Outbox, RuntimeLimits, PreviousSession, ChangeRequests, Process,
// Trigger, StartedBy, KeyShapes, Model, Session and Repositories, and Outputs, which is no
// member.
type qoryInputs struct {
	// RunID is the id of the run, the same as the session's QORY_RUN_ID.
	RunID string `json:"run_id"`
	// Session is the number of the session, for one of a member alone: the harness takes it as
	// the sign of a session on a member's computer. 0, and no member, for any other.
	Session int `json:"session,omitempty"`
	// Repositories are the paths of the run's repositories, the target first and then the read
	// targets, for a session of a member alone: any other session has them in the variable
	// QORY_RUN_REPOSITORIES. nil, and no member, for a run whose target is no repository.
	Repositories []string `json:"repositories,omitempty"`
	// HarnessExtensions is the harness report's extensions, {} for none.
	HarnessExtensions map[string]any `json:"harness_extensions"`
	// Commands are the commands of the checkout's qory.yaml or harness.yaml, only the keys it
	// sets, {} for none.
	Commands config.Commands `json:"commands"`
	// Fetch are the fetch commands of the composed modules, in compose order, see
	// [compose.Result.Fetch], [] for none.
	Fetch []string `json:"fetch"`
	// Install is the checkout's commands.install, which the harness runs in the agent's
	// container once per session, "" for none.
	Install string `json:"install"`
	// Outputs is the outputs of the run's stage, in the stage's order, as
	// [codeRun.outputs] has them. They go to [outputsFile], see [outputsJSON], and not
	// into inputs.json.
	Outputs []inputOutput `json:"-"`
	// Outbox is the absolute path of the session's outbox, see [outboxPath], as the session
	// sees it ([insideInputs]), and no member for a run with no outbox.
	Outbox string `json:"outbox,omitempty"`
	// StartCommits is the commit each repository of the run's branch is at when the session
	// starts, a read target marked read-only, [] for a run with no branch, and StartArtifacts the folder of the session's launch
	// snapshot, see [startArtifacts]. The push step's scope check reads the same values,
	// with the folders' paths on this machine.
	StartCommits   []inputCommit `json:"start_commits"`
	StartArtifacts string        `json:"start_artifacts"`
	// AgentVariables is the names that a runtime sets in the processes it starts to mark
	// them as run by an agent, over every runtime that qory ships a descriptor for, see
	// [agentVariables]; [] when none has any.
	AgentVariables []string `json:"agent_variables"`
	// SessionEnv is the path of the file of the session's environment as the session sees
	// it, [session.Run.SessionEnvPath], written unchanged: the push checks get it too.
	SessionEnv string `json:"session_env"`
	// CredentialVariables is the names of the variables of the session's credentials, see
	// [sessionCredentialVariables], [] for none.
	CredentialVariables []string `json:"credential_variables"`
	// Runtime is the session's runtime, such as claude.
	Runtime string `json:"runtime"`
	// Model is the model of the session, the model that the compose writes into the
	// runtime's settings; "", and no member, when the harness sets none.
	Model string `json:"model,omitempty"`
	// AgentModels is, by the name of each composed agent whose tier's model the session's
	// runtime writes into the agent, that model, see [agentModels]; {} for none.
	AgentModels map[string]string `json:"agent_models"`
	// ParsersPath is [parsersPath], the folder that the harness requires the parser
	// packages of the agent image from. In a member's session, it and CodeGrammars are
	// folders of the cache, or "", see [memberStart.addParsers].
	ParsersPath string `json:"parsers_path"`
	// CodeGrammars is [codeGrammars], the folder of the grammars that the harness loads
	// with web-tree-sitter from ParsersPath, with grammars.json, which lists them.
	CodeGrammars string `json:"code_grammars"`
	// KeyShapes is [keyShapesFile], the file in the home with the key shapes that
	// forager.yaml adds, and "", and no member, when it adds none.
	KeyShapes string `json:"key_shapes,omitempty"`
	// BranchBase is the commit where the run's work branch was cut from the target's history,
	// with its tree id, or the base's head after a merge of the base, see
	// [preparation.MergeBase]; nil, and no member, for a run with no branch and for one with
	// no or several merge bases, see [preparation.WorkBranch.Base].
	BranchBase *inputBase `json:"branch_base,omitempty"`
	// MergeStart is the merge-start commit of the run's target in full, as qory recorded it,
	// see [preparation.WorkBranch.MergeStart], and UnfinishedMergeCommits the commits of
	// [preparation.WorkBranch.UnfinishedMergeCommits]; "" and nil, and no member, for none.
	MergeStart             string   `json:"merge_start,omitempty"`
	UnfinishedMergeCommits []string `json:"unfinished_merge_commits,omitempty"`
	// Workflow is the values of the session's workflow that the harness reads, see
	// [workflowInputs]; nil, and no member, for a run with no run code whose prompt does
	// not start with the command of a workflow of the composed table.
	Workflow *workflowInputs `json:"workflow,omitempty"`
	// ReviewSession is the files and folders of a review session, see
	// [reviewSession]; nil, and no member, for any other session.
	ReviewSession *reviewSession `json:"review_session,omitempty"`
	// HookSession marks the session of an agent hook, see [hookSession]; nil, and no
	// member, for any other session. It is only in the copy of inputs.json in the hook's
	// home, see [codeRun.writeHookInputs].
	HookSession *hookSession `json:"hook_session,omitempty"`
	// HookNotes is the notes of the run's enrich hooks so far, see [runNotes]: in an agent
	// hook's home also those of the hooks before it at the same session's end. Each is in
	// the folder [hookNotesDir] beside the inputs.json; nil, and no member, for none.
	HookNotes []hookNote `json:"hook_notes,omitempty"`
	// StepResults is the absolute path of the session's step results, which the session
	// reads read-only, see [runSteps]; "", and no member, for a session with no steps.
	StepResults string `json:"step_results,omitempty"`
	// StartHooks is the records of the start hooks of a later session's workflow that ran
	// at session 1, see [stageStarts.inputs]; nil, and no member, for none.
	StartHooks []startHookEntry `json:"start_hooks,omitempty"`
	// RuntimeLimits is the limits of the session and its runtime that the harness reads,
	// see [runtimeLimits]; nil, and no member, when no limit is set.
	RuntimeLimits *runtimeLimits `json:"runtime_limits,omitempty"`
	// PreviousSession is how the session before this one ended, see [previousSession];
	// nil, and no member, for session 1.
	PreviousSession *previousSession `json:"previous_session,omitempty"`
	// ChangeRequests is each change request of the documents that the run writes to, with
	// its folder, see [changeRequestEntry]; nil, and no member, for none.
	ChangeRequests []changeRequestEntry `json:"change_requests,omitempty"`
	// Process, Trigger and StartedBy are the process, trigger and started_by of the session,
	// with the values and shapes of the run documents, or of the next-session answer that
	// starts the session when it has them; nil or "", and no member, for none.
	Process   *contracts.RunProcess `json:"process,omitempty"`
	Trigger   string                `json:"trigger,omitempty"`
	StartedBy *contracts.StartedBy  `json:"started_by,omitempty"`
}

// startHooksDir is the folder of the record files of [qoryInputs.StartHooks], beside each
// inputs.json that lists them.
const startHooksDir = "start-hooks"

// startHookEntry is one entry of [qoryInputs.StartHooks]: the workflow, point and name of a
// start hook that ran at session 1, its state, [hookrun.Green] or [hookrun.Red], and File, the
// path of its record's file relative to the folder of the inputs.json, start-hooks/<index>.json.
// record is that file's content, the hook's [hookrun.Record].
type startHookEntry struct {
	Workflow string `json:"workflow"`
	Point    string `json:"point"`
	Hook     string `json:"hook"`
	State    string `json:"state"`
	File     string `json:"file"`
	record   []byte
}

// writeBeside writes the files that q lists into dir, the folder of its inputs.json: the copy of
// each note of q.HookNotes and the record of each entry of q.StartHooks, at its file, each mode
// 0644 in its folder, [hookNotesDir] or [startHooksDir], which it makes, mode 0755, as
// [copyInputs] writes a home's files, and passes to made, when made is not nil. It returns the
// folder whose write failed, "" when none did. With no files it writes nothing; a folder of the
// same name in dir stops it.
func writeBeside(dir string, q qoryInputs, made func(folder string)) (string, error) {
	type file struct {
		path string
		data []byte
	}
	write := func(folder string, files []file) error {
		if len(files) == 0 {
			return nil
		}
		if err := os.Mkdir(filepath.Join(dir, folder), 0o755); err != nil {
			return err
		}
		if made != nil {
			made(folder)
		}
		if err := os.Chmod(filepath.Join(dir, folder), 0o755); err != nil {
			return err
		}
		for _, f := range files {
			if err := copyFileVia(dir, filepath.FromSlash(f.path), f.data, fillCopy); err != nil {
				return err
			}
		}
		return nil
	}
	var notes []file
	for _, note := range q.HookNotes {
		notes = append(notes, file{note.File, []byte(note.text)})
	}
	if err := write(hookNotesDir, notes); err != nil {
		return hookNotesDir, err
	}
	var records []file
	for _, e := range q.StartHooks {
		records = append(records, file{e.File, e.record})
	}
	if err := write(startHooksDir, records); err != nil {
		return startHooksDir, err
	}
	return "", nil
}

// hookSession is [qoryInputs.HookSession]: Report is the absolute path of the file that
// the hook's agent writes its report to, and Notes, for an enrich hook alone, the absolute
// path of the file that it writes its notes to, in the same folder. PreviousFindings is the
// absolute path of the hook's findings of the stage, in the form of
// [reviewSession.PreviousFindings], left out when it has none.
type hookSession struct {
	Report           string `json:"report"`
	Notes            string `json:"notes,omitempty"`
	PreviousFindings string `json:"previous_findings,omitempty"`
}

// parsersPath is [qoryInputs.ParsersPath]: the node_modules folder of the parser packages
// in the agent image.
const parsersPath = devimage.ParsersPath + "/node_modules"

// codeGrammars is [qoryInputs.CodeGrammars]: the folder of the grammars in the agent image.
const codeGrammars = devimage.ParsersPath + "/grammars"

// runtimeLimits is [qoryInputs.RuntimeLimits]: InactivityMS is session.run.inactivity of
// forager.yaml in milliseconds, after which Forager stops a session with no progress, and
// ShellCallMaxMS and BackgroundCalls are limits.shell_call_max_ms and
// limits.background_calls of the session's runtime in Forager's runtime list. Each is
// absent when it is not set.
type runtimeLimits struct {
	InactivityMS    int64  `json:"inactivity_ms,omitempty"`
	ShellCallMaxMS  *int64 `json:"shell_call_max_ms,omitempty"`
	BackgroundCalls *bool  `json:"background_calls,omitempty"`
}

// runtimeLimitsOf is the [qoryInputs.RuntimeLimits] of the inactivity limit d and of the
// runtime, see [runtimeLimitsIn].
func runtimeLimitsOf(d time.Duration, runtime string) *runtimeLimits {
	return runtimeLimitsIn(foragerList, d, runtime)
}

// runtimeLimitsIn is the [qoryInputs.RuntimeLimits] of the inactivity limit d and of the
// limits of runtime in the runtime list that list returns; nil when none is set.
func runtimeLimitsIn(list func() ([]foragerRuntime, error), d time.Duration, runtime string) *runtimeLimits {
	var out runtimeLimits
	if d > 0 {
		out.InactivityMS = d.Milliseconds()
	}
	if l := limitsIn(list, runtime); l != nil {
		out.ShellCallMaxMS, out.BackgroundCalls = l.ShellCallMaxMS, l.BackgroundCalls
	}
	if out == (runtimeLimits{}) {
		return nil
	}
	return &out
}

// inputCommit is one entry of [qoryInputs.StartCommits]: the repository's folder, as an
// absolute path that the session sees ([insideInputs]), its
// commit at the session's start, see [preparation.WorkRepository.AtCheckout], and ReadOnly for a
// read target, which the run does not push; an entry of any other repository has no member read_only.
type inputCommit struct {
	Path     string `json:"path"`
	Commit   string `json:"commit"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

// inputBase is [qoryInputs.BranchBase]: a commit and the id of its tree.
type inputBase struct {
	Commit string `json:"commit"`
	Tree   string `json:"tree"`
}

// branchBase is the [qoryInputs.BranchBase] of branch; nil for no branch and for a branch with
// no base.
func branchBase(branch *preparation.WorkBranch) *inputBase {
	if branch == nil || branch.Base == nil {
		return nil
	}
	return &inputBase{Commit: branch.Base.Commit, Tree: branch.Base.Tree}
}

// mergeInputs is the [qoryInputs.MergeStart] and [qoryInputs.UnfinishedMergeCommits] of
// branch; "" and nil for no branch.
func mergeInputs(branch *preparation.WorkBranch) (string, []string) {
	if branch == nil {
		return "", nil
	}
	return branch.MergeStart(), branch.UnfinishedMergeCommits()
}

// startCommits is the [qoryInputs.StartCommits] of branch, whose repositories are in the
// working folder cwd, an absolute path; nil for no branch. A read target,
// [preparation.WorkRepository.ReadOnly], has its entry too, at the commit the run fetched,
// with ReadOnly set: the push and its checks skip it.
func startCommits(branch *preparation.WorkBranch, cwd string) []inputCommit {
	if branch == nil {
		return nil
	}
	out := []inputCommit{}
	for _, r := range branch.Repositories {
		r = r.AtCheckout()
		out = append(out, inputCommit{Path: filepath.Join(cwd, filepath.FromSlash(r.Dir)), Commit: r.Commit, ReadOnly: r.ReadOnly})
	}
	return out
}

// belowRoot is cwd, a folder in the checkout at root, spelled from root: root with the
// names of cwd below it, also when cwd reaches the checkout through a link. A cwd outside
// root stays as it is.
func belowRoot(root, cwd string) string {
	rel, err := filepath.Rel(realPath(root), realPath(cwd))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return cwd
	}
	return filepath.Join(root, rel)
}

// bindsAt reports whether mounts bind the folder root at its path, as a session that
// works in the checkout at root does.
func bindsAt(mounts []wall.Mount, root string) bool {
	return slices.ContainsFunc(mounts, func(m wall.Mount) bool { return m.Path == root && m.Target == "" })
}

// insideInputs is q as the session reads it: Outbox and each StartCommits[].Path written by
// inside, which writes a path on this machine as the session's wall shows it, see
// [session.Run.Inside]. q stays as it is.
func insideInputs(q qoryInputs, inside func(string) string) qoryInputs {
	if q.Outbox != "" {
		q.Outbox = inside(q.Outbox)
	}
	if q.StartCommits != nil {
		commits := make([]inputCommit, len(q.StartCommits))
		for i, c := range q.StartCommits {
			c.Path = inside(c.Path)
			commits[i] = c
		}
		q.StartCommits = commits
	}
	return q
}

// inputOutput is one output of the run's stage in [outputsFile]: its type, whether the
// stage requires it, and the type's JSON Schema from the composed harness's process.yaml
// with the primitives written out, null for a type with none there.
type inputOutput struct {
	Type     string          `json:"type"`
	Required bool            `json:"required"`
	Schema   json.RawMessage `json:"schema"`
}

// outputs is the outputs of the stage of r's work item, from the work item snapshot of
// [codeRun.readWorkItem], each with the schema of its type in types, the artifact types of
// the composed harness: nil for a run with no snapshot.
// shortcut: a type that the composed process.yaml does not define, such as a standard
// type, has the schema null, as qory has no copy of a standard type's schema; replace it
// when the run API gives each output's schema.
func (r *codeRun) outputs(types []exports.ProcessType) []inputOutput {
	if r == nil || r.snapshot == nil {
		return nil
	}
	var out []inputOutput
	for _, o := range r.snapshot.Outputs {
		entry := inputOutput{Type: o.Type, Required: o.Required, Schema: json.RawMessage("null")}
		for _, t := range types {
			if t.Name == o.Type && t.Schema != nil {
				entry.Schema = t.Schema
			}
		}
		out = append(out, entry)
	}
	return out
}

// writtenTypes is the types of the outputs of the stage of r's work item: the types that
// its sessions write, nil for a run with no snapshot, which writes none.
func (r *codeRun) writtenTypes() []string {
	if r == nil || r.snapshot == nil {
		return nil
	}
	var types []string
	for _, o := range r.snapshot.Outputs {
		types = append(types, o.Type)
	}
	return types
}

// checkOutputTypes stops the run of r on a type of types, the artifact types of the
// composed harness, whose json_schema does not convert, when the stage's outputs or the
// documents' deliver list the type: the outputs of such a type would go unchecked. nil for r
// nil, a run with a run key and no run code.
func (r *codeRun) checkOutputTypes(types []exports.ProcessType) error {
	if r == nil {
		return nil
	}
	listed := map[string]bool{}
	if r.snapshot != nil {
		for _, o := range r.snapshot.Outputs {
			listed[o.Type] = true
		}
	}
	for _, d := range r.deliver {
		listed[d.Type] = true
	}
	for _, t := range types {
		if t.Unread != "" && listed[t.Name] {
			return fmt.Errorf(textSchemaUnread, shownText(provisioner.ShownType(t.Name)), shownText(t.Unread))
		}
	}
	return nil
}

// deliveredTypes is types, the artifact types of the composed harness, with the send of each
// from r's deliver, the documents' deliver: a type that deliver does not list has no send. A
// type that deliver lists and types do not define is [textDeliverNoType]: qory has no schema
// to check its output against and no marks to fill. The harness's process.yaml sends nothing
// on a run from a run code.
func (r *codeRun) deliveredTypes(types []exports.ProcessType) ([]exports.ProcessType, error) {
	out := make([]exports.ProcessType, 0, len(types))
	for _, t := range types {
		t.Send = ""
		out = append(out, t)
	}
	if r == nil {
		return out, nil
	}
	for _, d := range r.deliver {
		i := slices.IndexFunc(out, func(t exports.ProcessType) bool { return t.Name == d.Type })
		if i < 0 {
			shown := shownText(provisioner.ShownType(d.Type))
			return nil, fmt.Errorf(textDeliverNoType, shown, shown)
		}
		out[i].Send = d.Send
	}
	return out, nil
}

// checkFetchedProcess checks the process.yaml of each module of res, the compose of a run
// from a run code, that the compose fetched into its cache and that the qory.yaml of the
// module's repository exports, as [exports.Exports.Verify] checks it when qory reads a
// checkout's qory.yaml. The compose of a fetched source reads the exports only to find a
// folder, so without this check the run reads the artifact types of a process.yaml that
// nothing checked. A module in no repository with an exports section that lists it is no
// factory, and is not checked; a module in the checkout is checked when its qory.yaml is
// read. The repository is the nearest folder above the module, inside the cache, that has
// a qory.yaml.
func checkFetchedProcess(res *compose.Result) error {
	if res == nil || res.Cache == "" {
		return nil
	}
	cache, err := filepath.EvalSymlinks(res.Cache)
	if err != nil {
		return nil
	}
	for _, m := range res.Modules {
		dir, err := filepath.EvalSymlinks(m.Dir)
		if err != nil {
			continue
		}
		for repo := dir; ; repo = filepath.Dir(repo) {
			if rel, err := filepath.Rel(cache, repo); err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				break
			}
			if file, err := exports.File(repo); err != nil || file == "" {
				continue
			}
			e, err := exports.Read(repo)
			if err != nil || e == nil {
				break
			}
			for _, name := range e.Modules {
				exported, _ := e.Module(name)
				if real, err := filepath.EvalSymlinks(filepath.Join(repo, exported)); err != nil || real != dir {
					continue
				}
				if err := e.VerifyProcess(exported); err != nil {
					return fetchedProcessError(err, filepath.Join(repo, exported), m.Name)
				}
			}
			break
		}
	}
	return nil
}

// fetchedProcessError is err, the refusal of the process.yaml of the module name in
// folder, a folder of the compose's cache, with the module in place of each path: the
// person cannot open or edit a file in the cache, as [source.Named.Hide] shows such a
// file.
func fetchedProcessError(err error, folder, name string) error {
	module := "the module " + accesskey.ShownName(name, false)
	text := err.Error()
	for _, p := range []struct{ path, shown string }{
		{filepath.Join(folder, exports.ProcessFileName), exports.ProcessFileName + " in " + module},
		{folder, module},
	} {
		text = strings.ReplaceAll(text, exports.HidePath(p.path), p.shown)
		text = strings.ReplaceAll(text, p.path, p.shown)
	}
	return errors.New(text)
}

// harnessStage is the workflows of the run's stage, the stage of process, in the composed
// harness rep: those of the stage with that id in the process.yaml of the first module in stack
// order that has one, see [exports.StageWorkflows]; nil for no process, and for a stage that the
// file does not have.
//
// shortcut: a person can change a stage's sequence in Qory Apiary after the template was taken,
// and the composed file has the template's sequence. Replace it when the run documents give the
// stage's workflows.
func harnessStage(rep report.Report, process *contracts.RunProcess) []string {
	if process == nil || process.Stage == "" {
		return nil
	}
	for _, m := range rep.Modules {
		if workflows, ok := exports.StageWorkflows(filepath.Join(rep.Home, "modules", m.Name), process.Stage); ok {
			return workflows
		}
	}
	return nil
}

// harnessTypes is the artifact types of the composed harness rep: those of the process.yaml
// of the first module in stack order that has one, and found false when no module has one.
func harnessTypes(rep report.Report) (types []exports.ProcessType, found bool) {
	for _, m := range rep.Modules {
		if types, found = exports.ProcessTypes(filepath.Join(rep.Home, "modules", m.Name)); found {
			return types, true
		}
	}
	return nil, false
}

// writeInputs writes inputs.json, mode 0600, into in, the folder of [codeRun.inputsDir]:
// r's inputs with each hidden character written as `<U+XXXX>` ([sourcetext.EscapeJSON]),
// since the agent reads them, with the member [inputsMember] set to agent added after the
// others. It returns the file's path and the bytes it wrote, which the copy in the home
// takes from memory: a read of the file could return what something else wrote there.
// raw is the same file with r's inputs as they came and the member set to checks, for
// the push checks, which are programs that read the paths on this machine: agent is
// checks with the paths as the session sees them, see [insideInputs]. A nil r, a run
// with no run code, has no inputs, so the file has the member qory alone. Before
// inputs.json, it writes [outputsFile], mode 0600, into in, with agent's outputs as
// [outputsJSON] has them, and returns those bytes as outputs, so inputs.json is never in
// in without it.
func (r *codeRun) writeInputs(in string, agent, checks qoryInputs) (path string, data, outputs, raw []byte, err error) {
	if data, outputs, err = r.agentInputs(agent); err != nil {
		return "", nil, nil, nil, err
	}
	if raw, err = withQoryMember(r.inputsOrEmpty(), checks); err != nil {
		return "", nil, nil, nil, err
	}
	if err := createFile(filepath.Join(in, outputsFile), outputs); err != nil {
		return "", nil, nil, nil, err
	}
	path = filepath.Join(in, inputsFile)
	if err := createFile(path, data); err != nil {
		return "", nil, nil, nil, err
	}
	return path, data, outputs, raw, nil
}

// inputsOrEmpty is r's inputs, {} for a nil r.
func (r *codeRun) inputsOrEmpty() []byte {
	if r == nil {
		return []byte("{}")
	}
	return r.inputs
}

// agentInputs are the bytes of inputs.json and outputs.json as a session reads them: r's
// inputs with their escapes and the member qory set to agent, and agent's outputs.
func (r *codeRun) agentInputs(agent qoryInputs) (data, outputs []byte, err error) {
	escaped, err := sourcetext.EscapeJSON(r.inputsOrEmpty())
	if err != nil {
		return nil, nil, err
	}
	if data, err = withQoryMember(escaped, agent); err != nil {
		return nil, nil, err
	}
	if outputs, err = outputsJSON(agent.Outputs); err != nil {
		return nil, nil, err
	}
	return data, outputs, nil
}

// writeHookInputs writes inputs.json and outputs.json into the folder of h, the home of an
// agent hook's session, see [hookHomeDir], as [copyInputs] writes them into a session's
// home: agent is the member qory of the session that the hook follows, as that session read
// it. The hook's session runs as its agent, so the copy's qory.model is the model of h for
// the session's runtime when h has one, see [hookHome.models]. The copy adds
// qory.hook_session with report, the path of the hook's report file, notes, the path of an
// enrich hook's notes file, "" for another hook, and previous, the path of the hook's
// previous_findings, "" for none. The wall shows those files at the same paths. The copy's
// qory.hook_notes is taken, the run's notes so far. The files of its qory.hook_notes and
// qory.start_hooks go into the home too, see [writeBeside], and so does [keyShapesFile]
// with shapes, the key shapes that forager.yaml adds, when the copy names it.
func (r *codeRun) writeHookInputs(h hookHome, agent qoryInputs, report, notes, previous string, taken []hookNote, shapes []mask.Shape) error {
	home := h.dir
	if model, ok := h.models[agent.Runtime]; ok {
		agent.Model = model
	}
	agent.HookSession = &hookSession{Report: report, Notes: notes, PreviousFindings: previous}
	agent.HookNotes = taken
	data, outputs, err := r.agentInputs(agent)
	if err != nil {
		return err
	}
	if _, err := writeBeside(home, agent, nil); err != nil {
		return err
	}
	if agent.KeyShapes != "" {
		if err := writeKeyShapes(home, shapes); err != nil {
			return err
		}
	}
	_, err = copyInputs(home, data, outputs)
	return err
}

// createFile writes data to a new file at path, mode 0600. A file at path stops it.
func createFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// outputsJSON is the content of [outputsFile]: outputs as a JSON list, [] for nil, and a
// newline.
func outputsJSON(outputs []inputOutput) ([]byte, error) {
	if outputs == nil {
		outputs = []inputOutput{}
	}
	data, err := json.Marshal(outputs)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// copyInputs writes outputs, the bytes of the run's [outputsFile], then data, the bytes of
// the run's inputs.json, to files of those names in home, the composed home, each mode
// 0644 whatever the umask, so the run's user can read them as
// $QORY_HARNESS_HOME/outputs.json and $QORY_HARNESS_HOME/inputs.json. A file of either
// name in the home stops the run and stays as it was. When a step fails, copyInputs
// removes each file it created, so the next run in a given home finds none. It returns the
// name of the file whose write failed, "" when none did.
func copyInputs(home string, data, outputs []byte) (string, error) {
	return copyInputsVia(home, data, outputs, fillCopy)
}

// copyInputsVia is [copyInputs] with fill, the steps that set the mode of a new file f
// and write data to it, as an argument, so a test can make them fail.
func copyInputsVia(home string, data, outputs []byte, fill func(f *os.File, data []byte) error) (string, error) {
	if err := copyFileVia(home, outputsFile, outputs, fill); err != nil {
		return outputsFile, err
	}
	if err := copyFileVia(home, inputsFile, data, fill); err != nil {
		os.Remove(filepath.Join(home, outputsFile))
		return inputsFile, err
	}
	return "", nil
}

// writeKeyShapes writes shapes, the key shapes that forager.yaml adds, to
// [keyShapesFile] in home, the composed home, as Forager's key-shapes.json has them
// ([mask.ShapesJSON]), mode 0444 whatever the umask, so the harness scans for the shapes
// that qory masks. As with [copyInputs], a file of that name in the home stops the run
// and stays as it was, and a failure after the file's creation removes it.
func writeKeyShapes(home string, shapes []mask.Shape) error {
	return copyFileVia(home, keyShapesFile, mask.ShapesJSON(shapes), func(f *os.File, data []byte) error {
		return fillWithMode(f, 0o444, data)
	})
}

// addedKeyShapes is mask.shapes of f, the key shapes that forager.yaml adds; nil for a
// machine with no forager.yaml.
func addedKeyShapes(f *config.Forager) []mask.Shape {
	if f == nil {
		return nil
	}
	return f.MaskShapes
}

// copyFileVia writes data to a new file name in home with fill, see [copyInputsVia], and
// removes the file when a step after its creation fails.
func copyFileVia(home, name string, data []byte, fill func(f *os.File, data []byte) error) error {
	path := filepath.Join(home, name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	err = fill(f, data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(path)
		return err
	}
	return nil
}

// fillCopy sets the mode of f to 0644 whatever the umask and writes data to it.
func fillCopy(f *os.File, data []byte) error {
	return fillWithMode(f, 0o644, data)
}

// fillWithMode sets the mode of f to mode whatever the umask and writes data to it. The
// file was opened for writing, so a mode without write access still takes the write.
func fillWithMode(f *os.File, mode os.FileMode, data []byte) error {
	if err := f.Chmod(mode); err != nil {
		return err
	}
	_, err := f.Write(data)
	return err
}

// withQoryMember is inputs, a JSON object, with the member [inputsMember] set to q added
// after its last member. The bytes of inputs from its opening brace to its last member
// stay as given, a nil map of q is written as {}, and a nil Fetch, StartCommits,
// AgentVariables or CredentialVariables as [].
func withQoryMember(inputs []byte, q qoryInputs) ([]byte, error) {
	if q.HarnessExtensions == nil {
		q.HarnessExtensions = map[string]any{}
	}
	if q.AgentModels == nil {
		q.AgentModels = map[string]string{}
	}
	if q.Fetch == nil {
		q.Fetch = []string{}
	}
	if q.StartCommits == nil {
		q.StartCommits = []inputCommit{}
	}
	if q.AgentVariables == nil {
		q.AgentVariables = []string{}
	}
	if q.CredentialVariables == nil {
		q.CredentialVariables = []string{}
	}
	value, err := json.Marshal(q)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(inputs)
	if !json.Valid(trimmed) || len(trimmed) < 2 || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
		return nil, errors.New("the inputs are not a JSON object")
	}
	body := trimmed[:len(trimmed)-1]
	out := append([]byte{}, body...)
	if len(bytes.TrimSpace(body[1:])) > 0 {
		out = append(out, ',')
	}
	out = append(out, `"`+inputsMember+`":`...)
	out = append(out, value...)
	return append(out, '}', '\n'), nil
}

// checkInputs stops a run whose inputs are not a JSON object, or have a member
// [inputsMember] at the top level, before the run opens. Each error ends with
// [codeUsed].
func checkInputs(inputs []byte) error {
	var members map[string]json.RawMessage
	if json.Unmarshal(inputs, &members) != nil || members == nil {
		return errors.New(textInputsNotAnObject + codeUsed)
	}
	if _, ok := members[inputsMember]; ok {
		return errors.New(textInputsHaveQory + codeUsed)
	}
	return nil
}

// reasonWorkflowNotInHarness is the reason a run from a run code closes with, failed,
// when the composed harness has no skill or command of the workflow, under either name
// of [stack.WorkflowEntries].
const reasonWorkflowNotInHarness = "workflow_not_in_harness"

// workflowArgs are the arguments after -- that start r's workflow on the runtime name,
// as the harness rep was composed for it, with the inputs in the folder in: the
// runtime's headless start, see [render.Headless], with the prompt that invokes the
// workflow's skill or command, by the name the runtime registers it under, with the path
// of inputs.json. It tries skill workflow-<name>, command workflow-<name>, skill <name>,
// then command <name>, as [stack.WorkflowEntries] lists the names, and takes the first
// that the runtime can start. A runtime with no headless start, a workflow that is only
// of a kind the runtime renders or invokes by no name, and a harness with no such skill
// or command, stop the run. The last is a [*reasonError] of
// [reasonWorkflowNotInHarness], whose line shows the harness as [codeRun.harnessAt]
// does for system, the system the run's repositories are on.
func (r *codeRun) workflowArgs(name string, rep report.Report, in, system string) ([]string, error) {
	rt, err := render.Lookup(name)
	if err != nil {
		return nil, input(err)
	}
	h, ok := rt.(render.Headless)
	if !ok {
		return nil, notRunRuntime(name)
	}
	// Every kind, the skipped ones too, so a workflow of a kind the runtime does not
	// render gets the line with the kind it does invoke.
	addresses := render.Addresses(entryKeys(rep), rep.Bind, render.AddressOf(rt), nil)
	var found []string
	entries := stack.WorkflowEntries(r.workflow)
	for _, entry := range entries {
		for _, kind := range []string{"skills", "commands"} {
			registered, ok := addresses[kind][entry]
			if !ok {
				continue
			}
			if !slices.Contains(rt.Skips(), kind) {
				if args, ok := h.HeadlessArgs(kind, registered, filepath.Join(in, inputsFile), in); ok {
					return args, nil
				}
			}
			found = append(found, kind)
		}
	}
	prefixed, plain := entries[0], entries[1]
	if len(found) > 0 {
		add, runsNo := "command", "skill"
		if found[0] == "commands" {
			add, runsNo = "skill", "command"
		}
		return nil, fmt.Errorf("add a %s %s to %s, or set another runtime in Qory Apiary: %s runs no %s by its name from a headless start, and the composed harness has no %s %s or %s%s", add, prefixed, r.phrase(), accesskey.ShownName(name, false), runsNo, add, prefixed, plain, codeUsed)
	}
	add := "skill"
	if _, ok := h.HeadlessArgs("skills", prefixed, "", ""); !ok {
		add = "command"
	}
	text := fmt.Sprintf("add a %s %s to %s, or set another workflow in Qory Apiary: the composed harness has no skill or command %s or %s (%s)%s", add, prefixed, r.harnessAt(system), prefixed, plain, reasonWorkflowNotInHarness, codeUsed)
	return nil, &reasonError{code: reasonWorkflowNotInHarness, text: text}
}

// harnessAt is r's harness as the line of a missing workflow shows it: [codeRun.phrase],
// and for the checkout's harness the path of the documents' target after it. The target
// is "the repository" when it is on system, the system the run's repositories are on,
// which the run's fetch puts in the working folder, and "the target" on any other.
func (r *codeRun) harnessAt(system string) string {
	if r.harness != nil || r.target.Path == "" {
		return r.phrase()
	}
	path := integration.Printable(exports.Value(r.target.Path, false))
	if system != "" && r.target.System == system {
		return checkoutHarness + " in the repository " + path
	}
	return checkoutHarness + " for the target " + path
}

// textNoRuntime is the refusal of documents whose run settings name no runtime, with the
// runtimes that a run from a run code runs on, see [runRuntimes]. Its first line ends
// with [codeUsed] and a full stop.
const textNoRuntime = "The run settings set no runtime, so the run did not start" + codeUsed + ".\n  qory runs one of %s."

// textForgeKind is the stop of a run whose documents list a forge of a kind that this
// qory does not handle, see [forge.Handles]: the host, then the kind.
const textForgeKind = "Qory Apiary lists %s as a %s forge, which this qory does not handle" + codeUsed + ".\n  Update qory."

// forgesOf is run_settings.forges of rs, the forges that the instance admin added, keyed
// by host; nil when rs is nil or has none.
func forgesOf(rs *contracts.RunSettings) map[string]forge.Forge {
	if rs == nil || len(rs.Forges) == 0 {
		return nil
	}
	forges := make(map[string]forge.Forge, len(rs.Forges))
	for host, f := range rs.Forges {
		forges[host] = forge.Forge(f)
	}
	return forges
}

// noRuntime is the error of workflow documents with no run settings, or with run
// settings that set no runtime. It is exit 1.
func noRuntime() error {
	return fmt.Errorf(textNoRuntime, listOf(runRuntimes()))
}

// lacksRuntime reports whether documents are for the step workflow, which starts an agent
// session and so requires run settings with a runtime, and have no run_settings, a null
// one, or run settings with no runtime, an empty one or a null one. Any other form, such as run
// settings that are no object, and documents of another step, are left to the schema check.
func lacksRuntime(documents json.RawMessage) bool {
	var d struct {
		Step        string          `json:"step,case:strict"`
		RunSettings json.RawMessage `json:"run_settings,case:strict"`
	}
	if json.Unmarshal(documents, &d) != nil || d.Step != provisioner.StepWorkflow {
		return false
	}
	if len(d.RunSettings) == 0 || string(d.RunSettings) == "null" {
		return true
	}
	var settings map[string]json.RawMessage
	if json.Unmarshal(d.RunSettings, &settings) != nil {
		return false
	}
	runtime, ok := settings["runtime"]
	return !ok || string(runtime) == `""` || string(runtime) == "null"
}

// textChangeRequestOutside is the refusal of a change request that the run cannot write to,
// with its ref.
const textChangeRequestOutside = "Take change request %s out of the run: Qory can't write to it."

// refusedDocuments is the refusal of documents that qory reads all the same, so the run
// opens and closes failed with run_documents_invalid, see [codeRun.refused].
type refusedDocuments struct{ text string }

func (e *refusedDocuments) Error() string { return e.text }

// withWritePaths is documents with each change request that has no write_path left out,
// so the rest passes the schema check; documents that do not read as an object stay as
// they are.
func withWritePaths(documents json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	var items []map[string]json.RawMessage
	if json.Unmarshal(documents, &fields) != nil || json.Unmarshal(fields["change_requests"], &items) != nil {
		return documents
	}
	kept := slices.DeleteFunc(items, func(item map[string]json.RawMessage) bool { return item["write_path"] == nil })
	if len(kept) == 0 {
		delete(fields, "change_requests")
	} else if data, err := json.Marshal(kept); err == nil {
		fields["change_requests"] = data
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return documents
	}
	return out
}

// lacksWritePath reports whether documents list a change request with no write_path, and
// that item's ref as a text shows it: a change request outside the workspace's
// connections, such as a fork's pull request, has no write_path, and a refusal of the
// schema would say only that the documents break it. Any other form of change_requests is
// left to the schema check.
func lacksWritePath(documents json.RawMessage) (string, bool) {
	var d struct {
		ChangeRequests []map[string]json.RawMessage `json:"change_requests,case:strict"`
	}
	if json.Unmarshal(documents, &d) != nil {
		return "", false
	}
	for _, item := range d.ChangeRequests {
		if _, ok := item["write_path"]; ok {
			continue
		}
		var ref string
		if json.Unmarshal(item["ref"], &ref) != nil {
			ref = ""
		}
		return integration.Printable(exports.Value(ref, false)), true
	}
	return "", false
}

// runRuntimes are the runtimes that a run from a run code runs on, in alphabetical
// order: those that qory installs, see [runtimeinstall.Runtimes], that have a
// descriptor in Forager's runtimes.json, see [foragerList], and that qory renders with
// a headless start. The runtimes.json is embedded in the Forager module, and
// TestForagerAndQoryListTheSameRuntimes reads it, so an error reading it gives none. A
// test replaces the set with SetRunRuntimes.
var runRuntimes = installedHeadlessRuntimes

// installedHeadlessRuntimes is the set of [runRuntimes].
func installedHeadlessRuntimes() []string {
	described, _ := foragerList()
	var names []string
	for _, n := range runtimeinstall.Runtimes() {
		if !slices.ContainsFunc(described, func(rt foragerRuntime) bool { return rt.Name == n }) {
			continue
		}
		if rt, err := render.Lookup(n); err == nil {
			if _, ok := rt.(render.Headless); ok {
				names = append(names, n)
			}
		}
	}
	return names
}

// listOf is names as a list for a message: "claude and codex", or "claude, codex, and
// gemini".
func listOf(names []string) string {
	switch len(names) {
	case 0, 1:
		return strings.Join(names, "")
	case 2:
		return names[0] + " and " + names[1]
	}
	return strings.Join(names[:len(names)-1], ", ") + ", and " + names[len(names)-1]
}

// notRunRuntime is the error of a run from a run code on the runtime name, which is not
// one of [runRuntimes]. Only a dispatched run gets it, so it is the cause alone, with no
// fix line, since a fix line is a step for a person at a terminal, and Qory Apiary shows a
// dispatched run's output. It is on two lines that each stay within 100 characters with
// "qory run: ". It is exit 1 and ends with [codeUsed].
func notRunRuntime(name string) error {
	return fmt.Errorf("qory runs a run code's workflow on one of %s,\n  and not on %s%s", listOf(runRuntimes()), accesskey.ShownName(name, false), codeUsed)
}

// entryKeys are rep's entries as <kind>/<name>, the form [render.Addresses] takes.
func entryKeys(rep report.Report) []string {
	keys := make([]string, 0, len(rep.Entries))
	for _, e := range rep.Entries {
		keys = append(keys, e.Kind+"/"+e.Name)
	}
	return keys
}

// The lines of [codeRun.deliverLines], one for each type whose send differs between the
// documents' deliver and the harness's process.yaml. The run uses the documents' send.
const (
	textDeliverDiffers   = "deliver: %s at %s from the documents; harness has %s"
	textDeliverNoHarness = "deliver: %s at %s from the documents; harness has none"
	textDeliverNoDocs    = "deliver: no %s from the documents; harness has %s"
)

// deliverLines are the lines that show where the harness's deliver, of the first module in
// stack order that has a process.yaml, differs from r's deliver, which the run uses: one for
// each type, in the documents' order and then the harness's, with the type cut as
// [provisioner.ShownType] cuts it. They are nil for a run whose level, its [accessOf] level,
// is not [stack.AccessWrite], for a harness with no process.yaml, and for r nil.
func (r *codeRun) deliverLines(rep report.Report, level string) []string {
	if r == nil || level != stack.AccessWrite {
		return nil
	}
	types, found := harnessTypes(rep)
	if !found {
		return nil
	}
	harness := map[string]string{}
	var order []string
	for _, t := range types {
		if t.Send != "" {
			harness[t.Name] = t.Send
			order = append(order, t.Name)
		}
	}
	var lines []string
	listed := map[string]bool{}
	for _, d := range r.deliver {
		listed[d.Type] = true
		send, has := harness[d.Type]
		switch {
		case !has:
			lines = append(lines, fmt.Sprintf(textDeliverNoHarness, provisioner.ShownType(d.Type), d.Send))
		case send != d.Send:
			lines = append(lines, fmt.Sprintf(textDeliverDiffers, provisioner.ShownType(d.Type), d.Send, send))
		}
	}
	for _, name := range order {
		if !listed[name] {
			lines = append(lines, fmt.Sprintf(textDeliverNoDocs, provisioner.ShownType(name), harness[name]))
		}
	}
	return lines
}
