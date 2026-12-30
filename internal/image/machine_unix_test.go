//go:build unix

package image_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/machinestep"
)

const (
	machineCode = "qecr_00000000000000000000000001.AAAAAAAAAAAAAAAAAAAAAA"
	machineData = `{"version":1,"run_code":"` + machineCode + `","gateway":{"url":"https://gateway.example:8443","address":"192.0.2.7"},"max_lifetime_minutes":60}`
)

// machineFakes are the programs that images/machine/qory-machine-start runs and that a
// test cannot: those that need root, Docker or a run. Each ends when the script does.
var machineFakes = map[string]string{
	"chown":   `echo "$@" >>"$QORY_MACHINE_ROOT/chowned"`,
	"df":      `printf 'Used Avail\n%s\n' "$(cat "$QORY_MACHINE_ROOT/df")"`,
	"install": `echo "$@" >"$QORY_MACHINE_ROOT/installed"; while [ $# -gt 2 ]; do shift; done; cat "$1" >"$2"`,
	"setpriv": `while [ "$1" != -- ]; do echo "$1" >>"$QORY_MACHINE_ROOT/setpriv"; shift; done; shift; exec "$@"`,
	// A minute takes 10 ms when FAKE_FAST is set, and has no end otherwise.
	"sleep": `[ "$1" = 60 ] || exec /bin/sleep "$1"
[ -z "$FAKE_FAST" ] || exec /bin/sleep 0.01
while kill -0 $PPID 2>/dev/null; do /bin/sleep 0.05; done`,
	"dockerd": `cat "$QORY_MACHINE_ROOT/etc/docker/daemon.json"
[ "$FAKE_DOCKER" != fails ] || exit 1
touch "$QORY_MACHINE_ROOT/docker-is-up"
while kill -0 $PPID 2>/dev/null; do /bin/sleep 0.05; done`,
	"docker": `case $1 in
version) [ -e "$QORY_MACHINE_ROOT/docker-is-up" ] ;;
load)
	echo "$@" >"$QORY_MACHINE_ROOT/loading"
	[ "$FAKE_DOCKER" != load-fails ] || { echo "no space left on device"; exit 1; }
	[ "$FAKE_DOCKER" != load-hangs ] || while kill -0 $PPID 2>/dev/null; do /bin/sleep 0.05; done ;;
info) echo "$FAKE_CPUS" ;;
esac`,
	// The image's yq gives a YAML file to jq. A test that needs an answer writes
	// forager.yaml as JSON, which is YAML too.
	"yq": `exec jq "$@"`,
	"qory": `folder=$(pwd -P)
cd "$QORY_MACHINE_ROOT"
echo "$folder" >qory-folder
echo "$@" >qory-args
echo "$HOME" >qory-home
cat run/qory-machine/run-code >qory-code
ls -ld run/qory-machine run/qory-machine/run-code | cut -c1-10 >qory-code-modes
eval "echo 'a status line' >&$QORY_STATUS_FD"
echo "the agent's output"
trap '/bin/sleep 0.3; touch pushed; exit 7' TERM
[ "$FAKE_QORY" != oom ] || echo "oom_kill 1" >sys/fs/cgroup/memory.events
touch qory-runs
while [ "$FAKE_QORY" = waits ] && kill -0 $PPID 2>/dev/null; do /bin/sleep 0.05; done
exit 3`,
}

// machine is a folder that the script takes as the root of the file system.
type machine struct {
	t    *testing.T
	root string
	env  []string
	cert []byte
	key  []byte
}

