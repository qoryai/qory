package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/session/runtimes"
	"github.com/qoryai/forager/wall"
	"github.com/spf13/cobra"

	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/render"
)

// agentEnvArgs are the arguments that select the hidden verb a walled run of Claude Code
// starts the agent through.
var agentEnvArgs = []string{"run", "agent-env"}

// keptFile is the name of the file of kept names in the folder [wrapAgentEnv] makes.
const keptFile = "kept"

// wrapsAgentEnv reports whether a run starts its agent through the agent-env verb: a
// run behind a wall whose agent starts on a fresh home, that of a runtime that is a
// [render.AgentHomer]. A test replaces it.
var wrapsAgentEnv = func(freshHome, walled bool) bool { return freshHome && walled }

// wrapAgentEnv starts the agent of a walled run through the agent-env verb, which
// removes the image's values of the [preparation.Dropped] names, keeping the ones
// Forager sets for the run and a prefixed name's value that is the gateway's
// placeholder. Forager unsets the runtime's declared, reserved and denied names and the
// node's denied ones when nothing sets them, but no other variable of the image: not
// the other names with one of [agentenv.Prefixes] or among [agentenv.Names], the proxy
// variables or the variables that point at authorities, which is why the verb drops
// them. Forager's environment file wins over the image's value for every name it sets,
// so the names it sets are the ones kept: the wall's, the session's, QORY_RUN_API for a
// run with a run API (runAPI true), QORY_HOST_URL for a run with a route to qory, the
// runtime's declared and reserved variables and the ones it reads a model key and its
// model endpoint from, the fixed variables of the runtime's descriptor, the harness's
// fixed values, and the run's variables as resolved, which are known once the gateway
// answered. They go, names alone, into a file in a folder qory makes for it, outside the
// checkout and the run directory, which the container sees read-only at the same path;
// the run's resolved names are added when Forager resolves them, before the wall starts.
// A gateway's placeholder whose name qory does not know is kept by its value
// when its name has one of [agentenv.Prefixes], see [preparation.AgentEnv]. This guards
// against the values the image's environment leaves in place, not against the image's
// programs or the repository's commands, which run as the agent's user in the agent's
// container and can change what the agent reads by other means; against them, the boundary is the wall. The verb's words, before the launch's,
// hold no -p, --print or --settings, so Forager reads the launch's arguments as before.
// With link, the verb's words also contain the folder of the agent's home and its place
// below HOME that the verb links, see [preparation.LinkTranscripts].
// It returns what removes the folder once the run is over.
func wrapAgentEnv(spec *runSpec, runAPI bool, link transcriptLink, report func(string)) (func(), error) {
	d, ok := spec.Wall.(*wall.Docker)
	if !ok {
		return func() {}, nil
	}
	tmp, err := os.MkdirTemp("", "qory-agent-env-")
	if err != nil {
		return nil, err
	}
	done := func() { _ = os.RemoveAll(tmp) }
	dir, err := filepath.EvalSymlinks(tmp)
	if err == nil {
		// Read by the container's user, whoever that is; written by this user alone.
		err = os.Chmod(dir, 0o755)
	}
	if err != nil {
		done()
		return nil, err
	}
	file := filepath.Join(dir, keptFile)
	always, ca, err := keptNames(spec, d, runAPI)
	if err != nil {
		done()
		return nil, err
	}
	rt := agentEnvRuntime(spec.Runtime)
	if err := writeKept(file, preparation.Kept{Always: always, CA: ca, Runtime: rt}); err != nil {
		done()
		return nil, err
	}
	spec.Mounts = append(spec.Mounts, wall.Mount{Path: dir, ReadOnly: true})
	spec.Args = slices.Concat(agentEnvArgs, []string{file}, link.args(), []string{"--", spec.Command}, spec.Args)
	spec.Command = wall.HelperPath
	before := spec.OnVariables
	spec.OnVariables = func(a session.Applied) {
		if before != nil {
			before(a)
		}
		resolved := slices.Clone(always)
		// A name is as the agent's container gets it: X for a value passed as AGENT_X.
		for _, v := range a {
			if v.From != "" {
				resolved = append(resolved, v.Name)
			}
		}
		if err := writeKept(file, preparation.Kept{Always: resolved, CA: ca, Runtime: rt}); err != nil {
			report("the names of the run's variables could not be written, so the agent starts without the values of those among the names qory removes from the image's: " + err.Error())
		}
	}
	return done, nil
}

// transcriptLink is the folder of the agent's home that the agent-env verb links to the
// place where Forager binds the run's transcript folder, and that place, relative to
// HOME; both are empty for a run with no link.
type transcriptLink struct{ folder, under string }

