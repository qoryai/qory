package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/integration"
	"github.com/qoryai/qory/internal/reportfile"
	"github.com/qoryai/qory/internal/reviewcopy"
)

// Agent files are the project files of the runtime, see [render.CommandGuard.ProjectPaths],
// such as .claude/settings.json, .mcp.json and CLAUDE.md. Only Claude Code lists them. A
// change that adds, changes or removes one does not stop a review join:
// qory raises one finding for each such file, with the severity needs-approval, which a
// member accepts when they approve the stage. The session that writes does not get these
// findings, and a run posts no reply to one and no close of one (see [memberApproves]).
// On Claude Code, a review session loads none of these files from the change, by its docs read at
// 2.1.332; its changelog has fixes in this area up to 2.1.314, and qory checks no version:
//   - A review session reads the copy through permissions.additionalDirectories, which
//     grants file access and loads none of the folder's configuration:
//     https://code.claude.com/docs/en/permissions#additional-directories-grant-file-access-not-configuration,
//     https://code.claude.com/docs/en/skills#load-skills-from-a-directory-outside-the-project,
//     https://code.claude.com/docs/en/large-codebases.
//   - Every dispatched session, so also a Verify session in its checkout, starts with
//     --setting-sources user (see [render.Dispatcher.DispatchedArgs]), so no project
//     settings with their hooks, .mcp.json, CLAUDE.md, rules, skills, commands or agents
//     load: https://code.claude.com/docs/en/permissions#what-runs-before-you-trust-a-folder,
//     https://code.claude.com/docs/en/debug-your-config,
//     https://code.claude.com/docs/en/memory#set-up-rules, and the SDK's settingSources,
//     which the docs present as the same setting as the flag:
//     https://code.claude.com/docs/en/agent-sdk/claude-code-features.
//
// The docs read state nothing about AGENTS.md, which a Verify session's checkout holds, or
// about a .mcp.json in an added folder; the session loads MCP servers only from
// --mcp-config, with --strict-mcp-config.

// memberApproves reports whether a member, not a session, resolves f: a finding of the
// check agent-files, or any finding with the severity needs-approval. open-findings.json of
// the session that writes leaves it out, and a run posts no reply to it and no close of
// it, which Qory Apiary refuses with the whole batch.
func memberApproves(f contracts.Finding) bool {
	return f.Severity == severityNeedsApproval || f.Source.Kind == sourceCheck && f.Source.Name == agentFilesCheck
}

// agentFilesCheck is the name of the check that raises the finding of an agent file: the
// name of the finding's source and the by of its events.
const agentFilesCheck = "agent-files"

// severityNeedsApproval is the severity of the finding of an agent file: a member accepts
// it when they approve the stage. It does not keep a verdict passed from passing.
const severityNeedsApproval = "needs-approval"

// The marks of an agent file's key, see [agentFileKey], for a path that the commit does not
// have as a regular file.
const (
	markRemoved   = "deleted"
	markLink      = "link-"
	markSubmodule = "submodule-"
	markPathHash  = "sha256-path-"
	// maxKeyPath is the most bytes of the path in a key; a longer path is written as
	// [markPathHash] and the SHA-256 of the path, so the key fits in a proof of 4,000
	// characters.
	maxKeyPath = 3000
	// maxPlaceFile is the most characters of place.file, by the run contract.
	maxPlaceFile = 300
)

// agentFile is an agent file that a reviewed change adds, changes or removes: its path, from
// the root of the checkout with forward slashes, whether the commit has no file there, and
// the key of its finding.
type agentFile struct {
	path    string
	removed bool
	key     string
	// repository is the further repository that has the file, "" for the run's
	// repository. The path of such a file starts with the repository's folder in the
	// checkout, so its key differs from the key of each file of another repository.
	repository string
}

// agentFileKey is the key of the finding of the agent file at path whose content is mark:
// agent-file:<path>:<mark>. The mark is the SHA-256 of the file's bytes in lower-case hex
// for a regular file, link-<object id> for a link and submodule-<commit> for a submodule,
// both as the commit's file list has them, and deleted for a path that the commit does not
// have. The path is as it is when it is valid UTF-8 of printable characters and does not
// start with ", and quoted as Go quotes it otherwise; a path longer than [maxKeyPath] bytes
// in that form is sha256-path-<SHA-256 of the path>. No two files or contents get one key:
// a mark has no colon, and a quoted path always starts with ".
func agentFileKey(path, mark string) string {
	shown := path
	if !plainPath(path) {
		shown = strconv.Quote(path)
	}
	if len(shown) > maxKeyPath {
		sum := sha256.Sum256([]byte(path))
		shown = markPathHash + hex.EncodeToString(sum[:])
	}
	return "agent-file:" + shown + ":" + mark
}

