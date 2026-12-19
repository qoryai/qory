// Package forge reads the forges qory knows, keyed by host, from the contract file
// contracts/harness/v1/forges.json. Qory Apiary reads a checked copy of the same file.
// A run's documents may add forges for other hosts, see [Use].
package forge

import (
	"bytes"
	_ "embed" // forges.json
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
)

// Forge is the entry of one host. The host is the entry's key, not a member.
type Forge struct {
	// Kind is the forge's software, a lowercase id such as github, gitlab or forgejo.
	Kind string `json:"kind"`
	// Name is the forge's name for a person, such as GitHub.
	Name string `json:"name"`
	// CLI is the program of the forge's command line, such as gh; "" for none.
	CLI string `json:"cli"`
	// CaseFold is true when two repository paths that differ only in case name one
	// repository.
	CaseFold bool `json:"case_fold"`
	// SameOwnerReads is true when a run's read targets must have the owner of the
	// run's first repository.
	SameOwnerReads bool `json:"same_owner_reads"`
	// PathRule is a regular expression that a repository path matches.
	PathRule string `json:"path_rule"`
	// DownloadURL is the address of a release file, with {host}, {path},
	// {path_escaped} (the path with every / as %2F), {version} and {file}.
	DownloadURL string `json:"download_url"`
}

// file is a copy of contracts/harness/v1/forges.json, byte for byte, which a test
// checks: go:embed does not reach a file above the package.
//
//go:embed forges.json
var file []byte

// known is the file's entries, decoded once. A test decodes the file, so an error
// here is a defect of the build.
var known = sync.OnceValue(func() map[string]Forge {
	forges, err := decode(file)
	if err != nil {
		panic("internal/forge/forges.json: " + err.Error())
	}
	return forges
})

// decode reads a forges file, refusing a member it does not define.
func decode(raw []byte) (map[string]Forge, error) {
	var doc struct {
		Forges map[string]Forge `json:"forges"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	return doc.Forges, nil
}

// added is the forges that [Use] set: the run's entries, keyed by host.
var added atomic.Pointer[map[string]Forge]

// Use sets the forges of the run, the run_settings.forges of its documents, keyed by
// host, for each later [Lookup], and returns a function that sets back the forges set
// before it. A qory process runs one run, so the forges apply to every session of it.
func Use(run map[string]Forge) (restore func()) {
	m := maps.Clone(run)
	before := added.Swap(&m)
	return func() { added.Store(before) }
}

// Lookup returns the entry of host: the file's, else the run's that [Use] set. It is
// false for a host that neither lists, whose zero entry has no rule: paths compare in
// exact case, a read target may have any owner, and any repository path matches.
func Lookup(host string) (Forge, bool) {
	if f, ok := known()[host]; ok {
		return f, true
	}
	if run := added.Load(); run != nil {
		f, ok := (*run)[host]
		return f, ok
	}
	return Forge{}, false
}

// CLIs are the programs of the command lines of the file's forges, each once and sorted.
func CLIs() []string {
	var clis []string
	for _, f := range known() {
		if f.CLI != "" && !slices.Contains(clis, f.CLI) {
			clis = append(clis, f.CLI)
		}
	}
	slices.Sort(clis)
	return clis
}

// Handles reports whether kind is the kind of an entry of the file: a kind of forge that
// this qory handles.
func Handles(kind string) bool {
	for _, f := range known() {
		if f.Kind == kind {
			return true
		}
	}
	return false
}

// Matches reports whether the whole path matches f's path rule, a regular expression of
// Go's regexp (RE2). It is true for an entry with no path rule, and false for a path rule
// that is not such a regular expression.
func (f Forge) Matches(path string) bool {
	if f.PathRule == "" {
		return true
	}
	ok, err := regexp.MatchString(`^(?:`+f.PathRule+`)$`, path)
	return err == nil && ok
}
