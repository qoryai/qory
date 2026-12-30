// Package membersession keeps, in the cache, what qory knows of a member's work on work
// items in a program on this computer: which work item each folder has, and how far each run
// is. Only qory's MCP server writes it. The agent can write in the folder's .qory, so
// nothing is read from there.
//
// A program can stop at any point. Each change is one file replaced in one rename, and
// each step can run again.
package membersession

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/filecall"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/hookrun"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/reviewround"
	"github.com/qoryai/qory/internal/source"
)

// version is the version of the state files.
const version = 1

// The names in the directory of a folder or a run.
const (
	stateFile = "state.json"
	lockFile  = "lock"
	// liveFile is in the directory of a run while a program answers for it, see [LiveRun].
	liveFile = "live.json"
)

// change is called before each change that a stop can come before; an error is a stop. A test
// replaces it.
var change = func() error { return nil }

// drafts are the folders of .qory in which an agent writes a run's outputs.
var drafts = []string{"artifacts", "outbox"}

// Step is the last step of a run that is done.
type Step string

// The steps, in their order.
const (
	// StepTaken: the member has the run.
	StepTaken Step = "taken"
	// StepFolder: the folder's .qory is ready for the run, see [Folder.Start].
	StepFolder Step = "folder"
	// StepCheckout: the checkout is on the run's branch, see [Checkout]. A run that needs no
	// checkout has the step too.
	StepCheckout Step = "checkout"
	// StepReady: the session's harness and inputs are written, so its workflow can have started.
	StepReady Step = "ready"
)

// The steps of the work after a session. [Run.Step] stays [StepReady]: [Done] has how far they
// are.
const (
	StepChecked Step = "checked"
	StepMerged  Step = "merged"
	StepTested  Step = "tested"
	StepHooked  Step = "hooked"
	StepPushed  Step = "pushed"
	// StepRound is a review whose findings are posted, before qory sends its verdict.
	StepRound  Step = "round"
	StepStored Step = "stored"
	StepAsked  Step = "asked"
	StepEnded  Step = "ended"
)

// WorkItem is a work item that a folder has.
type WorkItem struct {
	// Server is the URL of its Qory Apiary, and Workspace its <organisation>/<workspace>.
	Server    string `json:"server"`
	Workspace string `json:"workspace"`
	// Named is that the member took it with its workspace or a ticket, as a number is unique only
	// in one workspace.
	Named  bool   `json:"named,omitempty"`
	ID     string `json:"id"`
	Number int64  `json:"number"`
	URL    string `json:"url"`
	// Ticket is the key or address with which the member took it, "" for the number.
	Ticket string `json:"ticket,omitempty"`
	// Tickets are the key and the address of its ticket, once a run of it had them.
	Tickets []string `json:"tickets,omitempty"`
	// CancelRun is the run on a machine that the member agreed to cancel, until the member
	// has a run.
	CancelRun string `json:"cancel_run,omitempty"`
	// Run is the run that the member has, "" while there is none.
	Run string `json:"run,omitempty"`
}

// folderState is the state file of a folder.
type folderState struct {
	Version int    `json:"version"`
	Folder  string `json:"folder"`
	// WorkItems are the live work items of the folder, the one taken last at the end. A
	// checkout has one at most.
	WorkItems []WorkItem `json:"work_items,omitempty"`
	// Elsewhere are the work items whose take this folder refused, see [Folder.Refuse].
	Elsewhere []WorkItem `json:"elsewhere,omitempty"`
	// Drafts is the run whose drafts .qory has.
	Drafts string `json:"drafts,omitempty"`
	// ChangeRequests is the work item, by the name of its [Folder.itemDir], whose clones are in
	// .qory/change-requests, "" when qory has none there.
	ChangeRequests string `json:"change_requests,omitempty"`
	// ChangeRequestsOf is the number of that work item.
	ChangeRequestsOf int64 `json:"change_requests_of,omitempty"`
}

