package pool

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/qoryai/qory/internal/exports"
	"github.com/qoryai/qory/internal/image"
	"github.com/qoryai/qory/internal/pool/child"
)

// metadataAddresses are addresses of a cloud metadata service, IPv4 and IPv6, whose
// port 80 the check of [Probe] tries.
var metadataAddresses = []string{"169.254.169.254", "fd00:ec2::254"}

// ProbeArgs are the arguments that make qory's Linux build, mounted into the agent's
// image, run the check of [Probe]: [Reached], whose addresses it prints, a line each. It
// exits 0 whether an address connected or not; a printed address is one that did.
var ProbeArgs = []string{"pool", "metadata-check"}

// probeConnect is how long the check tries to connect to one address.
const probeConnect = 2 * time.Second

// Reached tries a TCP connection to port 80 of each address of [metadataAddresses], at
// once, each given up after 2 seconds, and returns the addresses that connected, in the
// order they did. It sends nothing and reads nothing: each connection is closed once it
// is made. dial nil is a [net.Dialer]'s.
func Reached(ctx context.Context, dial func(ctx context.Context, network, address string) (net.Conn, error)) []string {
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	connected := make(chan string, len(metadataAddresses))
	var wg sync.WaitGroup
	for _, host := range metadataAddresses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(ctx, probeConnect)
			defer cancel()
			c, err := dial(ctx, "tcp", net.JoinHostPort(host, "80"))
			if err != nil {
				return
			}
			_ = c.Close()
			connected <- host
		}()
	}
	wg.Wait()
	close(connected)
	var reached []string
	for host := range connected {
		reached = append(reached, host)
	}
	return reached
}

// probeHomeFolder is the folder of the pool's folder that is the check's HOME while it
// runs.
const probeHomeFolder = "probe-home"

// probeWait bounds the check's container, from docker run to its end.
const probeWait = 2 * time.Minute

// Probe is the check the pool runs before its first claim: one container, removed when
// it ends, on the engine's default bridge network, tries port 80 of each address of
// [metadataAddresses]. Its result covers that network alone, and the IPv6 address only
// when the daemon enables IPv6 there. The container runs the agent's image under the
// wall's user, with every capability dropped and no new privileges, and is never pulled.
// It runs qory's Linux build, mounted read-only, so the image needs no program for it.
type Probe struct {
	// Docker is the engine's program, the runs' wall.command; empty is docker. A name
	// with no path separator is found on the PATH every command gets, as
	// [child.Program] has it.
	Docker string
	// Image is the agent's image, the runs' wall.image, pinned by its digest.
	Image string
	// User is the uid:gid the container runs as, the runs' wall.user; empty is the
	// uid:gid of this process, as the wall has it.
	User string
	// Helper is the path on this machine of qory's static Linux build, the runs'
	// wall.helper, or this qory on Linux when that is not set, which the container runs
	// from [wall.HelperPath] with [ProbeArgs].
	Helper string
}

// args are the arguments of docker run for the check: [ProbeArgs] of Helper, mounted as
// [image.HelperArgs] mounts it. Its error is a Helper with a comma, a quote or a line
// break.
func (pr Probe) args() ([]string, error) {
	user := pr.User
	if user == "" {
		user = fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())
	}
	helper, err := image.HelperArgs(pr.Helper)
	if err != nil {
		return nil, err
	}
	args := append([]string{
		"run", "--rm", "--pull", "never", "--network", "bridge",
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--user", user,
	}, helper...)
	return append(append(args, pr.Image), ProbeArgs...), nil
}

// probe runs the check of s.Probe, in the pool's folder, with the environment every
// command gets and an empty HOME. It returns nil when no connection to an address
// succeeded within its 2 seconds, and an error that starts with the fix otherwise: the host's rules when an address connected, the engine and the
// image when the check could not run. stopped is set when ctx ended during the check.
func probe(ctx context.Context, s Settings) (stopped bool, err error) {
	docker := s.Probe.Docker
	if docker == "" {
		docker = "docker"
	}
	args, err := s.Probe.args()
	if err != nil {
		return false, fmt.Errorf("set wall.helper in the runs' forager.yaml to a path with no comma or quote: qory's Linux build %w", err)
	}
	wait, cancel := context.WithTimeout(ctx, probeWait)
	defer cancel()
	var lines []string
	out := child.NewLineWriter("", func(line string) {
		if len(lines) < 16 {
			lines = append(lines, line)
		} else {
			lines[len(lines)-1] = line
		}
	})
	// The check's docker gets an empty HOME, as each qory run gets one, so it reads the
	// configuration a run's docker reads: none of the pool's HOME.
	home := filepath.Join(s.State, probeHomeFolder)
	if err := os.RemoveAll(home); err != nil {
		return false, err
	}
	if err := os.Mkdir(home, 0o700); err != nil {
		return false, err
	}
	defer os.RemoveAll(home)
	res, runErr := child.Run(wait, child.Command{
		Path: docker, Args: args, Dir: s.State, ConfigHome: s.RunConfig, Home: home,
		Runs: filepath.Join(s.State, runsFolder), Output: out, Grace: 5 * time.Second,
	})
	switch {
	case ctx.Err() != nil:
		return true, nil
	case wait.Err() != nil:
		return false, fmt.Errorf("check that the container engine runs: the check of the cloud metadata service did not end within %s", probeWait)
	case runErr != nil:
		return false, fmt.Errorf("install %[1]s, or set wall.command in the runs' forager.yaml: the start of %[1]s for the check of the cloud metadata service failed: %[2]w", exports.Value(docker, false), exports.HideError(runErr))
	case res.ExitCode == 0:
		var reached []string
		for _, l := range lines {
			a := strings.TrimSpace(l)
			if slices.Contains(metadataAddresses, a) && !slices.Contains(reached, a+":80") {
				reached = append(reached, a+":80")
			}
		}
		if len(reached) == 0 {
			return false, nil
		}
		return false, errors.New("drop 169.254.169.254 and fd00:ec2::254 in the raw table before Docker starts: a container on the default bridge network connected to " + strings.Join(reached, " and ") + ", the cloud metadata service, so the pool claims no run")
	}
	// A qory from before the check has no pool noun, and cobra prints so.
	if slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, `unknown command "pool"`) }) {
		return false, errors.New(exports.Value(s.Probe.Helper, false) + " is an earlier release of qory; set wall.helper to the Linux build of this qory")
	}
	end := fmt.Sprintf("exited %d", res.ExitCode)
	if res.Signal != 0 {
		end = "ended on the signal " + res.Signal.String()
	}
	last := ""
	if len(lines) > 0 {
		last = ": " + lines[len(lines)-1]
	}
	return false, fmt.Errorf("pull %s onto this machine, and check that the container engine runs: the container that checks the cloud metadata service %s%s", exports.Value(s.Probe.Image, false), end, last)
}
