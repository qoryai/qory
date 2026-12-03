package cmd_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/proxygit/proxygittest"
)

// TestAModuleEnvOutsideTheModuleReachesTheSetup is a walled run from a control plane that
// lists acme/shop, set up outside, whose environment Forager resolves at a gateway in
// this process. acme/shop composes module core of acme/tools, which exports PNPM_STORE
// as /tmp/pnpm-store, a folder outside the module: the session's launch defaults and the
// setup container's variables have PNPM_STORE=/tmp/pnpm-store, not joined to the home.
func TestAModuleEnvOutsideTheModuleReachesTheSetup(t *testing.T) {
	h := newHostFetch(t, "https://"+proxygittest.Host+"/acme/tools.git", "main")
	h.server.Repository(t, "acme/tools", "main", map[string]string{
		"modules/core/qory-module.yaml": "apiVersion: qory.dev/v1alpha1\nname: core\nenv:\n  PNPM_STORE: /tmp/pnpm-store\n",
	})
	docker, _ := fakeDocker(t)
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), "wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n")
	gw := newKeyedGateway(t)
	key := mintRunKey(t, keyRunID, gw.url())
	t.Setenv("QORY_RUN_KEY", "")
	var setups []session.SetupSpec
	var joins []session.SessionSpec
	_, _, restore := cmd.OpenNowhereWith(cmd.Nowhere{
		System: proxygittest.Host, Repositories: "acme/shop",
		Proxy: h.server.Proxy.URL, CABundle: h.server.Proxy.CABundle, Dir: h.runDir,
		StackProxy: h.server.Stack.URL, StackCABundle: h.server.Stack.CABundle,
		AtGateway: true, RealEnv: true,
		Setup: func(s session.SetupSpec) error {
			setups = append(setups, s)
			return nil
		},
	})
	defer restore()
	defer cmd.SetJoinSession(func(s session.SessionSpec) { joins = append(joins, s) })()
	out, err := run(t, "run", "claude", "--home", t.TempDir(), "--run-key-fd", descriptor(t, key))
	if !errors.Is(err, cmd.ErrJoinedNowhere) || len(setups) != 1 || len(joins) != 1 {
		t.Fatalf("%d setups, %d joins, %v (exit %d)\n%s", len(setups), len(joins), err, cmd.ExitCode(err), out)
	}
	const want = "PNPM_STORE=/tmp/pnpm-store"
	if !slices.Contains(joins[0].LaunchDefaults, want) {
		t.Errorf("the launch defaults %q lack %s", joins[0].LaunchDefaults, want)
	}
	if !slices.Contains(setups[0].Env, want) {
		t.Errorf("the setup's variables lack %s", want)
	}
}
