package cmd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/qoryai/forager/event"
	"github.com/qoryai/forager/receiver"
	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/config"
	"github.com/qoryai/qory/internal/foragerdir"
)

// personsInputs checks inputs, the bytes of the inputs.json in the home of a person's run:
// the file has the member qory alone, whose run_id is runID, the run's id, and whose
// start_artifacts is "", which a harness reads as a run with no launch snapshot.
func personsInputs(t *testing.T, inputs []byte, runID string) {
	t.Helper()
	var file map[string]json.RawMessage
	if err := json.Unmarshal(inputs, &file); err != nil || len(file) != 1 || file["qory"] == nil {
		t.Fatalf("inputs.json is\n%s\nwant the member qory alone", inputs)
	}
	var qory map[string]json.RawMessage
	if err := json.Unmarshal(file["qory"], &qory); err != nil {
		t.Fatalf("qory in inputs.json is not an object:\n%s", inputs)
	}
	if got := string(qory["run_id"]); runID == "" || got != `"`+runID+`"` {
		t.Errorf("qory.run_id is %s, want the run's id, %q", got, runID)
	}
	if got, ok := qory["start_artifacts"]; !ok || string(got) != `""` {
		t.Errorf("qory.start_artifacts is %s, want the member with an empty string\n%s", got, inputs)
	}
}

// TestAPersonsUnwalledRunGetsInputsWithTheRunsID is a run with no run key and no run code,
// no wall and no submit program: the checkout's .qory/harness has inputs.json while the agent
// runs, with the member qory alone, the run's id as run_id and "" as start_artifacts, and
// outputs.json beside it with [], and neither file after the run, also when the agent fails.
// An inputs.json that was in the home before the run, as a killed run leaves one, goes with
// the home, which the compose replaces. While the run is open, qory harness compose --check
// reports inputs.json extra and outputs.json extra and exits 6, and it passes after the run.
func TestAPersonsUnwalledRunGetsInputsWithTheRunsID(t *testing.T) {
	const id = "0192f0c1-7d4e-7a2b-8c3d-555555555555"
	for name, exit := range map[string]int{"the agent exits 0": 0, "the agent exits 7": 7} {
		t.Run(name, func(t *testing.T) {
			root, _ := committedFixture(t)
			home := filepath.Join(root, ".qory", "harness")
			writeFile(t, filepath.Join(home, "inputs.json"), "{}\n")
			var at, checked string
			var data, outputs []byte
			var readErr, checkErr error
			t.Cleanup(cmd.SetJoinResult(func(s session.SessionSpec) (*session.Result, error) {
				if s.OnVariables != nil {
					s.OnVariables(session.Applied{})
				}
				at = s.HarnessHome
				data, readErr = os.ReadFile(filepath.Join(s.HarnessHome, "inputs.json"))
				outputs, _ = os.ReadFile(filepath.Join(s.HarnessHome, "outputs.json"))
				checked, checkErr = run(t, "harness", "compose", "--check")
				if exit != 0 {
					return &session.Result{State: event.StateFailed, ExitCode: exit}, nil
				}
				return &session.Result{}, nil
			}))
			out, err := run(t, "run", "claude", "--wall", "none", "--run-id", id, "--", "-p", "hi")
			if cmd.ExitCode(err) != exit {
				t.Fatalf("%v (exit %d), want exit %d\n%s", err, cmd.ExitCode(err), exit, out)
			}
			sameFolder(t, "the home", at, home)
			if readErr != nil {
				t.Fatalf("the home has no inputs.json while the agent runs: %v", readErr)
			}
			if want := regexp.MustCompile(`^` + regexp.QuoteMeta(`{"qory":{"run_id":"`+id+`","harness_extensions":{},"commands":{},"fetch":[],"install":"","start_commits":[],"start_artifacts":"",`+agentVariablesJSON+`,`) + unwalledSessionEnv + regexp.QuoteMeta(claudeCredentialsMember+sessionMembers("claude", "opus")+claudeLimits) + `\}\}\n$`); !want.Match(data) {
				t.Errorf("inputs.json is\n%s\nwant\n%s", data, want)
			}
			personsInputs(t, data, id)
			if string(outputs) != "[]\n" {
				t.Errorf("outputs.json is %q, want []", outputs)
			}
			for _, file := range []string{"inputs", "outputs"} {
				if cmd.ExitCode(checkErr) != 6 || !regexp.MustCompile(`(?m)^\s*`+file+`\.json\s+extra$`).MatchString(checked) {
					t.Errorf("the check while the run was open: %v (exit %d), want exit 6 and %s.json extra\n%s", checkErr, cmd.ExitCode(checkErr), file, checked)
				}
				if _, err := os.Lstat(filepath.Join(home, file+".json")); !os.IsNotExist(err) {
					t.Errorf("the home has %s.json after the run: %v", file, err)
				}
			}
			if out, err := run(t, "harness", "compose", "--check"); err != nil {
				t.Errorf("the check after the run: %v\n%s", err, out)
			}
		})
	}
}

