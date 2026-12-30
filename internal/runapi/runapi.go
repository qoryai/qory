// Package runapi is the client of Qory Apiary's run API, which a run uses to read its
// work item and the work item's artifacts, and to push artifacts and its verdict.
//
// The client sends every request to the base URL http://run-api.qory.invalid/v1/runs/<run
// id>, the same value in the wall and on the host. The client has no key and sends no
// signature: the gateway adds the signature of its access key and forwards the request.
// The caller gives the base URL and the *http.Client that reaches the gateway: in the wall
// a client that uses HTTP_PROXY, on the host the one that Forager's run returns. This
// package reads no environment variable.
//
// A GET that cannot reach the gateway, as while it restarts, is sent again every
// [RetryInterval] for at most [RetryBound]: a refused, reset or lost connection before an
// answer. A GET that gets 503 `unavailable`, which the gateway sends after it held the
// request while Qory Apiary did not answer, is sent once more after [RetryInterval]. A GET
// that gets 429 is sent again after the answer's Retry-After, 1 second with none, as often
// as [ReadDeadline] allows. No other answer is retried. A GET has [ReadDeadline] from its
// start to the head of an answer, across every send; the body of a file is read past it.
// The client sends a POST once. A POST whose response was lost may have stored its version,
// so a caller reads [Client.Artifacts] before it sends the POST again.
//
// A client sends at most 5 requests at once and then one every [PaceInterval], and waits
// before a request that would be faster. The gateway takes 10 requests of a run at once
// and 10 a second, and answers 429 past that, so one client with many requests, as in a
// pull, stays below the limit. The wait counts toward no other time limit of a request,
// and ends when the caller's context does. A resend waits for its reason above alone.
package runapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/qoryai/qory/internal/sourcetext"
)

// MaxBody is the largest body of POST artifacts in bytes, once encoded: about 24 MiB of
// files in one version, whatever the size limit of the artifact type.
const MaxBody = 32 << 20

// maxVerdictBody is the largest body of POST verdict in bytes.
const maxVerdictBody = 64 << 10

// MaxFiles is the most files of one version in POST artifacts, whatever the maximum of the
// artifact type. The run API returns 400 past it, with no type or limit in the error.
const MaxFiles = 100

// The limits of what the client reads of a response other than a file. maxResponse is
// above the 768 KiB of a work item snapshot and leaves room for a long artifact index.
const (
	maxResponse      = 16 << 20
	maxErrorResponse = 64 << 10
)

// wireVersion is the `version` member of the run API's responses that this client reads.
const wireVersion = 1

// The verdicts of [Client.PushVerdict].
const (
	VerdictPassed           = "passed"
	VerdictChangesRequested = "changes-requested"
	VerdictEscalate         = "escalate"
)

// The actions of a [Point].
const (
	ActionAnswer   = "answer"
	ActionRunAgain = "run_again"
	ActionGoBack   = "go_back"
)

// RetryInterval is the wait before a GET is sent again, except after a 429, RetryBound the
// most time from the start of a GET to the last send while the gateway cannot be reached,
// and ReadDeadline the most time from the start of a GET to the head of an answer, across
// every send. A test sets them, so that it does not wait.
var (
	RetryInterval = 10 * time.Second
	RetryBound    = time.Minute
	ReadDeadline  = 150 * time.Second
)

// paceBurst is the most requests that a client sends with no wait between them.
const paceBurst = 5

// PaceInterval is the time that a client leaves for each request past the first
// [paceBurst]. A test sets it, so that it does not wait.
var PaceInterval = 100 * time.Millisecond

// Client sends a run's requests to the run API.
type Client struct {
	base string
	http *http.Client

	paceMu sync.Mutex
	// paced is when the requests so far have used up their time, [PaceInterval] each.
	paced time.Time
}

// New returns a client for baseURL, http://run-api.qory.invalid/v1/runs/<run id>, that
// sends its requests with client. A base URL with a trailing slash is the same URL. Its
// errors contain no user, password, query or fragment of baseURL.
func New(baseURL string, client *http.Client) (*Client, error) {
	if client == nil {
		return nil, errors.New("Pass an HTTP client to runapi.New. The client is nil.")
	}

	const fix = "Set the run API's base URL to http://run-api.qory.invalid/v1/runs/<run id>."

	u, err := url.Parse(baseURL)
	if err != nil {
		// No part of the error: it can contain the value, or a part of a password.
		return nil, errors.New(fix + " The value does not parse as a URL.")
	}

	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		strings.ContainsAny(baseURL, "?#") {
		shown := url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}

		return nil, fmt.Errorf("%s It needs http or https and no user, query or fragment. "+
			"The value without those is %q.", fix, shown.String())
	}

	return &Client{base: strings.TrimRight(baseURL, "/"), http: client}, nil
}

