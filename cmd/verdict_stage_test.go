package cmd_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/qoryai/qory/cmd"
)

// stageReason is a reason that passes, and stageBody is the verdict passed with it.
const (
	stageReason = "The code is written; it needs verification."
	stageBody   = `{"verdict":"passed","stage":{"id":"st_0000000001","reason":"The code is written; it needs verification."}}`
)

// TestRunVerdictSendsTheStage sends the stage as the member stage of the verdict passed,
// after the track, with a reason of 300 characters, and keeps the same document outside a
// run.
func TestRunVerdictSendsTheStage(t *testing.T) {
	root := inCheckout(t)
	server := startRunAPI(t)
	server.response = storedVerdict
	long := strings.Repeat("é", 300)

	for _, args := range [][]string{
		{"run", "verdict", "passed", "--stage", "st_0000000001", "--stage-reason", stageReason},
		{"run", "verdict", "passed", "--track", "small-change", "--track-reason", trackReason, "--stage", "st_abcdefghjk", "--stage-reason", long},
	} {
		out, err := run(t, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if out != "Stored the verdict passed as version 4.\n" {
			t.Errorf("%v: out = %q", args, out)
		}
	}

	want := []string{
		stageBody,
		`{"verdict":"passed","track":{"id":"small-change","reason":"The change touches one file."},"stage":{"id":"st_abcdefghjk","reason":"` + long + `"}}`,
	}
	if !slices.Equal(server.verdicts, want) {
		t.Errorf("bodies = %q, want %q", server.verdicts, want)
	}

	t.Setenv("QORY_RUN_API", "")
	if _, err := run(t, "run", "verdict", "passed", "--stage", "st_0000000001", "--stage-reason", stageReason); err != nil {
		t.Fatal(err)
	}
	wantFile(t, filepath.Join(root, ".qory", "artifacts", "verdict", "main", "v1", "verdict.json"), stageBody)
}

// TestRunVerdictChecksItsStage stops a stage flag alone, a stage with a verdict other than
// passed, and a wrong id or reason, with exit 2 and line 1 of at most 98 characters, before
// anything is sent or kept.
func TestRunVerdictChecksItsStage(t *testing.T) {
	root := inCheckout(t)
	points := writePoints(t, root, verdictPoints)

	pair := func(id, reason string) []string {
		return []string{"run", "verdict", "passed", "--stage", id, "--stage-reason", reason}
	}
	const (
		badID     = "Set --stage to a stage's id, such as st_0000000001."
		notPassed = "Pass --stage only with passed."
	)

	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"id alone", []string{"run", "verdict", "passed", "--stage", "st_0000000001"},
			"Pass --stage-reason <text> with --stage: a stage needs the reason for it."},
		{"reason alone", []string{"run", "verdict", "passed", "--stage-reason", stageReason},
			"Pass --stage <id> with --stage-reason: a reason needs the stage it is for."},
		{"changes-requested", []string{"run", "verdict", "changes-requested", "--stage", "st_0000000001", "--stage-reason", stageReason}, notPassed},
		{"escalate", []string{"run", "verdict", "escalate", "--points", points, "--stage", "st_0000000001", "--stage-reason", stageReason}, notPassed},
		{"a stage's name", pair("build", stageReason), badID},
		{"capitals", pair("ST_0000000001", stageReason), badID},
		{"a letter it never has", pair("st_000000000u", stageReason), badID},
		{"nine characters", pair("st_000000000", stageReason), badID},
		{"empty id", pair("", stageReason), badID},
		{"empty reason", pair("st_0000000001", ""),
			"Set --stage-reason to one sentence on one line, 1 to 300 characters. The reason is empty."},
		{"reason too long", pair("st_0000000001", strings.Repeat("é", 301)),
			"Shorten --stage-reason to at most 300 characters. The reason has 301."},
		{"reason with a line break", pair("st_0000000001", "One.\nTwo."),
			"Write --stage-reason on one line. The reason has a line break (U+000A)."},
		{"reason with a zero-width space", pair("st_0000000001", "One​file."),
			"Remove the character U+200B from --stage-reason. The verdict format excludes it."},
	} {
		for _, inRun := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s in a run %v", c.name, inRun), func(t *testing.T) {
				var server *runAPIServer
				if inRun {
					server = startRunAPI(t)
				} else {
					t.Setenv("QORY_RUN_API", "")
				}

				_, err := run(t, c.args...)
				wantExit(t, err, cmd.ExitInput, c.want)
				if err == nil {
					return
				}
				line := firstLine(err.Error())
				if line != c.want {
					t.Errorf("line 1 = %q, want %q", line, c.want)
				}
				if n := utf8.RuneCountInString("✗ " + line); n > 100 {
					t.Errorf("line 1 has %d characters with the prefix: %q", n, line)
				}
				if server != nil && len(server.verdicts) != 0 {
					t.Errorf("sent %q", server.verdicts)
				}
			})
		}
	}

	if _, err := os.Stat(filepath.Join(root, ".qory", "artifacts", "verdict")); !os.IsNotExist(err) {
		t.Errorf("the store has a verdict: %v", err)
	}
}

// TestRunVerdictShowsTheValueOfAWrongStageID shows the wrong id on line 2.
func TestRunVerdictShowsTheValueOfAWrongStageID(t *testing.T) {
	inCheckout(t)
	startRunAPI(t)

	_, err := run(t, "run", "verdict", "passed", "--stage", "build", "--stage-reason", stageReason)
	if want := "Set --stage to a stage's id, such as st_0000000001.\n  The value is \"build\"."; err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

// TestRunVerdictExitsWith4ForARefusedStage gives a 422 invalid_artifact about the member
// stage, or one of its members, the line of the stage flags, then Qory Apiary's text. A
// member called stages keeps Qory Apiary's line.
func TestRunVerdictExitsWith4ForARefusedStage(t *testing.T) {
	const (
		stageLine = "Leave out the stage flags, or set --stage to a stage of the process."
		message   = "Remove the stage: the work item is in a stage already."
	)
	for _, c := range []struct{ names, want string }{
		{"stage", stageLine},
		{"stage.id", stageLine},
		{"stages", message},
	} {
		t.Run(c.names, func(t *testing.T) {
			inCheckout(t)
			server := startRunAPI(t)
			server.status = http.StatusUnprocessableEntity
			server.response = fmt.Sprintf(`{"error":"invalid_artifact","names":[%q],"message":%q}`, c.names, message)

			_, err := run(t, "run", "verdict", "passed", "--stage", "st_0000000001", "--stage-reason", stageReason)
			wantExit(t, err, cmd.ExitArtifactRefused, c.want)
			if err == nil {
				return
			}
			if line := firstLine(err.Error()); line != c.want {
				t.Errorf("line 1 = %q, want %q", line, c.want)
			}
			if c.want != message && !strings.HasSuffix(err.Error(), "\n  "+message) {
				t.Errorf("err = %q, want Qory Apiary's text on the next line", err)
			}
		})
	}
}
