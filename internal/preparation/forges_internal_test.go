package preparation

import (
	"slices"
	"testing"

	"github.com/qoryai/qory/internal/forge"
)

// TestAHostTheRunAddedHasTheRulesOfItsEntry: forge.example.com, which the run's documents
// add with case_fold, same_owner_reads and an owner/name path_rule, gets github.com's
// stops and its comparison in any case. The same lists pass on git.example.com, a host
// with no entry.
func TestAHostTheRunAddedHasTheRulesOfItsEntry(t *testing.T) {
	const host = "forge.example.com"
	t.Cleanup(forge.Use(map[string]forge.Forge{host: {
		Kind: "example", Name: "Example Forge", CaseFold: true, SameOwnerReads: true,
		PathRule: "^[^/]+/[^/]+$", DownloadURL: "https://{host}/{path}/{file}",
	}}))
	at := Target{System: host, Path: "acme/shop", Reads: []Read{{host, "Acme/Shop"}, {host, "acme/api"}}}
	if paths, target, err := at.Repositories(host); err != nil || !target || !slices.Equal(paths, []string{"acme/shop", "acme/api"}) {
		t.Errorf("one repository in two cases: %v %v %v", paths, target, err)
	}
	if !SameRepository(host, "Acme/Shop", "acme/shop") || SameRepository("git.example.com", "Acme/Shop", "acme/shop") {
		t.Error("SameRepository does not follow case_fold")
	}
	for _, c := range []struct {
		name string
		at   Target
		want string
	}{
		{"another owner", Target{System: host, Path: "acme/shop", Reads: []Read{{host, "other/api"}}},
			"qory run: A read target is of another owner, so the run did not start; the code is used\n  The read target other/api is of owner other, and on forge.example.com the repositories of a run are of one owner, acme."},
		{"not the path rule", Target{System: host, Path: "acme/shop/web"},
			"qory run: A target is not a repository path, so the run did not start; the code is used\n  acme/shop/web is not a repository path on forge.example.com."},
	} {
		if _, _, err := c.at.Repositories(host); err == nil || err.Error() != c.want {
			t.Errorf("%s: %v\nwant %s", c.name, err, c.want)
		}
		c.at.System = "git.example.com"
		for i := range c.at.Reads {
			c.at.Reads[i].System = "git.example.com"
		}
		if _, _, err := c.at.Repositories("git.example.com"); err != nil {
			t.Errorf("%s on git.example.com: %v", c.name, err)
		}
	}
	if _, err := Check(host, "acme/shop,ACME/shop"); err == nil {
		t.Error("Check takes one repository twice in two cases")
	}
}

// TestTheForgeFileHostsHaveTheirPathRules: gitlab.com takes a path of a group and
// subgroups, and refuses one segment; codeberg.org takes owner/name alone.
func TestTheForgeFileHostsHaveTheirPathRules(t *testing.T) {
	for _, c := range []struct {
		system, list string
		ok           bool
	}{
		{"gitlab.com", "group/sub/project", true},
		{"gitlab.com", "project", false},
		{"codeberg.org", "acme/shop", true},
		{"codeberg.org", "group/sub/project", false},
	} {
		if _, err := Check(c.system, c.list); (err == nil) != c.ok {
			t.Errorf("%s %s: %v, want passed %v", c.system, c.list, err, c.ok)
		}
	}
}