// pace waits until the client may send its next request, or until ctx ends.
func (c *Client) pace(ctx context.Context) {
	c.paceMu.Lock()

	now := time.Now()
	if c.paced.Before(now) {
		c.paced = now
	}

	wait := c.paced.Sub(now) - (paceBurst-1)*PaceInterval
	c.paced = c.paced.Add(PaceInterval)
	c.paceMu.Unlock()

	if wait > 0 {
		waitFor(ctx, wait)
	}
}

// waitFor waits for d, and returns false when ctx ends first.
func waitFor(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// ProcessTypes are the four artifact types that Qory Apiary reads itself to drive the
// process: questions, review-comments, verdict and proposal. A run cannot withdraw a name
// of these types.
var ProcessTypes = []string{"questions", "review-comments", "verdict", "proposal"}

// VersionRef is one version of an artifact.
type VersionRef struct {
	ID     string `json:"id,case:strict"`
	Number int    `json:"number,case:strict"`
}

// Snapshot is the work item as the run reads it. It has the members that qory acts on;
// Raw is the whole response, as the run API returned it.
type Snapshot struct {
	WorkItem struct {
		ID     string `json:"id,case:strict"`
		Number int    `json:"number,case:strict"`
		URL    string `json:"url,case:strict"`
		// TakeIn is the take in that the work item is in at the read: taking the work item
		// in again starts a new one, and the findings and bases of the run API are those
		// of it.
		TakeIn TakeIn `json:"take_in,case:strict"`
	} `json:"work_item,case:strict"`
	// Number is the run's number on the server, from 1, and 0 in a response with none.
	// Workflow and Round are nil for a run that has neither.
	Run struct {
		ID       string  `json:"id,case:strict"`
		Number   int     `json:"number,case:strict"`
		Workflow *string `json:"workflow,case:strict"`
		Round    *int    `json:"round,case:strict"`
		// CanReturn is whether the verdict changes-requested returns the work item from the
		// run's workflow; false in a response with none.
		CanReturn bool `json:"can_return,case:strict"`
	} `json:"run,case:strict"`
	// Name, Slug, Round, Rounds and State are nil for a work item that is in no stage.
	// Rounds is the round limit of the loop the work item is in, or of the stage's last
	// loop after the work item passes it. Otherwise it is nil, as in a stage with no loop.
	Stage struct {
		ID     *string `json:"id,case:strict"`
		Name   *string `json:"name,case:strict"`
		Slug   *string `json:"slug,case:strict"`
		Round  *int    `json:"round,case:strict"`
		Rounds *int    `json:"rounds,case:strict"`
		State  *string `json:"state,case:strict"`
	} `json:"stage,case:strict"`
	Inputs  []Input  `json:"inputs,case:strict"`
	Outputs []Output `json:"outputs,case:strict"`
	// Verdicts is the newest verdict of each workflow, the newest first, nil when the
	// server sends none.
	Verdicts []GivenVerdict `json:"verdicts,case:strict"`
	// PushedCommits is every commit that an earlier run of the work item pushed, ordered by
	// run number and then push order, without the commits of the requesting run; nil for none.
	PushedCommits []PushedEntry `json:"pushed_commits,case:strict"`
	// Notes is the work item's notes, oldest first, byte for byte as the run API returned
	// them: a JSON array, or null or empty for a response with no notes. A push check gets
	// these bytes; an agent reads the notes escaped, through qory work-item show.
	Notes json.RawMessage `json:"notes,case:strict"`

	Raw json.RawMessage `json:"-"`
}

// TakeIn is the take in of a [Snapshot]'s work item: Number counts the take ins of the
// work item from 1.
type TakeIn struct {
	Number int `json:"number,case:strict"`
}

// PushedEntry is one commit that a run pushed: the repository, the place, the commit, the run,
// whether a member cancelled that run, and when the push was recorded. Collection and
// WritePath are the place that the push moved, as [PushedCommit] has them.
type PushedEntry struct {
	System     string `json:"system,case:strict"`
	Path       string `json:"path,case:strict"`
	Collection string `json:"collection,case:strict"`
	WritePath  string `json:"write_path,case:strict"`
	Commit     string `json:"commit,case:strict"`
	RunID      string `json:"run_id,case:strict"`
	Cancelled  bool   `json:"cancelled,case:strict"`
	At         string `json:"at,case:strict"`
}

// Input is one input of the work item's stage. Version is nil when the input has no
// version yet.
type Input struct {
	Type     string      `json:"type,case:strict"`
	Required bool        `json:"required,case:strict"`
	Version  *VersionRef `json:"version,case:strict"`
}

// Output is one output of the work item's stage, with its newest version, nil for none,
// and its check: `passed`, `missing` or `not_checked`.
type Output struct {
	Type     string      `json:"type,case:strict"`
	Required bool        `json:"required,case:strict"`
	Version  *VersionRef `json:"version,case:strict"`
	Check    string      `json:"check,case:strict"`
}

// GivenVerdict is a verdict that the work item has. Verdict is its kind, DraftVersion the
// draft version, a full commit id, of the session that recorded the verdict, Workflow that
// session's workflow, and Stage the id of the stage that the verdict's version belongs to,
// each as the run API sent it, nil when it sent none: a reader that needs one decodes it,
// so a value of another type fails that reader only.
type GivenVerdict struct {
	Verdict      json.RawMessage `json:"verdict,case:strict"`
	DraftVersion json.RawMessage `json:"draft_version,case:strict"`
	Workflow     json.RawMessage `json:"workflow,case:strict"`
	Stage        json.RawMessage `json:"stage,case:strict"`
}

// Point is one point of a verdict that [Client.PushVerdict] sends: what is wrong or
// missing, and its action. Question is the id of a question for the action
// answer, and empty for run_again and go_back. Fix is what a person does to fix the
// point, for run_again and go_back only: Qory Apiary shows it after the point's text. Fix
// is empty for none. Variables is the names of the run variables that a check needed and
// the run did not have, for run_again only, and nil for none. The contract is
// contracts/harness/v1/verdict.schema.json.
type Point struct {
	Text      string   `json:"text,case:strict"`
	Action    string   `json:"action,case:strict"`
	Question  string   `json:"question,omitempty,case:strict"`
	Fix       string   `json:"fix,omitempty,case:strict"`
	Variables []string `json:"variables,omitempty,case:strict"`
}

// Track is the track that a verdict proposes for the work item, with the reason. ID is
// the id of a track that the gate of the run's stage offers. The contract is
// contracts/harness/v1/verdict.schema.json.
type Track struct {
	ID     string `json:"id,case:strict"`
	Reason string `json:"reason,case:strict"`
}

// Stage is the stage of the process where a verdict passed starts a work item that is in
// no stage, with the reason. ID is the stage's id, such as st_0000000001. The contract is
// contracts/harness/v1/verdict.schema.json.
type Stage struct {
	ID     string `json:"id,case:strict"`
	Reason string `json:"reason,case:strict"`
}

// Index is the work item's artifacts with their versions. Raw is the whole response, as
// the run API returned it.
type Index struct {
	Artifacts []Artifact `json:"artifacts,case:strict"`

	Raw json.RawMessage `json:"-"`
}

// Artifact is one artifact of a work item. ApprovedVersion is the id of the newest
// version that a gate approved, nil for none; NewestVersion is the number of the newest
// version.
type Artifact struct {
	Type                 string    `json:"type,case:strict"`
	Name                 string    `json:"name,case:strict"`
	StageID              *string   `json:"stage_id,case:strict"`
	ApprovedVersion      *string   `json:"approved_version,case:strict"`
	NewestVersion        int       `json:"newest_version,case:strict"`
	ChangedAfterApproval bool      `json:"changed_after_approval,case:strict"`
	Versions             []Version `json:"versions,case:strict"`
}

// Version is one version of an artifact. Cancelled is true when a member cancelled the
// run that wrote the version, and Withdrawn when the version is a withdrawal: it has no
// files and removes its name from gates, stage inputs and the work item's pages. An
// index without either field reads it as false.
type Version struct {
	ID        string     `json:"id,case:strict"`
	Number    int        `json:"number,case:strict"`
	Writer    Writer     `json:"writer,case:strict"`
	Cancelled bool       `json:"cancelled,case:strict"`
	Withdrawn bool       `json:"withdrawn,case:strict"`
	StageID   *string    `json:"stage_id,case:strict"`
	Note      *string    `json:"note,case:strict"`
	At        string     `json:"at,case:strict"`
	Files     []File     `json:"files,case:strict"`
	Approvals []Approval `json:"approvals,case:strict"`
}

// Writer is who wrote a version: Kind `run` with RunID, or `person` with Name. Workflow is
// the workflow of the run that pushed the version: nil when the server sends null, as for a
// run with no workflow or a version stored before the server recorded workflows, and when
// it sends no member, as for a version that a person wrote. TargetVersion is the target
// version that the run had, a commit for a repository: nil when the server sends null or
// no member, as a server that does not record it yet does.
type Writer struct {
	Kind          string  `json:"kind,case:strict"`
	RunID         string  `json:"run_id,omitempty,case:strict"`
	Name          string  `json:"name,omitempty,case:strict"`
	Workflow      *string `json:"workflow,omitempty,case:strict"`
	TargetVersion *string `json:"target_version,omitempty,case:strict"`
}

// File is one file of a version, as the index lists it. Filename comes from the server:
// check it before using it as a path.
type File struct {
	Filename    string `json:"filename,case:strict"`
	ContentType string `json:"content_type,case:strict"`
	Size        int64  `json:"size,case:strict"`
	SHA256      string `json:"sha256,case:strict"`
}

// Approval is a gate's approval of a version. Automatic is true for the approval that a
// gate with no approver records when the stage passes it, and then By has no name; it is
// false for the approval of a member. An index without the field reads as false.
type Approval struct {
	By struct {
		Name string `json:"name,case:strict"`
	} `json:"by,case:strict"`
	Automatic bool    `json:"automatic,case:strict"`
	StageID   *string `json:"stage_id,case:strict"`
	At        string  `json:"at,case:strict"`
}

// Push is the body of a new version of an artifact. Name, Note and Decision are left out
// of the request when they are empty, and the run API then uses the name `main`.
// Decision is the id of the person's note on the work item that asked for the version.
// Withdraw makes the version a withdrawal, which has no Files.
type Push struct {
	Type     string     `json:"type"`
	Name     string     `json:"name,omitempty"`
	Note     string     `json:"note,omitempty"`
	Decision string     `json:"decision,omitempty"`
	Withdraw bool       `json:"withdraw,omitempty"`
	Files    []PushFile `json:"files"`
}

// PushFile is one file of a [Push]. encoding/json writes Content as standard base64 with
// padding, the form that the run API reads; [Client.PushArtifact] sends nil Content as an
// empty file.
type PushFile struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Content     []byte `json:"content_base64"`
}

