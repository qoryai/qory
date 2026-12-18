//go:build unix

package cmd_test

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/qoryai/forager/gateway"
	"github.com/qoryai/forager/mask"

	"github.com/qoryai/qory/cmd"
)

// maskShapes is forager.yaml's mask section with one key shape that the deployment
// adds, addedShape, and addedKey is a key of it, which no default shape matches.
const (
	maskShapes = "mask:\n  shapes:\n    - {name: cloud-token, prefix: ck_, any_case: false, blank: false, word_start: true, alphabet: A-Za-z0-9, min: 20, max: 64}\n"
	addedKey   = "ck_A1b2C3d4E5f6G7h8I9j0K1l2"
)

var addedShape = mask.Shape{Name: "cloud-token", Prefix: "ck_", WordStart: true, Alphabet: "A-Za-z0-9", Min: 20, Max: 64}

// TestARunMasksTheAddedKeyShapes is a run on a machine whose forager.yaml adds a key
// shape, with a fake runtime that prints a key of it, once in two writes, and a record
// under a folder named after the key. qory's line that names the record is masked by a
// writer made before qory read forager.yaml; the runtime's output, output.log and
// events.jsonl have *** in place of the key. The run's gateway gets the added shape
// alone, since Forager adds the default ones: a second run stops at the gateway's start
// to read its configuration.
func TestARunMasksTheAddedKeyShapes(t *testing.T) {
	root := newCheckout(t)
	copyFixture(t, "two-modules", root)
	script := filepath.Join(t.TempDir(), "fake-runtime")
	writeFile(t, script, `#!/bin/sh
echo "out `+addedKey+`"
echo "err `+addedKey+`" >&2
sleep 0.2
printf 'split `+addedKey[:10]+`'
sleep 0.2
printf '`+addedKey[10:]+` done\n'
exit 0
`)
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	composedForFake(t, root, script)
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"), "apiVersion: qory.dev/v1alpha1\n"+maskShapes)
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), addedKey))
	out, err := run(t, "run", "claude")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	wants(t, out, "out ***\n", "err ***\n", "split *** done\n", "qory run: the record is in ", "/***/")
	lacks(t, out, addedKey[3:])
	dir, evs := events(t, root)
	var logged strings.Builder
	for _, ev := range evs["dev.qory.run.log"] {
		b, err := base64.StdEncoding.DecodeString(ev["bytes"].(string))
		if err != nil {
			t.Fatal(err)
		}
		logged.Write(b)
	}
	record, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	log, err := os.ReadFile(filepath.Join(dir, "output.log"))
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"output.log": string(log), "the run.log events": logged.String()} {
		wants(t, text, "out ***\n", "split *** done\n")
		if strings.Contains(text, addedKey[3:]) {
			t.Errorf("%s has the key:\n%s", name, text)
		}
	}
	lacks(t, string(record), addedKey[3:])
	var shapes []mask.Shape
	defer cmd.SetStartGateway(func(cfg gateway.Config) error {
		shapes = cfg.MaskShapes
		return errors.New("the test stops the gateway")
	})()
	if out, err := run(t, "run", "claude"); err == nil {
		t.Fatalf("the run's gateway did not stop:\n%s", out)
	}
	if !reflect.DeepEqual(shapes, []mask.Shape{addedShape}) {
		t.Errorf("the run's gateway.Config.MaskShapes %+v, want the added shape alone", shapes)
	}
}

// TestGatewayMasksTheAddedKeyShapes is qory gateway on a machine whose forager.yaml
// adds a key shape: the gateway gets the added shape alone, since Forager adds the
// default ones, and a line it reports with a key of the shape prints the key as ***.
func TestGatewayMasksTheAddedKeyShapes(t *testing.T) {
	emptyDir(t)
	srv := newGatewayServer(t)
	serverFile(t, srv, "  listen: 127.0.0.1:0\n"+gatewayTLS+maskShapes)
	writeCertificate(t)
	var shapes []mask.Shape
	defer cmd.SetStartGateway(func(cfg gateway.Config) error {
		shapes = cfg.MaskShapes
		cfg.Report("sent with " + addedKey)
		return errors.New("the test stops the gateway")
	})()
	out, err := run(t, "gateway")
	if err == nil {
		t.Fatalf("the gateway did not stop:\n%s", out)
	}
	if !reflect.DeepEqual(shapes, []mask.Shape{addedShape}) {
		t.Errorf("gateway.Config.MaskShapes %+v, want the added shape alone", shapes)
	}
	wants(t, out, "qory gateway: sent with ***\n")
	lacks(t, out, addedKey[3:])
}