// TestASecondRunInAHomeGetsOutputsJSONAgain is two person's runs, one after the other,
// without a wall in one checkout: each finds outputs.json with [] in .qory/harness while the
// agent runs, and neither leaves outputs.json or inputs.json there after the run, so the
// second run writes both again.
func TestASecondRunInAHomeGetsOutputsJSONAgain(t *testing.T) {
	root, _ := committedFixture(t)
	home := filepath.Join(root, ".qory", "harness")
	var outputs []byte
	t.Cleanup(cmd.SetJoinResult(func(s session.SessionSpec) (*session.Result, error) {
		if s.OnVariables != nil {
			s.OnVariables(session.Applied{})
		}
		outputs, _ = os.ReadFile(filepath.Join(s.HarnessHome, "outputs.json"))
		return &session.Result{}, nil
	}))
	for _, n := range []string{"first", "second"} {
		outputs = nil
		if out, err := run(t, "run", "claude", "--wall", "none", "--", "-p", "hi"); err != nil {
			t.Fatalf("the %s run: %v\n%s", n, err, out)
		}
		if string(outputs) != "[]\n" {
			t.Errorf("the %s run: outputs.json is %q while the agent runs, want []", n, outputs)
		}
		for _, file := range []string{"inputs.json", "outputs.json"} {
			if _, err := os.Lstat(filepath.Join(home, file)); !os.IsNotExist(err) {
				t.Errorf("the %s run left %s in the home: %v", n, file, err)
			}
		}
	}
}

// TestAPersonsRunThroughViaGetsInputsWithTheRunsID is a walled run with neither a run code
// nor a run key on a machine whose forager.yaml sets gateway.server.via, with a harness that
// has a submit program and with one that has none: the run registers itself through via,
// which gives it a run key, and its home has inputs.json with the member qory alone, the
// run's id as run_id, "" as start_artifacts and no outbox.
func TestAPersonsRunThroughViaGetsInputsWithTheRunsID(t *testing.T) {
	const id = "0192f0c1-7d4e-7a2b-8c3d-666666666666"
	for name, checkout := range map[string]func(t *testing.T){
		"no submit program": func(t *testing.T) { committedFixture(t) },
		"a submit program":  func(t *testing.T) { localProgramCheckout(t) },
	} {
		t.Run(name, func(t *testing.T) {
			checkout(t)
			t.Cleanup(func() { config.SetServerVariables(config.ServerVariables{}) })
			kept := filepath.Join(string(configDir()), foragerdir.RunKeysDir, id)
			g := newKeptKeyGateway(t, func() string { return kept })
			srv := newFakeServer(t, "")
			srv.choose(receiver.Default, g.url(), newKey(t))
			via := newViaGateway(t, srv.URL)
			docker, _ := fakeDocker(t)
			serverFile(t, srv, via.via()+"wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n")
			_, _, restore := cmd.OpenNowhereWith(cmd.Nowhere{})
			defer restore()
			var data []byte
			var readErr error
			agentInCopy(t, func(s session.SessionSpec) {
				data, readErr = os.ReadFile(filepath.Join(s.HarnessHome, "inputs.json"))
			})
			out, err := run(t, "run", "claude", "--run-id", id, "--", "-p", "hi")
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			wants(t, out, "qory run: through the gateway "+g.host()+", run "+id+"\n")
			if relayed := via.relayed(); len(relayed) == 0 {
				t.Fatalf("the run registered nothing through via:\n%s", out)
			}
			if readErr != nil {
				t.Fatalf("the home has no inputs.json while the agent runs: %v", readErr)
			}
			personsInputs(t, data, id)
			// A run through via has a run key, so it runs no submit program and has no outbox.
			if q := qoryMember(t, string(data)); strings.Contains(q, `"outbox"`) {
				t.Errorf("qory has outbox in a run through via:\n%s", data)
			}
		})
	}
}

