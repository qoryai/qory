package cmd

import (
	"bytes"
	"context"
	"errors"
	"net"
	"strings"
	"testing"
)

// TestPoolMetadataCheckPrintsWhatConnected is qory pool metadata-check, as qory run pool
// reads it: with no address connected it prints nothing, and with one it prints the
// address on its line; it exits 0 either way.
func TestPoolMetadataCheckPrintsWhatConnected(t *testing.T) {
	for _, c := range []struct {
		name    string
		connect string
		out     string
	}{
		{name: "neither", out: ""},
		{name: "IPv4", connect: "169.254.169.254:80", out: "169.254.169.254\n"},
		{name: "IPv6", connect: "[fd00:ec2::254]:80", out: "fd00:ec2::254\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			old := metadataDial
			t.Cleanup(func() { metadataDial = old })
			metadataDial = func(_ context.Context, _, address string) (net.Conn, error) {
				if address != c.connect {
					return nil, errors.New("connection refused")
				}
				a, b := net.Pipe()
				_ = b.Close()
				return a, nil
			}
			var stdout bytes.Buffer
			root := Root()
			root.SetArgs([]string{"pool", "metadata-check"})
			root.SetOut(&stdout)
			if err := root.Execute(); err != nil {
				t.Errorf("exit %d: %v", ExitCode(err), err)
			}
			if stdout.String() != c.out {
				t.Errorf("printed %q, want %q", stdout.String(), c.out)
			}
		})
	}
}

// TestPoolMetadataCheckIsHidden pins the pool noun and its metadata-check verb as what
// no person runs: neither is in the help of qory, and the check takes no argument.
func TestPoolMetadataCheckIsHidden(t *testing.T) {
	root := Root()
	if c, _, err := root.Find([]string{"pool"}); err != nil || c.Name() != "pool" || !c.Hidden {
		t.Fatalf("pool is %v, %v", c, err)
	}
	if c, _, err := root.Find([]string{"pool", "metadata-check"}); err != nil || c.Name() != "metadata-check" || !c.Hidden {
		t.Fatalf("pool metadata-check is %v, %v", c, err)
	}
	var help bytes.Buffer
	root.SetArgs([]string{"--help"})
	root.SetOut(&help)
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(help.String(), "pool") {
		t.Errorf("qory's help names pool:\n%s", help.String())
	}
	root = Root()
	root.SetArgs([]string{"pool", "metadata-check", "169.254.169.254"})
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	if err := root.Execute(); ExitCode(err) != ExitInput {
		t.Errorf("an argument: %v, exit %d", err, ExitCode(err))
	}
}
