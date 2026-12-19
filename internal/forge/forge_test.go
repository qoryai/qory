package forge

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"testing"
)

// contractFile is the contract file, from the package's folder.
const contractFile = "../../contracts/harness/v1/forges.json"

// TestEmbeddedFileIsTheContract keeps the package's copy equal to the contract file,
// byte for byte.
func TestEmbeddedFileIsTheContract(t *testing.T) {
	want, err := os.ReadFile(contractFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(file, want) {
		t.Fatalf("internal/forge/forges.json differs from %s", contractFile)
	}
}

// TestEveryEntryHasEveryMember decodes the file and checks that each entry has the seven
// members and no other, so a member left out is not read as its zero value.
func TestEveryEntryHasEveryMember(t *testing.T) {
	if _, err := decode(file); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Forges map[string]map[string]json.RawMessage `json:"forges"`
	}
	if err := json.Unmarshal(file, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Forges) == 0 {
		t.Fatal("the file lists no forge")
	}
	want := []string{"case_fold", "cli", "download_url", "kind", "name", "path_rule", "same_owner_reads"}
	for host, entry := range doc.Forges {
		var got []string
		for member := range entry {
			got = append(got, member)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s has the members %v; want %v", host, got, want)
		}
	}
}

// TestGitHubIsTodaysRules: the github.com entry has the rules qory applies to github.com
// in internal/preparation and internal/image, and the release address internal/update
// builds.
func TestGitHubIsTodaysRules(t *testing.T) {
	f, ok := Lookup("github.com")
	if !ok {
		t.Fatal("github.com is not listed")
	}
	want := Forge{
		Kind:           "github",
		Name:           "GitHub",
		CLI:            "gh",
		CaseFold:       true,
		SameOwnerReads: true,
		PathRule:       "^[^/]+/[^/]+$",
		DownloadURL:    "https://{host}/{path}/releases/download/v{version}/{file}",
	}
	if f != want {
		t.Errorf("github.com is %+v; want %+v", f, want)
	}
}

// TestLookupOfAnUnlistedHost is false.
func TestLookupOfAnUnlistedHost(t *testing.T) {
	if f, ok := Lookup("forge.example"); ok {
		t.Errorf("forge.example is %+v; want no entry", f)
	}
}

// TestDecodeRefusesAnUndefinedMember: a member the file does not define is an error.
func TestDecodeRefusesAnUndefinedMember(t *testing.T) {
	if _, err := decode([]byte(`{"forges": {"forge.example": {"kind": "github", "host": "forge.example"}}}`)); err == nil {
		t.Error("no error; want one for the member host")
	}
}

// TestTheRunAddsHostsTheFileDoesNotList: a host that Use sets is found, github.com keeps
// the file's entry, and the restore drops the run's hosts.
func TestTheRunAddsHostsTheFileDoesNotList(t *testing.T) {
	added := Forge{Kind: "example", Name: "Example Forge", PathRule: "^[^/]+$", DownloadURL: "https://{host}/{file}"}
	restore := Use(map[string]Forge{"forge.example": added, "github.com": added})
	if f, ok := Lookup("forge.example"); !ok || f != added {
		t.Errorf("forge.example is %+v, %v; want %+v", f, ok, added)
	}
	if f, _ := Lookup("github.com"); f == added {
		t.Error("the run's github.com entry replaces the file's")
	}
	restore()
	if f, ok := Lookup("forge.example"); ok {
		t.Errorf("forge.example is %+v after the restore; want no entry", f)
	}
}

// TestCLIsAreTheFilesCommandLines: the file's entries give gh once.
func TestCLIsAreTheFilesCommandLines(t *testing.T) {
	if got := CLIs(); !slices.Equal(got, []string{"gh"}) {
		t.Errorf("the file's command lines are %v; want [gh]", got)
	}
}

// TestMatchesReadsThePathRule: each path rule of the file takes the same paths matched
// against the whole path as matched as written, a rule matches the whole path, an entry
// with no path rule takes any path, and a path rule that is not a regular expression
// takes none.
func TestMatchesReadsThePathRule(t *testing.T) {
	paths := []string{"acme", "acme/shop", "Acme/Shop", "acme/shop/web", "group/sub/project", "group/sub/team/project", "a.b/c-d_e"}
	for _, host := range []string{"github.com", "gitlab.com", "codeberg.org"} {
		f, ok := Lookup(host)
		if !ok {
			t.Fatalf("%s is not listed", host)
		}
		for _, p := range paths {
			if written := regexp.MustCompile(f.PathRule).MatchString(p); f.Matches(p) != written {
				t.Errorf("%s %s: Matches %v, the rule as written %v", host, p, f.Matches(p), written)
			}
		}
	}
	if (Forge{PathRule: "[a-z]+"}).Matches("acme/shop") {
		t.Error("[a-z]+ takes acme/shop, which it matches only in part")
	}
	if !(Forge{}).Matches("acme") {
		t.Error("an entry with no path rule does not take acme")
	}
	if (Forge{PathRule: "("}).Matches("acme") {
		t.Error("a path rule that is not a regular expression takes acme")
	}
}

// TestHandlesTheKindsOfTheFile: github, gitlab and forgejo, and no other kind.
func TestHandlesTheKindsOfTheFile(t *testing.T) {
	for _, kind := range []string{"github", "gitlab", "forgejo"} {
		if !Handles(kind) {
			t.Errorf("%s is not handled", kind)
		}
	}
	if Handles("pagure") {
		t.Error("pagure is handled")
	}
}
