package cmd_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
)

// imagesSection is a wall section, behind a program that stands in for docker, that
// defines two images, one with a Docker of its own, and names the first as the default.
func imagesSection(docker, helper string) string {
	return "apiVersion: qory.dev/v1alpha1\nwall:\n  adapter: docker\n  image: go\n  images:\n" +
		"    go: {ref: example.com/agent-go:1}\n" +
		"    go-docker: {ref: example.com/agent-go-docker:1, runtime: sysbox-runc, docker: true}\n" +
		"  command: " + docker + "\n  helper: " + helper + "\n  user: \"1000:1000\"\n"
}

// imagePolicy writes a run's own policy, outside the checkout, that selects image, or no
// image when it is empty.
func imagePolicy(t *testing.T, image string) string {
	t.Helper()
	body := "version: 1\negress:\n  mode: observe\n"
	if image != "" {
		body += "image: " + image + "\n"
	}
	path := filepath.Join(t.TempDir(), "policy.yaml")
	writeFile(t, path, body)
	return path
}

// TestRunStartsTheImageTheMachineDefines runs behind the Docker wall with a program
// standing in for docker. wall.image names the default by its name in wall.images,
// --image sets another by name, and the run's policy, its own or the server's, selects
// one by name over both; a reference is still one. A run with no workflow gets no
// Docker daemon: on an image with Docker it starts under the image's runtime as the
// container's root, with every capability dropped and qory's helper as the entry point
// in its nest mode with --no-daemon, the agent's user and the launch after it; the
// record names the image and its runtime, and no daemon.
func TestRunStartsTheImageTheMachineDefines(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, "claude")
	docker, log := fakeDocker(t)
	helper := staticELF(t)
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), imagesSection(docker, helper))
	nested := []string{
		"--runtime sysbox-runc --user 0:0 --cap-drop ALL --security-opt no-new-privileges --init ",
		"src=" + helper + ",dst=/qory/qory,readonly",
		// On Linux, --outer-userns and an id are between the two.
		"--entrypoint /qory/qory example.com/agent-go-docker:1 run nest --no-daemon ",
		" --user 1000:1000 -- /qory/qory run exec --unset ",
		" -- /qory/runtime/claude/bin/claude --settings " + runsDir(t, root),
	}
	for _, c := range []struct {
		name    string
		args    []string
		want    []string
		lack    []string
		started map[string]any
	}{
		{"the default, by name", nil,
			[]string{"--entrypoint /qory/qory example.com/agent-go:1 run exec --unset ", " -- /qory/runtime/claude/bin/claude --settings " + runsDir(t, root)},
			[]string{"--runtime", "run nest", "agent-go-docker", session.PreparationScript},
			map[string]any{"image": "example.com/agent-go:1", "image_name": "go", "container_runtime": nil, "docker": nil}},
		{"--image, by name", []string{"--image", "go-docker"}, nested, []string{"--entrypoint claude"},
			map[string]any{"image": "example.com/agent-go-docker:1", "image_name": "go-docker", "container_runtime": "sysbox-runc", "docker": nil}},
		{"the policy's selection", []string{"--policy", imagePolicy(t, "go-docker")}, nested, []string{"--entrypoint claude"},
			map[string]any{"image": "example.com/agent-go-docker:1", "image_name": "go-docker", "container_runtime": "sysbox-runc", "docker": nil}},
		{"the policy's selection over --image", []string{"--image", "go", "--policy", imagePolicy(t, "go-docker")}, nested, []string{"--entrypoint claude"},
			map[string]any{"image": "example.com/agent-go-docker:1", "image_name": "go-docker", "container_runtime": "sysbox-runc", "docker": nil}},
		{"--image over the policy's none", []string{"--image", "go-docker", "--policy", imagePolicy(t, "")}, nested, []string{"--entrypoint claude"},
			map[string]any{"image": "example.com/agent-go-docker:1", "image_name": "go-docker", "container_runtime": "sysbox-runc", "docker": nil}},
		{"--image, a reference", []string{"--image", "example.com/other:3"},
			[]string{"--entrypoint /qory/qory example.com/other:3 run exec --unset ", " -- /qory/runtime/claude/bin/claude --settings"},
			[]string{"--runtime", "run nest"},
			map[string]any{"image": "example.com/other:3", "image_name": nil, "container_runtime": nil, "docker": nil}},
	} {
		if err := os.RemoveAll(runsDir(t, root)); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(log); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		out, err := run(t, append([]string{"run", "claude"}, c.args...)...)
		if cmd.ExitCode(err) != 4 {
			t.Fatalf("%s: run returned %v (exit %d)\n%s", c.name, err, cmd.ExitCode(err), out)
		}
		data, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		wants(t, string(data), c.want...)
		lacks(t, string(data), c.lack...)
		_, evs := events(t, root)
		started := sessionStarted(t, evs)
		for k, v := range c.started {
			if started[k] != v {
				t.Errorf("%s: session.started %s is %v, want %v", c.name, k, started[k], v)
			}
		}
	}
	if err := os.RemoveAll(runsDir(t, root)); err != nil {
		t.Fatal(err)
	}
	srv := newFakeServer(t, `{"version":1,"egress":{"mode":"observe"},"image":"go-docker"}`)
	serverFile(t, srv, strings.TrimPrefix(imagesSection(docker, helper), "apiVersion: qory.dev/v1alpha1\n"))
	if out, err := run(t, "run", "claude", "--image", "go"); cmd.ExitCode(err) != 4 {
		t.Fatalf("the server's selection: run returned %v (exit %d)\n%s", err, cmd.ExitCode(err), out)
	}
	_, evs := events(t, root)
	if started := sessionStarted(t, evs); started["image_name"] != "go-docker" || started["docker"] != nil {
		t.Errorf("the server's selection: session.started %v", started)
	}
	if applied := sessionApplied(t, evs); applied["image"] != "go-docker" {
		t.Errorf("the server's selection: run.policy_applied %v", applied)
	}
}

