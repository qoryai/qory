package prebuild_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/qoryai/forager/session"
	"github.com/qoryai/integrations/contracts"

	"github.com/qoryai/qory/internal/pool/prebuild"
	"github.com/qoryai/qory/internal/preparation"
	"github.com/qoryai/qory/internal/proxygit"
)

// TestCheckPlacesTakesValues checks places given as values, with no run: one of
// environment_destination and environment_image passes, both or neither does not, and a
// place that dev.qory.run.built cannot take gives its error.
func TestCheckPlacesTakesValues(t *testing.T) {
	const both = "ask Qory Apiary's instance admin: the run has both or neither of environment_destination and environment_image, and a build takes one"
	for _, c := range []struct {
		name   string
		places prebuild.Places
		want   string
	}{
		{"environment destination", prebuild.Places{ImageDestination: testDestination, EnvironmentDestination: testEnvironmentDestination}, ""},
		{"environment image", prebuild.Places{ImageDestination: testDestination, EnvironmentImage: testEnvImage}, ""},
		{"both", prebuild.Places{ImageDestination: testDestination, EnvironmentDestination: testEnvironmentDestination, EnvironmentImage: testEnvImage}, both},
		{"neither", prebuild.Places{ImageDestination: testDestination}, both},
		{"no image destination", prebuild.Places{EnvironmentDestination: testEnvironmentDestination}, "ask Qory Apiary's instance admin: the run's image_destination is not a place at a registry, a host and a path of at most 255 characters with no tag and no digest"},
		{"upper case", prebuild.Places{ImageDestination: testDestination, EnvironmentDestination: "registry.example.com/Environments/x"}, "ask Qory Apiary's instance admin: the run's environment_destination has upper-case letters, and qory writes images to dev.qory.run.built by lower-case references alone"},
		{"environment image by tag", prebuild.Places{ImageDestination: testDestination, EnvironmentImage: "r.example/env:1"}, "ask Qory Apiary's instance admin: the run's environment_image is not an image pinned by digest, NAME@sha256: and 64 hexadecimal digits with no tag, NAME at most 255 characters"},
	} {
		err := prebuild.CheckPlaces(c.places)
		if got := errText(err); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// TestCheckRegistryTakesValues checks places given as values against a registry: a
// destination that is the registry or under it passes, one elsewhere gives its member,
// environment_image is never checked, and an empty registry checks nothing.
func TestCheckRegistryTakesValues(t *testing.T) {
	p := prebuild.Places{ImageDestination: testDestination, EnvironmentDestination: testEnvironmentDestination}
	fromImage := prebuild.Places{ImageDestination: testDestination, EnvironmentImage: testEnvImage}
	for _, c := range []struct {
		name     string
		places   prebuild.Places
		registry string
		want     string
	}{
		{"under the registry", p, "localhost:5001", ""},
		{"the registry itself", prebuild.Places{ImageDestination: "localhost:5001/targets"}, "localhost:5001/targets", ""},
		{"environment image elsewhere", fromImage, "localhost:5001/targets", ""},
		{"no registry", p, "", ""},
		{"environment destination elsewhere", p, "localhost:5001/targets", "set pool.registry to the registry of Qory Apiary's QORY_REGISTRY, or ask its instance admin: the run's environment_destination is not under \"localhost:5001/targets\""},
		{"a prefix that is not a path", p, "localhost:5001/tar", "set pool.registry to the registry of Qory Apiary's QORY_REGISTRY, or ask its instance admin: the run's image_destination is not under \"localhost:5001/tar\""},
	} {
		if got := errText(prebuild.CheckRegistry(c.places, c.registry)); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// TestCheckEnvironmentRefTakesAValue checks the build's environment_ref given as a
// value: 1 to 200 characters pass, and an empty or longer one gives the error.
func TestCheckEnvironmentRefTakesAValue(t *testing.T) {
	for _, ref := range []string{"a", "3f2a1b0c9d8e", strings.Repeat("é", 200)} {
		if err := prebuild.CheckEnvironmentRef(ref); err != nil {
			t.Errorf("%.20q: %v", ref, err)
		}
	}
	for _, ref := range []string{"", strings.Repeat("é", 201)} {
		const want = "build.environment_ref is not 1 to 200 characters"
		if err := prebuild.CheckEnvironmentRef(ref); err == nil || err.Error() != want {
			t.Errorf("%.20q: %v, want %v", ref, err, want)
		}
	}
}

// TestReadBuildEndCodes reads a build's result from a build folder: a result that
// passes gives the images for dev.qory.run.built and no end code; a missing environment
// image and a repository image over the limit give their end codes, whatever the cause;
// a failure with a cause gives the cause's code; and any other failure, a cause qory
// does not know, or none, gives build_platform_failed. Only a build past its limit is
// [prebuild.PastLimit].
func TestReadBuildEndCodes(t *testing.T) {
	const digest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	pushed := `{"target":{"name":"` + testDestination + `","digest":"` + digest + `","size":42},"base":"` + testBase + `"}`
	r := prebuild.Run{RunID: testRunID, ImageDestination: testDestination, EnvironmentImage: testEnvImage, LargestImageBytes: 100}
	failedAt := func(size int) string {
		return `{"error":"the image is too large","image_too_large":true,"target":{"name":"` + testDestination + `","digest":"` + digest + `","size":` + strconv.Itoa(size) + `}}`
	}
	for _, c := range []struct {
		name   string
		result string
		exit   int
		code   contracts.EndCode
		want   string
		// docs changes the run's documents.
		docs func(*prebuild.Run)
	}{
		{"pushed", pushed, 0, "", "", nil},
		{"environment image missing", `{"error":"the image is not there","image_missing":true}`, 1, contracts.EndCodeEnvironmentImageMissing, "the image is not there", nil},
		{"image too large", `{"error":"the image is too large","image_too_large":true}`, 1, contracts.EndCodePrebuiltImageTooLarge, "the image is too large", nil},
		{"missing beside a cause", `{"error":"the image is not there","cause":"commands_failed","image_missing":true}`, 1, contracts.EndCodeEnvironmentImageMissing, "the image is not there", nil},
		{"too large beside a cause", `{"error":"the image is too large","cause":"config_refused","image_too_large":true}`, 1, contracts.EndCodePrebuiltImageTooLarge, "the image is too large", nil},
		{"no configuration", `{"error":"add a configuration","cause":"config_missing"}`, 1, contracts.EndCodeBuildConfigMissing, "add a configuration", nil},
		{"configuration refused", `{"error":"the configuration sets dockerComposeFile","cause":"config_refused"}`, 1, contracts.EndCodeBuildConfigRefused, "the configuration sets", nil},
		{"commands failed", `{"error":"onCreateCommand failed","cause":"commands_failed"}`, 1, contracts.EndCodeBuildCommandsFailed, "onCreateCommand failed", nil},
		{"platform failed", `{"error":"docker push exited 1","cause":"platform_failed"}`, 1, contracts.EndCodeBuildPlatformFailed, "docker push exited 1", nil},
		{"no cause", `{"error":"the build failed"}`, 1, contracts.EndCodeBuildPlatformFailed, "the build failed", nil},
		{"empty cause", `{"error":"the build failed","cause":""}`, 1, contracts.EndCodeBuildPlatformFailed, "the build failed", nil},
		{"unknown cause", `{"error":"the build failed","cause":"network_failed"}`, 1, contracts.EndCodeBuildPlatformFailed, "the build failed", nil},
		{"an end code as the cause", `{"error":"the build failed","cause":"build_commands_failed"}`, 1, contracts.EndCodeBuildPlatformFailed, "the build failed", nil},
		{"a cause in another case", `{"error":"the build failed","cause":"Commands_Failed"}`, 1, contracts.EndCodeBuildPlatformFailed, "the build failed", nil},
		{"a cause that is not a string", `{"error":"the build failed","cause":3}`, 1, contracts.EndCodeBuildPlatformFailed, "build: check the build's lines behind the wall: its result, out/result.json, could not be read: ", nil},
		{"past its limit", `{"error":"the build ran past its limit","cause":"commands_failed","timed_out":true}`, 1, contracts.EndCodeBuildPlatformFailed, "the build ran past its limit", nil},
		{"exited with no error", pushed, 2, contracts.EndCodeBuildPlatformFailed, "build: check the build's lines behind the wall: the step exited 2 and wrote no error", nil},
		{"a cause beside a pushed target", strings.Replace(pushed, `"base"`, `"cause":"commands_failed","base"`, 1), 0, "", "", nil},
		{"a cause with no error", strings.Replace(pushed, `"base"`, `"cause":"commands_failed","base"`, 1), 2, contracts.EndCodeBuildPlatformFailed, "build: check the build's lines behind the wall: the step exited 2 and wrote no error", nil},
		{"no result", "", 0, contracts.EndCodeBuildPlatformFailed, "build: check the build's lines behind the wall: its result, out/result.json, could not be read: ", nil},
		{"another image", strings.Replace(pushed, testDestination, testDestination+"x", 1), 0, contracts.EndCodeBuildPlatformFailed, "build: check the build's lines behind the wall: its result has the image ", nil},
		// The flags count only where the run's documents back them.
		{"missing with no environment image", `{"error":"the image is not there","cause":"commands_failed","image_missing":true}`, 1, contracts.EndCodeBuildPlatformFailed, "the image is not there",
			func(r *prebuild.Run) { r.EnvironmentImage = "" }},
		{"too large with no largest size", `{"error":"the image is too large","cause":"config_refused","image_too_large":true}`, 1, contracts.EndCodeBuildPlatformFailed, "the image is too large",
			func(r *prebuild.Run) { r.LargestImageBytes = 0 }},
		{"too large at a size under the largest", failedAt(42), 1, contracts.EndCodeBuildPlatformFailed, "the image is too large", nil},
		{"too large at the largest size", failedAt(100), 1, contracts.EndCodeBuildPlatformFailed, "the image is too large", nil},
		{"too large at a size over the largest", failedAt(101), 1, contracts.EndCodePrebuiltImageTooLarge, "the image is too large", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			out := filepath.Join(dir, "out")
			if err := os.Mkdir(out, 0o700); err != nil {
				t.Fatal(err)
			}
			if c.result != "" {
				if err := os.WriteFile(filepath.Join(out, prebuild.ResultFile), []byte(c.result), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			r := r
			if c.docs != nil {
				c.docs(&r)
			}
			built, code, err := prebuild.ReadBuild(context.Background(), r, dir, &session.Result{ExitCode: c.exit})
			if code != c.code {
				t.Errorf("code %q, want %q", code, c.code)
			}
			if got := errText(err); c.want == "" && got != "" || !strings.HasPrefix(got, c.want) {
				t.Errorf("error %q, want %q", got, c.want)
			}
			if past := prebuild.PastLimit(err); past != (c.name == "past its limit") {
				t.Errorf("past its limit: %t", past)
			}
			want := session.Built{}
			if c.code == "" {
				want = session.Built{Image: testDestination + "@" + digest, Size: 42, EnvironmentImage: testEnvImage, Base: testBase}
			}
			if built != want {
				t.Errorf("built %+v, want %+v", built, want)
			}
		})
	}
}

// TestMakeDirUnderAFolderTheCallerNames makes the build folder in a folder given as a
// value: <parent>/<run_id> with state/ and work/, an empty git working tree, all mode
// 0700. A run id that is not a UUID makes nothing.
func TestMakeDirUnderAFolderTheCallerNames(t *testing.T) {
	parent := t.TempDir()
	s := prebuild.Settings{State: t.TempDir(), RunConfig: t.TempDir(), Git: os.Args[0]}
	if dir, err := s.MakeDir(context.Background(), parent, "../escape"); err == nil || dir != "" {
		t.Errorf("made %q, %v", dir, err)
	}
	dir, err := s.MakeDir(context.Background(), parent, testRunID)
	if err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(filepath.Join(parent, testRunID))
	if dir != real {
		t.Errorf("the folder is %q, want %q", dir, real)
	}
	for _, d := range []string{dir, filepath.Join(dir, "state")} {
		if info, err := os.Stat(d); err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v, %v", d, info, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "work", ".git")); err != nil {
		t.Errorf("work is no git working tree: %v", err)
	}
}

// TestFetchHeadTakesTheHostProxy fetches through a host proxy and a system given as
// values: the fetch gets the proxy and the system, and a target that is not on the
// system is the error of a build of no repository. No error contains the proxy's
// password.
func TestFetchHeadTakesTheHostProxy(t *testing.T) {
	var gotProxy proxygit.Proxy
	var gotSystem string
	fetched := true
	s := prebuild.Settings{
		State: t.TempDir(), RunConfig: t.TempDir(),
		Fetch: func(_ context.Context, _ string, _ []string, getenv func(string) string, _ preparation.Target, p proxygit.Proxy, _ io.Writer) (bool, error) {
			gotProxy, gotSystem = p, getenv(preparation.EnvSystem)
			return fetched, nil
		},
	}
	h := session.HostProxy{ProxyURL: fakeProxy, CABundle: "/run/ca-bundle.pem"}
	r := prebuild.Run{RunID: testRunID}
	if err := s.FetchHead(context.Background(), h, "git.example", r, t.TempDir(), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if gotProxy.URL != fakeProxy || gotProxy.CABundle != "/run/ca-bundle.pem" || gotSystem != "git.example" {
		t.Errorf("the fetch got %+v and the system %q", gotProxy, gotSystem)
	}
	fetched = false
	for system, want := range map[string]string{
		"":            "build: The run's target is not a repository, so the build did not start\n  The run has no host for its repositories, and the build builds a repository.",
		"git.example": "build: The run's target is not a repository, so the build did not start\n  The target has no address on git.example, the host of the run's repositories, and the build builds a repository.",
	} {
		err := s.FetchHead(context.Background(), h, system, r, t.TempDir(), t.TempDir())
		if errText(err) != want || strings.Contains(errText(err), "hostproxypassword") {
			t.Errorf("%q: %v, want %q", system, err, want)
		}
	}
}

// errText is err's text, "" for nil.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
