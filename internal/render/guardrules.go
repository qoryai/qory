package render

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/qoryai/forager/wall"

	"github.com/qoryai/qory/internal/sessionguard"
)

// ReviewCommands are the forms of the commands that the main agent of a review session
// runs, on every runtime: the verdict command, the work item's show command and the
// artifact pull command of the qory in the wall, and the checks script of skills, the
// folder of the harness's skill running-a-workflow in the runtime's home, whose subcommand
// end the runtime's stop hook runs. It has no form for the other commands of work-item and
// artifact, nor for destination.
//
// shortcut: no form for end beyond the checks script: the only end command of the
// skills is checks.cjs end, and qory end is a starter's verb, not a session's.
func ReviewCommands(skills string) []string {
	return []string{
		wall.HelperPath + " run verdict *",
		wall.HelperPath + " work-item show *",
		wall.HelperPath + " artifact pull *",
		skills + "/checks.cjs *",
	}
}

// Check returns an error, with the fix first, for places that a rule of a
// [CheckWriterGuard] cannot state. A home, an artifact folder, an inputs folder, a
// workflow, a lock type or a name of a change request folder with a * is one, because a
// rule of a command reads the * as any text; so is an empty Inputs, no Artifacts or Write,
// an empty folder of either and an empty name of a change request folder, because its rule
// would cover every file or the checkout.
func (p CheckWriterPlaces) Check() error {
	for _, v := range slices.Concat([]string{p.Home}, p.Artifacts, []string{p.Inputs, p.Workflow}, p.Locks, p.ChangeRequests) {
		if strings.Contains(v, "*") {
			return fmt.Errorf("remove the * from %s: a Bash rule reads it as any text, so the run does not start", v)
		}
	}
	if p.Inputs == "" || len(p.Artifacts) == 0 || slices.Contains(p.Artifacts, "") || len(p.Write) == 0 || slices.Contains(p.Write, "") ||
		slices.Contains(p.ChangeRequests, "") {
		return errors.New("give each folder of the session that writes the locked checks a path: an empty one would cover every file, so the run does not start")
	}
	return nil
}

// findRepositories is the form of the one command with which the harness's skills look for
// further repositories. Claude Code runs it with no rule, since it only reads.
const findRepositories = `find . -mindepth 3 -maxdepth 3 -path './.qory/repositories/\*' -type d`

// ReviewRules are the limits of a review session at p for a runtime whose guard asks
// [sessionguard] for each call: the commands of [ReviewCommands] and [findRepositories],
// and the folders and files of p.
// skills is the folder of the skill running-a-workflow in the runtime's home, and
// reviewers are the names of the review's agents.
func ReviewRules(p ReviewPlaces, skills string, reviewers []string) sessionguard.Rules {
	return sessionguard.Rules{Commands: append(ReviewCommands(skills), findRepositories), Read: slices.Concat(p.Read, p.ReadFiles), Write: []string{p.Write}, NoEdit: p.NoEdit, Reviewers: reviewers}
}

// CheckWriterRules are the limits of the session that writes the locked checks at p, as
// [ReviewRules] are those of a review: the commands of [CheckWriterCommands] and
// [findRepositories]. The session reads what it may write, and its inputs. The error is that
// of [CheckWriterPlaces.Check].
func CheckWriterRules(p CheckWriterPlaces, skills string) (sessionguard.Rules, error) {
	if err := p.Check(); err != nil {
		return sessionguard.Rules{}, err
	}
	allow, deny := CheckWriterCommands(p, skills)
	write := slices.Concat(p.Write, p.Artifacts)
	return sessionguard.Rules{Commands: append(allow, findRepositories), Denied: deny, Read: append(slices.Clone(write), p.Inputs), Write: write}, nil
}