// Pushed is the version that a push or a verdict stored.
type Pushed struct {
	Type    string     `json:"type,case:strict"`
	Name    string     `json:"name,case:strict"`
	Version VersionRef `json:"version,case:strict"`
}

// WorkItem returns the work item snapshot.
func (c *Client) WorkItem(ctx context.Context) (*Snapshot, error) {
	var snapshot Snapshot

	raw, err := c.exchange(ctx, http.MethodGet, "/work-item", nil, http.StatusOK, &snapshot)
	if err != nil {
		return nil, err
	}

	snapshot.Raw = raw

	return &snapshot, nil
}

// Artifacts returns the work item's artifacts with their versions.
func (c *Client) Artifacts(ctx context.Context) (*Index, error) {
	var index Index

	raw, err := c.exchange(ctx, http.MethodGet, "/artifacts", nil, http.StatusOK, &index)
	if err != nil {
		return nil, err
	}

	index.Raw = raw

	return &index, nil
}

// Download writes the bytes of file, a file of the version versionID in the index, to w,
// and checks them against the size and the SHA-256 in the index. The gateway stops a file
// that fails its check by ending the connection, so a read error is a failed download. On
// an error, w may contain part of the file or bytes that fail the check: discard them. A
// request that was sent and failed is a [*CallError]; a failed write to w is not.
func (c *Client) Download(ctx context.Context, versionID string, file File, w io.Writer) error {
	for _, segment := range []string{versionID, file.Filename} {
		if !pathSegment(segment) {
			return fmt.Errorf(
				"Pull the file by a version id and filename from the artifact index. %q cannot be a part of a path.",
				segment)
		}
	}

	path := "/artifacts/" + url.PathEscape(versionID) + "/files/" + url.PathEscape(file.Filename)
	request := http.MethodGet + " " + path
	// name is the file's name as the errors below show it to the agent.
	name := sourcetext.Escape(file.Filename)

	response, err := c.send(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return &CallError{readError(response, request)}
	}

	// One byte past the size is enough to show that the file is longer than the index says.
	digest := sha256.New()
	target := &writeRecorder{w: w}

	size, err := io.Copy(io.MultiWriter(target, digest), io.LimitReader(response.Body, file.Size+1))
	if target.err != nil {
		return fmt.Errorf("Check where %s is written, then pull it again. Writing it failed after %d bytes: %w",
			name, size, target.err)
	}

	if err != nil {
		return &CallError{fmt.Errorf("Pull %s again. %s failed after %d bytes: %w", name, request, size, err)}
	}

	if size > file.Size {
		return &CallError{fmt.Errorf("Pull %s again. %s returned more bytes than the %d that the index lists.",
			name, request, file.Size)}
	}

	if size < file.Size {
		return &CallError{fmt.Errorf("Pull %s again. %s returned %d bytes, and the index lists %d.",
			name, request, size, file.Size)}
	}

	if sum := hex.EncodeToString(digest.Sum(nil)); !strings.EqualFold(sum, file.SHA256) {
		return &CallError{fmt.Errorf("Pull %s again. %s returned bytes with SHA-256 %s, and the index lists %s.",
			name, request, sum, sourcetext.Escape(file.SHA256))}
	}

	return nil
}

