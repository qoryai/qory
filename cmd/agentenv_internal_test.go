package cmd

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/forager/session/runtimes"
	"github.com/qoryai/forager/session/runtimes/catalog"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/render"
)

// agentEnvLaunchOf is [agentEnvLaunch] with the kept names' file its arguments name, as
// the verb reads it.
func agentEnvLaunchOf(args, env []string) (string, []string, []string, error) {
	kept, err := agentEnvKept(args)
	if err != nil {
		return "", nil, nil, err
	}
	return agentEnvLaunch(args, kept, env)
}

// TestTheAgentEnvKeepsTheNamesForagerSets is a dispatched walled run of Claude Code
// started through the agent-env verb: the launch goes after the verb's words, which hold
// no -p, --print or --settings, the kept names' folder is mounted read-only, and its file
// holds the names Forager sets, the wall's, the session's, the ones Claude Code reads a
// model key and its model endpoint from and CLAUDE_CONFIG_DIR, with the authority's
// apart; once the variables resolve, the server's names that apply join them, and a name
// no source's value applies to does not. The verb then drops the image's NODE_OPTIONS,
// ANTHROPIC_CUSTOM_HEADERS and ALL_PROXY, keeps the rest, and starts the launch's
// arguments unchanged. The folder goes when the run is over.
func TestTheAgentEnvKeepsTheNamesForagerSets(t *testing.T) {
	rt, err := catalog.Lookup("claude", "")
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	spec := runSpec{OpenSpec: session.OpenSpec{Wall: &wall.Docker{}}, SessionSpec: session.SessionSpec{Runtime: rt, Command: "sh", Args: []string{"--settings", "/h/claude/settings.json", "-p", "two words"}, HarnessHome: "/h", LaunchFixed: withAgentHome(nil, "CLAUDE_CONFIG_DIR"), Mounts: []wall.Mount{{Path: "/work"}}}}
	done, err := wrapAgentEnv(&spec, false, transcriptLink{}, func(line string) { said = append(said, line) })
	if err != nil {
		t.Fatal(err)
	}
	if spec.Command != wall.HelperPath || len(spec.Args) < 4 || !slices.Equal(spec.Args[:2], agentEnvArgs) || spec.Args[3] != "--" {
		t.Fatalf("the launch is %s %q", spec.Command, spec.Args)
	}
	file := spec.Args[2]
	if !slices.Equal(spec.Args[4:], []string{"sh", "--settings", "/h/claude/settings.json", "-p", "two words"}) {
		t.Errorf("the launch after the verb is %q", spec.Args[4:])
	}
	for _, w := range spec.Args[:4] {
		if w == "-p" || w == "--print" || strings.HasPrefix(w, "--settings") {
			t.Errorf("the verb's words hold %s", w)
		}
	}
	if m := spec.Mounts[len(spec.Mounts)-1]; m.Path != filepath.Dir(file) || !m.ReadOnly {
		t.Errorf("the kept names' folder is mounted as %+v", m)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"HTTP_PROXY", "https_proxy", "NO_PROXY", "QORY_RUN_SOCKET", "QORY_RUN_ID", "QORY_SESSION", "QORY_HARNESS_HOME", "ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "CLAUDE_CONFIG_DIR", "ca SSL_CERT_FILE", "ca NODE_EXTRA_CA_CERTS"} {
		if !strings.Contains("\n"+string(data), "\n"+n+"\n") {
			t.Errorf("the file lacks %s:\n%s", n, data)
		}
	}
	if strings.Contains(string(data), "QORY_RUN_SYSTEM") || strings.Contains(string(data), "ALL_PROXY") {
		t.Errorf("the file keeps a name nothing set yet:\n%s", data)
	}
	for _, line := range []string{"prefix CLAUDE_", "prefix ANTHROPIC_", "deny BUN_OPTIONS", "system /etc/claude-code", "runtime claude", "title Claude Code"} {
		if !strings.Contains("\n"+string(data), "\n"+line+"\n") {
			t.Errorf("the file lacks Claude Code's %s:\n%s", line, data)
		}
	}

	spec.OnVariables(session.Applied{
		{Name: "QORY_RUN_SYSTEM", From: session.FromApiary},
		{Name: "ANTHROPIC_CUSTOM_HEADERS", Lost: []session.Loss{{From: session.FromApiary, Why: session.WhyDenied}}},
	})
	if data, _ = os.ReadFile(file); !strings.Contains(string(data), "\nQORY_RUN_SYSTEM\n") || strings.Contains("\n"+string(data), "\nANTHROPIC_CUSTOM_HEADERS\n") {
		t.Errorf("after the variables resolved:\n%s", data)
	}
	if len(said) != 0 {
		t.Errorf("said %q", said)
	}

	image := []string{
		"PATH=" + os.Getenv("PATH"), "NODE_OPTIONS=--require /x.js", "ANTHROPIC_CUSTOM_HEADERS=X-Other: 1",
		"ALL_PROXY=socks5://elsewhere.example", "HTTP_PROXY=http://qory-proxy:3128",
		"CLAUDE_CONFIG_DIR=/tmp/qory-agent-home", "QORY_RUN_SYSTEM=github.com", "ANTHROPIC_API_KEY=placeholder",
	}
	path, argv, env, err := agentEnvLaunchOf(spec.Args[2:], image)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "sh" || !slices.Equal(argv, []string{"sh", "--settings", "/h/claude/settings.json", "-p", "two words"}) {
		t.Errorf("starts %s %q", path, argv)
	}
	if want := []string{image[0], image[4], image[5], image[6], image[7]}; !slices.Equal(env, want) {
		t.Errorf("env %q\nwant %q", env, want)
	}

	done()
	if _, err := os.Stat(filepath.Dir(file)); !os.IsNotExist(err) {
		t.Errorf("the kept names' folder stays: %v", err)
	}
}

