package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/reviewcopy"
	"github.com/qoryai/qory/internal/runcopy"
	"github.com/qoryai/qory/internal/stepclone"
)

// putBackName is the file of the step results that lists, for the review after Verify,
// what the change does to the check folders: <step results>/second/put-back.json.
const putBackName = "put-back.json"

// putBackFile is put-back.json: one entry for each entry of put_back.base of the step
// manifest, in its order.
type putBackFile struct {
	Repositories []putBackRepository `json:"repositories"`
}

// putBackRepository is one repository of [putBackFile]. Repository and ReviewCopy are
// left out for the run's repository, whose copy is qory.review_session.commit_folder.
// ReviewCopy is the folder of the read-only copy of a further repository at Commit, as the
// review session sees it. A change request folder has its name as Repository and no
// ReviewCopy: its copy is its commit_folder in qory.review_session.repositories. Base and
// Commit are full commit ids, and the folders are paths from the repository's top folder,
// "." for the top folder itself.
type putBackRepository struct {
	Repository   string           `json:"repository,omitempty"`
	Base         string           `json:"base"`
	Commit       string           `json:"commit"`
	ReviewCopy   string           `json:"review_copy,omitempty"`
	CheckFolders []string         `json:"check_folders"`
	FoldersAbove []string         `json:"folders_above"`
	Files        []putBackListing `json:"files"`
}

// putBackListing is one file of a [putBackRepository], see [stepclone.ListedFile]. Status
// is A, M, D or T, and Where is check or above. Unread and TreeConfig are left out unless
// they are true.
type putBackListing struct {
	Path       string `json:"path"`
	Status     string `json:"status"`
	Where      string `json:"where"`
	Binary     bool   `json:"binary"`
	PutBack    bool   `json:"put_back"`
	Unread     bool   `json:"unread,omitempty"`
	TreeConfig bool   `json:"tree_config,omitempty"`
}

// furtherCopy is the copy of a further repository of put_back.base that the review after
// Verify reads: index is the repository's index in the repositories of the steps, base its
// put_back.base commit, and folder the copy's folder.
type furtherCopy struct {
	index  int
	base   string
	folder reviewcopy.Folder
}

// textPutBackList is the stop of a review after Verify whose list of changed check files
// qory could not make or write, with the cause.
const textPutBackList = "Start the stage again from the work item in Qory Apiary.\n" +
	"  qory could not list the changed check files for the reviewers, so the review did not start: %s" + codeUsed

// textPutBackReturn is [textPutBackList] of a run whose checks failed before session 1, see
// [findingsRun.returnFailed].
const textPutBackReturn = "Start the stage again from the work item in Qory Apiary.\n" +
	"  qory could not list the changed check files, so the work item was not returned: %s" + codeUsed

// textPutBackCommit is the stop of a review after Verify that reads another commit than
// the steps before session 1 ran on.
const textPutBackCommit = "Start the stage again from the work item in Qory Apiary.\n" +
	"  The steps before session 1 ran on commit %s, and the review reads %s, so the review did not start" + codeUsed

// putBackStop is text, [textPutBackList] or [textPutBackReturn], for err, with each line of
// err on one line.
func putBackStop(text string, err error) error { return putBackStopFor(text, err.Error(), err) }

// putBackListStop is [putBackStop] for an error of [putBackFileOf]: the first line of one of
// [stepclone.PutBackList] is a fix. Line 1 of the stop has the fix already, so the cause is
// the lines after it.
func putBackListStop(text string, err error) error {
	cause := err.Error()
	if _, rest, ok := strings.Cut(cause, "\n"); ok && strings.TrimSpace(rest) != "" {
		cause = rest
	}
	return putBackStopFor(text, cause, err)
}

// putBackStopFor is text with cause on one line, as [shownError] shows it, and err as its
// cause.
func putBackStopFor(text, cause string, err error) error {
	cause = shownError(errors.New(strings.Join(strings.Fields(cause), " ")))
	return withCause(fmt.Errorf(text, strings.TrimSuffix(cause, ".")), err)
}

// stepsPutBack is the put_back of the manifest of the steps of p, false for none.
func (p *reviewJoinPlan) stepsPutBack() bool {
	return p.steps != nil && p.steps.manifest != nil && p.steps.manifest.PutBack != nil
}