// TestRunRefusesAnImageSelectionItCannotStart pins the refusals of an image before
// anything starts, each an input error that leaves no record: a policy that selects an
// image the machine does not define, or names a reference not pinned by digest, which
// Forager's policy format refuses, or selects one for a run without a wall, nested
// Docker without a runtime, and a wall with no image at all. A run whose --policy
// selects an image needs no default, without wall.images_allow; a run whose policy the
// server supplies does, since the server's run configuration arrives once the run starts
// and may select none, and the refusal says so. A run configuration from the server that selects an image the
// machine does not define is Forager's to refuse, in its words.
func TestRunRefusesAnImageSelectionItCannotStart(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, "claude")
	docker, _ := fakeDocker(t)
	helper := staticELF(t)
	file := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml")
	writeFile(t, file, imagesSection(docker, helper))
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"run", "--policy", imagePolicy(t, "media")}, "the policy selects the image media, which wall.images in forager.yaml does not define"},
		{[]string{"run", "--policy", imagePolicy(t, "example.com/agent-go:1")}, "the policy names its image by a reference that is not pinned by digest"},
		{[]string{"run", "--wall", "none", "--policy", imagePolicy(t, "go")}, "the policy selects the image go, which needs a wall: wall in forager.yaml, or --wall docker"},
	} {
		out, err := run(t, c.args...)
		if cmd.ExitCode(err) != cmd.ExitInput || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v (exit %d), want %q and exit %d\n%s", c.args, err, cmd.ExitCode(err), c.want, cmd.ExitInput, out)
		}
	}
	writeFile(t, file, "apiVersion: qory.dev/v1alpha1\n")
	if _, err := run(t, "run", "--wall", "docker", "--policy", imagePolicy(t, "go")); cmd.ExitCode(err) != cmd.ExitInput || !strings.Contains(err.Error(), "the policy selects the image go, which wall.images in forager.yaml does not define") {
		t.Errorf("--wall docker with no wall section, under a policy that selects an image: %v", err)
	}
	writeFile(t, file, strings.Replace(imagesSection(docker, helper), "runtime: sysbox-runc, ", "", 1))
	want := "Set a runtime, such as sysbox-runc, on wall.images.go-docker.\n  docker: true needs a runtime that runs a daemon without privileges."
	for _, args := range [][]string{{"run"}, {"config"}} {
		if _, err := run(t, args...); cmd.ExitCode(err) != cmd.ExitInput || !strings.Contains(err.Error(), want) {
			t.Errorf("%v with a Docker of its own and no runtime: %v", args, err)
		}
	}
	writeFile(t, file, strings.Replace(imagesSection(docker, helper), "  image: go\n", "", 1))
	if _, err := run(t, "run"); cmd.ExitCode(err) != cmd.ExitInput || !strings.Contains(err.Error(), "a wall needs the container's image: --image, or wall.image in forager.yaml, a name of wall.images or a reference") {
		t.Errorf("a wall with no image: %v", err)
	}
	if ids := recorded(t, root); len(ids) != 0 {
		t.Error("a refused run left a record")
	}
	if out, err := run(t, "run", "--policy", imagePolicy(t, "go")); cmd.ExitCode(err) != 4 {
		t.Errorf("a run whose policy selects an image, with no default: %v (exit %d)\n%s", err, cmd.ExitCode(err), out)
	}
	if err := os.RemoveAll(runsDir(t, root)); err != nil {
		t.Fatal(err)
	}
	noDefault := strings.TrimPrefix(strings.Replace(imagesSection(docker, helper), "  image: go\n", "", 1), "apiVersion: qory.dev/v1alpha1\n")
	srv := newFakeServer(t, `{"version":1,"egress":{"mode":"observe"},"image":"go"}`)
	serverFile(t, srv, noDefault)
	if _, err := run(t, "run"); cmd.ExitCode(err) != cmd.ExitInput || !strings.Contains(err.Error(), "a name of wall.images or a reference; with a server, set one even when its run configuration selects an image: that arrives once the run starts, and may select none") {
		t.Errorf("a run whose policy the server supplies, with no default: %v", err)
	}
	if ids := recorded(t, root); len(ids) != 0 {
		t.Error("a refused run left a record")
	}
	if out, err := run(t, "run", "--local", "--policy", imagePolicy(t, "go")); cmd.ExitCode(err) != 4 {
		t.Errorf("a --local run whose own policy selects an image, with no default: %v (exit %d)\n%s", err, cmd.ExitCode(err), out)
	}
	if err := os.RemoveAll(runsDir(t, root)); err != nil {
		t.Fatal(err)
	}
	srv = newFakeServer(t, `{"version":1,"egress":{"mode":"observe"},"image":"media"}`)
	serverFile(t, srv, strings.TrimPrefix(imagesSection(docker, helper), "apiVersion: qory.dev/v1alpha1\n"))
	if _, err := run(t, "run"); err == nil || !strings.Contains(err.Error(), `the policy selects the image "media", which this machine does not define`) {
		t.Errorf("a server's run configuration that selects an image the machine does not define: %v", err)
	}
}

