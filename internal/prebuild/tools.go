package prebuild

import (
	"bytes"
	"context"
	_ "embed" // bases.json
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/qoryai/qory/internal/integration"
)

// Where the process of the build finds what the tools step adds to the image: the
// folder of the Node parsers and the node program, as the prebuild image has them. The
// prebuild image is built FROM the agent image, which installs both.
const (
	// ParsersPath is the folder of the Node parsers, with package.json and node_modules.
	// The image gets it at the same path.
	ParsersPath = "/opt/qory/parsers"
	// NodePath is the node program the step adds to an image that has none.
	NodePath = "/usr/local/bin/node"
)

// The words of the tools step. Line 1 of a refusal is the fix, at most 100 characters
// whatever the values; the values follow on line 2.
const (
	textTools       = prefix + "added the Docker engine, Chromium, ffmpeg and the parsers in %s"
	textNoParsers   = "build the image of wall.prebuild_image FROM Qory's agent image, which has the parsers\nthe folder %s has none"
	textNoNode      = "use a base image with node, or build the image of wall.prebuild_image FROM Qory's agent image\nthere is no node program at %s"
	textNotServed   = "use %s: the build adds Chromium only to these\nthis image's ID is %s"
	textVersion     = "use %s: the build adds Chromium only to these\nthis image's VERSION_ID is %s"
	textArch        = "use %s for %s: the build adds Chromium only for these\nthis image's architecture is %s"
	textNoProgram   = "use %s with %s: the build installs ffmpeg and fonts with it"
	textBaseUnread  = "use a base image with sh and /etc/os-release: the build could not read its system\n%s"
	textToolsFailed = "read the build log for the failed step, adding Docker, Chromium, ffmpeg and the parsers\n%s"
)

// The Chromium an Ubuntu base gets: Chrome for Testing, the build Playwright installs,
// from Google's Chrome for Testing storage, because Ubuntu's chromium package is a snap.
// PlaywrightVersion is the release of playwright-core whose browsers.json names revision
// ChromiumRevision, Chrome for Testing ChromiumVersion. The URLs are the ones the
// known-good-versions-with-downloads.json of Chrome for Testing lists for that version,
// linux64 and linux-arm64. Google publishes no sha256 for them, only an MD5 in the object's
// x-goog-hash header; both sums below are sha256 computed on 2026-12-28 from a download of
// each archive, whose MD5 matches the header. The step checks the sum before it extracts,
// follows no redirect and allows https alone.
const (
	PlaywrightVersion = "1.66.1"
	ChromiumRevision  = "1260"
	ChromiumVersion   = "161.0.8219.4"
	chromiumSiteURL   = "https://storage.googleapis.com/chrome-for-testing-public/" + ChromiumVersion + "/"
	chromiumAMD64     = "linux64/chrome-linux64.zip"
	chromiumAMD64Sum  = "bab3d35844e4db61a3393fef2347fb6c8f41d2e8a5eaafb2aa87e4696684d859"
	chromiumARM64     = "linux-arm64/chrome-linux-arm64.zip"
	chromiumARM64Sum  = "bf01cb7c4e50570e919d53017cd5f546c65879fe7c68ff84698ef836b2944174"
	// ChromiumPath is where an Ubuntu image gets Chromium; /usr/bin/chromium is a link to
	// its chrome program.
	ChromiumPath = "/opt/qory/chromium"
)

// The Docker engine and the Compose plugin the step adds, at the versions of
// images/agent-docker/Dockerfile, which holds the same values in its ARGs; a test fails
// when the two differ. The Docker sums are the docker-<version>.tgz.sha256 files beside
// the archives on download.docker.com, and the Compose sums the ones in the release's
// docker-compose-linux-<arch>.sha256 files, all confirmed with shasum -a 256 on the
// downloads on 2026-12-28.
const (
	dockerVersion     = "29.10.2"
	dockerAMD64Sum    = "6813af07af22b513006ef8c5a06ce9de8e19342274fdd300999ebd11ef5501d9"
	dockerARM64Sum    = "99b00c61e432feedd1c723fb95c9d8b639e7d46948d527346764f467611d205f"
	composeVersion    = "5.8.1"
	composeAMD64Sum   = "cf2713394ca63900da5d00e0be12045634cea93a504e1ab2f2ae24eed7f2d359"
	composeARM64Sum   = "e169103deb35aa6633a78eca0a2a0658275d573dd689a33c839c71badfa00cce"
	dockerSiteURL     = "https://download.docker.com/linux/static/stable/"
	composeSiteURL    = "https://github.com/docker/compose/releases/download/v" + composeVersion + "/"
	composePluginPath = "/usr/local/lib/docker/cli-plugins/docker-compose"
)

