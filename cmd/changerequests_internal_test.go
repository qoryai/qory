package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/provisioner"
	"github.com/qoryai/qory/internal/reviewcopy"
)

// changeRequestDocuments is the contract's documents fixture name with run settings, which
// the fixtures of change requests leave out and a workflow requires.
func changeRequestDocuments(t *testing.T, name string) json.RawMessage {
	t.Helper()
	raw, err := fs.ReadFile(contracts.RunFS, name)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["run_settings"]; !ok {
		fields["run_settings"] = map[string]any{"runtime": "claude"}
	}
	WithWritePlace(fields)
	if raw, err = json.Marshal(fields); err != nil {
		t.Fatal(err)
	}
	return raw
}

// TestAChangeRequestWithNoWritePathIsOutsideTheConnections reads documents whose change
// request has no write_path, as a fork's pull request has none: the documents read with that
// change request left out, and the refusal names it, so the run opens and closes with it.
func TestAChangeRequestWithNoWritePathIsOutsideTheConnections(t *testing.T) {
	doc, err := codeDocumentsOf(changeRequestDocuments(t, "fixtures/invalid/documents-change-request-without-write-path.json"))
	want := fmt.Sprintf(textChangeRequestOutside, "#34")
	if !errors.As(err, new(*refusedDocuments)) || err.Error() != want {
		t.Errorf("the error is %v, want %q", err, want)
	}
	if doc.Step != "workflow" || len(doc.ChangeRequests) != 0 {
		t.Errorf("the documents are %+v", doc)
	}
}