// args are the link's words of the verb, none for no link.
func (l transcriptLink) args() []string {
	if l.folder == "" {
		return nil
	}
	return []string{l.folder, l.under}
}

// keptNames are the names Forager sets for a walled run before the run's variables are
// resolved: always, the wall's proxy and socket names, QORY_RUN_ID, QORY_SESSION, the
// session's number in the run, QORY_HARNESS_HOME with a harness home, QORY_RUN_API for a
// run with a run API (runAPI true), QORY_HOST_URL for a run with a route to qory
// (OpenSpec.QoryRoute), the runtime's
// declared and reserved variables and the variables it reads a model key
// from, which Forager sets behind a wall to a placeholder or to a value passed for them,
// or unsets them, the variable it reads its model endpoint from, which Forager sets to
// the default model provider credential's endpoint or to a passed value its endpoint
// rule keeps, or unsets, the fixed variables of the runtime's descriptor, which Forager
// sets in every launch, read from runtimes.json, and the harness's fixed values; and ca,
// the names the wall sets only when the run has an authority.
func keptNames(spec *runSpec, d *wall.Docker, runAPI bool) (always, ca []string, err error) {
	ca = d.SetsWithAuthority()
	for _, n := range d.Sets() {
		if !slices.Contains(ca, n) {
			always = append(always, n)
		}
	}
	always = append(always, session.EnvRunID, session.EnvSession)
	if spec.HarnessHome != "" {
		always = append(always, session.EnvHarnessHome)
	}
	if runAPI {
		always = append(always, session.EnvRunAPI)
	}
	if spec.QoryRoute != nil {
		always = append(always, session.EnvQoryHost)
	}
	always = append(always, credentialVariables(spec.Runtime)...)
	// The default model provider credential's endpoint, which Forager sets and the
	// resolved variables list no entry for when no source sets the name. Behind a wall,
	// Forager unsets the image's value of it when nothing sets it, before the verb runs.
	if m, ok := spec.Runtime.(runtimes.Model); ok {
		if model, ok := m.Model(); ok && model.Endpoint.Variable != "" {
			always = append(always, model.Endpoint.Variable)
		}
	}
	fixed, err := foragerFixed(spec.Runtime.Name())
	if err != nil {
		return nil, nil, err
	}
	for _, kv := range slices.Concat(fixed, spec.LaunchFixed) {
		name, _, _ := strings.Cut(kv, "=")
		always = append(always, name)
	}
	return always, ca, nil
}

// hasRunAPI reports whether run has a run API: Forager sets QORY_RUN_API in each
// session of the run to the base URL [openedRun.RunAPI] returns, which comes from the
// gateway's response to the run's open, and sets no QORY_RUN_API for a run with none.
// It is false too once the run is closing; no session joins the run then.
func hasRunAPI(run openedRun) bool {
	_, base, err := run.RunAPI()
	return err == nil && base != ""
}

// agentEnvRuntime is what the agent-env verb reads of rt, the session's runtime: its
// name, and from its descriptor, its title, its env_prefixes and secrets.denies, whose
// image values the verb drops, and its system_config, where the image may have nothing.
func agentEnvRuntime(rt runtimes.Runtime) preparation.Runtime {
	out := preparation.Runtime{Name: rt.Name(), Title: rt.Name(), SystemConfig: systemConfig(rt)}
	if r, err := render.Lookup(rt.Name()); err == nil {
		out.Title = runtimeTitle(r)
	}
	if p, ok := rt.(runtimes.EnvPrefixes); ok {
		out.Env.Prefixes = p.EnvPrefixes()
	}
	if s, ok := rt.(runtimes.Secrets); ok {
		out.Env.Denies = s.Secrets().Denies
	}
	return out
}

// writeKept writes the file of kept names through a file beside it, renamed over it, so
// the container never reads half of one.
func writeKept(file string, k preparation.Kept) error {
	next := file + ".next"
	if err := os.WriteFile(next, k.File(), 0o644); err != nil {
		return err
	}
	if err := os.Chmod(next, 0o644); err != nil {
		return err
	}
	return os.Rename(next, file)
}