// TestAPersonsUnwalledRunWithNoWorkflowCommandGetsNoWorkflow is a run with no run key and no
// run code, and no wall, whose prompt does not start with the command of a workflow of the
// composed table: a prompt with no command, a command that is no workflow's, and a
// workflow's command after the first word. It composes into the checkout's .qory/harness,
// whose inputs.json has no qory.workflow while the agent runs, and the home has no
// inputs.json after the run.
func TestAPersonsUnwalledRunWithNoWorkflowCommandGetsNoWorkflow(t *testing.T) {
	for name, prompt := range map[string][]string{
		"no command":                 {"-p", "hi"},
		"a command of no workflow":   {"/ship", "1"},
		"a workflow after the start": {"review /workflow-write-acceptance-checks"},
	} {
		t.Run(name, func(t *testing.T) {
			root, _ := committedFixture(t)
			workflowCheckout(t, root)
			home := filepath.Join(root, ".qory", "harness")
			var at string
			var data []byte
			var readErr error
			agentInCopy(t, func(s session.SessionSpec) {
				at = s.HarnessHome
				data, readErr = os.ReadFile(filepath.Join(s.HarnessHome, "inputs.json"))
			})
			if out, err := run(t, append([]string{"run", "claude", "--wall", "none", "--"}, prompt...)...); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			sameFolder(t, "the home", at, home)
			if readErr != nil {
				t.Fatalf("the home has no inputs.json while the agent runs: %v", readErr)
			}
			var qory map[string]json.RawMessage
			if err := json.Unmarshal([]byte(qoryMember(t, string(data))), &qory); err != nil || qory["workflow"] != nil {
				t.Errorf("inputs.json is\n%s\nwant the member qory with no workflow", data)
			}
			if _, err := os.Lstat(filepath.Join(home, "inputs.json")); !os.IsNotExist(err) {
				t.Errorf("the home has inputs.json after the run: %v", err)
			}
		})
	}
}