// changeRequestRun is codeRunOf of the fixture change-requests-two.json, with change_requests
// and read_targets set to items and reads when not nil.
func changeRequestRun(t *testing.T, items, reads []map[string]any) (*codeRun, error) {
	t.Helper()
	var fields map[string]any
	if err := json.Unmarshal(changeRequestDocuments(t, "fixtures/documents/change-requests-two.json"), &fields); err != nil {
		t.Fatal(err)
	}
	if items != nil {
		fields["change_requests"] = items
	}
	if reads != nil {
		fields["read_targets"] = reads
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := codeDocumentsOf(raw)
	if err != nil {
		t.Fatal(err)
	}
	return codeRunOf(doc)
}

// item is a change request of collection R_1001 with ref, write_path and why, and base_ref
// when it is not "".
func item(ref, writePath, why, baseRef string) map[string]any {
	m := map[string]any{"collection": "R_1001", "ref": ref, "write_path": writePath, "why": why}
	if baseRef != "" {
		m["base_ref"] = baseRef
	}
	return m
}

// TestEachChangeRequestFixtureGetsItsFolders reads each documents fixture of change
// requests: each passes, and each change request has an entry for the agents and a folder.
func TestEachChangeRequestFixtureGetsItsFolders(t *testing.T) {
	names, err := fs.Glob(contracts.RunFS, "fixtures/documents/change-requests-*.json")
	if err != nil || len(names) < 4 {
		t.Fatalf("fixtures %v: %v", names, err)
	}
	for _, name := range names {
		doc, err := codeDocumentsOf(changeRequestDocuments(t, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		r, err := codeRunOf(doc)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(r.changeRequests) != len(doc.ChangeRequests) || len(r.target.Listed) == 0 {
			t.Errorf("%s: entries %+v, folders %+v", name, r.changeRequests, r.target.Listed)
		}
	}
}

// TestTwoChangeRequestsOfTheTargetHaveTwoFolders is the fixture with a source and a named
// change request of the target: the source's branch is the working folder, and the named
// one has the folder of its name. The entries have the contract's names and the folders.
func TestTwoChangeRequestsOfTheTargetHaveTwoFolders(t *testing.T) {
	r, err := changeRequestRun(t, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	second := changeRequestName("R_1001", "#35")
	want := []preparation.Listed{
		{Name: changeRequestName("R_1001", "#34"), Ref: "#34", Path: "acme/shop", Dir: ".", WritePath: "shop-12-delivery-date", BaseRefs: []string{""}, Collection: "R_1001"},
		{Name: second, Ref: "#35", Path: "acme/shop", Dir: ".qory/change-requests/" + second, WritePath: "shop-13-checkout-total", BaseRefs: []string{""}, Collection: "R_1001"},
	}
	if !reflect.DeepEqual(r.target.Listed, want) {
		t.Errorf("the folders are %+v\nwant %+v", r.target.Listed, want)
	}
	data, err := json.Marshal(qoryInputs{ChangeRequests: changeRequestInputs(r.changeRequests, nil, nil, config.Commands{})})
	if err != nil {
		t.Fatal(err)
	}
	wantJSON := `"change_requests":[` +
		`{"name":"` + want[0].Name + `","folder":".","collection":"R_1001","ref":"#34","why":"source","write_path":"shop-12-delivery-date","harness_extensions":{},"commands":{}},` +
		`{"name":"` + second + `","folder":".qory/change-requests/` + second + `","collection":"R_1001","ref":"#35","why":"named","write_path":"shop-13-checkout-total","harness_extensions":{},"commands":{}}]`
	if !strings.Contains(string(data), wantJSON) {
		t.Errorf("inputs.json has %s\nwant %s", data, wantJSON)
	}
}

// TestAFoldersNameDoesNotDependOnTheOrder is the same change requests in two orders: each
// gets the same folder, so a later run finds the folder of an earlier one.
func TestAFoldersNameDoesNotDependOnTheOrder(t *testing.T) {
	a, b := item("#35", "pr-35", "named", ""), item("#36", "pr-36", "named", "")
	first, err := changeRequestRun(t, []map[string]any{a, b}, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := changeRequestRun(t, []map[string]any{b, a}, nil)
	if err != nil {
		t.Fatal(err)
	}
	dirs := func(r *codeRun) map[string]string {
		out := map[string]string{}
		for _, l := range r.target.Listed {
			out[l.Ref] = l.Dir
		}
		return out
	}
	if !reflect.DeepEqual(dirs(first), dirs(second)) {
		t.Errorf("the folders are %v and %v", dirs(first), dirs(second))
	}
}

// TestGroupedChangeRequestsGetFoldersOfTheirOwn is two grouped change requests with no ref in
// one collection, whose work items have no change request yet: each has its folder, named by
// its write_path, and is a grouped folder. A grouped change request that shares its write_path
// with a person's change request is a person's branch.
func TestGroupedChangeRequestsGetFoldersOfTheirOwn(t *testing.T) {
	grouped := func(writePath string) map[string]any {
		return map[string]any{"collection": "R_1001", "write_path": writePath, "why": "grouped"}
	}
	r, err := changeRequestRun(t, []map[string]any{grouped("qory/wi_2"), grouped("qory/wi_3")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if l := r.target.Listed; len(l) != 2 || l[0].Name != changeRequestName("R_1001", "qory/wi_2") || l[1].Name != changeRequestName("R_1001", "qory/wi_3") ||
		l[0].Ref != "qory/wi_2" || !l[0].Grouped || !l[1].Grouped || l[0].Collection != "R_1001" {
		t.Errorf("the folders are %+v", l)
	}
	for _, e := range r.changeRequests {
		if e.Ref != "" || e.Why != "grouped" {
			t.Errorf("the entry %+v", e)
		}
	}
	r, err = changeRequestRun(t, []map[string]any{item("#36", "pr-35", "grouped", ""), item("#35", "pr-35", "named", "")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if l := r.target.Listed; len(l) != 1 || l[0].Grouped {
		t.Errorf("the folders are %+v", l)
	}
}

// TestAGroupedChangeRequestIsOnQorysBranchOnlyUnderQory reads the contract's documents with
// two grouped change requests: the one on qory/wi_3Hd7pN2sR5 is on a branch that qory alone
// writes, and the one on shop-14-gift-cards, a person's pull request, is on a person's branch.
func TestAGroupedChangeRequestIsOnQorysBranchOnlyUnderQory(t *testing.T) {
	doc, err := codeDocumentsOf(changeRequestDocuments(t, "fixtures/documents/change-requests-grouped.json"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := codeRunOf(doc)
	if err != nil {
		t.Fatal(err)
	}
	grouped := map[string]bool{}
	for _, l := range r.target.Listed {
		grouped[l.WritePath] = l.Grouped
	}
	if want := map[string]bool{"qory/wi_3Hd7pN2sR5": true, "shop-14-gift-cards": false}; !maps.Equal(grouped, want) {
		t.Errorf("the folders are grouped %v, want %v", grouped, want)
	}
}

// TestChangeRequestsWithOneWritePathShareAFolder is two change requests with one branch:
// one folder, which both entries name, with the name that sorts first, and the base_ref of
// each.
func TestChangeRequestsWithOneWritePathShareAFolder(t *testing.T) {
	for _, c := range []struct {
		name         string
		base1, base2 string
	}{
		{"one base", "release-2", "release-2"},
		{"no base", "", ""},
		{"two bases", "release-2", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, err := changeRequestRun(t, []map[string]any{item("#35", "pr-35", "named", c.base1), item("#36", "pr-35", "named", c.base2)}, nil)
			if err != nil {
				t.Fatal(err)
			}
			name := min(changeRequestName("R_1001", "#35"), changeRequestName("R_1001", "#36"))
			if len(r.target.Listed) != 1 || r.target.Listed[0].Dir != ".qory/change-requests/"+name ||
				!slices.Equal(r.target.Listed[0].BaseRefs, []string{c.base1, c.base2}) {
				t.Fatalf("the folders are %+v", r.target.Listed)
			}
			for _, e := range r.changeRequests {
				if e.Name != name || e.Folder != r.target.Listed[0].Dir {
					t.Errorf("the entry %+v", e)
				}
			}
		})
	}
}

// TestAChangeRequestOutsideTheRunsRepositoriesIsRefused is a change request of a collection
// that is neither the target's nor a read target's, and documents whose target is no
// repository: the run gets no folder and is refused, see [codeRun.refused].
func TestAChangeRequestOutsideTheRunsRepositoriesIsRefused(t *testing.T) {
	outside := item("#9", "pr-9", "named", "")
	outside["collection"] = "R_9999"
	r, err := changeRequestRun(t, []map[string]any{item("#34", "pr-34", "source", ""), outside}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf(textChangeRequestOutside, "#9"); r.refused == nil || r.refused.Error() != want || r.target.Listed != nil {
		t.Errorf("the refusal is %v, want %q", r.refused, want)
	}
	doc := contracts.Documents{Target: &contracts.Target{Collection: "R_1001"},
		ChangeRequests: []contracts.RunChangeRequest{{Collection: "R_1001", Ref: "#34", WritePath: "pr-34", Why: "source"}}}
	if _, _, _, err := changeRequestFolders(doc); err == nil || err.Error() != fmt.Sprintf(textChangeRequestOutside, "#34") {
		t.Errorf("a target with no address: %v", err)
	}
}

// TestAChangeRequestOfAReadTargetIsItsOnlyCheckout is a change request of a read target's
// collection: it gets a folder in that repository, and the read target has no read-only
// checkout besides it.
func TestAChangeRequestOfAReadTargetIsItsOnlyCheckout(t *testing.T) {
	read := item("#7", "lib-7", "named", "")
	read["collection"] = "R_2002"
	reads := []map[string]any{
		{"collection": "R_2002", "address": map[string]any{"system": "code.example.com", "path": "acme/lib"}},
		{"collection": "R_3003", "address": map[string]any{"system": "code.example.com", "path": "acme/docs"}},
	}
	r, err := changeRequestRun(t, []map[string]any{read}, reads)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.target.Listed) != 1 || r.target.Listed[0].Path != "acme/lib" || r.target.Listed[0].Dir == "." {
		t.Errorf("the folders are %+v", r.target.Listed)
	}
	if want := []preparation.Read{{System: "code.example.com", Path: "acme/docs"}}; !reflect.DeepEqual(r.target.Reads, want) {
		t.Errorf("the read targets are %+v, want %+v", r.target.Reads, want)
	}
}

// TestAFoldersNameIsSafe is the name of a folder: lower-case letters, digits and "-", with
// no leading "-" or ".", and different for refs that differ in case or punctuation alone.
func TestAFoldersNameIsSafe(t *testing.T) {
	seen := map[string]string{}
	for _, ref := range []string{"#34", "-34", "PR-A", "pr-a", "..", ":: x", strings.Repeat("é", 200)} {
		name := changeRequestName("R_1001", ref)
		if strings.ContainsAny(name, ": /.") || strings.HasPrefix(name, "-") || name == "" {
			t.Errorf("the name of %q is %q", ref, name)
		}
		if other, ok := seen[strings.ToLower(name)]; ok {
			t.Errorf("%q and %q have one name %q", ref, other, name)
		}
		seen[strings.ToLower(name)] = ref
	}
}

// TestAStepManifestNamesAFolderByItsName is the name of each folder in a step manifest: a
// listed change request outside the working folder by its folder's name, any other by its
// path, so two folders of one repository have two names.
func TestAStepManifestNamesAFolderByItsName(t *testing.T) {
	for _, c := range []struct {
		r    preparation.WorkRepository
		want string
	}{
		{preparation.WorkRepository{Path: "acme/shop", Dir: ".", Listed: true, Name: "r-1001-34-0a"}, "acme/shop"},
		{preparation.WorkRepository{Path: "acme/shop", Dir: ".qory/change-requests/r-1001-35-0b", Listed: true, Name: "r-1001-35-0b"}, "r-1001-35-0b"},
		{preparation.WorkRepository{Path: "acme/lib", Dir: ".qory/repositories/acme/lib", ReadOnly: true}, "acme/lib"},
	} {
		if got := stepRepository(c.r); got != c.want {
			t.Errorf("%+v: %q, want %q", c.r, got, c.want)
		}
	}
}

// TestTheAgentsReadChangeRequestsWithHiddenCharactersWritten is a change request whose ref
// has a hidden character: its entry has it as <U+XXXX>.
func TestTheAgentsReadChangeRequestsWithHiddenCharactersWritten(t *testing.T) {
	r, err := changeRequestRun(t, []map[string]any{item("#34\u202e", "pr-34", "source", "")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.changeRequests[0].Ref; got != "#34<U+202E>" {
		t.Errorf("the ref is %q", got)
	}
}

// TestEachEntryHasTheMergeStateOfItsFolder is the entries of a run whose working folder has a
// base: the working folder's entry has its branch base and the run's extensions, the entry of
// a folder with no base none, and an entry whose folder the branch lacks no member at all.
// Each folder keeps the extensions and commands it read, "." gets the run's, and an entry with
// no extensions gets {}.
func TestEachEntryHasTheMergeStateOfItsFolder(t *testing.T) {
	branch := &preparation.WorkBranch{Base: &preparation.BranchBase{Commit: "aaaa", Tree: "bbbb"}, Repositories: []preparation.WorkRepository{
		{Path: "acme/shop", Dir: ".", DefaultBranch: "main"},
		{Path: "acme/shop", Dir: ".qory/change-requests/r-35", Listed: true, NoBase: true},
	}}
	run := map[string]any{"team": map[string]any{"lint": "make lint"}}
	folder := map[string]any{"team": map[string]any{"lint": "npm run lint"}}
	entries := []changeRequestEntry{{Name: "r-34", Folder: "."}, {Name: "r-35", Folder: ".qory/change-requests/r-35", HarnessExtensions: folder}, {Name: "r-36", Folder: ".qory/change-requests/r-36", MergeStart: "cccc"}}
	commands := config.Commands{Test: "make test"}
	entries[1].Commands = config.Commands{Test: "npm test"}
	got := changeRequestInputs(entries, branch, run, commands)
	want := []changeRequestEntry{
		{Name: "r-34", Folder: ".", BranchBase: &inputBase{Commit: "aaaa", Tree: "bbbb"}, HarnessExtensions: run, Commands: commands},
		{Name: "r-35", Folder: ".qory/change-requests/r-35", HarnessExtensions: folder, Commands: config.Commands{Test: "npm test"}},
		{Name: "r-36", Folder: ".qory/change-requests/r-36", HarnessExtensions: map[string]any{}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the entries are %+v\nwant %+v", got, want)
	}
	if entries[2].MergeStart != "cccc" {
		t.Error("the entries of the run changed")
	}
}

// TestTheNextSessionRequestHasEachFoldersFacts is the facts of the folders of two change
// requests besides the working folder: after a session, each has its head, and the one whose
// base merged its merge too; before the first session, each is listed, with no head, and the
// one with no merge by its name alone.
func TestTheNextSessionRequestHasEachFoldersFacts(t *testing.T) {
	branch := &preparation.WorkBranch{Repositories: []preparation.WorkRepository{
		{Path: "acme/shop", Dir: ".", Commit: "aaaa"},
		{Path: "acme/shop", Dir: ".qory/change-requests/r-35", Listed: true, Name: "r-35", Commit: "bbbb"},
		{Path: "acme/lib", Dir: ".qory/repositories/acme/lib", ReadOnly: true, Commit: "cccc"},
		{Path: "acme/shop", Dir: ".qory/change-requests/r-36", Listed: true, Name: "r-36", Commit: "dddd"},
	}}
	results := map[int]preparation.MergeResult{3: {State: preparation.MergeMerged, BaseVersion: "eeee", DraftVersion: "ffff"}}
	after := folderFacts(branch, results, true)
	want := []contracts.NextSessionChangeRequest{{Name: "r-35", DraftVersion: "bbbb"}, {Name: "r-36", DraftVersion: "ffff", Base: "merged", BaseVersion: "eeee"}}
	if !reflect.DeepEqual(after, want) {
		t.Errorf("after a session: %+v\nwant %+v", after, want)
	}
	// A name that qory makes passes the request's schema.
	odd := changeRequestName("Acme/Shop..", "#35: Fix the CART (again) "+strings.Repeat("x", 80))
	if _, err := provisioner.NextSessionBody(1, "succeeded", "", provisioner.DraftFacts{ChangeRequests: []contracts.NextSessionChangeRequest{{Name: odd, DraftVersion: "bbbb"}}}); err != nil {
		t.Errorf("the request with the folder %s: %v", odd, err)
	}
	// A held merge runs in no folder: each folder has its head and no base, as the top level.
	for _, f := range folderFacts(branch, nil, true) {
		if f.Base != "" || f.BaseVersion != "" {
			t.Errorf("with the merge held: %+v", f)
		}
	}
	before := folderFacts(branch, results, false)
	wantBefore := []contracts.NextSessionChangeRequest{{Name: "r-35"}, {Name: "r-36", Base: "merged", BaseVersion: "eeee"}}
	if !reflect.DeepEqual(before, wantBefore) {
		t.Errorf("before the first session: %+v\nwant %+v", before, wantBefore)
	}
}

// TestALinkOnTheWayToAChangeRequestsFolderStopsItsReads is a working folder whose .qory,
// .qory/change-requests or folder of a change request is a link to a folder outside it: the
// scope check clones nothing from the folder, and the review reads nothing from it.
func TestALinkOnTheWayToAChangeRequestsFolderStopsItsReads(t *testing.T) {
	const folder = ".qory/change-requests/r-35"
	for _, link := range []string{".qory", ".qory/change-requests", folder} {
		t.Run(link, func(t *testing.T) {
			cwd, outside := t.TempDir(), t.TempDir()
			if err := os.MkdirAll(filepath.Join(cwd, filepath.FromSlash(folder), ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			at := filepath.Join(cwd, filepath.FromSlash(link))
			moved := filepath.Join(outside, "moved")
			if err := os.Rename(at, moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(moved, at); err != nil {
				t.Fatal(err)
			}
			branch := &preparation.WorkBranch{Repositories: []preparation.WorkRepository{
				{Path: "acme/shop", Dir: "."},
				{Path: "acme/shop", Dir: folder, Listed: true, Name: "r-35", Commit: strings.Repeat("a", 40), Head: strings.Repeat("b", 40)},
			}}
			cause := "it has the link " + link + ", and git would read and write through that link"
			err := (&runPushChecks{}).scopeCheck(t.Context(), branch, cwd)
			var stop *scopeStop
			if !errors.As(err, &stop) || stop.code != contracts.EndCodeRepositoryCheckFailed || !strings.Contains(stop.text, "Repository acme/shop.\n  Cause: "+cause+".") {
				t.Errorf("the scope check: %v", err)
			}
			if _, err := listedReviews(branch, cwd); err == nil || err.Error() != reviewLinkStop(link) {
				t.Errorf("the review: %v, want %s", err, reviewLinkStop(link))
			}
		})
	}
}

// reviewLinkStop is the stop of a review of acme/shop on the link link on the way to a
// change request's folder.
func reviewLinkStop(link string) string {
	return "Take the work item in again in Qory Apiary: the check of repository acme/shop failed,\n  so the review did not start\n" +
		"  It has the link " + link + ", and git would read and write through that link" + codeUsed
}

// proxyRun is an openedRun whose host proxy starts and reaches nothing.
type proxyRun struct{ openedRun }

func (proxyRun) HostProxy() (hostProxy, error) {
	return hostProxy{close: func() error { return nil }}, nil
}

// TestALinkLeftAfterTheReviewPlanStopsItsReads is a review whose plan was made with the
// folder of a change request in the working folder, and a link in the folder's place when
// the review fetches the folder's base and when it copies the folder's commit: a setup or a
// session wrote the working folder meanwhile. The link is to a repository that has the
// commits, so the fetch would find the base there, and the copy would read it. Each step
// stops before it reads the folder.
func TestALinkLeftAfterTheReviewPlanStopsItsReads(t *testing.T) {
	const folder = ".qory/change-requests/r-35"
	cwd, outside := t.TempDir(), filepath.Join(t.TempDir(), "moved")
	base := newRepo(t, outside, "page.md", "one\n")
	if err := os.MkdirAll(filepath.Join(cwd, ".qory", "change-requests"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(cwd, filepath.FromSlash(folder))); err != nil {
		t.Fatal(err)
	}
	copied, err := reviewcopy.New(filepath.Join(t.TempDir(), "review-copy-2-cr-r-35"))
	if err != nil {
		t.Fatal(err)
	}
	listed := []listedReview{{name: "r-35", dir: folder, path: "acme/shop", commit: base, base: base, fromLedger: true,
		source: filepath.Join(cwd, filepath.FromSlash(folder), ".git"), copy: copied}}
	p := &reviewJoinPlan{cwd: cwd, system: "git.example.com", listed: listed}
	if err := p.fetchBase(t.Context(), proxyRun{}, io.Discard); err == nil || err.Error() != reviewLinkStop(folder) {
		t.Errorf("the fetch of the base: %v, want %s", err, reviewLinkStop(folder))
	}
	was := runGitContainer
	t.Cleanup(func() { runGitContainer = was })
	ran := 0
	runGitContainer = func(context.Context, gitContainer) (int, error) {
		ran++
		return 1, nil
	}
	spec := &runSpec{}
	spec.RunID = "r1"
	if err := p.copyListed(t.Context(), copyRun{}, spec, io.Discard); err == nil || err.Error() != reviewLinkStop(folder) || ran != 0 {
		t.Errorf("the copy: %v after %d containers, want no container and %s", err, ran, reviewLinkStop(folder))
	}
}

// TestAFolderWithBothFileNamesOrALinkStopsTheRun is the folder of a change request whose start
// commit has a qory.yaml and a harness.yaml, then one whose qory.yaml is a link: each read
// stops as an input mistake, the first with the refusal of a folder that has both and the
// folder's path, the second with the file's path and the change request.
func TestAFolderWithBothFileNamesOrALinkStopsTheRun(t *testing.T) {
	const dir = ".qory/change-requests/r-35"
	read := func(t *testing.T, files map[string]string, links map[string]string) error {
		t.Helper()
		cwd := t.TempDir()
		folder := filepath.Join(cwd, filepath.FromSlash(dir))
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		gitIn(t, folder, "init", "--quiet")
		for name, text := range files {
			if err := os.WriteFile(filepath.Join(folder, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for name, to := range links {
			if err := os.Symlink(to, filepath.Join(folder, name)); err != nil {
				t.Fatal(err)
			}
		}
		gitIn(t, folder, "add", "-A")
		gitIn(t, folder, "commit", "--quiet", "-m", "Start")
		branch := &preparation.WorkBranch{Repositories: []preparation.WorkRepository{{Dir: dir, Listed: true, Commit: gitIn(t, folder, "rev-parse", "HEAD")}}}
		r := &codeRun{changeRequests: []changeRequestEntry{{Name: "r-35", Folder: dir, Ref: "#35"}}}
		return r.readFolderExtensions(t.Context(), branch, cwd)
	}
	const text = "harness:\n  extensions: {}\n"
	err := read(t, map[string]string{"qory.yaml": text, "harness.yaml": text}, nil)
	if err == nil || ExitCode(err) != ExitInput || !strings.HasPrefix(err.Error(), "Remove qory.yaml or harness.yaml.") || !strings.Contains(err.Error(), dir+" at commit ") {
		t.Errorf("both names: %v", err)
	}
	err = read(t, map[string]string{"settings.yaml": text}, map[string]string{"qory.yaml": "settings.yaml"})
	if err == nil || ExitCode(err) != ExitInput || !strings.HasPrefix(err.Error(), "Make qory.yaml a regular file of at most 1 MiB in change request #35: ") ||
		!strings.Contains(err.Error(), "as a link") {
		t.Errorf("a link: %v", err)
	}
}

// TestAFoldersCommandsAreReadAtItsStartCommit is the folder of a change request whose start
// commit's qory.yaml sets commands, and a later commit and the working tree that set others:
// the entry has the commands and the extensions of the start commit.
func TestAFoldersCommandsAreReadAtItsStartCommit(t *testing.T) {
	const dir = ".qory/change-requests/r-35"
	cwd := t.TempDir()
	folder := filepath.Join(cwd, filepath.FromSlash(dir))
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(folder, "qory.yaml")
	write := func(text string) {
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, folder, "init", "--quiet")
	write("commands:\n  install: npm ci\n  test: npm test\nharness:\n  extensions: {team: {lint: npm run lint}}\n")
	gitIn(t, folder, "add", "-A")
	gitIn(t, folder, "commit", "--quiet", "-m", "Start")
	start := gitIn(t, folder, "rev-parse", "HEAD")
	write("commands:\n  test: make later\n")
	gitIn(t, folder, "commit", "--quiet", "-am", "Later")
	write("commands:\n  test: make work\n")
	branch := &preparation.WorkBranch{Repositories: []preparation.WorkRepository{{Dir: dir, Listed: true, Commit: start}}}
	r := &codeRun{changeRequests: []changeRequestEntry{{Name: "r-35", Folder: dir, Ref: "#35"}}}
	if err := r.readFolderExtensions(t.Context(), branch, cwd); err != nil {
		t.Fatal(err)
	}
	e := r.changeRequests[0]
	if want := (config.Commands{Install: "npm ci", Test: "npm test"}); e.Commands != want {
		t.Errorf("the commands are %+v, want %+v", e.Commands, want)
	}
	if want := map[string]any{"team": map[string]any{"lint": "npm run lint"}}; !reflect.DeepEqual(e.HarnessExtensions, want) {
		t.Errorf("the extensions are %v, want %v", e.HarnessExtensions, want)
	}
}
