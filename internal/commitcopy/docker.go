package commitcopy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/qoryai/qory/internal/hostrun"
	"github.com/qoryai/qory/internal/integration"
)

// projectLabel is the label that Docker Compose sets on all it makes, with the project's name.
const projectLabel = "com.docker.compose.project"

// answerWait is how long Docker has to list what a project has, and removeWait how long to
// remove one kind of it.
const (
	answerWait = 10 * time.Second
	removeWait = time.Minute
)

// kinds are what a project has in Docker, in the order in which it can be removed: a network,
// a volume or an image that a container uses stays.
var kinds = []struct {
	name         string
	list, remove []string
}{
	{"containers", []string{"ps", "-aq"}, []string{"rm", "-f", "-v"}},
	{"networks", []string{"network", "ls", "-q"}, []string{"network", "rm"}},
	{"volumes", []string{"volume", "ls", "-q"}, []string{"volume", "rm"}},
	{"images", []string{"images", "-aq", "--no-trunc"}, []string{"rmi", "-f"}},
}

// removeProject removes from Docker what has [projectLabel] with the name project, and nothing
// else. It needs no Compose file: the member's file can name a volume that is not the
// project's, which docker compose down would remove. answers is false when Docker did not
// answer. A computer without Docker has nothing to remove.
func removeProject(project string) (answers bool, err error) {
	var errs []error
	for _, k := range kinds {
		list := slices.Concat(k.list, []string{"--filter", "label=" + projectLabel + "=" + project})
		ids, _, err := docker(answerWait, list)
		if errors.Is(err, exec.ErrNotFound) {
			return true, nil
		}
		if err != nil {
			return false, errors.Join(errs...)
		}
		if len(ids) == 0 {
			continue
		}
		_, line, err := docker(removeWait, slices.Concat(k.remove, ids))
		if err == nil {
			continue
		}
		// Docker also fails for an image that went with another one.
		if ids, _, listErr := docker(answerWait, list); listErr != nil || len(ids) > 0 {
			errs = append(errs, fmt.Errorf("removing the %s of %s from Docker failed: %w: %s", k.name, project, err, line))
		}
	}
	return true, errors.Join(errs...)
}

// docker runs one docker command for at most limit and returns the words that it printed, each
// once, and the first line of its standard error. The program and its environment are this
// process's, not the member's: the agent can write a docker into a folder of the checkout that
// the member has on the PATH, such as the bin of a Python environment. It starts in the root
// folder, as git does with [hostgit.FromRoot].
func docker(limit time.Duration, args []string) (words []string, line string, err error) {
	var out, stderr bytes.Buffer
	res, err := hostrun.Run(context.Background(), hostrun.Command{Args: append([]string{"docker"}, args...), Dir: string(filepath.Separator), Env: os.Environ(), Limit: limit, Log: &out, Stderr: &stderr})
	switch {
	case err != nil:
		return nil, "", err
	case res.TimedOut:
		err = fmt.Errorf("no answer in %s", hostrun.LimitText(limit))
	case res.ExitCode != 0:
		err = fmt.Errorf("exit status %d", res.ExitCode)
	}
	line, _, _ = strings.Cut(strings.TrimSpace(stderr.String()), "\n")
	words = strings.Fields(out.String())
	slices.Sort(words)
	return slices.Compact(words), integration.Printable(line), err
}
