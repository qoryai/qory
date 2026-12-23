package prebuild_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/pool/prebuild"
	devimage "github.com/qoryai/qory/internal/prebuild"
	"github.com/qoryai/qory/internal/runtimelist"
)

// testStep is a step of the test's run, its out folder out.
func testStep(out string) prebuild.Step {
	return prebuild.Step{
		Out: out, RunID: testRunID, ImageDestination: testDestination, EnvironmentDestination: testEnvironmentDestination,
		User: "1000:1000",
	}
}

// TestStepArgsReadBack writes a step as the helper's arguments and reads them back the
// same; a step from an environment image leaves out --environment-destination, and a
// step with neither environment place leaves out both.
func TestStepArgsReadBack(t *testing.T) {
	for _, st := range []prebuild.Step{
		testStep("/w/out"),
		{Out: "/w/out", RunID: testRunID, ImageDestination: testDestination, User: "1000:1000"},
		{Out: "/w/out", RunID: testRunID, ImageDestination: testDestination, EnvironmentImage: testEnvImage, User: "1000:1000"},
		{Out: "/w/out", RunID: testRunID, ImageDestination: testDestination, EnvironmentDestination: testEnvironmentDestination, User: "1000:1000", LargestImageBytes: "9223372036854775807"},
		{Out: "/w/out", RunID: testRunID, ImageDestination: testDestination, User: "1000:1000", ModuleEnv: `["pnpm_config_store_dir=/tmp/pnpm-store"]`},
	} {
		got, err := prebuild.ParseStep(st.Args())
		if err != nil || got != st {
			t.Errorf("%q read as %+v, %v; want %+v", st.Args(), got, err, st)
		}
	}
	if args := testStep("/w/out").Args(); slices.Contains(args, "--environment-image") || slices.Contains(args, "--largest-image-bytes") || slices.Contains(args, "--module-env") {
		t.Errorf("%q has an empty member", args)
	}
}

// largestWant is the start of the error of a --largest-image-bytes of v.
func largestWant(v string) string {
	return "give qory run prebuild-step --largest-image-bytes an integer from 1 to 9223372036854775807: it got \"" + v + "\""
}

