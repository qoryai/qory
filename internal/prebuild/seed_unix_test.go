//go:build unix

package prebuild_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/qory/internal/prebuild"
	"github.com/qoryai/qory/internal/runtimelist"
)

// seedPaths makes a workspace holding the configuration config and a file, an empty
// seed folder, no hooks' folder, and a proxy folder with the run's runtimes alone:
// Claude Code and a runtime that only a runtime list describes, each with a
// system_config folder under the test's folder.
func seedPaths(t *testing.T, config string) prebuild.SeedPaths {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := prebuild.SeedPaths{Workspace: filepath.Join(root, "workspace"), Seed: filepath.Join(root, "seed"), Hooks: filepath.Join(root, "hooks"), Proxy: filepath.Join(root, "proxy")}
	for _, dir := range []string{filepath.Join(p.Workspace, ".devcontainer"), p.Seed, p.Proxy} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	runtimes := `{"runtimes": [
		{"name": "claude", "title": "Claude Code", "system_config": ["` + filepath.Join(root, "etc", "claude-code") + `"]},
		{"name": "gemini", "title": "Gemini CLI", "system_config": ["` + filepath.Join(root, "etc", "gemini-cli") + `", "` + filepath.Join(root, "opt", "gemini") + `"]}]}`
	if err := os.WriteFile(filepath.Join(p.Proxy, prebuild.RuntimesFile), []byte(runtimes), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Workspace, ".devcontainer", "devcontainer.json"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Workspace, "README.md"), []byte("the shop\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestSeedRunsTheCommandsAndStoresTheTree runs onCreateCommand, then
// updateContentCommand, in the workspace, with the container's environment and the
// configuration's, expanded, and moves the tree to the seed folder; postCreateCommand
// does not run.
func TestSeedRunsTheCommandsAndStoresTheTree(t *testing.T) {
	p := seedPaths(t, `{
		"image": "alpine",
		"containerEnv": {"SHOP_MODE": "test", "SHOP_HOME": "${containerWorkspaceFolder}/home"},
		"remoteEnv": {"SHOP_LABEL": "${containerEnv:SHOP_MODE}-${containerEnv:BASE}"},
		"onCreateCommand": "echo \"$BASE $SHOP_MODE $SHOP_HOME $SHOP_LABEL\" > created.txt; mkdir -p cache && chmod 555 cache",
		"updateContentCommand": ["sh", "-c", "pwd > updated.txt; echo ${containerWorkspaceFolderBasename} >> updated.txt"],
		"postCreateCommand": "touch post-created.txt",
	}`)
	var out, log bytes.Buffer
	env := []string{"PATH=" + os.Getenv("PATH"), "BASE=image"}
	if err := prebuild.Seed(t.Context(), p, env, &out, &log); err != nil {
		t.Fatalf("Seed: %v\n%s", err, log.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "build: ran onCreateCommand in ") ||
		!strings.HasPrefix(lines[1], "build: ran updateContentCommand in ") ||
		!strings.HasPrefix(lines[2], "build: moved /workspace to /qory/seed in ") {
		t.Errorf("printed\n%s", out.String())
	}
	if entries, _ := os.ReadDir(p.Workspace); len(entries) != 0 {
		t.Errorf("the workspace holds %d entries", len(entries))
	}
	created, _ := os.ReadFile(filepath.Join(p.Seed, "created.txt"))
	if got := string(created); got != "image test /workspace/home test-image\n" {
		t.Errorf("onCreateCommand saw %q", got)
	}
	updated, _ := os.ReadFile(filepath.Join(p.Seed, "updated.txt"))
	if got := string(updated); got != p.Workspace+"\nworkspace\n" {
		t.Errorf("updateContentCommand saw %q", got)
	}
	for _, name := range []string{"README.md", ".devcontainer/devcontainer.json", "cache"} {
		if _, err := os.Stat(filepath.Join(p.Seed, name)); err != nil {
			t.Errorf("the seed lacks %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(p.Seed, "post-created.txt")); err == nil {
		t.Error("postCreateCommand ran")
	}
}

// TestSeedNamesAFailedCommand is a command that fails: named, never its text, and the
// tree is not moved. The cause is commands_failed, and the step exits 4.
func TestSeedNamesAFailedCommand(t *testing.T) {
	p := seedPaths(t, `{"image": "alpine", "onCreateCommand": "true", "updateContentCommand": {"deps": "exit 3", "lint": "true"}}`)
	var out bytes.Buffer
	err := prebuild.Seed(t.Context(), p, []string{"PATH=" + os.Getenv("PATH")}, &out, &bytes.Buffer{})
	if err == nil || err.Error() != "updateContentCommand's command deps exited with status 3" {
		t.Fatalf("Seed: %v", err)
	}
	if prebuild.CauseOf(err) != prebuild.CauseCommandsFailed || prebuild.SeedStatus(err) != 4 {
		t.Errorf("the cause is %q, the status %d", prebuild.CauseOf(err), prebuild.SeedStatus(err))
	}
	if _, err := os.Stat(filepath.Join(p.Workspace, "README.md")); err != nil {
		t.Error("the tree was moved")
	}
}

// TestSeedSaysWhatIsNotSet is a configuration with no commands: a line for each, and
// the tree moved.
func TestSeedSaysWhatIsNotSet(t *testing.T) {
	p := seedPaths(t, `{"image": "alpine"}`)
	var out bytes.Buffer
	if err := prebuild.Seed(t.Context(), p, nil, &out, &bytes.Buffer{}); err != nil {
		t.Fatalf("Seed: %v", err)
	}
	want := "build: onCreateCommand is not set; nothing to run\nbuild: updateContentCommand is not set; nothing to run\n"
	if !strings.HasPrefix(out.String(), want) {
		t.Errorf("printed\n%s", out.String())
	}
}

// TestSeedRefusesWhatIsInTheWay is something at the hooks' path, a seed folder that
// holds files, a variable of the host, a workspace with no configuration and a proxy file
// that does not read: each refused before a command runs. A refusal of the image, the
// tree or the configuration has the cause config_refused, and the step exits 3; the seed
// folder and the proxy file are qory's side, platform_failed, and the step exits 1.
func TestSeedRefusesWhatIsInTheWay(t *testing.T) {
	cases := []struct {
		name   string
		config string
		setup  func(t *testing.T, p prebuild.SeedPaths)
		want   string
		// platform is a failure of qory's side.
		platform bool
	}{
		{name: "hooks", setup: func(t *testing.T, p prebuild.SeedPaths) {
			if err := os.Symlink("/tmp", p.Hooks); err != nil {
				t.Fatal(err)
			}
		}, want: "the image has something at /qory/hooks, where a run mounts its hook socket's folder; nothing may be there"},
		{name: "seed", setup: func(t *testing.T, p prebuild.SeedPaths) {
			if err := os.WriteFile(filepath.Join(p.Seed, "x"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}, want: "/qory/seed is not an empty folder; the seed step stores the tree there", platform: true},
		{name: "no configuration", setup: func(t *testing.T, p prebuild.SeedPaths) {
			if err := os.Remove(filepath.Join(p.Workspace, ".devcontainer", "devcontainer.json")); err != nil {
				t.Fatal(err)
			}
		}, want: "/workspace holds no development container configuration"},
		{name: "proxy file", setup: func(t *testing.T, p prebuild.SeedPaths) {
			if err := os.WriteFile(filepath.Join(p.Proxy, prebuild.ProxyFile), []byte("not a variable\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, want: "check the run's proxy in /qory/proxy: it does not read as lines of NAME=value, and the commands do not run without it", platform: true},
		{name: "host variable", config: `{"image": "alpine", "containerEnv": {"A": "${localEnv:HOME}"}, "onCreateCommand": "touch ran"}`,
			want: "containerEnv.A uses ${localEnv:…}, a value of the host; no value of the host reaches the container"},
		{name: "id", config: `{"image": "alpine", "onCreateCommand": "echo ${devcontainerId} > ran"}`, want: "onCreateCommand uses ${devcontainerId}, which is given no value here"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			config := c.config
			if config == "" {
				config = `{"image": "alpine", "onCreateCommand": "touch ran"}`
			}
			p := seedPaths(t, config)
			if c.setup != nil {
				c.setup(t, p)
			}
			err := prebuild.Seed(t.Context(), p, []string{"PATH=" + os.Getenv("PATH")}, &bytes.Buffer{}, &bytes.Buffer{})
			if err == nil || err.Error() != c.want {
				t.Fatalf("Seed: %v, want %q", err, c.want)
			}
			cause, status := prebuild.CauseConfigRefused, 3
			if c.platform {
				cause, status = prebuild.CausePlatformFailed, 1
			}
			if prebuild.CauseOf(err) != cause || prebuild.SeedStatus(err) != status {
				t.Errorf("the cause is %q, the status %d, want %q and %d", prebuild.CauseOf(err), prebuild.SeedStatus(err), cause, status)
			}
			if _, err := os.Stat(filepath.Join(p.Workspace, "ran")); err == nil {
				t.Error("the command ran")
			}
		})
	}
}

// TestSeedRefusesSystemSettings is anything at a system_config folder of any runtime of
// the list, each runtime's settings there applying over a user's: in the image, before
// the commands run, or made by a command, after. The line names the folder and the
// runtime.
func TestSeedRefusesSystemSettings(t *testing.T) {
	kinds := map[string]func(t *testing.T, path string){
		"a folder": func(t *testing.T, path string) {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"a file": func(t *testing.T, path string) {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"a link that leads nowhere": func(t *testing.T, path string) {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("/nowhere", path); err != nil {
				t.Fatal(err)
			}
		},
	}
	for _, at := range []struct{ runtime, title string }{{"claude", "Claude Code"}, {"gemini", "Gemini CLI"}} {
		for name, mk := range kinds {
			t.Run(at.runtime+" "+name, func(t *testing.T) {
				p := seedPaths(t, `{"image": "alpine", "onCreateCommand": "touch ran"}`)
				folders := systemConfigOf(t, p, at.runtime)
				dir := folders[len(folders)-1]
				mk(t, dir)
				err := prebuild.Seed(t.Context(), p, []string{"PATH=" + os.Getenv("PATH")}, &bytes.Buffer{}, &bytes.Buffer{})
				want := "the image has something at " + dir + ", where " + at.title + " reads settings that apply over yours; no image is made with anything there"
				if err == nil || err.Error() != want || prebuild.CauseOf(err) != prebuild.CauseConfigRefused {
					t.Fatalf("Seed: %v, cause %q", err, prebuild.CauseOf(err))
				}
				if _, err := os.Stat(filepath.Join(p.Workspace, "ran")); err == nil {
					t.Error("the command ran")
				}
			})
		}
	}
	t.Run("made by a command", func(t *testing.T) {
		p := seedPaths(t, `{"image": "alpine"}`)
		dir := systemConfigOf(t, p, "claude")[0]
		if err := os.WriteFile(filepath.Join(p.Workspace, ".devcontainer", "devcontainer.json"),
			[]byte(`{"image": "alpine", "updateContentCommand": ["mkdir", "-p", "`+dir+`"]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		err := prebuild.Seed(t.Context(), p, []string{"PATH=" + os.Getenv("PATH")}, &bytes.Buffer{}, &bytes.Buffer{})
		want := "the image has something at " + dir + ", where Claude Code reads settings that apply over yours; no image is made with anything there"
		if err == nil || err.Error() != want || prebuild.CauseOf(err) != prebuild.CauseConfigRefused {
			t.Fatalf("Seed: %v, cause %q", err, prebuild.CauseOf(err))
		}
	})
}

// systemConfigOf is the system_config folders of the runtime named name among the
// run's runtimes in p.
func systemConfigOf(t *testing.T, p prebuild.SeedPaths, name string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(p.Proxy, prebuild.RuntimesFile))
	if err != nil {
		t.Fatal(err)
	}
	list, err := runtimelist.Read(b)
	if err != nil {
		t.Fatal(err)
	}
	for _, rt := range list {
		if rt.Name == name {
			return rt.SystemConfig
		}
	}
	t.Fatalf("no runtime %s", name)
	return nil
}

// TestSeedRunsWithTheImagesHome is the commands with HOME as the container has it: a
// command writes ~/x there, and a HOME the wall user cannot write in is a line, and
// the commands run all the same.
func TestSeedRunsWithTheImagesHome(t *testing.T) {
	config := `{"image": "alpine", "onCreateCommand": "echo hi > ~/x || true; touch ran"}`
	t.Run("writable", func(t *testing.T) {
		p := seedPaths(t, config)
		home := t.TempDir()
		var out bytes.Buffer
		if err := prebuild.Seed(t.Context(), p, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}, &out, &bytes.Buffer{}); err != nil {
			t.Fatalf("Seed: %v", err)
		}
		if data, err := os.ReadFile(filepath.Join(home, "x")); err != nil || string(data) != "hi\n" {
			t.Errorf("~/x is %q, %v", data, err)
		}
		if strings.Contains(out.String(), "HOME") {
			t.Errorf("printed\n%s", out.String())
		}
		if entries, _ := os.ReadDir(home); len(entries) != 1 {
			t.Errorf("HOME holds %d entries", len(entries))
		}
	})
	t.Run("not writable", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root writes in any folder")
		}
		p := seedPaths(t, config)
		home := t.TempDir()
		if err := os.Chmod(home, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(home, 0o700) })
		var out bytes.Buffer
		if err := prebuild.Seed(t.Context(), p, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}, &out, &bytes.Buffer{}); err != nil {
			t.Fatalf("Seed: %v", err)
		}
		want := "build: HOME, " + home + ", is not a folder the wall user writes in; the commands run with it all the same\n"
		if !strings.HasPrefix(out.String(), want) {
			t.Errorf("printed\n%s\nwant first\n%s", out.String(), want)
		}
		if _, err := os.Stat(filepath.Join(p.Seed, "ran")); err != nil {
			t.Error("the command did not run")
		}
	})
}

// TestSeedRunsWithTheConfigurationsHome is a HOME containerEnv or remoteEnv sets, the
// last one: the commands run with it, and it is the HOME checked for writing.
func TestSeedRunsWithTheConfigurationsHome(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes in any folder")
	}
	locked := t.TempDir()
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	open := t.TempDir()
	t.Run("remoteEnv's, not writable", func(t *testing.T) {
		p := seedPaths(t, `{"image": "alpine", "containerEnv": {"HOME": "`+open+`"}, "remoteEnv": {"HOME": "`+locked+`"}, "onCreateCommand": "echo $HOME > home.txt"}`)
		var out bytes.Buffer
		if err := prebuild.Seed(t.Context(), p, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + open}, &out, &bytes.Buffer{}); err != nil {
			t.Fatalf("Seed: %v", err)
		}
		want := "build: HOME, " + locked + ", is not a folder the wall user writes in; the commands run with it all the same\n"
		if !strings.HasPrefix(out.String(), want) {
			t.Errorf("printed\n%s", out.String())
		}
		if data, _ := os.ReadFile(filepath.Join(p.Seed, "home.txt")); string(data) != locked+"\n" {
			t.Errorf("the command ran with HOME %q", data)
		}
	})
	t.Run("containerEnv's, writable, over the image's", func(t *testing.T) {
		p := seedPaths(t, `{"image": "alpine", "containerEnv": {"HOME": "`+open+`"}, "onCreateCommand": "echo $HOME > home.txt"}`)
		var out bytes.Buffer
		if err := prebuild.Seed(t.Context(), p, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + locked}, &out, &bytes.Buffer{}); err != nil {
			t.Fatalf("Seed: %v", err)
		}
		if strings.Contains(out.String(), "HOME") {
			t.Errorf("printed\n%s", out.String())
		}
		if data, _ := os.ReadFile(filepath.Join(p.Seed, "home.txt")); string(data) != open+"\n" {
			t.Errorf("the command ran with HOME %q", data)
		}
	})
}

// TestSeedRefusesAHomeInTheTree is a HOME in the workspace or the seed folder, from the
// image or the configuration, or a relative one: refused before a command runs.
func TestSeedRefusesAHomeInTheTree(t *testing.T) {
	cases := []struct {
		name  string
		home  func(p prebuild.SeedPaths) string
		where string
	}{
		{name: "the image's, in the workspace", home: func(p prebuild.SeedPaths) string { return p.Workspace + "/.cache" }, where: "image"},
		{name: "the image's, the workspace", home: func(p prebuild.SeedPaths) string { return p.Workspace + "/" }, where: "image"},
		{name: "containerEnv's, the seed", home: func(p prebuild.SeedPaths) string { return p.Seed }, where: "containerEnv"},
		{name: "remoteEnv's, in the seed", home: func(p prebuild.SeedPaths) string { return p.Seed + "/../seed/home" }, where: "remoteEnv"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := seedPaths(t, `{"image": "alpine"}`)
			home := c.home(p)
			env := []string{"PATH=" + os.Getenv("PATH")}
			config := `{"image": "alpine", "onCreateCommand": "touch ran"}`
			switch c.where {
			case "image":
				env = append(env, "HOME="+home)
			default:
				config = `{"image": "alpine", "` + c.where + `": {"HOME": "` + home + `"}, "onCreateCommand": "touch ran"}`
			}
			if err := os.WriteFile(filepath.Join(p.Workspace, ".devcontainer", "devcontainer.json"), []byte(config), 0o644); err != nil {
				t.Fatal(err)
			}
			err := prebuild.Seed(t.Context(), p, env, &bytes.Buffer{}, &bytes.Buffer{})
			want := "HOME, " + home + ", is in /workspace or /qory/seed, whose files the image keeps as the repository's tree; the commands do not run with it"
			if err == nil || err.Error() != want || prebuild.CauseOf(err) != prebuild.CauseConfigRefused {
				t.Fatalf("Seed: %v, cause %q, want %q", err, prebuild.CauseOf(err), want)
			}
			if _, err := os.Stat(filepath.Join(p.Workspace, "ran")); err == nil {
				t.Error("the command ran")
			}
		})
	}
}

// TestSeedRefusesASeedFolderACommandWroteIn is a command that writes in the seed folder:
// refused after the commands, before the tree moves, as the configuration's.
func TestSeedRefusesASeedFolderACommandWroteIn(t *testing.T) {
	p := seedPaths(t, `{"image": "alpine"}`)
	if err := os.WriteFile(filepath.Join(p.Workspace, ".devcontainer", "devcontainer.json"),
		[]byte(`{"image": "alpine", "onCreateCommand": ["mkdir", "`+filepath.Join(p.Seed, "cache")+`"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	err := prebuild.Seed(t.Context(), p, []string{"PATH=" + os.Getenv("PATH")}, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || err.Error() != "/qory/seed is not an empty folder; the seed step stores the tree there" || prebuild.SeedStatus(err) != 3 {
		t.Fatalf("Seed: %v, status %d", err, prebuild.SeedStatus(err))
	}
	if _, err := os.Stat(filepath.Join(p.Workspace, "README.md")); err != nil {
		t.Error("the tree was moved")
	}
}

// TestSeedRefusesHooksACommandMade is a command that puts something at /qory/hooks:
// refused after the commands, as /etc/claude-code is.
func TestSeedRefusesHooksACommandMade(t *testing.T) {
	p := seedPaths(t, `{"image": "alpine"}`)
	if err := os.WriteFile(filepath.Join(p.Workspace, ".devcontainer", "devcontainer.json"),
		[]byte(`{"image": "alpine", "onCreateCommand": ["mkdir", "`+p.Hooks+`"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	err := prebuild.Seed(t.Context(), p, []string{"PATH=" + os.Getenv("PATH")}, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || err.Error() != "the image has something at /qory/hooks, where a run mounts its hook socket's folder; nothing may be there" || prebuild.CauseOf(err) != prebuild.CauseConfigRefused {
		t.Fatalf("Seed: %v, cause %q", err, prebuild.CauseOf(err))
	}
}

// TestSeedRefusesARelativeHome is a HOME that is not an absolute path, from the image
// or the configuration: refused, as what it is, before a command runs.
func TestSeedRefusesARelativeHome(t *testing.T) {
	for _, c := range []struct{ home, where string }{{"..", "image"}, {"home", "image"}, {"..", "remoteEnv"}, {"./cache", "containerEnv"}} {
		t.Run(c.where+" "+c.home, func(t *testing.T) {
			p := seedPaths(t, `{"image": "alpine"}`)
			env := []string{"PATH=" + os.Getenv("PATH")}
			config := `{"image": "alpine", "onCreateCommand": "touch ran"}`
			if c.where == "image" {
				env = append(env, "HOME="+c.home)
			} else {
				config = `{"image": "alpine", "` + c.where + `": {"HOME": "` + c.home + `"}, "onCreateCommand": "touch ran"}`
			}
			if err := os.WriteFile(filepath.Join(p.Workspace, ".devcontainer", "devcontainer.json"), []byte(config), 0o644); err != nil {
				t.Fatal(err)
			}
			err := prebuild.Seed(t.Context(), p, env, &bytes.Buffer{}, &bytes.Buffer{})
			want := "HOME, " + c.home + ", is not an absolute path; the commands do not run with it"
			if err == nil || err.Error() != want {
				t.Fatalf("Seed: %v, want %q", err, want)
			}
			if prebuild.CauseOf(err) != prebuild.CauseConfigRefused || prebuild.SeedStatus(err) != 3 {
				t.Errorf("the cause is %q, the status %d", prebuild.CauseOf(err), prebuild.SeedStatus(err))
			}
			if _, err := os.Stat(filepath.Join(p.Workspace, "ran")); err == nil {
				t.Error("the command ran")
			}
		})
	}
}

// TestSeedRunsTheCommandsThroughTheRunsProxy is a build behind a wall: the commands get
// the variables of the proxy's file in the folder bound at the proxy's path, the proxy's
// and the harness modules', and the configuration's values win over them. A file that
// is a link, too large or has a line of another form stops the seed before any command
// runs.
func TestSeedRunsTheCommandsThroughTheRunsProxy(t *testing.T) {
	config := `{"image": "alpine", "containerEnv": {"NO_PROXY": "shop.example.com", "npm_config_store_dir": "/cache/store"}, "onCreateCommand": "echo \"$HTTPS_PROXY $https_proxy $NO_PROXY $SSL_CERT_FILE $pnpm_config_store_dir $npm_config_store_dir\" > created.txt"}`
	p := seedPaths(t, config)
	p.Proxy = filepath.Join(filepath.Dir(p.Seed), "proxy")
	if err := os.MkdirAll(p.Proxy, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "pnpm_config_store_dir=/tmp/pnpm-store\nnpm_config_store_dir=/tmp/pnpm-store\nHTTPS_PROXY=http://172.30.0.1:3128\nhttps_proxy=http://172.30.0.1:3128\nNO_PROXY=localhost\nSSL_CERT_FILE=/qory/proxy/ca.pem\n"
	if err := os.WriteFile(filepath.Join(p.Proxy, prebuild.ProxyFile), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, log bytes.Buffer
	if err := prebuild.Seed(t.Context(), p, []string{"PATH=" + os.Getenv("PATH")}, &out, &log); err != nil {
		t.Fatalf("Seed: %v\n%s", err, log.String())
	}
	created, _ := os.ReadFile(filepath.Join(p.Seed, "created.txt"))
	if got := string(created); got != "http://172.30.0.1:3128 http://172.30.0.1:3128 shop.example.com /qory/proxy/ca.pem /tmp/pnpm-store /cache/store\n" {
		t.Errorf("onCreateCommand saw %q", got)
	}
	const want = "check the run's proxy in /qory/proxy: it does not read as lines of NAME=value, and the commands do not run without it"
	for name, write := range map[string]func(string) error{
		"a line of another form": func(f string) error { return os.WriteFile(f, []byte("HTTPS_PROXY=x\nexport A=b\n"), 0o644) },
		"too large":              func(f string) error { return os.WriteFile(f, bytes.Repeat([]byte("A=b\n"), 1<<14+1), 0o644) },
		"a link": func(f string) error {
			real := filepath.Join(t.TempDir(), "env")
			if err := os.WriteFile(real, []byte("A=b\n"), 0o644); err != nil {
				return err
			}
			return os.Symlink(real, f)
		},
	} {
		p := seedPaths(t, `{"image": "alpine", "onCreateCommand": "touch created.txt"}`)
		p.Proxy = filepath.Join(filepath.Dir(p.Seed), "proxy")
		if err := os.MkdirAll(p.Proxy, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := write(filepath.Join(p.Proxy, prebuild.ProxyFile)); err != nil {
			t.Fatal(err)
		}
		err := prebuild.Seed(t.Context(), p, []string{"PATH=" + os.Getenv("PATH")}, &bytes.Buffer{}, &bytes.Buffer{})
		if err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
		if _, err := os.Stat(filepath.Join(p.Workspace, "created.txt")); err == nil {
			t.Errorf("%s: a command ran", name)
		}
	}
}
