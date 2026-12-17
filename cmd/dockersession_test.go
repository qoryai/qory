package cmd_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qoryai/forager/session"

	"github.com/qoryai/qory/cmd"
)

// declaresDocker is a stack file change that declares the workflow hello with access
// write and docker: true.
func declaresDocker(s string) string {
	return s + "workflows:\n  hello:\n    name: Hello\n    access: write\n    docker: true\n"
}

// TestADockerWorkflowGetsADaemon is a walled run from a run code of a workflow with
// docker: true on an image with Docker: its session joins with a Docker daemon. Lowered
// to read by its documents, it joins with the checkout read-only and none.
func TestADockerWorkflowGetsADaemon(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(map[string]any)
		docker bool
	}{
		{"write", nil, true},
		{"lowered to read", lowered, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, _ := readRunDocuments(t, nil, declaresDocker, c.change, "nested", readImages)
			if !r.joined {
				t.Fatalf("%v (exit %d), want the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
			}
			if r.spec.Docker != c.docker || r.spec.WorkspaceReadOnly == c.docker {
				t.Errorf("Docker %v, read-only %v, want Docker %v", r.spec.Docker, r.spec.WorkspaceReadOnly, c.docker)
			}
		})
	}
}

// TestAWorkflowWithoutDockerGetsNoDaemon is a walled run from a run code of a workflow
// that writes and sets no docker, on an image with Docker: its session joins with no
// Docker daemon.
func TestAWorkflowWithoutDockerGetsNoDaemon(t *testing.T) {
	r, _ := readRun(t, declares("write"), "nested", readImages)
	if !r.joined {
		t.Fatalf("%v (exit %d), want the join\n%s", r.err, cmd.ExitCode(r.err), r.out)
	}
	if r.spec.Docker {
		t.Error("the session asks for a Docker daemon")
	}
}

// TestADockerWorkflowOnAnImageWithoutDockerStops is a walled run from a run code of a
// workflow with docker: true on an image with no Docker, by reference and by name:
// Forager refuses the join, image_without_docker, and qory run exits 1 with the line that
// names the image and the workflow, and closes the run failed with -1.
func TestADockerWorkflowOnAnImageWithoutDockerStops(t *testing.T) {
	for _, c := range []struct{ name, image, images, shown string }{
		{"by reference", readImage, "", readImage},
		{"by name", "plain", readImages, "plain"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, _ := readRun(t, declaresDocker, c.image, c.images)
			if cmd.ExitCode(r.err) != 1 || !r.spec.Docker {
				t.Fatalf("%v (exit %d), Docker %v, want exit 1 after a join with Docker\n%s", r.err, cmd.ExitCode(r.err), r.spec.Docker, r.out)
			}
			if want := "Allow Docker for the image " + c.shown + ", or remove docker: true from the workflow hello (image_without_docker); the code is used"; r.err.Error() != want {
				t.Errorf("the line is %q, want %q", r.err.Error(), want)
			}
			if want := []session.Outcome{{State: "failed", ExitCode: -1}}; !slices.Equal(r.closes, want) {
				t.Errorf("the run closed with %v, want %v", r.closes, want)
			}
		})
	}
}

// TestTheReviewJoinOfADockerRunHasNoDaemon is a run of hello, review-changes and hello
// again, on a stack whose hello sets docker: true: sessions 1 and 3 join with a Docker
// daemon, and the review join between them with none.
func TestTheReviewJoinOfADockerRunHasNoDaemon(t *testing.T) {
	r, joins, _ := reviewRunWith(t, reviewCfg{stack: loopWorkflows("    docker: true\n")}, answerFor(2, "review-changes"), answerFor(3, "hello"))
	if len(joins) != 3 {
		t.Fatalf("%d joins, want 3\n%s", len(joins), r.out)
	}
	for i, j := range joins {
		if want := i != 1; j.spec.Docker != want {
			t.Errorf("session %d: Docker %v, want %v", i+1, j.spec.Docker, want)
		}
	}
}

// TestAPromptThatStartsADockerWorkflowGetsADaemon is a run given a run key and no run
// code, on a checkout whose workflow write-acceptance-checks has access write and docker:
// true: behind a wall, a prompt that starts that workflow joins with a Docker daemon. With
// no wall, or with a prompt that starts no workflow, the session joins with none. On an
// image without Docker, the run stops with the line that names the image and the
// workflow, and no code.
func TestAPromptThatStartsADockerWorkflowGetsADaemon(t *testing.T) {
	for _, c := range []struct {
		name, image string
		prompt      []string
		docker      bool
		stop        string
	}{
		{"the workflow", "nested", []string{"--", "/workflow-write-acceptance-checks", "123"}, true, ""},
		{"no workflow", "nested", []string{"--", "hello"}, false, ""},
		{"no wall", "nested", []string{"--wall", "none", "--", "/workflow-write-acceptance-checks", "123"}, false, ""},
		{"an image without Docker", "plain", []string{"--", "/workflow-write-acceptance-checks", "123"}, true,
			"Allow Docker for the image plain, or remove docker: true from the workflow write-acceptance-checks (image_without_docker)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := keyedFolder(t, true)
			workflowCheckout(t, root)
			stack := filepath.Join(root, "qory.yaml")
			writeFile(t, stack, strings.Replace(readText(t, stack), "      judges: false\n", "      judges: false\n      access: write\n      docker: true\n", 1))
			runGit(t, root, "commit", "--quiet", "-am", "docker")
			docker, _ := fakeDocker(t)
			writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "qory", "forager.yaml"),
				"wall:\n  adapter: docker\n  command: "+docker+"\n  helper: "+staticELF(t)+"\n  user: \"1000:1000\"\n  image: "+c.image+"\n"+readImages)
			gw := newKeyedGateway(t)
			key := mintRunKey(t, keyRunID, gw.url())
			t.Setenv("QORY_RUN_KEY", "")
			_, restore := cmd.OpenNowhere()
			defer restore()
			var joined []session.SessionSpec
			t.Cleanup(cmd.SetJoinSession(func(s session.SessionSpec) { joined = append(joined, s) }))
			out, err := run(t, append([]string{"run", "claude", "--run-key-fd", descriptor(t, key)}, c.prompt...)...)
			if len(joined) != 1 {
				t.Fatalf("%v (exit %d), want one join\n%s", err, cmd.ExitCode(err), out)
			}
			if joined[0].Docker != c.docker {
				t.Errorf("Docker %v, want %v", joined[0].Docker, c.docker)
			}
			if c.stop != "" && (cmd.ExitCode(err) != 1 || err.Error() != c.stop) {
				t.Errorf("%v (exit %d), want exit 1 with %q", err, cmd.ExitCode(err), c.stop)
			}
		})
	}
}