// PushArtifact stores a new version of an artifact of the run's work item. A version that
// [CheckVersion] stops returns its [Error] and sends nothing.
func (c *Client) PushArtifact(ctx context.Context, push Push) (*Pushed, error) {
	// nil would encode as null, and the run API reads a string and a list.
	files := make([]PushFile, len(push.Files))
	sizes := make([]int64, len(push.Files))

	for i, file := range push.Files {
		if file.Content == nil {
			file.Content = []byte{}
		}

		files[i] = file
		sizes[i] = int64(len(file.Content))
	}

	if err := CheckVersion(push.Type, sizes); err != nil {
		return nil, err
	}

	push.Files = files

	body, err := encode(push)
	if err != nil {
		return nil, fmt.Errorf("Check the files of the version of %s. Encoding the request failed: %w", push.Type, err)
	}

	if len(body) > MaxBody {
		return nil, versionTooLarge(push.Type, int64(len(body)))
	}

	return c.post(ctx, "/artifacts", body)
}

// CheckVersion returns an [Error] for a version with files of sizes bytes that the run API
// cannot take, with the code [CodeTooManyFiles] past [MaxFiles], and
// [CodePayloadTooLarge] past [MaxBody] once encoded; else nil. A caller checks with it
// before it reads the files.
func CheckVersion(artifactType string, sizes []int64) error {
	if len(sizes) > MaxFiles {
		return &Error{
			Code:    CodeTooManyFiles,
			Type:    artifactType,
			Limit:   MaxFiles,
			Message: fmt.Sprintf("Push at most %d files in one version of %s. This version has %d.", MaxFiles, artifactType, len(sizes)),
		}
	}

	var encoded int64
	for _, size := range sizes {
		encoded += (size + 2) / 3 * 4
	}

	if encoded > MaxBody {
		return versionTooLarge(artifactType, encoded)
	}

	return nil
}

