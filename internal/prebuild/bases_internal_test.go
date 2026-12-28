package prebuild

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestBasesFileIsPlainData is bases.json, whose commands the tools step runs as root: it
// decodes with no unknown member, and each entry has a name of its own, a title, an ID,
// update commands and the lists they get, one install command with {packages}, a source of
// Chromium and of node that the step has, and values the step puts in shell as they are: no line break in a command, and
// plain names, words and paths with no quote, $, backtick or backslash. The refusals
// built from the entries keep line 1 to 100 characters.
func TestBasesFileIsPlainData(t *testing.T) {
	entries, err := decodeBases(basesFile)
	if err != nil || len(entries) == 0 {
		t.Fatalf("bases.json: %d entries, %v", len(entries), err)
	}
	var (
		name    = regexp.MustCompile(`^[a-z0-9][a-z0-9.+-]*$`)
		word    = regexp.MustCompile(`^[a-z0-9_.-]+$`)
		command = regexp.MustCompile(`^[a-z0-9][a-z0-9 _.-]*$`)
		path    = regexp.MustCompile(`^/[a-z0-9_./-]+$`)
	)
	plain := func(e baseEntry, what, v string, re *regexp.Regexp) {
		if !re.MatchString(v) {
			t.Errorf("entry %q: %s %q is not plain", e.Name, what, v)
		}
	}
	firstLine := func(e baseEntry, text string) {
		if first, _, _ := strings.Cut(text, "\n"); len(first) > 100 {
			t.Errorf("entry %q: line 1 of %q has %d characters", e.Name, text, len(first))
		}
	}
	names := map[toolsBase]bool{}
	for _, e := range entries {
		if e.Name == "" || names[e.Name] || e.Title == "" || strings.ContainsAny(e.Title, "\r\n") || e.Match.ID == "" {
			t.Errorf("entry %q: no name, a name of another entry, no title or no ID", e.Name)
		}
		names[e.Name] = true
		if len(e.Update) == 0 || e.Lists == "" {
			t.Errorf("entry %q: no update command, or no lists that it gets", e.Name)
		}
		for _, c := range slices.Concat(e.Update, []string{e.Lists}, e.Install) {
			if strings.ContainsAny(c, "\r\n") {
				t.Errorf("entry %q: the command %q has a line break", e.Name, c)
			}
		}
		with := 0
		for _, c := range e.Install {
			if strings.Contains(c, "{packages}") {
				with++
			}
		}
		if with != 1 {
			t.Errorf("entry %q: %d install commands have {packages}, want 1", e.Name, with)
		}
		for _, p := range e.Packages {
			plain(e, "package", p, name)
		}
		plain(e, "id", e.Match.ID, word)
		plain(e, "program", e.Match.Program, name)
		for _, v := range slices.Concat(e.Match.Versions, e.Match.Archs, []string{e.Arch.AMD64, e.Arch.ARM64}) {
			plain(e, "value", v, word)
		}
		plain(e, "arch command", e.Arch.Command, command)
		switch e.Chromium.From {
		case chromiumPackage:
			plain(e, "Chromium path", e.Chromium.Path, path)
		case chromiumDownload:
		default:
			t.Errorf("entry %q: the step has no Chromium from %q", e.Name, e.Chromium.From)
		}
		switch e.Node.From {
		case nodePackage:
			plain(e, "node package", e.Node.Package, name)
		case nodeCopy:
		default:
			t.Errorf("entry %q: the step has no node from %q", e.Name, e.Node.From)
		}
		firstLine(e, fmt.Sprintf(textArch, e.Title, orList(e.Match.Archs), ""))
		firstLine(e, fmt.Sprintf(textNoProgram, e.Title, e.Match.Program))
		firstLine(e, fmt.Sprintf(textNotServed, baseTitles(), ""))
		firstLine(e, fmt.Sprintf(textVersion, baseTitles(), ""))
	}
}

