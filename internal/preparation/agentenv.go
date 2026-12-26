package preparation

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/qoryai/forager/link"
	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/agentenv"
)

// proxyVariables are the proxy variables, in upper case: each is dropped in either case.
var proxyVariables = []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY"}

// caVariables are the variables that point a program at authorities on every machine:
// Forager's [wall.DefaultCAEnv], and SSL_CERT_DIR, which names a folder and so is not
// among them.
var caVariables = append([]string{"SSL_CERT_DIR"}, wall.DefaultCAEnv...)

// Dropped reports whether name is one whose image value the agent of a walled run of
// Claude Code does not get, unless it starts with one of [agentenv.Prefixes] of rt and
// holds the gateway's placeholder, see [AgentEnv]: a name [agentenv.Widens] reports for
// rt, the session's runtime, a proxy variable in upper or lower case, or a variable that
// points at authorities, one of [caVariables] or of ca, [Kept.CA]. The agent keeps the
// values Forager, the wall and the server set. Dropping them guards against the values
// the image's environment leaves in place, not against a program of the image or a
// command of the repository, which runs as the agent's user in the agent's container.
func Dropped(name string, ca []string, rt agentenv.Runtime) bool {
	if agentenv.Widens(name, rt) || slices.Contains(caVariables, name) || slices.Contains(ca, name) {
		return true
	}
	upper := strings.ToUpper(name)
	return slices.Contains(proxyVariables, upper) && (name == upper || name == strings.ToLower(name))
}

// prefixed reports whether name begins with one of [agentenv.Prefixes] of rt.
func prefixed(name string, rt agentenv.Runtime) bool {
	return slices.ContainsFunc(agentenv.Prefixes(rt), func(p string) bool { return strings.HasPrefix(name, p) })
}

// The kept names' file holds one entry a line: a name Forager sets for the run; a name
// after [keptIfCA], which the wall sets only when the run has an authority; and what the
// verb knows of the session's runtime, each entry after its word: [keptPrefix],
// [keptDeny], [keptSystem], [keptRuntime] and [keptTitle].
const (
	keptIfCA    = "ca "
	keptPrefix  = "prefix "
	keptDeny    = "deny "
	keptSystem  = "system "
	keptRuntime = "runtime "
	keptTitle   = "title "
)

// Runtime is what the agent-env verb knows of the session's runtime: Name, the name its
// renderer is registered under, such as claude, see [render.Lookup]; and from its
// descriptor, Title, the program's name as a person reads it, such as Claude Code; Env,
// its env_prefixes and secrets.denies; and SystemConfig, the folders where it reads
// settings that apply over a user's, its system_config, such as /etc/claude-code.
type Runtime struct {
	Name         string
	Title        string
	Env          agentenv.Runtime
	SystemConfig []string
}

// Kept is the file of the agent-env verb of a walled run of Claude Code: Always, the
// names Forager sets for the run, CA, the names the wall sets when the run has an
// authority, and Runtime, the session's runtime.
type Kept struct {
	Always, CA []string
	Runtime    Runtime
}

// File is k as the file holds it. Each list of names is sorted, and a name is written
// once.
func (k Kept) File() []byte {
	var b bytes.Buffer
	for _, n := range sortedSet(k.Always) {
		b.WriteString(n + "\n")
	}
	for _, n := range sortedSet(k.CA) {
		b.WriteString(keptIfCA + n + "\n")
	}
	for _, list := range []struct {
		word   string
		values []string
	}{{keptPrefix, k.Runtime.Env.Prefixes}, {keptDeny, k.Runtime.Env.Denies}, {keptSystem, k.Runtime.SystemConfig}} {
		for _, v := range list.values {
			b.WriteString(list.word + v + "\n")
		}
	}
	if k.Runtime.Name != "" {
		b.WriteString(keptRuntime + k.Runtime.Name + "\n")
	}
	if k.Runtime.Title != "" {
		b.WriteString(keptTitle + k.Runtime.Title + "\n")
	}
	return b.Bytes()
}