// PushVerdict stores the run's verdict, one of the Verdict constants, with the body of
// [VerdictBody]. It sends nothing for a body over the limit of POST verdict.
func (c *Client) PushVerdict(ctx context.Context, verdict string, points []Point, track *Track, stage *Stage) (*Pushed, error) {
	body, err := VerdictBody(verdict, points, track, stage)
	if err != nil {
		return nil, err
	}

	return c.PushVerdictBody(ctx, body)
}

// PushVerdictBody stores the run's verdict with body, a document of [VerdictBody]. It sends
// nothing for a body over the limit of POST verdict.
func (c *Client) PushVerdictBody(ctx context.Context, body []byte) (*Pushed, error) {
	if len(body) > maxVerdictBody {
		return nil, &Error{Code: CodePayloadTooLarge, Request: "POST /verdict", Limit: maxVerdictBody}
	}

	return c.post(ctx, "/verdict", body)
}

// VerdictBody is the document of a verdict, as POST verdict reads it and as the file of
// a version of the artifact type verdict: verdict, points when there are any, track when
// track is not nil, and stage when stage is not nil.
func VerdictBody(verdict string, points []Point, track *Track, stage *Stage) ([]byte, error) {
	body, err := encode(struct {
		Verdict string  `json:"verdict"`
		Points  []Point `json:"points,omitempty"`
		Track   *Track  `json:"track,omitempty"`
		Stage   *Stage  `json:"stage,omitempty"`
	}{verdict, points, track, stage})
	if err != nil {
		return nil, fmt.Errorf("Check the verdict's points, track and stage. Encoding the request failed: %w", err)
	}

	return body, nil
}