// TestListsCheckStopsWithNoList is the check after the update of the package lists: it
// passes with one list, and with none it exits 1, with the fix alone in line 1 of stderr.
func TestListsCheckStopsWithNoList(t *testing.T) {
	dir := t.TempDir()
	run := func() (string, error) {
		c := exec.Command("sh", "-c", "set -eu\n"+listsCheck(dir+"/*_Packages*"))
		var stderr strings.Builder
		c.Stderr = &stderr
		err := c.Run()
		return stderr.String(), err
	}
	want := "Check that the build can reach the package sources of the base image.\nno package list could be downloaded from any of them\n"
	if got, err := run(); err == nil || got != want {
		t.Errorf("with no list: %v, stderr %q, want %q", err, got, want)
	}
	if err := os.WriteFile(filepath.Join(dir, "deb.example_Packages.lz4"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := run(); err != nil || got != "" {
		t.Errorf("with a list: %v, stderr %q", err, got)
	}
}

// TestUpdateGoesOnWithoutASourceItCannotUse is the last update command of each entry with
// the check after it, and with a fake package manager that exits 100, as apt-get does for a
// source that a proxy denies: with the list of another source the step goes on, and
// with none it stops with the check's fix.
func TestUpdateGoesOnWithoutASourceItCannotUse(t *testing.T) {
	for _, e := range bases() {
		for _, list := range []bool{true, false} {
			dir := t.TempDir()
			fake := "#!/bin/sh\n"
			if list {
				fake += ": > " + dir + "/good_Packages.lz4\n"
			}
			if err := os.WriteFile(filepath.Join(dir, e.Match.Program), []byte(fake+"exit 100\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			c := exec.Command("sh", "-c", "set -eu && "+e.Update[len(e.Update)-1]+" && "+listsCheck(dir+"/*_Packages*")+" && echo on")
			c.Env = []string{"PATH=" + dir + ":/usr/bin:/bin"}
			var stdout, stderr strings.Builder
			c.Stdout, c.Stderr = &stdout, &stderr
			err := c.Run()
			if list && (err != nil || stdout.String() != "on\n") {
				t.Errorf("entry %q: with a list the step stops: %v, %s", e.Name, err, stderr.String())
			}
			if !list && (err == nil || !strings.HasPrefix(stderr.String(), "Check that the build can reach the package sources of the base image.\n")) {
				t.Errorf("entry %q: with no list: %v, stderr %q", e.Name, err, stderr.String())
			}
		}
	}
}

// TestToolsDockerfileHasTheDay is the Dockerfile on two days: only the day differs, in the
// command that upgrades and installs the packages, so a layer of another day is not used.
func TestToolsDockerfileHasTheDay(t *testing.T) {
	old := today
	t.Cleanup(func() { today = old })
	for _, e := range bases() {
		on := func(day string) string {
			today = func() string { return day }
			return toolsDockerfile("base", e.Name, user{}, false)
		}
		first, next := on("2026-12-31"), on("2027-01-01")
		if first == next || strings.ReplaceAll(first, "2026-12-31", "2027-01-01") != next {
			t.Errorf("entry %q: the Dockerfiles of two days do not differ in the day alone", e.Name)
		}
		if !strings.Contains(first, "RUN set -eu \\\n && : 2026-12-31 \\\n && "+e.Update[0]) {
			t.Errorf("entry %q: the day is not in the command of the packages:\n%s", e.Name, first)
		}
	}
}

// TestProbeScriptReadsEachEntrysFacts is the probe's shell, run with a fake apk and no
// apt-get or dpkg on the PATH: it prints the arch line of each arch command, apk's
// architecture for apk's, the has line of each package manager, and whether node is
// there, and [readFacts] reads the lines, with an Alpine ID, as facts that match the
// Alpine entry.
func TestProbeScriptReadsEachEntrysFacts(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "apk"), []byte("#!/bin/sh\necho aarch64\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	c := exec.Command(sh, "-c", probeScript())
	c.Env = []string{"PATH=" + dir}
	out, err := c.Output()
	if err != nil {
		t.Fatalf("the probe: %v", err)
	}
	for _, want := range []string{"arch apk --print-arch=aarch64", "arch dpkg --print-architecture=", "has apk=yes", "has apt-get=no", "node=no"} {
		if !slices.Contains(strings.Split(string(out), "\n"), want) {
			t.Errorf("the probe lacks %q:\n%s", want, out)
		}
	}
	f := readFacts(string(out) + "id=alpine\n")
	if kind, err := matchBase(f); kind != "alpine" || err != nil {
		t.Errorf("the facts match %q, %v", kind, err)
	}
}
