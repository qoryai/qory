package runtimeinstalltest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// Npm stands in for the npm registry on loopback: the dist-tags of
// @anthropic-ai/claude-code, the documents of the versions of
// @anthropic-ai/claude-code-<build>, such as linux-x64 or darwin-arm64, and their
// tarballs. One from [StartCodexNpm] publishes Codex instead: the dist-tags of
// @openai/codex, the documents of its versions <version>-<build>, and their tarballs.
type Npm struct {
	t           *testing.T
	srv         *httptest.Server
	codex       bool
	mu          sync.Mutex
	latest      string
	versions    map[string]npmVersion
	paths       []string
	tarballGets int
	// sign returns dist.signatures of a version's document; nil leaves them out.
	sign func(signed, integrity string) any
}

// npmVersion is a published version of a platform's package.
type npmVersion struct {
	integrity, tarball string
	body               []byte
}

// The packages the stub publishes.
const (
	npmTags     = "@anthropic-ai/claude-code"
	npmPlatform = "@anthropic-ai/claude-code-"
	// codexPackage is Codex's package, whose versions include each platform's build.
	codexPackage = "@openai/codex"
)

// StartNpm starts an npm stub on loopback until the test ends.
func StartNpm(t *testing.T) *Npm {
	n := &Npm{t: t, versions: map[string]npmVersion{}}
	n.srv = httptest.NewServer(http.HandlerFunc(n.serve))
	t.Cleanup(n.srv.Close)
	return n
}

// StartCodexNpm starts an npm stub of Codex on loopback until the test ends.
func StartCodexNpm(t *testing.T) *Npm {
	n := StartNpm(t)
	n.codex = true
	return n
}

// URL is the stub's base URL, http on loopback.
func (n *Npm) URL() string { return n.srv.URL }

// Publish publishes version for x64 and arm64, each tarball's program the text
// "<version> <amd64 or arm64>", see [PlainTarball], and makes it latest.
func (n *Npm) Publish(version string) {
	for cpu, arch := range map[string]string{"x64": "amd64", "arm64": "arm64"} {
		b := PlainTarball(n.t, version+" "+arch)
		if n.codex {
			b = CodexTarball(n.t, version, arch)
		}
		n.PublishWith(cpu, version, b, Integrity(b), "")
	}
	n.SetLatest(version)
}

// PublishMac publishes version's Mac builds, darwin-x64 and darwin-arm64, each tarball's
// program the text "<version> darwin/<amd64 or arm64>", see [PlainTarball] and
// [CodexMacTarball], and makes it latest.
func (n *Npm) PublishMac(version string) {
	for cpu, arch := range map[string]string{"x64": "amd64", "arm64": "arm64"} {
		b := PlainTarball(n.t, version+" darwin/"+arch)
		if n.codex {
			b = CodexMacTarball(n.t, version, arch)
		}
		n.PublishBuild("darwin-"+cpu, version, b, Integrity(b), "")
	}
	n.SetLatest(version)
}

// PublishWith is [Npm.PublishBuild] of the Linux build for cpu, x64 or arm64.
func (n *Npm) PublishWith(cpu, version string, tarball []byte, integrity, tarballURL string) {
	n.PublishBuild("linux-"+cpu, version, tarball, integrity, tarballURL)
}

// PublishBuild publishes version's build, such as linux-x64, with tarball, integrity as
// its dist.integrity, and tarballURL as its dist.tarball; an empty tarballURL is the
// tarball's path on the stub.
func (n *Npm) PublishBuild(build, version string, tarball []byte, integrity, tarballURL string) {
	if tarballURL == "" {
		tarballURL = n.srv.URL + "/" + npmPlatform + build + "/-/claude-code-" + build + "-" + version + ".tgz"
		if n.codex {
			tarballURL = n.srv.URL + "/" + codexPackage + "/-/codex-" + version + "-" + build + ".tgz"
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.versions[build+" "+version] = npmVersion{integrity: integrity, tarball: tarballURL, body: tarball}
}

// SignWith makes each version's document have sign(signed, integrity) as its
// dist.signatures, where signed is <package>@<version>, or none when sign returns nil.
// By default the stub signs with [Signatures].
func (n *Npm) SignWith(sign func(signed, integrity string) any) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sign = sign
}

// SetLatest sets the dist-tag latest to version.
func (n *Npm) SetLatest(version string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.latest = version
}

// Paths is the path of each request the stub got, in order.
func (n *Npm) Paths() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.paths...)
}

// TarballGets is how many tarballs the stub returned.
func (n *Npm) TarballGets() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.tarballGets
}

func (n *Npm) serve(w http.ResponseWriter, req *http.Request) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.paths = append(n.paths, req.URL.Path)
	tags := npmTags
	if n.codex {
		tags = codexPackage
	}
	if req.URL.Path == "/-/package/"+tags+"/dist-tags" {
		if n.latest == "" {
			http.NotFound(w, req)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"latest": n.latest})
		return
	}
	for key, v := range n.versions {
		build, version, _ := strings.Cut(key, " ")
		name, docVersion := npmPlatform+build, version
		if n.codex {
			name, docVersion = codexPackage, version+"-"+build
		}
		if req.URL.Path == "/"+name+"/"+docVersion {
			dist := map[string]any{"integrity": v.integrity, "tarball": v.tarball}
			sign := n.sign
			if sign == nil {
				sign = func(signed, integrity string) any { return Signatures(signed, integrity) }
			}
			if sigs := sign(name+"@"+docVersion, v.integrity); sigs != nil {
				dist["signatures"] = sigs
			}
			doc := map[string]any{"name": name, "version": docVersion, "dist": dist}
			_ = json.NewEncoder(w).Encode(doc)
			return
		}
		if strings.HasSuffix(v.tarball, req.URL.Path) && strings.HasSuffix(req.URL.Path, ".tgz") {
			n.tarballGets++
			_, _ = w.Write(v.body)
			return
		}
	}
	http.NotFound(w, req)
}