// TestRunRefusesDockerUnderRuncOutsideAPod is a run whose image has docker: true under
// runc, where root is the machine's root or, on a Mac, has no uid map: Forager refuses it
// before any container starts, and the person reads Forager's text, the fix first. It
// refuses a run with no workflow, whose session asks for no Docker, and a run from a run
// code of a workflow with docker: true.
func TestRunRefusesDockerUnderRuncOutsideAPod(t *testing.T) {
	why := "/proc/self/uid_map does not show such a namespace here."
	if b, err := os.ReadFile("/proc/self/uid_map"); err == nil {
		if f := strings.Fields(string(b)); len(f) < 3 || f[0] != "0" || f[1] != "0" {
			t.Skipf("root in this user namespace is not the machine's root, so Forager starts the run: uid_map %q", b)
		}
		why = "Root here is the machine's root."
	}
	want := "Set the image's runtime to sysbox-runc, or start the run in a pod with hostUsers: false.\n" +
		"Docker inside a run under runc needs a user namespace whose root is not the machine's root. " + why
	check := func(t *testing.T, out string, err error, log string) {
		t.Helper()
		if cmd.ExitCode(err) != 1 || err.Error() != want {
			t.Errorf("%v (exit %d), want exit 1 and %q", err, cmd.ExitCode(err), want)
		}
		wants(t, out, "✗ "+strings.Replace(want, "\n", "\n  ", 1)+"\n")
		for _, line := range strings.Split(readText(t, log), "\n") {
			if strings.HasPrefix(line, "run ") || strings.HasPrefix(line, "create ") {
				t.Errorf("docker started a container: %s", line)
			}
		}
	}
	t.Run("no session asks for Docker", func(t *testing.T) {
		root := newCheckout(t)
		copyFixture(t, "two-modules", root)
		composedForFake(t, root, "claude")
		docker, log := fakeDocker(t)
		writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"),
			strings.Replace(imagesSection(docker, staticELF(t)), "sysbox-runc", "runc", 1))
		out, err := run(t, "run", "claude", "--image", "go-docker")
		check(t, out, err, log)
	})
	t.Run("the workflow has docker: true", func(t *testing.T) {
		atGateway(t)
		r, log := readRunDocuments(t, nil, declaresDocker, nil, "nested", strings.Replace(readImages, "sysbox-runc", "runc", 1))
		check(t, r.out, r.err, log)
	})
}