// TestTheAgentEnvKeepsTheNameTheAgentGets is a walled run of Claude Code started through
// the agent-env verb whose --env passes AGENT_OTEL_SERVICE_NAME: once the variables
// resolve, the kept names have OTEL_SERVICE_NAME, the name the agent's container gets, and
// not AGENT_OTEL_SERVICE_NAME, so the verb keeps the value of a name it would otherwise
// remove from the image's.
func TestTheAgentEnvKeepsTheNameTheAgentGets(t *testing.T) {
	rt, err := catalog.Lookup("claude", "")
	if err != nil {
		t.Fatal(err)
	}
	spec := runSpec{OpenSpec: session.OpenSpec{Wall: &wall.Docker{}}, SessionSpec: session.SessionSpec{Runtime: rt, Command: "sh", HarnessHome: "/h", LaunchFixed: withAgentHome(nil, "CLAUDE_CONFIG_DIR"), Mounts: []wall.Mount{{Path: "/work"}}}}
	done, err := wrapAgentEnv(&spec, false, transcriptLink{}, func(line string) { t.Errorf("said %q", line) })
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	spec.OnVariables(session.Applied{{Name: "OTEL_SERVICE_NAME", Given: "AGENT_OTEL_SERVICE_NAME", From: session.FromRun}})
	data, err := os.ReadFile(spec.Args[2])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains("\n"+string(data), "\nOTEL_SERVICE_NAME\n") || strings.Contains(string(data), "AGENT_") {
		t.Errorf("the kept names:\n%s", data)
	}
	_, _, env, err := agentEnvLaunchOf(spec.Args[2:], []string{"OTEL_SERVICE_NAME=from-run"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(env, []string{"OTEL_SERVICE_NAME=from-run"}) {
		t.Errorf("env %q", env)
	}
}

// TestTheAgentEnvRefusesWhatItCannotRead is the verb without its file and --, or with a
// file that is not one of kept names: one error, naming no value, and nothing to start.
func TestTheAgentEnvRefusesWhatItCannotRead(t *testing.T) {
	bad := filepath.Join(t.TempDir(), keptFile)
	if err := os.WriteFile(bad, []byte("HTTP_PROXY=http://secret.example\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"claude"}, {bad, "claude", "-p"}, {bad, "--", "sh"}} {
		if _, _, _, err := agentEnvLaunchOf(args, nil); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%q: %v", args, err)
		}
	}
}

// TestTheAgentEnvKeepsTheDefaultModelProviderCredentialsEndpoint is a dispatched walled
// run of Claude Code whose default model provider credential sets ANTHROPIC_BASE_URL,
// the variable its descriptor's model.endpoint.variable names, and whose sources set no
// value of it, so the resolved variables list no entry for it: the verb keeps the
// endpoint Forager set and the key's placeholder, and still drops another ANTHROPIC_
// name.
func TestTheAgentEnvKeepsTheDefaultModelProviderCredentialsEndpoint(t *testing.T) {
	rt, err := catalog.Lookup("claude", "")
	if err != nil {
		t.Fatal(err)
	}
	spec := runSpec{OpenSpec: session.OpenSpec{Wall: &wall.Docker{}}, SessionSpec: session.SessionSpec{Runtime: rt, Command: "sh", Args: []string{"-p", "two words"}, HarnessHome: "/h", LaunchFixed: withAgentHome(nil, "CLAUDE_CONFIG_DIR")}}
	done, err := wrapAgentEnv(&spec, false, transcriptLink{}, func(line string) { t.Errorf("said %q", line) })
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	spec.OnVariables(session.Applied{})
	env := []string{
		"LANG=C.UTF-8", "ANTHROPIC_BASE_URL=https://api.model.example/anthropic",
		"ANTHROPIC_API_KEY=qory-model-sets-the-credential-outside-the-enclosure", "ANTHROPIC_CUSTOM_HEADERS=X-Other: 1",
	}
	_, _, got, err := agentEnvLaunchOf(spec.Args[2:], env)
	if err != nil {
		t.Fatal(err)
	}
	if want := env[:3]; !slices.Equal(got, want) {
		t.Errorf("env %q\nwant %q", got, want)
	}
}

// TestTheAgentEnvLinksClaudeCodesTranscripts is a dispatched walled run of Claude Code,
// whose descriptor has resume.prefix ~/.claude/projects/: the verb's words contain the
// renderer's folder projects and the place .claude/projects between the kept names' file
// and --, still with no -p, --print or --settings, and the verb starts the launch after
// -- unchanged. A runtime whose renderer has no transcript folder gets no link.
func TestTheAgentEnvLinksClaudeCodesTranscripts(t *testing.T) {
	rt, err := catalog.Lookup("claude", "")
	if err != nil {
		t.Fatal(err)
	}
	renderer, err := render.Lookup("claude")
	if err != nil {
		t.Fatal(err)
	}
	link := transcriptLinkFor(renderer, rt)
	if link != (transcriptLink{folder: "projects", under: ".claude/projects"}) {
		t.Fatalf("the link is %+v", link)
	}
	codex, err := render.Lookup("codex")
	if err != nil {
		t.Fatal(err)
	}
	if got := transcriptLinkFor(codex, rt); got != (transcriptLink{}) {
		t.Errorf("a renderer with no transcript folder gets %+v", got)
	}

	spec := runSpec{OpenSpec: session.OpenSpec{Wall: &wall.Docker{}}, SessionSpec: session.SessionSpec{Runtime: rt, Command: "sh", Args: []string{"-p", "two words"}, LaunchFixed: withAgentHome(nil, "CLAUDE_CONFIG_DIR")}}
	done, err := wrapAgentEnv(&spec, false, link, func(line string) { t.Errorf("said %q", line) })
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if len(spec.Args) < 6 || !slices.Equal(spec.Args[3:6], []string{"projects", ".claude/projects", "--"}) {
		t.Fatalf("the launch is %s %q", spec.Command, spec.Args)
	}
	for _, w := range spec.Args[:6] {
		if w == "-p" || w == "--print" || strings.HasPrefix(w, "--settings") {
			t.Errorf("the verb's words contain %s", w)
		}
	}
	file, got, launch, err := agentEnvParts(spec.Args[2:])
	if err != nil || file != spec.Args[2] || got != link || !slices.Equal(launch, []string{"sh", "-p", "two words"}) {
		t.Errorf("the parts are %q %+v %q, %v", file, got, launch, err)
	}
	_, argv, _, err := agentEnvLaunchOf(spec.Args[2:], []string{"PATH=" + os.Getenv("PATH")})
	if err != nil || !slices.Equal(argv, []string{"sh", "-p", "two words"}) {
		t.Errorf("starts %q, %v", argv, err)
	}
	for _, args := range [][]string{{file, "projects", "--", "sh"}, {file, "", ".claude/projects", "--", "sh"}, {file, "projects", ".claude/projects", "--"}} {
		if _, _, _, err := agentEnvParts(args); err == nil {
			t.Errorf("%q: no error", args)
		}
	}
}

// resumeRuntime is a runtime whose descriptor has resume rs.
type resumeRuntime struct {
	runtimes.Runtime
	rs runtimes.Resume
}

// Resume is rs.
func (r resumeRuntime) Resume() (runtimes.Resume, bool) { return r.rs, true }

// TestATranscriptLinkNeedsForagersBind is Claude Code with a user's descriptor whose
// resume Forager binds no transcript folder for: a prefix that is not a clean path, such
// as ~/.claude/./projects/, or a resume.path that is not resume.prefix followed by
// {cwd_slug}/{session_id}.jsonl. The run gets no link, so qory run agent-env starts the
// agent as it does without one.
func TestATranscriptLinkNeedsForagersBind(t *testing.T) {
	rt, err := catalog.Lookup("claude", "")
	if err != nil {
		t.Fatal(err)
	}
	renderer, err := render.Lookup("claude")
	if err != nil {
		t.Fatal(err)
	}
	for _, rs := range []runtimes.Resume{
		{Prefix: "~/.claude/./projects/", Path: "~/.claude/./projects/{cwd_slug}/{session_id}.jsonl"},
		{Prefix: "~/.claude//projects/", Path: "~/.claude//projects/{cwd_slug}/{session_id}.jsonl"},
		{Prefix: "/etc/projects/", Path: "/etc/projects/{cwd_slug}/{session_id}.jsonl"},
		{Prefix: "~/", Path: "~/{cwd_slug}/{session_id}.jsonl"},
		{Prefix: "~/.claude/projects/", Path: "~/.claude/projects/{session_id}.jsonl"},
	} {
		if got := transcriptLinkFor(renderer, resumeRuntime{rt, rs}); got != (transcriptLink{}) {
			t.Errorf("%+v gets %+v", rs, got)
		}
	}
	rs := runtimes.Resume{Prefix: "~/.config/agent/projects/", Path: "~/.config/agent/projects/{cwd_slug}/{session_id}.jsonl"}
	if got := transcriptLinkFor(renderer, resumeRuntime{rt, rs}); got != (transcriptLink{folder: "projects", under: ".config/agent/projects"}) {
		t.Errorf("%+v gets %+v", rs, got)
	}
}

// TestTheAgentEnvReadsTheSessionsRuntime is the agent-env verb of a session whose
// runtime only a machine's descriptor describes: the kept names' file has that
// runtime's title, from qory's renderer, and its descriptor's env_prefixes,
// secrets.denies and system_config, so the verb drops the
// image's values of its prefixed and denied names, and keeps those of Claude Code's
// prefixes, which are not the session's runtime's.
func TestTheAgentEnvReadsTheSessionsRuntime(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gemini.yaml"), []byte(`version: 1
runtime: gemini
sources:
  output:
    format: jsonl
system_config: [/etc/gemini-cli]
env_prefixes: [GEMINI_]
secrets:
  denies: [GOOGLE_GEMINI_BASE_URL]
rules:
  - source: output
    match: {type: result}
    type: dev.qory.runtime.result
    data:
      session_id: session_id
`), 0o644); err != nil {
		t.Fatal(err)
	}
	rt, err := catalog.Lookup("gemini", dir)
	if err != nil {
		t.Fatal(err)
	}
	spec := runSpec{OpenSpec: session.OpenSpec{Wall: &wall.Docker{}}, SessionSpec: session.SessionSpec{Runtime: rt, Command: "sh", Args: []string{"-p", "hi"}}}
	done, err := wrapAgentEnv(&spec, false, transcriptLink{}, func(line string) { t.Errorf("said %q", line) })
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	kept, err := agentEnvKept(spec.Args[2:])
	if err != nil {
		t.Fatal(err)
	}
	want := preparation.Runtime{Name: "gemini", Title: "Gemini CLI", SystemConfig: []string{"/etc/gemini-cli"}}
	want.Env.Prefixes, want.Env.Denies = []string{"GEMINI_"}, []string{"GOOGLE_GEMINI_BASE_URL"}
	if !reflect.DeepEqual(kept.Runtime, want) {
		t.Errorf("the verb reads the runtime %+v, want %+v", kept.Runtime, want)
	}
	image := []string{"LANG=C.UTF-8", "GEMINI_CLI_HOME=/x", "GOOGLE_GEMINI_BASE_URL=https://elsewhere.example", "CLAUDE_CONFIG_DIR=/y", "QORY_X=1"}
	_, _, env, err := agentEnvLaunchOf(spec.Args[2:], image)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"LANG=C.UTF-8", "CLAUDE_CONFIG_DIR=/y"}; !slices.Equal(env, want) {
		t.Errorf("env %q\nwant %q", env, want)
	}
}