// TestAPersonsUnwalledRunWithASubmitProgramGetsInputsWithNoOutbox is a run with no run key, no
// run code and no wall, whose harness has a submit program: the checkout's .qory/harness has
// inputs.json with the member qory, with the run's id and no outbox, while the agent runs,
// since the run has no copy, and no inputs.json after the run. An inputs.json that was in the
// home before the run goes with the home, which the compose replaces.
func TestAPersonsUnwalledRunWithASubmitProgramGetsInputsWithNoOutbox(t *testing.T) {
	root, _, _ := localProgramCheckout(t)
	home := filepath.Join(root, ".qory", "harness")
	writeFile(t, filepath.Join(home, "inputs.json"), "{}\n")
	var at string
	var data []byte
	var readErr error
	var variables []string
	agentInCopy(t, func(s session.SessionSpec) {
		at, variables = s.HarnessHome, outboxVariables(s)
		data, readErr = os.ReadFile(filepath.Join(s.HarnessHome, "inputs.json"))
	})
	if out, err := run(t, "run", "claude", "--wall", "none", "--", "-p", "hi"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	sameFolder(t, "the home", at, home)
	if readErr != nil {
		t.Fatalf("the home has no inputs.json while the agent runs: %v", readErr)
	}
	want := regexp.MustCompile(`^\{"qory":\{"run_id":"[0-9a-f-]{36}","harness_extensions":\{\},"commands":\{\},"fetch":\[\],"install":"","start_commits":\[\],"start_artifacts":"",` + regexp.QuoteMeta(agentVariablesJSON) + `,` + unwalledSessionEnv + regexp.QuoteMeta(claudeCredentialsMember+sessionMembers("claude", "opus")+claudeLimits) + `\}\}\n$`)
	if !want.Match(data) {
		t.Errorf("inputs.json is\n%s\nwant\n%s", data, want)
	}
	if len(variables) != 0 {
		t.Errorf("the session has the variables %q", variables)
	}
	if _, err := os.Lstat(filepath.Join(home, "inputs.json")); !os.IsNotExist(err) {
		t.Errorf("the home has inputs.json after the run: %v", err)
	}
}

// TestAPersonsLocalRunWithASubmitProgramGetsTheRunsID is a person's walled run with a submit
// program on a machine whose forager.yaml names a server, run with --local: the run is not from
// Qory Apiary, and the member qory of its inputs.json still has run_id, the id the run
// opened with, which the session gets as QORY_RUN_ID.
func TestAPersonsLocalRunWithASubmitProgramGetsTheRunsID(t *testing.T) {
	localProgramCheckout(t)
	docker, _ := fakeDocker(t)
	serverFile(t, newFakeServer(t, `{"version":1,"egress":{"mode":"observe"}}`), "wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n")
	t.Setenv("QORY_RUN_KEY", "")
	var opened string
	_, _, restore := cmd.OpenNowhereWith(cmd.Nowhere{OnOpen: func(spec session.OpenSpec) { opened = spec.RunID }})
	defer restore()
	var data []byte
	var readErr error
	agentInCopy(t, func(s session.SessionSpec) {
		data, readErr = os.ReadFile(filepath.Join(s.HarnessHome, "inputs.json"))
	})
	if out, err := run(t, "run", "claude", "--local", "--", "-p", "hi"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if readErr != nil {
		t.Fatalf("the home has no inputs.json while the agent runs: %v", readErr)
	}
	if got := inputsRunID(t, data); opened == "" || got != opened {
		t.Errorf("qory.run_id is %q, want the id the run opened with, %q", got, opened)
	}
	personsInputs(t, data, opened)
}

// TestAPersonsRunThatCannotWriteItsInputsStops is a person's run with a submit program that
// cannot write inputs.json to its .qory/harness: an inputs.json appears there between the
// compose, which replaces the home, and qory's write, while the runtime installs, or the home
// becomes read-only then, so outputs.json, the first file qory writes there, fails. The run
// stops before the join with exit 1 and the fix for the person, and the file that appeared
// stays as it was.
func TestAPersonsRunThatCannotWriteItsInputsStops(t *testing.T) {
	for name, c := range map[string]struct {
		meanwhile func(t *testing.T, home string)
		want      string
		left      string
	}{
		"a file appears after the compose": {
			meanwhile: func(t *testing.T, home string) { writeFile(t, filepath.Join(home, "inputs.json"), "{}\n") },
			want:      "Remove inputs.json from the harness home, then run the command again.\nThe home %s has inputs.json, where qory writes the run's files.",
			left:      "{}\n",
		},
		"the home becomes read-only": {
			meanwhile: func(t *testing.T, home string) {
				if os.Geteuid() == 0 {
					t.Skip("root writes to a read-only folder")
				}
				if err := os.Chmod(home, 0o555); err != nil {
					t.Fatal(err)
				}
			},
			want: "Make the harness home writable for you, then run the command again.\nWriting the run's files to %s/outputs.json failed: ",
		},
	} {
		t.Run(name, func(t *testing.T) {
			root, _, _ := localProgramCheckout(t)
			home := filepath.Join(root, ".qory", "harness")
			t.Cleanup(func() { _ = os.Chmod(home, 0o755) })
			t.Cleanup(cmd.BeforeInstallStandIn(func() { c.meanwhile(t, home) }))
			joined := false
			agentInCopy(t, func(session.SessionSpec) { joined = true })
			out, err := run(t, "run", "claude", "--wall", "none", "--", "-p", "hi")
			if cmd.ExitCode(err) != 1 || joined {
				t.Fatalf("%v (exit %d), joined %v, want exit 1 before the join\n%s", err, cmd.ExitCode(err), joined, out)
			}
			wants(t, err.Error(), fmt.Sprintf(c.want, home))
			lacks(t, out+err.Error(), "the code is used", "work item")
			if data, _ := os.ReadFile(filepath.Join(home, "inputs.json")); string(data) != c.left {
				t.Errorf("inputs.json in the home is %q after the run, want %q", data, c.left)
			}
		})
	}
}

// TestAPersonsWalledRunThatCannotWriteItsInputsStops is a person's walled run with a submit
// program, whose home for that run alone gets an inputs.json between the compose and the
// write: the run stops before the join with exit 1 and the same fix as an unwalled run.
func TestAPersonsWalledRunThatCannotWriteItsInputsStops(t *testing.T) {
	root, _, _ := localProgramCheckout(t)
	var home string
	t.Cleanup(cmd.BeforeInstallStandIn(func() {
		home = oneRunHome(t, runHomesFolder(t, root))
		writeFile(t, filepath.Join(home, "inputs.json"), "{}\n")
	}))
	joined := false
	agentInCopy(t, func(session.SessionSpec) { joined = true })
	out, err := run(t, "run", "claude", "--", "-p", "hi")
	if cmd.ExitCode(err) != 1 || joined {
		t.Fatalf("%v (exit %d), joined %v, want exit 1 before the join\n%s", err, cmd.ExitCode(err), joined, out)
	}
	wants(t, err.Error(), "Remove inputs.json from the harness home, then run the command again.\nThe home "+home+" has inputs.json, where qory writes the run's files.")
	lacks(t, out+err.Error(), "the code is used", "work item")
}

// TestAPersonsWalledRunsPushChecksGetTheInputs is a walled run against a server with no run
// key and no run code, which is from Qory Apiary, whose harness declares a push check for
// spec: it composes into a home for that run
// under qory/homes in the cache, and its check's container starts with --inputs and the
// pushed files, and mounts the inputs.json. The home has inputs.json with the member qory alone,
// whose run_id is the id the run opened with and whose start_artifacts is "", with a submit
// program in the harness and with none.
func TestAPersonsWalledRunsPushChecksGetTheInputs(t *testing.T) {
	for _, program := range []bool{false, true} {
		t.Run(fmt.Sprintf("submit program %v", program), func(t *testing.T) {
			personsWalledRunsPushCheck(t, program)
		})
	}
}

// personsWalledRunsPushCheck is [TestAPersonsWalledRunsPushChecksGetTheInputs] with a harness
// that has a submit program, or none.
func personsWalledRunsPushCheck(t *testing.T, program bool) {
	root := checksCheckout(t, "    judges: false\n")
	if program {
		for name, content := range programModule() {
			writeFile(t, filepath.Join(root, name), content)
		}
		stack := filepath.Join(root, "qory.yaml")
		writeFile(t, stack, strings.Replace(readText(t, stack), "    - name: checks\n", "    - name: forge\n      source: {path: modules/forge}\n    - name: checks\n", 1))
		runGit(t, root, "add", "-A")
		runGit(t, root, "commit", "--quiet", "-m", "third")
	}
	docker, log := checkDocker(t, 0, "")
	srv := newFakeServer(t, `{"version":1,"egress":{"mode":"observe"}}`)
	serverFile(t, srv, "wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n")
	t.Setenv("QORY_RUN_KEY", "")
	var check func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)
	api := newPushAPI(t)
	_, _, restore := cmd.OpenNowhereWith(cmd.Nowhere{
		RunAPI: api.base(),
		OnOpen: func(spec session.OpenSpec) {
			api.mu.Lock()
			defer api.mu.Unlock()
			api.runID = spec.RunID
		},
		SetRunAPICheck: func(c func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)) error {
			check = c
			return nil
		},
	})
	defer restore()
	var home string
	var copied error
	var inputs []byte
	var refusal *session.RunAPIRefusal
	var checkErr, verdictErr error
	var verdict *session.RunAPIRefusal
	agentInCopy(t, func(s session.SessionSpec) {
		home = s.HarnessHome
		inputs, copied = os.ReadFile(filepath.Join(s.HarnessHome, "inputs.json"))
		if check == nil {
			t.Error("the walled run's open has no RunAPICheck")
			return
		}
		refusal, checkErr = check(context.Background(), session.RunAPIRequest{Path: "/artifacts", Body: specPush(t)})
		// A run with no run code has no verdict rule, whatever its workflow's judges.
		verdict, verdictErr = check(context.Background(), session.RunAPIRequest{Path: "/verdict", Body: []byte(`{"verdict":"passed"}`)})
	})
	if out, err := run(t, "run", "claude", "--", "-p", "hi"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if checkErr != nil || refusal != nil {
		t.Fatalf("the push of spec got %+v, %v, want it to pass\n%s", refusal, checkErr, checkLog(t, log))
	}
	if verdict != nil || verdictErr != nil {
		t.Errorf("the verdict got %+v, %v, want it to pass", verdict, verdictErr)
	}
	sameFolder(t, "the home's folder", filepath.Dir(home), runHomesFolder(t, root))
	if copied != nil {
		t.Fatalf("the home had no inputs.json while the agent ran: %v", copied)
	}
	if want := `{"qory":{"run_id":"` + api.runID + `","harness_extensions":{},`; api.runID == "" || !strings.HasPrefix(string(inputs), want) {
		t.Errorf("inputs.json is\n%s\nwant it to start\n%s", inputs, want)
	}
	personsInputs(t, inputs, api.runID)
	created := ""
	for _, line := range strings.Split(checkLog(t, log), "\n") {
		if strings.HasPrefix(line, "create ") {
			created = line
		}
	}
	if created == "" {
		t.Fatalf("no check's container was created:\n%s", checkLog(t, log))
	}
	if !regexp.MustCompile(` push spec --inputs \S*/inputs\.json /qory-push-check/files/spec\.md$`).MatchString(created) {
		t.Errorf("the check's program does not end with push spec, --inputs and the pushed file:\n%s", created)
	}
}

// TestAPersonsRunThroughViaStoresFromItsSession is a walled run with neither a run code nor
// a run key on a machine whose forager.yaml sets gateway.server.via, whose harness declares
// a push check for spec: the run registers itself through via, which gives it a run key, but
// it is a person's run, so no rule refuses a POST before its inputs. Its session's push of spec, and its verdict, pass the run API check.
func TestAPersonsRunThroughViaStoresFromItsSession(t *testing.T) {
	const id = "0192f0c1-7d4e-7a2b-8c3d-777777777777"
	checksCheckout(t, "    judges: false\n")
	t.Cleanup(func() { config.SetServerVariables(config.ServerVariables{}) })
	kept := filepath.Join(string(configDir()), foragerdir.RunKeysDir, id)
	g := newKeptKeyGateway(t, func() string { return kept })
	srv := newFakeServer(t, "")
	srv.choose(receiver.Default, g.url(), newKey(t))
	via := newViaGateway(t, srv.URL)
	docker, log := checkDocker(t, 0, "")
	serverFile(t, srv, via.via()+"wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n")
	t.Setenv("QORY_RUN_KEY", "")
	var check func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)
	api := newPushAPI(t)
	_, _, restore := cmd.OpenNowhereWith(cmd.Nowhere{
		RunAPI: api.base(),
		OnOpen: func(spec session.OpenSpec) {
			api.mu.Lock()
			defer api.mu.Unlock()
			api.runID = spec.RunID
		},
		SetRunAPICheck: func(c func(context.Context, session.RunAPIRequest) (*session.RunAPIRefusal, error)) error {
			check = c
			return nil
		},
	})
	defer restore()
	var push, verdict *session.RunAPIRefusal
	var pushErr, verdictErr error
	agentInCopy(t, func(session.SessionSpec) {
		if check == nil {
			t.Error("the walled run's open has no RunAPICheck")
			return
		}
		push, pushErr = check(context.Background(), session.RunAPIRequest{Path: "/artifacts", Body: specPush(t)})
		verdict, verdictErr = check(context.Background(), session.RunAPIRequest{Path: "/verdict", Body: []byte(`{"verdict":"passed"}`)})
	})
	out, err := run(t, "run", "claude", "--run-id", id, "--", "-p", "hi")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "qory run: through the gateway "+g.host()+", run "+id+"\n")
	if relayed := via.relayed(); len(relayed) == 0 {
		t.Fatalf("the run registered nothing through via:\n%s", out)
	}
	if push != nil || pushErr != nil {
		t.Errorf("the session's push of spec got %+v, %v, want it to pass\n%s", push, pushErr, checkLog(t, log))
	}
	if verdict != nil || verdictErr != nil {
		t.Errorf("the session's verdict got %+v, %v, want it to pass", verdict, verdictErr)
	}
}