// Run is the state file of a run.
type Run struct {
	Version int    `json:"version"`
	ID      string `json:"run_id"`
	// WorkItem is the work item of the run, without Ticket, Tickets, CancelRun and Run.
	WorkItem WorkItem `json:"work_item"`
	// Session is the number of the run's session.
	Session int `json:"session"`
	// Step is the last step of the session that is done.
	Step Step `json:"step"`
	// Folder is the root of the checkout, or the folder outside one, that the member works in.
	Folder string `json:"folder"`
	// Checkout is the checkout as the run left it, nil while the run did not switch it, and for
	// a run that has no work in it. The later sessions of the run keep it.
	Checkout *Checkout `json:"checkout,omitempty"`
	// Folders are the folders of the change requests that are not in the checkout itself. The
	// later sessions of the run keep them, but for Head and Pushed.
	Folders []*ChangeFolder `json:"folders,omitempty"`
	// Foreign is set by [Folder.Start] when .qory/change-requests is not qory's.
	Foreign bool `json:"-"`
	// Kept is where [Folder.Start] moved the clones of another work item, nil for nowhere and once
	// the member knows. The later sessions of the run keep it.
	Kept *Kept `json:"kept,omitempty"`
	// Target is the commit of the target version that the run works with, "" before the first
	// session has it. The later sessions of the run keep it.
	Target string `json:"target,omitempty"`
	// Sources are the commits of the harness that the run works with, as the compose of its first
	// session that was ready resolved them. The later sessions of the run keep them.
	Sources []source.Commit `json:"sources,omitempty"`
	// Push is what the pushes of the run know. The later sessions of the run keep it.
	Push Push `json:"push,omitzero"`
	// Workflow is the workflow of the session, and Began when it was ready.
	Workflow string    `json:"workflow,omitempty"`
	Began    time.Time `json:"began,omitzero"`
	// Findings is what the session found when it was ready, for its replies and its verdict.
	Findings Findings `json:"findings,omitzero"`
	// Suite is the last green full suite of the run. Its Start is set also without one. The later
	// sessions keep it.
	Suite Suite `json:"suite,omitzero"`
	// Hooks is what the hooks of the run left. The later sessions keep it.
	Hooks Hooks `json:"hooks,omitzero"`
	// Done is what the work after the session has done.
	Done Done `json:"done,omitzero"`
	// Asked is whether a next-session request of the run was answered on this computer. The later
	// sessions keep it.
	Asked bool `json:"asked_next,omitempty"`
	// Previous is the session before this one, nil for none on this computer.
	Previous *Previous `json:"previous,omitempty"`
}

// Kept are the clones of the work item with the number WorkItem, in Folder of the checkout.
type Kept struct {
	WorkItem int64  `json:"work_item"`
	Folder   string `json:"folder"`
}

// Findings are the highest pass of each step in the build ledger, the id of the newest verdict of
// the run, "" for none, and the verdict that qory sent for the session since, "" for none.
type Findings struct {
	Passes  map[string]int `json:"passes,omitempty"`
	Verdict string         `json:"verdict,omitempty"`
	Sent    string         `json:"sent,omitempty"`
}

// Suite is a full suite: the commit that it ran on, "" for none, and its result file. Start is the
// commit at which the last session with a suite started.
type Suite struct {
	Commit string `json:"commit,omitempty"`
	Path   string `json:"path,omitempty"`
	Start  string `json:"start,omitempty"`
}

// Hooks are the hooks of a run between its sessions. Each hook is saved once it ended, so none
// runs again after a stop.
type Hooks struct {
	// Start are the records of the hooks that ran before the first session, by index, and Stage
	// those that each workflow of the run's stage takes, set once they all ran.
	Start map[int]hookrun.Record      `json:"start,omitempty"`
	Stage map[string][]hookrun.Record `json:"stage,omitempty"`
	// Notes are the notes of the enrich hooks, in their order.
	Notes []HookNote `json:"notes,omitempty"`
}

// HookNote are the notes of the hook Hook at Point, which each later inputs.json lists as File.
type HookNote struct {
	Point string `json:"point"`
	Hook  string `json:"hook"`
	File  string `json:"file"`
	Text  string `json:"text"`
}

// EndHooks are the hooks at the end of a session, on one commit.
type EndHooks struct {
	// Head is the commit that they run on, "" for a session with no branch, and Began
	// whether they started: the checks before them passed then.
	Head  string `json:"head,omitempty"`
	Began bool   `json:"began,omitempty"`
	// Folders is the commit that they run on in each folder of [Run.Folders], by its Dir.
	Folders map[string]string `json:"folders,omitempty"`
	// Records are the records of the hooks that ended, and Reports the reports of the agents among
	// them, by index.
	Records map[int]hookrun.Record     `json:"records,omitempty"`
	Reports map[int]reviewround.Report `json:"reports,omitempty"`
	// Output has the last lines of the output of each program that failed, by index: the agent gets
	// them, and Qory Apiary does not.
	Output map[int]string `json:"output,omitempty"`
	// Asked is the index of the hook whose agent the member's program starts, nil for none.
	Asked *int `json:"asked,omitempty"`
	// Before are the findings that qory read before it posted those of the hooks, nil while it posted
	// none and once Posted is set.
	Before *contracts.Findings `json:"before,omitempty"`
	// Posted is whether Qory Apiary has the findings and the verdict, and Failed are the lines of
	// the hooks that failed.
	Posted bool     `json:"posted,omitempty"`
	Failed []string `json:"failed,omitempty"`
}

