package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/job"
	"github.com/qoryai/qory/internal/membersession"
	"github.com/qoryai/qory/internal/preparation"
)

// The folders of the change requests that a member's session has beside the checkout, in
// .qory/change-requests: each is a clone that qory makes at a take, and done handles it as the
// checkout.

const (
	// textInFolder has the folder, its repository and an error there.
	textInFolder = "In %s (%s): %w"
	textKept     = "Show the user: Your work in %s is kept with work item %d, in %s."
)

// memberFolder is one of those folders.
type memberFolder struct {
	state *membersession.ChangeFolder
	place checkout.Place
	// pusher pushes its branch, nil for a run that does not.
	pusher memberPusher
	// now is the commit that done works with, see [memberWork.folderHeads] and
	// [memberStart.mergeBases].
	now string
}

func (f *memberFolder) ref() string { return f.state.Repository.Ref }

func (f *memberFolder) shown() string { return preparation.ShownPath(f.state.Repository.Dir) }

// in is err as one of the folder, nil for none.
func (f *memberFolder) in(err error) error {
	if err == nil {
		return nil
	}
	return ofFolder(f.state.Repository.Dir, f.state.Repository.Path, err)
}

// ofFolder is err as one of the folder dir with the clone of repository.
func ofFolder(dir, repository string, err error) error {
	return fmt.Errorf(textInFolder, preparation.ShownPath(dir), preparation.ShownPath(repository), err)
}

// checkOutFolders brings the folder of each change request of at to its branch, as
// [memberStart.switchTo] brings the checkout to its own. A clone that is there goes on, with the
// work in it.
func (s *memberStart) checkOutFolders(ctx context.Context, at preparation.Target) error {
	at.Listed = slices.DeleteFunc(slices.Clone(at.Listed), func(l preparation.Listed) bool { return l.Dir == "." })
	if s.branch == nil || len(at.Listed) == 0 {
		return nil
	}
	if s.state.Foreign {
		return preparation.ErrMemberFolders
	}
	job.Step(ctx, stepReads)
	from, err := s.remote(at)
	if err != nil {
		return err
	}
	at.Branch = s.branch
	for _, l := range at.Listed {
		f, err := s.checkOutFolder(ctx, from, at, l)
		if errors.Is(err, preparation.ErrMemberFolders) || errors.As(err, new(*harnessError)) {
			return err
		}
		if err == nil {
			err = preparation.AuthorAsMember(ctx, s.place, f.place)
		}
		if err != nil {
			return ofFolder(l.Dir, l.Path, err)
		}
		s.folders = append(s.folders, f)
		s.branch.Repositories = append(s.branch.Repositories, f.state.Repository)
		s.noteFolder(f)
	}
	return nil
}

// keptWork has a line for each clone of another work item with work that is not pushed, once, when
// the take moved them.
func (s *memberStart) keptWork(ctx context.Context) (lines []string) {
	kept := s.state.Kept
	if kept == nil {
		return nil
	}
	s.state.Kept = nil
	clones, _ := os.ReadDir(filepath.Join(s.place.Root, filepath.FromSlash(kept.Folder)))
	for _, clone := range clones {
		dir := path.Join(kept.Folder, clone.Name())
		if repository, work, err := preparation.FolderWork(ctx, s.place.Root, dir); err == nil && work {
			lines = append(lines, fmt.Sprintf(textKept, preparation.ShownPath(repository), kept.WorkItem, preparation.ShownPath(dir)))
		}
	}
	return lines
}