// toolsBase is the name of the entry of bases.json that serves a base, such as debian.
type toolsBase string

// baseEntry is one entry of bases.json: a kind of base the tools step serves, and how the
// step adds the tools to it. The build runs the entry's commands as root; each is a
// fixed string of the embedded file, and nothing the step reads of the base reaches
// them.
type baseEntry struct {
	// Name is the entry's name, unique in the file.
	Name toolsBase `json:"name"`
	// Title is the entry's name in the refusals, such as Ubuntu 24.04.
	Title string `json:"title"`
	// Match is the facts of the bases the entry serves.
	Match baseMatch `json:"match"`
	// Arch is how the step reads the base's architecture.
	Arch baseArch `json:"arch"`
	// Update is the shell commands that remove the base's package lists and get new ones,
	// run in order. They go on without a source that cannot be reached or whose signature
	// is not valid.
	Update []string `json:"update"`
	// Lists is the shell pattern of the package lists that Update gets, at least one from
	// each source it can use. With none, the step stops, see [listsCheck]. For apt it is not
	// the release files: apt can keep one of a source that it does not use.
	Lists string `json:"lists"`
	// Install is the shell commands that upgrade the packages of the base, install
	// Packages and remove the lists, run in order; the one with {packages} gets them,
	// separated by spaces. The upgrade removes no package, and leaves those that the base
	// holds or pins.
	Install []string `json:"install"`
	// Packages are ffmpeg with ffprobe, the Noto fonts of the agent image for Latin and
	// other scripts, CJK, and color emoji, what the downloads need (curl, the
	// authorities, and unzip for Chrome for Testing), and iptables, which brings
	// ip6tables, for the Docker daemon's networks. With Chromium from a package, they
	// have that package; with Chrome for Testing, the libraries of Chromium that
	// Playwright's install-deps list names for the release, with fontconfig and freetype.
	Packages []string `json:"packages"`
	// Chromium is where Chromium comes from.
	Chromium baseChromium `json:"chromium"`
	// Node is where node comes from when the base has none.
	Node baseNode `json:"node"`
}

// baseMatch is the facts of the bases an entry of bases.json serves, as
// [build.readBase] reads them.
type baseMatch struct {
	// ID is the ID of the base's /etc/os-release.
	ID string `json:"id"`
	// Versions are the VERSION_IDs the entry serves; none for any.
	Versions []string `json:"versions"`
	// Program is the package manager the base needs on its PATH, such as apt-get.
	Program string `json:"program"`
	// Archs are the architectures the entry serves, as Arch's command prints them; none
	// for any.
	Archs []string `json:"archs"`
}

// baseArch is the command that prints a base's architecture, and what it prints for
// amd64 and for arm64, the two architectures the step adds Docker and Chrome for Testing
// for.
type baseArch struct {
	Command string `json:"command"`
	AMD64   string `json:"amd64"`
	ARM64   string `json:"arm64"`
}

// baseChromium is where an entry's Chromium comes from: From is [chromiumPackage], with
// Path the folder the package installs it in, or [chromiumDownload].
type baseChromium struct {
	From string `json:"from"`
	Path string `json:"path"`
}

// baseNode is where an entry's node comes from when the base has none: From is
// [nodeCopy], or [nodePackage] with Package the package that installs it.
type baseNode struct {
	From    string `json:"from"`
	Package string `json:"package"`
}