// The limits of one pushed-commits call: MaxPushedCommits repositories, and a body of
// MaxPushedCommitsBytes bytes. The gateway returns 413 `payload_too_large` for a larger
// body, and the step fails.
const (
	MaxPushedCommits      = 64
	MaxPushedCommitsBytes = 64 * 1024
)

// PushedCommit is a place that a push moved, and the commit its branch is at now: the full id,
// 40 or 64 lowercase hexadecimal characters. System and Path are the repository. Collection
// and WritePath are the place: the collection, as the run documents name it, and the branch,
// such as the write place's ref or a change request's write_path. Qory Apiary keeps the head of
// each place, so a later run checks a branch that qory alone writes against it.
type PushedCommit struct {
	System     string `json:"system"`
	Path       string `json:"path"`
	Collection string `json:"collection"`
	WritePath  string `json:"write_path"`
	Commit     string `json:"commit"`
	// Commits are the newest commits of the push, 1 to [MaxCommitLines], a parent before its
	// child, the last one Commit. Only a run that a member has sends them.
	Commits []CommitLine `json:"commits,omitempty"`
}

// The limits of the commits of one [PushedCommit]: how many it has, and the characters of the
// subject of each.
const (
	MaxCommitLines   = 20
	MaxCommitSubject = 200
)

// CommitLine is one commit of a push: its full id, the first line of its message, at most
// [MaxCommitSubject] characters with keys masked, and its committer time, RFC 3339 in UTC with
// whole seconds.
type CommitLine struct {
	Commit  string `json:"commit"`
	Subject string `json:"subject"`
	Time    string `json:"time"`
}

// PushedCommitsBody is the body of one pushed-commits call, the report of the repositories
// that a push moved, in the order the push moved them, as POST pushed-commits of the run
// API reads it. The call goes over the link of the run's gateway, not through this client.
// Qory Apiary takes a repeat of a commit it has as a no-op, so a caller may send the same
// body again. A list with no repository, with more than [MaxPushedCommits], with a commit
// that is not a full lowercase commit id, or with no collection or write_path returns an
// [Error] with the code [CodeInvalidRequest]. PushedCommitsBody does not check the size of the body: split a long
// list with [SplitPushedCommits] first, one body for each list.
func PushedCommitsBody(commits []PushedCommit) ([]byte, error) {
	if len(commits) == 0 || len(commits) > MaxPushedCommits {
		return nil, &Error{
			Code: CodeInvalidRequest, Names: []string{"repositories"},
			Message: fmt.Sprintf("Report 1 to %d repositories in one call. This call has %d.", MaxPushedCommits, len(commits)),
		}
	}

	for i, commit := range commits {
		if !fullCommit(commit.Commit) {
			return nil, &Error{
				Code: CodeInvalidRequest, Names: []string{fmt.Sprintf("repositories[%d].commit", i)},
				Message: "Send each commit as a full id of 40 or 64 lowercase hex characters.",
			}
		}
		if commit.Collection == "" || commit.WritePath == "" {
			return nil, &Error{
				Code: CodeInvalidRequest, Names: []string{fmt.Sprintf("repositories[%d].collection", i), fmt.Sprintf("repositories[%d].write_path", i)},
				Message: "Send each commit with the collection and the write_path of the place it moved.",
			}
		}
	}

	body, err := encodePushedCommits(commits)
	if err != nil {
		return nil, fmt.Errorf("Check the pushed commits. Encoding the request failed: %w", err)
	}

	return body, nil
}

