package preparation

import (
	"cmp"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/qoryai/qory/internal/checkout"
	"github.com/qoryai/qory/internal/hostgit"
)

// MemberRemote is a remote of a member's checkout at a host.
type MemberRemote struct {
	// Name is its name in the checkout, such as origin.
	Name string
	// System and Path are the host, by the name that the ssh of the member knows it by when the
	// address has an alias, and the repository there.
	System, Path string
	// host is the host as the address has it, in lower case.
	host string
	// address is where the member's git finds it: the address of the remote, made again from
	// the parts that qory checked, with its user, its alias and its port. One over https that has
	// a password has neither that nor the user, so git takes the sign-in that the member has.
	address string
	// ssh is true for an address over ssh, and sshCommand is the member's core.sshCommand, which
	// can be one for this checkout alone.
	ssh        bool
	sshCommand string
}

// Fits reports whether the repository of r is path on system. Capitals make no difference.
func (r MemberRemote) Fits(system, path string) bool {
	system = hostOf(system)
	return (system == r.System || system == hostOf(r.host)) && strings.EqualFold(r.Path, path)
}

// Of is the remote "origin" of a checkout of the repository path, at the host of r and with the
// member's sign-in there.
func (r MemberRemote) Of(path string) MemberRemote {
	host := strings.TrimSuffix(strings.TrimSuffix(r.address, ".git"), r.Path)
	r.Name, r.Path, r.address = "origin", path, host+path+".git"
	return r
}

// The addresses of remotes that qory reads. The parts have no character that means something to
// git, to ssh or to a shell, and none starts with a dash that they would read as an option. The
// user of an address over ssh has no % either: git decodes it, and %2F would end the host there.
var (
	remoteURL = regexp.MustCompile(`^(https?|ssh|git)://(?:([\w.~%][\w.~%+-]*)(:[^@/]*)?@)?([A-Za-z0-9][\w.-]*)(?::([0-9]{1,5}))?/([\w.~-]+(?:/[\w.~-]+)+)/?$`)
	remoteSCP = regexp.MustCompile(`^(?:([\w.~][\w.~+-]*)@)?([A-Za-z0-9][\w.-]*):(/?)([\w.~-]+(?:/[\w.~-]+)+)/?$`)
	remoteTag = regexp.MustCompile(`^\w[\w./-]*$`)
	sshHost   = regexp.MustCompile(`^[A-Za-z0-9][\w.-]*$`)
)

// parseRemote is the remote with an address that git prints, and false for one that is of no
// host, such as a folder, or has a part that qory does not read.
func parseRemote(address string) (MemberRemote, bool) {
	var r MemberRemote
	path := ""
	if m := remoteURL.FindStringSubmatch(address); m != nil {
		scheme, user, password, port := m[1], m[2], m[3], m[5]
		r.host, path = m[4], m[6]
		if scheme == "ssh" && strings.Contains(user, "%") {
			return r, false
		}
		if scheme == "https" && password != "" {
			user = ""
		}
		authority := r.host
		if user != "" {
			authority = user + "@" + authority
		}
		if port != "" {
			authority += ":" + port
		}
		switch scheme {
		case "ssh":
			r.ssh, r.address = true, "ssh://"+authority+"/"+path
		case "https":
			r.address = httpsURL(authority, path)
		default:
			// A sign-in goes over no line that others can read.
			r.address = httpsURL(r.host, path)
		}
	} else if m := remoteSCP.FindStringSubmatch(address); m != nil {
		r.host, path, r.ssh = m[2], m[4], true
		r.address = r.host + ":" + m[3] + path
		if m[1] != "" {
			r.address = m[1] + "@" + r.address
		}
	} else {
		return r, false
	}
	if segments := strings.Split(path, "/"); slices.Contains(segments, ".") || slices.Contains(segments, "..") {
		return r, false
	}
	r.host, r.Path = strings.ToLower(r.host), strings.TrimSuffix(path, ".git")
	r.System = hostOf(r.host)
	return r, true
}