// The sources of Chromium an entry of bases.json names.
const (
	// chromiumPackage is the chromium package of the entry's Packages, which the step
	// makes set no user or group ID. Ubuntu's is a snap, which does not run in a
	// container.
	chromiumPackage = "package"
	// chromiumDownload is Chrome for Testing, the build Playwright installs, downloaded
	// to [ChromiumPath], for the Ubuntu releases that have a Playwright build of
	// Chromium and its libraries.
	chromiumDownload = "chrome-for-testing"
)

// The sources of node an entry of bases.json names.
const (
	// nodeCopy is the prebuild image's node at [NodePath], which runs on glibc.
	nodeCopy = "copy"
	// nodePackage is the base's own package of node, which the step checks is node
	// 20.19 or later, as the parsers need, see [nodeCheck].
	nodePackage = "package"
)

// basesFile is the entries of the bases the tools step serves.
//
//go:embed bases.json
var basesFile []byte

// bases is the entries of [basesFile], decoded once. A test decodes the file, so an
// error here is a defect of the build.
var bases = sync.OnceValue(func() []baseEntry {
	entries, err := decodeBases(basesFile)
	if err != nil {
		panic("internal/prebuild/bases.json: " + err.Error())
	}
	return entries
})

// decodeBases reads a bases file, refusing a member it does not define.
func decodeBases(raw []byte) ([]baseEntry, error) {
	var doc struct {
		Bases []baseEntry `json:"bases"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	return doc.Bases, nil
}

// baseFacts is what the build reads of the image the target step starts from.
type baseFacts struct {
	// id is ID of its /etc/os-release, "" for none, and version VERSION_ID, "" for none.
	id, version string
	// arch is what each arch command of bases.json printed, by command.
	arch map[string]string
	// has is whether each package manager of bases.json is on its PATH, by program.
	has map[string]bool
	// node is whether it has node.
	node bool
}

// matchBase is the name of the entry of bases.json that serves the base of facts f, or
// the refusal of a base that no entry serves: one whose ID no entry has, or whose
// VERSION_ID no entry of its ID has, then one without its entry's package manager or of
// an architecture that its entry does not serve.
func matchBase(f baseFacts) (toolsBase, error) {
	knownID := false
	for _, e := range bases() {
		if e.Match.ID != f.id {
			continue
		}
		knownID = true
		if len(e.Match.Versions) > 0 && !slices.Contains(e.Match.Versions, f.version) {
			continue
		}
		arch := f.arch[e.Arch.Command]
		switch {
		case !f.has[e.Match.Program]:
			return "", configRefused(fmt.Errorf(textNoProgram, e.Title, e.Match.Program))
		case len(e.Match.Archs) > 0 && !slices.Contains(e.Match.Archs, arch):
			return "", configRefused(fmt.Errorf(textArch, e.Title, orList(e.Match.Archs), shownID(arch)))
		}
		return e.Name, nil
	}
	if knownID {
		return "", configRefused(fmt.Errorf(textVersion, baseTitles(), shownID(f.version)))
	}
	return "", configRefused(fmt.Errorf(textNotServed, baseTitles(), shownID(f.id)))
}

// baseTitles is the titles of the entries of bases.json, as a list that ends with "or".
func baseTitles() string {
	titles := make([]string, 0, len(bases()))
	for _, e := range bases() {
		titles = append(titles, e.Title)
	}
	return orList(titles)
}

// orList is names as "a, b or c".
func orList(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

// baseNamed is the entry of bases.json named name, the zero entry for none.
func baseNamed(name toolsBase) baseEntry {
	for _, e := range bases() {
		if e.Name == name {
			return e
		}
	}
	return baseEntry{}
}

// today is the day in UTC, such as 2026-12-28.
var today = func() string { return time.Now().UTC().Format(time.DateOnly) }

// probeScript prints the facts [build.readBase] reads, one name=value per line, as one
// line of shell: id and version, "arch <command>" for each arch command of bases.json,
// "has <program>" for each package manager, and node.
func probeScript() string {
	var commands, programs []string
	for _, e := range bases() {
		if !slices.Contains(commands, e.Arch.Command) {
			commands = append(commands, e.Arch.Command)
		}
		if !slices.Contains(programs, e.Match.Program) {
			programs = append(programs, e.Match.Program)
		}
	}
	s := `if [ -r /etc/os-release ]; then . /etc/os-release; fi; echo "id=${ID:-}"; echo "version=${VERSION_ID:-}"; `
	for _, c := range commands {
		s += `echo "arch ` + c + `=$(` + c + ` 2>/dev/null)"; `
	}
	for _, p := range programs {
		s += `if command -v ` + p + ` >/dev/null 2>&1; then echo "has ` + p + `=yes"; else echo "has ` + p + `=no"; fi; `
	}
	return s + `if command -v node >/dev/null 2>&1; then echo node=yes; else echo node=no; fi`
}

// readBase reads the facts of image ref with a container that has no network and no
// capability, and is removed when it ends.
func (b *build) readBase(ctx context.Context, ref string) (baseFacts, error) {
	var f baseFacts
	b.probed = true
	out, err := b.e.output(ctx, "docker", "run", "--rm", "--name", b.probeName(), "--pull", "never",
		"--network", "none", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--entrypoint", "sh", ref, "-c", probeScript())
	if err != nil {
		var fl *failed
		if errors.As(err, &fl) {
			// docker run exits 126 or 127 when the image cannot run sh: the image's side. Any
			// other status, such as 125 for the engine, is the machine's.
			if fl.code == 126 || fl.code == 127 {
				return f, configRefused(fmt.Errorf(textBaseUnread, fl.last))
			}
			return f, refused(fmt.Errorf(textBaseUnread, fl.last))
		}
		return f, err
	}
	return readFacts(string(out)), nil
}

// readFacts is the facts that the output out of [probeScript] has.
func readFacts(out string) baseFacts {
	f := baseFacts{arch: map[string]string{}, has: map[string]bool{}}
	for _, line := range strings.Split(out, "\n") {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch name {
		case "id":
			f.id = value
		case "version":
			f.version = value
		case "node":
			f.node = value == "yes"
		}
		switch kind, rest, _ := strings.Cut(name, " "); kind {
		case "arch":
			f.arch[rest] = value
		case "has":
			f.has[rest] = value == "yes"
		}
	}
	return f
}

// probeName is the name of the container [build.readBase] starts.
func (b *build) probeName() string { return b.name + "-probe" }

// shownID is an ID of an os-release file as the refusal prints it: at most 32 printable
// characters in quotes, "empty" when it has none.
func shownID(id string) string {
	if id == "" {
		return "empty"
	}
	if len(id) > 32 {
		id = id[:32]
	}
	return `"` + integration.Printable(id) + `"`
}

// addTools builds tools from base, an image that an entry of bases.json serves, as the
// root user: it adds the Docker engine and its Compose plugin, Chromium, ffmpeg and
// ffprobe, the Node parsers from [Options.Parsers], and node from [Options.Node] when the
// image has none, or else a link to its node at [NodePath]. It then runs, as the wall
// user, a check that each program starts, each parser loads at the version of
// package.json, each grammar of grammars/grammars.json loads with web-tree-sitter and
// parses one comment, and the wall user cannot write the parsers. It leaves the wall user
// as the image's user. A base that no entry serves is refused before it builds, see
// [matchBase].
func (b *build) addTools(ctx context.Context, base, tools string) error {
	start := time.Now()
	facts, err := b.readBase(ctx, base)
	if err != nil {
		return err
	}
	kind, err := matchBase(facts)
	if err != nil {
		return err
	}
	node := b.nodePath()
	if !facts.node && baseNamed(kind).Node.From == nodeCopy {
		if fi, err := os.Stat(node); err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
			return refused(fmt.Errorf(textNoNode, integration.Printable(node)))
		}
	}
	dir := filepath.Join(b.tmp, "tools")
	if err := writeToolsContext(dir, base, kind, b.u, b.parsersPath(), node, !facts.node); err != nil {
		return err
	}
	dockerfile := filepath.Join(dir, "Dockerfile")
	args := []string{"build", "--tag", tools, "--file", dockerfile}
	if b.certs != "" {
		if err := b.mountTools(dockerfile); err != nil {
			return err
		}
		args = append(args, certsArgs(formEnv, b.caNames, filepath.Join(b.certs, shimBundle), filepath.Join(b.certs, shimPath))...)
	}
	b.images = append(b.images, tools)
	// The environment of the step that builds the base: its docker configuration has the
	// proxies of a build behind a wall, which the package manager reaches the base's
	// sources through.
	err = engine{env: b.buildEnv, log: b.e.log}.run(ctx, nil, io.Discard, "docker", append(args, dir)...)
	var f *failed
	if errors.As(err, &f) {
		return fmt.Errorf(textToolsFailed, f.last)
	}
	if err != nil {
		return err
	}
	b.line(textTools, seconds(time.Since(start)))
	return nil
}

// mountTools adds the mounts of the run's bundle to each RUN step of the tools step's
// Dockerfile, as [addMounts] adds them. The Dockerfile has no syntax line, so the
// engine's frontend builds it: Docker Engine 28 and later, which nested Docker needs,
// read env= on a secret mount.
func (b *build) mountTools(dockerfile string) error {
	data, err := os.ReadFile(dockerfile)
	if err != nil {
		return err
	}
	mounted, err := addMounts(data, formEnv, b.caNames)
	if err != nil {
		return err
	}
	return os.WriteFile(dockerfile, mounted, 0o600)
}

// writeToolsContext writes the build context of the tools step to the new folder dir:
// the Dockerfile, a copy of the folder parsers and, when addNode is set and the entry of
// bases.json named kind copies node, a copy of the node program node.
func writeToolsContext(dir, base string, kind toolsBase, u user, parsers, node string, addNode bool) error {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	if err := copyToolsTree(parsers, filepath.Join(dir, "parsers")); err != nil {
		return err
	}
	if addNode && baseNamed(kind).Node.From == nodeCopy {
		if err := copyToolsFile(node, filepath.Join(dir, "node"), 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(toolsDockerfile(base, kind, u, addNode)), 0o600)
}

// parsersPath is the folder of the parsers the build copies.
func (b *build) parsersPath() string {
	if b.o.Parsers != "" {
		return b.o.Parsers
	}
	return ParsersPath
}

// nodePath is the node program the build copies into an image that has none.
func (b *build) nodePath() string {
	if b.o.Node != "" {
		return b.o.Node
	}
	return NodePath
}

// checkParsers refuses a build whose folder of parsers is not one: it needs package.json
// and node_modules, as the agent image installs them.
func (b *build) checkParsers() error {
	p := b.parsersPath()
	for _, name := range []string{"package.json", "node_modules"} {
		if _, err := os.Stat(filepath.Join(p, name)); err != nil {
			return refused(fmt.Errorf(textNoParsers, integration.Printable(p)))
		}
	}
	return nil
}

// toolsDockerfile is the Dockerfile of the tools step, which builds from the context
// [build.addTools] writes: Dockerfile, parsers and, when addNode is set and the entry of
// bases.json named kind copies node, node, which it copies to [NodePath]. When addNode
// is set and the entry installs node with a package, it installs that package with
// Packages, checks its version, see [nodeCheck], and links [NodePath] to it. With no
// addNode, it links [NodePath] to the image's node, see [nodeLink]. The entry's Install
// upgrades the base's packages and installs Packages from the sources the base has, so
// their versions are the ones its suite serves on the day of the build; the last step
// prints those of the tools. The command has the day, see [today], so an engine that kept
// the layer of another day runs it again. The entry's Chromium step follows, see
// [chromiumStep]. The folder of the parsers belongs to root, mode 0755 for
// folders and 0644 for files, as the context has them, so the wall user reads it and
// cannot change it.
func toolsDockerfile(base string, kind toolsBase, u user, addNode bool) string {
	e := baseNamed(kind)
	nodeFromPackage := addNode && e.Node.From == nodePackage
	var d strings.Builder
	d.WriteString("FROM " + base + "\nUSER 0:0\n")
	switch {
	case !addNode:
		d.WriteString("RUN " + nodeLink(NodePath) + "\n")
	case !nodeFromPackage:
		d.WriteString("COPY --chown=0:0 --chmod=0755 node " + NodePath + "\n")
	}
	d.WriteString("COPY --chown=0:0 parsers " + ParsersPath + "\n")
	packages := e.Packages
	if nodeFromPackage {
		packages = append(slices.Clip(packages), e.Node.Package)
	}
	d.WriteString("RUN set -eu \\\n && : " + today())
	for _, c := range slices.Concat(e.Update, []string{listsCheck(e.Lists)}, e.Install) {
		d.WriteString(" \\\n && " + strings.ReplaceAll(c, "{packages}", strings.Join(packages, " ")))
	}
	d.WriteString(" \\\n && " + chromiumStep(e))
	if nodeFromPackage {
		d.WriteString(nodeCheck(e.Node.Package))
		d.WriteString("RUN " + nodeLink(NodePath) + "\n")
	}
	d.WriteString(dockerInstall(e.Arch))
	d.WriteString("USER " + u.String() + "\n")
	d.WriteString(toolsCheck)
	return d.String()
}

// listsCheck is the shell command that stops the build, with the fix first, when no file
// matches the pattern lists: then the build can use no package source of the base. The package managers
// do not fail there while every package they install is in the base.
func listsCheck(lists string) string {
	return `{ ls ` + lists + ` >/dev/null 2>&1 \
      || { echo "Check that the build can reach the package sources of the base image." >&2; echo "no package list could be downloaded from any of them" >&2; exit 1; }; }`
}

// chromiumStep is the last command of the install step of entry e, by its source of
// Chromium. From a package, Chromium keeps no file that sets a user or group ID. Chrome
// for Testing is checked against its sum before it is extracted, and linked at
// /usr/bin/chromium.
func chromiumStep(e baseEntry) string {
	if e.Chromium.From == chromiumPackage {
		return `find ` + e.Chromium.Path + ` -xdev -type f \( -perm -4000 -o -perm -2000 \) -exec chmod ug-s {} +
`
	}
	a := e.Arch
	return `{ test ! -e /usr/bin/chromium \
      || { echo "Remove /usr/bin/chromium from the base image: the build links it to Chromium in ` + ChromiumPath + `" >&2; exit 1; }; } \
 && case "$(` + a.Command + `)" in \
      ` + a.AMD64 + `) archive=` + chromiumAMD64 + `; sum=` + chromiumAMD64Sum + ` ;; \
      ` + a.ARM64 + `) archive=` + chromiumARM64 + `; sum=` + chromiumARM64Sum + ` ;; \
      *) echo "Use an amd64 or arm64 Ubuntu image: ` + a.Command + ` prints $(` + a.Command + `)" >&2; exit 1 ;; \
    esac \
 && status="$(curl --silent --show-error --proto '=https' --proto-redir '=https' --max-redirs 0 --retry 3 --output /tmp/chromium.zip --write-out '%{http_code}' "` + chromiumSiteURL + `$archive" || true)" \
 && { test "$status" = 200 \
      || { echo "Check that the build can reach storage.googleapis.com." >&2; echo "the download of ` + chromiumSiteURL + `$archive returned status $status, not 200" >&2; exit 1; }; } \
 && { echo "$sum  /tmp/chromium.zip" | sha256sum -c - \
      || { echo "Update the sums in internal/prebuild/tools.go: the download of $archive is not Chromium ` + ChromiumVersion + `" >&2; exit 1; }; } \
 && mkdir /tmp/chromium && unzip -q /tmp/chromium.zip -d /tmp/chromium \
 && mv /tmp/chromium/chrome-linux* ` + ChromiumPath + ` \
 && rm -rf /tmp/chromium /tmp/chromium.zip \
 && chown -R 0:0 ` + ChromiumPath + ` \
 && chmod -R go-w,ug-s ` + ChromiumPath + ` \
 && ln -s ` + ChromiumPath + `/chrome /usr/bin/chromium