// planFurtherCopies makes the folder of the copy of each further repository of
// put_back.base, beside the folder of the run's repository's copy in under, named by the
// session's number and the repository's index. A base entry of a repository that the steps
// do not have gets none: [stepclone.PutBackList] stops the review for it. Nor does a change
// request folder, whose copy the review makes anyway, see [reviewJoinPlan.copyListed].
func (p *reviewJoinPlan) planFurtherCopies(under string, number int) error {
	if !p.stepsPutBack() {
		return nil
	}
	repos := p.steps.repos
	for _, b := range p.steps.manifest.PutBack.Base {
		i := slices.IndexFunc(repos, func(r stepclone.Repository) bool {
			return b.Repository == "" && r.Dir == "." || b.Repository != "" && r.Name == b.Repository
		})
		if i < 0 || repos[i].Dir == "." || p.listedAt(repos[i].Dir) >= 0 ||
			slices.ContainsFunc(p.further, func(f furtherCopy) bool { return f.index == i }) {
			continue
		}
		folder, err := reviewcopy.New(filepath.Join(under, "review-copy-"+strconv.Itoa(number)+"-"+strconv.Itoa(i)))
		if err != nil {
			return reviewCopyStop(err)
		}
		p.further = append(p.further, furtherCopy{index: i, base: b.Commit, folder: folder})
	}
	return nil
}

// readPlaces are the folders that the review session reads beside the copy of the run's
// repository, the inputs and the reports: the step results and the copy of each further
// repository.
func (p *reviewJoinPlan) readPlaces() []string {
	var out []string
	if p.stepResults != "" {
		out = append(out, p.stepResults)
	}
	for _, f := range p.further {
		out = append(out, f.folder.Commit())
	}
	for _, l := range p.listed {
		out = append(out, l.copy.Commit())
	}
	return out
}

// listedAt is the index in p.listed of the change request folder at dir, -1 for none.
func (p *reviewJoinPlan) listedAt(dir string) int {
	return slices.IndexFunc(p.listed, func(l listedReview) bool { return l.dir == dir })
}

// writePutBack makes the copy of each further repository of put_back.base, in a container
// as [reviewJoinPlan.makeCopy] makes the copy of the run's repository, from the private
// git source that the steps were cloned from, and writes put-back.json to the folder
// second of the step results, see [putBackFile]. Everything comes from the objects of the
// commits: nothing of a checkout is read. A manifest with no put_back has no folder
// second, and no file is written. Every error stops the review before it starts.
//
// A change request folder of put_back.base has the copy that [reviewJoinPlan.copyListed]
// makes, its commit_folder, which must be of the commit that the steps ran on.
func (p *reviewJoinPlan) writePutBack(ctx context.Context, run openedRun, spec *runSpec, out io.Writer) error {
	if !p.stepsPutBack() {
		return nil
	}
	repos := p.steps.repos
	for _, r := range repos {
		if r.Dir == "." && r.Commit != p.commit {
			return fmt.Errorf(textPutBackCommit, r.Commit, p.commit)
		}
		if at := p.listedAt(r.Dir); r.Dir != "." && at >= 0 && r.Commit != p.listed[at].commit {
			return fmt.Errorf(textPutBackCommit, r.Commit, p.listed[at].commit)
		}
	}
	for _, f := range p.further {
		r := repos[f.index]
		s, err := f.folder.Session(r.Source, r.Commit, f.base)
		if err != nil {
			return reviewCopyStop(err)
		}
		left, err := copyInContainer(ctx, run, spec, s, r.Source, f.folder, "-"+strconv.Itoa(f.index), out)
		if err != nil {
			return err
		}
		if len(left) > 0 {
			fmt.Fprintf(out, "the copy of %s for the reviewers leaves out %s of the commit\n", strconv.Quote(r.Name), linksLeftOut(len(left)))
		}
	}
	file, err := putBackFileOf(ctx, p.steps, func(i int) (string, error) {
		if at := slices.IndexFunc(p.further, func(f furtherCopy) bool { return f.index == i }); at >= 0 {
			return p.further[at].folder.Commit(), nil
		}
		if p.listedAt(repos[i].Dir) < 0 {
			return "", fmt.Errorf("the repository %s has no copy", strconv.Quote(repos[i].Name))
		}
		return "", nil
	})
	if err != nil {
		return putBackListStop(textPutBackList, err)
	}
	if err := writePutBackFile(filepath.Join(p.stepResults, passSecond), file); err != nil {
		return putBackStop(textPutBackList, err)
	}
	return nil
}