// sshHosts are the hosts for ssh on the port of https, by the host that they stand for.
var sshHosts = map[string]string{
	"ssh.github.com": "github.com", "altssh.gitlab.com": "gitlab.com", "altssh.bitbucket.org": "bitbucket.org",
}

// hostOf is host in lower case, and the host that it stands for when it is one of [sshHosts].
func hostOf(host string) string {
	host = strings.ToLower(host)
	return cmp.Or(sshHosts[host], host)
}

// MemberRemotes are the remotes of the checkout at place that are at a host, origin first and
// the others by name. It reaches no host.
func MemberRemotes(ctx context.Context, place checkout.Place) ([]MemberRemote, error) {
	ctx = hostgit.FromRoot(ctx)
	git := func(args ...string) (string, error) {
		cmd, err := hostgit.Command(ctx, place.Root, args...)
		if err != nil {
			return "", err
		}
		cmd.Env = append(cmd.Env, place.Env()...)
		out, err := cmd.Output()
		return string(out), err
	}
	names, err := git("remote")
	if err != nil {
		return nil, err
	}
	command := ""
	if out, err := git("config", "--show-scope", "--includes", "-z", "--get-all", "core.sshCommand"); err == nil {
		// Only the member chooses an ssh, never the checkout.
		fields := strings.Split(out, "\x00")
		for i := 0; i+1 < len(fields); i += 2 {
			if fields[i] == "system" || fields[i] == "global" {
				command = fields[i+1]
			}
		}
	}
	var remotes []MemberRemote
	known := map[string]string{}
	for name := range strings.Lines(names) {
		name = strings.TrimSuffix(name, "\n")
		if !remoteTag.MatchString(name) {
			continue
		}
		out, err := git("remote", "get-url", "--", name)
		if err != nil {
			continue
		}
		r, ok := parseRemote(strings.TrimSuffix(out, "\n"))
		if !ok {
			continue
		}
		r.Name = name
		if r.ssh {
			r.sshCommand = command
			host, ok := known[r.host]
			if !ok {
				host = sshName(ctx, command, r.host)
				known[r.host] = host
			}
			r.System = hostOf(cmp.Or(host, r.host))
		}
		remotes = append(remotes, r)
	}
	slices.SortStableFunc(remotes, func(a, b MemberRemote) int {
		if (a.Name == "origin") != (b.Name == "origin") {
			if a.Name == "origin" {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return remotes, nil
}

// sshTime is the time that ssh has to print its configuration. A test shortens it.
var sshTime = 10 * time.Second

// sshName is the name of the host that the ssh of the member connects to for host, which can be
// an alias of the member's ssh configuration, by ssh -G. command is the member's
// core.sshCommand. It is "" when that ssh cannot tell, and for an address of a computer with no
// name.
func sshName(ctx context.Context, command, host string) string {
	if !sshHost.MatchString(host) {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, sshTime)
	defer cancel()
	args := []string{"-G", "--", host}
	var cmd *exec.Cmd
	// The order is git's.
	if command = cmp.Or(os.Getenv("GIT_SSH_COMMAND"), command); command != "" {
		cmd = exec.CommandContext(ctx, "sh", append([]string{"-c", command + ` "$@"`, command}, args...)...)
	} else {
		cmd = exec.CommandContext(ctx, cmp.Or(os.Getenv("GIT_SSH"), "ssh"), args...)
	}
	cmd.Dir, cmd.Env, cmd.WaitDelay = string(filepath.Separator), hostgit.Env(), time.Second
	hostgit.Group(cmd)
	out, err := cmd.Output()
	hostgit.StopGroup(cmd)
	if err != nil {
		return ""
	}
	for line := range strings.Lines(string(out)) {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), "hostname "); ok {
			if sshHost.MatchString(name) && strings.Contains(name, ".") && net.ParseIP(name) == nil {
				return strings.ToLower(name)
			}
			return ""
		}
	}
	return ""
}

// FittingRemote is the first of remotes that is the repository path on system.
func FittingRemote(remotes []MemberRemote, system, path string) (MemberRemote, bool) {
	for _, r := range remotes {
		if r.Fits(system, path) {
			return r, true
		}
	}
	return MemberRemote{}, false
}