// newMachine makes the folders and files of the image, the input that every start has,
// and the fakes. It skips where the script's bash, jq or openssl is missing.
func newMachine(t *testing.T, env ...string) *machine {
	t.Helper()
	path := t.TempDir()
	for name, body := range machineFakes {
		if err := os.WriteFile(filepath.Join(path, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"bash", "jq", "openssl"} {
		found, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("Install %s to test the start script of images/machine.", name)
		}
		path += ":" + filepath.Dir(found)
	}
	if exec.Command("bash", "-c", "((BASH_VERSINFO[0] >= 5))").Run() != nil {
		t.Skip("Install bash 5 to test the start script of images/machine.")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "gateway.example"}, NotAfter: time.Now().Add(time.Hour)}
	cert, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	m := &machine{
		t: t, root: t.TempDir(),
		cert: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert}),
		key:  pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}),
	}
	m.env = append([]string{"PATH=" + path + ":/usr/bin:/bin", "QORY_MACHINE_ROOT=" + m.root}, env...)
	m.write("run/qory-machine-start/start-data", machineData)
	m.write("run/qory-machine-start/forager.yaml", "machine: test\n")
	m.write("etc/ssl/certs/ca-certificates.crt", "the system's list\n")
	m.write("etc/hosts", "127.0.0.1 localhost\n")
	m.write("df", "1000 9000")
	m.write("proc/meminfo", "MemTotal: 16777216 kB\nMemAvailable: 8388608 kB\n")
	m.write("sys/fs/cgroup/memory.max", "4294967296\n")
	m.write("sys/fs/cgroup/memory.current", "1073741824\n")
	m.write("sys/fs/cgroup/memory.peak", "2147483648\n")
	m.write("sys/fs/cgroup/memory.stat", "anon 5\ninactive_file 536870912\n")
	m.write("sys/fs/cgroup/memory.events", "oom 0\noom_kill 0\n")
	for _, dir := range []string{"etc/qory", "etc/docker", "home/qory/.config/qory"} {
		if err := os.MkdirAll(filepath.Join(m.root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func (m *machine) write(name, content string) {
	m.t.Helper()
	path := filepath.Join(m.root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) read(name string) string {
	m.t.Helper()
	b, err := os.ReadFile(filepath.Join(m.root, name))
	if err != nil {
		m.t.Fatal(err)
	}
	return string(b)
}

func (m *machine) has(name string) bool {
	_, err := os.Stat(filepath.Join(m.root, name))
	return err == nil
}

// machineLimit is the most a start may take. The script leads a process group, so at the
// limit it and every program it started are killed by its process id.
const machineLimit = time.Minute

// run runs the script and returns its exit status and its log, without the times of the
// stage lines. With stopAt, it sends the script SIGTERM once that file is there. The run
// code's file is gone after every start, and the log contains no secret.
func (m *machine) run(stopAt string) (int, string) {
	m.t.Helper()
	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithTimeout(m.t.Context(), machineLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", filepath.Join("..", "..", "images", "machine", "qory-machine-start"))
	cmd.Env, cmd.Stdout, cmd.Stderr = m.env, &stdout, &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		m.t.Fatal(err)
	}
	if stopAt != "" {
		for !m.has(stopAt) && ctx.Err() == nil {
			time.Sleep(10 * time.Millisecond)
		}
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil && ctx.Err() == nil {
			m.t.Fatal(err)
		}
	}
	err := cmd.Wait()
	if ctx.Err() != nil {
		m.t.Fatalf("the script did not end in %s; the log is\n%s", machineLimit, &stderr)
	}
	if exit := (*exec.ExitError)(nil); err != nil && !errors.As(err, &exit) {
		m.t.Fatal(err)
	}
	if stdout.Len() != 0 {
		m.t.Errorf("stdout is %q, want nothing", &stdout)
	}
	var lines []string
	for line := range strings.Lines(stderr.String()) {
		if rest, ok := strings.CutPrefix(line, "qory-machine-start: "); ok {
			_, line, _ = strings.Cut(rest, " ")
		}
		lines = append(lines, line)
	}
	log := strings.Join(lines, "")
	if m.has("run/qory-machine/run-code") {
		m.t.Error("the run code's file is there after the end")
	}
	secrets := []string{machineCode, "agent's output"}
	if m.has("etc/qory/engine-proxy.json") {
		secrets = append(secrets, m.password())
	}
	for _, secret := range secrets {
		if strings.Contains(log, secret) {
			m.t.Errorf("the log contains %q:\n%s", secret, log)
		}
	}
	return cmd.ProcessState.ExitCode(), log
}

func (m *machine) password() string {
	m.t.Helper()
	var proxy struct {
		Version           int
		Address, Password string
	}
	if err := json.Unmarshal([]byte(m.read("etc/qory/engine-proxy.json")), &proxy); err != nil {
		m.t.Fatal(err)
	}
	if proxy.Version != 1 || proxy.Address != "127.0.0.1:3129" || len(proxy.Password) != 43 {
		m.t.Errorf("engine-proxy.json is %+v", proxy)
	}
	return proxy.Password
}

const machineUsage = "qory-machine-usage memory_peak_mib=2048 mem_available_min_mib=3584 oom_kill=0 disk_used_mib=1000 disk_free_mib=9000\n"

func TestMachineStartRunsQory(t *testing.T) {
	m := newMachine(t)
	// A key in the file stays out of the list that every user reads.
	m.write("run/qory-machine-start/gateway-ca.pem", string(m.key)+string(m.cert))
	m.write("run/qory-machine-start/run-code-lines", "registry registry.example\napiary https://apiary.example\n")
	m.write("run/qory-machine-start/daemon.json", `{"bip": "10.9.0.1/16", "proxies": {"no-proxy": "x"}}`)
	root, err := filepath.EvalSymlinks(m.root)
	if err != nil {
		t.Fatal(err)
	}
	status, log := m.run("")
	if status != 3 {
		t.Errorf("the exit status is %d, want qory's, 3", status)
	}
	// The first usage line comes from the background, so its place is not fixed.
	want := "start data read\nDocker started\nimages loaded\nqory run started\na status line\n" +
		"Read the lines of qory run above for the cause. It ended with exit status 3.\n"
	if got := strings.Replace(log, machineUsage, "", 1); got != want || got == log {
		t.Errorf("the log is\n%s\nwant the usage line and\n%s", log, want)
	}
	for name, want := range map[string]string{
		"qory-args": "run --run-code-file " + m.root + "/run/qory-machine/run-code --machine-steps-file " +
			m.root + "/var/lib/qory-machine/steps.jsonl --gateway https://gateway.example:8443\n",
		"qory-home":       m.root + "/home/qory\n",
		"qory-code":       machineCode + "\nregistry registry.example\napiary https://apiary.example\n",
		"qory-folder":     root + "/var/lib/qory-machine/work\n",
		"qory-code-modes": "drwx------\n-rw-------\n",
		"chowned": "qory " + m.root + "/etc/qory/engine-proxy.json\nqory " + m.root + "/run/qory-machine/run-code " +
			m.root + "/run/qory-machine " + m.root + "/var/lib/qory-machine/work\n",
		"installed":                           "-m 0600 -o qory -g qory " + m.root + "/run/qory-machine-start/forager.yaml " + m.root + "/home/qory/.config/qory/forager.yaml\n",
		"setpriv":                             "--reuid=qory\n--regid=qory\n--init-groups\n",
		"loading":                             "load --input " + m.root + "/usr/local/share/qory-machine/images.tar\n",
		"etc/hosts":                           "127.0.0.1 localhost\n192.0.2.7 gateway.example\n",
		"home/qory/.config/qory/forager.yaml": "machine: test\n",
		"var/lib/qory-machine/qory-run.log":   "the agent's output\n",
	} {
		if got := m.read(name); got != want {
			t.Errorf("%s is\n%s\nwant\n%s", name, got, want)
		}
	}
	for name, want := range map[string]os.FileMode{
		"etc/qory/engine-proxy.json":        0o400,
		"etc/docker/daemon.json":            0o600,
		"var/lib/qory-machine":              0o755 | os.ModeDir,
		"var/lib/qory-machine/work":         0o700 | os.ModeDir,
		"var/lib/qory-machine/steps.jsonl":  0o644,
		"var/lib/qory-machine/qory-run.log": 0o600,
		"var/lib/qory-machine/dockerd.log":  0o600,
	} {
		info, err := os.Stat(filepath.Join(m.root, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != want {
			t.Errorf("the mode of %s is %v, want %v", name, info.Mode(), want)
		}
	}
	authorities := m.read("etc/ssl/certs/ca-certificates.crt")
	if !strings.HasPrefix(authorities, "the system's list\n") || !strings.Contains(authorities, string(m.cert)) || strings.Contains(authorities, "PRIVATE") {
		t.Errorf("the list of certificates is\n%s", authorities)
	}
	var docker struct {
		Bip     string
		Proxies map[string]string
	}
	if err := json.Unmarshal([]byte(m.read("etc/docker/daemon.json")), &docker); err != nil {
		t.Fatal(err)
	}
	proxy := "http://qory:" + m.password() + "@127.0.0.1:3129"
	if docker.Bip != "10.9.0.1/16" || docker.Proxies["http-proxy"] != proxy || docker.Proxies["https-proxy"] != proxy || docker.Proxies["no-proxy"] != "localhost,127.0.0.1" {
		t.Errorf("daemon.json is %+v", docker)
	}
	steps, _, _, err := machinestep.Lines(filepath.Join(m.root, "var/lib/qory-machine/steps.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, step := range steps {
		name, _, _ := strings.Cut(step, "  ")
		names = append(names, name)
	}
	if got := strings.Join(names, ", "); got != "read start data, start Docker, load images, write run code" {
		t.Errorf("the steps are %s", got)
	}
}

func TestMachineStartWithoutOptionalFiles(t *testing.T) {
	m := newMachine(t)
	if status, log := m.run(""); status != 3 {
		t.Fatalf("the exit status is %d, want qory's, 3:\n%s", status, log)
	}
	if got := m.read("etc/ssl/certs/ca-certificates.crt"); got != "the system's list\n" {
		t.Errorf("the list of certificates is\n%s", got)
	}
	if got := m.read("qory-code"); got != machineCode {
		t.Errorf("the run code's file is\n%s", got)
	}
}

func TestMachineStartStops(t *testing.T) {
	const outside = "This machine was stopped from outside.\n"
	for _, test := range []struct {
		name   string
		env    []string
		stopAt string
		status int
		pushed bool
		line   string
	}{
		{"while qory runs", []string{"FAKE_QORY=waits"}, "qory-runs", 7, true, "a status line\n" + outside},
		{"during the load", []string{"FAKE_DOCKER=load-hangs"}, "loading", 143, false, "Docker started\n" + outside},
		{"at the time limit", []string{"FAKE_QORY=waits", "FAKE_FAST=1"}, "", 7, true, "a status line\nThis machine reached its time limit of 120 minutes, so the run stops.\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			m := newMachine(t, test.env...)
			m.write("run/qory-machine-start/start-data", strings.Replace(machineData, ":60}", ":120}", 1))
			status, log := m.run(test.stopAt)
			// The line is the last one, so the log does not also ask for a look at qory's lines.
			if status != test.status || m.has("pushed") != test.pushed || !strings.HasSuffix(strings.Replace(log, machineUsage, "", 1), test.line) {
				t.Errorf("the exit status is %d, want %d; qory ended its work: %v, want %v; the log is\n%s\nwant at its end\n%s", status, test.status, m.has("pushed"), test.pushed, log, test.line)
			}
		})
	}
}

func TestMachineStartShowsAChangedFigure(t *testing.T) {
	m := newMachine(t, "FAKE_QORY=oom")
	_, log := m.run("")
	if !strings.Contains(log, machineUsage) || !strings.HasSuffix(log, strings.Replace(machineUsage, "oom_kill=0", "oom_kill=1", 1)) || strings.Count(log, "qory-machine-usage") != 2 {
		t.Errorf("the log is\n%s", log)
	}
}

func TestMachineStartGivesTheCPULimit(t *testing.T) {
	const walled = `{"wall": {"adapter": "docker"}}`
	for _, test := range []struct {
		name, max, forager, host, procs, want string
	}{
		{"4 CPUs", "400000 100000", walled, "18", "", "4"},
		{"3.5 CPUs", "350000 100000", walled, "18", "", "3.5"},
		{"1.15 CPUs", "115000 100000", walled, "18", "", "1.15"},
		{"a third of a CPU", "33333 100000", walled, "18", "", "0.33"},
		{"no limit", "max 100000", walled, "18", "", ""},
		{"as many as the host", "400000 100000", walled, "4", "", ""},
		{"wall.cpus is set", "400000 100000", `{"wall": {"adapter": "docker", "cpus": "2"}}`, "18", "", ""},
		{"no wall", "400000 100000", `{}`, "18", "", ""},
		{"Docker has no CPU quotas", "400000 100000", walled, "", "", ""},
		{"processes in the machine's group", "400000 100000", walled, "18", "1\n", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			m := newMachine(t, "FAKE_CPUS="+test.host)
			m.write("sys/fs/cgroup/cpu.max", test.max+"\n")
			m.write("sys/fs/cgroup/cgroup.procs", test.procs)
			m.write("run/qory-machine-start/forager.yaml", test.forager)
			if status, log := m.run(""); status != 3 {
				t.Fatalf("the exit status is %d, want qory's, 3:\n%s", status, log)
			}
			_, got, _ := strings.Cut(strings.TrimSpace(m.read("qory-args")), " --cpus ")
			if got != test.want {
				t.Errorf("qory run got the CPU limit %q, want %q", got, test.want)
			}
		})
	}
}

func TestMachineStartLimitsDockersMemory(t *testing.T) {
	const failed = "A command that uses all of this machine's memory can end the run: setting a memory limit for Docker's containers failed.\n"
	// Root writes to a file of any mode, so there the group counts as writable.
	readOnly := func(m *machine) {
		if os.Geteuid() == 0 {
			m.t.Skip("root can write to every file")
		}
		if err := os.Chmod(filepath.Join(m.root, "sys/fs/cgroup/cgroup.subtree_control"), 0o444); err != nil {
			m.t.Fatal(err)
		}
	}
	for _, test := range []struct {
		name, max string
		change    func(*machine)
		want      string
		line      bool
	}{
		{"8 GiB", "8589934592", nil, "7516192768", false},
		{"2 GiB", "2147483648", nil, "1610612736", false},
		{"under 2 GiB", "2147479552", nil, "", false},
		{"no limit", "max", nil, "", false},
		{"a read-only group", "8589934592", readOnly, "", false},
		{"a cgroup-parent", "8589934592", func(m *machine) {
			m.write("run/qory-machine-start/daemon.json", `{"cgroup-parent": "/mine"}`)
		}, "", false},
		{"a process in the machine's group", "8589934592", func(m *machine) { m.write("sys/fs/cgroup/cgroup.procs", "4242\n") }, "7516192768", false},
		{"no list of processes", "8589934592", func(m *machine) {
			if err := os.Remove(filepath.Join(m.root, "sys/fs/cgroup/cgroup.procs")); err != nil {
				m.t.Fatal(err)
			}
		}, "7516192768", false},
		{"no group for Docker", "8589934592", func(m *machine) { m.write("sys/fs/cgroup/docker", "") }, "", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			m := newMachine(t)
			m.write("sys/fs/cgroup/memory.max", test.max+"\n")
			m.write("sys/fs/cgroup/cgroup.procs", "")
			m.write("sys/fs/cgroup/cgroup.subtree_control", "")
			if test.change != nil {
				test.change(m)
			}
			status, log := m.run("")
			if status != 3 || strings.Contains(log, failed) != test.line {
				t.Errorf("the exit status is %d, want 3; the log is\n%s\nwant the line about the limit: %v", status, log, test.line)
			}
			got := ""
			if m.has("sys/fs/cgroup/docker/memory.max") {
				got = strings.TrimSpace(m.read("sys/fs/cgroup/docker/memory.max"))
			}
			if got != test.want {
				t.Errorf("the limit is %q, want %q", got, test.want)
			}
			if m.has("sys/fs/cgroup/cgroup.procs") {
				if pids := m.read("sys/fs/cgroup/cgroup.procs"); pids != "" && (!m.has("sys/fs/cgroup/init.scope/cgroup.procs") || m.read("sys/fs/cgroup/init.scope/cgroup.procs") != pids) {
					t.Errorf("the process %s did not move to init.scope", strings.TrimSpace(pids))
				}
			}
			if want := map[bool]string{true: "+memory\n"}[test.want != "" || test.line]; m.read("sys/fs/cgroup/cgroup.subtree_control") != want {
				t.Errorf("cgroup.subtree_control is %q, want %q", m.read("sys/fs/cgroup/cgroup.subtree_control"), want)
			}
		})
	}
}

func TestMachineStartCountsMemoryAgainstDockersLimit(t *testing.T) {
	m := newMachine(t)
	m.write("sys/fs/cgroup/docker/memory.max", "2147483648\n")
	m.write("sys/fs/cgroup/docker/memory.current", "1073741824\n")
	m.write("sys/fs/cgroup/docker/memory.stat", "anon 5\ninactive_file 536870912\n")
	if _, log := m.run(""); !strings.Contains(log, strings.Replace(machineUsage, "=3584", "=1536", 1)) {
		t.Errorf("the log is\n%s", log)
	}
}

func TestMachineStartFails(t *testing.T) {
	data := func(old, new string) func(*machine) {
		return func(m *machine) {
			m.write("run/qory-machine-start/start-data", strings.Replace(machineData, old, new, 1))
		}
	}
	remove := func(name string) func(*machine) {
		return func(m *machine) {
			if err := os.Remove(filepath.Join(m.root, name)); err != nil {
				m.t.Fatal(err)
			}
		}
	}
	const (
		dir     = "ROOT/run/qory-machine-start/"
		correct = " in " + dir + "start-data. It is missing, or this image cannot use its value.\n"
		noData  = "Write the start data to " + dir + "start-data as one JSON object. The file is missing or has another form.\n"
		noCert  = "Write the gateway's certificate to " + dir + "gateway-ca.pem in PEM, or leave the file out. This file is not a certificate.\n"
	)
	for _, test := range []struct {
		name, env string
		change    func(*machine)
		line      string
	}{
		{"no start data", "", remove("run/qory-machine-start/start-data"), noData},
		{"start data is not JSON", "", data("{", "x"), noData},
		{"another version", "", data(`"version":1`, `"version":2`), "Correct version" + correct},
		{"no run code", "", data("qecr_", ""), "Correct run_code" + correct},
		{"a URL with a path", "", data(":8443", ":8443/x"), "Correct gateway.url" + correct},
		{"a second line in the address", "", data("192.0.2.7", `192.0.2.7\n192.0.2.8`), "Correct gateway.address" + correct},
		{"a lifetime that is no number", "", data(":60}", `:"a[$(touch x)]"}`), "Correct max_lifetime_minutes" + correct},
		{"no forager.yaml", "", remove("run/qory-machine-start/forager.yaml"), "Write qory's machine settings to " + dir + "forager.yaml. The file is missing.\n"},
		{"a text as the certificate", "", func(m *machine) { m.write("run/qory-machine-start/gateway-ca.pem", "x\n") }, noCert},
		{"a key as the certificate", "", func(m *machine) { m.write("run/qory-machine-start/gateway-ca.pem", string(m.key)) }, noCert},
		{"Docker's settings are no object", "", func(m *machine) { m.write("run/qory-machine-start/daemon.json", "[]") },
			"Write Docker's settings to " + dir + "daemon.json as one JSON object, or leave the file out. The file is not one.\n"},
		{"Docker stops", "FAKE_DOCKER=fails", func(*machine) {},
			"http://qory:[hidden]@127.0.0.1:3129\",\n    \"no-proxy\": \"localhost,127.0.0.1\"\n  }\n}\nCheck that this container may run Docker. Docker stopped at its start, for the cause in the lines above.\n"},
		{"the load fails", "FAKE_DOCKER=load-fails", func(*machine) {},
			"no space left on device\nCheck the free space of ROOT/var/lib/docker. Loading the agent's images into Docker failed, for the cause in the lines above.\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			m := newMachine(t, test.env)
			test.change(m)
			status, log := m.run("")
			if want := strings.ReplaceAll(test.line, "ROOT", m.root); status != 1 || !strings.Contains(log, want) {
				t.Errorf("the exit status is %d, want 1; the log is\n%s\nwant\n%s", status, log, want)
			}
			if m.has("qory-args") {
				t.Error("qory run started")
			}
		})
	}
}