// encodePushedCommits is the body of a pushed-commits call for commits. It is the one
// place that encodes the body, so the size that [SplitPushedCommits] measures is the size sent.
func encodePushedCommits(commits []PushedCommit) ([]byte, error) {
	return encode(struct {
		Repositories []PushedCommit `json:"repositories"`
	}{commits})
}

// SplitPushedCommits divides commits into the lists that [PushedCommitsBody] encodes, one call
// each, in order: each list has at most [MaxPushedCommits] repositories and encodes to a body
// of at most [MaxPushedCommitsBytes] bytes. A repository that alone exceeds the byte limit has
// a list to itself. It returns nil for no commits.
func SplitPushedCommits(commits []PushedCommit) [][]PushedCommit {
	var calls [][]PushedCommit

	for len(commits) > 0 {
		n := 1

		for n < len(commits) && n < MaxPushedCommits {
			body, err := encodePushedCommits(commits[:n+1])
			if err != nil || len(body) > MaxPushedCommitsBytes {
				break
			}

			n++
		}

		calls = append(calls, commits[:n:n])
		commits = commits[n:]
	}

	return calls
}

// fullCommit reports whether value is a commit id of 40 or 64 lowercase hexadecimal characters.
func fullCommit(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}

	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}

	return true
}

// storedAnswer is the answer to a push or a verdict: the version that it stored.
type storedAnswer struct {
	Artifact Pushed `json:"artifact,case:strict"`
}

func (c *Client) post(ctx context.Context, path string, body []byte) (*Pushed, error) {
	var stored storedAnswer

	if _, err := c.exchange(ctx, http.MethodPost, path, body, http.StatusCreated, &stored); err != nil {
		return nil, err
	}

	return &stored.Artifact, nil
}

// answerHead is the member of every answer that qory reads first: the version of the run
// API.
type answerHead struct {
	Version *int `json:"version,case:strict"`
}

// exchange sends a request and decodes a response with the status want into target. It
// returns the response's body. Each failure after the request was made is a [*CallError].
func (c *Client) exchange(
	ctx context.Context, method, path string, body []byte, want int, target any,
) (json.RawMessage, error) {
	request := method + " " + path

	response, err := c.send(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	if response.StatusCode != want {
		return nil, &CallError{readError(response, request)}
	}

	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponse+1))
	if err != nil {
		return nil, &CallError{fmt.Errorf("Try again. Reading the response to %s failed: %w", request, err)}
	}

	if len(raw) > maxResponse {
		return nil, &CallError{fmt.Errorf("Check the run's gateway. The response to %s is over %d bytes.",
			request, maxResponse)}
	}

	var head answerHead

	if err := json.Unmarshal(raw, &head); err != nil {
		return nil, &CallError{fmt.Errorf("Check the run's gateway. The response to %s is not the run API's JSON: %w",
			request, err)}
	}

	if head.Version == nil {
		return nil, &CallError{fmt.Errorf("Check the run's gateway. The response to %s has no version.", request)}
	}

	if *head.Version != wireVersion {
		return nil, &CallError{fmt.Errorf(
			"Update qory. This qory reads version %d of the run API, and %s returned version %d.",
			wireVersion, request, *head.Version)}
	}

	if err := json.Unmarshal(raw, target); err != nil {
		return nil, &CallError{fmt.Errorf("Check the run's gateway. The response to %s is not the run API's JSON: %w",
			request, err)}
	}

	return raw, nil
}

// send sends a request, with a JSON body when body is not nil, after the wait of
// [Client.pace]. It sends a GET again as the package comment says, and returns the last
// response or error; when ctx ends during a wait, or [ReadDeadline] ends or is too short
// for the wait, the one before. A GET whose first send has no answer by [ReadDeadline]
// fails as a gateway that cannot be reached. Only the caller's context stops a POST; the
// *http.Client sets any other time limit. A request with no response is a [*CallError]; a
// request that could not be made is not.
func (c *Client) send(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	c.pace(ctx)

	if method != http.MethodGet {
		return c.sendOnce(ctx, method, path, body)
	}

	start := time.Now()
	deadline := start.Add(ReadDeadline)

	var (
		response *http.Response
		err      error
		resent   bool
	)

	for first := true; ; first = false {
		next, late, nextErr := c.sendBy(ctx, deadline, path)
		if late && first {
			return nil, &CallError{fmt.Errorf("Check that the run's gateway is reachable at %s. %s %s failed: %w",
				c.base, method, path, context.DeadlineExceeded)}
		}

		if late {
			return response, err
		}

		response, err = next, nextErr
		wait := RetryInterval

		switch {
		case err != nil:
			if !unreachable(err) || time.Since(start)+RetryInterval > RetryBound {
				return response, err
			}
		case response.StatusCode == http.StatusTooManyRequests:
			keepBody(response)

			wait = time.Duration(max(retryAfter(response), 1)) * time.Second
		case !resent && unavailable(response):
			resent = true
		default:
			return response, err
		}

		if time.Until(deadline) <= wait || !waitFor(ctx, wait) {
			return response, err
		}
	}
}

