package cmd_test

import (
	"testing"
)

// TestComposeNamesThePartsOfAPluginItDoesNotRead composes a plugin with lspServers in its
// plugin.json: one skipped row lists them, and a plugin without such a part gets no row.
func TestComposeNamesThePartsOfAPluginItDoesNotRead(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "plugin-alone", root)
	out, err := run(t, "harness", "compose")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wantsRow(t, out, "skipped", "lspServers of module acme-notes  (qory does not read these parts of a plugin)")

	root = newCheckout(t)
	copyFixture(t, "plugin-and-manifest", root)
	if out, err = run(t, "harness", "compose"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wantsNoRow(t, out, "skipped")
}