// checksCheckout is a committed git checkout, made the working directory, whose harness has
// the module hello and [checksModule], which declares push checks for branch and spec, and
// whose stack has the extra lines given, such as an extensions block.
func checksCheckout(t *testing.T, extra string) string {
	t.Helper()
	hello := helloFiles(t)
	root := newCheckout(t)
	for name, content := range checksModule {
		writeFile(t, filepath.Join(root, name), content)
	}
	if err := os.Chmod(filepath.Join(root, "modules", "checks", "bin", "check"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "modules", "hello", "qory-module.yaml"), hello["examples/hello/modules/hello/qory-module.yaml"])
	writeFile(t, filepath.Join(root, "modules", "hello", "commands", "hello.md"), hello["examples/hello/modules/hello/commands/hello.md"])
	writeFile(t, filepath.Join(root, "qory.yaml"), ownStack("apiVersion: qory.dev/v1alpha1\ntarget:\n  runtime: claude\nmodules:\n  - name: hello\n    source: {path: modules/hello}\n"+
		"  - name: checks\n    source: {path: modules/checks}\nworkflows:\n  hello:\n    name: Hello\n    access: write\n"+extra))
	runGit(t, root, "add", "-A")
	runGit(t, root, "commit", "--quiet", "-m", "second")
	return root
}

