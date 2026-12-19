package pool_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qoryai/qory/internal/pool"
	"github.com/qoryai/qory/internal/provisioner/provisionertest"
)

// probeArgs are the arguments of the check's docker run, for the harness's image, user
// and helper.
var probeArgs = []string{
	"run", "--rm", "--pull", "never", "--network", "bridge",
	"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--user", "1000:1000",
	"--mount", "type=bind,src=" + probeHelper + ",dst=/qory/qory,readonly", "--entrypoint", "/qory/qory",
	probeImage, "pool", "metadata-check",
}

// probeReportOf is what the fake docker run of the check saw; ok is false when it did
// not run.
func probeReportOf(t *testing.T, h *harness) (report, bool) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(h.runConfig, probeReport))
	if err != nil {
		return report{}, false
	}
	var r report
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	return r, true
}

// TestTheProbeRunsBeforeTheFirstClaim is a pool whose check connects to neither
// address: it runs one docker run --rm of the agent's image on the default bridge
// network, as the wall's user, with every capability dropped, no new privileges and no
// pull, whose entry point is qory's Linux build, mounted read-only where the wall mounts
// its helper, running qory pool metadata-check, so the image needs no program for it,
// with the allow-listed environment alone and an empty HOME, mode 0700, removed after
// it. Then the pool claims and runs the dispatch.
func TestTheProbeRunsBeforeTheFirstClaim(t *testing.T) {
	h := newHarness(t, 1)
	h.srv.Offer(provisionertest.Run{})
	h.start()
	h.settled(1)
	if err := h.stop(); err != nil {
		t.Fatal(err)
	}
	rep, ok := probeReportOf(t, h)
	if !ok {
		t.Fatal("the check did not run")
	}
	if !slices.Equal(rep.Args, probeArgs) {
		t.Fatalf("the check's arguments are %q, want %q", rep.Args, probeArgs)
	}
	for _, kv := range rep.Env {
		if name, _, _ := strings.Cut(kv, "="); !slices.Contains(allowed, name) {
			t.Errorf("the check got %s", name)
		}
	}
	home := filepath.Join(h.state, "probe-home")
	if !slices.Contains(rep.Env, "HOME="+home) || rep.HomeMode != 0o700 {
		t.Errorf("the check's HOME is not %s, mode 0700: %q, %v", home, rep.Env, rep.HomeMode)
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the check's HOME is still there: %v", err)
	}
	if _, ok := h.reportOf(h.only().ID); !ok {
		t.Error("qory run did not run after the check")
	}
}

// TestAProbeThatConnectsOrFailsStopsThePool is a check that connected to an address of
// the cloud metadata service, or that could not run: the pool returns the error, which
// starts with its fix, sends Qory Apiary no request, and leaves the journal's claimed
// dispatch for the next start.
func TestAProbeThatConnectsOrFailsStopsThePool(t *testing.T) {
	const (
		rules     = "drop 169.254.169.254 and fd00:ec2::254 in the raw table before Docker starts: a container on the default bridge network connected to "
		claimsNo  = ", the cloud metadata service, so the pool claims no run"
		failed    = "pull " + probeImage + " onto this machine, and check that the container engine runs: the container that checks the cloud metadata service "
		noImage   = "docker: Error response from daemon: No such image: " + probeImage
		entry     = "dp_0000000000000000 claimed\n"
		noProgram = "/nonexistent/docker"
	)
	for _, c := range []struct {
		name   string
		script probeScript
		docker string
		helper string
		want   string
	}{
		{name: "IPv4", script: probeScript{Say: []string{"169.254.169.254"}}, want: rules + "169.254.169.254:80" + claimsNo},
		{name: "IPv6", script: probeScript{Say: []string{"fd00:ec2::254"}}, want: rules + "fd00:ec2::254:80" + claimsNo},
		{name: "both", script: probeScript{Say: []string{"169.254.169.254", "fd00:ec2::254"}}, want: rules + "169.254.169.254:80 and fd00:ec2::254:80" + claimsNo},
		{name: "an earlier qory", script: probeScript{Exit: 2, Say: []string{"🐝 qory", `✗ unknown command "pool" for "qory"`}}, want: probeHelper + " is an earlier release of qory; set wall.helper to the Linux build of this qory"},
		{name: "no image", script: probeScript{Exit: 125, Say: []string{noImage}}, want: failed + "exited 125: " + noImage},
		{name: "the check did not start", script: probeScript{Exit: 127}, want: failed + "exited 127"},
		{name: "no engine program", docker: noProgram, want: "install " + noProgram + ", or set wall.command in the runs' forager.yaml: the start of " + noProgram + " for the check of the cloud metadata service failed: "},
		{name: "a helper path with a comma", helper: "/opt/qory,dst=/x/qory-linux", want: "set wall.helper in the runs' forager.yaml to a path with no comma or quote: qory's Linux build /opt/qory,dst=/x/qory-linux holds a comma or a quote and cannot be mounted"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, 1)
			h.probe(c.script)
			if c.docker != "" {
				h.pool.Settings.Probe.Docker = c.docker
			}
			if c.helper != "" {
				h.pool.Settings.Probe.Helper = c.helper
			}
			if err := os.MkdirAll(h.state, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(h.state, pool.JournalFile), []byte(entry), 0o600); err != nil {
				t.Fatal(err)
			}
			h.srv.Offer(provisionertest.Run{})
			err := h.pool.Run(context.Background())
			if err == nil || !strings.HasPrefix(err.Error(), c.want) || c.docker == "" && err.Error() != c.want {
				t.Errorf("%v, want %q", err, c.want)
			}
			if n := len(h.srv.Calls()); n != 0 {
				t.Errorf("the fake was sent %d requests", n)
			}
			if lines := journalOf(t, h.state); !slices.Equal(lines, []string{strings.TrimSuffix(entry, "\n")}) {
				t.Errorf("the journal is %q", lines)
			}
		})
	}
}