// TestParseStepErrors is an error for arguments the helper is not run with, and for a
// step for which Launch returns an error as a run, before anything is built.
func TestParseStepErrors(t *testing.T) {
	args := testStep("/w/out").Args()
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"removed --agent-image", append(slices.Clone(args), "--agent-image", "x"), "give qory run prebuild-step only --out, --run-id, --image-destination, --environment-destination, --environment-image, --user, --largest-image-bytes and --module-env: it does not take \"--agent-image\""},
		{"unknown flag", append(slices.Clone(args), "--tag", "x"), "give qory run prebuild-step only --out, --run-id, --image-destination, --environment-destination, --environment-image, --user, --largest-image-bytes and --module-env: it does not take "},
		{"a flag twice", append(slices.Clone(args), "--user", "0:0"), "give --user once: qory run prebuild-step got it twice"},
		{"no value", append(slices.Clone(args), "--environment-image"), "give a value after --environment-image: qory run prebuild-step got none"},
		{"relative out", testStep("out").Args(), "give qory run prebuild-step --out with an absolute path: it writes its result there"},
		{"no out", args[2:], "give qory run prebuild-step --out with an absolute path: it writes its result there"},
		{"run id", append(slices.Clone(args[:2]), "--run-id", "../x"), "the run id is not a UUID"},
		{"largest 0", append(slices.Clone(args), "--largest-image-bytes", "0"), largestWant("0")},
		{"largest -1", append(slices.Clone(args), "--largest-image-bytes", "-1"), largestWant("-1")},
		{"largest +5", append(slices.Clone(args), "--largest-image-bytes", "+5"), largestWant("+5")},
		{"largest a fraction", append(slices.Clone(args), "--largest-image-bytes", "1.5"), largestWant("1.5")},
		{"largest above int64", append(slices.Clone(args), "--largest-image-bytes", "9223372036854775808"), largestWant("9223372036854775808")},
		{"module env not an array", append(slices.Clone(args), "--module-env", "A=b"), "give qory run prebuild-step --module-env a JSON array of NAME=value strings"},
		{"module env not NAME=value", append(slices.Clone(args), "--module-env", `["A=b","export C=d"]`), "give qory run prebuild-step --module-env a JSON array of NAME=value strings"},
		{"both environment members", prebuild.Step{Out: "/w", RunID: testRunID, ImageDestination: testDestination, EnvironmentDestination: testEnvironmentDestination, EnvironmentImage: testEnvImage, User: "1:1"}.Args(), "ask Qory Apiary's instance admin: the run has both or neither"},
	} {
		if _, err := prebuild.ParseStep(c.args); err == nil || !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

// TestRunStepWritesAnImageOverTheLimit writes the build's refusal of an image over the limit to
// the result with image_too_large, which the run's close reads as prebuilt_image_too_large.
func TestRunStepWritesAnImageOverTheLimit(t *testing.T) {
	e := newEnv(t)
	e.largest = 5000000000
	e.script.Build = "toobig"
	b, _ := json.Marshal(e.script)
	if err := os.WriteFile(filepath.Join(e.settings.RunConfig, scriptFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
	out := stepOut(t)
	st := prebuild.Step{Out: out, RunID: testRunID, ImageDestination: testDestination, EnvironmentDestination: testEnvironmentDestination, User: "1000:1000", LargestImageBytes: "5000000000"}
	settings := prebuild.StepSettings{Dir: t.TempDir(), Env: e.stepEnv(), Docker: os.Args[0], Build: e.build}
	err := prebuild.RunStep(context.Background(), st, settings)
	if !errors.Is(err, devimage.ErrImageTooLarge) {
		t.Fatalf("%v, want the image over the limit", err)
	}
	var res map[string]any
	data, rerr := os.ReadFile(filepath.Join(out, prebuild.ResultFile))
	if rerr != nil || json.Unmarshal(data, &res) != nil {
		t.Fatalf("the result %q: %v", data, rerr)
	}
	if res["image_too_large"] != true || res["image_missing"] == true || res["target"] != nil {
		t.Errorf("the result is %v", res)
	}
}

// TestRunStepWritesItsCause writes the cause of the build's error to the result, as
// [devimage.CauseOf] reads it: the cause the build gave, config_missing for a repository
// with no configuration, and platform_failed for an error with no cause.
func TestRunStepWritesItsCause(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"no configuration", devimage.ErrNoConfiguration, "config_missing"},
		{"configuration refused", &devimage.CauseError{Cause: devimage.CauseConfigRefused, Err: &devimage.RefusedError{Err: errors.New("the configuration sets dockerComposeFile")}}, "config_refused"},
		{"commands failed", &devimage.CauseError{Cause: devimage.CauseCommandsFailed, Err: errors.New("onCreateCommand failed")}, "commands_failed"},
		{"platform failed", &devimage.CauseError{Cause: devimage.CausePlatformFailed, Err: errors.New("no engine")}, "platform_failed"},
		{"a refusal of the machine", &devimage.RefusedError{Err: errors.New("set wall.user to uid:gid")}, "platform_failed"},
		{"no cause", errors.New("docker tag exited with status 1"), "platform_failed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := stepOut(t)
			st := prebuild.Step{Out: out, RunID: testRunID, ImageDestination: testDestination, EnvironmentDestination: testEnvironmentDestination, User: "1000:1000"}
			settings := prebuild.StepSettings{Dir: t.TempDir(), Build: func(context.Context, devimage.Options) (devimage.Result, error) {
				return devimage.Result{}, c.err
			}}
			if err := prebuild.RunStep(context.Background(), st, settings); err == nil {
				t.Fatal("the step passed")
			}
			var res map[string]any
			data, rerr := os.ReadFile(filepath.Join(out, prebuild.ResultFile))
			if rerr != nil || json.Unmarshal(data, &res) != nil {
				t.Fatalf("the result %q: %v", data, rerr)
			}
			if res["cause"] != c.want || res["error"] == nil {
				t.Errorf("the result is %v, want the cause %q", res, c.want)
			}
		})
	}
}