// Previous is a session that ended.
type Previous struct {
	Session  int           `json:"session"`
	Workflow string        `json:"workflow"`
	Took     time.Duration `json:"took"`
}

// Done is how far the work after a session is. Each member is saved before the next step, so a
// step that is done does not run again after a stop.
type Done struct {
	// Head is the last commit of the session, before a merge of the base by qory, which is saved
	// with it. It is "" for a session with no branch.
	Head string `json:"head,omitempty"`
	// Hooks are the hooks between the checks and the push.
	Hooks EndHooks `json:"hooks,omitzero"`
	// Pushed is set once the checks of the session passed and its commits are pushed, with no
	// text for a session that pushes nothing.
	Pushed *Pushed `json:"pushed,omitempty"`
	// Stored are the types of the outputs that qory stored, and Storing is set while it stores.
	Stored  []string `json:"stored,omitempty"`
	Storing bool     `json:"storing,omitempty"`
	// Left has a line for each output that qory does not store, with the reason.
	Left []string `json:"left,omitempty"`
	// Next is the answer to the next-session request, as it came.
	Next json.RawMessage `json:"next,omitempty"`
	// End is how the run ends, nil while it goes on, and Ended whether Qory Apiary knows it.
	End   *contracts.RunOutcome `json:"end,omitempty"`
	Ended bool                  `json:"ended,omitempty"`
	// Found is what the end check of the harness still found after its last try, "" for nothing.
	Found string `json:"found,omitempty"`
	// Fault is the text of the fault that ends the run, "" for none.
	Fault string `json:"fault,omitempty"`
	// Round is the round of a review, nil for each other session.
	Round *Round `json:"round,omitempty"`
}

// Round is the round of a review. Tries is how often reports were missing or not valid.
type Round struct {
	Tries int `json:"tries,omitempty"`
	// Before are the findings that qory read before it posted those of the round, nil while it
	// posted none.
	Before *contracts.Findings `json:"before,omitempty"`
	// Posted is whether the findings of the round are posted, and Verdict the newest verdict of the
	// run then, "" for none: a later one is that of the round.
	Posted  bool   `json:"posted,omitempty"`
	Verdict string `json:"verdict,omitempty"`
}

// Pushed is the push after a session at the time At, and Commit the commit of the checkout then.
type Pushed struct {
	At     time.Time `json:"at"`
	Text   string    `json:"text,omitempty"`
	Commit string    `json:"commit,omitempty"`
}

// MergeState is where a merge of the base branch is, "" once a request for the next session told
// Qory Apiary of it, and for none.
type MergeState string

// The states of a merge.
const (
	// MergeLocal is a merge in the checkout alone.
	MergeLocal MergeState = "local"
	// MergePushed is one that is pushed, and that no request told of.
	MergePushed MergeState = "pushed"
)

// Push is what the pushes of a run save, so that the next one knows it, also after a stop.
// The start of the work and the base branch are those of [Checkout.Repository].
type Push struct {
	// Head is the head of the branch after the last push, also after one with nothing to push, ""
	// before the first.
	Head string `json:"head,omitempty"`
	// Reported is the last commit that Qory Apiary has in a report, and Merged the last merge of
	// the base branch that qory made, with where it is in Merge.
	Reported string     `json:"reported"`
	Merged   string     `json:"merged"`
	Merge    MergeState `json:"merge,omitempty"`
	// Unchecked is whether the take merged into commits of the member that no push had: done checks
	// them, with all since the start.
	Unchecked bool `json:"unchecked,omitempty"`
	// Server is the head of the branch at the server at the last merges, "" for none.
	Server string `json:"server,omitempty"`
	// Unsent is the report of the last push that Qory Apiary does not have yet, and Pushed its
	// commit, "" for none.
	Unsent string `json:"unsent"`
	Pushed string `json:"pushed"`
	// Pulled is the last head of the branch at the server that qory merged or the member was told
	// to pull.
	Pulled string `json:"pulled"`
	// Conflict is the commit of the base branch that conflicts with the work, "" for none, and
	// ConflictFiles the files, as a text shows them.
	Conflict      string `json:"conflict"`
	ConflictFiles string `json:"conflict_files,omitempty"`
	// Opened is the commit of the base branch whose merge qory opened last, MergeStart its
	// merge-start commit, and Conflicts the files in conflict, each ended by NUL.
	Opened     string `json:"opened"`
	MergeStart string `json:"merge_start"`
	Conflicts  string `json:"conflicts"`
}