`
}

// nodeCheck is the step that stops the build when the node that package pkg installed
// is older than 20.19, the release the parsers need, with the fix first.
func nodeCheck(pkg string) string {
	return `RUN set -eu \
 && v="$(node --version)" \
 && major="${v#v}" && major="${major%%.*}" \
 && minor="${v#v*.}" && minor="${minor%%.*}" \
 && { [ "$major" -gt 20 ] || { [ "$major" -eq 20 ] && [ "$minor" -ge 19 ]; } \
      || { echo "use a base image whose ` + pkg + ` package is node 20.19 or later: it installs node $v" >&2; exit 1; }; }
`
}

// nodeLink is the shell line that links at to the node on the PATH, such as
// /usr/bin/node, so a hook finds the image's node at at; it leaves a file at at as it is.
func nodeLink(at string) string {
	return `test -e ` + at + ` || ln -s "$(command -v node)" ` + at
}

// dockerInstall adds the Docker engine's static binaries to /usr/local/bin, the folder the
// nested daemon's PATH has, and the Compose plugin to the system's cli-plugins folder,
// which the docker command reads whatever DOCKER_CONFIG is. Each download is checked
// against its sum before it is used. The Docker site does not redirect, so that download
// follows none; the Compose release is served from a redirect, which stays on https. The
// base's architecture is what a's command prints.
func dockerInstall(a baseArch) string {
	return `RUN set -eu \
 && case "$(` + a.Command + `)" in \
      ` + a.AMD64 + `) docker_dir=x86_64; docker_sum=` + dockerAMD64Sum + `; compose_arch=x86_64; compose_sum=` + composeAMD64Sum + ` ;; \
      ` + a.ARM64 + `) docker_dir=aarch64; docker_sum=` + dockerARM64Sum + `; compose_arch=aarch64; compose_sum=` + composeARM64Sum + ` ;; \
      *) echo "Use an amd64 or arm64 image: ` + a.Command + ` prints $(` + a.Command + `)" >&2; exit 1 ;; \
    esac \
 && status="$(curl --silent --show-error --proto '=https' --proto-redir '=https' --max-redirs 0 --retry 3 --output /tmp/docker.tgz --write-out '%{http_code}' "` + dockerSiteURL + `$docker_dir/docker-` + dockerVersion + `.tgz" || true)" \
 && { test "$status" = 200 \
      || { echo "Check that the build can reach download.docker.com." >&2; echo "the download of ` + dockerSiteURL + `$docker_dir/docker-` + dockerVersion + `.tgz returned status $status, not 200" >&2; exit 1; }; } \
 && { echo "$docker_sum  /tmp/docker.tgz" | sha256sum -c - \
      || { echo "Update the sums in internal/prebuild/tools.go: the download of docker-` + dockerVersion + `.tgz is not Docker ` + dockerVersion + `" >&2; exit 1; }; } \
 && tar -xzf /tmp/docker.tgz -C /usr/local/bin --strip-components=1 --no-same-owner \
      docker/dockerd docker/containerd docker/containerd-shim-runc-v2 docker/runc \
      docker/docker-init docker/docker-proxy docker/docker \
 && status="$(curl --silent --show-error --location --proto '=https' --proto-redir '=https' --max-redirs 5 --retry 3 --output /tmp/docker-compose --write-out '%{http_code}' "` + composeSiteURL + `docker-compose-linux-$compose_arch" || true)" \
 && { test "$status" = 200 \
      || { echo "Check that the build can reach github.com and release-assets.githubusercontent.com." >&2; echo "the download of ` + composeSiteURL + `docker-compose-linux-$compose_arch returned status $status, not 200" >&2; exit 1; }; } \
 && { echo "$compose_sum  /tmp/docker-compose" | sha256sum -c - \
      || { echo "Update the sums in internal/prebuild/tools.go: the download of docker-compose-linux-$compose_arch is not Compose ` + composeVersion + `" >&2; exit 1; }; } \
 && install -D -m 0755 -o 0 -g 0 /tmp/docker-compose ` + composePluginPath + ` \
 && rm -f /tmp/docker.tgz /tmp/docker-compose
