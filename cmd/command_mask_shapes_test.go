//go:build unix

package cmd_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qoryai/qory/cmd"
	"github.com/qoryai/qory/internal/foragerdir"
	"github.com/qoryai/qory/internal/secretmask"
)

// lowerShape is a second key shape that forager.yaml adds, with a prefix and an alphabet
// that a starter's --reason can contain, and lowerKey is a key of it.
const (
	lowerShape = "    - {name: acme-code, prefix: acme, any_case: false, blank: false, word_start: true, alphabet: a-z0-9, min: 20, max: 64}\n"
	lowerKey   = "acmea1b2c3d4e5f6g7h8i9j0"
)

// TestRegisterMasksTheAddedKeyShapes is qory run register on a machine whose
// forager.yaml adds a key shape, with an --instance-id that is a key of it: its node line
// prints the key as ***.
func TestRegisterMasksTheAddedKeyShapes(t *testing.T) {
	starterServer(t, "https://gateway.example:8443", maskShapes)
	const id = "0192f0c1-7d4e-7a2b-8c3d-4e5f6a7b8c9d"
	_, stderr, err := runSplit(t, "", "run", "register", "--run-key-fd", newKeyPipe(t).fd(), "--run-id", id, "--instance-id", addedKey)
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	wants(t, stderr, "qory run register: node "+testPool+", instance ***\n")
	lacks(t, stderr, addedKey[3:])
}

// TestEndMasksTheAddedKeyShapes is qory run end on a machine whose forager.yaml adds a
// key shape, with a --reason that is a key of it: its result line prints the key as ***.
func TestEndMasksTheAddedKeyShapes(t *testing.T) {
	starterServer(t, "https://gateway.example:8443", maskShapes+lowerShape)
	const id = "0192f0c1-7d4e-7a2b-8c3d-4e5f6a7b8c9d"
	if _, stderr, err := runSplit(t, "", "run", "register", "--run-key-fd", newKeyPipe(t).fd(), "--run-id", id); err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	_, stderr, err := runSplit(t, "", "run", "end", id, "--outcome", "failed", "--reason", lowerKey)
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	wants(t, stderr, "✓ the server records the run "+id+" as failed: ", "***\n")
	lacks(t, stderr, lowerKey[4:])
}

// TestResendMasksTheAddedKeyShapes is qory run resend of a run this machine registered
// through gateway.server.via, on a machine whose forager.yaml adds a key shape, whose
// wall's container engine fails with a key of it: the key prints as ***.
func TestResendMasksTheAddedKeyShapes(t *testing.T) {
	root := runKeyCheckout(t)
	t.Setenv("QORY_RUN_KEY", "")
	gw := newKeyedGateway(t)
	srv := newFakeServer(t, "")
	via := newViaGateway(t, srv.URL)
	docker := filepath.Join(t.TempDir(), "docker")
	writeFile(t, docker, "#!/bin/sh\necho 'cannot list for "+addedKey+"' >&2\nexit 1\n")
	if err := os.Chmod(docker, 0o755); err != nil {
		t.Fatal(err)
	}
	serverFile(t, srv, via.via()+"wall:\n  adapter: docker\n  image: example.com/agent:1\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n"+maskShapes)
	const id = "0192f0c1-7d4e-7a2b-8c3d-555555555555"
	behindRecord(t, root, id, false)
	if err := foragerdir.Dir(configDir()).WriteRunKey(id, mintRunKey(t, id, gw.url())); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, "run", "resend", id)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "qory run resend: removing what the wall left: ", "cannot list for ***")
	lacks(t, out, addedKey[3:])
}

// TestRunPoolMasksTheAddedKeyShapes is qory run pool on a machine whose forager.yaml adds
// a key shape: the mask list that the pool masks the runs' output with replaces a key of
// it.
func TestRunPoolMasksTheAddedKeyShapes(t *testing.T) {
	m := newPoolMachine(t)
	b, err := os.ReadFile(m.file)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, m.file, string(b)+maskShapes)
	// The pool masks with the process's mask list, which a test before may have left with
	// its masker handed out.
	freshMaskList(t)
	masked := ""
	t.Cleanup(cmd.SetStartPool(func(cmd.PoolStart) error {
		masked = secretmask.Default().Replace("run output " + addedKey)
		return nil
	}))
	if _, stderr, err := runSplit(t, "", "run", "pool"); err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if masked != "run output ***" {
		t.Errorf("the pool's mask list leaves %q", masked)
	}
}

// freshMaskList starts the test with an empty process mask list, as a new qory process
// has, and puts the one before back after it: commands that read forager.yaml only, such
// as qory config, keep the list of the command before in a test.
func freshMaskList(t *testing.T) {
	t.Helper()
	old := secretmask.SetDefault(secretmask.New())
	t.Cleanup(func() { secretmask.SetDefault(old) })
}

// TestConfigMasksTheAddedKeyShapesInItsError is qory config on a machine whose
// forager.yaml adds a key shape and names an integration program in a folder of the
// checkout named after a key of the shape: the command stops with an error that contains
// the program's path, and qory's last error line prints the key as ***.
func TestConfigMasksTheAddedKeyShapesInItsError(t *testing.T) {
	freshMaskList(t)
	root := newCheckout(t)
	program := filepath.Join(root, addedKey, "acme-tracker")
	writeFile(t, program, "#!/bin/sh\nexit 64\n")
	if err := os.Chmod(program, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), "apiVersion: qory.dev/v1alpha1\ngateway:\n  integrations:\n    tracker: {program: "+program+"}\n"+maskShapes)
	out, err := run(t, "config")
	if err == nil || !strings.Contains(err.Error(), addedKey) {
		t.Fatalf("qory config did not stop on the program in the checkout: %v\n%s", err, out)
	}
	printed := secretmask.Default().Replace(err.Error())
	wants(t, printed, "/***/acme-tracker")
	lacks(t, printed, addedKey[3:])
}

// TestEnrolMasksTheAddedKeyShapesInItsError is qory access-key enrol on a machine whose
// forager.yaml adds a key shape and names a server whose host starts with a key of it:
// the command stops on another server than the file's, and qory's last error line prints
// the key as ***.
func TestEnrolMasksTheAddedKeyShapesInItsError(t *testing.T) {
	freshMaskList(t)
	emptyDir(t)
	srv := newEnrolServer(t)
	writeFile(t, foragerFile(), "gateway:\n  server:\n    url: https://"+lowerKey+".example\n"+maskShapes+lowerShape)
	_, err := run(t, "access-key", "enrol", srv.URL, srv.code(1, false))
	if cmd.ExitCode(err) != cmd.ExitInput || !strings.Contains(err.Error(), "names the server https://"+lowerKey+".example") {
		t.Fatalf("qory access-key enrol did not stop on the other server: %v", err)
	}
	printed := secretmask.Default().Replace(err.Error())
	wants(t, printed, "names the server https://***.example")
	lacks(t, printed, lowerKey[4:])
}