// sendBy sends a GET once, and stops waiting for the head of its answer at deadline: late
// is true then, with no response and no error. The body of the answer is read past
// deadline; closing it ends the request.
func (c *Client) sendBy(ctx context.Context, deadline time.Time, path string) (*http.Response, bool, error) {
	try, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(time.Until(deadline), cancel)

	response, err := c.sendOnce(try, http.MethodGet, path, nil)
	if !timer.Stop() && ctx.Err() == nil {
		if response != nil {
			response.Body.Close()
		}

		cancel()

		return nil, true, nil
	}

	if err != nil {
		cancel()

		return nil, false, err
	}

	response.Body = cancelOnClose{ReadCloser: response.Body, cancel: cancel}

	return response, false, nil
}

// cancelOnClose is the body of an answer whose Close also ends the request's context.
type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

// Close closes the body and ends the request's context.
func (b cancelOnClose) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()

	return err
}

// unreachable reports whether err is a connection to the gateway that was refused, reset
// or closed before an answer.
func unreachable(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// unavailable reports whether response is 503 with the code [CodeUnavailable]. The body of
// a 503 stays readable, see [keepBody].
func unavailable(response *http.Response) bool {
	if response.StatusCode != http.StatusServiceUnavailable {
		return false
	}

	var answer errorBody

	return json.Unmarshal(keepBody(response), &answer) == nil && answer.Error == CodeUnavailable
}

// keepBody reads the body of an error answer, closes it and leaves a copy in response, so
// that the response stays whole when it is returned after a wait or another send.
func keepBody(response *http.Response) []byte {
	raw, _ := io.ReadAll(io.LimitReader(response.Body, maxErrorResponse))
	response.Body.Close()
	response.Body = io.NopCloser(bytes.NewReader(raw))

	return raw
}

// sendOnce sends a request once, as [Client.send] describes.
func (c *Client) sendOnce(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}

	request, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return nil, fmt.Errorf("Check the run API's base URL. Making the request %s %s failed: %w", method, path, err)
	}

	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}

	response, err := c.http.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, &CallError{fmt.Errorf("Run the command again. %s %s stopped: %w", method, path, ctx.Err())}
		}

		return nil, &CallError{fmt.Errorf("Check that the run's gateway is reachable at %s. %s %s failed: %w",
			c.base, method, path, err)}
	}

	return response, nil
}

// pathSegment reports whether value can be one segment of a path, once escaped: not
// empty, no dot segment, no separator and no control character, as the gateway reads one.
func pathSegment(value string) bool {
	return value != "" && value != "." && value != ".." && !strings.ContainsAny(value, `/\`) &&
		strings.IndexFunc(value, unicode.IsControl) < 0
}

// encode returns value as JSON without encoding/json's escape of `<`, `>` and `&`, which
// makes a body longer and could push a valid verdict over its limit.
func encode(value any) ([]byte, error) {
	var body bytes.Buffer

	encoder := json.NewEncoder(&body)
	encoder.SetEscapeHTML(false)

	if err := encoder.Encode(value); err != nil {
		return nil, err
	}

	return bytes.TrimSuffix(body.Bytes(), []byte("\n")), nil
}

// writeRecorder keeps the error of a write, so that a failed write is told apart from a
// failed read of the response.
type writeRecorder struct {
	w   io.Writer
	err error
}

// Write writes p to the writer and records an error.
func (r *writeRecorder) Write(p []byte) (int, error) {
	n, err := r.w.Write(p)
	if err != nil {
		r.err = err
	}

	return n, err
}