// workflowInputsWant matches the inputs.json of a run with no run code whose prompt starts
// with the command of write-acceptance-checks in the checkout of [workflowCheckout], whose
// member session_env sessionEnv matches.
func workflowInputsWant(sessionEnv string) *regexp.Regexp {
	return regexp.MustCompile(`^\{"qory":\{"run_id":"[0-9a-f-]{36}","harness_extensions":\{"software-factory":\{"command_limits_minutes":\{"test":10\}\}\},"commands":\{\},"fetch":\[\],"install":"","start_commits":\[\],"start_artifacts":"",` + regexp.QuoteMeta(agentVariablesJSON) + `,` + sessionEnv + `,"credential_variables":\["[A-Z_]+"(,"[A-Z_]+")*\],"runtime":"[a-z]+","model":"opus","agent_models":\{\},"parsers_path":"/opt/qory/parsers/node_modules","code_grammars":"/opt/qory/parsers/grammars","workflow":\{"judges":false,"name":"write-acceptance-checks","module":"core"\},"runtime_limits":\{("shell_call_max_ms":3600000,)?"background_calls":true\}\}\}\n$`)
}

// workflowCheckout adds to root, a checkout of the two-modules fixture, the skill
// workflow-write-acceptance-checks, the workflow write-acceptance-checks with judges false
// and an extension, and commits them.
func workflowCheckout(t *testing.T, root string) {
	t.Helper()
	writeFile(t, filepath.Join(root, "modules", "core", "skills", "workflow-write-acceptance-checks", "SKILL.md"),
		"---\nname: workflow-write-acceptance-checks\ndescription: Write the acceptance checks.\n---\n\nSteps.\n")
	stack := filepath.Join(root, "qory.yaml")
	writeFile(t, stack, readText(t, stack)+"  workflows:\n    write-acceptance-checks:\n      name: Write acceptance checks\n      judges: false\n"+
		"  extensions:\n    software-factory:\n      command_limits_minutes: {test: 10}\n")
	runGit(t, root, "add", "-A")
	runGit(t, root, "commit", "--quiet", "-m", "workflow")
}

