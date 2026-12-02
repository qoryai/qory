package denylist_test

import (
	"testing"

	"github.com/qoryai/qory/internal/denylist"
)

// TestDeniedAndCredential is each part of the deny list: a name and a pattern match
// through Denied, a forge token and a model key through Credential, each regardless of
// case, and a name in none of them through neither.
func TestDeniedAndCredential(t *testing.T) {
	for _, c := range []struct {
		name               string
		denied, credential bool
	}{
		{"PATH", true, false},
		{"ld_preload", true, false},
		{"HTTPS_PROXY", true, false},
		{"QORY_HARNESS_HOME", true, false},
		{"GH_TOKEN", false, true},
		{"anthropic_api_key", false, true},
		{"PNPM_STORE", false, false},
		{"LD_LIBRARY_PATH", false, false},
	} {
		denied, err := denylist.Denied(c.name)
		if err != nil || denied != c.denied {
			t.Errorf("Denied(%s) = %t, %v; want %t", c.name, denied, err, c.denied)
		}
		credential, err := denylist.Credential(c.name)
		if err != nil || credential != c.credential {
			t.Errorf("Credential(%s) = %t, %v; want %t", c.name, credential, err, c.credential)
		}
	}
}