// TestConfigListsTheImages lists every image the machine defines under the default, with
// its reference, its runtime and its daemon.
func TestConfigListsTheImages(t *testing.T) {
	emptyDir(t)
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), imagesSection("docker", "/opt/qory/qory-linux"))
	out, err := run(t, "config")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	rows := fieldRows(out)
	for key, want := range map[string]string{
		"wall.image":            "go (wall.images.go)",
		"wall.images.go":        "example.com/agent-go:1",
		"wall.images.go-docker": "example.com/agent-go-docker:1, runtime sysbox-runc, docker (experimental)",
	} {
		if got := rows[key]; len(got) != 1 || !strings.HasPrefix(got[0], want+"  ") || !strings.HasSuffix(got[0], "  ~/.config/qory/forager.yaml") {
			t.Errorf("row %s = %q, want %q from forager.yaml", key, got, want)
		}
	}
}

// TestNestIsHiddenAndTakesItsArgumentsAsTheyAre pins the helper's nest mode, what the
// wall starts in a container with a Docker daemon and in every container under
// sysbox-runc: it is not in the help, and its arguments, --dir, --user, --env-lines and
// -- among them, reach Forager's nest unparsed. Each call is refused wherever it runs, so
// nothing is started.
func TestNestIsHiddenAndTakesItsArgumentsAsTheyAre(t *testing.T) {
	emptyDir(t)
	root := cmd.Root()
	if c, _, err := root.Find([]string{"run", "nest"}); err != nil || c.Name() != "nest" || !c.Hidden {
		t.Fatalf("run nest is %v, %v", c, err)
	}
	out, err := run(t, "run", "--help")
	if err != nil {
		t.Fatal(err)
	}
	lacks(t, out, "nest")
	const unread = "nest: want --dir folder or --no-daemon, then --user uid:gid -- command [args]; " +
		"[--dir folder] --user uid:gid --hold file --own dir [--pull image]... -- command [args], each with --outer-userns id before --; --env-lines file -- command [args]; " +
		"--wait file; --dial host:port; --copy folder; or --pull image [--pull image]..."
	for _, args := range [][]string{
		{"--no-daemon", "--user", "1000:1000", "claude"},
		{"--user", "1000:1000", "--", "claude"},
	} {
		if _, err := run(t, append([]string{"run", "nest"}, args...)...); err == nil || err.Error() != unread {
			t.Errorf("%v: %v", args, err)
		}
	}
	for _, mode := range [][]string{{"--no-daemon"}, {"--dir", "/w"}} {
		_, err = run(t, append(append([]string{"run", "nest"}, mode...), "--user", "0:0", "--", "claude", "--settings", "x")...)
		if err == nil || !strings.HasPrefix(err.Error(), "nest: ") || err.Error() == unread {
			t.Errorf("%v with its arguments: %v", mode, err)
		}
	}
	// The wall starts a launch with values that have a line break as nest --env-lines, the
	// file it binds, -- and the launch; nest reads the file before it starts anything.
	missing := filepath.Join(t.TempDir(), "env-lines")
	_, err = run(t, "run", "nest", "--env-lines", missing, "--", "claude")
	if err == nil || !strings.HasPrefix(err.Error(), "nest: reading the values with a line break: ") {
		t.Errorf("--env-lines with no file: %v", err)
	}
}

