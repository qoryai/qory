package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/qoryai/qory/internal/stepmanifest"
)

// stepOfCriterion is the form of the id of a locked check's step: its criterion's id, a
// hyphen and the number of the check among the criterion's checks, such as ac-3-1.
var stepOfCriterion = regexp.MustCompile(`^(ac-[1-9][0-9]{0,3})-[1-9][0-9]*$`)

// notMetCriteria is qory's judgement of the acceptance criteria from the step results in
// results, of the steps of m: each criterion with a step that did not succeed, see
// [lockedCheckFailure], in the first pass or in the put-back pass, with the point of the
// first such step; [criterionCauses] has the causes in full. A step counts for the
// criterion that its id names, see [stepOfCriterion]; a step with another id counts for
// none. A criterion with no step, such as one that a demo checks, is not in it, and neither
// is one whose steps all succeeded. shown is the points as a member reads them, see
// [shownCheckPoint].
func notMetCriteria(results string, m *stepmanifest.Manifest) (notMet, shown map[string]string) {
	notMet, shown = map[string]string{}, map[string]string{}
	judge := func(pass, id string) {
		c := stepOfCriterion.FindStringSubmatch(id)
		if c == nil || notMet[c[1]] != "" {
			return
		}
		t, failed := lockedCheckFailure(results, pass, id)
		if !failed {
			return
		}
		point := t.point
		if pass == passSecond {
			point = strings.TrimSuffix(t.point, ".") + " in the put-back copy."
		}
		notMet[c[1]], shown[c[1]] = point, shownCheckPoint(point, id)
	}
	for _, s := range m.Steps {
		judge(passFirst, s.ID)
	}
	if m.PutBack != nil {
		for _, id := range m.PutBack.Steps {
			judge(passSecond, id)
		}
	}
	return notMet, shown
}

// The bounds of a list of files in a cause of [criterionCauses]: at most [maxListed] paths,
// and at most maxCauseList characters of paths; the line counts the rest.
const maxCauseList = 1000