// Checkout is the checkout of a run whose target is its repository.
type Checkout struct {
	// Repository is the target. Its Start is the commit after the switch, or the one below the
	// commits that the member had, and its Commit the one at which the session starts. Base is the
	// base of its branch, nil for none.
	Repository preparation.WorkRepository `json:"repository"`
	Base       *preparation.BranchBase    `json:"base,omitempty"`
	// Checked is the last commit that needs no suite: the last one of a session that went through
	// its suites, and before that the one after the first switch when the branch has no commit of
	// its own. It is "" for a branch whose commits had no suite here.
	Checked string `json:"checked,omitempty"`
	// Branch is the branch, "" for a commit on none.
	Branch string `json:"branch,omitempty"`
	// Merged is whether the base came in before the first workflow of the run.
	Merged bool `json:"merged,omitempty"`
	// Reads is whether .qory/repositories has the read targets of the run.
	Reads bool `json:"reads,omitempty"`
	// Note is what the member has to know of the switch, "" for nothing.
	Note string `json:"note,omitempty"`
}

// ChangeFolder is the clone of a change request in .qory/change-requests. Repository, Base, Checked
// and Note are as in [Checkout], and Push and Suite are as in [Run].
type ChangeFolder struct {
	Repository preparation.WorkRepository `json:"repository"`
	Base       *preparation.BranchBase    `json:"base,omitempty"`
	Checked    string                     `json:"checked,omitempty"`
	Note       string                     `json:"note,omitempty"`
	Push       Push                       `json:"push,omitzero"`
	Suite      Suite                      `json:"suite,omitzero"`
	// First is the commit at which the first session of the run starts: the later ones read the
	// commands of the repository there too, whatever an agent changed since.
	First string `json:"first,omitempty"`
	// Head and Pushed are as in [Done], for the folder. Pushed is set by each push, also when the
	// push of another folder fails after it.
	Head   string  `json:"head,omitempty"`
	Pushed *Pushed `json:"pushed,omitempty"`
}

// InUseError is a folder or a run that another program has. Folder is where that program
// works, "" when it is not known.
type InUseError struct{ Folder string }

func (e *InUseError) Error() string { return "another program works on it in " + e.Folder }

// Folder is one folder that a member works in. It is locked for this program until
// [Folder.Close].
type Folder struct {
	root  string
	base  string
	dir   foragerdir.Dir
	lock  *foragerdir.Lock
	state folderState
	// run is the lock of the run that this program works on, and runID its id.
	run   *foragerdir.Lock
	runID string
}

