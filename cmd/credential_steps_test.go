package cmd_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/forager/gateway"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
)

// packagesKey is a token for a private package source in forager.yaml's form, indented to
// continue the gateway section, with steps: read and the paths that steps needs.
const packagesKey = "  credentials:\n    packages:\n      env: PACKAGES_TOKEN\n      hosts: [npm.example.com]\n      paths: [/npm/*]\n      auth: {scheme: bearer}\n      steps: read\n"

// TestGatewayHandsForagerTheStepsOfACredential is qory gateway handing the gateway it
// starts a credential with steps: read as forager.yaml sets it, and one without steps
// with none.
func TestGatewayHandsForagerTheStepsOfACredential(t *testing.T) {
	emptyDir(t)
	var got gateway.Config
	stopped := errors.New("the test stopped the gateway before it started")
	t.Cleanup(cmd.SetStartGateway(func(cfg gateway.Config) error {
		got = cfg
		return stopped
	}))
	serverFile(t, newGatewayServer(t), "  listen: 127.0.0.1:0\n"+gatewayTLS+packagesKey+"    tracker:\n      env: TRACKER_TOKEN\n      hosts: [api.example.com]\n      auth: {scheme: bearer}\n")
	writeCertificate(t)
	out, err := run(t, "gateway")
	if err == nil || !strings.Contains(err.Error(), stopped.Error()) {
		t.Fatalf("qory gateway did not reach the gateway's start: %v\n%s", err, out)
	}
	if len(got.Credentials) != 2 {
		t.Fatalf("credentials %+v, want packages and tracker", got.Credentials)
	}
	if c := got.Credentials[0]; c.Name != "packages" || c.Steps != "read" {
		t.Errorf("packages: %+v, want steps read", c)
	}
	if c := got.Credentials[1]; c.Name != "tracker" || c.Steps != "" {
		t.Errorf("tracker: %+v, want no steps", c)
	}
}

// TestGatewayStopsOnStepsForagerRefuses is qory gateway stopping, before the gateway
// starts, on steps that fail Forager's check, with an input error that has Forager's
// fix and reason after forager.yaml's: steps on a model key, a value other than read, and
// steps with no paths.
func TestGatewayStopsOnStepsForagerRefuses(t *testing.T) {
	emptyDir(t)
	t.Cleanup(cmd.SetStartGateway(func(gateway.Config) error { return errors.New("the gateway started") }))
	for _, c := range []struct{ entry, want string }{
		{"{env: MODEL_TOKEN, format: anthropic-messages, endpoint: \"https://api.model.example\", auth: {scheme: bearer}, steps: read}",
			"Fix the credential model in forager.yaml.\n  credential model: remove steps.\n  a model key never reaches a step.\n  credential model is in forager.yaml."},
		{"{env: PACKAGES_TOKEN, hosts: [npm.example.com], paths: [/npm/*], auth: {scheme: bearer}, steps: write}",
			"Fix the credential model in forager.yaml.\n  credential model: set steps to read.\n  read is the one value of steps; or remove steps.\n  credential model is in forager.yaml."},
		{"{env: PACKAGES_TOKEN, hosts: [npm.example.com], auth: {scheme: bearer}, steps: read}",
			"Fix the credential model in forager.yaml.\n  credential model: add paths.\n  a step gets the credential only on its paths; or remove steps.\n  credential model is in forager.yaml."},
	} {
		serverFile(t, newGatewayServer(t), "  listen: 127.0.0.1:0\n"+gatewayTLS+"  credentials:\n    model: "+c.entry+"\n")
		writeCertificate(t)
		out, err := run(t, "gateway")
		if err == nil || err.Error() != c.want || cmd.ExitCode(err) != cmd.ExitInput {
			t.Errorf("%s: %v (exit %d), want %q\n%s", c.entry, err, cmd.ExitCode(err), c.want, out)
		}
	}
}

// TestRunStopsOnStepsForagerRefuses is a person's qory run stopping, before the session
// joins, on steps with no paths, with the input error that qory gateway prints, exit 2.
func TestRunStopsOnStepsForagerRefuses(t *testing.T) {
	committedFixture(t)
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"),
		"gateway:\n  credentials:\n    packages: {env: PACKAGES_TOKEN, hosts: [npm.example.com], auth: {scheme: bearer}, steps: read}\n")
	joined := false
	t.Cleanup(cmd.SetJoinResult(func(session.SessionSpec) (*session.Result, error) {
		joined = true
		return &session.Result{}, nil
	}))
	out, err := run(t, "run", "claude", "--wall", "none", "--", "-p", "hi")
	const want = "Fix the credential packages in forager.yaml.\n  credential packages: add paths.\n  a step gets the credential only on its paths; or remove steps.\n  credential packages is in forager.yaml."
	if err == nil || err.Error() != want || cmd.ExitCode(err) != cmd.ExitInput || joined {
		t.Errorf("%v (exit %d, joined %v), want %q, exit 2, no join\n%s", err, cmd.ExitCode(err), joined, want, out)
	}
}

// TestGatewayGivesForagerBothVersions is qory gateway handing the gateway it starts
// Forager's version, which each run's dev.qory.run.registered has as forager_version and
// each request to the server in its User-Agent, and qory's, which that event has as
// qory_version.
func TestGatewayGivesForagerBothVersions(t *testing.T) {
	emptyDir(t)
	var got gateway.Config
	stopped := errors.New("the test stopped the gateway before it started")
	t.Cleanup(cmd.SetStartGateway(func(cfg gateway.Config) error {
		got = cfg
		return stopped
	}))
	serverFile(t, newGatewayServer(t), "  listen: 127.0.0.1:0\n"+gatewayTLS)
	writeCertificate(t)
	out, err := run(t, "gateway")
	if err == nil || !strings.Contains(err.Error(), stopped.Error()) {
		t.Fatalf("qory gateway did not reach the gateway's start: %v\n%s", err, out)
	}
	if got.Version != cmd.ForagerVersion() || got.QoryVersion != cmd.QoryVersion() {
		t.Errorf("the gateway's versions are %q and %q, want Forager's %q and qory's %q", got.Version, got.QoryVersion, cmd.ForagerVersion(), cmd.QoryVersion())
	}
}