// TestRunStepWritesABuildPastItsLimit writes a build that ran past its limit to the result
// with timed_out, which the run reads as a time-out, not as a failed build.
func TestRunStepWritesABuildPastItsLimit(t *testing.T) {
	out := stepOut(t)
	st := prebuild.Step{Out: out, RunID: testRunID, ImageDestination: testDestination, EnvironmentDestination: testEnvironmentDestination, User: "1000:1000"}
	settings := prebuild.StepSettings{Dir: t.TempDir(), Build: func(context.Context, devimage.Options) (devimage.Result, error) {
		return devimage.Result{}, devimage.ErrLimit
	}}
	if err := prebuild.RunStep(context.Background(), st, settings); !errors.Is(err, devimage.ErrLimit) {
		t.Fatalf("%v, want the build past its limit", err)
	}
	var res map[string]any
	data, rerr := os.ReadFile(filepath.Join(out, prebuild.ResultFile))
	if rerr != nil || json.Unmarshal(data, &res) != nil {
		t.Fatalf("the result %q: %v", data, rerr)
	}
	if res["timed_out"] != true || res["image_too_large"] == true || res["target"] != nil {
		t.Errorf("the result is %v", res)
	}
}

// TestRunStepWritesItsError writes the build's error to the result, image_missing for
// an environment image not in its registry, and a new result file alone: a result left
// in out, or a link there, fails the step.
func TestRunStepWritesItsError(t *testing.T) {
	e := newEnv(t)
	e.script.EnvironmentImage, e.script.Build = testEnvImage, "missing"
	b, _ := json.Marshal(e.script)
	if err := os.WriteFile(filepath.Join(e.settings.RunConfig, scriptFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
	out := stepOut(t)
	st := prebuild.Step{Out: out, RunID: testRunID, ImageDestination: testDestination, EnvironmentImage: testEnvImage, User: "1000:1000"}
	settings := prebuild.StepSettings{Dir: t.TempDir(), Env: e.stepEnv(), Docker: os.Args[0], Build: e.build}
	err := prebuild.RunStep(context.Background(), st, settings)
	if !errors.Is(err, devimage.ErrImageMissing) {
		t.Fatalf("%v, want the missing image", err)
	}
	var res map[string]any
	data, rerr := os.ReadFile(filepath.Join(out, prebuild.ResultFile))
	if rerr != nil || json.Unmarshal(data, &res) != nil {
		t.Fatalf("the result %q: %v", data, rerr)
	}
	if res["image_missing"] != true || !strings.HasPrefix(res["error"].(string), "build: check that the Docker engine reaches the registry of r.example/env:1") || res["target"] != nil {
		t.Errorf("the result is %v", res)
	}
	if got := e.tags(t, "pushed"); len(got) != 0 {
		t.Errorf("docker push pushed %q", got)
	}
	// A result already there is not written over.
	e.script.Build = ""
	b, _ = json.Marshal(e.script)
	os.WriteFile(filepath.Join(e.settings.RunConfig, scriptFile), b, 0o600)
	if err := prebuild.RunStep(context.Background(), st, settings); err == nil || !errors.Is(err, os.ErrExist) {
		t.Errorf("%v, want the result's file to exist", err)
	}
}

// TestBuildResultErrors gives the error of each result the build does not take from
// behind the wall, its fix first; the end code is build_platform_failed and nothing is
// reported.
func TestBuildResultErrors(t *testing.T) {
	const prefix = "build: check the build's lines behind the wall: "
	for _, c := range []struct{ result, want string }{
		{"link", prefix + "its result, out/result.json, could not be read: "},
		{"large", prefix + "its result, out/result.json, could not be read: it is not a regular file of at most 1 MiB"},
		{"fifo", prefix + "its result, out/result.json, could not be read: it is not a regular file of at most 1 MiB"},
		{"member", prefix + "its result, out/result.json, could not be read: it does not read as the step's result"},
		{"gone", prefix + "its result, out/result.json, could not be read: "},
		{"elsewhere", prefix + `its result has the image "localhost:5001/elsewhere" for the run's image_destination, which is "` + testDestination + `"`},
	} {
		t.Run(c.result, func(t *testing.T) {
			e := newEnv(t)
			e.script.Result = c.result
			res, err := e.launch(t, false)
			if err == nil || !strings.HasPrefix(err.Error(), c.want) {
				t.Errorf("%v, want %q", err, c.want)
			}
			if len(e.reported()) != 0 || res.Code != contracts.EndCodeBuildPlatformFailed {
				t.Errorf("reported %+v, end code %q", e.reported(), res.Code)
			}
			e.noLeak(t, err)
		})
	}
	e := newEnv(t)
	e.script.Exit = 3
	if _, err := e.launch(t, false); err == nil || err.Error() != "build: check the build's lines behind the wall: the step exited 3 and wrote no error" {
		t.Errorf("exit 3: %v", err)
	}
	e = newEnv(t)
	e.script.Join = "fail"
	want := "build: check the wall and wall.prebuild_image in the run configuration's forager.yaml: the build's session behind the wall did not start: the image prebuild of the wall could not start"
	if _, err := e.launch(t, false); err == nil || err.Error() != want {
		t.Errorf("join failed: %v, want %q", err, want)
	}
}

// TestCheckPolicyNeedsTheServersPolicy refuses a run whose policy is not the server's
// run configuration's, as the run's record has it: the error starts with its fix. The
// server's policy passes.
func TestCheckPolicyNeedsTheServersPolicy(t *testing.T) {
	const prefix = "build: set a run configuration for the run's workspace in Qory Apiary: the build runs under its policy alone, and the run's policy is "
	for policy, want := range map[string]string{"config": "the gateway's machine's", "none": "none", "-": "not recorded", "fetched": ""} {
		record := t.TempDir()
		if policy != "-" {
			line := `{"type":"dev.qory.run.started","data":{}}` + "\n" + `{"type":"dev.qory.run.policy_applied","data":{"mode":"enforce","source":"` + policy + `"}}` + "\n"
			if err := os.WriteFile(filepath.Join(record, "session.jsonl"), []byte(line), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		err := prebuild.CheckPolicy(record)
		switch {
		case want == "" && err != nil:
			t.Errorf("%s: %v", policy, err)
		case want != "" && (err == nil || err.Error() != prefix+want):
			t.Errorf("%s: %v, want %q", policy, err, prefix+want)
		}
	}
}

// TestPolicySourceReadsTheLastPolicy reads the source of the last
// dev.qory.run.policy_applied of the record, passing over lines that do not read.
func TestPolicySourceReadsTheLastPolicy(t *testing.T) {
	dir := t.TempDir()
	if got := prebuild.PolicySource(dir); got != "" {
		t.Errorf("no record: %q", got)
	}
	body := `{"type":"dev.qory.run.policy_applied","data":{"source":"none"}}` + "\n" + "not json\n" +
		`{"type":"dev.qory.run.started","data":{"source":"config"}}` + "\n" +
		`{"type":"dev.qory.run.policy_applied","data":{"source":"fetched"}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "session.jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := prebuild.PolicySource(dir); got != "fetched" {
		t.Errorf("%q, want fetched", got)
	}
}

// TestBuildPassesTheLargestImageToTheBuild is a run with LargestImageBytes: the step's
// build is given it, and a run without it gives the build 0, no limit.
func TestBuildPassesTheLargestImageToTheBuild(t *testing.T) {
	for _, largest := range []int64{10000000000, 1, 0} {
		e := newEnv(t)
		e.largest = largest
		if _, err := e.launch(t, false); err != nil {
			t.Fatalf("%d: %v", largest, err)
		}
		if len(e.built) != 1 || e.built[0].LargestImageBytes != largest {
			t.Errorf("%d: the build was given %+v", largest, e.built)
		}
	}
}

// TestBuildPassesTheModulesVariablesToTheBuild is a run with ModuleEnv: the join takes
// them in the step's arguments, never in the session's environment, and the step's
// build is given them; a run without them gives the build none.
func TestBuildPassesTheModulesVariablesToTheBuild(t *testing.T) {
	for _, vars := range [][]string{{"npm_config_store_dir=/tmp/pnpm-store", "pnpm_config_store_dir=/tmp/pnpm-store"}, nil} {
		e := newEnv(t)
		e.moduleEnv = vars
		if _, err := e.launch(t, false); err != nil {
			t.Fatalf("%q: %v", vars, err)
		}
		if len(e.built) != 1 || !slices.Equal(e.built[0].ModuleEnv, vars) {
			t.Errorf("%q: the build was given %+v", vars, e.built)
		}
		if len(e.joins) != 1 || len(e.joins[0].Env) != 0 || slices.Contains(e.joins[0].Args, "--module-env") != (vars != nil) {
			t.Errorf("%q: the join was %+v", vars, e.joins)
		}
	}
}

// TestBuildPassesTheRunsRuntimesToTheBuild is a run with Runtimes: the join hands them
// to the step in a file of its out folder, never in its arguments or its environment,
// and the step's build is given them.
func TestBuildPassesTheRunsRuntimesToTheBuild(t *testing.T) {
	list := []runtimelist.Runtime{{Name: "codex", Title: "Codex", SystemConfig: []string{"/etc/codex"}, EnvPrefixes: []string{"CODEX_"}, Denies: []string{"OPENAI_BASE_URL"}}}
	e := newEnv(t)
	e.runtimes = list
	if _, err := e.launch(t, false); err != nil {
		t.Fatal(err)
	}
	if len(e.built) != 1 || !reflect.DeepEqual(e.built[0].Runtimes, list) {
		t.Errorf("the build was given %+v", e.built)
	}
	if len(e.joins) != 1 || len(e.joins[0].Env) != 0 || slices.ContainsFunc(e.joins[0].Args, func(a string) bool { return strings.Contains(a, "CODEX_") }) {
		t.Errorf("the join was %+v", e.joins)
	}
}

// stepOut is a step's out folder, with the run's runtimes, none, as the join writes them.
func stepOut(t *testing.T) string {
	t.Helper()
	out := t.TempDir()
	list, err := runtimelist.Encode(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, devimage.RuntimesFile), list, 0o600); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestBuildStopsAtAnImageOverTheLargestSize is a build that refuses its image as over the
// run's limit: the build stops with the build's lines as they are, line 1 first, after
// the prefix, with the end code prebuilt_image_too_large and nothing reported.
func TestBuildStopsAtAnImageOverTheLargestSize(t *testing.T) {
	e := newEnv(t)
	e.largest = 5000000000
	e.script.Build = "toobig"
	res, err := e.launch(t, false)
	if err == nil || err.Error() != "build: "+testTooBig {
		t.Fatalf("%q, want %q", err, "build: "+testTooBig)
	}
	if line, _, _ := strings.Cut(err.Error(), "\n"); len(line) > 100 {
		t.Errorf("line 1 is %d characters", len(line))
	}
	if len(e.reported()) != 0 || res.Code != contracts.EndCodePrebuiltImageTooLarge {
		t.Errorf("reported %+v, end code %q", e.reported(), res.Code)
	}
}

// TestShownErrorKeepsLineFeedsAndMapsControlCharacters is a step's error with an escape,
// a carriage return and a line feed: the line feed stays, so the lines of a refusal are
// kept, and each other control character is shown as "?", so the error cannot move the
// cursor or recolor a terminal.
func TestShownErrorKeepsLineFeedsAndMapsControlCharacters(t *testing.T) {
	const text, want = "a\x1b[31mb\rc\nd\x00e\x7ff\u0085g", "a?[31mb?c\nd?e?f?g"
	if got := prebuild.ShownError(text); got != want {
		t.Errorf("shown %q, want %q", got, want)
	}
}