// Open opens the folder at root, the root of a checkout or a folder outside one. A folder
// that another program has open is an [*InUseError].
func Open(root string) (*Folder, error) {
	base, err := cacheDir()
	if err != nil {
		return nil, err
	}
	f := &Folder{root: root, base: base}
	f.dir, f.lock, err = f.open("folders", checkout.Key(root))
	if err != nil {
		return nil, err
	}
	if err := f.Reload(); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// open makes the directory kind/name, mode 0700, and locks it.
func (f *Folder) open(kind, name string) (foragerdir.Dir, *foragerdir.Lock, error) {
	dir := foragerdir.Dir(f.path(kind, name))
	if err := f.make(dir); err != nil {
		return "", nil, err
	}
	lock, err := foragerdir.LockFileText(dir.Path(lockFile), f.root)
	if errors.Is(err, foragerdir.ErrLocked) {
		return "", nil, &InUseError{foragerdir.LockText(dir.Path(lockFile))}
	}
	return dir, lock, err
}

// make makes the directory dir of the cache, mode 0700.
func (f *Folder) make(dir foragerdir.Dir) error {
	for _, d := range []string{f.base, filepath.Dir(string(dir)), string(dir)} {
		if err := foragerdir.MakePrivateDir(d, "the cache"); err != nil {
			return err
		}
	}
	return nil
}

// Root is the folder that the member works in.
func (f *Folder) Root() string { return f.root }

func (f *Folder) path(kind, name string) string { return filepath.Join(f.base, kind, name) }

// Reload reads the state of the folder again. A work item that another folder took since is
// not this folder's any more.
func (f *Folder) Reload() error {
	f.state = folderState{}
	if err := readState(f.dir, &f.state); err != nil {
		return err
	}
	kept := func(all []WorkItem, here func(itemState) bool) (kept []WorkItem, err error) {
		for _, w := range all {
			last, err := f.readItem(w)
			if err != nil {
				return nil, err
			}
			if here(last) {
				kept = append(kept, w)
			}
		}
		return kept, nil
	}
	var err error
	if f.state.WorkItems, err = kept(f.state.WorkItems, func(last itemState) bool { return last.Folder == f.root }); err != nil {
		return err
	}
	f.state.Elsewhere, err = kept(f.state.Elsewhere, func(last itemState) bool { return slices.Contains(last.Refused, f.root) })
	return err
}

// itemState is the state file of a work item: the folder that took it last, and those that
// refused it since.
type itemState struct {
	Version int      `json:"version"`
	Folder  string   `json:"folder"`
	Refused []string `json:"refused,omitempty"`
}

func (f *Folder) readItem(w WorkItem) (last itemState, err error) {
	err = readState(f.itemDir(w), &last)
	return last, err
}

// itemDir is the directory of the work item w.
func (f *Folder) itemDir(w WorkItem) foragerdir.Dir {
	sum := sha256.Sum256([]byte(w.Server + "\n" + w.ID))
	return foragerdir.Dir(f.path("items", hex.EncodeToString(sum[:16])))
}

// State is the state of the run id on this computer, zero for none.
func (f *Folder) State(id string) (run Run, err error) {
	return run, readState(f.RunDir(id), &run)
}

// readState reads the state file of dir into out, which stays as it is when there is none.
func readState(dir foragerdir.Dir, out any) error {
	b, err := os.ReadFile(dir.Path(stateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("read %s: %w", dir.Path(stateFile), err)
	}
	return nil
}

func writeState(dir foragerdir.Dir, state any) error {
	if err := change(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return dir.ReplaceFile(stateFile, append(b, '\n'))
}

// Close unlocks the folder and its run, for another program.
func (f *Folder) Close() {
	_ = f.run.Release()
	f.run, f.runID = nil, ""
	_ = f.lock.Release()
}

// WorkItems are the live work items of the folder, the one taken last at the end.
func (f *Folder) WorkItems() []WorkItem { return slices.Clone(f.state.WorkItems) }

// decision is the folder of what a member decides on, in the work item's directory.
const decision = "decision"

// NewDecision makes the empty folder in the cache for what the member decides on the live work
// item w, in place of the one before. [Folder.Remove] removes it.
func (f *Folder) NewDecision(w WorkItem) (string, error) {
	dir := f.itemDir(w).Path(decision)
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	return dir, os.MkdirAll(dir, 0o700)
}

// clones is the folder of the clones of a run, in the run's directory.
const clones = "destinations"

// Clones is the folder in the cache for the clones of the destinations of the run id.
func (f *Folder) Clones(id string) string { return filepath.Join(f.path("runs", id), clones) }

// RunDir is the directory in the cache of the run id, which [Folder.Start] makes and locks.
func (f *Folder) RunDir(id string) foragerdir.Dir { return foragerdir.Dir(f.path("runs", id)) }

// live is the live file of a run.
type live struct {
	// Folder is the folder that the member works in, and Home the composed home of the session,
	// "" for none.
	Folder string `json:"folder"`
	Home   string `json:"home,omitempty"`
}

// RecordHome records home, the composed home of the session, "" for none, for the other
// processes of the program: [LiveRun] has the run of the folder from then on.
func (f *Folder) RecordHome(home string) error {
	b, err := json.Marshal(live{Folder: f.root, Home: home})
	if err != nil {
		return err
	}
	return f.RunDir(f.runID).ReplaceFile(liveFile, append(b, '\n'))
}

// ForgetHome ends the run of the folder for [LiveRun].
func (f *Folder) ForgetHome() error {
	if err := os.Remove(f.RunDir(f.runID).Path(liveFile)); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// LiveRun is the directory in the cache of the run that another process works on in the folder
// at root, "" for none, and the composed home of its session, see [Folder.RecordHome]. It takes
// no lock.
func LiveRun(root string) (dir foragerdir.Dir, home string, err error) {
	base, err := cacheDir()
	if err != nil {
		return "", "", err
	}
	f := &Folder{root: root, base: base}
	if err := readState(foragerdir.Dir(f.path("folders", checkout.Key(root))), &f.state); err != nil {
		return "", "", err
	}
	for _, w := range f.state.WorkItems {
		if w.Run == "" {
			continue
		}
		dir := f.RunDir(w.Run)
		b, err := os.ReadFile(dir.Path(liveFile))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", "", err
		}
		var l live
		if err := json.Unmarshal(b, &l); err != nil {
			return "", "", fmt.Errorf("read %s: %w", dir.Path(liveFile), err)
		}
		// A program that was killed leaves the file, and another folder can have the run since.
		if l.Folder == root && foragerdir.Locked(dir.Path(lockFile)) {
			return dir, l.Home, nil
		}
	}
	return "", "", nil
}

// removeClones removes the clones of the run id, and follows no link.
func (f *Folder) removeClones(id string) error {
	all, err := os.OpenRoot(filepath.Join(f.base, "runs"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer all.Close()
	run, err := filecall.OpenDir(all, id, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer run.Close()
	return run.RemoveAll(clones)
}

// WorksIn is the folder that the member works in when dir is one in the cache of a run, such
// as a clone, and "" for any other dir.
func WorksIn(dir string) string {
	base, err := cacheDir()
	if err != nil {
		return ""
	}
	if base, err = filepath.EvalSymlinks(base); err != nil {
		return ""
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return ""
	}
	rel, err := filepath.Rel(filepath.Join(base, "runs"), dir)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return ""
	}
	id, _, _ := strings.Cut(rel, string(filepath.Separator))
	run, err := (&Folder{base: base}).State(id)
	if err != nil {
		return ""
	}
	return run.Folder
}

// cacheDir is the directory of this package in the cache.
func cacheDir() (string, error) {
	cache, err := os.UserCacheDir()
	return filepath.Join(cache, "qory", "member"), err
}

// Put makes w a live work item of the folder, in place of what the folder has of it, and no
// longer one of another folder.
func (f *Folder) Put(w WorkItem) error {
	f.drop(w)
	f.state.WorkItems = append(f.state.WorkItems, w)
	if err := f.write(); err != nil {
		return err
	}
	dir := f.itemDir(w)
	if err := f.make(dir); err != nil {
		return err
	}
	return writeState(dir, itemState{Version: version, Folder: f.root})
}

// Refuse is [Folder.Remove] of w, which the member has and which is no work for this folder. It
// stays in [Folder.Elsewhere] until a folder takes it.
func (f *Folder) Refuse(w WorkItem) error {
	dir := f.itemDir(w)
	if err := f.make(dir); err != nil {
		return err
	}
	last, err := f.readItem(w)
	if err != nil {
		return err
	}
	if !slices.Contains(last.Refused, f.root) {
		last.Version, last.Refused = version, append(last.Refused, f.root)
		if err := writeState(dir, last); err != nil {
			return err
		}
	}
	refused := w
	refused.Run, refused.CancelRun = "", ""
	return f.end(w, refused)
}

// Elsewhere are the work items that this folder refused, see [Folder.Refuse], and that no folder
// took since.
func (f *Folder) Elsewhere() []WorkItem { return slices.Clone(f.state.Elsewhere) }

// LiveIn is the other folder that has w as a live work item, whether a program is open in it or
// not, and "" for none or one that is no longer there. That folder decides about w: another one
// neither takes it over without a run to work on nor hands it back.
func (f *Folder) LiveIn(w WorkItem) (string, error) {
	last, err := f.readItem(w)
	if err != nil || last.Folder == "" || last.Folder == f.root {
		return "", err
	}
	if _, err := os.Stat(last.Folder); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	var other folderState
	if err := readState(foragerdir.Dir(f.path("folders", checkout.Key(last.Folder))), &other); err != nil {
		return "", err
	}
	if !slices.ContainsFunc(other.WorkItems, func(x WorkItem) bool { return x.Server == w.Server && x.ID == w.ID }) {
		return "", nil
	}
	return last.Folder, nil
}

// Remove ends w as a work item of the folder, live or refused, removes the clones of its run and
// unlocks the run.
func (f *Folder) Remove(w WorkItem) error { return f.end(w) }

// end is [Folder.Remove], with refused as work items that the folder refused.
func (f *Folder) end(w WorkItem, refused ...WorkItem) error {
	if w.Run != "" {
		if err := f.removeClones(w.Run); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(f.itemDir(w).Path(decision)); err != nil {
		return err
	}
	f.drop(w)
	f.state.Elsewhere = append(f.state.Elsewhere, refused...)
	if f.runID != "" && f.runID == w.Run {
		_ = f.run.Release()
		f.run, f.runID = nil, ""
	}
	return f.write()
}

// EndRun ends the run of w, a live work item of the folder that stays one: it removes the clones
// of the run and unlocks it.
func (f *Folder) EndRun(w WorkItem) error {
	if err := f.removeClones(w.Run); err != nil {
		return err
	}
	if f.runID == w.Run {
		_ = f.run.Release()
		f.run, f.runID = nil, ""
	}
	for i, x := range f.state.WorkItems {
		if x.Server == w.Server && x.ID == w.ID {
			f.state.WorkItems[i].Run = ""
		}
	}
	return f.write()
}

func (f *Folder) drop(w WorkItem) {
	same := func(x WorkItem) bool { return x.Server == w.Server && x.ID == w.ID }
	f.state.WorkItems = slices.DeleteFunc(f.WorkItems(), same)
	f.state.Elsewhere = slices.DeleteFunc(f.Elsewhere(), same)
}

func (f *Folder) write() error {
	f.state.Version, f.state.Folder = version, f.root
	return writeState(f.dir, f.state)
}

// ReadyFor reports whether .qory has the drafts of the run: the member's changes in the
// folder can be work of that run.
func (f *Folder) ReadyFor(run string) bool { return f.state.Drafts == run }

// ClearRun calls clear with the directory of the run id, which this program has meanwhile. It
// does not for a run whose state this computer does not have, or that another program has.
func (f *Folder) ClearRun(id string, clear func(foragerdir.Dir)) error {
	if run, err := f.State(id); err != nil || run.Step == "" {
		return err
	}
	if f.runID != id {
		_, lock, err := f.open("runs", id)
		if inUse := (*InUseError)(nil); errors.As(err, &inUse) {
			return nil
		}
		if err != nil {
			return err
		}
		defer lock.Release()
	}
	clear(f.RunDir(id))
	return nil
}

// Start locks the run id of w, makes w a live work item of the folder as [Folder.Put] does,
// prepares the folder for session of the run and returns its state. When the state is of the
// same session in the same folder, the steps after [StepFolder] stay done; a later session in
// that folder keeps [Run.Push]. The clones of the run that w had before are removed. A run that
// another program has is an [*InUseError].
//
// In .qory, runs/<id> is the folder of the run, and artifacts and outbox have the drafts of
// this run alone: Start moves those of another run into the folder of that run. It does so with
// change-requests by the work item, since a later run of it goes on in the same clones.
func (f *Folder) Start(w WorkItem, id string, session int) (*Run, error) {
	dir := f.RunDir(id)
	if f.runID != id {
		_ = f.run.Release()
		f.run, f.runID = nil, ""
		_, lock, err := f.open("runs", id)
		if err != nil {
			return nil, err
		}
		f.run, f.runID = lock, id
		// A program that was killed can have left it.
		if err := f.ForgetHome(); err != nil {
			return nil, err
		}
	}
	run, err := f.State(id)
	if err != nil {
		return nil, err
	}
	if run.Checkout != nil && f.state.Drafts != id {
		// Another run can have put its own there.
		run.Checkout.Reads = false
	}
	if run.Session != session || run.Folder != f.root || run.Step == "" {
		of := w
		of.Ticket, of.Tickets, of.CancelRun, of.Run = "", nil, "", ""
		at, push, folders, kept := run.Checkout, run.Push, run.Folders, run.Kept
		if run.Folder != f.root {
			at, push, folders, kept = nil, Push{}, nil, nil
		}
		for _, c := range folders {
			c.Head, c.Pushed = "", nil
		}
		var before *Previous
		switch {
		case run.Session == session:
			before = run.Previous
		case run.Session == session-1 && run.Done.Pushed != nil:
			before = &Previous{Session: run.Session, Workflow: run.Workflow, Took: run.Done.Pushed.At.Sub(run.Began)}
		}
		run = Run{
			Version: version, ID: id, WorkItem: of, Session: session, Step: StepTaken, Folder: f.root, Checkout: at, Folders: folders, Target: run.Target, Sources: run.Sources,
			Push: push, Suite: run.Suite, Hooks: run.Hooks, Asked: run.Asked, Previous: before, Kept: kept,
		}
		if err := writeState(dir, run); err != nil {
			return nil, err
		}
	}
	if w.Run != "" && w.Run != id {
		if err := f.removeClones(w.Run); err != nil {
			return nil, err
		}
	}
	w.Run, w.CancelRun = id, ""
	if err := f.Put(w); err != nil {
		return nil, err
	}
	item := filepath.Base(string(f.itemDir(w)))
	if older := f.state.ChangeRequests; older != "" && older != item {
		// Saved before the move: after a stop, the next take has it.
		run.Kept = &Kept{WorkItem: f.state.ChangeRequestsOf, Folder: path.Join(checkout.Dir, runs, older, changeRequests)}
		if err := writeState(dir, run); err != nil {
			return nil, err
		}
	}
	// Another run can have had the folder since the step was done.
	if err := f.prepare(id, item, w.Number); err != nil {
		return nil, err
	}
	run.Foreign = f.state.ChangeRequests == ""
	if run.Step != StepTaken {
		return &run, nil
	}
	run.Step = StepFolder
	return &run, writeState(dir, run)
}

// Save writes run, which [Folder.Start] returned. It reads nothing of the folder's state, so it
// can run while the folder is read.
func (f *Folder) Save(run Run) error { return writeState(f.RunDir(run.ID), run) }

// prepare is the step [StepFolder] of the run id of the work item item, with number. Every operation stays inside .qory, and
// follows no link there: the agent can have made one to a folder of the checkout that it may
// not write.
func (f *Folder) prepare(id, item string, number int64) error {
	root, err := os.OpenRoot(f.root)
	if err != nil {
		return err
	}
	defer root.Close()
	qory, err := filecall.OpenDir(root, checkout.Dir, true)
	if err != nil {
		return err
	}
	defer qory.Close()
	if err := makeRunFolder(qory, id); err != nil {
		return err
	}
	if f.state.Drafts != id {
		// Drafts of no known run are those of before the first one.
		older := f.state.Drafts
		if older == "" {
			older = "before-" + id
		}
		for _, name := range drafts {
			if err := change(); err != nil {
				return err
			}
			if _, err := qory.Lstat(name); errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err := makeRunFolder(qory, older); err != nil {
				return err
			}
			if err := qory.Rename(name, path.Join(runs, older, name)); err != nil {
				return err
			}
		}
		f.state.Drafts = id
		if err := f.write(); err != nil {
			return err
		}
	}
	// A folder outside a checkout can have two live work items, and return to the first.
	for _, name := range drafts {
		if err := change(); err != nil {
			return err
		}
		err := qory.Rename(path.Join(runs, id, name), name)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return f.prepareChangeRequests(qory, item, number)
}

// changeRequests is the folder of .qory with the clones of [ChangeFolder].
const changeRequests = "change-requests"

// prepareChangeRequests gives change-requests in qory to the work item item: the clones of
// another one go into its folder in runs, with all the work in them, and come back with it.
func (f *Folder) prepareChangeRequests(qory *os.Root, item string, number int64) error {
	there := func() bool { _, err := qory.Lstat(changeRequests); return err == nil }
	if older := f.state.ChangeRequests; older != "" && older != item && there() {
		if err := makeRunFolder(qory, older); err != nil {
			return err
		}
		if err := qory.Rename(changeRequests, path.Join(runs, older, changeRequests)); err != nil {
			return err
		}
	}
	if there() && f.state.ChangeRequests != item {
		// Not qory's.
		item = ""
	}
	if f.state.ChangeRequests != item {
		f.state.ChangeRequests, f.state.ChangeRequestsOf = item, number
		if err := f.write(); err != nil {
			return err
		}
	}
	if err := change(); err != nil {
		return err
	}
	if there() {
		return nil
	}
	if err := qory.Rename(path.Join(runs, item, changeRequests), changeRequests); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// runs is the folder of .qory with a folder for each run.
const runs = "runs"

// Files is the folder of the run id in .qory, which the agent writes in.
func (f *Folder) Files(id string) string { return filepath.Join(f.root, checkout.Dir, runs, id) }

// makeRunFolder makes the folder of the run id in .qory, which git ignores.
func makeRunFolder(qory *os.Root, id string) error {
	all, err := filecall.OpenDir(qory, runs, true)
	if err != nil {
		return err
	}
	defer all.Close()
	run, err := filecall.OpenDir(all, id, true)
	if err != nil {
		return err
	}
	defer run.Close()
	return filecall.Put(run, ".gitignore", func(w io.Writer) error { _, err := io.WriteString(w, "*\n"); return err })
}