`
}

// toolsCheck runs as the wall user. Each failure prints its fix first.
const toolsCheck = `RUN set -eu \
 && { test "$(command -v chromium)" = /usr/bin/chromium \
      || { echo "Install chromium at /usr/bin/chromium: command -v chromium prints '$(command -v chromium)'" >&2; exit 1; }; } \
 && echo "chromium: $(chromium --version)" \
 && echo "ffmpeg: $(ffmpeg -version | head -n 1)" \
 && echo "ffprobe: $(ffprobe -version | head -n 1)" \
 && echo "dockerd: $(dockerd --version)" \
 && echo "docker: $(docker --version)" \
 && { env -u DOCKER_CONFIG docker compose version >/dev/null \
      || { echo "Install the Compose plugin at ` + composePluginPath + `: docker compose version fails" >&2; exit 1; }; } \
 && echo "compose: $(env -u DOCKER_CONFIG docker compose version)" \
 && { node --version >/dev/null \
      || { echo "Use a base image whose node runs as the wall user, 20.19 or later: node --version fails" >&2; exit 1; }; } \
 && echo "node: $(node --version)" \
 && for pkg in $(node -p "Object.keys(require('` + ParsersPath + `/package.json').dependencies).join(' ')"); do \
      dir="` + ParsersPath + `/node_modules/$pkg"; \
      node -e "require('module').createRequire('` + ParsersPath + `/')('$pkg')" \
        || { echo "Use a base image with node 20.19 or later: require of $pkg from ` + ParsersPath + ` fails" >&2; exit 1; }; \
      want="$(node -p "require('` + ParsersPath + `/package.json').dependencies['$pkg']")"; \
      have="$(node -p "require('$dir/package.json').version")"; \
      [ "$have" = "$want" ] \
        || { echo "Run npm ci in parsers/: $pkg is $have, not $want" >&2; exit 1; }; \
      echo "$pkg: $have"; \
    done \
 && node -e 'const fs = require("fs"), g = "` + ParsersPath + `/grammars/"; \
      const { Parser, Language } = require("module").createRequire("` + ParsersPath + `/")("web-tree-sitter"); \
      (async () => { \
        await Parser.init(); \
        const p = new Parser(), names = []; \
        for (const [name, e] of Object.entries(JSON.parse(fs.readFileSync(g + "grammars.json")))) { \
          try { \
            p.setLanguage(await Language.load(fs.readFileSync(g + e.file))); \
            if (!["// c\n", "# c\n", "<?php // c\n"].some((s) => p.parse(s).rootNode.descendantsOfType(e.comment_types).length === 1)) \
              throw new Error("it parses no comment of " + e.comment_types.join(", ")); \
          } catch (err) { console.error("Use a base image with node 20.19 or later: the grammar of " + name + " in " + g + " fails: " + err.message); process.exit(1); } \
          names.push(name); \
        } \
        console.log("grammars: " + names.join(" ")); \
      })();' \
 && bad="$(find ` + ParsersPath + ` ! -type l \( -perm /022 -o ! -user root \) -print -quit)" \
 && { test -z "$bad" || { echo "Set root and mode 0755 or 0644 in ` + ParsersPath + `: $bad is not" >&2; exit 1; }; } \
 && { ! sh -c ': >> ` + ParsersPath + `/package.json' 2>/dev/null \
      || { echo "Make ` + ParsersPath + ` read-only for every user but root: the wall user changed a file there" >&2; exit 1; }; }
`

// copyToolsTree copies the folder src to the new folder dst: folders, regular files and links
// as they are, every file with mode 0644 and every folder 0755, whatever src has. It
// stops at any other kind of file.
func copyToolsTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			if err := os.Mkdir(to, 0o755); err != nil {
				return err
			}
			return os.Chmod(to, 0o755)
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(target, to)
		case d.Type().IsRegular():
			return copyToolsFile(p, to, 0o644)
		}
		return fmt.Errorf("copy %s: it is not a file, a folder or a link", integration.Printable(rel))
	})
}

// copyToolsFile writes the new file dst with src's content and the mode perm, whatever the
// umask.
func copyToolsFile(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chmod(dst, perm)
}
