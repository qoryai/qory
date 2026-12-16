package cmd

import (
	"regexp"
	"strings"

	"github.com/qoryai/qory/internal/stepmanifest"
)

// stepOfCriterion is the form of the id of a locked check's step: its criterion's id, a
// hyphen and the number of the check among the criterion's checks, such as ac-3-1.
var stepOfCriterion = regexp.MustCompile(`^(ac-[1-9][0-9]{0,3})-[1-9][0-9]*$`)

// notMetCriteria is qory's judgement of the acceptance criteria from the step results in
// results, of the steps of m: each criterion with a step that did not succeed, see
// [lockedCheckFailure], in the first pass or in the put-back pass, with the point of the
// first such step. A step counts for the criterion that its id names, see
// [stepOfCriterion]; a step with another id counts for none. A criterion with no step, such
// as one that a demo checks, is not in it, and neither is one whose steps all succeeded.
func notMetCriteria(results string, m *stepmanifest.Manifest) map[string]string {
	notMet := map[string]string{}
	judge := func(pass, id string) {
		c := stepOfCriterion.FindStringSubmatch(id)
		if c == nil || notMet[c[1]] != "" {
			return
		}
		t, failed := lockedCheckFailure(results, pass, id)
		if !failed {
			return
		}
		notMet[c[1]] = t.point
		if pass == passSecond {
			notMet[c[1]] = strings.TrimSuffix(t.point, ".") + " in the put-back copy."
		}
	}
	for _, s := range m.Steps {
		judge(passFirst, s.ID)
	}
	if m.PutBack != nil {
		for _, id := range m.PutBack.Steps {
			judge(passSecond, id)
		}
	}
	return notMet
}