// TestAPersonsRunWhosePromptStartsAWorkflowGetsItsInputs is a run with no run key, no run
// code and no submit program, whose prompt starts with the command of the workflow
// write-acceptance-checks of the composed table, as a person types it at a terminal: with
// no wall and behind one, on Claude Code, and behind one on Codex, whose wall mentions the
// skill by its path. While the agent runs, the home has inputs.json with the member qory
// alone, with the run's id, the stack's extensions, [] as start_commits, "" as
// start_artifacts and qory.workflow; the agent's arguments have no path of inputs.json. An
// unwalled run's home has no inputs.json after the run.
func TestAPersonsRunWhosePromptStartsAWorkflowGetsItsInputs(t *testing.T) {
	for _, c := range []struct {
		name, last, sessionEnv string
		args                   []string
	}{
		{"claude no wall", "123", unwalledSessionEnv, []string{"claude", "--wall", "none", "--", "/workflow-write-acceptance-checks", "123"}},
		{"claude walled", "123", regexp.QuoteMeta(walledSessionEnvJSON), []string{"claude", "--", "/workflow-write-acceptance-checks", "123"}},
		{"codex walled", "[$workflow-write-acceptance-checks](/var/lib/qory-codex-home/skills/workflow-write-acceptance-checks/SKILL.md) 123", regexp.QuoteMeta(walledSessionEnvJSON),
			[]string{"codex", "--", "exec", "$workflow-write-acceptance-checks 123"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, _ := committedFixture(t)
			workflowCheckout(t, root)
			var home string
			var data []byte
			var readErr error
			var args []string
			agentInCopy(t, func(s session.SessionSpec) {
				home, args = s.HarnessHome, s.Args
				data, readErr = os.ReadFile(filepath.Join(s.HarnessHome, "inputs.json"))
			})
			if out, err := run(t, append([]string{"run"}, c.args...)...); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if readErr != nil {
				t.Fatalf("the home has no inputs.json while the agent runs: %v", readErr)
			}
			if want := workflowInputsWant(c.sessionEnv); !want.Match(data) {
				t.Errorf("inputs.json is\n%s\nwant\n%s", data, want)
			}
			if len(args) == 0 || args[len(args)-1] != c.last {
				t.Errorf("the agent's arguments are %q, want the last %q", args, c.last)
			}
			for _, a := range args {
				if strings.Contains(a, "inputs.json") {
					t.Errorf("the agent's arguments have a path of inputs.json: %q", args)
				}
			}
			if _, err := os.Lstat(filepath.Join(home, "inputs.json")); !os.IsNotExist(err) {
				t.Errorf("the home has inputs.json after the run: %v", err)
			}
		})
	}
}

