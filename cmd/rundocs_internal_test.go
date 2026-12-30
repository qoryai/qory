package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/render"
	"github.com/qoryai/qory/internal/report"
	"github.com/qoryai/qory/internal/stack"
)

// TestASetupPastItsLimitNamesItsStep is the line of a run whose setup passed its limit
// of 30 minutes: for each step, line 1 is the fix, with at most 100 characters with
// "qory run: ", which is longer than "✗ ", and the cause names the step, then the runtime
// and the limit. A dispatched run shows the cause alone, whose line 1 has at most 100
// characters too, also for a runtime not known yet or with a long name, and no line names
// Qory Apiary. A step of a run's build has a separate limit, which the last line says
// of the step's part in place of the runtime.
func TestASetupPastItsLimitNamesItsStep(t *testing.T) {
	if setupLimit != 30*time.Minute {
		t.Errorf("the setup's limit is %s, want 30m0s", setupLimit)
	}
	runtimes := map[string]string{"claude": "claude", "": "the agent", "a-runtime-with-a-name-of-forty-characters": "a-runtime-with-a-name-of-forty-characters"}
	for step := stepNone; step <= stepStepSources; step++ {
		s, ok := setupSteps[step]
		if !ok {
			t.Fatalf("step %d has no name", step)
		}
		if step == stepWalledHome {
			// Its texts have the title of the runtime, and only a run of such a runtime has it.
			got, want := setupPassed(step, "codex", 30*time.Minute, false).Error(), "check your cache directory's disk, or use fewer or smaller Codex skills, rules and agents\nthe run was cancelled during the write of the Codex home:\nthe steps before codex starts may take at most 30 minutes"
			if got != want {
				t.Errorf("step %d:\ngot  %q\nwant %q", step, got, want)
			}
			continue
		}
		for runtime, shown := range runtimes {
			cause := "the run was cancelled during " + s.name + ":\nthe steps before " + shown + " starts may take at most 30 minutes"
			if s.limited != "" {
				cause = "the run was cancelled during " + s.name + ":\n" + s.limited + " may take at most 30 minutes"
			}
			for _, dispatched := range []bool{false, true} {
				got := setupPassed(step, runtime, 30*time.Minute, dispatched).Error()
				want := s.fix + "\n" + cause
				if dispatched {
					want = cause
				}
				if got != want {
					t.Errorf("step %d, %q, dispatched %v:\ngot  %q\nwant %q", step, runtime, dispatched, got, want)
				}
				first, _, _ := strings.Cut(got, "\n")
				if n := len("qory run: " + first); n > 100 {
					t.Errorf("step %d, %q, dispatched %v: line 1 has %d characters with qory run: %q", step, runtime, dispatched, n, first)
				}
				if strings.Contains(got, "Qory Apiary") || strings.HasSuffix(got, ".") {
					t.Errorf("step %d, %q, dispatched %v: %q", step, runtime, dispatched, got)
				}
			}
		}
	}
	if got, want := setupPassed(stepFetch, "", time.Second, true).Error(), "the run was cancelled during the fetch of the run's repositories:\nthe steps before the agent starts may take at most 1s"; got != want {
		t.Errorf("a setup past a limit of 1s before the runtime is known:\ngot  %q\nwant %q", got, want)
	}
}

// TestALimitIsShownInMinutes is [limitText]: whole minutes in words, one minute singular,
// and any other limit as Go writes it.
func TestALimitIsShownInMinutes(t *testing.T) {
	for d, want := range map[time.Duration]string{
		time.Minute:      "1 minute",
		15 * time.Minute: "15 minutes",
		time.Hour:        "60 minutes",
		90 * time.Second: "1m30s",
		time.Second:      "1s",
	} {
		if got := limitText(d); got != want {
			t.Errorf("limitText(%s) is %q, want %q", d, got, want)
		}
	}
}

