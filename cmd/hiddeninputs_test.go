package cmd_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/compose"
)

// keepsInputsDocker is [checkDocker] for a check that passes, which copies to kept the
// inputs.json that each push check's container mounts, as the container gets it.
func keepsInputsDocker(t *testing.T) (docker, log, kept string) {
	t.Helper()
	inner, log := checkDocker(t, 0, "")
	dir := tempDir(t)
	kept = filepath.Join(dir, "kept.json")
	docker = filepath.Join(dir, "docker")
	writeFile(t, docker, `#!/bin/sh
if [ "$1" = create ]; then
	for a in "$@"; do
		case "$a" in
		type=bind,src=*,dst=*/in/inputs.json,readonly)
			s=${a#type=bind,src=}
			cp "${s%%,dst=*}" `+kept+` ;;
		esac
	done
fi
exec `+inner+` "$@"
`)
	if err := os.Chmod(docker, 0o755); err != nil {
		t.Fatal(err)
	}
	return docker, log, kept
}

// TestTheAgentReadsHiddenCharactersOfItsInputsEscaped is a walled write run from a run
// code whose ticket title has U+202E and whose comment has U+E0041, with a push check of
// pull-request, and whose session commits a file, so the push runs the check. The
// session's inputs.json and its copy in the home have each hidden character written as
// <U+XXXX>, with < as the character and not as the JSON escape \u003c, and the member qory
// as qory writes it. The push check's copy has the inputs as the documents have them.
func TestTheAgentReadsHiddenCharactersOfItsInputsEscaped(t *testing.T) {
	docker, log, kept := keepsInputsDocker(t)
	p, _ := sharedPushRepo(t)
	walledBy(t, docker)
	t.Cleanup(cmd.SetLoadPushChecks(func(string) ([]compose.PushCheck, error) {
		return []compose.PushCheck{{Type: "pull-request", Module: "hello", Command: []string{"bin/check"}}}, nil
	}))
	shared := p.change
	p.change = func(d map[string]any) {
		shared(d)
		inputs := d["inputs"].(map[string]any)
		inputs["ticket"].(map[string]any)["title"] = "Checkout fails ‮on an empty cart"
		inputs["comments"].([]any)[0].(map[string]any)["body"] = "It started after the last cart change.\U000E0041"
	}
	var written, copied []byte
	p.mountsOf = func(spec session.SessionSpec) {
		in := inputsAtJoin(t, spec)
		written, copied = in.written, in.copied
	}
	r := p.run(t, func(d string) {
		writeFile(t, filepath.Join(d, "cart.txt"), "cart\n")
		commitAll(t, d, "Add the cart file")
	}, numbered())
	r.wantsClose(t, event.StateSucceeded, 0)
	type ticket struct {
		Ticket   struct{ Title string }
		Comments []struct{ Body string }
		Qory     json.RawMessage
	}
	read := func(what string, b []byte) ticket {
		var v ticket
		if err := json.Unmarshal(b, &v); err != nil || len(v.Comments) == 0 {
			t.Fatalf("%s %q: %v", what, b, err)
		}
		return v
	}
	session, home := read("the session's inputs.json", written), read("the copy in the home", copied)
	if session.Ticket.Title != "Checkout fails <U+202E>on an empty cart" || session.Comments[0].Body != "It started after the last cart change.<U+E0041>" {
		t.Errorf("the session's inputs.json has %q and %q", session.Ticket.Title, session.Comments[0].Body)
	}
	if string(copied) != string(written) || strings.Contains(string(written), `\u003c`) {
		t.Errorf("the copy in the home is %q, want the session's bytes %q, with no \\u003c", copied, written)
	}
	checked, err := os.ReadFile(kept)
	if err != nil {
		t.Fatalf("no push check got inputs.json: %v\n%s", err, checkLog(t, log))
	}
	check := read("the push check's inputs.json", checked)
	if check.Ticket.Title != "Checkout fails ‮on an empty cart" || check.Comments[0].Body != "It started after the last cart change.\U000E0041" {
		t.Errorf("the push check's inputs.json has %q and %q, want the raw text", check.Ticket.Title, check.Comments[0].Body)
	}
	if string(home.Qory) != string(session.Qory) {
		t.Errorf("the member qory differs: %s and %s", home.Qory, session.Qory)
	}
}