// putBackFileOf is put-back.json of the steps, whose manifest has a put_back, from the
// objects of the commits. copyOf is the review_copy of the repository at an index of
// steps.repos other than the run's, "" for none.
func putBackFileOf(ctx context.Context, steps *stepsPlan, copyOf func(i int) (string, error)) (putBackFile, error) {
	repos := steps.repos
	listed, err := stepclone.PutBackList(ctx, steps.manifest, repos)
	if err != nil {
		return putBackFile{}, err
	}
	file := putBackFile{Repositories: []putBackRepository{}}
	for _, l := range listed {
		r := putBackRepository{Base: l.Base, Commit: l.Commit, CheckFolders: l.CheckFolders, FoldersAbove: l.FoldersAbove, Files: []putBackListing{}}
		if repos[l.Index].Dir != "." {
			r.Repository = repos[l.Index].Name
			if r.ReviewCopy, err = copyOf(l.Index); err != nil {
				return putBackFile{}, err
			}
		}
		for _, f := range l.Files {
			where := "above"
			if f.Check {
				where = "check"
			}
			r.Files = append(r.Files, putBackListing{Path: f.Path, Status: f.Status, Where: where, Binary: f.Binary,
				PutBack: f.PutBack, Unread: f.Unread, TreeConfig: f.TreeConfig})
		}
		file.Repositories = append(file.Repositories, r)
	}
	return file, nil
}

// writePutBackFile writes file as put-back.json into dir, the folder second of the step
// results, which is read-only: the folder is writable only while the file is written, as
// a new file of mode 0444 that replaces the file of an earlier review of the run, and is
// 0555 again when the call returns. No session of the run is going while it runs.
func writePutBackFile(dir string, file putBackFile) (err error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is no folder", strconv.Quote(dir))
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(file); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		return err
	}
	defer func() {
		if sealErr := os.Chmod(dir, 0o555); err == nil {
			err = sealErr
		}
	}()
	tmp, err := os.CreateTemp(dir, ".put-back-")
	if err != nil {
		return err
	}
	_, err = tmp.Write(buf.Bytes())
	if err == nil {
		err = tmp.Chmod(0o444)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(dir, putBackName))
	}
	if err != nil {
		if rmErr := os.Remove(tmp.Name()); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			err = errors.Join(err, rmErr)
		}
	}
	return err
}

// copyInContainer runs s, the copy session of folder, in a container of the run's image,
// with source, the git folder that it reads, read-only and the copy's folder writable,
// and no other bind, and returns the paths of the commit that the copy leaves out. name
// is added to the container's name. Its lines go to out. Each error is a [reviewStop], or
// ctx's error once ctx has ended.
func copyInContainer(ctx context.Context, run openedRun, spec *runSpec, s reviewcopy.Session, source string, folder reviewcopy.Folder, name string, out io.Writer) ([]reviewcopy.Entry, error) {
	c := gitContainerFor(run, spec, spec.RunID, runcopy.GitSession{Command: s.Command, Args: s.Args, Env: s.Env, Dir: s.Dir},
		[]wall.Mount{{Path: source, ReadOnly: true}, {Path: folder.Root()}}, out)
	c.Name = "qory-review-copy-" + spec.RunID + name
	limited, cancel := context.WithTimeout(ctx, runcopy.SessionMax)
	defer cancel()
	code, err := runGitContainer(limited, c)
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case limited.Err() != nil:
		return nil, reviewStop(fmt.Sprintf("The session that copies the commit passed its limit of %s, so the review did not start", runcopy.SessionMax), "")
	case err != nil:
		return nil, reviewStop("The container that copies the commit did not start, so the review did not start", shownError(err))
	}
	left, rerr := folder.Result()
	switch {
	case code != 0 && rerr != nil:
		return nil, reviewStop(fmt.Sprintf("The session that copies the commit exited with %d, so the review did not start", code), shownError(rerr))
	case code != 0:
		return nil, reviewStop(fmt.Sprintf("The session that copies the commit exited with %d, so the review did not start", code), "")
	case rerr != nil:
		return nil, reviewCopyStop(rerr)
	}
	return left, nil
}

// linksLeftOut is n, the count of links and submodules a copy leaves out, as a line
// prints it: "1 link or submodule", and "2 links and submodules".
func linksLeftOut(n int) string {
	if n == 1 {
		return "1 link or submodule"
	}
	return strconv.Itoa(n) + " links and submodules"
}