// checkOutFolder is [memberStart.checkOutFolders] for l.
func (s *memberStart) checkOutFolder(ctx context.Context, from preparation.MemberRemote, at preparation.Target, l preparation.Listed) (*memberFolder, error) {
	place, err := preparation.MemberFolder(s.place.Root, l.Dir)
	there := !errors.Is(err, fs.ErrNotExist)
	if there && err != nil {
		return nil, err
	}
	i := slices.IndexFunc(s.state.Folders, func(c *membersession.ChangeFolder) bool { return c.Repository.Dir == l.Dir })
	if there && i >= 0 && s.state.Folders[i].Repository.Ref == l.WritePath {
		f := &memberFolder{state: s.state.Folders[i], place: place}
		start := f.state.Repository.Commit
		head, goesOn := preparation.MemberCheckoutAt(ctx, place, place.Root, l.WritePath, start)
		again := false
		if goesOn {
			if again, err = s.switchesAgain(ctx, place, f.state.Repository, head, f.state.Push, s.files); err != nil {
				return nil, err
			}
		}
		if goesOn && !again {
			if s.state.Step != membersession.StepReady {
				f.startAt(ctx)
			}
			return f, nil
		}
		if !goesOn && preparation.MemberBranchHas(ctx, place, place.Root, l.WritePath, start) {
			return nil, fmt.Errorf(textSwitchBack, shellQuote(preparation.ShownPath(l.WritePath)))
		}
	}
	if there {
		if err := committed(place); err != nil {
			return nil, err
		}
	}
	r, base, note, err := preparation.FolderAsMember(ctx, s.place.Root, from, s.Dir(), at, l, func() (bool, error) { return s.sessionPushes(ctx, s.files) })
	if err != nil {
		return nil, err
	}
	if place, err = preparation.MemberFolder(s.place.Root, l.Dir); err != nil {
		return nil, err
	}
	c := &membersession.ChangeFolder{Repository: r, Base: base, Checked: checkedStart(r, base), First: r.Start, Note: note}
	if i < 0 {
		s.state.Folders = append(s.state.Folders, c)
	} else {
		if old := s.state.Folders[i]; old.Repository.Ref == r.Ref {
			c.Checked, c.Push, c.Suite, c.First = cmp.Or(old.Checked, c.Checked), old.Push, old.Suite, old.First
		}
		s.state.Folders[i] = c
	}
	// The merges of the base come again, see [memberStart.bringInBase].
	s.state.Step, s.state.Done, s.state.Checkout.Merged = membersession.StepFolder, membersession.Done{}, false
	return &memberFolder{state: c, place: place}, s.save(membersession.StepFolder)
}

// startAt makes the commit at HEAD the one that the session starts at.
func (f *memberFolder) startAt(ctx context.Context) {
	r := &f.state.Repository
	if head, there := preparation.MemberCheckoutAt(ctx, f.place, f.place.Root, r.Ref, r.Commit); there {
		r.Commit = head
	}
}

// noteFolder puts what the state has of f into the branch of the run, where a run on a machine has
// it.
func (s *memberStart) noteFolder(f *memberFolder) {
	for i, r := range s.branch.Repositories {
		if r.Dir == f.state.Repository.Dir {
			s.branch.Repositories[i] = f.state.Repository.InMember(f.state.Base, openMergeStart(f.state.Push))
		}
	}
}

// folderPushers sets the push of each folder, see [memberPusherOf].
func (s *memberStart) folderPushers() error {
	if len(s.folders) == 0 {
		return nil
	}
	at := s.code.fetchTarget()
	from, err := s.remote(at)
	if err != nil {
		return err
	}
	for _, f := range s.folders {
		p := &workPush{s: s, saved: &f.state.Push}
		p.memberPush = memberPush{
			start: &f.state.Repository, last: &f.state.Head, meets: &f.state.Base,
			place: f.place, from: from.Of(f.state.Repository.Path), dir: f.place.Root, cache: s.Dir(), system: at.System, repository: f.state.Repository,
			branch: s.branch, held: s.baseHeld(), resolves: s.code.workflow == workflowConflicts, state: f.state.Push, save: p.savePush, send: p.sendPushed,
		}
		f.pusher = p
	}
	return nil
}