// TestAPoolStoppedAtTheProbeClaimsNothing is a pool whose context ended before its
// check ran: Run returns nil, and sends Qory Apiary no request.
func TestAPoolStoppedAtTheProbeClaimsNothing(t *testing.T) {
	h := newHarness(t, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h.srv.Offer(provisionertest.Run{})
	if err := h.pool.Run(ctx); err != nil {
		t.Errorf("Run returned %v", err)
	}
	if n := len(h.srv.Calls()); n != 0 {
		t.Errorf("the fake was sent %d requests", n)
	}
}

// TestReachedTriesPort80OfBothAddressesAtOnce is the check qory pool metadata-check
// runs, as the node script before it did: a TCP connection to port 80 of each address,
// both at once, each given up after 2 seconds, and the addresses that connected. Nothing
// is written to a connection or read from it, and each is closed.
func TestReachedTriesPort80OfBothAddressesAtOnce(t *testing.T) {
	const v4, v6 = "169.254.169.254:80", "[fd00:ec2::254]:80"
	for _, c := range []struct {
		name    string
		connect []string
		want    []string
	}{
		{name: "neither", want: nil},
		{name: "IPv4", connect: []string{v4}, want: []string{"169.254.169.254"}},
		{name: "IPv6", connect: []string{v6}, want: []string{"fd00:ec2::254"}},
		{name: "both", connect: []string{v4, v6}, want: []string{"169.254.169.254", "fd00:ec2::254"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var mu sync.Mutex
			var tried []string
			var conns []*fakeConn
			// Each dial waits, within its limit, until both are under way: tried one
			// after the other, the first would give up.
			both := make(chan struct{})
			dial := func(ctx context.Context, network, address string) (net.Conn, error) {
				mu.Lock()
				tried = append(tried, network+" "+address)
				if len(tried) == 2 {
					close(both)
				}
				mu.Unlock()
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 2*time.Second {
					t.Errorf("the dial of %s has no limit of 2 seconds", address)
				}
				select {
				case <-both:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				if !slices.Contains(c.connect, address) {
					return nil, errors.New("connection refused")
				}
				conn := &fakeConn{}
				mu.Lock()
				conns = append(conns, conn)
				mu.Unlock()
				return conn, nil
			}
			got := pool.Reached(context.Background(), dial)
			slices.Sort(got)
			if !slices.Equal(got, c.want) {
				t.Errorf("reached %q, want %q", got, c.want)
			}
			slices.Sort(tried)
			if want := []string{"tcp " + v4, "tcp " + v6}; !slices.Equal(tried, want) {
				t.Errorf("tried %q, want %q", tried, want)
			}
			for _, conn := range conns {
				if !conn.closed || conn.used {
					t.Errorf("a connection was used or left open: %+v", conn)
				}
			}
		})
	}
}

// TestReachedGivesUpAfterItsLimit is a check whose addresses never answer: it ends once
// each try's 2 seconds are over, with no address.
func TestReachedGivesUpAfterItsLimit(t *testing.T) {
	start := time.Now()
	got := pool.Reached(context.Background(), func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	if len(got) != 0 {
		t.Errorf("reached %q", got)
	}
	if took := time.Since(start); took < 2*time.Second || took > 4*time.Second {
		t.Errorf("the check took %s, want 2 seconds", took)
	}
}

// fakeConn is a connection the check made: closed once it is closed, used once a byte
// is read or written.
type fakeConn struct {
	net.Conn
	closed, used bool
}

func (c *fakeConn) Read([]byte) (int, error)  { c.used = true; return 0, errors.New("read") }
func (c *fakeConn) Write([]byte) (int, error) { c.used = true; return 0, errors.New("write") }
func (c *fakeConn) Close() error              { c.closed = true; return nil }
