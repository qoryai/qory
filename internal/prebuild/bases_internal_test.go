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
// one install command with {packages}, a source of Chromium and of node that the step
// has, and values the step puts in shell as they are: no line break in a command, and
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
		with := 0
		for _, c := range e.Install {
			if strings.ContainsAny(c, "\r\n") {
				t.Errorf("entry %q: the command %q has a line break", e.Name, c)
			}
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