// plainPath reports whether path is valid UTF-8 of printable characters that does not start
// with ".
func plainPath(path string) bool {
	if !utf8.ValidString(path) || strings.HasPrefix(path, `"`) {
		return false
	}
	for _, r := range path {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// placeFile is path as place.file has it: as it is when it is plain (see [plainPath]) and
// has at most [maxPlaceFile] characters, else quoted as Go quotes it and cut there.
func placeFile(path string) string {
	if plainPath(path) && utf8.RuneCountInString(path) <= maxPlaceFile {
		return path
	}
	return cut(strconv.Quote(path), maxPlaceFile)
}

// agentFilesOf is the agent files of changed, the paths that [reviewcopy.Folder.Changed]
// listed, with their keys: dir is the copy's folder of the commit, and left the paths that
// the copy left out. A path that is a regular file in dir is hashed, one in left gets the
// mark of its mode, and any other path is removed. A file that qory cannot read stops the
// review.
func agentFilesOf(dir string, changed []string, left []reviewcopy.Entry) ([]agentFile, error) {
	return agentFilesIn(dir, "", "", changed, left)
}

// agentFilesIn is [agentFilesOf] for the copy of a further repository: repository is its
// name and folder its folder in the checkout, with forward slashes, which each path
// starts with. Both are "" for the run's repository.
func agentFilesIn(dir, repository, folder string, changed []string, left []reviewcopy.Entry) ([]agentFile, error) {
	in := func(p string) string {
		if folder == "" {
			return p
		}
		return folder + "/" + p
	}
	leftOut := make(map[string]reviewcopy.Entry, len(left))
	for _, e := range left {
		leftOut[e.Path] = e
	}
	files := make([]agentFile, 0, len(changed))
	for _, p := range changed {
		if e, ok := leftOut[p]; ok {
			mark := markSubmodule + e.ID
			if e.Mode == "120000" {
				mark = markLink + e.ID
			}
			files = append(files, agentFile{path: in(p), key: agentFileKey(in(p), mark), repository: repository})
			continue
		}
		sum, found, err := fileSHA256(dir, p)
		if err != nil {
			return nil, reviewStop(fmt.Sprintf("Start the stage again from the work item in Qory Apiary: qory could not read %s in the copy of the commit, so the review did not start",
				strconv.Quote(integration.PrintableWithin(in(p), maxShownProjectPath))), shownError(err))
		}
		if !found {
			files = append(files, agentFile{path: in(p), removed: true, key: agentFileKey(in(p), markRemoved), repository: repository})
			continue
		}
		files = append(files, agentFile{path: in(p), key: agentFileKey(in(p), sum), repository: repository})
	}
	return files, nil
}

// fileSHA256 is the SHA-256 of the regular file at rel, with forward slashes, below dir, in
// lower-case hex, read with no link followed. found is false when no file is at rel, also
// when a folder above it is a file, and when rel is a folder: the change replaced the file
// or link at rel by a folder, and the files in that folder are paths of the change too.
func fileSHA256(dir, rel string) (sum string, found bool, err error) {
	f, err := reportfile.Open(dir, filepath.FromSlash(rel))
	var bad *reportfile.Error
	switch {
	case errors.As(err, &bad) && (bad.Cause == reportfile.Missing || bad.Cause == reportfile.NotRegular ||
		bad.Cause == reportfile.Unreadable && errors.Is(bad.Err, syscall.ENOTDIR)):
		return "", false, nil
	case errors.As(err, &bad):
		return "", false, errors.New("the file " + bad.What())
	case err != nil:
		return "", false, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", false, err
	}
	return hex.EncodeToString(h.Sum(nil)), true, nil
}

// agentFileEvents are the raises for files: one needs-approval finding of the check
// agent-files on the target and the stage for each file that no finding of found has,
// in the order of files. A finding has the file when it is on the target, its source is
// that check and its proof is the file's key, in any stage and state: the same content
// raises no second finding, also after a person accepted the first, and a changed content
// has a new key and a new finding. A key that qory's mask changes never matches, so its
// file is raised again in each round. baseRead is false when qory could not read the
// project base, and each agent file of the commit counts as changed.
func (w where) agentFileEvents(r *refs, found contracts.Findings, files []agentFile, baseRead bool) ([]contracts.FindingsPostEvent, error) {
	if err := found.Check(); err != nil {
		return nil, err
	}
	var events []contracts.FindingsPostEvent
	for _, file := range files {
		if w.hasAgentFile(found, file.key) {
			continue
		}
		t := agentFileText(file, baseRead)
		events = append(events, w.raiseOf(r, agentFilesCheck, sourceCheck, agentFilesCheck, severityNeedsApproval,
			contracts.FindingPlace{Quote: t.point, File: placeFile(file.path)}, t.point, t.problem, t.fix, file.key))
	}
	return events, nil
}

// hasAgentFile reports whether found has the finding of the agent file whose key is key on
// the target, see [where.agentFileEvents].
func (w where) hasAgentFile(found contracts.Findings, key string) bool {
	if maskText(key) != key {
		return false
	}
	for _, f := range found.Findings {
		if f.Source.Kind == sourceCheck && f.Source.Name == agentFilesCheck && f.Proof == key && sameTarget(f.Target, w.target) {
			return true
		}
	}
	return false
}

// agentFileText is the point, the problem and the fix of the finding of file, for the
// member who approves the stage. The path is quoted, cut at [maxShownProjectPath]
// characters, with each character that is not printable as ?.
func agentFileText(file agentFile, baseRead bool) checkText {
	shown := strconv.Quote(integration.PrintableWithin(file.path, maxShownProjectPath))
	why := "The change adds or changes " + shown + "."
	switch {
	case !baseRead:
		why = "qory could not read the base of the change, so it counts " + shown + " in the commit as changed."
	case file.removed:
		why = "The change removes " + shown + "."
	}
	if file.repository != "" {
		why += " The file is in the repository " + strconv.Quote(integration.PrintableWithin(file.repository, maxShownProjectPath)) + ", which the reviewers also read."
	}
	return checkText{
		point: "Check the change to " + shown + " before you approve: a file at this path sets what an agent may do in the repository, and the review did not judge it.",
		problem: why + " A file at this path sets the settings, hooks, tools or instructions of an agent that works in the repository." +
			" The reviewers do not judge such a file, so a member approves each change to it.",
		fix: "Read the change to " + shown + " and check what it lets an agent run, read or send." +
			" If you agree with it, approve the stage, which accepts this finding. If you do not, request changes.",
	}
}

// postAgentFiles posts the raises for files, see [where.agentFileEvents], before the
// session starts, under an occasion of their own, so a session that records its verdict
// and leaves no report still has them. A review join sends the bases as its round does; a
// review after Verify sends none, as its round does. A run that posts no findings stops the
// review, since no member could approve the files.
func (p *reviewJoinPlan) postAgentFiles(ctx context.Context, files []agentFile) error {
	if len(files) == 0 {
		return nil
	}
	if p.findings == nil {
		return agentFilesNoFindings(files)
	}
	const what = "the review did not start"
	f := p.findings
	w := where{f.target, p.stageSlug}
	_, _, err := f.poster.round(ctx, f.occasion(), what, func(found contracts.Findings) ([]contracts.FindingBase, []contracts.FindingsPostEvent, error) {
		events, err := w.agentFileEvents(&refs{}, found, files, p.projectBase != "")
		if err != nil {
			return nil, nil, reviewStop("The findings of the work item do not pass qory's checks, so the review did not start", shownError(err))
		}
		if p.verify || len(events) == 0 {
			return nil, events, nil
		}
		return f.bases(found, p.base), events, nil
	})
	return err
}

// agentFilesNoFindings is the stop of a review whose change touches files, in a run that
// posts no findings: line 1 is the fix, and line 2 has the paths as [shownProjectFiles]
// shows them.
func agentFilesNoFindings(files []agentFile) error {
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.path
	}
	return errors.New("Move the change to agent files out of the reviewed change in the Build session\n" +
		"  The review did not start: a member approves the change to " + shownProjectFiles(paths) +
		" through a finding, and this run posts no findings. The run code is used: start the stage again from the work item in Qory Apiary.")
}