// TestARunKeysPromptThatStartsAWorkflowGetsItsInputs is a run given a run key and no run
// code, whose prompt starts with the command of the workflow write-acceptance-checks of
// the composed table: inputs.json in the home has qory.workflow, beside the member qory of
// a run key.
func TestARunKeysPromptThatStartsAWorkflowGetsItsInputs(t *testing.T) {
	root := keyedFolder(t, true)
	workflowCheckout(t, root)
	gw := newKeyedGateway(t)
	key := mintRunKey(t, keyRunID, gw.url())
	t.Setenv("QORY_RUN_KEY", "")
	_, restore := cmd.OpenNowhere()
	defer restore()
	var data []byte
	var readErr error
	t.Cleanup(cmd.SetJoinSession(func(s session.SessionSpec) {
		data, readErr = os.ReadFile(filepath.Join(s.HarnessHome, "inputs.json"))
	}))
	out, err := run(t, "run", "claude", "--run-key-fd", descriptor(t, key), "--", "/workflow-write-acceptance-checks", "123")
	if !errors.Is(err, cmd.ErrJoinedNowhere) {
		t.Fatalf("%v (exit %d), want the join\n%s", err, cmd.ExitCode(err), out)
	}
	if readErr != nil {
		t.Fatalf("the home has no inputs.json at the join: %v", readErr)
	}
	want := `,"workflow":{"judges":false,"name":"write-acceptance-checks","module":"core"}` + claudeLimits + `}}` + "\n"
	if !strings.HasPrefix(string(data), `{"qory":{"run_id":"`+keyRunID+`","harness_extensions":{"software-factory":`) || !strings.HasSuffix(string(data), want) {
		t.Errorf("inputs.json is\n%s\nwant it to end with\n%s", data, want)
	}
}

// TestAPersonsRunGetsTheInstallLine is a person's run whose qory.yaml sets
// commands.install: qory.install is the line.
func TestAPersonsRunGetsTheInstallLine(t *testing.T) {
	const line = "pip install -r requirements.txt"
	root, _ := committedFixture(t)
	conf, err := os.ReadFile(filepath.Join(root, "qory.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "qory.yaml"), string(conf)+"commands:\n  install: "+line+"\n")
	runGit(t, root, "commit", "--quiet", "-am", "install")
	var data []byte
	t.Cleanup(cmd.SetJoinResult(func(s session.SessionSpec) (*session.Result, error) {
		if s.OnVariables != nil {
			s.OnVariables(session.Applied{})
		}
		data, _ = os.ReadFile(filepath.Join(s.HarnessHome, "inputs.json"))
		return &session.Result{}, nil
	}))
	if out, err := run(t, "run", "claude", "--wall", "none", "--", "-p", "hi"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := installOf(t, data); got != strconv.Quote(line) {
		t.Errorf("qory.install is %s, want %q\n%s", got, line, data)
	}
}

// installOf is qory.install of inputs.json, the bytes data, quoted, or absent when the
// file has none.
func installOf(t *testing.T, data []byte) string {
	t.Helper()
	var file struct {
		Qory struct {
			Install *string `json:"install"`
		} `json:"qory"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("inputs.json does not read: %v\n%s", err, data)
	}
	if file.Qory.Install == nil {
		return "absent"
	}
	return strconv.Quote(*file.Qory.Install)
}