// TestARunsPolicyNamesAnImageByReference is a --policy that names its image by a
// reference pinned by digest: qory leaves it to Forager. Without wall.images_allow,
// Forager refuses it as the run starts, image_not_allowed, and the run is recorded;
// under a prefix of the list, the image's manifest is checked at its registry, a
// registry on this machine, and the wall fetches it. A list without a default image is
// refused as input before anything starts.
func TestARunsPolicyNamesAnImageByReference(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	composedForFake(t, root, "claude")
	docker, log := fakeDocker(t)
	helper := staticELF(t)
	file := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml")
	ref, policy, allowed, requests := localImage(t)

	writeFile(t, file, imagesSection(docker, helper))
	out, err := run(t, "run", "--policy", policy)
	if err == nil || cmd.ExitCode(err) != 1 || !strings.Contains(err.Error(), "image_not_allowed") {
		t.Fatalf("without wall.images_allow: %v (exit %d)\n%s", err, cmd.ExitCode(err), out)
	}
	ids := recorded(t, root)
	if len(ids) != 1 {
		t.Fatalf("the refused run is recorded %v times", ids)
	}
	data, err := os.ReadFile(filepath.Join(runsDir(t, root), ids[0], "session.jsonl"))
	if err != nil || !strings.Contains(string(data), `"type":"dev.qory.run.refused"`) || !strings.Contains(string(data), `"code":"image_not_allowed"`) {
		t.Errorf("the record holds %s (%v)", data, err)
	}

	if err := os.RemoveAll(runsDir(t, root)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	writeFile(t, file, imagesSection(docker, helper)+allowed+localGateway)
	out, err = run(t, "run", "--policy", policy)
	if err == nil || strings.Contains(err.Error(), "image_not_allowed") {
		t.Errorf("under wall.images_allow: %v (exit %d)\n%s", err, cmd.ExitCode(err), out)
	}
	data, err = os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	wants(t, string(data), "pull "+ref+"\n")
	if want := []string{"HEAD /v2/agents/go/manifests/" + ref[strings.Index(ref, "@")+1:]}; !slices.Equal(requests(), want) {
		t.Errorf("the registry got %q, want %q", requests(), want)
	}

	writeFile(t, file, strings.Replace(imagesSection(docker, helper), "  image: go\n", "", 1)+allowed+localGateway)
	_, err = run(t, "run", "--policy", policy)
	want := "wall.images_allow in forager.yaml needs a default image: --image, or wall.image"
	if err == nil || err.Error() != want || cmd.ExitCode(err) != cmd.ExitInput {
		t.Errorf("a list without a default: %v (exit %d), want %q", err, cmd.ExitCode(err), want)
	}
}

// TestAWriteRunSeesItsPathsAsItsImageShowsThem is a write run from a run code at a
// gateway in this process with a fake Qory Apiary, whose policy selects the wall's default image by its name or
// an image by a reference pinned by digest: as the session joins, the inputs.json it reads,
// in its inputs folder and in its home, has qory.outbox and qory.start_commits at the
// checkout's paths on this machine for the image by name, and below /workspace, where
// Forager shows the checkout, for the image by reference. A run started in the checkout
// through a link to a folder above it gets the same paths.
func TestAWriteRunSeesItsPathsAsItsImageShowsThem(t *testing.T) {
	for _, c := range []struct {
		name            string
		reference, link bool
	}{
		{"by name", false, false},
		{"by reference", true, false},
		{"by name through a link", false, true},
		{"by reference through a link", true, true},
	} {
		reference := c.reference
		t.Run(c.name, func(t *testing.T) {
			p := newPushRepo(t, "write")
			if c.link {
				above := filepath.Join(tempDir(t), "above")
				if err := os.Symlink(filepath.Dir(p.h.dir), above); err != nil {
					t.Fatal(err)
				}
				t.Chdir(filepath.Join(above, filepath.Base(p.h.dir)))
			}
			// The setup container starts, the engine holds the image by reference, which runs as
			// the wall's user, and the session's container exits 4.
			inner, _ := fakeDocker(t)
			docker := filepath.Join(tempDir(t), "docker")
			writeFile(t, docker, `#!/bin/sh
case "$*" in
"run --detach "*) echo 5e7c0ffee; exit 0 ;;
"image inspect --format {{json .RepoDigests}} "*/agents/go@*) printf '["%s"]\n' "$5"; exit 0 ;;
"image inspect --format {{json .Config}} "*/agents/go@*) echo '{"User":"1000:1000","Env":["HOME=/home/agent"]}'; exit 0 ;;
esac
exec `+inner+` "$@"
`)
			if err := os.Chmod(docker, 0o755); err != nil {
				t.Fatal(err)
			}
			walledBy(t, docker)
			image, _, allowed, _ := localImage(t)
			file := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml")
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, file, string(data)+allowed)
			p.real = true
			if reference {
				p.policyImage = image
			}
			p.gatewayServer = buildControl(t)
			p.gatewayAllow, p.gatewayObserve = []string{"localhost"}, true
			home := p.flags[len(p.flags)-1]
			// read is the member qory of each inputs.json the session reads as it joins: in
			// the inputs folder that this run made, and in its home.
			before := inputsFolders(t)
			var read []map[string]any
			p.onCall = func(call string) {
				if call != "join" {
					return
				}
				files, err := filepath.Glob(filepath.Join(home, "*", "inputs.json"))
				if err != nil {
					t.Fatal(err)
				}
				for _, in := range inputsFolders(t) {
					if !slices.Contains(before, in) {
						files = append(files, filepath.Join(in, "inputs.json"))
					}
				}
				for _, f := range files {
					read = append(read, qoryOfFile(t, f))
				}
			}
			r := p.run(t, nil, nil)
			if len(read) != 2 {
				t.Fatalf("the session read %d inputs.json, want 2: %v (exit %d)\n%s", len(read), r.err, cmd.ExitCode(r.err), r.out)
			}
			work := p.h.dir
			if reference {
				work = "/workspace"
			}
			for _, qory := range read {
				if outbox, starts := sessionPaths(qory); outbox != filepath.Join(work, ".qory", "outbox") || !slices.Equal(starts, []string{work}) {
					t.Errorf("the session reads the outbox %q and start_commits %q, want %s/.qory/outbox and [%s]", outbox, starts, work, work)
				}
			}
		})
	}
}