// mergeBases checks the commits of the checkout and of each folder, and merges into them those that
// someone pushed to the branch, then the base. head is the commit of the checkout, "" for the one
// that it has, and the result is the one after it.
func (s *memberStart) mergeBases(ctx context.Context, head string) (merged string, err error) {
	job.Step(ctx, stepMergeBase)
	if merged, err = s.pusher.merge(ctx, head); err != nil {
		return "", err
	}
	for _, f := range s.folders {
		if f.now, err = f.pusher.merge(ctx, f.now); err != nil {
			return "", f.in(err)
		}
		s.noteFolder(f)
	}
	s.state.Checkout.Base = s.branch.Base
	if err := s.folder.Save(s.state); err != nil {
		return "", stateFailed(err)
	}
	return merged, nil
}

// pushMerged pushes the commit head of the checkout and that of each folder, which mergeBases left and
// whose tests passed.
func (s *memberStart) pushMerged(ctx context.Context, head string) error {
	for _, f := range s.folders {
		if err := s.stillRuns(ctx); err != nil {
			return err
		}
		if _, err := f.pusher.push(ctx, f.now, true); err != nil {
			return f.in(err)
		}
	}
	if err := s.stillRuns(ctx); err != nil {
		return err
	}
	_, err := s.pusher.push(ctx, head, true)
	return err
}

// readFolders reads the commands and the extensions of the harness of each folder, as
// [codeRun.readFolderExtensions] does in the first session of a run on a machine.
func (s *memberStart) readFolders(ctx context.Context) error {
	if len(s.folders) == 0 {
		return nil
	}
	first := &preparation.WorkBranch{}
	for _, f := range s.folders {
		r := f.state.Repository
		r.Commit = f.state.First
		first.Repositories = append(first.Repositories, r)
	}
	s.code.byMember = true
	return s.code.readFolderExtensions(ctx, first, s.place.Root)
}

// openFolderMerges opens the merge of each folder whose last merge found conflicts.
func (s *memberStart) openFolderMerges(ctx context.Context) error {
	for _, f := range s.folders {
		if _, err := f.pusher.openMerge(ctx); err != nil {
			return f.in(err)
		}
		s.noteFolder(f)
	}
	return nil
}

// commitFolders commits what the agent left in each folder.
func (w *memberWork) commitFolders(ctx context.Context) error {
	for _, f := range w.folders {
		if err := f.pusher.commitLeft(ctx, int64(w.code.runNumber)); err != nil {
			return &fixError{f.in(err)}
		}
	}
	return nil
}

// head is the commit of the folder, see [headSince].
func (f *memberFolder) head(ctx context.Context, pushes bool) (string, error) {
	head, err := headSince(ctx, f.place, f.place.Root, f.ref(), f.state.Repository.Commit, pushes)
	if err != nil {
		return "", &fixError{f.in(err)}
	}
	return head, nil
}

// folderHeads sets the commit that done works with in each folder.
func (w *memberWork) folderHeads(ctx context.Context) (err error) {
	if !w.code.writes() || w.review != nil {
		return nil
	}
	for _, f := range w.folders {
		if f.now, err = f.head(ctx, canPush(w.code, w.level, w.branch)); err != nil {
			return err
		}
	}
	return nil
}

// pushed is the commit that the last session ended at in the folder, not one that the folder has
// since.
func (f *memberFolder) pushed() string {
	return cmp.Or(f.state.Push.Head, f.state.Repository.Start)
}

// pushedBranch is the branch of the run with the checkout at commit and each folder at
// [memberFolder.pushed].
func (w *memberWork) pushedBranch(commit string) *preparation.WorkBranch {
	b := *w.branch
	b.Repositories = slices.Clone(b.Repositories)
	b.Repositories[0].Commit = commit
	for i, r := range b.Repositories {
		for _, f := range w.folders {
			if f.state.Repository.Dir == r.Dir {
				b.Repositories[i].Commit = f.pushed()
			}
		}
	}
	return &b
}