// TestAWalledRunFromARunCodeWithAMountOfQorysCacheFolderStops is a walled run from a
// run code, its harness hidden or shown, with a mount from wall.mounts or --mount: a
// mount that is qory's folder in the cache directory, contains it, lies inside it, or
// is a link to it or to a folder above it stops the run, exit 2, before the harness is
// fetched; qory writes the harness reports of runs from a run code there. Another mount
// passes.
func TestAWalledRunFromARunCodeWithAMountOfQorysCacheFolderStops(t *testing.T) {
	isolate(t)
	base, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(base, "qory")
	inside := filepath.Join(cache, "homes", "app-1a2b3c4d")
	if err := os.MkdirAll(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	link, above := filepath.Join(other, "cache"), filepath.Join(other, "above")
	if err := os.Symlink(cache, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(base), above); err != nil {
		t.Fatal(err)
	}
	// The home is the default one, which lies inside the cache folder and passes.
	home, report := inside, inside+"-report.json"
	named, reference := codeRunHidden(t, true), codeRunHidden(t, false)
	if named.named == nil || reference.named != nil {
		t.Fatalf("the hidden harness is named %+v; the shown one %+v", named.named, reference.named)
	}
	for _, c := range []struct{ path, how string }{
		{cache, "is"}, {base, "contains"}, {filepath.Dir(base), "contains"}, {inside, "lies inside"}, {link, "is"}, {above, "contains"},
	} {
		for _, from := range []string{"wall.mounts in forager.yaml", "--mount"} {
			err := named.reportExposed(home, report, []givenMount{{path: other, from: "--mount"}, {path: c.path, from: from}})
			want := "remove " + c.path + " from " + from + ": it " + c.how + " " + cache + ", where qory writes the harness report of each run with a run key or a run code that has no --home or harness.home, and the agent's container has every mount; the code is used"
			if err == nil || err.Error() != want {
				t.Errorf("the mount %s from %s: got %v\nwant %s", c.path, from, err, want)
			} else if code := ExitCode(err); code != 2 {
				t.Errorf("the mount %s from %s: exit %d, want 2", c.path, from, code)
			}
			if got, want := reference.reportExposed(home, report, []givenMount{{path: c.path, from: from}}), named.reportExposed(home, report, []givenMount{{path: c.path, from: from}}); got == nil || got.Error() != want.Error() {
				t.Errorf("a shown harness with the mount %s: %v, want %v", c.path, got, want)
			}
		}
	}
	if err := named.reportExposed(home, report, []givenMount{{path: other, from: "--mount"}, {path: filepath.Join(base, "other"), from: "--mount"}}); err != nil {
		t.Errorf("mounts outside %s: %v, want none", cache, err)
	}
}

// codeRunHidden is the run of documents with the workflow example and harness_hidden
// set to hidden, as [codeRunOf] reads them.
func codeRunHidden(t *testing.T, hidden bool) *codeRun {
	t.Helper()
	r, err := codeRunOf(contracts.Documents{Inputs: json.RawMessage(`{}`), Workflow: "example", HarnessHidden: &hidden, RunSettings: &contracts.RunSettings{Runtime: "claude"}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestAMountInAnotherLetterCaseOfQorysCacheFolderStops is a mount of a folder above
// qory's cache folder, and of the folder itself, written in another letter case, on a
// disk that ignores case, as APFS does by default on macOS: each is the same folder, so
// it stops the run. On a disk that keeps case apart, the test is skipped.
func TestAMountInAnotherLetterCaseOfQorysCacheFolderStops(t *testing.T) {
	isolate(t)
	base, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(base, "qory")
	if err := os.MkdirAll(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	upper := filepath.Join(filepath.Dir(base), strings.ToUpper(filepath.Base(base)))
	if upper == base {
		upper = filepath.Join(filepath.Dir(base), strings.ToLower(filepath.Base(base)))
	}
	if _, err := os.Stat(upper); err != nil {
		t.Skipf("the disk of %s keeps letter case apart: %v", base, err)
	}
	named := codeRunHidden(t, true)
	for _, c := range []struct{ path, how string }{
		{upper, "contains"}, {filepath.Join(upper, "QORY"), "is"}, {filepath.Join(upper, "Qory", "Homes"), "lies inside"},
	} {
		err := named.reportExposed(filepath.Join(t.TempDir(), "app-1a2b3c4d"), filepath.Join(t.TempDir(), "app-1a2b3c4d-report.json"), []givenMount{{path: c.path, from: "--mount"}})
		want := "remove " + c.path + " from --mount: it " + c.how + " " + cache + ", where qory writes the harness report of each run with a run key or a run code that has no --home or harness.home, and the agent's container has every mount; the code is used"
		if err == nil || err.Error() != want {
			t.Errorf("the mount %s: got %v\nwant %s", c.path, err, want)
		}
	}
}

// upperBase is path with its last name in upper case, and in lower case when it is in
// upper case already; "" on a disk that keeps letter case apart, where the two are not
// one file.
func upperBase(path string) string {
	other := filepath.Join(filepath.Dir(path), strings.ToUpper(filepath.Base(path)))
	if other == path {
		other = filepath.Join(filepath.Dir(path), strings.ToLower(filepath.Base(path)))
	}
	if a, errA := os.Stat(path); errA == nil {
		if b, errB := os.Stat(other); errB == nil && os.SameFile(a, b) {
			return other
		}
	}
	return ""
}

// TestAWalledRunFromARunCodeWithAMountOfItsReportStops is a walled run from a run code,
// its harness hidden or shown, whose home --home or harness.home sets outside qory's
// cache folder, with a mount from wall.mounts or --mount that is the harness report
// beside the home or contains it, directly, through a link or in another letter case:
// the run stops, exit 2, before the harness is fetched. The home itself and a sibling
// folder pass.
func TestAWalledRunFromARunCodeWithAMountOfItsReportStops(t *testing.T) {
	isolate(t)
	homes := filepath.Join(t.TempDir(), "homes")
	home := filepath.Join(homes, "app-1a2b3c4d")
	report := home + "-report.json"
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(report, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	link := filepath.Join(other, "homes")
	if err := os.Symlink(homes, link); err != nil {
		t.Fatal(err)
	}
	named, reference := codeRunHidden(t, true), codeRunHidden(t, false)
	cases := []struct{ path, how string }{
		{homes, "contains"}, {filepath.Dir(homes), "contains"}, {report, "is"}, {link, "contains"},
	}
	if upper := upperBase(homes); upper != "" {
		cases = append(cases, struct{ path, how string }{upper, "contains"})
	}
	for _, c := range cases {
		for _, from := range []string{"wall.mounts in forager.yaml", "--mount"} {
			err := named.reportExposed(home, report, []givenMount{{path: other + "-none", from: "--mount"}, {path: c.path, from: from}})
			want := "remove " + c.path + " from " + from + ": it " + c.how + " " + report + ", the harness report of this run, and the agent's container has every mount; the code is used"
			if err == nil || err.Error() != want {
				t.Errorf("the mount %s from %s: got %v\nwant %s", c.path, from, err, want)
			} else if code := ExitCode(err); code != 2 {
				t.Errorf("the mount %s from %s: exit %d, want 2", c.path, from, code)
			}
			if got, want := reference.reportExposed(home, report, []givenMount{{path: c.path, from: from}}), named.reportExposed(home, report, []givenMount{{path: c.path, from: from}}); got == nil || got.Error() != want.Error() {
				t.Errorf("a shown harness with the mount %s: %v, want %v", c.path, got, want)
			}
		}
	}
	sibling := filepath.Join(homes, "other")
	if err := os.MkdirAll(sibling, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := named.reportExposed(home, report, []givenMount{{path: home, from: "--mount"}, {path: sibling, from: "--mount"}}); err != nil {
		t.Errorf("the home and a folder beside the report: %v, want none", err)
	}
}

// reportDetail is line 2 of the stop for a folder that contains the harness report.
const reportDetail = "That file is the harness report of this run, which qory writes"

// longStop is the text of a stop of [codeRun.readExposed] whose line 1 has the paths of
// two folders, so that it has more than 100 characters after "qory run: ": lead is line 1
// up to its comma, then line 2 is "so the run did not start", and detail is line 3.
func longStop(t *testing.T, lead, detail string) string {
	t.Helper()
	if len("qory run: ")+len(lead)+len(" so the run did not start") <= 100 {
		t.Fatalf("line 1 %q is not longer than 100 characters, so the stop does not wrap", lead)
	}
	return lead + "\n  so the run did not start\n  " + detail + "; the code is used"
}

// TestAWalledRunFromARunCodeInACheckoutThatExposesAReportStops is a walled run from a
// run code, its harness hidden or shown, in a checkout that contains qory's cache
// folder, such as ~ on Linux, lies inside it, or contains the harness report beside the
// home, directly, through a link or in another letter case: the checkout is mounted
// writable into the agent's container, so the run stops, exit 2, before the harness is
// fetched. A checkout beside the folder passes.
func TestAWalledRunFromARunCodeInACheckoutThatExposesAReportStops(t *testing.T) {
	isolate(t)
	base, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(base, "qory")
	inside := filepath.Join(cache, "work", "app")
	if err := os.MkdirAll(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	home := os.Getenv("HOME")
	links := t.TempDir()
	linkHome := filepath.Join(links, "home")
	if err := os.Symlink(home, linkHome); err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(t.TempDir(), "homes", "app-1a2b3c4d-report.json")
	named, reference := codeRunHidden(t, true), codeRunHidden(t, false)
	type checkoutCase struct{ root, want string }
	inCache := func(root, how string) checkoutCase {
		return checkoutCase{root, longStop(t, "The checkout "+root+" "+how+" "+cache+",", "qory writes harness reports in "+cache)}
	}
	cases := []checkoutCase{
		inCache(home, "contains"), inCache(linkHome, "contains"),
		inCache(cache, "is"), inCache(inside, "lies inside"),
	}
	if upper := upperBase(home); upper != "" {
		cases = append(cases, inCache(upper, "contains"))
	}
	work := t.TempDir()
	withReport := filepath.Join(work, "homes", "app-1a2b3c4d-report.json")
	if err := os.MkdirAll(filepath.Dir(withReport), 0o700); err != nil {
		t.Fatal(err)
	}
	linkWork := filepath.Join(links, "work")
	if err := os.Symlink(work, linkWork); err != nil {
		t.Fatal(err)
	}
	ofReport := func(root string) checkoutCase {
		return checkoutCase{root, longStop(t, "The checkout "+root+" contains "+withReport+",", reportDetail)}
	}
	reported := []checkoutCase{ofReport(work), ofReport(linkWork)}
	if upper := upperBase(work); upper != "" {
		reported = append(reported, ofReport(upper))
	}
	for _, c := range cases {
		check := func(r *codeRun, rep string) error { return r.readExposed(c.root, c.root, rep) }
		if err := check(named, report); err == nil || err.Error() != c.want || ExitCode(err) != 2 {
			t.Errorf("the checkout %s: got %v (exit %d)\nwant %s", c.root, err, ExitCode(err), c.want)
		}
		if got, want := check(reference, report), check(named, report); got == nil || got.Error() != want.Error() {
			t.Errorf("a shown harness in the checkout %s: %v, want %v", c.root, got, want)
		}
	}
	for _, c := range reported {
		if err := named.readExposed(c.root, c.root, withReport); err == nil || err.Error() != c.want || ExitCode(err) != 2 {
			t.Errorf("the checkout %s: got %v (exit %d)\nwant %s", c.root, err, ExitCode(err), c.want)
		}
	}
	if err := named.readExposed(filepath.Join(base, "other"), filepath.Join(base, "other"), report); err != nil {
		t.Errorf("a checkout beside %s: %v, want none", cache, err)
	}
}

// TestEncloseListsTheMountsOfWallMountsAndMount is the mounts of wall.mounts and --mount
// that a walled run's guard of the harness reports checks, each with where it is set:
// not the checkout, which the guard checks by its root, and not the home, mounted
// read-only, which the guard lets pass.
func TestEncloseListsTheMountsOfWallMountsAndMount(t *testing.T) {
	fromFile, fromFlag := t.TempDir(), t.TempDir()
	r := &config.Forager{Wall: &config.ForagerWall{Adapter: config.WallDocker, Image: "example.com/agent:1", Helper: "/opt/qory/qory-linux", Mounts: []config.ForagerMount{{Path: fromFile, ReadOnly: true}}}}
	var spec runSpec
	if err := enclose(&spec, r, wallOptions{mounts: []string{fromFlag}}, "", false, "/usr/local/bin/qory", t.TempDir(), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	want := []givenMount{{path: fromFile, from: "wall.mounts in forager.yaml"}, {path: fromFlag, from: "--mount"}}
	if !reflect.DeepEqual(spec.given, want) {
		t.Errorf("given %v, want %v", spec.given, want)
	}
	var unwalled runSpec
	if err := enclose(&unwalled, &config.Forager{}, wallOptions{}, "", false, "/usr/local/bin/qory", t.TempDir(), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if unwalled.given != nil {
		t.Errorf("without a wall, given %v, want none", unwalled.given)
	}
}

// TestAWalledRunFromARunCodeFromAWorkingFolderThatExposesAReportStops is a walled run
// from a run code, its harness hidden or shown, from a working folder outside the
// checkout, as --home sets when it names a composed home whose report lists another
// checkout: a working folder that contains qory's cache folder, such as ~ on Linux,
// lies inside it, or contains this run's harness report, directly, through a link or in
// another letter case, stops the run, exit 2, before the harness is fetched: Forager
// mounts the working folder writable. A working folder beside the cache folder passes.
func TestAWalledRunFromARunCodeFromAWorkingFolderThatExposesAReportStops(t *testing.T) {
	isolate(t)
	base, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(base, "qory")
	inside := filepath.Join(cache, "work", "app")
	if err := os.MkdirAll(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	userHome := os.Getenv("HOME")
	links := t.TempDir()
	linkHome := filepath.Join(links, "home")
	if err := os.Symlink(userHome, linkHome); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	report := filepath.Join(t.TempDir(), "homes", "app-1a2b3c4d-report.json")
	named, reference := codeRunHidden(t, true), codeRunHidden(t, false)
	type cwdCase struct{ cwd, want string }
	inCache := func(cwd, how string) cwdCase {
		return cwdCase{cwd, longStop(t, "The working folder "+cwd+" "+how+" "+cache+",", "qory writes harness reports in "+cache)}
	}
	cases := []cwdCase{
		inCache(userHome, "contains"), inCache(linkHome, "contains"),
		inCache(cache, "is"), inCache(inside, "lies inside"),
	}
	if upper := upperBase(userHome); upper != "" {
		cases = append(cases, inCache(upper, "contains"))
	}
	for _, c := range cases {
		if err := named.readExposed(root, c.cwd, report); err == nil || err.Error() != c.want || ExitCode(err) != 2 {
			t.Errorf("the working folder %s: got %v (exit %d)\nwant %s", c.cwd, err, ExitCode(err), c.want)
		}
		if got, want := reference.readExposed(root, c.cwd, report), named.readExposed(root, c.cwd, report); got == nil || got.Error() != want.Error() {
			t.Errorf("a shown harness from the working folder %s: %v, want %v", c.cwd, got, want)
		}
	}
	work := t.TempDir()
	withReport := filepath.Join(work, "homes", "app-1a2b3c4d-report.json")
	if err := os.MkdirAll(filepath.Dir(withReport), 0o700); err != nil {
		t.Fatal(err)
	}
	linkWork := filepath.Join(links, "work")
	if err := os.Symlink(work, linkWork); err != nil {
		t.Fatal(err)
	}
	reported := []string{work, linkWork}
	if upper := upperBase(work); upper != "" {
		reported = append(reported, upper)
	}
	for _, cwd := range reported {
		want := longStop(t, "The working folder "+cwd+" contains "+withReport+",", reportDetail)
		if err := named.readExposed(root, cwd, withReport); err == nil || err.Error() != want || ExitCode(err) != 2 {
			t.Errorf("the working folder %s: got %v (exit %d)\nwant %s", cwd, err, ExitCode(err), want)
		}
	}
	if err := named.readExposed(root, filepath.Join(base, "other"), report); err != nil {
		t.Errorf("a working folder beside %s: %v, want none", cache, err)
	}
}

// TestAWalledRunFromARunCodeWithAHomeThatContainsQorysCacheFolderStops is a walled run
// from a run code, its harness hidden or shown, with a home that is or contains qory's
// cache folder, directly, through a link or in another letter case: the home is mounted
// read-only, and the folder contains other runs' harness reports, so the run stops,
// exit 2, before the harness is fetched. The default home under <cache>/qory/homes
// passes.
func TestAWalledRunFromARunCodeWithAHomeThatContainsQorysCacheFolderStops(t *testing.T) {
	isolate(t)
	base, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(base, "qory")
	defaultHome := filepath.Join(cache, "homes", "app-1a2b3c4d")
	if err := os.MkdirAll(defaultHome, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "cache")
	if err := os.Symlink(base, link); err != nil {
		t.Fatal(err)
	}
	named, reference := codeRunHidden(t, true), codeRunHidden(t, false)
	cases := []struct{ home, where string }{
		{cache, "other than"}, {base, "that does not contain"}, {filepath.Dir(base), "that does not contain"}, {link, "that does not contain"},
	}
	if upper := upperBase(base); upper != "" {
		cases = append(cases, struct{ home, where string }{upper, "that does not contain"})
	}
	for _, c := range cases {
		report := c.home + "-report.json"
		err := named.reportExposed(c.home, report, nil)
		want := "set --home or harness.home to a folder " + c.where + " " + cache + ": the home " + c.home + " is mounted read-only into the agent's container, and qory writes the harness report of each run with a run key or a run code that has no --home or harness.home under " + cache + "; the code is used"
		if err == nil || err.Error() != want || ExitCode(err) != 2 {
			t.Errorf("the home %s: got %v (exit %d)\nwant %s", c.home, err, ExitCode(err), want)
		}
		if got, want := reference.reportExposed(c.home, report, nil), named.reportExposed(c.home, report, nil); got == nil || got.Error() != want.Error() {
			t.Errorf("a shown harness with the home %s: %v, want %v", c.home, got, want)
		}
	}
	if err := named.reportExposed(defaultHome, defaultHome+"-report.json", nil); err != nil {
		t.Errorf("the default home %s: %v, want none", defaultHome, err)
	}
}

// TestARunCodesLinesShowTheHarnessByItsPhrase is documents with the workflow example: the
// start and missing-workflow lines show the workspace's harness for a run with a harness
// document, and the checkout's harness for one without, hidden or shown.
func TestARunCodesLinesShowTheHarnessByItsPhrase(t *testing.T) {
	doc := &contracts.HarnessDocument{Harness: contracts.HarnessSection{Extends: &contracts.HarnessBase{Git: "https://code.example.com/team/stacks", Ref: "release-7", Path: "stacks/core"}}}
	for _, hidden := range []bool{true, false} {
		for harness, phrase := range map[*contracts.HarnessDocument]string{doc: "the workspace's harness", nil: "the checkout's harness"} {
			r, err := codeRunOf(contracts.Documents{Inputs: json.RawMessage(`{}`), Harness: harness, Workflow: "example", HarnessHidden: &hidden, RunSettings: &contracts.RunSettings{Runtime: "claude"}})
			if err != nil {
				t.Fatal(err)
			}
			if (r.named != nil) != hidden || (r.harness != nil) != (harness != nil) {
				t.Errorf("hidden %v: named %+v, harness %q", hidden, r.named, r.harness)
			}
			_, missing := r.workflowArgs("claude", report.Report{}, "", "")
			for _, c := range []struct{ got, want string }{
				{r.startLine("run_1"), "qory run: the run run_1 starts the workflow example of " + phrase + " on claude"},
				{fmt.Sprint(missing), "add a skill workflow-example to " + phrase + ", or set another workflow in Qory Apiary: the composed harness has no skill or command workflow-example or example (workflow_not_in_harness); the code is used"},
			} {
				if c.got != c.want {
					t.Errorf("hidden %v: got  %q\nwant %q", hidden, c.got, c.want)
				}
			}
		}
	}
}

// TestTheStartLineShowsTheProcessAndWhatStartedIt is documents with a process, a trigger and
// started_by: the start line and the line of a later session end with them, and documents
// with none show no more than before.
func TestTheStartLineShowsTheProcessAndWhatStartedIt(t *testing.T) {
	start := "qory run: the run run_1 starts the workflow example of the checkout's harness on claude"
	for _, c := range []struct {
		trigger   string
		process   *contracts.RunProcess
		startedBy *contracts.StartedBy
		want      string
	}{
		{"", nil, nil, ""},
		{contracts.TriggerTakeIn, &contracts.RunProcess{ID: "pr_6t2m9k4v0q", Stage: "st_8w3k0q9t2v"}, nil,
			", process pr_6t2m9k4v0q at stage st_8w3k0q9t2v, trigger take_in"},
		{contracts.TriggerEvent, &contracts.RunProcess{ID: "pr_6t2m9k4v0q", Stage: "st_8w3k0q9t2v"}, &contracts.StartedBy{Event: "case.replied"},
			", process pr_6t2m9k4v0q at stage st_8w3k0q9t2v, trigger event case.replied"},
		{contracts.TriggerProcess, &contracts.RunProcess{ID: "pr_6t2m9k4v0q", Stage: "st_8w3k0q9t2v"},
			&contracts.StartedBy{Run: "0b7f5e2c-4a3d-4e8b-9c1f-2d6a8b0e4f31", Process: "pr_2m8k4v0q6t"},
			", process pr_6t2m9k4v0q at stage st_8w3k0q9t2v, trigger process from run 0b7f5e2c-4a3d-4e8b-9c1f-2d6a8b0e4f31 of process pr_2m8k4v0q6t"},
	} {
		hidden := false
		r, err := codeRunOf(contracts.Documents{Inputs: json.RawMessage(`{}`), Workflow: "example", HarnessHidden: &hidden, RunSettings: &contracts.RunSettings{Runtime: "claude"},
			Trigger: c.trigger, Process: c.process, StartedBy: c.startedBy})
		if err != nil {
			t.Fatal(err)
		}
		if got := r.startLine("run_1"); got != start+c.want {
			t.Errorf("got  %q\nwant %q", got, start+c.want)
		}
		if got, want := fmt.Sprintf(textLaterStarts, 2, r.workflow, r.runtime)+r.processText(), "session 2 starts the workflow example on claude"+c.want; got != want {
			t.Errorf("got  %q\nwant %q", got, want)
		}
	}
}

// TestAMissingWorkflowEndsTheRunWithItsReason is workflowArgs for a harness with no skill
// or command example: a [*reasonError] of workflow_not_in_harness, whose line shows the
// checkout's harness with the target's path, as the repository when the target is on
// the system of the run's repositories and as the target on any other, and the
// workspace's harness without it.
func TestAMissingWorkflowEndsTheRunWithItsReason(t *testing.T) {
	const fix = "add a skill workflow-example to "
	const cause = ", or set another workflow in Qory Apiary: the composed harness has no skill or command workflow-example or example (workflow_not_in_harness); the code is used"
	doc := &contracts.HarnessDocument{Harness: contracts.HarnessSection{Extends: &contracts.HarnessBase{Git: "https://code.example.com/team/stacks", Ref: "release-7"}}}
	target := &contracts.Target{Collection: "R_1001", Address: &contracts.TargetAddress{System: "code.example.com", Path: "acme/site"}}
	for _, c := range []struct {
		harness *contracts.HarnessDocument
		target  *contracts.Target
		system  string
		want    string
	}{
		{nil, target, "code.example.com", "the checkout's harness in the repository acme/site"},
		{nil, target, "forge.example.org", "the checkout's harness for the target acme/site"},
		{nil, target, "", "the checkout's harness for the target acme/site"},
		{nil, &contracts.Target{Collection: "queue-7", Address: &contracts.TargetAddress{System: "tickets.example.com", Path: "queue-7"}}, "code.example.com", "the checkout's harness for the target queue-7"},
		{nil, &contracts.Target{Collection: "queue-7"}, "", "the checkout's harness"},
		{nil, nil, "code.example.com", "the checkout's harness"},
		{doc, target, "code.example.com", "the workspace's harness"},
	} {
		r, err := codeRunOf(contracts.Documents{Inputs: json.RawMessage(`{}`), Harness: c.harness, Target: c.target, Workflow: "example", RunSettings: &contracts.RunSettings{Runtime: "claude"}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = r.workflowArgs("claude", report.Report{}, "", c.system)
		var ended *reasonError
		if !errors.As(err, &ended) || ended.code != "workflow_not_in_harness" || err.Error() != fix+c.want+cause {
			t.Errorf("%+v on %q: %v\nwant %s", c.target, c.system, err, fix+c.want+cause)
		}
		if ExitCode(err) != 1 {
			t.Errorf("%+v: exit %d, want 1", c.target, ExitCode(err))
		}
	}
}

// TestAHarnessDocumentWithASourceQoryDoesNotFetchStops is harnessChecked for a harness
// document with a source qory does not fetch: a folder, which the schema does not
// allow; a URL with a user part, or an @ before its path, in each form that hides it;
// one whose host, its percent-encodings decoded, has a character outside ASCII, such as
// a fullwidth : and @, which curl built with IDN maps to ASCII; one url.Parse cannot
// read; and one that is not https. Each is an input error that starts with its fix and
// shows no part of the URL while the harness is hidden. A host in the xn-- form passes.
// A module with no source and an exclude, the form a checkout's qory.yaml uses for a
// module of its base, is stopped with an error that does not call it a folder.
func TestAHarnessDocumentWithASourceQoryDoesNotFetchStops(t *testing.T) {
	const settings = " of the harness in the workspace's settings in Qory Apiary"
	const user = "remove the user name and password from the URL of the module tools" + settings + ": the run's stack proxy sets the harness credentials of the run configuration, so a source's URL needs none; the code is used"
	const ascii = "write the host in the URL of the module tools" + settings + " in ASCII, with the xn-- form for an international name: the host has a character outside ASCII, which git may map to another, such as a fullwidth @ to @; the code is used"
	withModule := func(git string) *contracts.HarnessDocument {
		return &contracts.HarnessDocument{Harness: contracts.HarnessSection{
			Extends: &contracts.HarnessBase{Git: "https://code.example.com/team/stacks", Ref: "release-7", Path: "stacks/core"},
			Modules: []contracts.HarnessModule{{Name: "tools", Source: contracts.HarnessSource{Git: git, Ref: "main"}}},
		}}
	}
	for git, want := range map[string]string{
		"": "set the module tools" + settings + " to an https source: it is a folder, and a run from a run code reads no folder of this machine; the code is used",
		"https://deploy-user:s3cret-token@code.example.com/team/tools.git": user,
		"https://deploy-user@code.example.com/team/tools.git":              user,
		"https://code.example.com?@evil.example/team/tools.git":            user,
		"https://code.example.com#@evil.example/team/tools.git":            user,
		"https://code.example.com%3F@evil.example/team/tools.git":          user,
		`https://code.example.com\@evil.example/team/tools.git`:            user,
		"https://code.example.com:443@evil.example/team/tools.git":         user,
		"https://u%EF%BC%9Ap%EF%BC%A0code.example.com/team/tools.git":      ascii,
		"https://u：p＠code.example.com/team/tools.git":                      ascii,
		"https://u﹫code.example.com/team/tools.git":                        ascii,
		"https://code.example.com%EF%BC%8F.evil.example/team/tools.git":    ascii,
		"https://evil.example％40code.example.com/team/tools.git":           ascii,
		"https://code.example.com%40evil.example/team/tools.git":           "correct the URL of the module tools" + settings + ": qory could not read it as a URL; the code is used",
		"git@code.example.com:team/tools.git":                              "set the module tools" + settings + " to an https source: its URL is not an https URL with a host, and qory fetches a harness only over https; the code is used",
	} {
		err := harnessChecked(withModule(git), true)
		if err == nil || err.Error() != want || ExitCode(err) != 2 {
			t.Errorf("%s: %v (exit %d)\nwant %s", git, err, ExitCode(err), want)
		}
	}
	if err := harnessChecked(withModule("https://xn--bcher-kva.example/team/tools.git"), true); err != nil {
		t.Errorf("a host in the xn-- form: %v", err)
	}
	extends := withModule("https://code.example.com/team/tools.git")
	extends.Harness.Extends.Git = ""
	if err := harnessChecked(extends, true); err == nil || err.Error() != "set extends"+settings+" to an https source: it is a folder, and a run from a run code reads no folder of this machine; the code is used" {
		t.Errorf("a base in a folder: %v", err)
	}
	if err := harnessChecked(withModule("http://code.example.com/team/tools.git"), false); err == nil || err.Error() != "set the module tools"+settings+" to an https source: http://code.example.com/team/tools.git is not an https URL with a host, and qory fetches a harness only over https; the code is used" {
		t.Errorf("an http module of a shown harness: %v", err)
	}
	excludes := withModule("")
	excludes.Harness.Modules = []contracts.HarnessModule{{Name: "core", Exclude: &contracts.HarnessSelection{Skills: []string{"explore-a-ticket"}}}}
	if err := harnessChecked(excludes, true); err == nil || err.Error() != "give the module core"+settings+" an https source: a module of a harness document has a source, so the document cannot exclude entries from a module of the stack it extends; the code is used" || ExitCode(err) != 2 {
		t.Errorf("an exclude for a module of the base: %v (exit %d)", err, ExitCode(err))
	}
}

// TestAHarnessDocumentThatDefinesAStackIsWrittenWithTheRunsRuntime is a harness document
// with no extends, whose section defines a stack with workflows: harnessChecked checks
// its modules and no base, and qory writes it with target.runtime set to the run's
// runtime, run_settings.runtime, and the workflows as the documents have them, plan and
// tier included.
func TestAHarnessDocumentThatDefinesAStackIsWrittenWithTheRunsRuntime(t *testing.T) {
	defined := func(git string) *contracts.HarnessDocument {
		return &contracts.HarnessDocument{Harness: contracts.HarnessSection{
			Modules:   []contracts.HarnessModule{{Name: "tools", Source: contracts.HarnessSource{Git: git, Ref: "main"}}},
			Workflows: map[string]contracts.HarnessWorkflow{"example": {Access: "write", Plan: "build-plan", Tier: "thinking"}},
		}}
	}
	if err := harnessChecked(defined("https://code.example.com/team/tools.git"), true); err != nil {
		t.Errorf("a stack the document defines: %v", err)
	}
	if err := harnessChecked(defined(""), true); err == nil || !strings.HasPrefix(err.Error(), "set the module tools of the harness in the workspace's settings in Qory Apiary to an https source") {
		t.Errorf("a module in a folder: %v", err)
	}
	for _, settings := range []*contracts.RunSettings{{Runtime: "claude"}, {Runtime: "codex"}} {
		r, err := codeRunOf(contracts.Documents{Inputs: json.RawMessage(`{}`), Harness: defined("https://code.example.com/team/tools.git"), Workflow: "example", RunSettings: settings})
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Harness struct {
				Extends   *json.RawMessage                     `json:"extends"`
				Target    struct{ Runtime string }             `json:"target"`
				Modules   []contracts.HarnessModule            `json:"modules"`
				Workflows map[string]contracts.HarnessWorkflow `json:"workflows"`
			} `json:"harness"`
		}
		if err := json.Unmarshal(r.harness, &doc); err != nil {
			t.Fatal(err)
		}
		h := doc.Harness
		if h.Extends != nil || h.Target.Runtime != settings.Runtime || len(h.Modules) != 1 || !reflect.DeepEqual(h.Workflows["example"], contracts.HarnessWorkflow{Access: "write", Plan: "build-plan", Tier: "thinking"}) {
			t.Errorf("run settings %+v: harness.yaml has:\n%s", settings, r.harness)
		}
	}
	r, err := codeRunOf(contracts.Documents{Inputs: json.RawMessage(`{}`), Harness: &contracts.HarnessDocument{Harness: contracts.HarnessSection{Extends: &contracts.HarnessBase{Git: "https://code.example.com/team/stacks", Ref: "release-7"}}}, Workflow: "example", RunSettings: &contracts.RunSettings{Runtime: "claude"}})
	if err != nil {
		t.Fatalf("a document with extends: %v", err)
	}
	if strings.Contains(string(r.harness), "target") {
		t.Errorf("a document with extends: harness.yaml has:\n%s", r.harness)
	}
}

// TestAHarnessDocumentsBindIsWrittenInItsForm is a harness document whose bind sets the
// group role agents/reviewers to a list of two agents, the role agents/lead to one name
// and the role skills/welcome to one name: qory writes each role to harness.yaml as the
// documents have it, a list as a list and a name as a string, for a document that
// extends a stack and for one that defines a stack.
func TestAHarnessDocumentsBindIsWrittenInItsForm(t *testing.T) {
	const documents = `{"harness":{%s,"bind":{"agents":{"reviewers":["code-reviewer","test-reviewer"],"lead":"review-lead"},"skills":{"welcome":"greet"}}}}`
	want := map[string]map[string]any{
		"agents": {"reviewers": []any{"code-reviewer", "test-reviewer"}, "lead": "review-lead"},
		"skills": {"welcome": "greet"},
	}
	for name, source := range map[string]string{
		"extends": `"extends":{"git":"https://code.example.com/team/stacks","ref":"release-7"}`,
		"defines": `"modules":[{"name":"tools","source":{"git":"https://code.example.com/team/tools.git","ref":"main"}}],"workflows":{"example":{"access":"write"}}`,
	} {
		var h contracts.HarnessDocument
		if err := json.Unmarshal(fmt.Appendf(nil, documents, source), &h); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		r, err := codeRunOf(contracts.Documents{Inputs: json.RawMessage(`{}`), Harness: &h, Workflow: "example", RunSettings: &contracts.RunSettings{Runtime: "claude"}})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var doc struct {
			Harness struct {
				Bind map[string]map[string]any `json:"bind"`
			} `json:"harness"`
		}
		if err := json.Unmarshal(r.harness, &doc); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !reflect.DeepEqual(doc.Harness.Bind, want) {
			t.Errorf("%s: harness.yaml has:\n%s\nwant the bind %v", name, r.harness, want)
		}
	}
}

// TestAWorkflowsBeforeSessionIsWrittenToTheHarness is a harness document that defines a
// stack whose workflow example has before_session and judges false: qory writes both to
// harness.yaml as the documents have them.
func TestAWorkflowsBeforeSessionIsWrittenToTheHarness(t *testing.T) {
	const documents = `{"harness":{"modules":[{"name":"tools","source":{"git":"https://code.example.com/team/tools.git","ref":"main"}}],` +
		`"workflows":{"example":{"access":"write","judges":false,"before_session":{"artifact":"check-lock","member":"step_manifest",` +
		`"pinned_by":{"artifact":"check-criteria","member":"criteria.version"},"pushed_by":"write-checks"}}}}}`
	var h contracts.HarnessDocument
	if err := json.Unmarshal([]byte(documents), &h); err != nil {
		t.Fatal(err)
	}
	r, err := codeRunOf(contracts.Documents{Inputs: json.RawMessage(`{}`), Harness: &h, Workflow: "example", RunSettings: &contracts.RunSettings{Runtime: "claude"}})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Harness struct {
			Workflows map[string]map[string]any `json:"workflows"`
		} `json:"harness"`
	}
	if err := json.Unmarshal(r.harness, &doc); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"artifact":  "check-lock",
		"member":    "step_manifest",
		"pinned_by": map[string]any{"artifact": "check-criteria", "member": "criteria.version"},
		"pushed_by": "write-checks",
	}
	if got := doc.Harness.Workflows["example"]["before_session"]; !reflect.DeepEqual(got, want) {
		t.Errorf("harness.yaml has:\n%s\nwant the before_session %v", r.harness, want)
	}
	if got, ok := doc.Harness.Workflows["example"]["judges"]; !ok || got != false {
		t.Errorf("harness.yaml has:\n%s\nwant judges false", r.harness)
	}
}

// TestARunCodesWorkflowStartsOnEachRuntimesHeadlessStart is workflowArgs for a harness
// with the skill or the command example, on each runtime: the runtime's headless start,
// with the prompt that invokes the entry by its registered name; a runtime that runs
// that kind by no name, in either direction, one with no headless start, and one this
// qory does not render, stop the run. promptWorkflow reads each headless start back as
// the workflow, for the entry workflow-example and example, as it reads the command as a
// person types it, with Claude Code's plugin prefix and without it.
func TestARunCodesWorkflowStartsOnEachRuntimesHeadlessStart(t *testing.T) {
	r, err := codeRunOf(contracts.Documents{Inputs: json.RawMessage(`{}`), Workflow: "example", RunSettings: &contracts.RunSettings{Runtime: "claude"}})
	if err != nil {
		t.Fatal(err)
	}
	const in = "/in"
	const file = "/in/inputs.json"
	skill := report.Report{Entries: []report.Entry{{Kind: "skills", Name: "example"}}}
	command := report.Report{Entries: []report.Entry{{Kind: "commands", Name: "example"}}}
	for _, c := range []struct {
		runtime string
		rep     report.Report
		want    []string
	}{
		{"claude", skill, []string{"--output-format", "stream-json", "--verbose", "--add-dir", in, "-p", "/harness:example " + file}},
		{"claude", command, []string{"--output-format", "stream-json", "--verbose", "--add-dir", in, "-p", "/harness:example " + file}},
		{"codex", skill, []string{"exec", "--json", "--skip-git-repo-check", "--add-dir", in, "$example " + file}},
		{"gemini", command, []string{"--output-format", "stream-json", "--include-directories", in, "-p", "/example " + file}},
		{"opencode", command, []string{"run", "--format", "json", "--command", "example", file}},
		{"cursor", skill, []string{"--print", "--output-format", "stream-json", "--add-dir", in, "/example " + file}},
	} {
		got, err := r.workflowArgs(c.runtime, c.rep, in, "")
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %q, %v\nwant %q", c.runtime, got, err, c.want)
		}
	}
	// Each headless start reads back as the workflow, with either name of the entry, and so
	// does the command as a person types it, the words also as separate arguments.
	workflows := map[string]stack.Workflow{"example": {}}
	for _, c := range []struct {
		runtime, kind string
		typed         [][]string
	}{
		{"claude", "skills", [][]string{{"/harness:workflow-example 1"}, {"/workflow-example", "1"}, {"-p", "/example"}}},
		{"claude", "commands", [][]string{{"/harness:example", "1"}, {"--", "/workflow-example"}}},
		{"codex", "skills", [][]string{{"$workflow-example 1"}, {"exec", "$example", "1"}}},
		{"cursor", "skills", [][]string{{"/workflow-example 1"}, {"--print", "/example"}}},
		{"gemini", "commands", [][]string{{"-p", "/workflow-example 1"}, {"/example"}}},
		{"opencode", "commands", [][]string{{"run", "--command", "workflow-example", "1"}, {"run", "--command=example"}}},
	} {
		rt, err := render.Lookup(c.runtime)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range stack.WorkflowEntries("example") {
			rep := report.Report{Entries: []report.Entry{{Kind: c.kind, Name: entry}}}
			args, err := r.workflowArgs(c.runtime, rep, in, "")
			if err != nil {
				t.Fatalf("%s %s %s: %v", c.runtime, c.kind, entry, err)
			}
			if got, ok := promptWorkflow(rt, rep, workflows, args); got != "example" || !ok {
				t.Errorf("%s %s %s: %q reads back as %q, %v, want example", c.runtime, c.kind, entry, args, got, ok)
			}
		}
		rep := report.Report{Entries: []report.Entry{{Kind: c.kind, Name: "workflow-example"}, {Kind: c.kind, Name: "example"}}}
		for _, args := range c.typed {
			if got, ok := promptWorkflow(rt, rep, workflows, args); got != "example" || !ok {
				t.Errorf("%s %s: %q reads back as %q, %v, want example", c.runtime, c.kind, args, got, ok)
			}
		}
	}
	for _, c := range []struct {
		runtime string
		rep     report.Report
		want    string
	}{
		{"gemini", skill, "add a command workflow-example to the checkout's harness, or set another runtime in Qory Apiary: gemini runs no skill by its name from a headless start, and the composed harness has no command workflow-example or example; the code is used"},
		{"opencode", skill, "add a command workflow-example to the checkout's harness, or set another runtime in Qory Apiary: opencode runs no skill by its name from a headless start, and the composed harness has no command workflow-example or example; the code is used"},
		{"codex", command, "add a skill workflow-example to the checkout's harness, or set another runtime in Qory Apiary: codex runs no command by its name from a headless start, and the composed harness has no skill workflow-example or example; the code is used"},
		{"cursor", command, "add a skill workflow-example to the checkout's harness, or set another runtime in Qory Apiary: cursor runs no command by its name from a headless start, and the composed harness has no skill workflow-example or example; the code is used"},
		{"amp", skill, "qory runs a run code's workflow on one of claude and codex,\n  and not on amp; the code is used"},
		{"copilot", skill, "qory runs a run code's workflow on one of claude and codex,\n  and not on copilot; the code is used"},
	} {
		if _, err := r.workflowArgs(c.runtime, c.rep, in, ""); err == nil || err.Error() != c.want {
			t.Errorf("%s: got %v\nwant %s", c.runtime, err, c.want)
		}
	}
	for _, runtime := range []string{"gemini", "cursor", "opencode", "goose", "amp", "copilot", "any", "example"} {
		_, err := codeRunOf(contracts.Documents{Inputs: json.RawMessage(`{}`), Workflow: "example", RunSettings: &contracts.RunSettings{Runtime: runtime}})
		if want := notRunRuntime(runtime); err == nil || err.Error() != want.Error() {
			t.Errorf("%s: codeRunOf got %v, want %v", runtime, err, want)
		}
	}
}

// TestDocumentsWithNoRuntimeAreRefused is codeRunOf for documents with no run settings
// and with run settings that set no runtime: each is refused with the runtimes that a
// run from a run code runs on, claude and codex, exit 1. codeDocumentsOf refuses explore documents with no run
// settings, null ones, or run settings whose runtime is missing, empty or null, before
// the schema check, since explore starts an agent session, and leaves documents of another
// step to that check. A step or run_settings member in another case is not read.
func TestDocumentsWithNoRuntimeAreRefused(t *testing.T) {
	want := "The run settings set no runtime, so the run did not start; the code is used.\n  qory runs one of claude and codex."
	for name, settings := range map[string]*contracts.RunSettings{"no run settings": nil, "no runtime": {Model: "opus"}} {
		_, err := codeRunOf(contracts.Documents{Inputs: json.RawMessage(`{}`), Workflow: "example", RunSettings: settings})
		if err == nil || err.Error() != want || ExitCode(err) != 1 {
			t.Errorf("%s: %v (exit %d), want %q", name, err, ExitCode(err), want)
		}
	}
	for _, c := range []struct {
		documents string
		lacks     bool
	}{
		{`{"step":"workflow","run_settings":{}}`, true},
		{`{"step":"workflow","run_settings":{"runtime":""}}`, true},
		{`{"step":"workflow","run_settings":{"runtime":null}}`, true},
		{`{"step":"workflow","run_settings":{"runtime":"codex"}}`, false},
		{`{"step":"workflow"}`, true},
		{`{"step":"workflow","run_settings":null}`, true},
		{`{"step":"workflow","run_settings":"claude"}`, false},
		{`{"step":"explore"}`, false},
		{`{"step":"prebuild","run_settings":{}}`, false},
		{`{"step":"prebuild"}`, false},
		{`{"STEP":"workflow","step":"prebuild","run_settings":{}}`, false},
		{`{"step":"workflow","RUN_SETTINGS":{"runtime":"codex"}}`, true},
		{`{"step":"workflow","run_settings":{"runtime":"codex"},"RUN_SETTINGS":{}}`, false},
	} {
		if got := lacksRuntime(json.RawMessage(c.documents)); got != c.lacks {
			t.Errorf("%s: lacksRuntime is %v", c.documents, got)
		}
	}
	if _, err := codeDocumentsOf(json.RawMessage(`{"step":"prebuild","run_settings":{}}`)); err == nil || !strings.Contains(err.Error(), "documents.schema.json") {
		t.Errorf("the step prebuild with run settings and no runtime: %v", err)
	}
}

// TestARunCodesWorkItemIsASubjectOfThatKind is documents of the step workflow whose
// subject is a work item, a ticket, or absent: the run's work item is the subject's id for
// the kind work_item alone, so a run for another kind reads no work item and its branch.
// Documents with no workflow, which the schema refuses, stop the run.
func TestARunCodesWorkItemIsASubjectOfThatKind(t *testing.T) {
	settings := &contracts.RunSettings{Runtime: "claude"}
	for _, c := range []struct {
		subject *contracts.Subject
		want    string
	}{
		{&contracts.Subject{Kind: "work_item", ID: "wi_8Kx2mQ4vT9"}, "wi_8Kx2mQ4vT9"},
		{&contracts.Subject{Kind: "ticket", ID: "TRK-1"}, ""},
		{nil, ""},
	} {
		r, err := codeRunOf(contracts.Documents{Step: "workflow", Inputs: json.RawMessage(`{}`), Workflow: "example", Subject: c.subject, Trigger: "take_in", RunSettings: settings})
		if err != nil {
			t.Errorf("the subject %+v: %v", c.subject, err)
		} else if r.workItem != c.want {
			t.Errorf("the subject %+v: the work item %q, want %q", c.subject, r.workItem, c.want)
		}
	}
	if _, err := codeRunOf(contracts.Documents{Step: "workflow", Inputs: json.RawMessage(`{}`), RunSettings: settings}); err == nil || !strings.HasSuffix(err.Error(), "has no workflow"+codeUsed) {
		t.Errorf("no workflow: %v", err)
	}
}

// TestARunWritesOnlyWithAccessWriteInItsDocuments reads the contract's documents
// fixtures as a run code's answer is read, schema check included: documents with access
// write, the fixture with its access changed; documents with access read; and documents
// with no target, which have no access. Only the first run writes. A run not from a run
// code does not.
func TestARunWritesOnlyWithAccessWriteInItsDocuments(t *testing.T) {
	for _, c := range []struct {
		name, fixture, set string
		access             string
		writes             bool
	}{
		{"access write", "explore-workflow.json", "write", "write", true},
		{"access read", "explore-workflow.json", "", "read", false},
		{"no target", "explore-harness-without-target.json", "", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			raw, err := fs.ReadFile(contracts.RunFS, "fixtures/documents/"+c.fixture)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]any
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			if c.set != "" {
				fields["access"] = c.set
			}
			// Explore documents require run settings with a runtime, which the pinned
			// contract's fixtures do not contain yet.
			if _, ok := fields["run_settings"]; !ok {
				fields["run_settings"] = map[string]any{"runtime": "claude"}
			}
			if raw, err = json.Marshal(fields); err != nil {
				t.Fatal(err)
			}
			doc, err := codeDocumentsOf(raw)
			if err != nil {
				t.Fatal(err)
			}
			r, err := codeRunOf(doc)
			if err != nil {
				t.Fatal(err)
			}
			if r.access != c.access || r.writes() != c.writes {
				t.Errorf("access %q, writes %v; want %q, %v", r.access, r.writes(), c.access, c.writes)
			}
		})
	}
	var none *codeRun
	if none.writes() {
		t.Error("a run not from a run code writes")
	}
}

// TestFullSuiteOfTheDocumentsIsTheRunsFullSuite: codeRunOf takes full_suite of the documents'
// type_settings. fullSuite is false for a document with false, with none, with one that is not
// a boolean, with a member name in another case, or with no type_settings.
func TestFullSuiteOfTheDocumentsIsTheRunsFullSuite(t *testing.T) {
	for _, c := range []struct {
		name     string
		settings string
		want     bool
	}{
		{"true", `{"full_suite":true}`, true},
		{"false", `{"full_suite":false}`, false},
		{"absent", `{}`, false},
		{"not a boolean", `{"full_suite":"true"}`, false},
		{"another case", `{"Full_Suite":true}`, false},
		{"no type_settings", "", false},
	} {
		doc := contracts.Documents{Inputs: json.RawMessage(`{}`), Workflow: "example", RunSettings: &contracts.RunSettings{Runtime: "claude"}}
		if c.settings != "" {
			doc.TypeSettings = json.RawMessage(c.settings)
		}
		r, err := codeRunOf(doc)
		if err != nil {
			t.Fatal(err)
		}
		if r.fullSuite != c.want || fullSuiteOf(r) != c.want {
			t.Errorf("%s: fullSuite %v, want %v", c.name, r.fullSuite, c.want)
		}
	}
}

// TestALaterSessionStartGivesALaterDeadline is [sessionDeadline] for session 1, whose clock
// starts at its join, and for a later session, whose clock starts when it starts: each
// deadline is its start plus its limit, so a later start gives a later deadline. A limit
// of 0 or below gives no deadline.
func TestALaterSessionStartGivesALaterDeadline(t *testing.T) {
	joined := time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	first := sessionDeadline(joined, 30*time.Minute)
	if want := joined.Add(30 * time.Minute); !first.Equal(want) {
		t.Errorf("session 1 ends at %v, want %v", first, want)
	}
	second := sessionDeadline(first.Add(5*time.Minute), 60*time.Minute)
	if want := joined.Add(95 * time.Minute); !second.Equal(want) {
		t.Errorf("session 2 ends at %v, want %v", second, want)
	}
	if !second.After(first) {
		t.Errorf("session 2 ends at %v, not after session 1 at %v", second, first)
	}
	if got := sessionDeadline(joined, 0); !got.IsZero() {
		t.Errorf("a session with no limit ends at %v, want no deadline", got)
	}
	if got := sessionDeadline(joined, -time.Minute); !got.IsZero() {
		t.Errorf("a session with a negative limit ends at %v, want no deadline", got)
	}
}

// TestARunCodeRunsOnlyOnRuntimesWithADescriptorAndAnInstall is runRuntimes: the
// runtimes that qory installs, have a descriptor in Forager's runtimes.json and have a
// headless start. gemini, cursor and opencode have a headless start and neither a
// descriptor nor an install, so they are not in it. listOf writes the list.
func TestARunCodeRunsOnlyOnRuntimesWithADescriptorAndAnInstall(t *testing.T) {
	if got := runRuntimes(); !slices.Equal(got, []string{"claude", "codex"}) {
		t.Errorf("runRuntimes() = %q, want claude and codex", got)
	}
	for names, want := range map[string]string{"": "", "claude": "claude", "claude codex": "claude and codex", "claude codex gemini": "claude, codex, and gemini"} {
		if got := listOf(strings.Fields(names)); got != want {
			t.Errorf("listOf(%s) = %q, want %q", names, got, want)
		}
	}
}

// TestTheRuntimeRefusalsListTheSetTheCheckUses is the refusal of no runtime and of a
// runtime a run code does not run on: each lists exactly [runRuntimes], the set that
// codeRunOf accepts, joined by [listOf], so both change with the set.
func TestTheRuntimeRefusalsListTheSetTheCheckUses(t *testing.T) {
	set := runRuntimes()
	list := listOf(set)
	if !strings.HasSuffix(noRuntime().Error(), "\n  qory runs one of "+list+".") {
		t.Errorf("the refusal of no runtime is %q, want it to list %q", noRuntime(), list)
	}
	if got := notRunRuntime("gemini").Error(); !strings.Contains(got, "on one of "+list+",\n  and not on gemini;") {
		t.Errorf("the refusal of gemini is %q, want it to list %q", got, list)
	}
	for _, name := range append([]string{"gemini", "cursor", "opencode"}, set...) {
		_, err := codeRunOf(contracts.Documents{Inputs: json.RawMessage(`{}`), Workflow: "example", RunSettings: &contracts.RunSettings{Runtime: name}})
		if accepted := slices.Contains(set, name); accepted != (err == nil) || !accepted && strings.Count(err.Error(), list) != 1 {
			t.Errorf("%s: %v, want it accepted: %v", name, err, accepted)
		}
	}
}

// TestTheRuntimeRefusalsFollowAChangedSet changes the set of [runRuntimes] to one
// runtime and to three: the refusal of no runtime and of a runtime outside the set list
// the changed set, and codeRunOf accepts exactly its runtimes.
func TestTheRuntimeRefusalsFollowAChangedSet(t *testing.T) {
	for _, c := range []struct {
		set     []string
		list    string
		outside string
	}{
		{[]string{"codex"}, "codex", "claude"},
		{[]string{"claude", "codex", "gemini"}, "claude, codex, and gemini", "cursor"},
	} {
		t.Run(c.list, func(t *testing.T) {
			defer SetRunRuntimes(c.set...)()
			if want := "\n  qory runs one of " + c.list + "."; !strings.HasSuffix(noRuntime().Error(), want) {
				t.Errorf("the refusal of no runtime is %q, want it to end with %q", noRuntime(), want)
			}
			if want := "on one of " + c.list + ",\n  and not on " + c.outside + ";"; !strings.Contains(notRunRuntime(c.outside).Error(), want) {
				t.Errorf("the refusal of %s is %q, want %q", c.outside, notRunRuntime(c.outside), want)
			}
			for _, name := range append([]string{c.outside}, c.set...) {
				_, err := codeRunOf(contracts.Documents{Inputs: json.RawMessage(`{}`), Workflow: "example", RunSettings: &contracts.RunSettings{Runtime: name}})
				if accepted := slices.Contains(c.set, name); accepted != (err == nil) {
					t.Errorf("%s: %v, want it accepted: %v", name, err, accepted)
				}
			}
		})
	}
}

// TestTheUnknownRuntimeTextFitsItsLines is the refusal of a runtime that a run code does
// not run on, for a name of 64 characters, the longest a runtime's name has: with
// "qory run: " before it, each line has at most 100 characters.
func TestTheUnknownRuntimeTextFitsItsLines(t *testing.T) {
	for _, line := range strings.Split("qory run: "+notRunRuntime(strings.Repeat("a", 64)).Error(), "\n") {
		if len(line) > 100 {
			t.Errorf("the line has %d characters: %s", len(line), line)
		}
	}
}

// TestCauseOnlyDropsTheFixLine is causeOnly on an install's error of a fix line and an
// indented cause on two lines: the cause, its first line with no indent and its first
// letter in lower case, and no full stop at its end.
func TestCauseOnlyDropsTheFixLine(t *testing.T) {
	got := causeOnly(errors.New("Update qory.\n  The tarball of codex 0.170.0 has no\n  package/vendor/x/bin/a.")).Error()
	if want := "the tarball of codex 0.170.0 has no\n  package/vendor/x/bin/a"; got != want {
		t.Errorf("causeOnly = %q, want %q", got, want)
	}
	if got := causeOnly(errors.New("one line")).Error(); got != "one line" {
		t.Errorf("causeOnly of one line = %q", got)
	}
}

// TestCauseOnlySplitsALongRealmLine is causeOnly on the two refusals of a registry's
// token realm, with an address of 200 characters: a dispatched run shows the cause, whose
// first line, with "qory run: ", has at most 100 characters. The first refusal goes on
// after its first comma, on an indented line; the second has the realm on a separate
// indented line. A short cause stays on one line.
func TestCauseOnlySplitsALongRealmLine(t *testing.T) {
	long := "https://apiary-" + strings.Repeat("a", 158) + ".example.com/registry/token"
	for _, c := range []struct{ err, want string }{
		{"Set gateway.server.url in forager.yaml to the address of Qory Apiary\nThe pool's forager.yaml sets no gateway.server.url, so qory cannot check the registry's token realm " + long + ".",
			"the pool's forager.yaml sets no gateway.server.url,\n  so qory cannot check the registry's token realm " + long},
		{"Ask Qory Apiary's instance admin to put the registry's token realm at " + long + "\nThe registry's token realm is\n  " + long + "x,\n  and the instance's token route is " + long + ".",
			"the registry's token realm is\n  " + long + "x,\n  and the instance's token route is " + long},
		{"Run again\nA short cause, on one line.", "a short cause, on one line"},
	} {
		got := causeOnly(errors.New(c.err)).Error()
		if got != c.want {
			t.Errorf("causeOnly = %q, want %q", got, c.want)
		}
		if first, _, _ := strings.Cut("qory run: "+got+codeUsed, "\n"); len(first) > 100 {
			t.Errorf("the first line has %d characters: %s", len(first), first)
		}
	}
}
