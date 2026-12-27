package proxygit

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"slices"
	"sync"

	"github.com/qoryai/qory/internal/again"
)

// Notice says, once, that a download through a run's proxy is tried again.
type Notice struct {
	w    io.Writer
	once sync.Once
}

// NewNotice is a [Notice] that prints its line on w.
func NewNotice(w io.Writer) *Notice { return &Notice{w: w} }

// Print prints the notice's line the first time it is called; a nil notice prints none.
func (n *Notice) Print() {
	if n != nil {
		n.once.Do(func() { fmt.Fprintln(n.w, "qory run:", again.Line) })
	}
}

// remoteReads are the git subcommands that read from a remote. A repeat of each is safe: a
// clone that fails removes what it made, and a fetch that fails changes no ref.
var remoteReads = []string{"clone", "fetch", "ls-remote"}

// Remote runs a git with run, subcommand its first argument, and runs it again while the
// remote does not answer, for [again.Limit] after the first failure, when subcommand is one
// of [remoteReads] and p has the URL of a run's proxy: the run's gateway may restart and cut
// a transfer. run returns what git wrote on stderr when git failed, and "" when something
// else stopped it. A git whose output is an answer, see [Answered], runs once. When ctx ends
// in a wait, the error is its cause.
func Remote(ctx context.Context, p *Proxy, subcommand string, run func() (output string, err error)) error {
	if p == nil || p.URL == "" || !slices.Contains(remoteReads, subcommand) {
		_, err := run()
		return err
	}
	var output string
	return again.Loop{Limit: again.Limit, First: again.FirstWait, Max: again.MaxWait,
		Again:   func(error) bool { return output != "" && !Answered(output) },
		Waiting: func(error) { p.Notice.Print() },
	}.Do(ctx, func() error {
		var err error
		output, err = run()
		return err
	})
}

// What git writes when a remote answered. git exits with 128 for these as for a remote
// that is away, so its words, in English through [Env]'s LC_ALL, tell them apart.
var (
	// NoAccess matches git's line for a host that answered that it needs a credential, that
	// the credential it got does not read the repository, or that it has no such repository,
	// which a host also answers for a private one without a credential, and git's line for a
	// path with no repository, as a test's local remote has it. A proxy's answer, such as
	// "Received HTTP code 403 from proxy after CONNECT", is not one: the run's policy decides
	// it.
	NoAccess = regexp.MustCompile(`(?i)authentication failed|could not read (username|password)|repository .*not found|does not appear to be a git repository|returned error: (401|403|404)|invalid username or password|permission denied`)
	// NotOurRef and Unadvertised match git's lines for a fetch of a commit by its id: a
	// remote that does not have the commit, and one that serves no fetch of a commit it did
	// not list.
	NotOurRef    = regexp.MustCompile(`(?i)not our ref`)
	Unadvertised = regexp.MustCompile(`(?i)does not allow request for unadvertised object`)
	// noRef matches git's line for a branch or tag that the remote does not have.
	noRef = regexp.MustCompile(`(?i)couldn't find remote ref`)
	// refusedStatus matches the lines for a status of 400 to 499 but 429, from the host or,
	// in the words of two versions of curl, from the proxy.
	refusedStatus = regexp.MustCompile(`(?i)(returned error:|CONNECT tunnel failed, response|Received HTTP code) 4([013-9][0-9]|2[0-8])\b`)
	// badCertificate matches the lines of curl's TLS libraries for a host whose certificate
	// does not verify.
	badCertificate = regexp.MustCompile(`(?i)certificate`)
	// quoted is a URL as git quotes it: a repository's name is not git's word.
	quoted = regexp.MustCompile(`'https?://[^']*'`)
)

// Answered reports whether output, what a failed git wrote, is an answer that stays the
// same: no access, no repository, commit or ref, another status of 400 to 499, or a
// certificate that does not verify. 429 and a status of 500 or above are not: the host
// behind the gateway is away for a moment, or asks to wait.
func Answered(output string) bool {
	output = quoted.ReplaceAllString(output, "''")
	return slices.ContainsFunc([]*regexp.Regexp{NoAccess, NotOurRef, Unadvertised, noRef, refusedStatus, badCertificate},
		func(r *regexp.Regexp) bool { return r.MatchString(output) })
}