// addFolders adds each folder to what the full suites have of the checkout, by its path: the last
// commit that needs no suite, the merge of the base in a session with no commit, and the commit to
// push.
func (w *memberWork) addFolders(ctx context.Context, heads, merges, commits map[string]string) {
	for _, f := range w.folders {
		dir := f.state.Repository.Dir
		heads[dir], commits[dir] = f.state.Checked, f.now
		if m := f.state.Push.Merged; m == f.now && f.state.Head == f.state.Repository.Commit && !hasOwn(ctx, f.place, f.state.Repository, f.state.Push) {
			merges[dir] = m
		}
	}
}

// pushOfFolders pushes each folder, and returns the line of each push.
func (w *memberWork) pushOfFolders(ctx context.Context) (lines []string, err error) {
	for _, f := range w.folders {
		if err := w.stillRuns(ctx); err != nil {
			return nil, err
		}
		pushed, err := f.pusher.push(ctx, f.now, w.ranOn(f.state.Repository.Name, f.now))
		if err != nil {
			return nil, ofPush(err, f, lines)
		}
		if last := f.state.Pushed; last != nil && last.Commit == pushed.Commit && pushed.Text == "" {
			pushed.Text = last.Text
		}
		f.state.Pushed = &pushed
		if err := w.folder.Save(w.state); err != nil {
			return nil, &fixError{stateFailed(err)}
		}
		if pushed.Text != "" {
			lines = append(lines, pushed.Text)
		}
	}
	return lines, nil
}

// since is a commit of the checkout or a folder that is there since the push, as a text shows it,
// "" for none.
func (w *memberWork) since(ctx context.Context) (string, error) {
	head, err := w.head(ctx)
	if err != nil {
		return "", err
	}
	if head != w.state.Done.Pushed.Commit {
		return shownCommitID(head), nil
	}
	for _, f := range w.folders {
		if f.state.Pushed == nil {
			continue
		}
		head, err := f.head(ctx, canPush(w.code, w.level, w.branch))
		if err != nil {
			return "", err
		}
		if head != f.state.Pushed.Commit {
			return shownCommitID(head) + " in " + f.shown(), nil
		}
	}
	return "", nil
}

// folderFacts is what the request for the next session has of each folder, as [folderFacts] has it
// on a machine, after a session that pushes or not.
func (w *memberWork) folderFacts(pushes bool) []contracts.NextSessionChangeRequest {
	var out []contracts.NextSessionChangeRequest
	for _, f := range w.folders {
		facts := contracts.NextSessionChangeRequest{Name: f.state.Repository.Name, DraftVersion: draftVersion(f.state.Repository, f.state.Push, f.state.Head)}
		if f.pusher != nil {
			facts.Base, facts.BaseVersion = f.pusher.base(pushes, !w.state.Asked)
		}
		out = append(out, facts)
	}
	return out
}

// told notes that a request with the merges got its answer.
func (s *memberStart) told() {
	if s.pusher != nil {
		s.pusher.told()
	}
	for _, f := range s.folders {
		if f.pusher != nil {
			f.pusher.told()
		}
	}
}

// mergeIsLocal reports whether the checkout or a folder has a merge of the base that is not pushed,
// and conflicts whether the base of one conflicts.
func (s *memberStart) mergeIsLocal() (local, conflicts bool) {
	pushes := []membersession.Push{s.state.Push}
	for _, f := range s.folders {
		pushes = append(pushes, f.state.Push)
	}
	for _, p := range pushes {
		local, conflicts = local || p.Merge == membersession.MergeLocal, conflicts || p.Conflict != ""
	}
	return local, conflicts
}

// pushedBases is the branch of the run with the base of each repository as the server has it: with
// none for one whose merge of the base is not pushed.
func (s *memberStart) pushedBases() *preparation.WorkBranch {
	if s.branch == nil {
		return nil
	}
	b := *s.branch
	b.Repositories = slices.Clone(b.Repositories)
	if s.state.Push.Merge == membersession.MergeLocal {
		b.Base = nil
	}
	for i, r := range b.Repositories {
		for _, f := range s.folders {
			if f.state.Repository.Dir == r.Dir && f.state.Push.Merge == membersession.MergeLocal {
				b.Repositories[i] = r.InMember(nil, "")
			}
		}
	}
	return &b
}