// sortedSet is names sorted, each once, without an empty one.
func sortedSet(names []string) []string {
	out := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == "" })
	slices.Sort(out)
	return slices.Compact(out)
}

// ReadKept reads the file [Kept.File] writes. A line that is not one of its entries is
// an error that names its number alone: a name or a prefix that is no variable name, or
// a folder that is not an absolute, clean path.
func ReadKept(data []byte) (Kept, error) {
	var k Kept
	sc := bufio.NewScanner(bytes.NewReader(data))
	for i := 1; sc.Scan(); i++ {
		line := sc.Text()
		if v, ok := strings.CutPrefix(line, keptRuntime); ok {
			k.Runtime.Name = v
			continue
		}
		if v, ok := strings.CutPrefix(line, keptTitle); ok {
			k.Runtime.Title = v
			continue
		}
		if v, ok := strings.CutPrefix(line, keptSystem); ok {
			if !path.IsAbs(v) || path.Clean(v) != v {
				return Kept{}, fmt.Errorf("line %d is not an absolute, clean path", i)
			}
			k.Runtime.SystemConfig = append(k.Runtime.SystemConfig, v)
			continue
		}
		list := &k.Always
		for _, w := range []struct {
			word string
			list *[]string
		}{{keptIfCA, &k.CA}, {keptPrefix, &k.Runtime.Env.Prefixes}, {keptDeny, &k.Runtime.Env.Denies}} {
			if v, ok := strings.CutPrefix(line, w.word); ok {
				line, list = v, w.list
				break
			}
		}
		if !variableName(line) {
			return Kept{}, fmt.Errorf("line %d is not a variable name", i)
		}
		*list = append(*list, line)
	}
	return k, sc.Err()
}

// variableName reports whether s is a variable name: a letter or an underscore, then
// letters, digits and underscores.
func variableName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9' {
			continue
		}
		return false
	}
	return true
}

// AgentEnv is env without each name [Dropped] for ca, the names the wall sets when the
// run has an authority, and rt, the session's runtime, that keep does not hold, except a
// name of [agentenv.Prefixes] of rt whose value is exactly [link.Placeholder]: the
// gateway's placeholders are not among the names qory knows before the run. A name of
// [agentenv.Names], a name rt denies, a proxy variable and a variable that points at
// authorities are dropped whatever their value, since a value without a slash still names
// a file to source or a library to load.
func AgentEnv(env []string, keep map[string]bool, ca []string, rt agentenv.Runtime) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		if Dropped(name, ca, rt) && !keep[name] && !(prefixed(name, rt) && value == link.Placeholder) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// Mounted reports whether mountinfo, the text of /proc/self/mountinfo, has a mount at
// point: its fifth field, with the octal escapes the kernel writes for a space, a tab,
// a newline and a backslash.
func Mounted(mountinfo []byte, point string) bool {
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	sc := bufio.NewScanner(bytes.NewReader(mountinfo))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) > 4 && unescape.Replace(f[4]) == point {
			return true
		}
	}
	return false
}

// readMountinfo is the text of /proc/self/mountinfo, "" with no /proc, as outside
// Linux; a test replaces it.
var readMountinfo = func() ([]byte, error) {
	b, err := os.ReadFile("/proc/self/mountinfo")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

// KeepFor is the names the agent keeps, from k: the ones kept always, and the
// authority's when bundle, the path the wall binds the run's bundle at, is a mount, which
// it is only when the run has an authority.
func KeepFor(k Kept, bundle string) (map[string]bool, error) {
	keep := map[string]bool{}
	for _, n := range k.Always {
		keep[n] = true
	}
	if len(k.CA) == 0 {
		return keep, nil
	}
	info, err := readMountinfo()
	if err != nil {
		return nil, err
	}
	if Mounted(info, bundle) {
		for _, n := range k.CA {
			keep[n] = true
		}
	}
	return keep, nil
}