// newAgentEnv builds the hidden agent-env verb, what a walled run of Claude Code starts
// the agent through, after the setup commands when they run inside the wall: it first
// makes the agent's home fresh, [preparation.FreshHome], and fails on anything the image
// or the setup commands put there, and makes the store's folder for a run that cannot
// write its checkout, which is the verb's working folder; with a folder and a place
// between the file and --, it then links that folder of the home to that place below
// HOME, [preparation.LinkTranscripts]; it then writes into the home what the session's
// runtime reads there at its start, [preparation.PrepareHome]; it then reads the kept
// names from the file its first argument names, removes from its environment every
// [preparation.Dropped] name the file does not keep, but a prefixed name holding the
// gateway's placeholder, and executes the launch after -- with its arguments as given,
// after the ones of [agentEnvResults]. It parses no flag. It prints nothing; on a failure
// it prints the fix first, then any cause on the next line, naming no value, and the agent
// does not start.
func newAgentEnv() *cobra.Command {
	return &cobra.Command{
		Use:                "agent-env file [folder place] -- command [argument...]",
		Short:              "Start the agent without the image's values of the variables qory removes",
		Hidden:             true,
		Annotations:        map[string]string{inWall: "agent-env"},
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			// Last before the agent: its home, made fresh, then the link of its
			// transcripts, made after the check that the home is empty, and the folder of
			// its long tool results, made through that link.
			kept, err := agentEnvKept(args)
			if err == nil {
				err = preparation.FreshHome(os.Getenv, !checkoutWritable("."), kept.Runtime)
			}
			var path string
			var argv, env []string
			if err == nil {
				err = agentEnvLink(args, kept.Runtime)
			}
			if err == nil {
				err = preparation.PrepareHome(os.Getenv, kept.Runtime)
			}
			if err == nil {
				path, argv, env, err = agentEnvLaunch(args, kept, os.Environ())
			}
			if err == nil {
				argv, err = agentEnvResults(args, argv, kept.Runtime)
			}
			if err == nil {
				err = syscall.Exec(path, argv, env)
			}
			err = fmt.Errorf("qory run agent-env: %w", err)
			fmt.Fprintln(cmd.ErrOrStderr(), err)
			return reported(err)
		},
	}
}

// agentEnvParts splits the agent-env verb's arguments: the kept names' file, then the
// transcripts' folder and place or nothing, then --, then the launch.
func agentEnvParts(args []string) (file string, link transcriptLink, launch []string, err error) {
	i := slices.Index(args, "--")
	switch {
	case i == 1 && len(args) > 2:
	case i == 3 && len(args) > 4 && args[1] != "":
		link = transcriptLink{folder: args[1], under: args[2]}
	default:
		return "", link, nil, errors.New("point wall.helper at the Linux build of the qory that starts the run: the verb takes the file of kept names, the transcripts' folder and place when it links them, --, and the command")
	}
	return args[0], link, args[i+1:], nil
}

// agentEnvLink makes the link of the transcripts that the agent-env verb's arguments
// have, for a session of rt, see [preparation.LinkTranscripts], and nothing for arguments
// with none.
func agentEnvLink(args []string, rt preparation.Runtime) error {
	_, link, _, err := agentEnvParts(args)
	if err != nil {
		return err
	}
	return preparation.LinkTranscripts(os.Getenv, link.folder, link.under, rt)
}

// agentEnvResults is argv, the launch of a session of rt, with the arguments that let the
// agent read its long tool results through the link of the transcripts, see
// [preparation.OpenSavedResults], and argv for the verb's arguments args with no link.
func agentEnvResults(args, argv []string, rt preparation.Runtime) ([]string, error) {
	_, link, _, err := agentEnvParts(args)
	if err != nil || link.folder == "" {
		return argv, err
	}
	// The program reads its working folder with each link resolved.
	cwd, err := os.Getwd()
	if err == nil {
		cwd, err = filepath.EvalSymlinks(cwd)
	}
	if err != nil {
		return nil, err
	}
	launch := preparation.OpenSavedResults(os.Getenv, link.folder, link.under, cwd, newUUID(), argv[1:], rt)
	return append(argv[:1:1], launch...), nil
}

// agentEnvKept reads the file of the agent-env verb's arguments, see [preparation.Kept].
func agentEnvKept(args []string) (preparation.Kept, error) {
	file, _, _, err := agentEnvParts(args)
	if err != nil {
		return preparation.Kept{}, err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return preparation.Kept{}, err
	}
	kept, err := preparation.ReadKept(data)
	if err != nil {
		return preparation.Kept{}, fmt.Errorf("%s: %w", file, err)
	}
	return kept, nil
}

// agentEnvLaunch is what the agent-env verb executes for its arguments, the kept names'
// file, the link's words when there are any, -- and the launch, with kept, that file as
// read: the program's path, found as the shell finds it, the launch as given, and env
// without the names it drops.
func agentEnvLaunch(args []string, kept preparation.Kept, env []string) (string, []string, []string, error) {
	_, _, argv, err := agentEnvParts(args)
	if err != nil {
		return "", nil, nil, err
	}
	keep, err := preparation.KeepFor(kept, wall.BundlePath)
	if err != nil {
		return "", nil, nil, err
	}
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return "", nil, nil, err
	}
	return path, argv, preparation.AgentEnv(env, keep, kept.CA, kept.Runtime.Env), nil
}