// criterionCauses is the cause of each criterion of [notMetCriteria], for the proof of the
// criterion's finding, which Build reads: one line for each of the criterion's steps that
// did not succeed, [lockedCheckFailure]'s point and problem, first pass first; the line of
// the app of a pass where such a step is, see [appStartLine]; and, when a step of
// put_back.steps succeeded in the first pass and not in the second, the files of
// second/put-back.json that were put back, that are binary or that set up the tree, see
// [putBackLines]. results is the folder of the step results and m the steps' manifest; nil
// with neither. Test counts are not in it: only the harness's run record has them.
func criterionCauses(results string, m *stepmanifest.Manifest) map[string]string {
	if results == "" || m == nil {
		return nil
	}
	lines := map[string][]string{}
	differs := map[string]bool{}
	firstFailed := map[string]bool{}
	judge := func(pass, id string) {
		c := stepOfCriterion.FindStringSubmatch(id)
		if c == nil {
			return
		}
		t, failed := lockedCheckFailure(results, pass, id)
		if !failed {
			return
		}
		app, stop := appStartLine(results, pass)
		line := t.point
		if pass == passSecond {
			line = strings.TrimSuffix(t.point, ".") + " in the put-back copy."
			differs[c[1]] = differs[c[1]] || !firstFailed[id]
		} else {
			firstFailed[id] = true
		}
		if t.problem != "" && t.problem != stop {
			line += " " + t.problem
		}
		lines[c[1]] = append(lines[c[1]], line)
		if app != "" && !slices.Contains(lines[c[1]], app) {
			lines[c[1]] = append(lines[c[1]], app)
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
	var files []string
	if len(differs) > 0 {
		files = putBackLines(filepath.Join(results, passSecond, putBackName))
	}
	causes := map[string]string{}
	for c, l := range lines {
		if differs[c] {
			l = append(l, files...)
		}
		causes[c] = strings.Join(l, "\n")
	}
	return causes
}

// appStartLine is the line of the app's start of pass from <pass>/start.json in results,
// and stop, the start's cause, the first line of the stop line that each step of the pass
// got: both "" when the app started, and for a pass with no start.json that qory can read.
func appStartLine(results, pass string) (line, stop string) {
	rec, ok := readStartRecord(results, pass)
	if !ok || rec.Result == appStarted {
		return "", ""
	}
	line = "The app did not start"
	if pass == passSecond {
		line += " for the put-back copy"
	}
	if rec.Result == appTimedOut {
		line += " within its time limit"
	}
	line += "."
	switch {
	case rec.Signal != nil:
		line += " Its command was stopped by signal " + stepSignal(*rec.Signal) + "."
	case rec.Exit != nil:
		line += fmt.Sprintf(" Its command exited with status %d.", *rec.Exit)
	}
	if rec.Cause != nil && strings.TrimSpace(*rec.Cause) != "" {
		stop = *rec.Cause
		line += " Its stop line: " + stop
	}
	return line, stop
}

// readStartRecord is <pass>/start.json in results; ok is false for a pass with none that
// qory can read.
func readStartRecord(results, pass string) (rec startRecord, ok bool) {
	file := filepath.Join(results, pass, "start.json")
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxStepRecord {
		return startRecord{}, false
	}
	data, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(data, &rec) != nil || rec.Pass != pass {
		return startRecord{}, false
	}
	return rec, true
}

// stoppedByApp reports whether stop, the stop line of a step of pass, is the cause of the
// pass's app that did not start or that ended.
func stoppedByApp(results, pass, stop string) bool {
	rec, ok := readStartRecord(results, pass)
	return ok && (rec.Cause != nil && *rec.Cause == stop || rec.Ended != nil && rec.Ended.Cause == stop)
}

// putBackLines is the lines of the files of put-back.json at file: those put back to their
// base, the binary ones, and the .gitattributes and .gitmodules files, each a list of
// [boundedList]; a path of a further repository has "in <repository>" after it. A list with
// no file has no line, and so does a file that qory cannot read. The whole file is read
// into memory with no size bound: qory wrote it before the review session, which cannot
// write it, and a large change has a large file.
func putBackLines(file string) []string {
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	var pb putBackFile
	if json.NewDecoder(f).Decode(&pb) != nil {
		return nil
	}
	var back, binary, config []string
	for _, r := range pb.Repositories {
		for _, l := range r.Files {
			path := strconv.Quote(l.Path)
			if r.Repository != "" {
				path += " in " + strconv.Quote(r.Repository)
			}
			if l.PutBack {
				back = append(back, path)
			}
			if l.Binary {
				binary = append(binary, path)
			}
			if l.TreeConfig {
				config = append(config, path)
			}
		}
	}
	var lines []string
	for _, l := range []struct {
		text  string
		paths []string
	}{
		{"Files put back to their base for the put-back copy: ", back},
		{"Changed binary files: ", binary},
		{"Changed .gitattributes and .gitmodules files: ", config},
	} {
		if len(l.paths) > 0 {
			lines = append(lines, l.text+boundedList(l.paths)+".")
		}
	}
	return lines
}

// boundedList is paths as a line lists them: the first [maxListed] of them, and fewer when
// they would have more than [maxCauseList] characters, then "and <n> more" for the rest.
func boundedList(paths []string) string {
	shown, size := 0, 0
	for shown < len(paths) && shown < maxListed && size+utf8.RuneCountInString(paths[shown]) <= maxCauseList {
		size += utf8.RuneCountInString(paths[shown]) + len(", ")
		shown++
	}
	items := slices.Clip(paths[:shown])
	if shown < len(paths) {
		items = append(items, fmt.Sprintf("and %d more", len(paths)-shown))
	}
	return strings.Join(items, ", ")
}
